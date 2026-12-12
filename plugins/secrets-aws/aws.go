// Package aws is the builtin `aws-secretsmanager` secret store (ADR 0063):
// reads AWS Secrets Manager secrets with GetSecretValue, signed with
// SigV4 from the standard AWS credentials (environment keys, IRSA web
// identity, EKS Pod Identity or ECS container credentials, or the EC2
// instance role).
package aws

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/signer"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
)

// Name is the store's registered name.
const Name = "aws-secretsmanager"

const (
	service        = "secretsmanager"
	target         = "secretsmanager.GetSecretValue"
	defaultTimeout = 10 * time.Second
	maxBody        = 1 << 20
)

func init() {
	secrets.Builtins.Register(Name, func(ctx context.Context, cfg plugin.Config, _ plugin.Host) (secrets.Store, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(ctx, c)
	})
}

// Config configures the store.
type Config struct {
	// Region is the secrets' region; default AWS_REGION, then
	// AWS_DEFAULT_REGION.
	Region string `json:"region,omitempty"`
	// Endpoint overrides https://secretsmanager.<region>.amazonaws.com (a
	// VPC or FIPS endpoint).
	Endpoint string `json:"endpoint,omitempty"`
	// Timeout bounds one request; default 10s.
	Timeout string `json:"timeout,omitempty"`
}

// Store reads one region of Secrets Manager.
type Store struct {
	endpoint *url.URL
	region   string
	http     *http.Client
	creds    *credentials.Credentials
}

// New checks c and fetches credentials once.
func New(ctx context.Context, c Config) (*Store, error) {
	region := firstSet(c.Region, os.Getenv("AWS_REGION"), os.Getenv("AWS_DEFAULT_REGION"))
	if region == "" {
		return nil, errors.New("secrets aws: region is required (or AWS_REGION)")
	}
	endpoint, err := url.Parse(firstSet(c.Endpoint, "https://"+service+"."+region+".amazonaws.com"))
	if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Host == "" {
		return nil, fmt.Errorf("secrets aws: endpoint %q must be an http(s) URL", c.Endpoint)
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		if timeout, err = time.ParseDuration(c.Timeout); err != nil || timeout <= 0 {
			return nil, fmt.Errorf("secrets aws: timeout %q is not a positive duration", c.Timeout)
		}
	}
	client := &http.Client{Timeout: timeout}
	s := &Store{endpoint: endpoint, region: region, http: client, creds: chain(region, client)}
	if _, err := s.credentials(ctx); err != nil {
		return nil, fmt.Errorf("secrets aws: %w", err)
	}
	return s, nil
}

// chain picks the credentials the AWS SDKs would: keys in the
// environment, else the role the platform provides (web identity,
// container credentials, instance metadata), refreshed before they
// expire.
func chain(region string, client *http.Client) *credentials.Credentials {
	if os.Getenv("AWS_ACCESS_KEY_ID") != "" || os.Getenv("AWS_ACCESS_KEY") != "" {
		return credentials.NewEnvAWS()
	}
	return credentials.New(&credentials.IAM{Client: client, Region: region})
}

func (s *Store) credentials(ctx context.Context) (credentials.Value, error) {
	v, err := s.creds.GetWithContext(&credentials.CredContext{Client: s.http, Context: ctx})
	if err != nil {
		return v, fmt.Errorf("credentials: %w", err)
	}
	if v.AccessKeyID == "" || v.SecretAccessKey == "" {
		return v, errors.New("credentials: none found (environment keys, web identity, container or instance role)")
	}
	return v, nil
}

