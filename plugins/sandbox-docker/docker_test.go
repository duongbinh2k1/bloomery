package sandboxdocker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

func TestRunArgsHardening(t *testing.T) {
	p := New(Config{User: "1000:1000", Runtime: "runsc", SeccompProfile: "/etc/seccomp.json"})
	b := &box{id: "abc", name: "bloomery-abc", workdir: "/workspace"}
	args, err := p.runArgs(b, sandbox.Spec{
		Template: sandbox.TemplateRef{Image: "python:3.12", Digest: "sha256:deadbeef"},
		CPU:      2, MemoryMB: 1024,
		Mounts: []sandbox.Mount{{Source: "/host/ws", Target: "/workspace"}, {Source: "/host/cache", Target: "/cache", ReadOnly: true}},
	}, "none")
	require.NoError(t, err)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--read-only", "--cap-drop ALL", "--security-opt no-new-privileges", "--user 1000:1000", "--network none",
		"--init", "--pids-limit 512", "--memory 1024m", "--memory-swap 1024m", "--cpus 2", "--runtime runsc",
		"--security-opt seccomp=/etc/seccomp.json", "-w /workspace", "-e HOME=/home/sandbox",
		"--mount type=bind,src=/host/ws,dst=/workspace", "--mount type=bind,src=/host/cache,dst=/cache,readonly",
		"--label dev.bloomery.sandbox=abc", "--entrypoint  python@sha256:deadbeef tail -f /dev/null",
	} {
		require.Contains(t, joined, want)
	}
	require.NotContains(t, joined, "--privileged")

	_, err = p.runArgs(b, sandbox.Spec{Mounts: []sandbox.Mount{{Source: "/a,b", Target: "/x"}}}, "none")
	require.ErrorContains(t, err, "unsupported mount")
	args, err = p.runArgs(b, sandbox.Spec{}, "none")
	require.NoError(t, err)
	require.Contains(t, strings.Join(args, " "), DefaultImage)
}

func TestEnvFile(t *testing.T) {
	flag, cleanup, err := envFile(map[string]string{"B": "2", "A": "x=y"})
	require.NoError(t, err)
	data, err := os.ReadFile(flag[1])
	require.NoError(t, err)
	require.Equal(t, "A=x=y\nB=2\n", string(data))
	st, err := os.Stat(flag[1])
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	cleanup()
	_, err = os.Stat(flag[1])
	require.ErrorIs(t, err, os.ErrNotExist)

	_, _, err = envFile(map[string]string{"K": "line1\nline2"})
	require.ErrorContains(t, err, "cannot be passed")
	flag, _, err = envFile(nil)
	require.NoError(t, err)
	require.Empty(t, flag)
}

func TestEgressNeedsNetworker(t *testing.T) {
	p := New(Config{Binary: "sh"}) // any binary: Create fails before running it
	p.net = nil                    // on Linux New defaults the proxy to this test binary
	_, err := p.Create(t.Context(), sandbox.Spec{Egress: sandbox.EgressPolicy{Allow: []string{"example.com:443"}}})
	require.ErrorContains(t, err, "no egress proxy is configured")
	require.Equal(t, sandbox.IsolationContainer, p.Info().Isolation)
	require.True(t, p.Info().Features.EgressControl)
}

func TestDefaultUserIsNotRoot(t *testing.T) {
	require.NotEqual(t, "0:0", defaultUser())
	require.False(t, strings.HasPrefix(defaultUser(), "0:"))
}

func TestTemplateKeyAndContainerfile(t *testing.T) {
	a := sandbox.TemplateSpec{Name: "py", Image: "python:3.12", Setup: []string{"pip install -U pip", `echo "a b" > /x`}}
	b := a
	b.Setup = []string{`echo "a b" > /x`, "pip install -U pip"}
	require.NotEqual(t, TemplateKey(a), TemplateKey(b), "step order matters")
	c := a
	c.Name = "other"
	require.Equal(t, TemplateKey(a), TemplateKey(c), "the name is not part of the cache key")

	f, err := Containerfile(a)
	require.NoError(t, err)
	require.Equal(t, "FROM python:3.12\nRUN [\"sh\",\"-c\",\"pip install -U pip\"]\nRUN [\"sh\",\"-c\",\"echo \\\"a b\\\" \\u003e /x\"]\n", f)

	ref, err := New(Config{}).BuildTemplate(t.Context(), sandbox.TemplateSpec{Name: "plain", Image: "alpine:3"}, nil)
	require.NoError(t, err)
	require.Equal(t, sandbox.TemplateRef{Name: "plain", Image: "alpine:3"}, ref, "no setup: the base image as is")
}

func TestEgressProxyBinaryIsAbsolute(t *testing.T) {
	t.Chdir(t.TempDir())
	wd, err := os.Getwd()
	require.NoError(t, err)
	p := New(Config{EgressProxyBinary: "bin/bloomery-linux"})
	require.Equal(t, filepath.Join(wd, "bin", "bloomery-linux"), p.cfg.EgressProxyBinary,
		"a relative path is resolved against the runner's working directory, since docker mounts only absolute paths")
	p = New(Config{EgressProxyBinary: "/opt/bloomery"})
	require.Equal(t, "/opt/bloomery", p.cfg.EgressProxyBinary)
}
