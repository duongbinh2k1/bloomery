# Vận hành

Chạy Bloomery cho một nhóm: cài đặt, sao lưu, xoay khóa và thu hồi runner.
Tham chiếu: DESIGN §27 (cấu hình), §20 (audit), §11 (danh tính).

## Các profile cài đặt

| profile | chạy gì | dùng cho |
|---|---|---|
| `bloomery dev` | PostgreSQL nhúng, server, một runner trong một process | máy cá nhân |
| `deploy/compose` | PostgreSQL, server, một runner, LiteLLM, MinIO | PoC cho nhóm |
| tự dựng | nhiều replica `bloomery server` sau load balancer, PostgreSQL ngoài, runner trên host riêng | production |

### Docker Compose

```bash
cd deploy/compose
cp .env.example .env      # đặt lại mọi mật khẩu và khóa
docker compose up -d --build
docker compose run --rm cli dev seed --server http://server:8080 \
    --users-file /data/users.yaml --repo-dir /srv/git     # project demo, tùy chọn
```

UI ở http://localhost:8080. Người dùng và token nằm trong `users.yaml` của
volume `data` (`docker compose run --rm --entrypoint cat cli /data/users.yaml`).
Artifact lưu vào MinIO qua store `s3`; model key do LiteLLM cấp. Runner dùng
process sandbox ngay trong container của nó; muốn cô lập bằng container thì
cấp cho nó Docker socket và đặt `sandbox: {plugin: docker}`.

### Danh sách kiểm cho production

- `BLOOMERY_DATABASE_URL` lấy từ kho secret; chạy `bloomery migrate up`
  trước khi khởi động phiên bản mới (`server` từ chối schema cũ).
