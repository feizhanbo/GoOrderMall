# OrderSys

当前交付 FND-001：独立 API/Worker、配置、JSON 日志、进程健康检查与优雅停止。没有业务接口、数据库或消息队列连接；Worker 尚未注册业务任务。

## 开发基线

- Go **1.20.4**（用户确认保留现有版本），模块 `ordersys`。
- Gin **v1.10.1**、YAML **v3.0.1**；依赖通过 go.mod/go.sum 锁定。
- 日志采用标准库 log + encoding/json；不使用 Go 1.21 才提供的 log/slog。
- 当前不初始化 Git，不修改系统 PATH，不安装数据库或 Docker。
- Go 1.20 已不在官方支持周期内。本阶段验证开发可运行性，不代表生产发布验收；后续依赖需继续核对 Go 下限。

## Windows 快速开始

在项目根目录打开 PowerShell。脚本默认调用 `D:\Go\bin\go.exe`，也可通过进程变量 `ORDERSYS_GO` 指向其他位置的 **同版本** Go。脚本核验版本，并在退出时恢复它设置的进程变量；不会更新系统环境。

```powershell
.\scripts\go.ps1 version
# 此网络环境无法连接官方代理时，显式选择镜像；Go 校验和验证仍启用。
$env:GOPROXY = 'https://goproxy.cn,direct'
.\scripts\go.ps1 mod download
.\scripts\go.ps1 build -o bin/ ./cmd/...
```

构建产物为 `bin/api.exe` 与 `bin/worker.exe`。分别在两个终端运行：

```powershell
# 终端 1
.\bin\api.exe -config configs/example.yaml
# 终端 2
.\bin\worker.exe -config configs/example.yaml
```

第三个终端检查：

```powershell
Invoke-RestMethod http://127.0.0.1:8080/health
Invoke-RestMethod http://127.0.0.1:8080/ready
```

在对应服务终端按 **Ctrl+C**。API 等待在途请求结束，Worker 退出等待；正常退出码为 0。再次运行 API 可使用相同端口。不要把 `Stop-Process` 的强制结束作为优雅停机验证。

也可用 `.\scripts\go.ps1 run ./cmd/api` 做开发启动；运行验收使用构建后二进制，避免把 Go 启动器的退出行为与服务混淆。

依赖和编译缓存位于项目 `.cache/`。脚本默认使用官方代理，`GOPROXY` 显式设置时尊重该值；不修改全局 go env、不关闭 GOSUMDB 校验。

## 配置

优先级为 **内置默认值 < `-config` 指定 YAML < 环境变量**。不指定文件也可以启动；指定文件缺失、未知 YAML 字段、多个 YAML 文档或非法配置会启动失败。显式空环境值不回退默认值。`.env.example` 仅供参考，程序不自动读取 `.env`。

| YAML 字段 | 环境变量 | 默认值 / 约束 |
| --- | --- | --- |
| env | ORDERSYS_ENV | local；仅 local/test/prod |
| http.addr | ORDERSYS_HTTP_ADDR | 127.0.0.1:8080；主机和 1～65535 端口；仅 API 使用 |
| log.level | ORDERSYS_LOG_LEVEL | info；debug/info/warn/error |
| shutdown_timeout | ORDERSYS_SHUTDOWN_TIMEOUT | 10s；正时长 |

HTTP 读头超时 5s、读写各 10s、空闲连接 60s。默认只监听本机；需要外部访问时显式设置监听地址，部署访问控制留后续任务。

配置示例：

```powershell
$env:ORDERSYS_HTTP_ADDR = '127.0.0.1:8081'
.\bin\api.exe
```

配置错误、监听冲突、运行错误、关闭超时返回非零退出码。关闭使用独立的超时 Context，超时则强制关闭连接并报告错误。

## 探针与日志

