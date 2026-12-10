# Bloomery — Kế hoạch triển khai v0.1

> **Bản dịch tiếng Việt.** Bản gốc (nguồn sự thật): [`../en/IMPLEMENTATION_PLAN.md`](../en/IMPLEMENTATION_PLAN.md). Nếu hai bản khác nhau, bản tiếng Anh được ưu tiên. Mọi thay đổi phải cập nhật cả hai file trong cùng một commit.

Tài liệu này chia v0.1 thành các milestone **tuần tự**. Mỗi milestone phải đạt hết tiêu chí nghiệm thu (DoD) trước khi sang milestone tiếp theo. Mọi tham chiếu "§" là mục trong `docs/vi/DESIGN.md` (bản gốc: `docs/en/DESIGN.md`).

Quy ước chung cho mọi milestone:
- `make lint test` xanh.
- Có test cho mọi hành vi mới.
- Cập nhật `docs/` nếu hiện thực khác thiết kế (kèm ADR nếu là quyết định kiến trúc).
- Không để TODO không có issue hoặc ghi chú trong `docs/BACKLOG.md`.

---

## M0 — Khung dự án

**Mục tiêu:** repo build được, CI chạy được, `bloomery dev` khởi động server rỗng với Postgres nhúng.

Công việc:
1. `go.mod` (module `github.com/<org>/bloomery`). Cấu trúc thư mục theo §26 (tạo các gói rỗng có `doc.go`).
2. Makefile:
   - `build`, `test`, `test-integration`, `lint` (golangci-lint), `generate` (buf + sqlc), `web` (build UI), `e2e`.
3. `buf.yaml`, `buf.gen.yaml` (go + connect-go + ts). Proto rỗng `bloomery/v1/health.proto` với `HealthService.Check`.
4. `internal/store`: pgx pool, goose migration nhúng, migration `0001_init.sql` (bảng `resources`, `resource_revisions`, `audit_log`, `outbox`).
5. `internal/devenv`: khởi động Postgres nhúng vào `./.bloomery/pg`, cổng ngẫu nhiên.
6. `cmd/bloomery`: subcommand `dev`, `server`, `migrate`, `version`.
7. CI (GitHub Actions hoặc GitLab CI): lint, unit, integration (Postgres nhúng).
8. Ghi ADR 0001–0003 và 0009.

DoD:
- `bloomery dev` in URL; `curl -X POST .../bloomery.v1.HealthService/Check -d '{}'` trả OK.
- `bloomery migrate status` chạy được với Postgres ngoài (biến `BLOOMERY_DATABASE_URL`).

---

## M1 — Resource store, admission, chính sách

**Mục tiêu:** apply/get/list resource có validate schema; tính và giải thích chính sách hiệu lực.

Công việc:
1. `pkg/resource`: Go struct cho `Organization`, `Unit`, `Project`, `Policy`, `Pack`, `Workflow`, `AgentProfile`, `SandboxTemplate`, `DataPlan`, `RunnerPool`, `Skill`, `McpServer`, `Webhook`, `PluginInstall` (§6). Sinh JSON Schema.
2. `internal/resource`: store với generation và revision. Admission pipeline gồm schema, ngữ nghĩa, authz (tạm thời cho phép hết ở dev), policy, hook.
3. `internal/expr`: môi trường CEL, template `${{ }}`, cost limit, hàm mở rộng (§8.3).
4. Validator đồ thị workflow (§8.4).
5. `internal/policy`: field registry với 6 toán tử (§10.2), thuật toán merge, clamp, explain (§10.3), các trường v0.1 (§10.4). **Golden test** cho ít nhất 15 kịch bản: nới lỏng bị từ chối, clamp defaults, subset rỗng, ordered enum, nhiều tầng unit lồng nhau…
6. Proto và handler `ResourceService` (Apply, Get, List, Delete, ListRevisions, ExplainPolicy, ExportSchema).
7. CLI: `apply`, `get`, `policy explain`, `schema export`.
8. Audit hash chain (§20) cho thao tác apply và delete. Có `bloomery audit verify`.
9. ADR 0004, 0005.

