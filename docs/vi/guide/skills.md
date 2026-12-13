# Skill và MCP server

Agent có hai loại phần bổ sung:

- **Skill** theo chuẩn [Agent Skills](https://agentskills.io): một thư mục
  có `SKILL.md`, có thể kèm script và tài liệu tham khảo. Skill dạy agent
  cách tổ chức của bạn làm việc.
- **MCP server** cho agent thêm tool, ví dụ tìm issue trên Jira hay đọc
  wiki.

Cả hai đều có thể gây hại thật: skill mang theo code chạy trong sandbox,
còn MCP server có thể đổi hành vi tool sau khi bạn đã xem qua. Vì vậy
Bloomery đối xử với chúng như dependency. Chúng được ghim theo digest, do
người khác tác giả duyệt, bị policy giới hạn, và được ghi vào bằng chứng
của từng task. Thiết kế nằm ở
[ADR 0025](../../adr/0025-skill-and-mcp-registry.md).

## Skill đi tới agent thế nào

```mermaid
flowchart LR
  A["skill push<br/>(tác giả)"] --> B["Server lưu bundle<br/>theo digest, tự xếp<br/>mức rủi ro"]
  B --> C["Resource Skill<br/>ghim theo digest"]
  C --> D["Một owner khác duyệt<br/>(CLI, trang Skills hoặc Inbox)"]
  D --> E["Run bắt đầu: snapshot<br/>đóng băng tên → digest"]
  E --> F["Runner tải bundle,<br/>kiểm digest,<br/>cài qua harness"]
  F --> G["Attestation ghi<br/>các skill đã dùng"]
```

1. **Push.** `bloomery skill push ./skills/api-standard --scope org --version 1.0.0`
   đóng gói thư mục thành một tar chuẩn hóa, tải lên và apply một resource
   `Skill` ghim theo digest `sha256` của bundle. Server từ chối bundle có
   dấu hiệu chứa secret.
2. **Mức rủi ro.** Server tự xếp mức theo nội dung bundle, không theo lời
   tác giả khai:

   | Mức | Ý nghĩa |
   |---|---|
   | 0 | chỉ có hướng dẫn |
   | 1 | có script |
   | 2 | ra mạng hoặc dùng tool MCP |

3. **Duyệt.** Bundle chỉ dùng được khi một trong các `owners` của skill
   duyệt nó. Owner có thể là một user, `unit:<đường dẫn>` (các admin của
   unit đó) hoặc `project:<tên>` (các owner của project đó). Nếu skill không khai owner, admin của scope chứa skill sẽ
   duyệt. Người duyệt không được là người push bundle, cũng không được là
   tác giả revision hiện tại của Skill. Skill mức 0 ở scope project không
   cần duyệt. Duyệt bằng `bloomery skill approve api-standard --scope org`,
   trên trang **Skills**, hoặc trong **Inbox**: skill đang chờ bạn hiện
   cạnh các yêu cầu duyệt của run. Hãy đọc bundle trước: Inbox và trang
   Skills hiện các file và đánh dấu script, còn `bloomery skill show
   api-standard --scope org [--file scripts/lint.sh]` làm việc tương tự
   trên terminal.
4. **Đóng băng.** Khi run bắt đầu, snapshot ghi `tên → {digest, riskTier}`
   cho mọi skill mà agent profile của run dùng. Push phiên bản mới sau đó
   không ảnh hưởng run đang chạy.
5. **Cài đặt.** Runner chỉ được tải những bundle mà JobSpec của task nó
   đang giữ lease nhắc tới. Nó kiểm từng bundle theo digest rồi chuyển cho
   harness. Ví dụ Claude Code nhận skill như một skill cấp user trong thư
   mục cấu hình của nó bên trong sandbox.
6. **Bằng chứng.** Attestation đã ký của task ghi tên và digest của từng
   skill.

Profile dùng skill theo tên. Scope gần nhất thắng:

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: AgentProfile
metadata: {name: coder, scope: unit/payments}
spec:
  harness: claude-code
  skills: [api-standard, deploy-check]
  mcpServers: [jira]
```

### Phát hành từ git hoặc registry

Thay vì push từ máy mình, Skill có thể nêu nơi bundle của nó nằm, và server
tải về khi Skill được apply
([ADR 0076](../../adr/0076-skill-sources-and-mcp-images.md)):

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Skill
metadata: {name: api-standard, scope: unit/payments}
spec:
  source:
    git: {url: https://git.example.com/skills.git, commit: 3f0c9a7…(40 hex), path: skills/api-standard}
    # hoặc: oci: registry.example.com/skills/api-standard:1.4.0
  digest: sha256:…
  owners: [alice]
```

- Nguồn git nêu commit id đầy đủ. Nhánh và tag bị từ chối vì chúng dời đi.
- Apply lần đầu không có `digest`. Server trả lời bằng digest mà nguồn cho
  ra. Đọc bundle, rồi dán digest vào. Nếu sau này nguồn cho ra byte khác
  (tag bị dời), apply bị từ chối. Digest đã tải rồi thì không tải lại, nên
  run luôn nhận đúng byte đã được duyệt.
- Artifact OCI có một layer: tar của thư mục skill, media type
  `application/vnd.bloomery.skill.v1.tar` (hoặc `+gzip`). Các layer type OCI
  chung cũng được nhận, ví dụ
  `oras push registry.example.com/skills/api-standard:1.4.0 skill.tar:application/vnd.bloomery.skill.v1.tar`.
- Bundle tải về qua đúng các kiểm tra như push: quét secret, mức rủi ro và
  duyệt. Người apply Skill được tính là người push, nên người khác duyệt.
- Việc tải bị tắt cho tới khi người vận hành liệt kê host trong server.yaml.
  Credential cho repository và registry riêng là tên secret gắn với một
  host ở đó, không bao giờ nằm trong Skill:

  ```yaml
  skills:
    sources:
      allowedHosts: [git.example.com, registry.example.com]
      credentials:
        registry.example.com: {usernameEnv: SKILLS_REGISTRY_USER, passwordEnv: SKILLS_REGISTRY_TOKEN}
  ```

  Chỉ server cần tới được các host này. Runner vẫn lấy bundle từ server theo
  digest. `bloomery skill list` và báo cáo kiểm kê AI
  (`bloomery report inventory`) cho biết mỗi bundle đến từ đâu.

### Chia sẻ và vòng đời

- `sharedWith: [unit/platform, project/shop]` cho unit hay project khác
  thấy skill, chỉ đọc.
- `deprecated: "use api-standard v2"` thêm cảnh báo vào các run mới dùng
  skill.
- `sunset: 2027-03-01` khiến run mới từ chối skill kể từ ngày đó (UTC).
- `skill push` giữ nguyên owners và phạm vi chia sẻ khi cập nhật một Skill.

### Policy

| Trường | Cách gộp | Ví dụ |
|---|---|---|
| `skills.required` | danh sách chỉ được thêm | mọi agent trong org dùng `secure-coding` |
| `skills.allowed` | danh sách chỉ được bớt | unit này chỉ dùng các skill sau |
| `skills.maxRiskTier` | giá trị nhỏ nhất thắng | không cho skill mức 2 trong project production |
| `skills.maxActive` | giá trị nhỏ nhất thắng | tối đa 20 skill mỗi agent (mặc định) |

Các trường này được kiểm lúc tạo task. Tên nằm trong `skills.required`
(mandatory) không thể bị che: Skill trùng tên ở dưới tầng đã bắt buộc nó bị
từ chối khi apply, và Policy bắt buộc một tên đã có Skill ở tầng dưới cũng
bị từ chối. Xem [policy](policies.md) để biết
các tầng gộp với nhau thế nào.

## MCP server

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: McpServer
metadata: {name: jira, scope: unit/payments}
spec:
  transport: http
  url: https://mcp.example.com/mcp
  toolPins: {search: 3f0c…, create_issue: 9a71…}
  owners: [alice, unit:payments]
```

- **Duyệt** ([ADR 0027](../../adr/0027-mcp-server-review.md)). Run chỉ dùng
  được McpServer khi spec hiện tại của nó đã được duyệt: bởi một owner (user,
  `unit:<đường dẫn>` hoặc `project:<tên>`), hoặc nếu không khai owner thì bởi
  admin của scope, và không bao giờ bởi người viết thay đổi đó. Đổi URL,
  command hay tập pin thì phải duyệt lại; sửa `owners` hay `description` thì
  không. Duyệt bằng `bloomery mcp approve jira --scope unit/payments` hoặc
  trong **Inbox**; `bloomery mcp list` cho xem trạng thái từng server.

- **Server http** chỉ được gọi qua MCP gateway của runner. Mỗi task, sandbox
  nhận một URL ngẫu nhiên riêng. Gateway gắn credential lưu trong
  `runner.yaml`, không bao giờ đưa vào sandbox.
- **Tool pin** là những tool đã có người duyệt, mỗi pin là hash của tên, mô
  tả và input schema của tool. `bloomery mcp pin <url>` in ra các pin này.
  Gateway từ chối gọi tool chưa ghim. Nếu server đổi mô tả hay schema của
  một tool đã ghim (tool poisoning), gateway trả về lỗi thay cho danh sách
  mới. Cả hai trường hợp đều làm task fail với mã `mcp_pin_mismatch`, trước
  khi có gì được push. Server ghi việc này thành một mục audit riêng
  (`mcp.pin_mismatch`) và một event (`dev.bloomery.mcp.pin_mismatch`), để
  webhook báo cho người phụ trách server.
- **Server stdio** khai bằng `command` chạy trong sandbox, không có
  credential và không có mạng.
- **Server stdio dạng image** ([ADR 0076](../../adr/0076-skill-sources-and-mcp-images.md))
  chạy cạnh sandbox, không bao giờ chạy bên trong. Runner khởi động image
  (ghim theo digest) thành một container phụ: root read-only, không
  capability, không mount, và không có mạng trừ khi McpServer khai `egress`
  (`host:port`). Agent gọi nó qua cùng gateway, nên tool pin và bộ đếm theo
  tool vẫn áp dụng. Cấu hình thường đặt trong `env`; credential lấy từ
  `runner.yaml` `mcpServers.<tên>.envFromSecrets` và chỉ đến container phụ.
  Việc duyệt bao gồm digest của image, `command`, `env` và `egress`. Ghim
  tool bằng `bloomery mcp pin --image <ref> -- <tham số>`. Runner có sandbox
  không chạy được container phụ (chỉ sandbox docker chạy được) làm task fail
  với mã `unsupported`, không bao giờ âm thầm bỏ server.
- `mcp.allowedServers` trong policy giới hạn server mà một project được
  dùng.
- Attestation đếm số lần gọi và số lỗi theo từng server và tool.

Cách bật gateway trên runner nằm trong
[hướng dẫn vận hành](operations.md#mcp-server).
