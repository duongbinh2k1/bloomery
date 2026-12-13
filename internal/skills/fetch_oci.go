package skills

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

// Skill artifact media types (ADR 0076). The generic OCI layer types are
// accepted too, so `oras push` or `crane append` of a tar works.
const (
	MediaTypeSkillArtifact = "application/vnd.bloomery.skill.v1"
	MediaTypeSkillLayer    = "application/vnd.bloomery.skill.v1.tar"
)

var skillLayerTypes = map[string]bool{
	MediaTypeSkillLayer:                                 false,
	MediaTypeSkillLayer + "+gzip":                       true,
	"application/vnd.oci.image.layer.v1.tar":            false,
	"application/vnd.oci.image.layer.v1.tar+gzip":       true,
	"application/vnd.docker.image.rootfs.diff.tar.gzip": true,
}

// maxManifestBytes bounds the manifest of a skill artifact.
const maxManifestBytes = 64 << 10

type ociManifest struct {
	MediaType string `json:"mediaType"`
	Layers    []struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	} `json:"layers"`
}

// fetchOCI reads the one layer of the artifact at ref and returns its
// files and the manifest digest. Credentials, when set, are used for this
// registry only.
func fetchOCI(ctx context.Context, ref, user, pass string) ([]skill.File, string, error) {
	r, err := name.ParseReference(ref, name.StrictValidation)
	if err != nil {
		// StrictValidation wants a tag or digest; a bare repository means
		// latest, which moves: refuse it rather than guess.
		return nil, "", fmt.Errorf("oci reference %q: %w (name a tag or a digest)", ref, err)
	}
	auth := authn.Anonymous
	if pass != "" {
		auth = authn.FromConfig(authn.AuthConfig{Username: user, Password: pass})
	}
	opts := []remote.Option{remote.WithContext(ctx), remote.WithAuth(auth)}
	desc, err := remote.Get(r, opts...)
	if err != nil {
		return nil, "", fmt.Errorf("manifest: %w", err)
	}
	if desc.Size > maxManifestBytes || len(desc.Manifest) > maxManifestBytes {
		return nil, "", fmt.Errorf("manifest is larger than %d bytes", maxManifestBytes)
	}
	if mt := string(desc.MediaType); strings.Contains(mt, "index") || strings.Contains(mt, "manifest.list") {
		return nil, "", fmt.Errorf("%s is an index, not a skill artifact", ref)
	}
	var m ociManifest
	if err := json.Unmarshal(desc.Manifest, &m); err != nil {
		return nil, "", fmt.Errorf("manifest: %w", err)
	}
	if len(m.Layers) != 1 {
		return nil, "", fmt.Errorf("a skill artifact has exactly one layer, %s has %d", ref, len(m.Layers))
	}
	l := m.Layers[0]
	gz, ok := skillLayerTypes[l.MediaType]
	if !ok {
		return nil, "", fmt.Errorf("layer media type %q is not a skill bundle (want %s)", l.MediaType, MediaTypeSkillLayer)
	}
	if l.Size < 0 || l.Size > maxTarBytes {
		return nil, "", fmt.Errorf("layer is larger than %d bytes", maxTarBytes)
	}
	data, err := ociBlob(r.Context().Digest(l.Digest), l.Digest, opts)
	if err != nil {
		return nil, "", err
	}
	data, err = maybeGunzip(data, gz, maxTarBytes)
	if err != nil {
		return nil, "", err
	}
	files, err := readTar(bytes.NewReader(data), "")
	if err != nil {
		return nil, "", err
	}
	return files, desc.Digest.String(), nil
}

// ociBlob downloads a blob, at most maxTarBytes, and checks its digest.
func ociBlob(ref name.Digest, digest string, opts []remote.Option) ([]byte, error) {
	hexDigest, ok := strings.CutPrefix(digest, "sha256:")
	if !ok {
		return nil, fmt.Errorf("layer digest %q is not sha256", digest)
	}
	layer, err := remote.Layer(ref, opts...)
	if err != nil {
		return nil, fmt.Errorf("layer: %w", err)
	}
	rc, err := layer.Compressed()
	if err != nil {
		return nil, fmt.Errorf("layer: %w", err)
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, maxTarBytes+1))
	if err != nil {
		return nil, fmt.Errorf("layer: %w", err)
	}
	if len(data) > maxTarBytes {
		return nil, fmt.Errorf("layer is larger than %d bytes", maxTarBytes)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != hexDigest {
		return nil, fmt.Errorf("layer does not match its digest %s", digest)
	}
	return data, nil
}
