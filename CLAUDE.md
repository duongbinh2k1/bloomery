# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Dự án

Bloomery là framework mã nguồn mở điều phối quy trình phát triển phần mềm có AI tham gia, dưới sự kiểm soát của tổ chức.

- Thiết kế: `docs/en/DESIGN.md` (nguồn sự thật về kiến trúc).
- Kế hoạch: `docs/en/IMPLEMENTATION_PLAN.md` (làm theo milestone, tuần tự, M0 → M9).
- Quyết định kiến trúc: `docs/adr/` (mẫu: `0000-template.md`; danh sách ADR dự kiến ở DESIGN §31).

**Tài liệu song ngữ:** `docs/en/` là bản gốc, `docs/vi/` là bản dịch tiếng Việt cùng cấu trúc. Sửa DESIGN hoặc IMPLEMENTATION_PLAN thì phải sửa **cả hai bản trong cùng một commit**; nếu hai bản lệch nhau, bản tiếng Anh thắng. ADR và `docs/PROGRESS.md` chỉ viết bằng tiếng Anh, không có bản dịch. Guide, `index.md` và `comparison.md` cũng có hai bản en/vi; trang mới trong guide thì thêm vào sidebar ở `site/.vitepress/config.mts`.

**Trạng thái hiện tại:** xem `docs/PROGRESS.md` (M0–M9 xong: v0.1 đủ tính năng; việc tiếp theo chọn từ BACKLOG). Việc hoãn lại ghi ở `docs/BACKLOG.md`.

## Cách làm việc

1. Trước mỗi phiên, đọc mục liên quan trong `docs/en/DESIGN.md` và milestone hiện tại trong `docs/en/IMPLEMENTATION_PLAN.md`. Trạng thái các milestone ghi trong `docs/PROGRESS.md` (tạo file nếu chưa có).
2. Làm **một milestone một lần**. Chia milestone thành các bước nhỏ, mỗi bước kết thúc ở trạng thái build và test xanh, commit riêng.
3. Hết milestone: tự kiểm từng mục DoD, ghi kết quả (lệnh đã chạy và output tóm tắt) vào `docs/PROGRESS.md`.
4. Thiết kế mơ hồ hoặc sai: chọn phương án đơn giản nhất phù hợp nguyên tắc ở §3 của DESIGN, ghi ADR ngắn trong `docs/adr/`, và cập nhật DESIGN nếu đổi hành vi. **Không** âm thầm làm khác thiết kế.
5. Muốn đổi interface trong `pkg/` thì phải cập nhật DESIGN §23 và conformance test trong cùng commit.
6. TODO trong code phải có issue hoặc ghi chú trong `docs/BACKLOG.md`.

## Lệnh

