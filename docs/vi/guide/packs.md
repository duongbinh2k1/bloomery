# Pack

`Pack` đóng gói một phương pháp làm việc — job role, hợp đồng artifact,
chính sách, và tham chiếu tới workflow, agent profile, skill — để nhiều
project cùng dùng và đi cùng nhịp. Tham chiếu: DESIGN §14.

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Pack
metadata: {name: speckit, scope: org}
spec:
  version: 1.2.1
  roles: [PM, Architect, Dev]
  artifactTypes:
    - name: spec
      path: docs/spec.md
      schema: {requiredHeadings: ["Problem", "Acceptance criteria"]}
    - name: design
      path: docs/design.md
      schema: {requiredHeadings: ["Context", "Decision"]}
  policy:
    mandatory: {agent: {maxTurns: 30}, verify: {required: true}}
```

## Dùng pack trong project

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: core-gl, scope: unit/dev-center/team-a}
spec:
  repo: {provider: gitlab, url: https://gitlab.example.com/fin/core-gl.git}
  jobRoles: {BA: [alice], SA: [bob, carol], Dev: [dave]}
  packs:
    - name: speckit
      version: "^1.2"                 # ràng buộc semver
      roleMapping: {PM: BA, Architect: SA, Dev: Dev}
```

Admission kiểm rằng:

- pack tồn tại ở một phiên bản thỏa ràng buộc;
- mọi role của pack được ánh xạ đều có trong pack, và đích ánh xạ là một
  job role của project;
- chính sách của pack không nới lỏng tầng nào phía trên. Pack nằm giữa các
  unit và project, nên project cũng không nới lỏng được những gì pack yêu
  cầu.

## Hợp đồng artifact

Node nào ghi một loại artifact trong `produces` thì lấy đường dẫn từ pack.
Agent chạy xong, runner kiểm hợp đồng (heading Markdown bắt buộc, hoặc JSON
Schema cho file JSON); vi phạm được đưa lại cho agent như một test trượt,
trong giới hạn `verify.maxFixRounds`.

## Workflow trong pack

Pack có thể mang theo cả quy trình. Project liệt kê pack thì chạy được các
workflow đó theo tên, với role của pack ánh xạ sang role của project (ADR
0031):

```yaml
kind: Pack
metadata: {name: starter, scope: org}
spec:
  version: 1.0.0
  roles: [Author, Reviewer]
  workflows:
    - name: fix-issue
      spec:                      # spec của Workflow, như trong Viết workflow
        start: implement
        nodes: {...}
```

- Admission kiểm từng workflow theo role của pack (`runBy`,
  `approvers.role`) và theo chính sách phía trên pack.
- Agent profile, sandbox template và data plan mà workflow của pack nhắc
  tới được tìm từ project lúc bắt đầu run, nên mỗi tổ chức hay project tự
  định nghĩa, ví dụ, profile `coder` của mình. Template mà workflow đánh dấu
  `sandboxOptional` có thể không có: khi đó node chạy trong sandbox mặc
  định của runner (ADR 0079).
- Run bị từ chối nếu workflow dùng một role mà project không có trong job
  role và cũng không ánh xạ trong `roleMapping`.
- Project ghi đè workflow của pack bằng cách apply `Workflow` cùng tên. Khi
  có nhiều pack, pack đứng trước trong `spec.packs` thắng.
- Run ghi lại phiên bản pack đã định nghĩa nó (`pack/starter@1.0.0`); hộp
  thoại Start run trên UI cũng hiện thông tin này.

## Check rules

Các file mà check đọc, như cấu hình lint, luật kiến trúc hay ngưỡng trùng
lặp, thường nằm trong repository mà agent sửa, nên agent được yêu cầu làm
cho check pass có thể nới lỏng chúng. Pack có thể mang các file đó thay
cho repository (ADR 0050). Đẩy một thư mục chứa file luật:

```bash
bloomery check-rules push ./rules/go-service --as admin
```

Lệnh in ra digest của bundle. Ghim digest đó trong pack rồi apply pack:

