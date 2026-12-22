# Viết workflow

`Workflow` là một đồ thị các node thuộc một project. Lúc bắt đầu, run đóng
băng workflow, chính sách hiệu lực và mọi profile nó dùng, nên sửa chúng về
sau không ảnh hưởng run đang chạy. Tham chiếu đầy đủ: DESIGN §8.

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: fix-bug, scope: project/shop}
spec:
  inputs:
    issue: {type: string, required: true}
  start: fix
  nodes:
    fix:
      type: agent
      agent: coder                     # AgentProfile
      sandbox: python                  # SandboxTemplate
      prompt: "Fix issue: ${{ inputs.issue }}"
      verify: true                     # vòng tự kiểm
      next: review
    review:
      type: human
      approvers: {role: Reviewer, count: 1}
      onReject: {goto: fix, maxRejects: 2}
      next: open-mr
    open-mr:
      type: action
      action: scm.openMergeRequest
      with: {title: "Fix: ${{ inputs.issue }}"}
```

Nạp bằng `bloomery apply -f fix-bug.yaml`. Admission kiểm schema, biểu
thức, mọi tham chiếu và chính sách trước khi lưu bất cứ thứ gì;
`--dry-run` cho xem trước những gì sẽ thay đổi.

## Các loại node

| type | làm gì | trường chính |
|---|---|---|
| `agent` | chạy agent harness trong sandbox trên runner; commit vào nhánh của run | `agent`, `prompt`, `sandbox`, `produces`, `verify`, `outputsSchema`, `context` |
| `script` | chạy một lệnh trong sandbox (build, test, migration) | `run`, `sandbox`, `dataPlan` |
| `gate` | tính một điều kiện CEL rồi đi tới `then` hoặc `else` | `when`, `then`, `else`, `maxVisits` |
| `human` | chờ người thuộc một job role duyệt | `approvers`, `separationOfDuties`, `onReject`, `form` |
| `wait` | chờ một signal (kết quả CI, sự kiện ngoài), có thể lọc bằng điều kiện | `signal`, `match`, `timeout`, `failOn` |
| `foreach` | chạy `template` một lần cho mỗi phần tử, song song, rồi tích hợp các nhánh | `items`, `maxParallel`, `template`, `integrate` |
| `action` | gọi một action chạy trên server | `action` (`scm.openMergeRequest`, `scm.comment`), `with` |
| `subflow` | chạy workflow khác thành một run con và nhận outputs của nó | `workflow`, `with` |

Node nào cũng có thể đặt `next`, `runBy` (job role được phép chạy hoặc chạy
lại node) và `policy` (tầng chính sách Node, xem [Chính sách](policies.md)).

Node `agent` hoặc `script` có `sandboxOptional: true` chạy trong sandbox mặc
định của runner khi project không thấy `SandboxTemplate` nào tên như trong
`sandbox`, thay vì bị từ chối; snapshot của run ghi một cảnh báo. Pack dùng nó để nhắc
tới một template mà chỉ một số project định nghĩa (ADR 0079).

## Biểu thức

`${{ … }}` trong chuỗi và các trường `when`/`items`/`match` là CEL. Có sẵn:

- `inputs.<tên>` — input của run;
- `run.id`, `run.branch`, `run.triggeredBy` và `run.commit` — commit đầu
  nhánh run sau lần đẩy gần nhất;
- `nodes['<key>'].outputs`, `nodes['<key>'].artifacts` — kết quả của các
  node đã xong;
- `nodes['<key>'].changes` — các file mà commit của node đã thay đổi (xem
  [Rẽ nhánh theo file thay đổi](#re-nhanh-theo-file-thay-đoi));
- `feedback` — nhận xét của người duyệt sau khi từ chối, rỗng nếu không có;
- `artifact('<tên>').path` — artifact đã tạo trước đó;
- `now()`;
- `item`, `index` trong template của `foreach`;
- `signal.name`, `signal.payload` trong `match` của node `wait`.

Biểu thức được kiểm kiểu ngay khi apply workflow.

## Output và artifact của agent

Agent ghi kết quả có cấu trúc vào `.bloomery/outputs.json` trong workspace,
script cũng có thể làm vậy. `outputsSchema` (JSON Schema) được đưa cho agent
và dùng để kiểm kết quả: outputs không khớp, hoặc không có trong khi schema
bắt buộc một trường, thì task thất bại với `outputs_invalid`. Các file trong
`produces` được tải lên làm artifact và ghi vào attestation đã ký của task. Pack có
thể gán cho mỗi loại artifact một đường dẫn và một hợp đồng (heading bắt
buộc, JSON Schema) để runner kiểm.

## Tri thức của công ty

Một node agent có thể bắt đầu với các đoạn tài liệu lấy từ knowledge
source của project ([Knowledge source](operations.md#knowledge-source)):

```yaml
implement:
  type: agent
  agent: coder
  prompt: "Fix ${{ inputs.issue }}"
  context:
    knowledge:
      - {query: "${{ inputs.title }}", k: 8}               # mọi source project được đọc
      - {query: "refund rules", sources: [payments-docs]}   # chỉ source này