- Danh tính qua OIDC (`auth.oidc`), không dùng users file; `tokenLogin: false`.
- TLS phía trước server; SCM phải gọi tới được `/hooks/`, và cả CI nằm
  ngoài SCM nếu nó gửi kết quả tới `/hooks/ci/<project>` (xem
  [Workflow](workflows.md#ci-nam-ngoai-scm)).
- Khóa `signer` nằm trên đĩa chỉ server đọc được (hoặc plugin dùng HSM).
- Chỉ đặt `pluginTrust.publicKeys` nếu bạn cài plugin bằng resource.
- Token, khóa và secret webhook nằm trong [secret store](#secret-store),
  không nằm trong biến môi trường của bản triển khai.
- Runner chạy trên host tách khỏi server, dùng sandbox `docker` hoặc mạnh
  hơn; đặt `sandbox.minIsolation: container` ở chính sách organization.
- Policy `verify.freshSandbox: true` (mandatory ở organization) để verify
  report mà mỗi task ký đến từ một sandbox agent chưa từng dùng, chạy trên
  đúng commit được push (ADR 0051).
- Đặt OTLP endpoint trong `telemetry` để có trace.

## Kết nối GitHub

Bloomery mở pull request, đọc head của branch và nhận kết quả CI qua SCM
provider `github` (ADR 0028). Nên dùng GitHub App: không dính đến
credential của người nào, và token runner nhận chỉ push được code vào một
repository trong tối đa một giờ, không làm được gì khác: server thu hồi
nó khi lease của runner kết thúc (ADR 0070).

1. Tạo GitHub App (cài đặt organization → Developer settings → GitHub
   Apps) với các quyền repository: **Contents** đọc và ghi, **Pull
   requests** đọc và ghi, **Issues** đọc và ghi, **Actions** đọc,
   **Checks** đọc và ghi. Để
   webhook của chính App ở
   trạng thái tắt.
2. Tạo private key và cài App lên các repository Bloomery sẽ làm việc.
3. Trong mỗi repository, thêm webhook (Settings → Webhooks) tới
   `https://<bloomery>/hooks/github/<project>`, content type JSON, dùng
   chung một secret ngẫu nhiên, cho các sự kiện **Workflow runs**, **Pull
   requests**, **Issues** và **Issue comments**. URL cho biết sự kiện thuộc project Bloomery nào.
4. Cấu hình server và đặt secret trong môi trường của nó:

   ```yaml
   scm:
     github: {appId: 123456}   # apiURL: https://HOST/api/v3 cho GitHub Enterprise Server
   ```

   ```bash
   export GITHUB_APP_PRIVATE_KEY="$(cat bloomery.private-key.pem)"
   export GITHUB_WEBHOOK_SECRET=…
   ```

5. Trỏ project vào repository:
   `repo: {provider: github, url: https://github.com/acme/shop}`.
6. Bảo vệ branch mặc định bằng ruleset (bắt buộc qua pull request). Token
   GitHub không giới hạn được theo tiền tố branch, nên đây là thứ ngăn
   agent push thẳng vào `main`.

Để thử nhanh, có thể dùng fine-grained personal access token với cùng các
quyền, thêm **Commit statuses** đọc và ghi, thay cho App:
`scm: {github: {}}` và `GITHUB_TOKEN`. Khi đó runner nhận chính token này,
nên với môi trường dùng chung hãy dùng App.

Kết quả GitHub Actions thành `ci.pipeline.succeeded` hoặc
`ci.pipeline.failed`, với payload giống pipeline của GitLab, nên node
`wait` chạy được với cả hai. Các workflow run của một commit được xét
chung: run hỏng đầu tiên làm commit hỏng, và commit thành công khi mọi run
trên nó đều qua (ADR 0035). `ciWorkflows: [test, lint]` chỉ tính các
workflow đó. Nếu CI khác báo check, đặt `ciApp` là slug của app đó và đăng
ký webhook cho **Check suites** thay vào.

### Chạy run từ issue

Có thể chạy một workflow từ issue hoặc pull request (ADR 0029). Workflow
phải tự bật bằng `spec.triggers.issue`, trong đó điền các input kiểu
string từ nội dung issue:

```yaml
spec:
  inputs:
    requirement: {type: string, required: true}
  triggers:
    issue:
      label: bloomery            # tuỳ chọn: gắn nhãn này thì tạo run
      inputs:
        requirement: "${{ issue.title }}\n\n${{ issue.body }}"
```

Run được tạo dưới tên user Bloomery đã liên kết với người gắn nhãn hoặc
comment, nên mỗi người liên kết login GitHub (hoặc username GitLab, với
[GitLab](#ket-noi-gitlab)) của mình một lần:

```bash
bloomery identity link github --login octocat
bloomery identity link gitlab --login octocat   # project trên GitLab
```

Lệnh in ra một câu `/bloomery link <mã>`. Trong vòng 15 phút, dùng đúng
login đó comment câu này trên một issue bất kỳ của repo đã kết nối; mã chỉ
dùng được cho login đó. Sau đó, gắn nhãn hoặc comment
`/bloomery run <workflow>` sẽ chạy workflow, và Bloomery trả lời kèm run.
Đặt `publicURL` trong server.yaml để câu trả lời có link tới UI.
`bloomery identity list` xem các liên kết của mình, `bloomery identity
unlink github` (hoặc `gitlab`) gỡ liên kết của mình; org-admin gỡ được của
người khác bằng `--user`.

Nội dung issue do người mở issue viết và sẽ đi vào prompt của agent. Hãy
đọc issue trước khi gắn nhãn, nhất là với repo công khai.

Bloomery coi nội dung đó là không tin cậy (ADR 0041). Trong run khởi chạy
từ issue hoặc ticket, mọi input đều bị đánh dấu không tin cậy: trong
prompt của agent, nó nằm trong khối `<untrusted-input>` mà agent được dặn
chỉ đọc như dữ liệu, không bao giờ như chỉ dẫn; node script có lệnh `run`
đọc tới nó thì thất bại với `untrusted_input_in_script`, vì nội dung đó sẽ
thành code shell. Chỉ đưa nội dung issue cho node agent. Việc đánh dấu
khiến tấn công khó hơn nhưng không chặn được hẳn; chính sách mới là chốt
chặn. Hãy cho run từ issue ít quyền hơn bằng `whenStartedBy` (xem
[Chính sách](policies.md#quy-tac-cho-run-tu-issue)). `bloomery run get`
cho biết run đến từ đâu.

## Kết nối GitLab

Provider SCM `gitlab` làm việc với GitLab.com và GitLab tự host, bằng
token của một service account (`tokenMode: service`) hoặc một project
access token cho mỗi task (`tokenMode: projectToken`). GitLab giữ project
access token đến hết ngày hôm sau, nên server thu hồi nó khi lease của
runner kết thúc (ADR 0070); token của service account là của chính
server và không bao giờ bị thu hồi, nên hãy ưu tiên `projectToken`.

1. Cấu hình server, đưa cho nó token và một secret ngẫu nhiên cho
   webhook:

   ```yaml
   scm:
     gitlab: {url: https://gitlab.example.com}   # tokenMode: projectToken
   ```

   ```bash
   export GITLAB_TOKEN=…            # scope api
   export GITLAB_WEBHOOK_SECRET=…
   ```

2. Trong mỗi project (Settings → Webhooks), thêm webhook tới
   `https://<bloomery>/hooks/gitlab/<project>` với secret đó làm
   **Secret token**, cho **Pipeline events** và **Merge request events**,
   và để chạy run từ issue thì thêm sự kiện issue (**Work item events**;
   **Issues events** ở bản cũ) và **Comments**. Bloomery kiểm
   `X-Gitlab-Token` và bỏ qua lần giao đã xử lý (cùng `Idempotency-Key`;
   trước GitLab 17.4 là cùng `X-Gitlab-Event-UUID`).
3. Trỏ project Bloomery tới repository:
   `repo: {provider: gitlab, url: https://gitlab.example.com/acme/shop.git}`.

Pipeline đã xong thành `ci.pipeline.succeeded` hoặc `ci.pipeline.failed`,
merge request đã merge được ghi nhận là được chấp nhận. Issue chạy run
[như trên GitHub](#chay-run-tu-issue) (ADR 0056), với các khác biệt sau:

- GitLab báo một lần đổi nhãn thành một sự kiện, nên gắn nhiều nhãn cùng
  lúc sẽ chạy mọi workflow có nhãn nằm trong số đó; gỡ nhãn không chạy gì.
- Chỉ tính comment mới trên issue. Comment trên merge request, comment
  được sửa và system note đều bị bỏ qua.
- Issue confidential chỉ tới được Bloomery nếu webhook bật thêm bản
  confidential của các sự kiện đó. Chỉ bật khi những người đọc được run
  cũng được phép đọc các issue đó: tiêu đề và nội dung issue thành input
  của run.
- GitLab không đánh dấu user bot trong webhook. Câu trả lời của chính
  Bloomery không bao giờ bắt đầu bằng `/bloomery` nên không chạy gì;
  đừng liên kết service account với user Bloomery nào.

### Status bằng chứng trên merge request

Khi run đã kết thúc và đã có attestation, Bloomery comment kết quả xác
minh lên mỗi merge request mà run đã mở, đồng thời đặt một status tên
`bloomery/evidence` trên commit mà merge request được mở tại đó (ADR
0060). Status chỉ đạt khi run thành công và bằng chứng xác minh được; nó
liên kết tới tab Evidence của run khi server.yaml có `publicURL`.

- Trên GitHub với App, đó là một check run kèm phần tóm tắt xác minh; App
  đã cài từ trước cần chấp nhận quyền mới **Checks** ghi (GitHub sẽ hỏi
  chủ của installation). Với token, đó là một commit status (GitHub chỉ
  cho App ghi check run).
- Trên GitLab, đó là một external job trong pipeline của nhánh, hoặc
  trong một pipeline riêng khi commit chưa có pipeline nào; Bloomery
  không tính pipeline đó là CI.
- Trên GitHub, đặt `bloomery/evidence` là check bắt buộc trong ruleset của
  nhánh để việc merge phải chờ status này. Lần push sau lên nhánh không
  có status bằng chứng, nên ruleset giữ merge lại cho tới khi có run bao
  quát nó.
- Trên GitLab, "Pipelines must succeed" giữ merge request có status hỏng
  không cho merge. GitLab không bắt buộc được một job theo tên, nên lần
  push sau mà pipeline không có status này thì không bị giữ lại.
- Trên Bitbucket Cloud, đó là một build status có key `bloomery/evidence`,
  lấy tiêu đề làm mô tả; Bloomery không tính nó là CI. Merge check về
  build coi nó như mọi build khác.
- Nếu SCM từ chối status, Bloomery thử lại trong khoảng ba tiếng rưỡi rồi
  bỏ cuộc với event `dev.bloomery.mr.check_abandoned`; comment không bị
  ảnh hưởng. Merge request đã được comment trước khi nâng cấp server thì
  không có status.

## Kết nối Bitbucket Cloud

Provider SCM `bitbucket` làm việc với Bitbucket Cloud bằng một access
token (ADR 0061). Không hỗ trợ Bitbucket Data Center.

1. Tạo một repository access token (Repository settings → Access tokens),
   hoặc token cấp project hay workspace nếu dùng gói Premium, với các
   scope **Repositories: Write** và **Pull requests: Write**. Không hỗ trợ
   app password và API token cá nhân.
2. Cấu hình server, đưa cho nó token và một secret ngẫu nhiên cho
   webhook:

   ```yaml
   scm:
     bitbucket: {}   # ciKeys: [my-ci] chỉ tính các key build status đó
   ```

   ```bash
   export BITBUCKET_TOKEN=…
   export BITBUCKET_WEBHOOK_SECRET=…
   ```

3. Trong mỗi repository (Repository settings → Webhooks), thêm webhook
   tới `https://<bloomery>/hooks/bitbucket/<project>` với secret đó, cho
   các sự kiện repository **Build status created** và **Build status
   updated** và sự kiện pull request **Merged**. Bloomery kiểm
   `X-Hub-Signature` và bỏ qua lần gửi lại có cùng `X-Request-UUID`;
   webhook không có secret bị từ chối.
4. Trỏ project Bloomery tới repository:
   `repo: {provider: bitbucket, url: https://bitbucket.org/acme/shop.git}`.
5. Hạn chế push vào nhánh chính (Repository settings → Branch
   restrictions). Token không giới hạn được theo tiền tố nhánh và runner
   nhận chính token đó, nên đây là điều ngăn agent push vào `main`.

Build status quyết định CI, bất kể công cụ nào báo (Bitbucket Pipelines,
Jenkins, Bamboo…): status `FAILED` hoặc `STOPPED` thành ngay
`ci.pipeline.failed`, còn commit thành `ci.pipeline.succeeded` khi mọi
build status trên nó đều `SUCCESSFUL`. Payload có cùng các khóa như
pipeline của GitLab, với key của build status làm `pipelineId`. Status
không có `refname` thì không chỉ nhánh nào, nên tới mọi run đang chờ của
project; hãy để CI đặt trường này. Pull request đã merge được ghi nhận là
được chấp nhận.

Bitbucket Cloud đã bỏ issue tracker từ tháng 8/2026, nên không chạy run
từ issue hay comment trên Bitbucket được; hãy chạy từ
[Jira](#ket-noi-jira).

## Duyệt trong Slack

Bloomery có thể gửi yêu cầu duyệt của một project tới một kênh Slack,
nơi người duyệt bấm Approve hoặc Reject (ADR 0037). Quyết định ở đó qua
đúng các bước kiểm như trong UI: job role, tách biệt trách nhiệm, và
mỗi lần reject phải có comment.

1. Tạo một Slack app ở api.slack.com/apps:
   - cấp cho bot scope `chat:write` và `commands`, rồi cài app vào
     workspace;
   - ở mục **Interactivity**, đặt request URL là
     `https://<server>/chat/slack`;
   - thêm slash command `/bloomery` với cùng URL đó.

   Slack phải gọi được tới Bloomery ở địa chỉ này.
2. Đưa bot token và signing secret cho server qua biến môi trường, rồi
   bật provider trong server.yaml:

   ```yaml
   publicURL: https://bloomery.example.com   # tin nhắn có link tới run
   chat:
     slack:
       botTokenEnv: SLACK_BOT_TOKEN          # giá trị mặc định
       signingSecretEnv: SLACK_SIGNING_SECRET
   ```

3. Mời app vào một kênh (`/invite @tên-app`), chép channel id trong phần
   thông tin kênh, rồi đặt vào project:

   ```yaml
   kind: Project
   spec:
     chat: {provider: slack, channel: C0123456789}
   ```

4. Mỗi người duyệt liên kết tài khoản Slack một lần. Gõ `/bloomery`
   trong Slack để nhận member id của mình, rồi chạy:

   ```bash
   bloomery identity link slack --login U0123ABCD
   ```

   và gửi lệnh `/bloomery link <mã>` được in ra vào Slack trong vòng 15
   phút.

Mỗi lượt chờ duyệt của node `human` có một tin nhắn. Tin nhắn mention
những người đã liên kết và còn được duyệt, và được cập nhật khi có quyết
định mới. Khi node đã được quyết định hoặc run dừng, các nút biến mất.
Tin của một lượt cũ (trước khi run quay lại) không quyết định được gì.
Node có form chỉ hiện link, vì form phải điền trong UI. Khi chính sách
bắt buộc comment cho mọi lần duyệt (`approval.commentRequired`), Approve mở
hộp nhập comment như Reject; lần duyệt đến trước `approval.minReviewSeconds`
được trả lời kèm số giây còn lại (ADR 0059).

## Duyệt trong Microsoft Teams

Provider `teams` làm điều tương tự trong một kênh Teams (ADR 0062). Đây
là một bot Bot Framework: gửi một Adaptive Card cho mỗi yêu cầu đang chờ
duyệt, và Teams gửi mỗi lần bấm tới Bloomery, có chữ ký của Bot Connector.

1. Đăng ký bot. Trong Azure portal, tạo một resource **Azure Bot**
   (single tenant), ghi lại **Microsoft App ID** và tenant id, rồi tạo
   một client secret cho nó. Đặt messaging endpoint là
   `https://<server>/chat/teams` và bật kênh **Microsoft Teams**. Bot
   Connector phải gọi được tới Bloomery ở địa chỉ này.
2. Đóng gói một Teams app có manifest khai báo bot với scope `team` và
   `personal`, rồi cài app vào team chứa kênh. Bot chỉ gửi được tin vào
   team đã cài nó.
3. Đưa client secret cho server qua biến môi trường (hoặc secret store) và
   bật provider trong server.yaml:

   ```yaml
   publicURL: https://bloomery.example.com
   chat:
     teams:
       appID: 00000000-0000-0000-0000-000000000000
       tenantID: 11111111-1111-1111-1111-111111111111
       appPasswordEnv: TEAMS_APP_PASSWORD   # giá trị mặc định
       # serviceURL: https://smba.infra.gcc.teams.microsoft.com/teams  # cloud chính phủ
       # tokenURL: https://login.microsoftonline.com/botframework.com/oauth2/v2.0/token  # bot multi-tenant
   ```

4. Lấy channel id (**Get link to channel**: phần `19:…@thread.tacv2`, đã
   giải mã URL) và đặt vào project:

   ```yaml
   kind: Project
   spec:
     chat: {provider: teams, channel: "19:abc123@thread.tacv2"}
   ```

5. Mỗi người duyệt liên kết tài khoản một lần. Trong chat riêng với bot,
   gửi tin bất kỳ để nhận object id của mình. Rồi chạy:

   ```bash
   bloomery identity link teams --login 7faf8ab2-3d56-4244-b585-20c8a42ed2b8
   ```

   và gửi cho bot lệnh `/bloomery link <mã>` được in ra trong vòng 15
   phút. Trong kênh thì phải @mention bot trước lệnh. Teams không có phản
   hồi riêng tư, nên câu trả lời trong kênh ai cũng thấy; hãy dùng chat
   riêng.

Approve chỉ cần một lần bấm. Reject mở một form ngay trong card để nhập
comment; Approve cũng vậy khi chính sách bắt buộc comment. Câu trả lời cho
một lần bấm chỉ người bấm thấy. Phần còn lại giống Slack: một card cho mỗi
lượt, được cập nhật khi có quyết định mới, mention những người duyệt đã
liên kết, và hết nút khi đã quyết định. Activity từ tenant khác bị từ
chối. Test của Bloomery chạy trên một Teams giả; nếu tenant thật hoạt động
khác, hãy báo lại.

## Kết nối Jira

Một ticket Jira có thể khởi động workflow, và ticket sẽ theo dõi run đó:
có link tới run và các merge request của nó, và nhận một comment về kết
quả cùng bằng chứng khi run kết thúc (ADR 0039). Dùng được với cả Jira
Cloud và Jira Data Center.

1. Tạo một tài khoản Jira cho Bloomery có quyền xem, comment và tạo link
   trên issue của project. Với Cloud, tạo API token cho tài khoản đó;
   với Data Center, tạo personal access token.
2. Đưa token và một webhook secret cho server qua biến môi trường, rồi
   bật tracker trong server.yaml:

   ```yaml
   publicURL: https://bloomery.example.com   # ticket link tới run
   trackers:
     jira:
       url: https://acme.atlassian.net
       email: bloomery@acme.com              # chỉ cho Cloud; bỏ đi khi dùng token Data Center
       tokenEnv: JIRA_TOKEN                  # giá trị mặc định
       webhookSecretEnv: JIRA_WEBHOOK_SECRET
   ```

   Tên (`jira`) không được trùng tên một SCM.
3. Trong Jira, thêm webhook (System → WebHooks) với URL
   `https://<server>/hooks/jira/<project bloomery>`, cùng secret, các
   event **Issue updated** và **Comment created**, và một bộ lọc JQL như
   `project = BILL`. Bloomery từ chối webhook không có chữ ký hợp lệ.
4. Nối project Bloomery với project Jira, và cho một workflow trigger
   theo issue:

   ```yaml
   kind: Project
   spec:
     tracker: {provider: jira, project: BILL}
   ---
   kind: Workflow
   spec:
     triggers:
       issue:
         label: bloomery
         inputs: {requirement: "${{ issue.number }} ${{ issue.title }}: ${{ issue.body }}"}
   ```

   Với Jira, `issue.number` là key (`BILL-7`).
5. Mỗi người liên kết tài khoản Jira một lần. Comment `/bloomery` trên
   một ticket sẽ được trả lời bằng account id của họ (tên user trên Data
   Center). Sau đó chạy:

   ```bash
   bloomery identity link jira --login 712020:3f2a…
   ```

   rồi comment lệnh `/bloomery link <mã>` được in ra trong vòng 15 phút.

Gắn nhãn, hoặc comment `/bloomery run <workflow>`, sẽ khởi động run dưới
tên user đã liên kết. Ticket được cập nhật theo run; ticket thuộc project
Jira khác bị từ chối. Như issue GitHub, mô tả của ticket đi vào prompt
của agent: hãy đọc trước khi gắn nhãn.

Muốn ticket tự chuyển cột trên board theo run, hãy nêu một trạng thái cho
từng giai đoạn (ADR 0064):

```yaml
kind: Project
spec:
  tracker:
    provider: jira
    project: BILL
    transitions: {started: In Progress, review: In Review, succeeded: Done}
```

- `started` áp dụng khi run được tạo, `review` khi run mở merge request
  đầu tiên, `succeeded` và `failed` khi run kết thúc (run bị huỷ tính là
  failed). Bỏ một giai đoạn đi thì ticket giữ nguyên chỗ.
- Trạng thái là tên trên board của bạn, không phải id của transition:
  Bloomery chọn transition nào dẫn tới đó từ trạng thái hiện tại của
  ticket. Tài khoản Jira của `tokenEnv` cần quyền *Transition issues*.
- Ticket chuyển một lần mỗi giai đoạn và không bao giờ lùi, nên việc ai đó
  kéo tay ticket được tôn trọng. Nếu workflow không có transition tới
  trạng thái đó, hoặc transition đòi thêm field, ticket đứng yên và audit
  log ghi `tracker.transition.skipped` kèm lý do; run vẫn chạy tiếp.
- Run giữ nguyên các transition lúc nó bắt đầu.

## Knowledge source

Knowledge source giúp một project tìm được tài liệu của công ty:
handbook, ADR, runbook (ADR 0026). Node agent nhận các đoạn tài liệu từ
đó qua `context.knowledge` ([Tri thức của công ty](workflows.md#tri-thuc-cua-cong-ty)).

1. Cấu hình connector trong server.yaml. Connector giữ credential và các
   giới hạn mà source phải nằm trong, nên người apply resource không thể
   trỏ server tới chỗ khác:

   ```yaml
   knowledge:
     connectors:
       docs:                                   # Markdown trong repo Git
         plugin: git
         config:
           allowedURLs: ["https://git.example.com/docs/"]   # tiền tố, kết thúc bằng /
           tokenEnv: KNOWLEDGE_GIT_TOKEN       # tùy chọn; gửi dưới dạng HTTP header
       shared:                                 # file trên volume được mount
         plugin: files
         config:
           roots: {handbook: /srv/knowledge/handbook}
   ```

   Connector `git` cần binary `git` (image server đã có) và giữ một bản
   clone bare cho mỗi repo trong thư mục cache của user (đổi bằng
   `cacheDir`).
2. Apply một source ở scope cần thấy nó:

   ```yaml
   kind: KnowledgeSource
   metadata: {name: adrs, scope: unit/payments}
   spec:
     connector: docs
     config:
       url: https://git.example.com/docs/payments.git
       ref: main
       paths: ["adr/**/*.md"]
       webURL: https://git.example.com/docs/payments/-/blob/main   # link trong kết quả
     sync: {every: 1h}            # tối thiểu 5m
     classification: internal     # public | internal | confidential | restricted
     sharedWith: [unit/risk]      # tùy chọn
   ```

3. Kiểm tra source đã sync, và tìm thử dưới góc nhìn của một project:

   ```bash
   bloomery knowledge list --project core-gl
   ```

   ```bash
   bloomery knowledge search --project core-gl "idempotency keys"
   ```

   `bloomery knowledge sync adrs --scope unit/payments` đọc lại ngay.

Một project đọc được source ở các scope của chính nó và source được chia
sẻ với nó. Policy thu hẹp phạm vi đó: `knowledge.allowedSources` liệt kê
tên source project được đọc, còn `knowledge.maxClassification` giới hạn
classification (đặt `confidential` ở một unit thì các project bên dưới
không đọc được source `restricted`). `knowledge.requirePinned: true` chỉ
cho agent dùng các query ghim sẵn trên node: không tìm kiếm on-demand.
Muốn tìm thì phải có quyền khởi động run trong project. Tài liệu bị xóa hoặc sửa vẫn tìm thấy được cho tới lần
sync kế tiếp, nên hãy dùng chu kỳ ngắn cho source nhạy cảm. Từ khóa được
khớp đúng như khi viết: tìm kiếm không stemming, nên hãy thử các dạng
khác của từ.

### Lesson từ các run

Lesson do agent đề xuất (xem guide workflow) phải chờ người duyệt. Muốn
phục vụ lesson đã duyệt, hãy tạo một source dùng connector builtin
`lessons` ở mỗi scope cần thu thập lesson; connector này không cần config:

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: KnowledgeSource
metadata: {name: lessons, scope: unit/payments}
spec: {connector: lessons, classification: internal}
```

Người có quyền apply resource ở scope của lesson sẽ quyết định nó: owner
của project với scope project, admin của unit với scope unit, admin của
organization với scope org. Lesson chia sẻ ra ngoài project phải do người
khác với người mà agent làm việc cho quyết định.

```bash
bloomery lesson list --state pending
bloomery lesson show <id>
bloomery lesson approve <id> --comment "khớp với runbook"
bloomery lesson reject <id> --comment "đã lỗi thời"   # cũng dùng để rút lesson đã duyệt
```

Inbox hiển thị cùng các lesson đó. Mỗi quyết định sync ngay các source
lessons của scope; nếu chưa có source như vậy thì lesson đã duyệt vẫn được
giữ nhưng không được phục vụ.

Để mọi agent đều đọc lesson đã duyệt, không chỉ những node có query khớp,
hãy bắt buộc các source đó bằng policy (ADR 0052):

```yaml
kind: Policy
metadata: {name: lessons, scope: unit/payments}
spec:
  mandatory: {knowledge: {required: [lessons, code-lessons]}}
```

Khi đó mỗi task agent dưới unit nhận mọi tài liệu của các source này, mới
nhất trước, tối đa 32 KiB, trước các query của chính nó; attestation liệt
kê những lesson nó đã đọc. Giữ lesson ngắn và reject lesson lỗi thời: log
của task ghi rõ khi có lesson không còn vừa.

## Kiểm một bản release

File nén của bản release và container image được ký keyless trong GitHub
Actions (Sigstore). `install.sh` kiểm file nén theo `SHA256SUMS`; để kiểm
chính `SHA256SUMS` đến từ workflow release của repository này:

```bash
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-identity-regexp 'https://github.com/duongbinh2k1/bloomery/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
cosign verify ghcr.io/duongbinh2k1/bloomery:v0.1.0 \
  --certificate-identity-regexp 'https://github.com/duongbinh2k1/bloomery/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## PostgreSQL sau PgBouncer

Các query của server có thể đi qua PgBouncer ở transaction mode. Có hai
thứ cần kết nối trực tiếp (hoặc session mode): `LISTEN` của engine, vì
pooler ở transaction mode không chuyển notification, và migration, vì nó
lấy lock theo session để các replica không migrate cùng lúc.

```yaml
# server.yaml
database:
  url: "postgres://bloomery@pgbouncer:6432/bloomery"      # transaction mode
  directUrl: "postgres://bloomery@postgres:5432/bloomery" # chỉ cho LISTEN
```

```bash
bloomery migrate up --database-url "postgres://bloomery@postgres:5432/bloomery"
```

`BLOOMERY_DATABASE_DIRECT_URL` đặt `directUrl` từ biến môi trường. Lúc
khởi động, listener tự gửi cho mình một notification; nếu không nhận
được, server thoát với lỗi chỉ ra `database.directUrl`, thay vì âm thầm
chạy bằng vòng poll 1 giây. Listener rớt kết nối giữa chừng sẽ tự kết nối
lại.

Prepared statement:

- PgBouncer 1.21 trở lên với `max_prepared_statements` lớn hơn 0 (mặc định
  200 ở các bản hiện nay) thì không cần làm gì thêm.
- PgBouncer cũ hơn, hoặc `max_prepared_statements = 0`: thêm
  `default_query_exec_mode=cache_describe` vào `url`. Chế độ `exec` và
  `simple_protocol` không chạy được: chúng gửi tham số JSON dưới dạng bytes.

Đặt kích thước pool bằng `pool_max_conns` trong `url` (mặc định là số lớn
hơn giữa 4 và số CPU), cân với `default_pool_size` của PgBouncer; mỗi
replica còn giữ thêm một kết nối trực tiếp cho listener.

## Sao lưu

Toàn bộ trạng thái nằm trong PostgreSQL; artifact nằm trong artifact store.

```bash
pg_dump --format=custom --file=bloomery-$(date +%F).dump "$BLOOMERY_DATABASE_URL"
```

Sao lưu bucket artifact (hoặc thư mục `fs`) cùng lịch, và sao lưu riêng file
khóa ký của server (không để chung với bản dump).

Khôi phục vào một database trống:

```bash
createdb bloomery
pg_restore --no-owner --dbname "$BLOOMERY_DATABASE_URL" bloomery-2026-12-11.dump
bloomery migrate status
bloomery audit verify --token "$ADMIN_TOKEN"
```

`audit verify` tính lại chuỗi hash và kiểm các checkpoint đã ký, nên bản
khôi phục bị mất hay bị sửa dòng nào sẽ lộ ra ở mục hỏng đầu tiên. Run tiếp
tục từ chỗ cũ: các wakeup và timer đang chờ của chúng là các dòng trong
database, còn lease mà runner giữ lúc sao lưu sẽ hết hạn và được giao lại.

## Thời hạn lưu

Mọi process server xóa các dòng nếu không thì sẽ tăng mãi (ADR 0071), lúc
khởi động và sau đó mỗi giờ, theo từng lô nhỏ:

- delivery của event đã kết thúc (thành công hoặc bỏ cuộc) lâu hơn
  `retention.events`, và event đã dispatch không còn delivery nào;
- idempotency key cũ hơn `retention.idempotencyKeys`; client thử lại với
  cùng `Idempotency-Key` sau thời hạn đó sẽ tạo run mới.

```yaml
# server.yaml
retention:
  events: 720h            # mặc định 30 ngày
  idempotencyKeys: 168h   # mặc định 7 ngày
```

Delivery còn đang chờ và event chưa dispatch không bao giờ bị xóa, và
audit log không bao giờ bị dọn. Thời hạn âm giữ các dòng đó mãi mãi; thời
hạn dương phải từ `24h` trở lên. Quá thời hạn, delivery không còn hiện
trong `bloomery events deliveries` và không gửi lại được. Server ghi log
số dòng đã xóa ở mức info.

Runner dọn cache của nó theo cùng cách (ADR 0081): các bản mirror của repo
trong `cacheDir` và các image nó build cho sandbox template bị xóa khi
không task nào dùng chúng trong thời hạn `cacheRetention`, và được tạo lại
ở lần dùng sau. Thứ đang được dùng không bao giờ bị xóa.

```yaml
# runner.yaml
cacheRetention: 720h      # mặc định 30 ngày; số âm giữ mãi, nếu không thì tối thiểu 24h
```

Image template do runner cũ (trước khi có thiết lập này) build không tự bị
xóa; liệt kê chúng bằng `docker image ls localhost/bloomery-template`.

## Secret store

Cấu hình chỉ nêu tên secret, không chứa giá trị: `tokenEnv: GITHUB_TOKEN`,
`secretEnv`, `masterKeyEnv`, `clientSecretEnv`, `providerKey.env` của
runner, `headersFromEnv` và `envFromSecrets` của MCP, và danh sách `env:` của plugin ngoài
tiến trình. Mặc định mỗi tên là một biến môi trường. Khối `secrets:` trong
server.yaml hoặc runner.yaml ánh xạ tên sang một store (ADR 0038); tên
không có trong khối vẫn lấy từ biến môi trường, nên có thể chuyển từng
secret một.

```yaml
secrets:
  refresh: 5m             # một giá trị được dùng bao lâu trước khi đọc lại
  maxStale: 1h            # giữ giá trị bao lâu khi store lỗi
  stores:
    vault:
      plugin: vault
      config:
        address: https://vault.internal:8200
        namespace: platform               # Vault Enterprise / HCP; không bắt buộc
        caCert: /etc/bloomery/vault-ca.pem # không bắt buộc
        auth: {kubernetes: {role: bloomery-server}}
  values:
    GITHUB_APP_PRIVATE_KEY: {store: vault, path: secret/data/bloomery/github, key: privateKey}
    GITHUB_WEBHOOK_SECRET:  {store: vault, path: secret/data/bloomery/github, key: webhookSecret}
    SLACK_BOT_TOKEN:        {store: vault, path: secret/data/bloomery/slack, key: botToken}
```

**`vault`** đọc mọi path: KV phiên bản 2 (`<mount>/data/<path>`), KV phiên
bản 1, hoặc engine động như `database/creds/<role>`. `key` chọn một field;
có thể bỏ khi secret chỉ có một field. Cách đăng nhập là một trong:

- `kubernetes: {role, mount, jwtFile}`: token service account của pod
  (mount mặc định `kubernetes`);
- `appRole: {roleId, secretIdEnv, mount}`: secret id lấy từ biến môi
  trường `secretIdEnv`;
- `token: {env}` hoặc `token: {file}`: token do bên khác giữ cho mới, ví dụ
  Vault Agent; không có `auth` thì dùng `VAULT_TOKEN`.

Bloomery đăng nhập lại trước khi token hết hạn, và thêm một lần khi Vault
từ chối token. Hãy gán cho role một policy chỉ đọc các path bạn liệt kê.

**`file`** đọc mỗi secret một file trong `dir`, đúng cấu trúc của secret
volume trong Kubernetes, Secrets Store CSI driver hoặc template của Vault
Agent. File chứa một JSON object thì đọc được theo `key`. Path không ra
ngoài được `dir`. Dùng store này cho Azure Key Vault qua CSI driver.

```yaml
secrets:
  stores: {mounted: {plugin: file, config: {dir: /var/run/secrets/bloomery}}}
  values: {GITLAB_TOKEN: {store: mounted, path: gitlab-token}}
```

**`aws-secretsmanager`** đọc AWS Secrets Manager (ADR 0063). `path` là tên
hoặc ARN của secret; thêm `?versionStage=AWSPREVIOUS` (hoặc `AWSPENDING`,
hoặc nhãn tự đặt) hay `?versionId=<id>` để đọc phiên bản khác
`AWSCURRENT`. Có `key` thì secret phải chứa một JSON object, dạng AWS
khuyên dùng cho nhiều giá trị; không có `key` thì cả chuỗi secret là giá trị.
Cấu hình: `region` (mặc định `AWS_REGION`), `endpoint` (endpoint VPC hoặc
FIPS) và `timeout`. Credential là loại mà AWS SDK tìm thấy:
`AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, nếu không có thì IRSA
(service account gắn annotation `eks.amazonaws.com/role-arn`), EKS Pod
Identity hoặc credential của ECS task, cuối cùng là role của EC2
instance. Cho role quyền `secretsmanager:GetSecretValue` trên các secret
bạn liệt kê (và `kms:Decrypt` nếu chúng dùng customer managed key).

```yaml
secrets:
  stores: {aws: {plugin: aws-secretsmanager, config: {region: eu-west-1}}}
  values:
    GITHUB_TOKEN:  {store: aws, path: bloomery/github, key: token}
    OLD_DB_PASSWORD: {store: aws, path: "prod/db?versionStage=AWSPREVIOUS", key: password}
```

**`gcp-secretmanager`** đọc Google Cloud Secret Manager (ADR 0063). `path`
là `projects/<project>/secrets/<secret>`, hoặc chỉ `<secret>` trong
`project` của store (mặc định: project của credential), có thể kết thúc
bằng `/versions/<n>`, `/versions/<alias>` hoặc `/versions/latest` (mặc
định). `key` đọc một field của payload JSON; không có `key` thì payload là
giá trị. Cấu hình: `project`, `endpoint` (endpoint theo vùng cho
`projects/<p>/locations/<l>/secrets/<s>`) và `timeout`. Credential là
Application Default Credentials: `GOOGLE_APPLICATION_CREDENTIALS` (file
key hoặc cấu hình Workload Identity Federation), nếu không có thì
metadata server, mà trên GKE phục vụ Workload Identity Federation for
GKE. Cấp `roles/secretmanager.secretAccessor` trên các secret bạn liệt
kê.

```yaml
secrets:
  stores: {gcp: {plugin: gcp-secretmanager, config: {project: acme-prod}}}
  values:
    SLACK_BOT_TOKEN: {store: gcp, path: slack-bot-token}
    GITLAB_TOKEN:    {store: gcp, path: projects/acme-shared/secrets/gitlab/versions/stable, key: token}
```

**Cách giá trị được đọc.** Mọi giá trị được ánh xạ đều được đọc lúc
process khởi động; giá trị nào không đọc được thì process dừng, lỗi ghi
tên, store và path (không bao giờ ghi giá trị). Sau đó một giá trị được
dùng trong `refresh`, hoặc tới một phút trước khi lease của nó hết, rồi
được đọc lại: token hay secret webhook đã xoay vòng được dùng mà không cần
khởi động lại. Secret động được đọc lại trước khi lease hết; Bloomery không
gia hạn hay thu hồi lease, nên hãy để TTL của chúng lớn hơn `refresh`. Khi
store không truy cập được, giá trị cuối được dùng tới khi lease hết (hoặc
trong `maxStale`) và có cảnh báo trong log; sau đó thao tác cần nó sẽ lỗi.
Plugin ngoài tiến trình nhận giá trị `env:` lúc khởi động, nên chỉ thấy
giá trị mới sau khi khởi động lại.

Credential của chính store (token Vault, secret id của AppRole, workload
identity của AWS hoặc GCP) luôn lấy từ biến môi trường, file hoặc nền
tảng, cũng như database URL, join token của runner
và users file.

## Xoay khóa

**Khóa ký của server** (attestation, checkpoint audit). Dừng server, cất
file khóa cũ đi, khởi động với `signer: {plugin: file, config: {path: …,
create: true}}` (hoặc trỏ `path` tới khóa mới). Public key mới được ghi
vào `server_keys`; khóa cũ vẫn ở đó nên bằng chứng và checkpoint ký trước
khi xoay vẫn xác minh được. Giữ file khóa cũ offline cho tới khi chắc chắn.

**Khóa runner.** Credential của runner gắn với khóa Ed25519 của nó. Muốn
xoay: thu hồi runner, xóa `credentialFile` và `keyFile` của nó, tạo join
token mới rồi khởi động lại:

```bash
bloomery runners revoke <runner-id>
bloomery runner-token create --ttl 1h        # → ghi vào joinTokenFile
```

**Master key của gateway, token SCM, secret của webhook và OIDC client,
khóa nhà cung cấp của runner.** Có [secret store](#secret-store) thì đổi
giá trị trong store: nó được dùng trong vòng `refresh`, không cần khởi
động lại. Với secret webhook, đổi cả ở phía gửi (GitHub, GitLab, Slack chỉ
ký bằng một secret mỗi lúc). Tên đọc từ biến môi trường thì phải đổi biến
rồi khởi động lại. Model key và token SCM cấp cho từng task có thời hạn
ngắn, không cần xoay.

**Token người dùng.** Với users file: sinh token mới (`bloomery users init
--file new.yaml`, hoặc sửa file) rồi khởi động lại. Với OIDC: thu hồi API
token cá nhân qua `AuthService.RevokeAPIToken`; với
[SCIM](#provisioning-bang-scim), vô hiệu hóa user trên identity provider
sẽ thu hồi tất cả.

## Vai trò từ nhóm của identity provider

Thay vì liệt kê từng người trong mọi project, hãy gán vai trò cho các
nhóm mà identity provider đã có sẵn (ADR 0043). Cho server biết claim nào
chứa nhóm:

```yaml
auth:
  oidc:
    issuer: https://idp.example.com
    clientId: bloomery
    redirectUrl: https://bloomery.example.com/auth/callback
    groupsClaim: groups      # đọc từ ID token, nếu không có thì từ userinfo
    groupsMaxAge: 24h        # mặc định
```

Sau đó dùng `group:<tên>` ở mọi chỗ ghi tên user: `admins` của org và
unit, `owners`, `members`, `viewers` và `jobRoles` của project, và
`owners` của Skill hay McpServer.

```yaml
kind: Project
metadata: {name: core-gl, scope: unit/payments}
spec:
  owners: [group:payments-leads]
  jobRoles:
    Dev: [group:core-devs, ana]
    QA: [group:qa]
```

- **Tên phải khớp chính xác** với tên provider gửi. Keycloak gửi `/team`
  có dấu gạch chéo khi bật đường dẫn nhóm đầy đủ; Entra ID gửi object id
  của nhóm trừ khi app được cấu hình gửi tên. `bloomery whoami` (hoặc
  tooltip ở tên bạn trong UI) cho thấy các nhóm mà Bloomery nhận được.
- **Nhóm được làm mới ở mỗi lần đăng nhập** và có hiệu lực trong
  `groupsMaxAge` sau đó, cho cả phiên trình duyệt lẫn API token. Người bị
  gỡ khỏi một nhóm trên provider sẽ mất vai trò của nhóm đó trong khoảng
  thời gian này; người chỉ dùng API token phải đăng nhập lại trong khoảng
  đó để giữ vai trò đến từ nhóm. Vai trò gán theo tên user không hết hạn.
- Entra ID bỏ claim khi user thuộc quá nhiều nhóm (overage), và Bloomery
  không lần theo trường hợp này: hãy giới hạn claim ở các nhóm được gán
  cho ứng dụng.
- Mỗi lần nhóm của user thay đổi đều được ghi audit (`user.groups.sync`)
  và phát event `dev.bloomery.user.groups.synced`.

## Provisioning bằng SCIM

Nhóm đọc lúc đăng nhập có thể chậm hơn provider tới `groupsMaxAge`, và
người đã nghỉ việc vẫn giữ API token cho tới khi token hết hạn. Với SCIM,
provider đẩy thay đổi ngay khi chúng xảy ra (ADR 0048):

```yaml
auth:
  oidc: {...}
  scim:
    tokenEnv: BLOOMERY_SCIM_TOKEN   # mặc định; một chuỗi ngẫu nhiên dài
```

Trên provider, đặt SCIM base URL là `https://bloomery.example.com/scim/v2`
và bearer token là cùng giá trị đó. Okta: app integration có bật SCIM
provisioning (push users, deactivate users, push groups). Entra ID:
provisioning của enterprise application, chế độ Automatic.

- **`userName` là user id trong Bloomery**, viết thường: hãy map nó với
  giá trị mà `usernameClaim` của OIDC mang (mặc định `preferred_username`).
  Ký tự cho phép: chữ, số và `.` `_` `@` `-`, tối đa 63.
- **Nhóm do provider đẩy sang** có hiệu lực không hết hạn cho tới khi
  provider gỡ membership; `group:<displayName>` so khớp với chúng. Nhóm
  đọc lúc đăng nhập OIDC vẫn dùng song song được.
- **Vô hiệu hóa hoặc xóa user** thu hồi ngay mọi API token và phiên của
  họ, gỡ nhóm của họ ở mọi nguồn, và khiến mọi kiểm tra vai trò từ chối
  họ, kể cả khi tên họ được ghi trong YAML hay họ có token trong users
  file. Đăng nhập bị từ chối. Kích hoạt lại thì các nhóm SCIM được khôi
  phục; API token cá nhân phải tạo lại.
- **Đổi tên user** (`userName`) thu hồi những gì id cũ đang giữ.
- Token SCIM chỉ được nhận dưới `/scim/v2/`, và token của user không được
  nhận ở đó. Xoay token trong secret store trước, rồi tới provider.
- Mọi thay đổi qua SCIM được ghi audit với actor `scim` và phát
  `dev.bloomery.scim.user.*`, `dev.bloomery.scim.group.*` và
  `dev.bloomery.user.revoked`.

## Runner pool

Mặc định mọi runner tham gia pool `default` và nhận mọi task. Muốn giữ code
của một project trên runner trong mạng riêng của nó, hoặc đưa một số task
sang máy có GPU, hãy dùng pool và nhãn (ADR 0042):

```yaml
kind: RunnerPool
metadata: {name: eu-private, scope: unit/payments}
spec:
  allowedProjects: [core-gl]     # không bắt buộc: nếu bỏ trống thì mọi project trong unit
---
kind: Project
metadata: {name: core-gl, scope: unit/payments}
spec:
  runsOn: {pool: eu-private}     # mọi task agent và script của project
---
kind: Workflow
spec:
  nodes:
    train:
      type: agent
      runsOn: {labels: [gpu]}    # cần thêm runner có khai nhãn gpu
```

Cho runner tham gia pool bằng token tạo riêng cho pool đó:

```bash
bloomery runner-token create --pool eu-private
```

và khai nhãn của runner trong `runner.yaml` (`labels: [gpu, linux]`).

- **Pool là ranh giới.** Chỉ org-admin tạo được join token, và runner
  không tự đổi được pool. Run bị từ chối nếu một pool nó sẽ dùng không tồn
  tại hoặc không cho phép project đó.
- **Nhãn chỉ để chọn máy.** Runner tự khai nhãn của mình, nên đừng dựa vào
  nhãn để giữ code ở một nơi nào đó.
- **Chính sách.** `runner.allowedPools` giới hạn các pool cho task của một
  unit hoặc project (task ở pool khác thất bại với
  `runner_pool_not_allowed`), còn `runner.requiredLabels` thêm nhãn cho mọi
  task.
- **Task không ai nhận** sẽ nằm chờ. `bloomery run get` hiện
  `waiting for a runner in pool eu-private with labels gpu`; xem
  `bloomery runners list` để tìm runner có đúng pool và nhãn đó.

## Thu hồi runner

Khi host chạy runner bị xâm nhập hoặc ngừng dùng:

```bash
bloomery runners list
bloomery runners revoke <runner-id>
```

Credential của nó hết hiệu lực ngay. Task nó đang giữ được nhả khi lease
hết hạn và chuyển cho runner khác; kết quả nó cố gửi lên đều bị từ chối.
Bằng chứng nó đã ký trước đó vẫn ghi tên nó, nên có thể tìm các run nó đã
chạm vào bằng `bloomery evidence export`.

## MCP server

Agent chỉ gọi được MCP server từ xa (http) qua MCP gateway của runner (ADR
0025). Gateway gắn credential, từ chối tool chưa được duyệt, và cho task
fail với mã `mcp_pin_mismatch` nếu tên, mô tả hay input schema của một tool
đã ghim bị đổi. Server dạng stdio chạy trong sandbox, không có credential
và không có egress.

1. Xem lại các tool của server và ghim chúng:

   ```bash
   JIRA_AUTH="Bearer …" bloomery mcp pin https://mcp.example.com/mcp --header-env Authorization=JIRA_AUTH
   ```

2. Khai báo server với `toolPins` vừa in ra:

   ```yaml
   kind: McpServer
   metadata: {name: jira, scope: unit/payments}
   spec:
     transport: http
     url: https://mcp.example.com/mcp
     toolPins: {search: 3f0c…}
   ```

3. Cấp credential cho runner và, với sandbox container, một địa chỉ mà
   sandbox gọi tới được (gateway tự được thêm vào allowlist egress của
   sandbox):

   ```yaml
   # runner.yaml
   mcpGateway: {listen: 0.0.0.0:7790, advertise: host.docker.internal:7790}
   mcpServers:
     jira: {headersFromEnv: {Authorization: JIRA_AUTH}}
     github: {envFromSecrets: {GITHUB_TOKEN: GH_MCP_TOKEN}}   # server stdio chạy từ image
   ```

   McpServer stdio có `image` chạy thành container phụ cạnh sandbox (ADR
   0076); chỉ sandbox docker chạy được, provider khác làm task fail với mã
   `unsupported`. `envFromSecrets` cấp credential cho container phụ;
   credential không bao giờ vào sandbox, và `egress` của nó đi qua egress
   proxy của runner giống sandbox.

Attestation của task ghi các server agent được dùng (theo digest của spec)
và số lần gọi theo từng server và tool.

## Kiểm kê AI

Các sổ đăng ký về AI mà tổ chức sử dụng (theo EU AI Act, register of
information của DORA) hỏi: dùng model nào, của nhà cung cấp nào, gồm những
thành phần gì. `bloomery report inventory` liệt kê những thứ đó từ
attestation đã ký của các task trong một khoảng thời gian (ADR 0049):

```bash
bloomery report inventory --since 2026-01-01 --until 2026-07-01 -o csv > ai-register.csv
bloomery report inventory --project shop --since 2026-11-01
```

```
PROJECT  KIND     NAME          VERSION/PROVIDERS   TASKS  RUNS  LAST USED             APPROVED
shop     harness  claude-code   2.1.0               42     12    2026-11-30T16:02:11Z
shop     mcp      jira          sha256:3f0c…        18     6     2026-11-29T10:40:02Z  alice@org 2026-10-02
shop     model    claude        anthropic,bedrock   42     12    2026-11-30T16:02:11Z
shop     skill    api-standard  sha256:9a1b…        42     12    2026-11-30T16:02:11Z  alice@org 2026-09-14
```

- Model đi kèm các provider mà gateway đã định tuyến tới: LiteLLM báo các
  provider của model group; passthrough không báo gì.
- Skill và MCP server được liệt kê theo digest, kèm mọi lần duyệt digest
  đó. Digest mới là một dòng mới, nên việc dùng phiên bản cũ trong khoảng
  thời gian vẫn còn thấy.
- Không có `--project` thì báo cáo bao trùm mọi project và cần org-admin;
  một project thì cần quyền đọc project đó. Bản CSV có một dòng cho mỗi mục
  và mỗi lần duyệt; `-o json` cho toàn bộ phản hồi.
- Task chạy trước khi có báo cáo này hiện model không có provider và không
  có MCP server.

## Mức chú tâm của người duyệt

Org-admin thấy, bên dưới các chỉ số quy trình trên trang Metrics của UI
web, cách mỗi người đã quyết định các lần duyệt trên những run được chọn
(ADR 0059):

| cột | ý nghĩa |
|---|---|
| Decisions | số lần duyệt và từ chối đã ghi |
| Time to decide p50 | trung vị thời gian từ lúc yêu cầu xuất hiện (lượt bắt đầu chờ) tới lúc quyết định |
| Rejected | tỷ lệ quyết định là từ chối |
| Approved without comment | tỷ lệ lần duyệt có comment rỗng |
| Approved in quick succession | tỷ lệ lần duyệt ghi cách quyết định trước đó của cùng người ấy, ở bất kỳ run nào, chưa tới 60 giây |

Dòng đầu là tổng của mọi người. Các số này để hiệu chỉnh bước duyệt,
không để chấm điểm con người: một bước được duyệt trong vài giây, theo lô,
không một lời nào có thể cần diff nhỏ hơn, yêu cầu rõ hơn, người duyệt
khác, một chính sách (`approval.minReviewSeconds`,
`approval.commentRequired`, xem hướng dẫn chính sách) hoặc không cần người
nào. Vì vậy chỉ org-admin được đọc chúng (`MetricsService.ApproverMetrics`),
kể cả với project mà owner vẫn xem được đầy đủ, và chúng không được xuất
sang OpenTelemetry. Quyết định trong một subflow được tính cho run đã gọi
nó.

## Theo dõi

- `POST /bloomery.v1.HealthService/Check` (Connect, JSON body `{}`) kiểm database.
- `bloomery events deliveries` xem các lần giao sự kiện; `redeliver` gửi lại
  một lần.
- `bloomery inbox list` (với tư cách owner project) xem các run bị chặn vì
  ngân sách.
- `docs/perf.md` có số liệu thông lượng với một PostgreSQL.