func firstSet(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Info implements secrets.Store.
func (s *Store) Info() secrets.Info { return secrets.Info{Name: Name} }

// Get implements secrets.Store. path is a secret name or ARN, optionally
// followed by ?versionStage=<label> or ?versionId=<id> (default: the
// AWSCURRENT version). key picks a field of a secret holding a JSON
// object; "" returns SecretString (or SecretBinary) whole. Version is
// the version id.
func (s *Store) Get(ctx context.Context, path, key string) (secrets.Secret, error) {
	in, err := parsePath(path)
	if err != nil {
		return secrets.Secret{}, err
	}
	var out struct {
		SecretString *string `json:"SecretString"`
		SecretBinary []byte  `json:"SecretBinary"`
		VersionID    string  `json:"VersionId"`
	}
	if err := s.call(ctx, in, &out); err != nil {
		return secrets.Secret{}, fmt.Errorf("secrets aws: %s: %w", in.SecretID, err)
	}
	raw := out.SecretBinary
	if out.SecretString != nil {
		raw = []byte(*out.SecretString)
	}
	value := string(raw)
	if key != "" {
		if value, err = secrets.JSONField(raw, key); err != nil {
			return secrets.Secret{}, fmt.Errorf("secrets aws: %s: %w", in.SecretID, err)
		}
	}
	return secrets.Secret{Value: value, Version: out.VersionID}, nil
}

// getSecretValue is the request body.
type getSecretValue struct {
	SecretID     string `json:"SecretId"`
	VersionID    string `json:"VersionId,omitempty"`
	VersionStage string `json:"VersionStage,omitempty"`
}

func parsePath(path string) (getSecretValue, error) {
	id, query, _ := strings.Cut(path, "?")
	if id == "" {
		return getSecretValue{}, errors.New("secrets aws: path needs a secret name or ARN")
	}
	q, err := url.ParseQuery(query)
	if err != nil {
		return getSecretValue{}, fmt.Errorf("secrets aws: path %q: %w", path, err)
	}
	in := getSecretValue{SecretID: id, VersionID: q.Get("versionId"), VersionStage: q.Get("versionStage")}
	for k := range q {
		if k != "versionId" && k != "versionStage" {
			return getSecretValue{}, fmt.Errorf("secrets aws: path %q: unknown parameter %q (versionStage or versionId)", path, k)
		}
	}
	if in.VersionID != "" && in.VersionStage != "" {
		return getSecretValue{}, fmt.Errorf("secrets aws: path %q: set versionStage or versionId, not both", path)
	}
	return in, nil
}

// call sends GetSecretValue; when AWS refuses the credentials themselves
// (expired or revoked), they are fetched again and the call is sent once
// more.
func (s *Store) call(ctx context.Context, in getSecretValue, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	for attempt := 0; ; attempt++ {
		err := s.send(ctx, body, out)
		var ae *apiError
		if attempt == 0 && errors.As(err, &ae) && ae.credentialsRefused() {
			s.creds.Expire()
			continue
		}
		return err
	}
}

func (s *Store) send(ctx context.Context, body []byte, out any) error {
	creds, err := s.credentials(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint.JoinPath("/").String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	sum := sha256.Sum256(body)
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", target)
	req.Header.Set("X-Amz-Content-Sha256", hex.EncodeToString(sum[:]))
	req = signer.SignV4WithServiceType(*req, creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken, s.region, service)
	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("GetSecretValue: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return newAPIError(resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("decode response: not GetSecretValue's JSON") // the body holds the secret: not quoted
	}
	return nil
}

// apiError is a non-2xx answer: AWS JSON protocol errors carry their type
// in __type, as "ResourceNotFoundException" or "<namespace>#<name>".
type apiError struct {
	status  int
	code    string
	message string
}

func newAPIError(status int, raw []byte) *apiError {
	var e struct {
		Type     string `json:"__type"`
		Message  string `json:"message"`
		MessageU string `json:"Message"`
	}
	_ = json.Unmarshal(raw, &e)
	code := e.Type
	if i := strings.LastIndexByte(code, '#'); i >= 0 {
		code = code[i+1:]
	}
	return &apiError{status: status, code: code, message: firstSet(e.Message, e.MessageU)}
}

func (e *apiError) Error() string {
	msg := fmt.Sprintf("HTTP %d", e.status)
	if e.code != "" {
		msg += " " + e.code
	}
	if e.message != "" {
		msg += ": " + e.message
	}
	return msg
}

// credentialsRefused is an answer about the caller's credentials rather
// than the secret.
func (e *apiError) credentialsRefused() bool {
	switch e.code {
	case "ExpiredTokenException", "InvalidClientTokenId", "UnrecognizedClientException", "InvalidSignatureException":
		return true
	}
	return false
}

func (e *apiError) Unwrap() error {
	switch {
	case e.code == "ResourceNotFoundException": // also an unknown versionStage or versionId
		return secrets.ErrNotFound
	case e.code == "AccessDeniedException" || e.credentialsRefused():
		return secrets.ErrForbidden
	}
	return nil
}
