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
      - [exec, --json, --skip-git-repo-check, --dangerously-bypass-approvals-and-sandbox]
      - [--model, "${model}"]      # bị bỏ khi node không chỉ định model
      - [-c, 'openai_base_url="${gatewayURL}/v1"']
    env:
      CODEX_HOME: "${stateDir}/codex"
      CODEX_API_KEY: "${gatewayKey}"
    files: {codex/.keep: ""}       # Codex đòi CODEX_HOME phải tồn tại
    output: {format: jsonl, sessionID: [thread_id], failure: [type=turn.failed]}
```

Sau đó dùng tên này trong workflow (`agent: {harness: codex}`) và cho phép
nó trong policy (`agent.allowedHarnesses`).

- **Bạn khai báo:** lệnh và các nhóm tham số, biến môi trường, nơi đặt
  skill và cấu hình MCP (`skillsDir`, `mcp: {file, format}`), các file cấu
  hình cố định mà CLI đọc (`files`, nằm dưới thư mục state, không dùng
  biến), và cách đọc output (`json`, `jsonl` hoặc `text`, với đường dẫn có
  dấu chấm tới session id, token, chi phí và dấu hiệu lỗi). DESIGN §15.2
  liệt kê mọi khóa và biến.
- **Vẫn được kiểm soát:** agent chạy trong cùng sandbox, lời gọi model đi
  qua gateway bằng key có trần của task (`${gatewayKey}` chỉ được dùng
  trong `env`), và evidence ghi tên harness cùng `version` của profile.
- **Từ chối chứ không bỏ qua:** node đặt `allowedTools`, skill hay MCP
  server sẽ lỗi `harness_failed` nếu profile không truyền được chúng. Tên
  tool mỗi agent một khác, nên chỉ đặt `allowedTools` trên node ghim một
  harness hiểu được các tên đó.
- **Kiểm tra profile:** đổi `version` mỗi khi sửa profile, và chạy thử một
  node với CLI thật sau khi nâng cấp CLI. Các test `realagent` trong
  `plugins/harness-cli` chạy từng profile mẫu với CLI đã cài.

### Các profile mẫu

`examples/harnesses/` có profile cho Codex, Gemini CLI, OpenCode và Aider,
đã chạy thật ngày 2026-12-13 với các phiên bản dưới đây
(`examples/real-run/Containerfile.cli` cài đúng các bản này), DeepSeek sau
LiteLLM, trong sandbox podman chỉ ra ngoài được tới gateway.
`examples/real-run/README.md` hướng dẫn cách chạy (ADR 0072).

| Profile | Phiên bản | API gateway cần có | Resume | Skill / MCP | Usage đọc được |
|---|---|---|---|---|---|
| `codex` | 0.177.4 | OpenAI Responses (`/v1/responses`) | có | có / có | token |
| `gemini` | 0.73.0 | Gemini (`/v1beta/models/...`) | có | có / không | token |
| `opencode` | 1.19.6 | OpenAI chat completions (`/v1`) | có | có / có | token, chi phí khi OpenCode biết model |
| `aider` | 0.86.2 | OpenAI chat completions (`/v1`) | không | không / không | không (output dạng text) |

Yêu cầu thật sự nằm ở gateway. Mỗi CLI nói một API, và model sau gateway
phải chạy được qua API đó:

- **Codex** chỉ dùng Responses API và gửi tool dạng freeform. Sau
  LiteLLM, khai model theo route `openai/` (LiteLLM dịch Responses sang
  chat completions); qua route Anthropic của LiteLLM thì DeepSeek từ chối
  các tool này. Sandbox riêng của Codex không khởi động được trong
  container không đặc quyền và `codex exec` từ chối mọi yêu cầu phê duyệt,
  nên profile tắt cả hai; sandbox của Bloomery là ranh giới.
- **Gemini CLI** cần endpoint dạng Gemini: Google AI Studio, hoặc LiteLLM
  (phục vụ endpoint này cho mọi model). Khi đặt `GOOGLE_GEMINI_BASE_URL`,
  chế độ headless từ chối chạy ("Invalid auth method selected"), nên file
  settings của profile chọn kiểu xác thực API key. Sau LiteLLM với
  DeepSeek, run lỗi sau lần gọi tool đầu tiên: chế độ thinking của
  DeepSeek đòi gửi lại phần suy luận, còn endpoint Gemini của LiteLLM
  không gửi lại và cũng không áp dụng thiết lập tắt thinking. Hãy dùng
  với model không có yêu cầu này.
- **OpenCode** nhận gateway như một provider tự khai trong
  `OPENCODE_CONFIG_CONTENT`. Lúc khởi động nó thử gọi `registry.npmjs.org`;
  sandbox chặn và run vẫn chạy tiếp.
- **Aider** thoát với mã 0 kể cả khi mọi lời gọi model đều lỗi, nên hãy để
  các check của node hoặc `produces` bắt run không làm gì. Profile chạy
  Aider với `--no-git` (work tree trong sandbox không có `.git`) và tắt
  repo map, vì cache của nó sẽ lọt vào commit.
- **DeepSeek** ở chế độ thinking cần gửi lại `reasoning_content` sau mỗi
  lần gọi tool, điều các CLI này không làm qua gateway dạng OpenAI;
  `examples/real-run/gateway/litellm.yaml` tắt thinking cho model mà
  chúng dùng.
- Các CLI còn thử gọi về nhà cung cấp (kiểm tra cập nhật, telemetry, bảng
  giá: `chatgpt.com`, `github.com`, `raw.githubusercontent.com`). Egress
  proxy chặn các lời gọi này và run vẫn thành công.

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
