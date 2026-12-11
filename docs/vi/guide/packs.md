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

## Phiên bản

Ra phiên bản pack mới là apply lại resource với `spec.version` mới. Project
dùng nó ở run kế tiếp nếu phiên bản thỏa ràng buộc; run đang chạy giữ
snapshot lúc bắt đầu. `bloomery policy explain` hiện tầng pack dưới dạng
`pack/<tên>`.