```yaml
kind: Pack
metadata: {name: go-service, scope: org}
spec:
  version: 1.1.0
  checkRules: {digest: "sha256:3f2a…"}
```

Mọi run của project dùng pack này mount các file ở chế độ read-only tại
`/bloomery/check-rules/go-service`; `$BLOOMERY_CHECK_RULES` chứa
`/bloomery/check-rules`. Trỏ lệnh verify của project tới đó:

```yaml
kind: Project
spec:
  packs: [{name: go-service, version: "^1.1"}]
  verify:
    commands:
      lint: golangci-lint run --config $BLOOMERY_CHECK_RULES/go-service/golangci.yml
```

- Run giữ nguyên bộ luật lúc nó bắt đầu. Muốn đổi luật, đẩy file mới rồi
  apply pack với digest mới; lịch sử revision của pack ghi lại ai đã đổi.
- Agent đọc được luật nhưng không sửa được, và các file này không bao giờ
  nằm trong commit của nó. Apply pack với digest mà server chưa có sẽ bị
  từ chối.
- Check rules cần sandbox dạng container như `docker`. Sandbox `process`
  không giữ được mount read-only nên từ chối task.

## Holdout check

Agent thấy mọi test thì có thể làm chúng pass bằng cách uốn code theo test
thay vì làm đúng. Đội QA có thể giữ một số check ngoài tầm nhìn của agent
(ADR 0058). Push một thư mục gồm các test ẩn và một script chạy chúng:

```bash
bloomery holdout push ./qa/holdout --as admin
```

Ghim digest được in ra vào một pack do đội QA sở hữu, kèm lệnh chạy:

```yaml
kind: Pack
metadata: {name: qa, scope: org}
spec:
  version: 1.0.0
  holdout:
    digest: "sha256:9c1e…"
    run: sh $BLOOMERY_HOLDOUT/run.sh
```

Sau mỗi task agent của project dùng pack, và sau khi các check của chính
project pass, runner checkout commit của task vào một sandbox mới và chạy
lệnh ở đó, với các file được mount read-only tại `/bloomery/holdout/qa`
(`$BLOOMERY_HOLDOUT`). Lúc đó sandbox của agent đã bị huỷ, và không sandbox
nào của agent từng mount chúng.

- Chỉ giữ lại việc lệnh pass hay fail: log task ghi `passed` hoặc `failed`,
  attestation ghi đúng như vậy. Output bị bỏ đi, nên cả agent này lẫn agent
  sau đều không biết được nội dung test.
- Thất bại thì task fail với `holdout_failed` và không có gì được push.
  Agent không có vòng sửa. Muốn biết lý do, hãy tự chạy holdout trên commit
  đó.
- Script chạy trong work tree của commit, nên có thể chép test của nó vào
  cạnh code (`cp -r $BLOOMERY_HOLDOUT/tests ./hidden_test`) trước khi chạy.
- Giống check rules, holdout cần sandbox dạng container.

## Starter pack

`examples/starters/` có bảy quy trình cho các việc thường gặp, chia thành ba
pack theo những gì project phải cung cấp (ADR 0075). Project liệt kê trong
`spec.packs` các pack mà nó đáp ứng được:

| Pack | Workflow | Project cung cấp |
|---|---|---|
| `starter` (`starter-pack.yaml`) | `fix-issue`, `upgrade-deps`, `refresh-docs`, `migrate-framework` | một `AgentProfile` tên `coder`, `roleMapping` cho `Author` và `Reviewer`, `verify.commands` (ít nhất `test`) |
| `starter-quality` (`quality-pack.yaml`) | `raise-test-coverage`, `fix-scanner-finding` | như trên, thêm `verify.commands.coverage` và `verify.commands.scan` |
| `starter-review` (`review-pack.yaml`) | `review-mr` | `coder` và ánh xạ `Reviewer`; SCM nhận được comment |