```

Query là template, được render lúc tạo task. Khi task bắt đầu, runner nhờ
server chạy chúng dưới danh nghĩa người đã khởi động run, theo policy của
project, rồi ghi các đoạn tài liệu vào `.bloomery/knowledge.md` trong
workspace. Agent được báo rằng file này là tài liệu tham khảo, không phải
chỉ thị. File không bao giờ được commit, và các tài liệu đã đọc được liệt
kê trong attestation đã ký của task. Query nêu tên một source mà project
không được đọc sẽ làm task fail.

Muốn agent tự tra cứu trong lúc làm việc, thêm `knowledgeSearch`:

```yaml
  context:
    knowledgeSearch: {sources: [payments-docs, handbook], maxCalls: 20}
```

Khi đó runner cấp cho agent một MCP server tên `bloomery-knowledge` với
hai tool: `search` (một query, tùy chọn kèm source và limit) và `get`
(đọc cả một tài liệu, theo source và id tài liệu mà lần search trả về).
Mỗi lần gọi được server kiểm theo cùng quy tắc như query ghim sẵn, chỉ
trong các source liệt kê ở đây, và được tính vào `maxCalls`; mọi tài
liệu trả về được liệt kê trong attestation. Nếu agent profile giới hạn
tool (`allowedTools`), hãy cho phép cả hai tool này; với Claude Code là
`mcp__bloomery-knowledge__search` và `mcp__bloomery-knowledge__get`.
Policy `knowledge.requirePinned: true` cấm `knowledgeSearch`, nên project
nhạy cảm chỉ nhận các query ghim sẵn.

### Lesson

Một node agent có thể đề xuất lesson để người duyệt:

```yaml
    impl:
      type: agent
      lessons: {max: 3, appliesTo: [project, unit]}
```

Agent được báo rằng nó có thể ghi `.bloomery/lessons.json`, một mảng
`{title, body, appliesTo}`: title một dòng, body Markdown tối đa 4000
byte, và `project`, `unit` hoặc `org` trong số các đích node cho phép
(mặc định `project`; `unit` là unit của project). File không bao giờ được
commit, secret scan luôn quét nó, và file sai định dạng làm task fail.
Lesson của task fail bị bỏ. Mỗi lesson chờ trong Inbox của những người
được quyết định (xem guide vận hành); không gì đến được agent khác trước
khi có người duyệt.

Lesson đã duyệt chỉ đến được agent qua knowledge context của nó. Với các
source mà mọi task nên đọc trọn, như lesson, dùng query `all` thay cho tìm
kiếm (ADR 0052):

```yaml
      context:
        knowledge:
          - {all: true, sources: [code-lessons, lessons]}
          - {query: "payment retries", k: 5}
