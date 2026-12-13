# Security review (M9)

A line-by-line pass over the threat model (DESIGN §28) and the mandatory
security rules in CLAUDE.md. Every mitigation is checked by a test, or the
row says why it cannot be and what covers it instead. Gaps are listed at the
end and in `docs/BACKLOG.md`.

Tests marked *(int)* need `-tags integration`; *(docker)* needs Docker.

## Threat model (§28)

### Prompt injection leading to exfiltration

| Mitigation | Evidence |
|---|---|
| Egress blocked by default; only the JobSpec allowlist is reachable | `pkg/egress`: `TestForwardsAllowedHTTPAndDeniesOthers`, `TestConnectTunnel`, `TestRawConnectDenied`, `TestAllows`; `plugins/sandbox-docker`: `TestEgressAllowlist` *(docker)* (container on an internal network, only the proxy reaches out), `TestEgressNeedsNetworker` |
| Allowlist comes from the JobSpec, built from policy | `runner`: `TestResolveEgress`, `TestRepoHost`; `internal/engine`: reconcile tests on `sandbox.egressAllow` (policy ∩ template) |
| The gateway is the only LLM exit; one capped key per task | `internal/runnerapi`: `TestGatewayKeyPerLease` *(int)* (issued per lease, revoked on completion); `plugins/gateway-litellm`: `TestIssueKeySendsBudgetAndModels` |
| Knowledge passages are quoted reference text, never instructions; what an agent read is in its attestation | `runner`: `TestFetchKnowledgeWritesQuotedPassages`, `TestRenderKnowledgeKeepsDocumentFieldsOnOneLine`, `TestKnowledgeMCPServer`; `cmd/bloomery`: `TestAgentGetsPinnedKnowledge` *(int)*; `knowledge.requirePinned` forbids on-demand search (`internal/knowledge`: `TestOnDemandReads` *(int)*) |
| Lessons an agent writes reach other agents only after a person approves them, and are always secret-scanned | `cmd/bloomery`: `TestAgentProposesLessons` *(int)* (pending until approved, separation of duties beyond the project, withdrawal); `runner`: `TestSecretAllowNeverCoversLessons`, `TestReadLessons`; `internal/runnerapi`: `TestCompleteWithLessons` *(int)* |
| Runs record their source; Policies tighten runs from issues and tickets; their inputs reach agent prompts in `<untrusted-input>` blocks and never script commands (ADR 0041) | `internal/engine`: `TestUntrustedRefs`, `TestWrapUntrustedNeutralisesTags`, reconcile cases on untrusted inputs; `runner`: `TestSystemPromptUntrustedNote`; `internal/resource`: `TestPolicyWhenStartedBy` *(int)*; `cmd/bloomery`: `TestGitHubIssueTriggersStartRuns`, `TestJiraTicketStartsAndFollowsRun` *(int)* |
| Prompts logged at the gateway | Note: LiteLLM's own logging, configured by the operator (`deploy/compose/litellm.yaml`); Bloomery does not log prompts at info level (rule below). |

### Sandbox escape

| Mitigation | Evidence |
|---|---|
| Policy-driven `minIsolation`, stricter of policy and template | `internal/engine`: reconcile test "the template asks for more than the policy"; `internal/policy`: `TestMergeGolden` (`floor` operator) |
| A task is only leased to a runner offering at least that isolation | `internal/runnerapi`: `TestLeaseHonoursIsolation` *(int)* (added in M9) |
| Isolation is recorded and `process` marked low assurance | `pkg/evidence`: `TestProcessIsolationIsLowAssurance`; `pkg/plugin/sandbox`: `TestIsolationOrder` |
| microVMs for sensitive repos | Note: no microVM provider ships yet; `minIsolation: microvm` makes such tasks wait for a runner that has one. |

### Agent forges evidence

