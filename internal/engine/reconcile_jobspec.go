package engine

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/duongbinh2k1/bloomery/internal/expr"
	"github.com/duongbinh2k1/bloomery/internal/policy"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// DefaultTaskMinutes applies when no policy sets task.timeoutMinutes.
const DefaultTaskMinutes = 30

// job is a task's JobSpec (DESIGN §12.3) plus what a runner must offer.
type job struct {
	spec         map[string]any
	reqHarness   string
	reqIsolation int
	place        placement
	budget       budget
}

// jobSpec builds the JobSpec for an agent, script or action node from the
// frozen snapshot (ADR 0012). The effective policy is computed here with the
// Node layer added (DESIGN §10.3). The task id is added by Apply and
// credentials at lease time.
func (b *builder) jobSpec(n Node, spec api.Node, attempt int) (job, *Error) {
	eff, perr := b.nodePolicy(n, spec)
	if perr != nil {
		return job{}, perr
	}
	pv := policyView(eff.Values)
	repo := b.snap.Repo
	j := job{spec: map[string]any{
		"runId":   b.st.Run.ID,
		"nodeKey": n.Key,
		"visit":   int64(n.Visit),
		"attempt": int64(attempt),
		"kind":    taskKind(spec.Type),
		"policy":  eff.Values,
		"repo": map[string]any{
			"provider": repo.Provider, "url": repo.URL, "defaultBranch": repo.DefaultBranch,
			"baseCommit": b.snap.BaseCommit, "baseRef": b.st.Run.Branch, "pushRef": b.st.Run.Branch,
			"onBaseMoved": b.onBaseMoved(),
		},
		"timeouts": map[string]any{"taskMinutes": pv.int("task.timeoutMinutes", DefaultTaskMinutes)},
		"evidence": map[string]any{"required": pv.bool("evidence.required")},
	}}
	vars := b.vars(n)
	env := b.r.nodeEnv
	if n.Child() {
		// A foreach child starts from the run branch and pushes its own (DESIGN §18.1).
		j.spec["repo"].(map[string]any)["pushRef"] = ChildBranch(b.st.Run.Branch, n.Key, n.Visit, *n.ItemIndex)
		j.spec["itemIndex"] = int64(*n.ItemIndex)
		env = b.r.foreachEnv
	}
	b.tmplEnv = env
	defer func() { b.tmplEnv = nil }()
	switch spec.Type {
	case api.NodeAgent:
		prompt, untrusted, e := b.renderPrompt(spec.Prompt, vars)
		if e != nil {
			return job{}, e
		}
		agent, harness, e := b.agentSection(spec, pv, prompt)
		if e != nil {
			return job{}, e
		}
		if untrusted {
			agent["untrustedInput"] = true
		}
		j.spec["agent"] = agent
		j.reqHarness = harness
		if k, e := b.knowledgeSection(spec.Context, vars, pv); e != nil {
			return job{}, e
		} else if k != nil {
			j.spec["knowledge"] = k
		}
		if l := lessonsSection(spec.Lessons); l != nil {
			j.spec["lessons"] = l
		}
		j.budget = b.budgetFor(n, pv)
		if j.budget.Capped {
			j.spec["budget"] = map[string]any{"maxUsd": math.Round(max(j.budget.RemainingUSD, 0)*1e6) / 1e6}
		}
		j.spec["verify"] = b.verifySection(spec, pv)
		if e := b.workspaceSections(j, spec, pv); e != nil {
			return job{}, e
		}
	case api.NodeScript:
		if e := b.checkScript(spec.Run); e != nil {
			return job{}, e
		}
		run, e := b.render(spec.Run, vars)
		if e != nil {
			return job{}, e
		}
		j.spec["script"] = map[string]any{"run": run}
		if e := b.workspaceSections(j, spec, pv); e != nil {
			return job{}, e
		}
	case api.NodeAction:
		with, e := b.renderValue(spec.With, vars)
		if e != nil {
			return job{}, e
		}
		withMap, _ := with.(map[string]any)
		j.spec["action"] = map[string]any{"name": spec.Action, "with": orEmpty(withMap)}
	}
	j.reqIsolation = requiredIsolation(j.spec)
	if spec.Type == api.NodeAgent || spec.Type == api.NodeScript {
		p, e := b.placement(spec, pv)
		if e != nil {
			return job{}, e
		}
		j.place = p
		j.spec["runner"] = p.section()
	}
	return j, nil
}

