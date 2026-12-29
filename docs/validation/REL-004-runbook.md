# REL-004 异步故障演练与恢复手册

## 演练环境

在项目根目录按[本机条件](../../test/e2e/README.md)检查测试配置、Go、MySQL、Redis 和 RabbitMQ。只使用本机测试账号和隔离资源，凭据留在忽略配置中。命令见[验收记录](REL-004.md)。一次只跑一组，记录开始时间、异常编号、恢复耗时和遗留项。计时用于定位，不作为生产 SLA。

- [消费中断](../../test/integration/crash_test.go)使用随机测试库、临时交换机和队列。父进程启动同一测试二进制，子进程收到消息后分别在开启事务前、写完 Inbox 和业务效果但提交前、提交后 ACK 前直接退出。只阻断测试 TCP 代理，确认写入失败仍可重投，再恢复代理。前两种退出应无业务效果，第三种应已有一条。每轮结束时同一事件的效果计数必须是 1。
- [双 Worker](../../test/e2e/reliability_test.go)独占同名临时数据库和 vhost，启动回环 Redis、API 和两个 Worker 实例。支付未知时停两名 Worker，触发 MOCK 成功后恢复。等两笔交易退款结清，停消费者并按退款、订单、支付顺序逆序重发原消息各两遍。用 rabbitmqctl list_queues 的 messages 核实 6、2、4 条积压，再启动双 Worker。三队列须全部清空且不新增消费失败任务，重复核对账目。
- 测试正常退出由清理钩子释放资源。若进程被强制结束，依据本次日志及资源归属核实临时库、vhost 和 Redis 进程。只回收已确认属于该次运行的资源，禁止按前缀批量删除、清空共享队列或停共享服务。

## 发现与处置

1. 按原业务号和 trace_id 关联 Worker 日志。关注 payment chain retry、outbox relay iteration failed、long-running order、inspection deferred 和 statement check deferred。先排除数据库、消息连接、路由绑定及 Worker 离线。恢复依赖后观察租约自然过期和原任务重新领取，不清零尝试次数。
2. 使用平台库只读账号执行 [告警查询](REL-004-alerts.sql)。每行代表一项需跟进的异常，以 alert_key 去重，查询出错单独报告，不能视为空结果。查询只覆盖平台失败和巡检跟进，资金查证另见[对账记录](REL-002.md)。本地验收直接运行查询，未部署外部通知服务。
3. 仅超级管理员使用下表入口。管理写入附处理原因和 Idempotency-Key，超时使用原键和相同内容查询或重放。保留审计及处理记录，禁止直接修历史账、强制改状态或重新生成事件编号。

| 告警 | 定位和处理 | 复核 |
| --- | --- | --- |
| T 开头 FAILED 或 O 开头 DEAD | GET /admin/api/v1/tasks/{task_no}，保留前缀。按 next_action 排查，只有临时错误耗尽且根因已消除才 POST 同路径下的 /retry | 仅额外一次。检查任务成功、Outbox 已发布和对应 Inbox 已处理。永久错误保持隔离，记录责任人 |
| I 开头 OPEN 或 RECHECK | 去掉 I 后 GET /admin/api/v1/inspections/{issue_id}。按责任模块和证据核对，OPEN 时 POST 同路径下的 /recheck | 受理不等于解决。RECHECK 继续跟进，仍有差异回 OPEN，仅一致后 RESOLVED |
| 支付或退款 UNKNOWN、账单冲突 | 按原支付或退款号主动查证，核实渠道事实及本地事件。冲突转人工，系统退款重试耗尽按原有授权流程处理 | 未知不释放库存、不重复扣款。核对有效交易、可退额度、异常退款和库存变动 |

恢复时同时复查已受理的重试详情、队列 ready 与 unacknowledged、库存预占及流水、订单实收与各笔成功退款。告警查询中暂时消失的重试可能仍在执行。若未收敛，交接业务号、告警键、最近错误、已用次数、下次检查时间和责任模块，保留现场。