```
make generate          # buf + sqlc (chạy sau khi sửa proto hoặc SQL); cần mạng cho plugin TS remote
make site              # trang tài liệu (VitePress, site/) từ docs/ tại chỗ; fail nếu có link hỏng (ADR 0034)
make web               # build UI (web/, cần Node 22+ và pnpm) vào internal/webui/dist để `make build` nhúng; không build thì binary hiện trang báo chưa có UI
make build             # build ./bin/bloomery
make test              # unit test (-race), không cần mạng
make test-integration  # thêm build tag `integration`: Postgres nhúng
make test-stress       # crash + concurrency của engine với -count=50 (CI nightly), ~10 phút
make test-chaos        # SIGKILL server ngẫu nhiên trong e2e, kết quả phải giống lần chạy không kill (BLOOMERY_CHAOS_SEED để tái hiện)
make perf              # 200 run đồng thời trên một Postgres, in bảng độ trễ (docs/perf.md); PERF_RUNS=N để đổi tải
make release           # tar.gz cho linux/darwin × amd64/arm64 + SHA256SUMS vào ./dist (tag v*.*.* thì CI ký bằng cosign và đẩy image)
make lint              # golangci-lint + buf lint
make generate-check    # fail nếu code sinh ra bị cũ (CI dùng)
./bin/bloomery dev     # chạy cục bộ: Postgres nhúng ở ./.bloomery/pg, server ở 127.0.0.1:8080, kèm một runner (đăng ký khi đã có Organization)
./bin/bloomery dev --demo   # như trên, nạp sẵn project demo để chạy trọn §29 bằng UI (http://127.0.0.1:8080, đăng nhập bằng token trong .bloomery/users.yaml)
./bin/bloomery users init --file users.yaml   # tạo users file với token ngẫu nhiên (admin là org-admin)
./bin/bloomery whoami --as alice   # user, cách đăng nhập và các nhóm IdP mà server thấy; `group:<tên>` trong admins/owners/members/jobRoles gán vai trò theo nhóm (ADR 0043)
./bin/bloomery dev seed --server URL --users-file F --repo-dir D   # nạp project demo vào một server đang chạy (compose dùng)
./bin/bloomery plugin push oci://REG/REPO:TAG --manifest plugin.yaml --binary linux/amd64=PATH   # đóng gói plugin ngoài (ADR 0024)
./bin/bloomery skill push ./skills/api-standard --scope org --version 1.0.0 --as admin   # đóng gói thư mục có SKILL.md, tải lên và apply Skill ghim theo digest (ADR 0025)
./bin/bloomery skill approve api-standard --scope org --as alice   # owner khác người push duyệt bundle hiện tại; `skill list` xem trạng thái và mức rủi ro
./bin/bloomery check-rules push ./rules/go-service --as admin   # đóng gói file luật (lint, kiến trúc) và in digest để ghim vào `Pack.spec.checkRules`; run mount read-only tại `$BLOOMERY_CHECK_RULES/<pack>` (ADR 0050, cần sandbox container)
./bin/bloomery holdout push ./qa/holdout --as admin   # bundle test ẩn của QA; ghim vào `Pack.spec.holdout: {digest, run}`; chạy trên commit của task agent trong sandbox mới sau khi agent xong, chỉ giữ passed/failed (ADR 0058, cần sandbox container)
./bin/bloomery skill show api-standard --scope org --file SKILL.md   # liệt kê file trong bundle hoặc in một file để đọc trước khi duyệt
./bin/bloomery mcp pin https://mcp.example.com/mcp --header-env Authorization=JIRA_AUTH   # in toolPins cho McpServer; runner chỉ cho gọi tool đã ghim qua MCP gateway
./bin/bloomery mcp pin --image ghcr.io/acme/mcp@sha256:<hex> --env-from GITHUB_TOKEN=GH_TOKEN -- stdio   # như trên cho server stdio chạy từ image ghim digest (ADR 0076); runner chạy nó thành container phụ cạnh sandbox (chỉ sandbox docker), credential lấy từ runner.yaml mcpServers.<tên>.envFromSecrets
./bin/bloomery lesson list --state pending --as alice   # lesson agent đề xuất (node có `lessons`, ADR 0026); `lesson approve|reject <id>` để duyệt hoặc rút; KnowledgeSource `{connector: lessons}` ở scope đó phục vụ lesson đã duyệt
./bin/bloomery mcp approve jira --scope org --as alice   # owner khác tác giả duyệt spec hiện tại của McpServer (ADR 0027); run từ chối McpServer chưa duyệt; `mcp list` xem trạng thái
./bin/bloomery schedule list --project core-gl --as alice   # lịch chạy trong Project.spec.schedules (ADR 0036): owner, slot kế tiếp, kết quả gần nhất
./bin/bloomery report inventory --since 2026-01-01 -o csv --as admin   # kiểm kê AI từ attestation đã ký (ADR 0049): harness, model kèm provider, Skill và MCP theo digest kèm người duyệt
./bin/bloomery identity link github --login octocat --as alice   # mã dùng một lần; comment `/bloomery link <mã>` bằng login đó trên issue để liên kết (ADR 0029), rồi gắn nhãn hoặc `/bloomery run <wf>` để chạy workflow có `triggers.issue`
./bin/bloomery identity link slack --login U0123ABCD --as bob   # liên kết Slack member id (gửi `/bloomery link <mã>` trong Slack) để duyệt bằng nút trong kênh của `Project.spec.chat` (ADR 0037)
./bin/bloomery identity link teams --login <entra-object-id> --as bob   # liên kết Microsoft Teams (gửi bot `link <mã>`), duyệt bằng Adaptive Card (ADR 0062)
cd deploy/compose && cp .env.example .env && docker compose up -d --build   # profile compose: Postgres, server, runner, LiteLLM, MinIO
./bin/bloomery demo    # chạy trọn workflow mẫu §29 (agent → gate → review → foreach 2 story → integrate → test → chờ signal CI → MR) trong thư mục tạm, ~4s
./bin/bloomery demo --node-budget 0.01   # thêm kịch bản ngân sách: blocked(budget) → webhook budget.exceeded → owner nâng trần
./bin/bloomery run resume <run-id> --as admin   # run mà engine không xử lý được thì bị tạm giữ (held) thay vì fail (ADR 0067); org-admin cho chạy tiếp sau khi nâng cấp hoặc sửa dữ liệu
./bin/bloomery runner --config runner.yaml                             # runner riêng; lần đầu cần join token (bloomery runner-token create)
./bin/bloomery apply -f examples/ --as admin                           # nạp dữ liệu mẫu; --as đọc token từ .bloomery/users.yaml (bloomery dev tự sinh)
./bin/bloomery policy explain --project core-gl --workflow feature-delivery --as admin
go test ./internal/policy -run TestMergeGolden -update                 # ghi lại golden file của policy
```