// onBaseMoved is the workflow's spec.onBaseMoved, ignore by default.
func (b *builder) onBaseMoved() string {
	if b.snap.Spec.OnBaseMoved == "" {
		return api.BaseMovedIgnore
	}
	return b.snap.Spec.OnBaseMoved
}

func policyErr(format string, a ...any) *Error {
	return &Error{Code: ErrCodeNodeFailed, Message: fmt.Sprintf(format, a...)}
}

// allowList is one profile list checked against one policy allow list.
type allowList struct {
	field, what string
	want        []string
}

// skillRefs is the JobSpec's skills: name and the digest frozen in the
// snapshot. Runs started before ADR 0025 have no digests; their skills are
// passed by name only, as before.
func (b *builder) skillRefs(names []string) []any {
	out := make([]any, 0, len(names))
	for _, n := range names {
		ref := map[string]any{"name": n}
		if d := b.snap.Skills[n].Digest; d != "" {
			ref["digest"] = d
		}
		if s := b.snap.Skills[n].Source; s != "" {
			ref["source"] = s // ADR 0076
		}
		out = append(out, ref)
	}
	return out
}

// mcpRefs is the JobSpec's mcpServers: what the runner needs to reach each
// server (frozen in the snapshot). Runs started before ADR 0025 step C
// have names only.
func (b *builder) mcpRefs(names []string) []any {
	out := make([]any, 0, len(names))
	for _, n := range names {
		ref := map[string]any{"name": n}
		if s, ok := b.snap.McpServers[n]; ok {
			// Digest fails only to encode the spec, which a spec decoded
			// from the snapshot cannot; the runner then records no digest.
			if d, err := s.Digest(); err == nil {
				ref["digest"] = d
			}
			ref["transport"] = s.Transport
			if s.URL != "" {
				ref["url"] = s.URL
			}
			if len(s.Command) > 0 {
				ref["command"] = toAny(s.Command)
			}
			if s.Image != "" { // ADR 0076
				ref["image"] = s.Image
				if len(s.Env) > 0 {
					env := make(map[string]any, len(s.Env))
					for k, v := range s.Env {
						env[k] = v
					}
					ref["env"] = env
				}
				if len(s.Egress) > 0 {
					ref["egress"] = toAny(s.Egress)
				}
			}
			if len(s.ToolPins) > 0 {
				pins := make(map[string]any, len(s.ToolPins))
				for k, v := range s.ToolPins {
					pins[k] = v
				}
				ref["toolPins"] = pins
			}
		}
		out = append(out, ref)
	}
	return out
}

// DefaultMaxActiveSkills caps the skills of one agent when no policy sets
// skills.maxActive: recall drops as skills pile up (ADR 0025).
const DefaultMaxActiveSkills = 20

// checkSkills applies skills.required, skills.maxActive and
// skills.maxRiskTier to the profile's skills (ADR 0025).
func (b *builder) checkSkills(agent string, skills []string, pv policyView) *Error {
	if req, set := pv.list("skills.required"); set {
		for _, r := range req {
			if !slices.Contains(skills, r) {
				return policyErr("policy: agent profile %q does not load skill %q required by skills.required", agent, r)
			}
		}
	}
	if limit := pv.int("skills.maxActive", DefaultMaxActiveSkills); int64(len(skills)) > limit {
		return policyErr("policy: agent profile %q loads %d skills, more than skills.maxActive %d", agent, len(skills), limit)
	}
	if limit, set := pv.intSet("skills.maxRiskTier"); set {
		for _, n := range skills {
			if t := b.snap.Skills[n].RiskTier; int64(t) > limit {
				return policyErr("policy: skill %q of agent profile %q has risk tier %d, above skills.maxRiskTier %d", n, agent, t, limit)
			}
		}
	}
	return nil
}

