// Package sandbox defines the SandboxProvider plugin interface (DESIGN §13).
//
// A sandbox is untrusted: it runs the agent harness, builds and tests. It
// never holds signing keys, and its network is blocked except for the egress
// allowlist taken from the JobSpec.
package sandbox

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

// Isolation is how strongly a provider separates the sandbox from the host.
type Isolation string

// Isolation levels, weakest first (DESIGN §13.2).
const (
	IsolationProcess   Isolation = "process"
	IsolationContainer Isolation = "container"
	IsolationMicroVM   Isolation = "microvm"
)

// Rank orders isolation levels: process < container < microvm. Unknown
// levels rank 0, below everything.
func (i Isolation) Rank() int {
	switch i {
	case IsolationProcess:
		return 1
	case IsolationContainer:
		return 2
	case IsolationMicroVM:
		return 3
	}
	return 0
}

// AtLeast reports whether i satisfies a minimum isolation requirement. An
// empty requirement is always satisfied.
func (i Isolation) AtLeast(min Isolation) bool {
	return min == "" || i.Rank() >= min.Rank()
}

// Features are optional capabilities a provider advertises.
type Features struct {
	Snapshot bool `json:"snapshot"`
	Pause    bool `json:"pause"`
	// EgressControl is true when the provider enforces Spec.Egress. A
	// provider without it must not be used for jobs that need network
	// isolation (DESIGN §13.3).
	EgressControl bool `json:"egressControl"`
}

// ProviderInfo describes a provider.
type ProviderInfo struct {
	Name      string    `json:"name"`
	Isolation Isolation `json:"isolation"`
	Features  Features  `json:"features"`
}

// Provider creates sandboxes.
type Provider interface {
	Info() ProviderInfo
	Create(ctx context.Context, spec Spec) (Sandbox, error)
}

// Sandbox is one isolated environment. Paths given to its methods are paths
// inside the sandbox; relative paths are relative to Spec.Workdir. Callers
// should pass relative paths to commands: below `container` isolation there
// is no path namespace and commands see host paths.
type Sandbox interface {
	ID() string
	// Exec runs a command and streams its output to the request's writers.
	// A non-zero exit code is not an error.
	Exec(ctx context.Context, req ExecRequest) (ExecResult, error)
	PutFiles(ctx context.Context, files []File) error
	GetFiles(ctx context.Context, paths []string) ([]File, error)
	// Snapshot, Pause and Resume return ErrNotSupported unless the matching
	// feature is advertised.
	Snapshot(ctx context.Context) (SnapshotRef, error)
	Pause(ctx context.Context) error
	Resume(ctx context.Context) error
	// Destroy removes the sandbox and everything written inside it except
	// mounted host directories. It is safe to call more than once. At
	// IsolationContainer and above it stops every process the sandbox's
	// commands started, detached ones included, before it returns: nothing
	// writes to a mounted directory afterwards (ADR 0077).
	Destroy(ctx context.Context) error
}

// TemplateRef names the image a sandbox starts from (DESIGN §13.4).
type TemplateRef struct {
	Name   string `json:"name,omitempty"`
	Image  string `json:"image,omitempty"`
	Digest string `json:"digest,omitempty"`
}

// TemplateSpec is a SandboxTemplate to prepare (DESIGN §13.4).
type TemplateSpec struct {
	Name  string
	Image string
	// Setup runs once when the template is built, as the image's default
	// user, without the workspace: it installs dependencies, it must not
	// depend on repository files.
	Setup []string
}

// TemplateBuilder is implemented by providers that bake a template's setup
// into an image and cache it by a digest of the spec. Providers without it
// get the setup run inside every sandbox instead.
type TemplateBuilder interface {
	// BuildTemplate returns the ref to create sandboxes from, building it on
	// first use. Build output goes to log (may be nil).
	BuildTemplate(ctx context.Context, spec TemplateSpec, log io.Writer) (TemplateRef, error)
	// RemoveTemplate deletes what BuildTemplate built for ref (ADR 0081);
	// a later BuildTemplate builds it again. It leaves an image it did not
	// build, such as a template's base image, and succeeds when there is
	// nothing to delete. It never breaks an existing sandbox: it fails
	// while one still needs the image.
	RemoveTemplate(ctx context.Context, ref TemplateRef) error
}

