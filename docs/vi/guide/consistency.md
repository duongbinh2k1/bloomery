# Giữ nhiều agent nhất quán

Giao một tính năng cho nhiều agent làm song song thì mỗi agent có thể pass
check của riêng nó trong khi tổng thể trôi dần mỗi nơi một kiểu. Hai story
cùng viết một helper. Một story dùng kiểu tiền tệ dùng chung, story kia tự
chế kiểu riêng. Story thứ ba xử lý lỗi theo một phong cách không ai khác
dùng. Còn một agent được bảo "làm cho check pass" có thể đạt được điều đó
bằng cách nới lỏng chính các check.

Bloomery không yêu cầu agent tự giữ nhất quán rồi hy vọng. Nó cho các agent
cùng một điểm xuất phát và cùng một bộ chỉ dẫn, giữ chúng trong những check
chúng không sửa được, kiểm kết quả sau khi merge, và rà soát code base theo
thời gian. Trang này trình bày từng cơ chế và nơi cấu hình nó.
[Pack consistent-delivery](packs.md#pack-consistent-delivery) gộp tất cả
lại.

| Kiểu trôi | Điều ngăn nó | Ở đâu |
|---|---|---|
| Hai story viết cùng một helper | Bước foundation xây các phần dùng chung trước; mọi story bắt đầu từ đó | Hình dạng workflow |
| Agent bỏ qua những gì đã có | Một skill bắt buộc dặn mọi agent dùng lại trước khi viết | `skills.required` |
| Lỗi một run từng mắc quay lại | Lesson đã duyệt đến được mọi agent | `knowledge.required` |
| Agent nới lỏng một check | File check được bảo vệ hoặc được pack mang theo ở chế độ read-only | `verify.protectedPaths`, `Pack.spec.checkRules` |
| Agent uốn code theo test nó thấy | Holdout check mà agent không bao giờ thấy chạy trên commit của nó | `Pack.spec.holdout` |
| Check chỉ pass trong sandbox của agent | Check chạy lại trên commit trong sandbox mới | `verify.freshSandbox` |
| Story pass riêng lẻ nhưng hỏng khi ghép | Check chạy trên commit đã merge | `verify.afterIntegrate` |
| Bản chép còn sót sau merge | Một bước gộp, và check duplication mà mọi task phải pass | Hình dạng workflow, `verify.requiredChecks` |
| Code base xuống cấp giữa các tính năng | Rà soát kiến trúc theo lịch | `Project.spec.schedules` |

## Cùng một điểm xuất phát

Mỗi item của foreach bắt đầu từ nhánh của run tại thời điểm foreach bắt
đầu, nên những gì bước trước đó đã commit đều có trong workspace của mọi
story. Hãy đặt những quyết định mà các story phải dùng chung vào bước đó:

```yaml
design:      {type: agent, agent: coder, produces: [design], next: design-review, prompt: "..."}
design-review: {type: human, approvers: {role: Architect, count: 1}, next: foundation}
foundation:
  type: agent
  agent: coder
  prompt: Build only the shared pieces listed in docs/design.md, with tests.
  next: stories
stories:
  type: foreach
  items: "nodes['design'].outputs.stories"
  maxParallel: 3
  template: {type: agent, agent: coder, prompt: "Build story ${{ item.id }} with the shared pieces."}
  integrate: {onConflict: agentFix}
  next: consolidate
```

- Bước **design** nêu tên các interface, kiểu và helper dùng chung, và chia
  việc thành các story không phụ thuộc nhau. Một người duyệt bản thiết kế
  trước khi có dòng code nào.
- Bước **foundation** chỉ xây các phần dùng chung. Các story không thể bất
  đồng về chúng, vì chúng đã có sẵn.
- Các story chạy song song nhưng được merge **lần lượt từng cái**; một
  agent sửa xung đột (xem [Giải xung đột merge](workflows.md#giai-xung-đot-merge)).

Bloomery không có kênh để các agent song song nói chuyện với nhau trong lúc
làm. Đó là chủ ý: một bảng chung mà sandbox này ghi, sandbox kia đọc sẽ cho
phép output của agent này điều khiển agent khác, và kết quả sẽ phụ thuộc
vào thứ tự thời gian. Những gì các story dùng chung đi qua nhánh của run,
nơi nó được commit, được duyệt và được kiểm.

## Cùng một bộ chỉ dẫn

**AGENTS.md.** Chỉ dẫn thuộc về repo (cách build, bố cục, quy ước) nằm
trong `AGENTS.md` của repo, đi cùng code và có trong workspace của mọi
agent. Với harness `claude-code`, agent đọc nó bất kể phiên bản Claude Code,
trừ khi repo có `CLAUDE.md` riêng; khi đó Claude Code đọc file kia thay
thế, nên hãy import file dùng chung vào đó bằng một dòng `@AGENTS.md`. Với
profile `cli` thì tùy agent: xem ghi chú trong `examples/harnesses/`
(ADR 0055).

**Skill.** Policy `skills.required` buộc mọi agent profile dùng dưới một
scope phải nạp các skill được nêu tên; run có profile thiếu skill sẽ fail
khi task được tạo. Một skill như `reuse-first` (trong pack
consistent-delivery) dặn agent đọc các phần dùng chung trong bản thiết kế,
tìm trước khi viết, mở rộng thay vì chép, và theo pattern của code xung
quanh. Skill được ghim theo digest và được duyệt như code
([Skill và MCP](skills.md)).

**Lesson.** Khi review phát hiện một lỗi, agent mắc lỗi có thể đề xuất một
lesson, và một người duyệt nó. Policy `knowledge.required` đưa cho mọi task
agent toàn bộ lesson đã duyệt của các source được nêu, trước các query của
chính task, nên agent sau đọc được chúng mà không cần tìm
([Lesson](workflows.md#lesson)). Giữ lesson ngắn và reject lesson lỗi
thời: agent chỉ đọc tối đa 32 KiB lesson.

## Cùng các check, ngoài tầm tay agent

**Check bắt buộc.** `verify.requiredChecks` liệt kê các check mà mọi task
agent phải pass, như `test`, `lint` và `duplication`. Project không có lệnh
cho một check trong đó sẽ fail task với `check_missing`, nên project không
thể bỏ một check bằng cách không khai nó. Với `verify.required`, các check
chạy sau mỗi task agent, và lỗi được đưa lại cho agent, tối đa
`verify.maxFixRounds` lần.

**File check mà agent không sửa được.** Cấu hình lint, test kiến trúc và
ngưỡng trùng lặp thường nằm trong chính repository agent đang sửa. Có hai
cách đưa chúng ra khỏi tầm tay agent:

- `verify.protectedPaths` (policy, gộp qua các tầng): sửa một trong các file
  này làm task fail, hoặc với `onProtectedChange: review` thì chờ mọi vai
  trò trong `protectedReviewRoles` duyệt
  ([File được bảo vệ](workflows.md#file-đuoc-bao-ve)).
- `Pack.spec.checkRules`: file luật đi theo pack, ghim theo digest, và được
  mount read-only bên ngoài workspace ([Check rules](packs.md#check-rules)).
  Agent đọc được chúng nhưng không bao giờ commit chúng.

**Một sandbox agent chưa từng dùng.** Vòng sửa chạy check ngay nơi agent
làm việc, nên một file không có trong commit hay một công cụ agent đã sửa
có thể khiến check pass. `verify.freshSandbox` chạy lại mọi check trên
commit trong một sandbox mới trước khi push, và lượt chạy đó là report mà
task ký ([Kiểm lại trong sandbox mới](workflows.md#kiem-lai-trong-sandbox-moi)).

## Kết quả sau khi merge

- `verify.afterIntegrate` (hoặc `integrate.verify` trên một foreach) chạy
  check trên commit đã merge trước khi nhánh của run được push
  ([Kiểm tra kết quả merge của foreach](workflows.md#kiem-tra-ket-qua-merge-cua-foreach)).
- Một bước **gộp** (consolidate) sau các story yêu cầu một agent đọc toàn bộ
  những gì chúng đã thêm và gộp những chỗ viết hai lần, không đổi hành vi.
  Check duplication giữ bước này có trách nhiệm.
- Một node `wait` trên `ci.pipeline.succeeded` để CI của chính repository
  có tiếng nói cuối cùng ([Chờ CI](workflows.md#cho-ci)), và một người
  duyệt pull request.

## Theo thời gian

Kể cả các tính năng nhất quán cũng cộng dồn lại. Một workflow chạy theo
lịch, như `architecture-health` của pack, có thể báo cáo code trùng lặp,
file lớn và vòng phụ thuộc mỗi tuần và đề xuất các chỗ dọn nhỏ để architect
duyệt ([Chạy theo lịch](workflows.md#chay-theo-lich)).

## Một policy để bắt đầu

Đặt policy này ở organization hoặc ở unit làm việc với agent, rồi để các
project thêm lệnh của riêng mình:

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: consistency, scope: unit/dev}
spec:
  mandatory:
    verify:
      required: true
      requiredChecks: [test, lint]
      afterIntegrate: true
      freshSandbox: true
      protectedPaths: [.golangci.yml, "**/arch_test.go", .github/workflows/**]
      protectedReviewRoles: [SA]
    skills: {required: [reuse-first]}
    knowledge: {required: [lessons]}
  defaults:
    verify: {onProtectedChange: review, maxFixRounds: 3}
```

- `reuse-first` phải là một Skill đã push và đã duyệt, nhìn thấy được từ mọi
  project bên dưới, và mỗi agent profile phải liệt kê nó.
- `lessons` phải là một KnowledgeSource dùng connector `lessons` mà mọi
  project bên dưới đọc được (một source ở unit là đủ), nếu không task agent
  của chúng sẽ fail khi runner lấy nó.
- Dùng `bloomery policy explain --project <tên>` để xem tầng nào đặt từng
  giá trị.

Những gì các cơ chế này không thay thế được: check bắt được sự trôi về mặt
cơ học, còn con người bắt được sự trôi về thiết kế. Hãy giữ bước duyệt thiết
kế và bước duyệt cuối trong workflow.
