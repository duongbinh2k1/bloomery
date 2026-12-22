package sandboxdocker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// TemplateRepo is the local image repository built templates are tagged in.
const TemplateRepo = "localhost/bloomery-template"

// templateFormat versions the Containerfile layout; bump it to rebuild.
const templateFormat = "1"

var _ sandbox.TemplateBuilder = (*Provider)(nil)

// buildLocks serializes builds of the same template within this process.
var buildLocks sync.Map // key -> *sync.Mutex

// TemplateKey is the digest a template is cached under: base image and setup
// steps, in order.
func TemplateKey(spec sandbox.TemplateSpec) string {
	raw, _ := json.Marshal(struct {
		Format string   `json:"f"`
		Image  string   `json:"i"`
		Setup  []string `json:"s"`
	}{templateFormat, spec.Image, spec.Setup})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Containerfile is what BuildTemplate builds: one RUN per setup step, in
// exec form so no quoting is involved.
func Containerfile(spec sandbox.TemplateSpec) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "FROM %s\n", spec.Image)
	for _, step := range spec.Setup {
		arg, err := json.Marshal([]string{"sh", "-c", step})
		if err != nil {
			return "", fmt.Errorf("docker sandbox: template step: %w", err)
		}
		fmt.Fprintf(&b, "RUN %s\n", arg)
	}
	return b.String(), nil
}

// BuildTemplate implements sandbox.TemplateBuilder. A template without setup
// steps is its base image. Otherwise the image is tagged
// localhost/bloomery-template:<first 24 hex of the key> and reused while the
// tag exists.
func (p *Provider) BuildTemplate(ctx context.Context, spec sandbox.TemplateSpec, log io.Writer) (sandbox.TemplateRef, error) {
	if spec.Image == "" {
		spec.Image = p.cfg.DefaultImage
	}
	if len(spec.Setup) == 0 {
		return sandbox.TemplateRef{Name: spec.Name, Image: spec.Image}, nil
	}
	bin, err := findBinary(p.cfg.Binary)
	if err != nil {
		return sandbox.TemplateRef{}, err
	}
	key := TemplateKey(spec)
	ref := sandbox.TemplateRef{Name: spec.Name, Image: TemplateRepo + ":" + key[:24]}
	mu, _ := buildLocks.LoadOrStore(key, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	if _, err := runCLI(ctx, bin, nil, "image", "inspect", ref.Image); err == nil {
		return ref, nil
	}
	file, err := Containerfile(spec)
	if err != nil {
		return sandbox.TemplateRef{}, err
	}
	dir, err := os.MkdirTemp("", "bloomery-template-*")
	if err != nil {
		return sandbox.TemplateRef{}, fmt.Errorf("docker sandbox: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.WriteFile(filepath.Join(dir, "Containerfile"), []byte(file), 0o600); err != nil {
		return sandbox.TemplateRef{}, fmt.Errorf("docker sandbox: %w", err)
	}
	cmd := exec.CommandContext(ctx, bin, "build", "-t", ref.Image, //nolint:gosec // the docker CLI with our own arguments
		"--label", LabelSandbox+"-template="+spec.Name, "-f", filepath.Join(dir, "Containerfile"), dir)
	cmd.Env = cliEnv()
	if log == nil {
		log = io.Discard
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Run(); err != nil {
		return sandbox.TemplateRef{}, fmt.Errorf("docker sandbox: build template %s: %w", spec.Name, err)
	}
	return ref, nil
}

// RemoveTemplate implements sandbox.TemplateBuilder. Without --force the
// runtime refuses to delete an image a container uses.
func (p *Provider) RemoveTemplate(ctx context.Context, ref sandbox.TemplateRef) error {
	if !strings.HasPrefix(ref.Image, TemplateRepo+":") {
		return nil
	}
	bin, err := findBinary(p.cfg.Binary)
	if err != nil {
		return err
	}
	// Listing tells a missing image from an unreachable daemon.
	id, err := runCLI(ctx, bin, nil, "image", "ls", "--quiet", ref.Image)
	if err != nil {
		return fmt.Errorf("docker sandbox: %w", err)
	}
	if strings.TrimSpace(id) == "" {
		return nil
	}
	if _, err := runCLI(ctx, bin, nil, "image", "rm", ref.Image); err != nil {
		return fmt.Errorf("docker sandbox: remove template: %w", err)
	}
	return nil
}
