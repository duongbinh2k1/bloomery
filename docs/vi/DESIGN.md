# Bloomery — Tài liệu thiết kế kiến trúc

> **Bản dịch tiếng Việt.** Bản gốc (nguồn sự thật): [`../en/DESIGN.md`](../en/DESIGN.md). Nếu hai bản khác nhau, bản tiếng Anh được ưu tiên. Mọi thay đổi phải cập nhật cả hai file trong cùng một commit.
>
> Phiên bản tài liệu: 0.1 (bản nháp để triển khai) · Ngày: 2026-12-10
> Tên dự án: **Bloomery** (lò luyện sắt cổ: quặng thô vào, sắt rèn được ra). CLI `bloomery`, alias `blm`. API group `bloomery.dev`.

## Mục lục

1. Tổng quan và mục tiêu
2. Giả định đã chốt và câu hỏi còn mở
3. Nguyên tắc thiết kế
4. Kiến trúc tổng thể
5. Công nghệ
6. Mô hình tài nguyên (Resource Model)
7. Mô hình miền và vòng đời
8. Workflow DSL
9. Workflow engine (Postgres-native)
10. Chính sách phân tầng
11. Danh tính, phân quyền, phê duyệt
12. Runner và giao thức thực thi
13. Sandbox
14. Dữ liệu cho sandbox (DataProvider)
15. Agent harness
16. Model gateway và ngân sách
17. Kiểm chứng (verification)
18. Chiến lược nhánh và tích hợp SCM
19. Bằng chứng (evidence / attestation)
20. Audit log
21. Sự kiện và webhook
22. Quan sát (observability) và chỉ số quy trình
23. Hệ thống plugin
24. API
25. CLI
26. Cấu trúc repository
27. Cấu hình và các profile triển khai
28. Mô hình đe dọa (threat model)
29. Chiến lược kiểm thử
30. Phạm vi v0.1 và ngoài phạm vi
31. Danh sách ADR
32. Thuật ngữ

---

## 1. Tổng quan và mục tiêu

Bloomery là một **framework mã nguồn mở để điều phối quy trình phát triển phần mềm có AI tham gia, dưới sự kiểm soát của tổ chức**. Nó cho phép:

- **Điều phối:** định nghĩa workflow nhiều bước gồm agent AI, script, con người, cổng điều kiện, vòng lặp, chạy song song và chờ sự kiện.
- **Quản trị:** chính sách phân tầng theo cây tổ chức (tầng dưới chỉ được siết chặt hơn), phê duyệt theo vai trò công việc, trần ngân sách.
- **Thực thi an toàn:** agent chạy trong sandbox cách ly, gần mã nguồn, mạng bị chặn mặc định, credential ngắn hạn.
- **Chứng minh:** mọi kết quả đi kèm bằng chứng có chữ ký (in-toto/DSSE), audit log nối hash và chỉ số quy trình đo được.

### Mục tiêu

| ID | Mục tiêu |
|---|---|
| G1 | Lõi nhỏ, ổn định. Mọi tích hợp bên ngoài (agent, sandbox, SCM, model, ký số, lưu trữ) đều là plugin qua interface có phiên bản. |
| G2 | Production chỉ bắt buộc **PostgreSQL**. Không phụ thuộc Temporal, Kafka hay K8s. |
| G3 | `bloomery dev` chạy toàn bộ hệ thống trên laptop bằng một lệnh (Postgres nhúng). |
| G4 | Ưu tiên chuẩn mở: MCP, Agent Skills, AGENTS.md, CloudEvents, CEL, OpenTelemetry, in-toto, SLSA, OCI. |
| G5 | Engine bền vững: server crash hoặc restart không làm mất hay chạy trùng bước. Nhiều replica server chạy đồng thời an toàn. |
| G6 | Không tin agent: kết quả "đáng tin" chỉ đến từ thành phần nằm ngoài tầm với của agent. |

### Không phải mục tiêu (toàn dự án)

- Không phải một agent AI. Bloomery điều phối các agent có sẵn.
- Không thay thế CI/CD. Bloomery gọi và chờ CI, không tự làm pipeline build/deploy tổng quát.
- Không phải IDE hay chat UI cho từng lập trình viên.

---

## 2. Giả định đã chốt và câu hỏi còn mở

Các giả định dưới đây được chốt để có thể triển khai ngay. Muốn đổi thì phải cập nhật tài liệu này và ghi ADR.

| # | Giả định | Ảnh hưởng nếu đổi |
|---|---|---|
| A1 | Người dùng đầu tiên là **đội platform ở doanh nghiệp tự host**. Mặc định nghiêng về an toàn và quản trị hơn sự tiện lợi. | Đổi các giá trị mặc định của chính sách và sandbox |
| A2 | Ngôn ngữ lõi: **Go**. UI: **TypeScript + React**. SDK plugin: Go trước, TS/Python sau. | Toàn bộ codebase |
| A3 | Runner chạy **Linux** ở v0.1. Windows/Hyper-V để sau. | SandboxProvider |
| A4 | SCM tham chiếu: **local git** (dev/test) và **GitLab**. GitHub ở v0.2. | SCMProvider |
| A5 | Agent tham chiếu: **mock** (deterministic, cho test) và **Claude Code**. Codex/goose ở v0.2. | AgentHarness |
| A6 | Quy mô mục tiêu v0.1: tối đa ~500 người dùng, ~200 task chạy đồng thời, một cụm Postgres. | Thiết kế scheduler |

Câu hỏi còn mở (không chặn v0.1):

- Q1: Cần chứng nhận tuân thủ cụ thể nào (ISO 27001, SOC 2, quy định ngành) để ưu tiên tính năng audit?
- Q2: Có cần chế độ air-gapped hoàn toàn ngay từ v0.2 không?
- Q3: Giấy phép: **Apache-2.0** (chốt ở M9; file `LICENSE` ở gốc repo).

---

## 3. Nguyên tắc thiết kế

1. **Lõi giữ ngữ nghĩa, plugin giữ tích hợp.** Lõi định nghĩa run/node/task chạy thế nào, chính sách gộp ra sao, bằng chứng trông thế nào. Mọi thứ chạm vào hệ thống bên ngoài đều là plugin.
2. **Khai báo trước, code sau.** Phần lớn người dùng chỉ viết YAML (workflow, policy, pack). Viết code chỉ cần khi làm plugin.
3. **Snapshot bất biến.** Lúc tạo run, workflow, chính sách hiệu lực, pack, skill, các agent profile, sandbox template, data plan mà workflow tham chiếu, và `baseCommit` của repo được "đóng băng". Sửa cấu hình sau đó không ảnh hưởng run đang chạy.
4. **Không tin agent.** Agent chạy trong sandbox. Khóa ký, credential gốc và kết quả kiểm chứng có giá trị đều nằm ngoài sandbox.
5. **Mọi chuyển trạng thái nằm trong transaction.** Đổi trạng thái, ghi outbox event và ghi audit cùng một transaction Postgres.
6. **Idempotent ở mọi ranh giới.** Mọi lệnh từ runner và từ API đều có idempotency key.
7. **Linh hoạt có chủ đích.** Chỉ mở rộng qua các điểm mở rộng đã định nghĩa (mục 23), không thêm "cấu hình hóa" tùy tiện.

---

## 4. Kiến trúc tổng thể

```
                     ┌───────────────────── CONTROL PLANE (bloomery server) ──────────────────┐
 Người dùng ──OIDC──▶│  Web UI ── Connect API (gRPC + JSON)                                   │
 CLI / CI   ────────▶│     │                                                                  │
                     │  Resource Store ── Admission (schema, policy, authz)                   │
                     │  Engine: Reconciler + Scheduler + Timers                               │
                     │  Policy Engine (merge + CEL)   AuthZ   Budget   Evidence   Audit       │
                     │  Outbox Dispatcher (webhook, event sinks)                              │
                     │  Plugin Host (builtin + go-plugin gRPC)                                │
                     │  PostgreSQL  ·  ArtifactStore (fs / S3)                                │
                     └──────────▲─────────────────────────────────────────┬───────────────────┘
                                │ Runner API (Connect, chỉ kết nối ra từ runner)│ SCM API, webhook vào
 ┌──────── EXECUTION PLANE (bloomery runner) ─────┐                       ▼
 │ Runner daemon (giữ khóa ký, credential)        │               GitLab / local git / CI
 │   └─▶ Sandbox dùng 1 lần (SandboxProvider)     │                       ▲
 │        workspace git · agent harness           │──── push nhánh ───────┘
 │        build/test · egress proxy allowlist     │
 └───────────────────────┬────────────────────────┘
                         ▼
               MODEL GATEWAY (plugin: passthrough / LiteLLM)
               virtual key theo task · trần ngân sách · usage
                         ▼
                 Nhà cung cấp LLM / model tự host
```

Có ba mặt phẳng với ba mô hình tin cậy khác nhau:

| Mặt phẳng | Tin cậy | Giữ cái gì |
|---|---|---|
| Control plane | Tin cậy cao | Trạng thái, chính sách, khóa ký của server, audit |
| Runner daemon | Tin cậy trung bình | Khóa ký runner, credential ngắn hạn. Không chạy code của agent |
| Sandbox | **Không tin cậy** | Code của agent, mã nguồn được giao. Không có khóa, không có credential gốc |

---

## 5. Công nghệ

| Mảng | Lựa chọn | Ghi chú |
|---|---|---|
| Ngôn ngữ | Go ≥ 1.25 | Một binary `bloomery` cho server, runner, CLI và dev |
| API | Connect RPC (`connectrpc.com/connect`), protobuf quản lý bằng `buf` | Phục vụ được gRPC, gRPC-Web và JSON/HTTP từ cùng một định nghĩa |
| HTTP | `net/http` stdlib | |
| DB | PostgreSQL ≥ 16, driver `pgx/v5`, truy vấn sinh bằng `sqlc` | |
| Migration | `pressly/goose` (nhúng vào binary), chỉ tiến (forward-only) | |
| Postgres nhúng (dev/test) | `fergusstrange/embedded-postgres` | Dev và production dùng cùng một dialect |
| Biểu thức | `google/cel-go` | Điều kiện gate, template, chính sách |
| Plugin ngoài tiến trình | `hashicorp/go-plugin` (gRPC) | |
| Ký số | `crypto/ed25519` (stdlib), DSSE tự cài theo spec | Sigstore là plugin Signer ở v0.2 |
| Log | `log/slog` | JSON khi chạy production |
| Tracing/metrics | OpenTelemetry Go SDK | |
| CLI | `spf13/cobra` | |
| Schema tài nguyên | Go struct → JSON Schema (`invopop/jsonschema`), validate bằng `santhosh-tekuri/jsonschema` | Schema được xuất ra để IDE tự gợi ý |
| UI | React + TypeScript + Vite, client sinh từ proto (`@connectrpc/connect-web`) | UI build tĩnh và nhúng vào binary bằng `embed` (cách hiện thực, M8: `make web` build `web/` vào `internal/webui/dist`; server phục vụ UI trên mọi đường dẫn GET không thuộc API, với CSP chặt và không cần xác thực, còn mọi lời gọi API của UI đều xác thực bằng cookie session của ADR 0021) |
| Test | `testing` stdlib, `testify/require`, Postgres nhúng, `testcontainers-go` cho Docker sandbox | |

---

## 6. Mô hình tài nguyên (Resource Model)

Mọi cấu hình là một **resource** khai báo, theo kiểu Kubernetes:

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata:
  name: feature-delivery
  scope: project/core-gl        # org | unit/<path> | project/<name>
  labels: {team: core}