// agentSection meets the frozen AgentProfile with the effective policy
// (ADR 0012) and returns the JobSpec `agent` section and the harness.
func (b *builder) agentSection(spec api.Node, pv policyView, prompt string) (map[string]any, string, *Error) {
	prof, ok := b.snap.AgentProfiles[spec.Agent]
	if !ok {
		return nil, "", policyErr("agent profile %q is not in the run snapshot", spec.Agent)
	}
	if allowed, set := pv.list("agent.allowedHarnesses"); set && !slices.Contains(allowed, prof.Harness) {
		return nil, "", policyErr("policy: harness %q of agent profile %q is not in agent.allowedHarnesses %v", prof.Harness, spec.Agent, allowed)
	}
	if allowed, set := pv.list("models.allowed"); set && prof.Model != "" && !slices.Contains(allowed, prof.Model) {
		return nil, "", policyErr("policy: model %q of agent profile %q is not in models.allowed %v", prof.Model, spec.Agent, allowed)
	}
	for _, c := range []allowList{
		{"mcp.allowedServers", "MCP server", prof.McpServers},
		{"skills.allowed", "skill", prof.Skills},
	} {
		allowed, set := pv.list(c.field)
		if !set {
			continue
		}
		for _, w := range c.want {
			if !slices.Contains(allowed, w) {
				return nil, "", policyErr("policy: %s %q of agent profile %q is not in %s %v", c.what, w, spec.Agent, c.field, allowed)
			}
		}
	}
	if err := b.checkSkills(spec.Agent, prof.Skills, pv); err != nil {
		return nil, "", err
	}
	tools := nonNil(prof.AllowedTools)
	if allowed, set := pv.list("agent.allowedTools"); set {
		if len(prof.AllowedTools) == 0 {
			tools = allowed
		} else {
			tools = intersect(prof.AllowedTools, allowed)
		}
	}
	maxTurns := int64(prof.MaxTurns)
	if limit, set := pv.intSet("agent.maxTurns"); set && (maxTurns == 0 || limit < maxTurns) {
		maxTurns = limit
	}
	return map[string]any{
		"profile": spec.Agent, "harness": prof.Harness, "model": prof.Model, "maxTurns": maxTurns,
		"allowedTools": toAny(tools), "skills": b.skillRefs(prof.Skills), "mcpServers": b.mcpRefs(prof.McpServers),
		"prompt": prompt,
	}, prof.Harness, nil
}

// lessonsSection tells the runner the agent may propose lessons, how many
// and for which scopes (ADR 0026); nil when the node does not allow it.
func lessonsSection(l *api.NodeLessons) map[string]any {
	if l == nil {
		return nil
	}
	n := l.Max
	if n == 0 {
		n = api.DefaultNodeLessons
	}
	targets := l.AppliesTo
	if len(targets) == 0 {
		targets = []string{api.LessonProject}
	}
	return map[string]any{"max": int64(n), "appliesTo": toAny(targets)}
}