DoD:
- `bloomery apply -f examples/` tạo được org, unit, project, policy, workflow mẫu.
- Policy ở tầng project nới `agent.maxTurns` vượt tầng unit thì bị từ chối, thông báo lỗi nêu đúng trường và tầng.
- `bloomery policy explain` in đúng nguồn của từng trường.
- Workflow có chu trình không giới hạn bị từ chối.

---

## M2 — Engine lõi (không cần runner)

**Mục tiêu:** run chạy được qua các node phía server; bền vững khi crash.

Công việc:
1. Migration: `runs`, `node_instances`, `tasks`, `approvals`, `signals`, `timers`, `run_wakeups`, `artifacts`, `attestations` (§7.3).
2. `internal/engine/reconcile.go`: hàm thuần `Reconcile` cho node `gate`, `human`, `wait`, `agent`/`script` (chỉ sinh `EnqueueTasks`), `action` (gọi qua interface với stub). Xử lý `next`, `then/else`, `maxVisits`, `onReject.goto/maxRejects`, `feedback`, kết thúc run.
3. `Applier` (transaction: trạng thái + outbox + audit + wakeup), worker (`SKIP LOCKED` + advisory lock + LISTEN/NOTIFY + poll), timer, sweeper lease.
4. Snapshot khi tạo run: workflow revision, chính sách hiệu lực đến tầng Workflow, `baseCommit` (tạm để trống cho tới M3).
5. `RunService`: StartRun, GetRun, ListRuns, CancelRun, SendSignal, WatchRun. `InboxService`: ListInbox, Approve, Reject (gồm `separationOfDuties`, sinh `retro-<node>.md` làm artifact).
6. Authz (§11.2): RBAC theo scope + job role, user tĩnh ở profile dev.
7. Test:
   - Bảng test cho reconciler (≥ 30 case).
   - Property test (rapid).
   - Concurrency: 4 worker × 200 run.
   - Crash: inject panic sau Apply trước commit hoặc sau commit, kiểm tra không mất và không trùng.
8. ADR 0002.

DoD:
- Workflow chỉ có gate/human/wait chạy hết bằng CLI (`run start`, `inbox approve`, `run signal`).
- Reject quay về đúng node, `feedback` có trong context. Vượt `maxRejects` thì run failed.
- Test crash và concurrency xanh 50 lần liên tiếp (`-count=50`) trong CI nightly.

---

## M3 — Runner, sandbox process, harness mock, SCM local (e2e đầu tiên)

**Mục tiêu:** node agent/script chạy thật trên runner; e2e demo đầu tiên.

Công việc:
1. `pkg/plugin/{sandbox,harness,scm,signer,artifact}` interface (§13, §15, §18.2, §19.3). Registry builtin.
2. Plugin: `sandbox-process`, `harness-mock`, `scm-local`, `signer-file`, `artifact-fs`.
3. `RunnerService` (§12.2): Register (join token), LeaseTask (long-poll, khớp capabilities), Heartbeat, StreamLogs, UploadArtifact, CompleteTask (kiểm lease và digest, idempotent).
4. JobSpec (§12.3) với `jobspec_digest` theo JCS (RFC 8785).
5. `runner/`: client, vòng lease, pipeline §12.4 (bỏ verify, chưa ký), workspace git (clone với reference cache), commit có trailer, push.
6. Chiến lược nhánh run cho node tuần tự (§18.1). Ghi `baseCommit` vào snapshot.
7. Action `scm.openMergeRequest` (local).
8. `examples/demo-repo` (ví dụ: thư viện Go hoặc Python nhỏ có test) và `examples/workflows/demo.yaml`.
9. `bloomery demo` (bản đầu): agent → gate → human (tự approve qua API trong demo) → script → open MR.