spec: { ... }
```

### 6.1 Danh sách kind ở v0.1

| Kind | Scope | Mô tả |
|---|---|---|
| `Organization` | — | Gốc của cây. Mỗi cài đặt có một Organization |
| `Unit` | org/unit | Nút trong cây tổ chức (trung tâm, phòng, team). Lồng nhau tùy ý |
| `Project` | unit | Gắn với một repo. Có owner, member, job role, budget, cấu hình verify, lịch chạy (ADR 0036), kênh chat nhận yêu cầu duyệt (ADR 0037) |
| `Policy` | org/unit/project | Chính sách tại một tầng (mục 10) |
| `Pack` | org/unit | Gói phương pháp luận: định nghĩa vai trò, kiểu artifact, workflow mẫu, chính sách, skill (mục 6.3) |
| `Workflow` | project hoặc trong Pack | Định nghĩa đồ thị quy trình (mục 8) |
| `AgentProfile` | org/unit/project | Harness + model + tool + MCP server + skill tham chiếu |
| `SandboxTemplate` | org/unit/project | Image hoặc snapshot, tài nguyên, mức cách ly, cache |
| `DataPlan` | project | Kế hoạch dữ liệu cho sandbox (mục 14) |
| `RunnerPool` | org/unit | Một pool runner và những project được dùng nó; tên là duy nhất trong tổ chức (ADR 0042) |
| `Skill` | org/unit/project | Tham chiếu tới một thư mục Agent Skills (SKILL.md) đóng gói OCI hoặc trong git |
| `McpServer` | org/unit/project | Khai báo MCP server được phép dùng |
| `Webhook` | org/unit/project | Đăng ký nhận event |
| `PluginInstall` | org | Cài một plugin ngoài (OCI ref + digest + cấu hình + tên biến môi trường được phép đọc); server nạp lúc khởi động nếu được ký bằng một khóa trong `pluginTrust` (ADR 0024) |

### 6.2 Lưu trữ và phiên bản

- Bảng `resources(id, kind, scope, name, generation, spec jsonb, status jsonb, labels jsonb, created_at, updated_at, deleted_at)`, unique `(kind, scope, name)`.
- Mỗi lần đổi `spec` thì tăng `generation` và ghi một bản vào `resource_revisions` (bất biến). Run tham chiếu tới revision cụ thể.
- `bloomery apply -f` thực hiện upsert. Có tùy chọn `--prune` để xóa những resource không còn trong tập file (GitOps).
- Apply mà `spec` và `labels` không đổi (so sánh ở dạng JCS) thì không làm gì: không tăng generation, không ghi revision, audit hay event. Xóa là xóa mềm (`deleted_at`); apply lại đúng `(kind, scope, name)` sẽ hồi sinh dòng đó với generation kế tiếp. Cả hai vốn idempotent.
- Không xóa được Organization, Unit hay Project khi bên trong còn resource đang sống. Scope mà resource trỏ tới phải tồn tại lúc apply. Chỉ có một Organization đang sống, và tên Project là toàn cục (scope tham chiếu bằng `project/<name>`).
- Mỗi lần apply hoặc xóa ghi resource, revision, một bản audit (mục 20) và một outbox event (`dev.bloomery.resource.applied` / `.deleted`) trong cùng một transaction. Các thao tác ghi resource được tuần tự hóa bằng advisory lock để admission thấy một tập resource ổn định.
- **Admission pipeline** khi apply:
  1. Validate JSON Schema của kind.
  2. Validate ngữ nghĩa: đồ thị workflow hợp lệ, tham chiếu tồn tại, biểu thức CEL biên dịch được.
  3. Kiểm tra quyền (authz).
  4. Kiểm tra chính sách: một `Policy` tầng dưới không được nới lỏng mục `mandatory` của tầng trên. Vi phạm thì **từ chối**, không âm thầm kẹp giá trị.
  5. Plugin admission hook (tùy chọn).
- Schema của từng kind được xuất bằng `bloomery schema export` để tích hợp với IDE.

### 6.3 Pack

```yaml
kind: Pack
metadata: {name: speckit, scope: org}
spec:
  version: 1.2.0
  roles: [PM, BA, Architect, Dev, QA]
  artifactTypes:
    - name: spec
      path: docs/spec.md
      schema: {requiredHeadings: ["Mục tiêu", "Tiêu chí chấp nhận"]}
  workflows:                      # inline Workflow specs (ADR 0031)
    - {name: feature, spec: {start: ..., nodes: {...}}}
  agentProfiles: [ ... ]
  skills: [ {ref: oci://registry/skills/api-standard@sha256:...} ]
  policy: { mandatory: {...}, defaults: {...} }
  checkRules: {digest: "sha256:..."}   # file luật mà các check đọc (ADR 0050)
  holdout: {digest: "sha256:...", run: "sh $BLOOMERY_HOLDOUT/run.sh"}   # check mà agent không bao giờ thấy (ADR 0058)
```

- Project dùng pack bằng `spec.packs: [{name: speckit, version: "^1.2", roleMapping: {PM: BA, Dev: Dev}}]`.
- Workflow nằm trong pack (ADR 0031) được kiểm lúc admission của pack theo role của pack và chuỗi policy phía trên pack. Trong một project, tên workflow được phân giải về `Workflow` của chính project trước, rồi về pack đầu tiên theo thứ tự `spec.packs` có workflow đó; project ghi đè workflow của pack bằng cách định nghĩa workflow cùng tên. Agent profile, sandbox template và data plan mà workflow của pack nhắc tới được tìm từ scope của project lúc bắt đầu run; node có `sandboxOptional: true` chạy trong sandbox mặc định của runner khi project không thấy template nào tên đó, và snapshot của run ghi một cảnh báo (ADR 0079). Run bị từ chối nếu một role workflow dùng không phải job role của project mà cũng không có trong `roleMapping`. Snapshot ghi `workflowSource: pack/<name>@<version>`; revision và generation của workflow là của pack. `ListWorkflows` trả về các workflow project chạy được và nguồn của từng cái. Các starter pack trong `examples/starters/` (ADR 0075) là `starter` (`fix-issue`, `upgrade-deps`, `refresh-docs`, `migrate-framework`), `starter-quality` (`raise-test-coverage`, `fix-scanner-finding`, bắt buộc check `coverage` và `scan` của project) và `starter-review` (`review-mr`); luật riêng của một workflow nằm ở tầng workflow và node của nó, vì tầng của pack áp lên mọi run của project dùng pack.
- Nâng cấp pack dùng 3-way merge: bản gốc cũ, bản mới, phần tùy chỉnh của project. Xung đột thì báo lỗi để người xử lý. (Hiện thực đầy đủ ở v0.2. v0.1 chỉ cần ghim phiên bản.)

### 6.4 Skill, MCP server và tri thức (v0.2: ADR 0025, 0026)

Agent dùng bốn loại tri thức doanh nghiệp, mỗi loại một resource:

| Tri thức | Resource | Cách đến tay agent |
|---|---|---|
| Quy trình (chuẩn, checklist) | `Skill` | Bundle đóng băng theo digest trong snapshot, harness cài vào |
| Tài liệu tra cứu (wiki, spec, ADR) | `KnowledgeSource` | Đoạn trích ghim sẵn lúc tạo task, hoặc tìm qua MCP gateway của runner |
| Hệ thống đang chạy (tracker, CMDB) | `McpServer` | MCP gateway phía runner, credential không bao giờ vào sandbox |
| Bài học từ các run | `KnowledgeSource` dùng connector `lessons` | Agent đề xuất, chỉ được phục vụ sau khi có người duyệt |

- **Phòng ban là Unit.** Skill, MCP server hay nguồn tri thức ở `unit/<path>` hiển thị cho cả nhánh đó; `sharedWith` cho nhánh khác quyền đọc. Trùng tên thì scope gần nhất thắng, trừ tên mà tầng trên bắt buộc (`skills.required`).
- **Đăng có kiểm soát.** Skill và MCP server ở scope unit/org được ghim theo digest, quét, xếp mức rủi ro và được một owner khác tác giả duyệt trước khi dùng; có thể đánh dấu ngừng dùng và hạn chót.
- **Truy xuất theo quyền.** Truy vấn mang theo principal của run; kết quả được lọc ngay trong chỉ mục theo scope, policy, ACL tài liệu đồng bộ từ hệ thống gốc và mức phân loại dữ liệu. Mọi đoạn đã đọc được liệt kê trong attestation của task.
- **Trường policy mới:** `skills.required`, `skills.maxRiskTier`, `skills.maxActive`, `knowledge.allowedSources`, `knowledge.maxClassification`, `knowledge.requirePinned`.
- **Đã hiện thực (ADR 0025 bước A và B):** `bloomery skill push <dir>` tải lên bundle chuẩn hóa và apply một Skill ghim theo digest, giữ nguyên owners và phạm vi chia sẻ; server từ chối bundle có dấu hiệu chứa secret và tự xếp mức rủi ro (0 chỉ hướng dẫn, 1 có script, 2 ra mạng hoặc MCP). Bundle chỉ dùng được sau khi một owner khác người push và tác giả của Skill duyệt (`bloomery skill approve`, hoặc trang Skills và Inbox trên UI, nơi hiện các file của bundle; `bloomery skill show` in chúng ra), trừ mức 0 ở scope project. `sharedWith` cho unit hay project khác thấy Skill; `deprecated` cảnh báo, `sunset` từ chối run mới. Snapshot của run đóng băng `tên → {digest, riskTier}`; `skills.required`, `skills.maxActive` và `skills.maxRiskTier` được kiểm lúc tạo task; runner chỉ tải được bundle mà JobSpec của task nó đang giữ lease nhắc tới (`FetchSkillBundle`), kiểm theo digest, cài qua harness và ghi vào attestation của task.
- **Đã hiện thực (ADR 0025, owner và che tên):** owner của Skill có thể là user, `unit:<đường dẫn>` (các admin của unit đó) hoặc `project:<tên>` (các owner của project đó). Skill không được che một tên mà tầng policy phía trên scope của nó bắt buộc trong `skills.required` (mandatory), và Policy không được bắt buộc một tên đã có Skill định nghĩa ở tầng dưới.
- **Đã hiện thực (ADR 0025 bước C):** `McpServer` có thể mang `toolPins` (`bloomery mcp pin`); run đóng băng các server mà profile dùng và JobSpec mang URL hoặc lệnh cùng pin của chúng. Runner đặt một MCP gateway trước các server http: mỗi task một URL ngẫu nhiên cho từng server, credential lấy từ runner.yaml và gắn bên ngoài sandbox, địa chỉ gateway được thêm vào allowlist egress của sandbox, tool chưa duyệt bị từ chối, danh sách tool bị đổi được thay bằng lỗi và task fail với `mcp_pin_mismatch`; attestation của task đếm số lần gọi theo server và tool. Server stdio chạy trong sandbox, không có credential.
- **Đã hiện thực (ADR 0027):** run chỉ dùng được McpServer khi digest của spec (bỏ owners và description) đã được một owner khác tác giả revision hiện tại duyệt (`bloomery mcp approve`, hoặc Inbox); đổi URL, command hay tập pin thì phải duyệt lại.
- **Đã hiện thực (ADR 0076, nguồn của Skill):** Skill có thể nêu `source: {git: {url, commit, path}}` (commit id đầy đủ, không bao giờ là nhánh) hoặc `source: {oci: registry/repo:tag|@sha256:…}` kèm `digest` mà nguồn đó cho ra. `Apply` của API tải nguồn trên server, ngoài khóa resource và chỉ một lần cho mỗi `(digest, source)`, dựng lại bundle chuẩn và từ chối apply nếu digest không khớp (kèm digest thực nhận được), nên tag bị dời không bao giờ đổi được thứ mà một digest chỉ tới; bundle sau đó qua đúng các kiểm tra như push (quét secret, mức rủi ro) và người apply được tính là người push. Admission chỉ nhận Skill có nguồn khi server đã ghi lại việc tải digest đó từ nguồn đó (`skill_bundle_sources`). `skills.sources` trong server.yaml liệt kê các host được phép (không có: tắt; http thường chỉ cho loopback) và gắn credential (tên secret, ADR 0038) với từng host; runner và sandbox vẫn lấy bundle từ server theo digest. Snapshot, `agent.skills[]` của JobSpec và attestation của task mang `source`; `bloomery skill list` và báo cáo kiểm kê AI hiển thị nó.
- **Đã hiện thực (ADR 0076, MCP stdio dạng image):** `McpServer` stdio có thể nêu `image` ghim theo digest (`<repo>[:tag]@sha256:…`), với `command` là tham số, `env` thường và `egress` riêng (`host:port`); digest dùng để duyệt bao gồm cả bốn, và được phép có `toolPins`. Runner khởi động nó cạnh sandbox qua interface tùy chọn `sandbox.StdioAttacher` (§23; docker: root read-only, không capability, không mount, không có mạng hoặc có mạng internal và egress proxy riêng, không bao giờ dùng mạng của sandbox) và MCP gateway của runner nối HTTP với stdin, stdout của container phụ, nên pin, bộ đếm và URL duy nhất của agent hoạt động như với server http. Credential lấy từ `mcpServers.<tên>.envFromSecrets` trong runner.yaml và chỉ đến container phụ. Sandbox không có interface này làm task fail với mã `unsupported` trước khi agent chạy. `mcpServers[].source` trong attestation là image (với server http: URL). `bloomery mcp pin --image <ref> [-- tham số]` liệt kê tool của nó.
- **Đã hiện thực (ADR 0026 bước A):** một `KnowledgeSource` (org, unit hoặc project; `sharedWith` như skill) nêu tên một connector được cấu hình trong server.yaml (`knowledge.connectors`); cấu hình phía server của connector giữ credential và các giới hạn mà source phải nằm trong (tiền tố URL với `git`, các thư mục gốc có tên với `files`); connector kiểm `config` của source lúc admission. Mọi server đồng bộ các source đến hạn (`sync.every`, mặc định 1h, tối thiểu 5m; giữ bằng `SKIP LOCKED` và lease trong lúc đọc; generation mới của spec thì đọc lại toàn bộ; source bị xóa thì tài liệu của nó bị bỏ) vào Postgres: tài liệu kèm version của connector và digest nội dung, cắt theo heading Markdown và dòng trống thành các đoạn tối đa 1500 byte, tìm bằng full-text search (cấu hình `simple`, không stemming). Lần sync có thay đổi tài liệu được ghi audit `knowledge.sync` cùng event `dev.bloomery.knowledge.synced`. `KnowledgeService.SearchKnowledge` (`bloomery knowledge search --project P`) đòi quyền `run.start` trên project và chỉ tìm trong các source project nhìn thấy, có tên qua được `knowledge.allowedSources` và có classification (mặc định `internal`) không vượt `knowledge.maxClassification`; việc lọc nằm trong câu truy vấn. `ListKnowledgeSources` (`knowledge list`) hiện từng source nhìn thấy, lý do không đọc được, và trạng thái sync; `SyncKnowledgeSource` (`knowledge sync`, cần `resource.apply` trên scope của nó) cho source đến hạn ngay. Agent nhận các đoạn tài liệu ở bước B và C.
- **Đã hiện thực (ADR 0026 bước B):** một node agent khai `context.knowledge: [{query, sources, k}]` (tối đa 5 query, `k` từ 1 đến 20, mặc định 8). Lúc tạo task, reconciler render từng query và đóng băng vào JobSpec (`knowledge.queries`); source được nêu tên mà nằm ngoài `knowledge.allowedSources` thì node fail ngay lúc đó. Sau bước setup, runner gọi `FetchKnowledge` bằng lease của nó: server chạy đúng các query đã đóng băng dưới danh nghĩa principal của run (`triggered_by`) trong project của run, bị thu hẹp bởi policy đã đóng băng của task cũng như policy hiện tại của project. Runner ghi các đoạn tài liệu vào `.bloomery/knowledge.md` dưới dạng trích dẫn kèm source, tài liệu và version (không bao giờ commit, không bị quét secret, không tính là thay đổi protected path), báo cho agent trong system prompt rằng đó là tài liệu tham khảo chứ không phải chỉ thị, và liệt kê mọi tài liệu đã đọc (source, scope, tài liệu, version, digest) trong attestation của task (`knowledge`). Query bị từ chối làm task fail với `knowledge_failed`.
- **Đã hiện thực (ADR 0026 bước C):** một node agent có thể khai `context.knowledgeSearch: {sources, maxCalls}` (số lần gọi từ 1 đến 100, mặc định 20). Khi đó JobSpec có thêm `knowledge.search`, và runner phục vụ một MCP server builtin tên `bloomery-knowledge` ngay trong MCP gateway của nó (không có upstream, không có credential trong sandbox) với hai tool: `search` (query, sources, limit tối đa 20) và `get` (đọc cả một tài liệu theo source và id, tối đa 64 chunk). Mỗi lần gọi được chuyển lên server kèm lease của task (`SearchKnowledgeForTask`, `GetKnowledgeDocument`); server chỉ trả lời nếu JobSpec đang được lease có khai báo việc tìm kiếm, giữ các source trong phạm vi source của node, và tìm dưới danh nghĩa principal của run trong project của run, theo policy của project và của task. Policy `knowledge.requirePinned` (stickyTrue) cấm việc này: node khai báo tìm kiếm sẽ fail lúc tạo task, và server từ chối việc đọc on-demand khi một trong hai policy bật nó. Kết quả được trích dẫn như các đoạn tài liệu ghim sẵn; việc bị từ chối và việc vượt trần số lần gọi được trả về dưới dạng lỗi tool mà agent đọc được. Mọi tài liệu trả về được thêm vào danh sách `knowledge` của attestation và các lần gọi được đếm trong `mcp`. `bloomery-knowledge` là tên dành riêng: không McpServer nào được dùng tên này.
- **Đã hiện thực (ADR 0026 bước D):** một node agent có thể khai `lessons: {max, appliesTo}` (từ 1 đến 10 lesson, mặc định 3; đích là `project`, `unit`, `org`, mặc định chỉ `project`). Khi đó JobSpec có thêm `lessons`, và agent được báo rằng nó có thể ghi `.bloomery/lessons.json`: `[{title, body, appliesTo}]` (title một dòng tối đa 200 byte, body tối đa 4000 byte). Runner kiểm tra file này, secret scan luôn quét nó bất kể `verify.secretAllow` nói gì, file không bao giờ được commit, và các lesson được gửi lên server cùng `CompleteTask` (`TaskResult.lessons`). Server kiểm tra lại theo JobSpec đang được lease và, chỉ khi task thành công, ghi từng lesson ở trạng thái `pending` trong transaction hoàn tất task, với scope tuyệt đối (`unit` là unit của project, hoặc organization nếu project nằm ngay dưới organization) và principal của run là người mà agent làm việc cho. Người có quyền apply resource ở scope đó sẽ quyết định (`bloomery lesson approve|reject`, `KnowledgeService.ApproveLesson`/`RejectLesson`, hoặc Inbox); với lesson chia sẻ ra ngoài project, người quyết định không được là người mà agent làm việc cho. Từ chối một lesson đã duyệt nghĩa là rút nó lại; lesson đã bị từ chối thì giữ nguyên trạng thái từ chối. Lesson đã duyệt được phục vụ bởi các KnowledgeSource dùng connector builtin `lessons` ở scope của lesson (không cần config; không được cấu hình tên này trong server.yaml), mỗi lesson là một tài liệu, được sync ngay sau mỗi quyết định; nhờ vậy chia sẻ, classification, policy và attestation hoạt động như với mọi source khác. Thành viên của project và những người có quyền quyết định thấy được lesson (`ListLessons`). Việc đề xuất và quyết định được ghi audit `knowledge.lesson.propose` và `knowledge.lesson.decide`, kèm event `dev.bloomery.knowledge.lesson.proposed`, `.approved` và `.rejected`.
- **Đã hiện thực (ADR 0052):** một mục `context.knowledge` có thể đặt `all: true` kèm `sources` thay cho `query` (không có `k`): server trả mọi tài liệu của các source đó mà project được đọc, lần lượt theo thứ tự source đã liệt kê, tài liệu mới nhất trước, nguyên tài liệu, tối đa 32 KiB văn bản (`KnowledgeResult.all`, `sources`, `omitted_documents`); tài liệu không vừa thì bị bỏ và được đếm. Policy `knowledge.required` (superset) thêm một query như vậy trên các source của nó, trước các query của node, cho mọi task agent trong phạm vi, để lesson đã duyệt của một scope đến được mọi run mà không cần query khớp từ. Runner ghi chúng dưới "Every document of …" trong `.bloomery/knowledge.md` và attestation liệt kê chúng như kết quả tìm kiếm.

---

## 7. Mô hình miền và vòng đời

### 7.1 Thực thể chạy

```
Run 1───* NodeInstance 1───* Task (attempt) 1───1 TaskResult
 │              │                                   │
 │              └──* Approval                       └──1 TaskAttestation
 └──1 RunSnapshot (workflow rev, policy hiệu lực, pack/skill digest)
```

- **Run:** một lần thực thi workflow.
- **NodeInstance:** một lần một node được kích hoạt. Khóa duy nhất `(run_id, node_key, visit, item_index)`. `visit` tăng mỗi khi vòng lặp quay lại node đó, `item_index` dành cho foreach.
- **Task:** đơn vị công việc gửi cho runner (node `agent`, `script`, và task hệ thống `integrate`). Một node có thể có nhiều task do retry.

### 7.2 Trạng thái

**Run:** `pending → running → succeeded | failed | canceled`. Trạng thái phụ: `paused` (khi bị chặn ngân sách hoặc do người dùng dừng).

**NodeInstance:**

```
pending ─▶ ready ─▶ running ─┬─▶ succeeded
                             ├─▶ failed
                             ├─▶ waiting_approval ─▶ succeeded | rejected
                             ├─▶ waiting_signal   ─▶ succeeded | failed(timeout)
                             └─▶ blocked(budget) ─▶ ready (khi gỡ chặn)
bất kỳ ─▶ canceled · skipped (nhánh không được chọn)
```

**Task:** `queued → leased → running → succeeded | failed | canceled`. Lease hết hạn thì `→ queued` (tăng `lease_count`). Quá `maxLeaseCount` thì `failed(lost)`.

### 7.3 Bảng chính (phác thảo)

```sql
runs(id uuid pk, project_id, workflow_rev_id, snapshot jsonb, status, inputs jsonb,
     triggered_by, parent_run_id null, depth int, branch text,
     budget_usd numeric, cost_usd numeric, created_at, started_at, finished_at, version int)
node_instances(id, run_id, node_key, visit int, item_index int null, parent_node_id null,
     type, status, outputs jsonb, error jsonb, cost_usd, budget_usd,
     ready_at, started_at, finished_at, version int,
     unique(run_id,node_key,visit,item_index))
tasks(id, node_id, run_id, kind, status, jobspec jsonb, jobspec_digest,
     runner_id null, lease_expires_at null, lease_count int, attempt int,
     idempotency_key unique, result jsonb, cost_usd, created_at, finished_at)
approvals(id, node_id, user_id, decision, comment, created_at, unique(node_id,user_id))
signals(id, run_id, name, payload jsonb, consumed_by_node null, created_at)
run_wakeups(run_id pk, due_at)          -- a timer is a wakeup with a future due_at (section 9.2)
artifacts(id, run_id, node_id, task_id, name, path, sha256, size, store_uri, media_type, content bytea null)
idempotency_keys(actor, method, key, request_hash, response jsonb, created_at, pk(actor,method,key))
attestations(id, subject_kind, subject_id, predicate_type, envelope jsonb, digest, created_at)
outbox(id bigserial, event_type, subject, payload jsonb, created_at, dispatched_at null)
audit_log(id bigserial, org_id, ts, actor, action, target, data jsonb, prev_hash, hash)
runners(id, pool_id, name, public_key, labels jsonb, capabilities jsonb, version,
     last_seen_at, status, credential_hash)
```

Mọi bảng trạng thái có cột `version` để làm optimistic locking.

- `node_instances` dùng `UNIQUE NULLS NOT DISTINCT (run_id, node_key, visit, item_index)`, nên `item_index` là NULL cũng không bị trùng. Điều này đòi hỏi **PostgreSQL ≥ 15**.
- `artifacts.content` chứa các artifact nhỏ do server tự sinh (như `retro-<node>.md`) cho tới khi có plugin `ArtifactStore`.
- Không có bảng `timers` riêng: timer là một dòng `run_wakeups` có `due_at` ở tương lai.

---

## 8. Workflow DSL

### 8.1 Ví dụ đầy đủ

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: feature-delivery, scope: project/core-gl}
spec:
  inputs:
    requirement: {type: string, required: true}
    stories: {type: array, items: {type: object}}
  policy:                         # tầng chính sách Workflow
    defaults: {task: {timeoutMinutes: 45}}
  start: spec
  nodes:
    spec:
      type: agent
      runBy: BA                   # job role được quyền kích hoạt/chạy lại
      agent: ba-writer            # AgentProfile
      prompt: |
        Viết đặc tả cho yêu cầu: ${{ inputs.requirement }}
        ${{ feedback != "" ? "Góp ý lần trước: " + feedback : "" }}
      produces: [spec]            # artifact type từ pack
      next: check-spec

    check-spec:
      type: gate
      when: "'spec' in nodes['spec'].artifacts && nodes['spec'].outputs.openQuestions == 0"
      then: design
      else: spec
      maxVisits: 3                # vượt thì node gate failed → run failed

    design:
      type: agent
      runBy: SA
      agent: sa-designer
      prompt: "Thiết kế dựa trên ${{ artifact('spec').path }}"
      produces: [design]
      next: review-design

    review-design:
      type: human
      approvers: {role: SA, count: 2}
      separationOfDuties: true    # người kích hoạt node trước không được duyệt
      onReject: {goto: design, maxRejects: 2}
      next: build

    build:
      type: foreach
      items: "nodes['design'].outputs.stories"   # the stories the design node listed
      maxParallel: 3
      integrate: {strategy: sequential, onConflict: fail}   # mục 18
      template:
        type: agent
        runBy: Dev
        agent: dev-java
        prompt: "Hiện thực story ${{ item.id }}: ${{ item.title }}"
        verify: true              # bật vòng tự kiểm chứng (mục 17)
      next: integration-test

    integration-test:
      type: script
      run: "make integration-test"
      sandbox: java-integration
      dataPlan: core-gl-seed
      next: wait-ci

    wait-ci:
      type: wait
      signal: ci.pipeline.succeeded
      failOn: [ci.pipeline.failed]  # kết quả CI chỉ tính cho commit đầu nhánh của run (ADR 0035)
      timeout: 2h
      next: open-mr

    open-mr:
      type: action
      action: scm.openMergeRequest
      with: {title: "${{ inputs.requirement }}", target: main}
```

Bản đã làm, `inputs`: việc bắt đầu run (bằng tay, theo lịch hay từ issue, ticket) bị từ chối khi thiếu input bắt buộc, có input không được khai báo, hoặc giá trị không đúng `type` đã khai báo (`items` là JSON Schema cho từng phần tử của `array`); mọi lỗi được báo kèm đường dẫn. `integer` nhận mọi số nguyên. `bloomery run start --input key=value` truyền nguyên văn giá trị của input kiểu `string`, còn input khác thì đọc như JSON.

### 8.2 Node type ở v0.1

| type | Thực thi ở | Ý nghĩa |
|---|---|---|
| `agent` | runner | Chạy agent harness trong sandbox. Tùy chọn `verify` |
| `script` | runner | Chạy lệnh trong sandbox |
| `gate` | server | Đánh giá CEL, rẽ nhánh `then`/`else` |
| `human` | server | Chờ phê duyệt hoặc nhập liệu (`form` với JSON Schema: duyệt qua `SubmitForm` với giá trị khớp schema, giá trị thành `outputs.form`) |
| `wait` | server | Chờ signal (API hoặc webhook vào), có timeout; signal trong `failOn` làm node thất bại |
| `foreach` | server | Tạo NodeInstance con cho từng item, giới hạn song song, sau đó tích hợp |
| `action` | server (plugin) | Gọi một hành động của plugin (`scm.openMergeRequest`, `scm.comment`…). Yêu cầu duyệt tới chat mà không cần node action (ADR 0037) |
| `subflow` | server | Chạy workflow khác thành một run con và nhận outputs của nó, độ sâu tối đa 3 (ADR 0044) |

Node type mới được đăng ký qua plugin interface `NodeType` (mục 23).

Cách hiện thực (M7), `foreach`: `items` được tính một lần khi node bắt đầu và phải là danh sách (tối đa 100 phần tử); lưu trong `outputs.items` của node. Mỗi phần tử có một NodeInstance con cùng key và visit với foreach, có `item_index` và `parent_node_id`, chạy `template` (agent hoặc script) với `item` và `index` trong phạm vi biểu thức; các con vượt quá `maxParallel` chờ ở trạng thái `pending`. Một con thất bại làm run thất bại. Khi mọi con thành công, foreach xếp một task `integrate`; task này thành công thì foreach thành công với `outputs.results` (outputs của các con theo thứ tự phần tử) và `outputs.merged`. Danh sách rỗng thì thành công ngay. Các con không hiện trong `nodes[...]` (chỉ foreach hiện); attestation của chúng mang tên `<key>#<visit>[<index>]`. Các con dùng chung key với foreach nên `budget.nodeUsdMax` giới hạn cả foreach. Harness mock thấy node con dưới tên `<key>[<index>]` và tra bước đó trước `<key>`.

Bản đã làm (ADR 0044), `subflow`: `workflow` là tên một workflow của cùng project hoặc của pack của nó, còn `with` (template, render khi node bắt đầu) thành input của run con. Mọi workflow được gọi được xác định lúc run gọi bắt đầu và đóng băng vào snapshot của nó (`Snapshot.Subflows`, đệ quy); run bị từ chối khi thiếu workflow được gọi, `with` bỏ sót input bắt buộc hoặc có input không được khai báo, các workflow gọi nhau thành vòng, hoặc lồng sâu quá ba tầng. Template render ra văn bản; với input không phải `string`, văn bản đó được đọc như JSON (`with: {count: "${{ inputs.count }}"}`). Template nằm bên trong list hoặc map vẫn là văn bản. Giá trị cố định sai kiểu làm run bị từ chối; input render ra sai kiểu thì node thất bại với `subflow_failed`. Decision bắt đầu node tạo run con trong cùng transaction: cùng project, `triggeredBy` của node, nguồn run của cha (nguồn không tin cậy thì mọi input của con đều không tin cậy), base commit là head của cha, và trần run là giá trị nhỏ hơn giữa `budget.runUsdMax` của con và phần cha còn được chi cho node (hết thì node bị chặn vì ngân sách). Node ở `running` tới khi con kết thúc: con thành công thì node thành công với `outputs` của con; con thất bại hoặc bị hủy thì node thất bại với `subflow_failed`. Run con có cha đã kết thúc thì tự hủy ("parent run finished"). Không transaction nào ghi vào run khác: worker đánh thức cha và các con của một run vừa kết thúc sau khi commit, còn sweeper đánh thức những run bị bỏ lại do crash. Chi phí task được cộng vào node và run của con, và vào mọi node subflow và run cha. `outputs` của workflow (tên → template) được render khi run thành công và lưu vào run (`Run.outputs`); render lỗi thì run thất bại.

### 8.3 Biểu thức

- Mọi biểu thức là **CEL**. Chuỗi template dùng `${{ <cel> }}`.
- Biến có sẵn:
  - `inputs`
  - `run` (id, branch, triggeredBy)
  - `nodes['<key>']` (outputs, artifacts, status của **lần chạy gần nhất** của node đó, và `changes`: `{files, fileCount, added, deleted, truncated}`, những gì commit của task thành công gần nhất đã thay đổi, do runner liệt kê bằng git ngoài sandbox và có attestation; ADR 0046)
  - `item`, `index` (trong foreach)
  - `feedback` (góp ý khi bị reject)
  - `signal` (trong `match` của wait)
- Hàm mở rộng: `artifact(name)`, `now()`, `touches(changes, glob)` (đúng khi một đường dẫn thay đổi khớp glob theo cú pháp protected path, hoặc khi danh sách bị cắt vì quá 2000 file, tức là fail closed; ADR 0046) (cùng hàm có sẵn `duration()` của CEL). Plugin được đăng ký thêm hàm. `now()` và `artifact()` đọc giá trị được truyền vào lúc đánh giá, nên đánh giá biểu thức không bao giờ có I/O.
- Dùng toán tử có sẵn của CEL khi có: `'spec' in nodes['spec'].artifacts` để kiểm tra artifact; `feedback` luôn được khai báo (là `""` khi không có góp ý), nên kiểm tra bằng `feedback != ""`. (`has()` chỉ nhận truy cập trường, và hàm member `exists(name)` sẽ trùng với macro `exists` của CEL; xem ADR 0005.)
- Biên dịch và kiểm tra kiểu biểu thức ngay lúc admission. Có giới hạn chi phí đánh giá (CEL cost limit) để chống biểu thức quá nặng.

### 8.4 Quy tắc hợp lệ của đồ thị (kiểm tra lúc admission)

- `start` tồn tại. Mọi `next/then/else/goto` trỏ tới node có thật.
- Node nằm trong chu trình bắt buộc phải có giới hạn: gate có `maxVisits` hoặc human có `maxRejects`. Chính xác hơn: mọi chu trình phải đi qua ít nhất một cạnh có giới hạn, tức là `then`/`else` của gate có `maxVisits`, hoặc `onReject.goto` của human có `maxRejects`. Cạnh `next` của human không tính là có giới hạn.
- Node kết thúc là node không có `next`. Phải tồn tại ít nhất một node kết thúc đi tới được từ `start`. Gate không bao giờ là node kết thúc: gate bắt buộc có cả `then` lẫn `else` và không có `next`.
- `runBy`/`approvers.role` phải là role có trong pack hoặc project: `jobRoles` của project với workflow của project, `roles` của pack với workflow đi kèm pack.
- Node chỉ được đặt các trường thuộc loại của nó (ví dụ `when` trên node agent sẽ bị từ chối). `template` của foreach là node `agent` hoặc `script` không có `next`; biểu thức trong đó được dùng `item`/`index`.
- Mọi biểu thức và template được biên dịch trong ngữ cảnh của nó (mục 8.3); `when` của gate và `match` của wait phải ra `bool`. Tầng `policy` của node và workflow chỉ được dùng các trường policy đã đăng ký (mục 10.4).
- `triggers.issue` (ADR 0029) chỉ được điền các input kiểu `string` đã khai báo, bằng template chỉ có biến `issue` (`number, title, body, url, author, actor, labels`), và phải điền đủ mọi input bắt buộc.

---

## 9. Workflow engine (Postgres-native)

### 9.1 Mô hình: reconciler

Engine **không** chạy code workflow kiểu "durable function". Nó là một **reconciler**: với trạng thái hiện tại của một run (các NodeInstance, task, approval, signal, timer) và snapshot workflow, nó tính ra **tập hành động tiếp theo**, rồi áp chúng trong một transaction.

```go
// internal/engine
type Decision struct {
    CreateNodes   []NodeSpawn
    Transitions   []NodeTransition
    EnqueueTasks  []TaskSpec
    Timers        []TimerSpec
    RunTransition *RunTransition
    Events        []Event
}
func Reconcile(snap Snapshot, state RunState, now time.Time) (Decision, error) // HÀM THUẦN
```

- `Reconcile` là **hàm thuần** (không I/O), nên dễ test bằng bảng và golden file. Chạy lại bao nhiêu lần trên cùng một trạng thái cũng ra cùng kết quả (idempotent).
- Lớp `Applier` áp `Decision` trong một transaction: cập nhật trạng thái, chèn task, chèn outbox event, ghi audit.

### 9.2 Kích hoạt reconcile

- Có một hàng đợi trong bảng `run_wakeups(run_id, due_at)`. Mọi thay đổi liên quan đến run (task xong, approval, signal, timer, API) đều upsert một wakeup trong cùng transaction với thay đổi đó, kèm `NOTIFY bloomery_wakeup`. Wakeup tức thời có hạn là `now()` của database, không bao giờ theo đồng hồ của server, và lease của task cùng các heartbeat cũng được đặt và kiểm tra theo đồng hồ đó, nên server có đồng hồ lệch so với Postgres không làm run phải chờ, cũng không làm lease hết hạn sớm hay muộn (ADR 0010: database là đồng hồ duy nhất).
- Worker của engine (N goroutine mỗi replica):

```sql
SELECT run_id FROM run_wakeups WHERE due_at <= now()
ORDER BY due_at LIMIT 1 FOR UPDATE SKIP LOCKED;
```

  Sau đó, trong cùng transaction: `pg_try_advisory_xact_lock(hash(run_id))` (nếu bị giữ: lùi wakeup 50 ms rồi chuyển sang run khác) → nạp trạng thái → `Reconcile(now = giờ DB)` → `Apply` → lên lịch lại wakeup: xóa nếu run đã xong hoặc không còn gì chờ, `due_at = now` nếu quyết định có thay đổi, `due_at = WakeAt` cho timer.
- Mọi bên ghi khác (API, lease sweeper, `CompleteTask`) lấy cùng khóa run (dạng chờ) trước khi đổi run, nên không ai đổi run khi nó đang được reconcile. Chi tiết: ADR 0010.
- Cách hiện thực (ADR 0067): run mà engine không xử lý được thì bị **tạm giữ** (held), không bị fail và cũng không bị thử lại vô hạn. Khi `Load` không giải mã được state của run (`ErrCorruptState`; lỗi database vẫn rollback và thử lại), hoặc `Reconcile` lỗi hay panic, engine đặt `runs.held_reason`/`held_at` và xóa wakeup trong cùng transaction, kèm audit `run.held` và event `dev.bloomery.run.held`. Run giữ nguyên trạng thái; các bên ghi vẫn ghi kết quả task, quyết định duyệt và signal, nhưng engine bỏ wakeup của run đang bị giữ mà không reconcile. `RunService.ResumeRun` (`bloomery run resume`, org-admin, idempotent) bỏ trạng thái giữ và đánh thức run; run được reconcile theo thời điểm hiện tại và bị giữ lại nếu vẫn không xử lý được. `run cancel` thả run đang bị giữ để nhánh hủy (chạy trước khi duyệt bất kỳ node nào) kết thúc nó. Run có state không giải mã được vẫn hiện trong API, không có node, và các thao tác khác trên nó bị từ chối với lỗi conflict.
- Có `LISTEN bloomery_wakeup` để phản ứng gần như tức thì, cộng thêm vòng poll 1 giây để phòng mất notify.
- Cách hiện thực: listener giữ một connection riêng, lấy từ `database.directUrl` nếu có, vì pooler ở transaction mode (PgBouncer) không chuyển notification. Lúc khởi động, listener tự gửi một notification thăm dò qua pool; nếu không nhận được thì engine từ chối khởi động. Listener dừng giữa chừng sẽ được kết nối lại với backoff (1 giây đến 30 giây). Các query có thể đi qua pooler ở transaction mode: hệ thống chỉ dùng advisory lock theo transaction, còn prepared statement được cache của pgx cần PgBouncer ≥ 1.21 với `max_prepared_statements` > 0 (mặc định 200 ở các bản hiện nay), hoặc thêm `default_query_exec_mode=cache_describe` vào URL (`exec` và `simple_protocol` gửi tham số jsonb dưới dạng bytes nên lỗi). Engine không khởi động được thì server dừng kèm lỗi đó. Migration lấy lock theo session nên cần kết nối trực tiếp. Đã kiểm với PgBouncer 1.26 ở transaction mode: demo §29 chạy trọn qua nó.
- Timer chỉ là wakeup có `due_at` ở tương lai.

### 9.3 Bảo đảm

| Bảo đảm | Cách làm |
|---|---|
| Không mất bước khi crash | Mọi trạng thái nằm trong DB. Wakeup chỉ bị xóa trong cùng transaction với Apply |
| Không chạy trùng | Advisory lock theo run + `version` optimistic + unique `(run_id,node_key,visit,item_index)` + `tasks.idempotency_key` |
| Nhiều replica | `SKIP LOCKED` + advisory lock. Không cần bầu leader |
| Task không bị kẹt | Lease có hạn. Một sweeper đưa task hết lease về `queued` |
| Run không bị đổi giữa chừng | Snapshot bất biến tại thời điểm tạo run |

### 9.4 Interface backend (dự phòng)

```go
type ExecutionBackend interface { // pkg/engine
    StartRun(ctx, RunRequest) (RunID, error)
    Signal(ctx, RunID, Signal) error
    Cancel(ctx, RunID, reason string) error
}
```

v0.1 chỉ có backend `postgres`. Interface này tồn tại để có thể thêm backend Temporal sau mà không đổi API công khai. **Không** hiện thực Temporal ở v0.1.

---

## 10. Chính sách phân tầng

### 10.1 Các tầng (theo thứ tự từ trên xuống)

```
Organization → Unit (lặp theo cây, từ gốc xuống) → Pack → Project → Workflow → Node
```

Mỗi tầng có tối đa một `Policy` (một Policy cho mỗi scope). Tầng Pack, Workflow và Node lấy từ trường `policy` của Pack, của spec Workflow và của node. Các pack được xếp tầng theo thứ tự trong `spec.packs` của project. Trong output của explain và trong thông báo lỗi, các tầng được đặt tên `org`, `unit/<path>`, `pack/<name>`, `project/<name>`, `workflow/<name>` và `node/<key>`. Một Policy còn có thể thêm tầng chỉ dành cho run từ một nguồn, trong `spec.whenStartedBy.<source>` với `manual`, `schedule`, `issue` hoặc `tracker` (ADR 0041): với run như vậy, các tầng này đứng ngay sau tầng Workflow, theo thứ tự scope (org, các unit, project), tên là `<layer>/startedBy:<source>`, nên chúng ràng buộc mọi tầng phía trên trừ tầng Node; `policy explain --source` hiển thị chúng. Mỗi policy gồm hai phần:

```yaml
kind: Policy
metadata: {name: center-baseline, scope: unit/dev-center}
spec:
  mandatory:                 # tầng dưới chỉ được siết chặt hơn
    agent: {allowedHarnesses: [claude-code, mock], maxTurns: 40}
    sandbox: {minIsolation: container, egressAllow: ["gateway", "git", "registry.internal"]}
    evidence: {required: true}
    budget: {runUsdMax: 50}
  defaults:                  # tầng dưới được ghi đè, nhưng vẫn bị kẹp bởi mandatory
    task: {timeoutMinutes: 30}
    verify: {maxFixRounds: 3}
```

### 10.2 Registry trường chính sách

Mỗi trường chính sách được đăng ký kèm **toán tử gộp**. Plugin được đăng ký thêm trường.

| Toán tử | Ý nghĩa với `mandatory` | Ví dụ trường |
|---|---|---|
| `ceiling` | Số: lấy giá trị nhỏ nhất. Tầng dưới đặt giá trị lớn hơn là vi phạm | `agent.maxTurns`, `budget.runUsdMax`, `task.timeoutMinutes` |
| `floor` | Số: lấy giá trị lớn nhất | `approval.minApprovers`, `approval.minReviewSeconds` |
| `subset` | Danh sách: lấy giao. Tầng dưới phải là tập con | `agent.allowedHarnesses`, `agent.allowedTools`, `sandbox.egressAllow`, `models.allowed` |
| `superset` | Danh sách: lấy hợp | `artifacts.required`, `verify.requiredChecks` |
| `stickyTrue` | Bool: đã `true` thì tầng dưới không đặt `false` được | `evidence.required`, `verify.required`, `approval.separationOfDuties`, `approval.commentRequired` |
| `ordered` | Enum có thứ tự: lấy mức cao nhất | `sandbox.minIsolation` (`process` < `container` < `microvm`) |

### 10.3 Thuật toán

```
effective = {}
explain   = {}
for layer in layers (trên → dưới):
    for field in layer.mandatory:
        if effective.mandatory[field] tồn tại và layer giá trị lỏng hơn theo toán tử:
            → vi phạm (bị từ chối lúc admission và lúc bắt đầu run)
        effective.mandatory[field] = op.combine(cũ, mới); explain[field] = layer
for layer in layers (trên → dưới):
    for field in layer.defaults:
        effective.value[field] = layer.defaults[field]; explain[field] = layer
for field in effective.mandatory:
    effective.value[field] = op.clamp(effective.value[field], effective.mandatory[field])
    (giá trị bị kẹp được ghi vào explain kèm cờ clamped)
```

- Admission chỉ từ chối những vi phạm do các tầng mà resource đang apply mang vào: tầng của chính Policy đó; các tầng pack và tầng project của một Project; tầng workflow và các tầng node của một Workflow; tầng của chính một Pack. Vi phạm đã có sẵn ở tầng dưới (ví dụ sau khi một tầng trên bị siết lại) không chặn các lần apply không liên quan; `policy explain` sẽ báo chúng. Xem ADR 0004.
- Lúc bắt đầu, run bị từ chối nếu có bất kỳ vi phạm nào, kể cả ở tầng node và template của foreach, vì từ đó các tầng của run bị đóng băng: node bị chặn vì policy sẽ không bao giờ gỡ được, nên không có trạng thái `blocked(policy)` (ADR 0080). Nếu engine vẫn gặp vi phạm thì node thất bại.
- Trường mandatory không có default nào thì lấy giá trị mandatory. `clamp` siết default về ràng buộc mandatory (lấy min với `ceiling`, giao với `subset`, v.v.) và bật cờ `clamped`.
- Kết quả `EffectivePolicy{Values, Mandatory, Explain, Violations}` được tính lúc **tạo run** (chỉ cho các tầng đến Workflow) và lúc **tạo task** (thêm tầng Node). Kết quả được lưu vào snapshot và JobSpec.
- `bloomery policy explain --project X --workflow Y --node Z` in ra từng trường kèm giá trị và tầng nguồn. Với `foreach`, đó là policy của chính node, không phải policy trong `template`, vốn chỉ áp dụng cho từng item.
- Điều kiện chính sách phức tạp (ví dụ "chỉ cho Bash khi project có nhãn X") viết bằng CEL trong `spec.rules[]` và đánh giá lúc admission hoặc lúc tạo task.

### 10.4 Trường chính sách v0.1

`agent.allowedHarnesses`, `agent.allowedTools`, `agent.maxTurns`, `models.allowed`, `task.timeoutMinutes`, `verify.required`, `verify.maxFixRounds`, `verify.requiredChecks`, `verify.afterIntegrate` (stickyTrue; ADR 0045), `verify.freshSandbox` (stickyTrue; ADR 0051), `verify.protectedPaths` (superset), `verify.onProtectedChange` (ordered `review` < `fail`; không đặt nghĩa là `fail`), `verify.protectedReviewRoles` (superset; ADR 0040), `scan.onBaseSecret` (ordered `off` < `warn` < `fail`; không đặt nghĩa là `warn`; ADR 0054), `budget.runUsdMax`, `budget.nodeUsdMax`, `approval.requiredForNodeTypes`, `approval.minApprovers`, `approval.separationOfDuties`, `approval.minReviewSeconds` (floor; ADR 0059), `approval.commentRequired` (stickyTrue; ADR 0059), `sandbox.minIsolation`, `sandbox.egressAllow`, `evidence.required`, `artifacts.required`, `mcp.allowedServers`, `skills.allowed`, `skills.required`, `skills.maxRiskTier`, `skills.maxActive` (mặc định 20), `knowledge.allowedSources` (subset), `knowledge.maxClassification` (ordered, `public` là chặt nhất: tầng dưới chỉ được hạ xuống), `knowledge.requirePinned` (stickyTrue: cấm tìm kiếm on-demand), `knowledge.required` (superset; ADR 0052), `runner.allowedPools` (subset), `runner.requiredLabels` (superset; ADR 0042).

---

## 11. Danh tính, phân quyền, phê duyệt

### 11.1 Danh tính

- Người dùng đăng nhập bằng **OIDC** (bắt buộc ở production). Profile dev có user tĩnh và token.
- Token API cá nhân và token service account đều có scope và hạn dùng.
- **v0.1 (ADR 0011):** một users file chứa user tĩnh kèm bearer token (`Authorization: Bearer`); `bloomery dev` tự sinh file này với token ngẫu nhiên ở `.bloomery/users.yaml`. User được đánh dấu `org-admin` trong file dùng để khởi tạo một bản cài đặt trống. `bloomery server` không chạy nếu chưa có users file hoặc chưa tắt xác thực một cách tường minh.
- **Cách hiện thực (M8, ADR 0021):** ngoài token trong users file, server nhận personal API token (`blp_…`, `AuthService.CreateAPIToken|ListAPITokens|RevokeAPIToken`, mặc định 30 ngày, tối đa 365) và session trình duyệt (cookie `bloomery_session`, lưu phía server, mặc định 12 giờ). Đăng nhập OIDC dùng authorization code flow với PKCE và nonce qua `/auth/login` và `/auth/callback`; user id lấy từ `usernameClaim` (mặc định `preferred_username`). Cookie chỉ xác thực request POST có content type Connect/JSON/proto và `Origin` khớp (chống CSRF). `auth.tokenLogin` (bật trong `bloomery dev`) cho trình duyệt đăng nhập bằng cách dán token. `AuthService.WhoAmI` trả về user, cách đăng nhập và có phải org-admin không.
- **Nhóm (ADR 0043):** khi đặt `auth.oidc.groupsClaim`, mỗi lần đăng nhập OIDC đọc các nhóm của user (từ ID token, nếu không có thì từ userinfo) vào `user_groups`, thay cho các nhóm trước đó của user đó, kèm một bản ghi audit và event `dev.bloomery.user.groups.synced` khi có thay đổi. Một membership có hiệu lực trong `auth.oidc.groupsMaxAge` (mặc định 24h) kể từ lần đăng nhập ghi nhận nó, bất kể sau đó user dùng credential nào (phiên, API token, run theo lịch, duyệt qua chat). `WhoAmI` trả về danh sách nhóm này.
- **SCIM provisioning (ADR 0048):** khi đặt `auth.scim`, identity provider quản lý user và nhóm qua SCIM 2.0 dưới `/scim/v2/` (`Users`, `Groups`, `ServiceProviderConfig`; filter `eq` nối bằng `and`; PATCH theo cách Entra ID và Okta gửi), xác thực bằng bearer token riêng lấy từ `auth.scim.tokenEnv` (mặc định `BLOOMERY_SCIM_TOKEN`, qua secret store) và không nhận credential nào khác. `userName` của user SCIM, viết thường, là user id trong Bloomery, nên phải trùng với `usernameClaim` của OIDC; `displayName` của nhóm là tên mà `group:<tên>` so khớp. Membership được ghi vào `user_groups` với source `scim`, không hết hạn, trong cùng transaction với thay đổi SCIM. Vô hiệu hóa (`active: false`) hoặc xóa user, trong transaction đó, thu hồi mọi API token và phiên của user và gỡ membership của họ ở mọi nguồn; sau đó `RBAC.Authorize` từ chối mọi hành động của họ dù dùng credential nào (token trong users file, run theo lịch, duyệt qua chat hay SCM), và đăng nhập bằng OIDC hay token đều bị từ chối. User bị xóa được giữ lại dạng tombstone nên vẫn bị chặn; kích hoạt lại thì các nhóm SCIM được khôi phục. Mọi thay đổi được ghi audit với actor `scim` và phát `dev.bloomery.scim.user.*` / `dev.bloomery.scim.group.*` cùng `dev.bloomery.user.revoked`.
- Runner dùng **credential riêng của runner**, lấy được bằng join token dùng một lần. Credential gắn với public key Ed25519 của runner.
- **Liên kết danh tính SCM (ADR 0029):** mỗi user liên kết một login cho mỗi provider SCM bằng cách chứng minh kiểm soát cả hai phía: `IdentityService.CreateLinkCode` (CLI `bloomery identity link github --login L`) trả về một mã dùng một lần gắn với user, provider và login đó (15 phút, server chỉ lưu sha256), rồi người đó dùng chính login ấy comment `/bloomery link <mã>` trên một issue của repo đã kết nối. Sender của webhook đã xác thực phải đúng login đó. Mỗi login thuộc tối đa một user. `ListLinks` liệt kê liên kết của mình (của mọi người nếu là org-admin và đặt `all`); `Unlink` gỡ liên kết của mình, org-admin gỡ được của bất kỳ ai nhưng không bao giờ tạo hộ. Việc liên kết và gỡ đều có audit (`identity.link`, `identity.unlink`) và event.

### 11.2 Phân quyền: hai lớp

1. **Quyền hệ thống (RBAC theo scope):**
   - `org-admin`, `unit-admin` (quản trị cây con: user, runner pool, template, policy, audit)
   - `project-owner`, `project-member`, `viewer`
2. **Job role theo project** (BA, SA, Dev, QA…, do pack hoặc project định nghĩa): quyết định ai được **chạy** (`runBy`) và **duyệt** (`approvers.role`) node nào.

Quy tắc:
- Admin xem được mọi thứ trong scope nhưng **không được chạy hay duyệt node** nếu không có job role tương ứng.
- **Nơi lưu gán quyền (v0.1):** `Organization.spec.admins`, `Unit.spec.admins` (áp cho cả cây con), `Project.spec.owners/members/viewers`; ai có tên trong `Project.spec.jobRoles` được tính là member. Mỗi mục là một user id hoặc `group:<tên>`, khớp với mọi user hiện thuộc nhóm đó trên identity provider theo đúng tên (ADR 0043); `owners` của Skill và McpServer cũng nhận dạng này. Thông báo duyệt qua chat chỉ tới được những thành viên nhóm mà Bloomery đã thấy đăng nhập.
- **Luật mặc định:** user đã xác thực được đọc cấu hình. Apply cần quyền admin trên scope đó, hoặc project-owner với resource thuộc project (bản thân Project do admin của unit quản lý). Khởi chạy run, gửi signal và quyết định duyệt cần là member của project. Hủy run cần quyền admin, project-owner, hoặc là người khởi chạy run.
- Engine authz dạng hàm `Authorize(subject, action, resource) (bool, reason)`. Hiện thực mặc định viết trong code. Interface cho phép thay bằng OpenFGA hoặc Cedar qua plugin (v0.2).

### 11.3 Phê duyệt và Hộp việc

- Node `human` tạo một mục **inbox** cho mọi người có role phù hợp.
- Một người chỉ quyết định một lần trên mỗi node. Đủ `count` approve thì `succeeded`. Có một reject thì `rejected`.
- Khi reject: nếu có `onReject.goto` thì tạo visit mới cho node đích, kèm `feedback` = các comment. Engine **tự sinh artifact `retro-<node>.md`** từ comment (không gọi LLM). Vượt `maxRejects` thì run `failed`.
- `separationOfDuties: true` nghĩa là người kích hoạt run hoặc người chạy node trước không được duyệt.
- Mức chú tâm của người duyệt (ADR 0059): mỗi lượt ghi lúc bắt đầu chờ duyệt (`waiting_since`, do engine đặt). Chính sách `approval.minReviewSeconds` từ chối một lần duyệt cho tới khi đủ số giây đó, và `approval.commentRequired` từ chối lần duyệt không có comment, trên mọi đường ghi quyết định (API và Hộp việc, form, chat, duyệt thay đổi được bảo vệ), với lỗi `POLICY_VIOLATION` nêu trường nào và, nếu vì thời gian, còn bao nhiêu giây. Từ chối (reject) không bao giờ bị giữ lại. Lần thử bị từ chối không được ghi lại.
- Inbox gom bốn loại: phê duyệt, nhập liệu (form), gửi signal thủ công, gỡ chặn ngân sách.
- Mục phê duyệt, form hay protected-change mang theo thứ cần quyết định: artifact mới nhất của run ở mỗi node, mỗi item của foreach và mỗi path, mới nhất trước, tối đa 20 (`InboxItem.artifacts`; `ListArtifacts` có đầy đủ). UI render artifact Markdown ngay trong mục như dữ liệu không tin cậy: không render raw HTML, bỏ link `javascript:` và các đích không an toàn khác, không bao giờ tải ảnh (ảnh từ xa có thể mang dữ liệu ra ngoài qua URL), và link mở mà không gửi referrer. `bloomery inbox list` liệt kê các artifact này và `bloomery run artifact <run> <id>` in một artifact.

---

## 12. Runner và giao thức thực thi

### 12.1 Đăng ký

1. Org-admin tạo join token (`AdminService.CreateJoinToken`, CLI `bloomery runner-token create`): dùng một lần, mặc định có hạn 1 giờ, tối đa 7 ngày. Server chỉ lưu sha256 của token. Token ghi pool mà runner sẽ tham gia (`--pool`): `default`, hoặc một `RunnerPool` đã tồn tại (ADR 0042). Runner không tự chọn hay đổi được pool của mình.
2. Runner sinh cặp khóa Ed25519, lưu khóa bí mật **ngoài mọi thư mục sandbox mount vào**, quyền file 0600.
3. Runner gọi `Register(joinToken, name, publicKey, labels, capabilities)` và nhận về runner credential (`blr_…`, chỉ hiện một lần, lưu dạng sha256). Mọi lời gọi `RunnerService` khác gửi credential này qua `Authorization: Bearer`; token của user không được chấp nhận ở đây. `RevokeRunner` vô hiệu hóa credential.
4. **Capabilities** gồm: harness có sẵn (và phiên bản), sandbox provider cùng mức cách ly, kiến trúc CPU, nhãn tự do (`java`, `maven`, `gpu`…). Nhãn do runner tự khai, nên chỉ dùng để chọn năng lực, không bao giờ là ranh giới bảo mật; ranh giới là pool.

### 12.2 Lease (long-poll, chỉ kết nối từ runner ra)

```
LeaseTask(waitSeconds)                 ──(chờ tối đa 30s)──▶ {taskId, leaseId, JobSpec, digest, credentials} | empty
Heartbeat(taskId, leaseId, progress)   mỗi 10s, gia hạn lease 60s
StreamLogs(taskId, leaseId, chunks)    gửi theo lô {seq, stream, data}
UploadArtifact(taskId, leaseId, path, sha256, bytes)
CompleteTask(taskId, leaseId, digest, result, attestation, idempotencyKey)
```

- Server chọn task bằng `FOR UPDATE SKIP LOCKED`, với điều kiện capabilities của runner thỏa `task.requirements` (harness, `minIsolation`, mọi nhãn trong `tasks.req_labels`) và runner thuộc pool của task (`tasks.pool`). **Đã làm (ADR 0042):** task của node agent hoặc script chạy trong `runsOn.pool` của node, nếu không có thì `Project.spec.runsOn.pool`, nếu không nữa thì `default`; task integrate của foreach dùng pool của node foreach. Nhãn yêu cầu là hợp của `runsOn.labels` ở project và node cùng policy `runner.requiredLabels`; pool nằm ngoài policy `runner.allowedPools` làm node thất bại với `runner_pool_not_allowed`. Khi run bắt đầu, mọi pool mà task của nó sẽ dùng phải tồn tại (hoặc là `default`) và cho phép project dùng: một `RunnerPool` ở org hoặc ở unit phía trên project, có tên project trong `allowedProjects` nếu trường này được đặt (một `RunnerPool` tên `default` thu hẹp pool mặc định). Task action vẫn chạy trên server. Node có task đang chờ runner hiển thị pool và nhãn (`NodeInstance.queued_on`). Sau đó server lấy khóa run **không chờ**; run đang bận reconcile thì bỏ qua lượt này, nên việc lease không bao giờ deadlock với engine (ADR 0010).
- Mỗi lần lease có một `leaseId` mới. `Heartbeat`, `StreamLogs`, `UploadArtifact` và `CompleteTask` phải gửi kèm nó. Khi lease không còn (hết hạn và đã giao cho runner khác, hoặc task bị hủy), các lời gọi này trả `FAILED_PRECONDITION` và runner dừng lại.
- JobSpec được gửi dưới dạng JSON chuẩn hóa RFC 8785 để runner tự kiểm digest. Credential ngắn hạn (token SCM) được cấp sau khi lease đã commit và không nằm trong digest; token SCM thu hồi được sẽ bị thu hồi khi lease của nó kết thúc (ADR 0070, §18.2).
- Khi nhận `CompleteTask`, server kiểm tra lại mọi thứ: task đang được runner này giữ với đúng `leaseId`, lease còn hiệu lực, digest khớp với JobSpec, mọi artifact nêu trong kết quả đã được upload với đúng sha256 và kích thước. Gọi lại với cùng `leaseId` và idempotency key thì nhận lại trạng thái đã ghi.
- Giới hạn v0.1: `StreamLogs` là unary (mỗi lời gọi một lô), log của một task tối đa 4 MiB; `UploadArtifact` nhận tối đa 8 MiB gửi trực tiếp. Upload qua presigned URL và stream log để sau.
- Task `action` (`scm.openMergeRequest`, `scm.comment`, …) không bao giờ được giao cho runner. Action worker của server tự lease chúng theo cùng quy tắc lease và hoàn tất, rồi chạy plugin action bằng credential SCM của server (ADR 0012).

### 12.3 JobSpec

```json
{
  "taskId": "…", "runId": "…", "nodeKey": "build", "visit": 1, "itemIndex": 0, "attempt": 1,
  "kind": "agent|script|integrate",
  "repo": {"provider": "gitlab", "url": "…", "baseRef": "run/2417", "pushRef": "run/2417/build-0"},
  "credentials": {"scm": {"token": "<ngắn hạn, scope 1 repo, push chỉ prefix run/2417>", "user": "oauth2", "expiresAt": "…"}},
  "sandbox": {"template": "java-17@sha256:…", "minIsolation": "container",
              "egressAllow": ["gateway.internal:443", "gitlab.internal:443"]},
  "dataPlan": {"mode": "seed", "ref": "…"},
  "runner": {"pool": "eu-private", "labels": ["gpu"]},
  "knowledge": {"queries": [{"query": "refund rules", "sources": ["payments-docs"], "k": 8}],
                "search": {"sources": ["payments-docs"], "maxCalls": 20}},
  "lessons": {"max": 3, "appliesTo": ["project", "unit"]},
  "agent": {"harness": "claude-code", "model": "…", "maxTurns": 40,
            "allowedTools": ["Read", "Edit", "Bash(mvn *)"],
            "skills": [{"name": "api-standard", "digest": "sha256:…", "source": "git+https://…@<commit>//skills/api-standard"}],
            "mcpServers": [{"name": "jira", "transport": "http", "url": "…", "toolPins": {…}, "digest": "sha256:…"}],
            "prompt": "…"},
  "gateway": {"baseUrl": "https://gateway.internal", "virtualKey": "<theo task, có trần>"},
  "budget": {"remainingUsd": 3.2},
  "verify": {"enabled": true, "maxFixRounds": 3, "checks": ["build", "test", "contract"],
             "commands": {"build": "mvn -q package", "test": "mvn -q test"},
             "contract": {"requiredArtifacts": ["docs/design.md"]}},
  "timeouts": {"taskMinutes": 30},
  "evidence": {"required": true}
}
```

`jobspec_digest = sha256(JCS(JobSpec bỏ credentials))`, chuẩn hóa JSON theo RFC 8785. Digest này đi vào attestation. Reconciler dựng JobSpec từ snapshot của run; task id được gán trước khi tính digest nên digest bao gồm cả task id (ADR 0012).

### 12.4 Pipeline thực thi trên runner

```
1. Chuẩn bị sandbox từ template (SandboxProvider.Create)
2. Workspace: git clone --reference <cache> → checkout baseRef → tạo pushRef
3. Nạp ngữ cảnh: AGENTS.md của repo (harness bảo đảm agent đọc nó, ADR 0055), skill (giải nén vào vị trí harness đọc), cấu hình MCP, các đoạn tài liệu tri thức (`.bloomery/knowledge.md`, ADR 0026)
4. Chuẩn bị dữ liệu (DataProvider.Provision) nếu có
5. Chạy harness (agent) hoặc lệnh (script) TRONG sandbox
6. Nếu verify: chạy vòng kiểm chứng (mục 17)
7. Kiểm tra hợp đồng artifact
7a. Hủy sandbox của agent, rồi đưa work tree về đúng cây mà các check đã chạy trên đó, quét secret và kiểm protected path trên cây ấy (ADR 0077)
8. Commit (tác giả: service identity, trailer `Bloomery-Task: <id>`) → push pushRef
9. Thu artifact, tính sha256, upload
10. Tạo TaskStatement → ký bằng khóa runner (NGOÀI sandbox) → CompleteTask
11. Hủy sandbox và dữ liệu (luôn chạy, kể cả khi lỗi)
```

- Thư mục git của workspace nằm cạnh work tree và **không được mount** vào sandbox. Git trên host chạy với hook, fsmonitor và config của user/hệ thống đều bị tắt, nên không thứ gì agent ghi ra được thực thi bên ngoài sandbox. `.bloomery/outputs.json`, `.bloomery/knowledge.md` và `.bloomery/lessons.json` không bao giờ được commit, bất kể `.gitignore` của repository ghi gì: runner stage những gì git sẽ thêm rồi bỏ các file này ra (ADR 0078). Phần còn lại của work tree đều được commit trừ khi `.gitignore` loại ra, và system prompt của agent nói rõ điều này.
- Trước bước 1, runner xem commit đầu của push branch: nếu nó đã mang `Bloomery-Task: <task này>` (một lease trước đã push rồi chết trước `CompleteTask`), runner bỏ qua phần việc và hoàn tất bằng commit đó (`reusedCommit: true`); outputs đi kèm trong trailer `Bloomery-Outputs` khi đủ nhỏ. Push không bao giờ dùng force, nên branch bị người khác đẩy lên trước sẽ làm task thất bại thay vì bị ghi đè.
- Khi mất lease (heartbeat trả `FAILED_PRECONDITION`), runner hủy phần việc và không gọi complete. Khi runner dừng, nó bỏ task lại và lease tự hết hạn.

---

## 13. Sandbox

### 13.1 Interface

```go
// pkg/plugin/sandbox
type Provider interface {
    Info() ProviderInfo // name, isolation level, features (snapshot, pause, egressControl)
    Create(ctx context.Context, spec Spec) (Sandbox, error)
}
type Sandbox interface {
    ID() string
    Exec(ctx context.Context, cmd ExecRequest) (ExecResult, error) // stream stdout/stderr
    PutFiles(ctx context.Context, files []File) error
    GetFiles(ctx context.Context, paths []string) ([]File, error)
    Snapshot(ctx context.Context) (SnapshotRef, error)   // optional, báo qua features
    Pause(ctx context.Context) error                      // optional
    Resume(ctx context.Context) error                     // optional
    Destroy(ctx context.Context) error
}
type Spec struct {
    Template     TemplateRef
    CPU, MemoryMB, DiskMB int
    Egress       EgressPolicy   // allowlist host:port. Rỗng = chặn hết
    Env          map[string]string
    Mounts       []Mount        // workspace, check rules và cache; ReadOnly được cưỡng chế, không thì Create báo lỗi
    Workdir      string         // nơi lệnh bắt đầu chạy; thường là đích mount của workspace
    Timeout      time.Duration
}
```

### 13.2 Mức cách ly và provider

| Provider | Mức | v0.1 | Ghi chú |
|---|---|---|---|
| `process` | `process` | ✅ | Chỉ cho dev/test. Thư mục tạm, env sạch, rlimit. Từ chối mount read-only vì không cưỡng chế được. Attestation ghi rõ `isolation: process` (độ tin thấp) |
| `docker` | `container` | ✅ | `--network` riêng đi qua egress proxy, `--read-only` rootfs, user không phải root, cap-drop ALL, seccomp mặc định |
| `kata` | `microvm` | v0.2 | Kata Containers (Firecracker/Cloud Hypervisor) qua containerd hoặc K8s RuntimeClass |
| `e2b`, `opensandbox` | `microvm` | cộng đồng | Qua plugin ngoài |

Provider `docker` (ADR 0015) gọi CLI `docker`, hoặc `podman` với cùng các cờ: mỗi sandbox một container (`--init`, `tail -f /dev/null`), `/tmp` và `HOME` là tmpfs, `no-new-privileges`, giới hạn pids/memory/cpu, `--network none` trừ khi egress proxy cấp mạng, mặc định chạy bằng uid:gid của runner (65532 nếu runner chạy bằng root). Biến môi trường đi qua một `--env-file` quyền 0600, không bao giờ nằm trên dòng lệnh. File được ghi và đọc từ bên trong container. Khi timeout hoặc bị hủy, cả nhóm tiến trình của lệnh trong container bị kill.

Từ mức `container` trở lên, `Destroy` dừng mọi tiến trình mà các lệnh trong sandbox đã khởi chạy, kể cả tiến trình đã tách ra (detached), trước khi trả về; bộ conformance kiểm điều này (ADR 0077). Runner dựa vào đó: nó hủy sandbox của agent trước khi kiểm và commit work tree, nên không thứ gì agent để chạy nền có thể sửa commit sau khi đã kiểm. Provider `process` không cam kết được điều này và không phải ranh giới bảo mật.

### 13.3 Egress

- Mỗi sandbox chỉ thấy một **egress proxy** do runner điều khiển (HTTP CONNECT proxy kèm allowlist host:port lấy từ JobSpec). Mọi kết nối khác bị chặn ở tầng mạng (Docker network internal + proxy container).
- Tên đặc biệt trong allowlist: `gateway` (model gateway), `git` (SCM của project), `registry` (registry gói nội bộ). Runner phân giải các tên này thành host thật.
- Cách hiện thực (ADR 0016): sandbox docker cấp cho mỗi sandbox một network `--internal` riêng và một container sidecar, alias `egress`, chạy `bloomery egress-proxy --allow …` (bản build linux của bloomery, mount chỉ đọc). Sidecar còn nối vào network outbound dùng chung `bloomery-egress`; sandbox nhận `HTTP(S)_PROXY=http://egress:3128`. Proxy chỉ chuyển tiếp CONNECT và request HTTP thường tới các `host[:port]` có trong danh sách (cổng mặc định 443, hỗ trợ wildcard `*.domain`), còn lại trả 403. Tên đặc biệt lấy từ `egressNames` của runner; `git` mặc định là host của repository; tên không có địa chỉ bị bỏ ra (fail closed). Destroy xóa sidecar và network.

### 13.4 Template và tốc độ

- `SandboxTemplate` khai báo image cùng bước chuẩn bị (cài dependency). Runner build và cache theo digest.
- Cách hiện thực (ADR 0017): provider nào hiện thực interface tùy chọn `sandbox.TemplateBuilder` thì đóng các bước vào image (mỗi bước một `RUN`, gắn tag `localhost/bloomery-template:<sha256 của image và các bước>`, dùng lại khi tag còn), nên setup chỉ chạy một lần lúc build, không có workspace. Provider khác (process) chạy các bước trong mỗi sandbox, ngay trong workspace. Vì vậy các bước setup không được phụ thuộc vào file của repository. Image không được task nào dùng trong thời hạn `cacheRetention` của runner bị xóa qua `TemplateBuilder.RemoveTemplate` và được build lại ở lần dùng sau; các bản mirror của repo trong `cacheDir` cũng theo quy tắc đó (ADR 0081).
- Cache dùng chung giữa các task: git object (reference repo, read-only), cache dependency (Maven/npm) mount read-only, mỗi task có một lớp ghi riêng.

---

## 14. Dữ liệu cho sandbox (DataProvider)

```go
// pkg/plugin/data
type Provider interface {
    Info() Info
    Provision(ctx context.Context, plan Plan, sb sandbox.Sandbox) (Handle, error) // trả connection info
    Release(ctx context.Context, sb sandbox.Sandbox, h Handle) error
}
```

| Mode | v0.1 | Mô tả |
|---|---|---|
| `none` | ✅ | Không có dữ liệu |
| `seed` | ✅ | Chạy một container DB trong cùng mạng sandbox, nạp fixture (SQL hoặc dump). Chết theo sandbox |
| `branch` | v0.2 | Nhánh copy-on-write từ snapshot chuẩn (Postgres: plugin Neon/Xata/overlay) |
| `sharedReadOnly` | v0.2 | Kết nối replica dùng chung bằng tài khoản read-only, thêm host vào egress |

Cách hiện thực (ADR 0018): `seed` cần sandbox hiện thực interface tùy chọn `sandbox.Attacher` (docker). Mỗi sandbox docker có mạng `--internal` riêng; database chạy trên mạng đó với host `db`, fixture (đường dẫn trong workspace) được mount read-only vào `/docker-entrypoint-initdb.d/NN-<tên>` theo thứ tự, và `Provision` chỉ trả về khi cổng đã lắng nghe. Cổng và mật khẩu được đoán cho image postgres, mysql, mariadb, mongo, redis (ghi đè bằng `seed.port`, `seed.env`). Mọi lệnh trong sandbox nhận `BLOOMERY_DATA_HOST`, `BLOOMERY_DATA_PORT`, env của seed và, với postgres, các biến `PG*`. Runner không hỗ trợ mode, hoặc sandbox không gắn được service, làm task thất bại (`unsupported`, `data_failed`).

Quy tắc: **dữ liệu production không bao giờ đi vào sandbox**. Snapshot chuẩn phải đi qua pipeline che dữ liệu (nằm ngoài phạm vi Bloomery, Bloomery chỉ tham chiếu snapshot đã che).

---

## 15. Agent harness

### 15.1 Interface

```go
// pkg/plugin/harness
type Harness interface {
    Info() HarnessInfo // name, version, supportsResume, supportsMCP, supportsSkills
    Prepare(ctx context.Context, sb sandbox.Sandbox, cfg Config) error // ghi config, skills, MCP vào sandbox
    Run(ctx context.Context, sb sandbox.Sandbox, req RunRequest) (RunResult, error)
    Resume(ctx context.Context, sb sandbox.Sandbox, sessionID string, req RunRequest) (RunResult, error) // req.Prompt is the next message
}
type RunResult struct {
    ExitCode     int
    SessionID    string
    Usage        Usage   // inputTokens, outputTokens, costUsd (harness tự báo)
    Outputs      map[string]any // đọc từ .bloomery/outputs.json nếu agent ghi
    TranscriptRef string
    BudgetExceeded bool // gateway từ chối một lời gọi vì ngân sách của task đã hết (ADR 0073)
}
```

### 15.2 Harness tham chiếu

- **`mock`:** deterministic, đọc kịch bản từ cấu hình (danh sách thay đổi file cho từng lần chạy, cost giả). Bắt buộc có để e2e test chạy không cần mạng.
- **`claude-code`:** gọi CLI ở chế độ không tương tác, xuất JSON. Tham số lấy từ JobSpec: max turns, allowed tools, model, base URL của gateway và virtual key qua biến môi trường. Resume bằng session id. Đọc `session_id` và chi phí từ output JSON. Cách hiện thực (ADR 0014): `claude -p --output-format json --permission-mode dontAsk --strict-mcp-config`, prompt đưa qua stdin; `CLAUDE_CONFIG_DIR` trỏ vào thư mục trạng thái của harness `.bloomery/harness/` (không bao giờ commit), nên skill nằm ở `skills/` trong đó và transcript của session ở lại đó để resume; MCP server ghi vào `.bloomery/harness/mcp.json` (`--mcp-config`), cấu hình MCP sẵn có của repo bị bỏ qua. Khóa gateway chỉ giữ trong bộ nhớ và truyền qua `ANTHROPIC_API_KEY`, không bao giờ ghi vào workspace. Claude Code từ v2.1.281 tự đọc `AGENTS.md` của repo khi repo không có `CLAUDE.md`, `.claude/CLAUDE.md` hay `CLAUDE.local.md`; với CLI cũ hơn (`--version`, chỉ hỏi trong `Prepare` khi gặp trường hợp đó) harness ghi một dòng import `@AGENTS.md` vào `CLAUDE.md` cấp user trong `CLAUDE_CONFIG_DIR` của nó, nên repo không bị đụng tới (ADR 0055).
  - Lưu ý cho người hiện thực: xác minh lại tên cờ và cấu trúc output với phiên bản CLI đang dùng, và viết test với một CLI giả có cùng giao diện.
- **`cli`** (ADR 0030): mọi agent CLI có chế độ headless, mô tả bằng một profile trong `harnessConfig` thay vì viết code. Profile gồm `command`, các nhóm tham số `args` và `resumeArgs` (nhóm nào dùng biến rỗng thì bị bỏ), `env`, `skillsDir`, `mcp {file, format: mcpServers|codex|opencode}` và `files` (file cấu hình cố định, không dùng biến, ADR 0072) nằm trong thư mục trạng thái, và `output {format: json|jsonl|text, sessionID, inputTokens, outputTokens, costUSD, failure}` dưới dạng đường dẫn có dấu chấm. Biến: `${model}`, `${maxTurns}`, `${allowedTools}`, `${systemPrompt}`, `${prompt}`, `${session}`, `${gatewayURL}`, `${gatewayKey}` (chỉ trong env), `${stateDir}`, `${mcpConfig}`, `${skillsDir}`; biến đường dẫn trong `env` được đổi thành đường dẫn tuyệt đối bên trong sandbox. Prompt đi qua stdin trừ khi có nhóm dùng `${prompt}`; system prompt được đặt trước prompt trừ khi có nhóm dùng `${systemPrompt}`. `Prepare` từ chối JobSpec có allowed tools, skill hay MCP server mà profile không truyền được; `maxTurns` không truyền được thì chỉ ghi chú vào log, giới hạn chi phí do ngân sách đảm nhận. `harnessPlugins` của runner cho nhiều tên dùng chung plugin này (`codex: cli`), và policy cùng evidence thấy các tên đó. Profile cho Codex, Gemini CLI, OpenCode và Aider nằm trong `examples/harnesses/`, mỗi profile đã được kiểm với một phiên bản CLI cố định (ADR 0072). Agent có đọc `AGENTS.md` hay không là do CLI của nó: Codex và OpenCode tự đọc, Gemini CLI đọc nhờ `context.fileName` trong file settings mà profile của nó ghi, Aider cần `--read AGENTS.md` (ADR 0055).
- **`codex`** và **`opencode`** (ADR 0074): Codex CLI và OpenCode kèm những gì profile không diễn đạt được, đã kiểm với các phiên bản trong `examples/real-run/Containerfile.cli`. Cả hai ghi cấu hình vào thư mục trạng thái trước mỗi lần chạy (Codex: `CODEX_HOME`; OpenCode: `OPENCODE_CONFIG_CONTENT` truyền trực tiếp cùng `XDG_*`), trỏ tới gateway như một provider tùy chỉnh đọc khóa từ biến môi trường `BLOOMERY_GATEWAY_KEY`, resume bằng session id, giải nén skill và truyền MCP server, và tự đọc `AGENTS.md`. `allowedTools` (tên theo Claude Code) được áp dụng hoặc bị từ chối ngay trong `Prepare`: `codex` cài một hook PreToolUse chặn mọi tool của Codex không được ánh xạ từ danh sách đó (và giới hạn MCP server bằng `enabled_tools`), từ chối pattern như `Bash(mvn *)`; `opencode` ghi luật `permission` (cấm tất cả, đặt rõ từng permission đã biết, `Bash(p)` thành pattern lệnh, MCP thành `<server>_<tool>`) và từ chối pattern trên tool khác. `codex` truyền `outputsSchema` qua `--output-schema` và trả câu trả lời cuối thành `RunResult.Outputs` (`ignoreOutputsSchema` để tắt); với `opencode` agent ghi `.bloomery/outputs.json`. Model của gateway được mô tả trong `harnessConfig.<tên>.models` (`contextWindow`, `maxOutputTokens`, `pricing` tính USD trên 1 triệu token, `reasoningEffort` cho Codex): Codex nhận context window và nén ngữ cảnh ở 90% của nó, harness tự tính chi phí; OpenCode nhận giới hạn và giá rồi tự báo chi phí. `maxTurns` là giới hạn step của OpenCode; Codex không có (chỉ ghi log). Profile `cli` vẫn là con đường chung.

### 15.3 Đầu ra có cấu trúc

Agent được hướng dẫn (qua prompt hệ thống do Bloomery thêm) ghi `.bloomery/outputs.json` nếu workflow cần outputs, ví dụ `openQuestions`. Nếu node khai báo `outputsSchema`, runner thêm schema vào prompt hệ thống đó, với mọi harness, và cũng chuyển nó qua `harness.Config.OutputsSchema`: harness nào có CLI ép được câu trả lời cuối của agent theo một JSON Schema thì trả câu trả lời đó trong `RunResult.Outputs`, và runner dùng nó thay cho file. Dù outputs đến từ đâu (file của agent, câu trả lời của harness, hay file của script), runner đều validate trước khi commit; không khớp, hoặc thiếu file trong khi schema bắt buộc một trường, thì task thất bại với `outputs_invalid`. Admission từ chối `outputsSchema`, `form`, `items` của input hoặc `jsonSchema` của loại artifact trong pack nếu không biên dịch được. Schema được biên dịch ở một nơi duy nhất, `pkg/schema`, và nơi đó từ chối `$ref` trỏ ra ngoài schema, nên schema không thể đọc file hay URL.

---

## 16. Model gateway và ngân sách

### 16.1 Gateway

```go
// pkg/plugin/gateway
type Gateway interface {
    Info() Info                                                 // name, authoritativeUsage, usageDelay
    IssueKey(ctx context.Context, req KeyRequest) (Key, error)  // theo task: maxBudgetUsd, allowedModels, ttl; Key.Providers
    Usage(ctx context.Context, keyID string) (Usage, error)     // a revoked key's too
    RevokeKey(ctx context.Context, keyID string) error
}
```

- `passthrough` (v0.1): không có gateway thật. Runner dùng khóa nhà cung cấp cấu hình sẵn: `providerKey: {env, baseURL}` trong runner.yaml chỉ tên biến môi trường chứa khóa và, nếu cần, endpoint (khi đó tên egress `gateway` trỏ tới host của nó). Khóa do gateway phía server cấp luôn được ưu tiên. Chi phí lấy từ harness. Chỉ dùng cho dev.
- `litellm` (v0.1): dùng admin API của LiteLLM để tạo virtual key có trần ngân sách và danh sách model. Usage lấy từ gateway là **nguồn chi phí chính thức**.
- Cách hiện thực (M6): server cấp key khi runner lease một task agent, không bao giờ nằm trong JobSpec: key đi trong `Credentials` của lease (`gatewayUrl`, `gatewayKey`), ngoài digest được ký. Trần là `budget.maxUsd` của JobSpec, danh sách model là model của agent. Task chỉ lưu id của key (`tasks.gateway_key_id`, token đã băm của LiteLLM); lease mới thu hồi key của lease trước. Lúc `CompleteTask`, nếu `Info().AuthoritativeUsage` là true, số tiền key đã tiêu thay cho chi phí harness báo (cả hai được giữ trong kết quả task) và key bị thu hồi sau đó. Runner đưa URL và key cho harness, và phân giải tên egress `gateway` thành host của URL nếu `egressNames` không khai báo. Master key của LiteLLM lấy từ biến môi trường (`masterKeyEnv`, mặc định `LITELLM_MASTER_KEY`).
- Cách hiện thực (ADR 0049): key cấp cho một model nêu các nhà cung cấp (provider) mà gateway định tuyến model đó tới (`Key.Providers`, đã sắp xếp; LiteLLM đọc từ `GET /model_group/info`, passthrough không nêu gì). Lease mang danh sách này (`Lease.model_providers`) và runner ký nó vào attestation của task dưới tên `modelProviders`. Tra cứu thất bại thì việc cấp key thất bại, lease được thử lại, thay vì ký attestation thiếu thông tin.
- Cách hiện thực (ADR 0066): gateway ghi spend theo lô thì báo spend trễ, nên usage đọc lúc task hoàn tất có thể thiếu các lần gọi cuối (LiteLLM ghi spend mỗi `proxy_batch_write_at`, mặc định 10 giây, cộng độ lệch ngẫu nhiên). `Info().UsageDelay` cho biết trễ tối đa bao lâu; nếu lớn hơn 0, lúc hoàn tất con số chỉ là tạm tính (`tasks.usage_settles_at` = thời điểm hoàn tất + delay). Một settler chạy trên mọi replica (15 giây một lần, nhận việc bằng `FOR UPDATE SKIP LOCKED`) đến hạn thì đọc lại `Usage`, đặt chi phí của task, cộng phần chênh lệch lên node, run và run cha, đánh thức run, và ghi audit `task.usage_settled` cùng event `dev.bloomery.task.usage_settled` (`provisionalUsd`, `settledUsd`) trong một transaction. Đọc thất bại thì thử lại sau một khoảng delay; quá 24 giờ thì task giữ chi phí tạm tính (`task.usage_unsettled`). `Usage` đọc được cả key đã thu hồi (`ErrUnknownKey` chỉ dành cho key chưa từng cấp), nên key vẫn bị thu hồi lúc hoàn tất. LiteLLM cộng spend log của key (`GET /spend/logs?api_key=`), vì `/key/info` đóng băng spend của key đã xóa tại thời điểm xóa; `usageDelay` trong config mặc định 2m, trên giới hạn 90 giây mà chính LiteLLM đặt cho một lần ghi spend.
- Cách hiện thực (ADR 0068): key chỉ sống khi lease của nó còn sống. Mỗi key được cấp đều ghi vào `gateway_keys` (id, task, lease, hạn dùng, `revoked_at`) trong cùng transaction đặt `tasks.gateway_key_id`. Ngoài việc thu hồi lúc `CompleteTask` và khi có lease mới, vòng upkeep chung với settler thu hồi mọi key chưa hết hạn mà task không còn giữ lease của nó (bị requeue sau khi hết hạn, bị hủy, fail vì `lost`, hoặc đã được lease lại), mỗi lượt 64 key, lỗi thì thử lại; `ErrUnknownKey` được coi là đã thu hồi. Nhờ vậy runner đã mất lease không thể tiếp tục tiêu tiền cho tới hết TTL của key. Tiền tiêu qua các key đó được tính theo ADR 0069.
- Cách hiện thực (ADR 0069): tiền tiêu của mọi lease đều được tính, và việc settle làm theo từng key. `gateway_keys` có `charged_usd`, `ended_at` và `settles_at`; cột `tasks.usage_settles_at` bị bỏ. `CompleteTask` cộng chi phí của lease vào task (không còn ghi đè) và ghi nó làm `charged_usd` của key, với `settles_at` = lúc hoàn tất + `UsageDelay`; key bị thu hồi vì lease kết thúc theo cách khác thì có `settles_at` = lúc thu hồi + `UsageDelay`. Settler claim các key đến hạn, đọc `Usage`, cộng `spend − charged_usd` vào task rồi cộng dồn lên node, run và các run cha, đánh thức run, và ghi `task.usage_settled` (kèm `leaseId`); chỉ số liệu của lease hoàn tất mới thay `result.gatewayUsage`. Khi gateway không có `AuthoritativeUsage` thì key không được tính tiền. Khi một task đã có key cũ được lease lại dưới budget có trần, trần của key mới là `maxUsd` trừ số tiền các key cũ đã tiêu (đọc ngay lúc đó, ít nhất bằng `charged_usd`); đọc lỗi thì lease thất bại, còn nếu không còn gì thì task fail với `budget_exceeded` (audit `task.budget_spent`) thay vì nhận key.

### 16.2 Ngân sách

- Trần ở hai cấp: run (`budget.runUsdMax`) và node (`budget.nodeUsdMax`). Project có thể đặt thấp hơn trần.
- Trước khi enqueue task: `remaining = min(nodeCap − nodeCost, runCap − runCost)`. Nếu `remaining ≤ 0` thì node chuyển `blocked(budget)` và phát event `budget.exceeded`.
- Virtual key của task được tạo với `maxBudgetUsd = remaining`, nên **gateway chặn cứng** ngay cả khi agent chạy vượt.
- Sau mỗi task: cộng chi phí (ưu tiên số của gateway) vào node, rồi cộng dồn lên run và run cha; số của gateway đến trễ thì cộng phần chênh lệch sau (ADR 0066).
- Gỡ chặn: project owner tăng ngân sách node hoặc run, nhưng vẫn ≤ trần `mandatory`. Hành động này được ghi audit và inbox. Node trở về `ready`.
- Cách hiện thực (M6): `nodeCost` cộng mọi lượt (visit) của cùng node key, nên node bị gate hoặc lần từ chối gửi quay lại vẫn giữ số đã tiêu; `runCost` gồm cả run con. Chỉ task agent bị tính ngân sách; phần còn lại đi vào JobSpec dưới dạng `budget.maxUsd` và là trần của key gateway. Node bị chặn có trạng thái `blocked` với mã lỗi `budget_exceeded`, run vẫn `running`, và node xuất hiện trong inbox của project owner (`kind: budget`). `InboxService.RaiseBudget` (`bloomery inbox raise-budget RUN --usd N [--node KEY]`) đặt `node_instances.budget_usd` hoặc `runs.budget_usd`, giá trị này thay cho giá trị policy, kể cả ở các lượt sau. Giá trị vượt trần `mandatory` (các tầng của run cộng tầng riêng của node) bị **từ chối, không kẹp** (§10), giá trị không còn gì để tiêu cũng vậy; gọi lại với cùng giá trị thì không làm gì. Việc nâng trần được ghi audit (`run.budget.raise`), phát `dev.bloomery.budget.raised`, và đưa node bị chặn về `ready`; reconciler chặn lại nếu một trần khác vẫn cạn.
- Cách hiện thực (ADR 0073): task bị gateway chặn giữa chừng cũng làm node bị chặn thay vì làm run fail. CLI agent thoát với lỗi khi gateway từ chối key đã hết ngân sách (Claude Code 2.1 in lỗi `budget_exceeded` của LiteLLM làm kết quả và thoát mã 1); harness báo `RunResult.BudgetExceeded` (`harness.BudgetRefusal` nhận ra lời từ chối; `claude-code` đọc từ kết quả của CLI, `codex` từ turn thất bại, `opencode` từ các event lỗi, còn `cli` từ các event mà profile coi là thất bại và phần cuối stderr của CLI, `harnesskit.Stderr`; Aider không để lộ dấu hiệu nào), và runner fail task với mã `budget_exceeded`. Khi task agent fail với mã đó, hoặc fail khi số đã ghi nhận đã chạm trần, và có trần áp dụng, node chuyển `blocked(budget)` kèm `budget.exceeded` (`gatewayRefused: true` khi là lời từ chối). Lời từ chối được tính cả khi số đã ghi nhận vẫn dưới trần, vì usage của gateway chốt sau khi task xong (ADR 0066). Sau khi nâng trần, node nhận task mới: attempt = attempt gần nhất + 1, idempotency key `<run>/<node>/<attempt>`. Lần chạy mới bắt đầu từ nhánh của run; lần đã fail không push gì.

---

## 17. Kiểm chứng (verification)

### 17.1 Vòng tự sửa trên runner

```
agent.Run(prompt)
round = 0
loop:
    kết quả = chạy checks theo thứ tự [build, test, contract, ...requiredChecks]
    if tất cả pass: break
    if round == maxFixRounds hoặc ngân sách hết: fail (giữ lại report)
    agent.Resume(session, "Kiểm chứng thất bại:\n" + tóm tắt lỗi (cắt gọn, tối đa N KB))
    round++
→ verify-report.json {checks:[{name, status, durationMs, logRef}], fixRounds, result}
```

- Checks chạy **trong sandbox nhưng do runner điều khiển**: agent không chọn lệnh, lệnh lấy từ JobSpec.
- **Chống agent sửa test và luật kiểm:** `verify.protectedPaths` (glob) trong JobSpec là hợp của `Project.spec.verify.protectedPaths` và trường chính sách `verify.protectedPaths`, nên tổ chức hay unit có thể bảo vệ cấu hình lint và test kiến trúc ở mọi project. Runner liệt kê thay đổi trong workspace bằng git, bên ngoài sandbox, bỏ qua những file nó không bao giờ commit (thư mục state của harness `.bloomery/harness/`, `.bloomery/outputs.json`, `knowledge.md`, `lessons.json`), nên glob như `**/*.md` không dính file hướng dẫn mà harness tự ghi. Với `verify.onProtectedChange: fail` (mặc định), chạm file được bảo vệ sau bất kỳ vòng agent nào thì task thất bại với `protected_path_modified`. **Đã làm (ADR 0040):** với `review` và có `verify.protectedReviewRoles`, các vòng vẫn tiếp tục; những file được bảo vệ có trong thay đổi cuối cùng được commit và push, được báo trong `TaskResult.protected_changes` và trong attestation (`protectedPathsCheck: review`, `protectedChanges`), còn diff của chúng được tải lên thành artifact `protected-changes`. Server đối chiếu danh sách với JobSpec đã lease và lưu kèm các vai trò lấy từ chính JobSpec đó. Node sau đó chờ ở `waiting_approval` cho tới khi mỗi vai trò có một người giữ vai trò ấy duyệt (mỗi lần duyệt ghi vai trò nó được tính cho, `approvals.role`); người khởi chạy run và người mà node chạy thay không được quyết định. Duyệt xong thì thêm `outputs.protectedReview: {files, approvedBy}`; từ chối thì node thất bại với `protected_change_rejected`. `review` mà không có vai trò nào thì coi như `fail`. Task script và integrate không bị kiểm. Một item của foreach được gọi là `key[index]` khi quyết định. Các lần duyệt này chưa được đăng lên chat.
- **Check rules từ pack (ADR 0050):** các file mà check đọc (cấu hình lint, luật kiến trúc, ngưỡng) có thể nằm trong pack thay vì trong repository mà agent sửa. `Pack.spec.checkRules.digest` ghim một bundle đã đẩy bằng `bloomery check-rules push`; admission từ chối digest mà server không có, và đổi luật nghĩa là một revision mới của Pack. Snapshot của run đóng băng `checkRules` (pack → digest) cho mọi pack mà project dùng, và phần verify của JobSpec liệt kê chúng thành `rules: [{pack, digest}]` (task agent, và task integrate có verify hoặc sửa xung đột), nên digest của JobSpec cho biết task được kiểm bằng luật nào. Runner tải từng bundle (`FetchCheckRules`, chỉ digest mà JobSpec đang lease nêu), kiểm digest, ghi ra ngoài workspace và mount read-only tại `/bloomery/check-rules/<pack>`, đường dẫn nằm trong `$BLOOMERY_CHECK_RULES`; lệnh verify đọc luật từ đó. Sandbox provider không cưỡng chế được mount read-only thì từ chối nó (`sandbox.ErrNotSupported`), nên sandbox process không chạy được task có check rules.
- **Holdout check (ADR 0058):** `Pack.spec.holdout: {digest, run}` ghim một bundle các check mà agent không bao giờ thấy, được push bằng `bloomery holdout push` và lưu cùng chỗ với check rules; admission từ chối digest mà server không có, hoặc lệnh rỗng. Snapshot của run đóng băng `holdouts` (pack → `{digest, run}`), và JobSpec của task **agent** liệt kê chúng trong `verify.holdouts: [{pack, digest, run}]`. Có holdout thì bước sandbox mới (ADR 0051) tự bật: chỉ sau khi sandbox của agent bị huỷ, runner mới tải các bundle (`FetchCheckRules`, chỉ những digest mà JobSpec đã lease nêu tên) và mount read-only tại `/bloomery/holdout/<pack>` trong sandbox mới, không bao giờ trong sandbox của agent. Sau khi các check của project pass trong sandbox mới (khi bật `verify.freshSandbox`), lệnh `run` của từng pack chạy trong work tree của commit, với `$BLOOMERY_HOLDOUT` trỏ tới thư mục của pack. Output của lệnh bị bỏ đi; log task chỉ ghi `passed` hoặc `failed`, còn attestation ghi `holdouts: [{pack, digest, passed, durationMs}]`. Thất bại thì task fail với `holdout_failed`, không có gì được push, và không có vòng sửa. Task integrate không chạy holdout.
- **Secret không bao giờ lên nhánh (ADR 0032):** trước khi task agent hay script commit, runner quét các file task đã thay đổi bằng bộ luật mặc định của Betterleaks. Comment `gitleaks:allow`/`betterleaks:allow` trong file bị bỏ qua, và thư mục trạng thái của harness không được quét vì không bao giờ được commit. Phiên bản dependency có khóa là tên package kết thúc bằng "password" hay "passwd" (`"parse-passwd": "^1.0.0"` trong lockfile) không bị coi là phát hiện (bản sửa của chính Betterleaks, được đưa về trước, ADR 0032). Lockfile và `node_modules` cũng được quét: danh sách đường dẫn bỏ qua của Betterleaks không được áp dụng, vì agent cũng ghi vào các đường dẫn đó. Có phát hiện thì task thất bại với `secret_detected` và không có gì được push. Thông báo lỗi chỉ ghi `path:line (rule)`, không bao giờ ghi secret. `Project.spec.verify.secretAllow` (glob) liệt kê các đường dẫn fixture được bỏ qua; danh sách này tới runner qua phần `scan` của JobSpec. Attestation của task ghi `secretScan: passed|failed`.
- **Secret đã có sẵn trong repository (ADR 0054):** trước khi tạo sandbox cho một task agent, runner quét theo cùng cách các file git theo dõi trong checkout của task (cùng bộ luật và cùng các trường hợp bỏ qua, theo từng lô tối đa 32 MiB), và nhớ kết quả trong bộ nhớ theo base commit và danh sách allow. Policy `scan.onBaseSecret` (ordered `off` < `warn` < `fail`, mặc định `warn`) quyết định: `warn` ghi các phát hiện vào log task và agent vẫn chạy; `fail` làm task thất bại với `base_secret_detected` trước khi agent bắt đầu. Task script và integrate không được quét. Attestation ghi `baseSecretScan: {commit, result: passed|warned|failed, findings}`.
- **Secret không lọt vào log hay báo cáo (ADR 0033):** runner cắt output theo dòng và thay mọi secret mà cùng bộ phát hiện tìm thấy bằng `[REDACTED]` trước khi log task rời runner; lô nào không kiểm được thì bị giữ lại. Output của các check trong verify report được xóa secret trước khi tải lên; các vòng sửa của agent vẫn thấy đầy đủ bên trong sandbox.
- **Check không làm đổi work tree (ADR 0065):** trước khi chạy check ở mỗi vòng, runner ghi lại tree mà work tree sẽ commit (dùng index tạm, không đụng index của task); sau đó xóa file check tạo thêm và khôi phục file check đã sửa hoặc xóa. Nhờ vậy bytecode, coverage hay output build không lọt vào commit, và vòng sửa bắt đầu từ chính kết quả của agent. File bị `.gitignore` loại và git không theo dõi thì giữ nguyên. Task log ghi những file đã khôi phục; lỗi ở bước này là `workspace_failed`.
- Chi tiết (ADR 0013): check chuẩn không có lệnh của project thì `skipped`, check bắt buộc mà thiếu lệnh thì task fail với `check_missing`; mọi check đều chạy ở mỗi vòng; report được upload thành artifact `verify-report` (không bao giờ commit), kể cả khi task fail; protectedPaths (glob có `**`) được kiểm sau mỗi vòng agent, dù có bật verify hay không, và fail ngay; mã lỗi `verify_failed`, `check_missing`, `protected_path_modified`.

### 17.2 Kiểm chứng độc lập

Kết quả của runner phục vụ **sửa nhanh**. Nguồn sự thật là **CI độc lập** (node `wait` chờ signal pipeline). Attestation của run ghi cả hai: kết quả runner và kết quả CI.

- **Sandbox mới (ADR 0051):** với policy `verify.freshSandbox` (JobSpec `verify.freshSandbox`), khi vòng sửa đã pass, runner commit cục bộ, hủy sandbox của agent rồi kiểm lại commit trong một work tree mới (`git worktree add`: chỉ có file đã commit) và một sandbox mới từ cùng template, có check rules và egress của JobSpec nhưng không có MCP gateway, sau khi chạy lại setup của template và data plan. Chỉ commit pass mới được push; lần chạy này là verify report (`freshSandbox: true`) mà attestation bao phủ. Fail ở đây thì task fail với `verify_failed`, không có vòng sửa. Task integrate làm tương tự khi một agent đã giải xung đột trong sandbox của nó. `task.timeoutMinutes` giới hạn chung mọi sandbox của một task.

### 17.3 Hợp đồng artifact

- `produces: [spec]` cùng định nghĩa `artifactTypes` trong pack (đường dẫn, `requiredHeadings`, JSON Schema cho artifact dạng JSON/YAML).
- Snapshot của run đóng băng các loại artifact của pack. Trong JobSpec, mỗi mục `produces` thành `{type, path}`: tên trùng một loại artifact của pack thì lấy path của loại đó; mục khác tự nó là đường dẫn tương đối trong workspace (ADR 0012). Artifact đã khai báo mà không có thì task thất bại.
- Kiểm tra hợp đồng là một check tiêu chuẩn (`contract`), hiện thực trong runner, không gọi LLM.

---

## 18. Chiến lược nhánh và tích hợp SCM

### 18.1 Nhánh

- Mỗi run có nhánh tích hợp `bloomery/run-<shortid>`, tạo từ `project.defaultBranch` ở commit lúc tạo run (ghi vào snapshot là `baseCommit`). Chỉ đọc `baseCommit` khi workflow có node `agent`, `script`, `foreach` hoặc `action`; lần push đầu tiên của runner tạo nhánh run từ commit đó (ADR 0012).
- Node agent hoặc script tuần tự: làm việc trực tiếp trên nhánh run (`baseRef = pushRef = nhánh run`).
- Node con của foreach: mỗi con một nhánh `bloomery/run-<id>-<node>-<visit>-<index>` tạo từ nhánh run (nhánh anh em với nhánh run: git không thể có cùng lúc `x` và `x/y`; ADR 0020).
- Sau khi mọi con của foreach thành công, engine enqueue một **task hệ thống `integrate`**. Runner merge tuần tự các nhánh con vào nhánh run (`git merge --no-ff`, theo thứ tự index).
  - Có xung đột: theo `integrate.onConflict`: `fail` (node failed, report các file xung đột) hoặc `agentFix` (chạy agent sửa xung đột với prompt chuẩn).
  - **`agentFix` (ADR 0047):** chỉ dùng được khi template của foreach là node `agent`. JobSpec của task integrate mang phần agent của template đó với prompt cố định `engine.ConflictFixPrompt`, theo policy hiệu lực của foreach, `sandbox` và `dataPlan` của template, và ngân sách model giới hạn như task agent; task cần runner có harness đó. Khi xung đột, runner giữ nguyên merge đang dở và chạy agent một lần trong sandbox (mount work tree, thư mục git ở ngoài), báo nhánh và các file xung đột. Sau đó, ngoài sandbox, runner yêu cầu: không còn dấu `<<<<<<<`/`>>>>>>>` trong các file đó, agent không sửa protected path nào (luôn fail, không có review), và quét secret các file agent sửa không thấy gì; rồi commit merge kèm trailer của task. Bất kỳ lỗi nào cũng làm task thất bại với `merge_conflict` và không push gì; hết ngân sách thì không chạy agent. `outputs.resolved` và `conflictsResolved` trong attestation liệt kê `{branch, files}` cho mỗi merge đã giải. Có `integrate.verify` thì check chạy một lần trên commit cuối, trong cùng sandbox.
  - Cách hiện thực (M7): task integrate chạy trên runner, không cần sandbox (chỉ git). Mỗi merge commit mang trailer của task, nên task bị lease lại sau khi đã push sẽ dùng lại kết quả. Khi conflict, merge bị hủy, không push gì, và task thất bại với mã `merge_conflict` và thông điệp `merging <branch> into <run branch> conflicts in: <files>`, thông điệp này thành lỗi của foreach và của run.
  - **Kiểm tra sau integrate (ADR 0045):** khi foreach đặt `integrate.verify: true`, hoặc policy bật `verify.afterIntegrate`, task integrate chạy các check trên merge commit trước khi push: build, test, contract (bỏ qua vì không tạo artifact), rồi `verify.requiredChecks`, với `verify.commands` của project, trong sandbox dựng từ `sandbox` và `dataPlan` của template foreach, theo policy hiệu lực của foreach (mức isolation của nó cũng quyết định runner nào nhận task). Không có vòng sửa. Check thất bại thì task thất bại với `integrate_verify_failed` và không push gì; dù đạt hay không, verify report vẫn được tải lên và tóm tắt trong attestation của task.
- **Phát hiện trôi nhánh:** trước khi integrate và trước khi mở MR, so sánh `defaultBranch` hiện tại với `baseCommit`. Khác nhau thì phát event `branch.moved` và áp `spec.onBaseMoved: ignore | rebase | fail` (mặc định `ignore`, MR sẽ tự báo xung đột).
  - Cách hiện thực (M7): được kiểm bởi task integrate (trên runner, so với default branch vừa fetch) và bởi `scm.openMergeRequest` (trên server, qua `GetBranchHead`). Task báo `outputs.baseMoved {defaultBranch, baseCommit, head}` và server phát `dev.bloomery.branch.moved` khi ghi kết quả. `onBaseMoved: fail` làm task (và node, run) thất bại với mã `base_moved`; `ignore` thì tiếp tục. `rebase` chưa có ở v0.1 (schema chỉ nhận `ignore | fail`; BACKLOG).

### 18.2 SCMProvider

```go
type SCMProvider interface {
    Info() SCMInfo
    IssueToken(ctx context.Context, repo RepoRef, scope TokenScope) (Token, error) // ngắn hạn, giới hạn prefix nhánh nếu SCM hỗ trợ
    RevokeToken(ctx context.Context, repo RepoRef, tokenID string) error             // ADR 0070; Token.ID, idempotent; ErrTokenNotHeld
    OpenMergeRequest(ctx context.Context, req MRRequest) (MR, error)
    CommentMergeRequest(ctx context.Context, mr MRRef, body string) error
    CommentIssue(ctx context.Context, repo RepoRef, number, body string) error   // ADR 0029
    GetBranchHead(ctx context.Context, repo RepoRef, branch string) (string, error)
    SetCommitStatus(ctx context.Context, repo RepoRef, status CommitStatus) error // ADR 0060; ErrNotSupported nếu không có status
    VerifyInboundWebhook(r *http.Request) (InboundEvent, error) // signal, hoặc sự kiện issue (ADR 0029)
}
```

- `local` (v0.1): repo bare trên đĩa, "MR" lưu thành bản ghi trong DB. Dùng cho e2e test.
- `gitlab` (v0.1): project access token hoặc service account, MR API, xác minh webhook bằng `X-Gitlab-Token`, map pipeline event thành signal `ci.pipeline.succeeded|failed` với payload `{ref, sha, pipelineId}`.
  - Cách hiện thực (M7): cấu hình `{url, tokenEnv (GITLAB_TOKEN), webhookSecretEnv (GITLAB_WEBHOOK_SECRET), tokenMode: service | projectToken, timeout}`; secret được nêu tên bằng các khóa `*Env` và đọc qua host (ADR 0038). `projectToken` tạo một token Developer `write_repository` cho mỗi lease (GitLab tính hạn theo ngày; token không giới hạn được theo tiền tố nhánh, nên hãy bảo vệ default branch). Runner đưa token cho git qua HTTP Basic (`oauth2:<token>`: `scm.Token.GitUser` nêu user name khác khi provider cần, và lease mang nó trong `Credentials.scm_token_user`; ADR 0061). GitLab không có idempotency key: key được giữ thành marker ẩn trong mô tả MR và các MR đang mở của cùng cặp nhánh được tìm trước. Chỉ pipeline đã kết thúc (`success`, `failed`) mới map thành signal (payload kèm `status`; pipeline của tag không có nhánh); merge request đã merge map thành `scm.mr.merged`; nhãn được thêm vào issue (Issue Hook) và comment mới trên issue (Note Hook), kể cả loại confidential, map thành `InboundEvent.Issue` (ADR 0056: tập nhãn trước và sau cho ra `AddedLabels`; comment trên merge request, comment được sửa và system note bị bỏ qua; tác giả issue được tra theo id khi không phải là sender); các event hợp lệ khác trả `ErrIgnoredEvent` và được nhận với 202. Test dùng API giả trong bộ nhớ `gitlabtest`; `TestRealGitLab` chạy các lệnh chỉ đọc khi đặt `GITLAB_URL`, `GITLAB_TOKEN` và `GITLAB_TEST_PROJECT`.
- `github` (ADR 0028): GitHub hoặc GitHub Enterprise Server qua REST API. Config `{apiURL (https://api.github.com), tokenEnv (GITHUB_TOKEN), appId, privateKeyEnv (GITHUB_APP_PRIVATE_KEY), webhookSecretEnv (GITHUB_WEBHOOK_SECRET), ciApp (github-actions), ciWorkflows, timeout}`; secret được nêu tên bằng các khóa `*Env` và đọc qua host (ADR 0038). Có `appId` thì provider xác thực như một GitHub App: tìm installation theo từng repository và cấp installation token chỉ cho repository đó, `contents: read, pull_requests: write, issues: write, actions: read, checks: write` cho lời gọi của chính nó (có cache) và chỉ `contents: write` cho runner ở mỗi lease, nên credential của agent không mở hay merge được pull request. Không có `appId` thì dùng token cho cả hai, như chế độ `service` của GitLab. Token không giới hạn được theo tiền tố branch; hãy bảo vệ branch mặc định bằng ruleset. Idempotency dùng cùng marker ẩn trong body như GitLab; `MR.ID` là số pull request. Webhook: `X-Hub-Signature-256` (HMAC-SHA256 của body), `X-GitHub-Delivery` làm delivery id; với GitHub Actions (`ciApp` mặc định) một `workflow_run` đã hoàn tất quyết định cho cả commit của nó (ADR 0035): run kết thúc `failure|timed_out|cancelled|action_required|startup_failure` ánh xạ ngay thành `ci.pipeline.failed`, còn khi mọi workflow run trên commit (chỉ những workflow có tên trong `ciWorkflows`, nếu đặt) đã hoàn tất với `success|skipped|neutral` thì run cuối ánh xạ thành `ci.pipeline.succeeded`, nhờ liệt kê các run của commit; payload có các khóa như GitLab (`pipelineId` là id của workflow run) cộng thêm `name` và `url`. Với `ciApp` khác, `check_suite` đã hoàn tất của app đó tự ánh xạ một mình, cùng các kết luận trên; pull request đã merge ánh xạ thành `scm.mr.merged`; issue được gắn nhãn hoặc comment mới trên issue được map thành `InboundEvent.Issue` (ADR 0029); mọi thứ khác bị bỏ qua. Test dùng API giả trong bộ nhớ `githubtest`, có kiểm JWT của App và quyền của token.
- `bitbucket` (ADR 0061): Bitbucket Cloud qua REST API 2.0. Config `{apiURL (https://api.bitbucket.org/2.0), tokenEnv (BITBUCKET_TOKEN), webhookSecretEnv (BITBUCKET_WEBHOOK_SECRET), ciKeys, timeout}`; secret được nêu tên bằng các khóa `*Env` và đọc qua host (ADR 0038). Token là access token cấp repository, project hoặc workspace (bearer; không hỗ trợ app password và API token cá nhân); `IssueToken` đưa chính token đó cho runner kèm `GitUser: x-token-auth`, user name mà Bitbucket nhận access token qua HTTPS, như chế độ `service` của GitLab, và token không giới hạn được theo tiền tố branch: hãy hạn chế push vào nhánh chính. `GetBranchHead` phân biệt nhánh không có với repository không có bằng cách đọc repository khi gặp 404. Idempotency dùng cùng marker ẩn trong mô tả như GitLab, tìm trong các pull request đang mở của cùng hai nhánh (bộ lọc `q`); `MR.ID` là id của pull request và `MR.SourceSHA` là head của nhánh đã đọc trước (pull request chỉ hiện hash rút gọn). `SetCommitStatus` gửi một build status với `key` = `name` = tên status, `SUCCESSFUL|FAILED`, tiêu đề làm description, liên kết làm `url` và nhánh làm `refname`; Bitbucket ghi đè status có cùng key. `CommentIssue` trả `ErrNotSupported`: Bitbucket Cloud đã bỏ issue tracker cùng API của nó (20/8/2026), nên không có trigger từ issue; comment trên pull request không phải sự kiện issue vì Bitbucket đánh số pull request riêng. Webhook: `X-Hub-Signature` phải là `sha256=` + HMAC-SHA256 dạng hex của body (phương thức khác bị từ chối), `X-Request-UUID` là delivery id. Sự kiện build status (`repo:commit_status_created|updated`) quyết định CI của commit như ADR 0035: `FAILED|STOPPED` ánh xạ ngay thành `ci.pipeline.failed`, `SUCCESSFUL` thành `ci.pipeline.succeeded` khi mọi build status được tính khác trên commit đều `SUCCESSFUL` (nhờ liệt kê chúng), `INPROGRESS` bị bỏ qua; mọi key đều được tính trừ `bloomery/evidence`, hoặc chỉ các key trong `ciKeys`. Hash lấy từ `links.commit.href`, nhánh từ `refname`, và payload có các khóa như GitLab (`pipelineId` là key của build status) cộng thêm `name` và `url`. `pullrequest:fulfilled` ở trạng thái `MERGED` ánh xạ thành `scm.mr.merged` (`sha` có thể bị rút gọn); mọi thứ khác bị bỏ qua. Test dùng API giả trong bộ nhớ `bitbuckettest`; `TestRealBitbucket` chạy các lời gọi chỉ đọc khi có `BITBUCKET_TOKEN` và `BITBUCKET_TEST_REPO`.
- Token của lease bị thu hồi (ADR 0070): `scm.Token.ID` định danh một token mà provider thu hồi được (không phải secret; rỗng khi không có gì để thu hồi), và `RevokeToken` thu hồi nó; token đã bị thu hồi, đã hết hạn hoặc đã bị xóa đều tính là đã thu hồi. `gitlab` thu hồi token `projectToken` (`DELETE /projects/:id/access_tokens/:token_id`, ở mọi chế độ); `github` với App thu hồi các installation token mà nó đã tạo bằng `DELETE /installation/token`, xác thực bằng chính token đó, thứ chỉ instance đã tạo ra nó giữ trong bộ nhớ đến khi hết hạn, nên một replica khác hoặc một instance vừa khởi động lại trả `ErrTokenNotHeld` (ID là thời điểm hết hạn cộng một phần ngẫu nhiên); token cấu hình sẵn (`gitlab` `service`, token của `github`, `bitbucket`) và `local` không có ID. Server ghi mỗi token có ID vào `scm_tokens` (provider, ID, task, lease, URL repository, hạn dùng, `attempted_at`, `revoked_at`; không bao giờ ghi giá trị) ngay sau `IssueToken`, và thu hồi ngay nếu ghi thất bại. Một token đến hạn thu hồi khi task của nó không còn giữ lease đó (phép kiểm của ADR 0068): `CompleteTask` và một lease mới thu hồi ngay các token đến hạn của task, còn vòng bảo trì lease (`RunLeaseUpkeep`, mỗi 15 s, cũng thu hồi key gateway và chốt usage) thu hồi phần còn lại, 64 token mỗi bước, token chưa thử bao giờ trước rồi đến token thử lâu nhất; lỗi được thử lại, `ErrTokenNotHeld` để replica đã cấp lo, token đã hết hạn không được thử. Qua gRPC, thêm `SCMToken.id` và `RevokeToken`; plugin build trước đó không trả ID.
- Tên signal dùng chung cho mọi provider (`scm.SignalPipelineSucceeded`, `scm.SignalPipelineFailed`, `scm.SignalMRMerged` trong `pkg/plugin/scm`), nên workflow chờ CI không phụ thuộc SCM.
- Khi mở MR: kèm mô tả tự sinh (tóm tắt run, liên kết bằng chứng). Sau khi có run attestation thì comment kết quả xác minh.
  - Cách hiện thực (M7): một vòng lặp trên server (`runs.MRCommenter`, mỗi replica một) giành một merge request mà run đã có run attestation và chưa có `verification_commented_at` (`FOR UPDATE SKIP LOCKED`), xác minh bundle của run bằng khóa của server, comment kết luận kèm số attestation và lệnh kiểm offline, rồi đánh dấu trong cùng transaction với audit `mr.comment` và event `dev.bloomery.mr.verification_commented`. Comment lỗi thì thử lại ở lượt poll sau; crash giữa lúc comment và commit thì comment lặp lại (ít nhất một lần).
- Status bằng chứng (ADR 0060): cùng lúc đó, `runs.MRChecker` (mỗi replica một, giành riêng theo `merge_requests.check_reported_at`, migration 0028) gọi `SetCommitStatus` trên commit mà merge request được mở tại đó (`source_sha`, `Ref` = nhánh nguồn của nó) với tên `bloomery/evidence` (`scm.EvidenceStatusName`), trạng thái `success` chỉ khi run thành công và bằng chứng xác minh được (ngược lại `failure`), một tiêu đề một dòng (`Evidence verified; run succeeded`), comment xác minh làm phần tóm tắt và, khi có `publicURL`, liên kết tới `<publicURL>/runs/<id>?tab=evidence` (trang run giữ tab trong URL); id của run là external id. `github` ghi một check run khi dùng App (lần lặp lại thì cập nhật check run của chính nó có cùng tên và external id; installation token có thêm `checks: write`) và một commit status khi dùng token (GitHub chỉ cho App ghi check run); `gitlab` ghi một external job vào pipeline của nhánh (description = tiêu đề, target URL = liên kết); `bitbucket` ghi một build status có key là tên status (description = tiêu đề, URL = liên kết), ghi đè khi lặp lại; `local` ghi lại trong thư mục git của repository. `ErrNotSupported` (kể cả plugin build trước ADR 0060, mà `Unimplemented` trơn được adapter đổi thành lỗi này) đánh dấu xong mà không ghi gì; lỗi khác thì thử lại sau 10s, nhân đôi tới 1h, không chặn các merge request khác, và sau 12 lần, hoặc ngay khi gặp `ErrNotFound`, thì bỏ cuộc với audit `mr.check.abandoned` và event `dev.bloomery.mr.check_abandoned` (`reason`: `attempts` hoặc `notFound`; lỗi được ghi log, không lưu). Thành công được audit là `mr.check` với event `dev.bloomery.mr.check_reported` trong transaction đánh dấu. Provider `gitlab` bỏ qua Pipeline Hook mà mọi job đều là `bloomery/evidence` (external pipeline GitLab tạo chỉ cho status này), nên status không bao giờ thành signal CI; trên GitHub `ciApp` không được trỏ tới chính App của Bloomery; `bitbucket` không bao giờ tính build status `bloomery/evidence` là CI.

---

## 19. Bằng chứng (evidence / attestation)

### 19.1 Định dạng

- Envelope **DSSE**: `payloadType = "application/vnd.in-toto+json"`, chữ ký trên `PAE(type, body)`, với `PAE = "DSSEv1" SP LEN(type) SP type SP LEN(body) SP body`.
- Payload là **in-toto Statement v1** (`_type: https://in-toto.io/Statement/v1`).
- `keyid` = `sha256` của public key (dạng hex, viết thường).

### 19.2 Ba loại statement

| Predicate type | Ký bởi | Subject | Predicate (tóm tắt) |
|---|---|---|---|
| `https://bloomery.dev/attestation/task/v0.1` | Runner | commit (`gitCommit`), các artifact (`sha256`) | `jobspecDigest`, `runnerId`, `isolation`, harness và phiên bản, model, `attempts`, `verifyReport` (digest + tóm tắt; `freshSandbox` khi các check chạy trong sandbox mới, ADR 0051), `usage`, `startedAt/finishedAt`, `protectedPathsCheck`, `protectedChanges` (ADR 0040), `secretScan`, `changes` (file, số dòng, truncated; ADR 0046: server từ chối kết quả khác với attestation), `conflictsResolved` (nhánh, file; ADR 0047), `modelProviders` (ADR 0049), `skills` (tên, digest, `source`; ADR 0076), `mcpServers` (tên, digest của spec, `source`: image hoặc URL; ADR 0049, 0076), `knowledge` (tài liệu đã đọc: source, scope, tài liệu, version, digest), `mcp` (số lần gọi mỗi tool) |
| `https://bloomery.dev/attestation/node/v0.1` | Server | digest của các task attestation | `runId`, `nodeKey`, `visit`, `approvals[]` (user, quyết định, thời điểm), `effectivePolicyDigest`, `budget` |
| `https://bloomery.dev/attestation/run/v0.1` | Server | digest của các node attestation, commit cuối, MR | `workflowRevision`, `snapshotDigest`, `source` (ADR 0041), `ciResult`, `cost`, `outcome` |

Chuỗi liên kết bằng digest: run → node → task → commit/artifact.

### 19.3 Signer

```go
type Signer interface {
    KeyID() string
    PublicKey() crypto.PublicKey
    Sign(ctx context.Context, payload []byte) ([]byte, error)
}
```

- `file` (v0.1): khóa Ed25519 trên đĩa. Chỉ dùng cho dev, hoặc cho runner khi đã có sandbox container trở lên.
- `kms` (v0.2), `sigstore` (v0.2, kèm Rekor tự host làm transparency log).

### 19.4 Xác minh

- `bloomery evidence export <runId> > bundle.json`: các envelope cùng public key của runner/server lúc đó (trust bundle).
- `bloomery verify bundle.json [--trust keys.json]`: chạy offline. Kiểm chữ ký, chuỗi digest, khớp commit (nếu có repo cục bộ) và in báo cáo.
- API `VerifyRun(runId)` làm việc tương tự ở phía server. UI hiển thị kết quả.
- Task attestation đến từ runner có `isolation: process` được đánh dấu **low-assurance** trong báo cáo xác minh.

### 19.5 Chi tiết bundle và chuỗi (cách hiện thực, ADR 0006)

- Digest mà attestation cha ghi là `sha256` của **payload** envelope con (byte của statement), hex chữ thường, nên ký lại không làm đổi chuỗi. Subject: `git+commit` (`{gitCommit: sha}`), `artifact:<name>` (`{sha256}`), `attestation:task/<taskId>` và `attestation:node/<nodeKey>` (`{sha256}`), `merge-request:<ref>`.
- Runner ký task attestation sau khi task xong, ngoài sandbox, và gửi kèm `CompleteTask` (cả task thất bại). Server từ chối kết quả không có attestation, hoặc envelope không được ký bằng khóa đã đăng ký của runner đó, hoặc predicate không ghi đúng task, run, runner, isolation và JobSpec digest của lease cùng kết quả thành/bại, hoặc subject không đúng bằng commit và artifact của kết quả. Attestation được lưu trong cùng transaction hoàn tất. Lease mang theo id của runner.
- Server ký node attestation trong transaction của engine kết thúc node đó (subject: mọi task attestation của node, mọi lần thử; predicate: visit, trạng thái, approval, digest của effective policy đã đóng băng, chi phí) và run attestation trong transaction kết thúc run (subject: các node attestation, commit mới nhất của task thành công, merge request; predicate: id revision của workflow, `sha256(JCS(snapshot))`, kết quả, chi phí). Khóa lấy từ `signer` trong server.yaml (mặc định: file signer tại `./.bloomery/server-key.pem`, tạo ở lần chạy đầu); mọi khóa đã dùng được giữ trong `server_keys`.
- CLI: `bloomery evidence export <runId> [-o file]`, `bloomery evidence verify-run <runId>` (phía server, dùng khóa server giữ), `bloomery verify <bundle> [--trust keys.json] [--repo dir] [--json]` (offline; `--trust` nhận một bundle, `{keys: [...]}` hoặc mảng khóa; mã thoát 1 khi không hợp lệ). `bloomery demo` ghi `evidence.json` vào thư mục của nó và tự kiểm.
- Bundle (`bloomery.dev/evidence/v0.1`): `{version, runId, attestations: [{kind, id, envelope}], keys: [{keyid, publicKey (PKIX DER), owner: server | runner:<id>, isolation}]}`. `kind`/`id` chỉ để định vị entry; mọi kiểm tra dựa trên payload đã ký.
- Xác minh từng entry: có chữ ký bằng khóa tin cậy, đúng payload type và statement type, predicate type khớp kind, `runId` khớp bundle, id đã ký khớp locator, đúng vai trò người ký (task: khóa của runner ghi trong predicate; node và run: khóa server), tùy chọn tra commit. Chuỗi: đúng một run; mọi subject attestation của run và node tồn tại với cùng digest; mọi task và node đều được tham chiếu. Lỗi được báo ở đúng entry gây ra; entry hỏng (chữ ký sai, không giải mã được, lỗi cú pháp JSON) được báo riêng, không kéo theo lỗi ở cha hay con.

---

## 20. Audit log

- Bảng append-only `audit_log`. Mỗi bản ghi có `hash = sha256(prev_hash || JCS(entry))`. Chuỗi hash tách theo org.
- Ghi audit trong cùng transaction với hành động: apply resource, start/cancel run, approve/reject, tăng ngân sách, đăng ký hoặc thu hồi runner, đổi quyền, cài plugin.
- Định kỳ (mặc định mỗi giờ) server ký **checkpoint** `{org, lastId, lastHash}` và lưu kèm. Plugin EventSink có thể đẩy checkpoint ra lưu trữ WORM.
- Quyền DB: role ứng dụng không có quyền `UPDATE/DELETE` trên `audit_log` (thiết lập trong migration).
- `bloomery audit verify` kiểm chuỗi hash và chữ ký checkpoint.
- Cách hiện thực (ADR 0006): checkpoint là một DSSE envelope (`application/vnd.bloomery.audit-checkpoint+json`) trên `{orgId, lastId, lastHash, at}`, ký bằng signer của server, lưu trong `audit_checkpoints`; server ký mỗi org một checkpoint lúc khởi động và mỗi `audit.checkpointInterval` (mặc định 1h) nếu đầu chuỗi đã đổi. Khi kiểm, server tính lại chuỗi, rồi kiểm chữ ký từng checkpoint với `server_keys` và chuỗi vẫn còn entry đã checkpoint với đúng hash đó, nên phần đuôi bị viết lại (tính lại hash) hoặc bị cắt đều bị phát hiện tại checkpoint. Migration 0006 thu hồi `UPDATE, DELETE, TRUNCATE` trên `audit_log` và `audit_checkpoints` khỏi `PUBLIC` và role chạy migration, và thêm trigger từ chối các lệnh đó kể cả với owner; chỉ superuser vượt qua được cả hai (`session_replication_role = replica`), và khi đó chuỗi sẽ lộ ra. Trên production, chạy server bằng role không phải superuser cũng không phải owner của bảng.

---

## 21. Sự kiện và webhook

- Định dạng **CloudEvents 1.0**, `type = dev.bloomery.<domain>.<action>`, ví dụ:
  - `dev.bloomery.run.started`, `dev.bloomery.run.completed`
  - `dev.bloomery.node.completed`
  - `dev.bloomery.approval.recorded`
  - `dev.bloomery.artifact.created`
  - `dev.bloomery.budget.exceeded`
  - `dev.bloomery.branch.moved`
  - `dev.bloomery.mr.verification_commented`
  - `dev.bloomery.mr.check_reported`, `dev.bloomery.mr.check_abandoned` (ADR 0060)
  - `dev.bloomery.runner.unhealthy`
  - `dev.bloomery.skill.pushed`, `dev.bloomery.skill.approved`, `dev.bloomery.mcp.approved` (ADR 0025, 0027)
  - `dev.bloomery.mcp.pin_mismatch`: MCP gateway của runner từ chối một tool chưa ghim hoặc thấy một tool đã ghim bị đổi; đồng thời ghi audit `mcp.pin_mismatch`
  - `dev.bloomery.identity.linked`, `dev.bloomery.identity.unlinked` (ADR 0029)
  - `dev.bloomery.schedule.skipped`, `dev.bloomery.schedule.rejected` (ADR 0036)
  - `dev.bloomery.approval.posted`: một yêu cầu duyệt đã được gửi lên chat (ADR 0037); cũng được audit là `chat.post`
- **Transactional outbox:** event được chèn vào `outbox` trong cùng transaction với thay đổi trạng thái. Dispatcher đọc bằng `SKIP LOCKED` rồi giao cho các sink.
- **Webhook ra:** header `Bloomery-Signature: t=<unix>,v1=<hex(HMAC-SHA256(secret, t + "." + body))>` để chống giả mạo và replay (người nhận kiểm tra `t` trong ±5 phút; `pkg/webhooksig` ký và kiểm chữ ký này). Retry với exponential backoff kèm jitter, tối đa 24 giờ. Có bảng `webhook_deliveries` để xem lại hoặc gửi lại.
- **Hook vào:** `POST /hooks/<provider>/<webhookId>` → `SCMProvider.VerifyInboundWebhook` → tạo `signal` → wakeup các run có node `wait` khớp. Sự kiện có `InboundEvent.MergedMR` còn đánh dấu merge request đó đã merge (§22.2, ADR 0022). Provider nào gửi kèm id của lần giao thì điền `InboundEvent.DeliveryID` (GitLab: `Idempotency-Key`, hoặc `X-Gitlab-Event-UUID` trước bản 17.4; GitHub: `X-GitHub-Delivery`); server nhớ các id này 30 ngày trong bảng `inbound_deliveries`, gặp lại id cũ thì trả `202 {"duplicate":true}` và không tạo signal nữa (M9).
- **Webhook CI chung (ADR 0057):** CI nằm ngoài SCM (Jenkins, Buildkite…) gửi kết quả tới `POST /hooks/ci/<project>`, dù repository nằm trên SCM nào; tên `ci` được giữ riêng, không đặt cho provider SCM hay tracker nào. Project phải khai báo `Project.spec.ci: {webhookSecretEnv}`, là tên secret bắt đầu bằng `BLOOMERY_CI_`, được đọc qua host ở mỗi request (ADR 0038); project không khai báo thì trả 404 như project không tồn tại, còn secret chưa đặt hoặc ngắn hơn 16 byte là lỗi của server (500, có ghi log). Body được ký giống webhook ra (`Bloomery-Signature`, ±5 phút, so sánh thời gian hằng; sai thì 401) và cặp `(t, body)` đã ký là delivery id, nên gửi lại trong khoảng thời gian đó bị coi là trùng. Body là `{ref, sha, status, name?, url?}`, field lạ bị từ chối (400): `status` `succeeded|failed` thành `ci.pipeline.succeeded|failed`, `ref` là branch (có hoặc không có `refs/heads/`; không nhận tag), `sha` là commit id đầy đủ (chuyển về chữ thường), `url` chỉ nhận http(s). Kết quả thành đúng `InboundEvent` mà provider SCM sẽ gửi, payload `{ref, sha, status, name, url}`, và đi qua cùng đoạn code giao (audit `run.signal` bởi `hook/ci`), nên `wait`, `failOn` và quy tắc commit của ADR 0035 áp dụng nguyên vẹn.
- **Trigger từ issue (ADR 0029):** provider có thể map một issue hoặc comment thành `InboundEvent.Issue` thay cho signal (`github`: `issues` khi gắn nhãn, `issue_comment` khi tạo; `gitlab`: Issue Hook có thêm nhãn, Note Hook tạo mới trên issue, kể cả bản confidential; ADR 0056). `IssueEvent.AddedLabels` liệt kê mọi nhãn được thêm, vì GitLab báo một lần thay đổi có thể thêm nhiều nhãn. Sự kiện do bot gửi bị bỏ qua. Comment có dòng đầu `/bloomery link <mã>` hoàn tất liên kết danh tính (§11.1); `/bloomery run <workflow>` chạy workflow đó, còn gắn nhãn thì chạy mọi workflow của project có `spec.triggers.issue.label` trùng nhãn (không phân biệt hoa thường). Actor của run là user đã liên kết với sender, nên phân quyền và separation of duties áp dụng y như mọi lần `StartRun`; input lấy từ template của trigger; idempotency key là `<provider>:<delivery id>:<workflow>`. Server trả lời trên issue theo kiểu best effort (`Provider.CommentIssue`): báo run đã tạo (kèm link dưới `publicURL` nếu có cấu hình) hoặc lý do không chạy: login chưa liên kết, workflow không có `triggers.issue`, lần tạo run bị từ chối. Hook trả `202 {"runs":[…]}`. **Đã làm (ADR 0041):** mọi run ghi lại nguồn của nó (`manual`, `schedule`, `issue`, `tracker`) trong snapshot, trong audit `run.create`, trong `Run.source` và trong run attestation, và các tầng `whenStartedBy` của Policy cho nguồn đó được áp dụng (§10.1). Trong run từ `issue` hoặc `tracker`, mọi input đều không tin cậy (`Run.untrusted_inputs`): biểu thức trong prompt của agent đọc tới input đó được render bên trong khối `<untrusted-input name source>` (thẻ nằm trong giá trị bị vô hiệu hóa), phần agent của JobSpec có `untrustedInput: true` và runner dặn agent trong system prompt rằng nội dung các khối này là dữ liệu; node script có template `run` đọc tới input đó thì thất bại với `untrusted_input_in_script`.
- **Run theo lịch (ADR 0036):** `Project.spec.schedules` ánh xạ một tên tới `{workflow, cron, timezone, inputs}`: workflow của chính project hoặc của pack, năm trường cron hoặc `@hourly|@daily|@weekly|@monthly|@yearly` (không có `@every`), múi giờ IANA (mặc định UTC) và input là giá trị cố định. Admission kiểm tên, biểu thức và múi giờ, và yêu cầu người apply project có lịch phải là thành viên project, vì run chạy dưới tên tác giả của revision hiện tại của project; quyền được kiểm lại mỗi lần chạy. Mọi process server tick mỗi 30 giây và, với từng lịch, lấy slot mới nhất đã tới hạn sau slot ghi nhận gần nhất (hoặc sau revision, nếu lịch chưa chạy lần nào); slot bị lỡ không chạy bù. Slot được giữ trong `schedule_fires (project, schedule, slot)` ở chính transaction tạo run, nên nhiều replica cũng chỉ chạy nó một lần. Slot mà run của slot trước vẫn đang chạy thì là `skipped`; workflow không tồn tại, input sai hoặc bị từ chối quyền thì là `rejected`; cả hai đều được audit (`schedule.skip`, `schedule.reject`) và phát event. Audit `run.create` của run ghi tên lịch. `RunService.ListSchedules` (`bloomery schedule list --project P`, viewer của project xem được) cho biết owner, slot kế tiếp và kết quả gần nhất.
- **Duyệt trong chat (ADR 0037):** `Project.spec.chat: {provider, channel}` gửi yêu cầu duyệt của project tới một kênh của `chat.Provider` được cấu hình trên server (`chat:` trong server.yaml; builtin `slack` và `teams`). Mọi process server quét `chat_messages`: gửi một tin cho mỗi lượt (visit) của node `human` đang chờ duyệt (giữ hàng bằng `SKIP LOCKED`; nếu crash giữa lúc gửi và lúc commit thì có thể gửi hai lần) và cập nhật tin khi có quyết định mới hoặc khi lượt đó thôi chờ, sau đó hàng được đóng. Kênh không tồn tại, hoặc thất bại mười lần (có backoff), thì hàng bị đóng kèm lỗi. Tin nhắn hiện run, node, lượt, role và số phiếu còn cần, các quyết định đã có, link dưới `publicURL`, và mention những người giữ role còn được quyết định và đã liên kết chat id; node có form thì không có nút. Callback tới `POST /chat/<provider>`, do provider xác thực (Slack: `X-Slack-Signature`, cửa sổ năm phút; Teams, ADR 0062: JWT của Bot Connector, kiểm bằng khóa OpenID của nó về issuer, audience là app id của bot, hạn dùng và `serviceUrl` của activity, từ đúng tenant đã cấu hình). Chat id của người gửi phải được liên kết với một user Bloomery qua identity link (§11.1: `bloomery identity link slack --login <member id>`, rồi `/bloomery link <mã>` trong Slack; Teams liên kết object id Entra, gửi cho bot dạng `link <mã>`); quyết định là approve hoặc reject của `RunService` dưới tên user đó, với mọi kiểm tra như API, và chỉ cho đúng lượt mà tin nhắn ghi (tin của lượt cũ được trả lời là "đã cũ"). Reject hỏi comment trong một hộp thoại (Teams: một form mở ngay trong card); Approve cũng vậy khi chính sách bắt buộc comment (`chat.Approval.CommentRequired`, ADR 0059). Phản hồi chỉ người gửi thấy.
- **Issue tracker (ADR 0039):** `Project.spec.tracker: {provider, project}` nối project với một project của `tracker.Provider` được cấu hình trên server (`trackers:` trong server.yaml; builtin `jira`, REST v2 cho cả Cloud và Data Center). Webhook của nó tới cùng `POST /hooks/<provider>/<project>`; một tên chỉ là SCM hoặc tracker, không được là cả hai. Provider kiểm chữ ký (Jira: `X-Hub-Signature`, HMAC-SHA256, bắt buộc), ánh xạ nhãn mới gắn hoặc comment mới thành `tracker.Event` và đọc lại issue; event từ app và từ chính tài khoản của nó bị bỏ qua, issue thuộc project tracker khác cũng vậy (400). Từ đó luồng issue của ADR 0029 áp dụng nguyên vẹn: identity link (`bloomery identity link jira --login <account id>`), `/bloomery run <workflow>`, nhãn khớp `triggers.issue.label`, actor là user đã liên kết, idempotency key `<provider>:<delivery id>:<workflow>`, phản hồi trên issue (Markdown, provider tự chuyển đổi). Mỗi run khởi động theo cách này có một hàng `tracker_issues` ghi trong transaction tạo run. Mọi process server quét các hàng này (`SKIP LOCKED`): khi trạng thái của run hoặc số merge request của nó khác với những gì issue hiện lần trước, server upsert một link tới run (dưới `publicURL`; đánh dấu resolved khi run kết thúc) và một link cho mỗi merge request, và khi run kết thúc thì đăng một comment gồm kết quả, các merge request và cách kiểm bằng chứng, ghi audit `tracker.comment` cùng event `dev.bloomery.tracker.commented`. Issue không còn, hoặc thất bại mười lần (có backoff), thì hàng bị đóng.
- **Chuyển trạng thái ticket (ADR 0064):** `Project.spec.tracker.transitions: {started, review, succeeded, failed}` nêu, cho từng giai đoạn, trạng thái mà ticket chuyển tới: `started` khi run được tạo, `review` khi run mở merge request đầu tiên, `succeeded`, và `failed` (thất bại hoặc bị huỷ); giai đoạn để trống thì không chuyển gì. Chúng được đóng băng vào dòng `tracker_issues` của run lúc run bắt đầu (migration 0030). Vòng đồng bộ tính giai đoạn từ trạng thái và các merge request của run, và chỉ gọi `Transition` khi giai đoạn đã vượt `shown_stage`, nên ticket chuyển một lần mỗi giai đoạn và không bao giờ lùi. Thứ tự: link, transition, comment cuối. Lệnh gọi lỗi được thử lại theo backoff của vòng đồng bộ; `ErrNoTransition` (không transition nào tới trạng thái đó, hoặc tracker từ chối) thì không thử lại, và vòng đồng bộ đi tiếp. Audit `tracker.transition` / `tracker.transition.skipped` với event `dev.bloomery.tracker.transitioned` / `dev.bloomery.tracker.transition_skipped` (run, provider, issue, giai đoạn, trạng thái, và lý do khi bỏ qua). `jira`: đọc trạng thái, liệt kê các transition của issue và chọn transition đầu tiên có `to.name` khớp, không phân biệt hoa thường; lỗi 400 khi chuyển là `ErrNoTransition`.
- `EventSink` plugin: Kafka, NATS, Slack (cộng đồng).
- Cách hiện thực (M6): `events.Sink` gồm `Info()` và `Deliver(ctx, deliveryID, Event) error`, mỗi lần gọi là một lần thử; bọc `events.ErrPermanent` thì không thử lại (sink webhook làm vậy với 4xx trừ 408/429). Dispatcher (chạy trong mọi process server) lấy dòng outbox bằng `SKIP LOCKED`, chèn một dòng `webhook_deliveries` cho mỗi sink khớp (`types` là pattern kiểu `path.Match`) và đánh dấu dòng đã dispatch trong cùng transaction; delivery đến hạn được nhận kèm lease 2 phút cho mỗi lần thử, nên crash giữa chừng sẽ được thử lại. Lần lỗi thứ n chờ `min(retryBase·2^(n−1), retryMax)` ±20% jitter (mặc định 30s, 1h), và delivery bị đánh dấu failed khi lần thử tiếp theo bắt đầu muộn hơn `retryFor` (24h) tính từ lúc có event. `id` của CloudEvents là id của outbox (giữ nguyên qua các lần thử, để dedupe), `source` mặc định `/bloomery`; header `Bloomery-Delivery` và `Bloomery-Event` đi kèm chữ ký. Secret của webhook được nêu tên bằng `secretEnv` và đọc qua host ở mỗi lần gửi (ADR 0038). `bloomery events deliveries` và `bloomery events redeliver ID` (AdminService, org-admin) để xem và xếp hàng gửi lại; việc gửi lại được ghi audit.
- Cách hiện thực (ADR 0071), thời hạn lưu: mọi process server dọn lúc khởi động và mỗi giờ, theo lô 1000 dòng (`FOR UPDATE SKIP LOCKED`, nên nhiều replica dọn cùng lúc được), tuổi tính theo đồng hồ của database. Delivery bị xóa khi đã kết thúc (`succeeded` hoặc `failed`) lâu hơn `retention.events` (mặc định 30 ngày); delivery còn `pending`, kể cả delivery được gửi lại, thì không bao giờ. Dòng outbox bị xóa khi đã dispatch lâu hơn `retention.events` và không còn delivery nào của nó; dòng chưa dispatch thì không bao giờ. Idempotency key bị xóa sau `retention.idempotencyKeys` (mặc định 7 ngày, §24). Thời hạn âm giữ các dòng đó mãi mãi; thời hạn dương phải từ 24h trở lên. Việc dọn là dọn dẹp các dòng sổ sách: không ghi audit, không phát event. `audit_log` không bao giờ bị dọn (§20).
- Cách hiện thực (M6), chiều vào: webhook id là **tên project**; repository của project phải thuộc `<provider>`. Plugin provider xác thực request (không cần token Bloomery; body ≤ 1 MiB) và ánh xạ thành `{signal, branch, payload}`. Mọi run đang chạy của project trên branch đó (mọi run đang chạy nếu không có branch) nhận signal, người gửi là `hook/<provider>`, được ghi audit và phát event như `SendSignal`; `match` của node wait quyết định có kích hoạt hay không. Mã trả về: 202 kèm id các signal, 401 khi xác thực thất bại, 404 khi provider/project không tồn tại hoặc provider không có webhook, 400 khi event không có tên signal. Chưa có provider builtin nào xác thực webhook (`local` không có; GitLab ở M7).
- Kết quả CI và commit của run (ADR 0035): engine lấy commit đầu nhánh run từ kết quả task (commit của task đẩy nhánh run xong gần nhất, nếu chưa có thì `baseCommit`) và đưa ra biểu thức dưới tên `run.commit`. Signal `ci.*` có `sha` trong payload chỉ được node `wait` tính khi sha đó là commit đầu nhánh, nên kết quả của lần đẩy trước không bao giờ cho run đi tiếp qua lần đẩy sau; signal `ci.*` không có sha (gửi tay) và run không có commit (workflow không đụng tới repository) thì nhận mọi sha. `failOn` liệt kê các signal làm node wait thất bại với mã `signal_failed`, theo cùng quy tắc, nên CI hỏng không phải chờ tới timeout.

---

## 22. Quan sát (observability) và chỉ số quy trình

### 22.1 Kỹ thuật

- Trace OpenTelemetry: span `run` → `node` → `task` → (trên runner) `sandbox.create`, `harness.run`, `verify.check`. Trace context được truyền qua JobSpec. Thuộc tính theo GenAI semantic conventions khi có (model, token).
- Metrics: số task theo trạng thái, thời gian chờ lease, thời gian thực thi, tỉ lệ lỗi theo harness/provider, số runner khỏe.
- Log có cấu trúc (slog), luôn kèm `run_id`, `node_key`, `task_id`.
- Cách hiện thực (M6): engine là reconciler nên không có span nào mở suốt một run. Thay vào đó id được suy ra: trace id là UUID của run, span id của run, node và task là hash từ id của chúng, nên mỗi span được phát ra khi đối tượng kết thúc (span node và run sau khi transaction reconcile commit, span task lúc `CompleteTask` theo thời điểm bắt đầu/kết thúc runner báo) mà vẫn lồng đúng. JobSpec mang `trace.traceparent` chỉ tới span task (nằm trong digest; không chứa bí mật), và runner gắn `runner.task` → `sandbox.create`, `harness.run`, `verify.check`, `artifacts.upload` làm con của nó. Xuất qua OTLP/HTTP, tắt trừ khi đặt `telemetry.otlpEndpoint` (cấu hình server và runner). Thuộc tính GenAI và metrics chưa làm (BACKLOG); số liệu theo từng người duyệt sẽ không được xuất cùng (ADR 0059).

### 22.2 Chỉ số quy trình (SQL view, API `Metrics`)

| Chỉ số | Định nghĩa |
|---|---|
| `firstPassRate` | Tỉ lệ NodeInstance agent thành công ngay ở visit 1 và không bị reject |
| `reworkAvg` | Số visit trung bình trừ 1, tính trên các node có vòng lặp |
| `approvalWait` | Trung vị thời gian từ `waiting_approval` đến lúc có quyết định |
| `leadTime` | Trung vị thời gian từ tạo run đến khi run `succeeded` |
| `costPerAccepted` | Tổng chi phí chia cho số run kết thúc với MR được merge (lấy từ signal SCM) |
| `autoRate` | Tỉ lệ node hoàn thành không cần can thiệp của người (ngoài node human bắt buộc) |

Chỉ số lọc được theo project, workflow, pack và khoảng thời gian.

Cách hiện thực (M8, ADR 0022): `MetricsService.ProcessMetrics` tính các chỉ số trên run cấp cao nhất từ hai view `metric_runs` và `metric_node_groups`. Mỗi node đếm một lần theo key (và theo item của foreach) qua mọi lần visit; `autoRate` đếm node không phải human đã thành công mà không có feedback của reviewer hay ngân sách được nâng. Một merge request được xem là chấp nhận khi SCM báo đã merge (`scm.InboundEvent.MergedMR`; "Merge Request Hook" của GitLab), lúc đó server ghi `merge_requests.merged_at` và phát `dev.bloomery.mr.merged`. Run đóng băng tên các pack của project để lọc theo pack. Chỉ số không có mẫu thì để trống. Lọc theo project cần quyền đọc project; xem toàn tổ chức cần org-admin.

**Kiểm kê AI (ADR 0049).** `MetricsService.AIInventory(project, since, until)` liệt kê, theo từng project, những gì attestation của các task tạo trong khoảng thời gian nêu ra: harness kèm phiên bản, model kèm các provider mà gateway đã định tuyến tới, Skill và MCP server theo digest kèm các lần duyệt (scope, ai, khi nào) và nguồn đã được chứng thực (nơi server tải bundle của Skill, image hoặc URL của MCP server; ADR 0076). Mỗi dòng đếm số task, số run và ghi lần dùng đầu, lần dùng cuối. Báo cáo đọc các statement đã ký (giải mã payload DSSE ngay trong SQL), nên nó phản ánh những gì runner đã chứng thực, không phải cấu hình hiện tại. `bloomery report inventory --since --until [--project] -o table|csv|json` in báo cáo; bản CSV có một dòng cho mỗi mục và mỗi lần duyệt, dùng cho các sổ đăng ký như register of information của DORA. Quyền giống chỉ số quy trình.

**Mức chú tâm của người duyệt (ADR 0059).** `MetricsService.ApproverMetrics` nhận bộ lọc của chỉ số quy trình và trả về, cho mỗi người đã quyết định trên các run được chọn và subflow của chúng, theo thứ tự tên: số quyết định, số lần duyệt, số lần từ chối và tỷ lệ từ chối; trung vị thời gian ra quyết định, tính từ `waiting_since` của lượt tới lúc quyết định; tỷ lệ lần duyệt không có comment; và tỷ lệ lần duyệt liên tiếp nhanh, tức ghi cách quyết định trước đó của cùng người ấy, ở bất kỳ run nào, chưa tới 60 giây. Các số này để hiệu chỉnh bước duyệt, không để chấm điểm con người: chỉ org-admin được đọc (`metrics.approvers`), với mọi project, và UI web chỉ hiện chúng trên trang Metrics cho org-admin, kèm tổng của mọi người duyệt trước tiên.

---

## 23. Hệ thống plugin

### 23.1 Các điểm mở rộng (interface trong `pkg/plugin/...`, có phiên bản)

| Interface | Phiên bản | Builtin v0.1 |
|---|---|---|
| `sandbox.Provider` | v1alpha1 | `process`, `docker` |
| `data.Provider` | v1alpha1 | `none`, `seed` |
| `harness.Harness` | v1alpha1 | `mock`, `claude-code` |
| `scm.Provider` | v1alpha1 | `local`, `gitlab`, `github`, `bitbucket` |
| `chat.Provider` | v1alpha1 | `slack`, `teams` (chỉ builtin: chưa có gRPC adapter) |
| `secrets.Store` | v1alpha1 | `vault`, `file`, `aws-secretsmanager`, `gcp-secretmanager` (chỉ builtin; ADR 0038, 0063) |
| `tracker.Provider` | v1alpha1 | `jira` (chỉ builtin; ADR 0039) |
| `knowledge.Connector` | v1alpha1 | `git`, `files` (chỉ builtin; ADR 0026) |
| `gateway.Gateway` | v1alpha1 | `passthrough`, `litellm` |
| `signer.Signer` | v1alpha1 | `file` |
| `artifact.Store` | v1alpha1 | `fs`, `s3` |
| `events.Sink` | v1alpha1 | `webhook` |
| `nodetype.NodeType` | v1alpha1 | các node lõi được viết qua chính interface này |
| `action.Action` | v1alpha1 | `scm.openMergeRequest`, `scm.comment` |
| `policy.FieldSet` | v1alpha1 | các trường lõi |
| `cel.Library` | v1alpha1 | `artifact()`, … |
| `admission.Hook` | v1alpha1 | — |
| `verify.Check` | v1alpha1 | `build`, `test`, `contract`, `protectedPaths` |

### 23.2 Ba cách nạp plugin

1. **Builtin:** biên dịch chung vào binary, tự đăng ký qua `<interface>.Builtins.Register(name, factory)` (một `plugin.Registry` có kiểu) trong `init()` của gói `plugins/...`. Dùng **đúng** interface công khai, không có đường tắt nội bộ. Factory có dạng `func(ctx, cfg plugin.Config, host plugin.Host) (T, error)`: host đọc các secret mà config nêu tên (`tokenEnv: GITHUB_TOKEN`) từ biến môi trường hoặc từ secret store (ADR 0038). Plugin kiểm tra chúng lúc được dựng và đọc lại ở mỗi lần dùng, không giữ bản sao, nên secret được xoay vòng sẽ được dùng mà không cần khởi động lại.
2. **Ngoài tiến trình (gRPC, go-plugin):** mỗi interface có một bản proto tương ứng trong `proto/bloomery/plugin/v1alpha1/`. Một gói adapter chuyển giữa Go interface và gRPC ở cả hai phía. Plugin chạy thành tiến trình con, giao tiếp qua handshake và mTLS do go-plugin cung cấp. Plugin crash thì lõi không chết, chỉ thao tác liên quan bị lỗi.
   Cách hiện thực (M9, ADR 0023): `pkg/plugin/grpcadapter` (`Serve` trong binary plugin, `Launch` ở phía host) phủ sandbox, harness, scm, signer và gateway; harness gọi ngược tới sandbox của nó qua một kết nối broker của go-plugin do host phục vụ trong từng lời gọi; lỗi sentinel vẫn dùng được với `errors.Is`. Plugin được khai báo trong server.yaml/runner.yaml ở `plugins: {<tên>: {path, env}}` rồi dùng bằng tên đó; tiến trình con chỉ nhận môi trường tối thiểu cộng các biến được nêu trong `env`, giải qua secret của process lúc plugin khởi động (ADR 0038). Plugin mẫu là `examples/plugins/sandbox-echo`.
3. **Container step:** node `script` hoặc check tùy chỉnh chạy một image bất kỳ trong sandbox. Không cần SDK.

Ngoài ra, mức không cần code là Pack, Workflow, Policy, Skill.

### 23.3 Phân phối

- Plugin ngoài được đóng gói thành **OCI artifact** (binary đa nền tảng cùng `plugin.yaml` mô tả interface, phiên bản và cấu hình schema), có chữ ký cosign.
- `PluginInstall` resource ghim theo digest. Server tải về, kiểm chữ ký theo trust policy, rồi khởi chạy.
- Runner cũng nạp plugin (sandbox, harness, data) theo cùng cơ chế.
- Cách hiện thực (M9, ADR 0024): mỗi plugin là một OCI manifest, `plugin.yaml` là config blob và mỗi platform một layer binary (`bloomery plugin push`); chữ ký theo dạng tag cổ điển `sha256-<hex>.sig` của cosign, được kiểm bằng khóa công khai đã cấu hình trước khi ghi bất cứ gì xuống đĩa; binary được cache theo digest. Server chỉ nạp resource `PluginInstall` lúc khởi động khi có `pluginTrust.publicKeys`; runner khai báo plugin OCI trong runner.yaml (`plugins: {tên: {oci, digest, publicKeys}}`). `bloomery plugin verify` chạy cùng phép kiểm bằng tay.

### 23.4 Conformance

- `conformance/<interface>/` là bộ test chạy được với mọi hiện thực: `go test ./conformance/sandbox -args -provider=docker` hoặc `-plugin=/đường/dẫn/binary` (cách hiện thực: plugin OCI thì tải trước bằng `bloomery plugin verify`). Mọi builtin của các interface ngoài tiến trình cũng chạy bộ test qua adapter gRPC. Bộ test sandbox kiểm rằng mount `ReadOnly` không ghi được, hoặc `Create` từ chối nó bằng `ErrNotSupported` (ADR 0050). Bộ test SCM kiểm rằng `SetCommitStatus` trả `ErrNotSupported`, hoặc nhận một status và một lần lặp lại thay thế nó, đồng thời từ chối status không hợp lệ và commit không tồn tại (`ErrNotFound`); plugin build trước ADR 0060 tới host dưới dạng `ErrNotSupported`. Bộ này cũng kiểm `IssueToken` nêu đúng user name git mà fixture chờ (`scm.Token.GitUsername()`: `GitUser`, hoặc `scm.DefaultGitUser` = `oauth2` khi rỗng; ADR 0061), cả trong process lẫn qua gRPC (`SCMToken.git_user`); plugin build trước ADR 0061 không gửi trường này và nhận `oauth2`. Bộ này kiểm rằng `RevokeToken` không có ID thì không làm gì, và token có ID, vốn không được chứa giá trị của nó, bị thu hồi và thu hồi lần nữa vẫn không lỗi (ADR 0070); chế độ GitHub App và chế độ GitLab `projectToken` cũng chạy bộ test, với yêu cầu token thu hồi được.
- Plugin builtin bắt buộc phải qua conformance trong CI.
- Định nghĩa Go trong `pkg/plugin/<interface>/` là bản chuẩn; các phác thảo ở §13.1, §15.1, §18.2 và §19.3 chỉ tóm tắt. `harness.StateDir` (`.bloomery/harness`) là thư mục trong workspace mà harness được dùng cho file riêng của nó; runner không bao giờ commit thư mục này. `harness.Config.OutputsSchema` mang `outputsSchema` của node (§15.3, ADR 0074; `outputs_schema_json` qua gRPC); bộ conformance của harness kiểm tra mọi harness đều nhận nó và mọi trường của `Config` đến được harness qua gRPC. `pkg/plugin/harness/harnesskit` chứa phần các plugin harness dùng chung: cách xếp skill, cấu hình MCP theo định dạng của từng CLI, đọc tên allowed tool, đọc output JSONL, giữ phần cuối stderr của CLI để nhận ra lời từ chối vì hết ngân sách (`Stderr`, ADR 0073). `sandbox.TemplateBuilder` (`BuildTemplate`, `RemoveTemplate`) là interface tùy chọn cho provider đóng template vào image (§13.4); conformance kiểm tra nó khi provider có hiện thực. `sandbox.Attacher` là interface tùy chọn cho sandbox chạy service phụ trên mạng riêng của nó (§14). `sandbox.StdioAttacher` là interface tùy chọn cho sandbox chạy một container phụ ghim theo digest mà runner giữ stdin và stdout, không mount và nằm ngoài mạng của sandbox (MCP server stdio dạng image, ADR 0076); conformance kiểm tra nó khi provider có hiện thực. Bốn interface chưa có phác thảo ở chỗ khác, cùng phía host khi dựng plugin:

```go
// pkg/plugin/artifact
type Store interface {
    Info() Info
    Put(ctx context.Context, key string, r io.Reader) (Object, error) // trả về kích thước và sha256
    Get(ctx context.Context, key string) (io.ReadCloser, error)       // ErrNotFound
    Delete(ctx context.Context, key string) error
}
// pkg/plugin/action: chạy trên server cho node `action`
type Action interface {
    Info() Info
    Execute(ctx context.Context, req Request) (Result, error) // req: run, node, with, repo, nhánh run, SCM, khóa idempotency
}
// pkg/plugin/chat: yêu cầu duyệt trong chat (ADR 0037)
type Provider interface {
    Info() Info
    Post(ctx context.Context, channel string, a Approval) (MessageRef, error) // ErrNotFound nếu không có kênh; a.CommentRequired: approve hỏi comment (ADR 0059)
    Update(ctx context.Context, ref MessageRef, a Approval) error
    ReadInbound(ctx context.Context, r *http.Request) (Interaction, error)     // approve, reject, link, help; ErrUnauthenticated, ErrHandled, ErrIgnored
    WriteReply(ctx context.Context, w http.ResponseWriter, in Interaction, reply Reply)
}
// pkg/plugin/knowledge: nơi lấy tài liệu của một KnowledgeSource (ADR 0026)
type Connector interface {
    Info() Info
    Validate(source plugin.Config) error                                         // ErrInvalidSource; không I/O
    Sync(ctx context.Context, source plugin.Config, cursor string) (Changes, error) // Changes{Documents, Deleted, Complete, Cursor}
}
// pkg/plugin/tracker: issue tracker khởi động run và theo dõi run (ADR 0039)
type Provider interface {
    Info() Info
    ReadInbound(ctx context.Context, r *http.Request) (Event, error) // labeled or commented; ErrUnauthenticated, ErrIgnoredEvent
    Comment(ctx context.Context, issue IssueRef, markdown string) error
    Link(ctx context.Context, issue IssueRef, l Link) error          // upsert by l.ID; ErrNotFound
    Transition(ctx context.Context, issue IssueRef, status string) error // ADR 0064; no-op if already there; ErrNoTransition, ErrNotFound
}
// pkg/plugin/secrets: nơi giữ các secret được nêu tên (ADR 0038)
type Store interface {
    Info() Info
    Get(ctx context.Context, path, key string) (Secret, error) // Secret{Value, Version, ExpiresAt}; ErrNotFound, ErrForbidden
}
func JSONField(raw []byte, key string) (string, error)     // một field của secret chứa JSON object (file, AWS, GCP); lỗi không bao giờ trích raw
// pkg/plugin: thứ factory nhận được; Host rỗng đọc biến môi trường
type Host struct{ Secrets Secrets }                    // Secrets.Secret(ctx, name) (string, error); ErrSecretNotSet
func (h Host) Var(name string) SecretVar               // Get(ctx) và Check(ctx), mỗi lần đều đọc qua h
```

Server và runner hiện thực `Secrets` trong `internal/secrets`: tên được ánh xạ trong `secrets.values` lấy từ store, tên khác lấy từ biến môi trường. Mọi giá trị được ánh xạ đều được đọc lúc khởi động (lỗi thì process dừng); một giá trị được dùng lại cho tới khi hết `secrets.refresh` (5m) hoặc một phút trước khi lease của nó hết, các lời gọi đồng thời dùng chung một lần đọc, và khi store lỗi thì giá trị cuối được giữ tới khi lease hết (hoặc `maxStale`, 1h) kèm cảnh báo. Giá trị không bao giờ được ghi log. Store chỉ được dựng từ biến môi trường. Database URL, join token và users file được đọc trước mọi store và nằm ngoài nó.

### 23.5 Quy tắc tương thích

- `v1alpha1`: được phép phá vỡ tương thích giữa các bản minor, nhưng phải ghi changelog.
- Từ `v1beta1` trở đi: chỉ thêm, không xóa hay đổi nghĩa. Thay đổi phá vỡ thì tạo phiên bản interface mới, host hỗ trợ song song hai phiên bản.

---

## 24. API

Connect RPC, định nghĩa trong `proto/bloomery/v1/`. Mọi RPC đều có bản JSON/HTTP tương ứng: `POST /bloomery.v1.RunService/StartRun`.

| Service | RPC chính |
|---|---|
| `ResourceService` | `Apply`, `Get`, `List`, `Delete`, `ListRevisions`, `ListWorkflows`, `ExplainPolicy`, `ExportSchema` |
| `RunService` | `StartRun`, `GetRun`, `ListRuns`, `CancelRun`, `PauseRun`, `ResumeRun`, `SendSignal`, `RaiseBudget`, `WatchRun` (server stream), `ListArtifacts`, `GetArtifact`, `ListTasks`, `GetTaskLogs` |
| `InboxService` | `ListInbox`, `Approve`, `Reject`, `SubmitForm` |
| `EvidenceService` | `GetAttestations`, `ExportBundle`, `VerifyRun` |
| `ArtifactService` | `ListArtifacts`, `Download` (URL ký có hạn) |
| `RunnerService` (cho runner) | `Register`, `LeaseTask`, `Heartbeat`, `StreamLogs`, `UploadArtifact`, `CompleteTask` |
| `AdminService` | `CreateJoinToken`, `RevokeRunner`, `ListRunners`, `AuditQuery`, `AuditVerify` |
| `AuthService` | `WhoAmI`, `CreateAPIToken`, `ListAPITokens`, `RevokeAPIToken` (ADR 0021) |
| `MetricsService` | `ProcessMetrics` |

Quy ước:
- Lỗi dùng Connect error code kèm `ErrorDetail{reason, field, policyField, layer, message}`, mỗi vấn đề tìm thấy là một detail.
- Phân trang bằng cursor.
- Mọi RPC thay đổi trạng thái nhận header `Idempotency-Key`. Key được giữ trong `retention.idempotencyKeys` (mặc định 7 ngày, ADR 0071); thử lại sau đó được coi là request mới.

---

## 25. CLI

Binary `bloomery`; cài thêm symlink `blm` làm alias ngắn.

```
bloomery dev [--demo]                # server + runner + Postgres nhúng + UI, dữ liệu trong ./.bloomery; --demo nạp project demo để dùng với UI
bloomery server   --config server.yaml
bloomery runner   --config runner.yaml
bloomery migrate  up|status
bloomery apply    -f <file|dir> [--prune] [--dry-run]
bloomery get      <kind> [name] [-o yaml|json]
bloomery policy   explain --project P [--workflow W] [--node N]
bloomery run      start <workflow> --project P --input k=v | -f inputs.yaml
bloomery run      get|list|cancel|watch|signal <runId> ...
bloomery run      artifact <runId> <artifactId>
bloomery inbox    list | approve <id> [-m ...] | reject <id> -m ...
bloomery evidence export <runId>
bloomery verify   <bundle.json> [--trust keys.json]
bloomery audit    verify
bloomery runner-token create --pool P
bloomery identity link <provider> --login L | list [--all] | unlink <provider> [--user U]
bloomery plugin   install oci://... | list
bloomery schema   export -o ./schemas
bloomery demo                        # tạo repo mẫu, pack mẫu, chạy một run đầy đủ với harness mock
```

---

## 26. Cấu trúc repository

```
bloomery/
├── cmd/bloomery/                 # main: wiring các subcommand (cobra)
├── proto/
│   ├── bloomery/v1/              # API công khai
│   └── bloomery/plugin/v1alpha1/ # proto cho plugin ngoài tiến trình
├── gen/                       # code sinh từ proto (go + ts). Không sửa tay
├── pkg/                       # PUBLIC, ổn định: dành cho tác giả plugin
│   ├── plugin/{sandbox,data,harness,scm,gateway,signer,artifact,events,nodetype,action,verify,admission}/
│   ├── plugin/grpcadapter/    # chuyển đổi interface <-> gRPC
│   ├── pluginhost/            # phân giải tên plugin: builtin hoặc ngoài tiến trình
│   ├── resource/              # kiểu resource công khai (Go struct + schema)
│   ├── schema/                # biên dịch và kiểm JSON Schema; không cho $ref ra ngoài
│   ├── webhooksig/            # Bloomery-Signature cho webhook ra và vào (ADR 0057)
│   └── evidence/              # DSSE, in-toto, verify (dùng được độc lập)
├── internal/                  # PRIVATE
│   ├── server/                # khởi tạo server, HTTP mux, middleware
│   ├── api/                   # handler Connect
│   ├── resource/              # store, admission, revisions
│   ├── engine/                # reconcile (thuần), apply, worker, timers, sweeper
│   ├── policy/                # field registry, merge, explain, CEL rules
│   ├── expr/                  # môi trường CEL, template ${{ }}
│   ├── authz/
│   ├── budget/
│   ├── audit/
│   ├── outbox/                # dispatcher, webhook out
│   ├── retention/             # dọn outbox, delivery, idempotency key cũ (ADR 0071)
│   ├── runnerapi/             # lease, heartbeat, complete
│   ├── pluginhost/            # (đã chuyển sang pkg/pluginhost: runner cũng dùng)
│   ├── store/                 # pgx pool, sqlc queries, migrations (goose, embed)
│   └── devenv/                # embedded postgres cho `bloomery dev`
├── runner/                    # runner daemon: client, pipeline, workspace, verify loop, egress proxy
├── plugins/                   # plugin builtin
│   ├── sandbox-process/  sandbox-docker/
│   ├── data-seed/
│   ├── harness-mock/  harness-claudecode/
│   ├── scm-local/  scm-gitlab/
│   ├── gateway-passthrough/  gateway-litellm/
│   ├── signer-file/  artifact-fs/  artifact-s3/  events-webhook/
├── conformance/               # bộ test cho từng interface
├── web/                       # React UI (make web → internal/webui/dist → embed)
├── examples/
│   ├── packs/speckit-lite/
│   ├── packs/consistent-delivery/   # tính năng do nhiều agent song song: pack, rules, skill (ADR 0053)
│   ├── workflows/
│   └── demo-repo/             # repo mẫu nhỏ có test, dùng cho `bloomery demo` và e2e
├── test/e2e/
├── deploy/                    # docker-compose, Helm chart (v0.2)
├── docs/                      # tài liệu này (en/ là bản gốc, vi/ là bản dịch), ADR, hướng dẫn
├── Makefile  buf.yaml  sqlc.yaml  go.mod
```

Quy tắc phụ thuộc:
- `pkg/` không import `internal/`.
- `plugins/` chỉ import `pkg/`.
- `internal/engine/reconcile*.go` không import gì có I/O.

---

## 27. Cấu hình và các profile triển khai

### 27.1 Server

```yaml
# server.yaml
listen: ":8080"
publicURL: "https://bloomery.example.com"
database: {url: "postgres://...?pool_max_conns=30", directUrl: "postgres://..."}   # directUrl: for LISTEN when url is a transaction-mode pooler
artifactStore: {plugin: s3, config: {bucket: bloomery, endpoint: ...}}   # mặc định: {plugin: fs, config: {dir: .bloomery/artifacts}}
scm:                                    # tên provider của repo → config plugin; mặc định: {local: {}}
  local: {baseDir: /srv/git}
  # gitlab: {url: "https://gitlab.example.com", tokenEnv: GITLAB_TOKEN}   # M5
  # github: {appId: 123456}              # ADR 0028; khóa trong GITHUB_APP_PRIVATE_KEY
  # bitbucket: {}                        # ADR 0061; access token trong BITBUCKET_TOKEN
auth:
  usersFile: /etc/bloomery/users.yaml   # v0.1: user tĩnh + bearer token (ADR 0011)
  # disabled: true                      # chỉ để thử cục bộ; bắt buộc có usersFile, oidc hoặc disabled
  oidc: {issuer: "https://idp.example.com", clientId: bloomery, clientSecretEnv: BLOOMERY_OIDC_CLIENT_SECRET,
         redirectUrl: "https://bloomery.example.com/auth/callback", usernameClaim: preferred_username,   # ADR 0021
         groupsClaim: groups, groupsMaxAge: 24h}   # ADR 0043; không đặt groupsClaim thì không đọc nhóm
  sessionTTL: 12h                       # mặc định
  tokenLogin: false                     # mặc định; `bloomery dev` bật lên
  scim: {tokenEnv: BLOOMERY_SCIM_TOKEN}   # ADR 0048; mặc định: không có endpoint SCIM
signer: {plugin: file, config: {path: /var/lib/bloomery/server.key}}   # mặc định: {plugin: file, config: {path: .bloomery/server-key.pem, create: true}}
audit: {checkpointInterval: 1h}          # mặc định 1h (DESIGN §20)
eventSinks:                              # mặc định: không có (DESIGN §21)
  - {name: ops, plugin: webhook, config: {url: "https://hooks.example.com/bloomery", secretEnv: BLOOMERY_WEBHOOK_SECRET}, types: ["dev.bloomery.budget.*", "dev.bloomery.run.*"]}
knowledge:                               # mặc định: không có connector (ADR 0026); spec.connector của KnowledgeSource nêu tên một mục
  connectors:
    docs: {plugin: git, config: {allowedURLs: ["https://git.example.com/docs/"], tokenEnv: KNOWLEDGE_GIT_TOKEN}}
    shared: {plugin: files, config: {roots: {handbook: /srv/knowledge/handbook}}}
skills:                                  # ADR 0076: các host git và OCI mà spec.source của Skill được nêu; không có: tắt việc tải
  sources:
    allowedHosts: [git.example.com, registry.example.com]
    credentials: {registry.example.com: {usernameEnv: SKILLS_REGISTRY_USER, passwordEnv: SKILLS_REGISTRY_TOKEN}}   # tên secret, gắn với một host
chat:                                    # mặc định: không có (ADR 0037); spec.chat.provider của Project nêu tên một mục
  slack: {botTokenEnv: SLACK_BOT_TOKEN, signingSecretEnv: SLACK_SIGNING_SECRET}
  teams: {appID: "<bot app id>", tenantID: "<tenant id>", appPasswordEnv: TEAMS_APP_PASSWORD}   # ADR 0062
trackers:                                # mặc định: không có (ADR 0039); spec.tracker.provider của Project nêu tên một mục
  jira: {url: "https://acme.atlassian.net", email: bot@acme.com, tokenEnv: JIRA_TOKEN, webhookSecretEnv: JIRA_WEBHOOK_SECRET}
events: {retryBase: 30s, retryMax: 1h, retryFor: 24h}   # mặc định
retention: {events: 720h, idempotencyKeys: 168h}   # mặc định (ADR 0071); âm là giữ mãi, dương tối thiểu 24h
telemetry: {otlpEndpoint: "http://otel-collector:4318"}   # mặc định: tắt (DESIGN §22.1)
gateway: {plugin: litellm, config: {url: http://litellm.internal:4000, masterKeyEnv: LITELLM_MASTER_KEY}}   # mặc định: passthrough (DESIGN §16)
engine: {workers: 8, pollInterval: 1s}
telemetry: {otlpEndpoint: "otel-collector:4317"}
plugins:                                 # plugin ngoài tiến trình theo tên (ADR 0023, 0024)
  my-scm: {path: /opt/bloomery/plugins/my-scm, env: [MY_SCM_TOKEN]}
  my-gw: {oci: oci://registry.example.com/plugins/my-gw, digest: "sha256:…", publicKeys: [/etc/bloomery/cosign.pub]}
pluginTrust: {publicKeys: [/etc/bloomery/cosign.pub], cacheDir: /var/lib/bloomery/plugins}   # cho resource PluginInstall; không có khóa thì không nạp
secrets:                                 # ADR 0038; tên không có trong values lấy từ biến môi trường
  refresh: 5m                            # mặc định; maxStale: 1h
  stores:
    vault: {plugin: vault, config: {address: "https://vault.internal:8200", auth: {kubernetes: {role: bloomery-server}}}}
    # mounted: {plugin: file, config: {dir: /var/run/secrets/bloomery}}   # secret volume của Kubernetes, CSI driver, Vault Agent
    # aws: {plugin: aws-secretsmanager, config: {region: eu-west-1}}   # IRSA, EKS Pod Identity, role của instance (ADR 0063)
    # gcp: {plugin: gcp-secretmanager, config: {project: acme-prod}}  # Application Default Credentials, GKE Workload Identity
  values:
    GITLAB_TOKEN: {store: vault, path: secret/data/bloomery/gitlab, key: token}
    BLOOMERY_WEBHOOK_SECRET: {store: vault, path: secret/data/bloomery/webhook, key: signing}
```

### 27.2 Runner

```yaml
# runner.yaml
server: "https://bloomery.example.com"
name: build-01                                         # mặc định: hostname
credentialFile: /var/lib/bloomery-runner/credential    # ghi ra lúc đăng ký
joinTokenFile: /etc/bloomery-runner/join-token          # hoặc joinToken, hoặc $BLOOMERY_JOIN_TOKEN; chỉ dùng lần đầu
keyFile: /var/lib/bloomery-runner/runner.key            # Ed25519, sinh ra lần chạy đầu
labels: [linux, java, maven]
capacity: 4
sandbox: {plugin: docker, config: {egressProxyBinary: /usr/local/bin/bloomery}}  # bản build linux; mặc định: chính binary của runner khi chạy trên linux
egressNames: {gateway: "litellm.internal:4000", registry: "nexus.internal:443"}  # git mặc định là host của repository
harnesses: [claude-code, mock]                          # builtin: mock, claude-code, codex, opencode, cli (§15.2)
harnessConfig: {claude-code: {command: [/usr/local/bin/claude]}}
harnessPlugins: {}                                      # tên -> plugin khi nhiều tên dùng chung, ví dụ {codex: cli} (ADR 0030)
providerKey: {env: ANTHROPIC_API_KEY}                   # chỉ cho gateway passthrough: biến môi trường chứa khóa nhà cung cấp (§16.1)
cacheDir: /var/cache/bloomery                           # bản mirror của repo, danh sách template đã build
cacheRetention: 720h                                    # mặc định (ADR 0081): mirror và template không còn dùng bị xóa; số âm giữ mãi, số dương tối thiểu 24h
workDir: /var/lib/bloomery-runner/work                  # workspace của task
plugins: {echo: {path: /opt/bloomery/plugins/sandbox-echo, env: []}}  # plugin ngoài tiến trình, rồi dùng ví dụ sandbox: {plugin: echo}
secrets:                                                # như server.yaml (ADR 0038): providerKey.env, headersFromEnv của mcpServers, env của plugin
  stores: {vault: {plugin: vault, config: {address: "https://vault.internal:8200", auth: {appRole: {roleId: build-01, secretIdEnv: VAULT_SECRET_ID}}}}}
  values: {ANTHROPIC_API_KEY: {store: vault, path: secret/data/runners/anthropic, key: apiKey}}
```

Runner từ chối khởi động nếu `keyFile` hoặc `credentialFile` nằm trong `workDir` hay `cacheDir`, và từ chối tạo sandbox có mount chứa một trong hai file đó (đã giải symlink). Pool là ngầm định trong v0.1 (`default`).

### 27.3 Profile

| Profile | Thành phần | Dùng cho |
|---|---|---|
| `dev` | `bloomery dev`: Postgres nhúng, sandbox process (hoặc docker nếu có), harness mock + claude-code, scm local, signer file | Thử nghiệm, phát triển plugin |
| `compose` | docker-compose: Postgres, server, 1 runner docker, LiteLLM, MinIO | PoC trong đội |

Cách hiện thực (M9): `deploy/compose/` (một image từ `Dockerfile` ở gốc repo, có nhúng UI). Các service chạy một lần tạo users file (`bloomery users init`), migrate, và tạo join token cho runner; `bloomery dev seed` nạp project demo. Artifact lưu vào MinIO qua store `s3`, model key cấp qua LiteLLM. Mặc định runner dùng process sandbox ngay trong container của nó; muốn dùng docker sandbox thì cần Docker socket và workspace được bind-mount cùng đường dẫn với máy host.
| `production` | Postgres HA (bên ngoài), ≥2 server sau load balancer, runner pool trên VM hoặc K8s, LiteLLM, S3, OIDC, OTel | Doanh nghiệp |

---

## 28. Mô hình đe dọa (threat model)

| Mối đe dọa | Kịch bản | Biện pháp |
|---|---|---|
| Prompt injection dẫn tới đẩy dữ liệu ra ngoài | Nội dung repo hay issue điều khiển agent gửi mã nguồn ra ngoài | Egress chặn mặc định + allowlist, gateway là lối ra LLM duy nhất, log prompt tại gateway |
| Agent thoát sandbox | Lỗ hổng kernel | `minIsolation` theo chính sách, khuyến nghị microVM cho repo nhạy cảm |
| Agent giả mạo bằng chứng | Agent sửa report hoặc đọc khóa ký | Khóa nằm ở runner daemon ngoài sandbox, report do runner tạo, checks do runner điều khiển, CI độc lập |
| Agent sửa test để "pass" | Sửa hoặc xóa test | `protectedPaths`, CI độc lập, reviewer người |
| Agent commit credential | Ghi khóa vào code hay cấu hình, bị push và nằm lại trong lịch sử | Quét secret mọi thay đổi trước khi push (ADR 0032) |
| Agent đọc credential đã commit | Secret có sẵn trong repository bị gửi tới nhà cung cấp model và dùng được qua egress được phép | Quét checkout trước khi agent bắt đầu; `scan.onBaseSecret: fail` giữ agent tránh xa (ADR 0054) |
| Lộ credential SCM | Token bị agent đọc | Token ngắn hạn, scope một repo, push chỉ được vào prefix nhánh của run (nếu SCM hỗ trợ), thu hồi khi lease của nó kết thúc (token project của GitLab, token của GitHub App; ADR 0070) |
| Runner bị chiếm | Kẻ tấn công dùng credential của runner | Credential gắn khóa Ed25519, thu hồi được, server kiểm tra lease và digest |
| Chi phí mất kiểm soát | Vòng lặp agent | Virtual key có trần ở gateway, `maxTurns`, `maxFixRounds`, `maxVisits` |
| Leo thang quyền qua cấu hình | Project nới lỏng chính sách | Admission từ chối khi vi phạm `mandatory`, audit mọi lần apply |
| Plugin độc hại | Plugin cộng đồng chứa mã xấu | Ghim digest, kiểm chữ ký theo trust policy, plugin chạy tiến trình riêng |
| Sửa lịch sử audit | Xóa dấu vết | Hash chain + checkpoint ký + không có quyền UPDATE/DELETE + xuất ra WORM |
| Webhook giả | Kích hoạt signal giả | Xác minh chữ ký hoặc token theo provider, secret riêng từng project cho webhook CI chung (ADR 0057), chống replay |

Kết quả rà soát (M9): `docs/security-review.md` đối chiếu từng dòng với các test kiểm tra nó, và liệt kê những chỗ còn thiếu.

---

## 29. Chiến lược kiểm thử

| Tầng | Nội dung | Công cụ |
|---|---|---|
| Unit | Policy merge (bảng test và golden), CEL, DSSE/PAE (đối chiếu test vector của spec), hash chain | `go test` |
| Reconciler | Bảng (trạng thái, sự kiện) → Decision kỳ vọng. Có property test: mọi chuỗi sự kiện hợp lệ đều kết thúc ở trạng thái cuối, không tạo node trùng | `go test`, `pgregory.net/rapid` |
| Store/Engine | Postgres nhúng: concurrency (N worker), crash giữa Apply, lease hết hạn | Postgres nhúng |
| Runner | Pipeline với sandbox `process` + harness `mock` + scm `local` | |
| Conformance | Mỗi interface plugin | `conformance/` |
| E2E | `bloomery demo`: workflow mẫu đi qua agent → gate → human approve → foreach 2 story (story 1 thất bại verify ở lần đầu, sửa ở vòng 1) → integrate → script → signal → MR local. Sau đó kiểm `bloomery verify` hợp lệ và `bloomery audit verify` hợp lệ | `test/e2e` |
| Chaos | Kill server ngẫu nhiên khi e2e đang chạy, kết quả cuối phải giống hệt bản không bị kill | e2e + flag |
| Docker | Sandbox docker và egress (chặn host ngoài allowlist) | `testcontainers-go`, chỉ chạy khi có Docker |

Cách hiện thực (M7): `bloomery demo` chạy luồng E2E ở trên (`examples/workflows/demo.yaml`: design → check → review → foreach `stories` qua 2 story, story 0 được sửa ở vòng verify 1 → integrate → test → wait `ci`, demo gửi signal như một pipeline CI → open-mr), rồi kiểm bundle bằng chứng offline và chuỗi audit, và chờ comment xác minh trên merge request. Chaos test (`TestChaosServerKills`, `make test-chaos`) chạy server như một subprocess, SIGKILL rồi khởi động lại nó vào thời điểm ngẫu nhiên (tối đa `BLOOMERY_CHAOS_KILLS` lần, seed `BLOOMERY_CHAOS_SEED`), và so kết quả với một lần chạy không bị kill: trạng thái run và node, cây của nhánh run, các commit của task, merge request và comment của nó, số lượng và tính hợp lệ của bằng chứng, chuỗi audit. Test này phát hiện runner đánh fail task khi upload artifact gặp server đang khởi động lại; nay các lời gọi server lỗi với mã tạm thời được thử lại.

---

## 30. Phạm vi v0.1 và ngoài phạm vi

**Trong v0.1:**
- Toàn bộ mục 6–12 và 15–24 ở mức đã ghi "v0.1".
- Sandbox `process` và `docker`. Data `none` và `seed`.
- Harness `mock` và `claude-code`. SCM `local` và `gitlab`.
- Gateway `passthrough` và `litellm`. Signer `file`. Artifact `fs` và `s3`. Webhook.
- UI tối thiểu: danh sách run, chi tiết run (đồ thị node và trạng thái, log, artifact), inbox, bằng chứng, runner, chỉ số.
- OIDC, docker-compose.

**Ngoài v0.1 (v0.2+):** subflow, sandbox microVM (Kata), data `branch`/`sharedReadOnly`, Windows runner, GitHub SCM, Codex/goose harness, Sigstore/KMS signer, 3-way merge khi nâng cấp pack, OpenFGA/Cedar, Helm chart, A2A, kho skill và MCP có duyệt cùng trang danh mục Skills (ADR 0025), nguồn tri thức (ADR 0026), tự cập nhật runner (canary/rollback), `agentFix` khi xung đột.

---

## 31. Danh sách ADR

Ghi trong `docs/adr/NNNN-<tên>.md` theo mẫu: Context, Decision, Consequences, Alternatives considered. ADR chỉ viết bằng tiếng Anh.

| # | Quyết định |
|---|---|
| 0001 | Go cho lõi, một binary duy nhất |
| 0002 | Engine reconciler trên Postgres, không dùng Temporal ở v0.1 |
| 0003 | Connect RPC cho API và runner protocol |
| 0004 | Chính sách hai phần (mandatory/defaults) với toán tử gộp theo trường. Vi phạm bị từ chối lúc admission |
| 0005 | CEL cho mọi biểu thức |
| 0006 | DSSE + in-toto Statement v1 cho bằng chứng. Khóa ký luôn nằm ngoài sandbox |
| 0007 | Plugin: builtin + go-plugin gRPC + container step. Phân phối qua OCI có chữ ký |
| 0008 | Dùng Agent Skills, MCP và AGENTS.md thay vì định dạng riêng |
| 0009 | Postgres nhúng cho dev thay vì SQLite (một dialect duy nhất) |
| 0010 | Claim wakeup, khóa run và lập lịch lại cho engine |
| 0011 | File người dùng tĩnh và RBAC theo phạm vi trong v0.1 |
| 0012 | Giao thức runner và workspace của run: JobSpec từ snapshot, lease id, không commit trùng |
| 0013 | Vòng tự kiểm: chạy check sau agent, vòng sửa, đường dẫn được bảo vệ |
| 0014 | Harness Claude Code |
| 0015 | Sandbox Docker |
| 0016 | Sidecar proxy egress: egress chặn mặc định, allowlist lấy từ JobSpec |
| 0017 | Build sandbox template |
| 0018 | Provider dữ liệu seed |
| 0019 | Ngân sách, model gateway và event |
| 0020 | Foreach và tích hợp tuần tự |
| 0021 | OIDC, session và API token |
| 0022 | Chỉ số quy trình |
| 0023 | Plugin chạy ngoài process |
| 0024 | Phân phối plugin: OCI artifact ký bằng cosign |
| 0025 | Registry skill và MCP: duyệt, mức rủi ro, ghim digest, MCP gateway |
| 0026 | Nguồn tri thức |
| 0027 | Duyệt thay đổi McpServer |
| 0028 | SCM provider GitHub |
| 0029 | Trigger từ issue và liên kết danh tính SCM |
| 0030 | Harness `cli` khai báo bằng cấu hình |
| 0031 | Workflow nằm trong pack |
| 0032 | Quét secret trong thay đổi của task trước khi push |
| 0033 | Xóa secret khỏi log task và verify report |
| 0034 | Trang tài liệu dựng từ docs/ tại chỗ |
| 0035 | Kết quả CI cho đúng commit của run |
| 0036 | Run theo lịch |
| 0037 | Duyệt trong chat |
| 0038 | Secret store |
| 0039 | Issue tracker |
| 0040 | Protected path từ chính sách, duyệt thay vì thất bại |
| 0041 | Run khởi chạy từ nội dung không tin cậy |
| 0042 | Runner pool và nơi chạy task |
| 0043 | Vai trò từ nhóm của identity provider |
| 0044 | Subflow |
| 0045 | Kiểm tra nhánh đã tích hợp |
| 0046 | Danh sách file thay đổi từ phía tin cậy |
| 0047 | Agent giải xung đột khi integrate |
| 0048 | SCIM provisioning |

---

## 32. Thuật ngữ

| Thuật ngữ | Nghĩa |
|---|---|
| Run | Một lần thực thi workflow |
| NodeInstance | Một lần một node được kích hoạt trong run |
| Task | Đơn vị công việc gửi cho runner |
| Visit | Số lần một node được quay lại trong vòng lặp |
| Snapshot | Bộ cấu hình bị đóng băng lúc tạo run |
| Harness | Lớp chuyển đổi để điều khiển một agent CLI cụ thể |
| Mandatory / Defaults | Phần chính sách bắt buộc (chỉ siết) và phần mặc định (được ghi đè) |
| Pack | Gói phương pháp luận có phiên bản |
| Attestation | Bằng chứng có chữ ký theo in-toto/DSSE |
| Egress allowlist | Danh sách đích mạng sandbox được phép kết nối |
