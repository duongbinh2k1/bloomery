# Bắt đầu nhanh

Chạy trọn workflow mẫu trên máy của bạn trong khoảng mười phút. Không cần
container runtime, tài khoản cloud hay model key: bản demo dùng PostgreSQL
nhúng, process sandbox và agent `mock` chạy theo kịch bản.

## 1. Cài (dưới một phút) hoặc build (3–5 phút)

Cần git, và Python 3 để chạy test của project demo.

**Từ bản release** (Linux hoặc macOS, amd64 hoặc arm64; có sẵn web UI).
Script kiểm file nén theo `SHA256SUMS` của bản release rồi cài vào
`~/.local/bin`:

```bash
curl -fsSL https://raw.githubusercontent.com/duongbinh2k1/bloomery/main/install.sh | sh
```

Đặt `BLOOMERY_VERSION=v0.1.0` để chọn một bản cụ thể, hoặc
`BLOOMERY_INSTALL=THƯ_MỤC` để cài vào chỗ khác. Muốn kiểm cả chữ ký của
bản release, xem [Kiểm một bản release](operations.md#kiểm-một-bản-release).

**Từ mã nguồn**, cần Go 1.26+:

```bash
git clone https://github.com/duongbinh2k1/bloomery.git
cd bloomery
make build            # → ./bin/bloomery
```

Bước 2–3 không cần web UI. Muốn nhúng UI thì cài Node 22+ và pnpm trước,
rồi chạy `make web build`.

Các lệnh bên dưới dùng `./bin/bloomery`; nếu cài từ bản release thì gõ
`bloomery`.

Lệnh đầu tiên khởi động PostgreSQL sẽ tải binary của nó một lần (khoảng
10 MB) vào `~/.embedded-postgres-go/`.

## 2. Chạy demo (dưới một phút)

```bash
./bin/bloomery demo
```

Lệnh này tạo một bản cài đặt dùng một lần trong thư mục tạm và chạy trọn
quy trình mẫu (DESIGN §29):

1. **design** — một agent tách yêu cầu thành hai story;
2. **check** — gate kiểm tra kết quả của agent;
3. **review** — người duyệt (demo duyệt thay `bob`);
4. **stories** — hai agent làm hai story song song, mỗi agent có vòng tự
   kiểm; story 0 trượt test một lần rồi tự sửa;
5. tích hợp hai nhánh, rồi **test** — chạy bộ test của project;
6. **ci** — run chờ signal `ci.pipeline.succeeded`;
7. **open-mr** — mở merge request.

Cuối cùng demo kiểm offline bằng chứng đã ký của run. Thêm `--keep` để xem
lại repository và database sau khi chạy, hoặc `--node-budget 0.01` để thấy
run bị chặn vì ngân sách rồi được owner của project mở khóa.

## 3. Tự điều khiển

```bash
./bin/bloomery dev --demo
```

`dev` khởi động PostgreSQL (dữ liệu ở `./.bloomery/pg`), server ở
`http://127.0.0.1:8080` và một runner. `--demo` nạp project demo. Người
dùng và token ngẫu nhiên của họ nằm trong `./.bloomery/users.yaml`: `alice`
chạy run, `bob` duyệt, `admin` là owner của project.

Ở terminal khác:

```bash
./bin/bloomery run start --project greet --workflow demo --as alice --watch
```

Khi run tới **review**, đọc bản kế hoạch agent đã viết rồi duyệt với tư
cách bob (trên UI, mục trong Inbox hiển thị luôn bản kế hoạch):

```bash
./bin/bloomery inbox list --as bob
./bin/bloomery run artifact <run-id> <artifact-id> --as bob
./bin/bloomery inbox approve <run-id> review --as bob
```

Khi run chờ ở **ci**, đóng vai hệ thống CI:

```bash
./bin/bloomery run signal <run-id> ci.pipeline.succeeded --as alice
```

Nếu đã build UI, mở http://127.0.0.1:8080 và đăng nhập bằng một token
trong `users.yaml` để làm các bước trên từ trình duyệt.

## 4. Xem bằng chứng

```bash
./bin/bloomery evidence export <run-id> --as alice -o bundle.json
./bin/bloomery verify bundle.json
./bin/bloomery audit verify --as admin
```

Kết quả của mỗi task là một in-toto statement do runner ký, bên ngoài
sandbox; `verify` kiểm chuỗi từ run xuống từng commit.

## 5. Dùng starter pack trên repo của bạn

Các starter pack (xem [Pack](packs.md#starter-pack)) cho project bảy quy
trình: sửa một issue, nâng dependency, cập nhật tài liệu, chuyển framework,
tăng coverage của test, sửa một finding của scanner và review merge request. Để thử trên một repo git của bạn, chạy một
bản cài mới trong thư mục trống (`bloomery dev` giữ dữ liệu ở
`./.bloomery`, và organization của demo sẽ đụng với organization của ví
dụ):

```bash
mkdir try-starter && cd try-starter
cp -r /path/to/bloomery/examples/starters .
$EDITOR starters/my-project.yaml        # đặt repo.url là repo của bạn
bloomery dev                            # một terminal
bloomery apply -f starters/ --as admin  # terminal khác, cùng thư mục
bloomery run start --project my-app --workflow fix-issue \
  --input title="Typo in README" --as alice --watch
```

Duyệt bước review bằng bob (`inbox approve <run-id> review --as bob`); run
sẽ mở merge request trên một nhánh `bloomery/run-…` của repo. Profile
`coder` dùng agent `mock` chạy theo kịch bản, nên thay đổi chỉ là một file
giữ chỗ. Để có thay đổi thật:

1. Đặt `harness: claude-code` (hoặc tên một profile `cli` như `codex`, xem
   [Dùng agent CLI khác](plugins.md#dùng-agent-cli-khác)) trong profile
   `coder`, và `verify.commands` trong project.
2. Chạy một runner có harness đó. Để thử lần đầu, đưa khóa nhà cung cấp
   cho runner bằng `providerKey: {env: ANTHROPIC_API_KEY}` trong
   runner.yaml (không có trần chi phí trong lúc task chạy); khi dùng cho
   nhóm, đặt LiteLLM phía trước ([Vận hành](operations.md)).
3. Với project trên GitHub hoặc GitLab, gắn nhãn `bloomery` cho một issue
   để chạy `fix-issue` từ đó ([Vận hành](operations.md#chay-run-tu-issue)).

Muốn thử trọn một luồng với model thật trước, xem `examples/real-run/`:
một business analyst, một kiến trúc sư và một lập trình viên (ba task
agent, có người duyệt giữa mỗi bước) cùng xây một web app nhỏ bằng Claude
Code chạy trên DeepSeek, trong sandbox podman hoặc docker. README của ví
dụ có các bước chạy và chi phí của một lần chạy.

## Tiếp theo

- [Viết workflow](workflows.md)
- [Chính sách](policies.md)
- [Pack](packs.md)
- [Plugin](plugins.md)
- [Vận hành](operations.md): cài cho nhóm bằng Docker Compose, sao lưu,
  xoay khóa, thu hồi runner.