DoD:
- `bloomery demo` chạy xong < 60s trên laptop, run `succeeded`, nhánh run có commit của agent, có bản ghi MR local.
- Kill runner giữa task: task được lease lại và hoàn tất. Không có commit trùng (kiểm qua idempotency).

---

## M4 — Vòng kiểm chứng, harness Claude Code, sandbox Docker, egress

**Mục tiêu:** tự kiểm chứng; chạy agent thật trong container có kiểm soát mạng.

Công việc:
1. Vòng verify (§17.1): checks `build`, `test`, `contract`, `protectedPaths`. `verify-report.json`. Resume harness với tóm tắt lỗi.
2. Hợp đồng artifact từ pack (`artifactTypes`, `requiredHeadings`, JSON Schema).
3. `harness-claudecode` (§15.2): Prepare (skills, MCP, AGENTS.md), Run, Resume, parse output JSON. Test bằng **CLI giả** (script cùng giao diện) trong CI. Test với CLI thật để sau build tag `realagent`.
4. `sandbox-docker` (§13.2): rootfs read-only, non-root, cap-drop, seccomp, network riêng, timeout, rlimit.
5. Egress proxy (§13.3): proxy CONNECT trong runner (hoặc container sidecar) với allowlist, phân giải tên đặc biệt.
6. `SandboxTemplate`: build và cache image theo digest.
7. `data-seed` (§14): container DB trong mạng sandbox, nạp fixture.
8. Conformance suite cho `sandbox` và `harness`, chạy với process, docker và mock.
9. Demo mở rộng: story 1 fail test ở lần đầu, được sửa ở vòng 1 (harness mock theo kịch bản).

DoD:
- Trong sandbox docker: `curl https://example.com` bị chặn, gọi gateway trong allowlist thành công (test tự động).
- Agent sửa file trong `protectedPaths` thì task fail với `protected_path_modified`.
- Demo thể hiện đúng `fixRounds = 1` trong report.

---

## M5 — Bằng chứng và xác minh

**Mục tiêu:** chuỗi attestation task → node → run, xác minh offline.

Công việc:
1. `pkg/evidence`: DSSE (PAE đúng spec, có test vector), in-toto Statement v1, ba predicate (§19.2), verify chuỗi digest.
2. Runner ký task attestation bằng khóa runner (khóa không mount vào sandbox; có test kiểm tra đường dẫn khóa không nằm trong mount nào).
3. Server ký node attestation (khi node kết thúc) và run attestation (khi run kết thúc).
4. `EvidenceService`, `bloomery evidence export`, `bloomery verify` (offline, có tùy chọn kiểm commit trong repo cục bộ), đánh dấu low-assurance với `isolation: process`.
5. Checkpoint audit có chữ ký (§20). Migration thu quyền UPDATE/DELETE trên `audit_log` của role ứng dụng.
6. ADR 0006.

DoD:
- Demo xong thì `bloomery verify bundle.json` báo hợp lệ. Sửa 1 byte trong bundle thì báo không hợp lệ, chỉ đúng envelope bị sửa.
- `bloomery audit verify` phát hiện được khi có người sửa thẳng một dòng trong DB (test dùng superuser).

---

## M6 — Ngân sách, model gateway, sự kiện và webhook

Công việc:
1. `pkg/plugin/gateway`. Plugin `gateway-passthrough` và `gateway-litellm` (virtual key với `max_budget`, `models`, usage, revoke). Test LiteLLM bằng fake HTTP server, kèm một test tùy chọn với container LiteLLM thật.
2. Ngân sách (§16.2): tính `remaining`, `blocked(budget)`, `RaiseBudget` (kẹp theo mandatory, ghi audit, mục inbox), cộng dồn chi phí lên run.
3. Outbox dispatcher, CloudEvents (§21), `events-webhook` có chữ ký `Bloomery-Signature` + retry/backoff + `webhook_deliveries`.
4. Hook vào: `/hooks/<provider>/<id>` → signal.
5. Trace OTel xuyên server → runner (§22.1).