Chạy một test đơn lẻ:

```
go test -race ./internal/server -run 'TestResolveConfig/unknown_key' -v
go test -race -tags integration ./internal/store -run TestMigrateUpConcurrentReplicas -v
```

Build tag: `integration` (Postgres nhúng), `docker` (cần Docker), `realagent` (cần agent thật). Mặc định chỉ chạy unit test.

Công cụ dev (buf, sqlc, protoc-gen-*, golangci-lint v2) được ghim **mỗi tool một module** trong `tools/<tên>/go.mod` (dùng chung một module thì dependency xung đột) và `make` tự cài vào `bin/tools/`. Không cần cài gì lên máy ngoài Go.

Postgres nhúng (`internal/devenv`, ADR 0009) là binary native, **không dùng container**: tải một lần về `~/.embedded-postgres-go/`, giải nén vào `<user cache>/bloomery/postgres/<version>/`, chạy như process thường trên localhost. Test dùng `pgtest.Start(t)` để có một instance riêng trong thư mục tạm. Code sinh ra (`gen/`, `internal/store/db/`) được commit, không sửa tay.

`bloomery migrate status` và `bloomery server` dùng Postgres ngoài qua `BLOOMERY_DATABASE_URL` hoặc `--database-url`. `server` từ chối chạy nếu schema chưa migrate. Sau PgBouncer ở transaction mode: `database.directUrl` (kết nối trực tiếp) cho LISTEN của engine, và chạy `migrate up` bằng kết nối trực tiếp.

## Kiến trúc tổng quan

Một binary Go `bloomery` gồm server, runner, CLI và `dev`. Ba mặt phẳng với mức tin cậy khác nhau (DESIGN §4):

- **Control plane** (`bloomery server`, `internal/`): resource store + admission, engine, policy, authz, budget, evidence, audit, outbox. Trạng thái nằm hoàn toàn trong Postgres.
- **Runner daemon** (`runner/`): chỉ kết nối **ra** tới server (long-poll `LeaseTask`), giữ khóa ký Ed25519 và credential ngắn hạn, không chạy code agent.
- **Sandbox** (plugin `SandboxProvider`): không tin cậy; chạy agent harness, build/test. Không có khóa, egress chặn theo allowlist.

Những điểm cần đọc nhiều file mới hiểu:

