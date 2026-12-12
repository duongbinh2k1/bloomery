# Plugin

Mọi thứ chạm tới hệ thống bên ngoài đều là plugin: sandbox, agent harness,
SCM, model gateway, ký số, lưu artifact, action, event sink và dữ liệu test.
Lõi giữ ngữ nghĩa. Tham chiếu: DESIGN §23, ADR 0023 (giao thức chạy ngoài
tiến trình), ADR 0024 (đóng gói OCI).

## Plugin có sẵn

| interface | builtin |
|---|---|
| sandbox | `process` (dev/test, độ tin cậy thấp), `docker` (Docker hoặc Podman, có egress proxy) |
| harness | `mock` (theo kịch bản, cho test và demo), `claude-code`, `cli` (mọi agent CLI, mô tả bằng profile) |
| scm | `local` (bare repository trên đĩa), `gitlab`, `github` (token hoặc GitHub App), `bitbucket` (Bitbucket Cloud) |
| gateway | `passthrough`, `litellm` (mỗi task một virtual key có trần) |
| signer | `file` (khóa Ed25519 trên đĩa) |
| artifact | `fs`, `s3` (mọi store tương thích S3) |
| action | `scm.openMergeRequest`, `scm.comment` |
| events | `webhook` (CloudEvents, ký HMAC) |
| chat | `slack`, `teams` (duyệt ngay trong kênh) |
| tracker | `jira` |
| secrets | `vault`, `file`, `aws-secretsmanager`, `gcp-secretmanager` |
| data | `none`, `seed` |

Chọn chúng trong `server.yaml` (`scm`, `gateway`, `signer`,
`artifactStore`, `eventSinks`, `chat`, `trackers`, `secrets`) và `runner.yaml` (`sandbox`, `harnesses`).
Mọi khóa cấu hình xem ở DESIGN §27.

## Dùng agent CLI khác

Harness `cli` chạy mọi agent có chế độ headless (Codex, Gemini CLI, Aider,
goose, OpenCode...) từ một profile trong `runner.yaml`, không cần viết
plugin riêng cho từng agent (ADR 0030). Lấy một file trong
`examples/harnesses/` và gộp vào `runner.yaml`:

```yaml
harnesses: [claude-code, codex]
harnessPlugins: {codex: cli}       # tên workflow dùng -> plugin
harnessConfig:
  codex:
    command: [codex]
    args:
      - [exec, --json, --skip-git-repo-check, --sandbox, workspace-write]
      - [--model, "${model}"]      # bị bỏ khi node không chỉ định model
    env:
      CODEX_HOME: "${stateDir}/codex"
      CODEX_API_KEY: "${gatewayKey}"
    output: {format: jsonl, sessionID: [thread_id]}
```

Sau đó dùng tên này trong workflow (`agent: {harness: codex}`) và cho phép
nó trong policy (`agent.allowedHarnesses`).

- **Bạn khai báo:** lệnh và các nhóm tham số, biến môi trường, nơi đặt
  skill và cấu hình MCP (`skillsDir`, `mcp: {file, format}`), và cách đọc
  output (`json`, `jsonl` hoặc `text`, với đường dẫn có dấu chấm tới
  session id, token, chi phí và dấu hiệu lỗi). DESIGN §15.2 liệt kê mọi
  khóa và biến.
- **Vẫn được kiểm soát:** agent chạy trong cùng sandbox, lời gọi model đi
  qua gateway bằng key có trần của task (`${gatewayKey}` chỉ được dùng
  trong `env`), và evidence ghi tên harness cùng `version` của profile.
- **Từ chối chứ không bỏ qua:** node đặt `allowedTools`, skill hay MCP
  server sẽ lỗi `harness_failed` nếu profile không truyền được chúng. Tên
  tool mỗi agent một khác, nên chỉ đặt `allowedTools` trên node ghim một
  harness hiểu được các tên đó.
- **Kiểm tra profile:** các profile mẫu được viết theo tài liệu của từng
  CLI. Hãy chạy thử một node với CLI thật trước, và đổi `version` mỗi khi
  sửa profile.

## Plugin chạy ngoài tiến trình

Plugin sandbox, harness, scm, signer và gateway cũng có thể là binary riêng.
Chúng chạy như process con, nói gRPC qua kết nối cục bộ có xác thực hai
chiều; plugin crash chỉ làm lỗi các lời gọi tới nó, không làm sập server
hay runner. Process con chỉ nhận môi trường tối thiểu (PATH, HOME, TMPDIR,
LANG, TZ) cộng các biến bạn liệt kê.

### Viết plugin

Chỉ dùng `pkg/` và serve phần hiện thực của bạn:

```go
package main

import (
	"context"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

func main() {
	grpcadapter.Serve(func(ctx context.Context, cfg plugin.Config, host plugin.Host) (sandbox.Provider, error) {
		var c MyConfig
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return newProvider(c)
	})
}
```

Đọc secret bằng `host.Var(c.TokenEnv).Get(ctx)` ở chỗ dùng nó. Trong
process plugin, các tên liệt kê ở `env:` trong cấu hình của host đến dưới
dạng biến môi trường, đã được giải từ [secret store](operations.md#secret-store)
của host.

`examples/plugins/sandbox-echo` là một plugin sandbox hoàn chỉnh.

### Kiểm thử

Mỗi interface có một bộ conformance test. Chạy nó với binary của bạn:

```bash
go build -o /tmp/my-sandbox ./cmd/my-sandbox
go test ./conformance/sandbox -run TestExternalPlugin -args -plugin=/tmp/my-sandbox
```

### Dùng binary cục bộ

```yaml
# server.yaml hoặc runner.yaml
plugins:
  my-sandbox: {path: /opt/bloomery/plugins/my-sandbox, env: [MY_SANDBOX_TOKEN]}
sandbox: {plugin: my-sandbox, config: {region: eu}}    # runner.yaml
```

Plugin không được lấy tên trùng với builtin.

## Phân phối plugin (OCI + cosign)

Đóng gói binary và manifest thành một OCI artifact:

```yaml
# plugin.yaml
name: my-sandbox
interface: sandbox
version: 0.3.0
description: Firecracker sandboxes
configSchema: {type: object, properties: {region: {type: string}}}
```

```bash
bloomery plugin push oci://registry.example.com/plugins/my-sandbox:0.3.0 \
  --manifest plugin.yaml \
  --binary linux/amd64=dist/my-sandbox-linux-amd64 \
  --binary linux/arm64=dist/my-sandbox-linux-arm64
# lệnh in ra digest; ký nó:
cosign sign --key cosign.key registry.example.com/plugins/my-sandbox@sha256:…
```

Cài đặt và ghim theo digest. Trên runner:

```yaml
# runner.yaml
plugins:
  my-sandbox:
    oci: oci://registry.example.com/plugins/my-sandbox
    digest: "sha256:…"
    publicKeys: [/etc/bloomery/cosign.pub]
```

Trên server, dưới dạng resource (chỉ nạp lúc khởi động khi server.yaml có
`pluginTrust.publicKeys`):

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: PluginInstall
metadata: {name: my-scm, scope: org}
spec:
  ref: oci://registry.example.com/plugins/my-scm
  digest: "sha256:…"
  env: [MY_SCM_TOKEN]
```

Trước khi chạy bất cứ thứ gì, host kiểm: manifest có đúng digest đã ghim,
có chữ ký cosign trên digest đó xác minh được bằng một khóa tin cậy,
`interface` khớp, và digest của layer binary khớp. `bloomery plugin verify`
chạy các bước kiểm này bằng tay.
