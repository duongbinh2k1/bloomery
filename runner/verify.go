package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	validator "github.com/santhosh-tekuri/jsonschema/v6"
	"go.opentelemetry.io/otel/attribute"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// Standard checks, run in this order before any other required check
// (DESIGN §17.1). `contract` is implemented by the runner; the others run
// the project's verify command of the same name inside the sandbox.
const (
	checkBuild    = "build"
	checkTest     = "test"
	checkContract = "contract"
)

// Check statuses in verify-report.json.
const (
	statusPassed  = "passed"
	statusFailed  = "failed"
	statusSkipped = "skipped"
)

const (
	// VerifyReportPath is where the report is uploaded as an artifact. The
	// file is never written into the workspace, so it is never committed.
	VerifyReportPath = ".bloomery/verify-report.json"
	// VerifyReportArtifact is the report's artifact name.
	VerifyReportArtifact = "verify-report"
	// maxSummaryBytes caps the error summary sent back to the agent and the
	// output tail kept per check.
	maxSummaryBytes = 8 << 10
	maxCheckTail    = 2 << 10
)

// verifySpec is the JobSpec's verify section.
type verifySpec struct {
	Enabled        bool              `json:"enabled"`
	MaxFixRounds   int               `json:"maxFixRounds"`
	Checks         []string          `json:"checks"`
	Commands       map[string]string `json:"commands"`
	ProtectedPaths []string          `json:"protectedPaths"`
	// OnProtectedChange is "review" or "fail" (ADR 0040); ReviewRoles
	// approve the changes under review.
	OnProtectedChange string   `json:"onProtectedChange"`
	ReviewRoles       []string `json:"reviewRoles"`
	// Rules are the packs' check rules, mounted read-only (ADR 0050).
	Rules []ruleRef `json:"rules"`
	// FreshSandbox runs the checks once more on the task's commit in a
	// sandbox the agent never used; that run is the report (ADR 0051).
	FreshSandbox bool `json:"freshSandbox"`
	// Holdouts are checks the agent never sees, run on the task's commit
	// in a fresh sandbox (ADR 0058).
	Holdouts []holdoutRef `json:"holdouts"`
}

// review reports whether protected changes wait for approval instead of
// failing the task (ADR 0040).
func (v *verifySpec) review() bool {
	return v != nil && v.OnProtectedChange == protectedReview && len(v.ProtectedPaths) > 0
}

// produced is one `produces` entry with its contract (DESIGN §17.3).
type produced struct {
	Type   string `json:"type"`
	Path   string `json:"path"`
	Schema *struct {
		RequiredHeadings []string       `json:"requiredHeadings"`
		JSONSchema       map[string]any `json:"jsonSchema"`
	} `json:"schema"`
}

// checkResult is one check in verify-report.json.
type checkResult struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	DurationMs int64  `json:"durationMs"`
	ExitCode   int    `json:"exitCode,omitempty"`
	// Output is the tail of the check's output (or the contract problems).
	Output string `json:"output,omitempty"`
}

// verifyReport is verify-report.json.
type verifyReport struct {
	Result    string        `json:"result"` // passed | failed
	FixRounds int           `json:"fixRounds"`
	Checks    []checkResult `json:"checks"`
	// FreshSandbox is set when Checks ran on the commit in a sandbox the
	// agent never used (ADR 0051).
	FreshSandbox bool `json:"freshSandbox,omitempty"`
}

// checkOrder is build, test, contract, then the other required checks.
func (v *verifySpec) checkOrder() []string {
	order := []string{checkBuild, checkTest, checkContract}
	for _, c := range v.Checks {
		if !slices.Contains(order, c) {
			order = append(order, c)
		}
	}
	return order
}