// knowledgeSection renders the node's knowledge queries (ADR 0026), after
// an all query over policy knowledge.required (ADR 0052). The runner
// resolves them when the task starts, with the run's principal and the
// policy frozen here; a source the policy already excludes fails the node
// now. Nodes without queries get no section, so their JobSpec is
// unchanged.
func (b *builder) knowledgeSection(c *api.NodeContext, vars expr.Vars, pv policyView) (map[string]any, *Error) {
	required, _ := pv.list("knowledge.required")
	if c == nil {
		c = &api.NodeContext{}
	}
	if len(required) > 0 {
		c = &api.NodeContext{KnowledgeSearch: c.KnowledgeSearch,
			Knowledge: append([]api.KnowledgeQuery{{All: true, Sources: required}}, c.Knowledge...)}
	}
	if len(c.Knowledge) == 0 && c.KnowledgeSearch == nil {
		return nil, nil
	}
	allowed, limited := pv.list("knowledge.allowedSources")
	checkSources := func(sources []string) *Error {
		for _, src := range sources {
			if limited && !slices.Contains(allowed, src) {
				return policyErr("policy: knowledge source %q is not in knowledge.allowedSources %v", src, allowed)
			}
		}
		return nil
	}
	section := map[string]any{}
	if s := c.KnowledgeSearch; s != nil {
		if pv.bool("knowledge.requirePinned") {
			return nil, policyErr("policy: knowledge.requirePinned forbids context.knowledgeSearch; pin queries in context.knowledge instead")
		}
		if e := checkSources(s.Sources); e != nil {
			return nil, e
		}
		calls := s.MaxCalls
		if calls == 0 {
			calls = api.DefaultKnowledgeCalls
		}
		section["search"] = map[string]any{"sources": toAny(nonNil(s.Sources)), "maxCalls": int64(calls)}
	}
	if len(c.Knowledge) == 0 {
		return section, nil
	}
	queries := make([]any, 0, len(c.Knowledge))
	for i, q := range c.Knowledge {
		if e := checkSources(q.Sources); e != nil {
			return nil, e
		}
		if q.All {
			queries = append(queries, map[string]any{"all": true, "sources": toAny(q.Sources)})
			continue
		}
		text, e := b.render(q.Query, vars)
		if e != nil {
			return nil, e
		}
		text = strings.TrimSpace(text)
		switch {
		case text == "":
			return nil, &Error{Code: ErrCodeExpression, Message: fmt.Sprintf("context.knowledge[%d].query is empty after rendering", i)}
		case len(text) > api.MaxKnowledgeQueryBytes:
			return nil, &Error{Code: ErrCodeExpression, Message: fmt.Sprintf("context.knowledge[%d].query is longer than %d bytes after rendering", i, api.MaxKnowledgeQueryBytes)}
		}
		k := q.K
		if k == 0 {
			k = api.DefaultKnowledgePassages
		}
		queries = append(queries, map[string]any{"query": text, "sources": toAny(nonNil(q.Sources)), "k": int64(k)})
	}
	section["queries"] = queries
	return section, nil
}

func (b *builder) verifySection(spec api.Node, pv policyView) map[string]any {
	protected := []string{}
	if b.snap.Verify != nil {
		protected = nonNil(b.snap.Verify.ProtectedPaths)
	}
	fromPolicy, _ := pv.list("verify.protectedPaths")
	mode, roles := protectedChange(pv)
	section := b.checksSection(pv)
	section["enabled"] = spec.Verify || pv.bool("verify.required")
	// Hidden checks run on the agent's commit in a sandbox created after
	// the agent's is gone (ADR 0058); integrate tasks do not run them.
	if len(b.snap.Holdouts) > 0 {
		holdouts := []any{}
		for _, pack := range slices.Sorted(maps.Keys(b.snap.Holdouts)) {
			h := b.snap.Holdouts[pack]
			holdouts = append(holdouts, map[string]any{"pack": pack, "digest": h.Digest, "run": h.Run})
		}
		section["holdouts"] = holdouts
	}
	section["maxFixRounds"] = pv.int("verify.maxFixRounds", 0)
	// Checked after every agent round, whether or not verify is enabled.
	section["protectedPaths"] = toAny(unionSorted(protected, fromPolicy))
	section["onProtectedChange"] = mode
	section["reviewRoles"] = toAny(roles)
	return section
}

// checksSection is the checks a verify runs: the required checks with the
// project's commands.
func (b *builder) checksSection(pv policyView) map[string]any {
	commands := map[string]any{}
	if b.snap.Verify != nil {
		for k, v := range b.snap.Verify.Commands {
			commands[k] = v
		}
	}
	checks, _ := pv.list("verify.requiredChecks")
	section := map[string]any{"checks": toAny(nonNil(checks)), "commands": commands}
	// The report comes from a sandbox the agent never used (ADR 0051).
	if pv.bool("verify.freshSandbox") {
		section["freshSandbox"] = true
	}
	// The packs' rule files, mounted read-only for the checks (ADR 0050).
	if len(b.snap.CheckRules) > 0 {
		rules := []any{}
		for _, pack := range slices.Sorted(maps.Keys(b.snap.CheckRules)) {
			rules = append(rules, map[string]any{"pack": pack, "digest": b.snap.CheckRules[pack]})
		}
		section["rules"] = rules
	}
	return section
}

