# Plugin

Mọi thứ chạm tới hệ thống bên ngoài đều là plugin: sandbox, agent harness,
SCM, model gateway, ký số, lưu artifact, action, event sink và dữ liệu test.
Lõi giữ ngữ nghĩa. Tham chiếu: DESIGN §23, ADR 0023 (giao thức chạy ngoài
tiến trình), ADR 0024 (đóng gói OCI).

## Plugin có sẵn

| interface | builtin |
|---|---|
| sandbox | `process` (dev/test, độ tin cậy thấp), `docker` (Docker hoặc Podman, có egress proxy) |
| harness | `mock` (theo kịch bản, cho test và demo), `claude-code`, `codex`, `opencode`, `cli` (mọi agent CLI, mô tả bằng profile) |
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

## Codex và OpenCode

Harness `codex` và `opencode` chạy OpenAI Codex CLI và OpenCode kèm những
gì profile không làm được (ADR 0074): áp dụng `allowedTools` của node,
báo chi phí, và `codex` ép câu trả lời cuối theo `outputsSchema` của node. Cả hai đã được kiểm với
các phiên bản trong `examples/real-run/Containerfile.cli` (Codex 0.177.4,
OpenCode 1.19.6) qua LiteLLM.

```yaml
harnesses: [claude-code, codex, opencode]
harnessConfig:
  codex:
    models:                       # model của gateway mà CLI không biết
      deepseek-flash-openai:
        contextWindow: 128000     # Codex nén ngữ cảnh ở 90% con số này
        reasoningEffort: low      # tùy chọn, chỉ cho Codex
        pricing: {input: 0.30, cachedInput: 0.006, output: 1.20}   # USD trên 1 triệu token
    # ignoreOutputsSchema: true   # cho model từ chối structured output
  opencode:
    models:
      deepseek-flash-openai:
        contextWindow: 128000
        maxOutputTokens: 8192
        pricing: {input: 0.30, cachedInput: 0.006, output: 1.20}
```

Cả hai còn nhận `command` (mặc định `codex` / `opencode`) và `env` (không
chứa secret). Khóa gateway chỉ tới CLI qua biến môi trường; cấu hình,
session và skill nằm trong thư mục trạng thái của harness, không bao giờ
được commit. Cả hai tự đọc `AGENTS.md` của repo.

Mỗi harness làm gì với thiết lập của node:

| Thiết lập | `codex` | `opencode` |
|---|---|---|
| `allowedTools` | hook PreToolUse chặn mọi tool khác; tool MCP còn bị giới hạn theo từng server (`enabled_tools`) | luật `permission`: cấm tất cả, rồi cho từng tool được phép |
| pattern `Bash(cmd *)` | bị từ chối: Codex không có allowlist theo lệnh | áp dụng cho từng lệnh, kể cả trong `a && b` |
| `outputsSchema` | `--output-schema`; câu trả lời cuối thành outputs | không có flag; agent ghi `.bloomery/outputs.json` |
| `maxTurns` | không áp dụng (ghi log); ngân sách vẫn giới hạn | giới hạn step của agent |
| system prompt | `developer_instructions` | file `instructions` |
| chi phí | tính từ `models.<tên>.pricing` | OpenCode tự tính từ cùng bảng giá |
| skill / MCP / resume | có / có / có | có / có / có |
| gateway từ chối key đã hết ngân sách | node chờ nâng trần (`turn.failed`) | node chờ nâng trần (event `error`) |

Policy gọi tên tool theo Claude Code. Với `codex`, `Edit`, `Write` và
`MultiEdit` cho phép `apply_patch`, `Bash` cho phép shell, `WebSearch`
cho phép tìm web (không có thì tắt), `TodoWrite` cho phép tool kế hoạch,
`mcp__jira` hoặc `mcp__jira__search` cho phép tool MCP; `Read`, `Glob`,
`Grep`, `LS`, `WebFetch` và `Skill` không thêm gì, vì Codex đọc và tìm
file qua shell (không có `Bash` thì nó không đọc được file). Với
`opencode`, các tên được ánh xạ sang permission của nó (`Read` → `read`,
`Edit`/`Write` → `edit`, `Bash(go test *)` → pattern bash, v.v.). Tên nào
harness không áp dụng được, hoặc không biết, làm task thất bại với
`harness_failed` trước khi agent chạy, không bao giờ chạy mà không giới hạn.