- `GET /health`：200，`{"status":"ok"}`。
- `GET /ready`：自身初始化完成为 200，`{"status":"ready"}`；停止时变为 503，`{"status":"not_ready"}`，监听关闭后不再响应。
- readiness 仅代表当前 API 进程，不表示数据库、缓存、队列或业务功能就绪。Worker 不监听 HTTP。
- 日志逐行输出 JSON，包含 UTC time、level、service、message。HTTP 日志含方法、匹配路由、状态和耗时；不写请求体、认证头、查询参数或 panic 原始载荷。未匹配路径只记录 `(unmatched)`。

## 验证

```powershell
.\scripts\go.ps1 mod verify
& 'D:\Go\bin\gofmt.exe' -l cmd internal
.\scripts\go.ps1 test ./...
.\scripts\go.ps1 vet ./...
.\scripts\go.ps1 build -o bin/ ./cmd/...
# 可选 Python 3 仅用于实际 Windows 控制台信号验收，不是应用运行依赖。
python .\scripts\smoke_windows.py
```

race 测试需要 C 编译器。本次在被忽略的 `.tools/w64devkit/` 中使用便携 GCC 14.2.0，不修改系统安装。其他开发者可提供兼容的 MinGW GCC，然后执行：

```powershell
.\scripts\test-race.ps1
```

脚本临时设置编译器 PATH、CC、CGO_ENABLED，并运行 `go test -race -ldflags=-linkmode=external ./...`。Go 1.20.4 内部链接器与此 MinGW 版本的 `__ImageBase` 符号不兼容，外部链接模式已验证通过；race 检测仍然启用。退出后恢复进程环境。可用 CC 指定其他编译器完整路径。

