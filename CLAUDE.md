# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Dự án

Bloomery là framework mã nguồn mở điều phối quy trình phát triển phần mềm có AI tham gia, dưới sự kiểm soát của tổ chức.

- Thiết kế: `docs/en/DESIGN.md` (nguồn sự thật về kiến trúc).
- Kế hoạch: `docs/en/IMPLEMENTATION_PLAN.md` (làm theo milestone, tuần tự, M0 → M9).
- Quyết định kiến trúc: `docs/adr/` (mẫu: `0000-template.md`; danh sách ADR dự kiến ở DESIGN §31).

**Tài liệu song ngữ:** `docs/en/` là bản gốc, `docs/vi/` là bản dịch tiếng Việt cùng cấu trúc. Sửa DESIGN hoặc IMPLEMENTATION_PLAN thì phải sửa **cả hai bản trong cùng một commit**; nếu hai bản lệch nhau, bản tiếng Anh thắng. ADR và `docs/PROGRESS.md` chỉ viết bằng tiếng Anh, không có bản dịch.

**Trạng thái hiện tại:** repo mới chỉ có tài liệu, chưa có code, chưa `git init`. Việc đầu tiên là M0 (khung dự án: `go.mod`, cấu trúc thư mục theo DESIGN §26, Makefile, `buf`, store + migration `0001_init.sql`, `bloomery dev`). Các lệnh `make` bên dưới chỉ tồn tại sau M0.

## Cách làm việc

1. Trước mỗi phiên, đọc mục liên quan trong `docs/en/DESIGN.md` và milestone hiện tại trong `docs/en/IMPLEMENTATION_PLAN.md`. Trạng thái các milestone ghi trong `docs/PROGRESS.md` (tạo file nếu chưa có).
2. Làm **một milestone một lần**. Chia milestone thành các bước nhỏ, mỗi bước kết thúc ở trạng thái build và test xanh, commit riêng.
3. Hết milestone: tự kiểm từng mục DoD, ghi kết quả (lệnh đã chạy và output tóm tắt) vào `docs/PROGRESS.md`.
4. Thiết kế mơ hồ hoặc sai: chọn phương án đơn giản nhất phù hợp nguyên tắc ở §3 của DESIGN, ghi ADR ngắn trong `docs/adr/`, và cập nhật DESIGN nếu đổi hành vi. **Không** âm thầm làm khác thiết kế.
5. Muốn đổi interface trong `pkg/` thì phải cập nhật DESIGN §23 và conformance test trong cùng commit.
6. TODO trong code phải có issue hoặc ghi chú trong `docs/BACKLOG.md`.

## Lệnh

```
make generate          # buf + sqlc (chạy sau khi sửa proto hoặc SQL)
make build             # build ./bin/bloomery
make test              # unit test
make test-integration  # cần Postgres nhúng (tự tải lần đầu)
make lint              # golangci-lint
make web               # build UI React (nhúng vào binary)
make e2e               # bloomery demo + verify
./bin/bloomery dev     # chạy toàn bộ cục bộ (Postgres nhúng ở ./.bloomery/pg)
```

Chạy một test đơn lẻ:

```
go test ./internal/engine -run 'TestReconcile/foreach_retry' -v
go test -tags docker ./plugins/sandbox-docker/...     # cần Docker
go test -tags realagent ./plugins/harness-claudecode/... # cần agent thật
```

`bloomery migrate status` dùng Postgres ngoài qua `BLOOMERY_DATABASE_URL`.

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
