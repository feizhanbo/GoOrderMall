# SEC-006 性能整改与复验 · 2026-12-28

[首轮验收与环境](SEC-006.md)保留。单机 i5-10210U，8 逻辑处理器，约 15.8 GiB RAM，SSD。Go 1.20.4，MySQL 8.0.12，Redis 5.0.14，RabbitMQ 3.7.15。仍使用 1 API、2 Worker，6,150 个独立用户各抢 1 件，32 个回环源地址，25 和 50 请求/秒预热各 2 秒，目标档每秒 100 请求持续 60 秒。P95 不高于 500 毫秒，正常 5xx 不超过 0.1%，停流后 60 秒内处理完成，故障恢复不超过 5 分钟。包括超时、传输失败在内的所有样本均纳入延迟统计。无请求豁免或自动降低发压速度。

## 定位与迭代记录

3308 的 InnoDB 缓冲池为 64 MiB，innodb_flush_log_at_trx_commit 和 sync_binlog 均为 1。通过 performance_schema 对本次随机隔离库采样，未清空全局统计。单次样本用于定位，不代表时段平均。

- 第一轮改为共享读取活动和场次，按请求及用户独立锁定，批量读取 Streams、有限并行消费。Outbox 合并领取更新，复用单轮发布连接。25、50 两档 P95 为 263、286 毫秒。
- 第二轮增加 00024 任务类型索引、调整领取隔离级别和并发、合并场次及 SKU 读取。峰值期间一次快照看到 19 个场次共享锁等待和 8 个普通库存排他锁等待。不能把性能变化归咎于单一参数。
- 第三轮开放场次只读巡检，单次请求查询不再显式开事务，减少数据库协议往返。一次现场采样的两个 COMMIT 平均耗时约 1,047 毫秒。非独占环境，观测过整机 CPU 100% 和不足 1 GiB 可用物理内存。

| 版本 | 目标档 HTTP 202 / 200 | 503 | 超时 / 其他传输错误 | P95 秒 | 停流 60 秒累计建单 | 退出码 |
|---|---:|---:|---:|---:|---:|---:|
| 整改一 | 1508 / 22 | 4312 | 134 / 24 | 9.270 | 1706 | 1 |
| 整改二 | 685 / 11 | 4788 | 395 / 121 | 15.002 | 1046 | 1 |
| 整改三 | 3329 / 23 | 2525 | 66 / 57 | 8.771 | 1596 | 1 |
| 独立实例对照 | 4092 / 17 | 1875 | 12 / 4 | 6.685 | 1929 | 1 |
| 整改四 | 3574 / 24 | 2362 | 22 / 18 | 7.616 | 1404 | 1 |

- 独立实例对照使用第三轮代码，临时启动同机 MySQL 8.0.12，InnoDB 实际缓冲 256 MiB、normal 刷盘方式、开启二进制日志，两项刷盘参数仍为 1。测试结束已正常关闭。原 3308 未改配置。对照只反映环境差异，未用于代替原实例验收。
- 第四轮回到 3308，普通消息每 16 个已确认结果合并回写，仍按行核对持有者、领取版本及租约。最终测试配置每实例 MySQL 最大和空闲连接均为 24，任务轮询 1 秒、默认并发 1，RabbitMQ 轮询 500 毫秒、批量 96。目标档 503 占 39.37%。累计含预热 3,724 个 HTTP 202，停流 60 秒时 1,404 已建单、2,302 已受理、18 处理中，未发现缺失。再观察约 90 秒时已建单 3,187、已受理 526、处理中 11。最后一次读取全部请求为 PREPARED 475、ACCEPTED 567、PROCESSING 11、ORDER_CREATED 3,234、REJECTED 8。没有观察到 FAILED 或 COMPENSATED，尚未获得最终一致性证明。其他回归测试的编译在目标档响应完成后启动，可能影响清积压数据。

## 代码及边界