便携工具来自 [w64devkit 官方 v2.0.0 发布](https://github.com/skeeto/w64devkit/releases/tag/v2.0.0)，不是 Go 模块依赖。实际结果及完整环境记录见 [FND-001 验收记录](docs/validation/FND-001.md)。

后续执行先阅读 [AGENTS.md](AGENTS.md)、[开发计划](docs/04-开发计划与进度.md) 和相关设计问题。FND-001 完成后仅推荐 FND-002，不自动继续。

## FND-002 公共契约验证

公共类型位于 `internal/shared/contract` 与 `internal/shared/event`，Schema 位于 `api/schemas`、`api/events`。`api/openapi/public.yaml` 已包含 BAS-001 冻结的 S1 业务契约；已实现的用户认证、资料、地址及管理员操作以 x-implemented-task 标记。`api/schemas/bas.json`、`api/examples/` 和 `scripts/check_contracts.py` 提供字段、示例及离线验收；本任务证据见 `docs/validation/BAS-001.md`。模块边界检查包含违规夹具，并由 `go test ./...` 执行。

```powershell
python -m pip install -r scripts/requirements-contracts.txt
.\scripts\go.ps1 test -run TestWireFixtures -v ./internal/shared/event | Out-File -Encoding utf8 .cache/fnd002-wire.txt
# 上一命令必须成功；Schema 检查同时验证真实 Go 序列化结果。
python scripts/check_contracts.py .cache/fnd002-wire.txt
.\scripts\go.ps1 test ./...
.\scripts\go.ps1 vet ./...
.\scripts\test-race.ps1
```

校验离线运行，不访问数据库或 MQ。JSON Schema 校验不是完整 OpenAPI 工具链验证，实际业务路径由对应任务补充。

## 数据库开发基线（ADR-008）

MySQL 最低开发版本为 **8.0.12**。核心行内不变量采用条件更新/本地事务和 INSERT/UPDATE 校验触发器，禁止依赖 CHECK；完整设计及验收见 [数据库设计](<docs/OrderSys 数据库详细设计方案.md>) §20.5、§23.11、§24.0。

连接层、迁移入口及触发器测试已加入；MySQL 8.0.12 / Redis 5.0.14 真实验收已通过，详见 docs/validation/FND-003.md。Redis 原目标 7+ 与本机 5.0.14 的兼容提案、连接认证及工具环境差异见 [决策记录](docs/05-设计问题与决策记录.md) Q25～Q27、ADR-008。

## FND-003 基础设施与迁移

Go 仍为 1.20.4。MySQL 最低开发验收为 8.0.12；Redis 本地兼容基线为 5.0.14，客户端固定 RESP2。示例默认禁用依赖；所有新配置均可用 ORDERSYS_ 前缀环境变量覆盖，键名为配置路径大写下划线（如 MYSQL_MAX_OPEN、MYSQL_CONN_MAX_LIFETIME、REDIS_POOL_SIZE、DEPENDENCY_TIMEOUT）。密码仅通过本地忽略文件或环境变量提供。

```powershell
$env:ORDERSYS_MYSQL_ENABLED='true'
$env:ORDERSYS_MYSQL_ADDR='127.0.0.1:3308'
$env:ORDERSYS_MYSQL_DATABASE='<专属开发库>'
$env:ORDERSYS_MYSQL_USER='<账户>'
# 在本机设置 ORDERSYS_MYSQL_PASSWORD，勿提交凭据。
$env:ORDERSYS_REDIS_ENABLED='true'
$env:ORDERSYS_REDIS_ADDR='127.0.0.1:6379'
.\scripts\go.ps1 run ./cmd/api -config configs/example.yaml
.\scripts\go.ps1 run ./cmd/worker -config configs/example.yaml
.\scripts\go.ps1 run ./cmd/migrate -config configs/example.yaml -dir migrations status
```

迁移 up/down/status/version 由单一执行者运行；status/version 会初始化 Goose 元数据表，不能用作纯只读认证预检。正式目录当前无业务迁移；fixture 只在临时创建的专属测试库运行。迁移失败会指出检查 schema 和 goose_db_version，MySQL DDL 不承诺整体回滚。客户端只注册 MySQL，go mod tidy 下载的其他驱动属于依赖模块测试，不代表引入其他数据库运行时。

`/health` 只表示进程存活；`/ready` 在统一超时预算内 PING 已启用依赖，失败为 503、恢复为 200；响应仍只含 status。API/Worker 在启动时核实版本和连通性，关闭时释放连接，不自动执行迁移。

```powershell
.\scripts\verify.ps1                  # 工程检查；不表示完整验收
# 独立集成测试不需要启用应用开关，但需要显式提供测试账号。
$env:ORDERSYS_MYSQL_ENABLED='false'
$env:ORDERSYS_REDIS_ENABLED='false'
$env:ORDERSYS_MYSQL_USER='<测试账户>'
.\scripts\verify.ps1 -Integration
```

集成测试使用运行时随机 ordersys_fnd003_* 普通数据库，账户需要 CREATE/DROP DATABASE、表/触发器/读写及元数据访问权限。仅清理本次成功创建的数据库；失败日志列出名称便于人工核对。Redis 键具有本次运行前缀与 TTL，不执行 FLUSH。故障注入使用测试 TCP 转发器，不停止原服务。显式集成测试缺少身份或认证失败直接失败，不跳过。

Compose 配置位于 deployments/docker-compose.yml，需设置 ORDERSYS_TEST_MYSQL_ROOT_PASSWORD，项目名建议 ordersys-fnd003；端口 13308/16379。可运行 docker compose -p ordersys-fnd003 -f deployments/docker-compose.yml up -d；停止用 down，只有确认删除该项目测试数据时才加 -v。本轮未安装或运行 Docker。工作流 verify.yml 使用相同 MySQL/Redis 镜像版本；CI 密码仅为一次性容器凭据，不是本机密码。未初始化 Git或触发远程 CI。


MySQL 本机默认引擎可能为 MyISAM；项目连接使用会话级 InnoDB/UTC/严格模式，测试与正式迁移应显式写 ENGINE=InnoDB，不修改服务器全局默认值。


### FND-004 本地集成配置

本地凭据保存在被忽略的 `configs/test.local.yaml`，不要提交或复制到示例/日志。测试配置路径显式指定（环境变量仍可覆盖字段）：

```powershell
$env:ORDERSYS_TEST_CONFIG = Join-Path (Get-Location) 'configs/test.local.yaml'
./scripts/verify.ps1 -Integration
```

集成测试只创建随机命名的独立数据库并清理，不使用配置中的业务数据库。事务绑定存储必须使用项目 MySQL 连接器（保持 clientFoundRows=false），重复键无变化 UPDATE 的 RowsAffected=0 用于识别既有记录。调用者负责整笔本地事务：任何错误必须回滚；收到提交错误先查询稳定业务键，不假定提交失败。Inbox 回调必须使用同一个事务且不做网络 I/O；平台不自行提交或 ACK。


### FND-005 消息运行与测试

本地配置已含独立 RabbitMQ 测试 vhost URL（默认不启用 Worker Relay）。`ORDERSYS_RABBITMQ_URL` 可覆盖 URL。Compose 需要 `ORDERSYS_TEST_RABBITMQ_PASSWORD`，RabbitMQ AMQP 映射到本机 15672；这是 AMQP 端口，不是管理网页。镜像与本地兼容基线为 RabbitMQ 3.7.15-management，未运行 Docker/远程 Actions。

启用 Relay 时，在本地 YAML 设置 mysql.enabled=true 并指定已迁移的数据库；rabbitmq.enabled=true、exchange 和运行参数参考 example.yaml。必须先由模块显式声明队列绑定；不可路由消息会保留重试，最终 DEAD。不要直接修改业务事实来重试。Worker 启动不创建业务订阅；未来模块将事务 handler 接到 Client.ConsumeOne，循环必须退避并响应 context。handler 返回 nil 表示已提交；失败不 ACK、保留消息供恢复，平台不代替模块事务管理。

单次会话独占连接，偏重明确失败边界；当前无吞吐目标或生产容量声明。默认批量 1；更大批量剩余事件租约过期后会重领，旧执行者无法回写。日志包含 event_id/trace_id 和状态，不含 broker URL 或 payload。


### FND-006 持久任务

先运行正式迁移（00002 新建 worker_tasks），再显式启用 tasks.enabled；必须启用 MySQL。任务执行与 RabbitMQ Relay 独立开关。通过 bootstrap.RunWorkerWithTasks 在入口装配模块应用 handler；注册项可覆盖类型并发和执行超时，默认取 tasks 配置。生产入口当前没有业务 handler，不会创建示例任务；未注册类型保留并记录诊断。

入队使用 tasks.Bind(tx, timeout).Enqueue，与调用模块事务同提交；事务错误必须回滚。调用者明确提供稳定 task_no、带作用域的精确 task_key、task_type、biz_key、payload、next_run_at 和 max_attempts。重复键同内容返回原任务；更改重试次数/调度时间不会覆盖原记录。JSON 规范化忽略空白和对象顺序，保留数组顺序与数字文本精度（如 1 与 1.0 的文本仍不同）。任务号沿用数据库原排序规则，任务键按 UTF-8 字节精确比较。

handler 必须响应 context，通过模块公开应用接口执行业务，不接收平台事务；返回 nil 表示本次应用操作已完成。Retryable(error) 显式申请重试，Permanent(error) 或未分类错误终止失败；超时可重试，panic 终止失败。平台只保存固定错误分类，不保存原始错误或 payload。外部未知结果先按稳定业务键查询，由业务模块决定恢复动作；任务 FAILED 不代表业务失败，也不触发资源释放。

每次领取增加 attempts，包括崩溃；续租/回写用 owner/version/有效期保护。停机停止领取、按 shutdown_timeout 等待在途；超时取消 handler 并保留未完成租约，退出返回错误。Go 无法强制杀死忽略 context 的 handler，因此该类型槽不会被重复释放以无限启动新 handler，且业务唯一约束仍是最终防重复保障。

00002 Down 删除任务事实，仅限独立测试库；共享环境先备份并优先向前修复。无自动清理、人工重置或管理 HTTP，运维入口留 REL-001。


### BAS-007 最小风控

`internal/modules/risk/api` 是业务公开接口；入口通过 `risk.New` 注入 DB、Redis、摘要密钥、稳定命名空间（如 `ordersys:risk:`）、超时和日志器。正式认证路由留 BAS-002，本模块不会自动给探针或全站挂认证限流。必须同时检查 Decision 和 error；只有 error=nil 且 Allowed 才能继续。

先执行 00003 风控迁移，再构造服务；数据库必须有三个已冻结规则，配置不合法不启动服务实例。Redis 客户端必须关闭自动重试。设置 `ORDERSYS_RISK_HASH_KEY`（至少 32 字节随机密钥）或本地忽略 YAML 的 `risk.hash_key`；示例不含默认密钥。多实例必须使用相同密钥和命名空间，在线更换密钥/前缀会重置额度，不允许用普通滚动发布更换，须单独制定迁移方案。密钥不得写入日志或提交仓库。

`http.trusted_proxies` 是显式 CIDR 数组，默认空；环境变量 `ORDERSYS_HTTP_TRUSTED_PROXIES` 使用逗号分隔，显式空值清空列表。认证 Handler 应使用 `platform/clientip.Resolver`，不能将任意头部或客户端 user/device 字段直接传给 risk。业务 I/O 不放在调用方 DB 事务内。黑名单/规则的管理写接口和权限审计属于后续管理任务，当前不提供无鉴权管理入口。

真实风控测试：设置 `ORDERSYS_TEST_CONFIG` 指向本地测试 YAML，然后执行 `./scripts/go.ps1 test -tags integration -count=1 -v ./test/integration -run '^TestRisk'`。测试创建随机独立库和 Redis 前缀，不使用 FLUSHDB，不停止共享服务；完整验证仍使用 `./scripts/verify.ps1 -Integration`。

BAS-007 验收证据见 [最小风控验收](docs/validation/BAS-007.md)。


### BAS-002 用户认证和资料

发布当前用户服务前须在目标库按顺序迁移至 00006_user_address.sql。启用认证需配置 `auth.enabled: true`、`mysql.enabled: true`、`redis.enabled: true`；设置不同的 `auth.signing_key` 与 `risk.hash_key`（各至少 32 字节随机密钥），不能使用示例默认值。环境覆盖为 `ORDERSYS_AUTH_ENABLED`、`ORDERSYS_AUTH_SIGNING_KEY`、`ORDERSYS_AUTH_TIMEOUT`；默认 auth.timeout=5s，auth.enabled=false。缺少表、规则或必需依赖时启动失败，不会自动迁移。Worker 不注册认证路由。

开启后提供 `/api/v1/auth/register|login|refresh|logout` 及 GET/PATCH `/api/v1/users/me`。注册只返回资料；登录返回 Access/Refresh，客户端需串行刷新，旧 Refresh 重用会撤销该会话。退出只撤销当前会话。资料仅支持 nickname/avatar_url，NULL 清空。

Access 只允许 HS256 和用户身份域，每次使用查询 MySQL 会话与账户状态；MySQL 不可用返回 503。注册/登录/刷新依赖真实 risk 服务，Redis 故障不签发新会话。部署 HTTPS 在入口终止；可信代理按既有配置显式声明。勿日志打印 Authorization、密码或 Token。密钥轮换和管理员账户状态操作另行接入，不能通过裸 SQL 操作绕过会话撤销及未来审计。

验证：`scripts/verify.ps1 -Integration` 运行用户真实集成测试并校验七个实际 HTTP 响应；临时 Token 输出仅在忽略的 `.cache`，不提交。下一任务按 04 排序，不在本轮自动推进。

BAS-002 验收证据见 [用户认证和资料验收](docs/validation/BAS-002.md)。

### BAS-004 管理员与可靠审计

先应用 00005 管理员/RBAC/审计迁移，再显式启用 admin.enabled，并配置独立至少 32 字节 admin.signing_key（不同于 auth.signing_key 与 risk.hash_key）、MySQL 和 Redis。admin.timeout 默认 5s。支持 ORDERSYS_ADMIN_ENABLED、ORDERSYS_ADMIN_SIGNING_KEY、ORDERSYS_ADMIN_TIMEOUT。启用后提供三个管理员认证操作和 audit.read 保护的审计查询；不提供注册或权限编辑 HTTP。

Worker 设置 audit.consumer_enabled=true（或 ORDERSYS_AUDIT_CONSUMER_ENABLED）并启用 MySQL/RabbitMQ；audit.queue 默认 ordersys.audit.operation.v1，绑定现有 exchange 的 audit.operation.recorded.v1。消费者与 Relay 各自循环，失败退避且不 ACK；审计查询最终一致。队列名不得随意变更，不能将两套独立数据库的消费者接入同一队列。

构建后的 admin 命令：`admin -config configs/test.local.yaml -operation bootstrap -account operator_name`。后续使用 create（-account/-roles）、roles-set（-target-id/-roles）、status-set（-target-id/-status）。角色为 SUPER_ADMIN、PRODUCT_OPERATOR、AUDITOR 的非空集合，状态 NORMAL/DISABLED/LOCKED。密码和管理员 Access Token 通过交互隐藏输入，新密码需确认；重定向输入被拒绝，不支持命令行凭据。正式环境使用受限本地配置，不复用测试凭据；命令成功输出 admin_id/request_id。结果未知时先核对账户与审计，不盲目重试创建。

完整验证使用 scripts/verify.ps1 -Integration；新增实际管理员 HTTP/审计事件 Schema 检查。临时凭据响应仅写忽略的 .cache 供本地验证，不输出到日志。

BAS-004 实测证据见 [管理员与可靠审计验收](docs/validation/BAS-004.md)。

### BAS-003 收货地址

先按顺序应用迁移至 00006，再启动启用了 `auth.enabled` 的 API。缺少地址表将导致用户服务启动检查失败。回退应用时保留地址表，Down 删除全部地址，只用于独立测试库。

使用用户 Bearer 令牌访问 `/api/v1/users/me/addresses`。GET 列出有效地址，POST 新增。对 `/{address_id}` 使用 GET、PATCH、DELETE，使用 PUT `/{address_id}/default` 设默认。首条自动默认，最多 20 条。删除默认后不会自动选择其他地址。PATCH 可用 is_default=false 取消默认、postal_code=null 清空邮编。列表默认优先，再按创建时间及 ID 倒序。POST 结果未知时先查列表，避免盲重试。

其他模块通过 user/api 的 GetAddressSnapshot 传入已认证用户 ID 和明确的地址 ID，获得独立收货快照。不得记录完整地址、姓名或电话。执行 `./scripts/verify.ps1 -Integration` 可同时检查真实地址响应契约。

[BAS-003 地址验收记录](docs/validation/BAS-003.md)

### BAS-005 商品维护、查询与缓存

1. 由迁移入口按顺序升级到 `00007_product.sql`，API 和 Worker 不自动建表。
2. API 启用 `product.enabled: true` 或 `ORDERSYS_PRODUCT_ENABLED=true`，要求 MySQL 和 Redis 已配置并可连接。默认关闭。公开查询使用 `/api/v1/categories`、`/api/v1/products` 和详情路由。
3. 管理路由同时要求 `admin.enabled` 及既有管理员依赖。管理操作使用商品读写权限，写入必须提供不含敏感信息的 reason。没有管理员服务时不注册管理路由。
4. Worker 同时启用 `product.enabled`、`tasks.enabled`、`rabbitmq.enabled` 和 `audit.consumer_enabled`，与 API 使用相同数据库及 Redis 实例和逻辑库。先确认审计队列已绑定，再接入管理流量。沿用现有 Relay 和审计消费配置。
5. 商品详情静态缓存使用 `ordersys:product:detail:{id}:v{version}`，TTL 为 10 分钟。应用运行期间缓存读取失败会回源。价格、可售性和内部快照依赖 MySQL。失效任务按既有退避重试，最多 10 次。排障时按事件编号查同号 worker_tasks 和审计 Outbox，旧版本不可被新请求命中。

验证使用 `./scripts/verify.ps1 -Integration`，需要隔离的 MySQL 8.0.12 测试环境、Redis 和 RabbitMQ。[BAS-005 验收记录](docs/validation/BAS-005.md)

### BAS-006 购物车

在 API 启动前按顺序应用至 `00008_cart.sql`。在既有用户、商品配置上启用 `cart.enabled: true` 或 `ORDERSYS_CART_ENABLED=true`。默认关闭。启用时需同时开启 auth 和 product，并配置其 MySQL、Redis、签名与风控依赖。缺少任一服务或购物车表会阻止启动。购物车无需新增 Worker、队列或业务事件。

登录用户使用 `GET /api/v1/cart`，通过 `POST /api/v1/cart/items` 提交字符串 sku_id 与整数 quantity。再次提交会累加数量，未知结果先查车。通过 `PATCH /api/v1/cart/items/{item_id}` 设置 quantity 或 selected，通过 DELETE 同路径删除。价格和可售性从商品服务批量取得。商品变更与购物车提交之间无跨模块事务。下架项可改勾选或删除，无库存或价格承诺。

完整回归使用 `./scripts/verify.ps1 -Integration`。专项验收 `./scripts/go.ps1 test -tags integration -count=1 -v -run TestCart ./test/integration` 包含独立构建的 API 子进程、回环 HTTP 和重启验证。需要隔离测试 MySQL、Redis 和项目配置，完整回归还需 RabbitMQ。详见 [BAS-006 与 S1 验收](docs/validation/BAS-006.md)。

### TRD-002 普通库存

先备份并迁移至 00009，管理服务及 CLI 启动会检查新增权限。API 和 Worker 默认关闭库存，通过 inventory.enabled 或 ORDERSYS_INVENTORY_ENABLED=true 同步开启。API 需要启用 admin。Worker 启用 MySQL、RabbitMQ 和 audit.consumer_enabled，审计队列须独立。先启动 Worker 再开放写入。释放事实保留在 ordersys.inventory.reservation.released.v1，订单消费尚未接入，关注队列积压。

通过 POST /admin/api/v1/inventory/adjustments 初始化或调整，GET 同前缀的 stocks 和 reservations 查询。请求及错误见 [交易契约](api/openapi/trade.yaml)。预占、确认和释放仅通过内部 Go API 调用。

### TRD-003 普通订单

应用至 00010 后，在 API 和 Worker 同步设置 order.enabled 或 ORDERSYS_ORDER_ENABLED=true。默认关闭。API 需要启用 auth、product、cart、admin、inventory 和相应风控依赖。Worker 需要启用 inventory、tasks、审计消费及 MySQL、RabbitMQ。先启动 Worker 绑定 ordersys.order.created.v1，再开放 API。尚无下游消费者，需关注队列积压及失败任务。

使用用户令牌 POST /api/v1/cart/checkout-preview，携带报价和 UUID Idempotency-Key POST /api/v1/orders。202 表示处理中，按原订单号 GET /api/v1/orders/{order_no}/status 查证。只开放普通创建与查询。详见[交易契约](api/openapi/trade.yaml)。

### TRD-004 支付与 MOCK

本地或测试环境先应用 00011，再在 API、Worker 的 TRD-003 配置上显式开启 payment.mock_enabled 或 ORDERSYS_PAYMENT_MOCK_ENABLED=true。默认关闭，prod 误启用拒绝启动。先启动 Worker 绑定支付成功队列并开启查证，再启动 API。控制操作仅 SUPER_ADMIN 可用，口令、令牌与支付参数不得写日志。

用户 POST /api/v1/orders/{order_no}/payments 携带 UUID Idempotency-Key，正文为 `{"channel":"MOCK","payment_method":"TEST"}`。GET 同路径查列表，GET /api/v1/payments/{payment_no} 查本人支付。超级管理员 POST /admin/api/v1/mock/payments/{payment_no}/trigger 带独立 UUID 键及 `{"scenario":"SUCCESS","reason":"本地联调"}`。未知时按原号查询。模拟支付成功只验证至支付事实与 Outbox，后续订单消费尚未启用。

### TRD-005 MOCK 支付回调

先迁移至 00012。沿用 TRD-004 的开关。API 和 Worker 均配置 ORDERSYS_PAYMENT_CALLBACK_KEY（至少 32 字节，独立于用户、管理员及风控密钥）和 ORDERSYS_PAYMENT_CALLBACK_URL（Worker 可达的 API 源地址，例如 http://127.0.0.1:8080，不含路径）。仅允许 local/test，密钥从本地私有配置注入，不提交到仓库。

先启动 Worker 绑定两个队列，再启动 API。触发 MOCK 成功后，Worker 自动发送签名 HTTP 通知。查询支付单及订单状态，核对订单已支付和原库存预占已确认。投递失败检查 payment_mock_delivery；异常扣款检查 order_payment_review。关单、退款和真实渠道另行验收。

### TRD-006 取消、超时与恢复

先按 [迁移说明](migrations/README.md) 升级到 00013。复用订单、任务及支付配置，API 和 Worker 连接同一业务环境。Worker 绑定 ordersys.order.close.requested.v1 和 ordersys.order.closed.v1，后者暂留供后续订阅，需监控积压。

本人 POST /api/v1/orders/{order_no}/cancel 带 UUID Idempotency-Key。202 后查询订单状态。SUPER_ADMIN 可通过 GET /admin/api/v1/orders/{order_no}/exceptions 查看异常与退款号。UNKNOWN 按原支付号查证，禁止手工释放。排查 order.close、release_phase、预占流水和 OPEN 异常。SYSTEM 单登记为 PENDING，实际退款执行和结果回写留至 TRD-007。

### TRD-007 模拟退款

先按 [迁移说明](migrations/README.md) 升级至 00014。沿用 TRD-005 的 local/test 显式 MOCK 开关、回调密钥和 API 源地址。先启动 Worker 绑定 ordersys.refund.succeeded.v1，再启动 API。订单退款申请、管理审核和模拟渠道操作见 [交易 OpenAPI](api/openapi/trade.yaml)。

用户携带 UUID Idempotency-Key，POST /api/v1/orders/{order_no}/refunds，整单示例 `{"refund_type":"FULL","reason":"申请退清余款"}`。SUPER_ADMIN 在 /admin/api/v1/refunds 查询，按单号 approve 或 reject。审核通过后等待 Worker 登记尝试，再 POST /admin/api/v1/mock/refunds/{refund_no}/trigger，示例 `{"scenario":"SUCCESS","reason":"本地验收"}`。模拟渠道默认等待显式触发。用户 GET /api/v1/refunds/{refund_no} 查看进度。

排障按原退款号核对 payment_refund、refund_attempt、order_refund、order_refund_receipt 与 payment_refund_delivery。关注 manual_at、CONFLICT、积压和投递失败。UNKNOWN 不换号重退，系统退款仅可在查证并排除故障后经受控 retry。
