package pluginhost

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"go.yaml.in/yaml/v3"
)

// OCI artifact layout of a plugin (DESIGN §23.3, ADR 0024): an OCI image
// manifest whose config blob is plugin.yaml and whose layers are the
// plugin binary, one per platform.
const (
	ArtifactType       = "application/vnd.bloomery.plugin.v1"
	ConfigMediaType    = "application/vnd.bloomery.plugin.config.v1+yaml"
	BinaryMediaType    = "application/vnd.bloomery.plugin.binary.v1"
	PlatformAnnotation = "dev.bloomery.plugin.platform"
	ociManifestType    = "application/vnd.oci.image.manifest.v1+json"

	// cosign's classic tag-based signatures.
	cosignSigAnnotation = "dev.cosignproject.cosign/signature"
	cosignPayloadType   = "cosign container image signature"

	maxManifestBytes = 1 << 20
	maxConfigBytes   = 1 << 20
	maxPayloadBytes  = 64 << 10
	maxBinaryBytes   = 512 << 20
)

// Manifest is plugin.yaml.
type Manifest struct {
	Name        string `yaml:"name"`
	Interface   string `yaml:"interface"`
	Version     string `yaml:"version"`
	Description string `yaml:"description,omitempty"`
	// ConfigSchema is the JSON Schema of the plugin's `config:` block.
	ConfigSchema map[string]any `yaml:"configSchema,omitempty"`
}

// ParseManifest decodes plugin.yaml strictly.
func ParseManifest(b []byte) (Manifest, error) {
	var m Manifest
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("plugin.yaml: %w", err)
	}
	if m.Name == "" || m.Interface == "" || m.Version == "" {
		return Manifest{}, errors.New("plugin.yaml: name, interface and version are required")
	}
	return m, nil
}

type ociDescriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

type ociManifest struct {
	SchemaVersion int             `json:"schemaVersion"`
	MediaType     string          `json:"mediaType"`
	ArtifactType  string          `json:"artifactType,omitempty"`
	Config        ociDescriptor   `json:"config"`
	Layers        []ociDescriptor `json:"layers"`
}

// Source is a plugin artifact pinned by digest and the keys trusted to
// have signed it.
type Source struct {
	// Ref is oci://registry/repository (no tag).
	Ref    string
	Digest string
	Keys   []crypto.PublicKey
}

// repository parses Ref.
func (s Source) repository() (name.Repository, error) {
	r, ok := strings.CutPrefix(s.Ref, "oci://")
	if !ok {
		return name.Repository{}, fmt.Errorf("plugin ref %q must start with oci://", s.Ref)
	}
	if strings.ContainsAny(r, "@") || strings.Contains(r[strings.LastIndex(r, "/")+1:], ":") {
		return name.Repository{}, fmt.Errorf("plugin ref %q must not carry a tag or digest; pin it with digest", s.Ref)
	}
	return name.NewRepository(r)
}

// Fetched is a verified plugin binary on disk.
type Fetched struct {
	Path     string
	Manifest Manifest
}