// agentLoop runs the agent, then checks protected paths and runs the checks
// after every round, resuming the agent with the failure summary until the
// checks pass or maxFixRounds is spent (DESIGN §17.1).
func (x *execution) agentLoop(ctx context.Context, sb sandbox.Sandbox, h harness.Harness, v *verifySpec, req harness.RunRequest) (harness.RunResult, error) {
	if v == nil {
		v = &verifySpec{}
	}
	hctx, end := startSpan(ctx, "harness.run", attribute.String("bloomery.harness", h.Info().Name))
	res, err := h.Run(hctx, sb, req)
	end(err)
	usage := harness.Usage{}
	for round := 0; ; round++ {
		if err != nil {
			return res, fail("harness_failed", "%v", err)
		}
		usage = addUsage(usage, res.Usage)
		res.Usage = usage
		if res.ExitCode != 0 && res.BudgetExceeded { // ADR 0073
			return res, fail(errBudgetExceeded, "the model gateway refused a call: the task's budget is spent")
		}
		if res.ExitCode != 0 {
			return res, fail("harness_failed", "harness exited with %d", res.ExitCode)
		}
		if !v.review() {
			if err := x.checkProtected(ctx, v.ProtectedPaths); err != nil {
				return res, err
			}
		}
		if !v.Enabled {
			return res, nil
		}
		vctx, endV := startSpan(ctx, "verify.check", attribute.Int("bloomery.round", round))
		checks, cerr := x.observeChecks(vctx, sb, v)
		endV(cerr)
		if cerr != nil {
			return res, cerr
		}
		passed := !slices.ContainsFunc(checks, func(c checkResult) bool { return c.Status == statusFailed })
		x.report = &verifyReport{Result: statusFailed, FixRounds: round, Checks: checks}
		if passed {
			x.report.Result = statusPassed
			x.system(ctx, "verify passed after %d fix round(s)", round)
			return res, nil
		}
		if round >= v.MaxFixRounds {
			return res, fail("verify_failed", "checks still failing after %d fix round(s): %s", round, failedNames(checks))
		}
		if !h.Info().SupportsResume {
			return res, fail("verify_failed", "checks failed (%s) and harness %q cannot resume a session", failedNames(checks), h.Info().Name)
		}
		x.system(ctx, "verify failed (%s); fix round %d of %d", failedNames(checks), round+1, v.MaxFixRounds)
		next := req
		next.Prompt = failureSummary(checks)
		res, err = h.Resume(ctx, sb, res.SessionID, next)
	}
}

func addUsage(a, b harness.Usage) harness.Usage {
	return harness.Usage{InputTokens: a.InputTokens + b.InputTokens, OutputTokens: a.OutputTokens + b.OutputTokens, CostUSD: a.CostUSD + b.CostUSD}
}

func failedNames(checks []checkResult) string {
	var names []string
	for _, c := range checks {
		if c.Status == statusFailed {
			names = append(names, c.Name)
		}
	}
	return strings.Join(names, ", ")
}

// failureSummary is the message that resumes the agent: every failed check
// with its output tail, capped at maxSummaryBytes.
func failureSummary(checks []checkResult) string {
	var b strings.Builder
	b.WriteString("Verification failed. Fix the problems below; do not change the checks themselves.\n")
	for _, c := range checks {
		if c.Status != statusFailed {
			continue
		}
		fmt.Fprintf(&b, "\n## %s (exit %d)\n%s\n", c.Name, c.ExitCode, c.Output)
	}
	s := b.String()
	if len(s) > maxSummaryBytes {
		s = s[:maxSummaryBytes] + "\n[truncated]\n"
	}
	return s
}

// observeChecks runs the checks, then undoes what they wrote to the work
// tree (bytecode, coverage, build output): the commit holds the agent's
// work only, and a fix round starts from it.
func (x *execution) observeChecks(ctx context.Context, sb sandbox.Sandbox, v *verifySpec) ([]checkResult, error) {
	if x.workTree == nil {
		return x.runChecks(ctx, sb, v)
	}
	before, err := x.workTree.snapshot(ctx)
	if err != nil {
		return nil, fail("workspace_failed", "snapshot the work tree before the checks: %v", err)
	}
	checks, err := x.runChecks(ctx, sb, v)
	if err != nil {
		return nil, err
	}
	undone, err := x.workTree.restore(ctx, before)
	if err != nil {
		return nil, fail("workspace_failed", "undo what the checks wrote: %v", err)
	}
	if len(undone) > 0 {
		x.system(ctx, "the checks changed %d file(s), put back so they stay out of the commit: %s", len(undone), summarizePaths(undone))
	}
	x.checkedTree = before
	return checks, nil
}

// summarizePaths lists the first few paths and counts the rest.
func summarizePaths(paths []string) string {
	const shown = 5
	if len(paths) <= shown {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:shown], ", "), len(paths)-shown)
}

// runChecks runs every check in order; all of them run even after a failure
// so the agent sees every problem at once.
func (x *execution) runChecks(ctx context.Context, sb sandbox.Sandbox, v *verifySpec) ([]checkResult, error) {
	var out []checkResult
	for _, name := range v.checkOrder() {
		start := time.Now()
		var c checkResult
		if name == checkContract {
			c = x.contract(ctx, sb)
		} else {
			cmd, ok := v.Commands[name]
			switch {
			case ok && strings.TrimSpace(cmd) != "":
				r, err := x.command(ctx, sb, name, cmd)
				if err != nil {
					return nil, err
				}
				c = r
			case slices.Contains(v.Checks, name):
				return nil, fail("check_missing", "required check %q has no command in the project's verify.commands", name)
			default:
				c = checkResult{Name: name, Status: statusSkipped}
			}
		}
		c.DurationMs = time.Since(start).Milliseconds()
		x.system(ctx, "check %s: %s", c.Name, c.Status)
		out = append(out, c)
	}
	return out, nil
}

