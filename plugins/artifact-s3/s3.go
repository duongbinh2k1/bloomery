// Package artifacts3 is the builtin `s3` artifact store: objects in an
// S3-compatible bucket (AWS S3, MinIO, Ceph RGW…).
//
// It may only import pkg/.
package artifacts3

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/url"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
)

// Name is the store's registered name.
const Name = "s3"

func init() {
	artifact.Builtins.Register(Name, func(ctx context.Context, cfg plugin.Config, host plugin.Host) (artifact.Store, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(ctx, c, host)
	})
}

// Config configures the store. The credentials are named and read through
// the host for each request (ADR 0038).
type Config struct {
	// Endpoint is the S3 API URL, e.g. https://s3.eu-west-1.amazonaws.com
	// or http://minio:9000.
	Endpoint string `json:"endpoint"`
	Bucket   string `json:"bucket"`
	// Prefix is prepended to every key (no leading slash).
	Prefix string `json:"prefix"`
	Region string `json:"region"`
	// AccessKeyEnv and SecretKeyEnv name the credentials (default
	// AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY). With neither set,
	// requests are anonymous.
	AccessKeyEnv string `json:"accessKeyEnv"`
	SecretKeyEnv string `json:"secretKeyEnv"`
	// CreateBucket creates the bucket when it does not exist (development
	// and compose setups).
	CreateBucket bool `json:"createBucket"`
	// PathStyle forces path-style URLs (MinIO and most self-hosted stores).
	PathStyle bool `json:"pathStyle"`
}

// Store keeps objects in a bucket.
type Store struct {
	c      *minio.Client
	bucket string
	prefix string
}

// New connects to the endpoint and checks the bucket.
func New(ctx context.Context, cfg Config, host plugin.Host) (*Store, error) {
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		return nil, errors.New("artifact s3: endpoint and bucket are required")
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("artifact s3: endpoint %q must be an http(s) URL", cfg.Endpoint)
	}
	if strings.HasPrefix(cfg.Prefix, "/") {
		return nil, errors.New("artifact s3: prefix must not start with /")
	}
	creds := hostCredentials{
		access: host.Var(envOr(cfg.AccessKeyEnv, "AWS_ACCESS_KEY_ID")), secret: host.Var(envOr(cfg.SecretKeyEnv, "AWS_SECRET_ACCESS_KEY"))}
	if _, err := creds.RetrieveWithCredContext(&credentials.CredContext{Context: ctx}); err != nil {
		return nil, err
	}
	lookup := minio.BucketLookupAuto
	if cfg.PathStyle {
		lookup = minio.BucketLookupPath
	}
	c, err := minio.New(u.Host, &minio.Options{
		Creds: credentials.New(creds), Secure: u.Scheme == "https",
		Region: cfg.Region, BucketLookup: lookup,
	})
	if err != nil {
		return nil, fmt.Errorf("artifact s3: %w", err)
	}
	ok, err := c.BucketExists(ctx, cfg.Bucket)
	if err != nil {
		return nil, fmt.Errorf("artifact s3: bucket %s: %w", cfg.Bucket, err)
	}
	if !ok {
		if !cfg.CreateBucket {
			return nil, fmt.Errorf("artifact s3: bucket %s does not exist", cfg.Bucket)
		}
		if err := c.MakeBucket(ctx, cfg.Bucket, minio.MakeBucketOptions{Region: cfg.Region}); err != nil {
			return nil, fmt.Errorf("artifact s3: create bucket %s: %w", cfg.Bucket, err)
		}
	}
	prefix := cfg.Prefix
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return &Store{c: c, bucket: cfg.Bucket, prefix: prefix}, nil
}

func envOr(name, def string) string {
	if name != "" {
		return name
	}
	return def
}

// Info implements artifact.Store.
func (s *Store) Info() artifact.Info { return artifact.Info{Name: Name} }

