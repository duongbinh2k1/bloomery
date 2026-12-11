package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"go.yaml.in/yaml/v3"
)

// Push packages a plugin as an OCI artifact: plugin.yaml as the config
// blob and one binary layer per platform ("linux/amd64" → path). ref is
// oci://registry/repository[:tag]. It returns the manifest digest to pin
// and sign.
func Push(ctx context.Context, ref string, m Manifest, binaries map[string]string) (string, error) {
	r, ok := strings.CutPrefix(ref, "oci://")
	if !ok {
		return "", fmt.Errorf("ref %q must start with oci://", ref)
	}
	target, err := name.ParseReference(r)
	if err != nil {
		return "", fmt.Errorf("ref: %w", err)
	}
	if len(binaries) == 0 {
		return "", fmt.Errorf("no binaries")
	}
	repo := target.Context()
	opts := []remote.Option{remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain)}
	cfg, err := yaml.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("plugin.yaml: %w", err)
	}
	cfgDesc, err := pushBlob(repo, cfg, ConfigMediaType, opts)
	if err != nil {
		return "", err
	}
	platforms := make([]string, 0, len(binaries))
	for p := range binaries {
		platforms = append(platforms, p)
	}
	sort.Strings(platforms)
	man := ociManifest{SchemaVersion: 2, MediaType: ociManifestType, ArtifactType: ArtifactType, Config: cfgDesc}
	for _, p := range platforms {
		b, err := os.ReadFile(binaries[p]) //nolint:gosec // the packager names the binaries
		if err != nil {
			return "", fmt.Errorf("binary for %s: %w", p, err)
		}
		d, err := pushBlob(repo, b, BinaryMediaType, opts)
		if err != nil {
			return "", err
		}
		d.Annotations = map[string]string{PlatformAnnotation: p}
		man.Layers = append(man.Layers, d)
	}
	raw, err := json.Marshal(man)
	if err != nil {
		return "", fmt.Errorf("manifest: %w", err)
	}
	digest := "sha256:" + sha256Hex(raw)
	if _, isTag := target.(name.Tag); !isTag || !strings.Contains(r[strings.LastIndex(r, "/")+1:], ":") {
		target = repo.Digest(digest)
	}
	if err := remote.Put(target, RawManifest{Bytes: raw, Type: ociManifestType}, opts...); err != nil {
		return "", fmt.Errorf("push manifest: %w", err)
	}
	return digest, nil
}

func pushBlob(repo name.Repository, b []byte, mt string, opts []remote.Option) (ociDescriptor, error) {
	if err := remote.WriteLayer(repo, static.NewLayer(b, types.MediaType(mt)), opts...); err != nil {
		return ociDescriptor{}, fmt.Errorf("push blob: %w", err)
	}
	return ociDescriptor{MediaType: mt, Digest: "sha256:" + sha256Hex(b), Size: int64(len(b))}, nil
}

// RawManifest is a manifest to remote.Put as is.
type RawManifest struct {
	Bytes []byte
	Type  string
}

// RawManifest implements remote.Taggable.
func (m RawManifest) RawManifest() ([]byte, error) { return m.Bytes, nil }

// MediaType sets the Content-Type of the upload.
func (m RawManifest) MediaType() (types.MediaType, error) { return types.MediaType(m.Type), nil }
