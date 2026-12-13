# Chính sách

Chính sách giới hạn những gì workflow được làm. Chúng xếp thành tầng, từ
rộng tới hẹp:

```
Organization → Unit (→ unit con) → Pack → Project → Workflow → Node
```

Mỗi resource `Policy` (và khối `policy` của pack, workflow hay node) có hai
phần:

- **`mandatory`** — giới hạn mà mọi tầng dưới chỉ được *siết chặt*. Tầng
  dưới nới lỏng thì bị từ chối ngay lúc apply, kèm tên trường và cả hai
  tầng. Không có chuyện âm thầm kẹp giá trị.
- **`defaults`** — giá trị khởi đầu mà tầng dưới được đổi, nhưng luôn nằm
  trong `mandatory`.

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: baseline, scope: org}
spec:
  mandatory:
    agent: {allowedHarnesses: [claude-code], maxTurns: 50}
    sandbox: {minIsolation: container, egressAllow: [gateway, git]}
    evidence: {required: true}
    budget: {runUsdMax: 100}
  defaults:
    task: {timeoutMinutes: 30}
    verify: {maxFixRounds: 3}
```

## Các tầng gộp với nhau thế nào

Mỗi trường có một toán tử gộp:

| toán tử | ý nghĩa | trường |
|---|---|---|
| `ceiling` | số nhỏ nhất thắng | `agent.maxTurns`, `task.timeoutMinutes`, `verify.maxFixRounds`, `budget.runUsdMax`, `budget.nodeUsdMax`, `skills.maxRiskTier`, `skills.maxActive` |
| `floor` | số lớn nhất thắng | `approval.minApprovers`, `approval.minReviewSeconds` |
| `subset` | danh sách chỉ được thu hẹp | `agent.allowedHarnesses`, `agent.allowedTools`, `models.allowed`, `sandbox.egressAllow`, `mcp.allowedServers`, `skills.allowed`, `runner.allowedPools` |
| `superset` | danh sách chỉ được mở rộng | `verify.requiredChecks`, `verify.protectedPaths`, `verify.protectedReviewRoles`, `approval.requiredForNodeTypes`, `artifacts.required`, `skills.required`, `runner.requiredLabels`, `knowledge.required` |
| `stickyTrue` | đã true thì giữ true | `verify.required`, `verify.afterIntegrate`, `verify.freshSandbox`, `approval.separationOfDuties`, `approval.commentRequired`, `evidence.required` |
| `ordered` | chỉ được chuyển sang mức chặt hơn | `sandbox.minIsolation` (`process < container < microvm`), `verify.onProtectedChange` (`review < fail`), `scan.onBaseSecret` (`off < warn < fail`) |

Chính sách hiệu lực được tính lúc run bắt đầu (và lại lúc tạo mỗi task,
thêm tầng Node), rồi đóng băng vào run.

## Xem giá trị đến từ đâu

```bash
bloomery policy explain --project core-gl --workflow feature-delivery
```

in ra từng trường, giá trị hiệu lực, tầng đặt giá trị và tầng giới hạn nó.

## Quy tắc cho run từ issue

Nội dung issue hoặc ticket do bất kỳ ai có quyền viết ở đó soạn ra, và nó
đi tới agent. Một Policy có thể cho run khởi chạy theo cách đó ít quyền hơn
run do thành viên tự chạy (ADR 0041):

```yaml
kind: Policy
metadata: {name: org-baseline, scope: org}
spec:
  mandatory: {evidence: {required: true}}
  whenStartedBy:
    issue:                       # còn có: manual, schedule, tracker
      mandatory:
        knowledge: {maxClassification: internal}
        mcp: {allowedServers: []}
        sandbox: {egressAllow: [gateway, git]}
        approval: {requiredForNodeTypes: [action]}
```

Các tầng này chỉ áp dụng cho run từ nguồn đó. Chúng đứng sau tầng
Workflow, org trước, rồi từng unit, rồi project, nên chúng ràng buộc cả cấu
hình của project và workflow; mỗi tầng chỉ được siết thêm so với các tầng
nguồn phía trên nó. Xem kết quả bằng:

```bash
bloomery policy explain --project core-gl --workflow fix-issue --source issue
```

## Duyệt có xem xét thật

Hai trường đòi hỏi nhiều hơn ở mọi lần duyệt trong scope của chúng (ADR 0059):

```yaml
kind: Policy
metadata: {name: review-rules, scope: unit/payments}
spec:
  mandatory:
    approval:
      minReviewSeconds: 120    # không duyệt trong hai phút đầu
      commentRequired: true    # ghi lại đã kiểm những gì
```

- `minReviewSeconds` tính từ lúc lượt đó bắt đầu chờ duyệt, tức thời điểm
  Hộp việc hiển thị. Duyệt sớm hơn bị từ chối, kèm số giây còn lại. Nên để
  ngắn: người đã đọc thay đổi ở chỗ khác cũng phải chờ.
- `commentRequired` từ chối lần duyệt có comment rỗng. Giá trị của form
  không được tính là comment.
- Cả hai áp dụng ở mọi nơi ra quyết định: Hộp việc trên web, `bloomery
  inbox approve` (thêm `--comment`), form, Slack và Teams (Approve mở hộp nhập
  comment) và duyệt thay đổi được bảo vệ.
- Reject không bao giờ bị trì hoãn: nó dừng thay đổi, và vốn luôn phải có
  comment.

Để biết một bước có cần các trường này không, org-admin xem cách các lần
duyệt đã được quyết định trên trang Metrics (hướng dẫn vận hành, "Mức chú
tâm của người duyệt").

## Ví dụ

- `examples/getting-started.yaml` — các tầng organization, unit và project.
- `examples/negative/project-loosens-max-turns.yaml` — một project nâng
  `maxTurns` vượt giới hạn của unit; `bloomery apply` từ chối nó.

Ngân sách: khi một node hay run chạm trần USD, nó chuyển sang
`blocked(budget)`, phát sự kiện `budget.exceeded`, và owner của project có
thể nâng trần bằng `bloomery inbox raise-budget` (không bao giờ vượt
`mandatory`). Điều này áp dụng cả cho task agent bị gateway model chặn
giữa chừng vì key đã hết ngân sách: node bị chặn thay vì làm run fail, và
sau khi nâng trần nó chạy lại thành một lần thử (attempt) mới (ADR 0073).