// command runs one check command; its output goes to the task log and the
// tail is kept for the report and the fix prompt.
func (x *execution) command(ctx context.Context, sb sandbox.Sandbox, name, cmd string) (checkResult, error) {
	tail := &tailBuffer{max: maxCheckTail}
	res, err := sb.Exec(ctx, sandbox.ExecRequest{
		Cmd:    []string{"sh", "-c", cmd},
		Env:    x.dataEnv,
		Stdout: io.MultiWriter(x.logs.stream("stdout"), tail),
		Stderr: io.MultiWriter(x.logs.stream("stderr"), tail),
	})
	if err != nil {
		return checkResult{}, fail("verify_failed", "check %s: %v", name, err)
	}
	c := checkResult{Name: name, Status: statusPassed, ExitCode: res.ExitCode}
	if res.ExitCode != 0 {
		c.Status, c.Output = statusFailed, tail.String()
	}
	return c, nil
}

// contract checks every declared artifact: it exists, has the required
// headings, and matches its JSON Schema (DESIGN §17.3). No LLM call.
func (x *execution) contract(ctx context.Context, sb sandbox.Sandbox) checkResult {
	if len(x.spec.Produces) == 0 {
		return checkResult{Name: checkContract, Status: statusSkipped}
	}
	var problems []string
	for _, p := range x.spec.Produces {
		problems = append(problems, checkArtifact(ctx, sb, p)...)
	}
	if len(problems) > 0 {
		return checkResult{Name: checkContract, Status: statusFailed, ExitCode: 1, Output: strings.Join(problems, "\n")}
	}
	return checkResult{Name: checkContract, Status: statusPassed}
}

func checkArtifact(ctx context.Context, sb sandbox.Sandbox, p produced) []string {
	files, err := sb.GetFiles(ctx, []string{path.Clean(p.Path)})
	if errors.Is(err, fs.ErrNotExist) {
		return []string{fmt.Sprintf("%s: declared artifact was not produced", p.Path)}
	}
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", p.Path, err)}
	}
	if p.Schema == nil {
		return nil
	}
	data := files[0].Data
	var problems []string
	if len(p.Schema.RequiredHeadings) > 0 {
		have := markdownHeadings(data)
		for _, h := range p.Schema.RequiredHeadings {
			if !have[strings.ToLower(strings.TrimSpace(h))] {
				problems = append(problems, fmt.Sprintf("%s: missing required heading %q", p.Path, h))
			}
		}
	}
	if p.Schema.JSONSchema != nil {
		if err := validateJSONSchema(p.Path, data, p.Schema.JSONSchema); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", p.Path, err))
		}
	}
	return problems
}

// markdownHeadings returns the ATX headings (lowercased) outside code fences.
func markdownHeadings(data []byte) map[string]bool {
	out := map[string]bool{}
	fence := false
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = !fence
			continue
		}
		if fence || !strings.HasPrefix(t, "#") {
			continue
		}
		h := strings.TrimLeft(t, "#")
		if len(t)-len(h) > 6 || (h != "" && h[0] != ' ' && h[0] != '\t') {
			continue
		}
		h = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(h), "#"))
		out[strings.ToLower(h)] = true
	}
	return out
}

// validateJSONSchema validates a JSON or YAML artifact (by extension).
func validateJSONSchema(name string, data []byte, schema map[string]any) error {
	switch strings.ToLower(path.Ext(name)) {
	case ".yaml", ".yml":
		var v any
		if err := yaml.Unmarshal(data, &v); err != nil {
			return fmt.Errorf("not valid YAML: %w", err)
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("YAML is not representable as JSON: %w", err)
		}
		data = raw
	}
	inst, err := validator.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("not valid JSON: %w", err)
	}
	rawSchema, err := json.Marshal(schema)
	if err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	doc, err := validator.UnmarshalJSON(bytes.NewReader(rawSchema))
	if err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	c := validator.NewCompiler()
	const url = "https://bloomery.dev/schemas/artifact.json"
	if err := c.AddResource(url, doc); err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	sch, err := c.Compile(url)
	if err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	if err := sch.Validate(inst); err != nil {
		return fmt.Errorf("does not match its JSON Schema: %w", err)
	}
	return nil
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	max int
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = t.buf[over:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.buf) }

// keepCheckedTree puts the work tree back to the tree the last checks ran
// on, once the agent's sandbox is gone: a process the agent left running
// may have written after the checks, and the commit must be what was
// checked (ADR 0077).
func (x *execution) keepCheckedTree(ctx context.Context, ws *workspace) error {
	if x.checkedTree == "" {
		return nil
	}
	undone, err := ws.restore(ctx, x.checkedTree)
	if err != nil {
		return fail("workspace_failed", "put back the checked work tree: %v", err)
	}
	if len(undone) > 0 {
		x.system(ctx, "%d file(s) changed after the checks ran, put back so they stay out of the commit: %s", len(undone), summarizePaths(undone))
	}
	return nil
}