| Mitigation | Evidence |
|---|---|
| Signing key never inside a sandbox mount | `runner`: `TestKeyNeverInsideSandboxMounts` |
| Attestation built and signed by the runner, outside the sandbox | `runner`: `TestTaskAttestation`; `pkg/evidence`: `TestSignatureEd25519AndECDSA`, `TestVerifyValidChain`, `TestOneByteChangePointsAtTheEnvelope`, `TestReSignedChangeBreaksTheChainAtTheChild` |
| Server checks lease, runner key and JobSpec digest on completion | `internal/runnerapi`: `TestLeaseCompleteAndOpenMergeRequest` *(int)* (missing attestation, other key, other runner id, wrong digest, wrong outcome, other commit) |
| Checks are runner-driven | `runner`: `TestContractCheck`, `TestVerifyLoopFixesInOneRound`, `TestVerifyRequiredCheckWithoutCommand` |
| Independent CI | `cmd/bloomery`: `TestInboundHookSignalsRuns` *(int)* (a run waits for the SCM's pipeline signal) |

### Agent edits tests to "pass"

| Mitigation | Evidence |
|---|---|
| `protectedPaths` fail the task | `runner`: `TestProtectedPathModified`; `pkg/glob`: `TestMatch` |
| Policy protects check files in every project; changes wait for each review role, never the run's own principal (ADR 0040) | `engine`: `TestReconcileProtectedReview`; `runnerapi`: `TestProtectedReview`; `cmd/bloomery`: `TestProtectedChangeReview` *(int)* |
| Check rule files ship in a pack, mounted read-only outside the workspace; a sandbox that cannot enforce read-only refuses the mount (ADR 0050) | `runner`: `TestCheckRulesMountedReadOnly`, `TestCheckRulesNeedReadOnlyMounts`; `conformance/sandbox`: `read-only mount`; `runnerapi`: `TestCheckRulesFrozenAndFetched` *(int)*; `cmd/bloomery`: `TestCheckRulesPush` *(int)* |
| Policy `verify.freshSandbox` checks the commit again in a sandbox the agent never used before it is pushed; that run is the attested report (ADR 0051) | `cmd/bloomery`: `TestFreshSandboxVerify` *(int)*; `runner`: `TestIntegrateFreshSandbox`, `TestFreshSandboxHasNoMCPGateway`, `TestSandboxTimeoutIsWhatIsLeft` |
| Independent CI, human reviewers | `TestInboundHookSignalsRuns` *(int)*; `internal/runs`: `TestPairApprovalAndSeparationOfDuties` *(int)* |

Gap 5 (verify checks run in the agent's own sandbox) is closed where
policy sets `verify.freshSandbox`: the report then covers the pushed
commit in a fresh sandbox. Without it, a passing report shows that the
checks passed in an environment the agent could change; treat it as
feedback for the fix loop. The independent check is still the SCM's CI on
the pushed commit, which a `wait` node can require.

### SCM credential leak

| Mitigation | Evidence |
|---|---|
| Short-lived, one-repo token, handed to git without the URL or argv | `plugins/scm-gitlab`: `TestIssueToken` (project access token, `write_repository`, expiry); `runner`: `TestGitTokenAuth` |
| Push restricted to the run's branch prefix | Note: only where the SCM supports it (`scm.Info.BranchScopedTokens`); GitLab cannot, so protect the default branch. |
| Revoked when its lease ends (ADR 0070) | `internal/runnerapi`: `TestCompletedTaskSCMTokenIsRevoked`, `TestExpiredLeaseSCMTokenIsRevoked`, `TestNewLeaseRevokesPreviousSCMToken`, `TestCanceledRunSCMTokenIsRevoked`, `TestSCMTokenHeldByAnotherReplica`, `TestLeaseUpkeepWithoutGateway` *(int)*; `plugins/scm-gitlab`: `TestRevokeToken`; `plugins/scm-github`: `TestAppModeRevokesPushTokens`; `conformance/scm`: `TestRevocableTokenModes`. Note: configured tokens (GitLab `service` mode, a GitHub token, Bitbucket) are the server's own credential and are not revoked; a GitHub App token is revoked only by the server process that minted it. |

### Runner compromise

| Mitigation | Evidence |
|---|---|
| Credential bound to the runner's Ed25519 key; single-use join tokens | `internal/runnerapi`: `TestJoinTokens` *(int)* |
| Revocable | `TestJoinTokens` *(int)* (revoked credential is rejected) |
| Lease and digest checked by the server | see "Agent forges evidence"; `TestExpiredLeaseIsReleasedToAnotherRunner` *(int)* |
| A crashed runner does not keep work | `cmd/bloomery`: `TestRunnerCrashReleasesTask` *(int)* |
| A runner only gets tasks of its admin-assigned pool; pools say which projects may use them; labels never grant access (ADR 0042) | `internal/runnerapi`: `TestLeaseHonoursPoolsAndLabels` *(int)*; `internal/engine`: reconcile cases on runner placement |

### Runaway cost

| Mitigation | Evidence |
|---|---|
| Capped virtual keys | `TestIssueKeySendsBudgetAndModels`, `TestGatewayKeyPerLease` *(int)* |
| Budgets block the run until an owner raises them | `internal/engine`: `TestReconcileBudget`; `internal/runs`: `TestBudgetBlocksAndRaiseUnblocks` *(int)*; `cmd/bloomery`: `TestDemoBudget` |
| `maxTurns` only tightens | `cmd/bloomery`: resource CLI test "project policy raising maxTurns is rejected" *(int)* |
| `maxFixRounds` | `runner`: `TestVerifyLoopGivesUp`, `TestVerifyResumeErrorFailsTask` |
| `maxVisits`, no unbounded cycles | `internal/engine`: reconcile case "gate beyond maxVisits fails"; `internal/resource`: `TestUnboundedCycleIsRejected` *(int)* |

### Privilege escalation through configuration

| Mitigation | Evidence |
|---|---|
| Admission rejects `mandatory` violations | `internal/resource`: `TestProjectPolicyLooseningIsRejected`, `TestAdmissionRejections` *(int)*; `internal/policy`: `TestMergeRejectsInvalidFields` |
| Every apply is audited | `internal/resource`: `TestApplyLifecycle` *(int)*; `internal/audit`: `TestAppendAndVerify` *(int)* |
| Runs use frozen snapshots | `internal/runs`: `TestStartRunFreezesRepoAndProfiles` *(int)* |
| Group memberships come only from a verified OIDC sign-in (expiring after `groupsMaxAge`) or the SCIM endpoint, match group names exactly, and each change is audited (ADR 0043, 0048) | `internal/authz`: `TestGroupsHoldRoles`; `internal/authn`: `TestGroupsClaim`, `TestSyncGroups` *(int)*; `cmd/bloomery`: `TestOIDCGroupsGrantRoles` *(int)*; `internal/runs`: `TestJobRoleHeldThroughGroup` *(int)* |
| SCIM is served only to its own bearer token (from the secret store, compared in constant time), which is accepted nowhere else; deactivating or deleting a user revokes their tokens and sessions and removes their groups in the same transaction, and every role check and sign-in then denies them; deleted users stay as tombstones; bodies are capped at 1 MiB (ADR 0048) | `internal/scim`: `TestSCIMAuthentication`, `TestSCIMProvisioning` *(int)*, `TestPatchUser`, `TestPatchGroup`, `TestParseFilter`; `internal/authz`: `TestBlockedUserIsDenied`; `cmd/bloomery`: `TestSCIMDeactivationEndsAccess` *(int)*; `internal/server`: `TestResolveConfig` (scim cases) |
| Artifacts shown to approvers are untrusted: the UI renders Markdown without raw HTML, drops `javascript:` and other unsafe link targets, never loads images (no request leaves with data in its URL), and opens links without referrer or opener; an Inbox item lists only artifacts of a run the approver may read | `web`: `MarkdownRender.test.tsx`; `internal/runs`: `TestInboxListsArtifacts` *(int)*; `cmd/bloomery`: `TestProtectedChangeReview` *(int)* |
| The AI inventory lists only what runners signed, never configuration, and is read-only; a project's report needs read access to the project, the report of every project needs org-admin | `internal/runs`: `TestAIInventory` *(int)* (other project, period, forbidden callers) |
| A subflow's child run keeps the parent's principal and run source (untrusted inputs stay untrusted), runs the configuration frozen when the parent started, spends at most the parent's remaining budget, and ends with its parent (ADR 0044) | `internal/engine`: `TestReconcileSubflow`; `internal/runs`: `TestSubflowRunsChildAndTakesOutputs`, `TestSubflowChildEndsWithParent`, `TestSubflowRejectedAtStart` *(int)*; `internal/runnerapi`: `TestCostRollsUpThroughSubflow` *(int)* |
| A foreach's merged commit is checked before it is pushed when the workflow or policy asks; a failure pushes nothing and the verify report is attested (ADR 0045) | `runner`: `TestIntegrateVerifiesMergedCommit`, `TestIntegrateVerifyFailureLeavesBranchAlone`; `internal/engine`: `TestReconcileForeach` (integrate verify cases) |
| A gate routes on the files a node's commits changed as listed by the runner with git outside the sandbox and attested, not on what the agent says; the server rejects a list that differs from the attestation or leaves the repository, and `touches` is true for a truncated list (ADR 0046) | `runner`: `TestWorkspaceCommitPushAndReuse`, `TestParseNumstat`, `TestIntegrateVerifiesMergedCommit`; `internal/runnerapi`: `TestCheckChanges`, `TestLeaseCompleteAndOpenMergeRequest` *(int)*; `internal/expr`: `TestTouches`; `internal/engine`: `TestReconcileGateOnChanges` |
| An agent resolving an integrate conflict runs in the template's sandbox under the foreach's policy and budget with a fixed prompt in the JobSpec digest; the git directory is not mounted; markers, protected paths and secrets are checked outside the sandbox and any failure pushes nothing (ADR 0047) | `runner`: `TestIntegrateAgentFixResolvesConflict`, `TestIntegrateAgentFixFailures`; `internal/engine`: `TestReconcileForeach` (agentFix cases); `internal/resource`: `TestValidateWorkflowRejects`, `TestValidateWorkflowAgentFix` |

### Malicious plugin

| Mitigation | Evidence |
|---|---|
| Separate process; a crash fails calls, not the host | `pkg/plugin/grpcadapter`: `TestPluginCrashFailsCallsNotHost` |
| Minimal environment, no host secrets inherited | `TestPluginEnvironmentIsMinimal` |
| Digest pinning and signature checks against trust policy | `pkg/pluginhost`: `TestFetchVerifiesCosignSignatures` (unsigned, untrusted key, signature over another digest, wrong plugin kind) |
| External plugins cannot shadow builtins | `pkg/pluginhost`: `TestOpenBuiltinAndExternal` |

### Audit history tampering

| Mitigation | Evidence |
|---|---|
| Hash chain | `internal/audit`: `TestAppendAndVerify`, `TestConcurrentAppendsKeepOneChain` *(int)*, `TestComputeHashIsCanonical` |
| Signed checkpoints catch rewrites and truncation | `TestCheckpointsCatchRewrittenAndTruncatedChains` *(int)* |
| No UPDATE/DELETE for the application | `TestAppendOnlyForTheApplication` *(int)*; `cmd/bloomery` audit CLI test *(int)* |
| Export to WORM | **Gap**: checkpoints are verified against `server_keys` in the same database; pushing them to WORM storage is in the backlog. |

### Forged webhooks

| Mitigation | Evidence |
|---|---|
| Per-provider verification (constant-time token compare) | `plugins/scm-gitlab`: `TestVerifyInboundWebhook`; `TestInboundHookSignalsRuns` *(int)* (bad token → 401) |
| Replay protection on inbound hooks | `TestInboundHookSignalsRuns` *(int)*: a repeated `X-Gitlab-Event-UUID` is answered `{"duplicate":true}` (added in M9) |
| Signals only reach live runs on the event's branch | `TestInboundHookSignalsRuns` *(int)* (other branch, other sha) |
| Outbound: HMAC with timestamp | `plugins/events-webhook`: `TestSignAndVerify` |

Note on GitLab: its webhook token is a shared secret, not a signature over
the body, so anyone holding it can forge new events. Keep it secret, serve
`/hooks/` over TLS, and match `wait` nodes on the commit sha.

## Mandatory rules (CLAUDE.md)

| Rule | Evidence |
|---|---|
| No secrets in the repository; dev keys under `./.bloomery/` | `.gitignore` covers `.bloomery/` and `deploy/compose/.env`; secret scan before each push (see PROGRESS). Dev users file is created `0600`: `TestEnsureDevUsers`; embedded Postgres password file: `TestStartPostgresPasswordFileIsPrivate` *(int)* |
| Runner key never in a sandbox mount | `TestKeyNeverInsideSandboxMounts` |
| Sandbox egress blocked by default | see "Prompt injection" |
| No credentials, full prompts or file contents in info logs | Reviewed by grep of `slog` calls in `internal/`, `runner/`, `plugins/` for token, prompt, credential and body fields: none at info. Docker env files are written `0600` and removed (`TestEnvFile`). Tokens and sessions are stored as digests: `TestOIDCSessionsAndTokens` *(int)* |

## Gaps

1. *Closed by ADR 0070:* SCM tokens were not revoked when the task
   finished (§28 "SCM credential leak"). GitLab project access tokens and
   GitHub App installation tokens are now revoked when their lease ends;
   configured tokens are not (see the table above).
2. **Audit checkpoints are not exported to WORM storage** (§20).
3. **No microVM sandbox provider** ships; container is the strongest
   isolation available.
4. **`process` sandbox has no rlimits and refuses read-only mounts**; it
   is for development and is marked low assurance in evidence.
5. **Verify runs in the agent's sandbox unless policy asks otherwise**
   (§17.1, `runner/verify.go`). The fix loop's checks run in the sandbox
   the agent used, where it can leave ignored files, changed tools or
   running processes behind. Policy `verify.freshSandbox` (ADR 0051)
   checks the commit again in a new work tree and sandbox before it is
   pushed, and that run is the attested report; require it at the
   organization. Without it, the verify report is evidence that the checks
   passed in the agent's environment, not a clean one. Either way, rely on
   the SCM's CI for the authoritative result: end workflows with a `wait`
   node on `ci.pipeline.succeeded` before merge, and protect the default
   branch.