DoD:
- Demo với trần node thấp: node bị `blocked(budget)`, event `budget.exceeded` đến webhook test, owner tăng trần thì chạy tiếp và hoàn tất.
- Webhook nhận được event có chữ ký hợp lệ. Endpoint lỗi 3 lần thì retry đúng backoff.

---

## M7 — Foreach, tích hợp nhánh, wait/CI, GitLab

Công việc:
1. Node `foreach` (§8.2): spawn con, `maxParallel`, chờ hết, task `integrate` (§18.1) với `onConflict: fail`.
2. Phát hiện `branch.moved`.
3. `scm-gitlab`: IssueToken, OpenMergeRequest, Comment, GetBranchHead, VerifyInboundWebhook (pipeline event → signal). Test bằng fake GitLab API. Có test thật tùy chọn (`GITLAB_URL`, `GITLAB_TOKEN`).
4. Comment kết quả xác minh lên MR sau khi có run attestation.
5. Demo đầy đủ theo §29 (E2E).

DoD:
- E2E đầy đủ xanh. Thêm kịch bản xung đột merge: node fail với danh sách file xung đột.
- Chaos test (kill server ngẫu nhiên trong lúc e2e chạy) cho kết quả cuối giống hệt bản không bị kill.

---

## M8 — UI và OIDC

Công việc:
1. OIDC login (authorization code + PKCE), session cookie, token API cá nhân.
2. UI (React + Vite, nhúng vào binary):
   - Danh sách run (lọc theo project/trạng thái).
   - Chi tiết run: đồ thị node có màu theo trạng thái (cập nhật qua `WatchRun`), log task, artifact, chi phí.
   - Inbox: duyệt, từ chối kèm comment, form, tăng ngân sách.
   - Bằng chứng: chuỗi attestation, nút xác minh.
   - Runner: danh sách, trạng thái, thu hồi.
   - Chỉ số (§22.2).
   - Xem resource (chỉ đọc, YAML).
3. `MetricsService` + SQL view.

DoD:
- Toàn bộ demo thao tác được qua UI, không cần CLI.
- Admin không có job role thì không thấy nút duyệt (và API cũng từ chối).

---

## M9 — Hoàn thiện v0.1

Công việc:
1. Plugin ngoài tiến trình: `pkg/plugin/grpcadapter` cho sandbox, harness, scm, signer, gateway. `PluginInstall` từ OCI có kiểm chữ ký cosign. Ví dụ một plugin ngoài (`examples/plugins/sandbox-echo`) qua conformance.
2. `artifact-s3`, docker-compose profile (§27.3) có LiteLLM và MinIO.
3. Tài liệu người dùng:
   - Quickstart
   - Viết workflow
   - Viết policy
   - Viết pack
   - Viết plugin
   - Vận hành (backup Postgres, xoay khóa, thu hồi runner)
4. Kiểm tra bảo mật: rà threat model §28 từng dòng, có test hoặc ghi chú cho mỗi biện pháp.
5. Đánh giá hiệu năng: 200 task đồng thời với harness mock trên 1 Postgres, ghi số liệu vào `docs/perf.md`.
6. Release: binary đa nền tảng, image, changelog, ký release.

DoD:
- Người mới làm theo Quickstart chạy được demo trong ≤ 10 phút.
- Mọi plugin builtin qua conformance. Plugin ngoài mẫu qua conformance.

---

## Thứ tự ưu tiên khi thiếu thời gian

Nếu phải cắt, giữ theo thứ tự: M0–M5 (lõi + bằng chứng) → M7 (foreach/GitLab) → M6 → M8 → M9. **Không cắt** test crash/concurrency của engine và test egress của sandbox.
