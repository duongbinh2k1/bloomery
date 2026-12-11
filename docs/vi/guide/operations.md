# Vận hành

Chạy Bloomery cho một nhóm: cài đặt, sao lưu, xoay khóa và thu hồi runner.
Tham chiếu: DESIGN §27 (cấu hình), §20 (audit), §11 (danh tính).

## Các profile cài đặt

| profile | chạy gì | dùng cho |
|---|---|---|
| `bloomery dev` | PostgreSQL nhúng, server, một runner trong một process | máy cá nhân |
| `deploy/compose` | PostgreSQL, server, một runner, LiteLLM, MinIO | PoC cho nhóm |
| tự dựng | nhiều replica `bloomery server` sau load balancer, PostgreSQL ngoài, runner trên host riêng | production |

### Docker Compose

```bash
cd deploy/compose
cp .env.example .env      # đặt lại mọi mật khẩu và khóa
docker compose up -d --build
docker compose run --rm cli dev seed --server http://server:8080 \
    --users-file /data/users.yaml --repo-dir /srv/git     # project demo, tùy chọn
```

UI ở http://localhost:8080. Người dùng và token nằm trong `users.yaml` của
volume `data` (`docker compose run --rm --entrypoint cat cli /data/users.yaml`).
Artifact lưu vào MinIO qua store `s3`; model key do LiteLLM cấp. Runner dùng
process sandbox ngay trong container của nó; muốn cô lập bằng container thì
cấp cho nó Docker socket và đặt `sandbox: {plugin: docker}`.

### Danh sách kiểm cho production

- `BLOOMERY_DATABASE_URL` lấy từ kho secret; chạy `bloomery migrate up`
  trước khi khởi động phiên bản mới (`server` từ chối schema cũ).
- Danh tính qua OIDC (`auth.oidc`), không dùng users file; `tokenLogin: false`.
- TLS phía trước server; SCM phải gọi tới được `/hooks/`.
- Khóa `signer` nằm trên đĩa chỉ server đọc được (hoặc plugin dùng HSM).
- Chỉ đặt `pluginTrust.publicKeys` nếu bạn cài plugin bằng resource.
- Runner chạy trên host tách khỏi server, dùng sandbox `docker` hoặc mạnh
  hơn; đặt `sandbox.minIsolation: container` ở chính sách organization.
- Đặt OTLP endpoint trong `telemetry` để có trace.

## Sao lưu

Toàn bộ trạng thái nằm trong PostgreSQL; artifact nằm trong artifact store.

```bash
pg_dump --format=custom --file=bloomery-$(date +%F).dump "$BLOOMERY_DATABASE_URL"
```

Sao lưu bucket artifact (hoặc thư mục `fs`) cùng lịch, và sao lưu riêng file
khóa ký của server (không để chung với bản dump).

Khôi phục vào một database trống:

```bash
createdb bloomery
pg_restore --no-owner --dbname "$BLOOMERY_DATABASE_URL" bloomery-2026-12-11.dump
bloomery migrate status
bloomery audit verify --token "$ADMIN_TOKEN"
```

`audit verify` tính lại chuỗi hash và kiểm các checkpoint đã ký, nên bản
khôi phục bị mất hay bị sửa dòng nào sẽ lộ ra ở mục hỏng đầu tiên. Run tiếp
tục từ chỗ cũ: các wakeup và timer đang chờ của chúng là các dòng trong
database, còn lease mà runner giữ lúc sao lưu sẽ hết hạn và được giao lại.

## Xoay khóa

**Khóa ký của server** (attestation, checkpoint audit). Dừng server, cất
file khóa cũ đi, khởi động với `signer: {plugin: file, config: {path: …,
create: true}}` (hoặc trỏ `path` tới khóa mới). Public key mới được ghi
vào `server_keys`; khóa cũ vẫn ở đó nên bằng chứng và checkpoint ký trước
khi xoay vẫn xác minh được. Giữ file khóa cũ offline cho tới khi chắc chắn.

**Khóa runner.** Credential của runner gắn với khóa Ed25519 của nó. Muốn
xoay: thu hồi runner, xóa `credentialFile` và `keyFile` của nó, tạo join
token mới rồi khởi động lại:

```bash
bloomery runners revoke <runner-id>
bloomery runner-token create --ttl 1h        # → ghi vào joinTokenFile
```

**Master key của gateway, token SCM, secret của webhook.** Chúng chỉ đến từ
biến môi trường có tên trong cấu hình (`masterKeyEnv`, `tokenEnv`,
`webhookSecretEnv`, `secretEnv`). Đổi biến rồi khởi động lại. Model key và
token SCM cấp cho từng task có thời hạn ngắn, không cần xoay.

**Token người dùng.** Với users file: sinh token mới (`bloomery users init
--file new.yaml`, hoặc sửa file) rồi khởi động lại. Với OIDC: thu hồi API
token cá nhân qua `AuthService.RevokeAPIToken`.

## Thu hồi runner

Khi host chạy runner bị xâm nhập hoặc ngừng dùng:

```bash
bloomery runners list
bloomery runners revoke <runner-id>
```

Credential của nó hết hiệu lực ngay. Task nó đang giữ được nhả khi lease
hết hạn và chuyển cho runner khác; kết quả nó cố gửi lên đều bị từ chối.
Bằng chứng nó đã ký trước đó vẫn ghi tên nó, nên có thể tìm các run nó đã
chạm vào bằng `bloomery evidence export`.

## Theo dõi

- `POST /bloomery.v1.HealthService/Check` (Connect, JSON body `{}`) kiểm database.
- `bloomery events deliveries` xem các lần giao sự kiện; `redeliver` gửi lại
  một lần.
- `bloomery inbox list` (với tư cách owner project) xem các run bị chặn vì
  ngân sách.
- `docs/perf.md` có số liệu thông lượng với một PostgreSQL.