// Fetch downloads the artifact, checks its cosign signature against
// s.Keys, checks that it implements kind, and returns the binary for this
// platform, cached under cacheDir by its digest. Nothing is written
// before the signature checks out.
func Fetch(ctx context.Context, s Source, kind, cacheDir string) (Fetched, error) {
	if len(s.Keys) == 0 {
		return Fetched{}, errors.New("plugin: no trusted public key")
	}
	if !strings.HasPrefix(s.Digest, "sha256:") || len(s.Digest) != len("sha256:")+64 {
		return Fetched{}, fmt.Errorf("plugin digest %q must be sha256:<64 hex>", s.Digest)
	}
	repo, err := s.repository()
	if err != nil {
		return Fetched{}, err
	}
	opts := []remote.Option{remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain)}
	if err := verifySignature(repo, s.Digest, s.Keys, opts); err != nil {
		return Fetched{}, fmt.Errorf("plugin %s@%s: %w", s.Ref, s.Digest, err)
	}
	raw, err := getManifest(repo.Digest(s.Digest), s.Digest, opts)
	if err != nil {
		return Fetched{}, err
	}
	var m ociManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Fetched{}, fmt.Errorf("plugin manifest: %w", err)
	}
	if m.Config.MediaType != ConfigMediaType {
		return Fetched{}, fmt.Errorf("%s@%s is not a Bloomery plugin (config %q)", s.Ref, s.Digest, m.Config.MediaType)
	}
	cfgBytes, err := blob(repo, m.Config, maxConfigBytes, opts)
	if err != nil {
		return Fetched{}, fmt.Errorf("plugin.yaml: %w", err)
	}
	pm, err := ParseManifest(cfgBytes)
	if err != nil {
		return Fetched{}, err
	}
	if pm.Interface != kind {
		return Fetched{}, fmt.Errorf("plugin %q implements %q, not %q", pm.Name, pm.Interface, kind)
	}
	if pm.Name == "" || strings.ContainsAny(pm.Name, `/\`) || pm.Name == "." || pm.Name == ".." {
		return Fetched{}, fmt.Errorf("plugin.yaml: invalid name %q", pm.Name)
	}
	platform := runtime.GOOS + "/" + runtime.GOARCH
	var layer *ociDescriptor
	for i := range m.Layers {
		if m.Layers[i].MediaType == BinaryMediaType && m.Layers[i].Annotations[PlatformAnnotation] == platform {
			layer = &m.Layers[i]
		}
	}
	if layer == nil {
		return Fetched{}, fmt.Errorf("plugin %q has no binary for %s", pm.Name, platform)
	}
	path, err := cacheBinary(repo, *layer, pm.Name, cacheDir, opts)
	if err != nil {
		return Fetched{}, err
	}
	return Fetched{Path: path, Manifest: pm}, nil
}

func getManifest(ref name.Reference, digest string, opts []remote.Option) ([]byte, error) {
	d, err := remote.Get(ref, opts...)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", ref, err)
	}
	if len(d.Manifest) > maxManifestBytes {
		return nil, fmt.Errorf("manifest %s too large", ref)
	}
	if digest != "" && sha256Hex(d.Manifest) != strings.TrimPrefix(digest, "sha256:") {
		return nil, fmt.Errorf("manifest %s does not match its digest", ref)
	}
	return d.Manifest, nil
}

// blob reads a blob up to limit bytes and checks its digest.
func blob(repo name.Repository, d ociDescriptor, limit int64, opts []remote.Option) ([]byte, error) {
	if d.Size > limit {
		return nil, fmt.Errorf("blob %s is %d bytes, over %d", d.Digest, d.Size, limit)
	}
	l, err := remote.Layer(repo.Digest(d.Digest), opts...)
	if err != nil {
		return nil, fmt.Errorf("blob %s: %w", d.Digest, err)
	}
	rc, err := l.Compressed()
	if err != nil {
		return nil, fmt.Errorf("blob %s: %w", d.Digest, err)
	}
	defer rc.Close() //nolint:errcheck // read-only
	b, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, fmt.Errorf("blob %s: %w", d.Digest, err)
	}
	if int64(len(b)) > limit || "sha256:"+sha256Hex(b) != d.Digest {
		return nil, fmt.Errorf("blob %s does not match its digest", d.Digest)
	}
	return b, nil
}

// cacheBinary stores the platform binary at <cacheDir>/<digest>/<name>,
// reusing a cached copy whose content still matches.
func cacheBinary(repo name.Repository, d ociDescriptor, binName, cacheDir string, opts []remote.Option) (string, error) {
	dir := filepath.Join(cacheDir, strings.TrimPrefix(d.Digest, "sha256:"))
	path := filepath.Join(dir, binName)
	if b, err := os.ReadFile(path); err == nil && "sha256:"+sha256Hex(b) == d.Digest { //nolint:gosec // path built from a digest and a checked name
		return path, nil
	}
	b, err := blob(repo, d, maxBinaryBytes, opts)
	if err != nil {
		return "", fmt.Errorf("plugin binary: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("plugin cache: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", fmt.Errorf("plugin cache: %w", err)
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone after the rename
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("plugin cache: %w", err)
	}
	if err := tmp.Chmod(0o700); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("plugin cache: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("plugin cache: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("plugin cache: %w", err)
	}
	return path, nil
}

type simpleSigning struct {
	Critical struct {
		Image struct {
			Digest string `json:"docker-manifest-digest"`
		} `json:"image"`
		Type string `json:"type"`
	} `json:"critical"`
}

// verifySignature accepts the artifact when one of the signatures in
// cosign's signature tag (sha256-<hex>.sig) verifies with one of keys and
// its payload names digest.
func verifySignature(repo name.Repository, digest string, keys []crypto.PublicKey, opts []remote.Option) error {
	tag := repo.Tag(strings.Replace(digest, ":", "-", 1) + ".sig")
	raw, err := getManifest(tag, "", opts)
	if err != nil {
		return fmt.Errorf("no cosign signature: %w", err)
	}
	var m ociManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("signature manifest: %w", err)
	}
	for _, l := range m.Layers {
		sig, err := base64.StdEncoding.DecodeString(l.Annotations[cosignSigAnnotation])
		if err != nil || len(sig) == 0 {
			continue
		}
		payload, err := blob(repo, l, maxPayloadBytes, opts)
		if err != nil {
			return err
		}
		if !verifiesWithAny(keys, payload, sig) {
			continue
		}
		var p simpleSigning
		if err := json.Unmarshal(payload, &p); err != nil {
			continue
		}
		if p.Critical.Type == cosignPayloadType && p.Critical.Image.Digest == digest {
			return nil
		}
	}
	return errors.New("no signature from a trusted key covers this digest")
}

func verifiesWithAny(keys []crypto.PublicKey, payload, sig []byte) bool {
	h := sha256.Sum256(payload)
	for _, k := range keys {
		switch pub := k.(type) {
		case *ecdsa.PublicKey:
			if ecdsa.VerifyASN1(pub, h[:], sig) {
				return true
			}
		case ed25519.PublicKey:
			if ed25519.Verify(pub, payload, sig) {
				return true
			}
		case *rsa.PublicKey:
			if rsa.VerifyPKCS1v15(pub, crypto.SHA256, h[:], sig) == nil {
				return true
			}
		}
	}
	return false
}

// LoadPublicKey reads a PEM public key (as written by cosign
// generate-key-pair).
func LoadPublicKey(path string) (crypto.PublicKey, error) {
	b, err := os.ReadFile(path) //nolint:gosec // the operator names the key file
	if err != nil {
		return nil, fmt.Errorf("public key: %w", err)
	}
	return ParsePublicKey(b)
}

// ParsePublicKey parses a PEM PKIX public key.
func ParsePublicKey(b []byte) (crypto.PublicKey, error) {
	blk, _ := pem.Decode(bytes.TrimSpace(b))
	if blk == nil || blk.Type != "PUBLIC KEY" {
		return nil, errors.New("public key: expected a PEM \"PUBLIC KEY\" block")
	}
	k, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("public key: %w", err)
	}
	return k, nil
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