| Workflow | Làm gì | Input |
|---|---|---|
| `fix-issue` | Agent xử lý một issue với vòng tự kiểm, reviewer duyệt, rồi mở pull request. Gắn nhãn `bloomery` cho issue GitHub hoặc GitLab là chạy. | `title`, `details` |
| `upgrade-deps` | Agent nâng dependency bằng trình quản lý gói của project (kể cả bản major mang module path mới), sửa chỗ hỏng và liệt kê các bản nâng trong `docs/upgrades.md`; duyệt và mở pull request như trên. | `packages` (không bắt buộc) |
| `refresh-docs` | Agent đối chiếu tài liệu với code và sửa chỗ sai, chỗ thiếu, chỗ không còn tồn tại. File nguồn, test, build, dependency và CI là protected path: sửa một file như vậy thì task fail. Duyệt, pull request. | `scope` (không bắt buộc) |
| `migrate-framework` | Agent viết `docs/migration-plan.md` (Scope, Steps, Behaviour changes, Risks) và liệt kê các bước làm output, chưa sửa code; reviewer duyệt kế hoạch (hoặc từ chối kèm góp ý); agent làm theo kế hoạch với vòng tự kiểm và đánh dấu từng bước đã xong; duyệt; pull request. | `from`, `to`, `details` |
| `raise-test-coverage` | Agent thêm test cho tới khi check `coverage` của project pass. Một gate đọc các file task thực sự đã đổi (ADR 0046): chỉ file test thì sang `review`; có file khác thì sang `scope-review`, để reviewer biết code được test đã bị sửa. | `target`, `notes` |
| `fix-scanner-finding` | Agent sửa một finding cho tới khi check `scan` của project pass, kèm test khi finding liên quan tới hành vi. Cấu hình scanner và danh sách bỏ qua là protected path; prompt cấm comment tắt cảnh báo. Gắn nhãn `bloomery-finding` cho issue là chạy. | `finding` (báo cáo đúng như scanner in ra: text, JSON hoặc SARIF), `title` |
| `review-mr` | Agent review diff của một merge request so với nhánh đích, chỉ với tool đọc (và Write để ghi output), rồi ghi kết luận, các finding (mức độ, path, dòng, tiêu đề, chi tiết) và một comment Markdown theo `outputsSchema`. Reviewer xác nhận (người yêu cầu và người xác nhận có thể là một), rồi `scm.comment` đăng nó lên merge request. Không push gì. | `mergeRequest` (số), `diff`, `title`, `description` |

Pack bắt buộc những gì, và đặt ở đâu:

- Mọi workflow kết thúc ở bước duyệt của role `Reviewer` có tách nhiệm vụ
  (trừ bước xác nhận của `review-mr`); từ chối thì agent làm lại với
  comment là `feedback`, tối đa hai lần.
- `raise-test-coverage` và `fix-scanner-finding` bắt buộc check của mình
  qua `verify.requiredChecks` của node. Lệnh (tức ngưỡng coverage và
  scanner) là của project: lệnh verify đến từ JobSpec, agent không với tới.
  Project thiếu lệnh thì task agent fail với `check_missing`.
- Luật cho một workflow nằm ở policy của node, không ở policy của pack:
  policy của pack áp lên mọi run của project dùng pack. `review-mr` thu hẹp
  `agent.allowedTools` trong `defaults`, nên danh sách hẹp hơn của
  organization vẫn thắng.
- `review-mr` nhận diff làm input: sandbox không có lịch sử git và không có
  credential của SCM, nên người chạy run truyền `git diff main...branch`,
  `gh pr diff` hoặc `glab mr diff`. Nó review các merge request nhắm vào
  nhánh mặc định.

Để dùng, chép `examples/starters/`, đặt `repo.url` và các lệnh verify trong
`my-project.yaml`, và bỏ các pack bạn không đáp ứng được. Agent của
`starter` và `starter-quality` chạy trong `SandboxTemplate` tên `toolchain`
khi project thấy nó (image có ngôn ngữ và công cụ của bạn), không thì chạy
trong sandbox mặc định của runner. Project cần protected path khác hoặc
prompt khác thì ghi đè workflow bằng một workflow cùng tên của mình.