func (s *Store) object(key string) (string, error) {
	if err := artifact.ValidateKey(key); err != nil {
		return "", err
	}
	return s.prefix + key, nil
}

// countingHash hashes and counts what the upload reads.
type countingHash struct {
	r io.Reader
	h hash.Hash
	n int64
}

func (c *countingHash) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.h.Write(p[:n])
	c.n += int64(n)
	return n, err
}

// Put implements artifact.Store. It streams the object (multipart for
// large ones) and returns the size and SHA-256 of what was read.
func (s *Store) Put(ctx context.Context, key string, r io.Reader) (artifact.Object, error) {
	name, err := s.object(key)
	if err != nil {
		return artifact.Object{}, err
	}
	in := &countingHash{r: r, h: sha256.New()}
	if _, err := s.c.PutObject(ctx, s.bucket, name, in, -1, minio.PutObjectOptions{ContentType: "application/octet-stream"}); err != nil {
		return artifact.Object{}, fmt.Errorf("artifact s3: put %s: %w", key, err)
	}
	obj := artifact.Object{Key: key, URI: "s3://" + s.bucket + "/" + name, Size: in.n}
	copy(obj.SHA256[:], in.h.Sum(nil))
	return obj, nil
}

// Get implements artifact.Store.
func (s *Store) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	name, err := s.object(key)
	if err != nil {
		return nil, err
	}
	o, err := s.c.GetObject(ctx, s.bucket, name, minio.GetObjectOptions{})
	if err != nil {
		return nil, mapErr(key, err)
	}
	if _, err := o.Stat(); err != nil {
		_ = o.Close()
		return nil, mapErr(key, err)
	}
	return o, nil
}

// Delete implements artifact.Store; a missing key is not an error.
func (s *Store) Delete(ctx context.Context, key string) error {
	name, err := s.object(key)
	if err != nil {
		return err
	}
	if err := s.c.RemoveObject(ctx, s.bucket, name, minio.RemoveObjectOptions{}); err != nil {
		if errors.Is(mapErr(key, err), artifact.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("artifact s3: delete %s: %w", key, err)
	}
	return nil
}

func mapErr(key string, err error) error {
	if r := minio.ToErrorResponse(err); r.Code == minio.NoSuchKey || r.StatusCode == 404 {
		return fmt.Errorf("artifact s3: %s: %w", key, artifact.ErrNotFound)
	}
	return fmt.Errorf("artifact s3: %s: %w", key, err)
}

// hostCredentials reads the key pair through the host on every request;
// the host caches, so a rotated pair is used without a restart.
type hostCredentials struct {
	access, secret plugin.SecretVar
}

// RetrieveWithCredContext implements credentials.Provider.
func (h hostCredentials) RetrieveWithCredContext(cc *credentials.CredContext) (credentials.Value, error) {
	ctx := context.Background() // minio's deprecated Retrieve passes none
	if cc != nil && cc.Context != nil {
		ctx = cc.Context
	}
	ak, akErr := h.access.Get(ctx)
	sk, skErr := h.secret.Get(ctx)
	switch {
	case errors.Is(akErr, plugin.ErrSecretNotSet) && errors.Is(skErr, plugin.ErrSecretNotSet):
		return credentials.Value{SignerType: credentials.SignatureAnonymous}, nil
	case akErr != nil:
		return credentials.Value{}, fmt.Errorf("artifact s3: access key: %w", akErr)
	case skErr != nil:
		return credentials.Value{}, fmt.Errorf("artifact s3: secret key: %w", skErr)
	}
	return credentials.Value{AccessKeyID: ak, SecretAccessKey: sk, SignerType: credentials.SignatureV4}, nil
}

// Retrieve implements credentials.Provider.
func (h hostCredentials) Retrieve() (credentials.Value, error) { return h.RetrieveWithCredContext(nil) }

// IsExpired implements credentials.Provider: always ask the host again.
func (h hostCredentials) IsExpired() bool { return true }
