# 普通交易端到端验收

从项目根目录运行。`TestTrade` 通过 `bootstrap.RunAPI` 和 `bootstrap.RunWorker` 在同一测试进程中启动独立服务生命周期。HTTP 请求和签名回调走本机 TCP，消息走 RabbitMQ。支付和退款只使用 MOCK。测试不会访问真实渠道。

## 本机条件

- Go 1.20.4。`configs/test.local.yaml` 必须为 `env: test`，提供本机 MySQL 8.0.12 和本机 RabbitMQ 测试 URL，含既有 AMQP 测试用户。凭据保留在本地忽略文件中。
- MySQL 测试账号须能创建、迁移和删除独立库。`rabbitmqctl status` 须可连接同一本机节点，具备创建、授权和删除临时 vhost 的能力。禁止指向共享业务环境。
- 测试单独启动仅监听回环地址、禁用快照的 Redis，密码和签名密钥每次随机生成。若两个可执行文件都在 PATH 中，可省略下面对应的路径变量。

```powershell
$env:ORDERSYS_TEST_CONFIG = (Resolve-Path configs/test.local.yaml).Path
$env:ORDERSYS_MYSQL_READ_TIMEOUT = '30s'
$env:ORDERSYS_E2E_REDIS_SERVER = 'D:/redis/redis-server.exe'
$env:ORDERSYS_E2E_RABBITMQCTL = 'D:/rabbitMQ/rabbitmq/rabbitmq_server-3.7.15/sbin/rabbitmqctl.bat'
$env:GIN_MODE = 'release'
./scripts/go.ps1 test -tags integration -count=1 -v -run TestTrade ./test/e2e
```

测试使用随机 `ordersys_e2e_` 名称创建 MySQL 库及同名 vhost。结束时先停止 Worker 和 API，再回收临时资源。强杀测试进程会绕过 Go 清理钩子，须按本次运行的确切资源名核查，切勿按前缀批量删除。

## 核查顺序

1. 通过管理员启动用例创建首个管理员。通过公开 HTTP 接口登录、创建并发布商品、重复提交入库调整、注册两名用户和新增地址。请求样例在 [trade.json](../fixtures/trade.json)。
2. 先验证多 SKU 短缺，再并发争抢最后一件并取消胜者订单。核对库存、流水、地址归属与幂等重放。
3. 下单后调价。验证原价快照、支付复用和越权访问。支付进入 UNKNOWN 后停止 Worker，停机期间触发成功，检查待投递记录后重启。
4. 并发申请部分退款，审核通过后再全退余量。重复退款通知不得重复计账。另测主动取消后迟到的成功扣款，检查关单前的库存保护、系统退款及异常收敛。
5. 按渠道交易核对退款总额、Outbox 发布、Inbox 消费、预占记录、库存流水及最终库存。SQL 仅用于隔离环境管理、迁移和读取事实，业务场景不直接改表。

普通 `verify.ps1` 不会运行带 integration 标签的此包。专项并发与竞态命令见 [TRD-008 验收记录](../../docs/validation/TRD-008.md)。

REL-004 的 TestAsyncReliability 复用此环境并启动双 Worker，需允许临时 vhost 的 list_queues。见[故障演练与恢复手册](../../docs/validation/REL-004-runbook.md)。

## SEC-006 秒杀专项

沿用上述环境变量，必须使用隔离测试实例。容量测试会在本机生成 6,150 个测试身份和订单请求，建议独占资源、串行运行。故障测试仅对本次临时 Redis 修改 XACK 命令并执行 SAVE、终止和重启，MySQL 与 RabbitMQ 经测试 TCP 代理模拟断连。命令和结果见 [实测报告](../../docs/validation/SEC-006.md)。

```powershell
./scripts/go.ps1 test -tags integration -count=1 -v -timeout 15m -run '^TestSeckillCapacity$' ./test/e2e
./scripts/go.ps1 test -tags integration -count=1 -v -timeout 15m -run '^TestSeckillFaults$' ./test/e2e
```