Phần [Bắt đầu nhanh](quickstart.md#5-dùng-starter-pack-trên-repo-của-bạn)
đi qua từng bước với agent mock. Với agent thật, mỗi workflow đã chạy trên
các project nhỏ trong `examples/real-run/starters` (Claude Code trên
DeepSeek sau LiteLLM, 2026-12-13; chi phí theo số LiteLLM đã chốt):

| Workflow | Tình huống | Task agent | Chi phí | Kết quả |
|---|---|---|---|---|
| `raise-test-coverage` | `settle.go` của một thư viện Go, ngưỡng 85% | 1 (76 s) | $0.032 | coverage của package 55.7% → 88.6%, chỉ thêm test; một test được skip để ghi lại một bug nó tìm thấy |
| `fix-scanner-finding` | `go vet` copylocks: mutex bị chép qua receiver giá trị | 1 (47 s) | $0.018 | receiver con trỏ và một test bị treo nếu chưa sửa |
| `refresh-docs` | `docs/usage.md` có năm chỗ đã cũ | 1 (35 s) | $0.019 | sửa cả năm, không đụng gì khác |
| `migrate-framework` | `log` → `log/slog` trong một lệnh Go | 2 (137 s + 62 s) | $0.082 | migration ba file kèm test ở mức lệnh; kế hoạch được duyệt ngay lần đầu |
| `review-mr` | merge request có `add_many` không nguyên tử | 1 (41 s) | $0.019 | lỗi blocker, tham số bị sửa và test còn thiếu, đăng thành comment |

## Pack consistent-delivery

`examples/packs/consistent-delivery/` là mẫu tham khảo để nhiều agent xây
song song một tính năng mà code không trôi mỗi nơi một kiểu (ADR 0053):

| Workflow | Việc nó làm |
|---|---|
| `deliver-feature` | Một agent viết `docs/design.md` (Context, Shared pieces, Stories), Architect duyệt, một agent chỉ xây các phần dùng chung, các story chạy song song từ commit đó và được merge lần lượt (agent sửa xung đột, các check chạy trên commit đã merge), một agent gộp những gì các story viết trùng, CI pass, Reviewer duyệt, pull request được mở. Input: `feature`, `details`. |
| `architecture-health` | Một agent báo cáo code trùng lặp, file lớn và vòng phụ thuộc trong `docs/architecture-health.md` và dọn tối đa ba chỗ nhỏ; Architect duyệt pull request. Đặt lịch hằng tuần trong project. |

Những gì giữ các story nhất quán:

- mọi story bắt đầu sau bước foundation, nên các phần dùng chung đã có sẵn;
- policy bắt buộc mọi agent profile nạp skill `reuse-first` (tìm trước khi
  viết, mở rộng thay vì chép, theo pattern của code xung quanh);
- policy bắt buộc các check `test`, `lint` và `duplication` sau mỗi task
  agent và trên các story đã merge;
- các file luật của pack (cấu hình jscpd và `file-size.sh`) được mount
  read-only, nên không agent nào nới lỏng được.

Để áp dụng, push rules và skill, apply pack cùng project của bạn, rồi để
một admin khác duyệt skill:

```bash
bloomery check-rules push examples/packs/consistent-delivery/rules --as admin
bloomery skill push examples/packs/consistent-delivery/skills/reuse-first --scope org --version 1.0.0 --as admin
bloomery apply -f examples/packs/consistent-delivery/ --as admin
bloomery skill approve reuse-first --scope org --as carol
```

[Giữ nhiều agent nhất quán](consistency.md) giải thích từng cơ chế và cách
dùng chúng khi không dùng pack.

`project.yaml` cho thấy project cần cung cấp gì: profile `coder` nạp
`reuse-first`, `roleMapping` cho Author, Architect và Reviewer, ba lệnh
verify và lịch chạy hằng tuần. Runner cần sandbox container cho rules, và
bước CI cần webhook của SCM ([Chờ CI](workflows.md#cho-ci)).

## Phiên bản

Ra phiên bản pack mới là apply lại resource với `spec.version` mới. Project
dùng nó ở run kế tiếp nếu phiên bản thỏa ràng buộc; run đang chạy giữ
snapshot lúc bắt đầu. `bloomery policy explain` hiện tầng pack dưới dạng
`pack/<tên>`.
