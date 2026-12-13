package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/mcp"
)

// pinImageRe matches an image pinned by digest, as McpServer admission
// requires (ADR 0076).
var pinImageRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*[a-z0-9](:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[a-f0-9]{64}$`)

// listImageTools runs a stdio MCP server from image with docker or podman,
// without network, and lists its tools. Variables of envFrom (NAME=ENV)
// pass by name, so no value appears on a command line.
func listImageTools(ctx context.Context, image string, args, envFrom []string) ([]mcp.Tool, error) {
	if !pinImageRe.MatchString(image) {
		return nil, fmt.Errorf("--image %q must be pinned by digest: <repo>[:tag]@sha256:<64 hex>", image)
	}
	run := []string{"run", "-i", "--rm", "--network", "none", "--read-only", "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges", "--tmpfs", "/tmp"}
	env := os.Environ()
	for _, ef := range envFrom {
		name, from, ok := strings.Cut(ef, "=")
		if !ok || name == "" || from == "" {
			return nil, fmt.Errorf("--env-from %q: want NAME=ENV", ef)
		}
		v := os.Getenv(from)
		if v == "" {
			return nil, fmt.Errorf("--env-from %s: $%s is not set", name, from)
		}
		env = append(env, name+"="+v)
		run = append(run, "-e", name)
	}
	bin, err := exec.LookPath("docker")
	if err != nil {
		if bin, err = exec.LookPath("podman"); err != nil {
			return nil, errors.New("--image needs docker or podman on PATH")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append(append(run, image), args...)...) //nolint:gosec // the user's own image and arguments
	cmd.Env = env
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", bin, err)
	}
	tools, err := mcp.ListToolsStdio(ctx, pipeRW{Reader: stdout, w: stdin})
	_ = stdin.Close()
	_ = cmd.Wait()
	if err != nil {
		return nil, fmt.Errorf("list tools of %s: %w", image, err)
	}
	return tools, nil
}

// pipeRW joins a process's stdout and stdin.
type pipeRW struct {
	io.Reader
	w io.WriteCloser
}

func (p pipeRW) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p pipeRW) Close() error                { return p.w.Close() }