// protectedChange is what touching a protected path does (ADR 0040):
// review by every listed role, or fail. Review with no role to approve
// fails closed.
func protectedChange(pv policyView) (mode string, roles []string) {
	roles, _ = pv.list("verify.protectedReviewRoles")
	if m, _ := pv.str("verify.onProtectedChange"); m == ProtectedChangeReview && len(roles) > 0 {
		return ProtectedChangeReview, unionSorted(roles)
	}
	return ProtectedChangeFail, []string{}
}

// unionSorted merges string lists without duplicates, in order.
func unionSorted(lists ...[]string) []string {
	out := []string{}
	for _, l := range lists {
		for _, s := range l {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	slices.Sort(out)
	return out
}

// workspaceSections adds sandbox, dataPlan and produces for nodes that run
// in a sandbox.
func (b *builder) workspaceSections(j job, spec api.Node, pv policyView) *Error {
	sbx := map[string]any{"template": ""}
	minIso, _ := pv.str("sandbox.minIsolation")
	tmpl, ok := b.snap.SandboxTemplates[spec.Sandbox]
	switch {
	case spec.Sandbox == "" || !ok && spec.SandboxOptional:
		// No template, or an optional one the project does not define: the
		// runner's default sandbox (ADR 0079).
	case !ok:
		return policyErr("sandbox template %q is not in the run snapshot", spec.Sandbox)
	default:
		sbx["template"] = spec.Sandbox
		sbx["image"], sbx["setup"], sbx["caches"] = tmpl.Image, toAny(nonNil(tmpl.Setup)), toAny(nonNil(tmpl.Caches))
		sbx["cpu"], sbx["memoryMB"], sbx["diskMB"] = int64(tmpl.CPU), int64(tmpl.MemoryMB), int64(tmpl.DiskMB)
		if sandbox.Isolation(tmpl.Isolation).Rank() > sandbox.Isolation(minIso).Rank() {
			minIso = tmpl.Isolation
		}
	}
	if minIso == "" {
		minIso = string(sandbox.IsolationProcess)
	}
	egress, _ := pv.list("sandbox.egressAllow")
	sbx["minIsolation"], sbx["egressAllow"] = minIso, toAny(nonNil(egress))
	j.spec["sandbox"] = sbx
	// The runner scans the change for secrets before pushing it, skipping
	// these paths (ADR 0032), and the checkout before an agent starts,
	// warning unless policy says otherwise (ADR 0054).
	secretAllow := []string{}
	if b.snap.Verify != nil {
		secretAllow = nonNil(b.snap.Verify.SecretAllow)
	}
	scan := map[string]any{"secretAllow": toAny(secretAllow)}
	if mode, ok := pv.str("scan.onBaseSecret"); ok {
		scan["onBaseSecret"] = mode
	}
	j.spec["scan"] = scan

	data := map[string]any{"mode": "none"}
	if spec.DataPlan != "" {
		dp, ok := b.snap.DataPlans[spec.DataPlan]
		if !ok {
			return policyErr("data plan %q is not in the run snapshot", spec.DataPlan)
		}
		data = map[string]any{"name": spec.DataPlan, "mode": dp.Mode}
		if dp.Seed != nil {
			env := map[string]any{}
			for k, v := range dp.Seed.Env {
				env[k] = v
			}
			data["seed"] = map[string]any{"image": dp.Seed.Image, "fixtures": toAny(nonNil(dp.Seed.Fixtures)),
				"env": env, "port": int64(dp.Seed.Port)}
		}
	}
	j.spec["dataPlan"] = data
	j.spec["produces"] = b.produces(spec.Produces)
	if spec.OutputsSchema != nil {
		j.spec["outputsSchema"] = spec.OutputsSchema
	}
	return nil
}

// policyView reads typed values from a flat effective-policy map.
type policyView map[string]any

func (p policyView) list(key string) ([]string, bool) {
	switch t := p[key].(type) {
	case []string:
		return t, true
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out, true
	}
	return nil, false
}

func (p policyView) intSet(key string) (int64, bool) {
	switch t := p[key].(type) {
	case int:
		return int64(t), true
	case int64:
		return t, true
	case float64:
		return int64(t), true
	}
	return 0, false
}

func (p policyView) int(key string, def int64) int64 {
	if v, ok := p.intSet(key); ok {
		return v
	}
	return def
}

func (p policyView) number(key string) (float64, bool) {
	switch t := p[key].(type) {
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case float64:
		return t, true
	}
	return 0, false
}

func (p policyView) bool(key string) bool {
	v, _ := p[key].(bool)
	return v
}

func (p policyView) str(key string) (string, bool) {
	v, ok := p[key].(string)
	return v, ok
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func intersect(a, b []string) []string {
	out := []string{}
	for _, x := range a {
		if slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// parse compiles a template in the node's expression environment.
func (b *builder) parse(tmpl string) (*expr.Template, *Error) {
	env := b.tmplEnv
	if env == nil {
		env = b.r.nodeEnv
	}
	t, err := env.ParseTemplate(tmpl)
	if err != nil {
		return nil, &Error{Code: ErrCodeExpression, Message: err.Error()}
	}
	return t, nil
}

// requiredIsolation is the sandbox isolation rank a runner must offer to
// lease the job: none when it runs no sandbox.
func requiredIsolation(spec map[string]any) int {
	sb, ok := spec["sandbox"].(map[string]any)
	if !ok {
		return 0
	}
	iso, _ := sb["minIsolation"].(string)
	return sandbox.Isolation(iso).Rank()
}

// nodePolicy is the effective policy with the Node layer added (DESIGN
// §10.3). A violation fails the node: the layers are frozen, so waiting
// would not lift it. Run start refuses such a run, so one here means the
// server's policy rules changed since (ADR 0080).
func (b *builder) nodePolicy(n Node, spec api.Node) (policy.Effective, *Error) {
	layers := append([]policy.Layer(nil), b.snap.PolicyLayers...)
	if spec.Policy != nil {
		layers = append(layers, policy.Layer{Name: "node/" + n.Key, Body: *spec.Policy})
	}
	eff, err := b.r.policy.Merge(layers)
	if err != nil {
		return eff, policyErr("policy: %v", err)
	}
	if len(eff.Violations) > 0 {
		return eff, policyErr("policy violation: %s", eff.Violations[0].String())
	}
	return eff, nil
}

func (b *builder) render(tmpl string, vars expr.Vars) (string, *Error) {
	t, e := b.parse(tmpl)
	if e != nil {
		return "", e
	}
	out, err := t.Render(vars)
	if err != nil {
		return "", &Error{Code: ErrCodeExpression, Message: err.Error()}
	}
	return out, nil
}

// renderValue renders templates in every string of an action's arguments.
func (b *builder) renderValue(v any, vars expr.Vars) (any, *Error) {
	switch t := v.(type) {
	case string:
		return b.render(t, vars)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			r, e := b.renderValue(x, vars)
			if e != nil {
				return nil, e
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			r, e := b.renderValue(x, vars)
			if e != nil {
				return nil, e
			}
			out[i] = r
		}
		return out, nil
	default:
		return v, nil
	}
}

// produces resolves `produces` entries: a pack artifact type gives its path
// (DESIGN §17.3); any other entry is itself a workspace-relative path.
func (b *builder) produces(entries []string) []any {
	out := make([]any, 0, len(entries))
	for _, e := range entries {
		item := map[string]any{"type": e, "path": e}
		if at, ok := b.snap.ArtifactTypes[e]; ok {
			item["path"] = at.Path
			if sc := at.Schema; sc != nil {
				schema := map[string]any{"requiredHeadings": toAny(nonNil(sc.RequiredHeadings))}
				if sc.JSONSchema != nil {
					schema["jsonSchema"] = sc.JSONSchema
				}
				item["schema"] = schema
			}
		}
		out = append(out, item)
	}
	return out
}