// Service is a helper container attached to a sandbox, such as a seeded
// database (DESIGN §14). It shares the sandbox's private network and no
// other, and is removed with the sandbox.
type Service struct {
	// Name is the host name the sandbox reaches the service by.
	Name  string
	Image string
	Env   map[string]string
	// Files are placed in the service before it starts (for example
	// fixtures in an image's init directory). Paths are absolute.
	Files []File
	// Port is where the service listens; Attach returns once it accepts
	// connections there.
	Port int
}

// Attacher is implemented by sandboxes that can run services next to them.
type Attacher interface {
	// Attach starts svc and waits until it listens on svc.Port.
	Attach(ctx context.Context, svc Service) error
	// Detach removes a service started by Attach.
	Detach(ctx context.Context, name string) error
}

// StdioService is a helper container whose stdin and stdout the caller
// holds, such as a stdio MCP server the runner's gateway fronts (ADR
// 0076). It has no mounts and no files by design: a helper never sees a
// host path. It is not on the sandbox's network: the sandbox cannot reach
// it except through the caller.
type StdioService struct {
	// Name is unique among a sandbox's helpers.
	Name string
	// Image is pinned by digest (<repo>[:tag]@sha256:<hex>).
	Image string
	// Command replaces the image's default arguments; empty keeps them.
	Command []string
	// Env may hold credentials; providers must not put it on a command
	// line or in logs.
	Env map[string]string
	// Egress is the helper's own allowlist; empty: no network.
	Egress EgressPolicy
}

// StdioAttacher is implemented by sandboxes that can run StdioServices
// next to them. A provider without it cannot serve MCP servers run as
// images; the runner fails such tasks as unsupported.
type StdioAttacher interface {
	// AttachStdio starts svc and returns its stdin (Write) and stdout
	// (Read). Close stops it; Destroy of the sandbox stops it too.
	AttachStdio(ctx context.Context, svc StdioService) (io.ReadWriteCloser, error)
}

// EgressPolicy is a host:port allowlist. Empty blocks everything.
type EgressPolicy struct {
	Allow []string `json:"allow,omitempty"`
}

// Mount exposes a host directory inside the sandbox: the workspace, a
// pack's check rules or a cache, never a directory holding keys or
// credentials.
type Mount struct {
	Source string `json:"source"` // host path
	Target string `json:"target"` // path inside the sandbox
	// ReadOnly mounts must not be writable from the sandbox. A provider
	// that cannot enforce it fails Create with ErrNotSupported (ADR 0050).
	ReadOnly bool `json:"readOnly,omitempty"`
}

// Spec describes a sandbox to create.
type Spec struct {
	Template TemplateRef
	CPU      int
	MemoryMB int
	DiskMB   int
	Egress   EgressPolicy
	Env      map[string]string
	Mounts   []Mount
	// Workdir is where commands start and relative paths resolve, usually
	// the workspace mount's target.
	Workdir string
	// Timeout bounds the sandbox's life; zero means no limit beyond the
	// caller's context.
	Timeout time.Duration
}

// ExecRequest is one command.
type ExecRequest struct {
	Cmd     []string
	Dir     string // inside the sandbox; empty means Spec.Workdir
	Env     map[string]string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Timeout time.Duration
}

// ExecResult is the outcome of a command that ran.
type ExecResult struct {
	ExitCode int
	Duration time.Duration
	// TimedOut is true when the command was killed because of
	// ExecRequest.Timeout.
	TimedOut bool
}

// File is a file to put into or read out of a sandbox.
type File struct {
	Path string
	Mode fs.FileMode
	Data []byte
}

// SnapshotRef identifies a sandbox snapshot.
type SnapshotRef struct {
	ID string
}

// ErrNotSupported is returned by optional operations a provider lacks.
var ErrNotSupported = errors.New("sandbox: operation not supported")

// Builtins is the registry of builtin providers.
var Builtins = plugin.NewRegistry[Provider]("sandbox")
