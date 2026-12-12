---
layout: home
title: Bloomery
hero:
  name: Bloomery
  text: Cho AI agent đi qua quy trình giao phần mềm của bạn, không đi vòng qua nó.
  tagline: Agent viết code trong sandbox, gate kiểm kết quả, người duyệt, CI báo tín hiệu, merge request được mở. Mọi bước chạy dưới chính sách phân tầng, trần chi phí và bằng chứng có chữ ký.
  image:
    light: /screenshots/run-detail-light.png
    dark: /screenshots/run-detail-dark.png
    alt: Một run trong giao diện Bloomery với agent, gate, review, foreach qua các story, test và bước chờ CI
  actions:
    - theme: brand
      text: Bắt đầu nhanh
      link: /vi/guide/quickstart
    - theme: alt
      text: So sánh
      link: /vi/comparison
    - theme: alt
      text: GitHub
      link: https://github.com/duongbinh2k1/bloomery
features:
  - title: Workflow là đồ thị
    details: Các node agent, script, gate, human, wait, foreach và action, vòng lặp có giới hạn, nhiều story chạy song song rồi được gộp theo thứ tự.
    link: /vi/guide/workflows
  - title: Chính sách chỉ siết chặt
    details: Organization → Unit → Pack → Project → Workflow → Node. Tầng dưới nới lỏng giới hạn bắt buộc thì bị từ chối ngay lúc apply.
    link: /vi/guide/policies
  - title: Agent trong sandbox, khóa ở ngoài
    details: Mạng chặn mặc định, credential ngắn hạn, thay đổi được quét secret trước khi push, kết quả do runner ký bên ngoài sandbox.
    link: /vi/DESIGN#_13-sandbox
  - title: Tự kiểm
    details: Các lệnh kiểm của project chạy sau agent, lỗi được trả lại cho agent tới khi hết số vòng sửa. Test có thể được bảo vệ khỏi bị sửa.
    link: /vi/guide/workflows#tự-kiểm
  - title: Skill và MCP có người duyệt
    details: Skill ghim theo digest, tool MCP ghim theo schema, chỉ dùng được sau khi một người khác tác giả duyệt.
    link: /vi/guide/skills
  - title: Agent nào, hạ tầng nào cũng được
    details: Claude Code, Codex hay CLI bất kỳ; sandbox process, Docker hay của riêng bạn; GitHub, GitLab, Bitbucket hay Git cục bộ; duyệt trong Slack hoặc Teams; ticket Jira; secret từ Vault, AWS hay GCP. Mọi phần bên ngoài đều là plugin.
    link: /vi/guide/plugins
---
