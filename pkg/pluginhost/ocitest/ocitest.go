// Package ocitest provides an in-memory OCI registry and a cosign-format
// signer for tests of plugin distribution (ADR 0024).
package ocitest

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
)

// Registry starts an in-memory registry and returns its host:port
// (served over plain HTTP, which the client uses for 127.0.0.1).
func Registry(t testing.TB) string {
	t.Helper()
	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

// Sign stores a signature for digest in repo the way `cosign sign --key`
// does with the classic signature tag: a simple-signing payload blob, its
// signature in the layer annotation, at tag sha256-<hex>.sig.
func Sign(ctx context.Context, ref, digest string, key crypto.Signer) error {
	repo, err := name.NewRepository(strings.TrimPrefix(ref, "oci://"))
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"critical": map[string]any{
			"identity": map[string]any{"docker-reference": repo.Name()},
			"image":    map[string]any{"docker-manifest-digest": digest},
			"type":     "cosign container image signature",
		},
		"optional": nil,
	})
	if err != nil {
		return err
	}
	h := sha256.Sum256(payload)
	var sig []byte
	if _, ok := key.(ed25519.PrivateKey); ok {
		sig, err = key.Sign(rand.Reader, payload, crypto.Hash(0))
	} else {
		sig, err = key.Sign(rand.Reader, h[:], crypto.SHA256)
	}
	if err != nil {
		return err
	}
	opts := []remote.Option{remote.WithContext(ctx)}
	const payloadType = "application/vnd.dev.cosign.simplesigning.v1+json"
	if err := remote.WriteLayer(repo, static.NewLayer(payload, payloadType), opts...); err != nil {
		return err
	}
	cfg := []byte("{}")
	if err := remote.WriteLayer(repo, static.NewLayer(cfg, types.OCIConfigJSON), opts...); err != nil {
		return err
	}
	man, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.oci.image.manifest.v1+json",
		"config":        map[string]any{"mediaType": string(types.OCIConfigJSON), "digest": digestOf(cfg), "size": len(cfg)},
		"layers": []any{map[string]any{
			"mediaType": payloadType, "digest": digestOf(payload), "size": len(payload),
			"annotations": map[string]string{"dev.cosignproject.cosign/signature": base64.StdEncoding.EncodeToString(sig)},
		}},
	})
	if err != nil {
		return err
	}
	tag := repo.Tag(strings.Replace(digest, ":", "-", 1) + ".sig")
	return remote.Put(tag, pluginhost.RawManifest{Bytes: man, Type: "application/vnd.oci.image.manifest.v1+json"}, opts...)
}

func digestOf(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}