```

Query này trả mọi tài liệu của các source, mới nhất trước, tối đa 32 KiB;
log của task ghi rõ khi có tài liệu bị bỏ. Policy `knowledge.required` thêm
query tương tự cho mọi task agent dưới một scope (xem guide vận hành).

Với `verify: true`, sau khi agent chạy xong runner chạy các lệnh kiểm của
project (`Project.spec.verify.commands`, ví dụ `test`). Lệnh nào trượt thì
kết quả được đưa lại cho agent, tối đa `verify.maxFixRounds` vòng.

### Kiểm lại trong sandbox mới

Vòng sửa chạy check ngay nơi agent làm việc, nên một file agent không đưa
vào commit, hay một công cụ nó đã sửa, có thể khiến check pass. Policy
`verify.freshSandbox: true` thêm một lượt chạy (ADR 0051): khi check đã
pass, runner commit, bỏ sandbox của agent và chạy lại mọi check trên đúng
commit đó trong một sandbox mới, sau khi chạy lại setup của template và
data plan. Chỉ commit pass ở đó mới được push, và lượt chạy này là verify
report mà task ký (`freshSandbox: true`). Nếu fail, task fail với
`verify_failed` và thông báo gợi ý tìm các file commit bỏ sót; không có
vòng sửa. Mỗi task tốn thêm một lần dựng sandbox, trong cùng
`task.timeoutMinutes`.

### File được bảo vệ

File trong `verify.protectedPaths` không được thay đổi: mặc định, sửa vào
đó thì task thất bại. Danh sách này gồm `Project.spec.verify.protectedPaths`
của project cộng với trường chính sách `verify.protectedPaths`, nên tổ chức
hay unit có thể bảo vệ những file mà mọi lệnh kiểm dựa vào (ADR 0040).
File do runner và harness tự ghi và không bao giờ commit
(`.bloomery/outputs.json`, state của harness trong `.bloomery/harness/`)
không tính là thay đổi, nên kể cả `**` cũng chỉ bắt sửa đổi của agent:

```yaml
kind: Policy
metadata: {name: checks, scope: unit/dev}
spec:
  mandatory:
    verify:
      protectedPaths: [.golangci.yml, "**/arch_test.go", .github/workflows/**]
      protectedReviewRoles: [SA]
  defaults:
    verify: {onProtectedChange: review}
```

Với `onProtectedChange: review`, sửa file được bảo vệ không làm task thất
bại. Thay đổi vẫn được push, và node chờ cho tới khi mỗi vai trò trong
`protectedReviewRoles` có một người duyệt, từ Inbox hoặc bằng
`bloomery inbox approve <run> <node>` (`<key>[<index>]` với một item của
foreach). Người khởi chạy run và người mà node chạy thay đều không được
duyệt. Người duyệt đọc diff trong artifact `protected-changes` của run.
Từ chối thì run thất bại. Đặt `onProtectedChange: fail` trong `mandatory`
thì không project nào bên dưới chuyển sang review được, và `review` mà
không có vai trò nào thì giống `fail`.

Thay đổi của mọi task agent và script đều được quét secret trước khi push
(ADR 0032). Có phát hiện thì task thất bại với `secret_detected`; thông
báo lỗi chỉ ghi file, dòng và luật, không bao giờ ghi secret, và không có
gì lên nhánh. Đường dẫn chứa khóa giả, như fixture của test, đặt trong
`Project.spec.verify.secretAllow` (glob). Comment kiểu `gitleaks:allow`
trong code bị bỏ qua, vì agent có thể tự viết chúng.

Trước khi agent bắt đầu, các file đã có sẵn trong repository cũng được
quét, vì agent sẽ đọc chúng và gửi tới model của nó (ADR 0054). Mặc định,
một phát hiện chỉ là cảnh báo trong log task và trong attestation, và
agent vẫn chạy. Policy `scan.onBaseSecret: fail` thì dừng task với
`base_secret_detected`, cho tới khi secret được xoá khỏi repository và
được thay mới; `off` bỏ qua bước quét. `verify.secretAllow` cũng áp dụng
ở đây.

Secret được in ra trong lúc task chạy, bởi agent, check hay bước dựng
sandbox, hiện thành `[REDACTED]` trong log task và trong verify report
(ADR 0033).

## Kiểm tra kết quả merge của foreach

Từng story có thể qua check riêng của nó mà vẫn hỏng khi merge với các
story khác. `integrate.verify: true` chạy các check của project trên
merge commit trước khi push nhánh của run (ADR 0045):

```yaml
build:
  type: foreach
  items: "inputs.stories"
  template: {type: agent, agent: dev, sandbox: node20, prompt: "..."}
  integrate: {verify: true}
```

Các check chạy trong sandbox của template, cùng data plan của nó. Một
check thất bại thì không push gì và foreach thất bại với
`integrate_verify_failed`; dù đạt hay không, verify report vẫn được gắn
vào task. Policy `verify.afterIntegrate: true` bật việc này cho mọi
foreach ở dưới tầng đó.

## Giải xung đột merge

Hai story cùng sửa một file (bảng route, enum, changelog) sẽ xung đột khi
foreach merge chúng. Mặc định foreach thất bại với `merge_conflict` kèm
danh sách file xung đột. `integrate.onConflict: agentFix` giao cho agent
của template giải chúng (ADR 0047):

```yaml
build:
  type: foreach
  items: "inputs.stories"
  template: {type: agent, agent: dev, sandbox: node20, prompt: "..."}
  integrate: {onConflict: agentFix, verify: true}
```

Agent chạy một lần cho mỗi lần merge bị xung đột, trong sandbox của
template, theo policy và ngân sách của foreach, với prompt cố định nêu
nhánh và các file. Sau đó runner kiểm tra không còn dấu xung đột, không
protected path nào bị sửa và không có secret nào được ghi, rồi commit
merge. Chỉ cần một kiểm tra hỏng là không push gì. `outputs.resolved` của
foreach liệt kê các merge agent đã giải; attestation của task cũng vậy.
Thêm `verify: true` để chạy check của project trên kết quả.

## Rẽ nhánh theo file thay đổi

`outputs` của agent là những gì agent tự khai. `nodes['<key>'].changes`
là những gì commit của node thực sự thay đổi: runner liệt kê bằng git
ngoài sandbox, ký trong attestation của task, và server từ chối kết quả
không khớp (ADR 0046). Gồm `files` (đã sắp xếp, tối đa 2000),
`fileCount`, số dòng `added` và `deleted`, và `truncated`. Với foreach,
đó là kết quả đã merge.

`touches(changes, glob)` so các file với một glob theo cú pháp protected
path, nên một gate có thể gửi thay đổi sổ cái cho kiến trúc sư:

```yaml
needs-sa:
  type: gate
  when: "touches(nodes['build'].changes, 'core/ledger/**')"
  then: sa-review
  else: open-mr
```

Khi danh sách bị cắt, `touches` trả về true: một đường dẫn có thể nằm
trong phần không được liệt kê. Các trường hợp khác thì dùng CEL trên danh
sách, ví dụ `nodes['build'].changes.files.exists(f, f.endsWith('.sql'))`.

## Gọi workflow khác

Node `subflow` chạy một workflow khác của cùng project (hoặc của pack của
nó) thành một run con, chờ nó xong rồi nhận outputs của nó (ADR 0044).
Workflow được gọi khai báo nó nhận gì và trả về gì:

```yaml
kind: Workflow
metadata: {name: security-review, scope: project/shop}
spec:
  inputs: {target: {type: string, required: true}}
  outputs: {verdict: "${{ nodes['decide'].outputs.form.verdict }}"}
  start: decide
  nodes:
    decide:
      type: human
      approvers: {role: Security, count: 1}
      form: {type: object, required: [verdict], properties: {verdict: {type: string, enum: [pass, fail]}}}
---
kind: Workflow
metadata: {name: deliver, scope: project/shop}
spec:
  start: build
  nodes:
    build: {type: agent, agent: dev, prompt: "...", next: review}
    review:
      type: subflow
      workflow: security-review
      with: {target: "${{ run.branch }}"}
      next: ship
    ship: {type: action, action: scm.openMergeRequest, with: {title: "${{ nodes['review'].outputs.verdict }}", target: main}}
```

- Các workflow được gọi bị đóng băng lúc run bắt đầu, nên sửa chúng sau
  đó không ảnh hưởng run. Run bị từ chối nếu thiếu workflow được gọi,
  `with` không khớp input của nó, các workflow gọi nhau thành vòng, hoặc
  lồng sâu quá ba tầng. Giá trị sai kiểu chỉ biết được sau khi render
  `with`, nên khi đó node thất bại với `subflow_failed`.
- Run con chạy dưới danh nghĩa người mà node chạy cho, bắt đầu từ commit
  mới nhất của cha, và chỉ được chi tối đa phần ngân sách cha còn lại.
  Run con của một run bắt đầu từ issue coi mọi input là không tin cậy.
- Run con thất bại hoặc bị hủy thì node thất bại với `subflow_failed`.
  Hủy run cha thì run con cũng bị hủy.
- `bloomery run get` và trang run có link tới run con và run cha; chi phí
  của run con được tính vào node của cha.

## Vòng lặp phải có giới hạn

Một chu trình trong đồ thị cần có `gate` với `maxVisits` hoặc node `human`
với `onReject.maxRejects`; admission từ chối chu trình không giới hạn.

## Chạy

```bash
bloomery run start --project shop --workflow fix-bug --input issue="Crash on empty cart" --watch
bloomery run get <run-id>
bloomery inbox list                       # các phê duyệt đang chờ bạn, kèm artifact cần đọc
bloomery run artifact <run-id> <artifact-id>
bloomery inbox approve <run-id> review
bloomery run signal <run-id> ci.pipeline.succeeded
bloomery run cancel <run-id>
```

Run bị từ chối khi một giá trị không đúng `type` đã khai báo của input.
`--input` truyền nguyên văn input kiểu `string` (`--input version=1.4`) và
đọc input khác như JSON (`--input count=3`, `--input 'tags=["a","b"]'`).

Dùng `--idempotency-key` khi script có thể gọi lại `run start`.

Run mà engine không xử lý được, do lỗi của Bloomery hoặc state không đọc
được, sẽ bị **tạm giữ** thay vì thất bại: `run get` và UI hiện `held` kèm lý
do, và phần việc đã làm vẫn được giữ. Sau khi nâng cấp hoặc sửa dữ liệu,
org-admin chạy `bloomery run resume <run-id>` để run chạy tiếp; `run cancel`
cũng dùng được với run đang bị giữ.

## Chờ CI

Node `wait` có thể giữ run lại cho tới khi CI của repository đã kiểm nhánh
run:

```yaml
ci:
  type: wait
  signal: ci.pipeline.succeeded
  failOn: [ci.pipeline.failed]
  timeout: 2h
  next: open-mr
```

SCM provider biến webhook CI thành các signal này (pipeline của GitLab,
workflow run của GitHub Actions; xem [Vận hành](operations.md)). Kết quả CI
chỉ được tính cho commit mà run đẩy gần nhất: kết quả của lần đẩy trước
vẫn được lưu nhưng không bao giờ được dùng cho commit hiện tại, kể cả khi
nó tới sau lúc node wait bắt đầu (ADR 0035). Signal trong `failOn` làm node
thất bại ngay, không chờ tới `timeout`. Gửi
`bloomery run signal <run-id> ci.pipeline.succeeded` không kèm payload để
vượt qua CI bằng tay.

### CI nằm ngoài SCM

Jenkins, Buildkite hay CI nào khác không phải SCM của repository thì gửi
kết quả tới webhook CI của project (ADR 0057). Đặt cho project một tên
secret; server đọc giá trị của nó như các secret khác (từ biến môi trường
hoặc secret store, xem [Vận hành](operations.md)), còn CI giữ cùng giá trị
đó:

```yaml
kind: Project
metadata: {name: shop, scope: unit/dev}
spec:
  repo: {provider: gitlab, url: https://gitlab.example/shop.git}
  ci: {webhookSecretEnv: BLOOMERY_CI_SHOP}   # phải bắt đầu bằng BLOOMERY_CI_; giá trị dài ít nhất 16 byte
```

Khi pipeline xong, CI gửi branch, commit nó đã kiểm và kết quả, ký bằng
secret đó (`Bloomery-Signature`, cùng cách ký với webhook ra của Bloomery;
timestamp phải lệch không quá năm phút so với đồng hồ của server):

```sh
#!/bin/sh
# ci-report.sh succeeded|failed
set -eu
body=$(printf '{"ref":"%s","sha":"%s","status":"%s","url":"%s"}' \
  "$BRANCH_NAME" "$GIT_COMMIT" "$1" "$BUILD_URL")
t=$(date +%s)
sig=$(printf '%s.%s' "$t" "$body" | openssl dgst -sha256 -hmac "$BLOOMERY_CI_SECRET" | sed 's/^.* //')
curl -fsS -X POST https://bloomery.example.com/hooks/ci/shop \
  -H 'Content-Type: application/json' \
  -H "Bloomery-Signature: t=$t,v1=$sig" \
  --data-binary "$body"
```

Trong pipeline multibranch của Jenkins (đã có sẵn `BRANCH_NAME`,
`GIT_COMMIT` và `BUILD_URL`):

```groovy
post {
  success { withCredentials([string(credentialsId: 'bloomery-ci-shop', variable: 'BLOOMERY_CI_SECRET')]) { sh './ci-report.sh succeeded' } }
  failure { withCredentials([string(credentialsId: 'bloomery-ci-shop', variable: 'BLOOMERY_CI_SECRET')]) { sh './ci-report.sh failed' } }
}
```

Body là `{ref, sha, status, name?, url?}`: `ref` là nhánh run (có thể kèm
`refs/heads/`), `sha` là commit id đầy đủ, `status` là `succeeded` hoặc
`failed`, còn `name` và `url` mô tả pipeline. Nó thành
`ci.pipeline.succeeded` hoặc `ci.pipeline.failed` cho các run đang chạy
của project trên nhánh đó, theo quy tắc commit ở trên. Server trả 202
(`{"signals": [...]}`, hoặc `{"duplicate": true}` khi một request bị gửi
hai lần), 400 khi body sai, 401 khi chữ ký sai hoặc quá cũ, và 404 khi
project không có `spec.ci`.

## Chạy theo lịch

Project có thể chạy workflow theo lịch (ADR 0036). Lịch nằm trong project,
nên project cũng đặt lịch được cho workflow lấy từ pack:

```yaml
kind: Project
metadata: {name: shop, scope: unit/dev}
spec:
  repo: {provider: github, url: https://github.com/acme/shop}
  members: [alice]
  schedules:
    weekly-deps:
      workflow: upgrade-deps
      cron: "0 6 * * 1"          # năm trường, hoặc @hourly, @daily, @weekly, @monthly, @yearly
      timezone: Europe/Berlin    # mặc định UTC
      inputs: {}                 # giá trị cố định
```

Run chạy dưới tên người đã apply project, nên người đó phải là thành viên
project; họ không tự duyệt được run theo lịch của mình. Mỗi lịch chỉ chạy
một run một lúc: slot tới khi run trước còn chạy sẽ bị bỏ qua. Slot bị lỡ
lúc server tắt không chạy bù. Slot không chạy được (workflow không tồn
tại, input sai) được ghi là bị từ chối và phát event
`dev.bloomery.schedule.rejected`.

```bash
bloomery schedule list --project shop     # owner, slot kế tiếp, kết quả gần nhất
```

Giao diện web hiện cùng danh sách này trên trang của project (Resources →
Project → tên project), phía trên YAML: workflow, cron và múi giờ, owner,
slot kế tiếp của từng lịch, và kết quả của slot gần nhất, là link tới run
mà slot đó khởi chạy kèm trạng thái của run, hoặc lý do slot bị bỏ qua hay
bị từ chối.

## Ví dụ

`examples/workflows/demo.yaml` dùng mọi loại node trừ data plan của
`script`; `examples/getting-started.yaml` là luồng feature-delivery ở
DESIGN §8.1, có job role và chính sách phân tầng.