- 准入仍由 MySQL 持久化 PREPARED 与恢复任务，确认受理和持久限购保持同事务。共享读锁隔离发布、停用和重建，用户配额及订单写入的原锁与条件更新保留。巡检对未暂停且开放的场次只读检查，异常时进入原加锁复核流程。
- 消费者每 80 毫秒轮询，单次最多 24 条新消息及 8 条重领消息，每 Worker 最多 5 条同时处理。独立租约、订单幂等、逐条提交后 ACK。未改库存锁顺序或交易政策。
- 开启秒杀准入时使用 go-sql-driver/mysql 的 utf8mb4 标量参数插值。含二进制写参数继续走原生预处理，避免 JSON 被发送为 binary。单次查询不再开启单独的读事务。
- 公共任务与 Outbox 领取采用 READ COMMITTED，保留 SKIP LOCKED、稳定键、过期回收及持有者校验。新任务直接读取插入 ID，冲突仍重新读取和核对摘要。迁移 00024 为任务类型、状态、执行时间及锁过期时间增加组合索引。
- 同批事件共享串行 AMQP 通道，逐条强制路由和确认，失败即弃用该通道。已获确认但尚未写回的消息在进程中断时仍可能重投，由消费端幂等处理。手动重试、永久错误和发布结果不明确仍逐条处理。没有新增 API、事件或业务状态。

## 验证命令

使用 [本机测试配置](../../test/e2e/README.md)，以下命令在项目根目录运行。

```powershell
./scripts/go.ps1 test -tags integration -count=1 -v -timeout 15m -run '^TestSeckillCapacity$' ./test/e2e
./scripts/go.ps1 test -tags integration -count=1 -v -timeout 25m -run '^(TestTask.*|TestRelay.*|TestRabbitMQ.*|TestS0DurableTaskMessageChain|TestSeckill.*|TestActivity|TestAdmission|TestQuota|TestSessionRecovery)$' ./test/integration
$env:CC=(Resolve-Path .tools/w64devkit/bin/gcc.exe).Path;$env:PATH=(Split-Path $env:CC)+';'+$env:PATH;$env:CGO_ENABLED='1';./scripts/go.ps1 test -race -ldflags=-linkmode=external -tags integration -count=1 -v -timeout 15m -run '^TestSeckillFaults$' ./test/e2e
./scripts/go.ps1 vet -tags integration ./test/integration ./test/e2e
./scripts/verify.ps1
git -c core.safecrlf=false diff --check
```

21 项带标签集成测试退出 0（562.560 秒），覆盖 00024 空库迁移与回退重放、任务并发/幂等/租约、RabbitMQ 发布确认超时和 Nack、批量写回中的过期令牌、JSON 与二进制参数、活动、准入、库存配额、并发建单、重放和 Redis 重建。带标签 vet、项目统一验证（含 gofmt、依赖、单元、构建、契约和 race）均退出 0。未运行全量带标签集成、Docker 和远程 CI。现场日志位于本机 .cache/sec006-remedy1.log 至 remedy4.log、sec006-compare.log、sec006-reg7.log、sec006-vet7.log 和 sec006-verify7.log。

故障专项 race 在并行回归和统一验证期间分别出现 API 启动超时、管理员初始化超时，均退出 1。其他测试结束后，使用相同代码与超时参数单独执行，退出 0，173.742 秒（.cache/sec006-race7serial.log）。RDB Pending 接管 29.126 秒，Redis 全失后重建及新建订单 3.479 秒，MySQL 恢复后建单 31.086 秒，MQ 恢复后补发 5.184 秒。git diff --check 通过。

## 结论与恢复入口

SEC-006 仍未达到 B17，S4 暂不放行。目标档 HTTP P95、5xx 与停流后清理均未通过。正常负载尚不能证明所有 202 达到终态，订单、配额和消息最终一致性也未完成全量核验。不能将容量差距全部归因于同机其他进程。独立对照实例已正常关闭并清理。下一步仍在 SEC-006，使用空闲机器和同一测试脚本复测，分别计量准入两次提交、库存热点行等待、订单本地事务和 Outbox 逐条确认耗时，按分段实测继续优化。不降低负载、不延后验收窗口，不在容量未达标时进入积分阶段。