- **Engine là reconciler, không phải durable function** (§9). `Reconcile(snap, state, now) → Decision` là hàm thuần; `Applier` áp `Decision` trong một transaction (trạng thái + task + outbox + audit). Kích hoạt qua bảng `run_wakeups` (`FOR UPDATE SKIP LOCKED` + advisory lock theo run + `LISTEN/NOTIFY bloomery_wakeup` + poll 1s). Timer chỉ là wakeup có `due_at` tương lai. Wakeup chỉ bị xóa cùng transaction với Apply.
- **Resource model kiểu Kubernetes** (§6): mọi cấu hình (Workflow, Policy, Pack, Project…) là resource trong bảng `resources`, đổi `spec` thì tăng `generation` và ghi `resource_revisions` bất biến. `bloomery apply -f` đi qua admission pipeline (schema → ngữ nghĩa/CEL → authz → policy → plugin hook).
- **Snapshot bất biến**: lúc tạo run, workflow + effective policy + pack + skill được đóng băng; sửa cấu hình sau đó không ảnh hưởng run đang chạy.
- **Chính sách phân tầng** (§10): Organization → Unit → Pack → Project → Workflow → Node. Mỗi trường có toán tử gộp (`ceiling`, `floor`, `subset`, `superset`, `stickyTrue`, `ordered`). `mandatory` chỉ được siết chặt (vi phạm bị từ chối lúc admission, không kẹp âm thầm); `defaults` bị kẹp bởi `mandatory`. Tính lúc tạo run và lúc tạo task (thêm tầng Node), lưu vào snapshot và JobSpec.
- **JobSpec + bằng chứng** (§12, §19): `jobspec_digest = sha256(JCS(JobSpec bỏ credentials))` đi vào attestation DSSE/in-toto do runner ký ngoài sandbox. Server kiểm lại lease và digest khi `CompleteTask`.
- **Lõi giữ ngữ nghĩa, plugin giữ tích hợp** (§23): mọi thứ chạm hệ thống ngoài (sandbox, harness, SCM, gateway, signer, artifact, events…) là plugin dưới `plugins/`, interface trong `pkg/plugin/...`, có conformance test trong `conformance/`.

## Quy ước code

- Go ≥ 1.25. Format bằng `gofmt`. Lint bằng `golangci-lint` với config trong repo.
- Ranh giới phụ thuộc:
  - `pkg/` không import `internal/`
  - `plugins/` chỉ import `pkg/`
  - `internal/engine/reconcile*.go` không có I/O (không DB, không thời gian thật: nhận `now` qua tham số)
- `gen/` là code sinh từ proto, không sửa tay.
- Lỗi: bọc bằng `fmt.Errorf("...: %w", err)`. Lỗi trả ra API dùng Connect code + `ErrorDetail`.
- Mọi hàm I/O nhận `context.Context` làm tham số đầu.
- Không dùng biến global có trạng thái, trừ registry plugin builtin.
- Log bằng `log/slog`, luôn kèm `run_id`/`node_key`/`task_id` khi có.
- SQL viết trong `internal/store/queries/*.sql`, sinh bằng sqlc. Không ghép chuỗi SQL.
- Migration (goose, nhúng) chỉ tiến, đánh số tăng dần, không sửa migration đã merge.
- Mọi thay đổi trạng thái đi kèm outbox event và audit trong **cùng transaction**.
- Mọi RPC thay đổi trạng thái phải idempotent (`Idempotency-Key`).
- Proto: chỉ thêm field mới, không đổi số field.

## Kiểm thử

- Hành vi mới bắt buộc có test. Reconciler test theo bảng (kèm property test bằng `pgregory.net/rapid`). Policy dùng golden file trong `testdata/`.
- Test cần Docker gắn build tag `docker`. Test cần agent thật gắn tag `realagent`. Cả hai không chạy mặc định.
- Không dùng mạng ngoài trong test mặc định: dùng harness `mock`, scm `local`, fake HTTP server.
- Test concurrency và crash của engine không được tắt hay skip.

## Bảo mật (bắt buộc)

- Không commit secret, khóa hay token. Khóa dev sinh lúc chạy vào `./.bloomery/` (đã gitignore).
- Khóa ký của runner tuyệt đối không nằm trong đường dẫn mount vào sandbox. Phải có test kiểm tra điều này.
- Sandbox mặc định chặn egress. Chỉ mở theo allowlist lấy từ JobSpec.
- Không log credential, prompt đầy đủ hay nội dung file ở mức info. Chỉ ở debug và phải có cờ bật.

## Commit

- Conventional Commits: `feat(engine): ...`, `fix(policy): ...`, `test: ...`, `docs: ...`.
- Một commit một ý. Commit tham chiếu milestone khi hợp lý: `feat(runner): lease long-poll (M3)`.
