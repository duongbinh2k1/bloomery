# Bloomery so với các công cụ khác

Bloomery không phải coding agent. Nó là control plane bao quanh agent:
quyết định bước nào chạy tiếp, chạy ở đâu, với giới hạn nào, ai phải
duyệt, và giữ lại bằng chứng gì. Nó chạy chính agent bạn đang dùng.

Công cụ trong mảng này đổi mỗi tháng, nên trang này so sánh theo nhóm,
không so danh sách tính năng. Nội dung phản ánh tình hình tháng 12/2026;
hãy đọc tài liệu của từng sản phẩm trước khi quyết định, và mở issue nếu
thấy chỗ nào đã cũ.

## Agent CLI

Claude Code, Codex CLI, Gemini CLI, OpenCode, Aider và các công cụ khác
viết code. Bloomery không cạnh tranh với chúng: mỗi công cụ là một
**harness** mà Bloomery khởi chạy trong sandbox cho một task
([Plugin](guide/plugins.md)).

Dùng riêng agent CLI khi một lập trình viên tự điều khiển nó. Thêm
Bloomery khi cùng công việc đó phải theo một quy trình chung cho cả nhóm:
nhiều bước, có kiểm tra giữa các bước, có người duyệt, có trần chi phí, và
có hồ sơ để trình ra sau này.

## Coding agent dạng dịch vụ

Các dịch vụ như coding agent của GitHub Copilot, OpenAI Codex trên cloud
hay Devin nhận một issue và trả về một pull request, chạy trên hạ tầng của
nhà cung cấp.

| | Coding agent dạng dịch vụ | Bloomery |
|---|---|---|
| Code và credential nằm ở đâu | Môi trường của nhà cung cấp | Runner và sandbox của bạn |
| Agent và model | Của nhà cung cấp | Harness bất kỳ, model bất kỳ sau gateway của bạn |
| Dạng công việc | Một task, một pull request | Đồ thị workflow: agent, gate, review, foreach, chờ CI |
| Ai đặt giới hạn | Cài đặt riêng của từng sản phẩm | Chính sách phân tầng từ tổ chức xuống tới node |
| Bằng chứng | Log của nhà cung cấp | Attestation in-toto có chữ ký và audit log nối chuỗi hash, bạn tự kiểm được |

Dịch vụ là lựa chọn tốt hơn khi code của bạn đã nằm trên nền tảng đó, cấu
hình mặc định của họ phù hợp, và bạn không muốn tự vận hành gì.

## Quản trị agent có sẵn trong nền tảng

GitLab Duo Agent Platform và GitHub Agent HQ đưa agent, cùng các cơ chế
kiểm soát agent, vào chính nền tảng đang chứa code của bạn. Nếu toàn bộ
code của bạn nằm trên một trong hai nền tảng đó và các cơ chế kiểm soát
của nó là đủ, hãy bắt đầu từ đó.

Bloomery phù hợp khi:

- code của bạn nằm trên nhiều Git host, hoặc trên một host bạn tự vận
  hành;
- bạn muốn một policy chung mà từng team chỉ được siết thêm, được kiểm tra
  ngay lúc apply ([Chính sách](guide/policies.md));
- bạn muốn bằng chứng được ký trên runner của chính mình và tự kiểm được
  mà không cần nhà cung cấp;
- các team dùng agent CLI bất kỳ và model bất kỳ đứng sau gateway của
  riêng bạn.

Hai bên cũng có thể dùng cùng nhau: Bloomery mở merge request trên nền
tảng đó và chờ CI của nó như mọi thay đổi khác.

## Nền tảng agent

OpenHands và các nền tảng mở tương tự cung cấp agent cùng môi trường để
chạy nó ở quy mô lớn. Chúng tập trung vào việc agent làm được gì. Bloomery
tập trung vào quy trình mà agent làm việc bên trong, và coi agent là thứ
thay được. Hai bên có thể kết hợp: agent nào có chế độ dòng lệnh thì chạy
được như một harness của Bloomery qua harness khai báo `cli` (ADR 0030).

## Workflow engine và CI

GitHub Actions, GitLab CI, Temporal hay Argo có thể gọi agent trong một
bước. Khi đó phần còn lại bạn phải tự xây:

- chính sách mà project chỉ siết được chứ không nới được, kiểm ngay lúc
  apply ([Chính sách](guide/policies.md));
- mỗi task một key model có trần, và run tự dừng khi chạm ngân sách;
- sandbox có allowlist mạng lấy từ chính sách đó;
- bằng chứng do runner ký, gắn kết quả với đúng spec của task;
- người duyệt có hộp việc, và Skill cùng tool MCP do người khác tác giả
  duyệt.

Bloomery giữ nguyên CI của bạn: node `wait` dừng run tới khi CI báo kết
quả, và merge request đi qua pipeline quen thuộc.

## Khi nào không nên dùng Bloomery

- Một người, một agent, không cần duyệt hay lưu hồ sơ: chạy thẳng agent
  CLI.
- Bạn muốn dịch vụ được quản lý hoàn toàn: Bloomery là tự host.
- Bạn cần dùng cho production ngay: đây là v0.1, bản alpha. Chạy sẵn sàng
  cao (HA), sandbox Kubernetes và microVM vẫn nằm trong backlog.