Dùng `codex` hoặc `opencode` khi node đặt `allowedTools` hay
`outputsSchema`, hoặc khi không có gateway đo chi phí. Giữ profile `cli`
cho CLI khác, hoặc để thử phiên bản CLI mới trước khi harness được kiểm
với nó. Codex vẫn cảnh báo rằng nó không có metadata cho model của
gateway; context window bạn khai báo mới là thứ quan trọng.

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

`examples/harnesses/` có profile cho Codex, Gemini CLI, OpenCode, Aider,
goose và GitHub Copilot CLI, đã chạy thật (bốn CLI đầu ngày 2026-12-13,
goose và Copilot CLI ngày 2026-12-15) với các phiên bản dưới đây
(`examples/real-run/Containerfile.cli` cài đúng các bản này), DeepSeek sau
LiteLLM, trong sandbox podman chỉ ra ngoài được tới gateway.
`examples/real-run/README.md` hướng dẫn cách chạy (ADR 0072).

| Profile | Phiên bản | API gateway cần có | Resume | Skill / MCP | Usage đọc được | Nhận ra hết ngân sách |
|---|---|---|---|---|---|---|
| `codex` | 0.177.4 | OpenAI Responses (`/v1/responses`) | có | có / có | token | có (event thất bại) |
| `gemini` | 0.73.0 | Gemini (`/v1beta/models/...`) | có | có / không | token | có (stderr) |
| `opencode` | 1.19.6 | OpenAI chat completions (`/v1`) | có | có / có | token, chi phí khi OpenCode biết model | có (event thất bại) |
| `aider` | 0.86.2 | OpenAI chat completions (`/v1`) | không | không / không | không (output dạng text) | không |
| `goose` | 1.63.0 | OpenAI chat completions (`/v1`) | không | có / không | token | có (event thất bại) |
| `copilot` | 1.0.127 | OpenAI chat completions (`/v1`) | có | có / có | token đầu ra | có (event thất bại) |

Khi gateway từ chối key đã hết ngân sách, harness `cli` tìm lời từ chối
trong các event mà `output.failure` của profile coi là thất bại và trong
16 KiB cuối của stderr của CLI; run thất bại vì lý do đó làm node chờ
owner nâng trần, giống các harness native (ADR 0073). Cột "Nhận ra hết
ngân sách" được kiểm bằng một key LiteLLM có trần $0, gateway từ chối key
này trước khi gọi bất kỳ model nào.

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
- **Aider** thoát với mã 0 kể cả khi mọi lời gọi model đều lỗi, kể cả khi
  gateway từ chối vì hết ngân sách (nó in traceback Python mà không kèm
  thông báo của gateway), nên hãy để các check của node hoặc `produces`
  bắt run không làm gì. Profile chạy
  Aider với `--no-git` (work tree trong sandbox không có `.git`) và tắt
  repo map, vì cache của nó sẽ lọt vào commit.
- **goose** chạy với `--no-session`: nó chỉ in session id trong một dòng
  banner dạng text, nên profile không resume được. Extension MCP của goose
  dùng định dạng cấu hình riêng mà profile không ghi; hãy dùng CLI khác
  nếu cần MCP server. Profile giữ cấu hình của goose trong thư mục trạng
  thái (`XDG_*`) và tắt keyring, vì sandbox không có keyring.
- **GitHub Copilot CLI** gọi gateway như một provider riêng
  (`COPILOT_PROVIDER_BASE_URL`, `COPILOT_PROVIDER_API_KEY`), khi đó không
  cần đăng nhập GitHub. Nó chỉ báo token đầu ra, nên chi phí lấy từ key
  của gateway như mọi harness. Mọi tool của nó đều được chạy
  (`--allow-all-tools`) vì sandbox là ranh giới, và không truyền được
  `allowedTools` (node có `allowedTools` bị từ chối).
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
