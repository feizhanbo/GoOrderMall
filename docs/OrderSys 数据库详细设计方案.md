# OrderSys 数据库详细设计方案

**文档版本：** V1.0\
**项目名称：** OrderSys\
**数据库：** MySQL 8.0.12+\
**存储引擎：** InnoDB\
**字符集：** utf8mb4\
**架构模式：** 单库 + 表前缀隔离 + 模块独立数据归属\
**适用技术栈：** Go + Gin + sqlx + MySQL

------------------------------------------------------------------------

## 1. 数据库设计概述

### 1.1 设计目标

数据库需要支撑普通商城交易、秒杀高并发、库存预占、支付闭环、积分账户、消费等级、积分抽奖，以及跨模块异步事件和补偿任务。

设计重点：

1.  每张业务表具有唯一模块归属。
2.  核心业务数据通过本地事务保证一致性。
3.  跨模块通过业务 ID、公开 API 和事件协作，不共享写事务。
4.  订单、支付、库存、积分和抽奖关键数据保留历史记录。
5.  通过唯一索引、幂等键和条件更新控制并发。
6.  通过 Outbox、Inbox 和任务表实现可靠异步处理。
7.  初期不分库分表，预留归档和演进空间。

### 1.2 数据库架构

采用一个 MySQL 数据库 `ordersys`，按模块使用表前缀隔离。

  模块         表前缀
  ------------ -----------------------------------------------
  用户         `user_`
  商品         `product_`
  购物车       `cart_`
  库存         `inventory_`
  订单         `order_`
  支付         `payment_`
  秒杀         `seckill_`
  积分         `point_`
  等级         `level_`
  抽奖         `lottery_`
  风控         `risk_`
  通知         `notify_`
  审计与配置   `audit_`、`config_`
  基础设施     `outbox_`、`inbox_`、`idempotent_`、`worker_`

### 1.3 数据归属原则

-   每张业务表只能由一个模块维护。
-   模块 DAO/Repository 只访问本模块表。
-   禁止跨模块直接读写表、跨模块 JOIN 和共享写事务。
-   跨模块关联使用业务 ID 或业务编号，不建立跨模块外键。
-   模块内业务数据与 Outbox 事件在同一个本地事务提交。
-   关键流水只新增，不修改、不删除。
-   报表和跨模块统计后续使用只读查询模型或数仓，不破坏业务模块边界。

------------------------------------------------------------------------

## 2. 数据库通用规范

### 2.1 命名规范

  对象       规范                  示例
  ---------- --------------------- -------------------
  表名       模块前缀 + 业务名称   `order_main`
  主键       `id`                  `id`
  业务编号   业务语义 + `_no`      `order_no`
  外部 ID    业务名称 + `_id`      `user_id`
  状态       `status`              `status`
  创建时间   `created_at`          `created_at`
  更新时间   `updated_at`          `updated_at`
  删除时间   `deleted_at`          `deleted_at`
  唯一索引   `uk_字段`             `uk_order_no`
  普通索引   `idx_字段`            `idx_user_status`

### 2.2 主键与业务编号

-   数据库主键统一采用 `BIGINT UNSIGNED AUTO_INCREMENT`。
-   业务编号与数据库主键分离，例如 `ORD...`、`PAY...`、`RSV...`。
-   业务编号由应用层生成，数据库通过 UNIQUE 约束保证唯一。
-   消息事件使用独立 UUID 作为 `event_id`。
-   不使用订单号、支付号等业务编号替代数据库主键。

### 2.3 时间规范

-   时间统一使用 UTC 存储。
-   字段统一使用 `DATETIME(3)`，精确到毫秒。
-   Go 数据库连接统一使用 UTC。
-   展示层按用户或业务时区转换。
-   活动开始、结束、支付截止、开奖和公布时间必须显式保存。

### 2.4 金额规范

金额使用整数分，MySQL 字段使用 `BIGINT UNSIGNED`。

  金额         存储值
  ---------- --------
  1 元            100
  10.50 元       1050
  100 元        10000

禁止使用 FLOAT 或 DOUBLE 保存金额。多币种场景同时保存 `currency_code`。

### 2.5 积分规范

-   积分使用整数。
-   账户余额使用 `BIGINT UNSIGNED`。
-   流水变化量使用 `BIGINT SIGNED`。
-   不允许使用浮点数保存积分。

### 2.6 状态字段规范

业务状态使用 `VARCHAR(32)`，由 Go 常量统一定义，不大量使用 MySQL
ENUM。状态迁移必须由 Application Service/领域状态机控制。

### 2.7 索引规范

1.  业务编号建立唯一索引。
2.  幂等键建立唯一索引。
3.  高频过滤和排序建立联合索引。
4.  索引顺序按实际查询条件设计。
5.  避免重复索引和低选择性冗余索引。
6.  上线前通过 EXPLAIN 验证核心 SQL。
7.  大表增加索引需要评估锁表和执行时间。

### 2.8 外键规范

允许模块内部外键，例如
`order_item.order_id -> order_main.id`。禁止跨模块外键，例如
`order_main.user_id` 不关联 `user_user.id`
外键。交易历史数据禁止使用级联删除。

------------------------------------------------------------------------

## 3. 数据表总览

  模块       表名                           用途
  ---------- ------------------------------ ----------------
  用户       `user_user`                    用户基本信息
  用户       `user_address`                 收货地址
  商品       `product_category`             商品类目
  商品       `product_spu`                  SPU
  商品       `product_sku`                  SKU
  购物车     `cart_main`                    购物车主表
  购物车     `cart_item`                    购物车明细
  库存       `inventory_stock`              库存主表
  库存       `inventory_reservation`        库存预占主表
  库存       `inventory_reservation_item`   库存预占明细
  库存       `inventory_ledger`             库存流水
  库存       `inventory_seckill_quota`      秒杀库存配额
  订单       `order_main`                   订单主表
  订单       `order_item`                   订单明细
  订单       `order_status_log`             订单状态日志
  订单       `order_payment_exception`      支付异常记录
  支付       `payment_order`                支付单
  支付       `payment_attempt`              支付渠道尝试
  支付       `payment_callback_log`         支付回调日志
  支付       `payment_refund`               退款单
  秒杀       `seckill_activity`             秒杀活动
  秒杀       `seckill_session`              秒杀场次
  秒杀       `seckill_session_sku`          场次商品
  秒杀       `seckill_request`              抢购请求
  秒杀       `seckill_user_quota`           用户限购
  积分       `point_account`                积分账户
  积分       `point_freeze`                 积分冻结
  积分       `point_ledger`                 积分流水
  等级       `level_rule_version`           等级规则版本
  等级       `level_rule`                   等级规则明细
  等级       `level_user`                   用户当前等级
  等级       `level_contribution_ledger`    消费贡献流水
  等级       `level_change_log`             等级变化记录
  抽奖       `lottery_activity`             抽奖活动
  抽奖       `lottery_session`              抽奖场次
  抽奖       `lottery_participation`        用户参与记录
  抽奖       `lottery_draw`                 开奖记录
  抽奖       `lottery_winner`               中奖名单
  抽奖       `lottery_reward`               发奖记录
  风控       `risk_blacklist`               黑名单
  风控       `risk_rule`                    限流和风险规则
  风控       `risk_access_log`              风控判定日志
  通知       `notify_template`              通知模板
  通知       `notify_message`               通知消息
  通知       `notify_delivery_log`          通知发送记录
  审计       `audit_operation_log`          管理操作审计
  配置       `config_item`                  运营配置
  基础设施   `outbox_events`                事件发件箱
  基础设施   `inbox_events`                 事件收件箱
  基础设施   `idempotent_records`           请求幂等记录
  基础设施   `worker_tasks`                 异步任务

------------------------------------------------------------------------

## 4. 用户模块

### 4.1 `user_user` 用户表

  字段            类型              必填   说明
  --------------- ----------------- ------ --------------------------
  id              BIGINT UNSIGNED   是     主键
  user_no         VARCHAR(64)       是     用户业务编号
  username        VARCHAR(32)       是     小写规范化用户名，唯一且不复用
  mobile          VARCHAR(20)       否     手机号
  email           VARCHAR(128)      否     邮箱
  password_hash   VARCHAR(255)      是     密码哈希
  nickname        VARCHAR(64)       否     昵称
  avatar_url      VARCHAR(512)      否     头像
  status          VARCHAR(32)       是     NORMAL、DISABLED、LOCKED
  last_login_at   DATETIME(3)       否     最近登录时间
  created_at      DATETIME(3)       是     创建时间
  updated_at      DATETIME(3)       是     更新时间
  deleted_at      DATETIME(3)       否     软删除时间

索引：PK(id)、UNIQUE(user_no)、UNIQUE(username)、UNIQUE(mobile)、UNIQUE(email)、INDEX(status,
created_at)。

首期用户名必填且唯一，手机号和邮箱保留 NULL，不作为注册或登录凭证。密码只保存安全哈希；身份扩展见本文 BAS-001 节。

### 4.2 `user_address` 用户地址表

  字段              类型              必填   说明
  ----------------- ----------------- ------ --------------
  id                BIGINT UNSIGNED   是     主键
  user_id           BIGINT UNSIGNED   是     用户 ID
  receiver_name     VARCHAR(64)       是     收件人
  receiver_mobile   VARCHAR(20)       是     收件电话
  province          VARCHAR(64)       是     省份
  city              VARCHAR(64)       是     城市
  district          VARCHAR(64)       是     区县
  detail_address    VARCHAR(512)      是     详细地址
  postal_code       VARCHAR(20)       否     邮编
  is_default        TINYINT           是     是否默认地址
  created_at        DATETIME(3)       是     创建时间
  updated_at        DATETIME(3)       是     更新时间
  deleted_at        DATETIME(3)       否     删除时间

索引：PK(id)、INDEX(user_id, deleted_at)、INDEX(user_id,
is_default)。同一用户最多一个有效默认地址。订单必须保存地址快照。

------------------------------------------------------------------------

## 5. 商品模块

### 5.1 `product_category` 商品类目表

字段：`id BIGINT UNSIGNED PK`、`parent_id BIGINT UNSIGNED`、`category_code VARCHAR(64) UNIQUE`、`category_name VARCHAR(128)`、`level TINYINT UNSIGNED`、`sort_order INT`、`status VARCHAR(32)`、`created_at DATETIME(3)`、`updated_at DATETIME(3)`、`deleted_at DATETIME(3) NULL`。

索引：UNIQUE(category_code)、INDEX(parent_id, status, sort_order)。

### 5.2 `product_spu` 商品 SPU 表

图片有序明细及主图同步规则见本文 BAS-001 扩展。

字段：`id`、`spu_no VARCHAR(64) UNIQUE`、`category_id BIGINT UNSIGNED`、`product_name VARCHAR(255)`、`subtitle VARCHAR(512) NULL`、`description TEXT NULL`、`main_image VARCHAR(512) NULL`、`status VARCHAR(32)`、`created_at`、`updated_at`、`deleted_at`。

索引：UNIQUE(spu_no)、INDEX(category_id, status)、INDEX(status,
created_at)。

### 5.3 `product_sku` 商品 SKU 表

字段：`id`、`sku_no VARCHAR(64) UNIQUE`、`spu_id BIGINT UNSIGNED`、`sku_code VARCHAR(64) UNIQUE`、`sku_name VARCHAR(255)`、`attributes JSON NULL`、`sale_price BIGINT UNSIGNED`、`market_price BIGINT UNSIGNED`、`currency_code CHAR(3)`、`weight_gram INT UNSIGNED NULL`、`status VARCHAR(32)`、`created_at`、`updated_at`、`deleted_at`。

索引：UNIQUE(sku_no)、UNIQUE(sku_code)、INDEX(spu_id,
status)。商品模块只管理商品和价格，不管理库存。订单保存商品信息和价格快照。

------------------------------------------------------------------------

## 6. 购物车模块

### 6.1 `cart_main` 购物车主表

字段：`id`、`user_id BIGINT UNSIGNED UNIQUE`、`status VARCHAR(32)`、`created_at`、`updated_at`。一个用户对应一个活动购物车。

### 6.2 `cart_item` 购物车明细

字段：`id`、`cart_id BIGINT UNSIGNED`、`sku_id BIGINT UNSIGNED`、`quantity INT UNSIGNED`、`selected TINYINT`、`created_at`、`updated_at`。

索引：UNIQUE(cart_id, sku_id)、INDEX(cart_id,
selected)。购物车不保存最终成交价格，结算时重新读取商品价格。

------------------------------------------------------------------------

## 7. 库存模块

### 7.1 `inventory_stock` 库存主表

  字段                      类型              说明
  ------------------------- ----------------- --------------
  id                        BIGINT UNSIGNED   主键
  sku_id                    BIGINT UNSIGNED   SKU ID
  warehouse_code            VARCHAR(64)       仓库编码
  total_stock               BIGINT UNSIGNED   总库存
  available_stock           BIGINT UNSIGNED   可用库存
  reserved_stock            BIGINT UNSIGNED   普通预占库存
  seckill_locked_stock      BIGINT UNSIGNED   秒杀锁定库存
  sold_stock                BIGINT UNSIGNED   已销售库存
  version                   INT UNSIGNED      乐观锁版本
  created_at / updated_at   DATETIME(3)       时间

唯一索引：UNIQUE(sku_id, warehouse_code)。

库存守恒：`total_stock = available_stock + reserved_stock + seckill_locked_stock + sold_stock`。

### 7.2 `inventory_reservation` 库存预占主表

字段：`id`、`reservation_no VARCHAR(64) UNIQUE`、`biz_type VARCHAR(32)`、`biz_no VARCHAR(64)`、`user_id BIGINT UNSIGNED`、`status VARCHAR(32)`、`expire_at DATETIME(3) NULL`、`confirmed_at DATETIME(3) NULL`、`released_at DATETIME(3) NULL`、`created_at`、`updated_at`。

唯一索引：UNIQUE(biz_type,
biz_no)。状态：RESERVED、CONFIRMED、RELEASED。

### 7.3 `inventory_reservation_item` 预占明细

字段：`id`、`reservation_id BIGINT UNSIGNED`、`sku_id BIGINT UNSIGNED`、`warehouse_code VARCHAR(64)`、`quantity INT UNSIGNED`、`source_type VARCHAR(32)`、`seckill_session_id BIGINT UNSIGNED NULL`、`created_at`。

索引：UNIQUE(reservation_id, sku_id, warehouse_code)、INDEX(sku_id,
warehouse_code)。

### 7.4 `inventory_ledger` 库存流水

字段：`id`、`ledger_no VARCHAR(64) UNIQUE`、`sku_id`、`warehouse_code`、`biz_type`、`biz_no`、`operation_type`、`quantity_delta BIGINT`、`available_before`、`available_after`、`reserved_before`、`reserved_after`、`created_at`。

索引：INDEX(sku_id, warehouse_code, created_at)、INDEX(biz_type,
biz_no)。流水只新增。

### 7.5 `inventory_seckill_quota` 秒杀配额

字段：`id`、`session_id`、`sku_id`、`warehouse_code`、`total_quota`、`available_quota`、`reserved_quota`、`sold_quota`、`released_quota`、`status`、`version`、`created_at`、`updated_at`。

唯一索引：UNIQUE(session_id, sku_id, warehouse_code)。

配额守恒：`total_quota = available_quota + reserved_quota + sold_quota + released_quota`。活动结束后须先扣除已受理但尚未预占的在途量，再释放剩余空闲配额；已预占配额等待订单确认或取消。

------------------------------------------------------------------------

## 8. 订单模块

### 8.1 `order_main` 订单主表

S2 补充 quote_id、request_digest、remark、create_failure_code、freight_amount、退款累计与占用、关闭及支付关联，详见 §23.4 和 TRD-001 补充。

字段：`id`、`order_no VARCHAR(64) UNIQUE`、`user_id`、`order_type`（NORMAL/SECKILL）、`status`、`idempotency_key`、`address_snapshot JSON`、`goods_amount`、`discount_amount`、`points_used`、`points_deduct_amount`、`payable_amount`、`paid_amount`、`currency_code`、`reservation_no`、`point_freeze_no`、`payment_deadline`、`paid_at`、`closed_at`、`version`、`created_at`、`updated_at`。

唯一索引：UNIQUE(user_id, idempotency_key)。普通索引：INDEX(user_id,
status, created_at)、INDEX(status,
payment_deadline)、INDEX(reservation_no)。

订单状态：CREATING、CREATE_FAILED、PENDING_PAYMENT、CLOSING、PAID、CLOSED、REFUNDING、PARTIALLY_REFUNDED、REFUNDED。

### 8.2 `order_item` 订单明细

字段：`id`、`order_id`、`spu_id`、`sku_id`、`spu_no`、`sku_no`、`product_name_snapshot`、`sku_name_snapshot`、`image_snapshot`、`unit_price`、`quantity`、`goods_amount`、`discount_amount`、`points_deduct_amount`、`payable_amount`、`currency_code`、`created_at`。

索引：UNIQUE(order_id, sku_id)、INDEX(sku_id)。商品信息必须保存快照。

### 8.3 `order_status_log` 订单状态日志

字段：`id`、`order_id`、`from_status`、`to_status`、`reason`、`operator_type`、`operator_id`、`trace_id`、`created_at`。

索引：INDEX(order_id, created_at)。

### 8.4 `order_payment_exception` 支付异常记录

字段：`id`、`order_no`、`payment_no`、`exception_type`、`channel_trade_no`、`amount`、`detail JSON`、`status`、`created_at`、`updated_at`。

索引：INDEX(order_no, status)、INDEX(status,
created_at)。用于迟到支付、金额不一致和订单关闭后的支付异常。

------------------------------------------------------------------------

## 9. 支付模块

### 9.1 `payment_order` 支付单

字段：`id`、`payment_no UNIQUE`、`order_id`、`order_no`、`user_id`、`amount`、`paid_amount`、`currency_code`、`channel_code`、`channel_trade_no`、`status`、`idempotency_key（作用域见 §23.5）`、`expire_at`、`paid_at`、`closed_at`、`created_at`、`updated_at`。

索引：INDEX(order_id, status)、INDEX(channel_trade_no)。

支付状态：INIT、PROCESSING、SUCCEEDED、FAILED、CLOSED、UNKNOWN。

### 9.2 `payment_attempt` 支付尝试

字段：`id`、`payment_id`、`attempt_no UNIQUE`、`channel_code`、`channel_request_no`、`request_data JSON`、`response_data JSON`、`status`、`error_message`、`created_at`、`updated_at`。

索引：UNIQUE(channel_code, channel_request_no)、INDEX(payment_id,
created_at)。

### 9.3 `payment_callback_log` 支付回调日志

字段：`id`、`channel_code`、`channel_event_id`、`callback_fingerprint BINARY(32)`、`payment_no`、`channel_trade_no`、`signature_verified`、`process_status`、`payload JSON`、`received_at`、`processed_at`。

索引：UNIQUE(channel_code, callback_fingerprint)、UNIQUE(channel_code,
channel_event_id)、INDEX(payment_no)、INDEX(channel_trade_no)。保存必要审计数据，敏感字段脱敏。

### 9.4 `payment_refund` 退款单

字段：`id`、`refund_no UNIQUE`、`payment_id`、`order_id`、`order_no`、`refund_amount`、`currency_code`、`reason`、`channel_refund_no`、`status`、`idempotency_key（作用域见 §23.5）`、`succeeded_at`、`created_at`、`updated_at`。

索引：INDEX(payment_id, status)、INDEX(order_id,
created_at)。累计退款金额不能超过原支付单可退金额。

------------------------------------------------------------------------

## 10. 秒杀模块

### 10.1 `seckill_activity` 秒杀活动

字段：`id`、`activity_no UNIQUE`、`activity_name`、`start_at`、`end_at`、`status`、`created_at`、`updated_at`。索引：INDEX(status,
start_at, end_at)。

### 10.2 `seckill_session` 秒杀场次

字段：`id`、`session_no UNIQUE`、`activity_id`、`start_at`、`end_at`、`status`、`created_at`、`updated_at`。索引：UNIQUE(activity_id,
start_at)、INDEX(status, start_at, end_at)。

### 10.3 `seckill_session_sku` 场次商品

字段：`id`、`session_id`、`sku_id`、`seckill_price`、`planned_quota`、`per_user_limit`、`status`、`created_at`。索引：UNIQUE(session_id,
sku_id)。实时配额以库存模块为准。

### 10.4 `seckill_request` 抢购请求

字段：`id`、`request_no UNIQUE`、`session_id`、`user_id`、`sku_id`、`quantity`、`request_key`、`order_no`、`status`、`failure_code`、`accepted_at`、`processed_at`、`compensated_at`、`created_at`、`updated_at`。

索引：UNIQUE(user_id, session_id, request_key)、INDEX(session_id, status,
accepted_at)、INDEX(user_id, session_id)。

00020 按 §23.6 的 DDL 落地。除上述字段外，保存请求与快照摘要、场次版本和 epoch、显式地址 ID、地址与 SKU 快照、单价与币种、trace_id、event_id、行版本与 locked_until。事件号唯一，按 (status, locked_until) 查找超时准备记录，按 (user_id, session_id, request_key) 查证同键结果。准备记录和查证任务同事务，限购持有和受理状态同事务。

内部准备状态 PREPARED、REJECTED 不作为已受理结果。对外状态：ACCEPTED、PROCESSING、ORDER_CREATED、FAILED、COMPENSATED。

### 10.5 `seckill_user_quota` 用户限购

字段：`id`、`session_id`、`sku_id`、`user_id`、`limit_qty`、`reserved_qty`、`purchased_qty`、`created_at`、`updated_at`。

唯一索引：UNIQUE(session_id, sku_id,
user_id)。约束：`reserved_qty + purchased_qty <= limit_qty`。未支付关闭恢复限购，已支付售后不恢复。

------------------------------------------------------------------------

### 10.6 SEC-001 持久化边界

下列增量与 §23.6 一同用于后续迁移设计。UTC DATETIME(3)，整数分和数量按无符号上限检查，编号与键二进制精确比较。无跨模块外键或触发器。设计冻结不执行 DDL。

| 归属与阶段 | 持久事实、键与写入条件 |
| --- | --- |
| Inventory · SEC-003 | §7.5 按场次、SKU、DEFAULT 唯一。预占来源 SECKILL，request_no 唯一关联 order_no、reservation_no、配额键、数量与摘要，状态 RESERVED → CONFIRMED 或 RELEASED。划拨键为场次＋SKU＋仓库，预占/确认/释放键为动作＋request_no，结束清退键为配额键＋关闭版本。inventory_seckill_ledger 追加操作键 UNIQUE、关联号、配额四项前后值、版本及时间，主库存实际变化同事务追加 inventory_ledger。按库存、配额、预占固定顺序锁定，多行按 SKU、仓库排序。 |
| Seckill · SEC-003 | seckill_limit_operation 以 request_no 为主键，保存 session_id、sku_id、user_id、quantity、digest、order_no、状态、版本及时间。HELD → PURCHASED 或 RELEASED。锁定操作及 §10.5 唯一行，首写防并发，条件更新后检查影响行数。持有条件 q ≤ limit_qty − purchased_qty − reserved_qty，转换条件 reserved_qty ≥ q。限购操作和计数同事务。 |
| Seckill · SEC-002 | 活动/场次版本、预热时间、场次 epoch、开关及发布任务。发布后配置不可改，运行代次独立于价格版本。管理写同事务记录审计 Outbox。 |
| Seckill · SEC-004/005 | 请求见 §23.6。request_digest 绑定客户端内容；snapshot_digest BINARY(32) 单独绑定可信快照。accepted_at 仅成功受理赋值，created_at 为原入队消息时间来源。准备、受理、处理与恢复按状态＋版本 CAS，索引按场次/状态/时间和状态/租约扫描。恢复任务复用 worker_tasks，回补键为 request_no＋epoch＋动作，保存执行状态和下次重试时间。不可因 TTL 删除未完成请求。 |
| Order · SEC-007 | order_seckill_link 以 request_no 唯一，order_no 唯一，记录场次、版本、受理摘要、reservation_no 和订单状态关联。与 CREATING 及订单地址、行项目、金额快照同事务。普通下单键不复用秒杀键。 |

§7.5 和 §10.5 按 ADR-008 采用 INSERT/UPDATE 行内触发器兜底，不依赖 MySQL 8.0.12 的 CHECK。分项先检查边界再相减，禁止无符号下溢。每次变更一条条件 UPDATE 同步守恒字段，校验 RowsAffected=1，重放先读原操作，不增加流水。跨行守恒另按公开查询核对。

## 11. 积分模块

### 11.1 `point_account` 积分账户

字段：`id`、`user_id UNIQUE`、`available_points`、`frozen_points`、`total_earned_points`、`total_spent_points`、`version`、`created_at`、`updated_at`。

余额关系：可用积分 + 冻结积分 = 当前积分总余额。

### 11.2 `point_freeze` 积分冻结

字段：`id`、`freeze_no UNIQUE`、`user_id`、`biz_type`、`biz_no`、`points`、`status`、`idempotency_key UNIQUE`、`consumed_at`、`released_at`、`created_at`、`updated_at`。

索引：UNIQUE(biz_type, biz_no)、INDEX(user_id,
status)。状态：FROZEN、CONSUMED、RELEASED。同一冻结记录只能消费或释放一次。

### 11.3 `point_ledger` 积分流水

字段：`id`、`ledger_no UNIQUE`、`user_id`、`change_type`、`points`、`delta_available`、`delta_frozen`、`available_before`、`available_after`、`frozen_before`、`frozen_after`、`source_type`、`source_no`、`idempotency_key UNIQUE`、`remark`、`created_at`。

索引：INDEX(user_id, created_at)、INDEX(source_type,
source_no)。账户变更和流水写入必须在同一事务。

------------------------------------------------------------------------

## 12. 等级模块

### 12.1 `level_rule_version` 等级规则版本

字段：`id`、`version_code UNIQUE`、`status`、`effective_from`、`effective_to`、`created_at`。状态：DRAFT、ACTIVE、INACTIVE。同一时间只能有一个生效版本。

### 12.2 `level_rule` 等级规则

字段：`id`、`rule_version_id`、`level_code`、`level_name`、`min_contribution_amount`、`weight`、`sort_order`、`created_at`。

索引：UNIQUE(rule_version_id, level_code)、UNIQUE(rule_version_id,
min_contribution_amount)。

### 12.3 `level_user` 用户当前等级

字段：`id`、`user_id UNIQUE`、`rule_version_id`、`level_code`、`level_name`、`contribution_amount`、`updated_at`。

### 12.4 `level_contribution_ledger` 消费贡献流水

字段：`id`、`user_id`、`source_type`、`source_no`、`change_amount BIGINT`、`contribution_before`、`contribution_after`、`idempotency_key UNIQUE`、`created_at`。

索引：INDEX(user_id, created_at)、INDEX(source_type, source_no)。

### 12.5 `level_change_log` 等级变化日志

字段：`id`、`user_id`、`from_level_code`、`to_level_code`、`rule_version_id`、`contribution_amount`、`created_at`。索引：INDEX(user_id,
created_at)。

消费等级只依据有效消费贡献。抽奖积分收入不增加消费贡献；退款通过反向贡献流水调整。

------------------------------------------------------------------------

## 13. 抽奖模块

### 13.1 `lottery_activity` 抽奖活动

字段：`id`、`activity_no UNIQUE`、`activity_name`、`description`、`status`、`created_at`、`updated_at`。

### 13.2 `lottery_session` 抽奖场次

字段：`id`、`session_no UNIQUE`、`activity_id`、`start_at`、`end_at`、`planned_winner_count`、`reward_points`、`publish_delay_seconds DEFAULT 300`、`status`、`created_at`、`updated_at`。

索引：UNIQUE(activity_id, start_at)、INDEX(status, end_at)。

### 13.3 `lottery_participation` 用户参与记录

字段：`id`、`session_id`、`user_id`、`nickname_snapshot`、`level_code_snapshot`、`level_name_snapshot`、`weight_snapshot`、`status`、`joined_at`。

索引：UNIQUE(session_id, user_id)、INDEX(user_id,
joined_at)。参与时保存用户昵称、等级和权重快照。

### 13.4 `lottery_draw` 开奖记录

字段：`id`、`draw_no UNIQUE`、`session_id UNIQUE`、`algorithm_version`、`participant_count`、`winner_count`、`participant_snapshot_hash BINARY(32)`、`seed_commitment`、`status`、`drawn_at`、`publish_at`、`published_at`、`created_at`。

索引：INDEX(status, publish_at)。同一场次只能有一条开奖记录。

### 13.5 `lottery_winner` 中奖名单

字段：`id`、`draw_id`、`user_id`、`rank`、`nickname_snapshot`、`level_code_snapshot`、`level_name_snapshot`、`weight_snapshot`、`reward_points`、`created_at`。

索引：UNIQUE(draw_id, user_id)、UNIQUE(draw_id, rank)。

### 13.6 `lottery_reward` 发奖记录

字段：`id`、`reward_no UNIQUE`、`draw_id`、`user_id`、`points`、`status`、`idempotency_key UNIQUE`、`point_ledger_no`、`retry_count`、`last_error`、`granted_at`、`created_at`、`updated_at`。

索引：UNIQUE(draw_id, user_id)、INDEX(status,
created_at)。抽奖模块只编排发奖，不直接修改积分账户。

------------------------------------------------------------------------

## 14. 风控模块

### 14.1 `risk_blacklist` 黑名单

字段：`id`、`subject_type VARCHAR(32)`（USER/IP/DEVICE）、`subject_value VARCHAR(128)`、`reason VARCHAR(512)`、`status VARCHAR(32)`、`starts_at DATETIME(3)`、`expires_at DATETIME(3) NULL`、`operator_id BIGINT UNSIGNED NULL`、`created_at`、`updated_at`。

索引：INDEX(subject_type, subject_value, status)、INDEX(status,
expires_at)。

### 14.2 `risk_rule` 风控规则

字段：`id`、`rule_code VARCHAR(64) UNIQUE`、`rule_name VARCHAR(128)`、`dimension VARCHAR(32)`、`window_seconds INT UNSIGNED`、`max_requests INT UNSIGNED`、`action VARCHAR(32)`、`config JSON`、`status VARCHAR(32)`、`created_at`、`updated_at`。

### 14.3 `risk_access_log` 风控判定日志

字段：`id`、`user_id BIGINT UNSIGNED NULL`、`ip_hash/account_hash/device_hash CHAR(64)`、`realm VARCHAR(16)`、`request_id VARCHAR(64)`、`scene VARCHAR(64)`、`rule_code VARCHAR(64) NULL`、`decision VARCHAR(32)`、`reason VARCHAR(512) NULL`、`trace_id VARCHAR(64) NULL`、`created_at`；摘要 HMAC-SHA256，不保存原始 IP/账户/设备。

索引：INDEX(user_id, created_at)、INDEX(scene, decision,
created_at)、INDEX(ip_hash, created_at)。高频限流计数放
Redis，数据库保存规则和必要审计记录。

------------------------------------------------------------------------

## 15. 通知模块

### 15.1 `notify_template` 通知模板

字段：`id`、`template_code VARCHAR(64)`、`channel_code VARCHAR(32)`、`title_template VARCHAR(255) NULL`、`content_template TEXT`、`version INT UNSIGNED`、`status VARCHAR(32)`、`created_at`、`updated_at`。

索引：UNIQUE(template_code, channel_code, version)、INDEX(status,
channel_code)。

### 15.2 `notify_message` 通知消息

字段：`id`、`message_no VARCHAR(64) UNIQUE`、`user_id BIGINT UNSIGNED`、`channel_code VARCHAR(32)`、`template_code VARCHAR(64)`、`biz_type VARCHAR(32)`、`biz_no VARCHAR(64)`、`payload JSON`、`status VARCHAR(32)`、`retry_count INT UNSIGNED`、`scheduled_at DATETIME(3)`、`sent_at DATETIME(3) NULL`、`created_at`、`updated_at`。

索引：INDEX(status, scheduled_at)、INDEX(user_id,
created_at)、INDEX(biz_type, biz_no)。

### 15.3 `notify_delivery_log` 通知发送记录

字段：`id`、`message_id BIGINT UNSIGNED`、`provider_message_id VARCHAR(128) NULL`、`status VARCHAR(32)`、`response_data JSON NULL`、`error_message VARCHAR(512) NULL`、`created_at`。

索引：INDEX(message_id, created_at)、INDEX(provider_message_id)。

------------------------------------------------------------------------

## 16. 审计与运营配置模块

### 16.1 `audit_operation_log` 操作审计

字段：`id`、`operator_type VARCHAR(32)`、`operator_id BIGINT UNSIGNED NULL`、`module VARCHAR(64)`、`action VARCHAR(64)`、`target_type VARCHAR(64)`、`target_id VARCHAR(64)`、`before_data JSON NULL`、`after_data JSON NULL`、`trace_id VARCHAR(64) NULL`、`created_at`。

索引：INDEX(operator_id, created_at)、INDEX(module, action,
created_at)、INDEX(target_type, target_id)。敏感字段在写入前脱敏。

### 16.2 `config_item` 运营配置

字段：`id`、`config_key VARCHAR(128) UNIQUE`、`config_value JSON`、`description VARCHAR(512) NULL`、`version INT UNSIGNED`、`status VARCHAR(32)`、`updated_by BIGINT UNSIGNED NULL`、`created_at`、`updated_at`。

配置变更需要权限控制和审计记录。高频读取配置可缓存到 Redis。

------------------------------------------------------------------------

## 17. 基础设施表

### 17.1 `outbox_events` 事件发件箱

字段：`id`、`event_id CHAR(36) UNIQUE`、`event_type VARCHAR(128)`、`event_version INT UNSIGNED`、`aggregate_type VARCHAR(64)`、`aggregate_id VARCHAR(64)`、`aggregate_version BIGINT UNSIGNED NULL`、`routing_key VARCHAR(128)`、`trace_id VARCHAR(64) NULL`、`payload JSON`、`status VARCHAR(32)`、`retry_count INT UNSIGNED`、`next_retry_at DATETIME(3) NULL`、`published_at DATETIME(3) NULL`、`last_error VARCHAR(512) NULL`、`created_at`。

索引：INDEX(status, next_retry_at)、INDEX(aggregate_type,
aggregate_id)。

补充字段：producer VARCHAR(64) NOT NULL、occurred_at DATETIME(3) NOT NULL、locked_by VARCHAR(128) NULL、locked_until DATETIME(3) NULL、claim_version BIGINT UNSIGNED NOT NULL DEFAULT 0。补充索引：(status, locked_until)。租约状态约束与恢复见 §19.6。

### 17.2 `inbox_events` 事件收件箱

字段：`id`、`consumer_name VARCHAR(128)`、`event_id CHAR(36)`、`event_type VARCHAR(128)`、`status VARCHAR(32)`、`error_message VARCHAR(512) NULL`、`processed_at DATETIME(3) NULL`、`created_at`、`updated_at`。

索引：UNIQUE(consumer_name, event_id)、INDEX(status, created_at)。

### 17.3 `idempotent_records` 请求幂等表

字段：`id`、`scope VARBINARY(512)`、`idempotency_key VARBINARY(512)`、`request_hash BINARY(32)`、`status VARCHAR(32)`、`response_code VARCHAR(64) NULL`、`response_body JSON NULL`、`expires_at DATETIME(3)`、`created_at`、`updated_at`。

索引：UNIQUE(scope,
idempotency_key)、INDEX(expires_at)。同一幂等键对应不同请求摘要时必须返回冲突。核心业务仍需业务表唯一约束。

FND-004 精确匹配契约（2026-11-12 用户确认）：scope 和 idempotency_key 保存原始 UTF-8 字节，应用校验非空、有效 UTF-8、至多 128 个字符；大小写、重音和尾部空格均不同。VARBINARY(512) 避免字符排序与填充规则合并不同键。

幂等状态为 IN_PROGRESS → COMPLETED；response_code/response_body 保存调用者提供的处理中查询锚点或最终响应。请求规范化和业务锚点由调用者负责，平台接收 SHA-256 摘要。记录与对应本地业务事实同事务保存，终态禁止任意覆盖。expires_at 由调用者提供，过期不自动删除、不重新执行或抢占；保留期与外部未知结果恢复归业务任务。清理记录不能替代业务唯一约束。

### 17.4 `worker_tasks` 异步任务

00024 补充以 task_type 和 status 为前缀的到期、过期锁索引，保留原索引供跨类型扫描。领取使用 READ COMMITTED 和 FOR UPDATE SKIP LOCKED，精确核对任务类型大小写。


FND-006 用户确认（2026-11-12）：task_key 原始 UTF-8 字节精确匹配，非空且至多 128 字符；调用者提供全局作用域。增加 request_hash BINARY(32)、trace_id VARCHAR(64) NULL、claim_version BIGINT UNSIGNED NOT NULL DEFAULT 0。max_attempts 必须由调用者明确传入，不使用表默认值。request_hash 为 task_type、biz_key 和规范化 payload 的 SHA-256；JSON 对象键排序、忽略空白、保留数组顺序与数字精度。同键同内容返回原记录，不修改调度参数；异内容或 task_no 冲突拒绝。

任务状态 PENDING/RUNNING/RETRY_WAIT/SUCCEEDED/FAILED。领取时 attempts 和 claim_version 同步递增，崩溃也消耗次数；到期 RUNNING 耗尽次数转 FAILED，不继续执行。领取使用数据库 UTC 毫秒时间及 SKIP LOCKED；所有续租/回写必须匹配 id、RUNNING、owner、claim_version 和未过期租约，检查 RowsAffected。终态清除租约，FAILED 仅代表任务执行停止，不代表业务失败或资源可释放。状态/计数校验和条件更新由任务存储负责；本次不增加触发器。


字段：`id`、`task_no VARCHAR(64) UNIQUE`、`task_key VARBINARY(512) UNIQUE`、`task_type VARCHAR(64)`、`biz_key VARCHAR(128)`、`payload JSON`、`status VARCHAR(32)`、`attempts INT UNSIGNED`、`max_attempts INT UNSIGNED`、`next_run_at DATETIME(3)`、`locked_by VARCHAR(128) NULL`、`locked_until DATETIME(3) NULL`、`last_error VARCHAR(512) NULL`、`created_at`、`updated_at`。

索引：INDEX(status, next_run_at)、INDEX(status,
locked_until)。任务领取使用条件更新或
`SELECT ... FOR UPDATE SKIP LOCKED`，不能只依赖进程内锁。

------------------------------------------------------------------------

## 18. 核心数据关系

### 18.1 普通交易

``` text
user_user
  ├── user_address
  ├── cart_main ── cart_item ── product_sku ── product_spu
  └── order_main
        ├── order_item
        ├── order_status_log
        └── payment_order
```

### 18.2 库存

``` text
inventory_stock
  ├── inventory_reservation
  │     └── inventory_reservation_item
  ├── inventory_ledger
  └── inventory_seckill_quota
```

### 18.3 积分与等级

``` text
point_account
  ├── point_freeze
  └── point_ledger

level_user
  ├── level_contribution_ledger
  └── level_change_log

level_rule_version
  └── level_rule
```

### 18.4 抽奖

``` text
lottery_activity
  └── lottery_session
        ├── lottery_participation
        └── lottery_draw
              ├── lottery_winner
              └── lottery_reward
```

以上跨模块关系为逻辑关联，不代表数据库外键。

------------------------------------------------------------------------

## 19. 核心一致性与并发控制

### 19.1 库存预占 SQL

``` sql
UPDATE inventory_stock
SET available_stock = available_stock - ?,
    reserved_stock = reserved_stock + ?,
    version = version + 1
WHERE sku_id = ?
  AND warehouse_code = ?
  AND available_stock >= ?;
```

必须检查 RowsAffected。多 SKU 预占按 SKU
和仓库编码排序后更新，降低死锁概率；所有更新和流水写入在库存模块本地事务内。

### 19.2 积分冻结 SQL

``` sql
UPDATE point_account
SET available_points = available_points - ?,
    frozen_points = frozen_points + ?,
    version = version + 1
WHERE user_id = ?
  AND available_points >= ?;
```

必须检查 RowsAffected，并在同一事务写冻结记录和积分流水。

### 19.3 订单状态条件更新

``` sql
UPDATE order_main
SET status = 'CLOSING',
    version = version + 1,
    updated_at = UTC_TIMESTAMP(3)
WHERE order_no = ?
  AND status = 'PENDING_PAYMENT'
  AND version = ?;
```

通过状态和版本条件避免并发覆盖。

### 19.4 抽奖参与防重

依赖 `UNIQUE(session_id, user_id)`，不能只依赖 Redis 锁或前置查询。

### 19.5 秒杀用户限购

数据库约束：`reserved_qty + purchased_qty <= limit_qty`。更新时必须使用条件更新。Redis
Lua 负责快速准入，数据库配额和唯一记录负责最终校验。

### 19.6 Outbox 领取

``` sql
SELECT id
FROM outbox_events
WHERE (status IN ('NEW', 'RETRY_WAIT')
       AND (next_retry_at IS NULL OR next_retry_at <= UTC_TIMESTAMP(3)))
   OR (status = 'PUBLISHING' AND locked_until <= UTC_TIMESTAMP(3))
ORDER BY id
LIMIT 100
FOR UPDATE SKIP LOCKED;
```

领取和状态变更在短事务中完成；MQ
网络投递在事务提交后进行，避免持有数据库锁等待网络。

------------------------------------------------------------------------

### 19.7 Outbox 领取版本与条件回写

§19.6 选中行后，在同一短事务中将 status 改为 PUBLISHING，设置 locked_by、locked_until（数据库 UTC 当前时间加配置租期），claim_version 加一；超出无符号范围必须报错，不得回绕。提交后才能发送，租期和批大小由 FND-005 配置，示例 LIMIT 100 不是固定需求。

成功/失败回写均要求以下条件，参数来自本次已提交的领取：

```sql
WHERE id = ? AND status = 'PUBLISHING'
  AND locked_by = ? AND claim_version = ?
  AND locked_until > UTC_TIMESTAMP(3)
```

成功设 PUBLISHED、published_at，清除租约/next_retry_at/last_error；失败设 RETRY_WAIT，retry_count 加一，设置 next_retry_at 和脱敏 last_error，清除租约。RowsAffected=0 表示丢失所有权，不能再覆盖记录。更新失败保持 PUBLISHING，由过期扫描恢复；允许重复发布。NEW 的 next_retry_at 可空，RETRY_WAIT 必须有下一执行时间。所有时间为 UTC DATETIME(3)。

保留 B §19 已有 DEAD 状态：永久格式/契约错误或达到配置重试上限时，经同样所有权条件转 DEAD，清除租约，保留错误和原事件；DEAD 不自动领取。授权运维修复原因后条件更新 DEAD→RETRY_WAIT 并设下一执行时间，不修改事件身份或事实。人工恢复入口归 REL-001，运行时退避/上限归 FND-005；本任务不提供管理接口。

不变量验证分工：本任务静态审查平台状态/字段/索引和恢复矩阵；FND-003 在独立 MySQL 8 验证 DDL/触发器语法、INSERT/UPDATE 两条写入路径的非法值拒绝和 SKIP LOCKED；FND-004/005 验证唯一约束、同事务回滚及竞争领取。默认地址串行化归 BAS-003，单有效等级版本/正权重归 PNT-005，抽奖约束归 LOT-003；这些业务不变量不能用当前普通索引宣称已保证。

## 20. Go 数据访问规范

### 20.1 技术选型

-   MySQL Driver：`go-sql-driver/mysql`。
-   SQL 工具：`sqlx`。
-   事务：`database/sql`。
-   迁移：Goose。
-   不要求首期引入完整 ORM。

### 20.2 Repository 归属

每个模块拥有自己的 Repository。例如：

``` text
internal/modules/
  order/infrastructure/mysql/
    order_repository.go
    order_item_repository.go
  inventory/infrastructure/mysql/
    stock_repository.go
    reservation_repository.go
    inventory_ledger_repository.go
```

订单 Repository 不访问库存表，库存 Repository 不访问订单表。

### 20.3 SQL 类型映射

  MySQL             Go
  ----------------- -----------------------
  BIGINT UNSIGNED   uint64
  BIGINT            int64
  INT UNSIGNED      uint32
  VARCHAR / TEXT    string
  TINYINT           int8 / bool
  DATETIME(3)       time.Time
  JSON              json.RawMessage
  BINARY(32)        \[32\]byte / \[\]byte

NULL 字段使用 `sql.NullString`、`sql.NullTime` 或自定义 Nullable 类型。

### 20.4 事务规范

事务由 Application Service 控制。事务只覆盖当前模块的数据和
Outbox，不跨模块共享事务。事务中不执行支付渠道、MQ 或其他耗时网络调用。

------------------------------------------------------------------------

### 20.5 8.0.12 不变量与并发保障

CHECK 不作为任何运行正确性保障。分三层实施：领域/应用校验给出业务错误；Repository 的条件 UPDATE、唯一索引及固定锁顺序处理竞争；§23.11 触发器拦截任何写入路径造成的行内非法结果。所有写操作检查 RowsAffected，0 行时按业务契约区分不存在、冲突或余额不足；不直接归为系统成功。

库存预占在同一语句修改 available/reserved，并带 available >= quantity、版本或状态等条件；禁止分两条 UPDATE 暂时打破守恒。多行、多表操作在所属模块事务内提交，条件失败或触发器错误全部回滚。Outbox 改 PUBLISHING 时同语句填写租约；离开时同语句清空。租约版本和有效期的条件回写继续遵循 §19.7。

触发器只保证单行约束，不保证默认地址唯一、单有效等级版本或跨行配额总和；这些仍由所属模块的唯一索引/串行化锁及验收任务保证，不通过触发器跨表访问业务数据。

## 21. 数据库迁移规范

使用 Goose，迁移文件按实际实施顺序递增；基础设施表在 FND-004 先落地。以下旧编号仅展示模块归属，不作为实际编号或实施顺序：

``` text
migrations/
  000001_create_user_tables.sql
  000002_create_product_tables.sql
  000003_create_cart_tables.sql
  000004_create_inventory_tables.sql
  000005_create_order_tables.sql
  000006_create_payment_tables.sql
  000007_create_seckill_tables.sql
  000008_create_point_tables.sql
  000009_create_level_tables.sql
  000010_create_lottery_tables.sql
  000011_create_risk_notify_tables.sql
  000012_create_audit_config_tables.sql
  000013_create_infrastructure_tables.sql
```

迁移规则：

1.  已应用到共享环境的迁移文件禁止直接修改。
2.  每次结构变化新增迁移文件。
3.  删除字段前确认所有代码不再依赖。
4.  大表加索引评估锁表风险。
5.  数据迁移必须有备份和恢复方案。
6.  开发、测试、生产使用相同迁移顺序。
7.  迁移必须经过 CI 验证。

------------------------------------------------------------------------

## 22. 数据生命周期与归档

### 22.1 可软删除数据

用户、商品、类目和地址等基础资料可按业务规则软删除。

### 22.2 禁止物理删除的数据

订单主表和明细、支付单和退款、支付回调审计、库存流水、积分流水、消费贡献流水、抽奖参与和开奖记录、发奖记录及运营审计记录禁止物理删除。

### 22.3 异步数据清理

Outbox、Inbox、幂等记录和 Worker
任务按状态、时间和审计要求归档。不能删除仍在重试、处理中或等待补偿的数据。

### 22.4 大表管理

重点关注
`inventory_ledger`、`point_ledger`、`level_contribution_ledger`、`order_status_log`、`payment_callback_log`、`risk_access_log`、`outbox_events`
和 `inbox_events`。

初期不提前分库分表，先使用时间索引、归档和慢查询监控；数据量达到容量阈值后再评估分区或归档库。

------------------------------------------------------------------------

## 23. 核心建表 DDL

以下 DDL 是 V1.0 初始结构基线。正式执行前应在目标 MySQL
版本中运行迁移测试，并结合实际查询验证索引。

### 23.1 初始化数据库

``` sql
CREATE DATABASE ordersys
  CHARACTER SET utf8mb4
  COLLATE utf8mb4_0900_ai_ci;

USE ordersys;
```

### 23.2 用户、商品和购物车

``` sql
CREATE TABLE user_user (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_no VARCHAR(64) NOT NULL,
  username VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  mobile VARCHAR(20) NULL,
  email VARCHAR(128) NULL,
  password_hash VARCHAR(255) NOT NULL,
  nickname VARCHAR(64) NULL,
  avatar_url VARCHAR(512) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'NORMAL',
  last_login_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_user_no (user_no),
  UNIQUE KEY uk_username (username),
  UNIQUE KEY uk_mobile (mobile),
  UNIQUE KEY uk_email (email),
  KEY idx_status_created (status, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE user_address (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  receiver_name VARCHAR(64) NOT NULL,
  receiver_mobile VARCHAR(20) NOT NULL,
  province VARCHAR(64) NOT NULL,
  city VARCHAR(64) NOT NULL,
  district VARCHAR(64) NOT NULL,
  detail_address VARCHAR(512) NOT NULL,
  postal_code VARCHAR(20) NULL,
  is_default TINYINT NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  PRIMARY KEY (id),
  KEY idx_user_deleted (user_id, deleted_at),
  KEY idx_user_default (user_id, is_default)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE product_category (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  parent_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
  category_code VARCHAR(64) NOT NULL,
  category_name VARCHAR(128) NOT NULL,
  level TINYINT UNSIGNED NOT NULL,
  sort_order INT NOT NULL DEFAULT 0,
  status VARCHAR(32) NOT NULL DEFAULT 'ENABLED',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_category_code (category_code),
  KEY idx_parent_status (parent_id, status, sort_order)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE product_spu (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  spu_no VARCHAR(64) NOT NULL,
  cache_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  category_id BIGINT UNSIGNED NOT NULL,
  product_name VARCHAR(255) NOT NULL,
  subtitle VARCHAR(512) NULL,
  description TEXT NULL,
  main_image VARCHAR(512) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'DRAFT',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_spu_no (spu_no),
  KEY idx_category_status (category_id, status),
  KEY idx_status_created (status, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE product_sku (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  sku_no VARCHAR(64) NOT NULL,
  spu_id BIGINT UNSIGNED NOT NULL,
  sku_code VARCHAR(64) NOT NULL,
  sku_name VARCHAR(255) NOT NULL,
  attributes JSON NULL,
  sale_price BIGINT UNSIGNED NOT NULL,
  market_price BIGINT UNSIGNED NOT NULL,
  currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
  weight_gram INT UNSIGNED NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'ENABLED',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_sku_no (sku_no),
  UNIQUE KEY uk_sku_code (sku_code),
  KEY idx_spu_status (spu_id, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE cart_main (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'ACTIVE',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_cart_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE cart_item (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  cart_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  quantity INT UNSIGNED NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_cart_sku (cart_id, sku_id),
  KEY idx_cart_selected (cart_id, selected),
  CONSTRAINT fk_cart_item_cart FOREIGN KEY (cart_id) REFERENCES cart_main(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
```

### 23.3 库存模块

``` sql
CREATE TABLE inventory_stock (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  sku_id BIGINT UNSIGNED NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL DEFAULT 'DEFAULT',
  total_stock BIGINT UNSIGNED NOT NULL DEFAULT 0,
  available_stock BIGINT UNSIGNED NOT NULL DEFAULT 0,
  reserved_stock BIGINT UNSIGNED NOT NULL DEFAULT 0,
  seckill_locked_stock BIGINT UNSIGNED NOT NULL DEFAULT 0,
  sold_stock BIGINT UNSIGNED NOT NULL DEFAULT 0,
  version BIGINT UNSIGNED NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_sku_warehouse (sku_id, warehouse_code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inventory_reservation (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  reservation_no VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  biz_type VARCHAR(32) NOT NULL,
  biz_no VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  request_digest BINARY(32) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'RESERVED',
  expire_at DATETIME(3) NULL,
  confirmed_at DATETIME(3) NULL,
  released_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_reservation_no (reservation_no),
  UNIQUE KEY uk_reservation_biz (biz_type, biz_no),
  KEY idx_reservation_status_expire (status, expire_at),
  KEY idx_reservation_user (user_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inventory_reservation_item (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  reservation_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL DEFAULT 'DEFAULT',
  quantity INT UNSIGNED NOT NULL,
  source_type VARCHAR(32) NOT NULL,
  seckill_session_id BIGINT UNSIGNED NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_reservation_sku (reservation_id, sku_id, warehouse_code),
  KEY idx_sku_warehouse (sku_id, warehouse_code),
  CONSTRAINT fk_reservation_item FOREIGN KEY (reservation_id) REFERENCES inventory_reservation(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inventory_ledger (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  ledger_no VARCHAR(64) NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL,
  biz_type VARCHAR(32) NOT NULL,
  biz_no VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  operation_type VARCHAR(32) NOT NULL,
  quantity_delta BIGINT NOT NULL,
  available_before BIGINT UNSIGNED NOT NULL,
  available_after BIGINT UNSIGNED NOT NULL,
  reserved_before BIGINT UNSIGNED NOT NULL,
  reserved_after BIGINT UNSIGNED NOT NULL,
  total_before BIGINT UNSIGNED NOT NULL,
  total_after BIGINT UNSIGNED NOT NULL,
  sold_before BIGINT UNSIGNED NOT NULL,
  sold_after BIGINT UNSIGNED NOT NULL,
  locked_before BIGINT UNSIGNED NOT NULL,
  locked_after BIGINT UNSIGNED NOT NULL,
  UNIQUE KEY uk_stock_step (biz_type,biz_no,operation_type,warehouse_code,sku_id),
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_ledger_no (ledger_no),
  KEY idx_sku_created (sku_id, warehouse_code, created_at),
  KEY idx_biz (biz_type, biz_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inventory_adjustment (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  adjustment_no VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  request_digest BINARY(32) NOT NULL,
  operator_id BIGINT UNSIGNED NOT NULL,
  reason VARCHAR(500) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (adjustment_no),
  UNIQUE KEY uk_adjustment_id (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inventory_adjustment_item (
  adjustment_no VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  delta BIGINT NOT NULL,
  PRIMARY KEY (adjustment_no,warehouse_code,sku_id),
  FOREIGN KEY (adjustment_no) REFERENCES inventory_adjustment(adjustment_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inventory_seckill_quota (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  session_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL DEFAULT 'DEFAULT',
  total_quota BIGINT UNSIGNED NOT NULL,
  available_quota BIGINT UNSIGNED NOT NULL,
  reserved_quota BIGINT UNSIGNED NOT NULL DEFAULT 0,
  sold_quota BIGINT UNSIGNED NOT NULL DEFAULT 0,
  released_quota BIGINT UNSIGNED NOT NULL DEFAULT 0,
  status VARCHAR(32) NOT NULL DEFAULT 'OPEN',
  close_version BIGINT UNSIGNED NOT NULL DEFAULT 0,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_session_sku (session_id, sku_id, warehouse_code),
  KEY idx_quota_status (status, session_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
```

### 23.4 订单模块

``` sql
CREATE TABLE order_quote (
 quote_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
 user_id BIGINT UNSIGNED NOT NULL,
 address_id BIGINT UNSIGNED NOT NULL,
 source VARCHAR(16) NOT NULL,
 items_snapshot JSON NOT NULL,
 goods_amount BIGINT UNSIGNED NOT NULL,
 freight_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
 currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
 issued_at DATETIME(3) NOT NULL,
 expires_at DATETIME(3) NOT NULL,
 KEY idx_user_expire(user_id,expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE order_main (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  order_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  order_type VARCHAR(32) NOT NULL,
  quote_id VARCHAR(64) NULL,
  request_digest BINARY(32) NOT NULL,
  remark VARCHAR(500) NULL,
  create_failure_code VARCHAR(64) NULL,
  close_reason VARCHAR(32) NULL,
  release_phase VARCHAR(16) NOT NULL DEFAULT 'NONE',
  winning_payment_no VARCHAR(64) NULL,
  refund_deadline DATETIME(3) NULL,
  freight_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  refunded_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  refunding_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  UNIQUE KEY uk_order_quote (quote_id),
  status VARCHAR(32) NOT NULL,
  idempotency_key VARBINARY(512) NOT NULL,
  address_snapshot JSON NOT NULL,
  goods_amount BIGINT UNSIGNED NOT NULL,
  discount_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  points_used BIGINT UNSIGNED NOT NULL DEFAULT 0,
  points_deduct_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  payable_amount BIGINT UNSIGNED NOT NULL,
  paid_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
  reservation_no VARCHAR(64) NULL,
  point_freeze_no VARCHAR(64) NULL,
  payment_deadline DATETIME(3) NULL,
  paid_at DATETIME(3) NULL,
  closed_at DATETIME(3) NULL,
  version INT UNSIGNED NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_order_no (order_no),
  UNIQUE KEY uk_user_idempotency (user_id, idempotency_key),
  KEY idx_user_status_created (user_id, status, created_at),
  KEY idx_status_deadline (status, payment_deadline),
  KEY idx_reservation_no (reservation_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE order_item (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  order_id BIGINT UNSIGNED NOT NULL,
  spu_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  spu_no VARCHAR(64) NOT NULL,
  sku_no VARCHAR(64) NOT NULL,
  product_name_snapshot VARCHAR(255) NOT NULL,
  sku_name_snapshot VARCHAR(255) NOT NULL,
  image_snapshot VARCHAR(512) NULL,
  unit_price BIGINT UNSIGNED NOT NULL,
  quantity INT UNSIGNED NOT NULL,
  refunded_qty INT UNSIGNED NOT NULL DEFAULT 0,
  refunding_qty INT UNSIGNED NOT NULL DEFAULT 0,
  source_item_id BIGINT UNSIGNED NULL,
  source_version BIGINT UNSIGNED NULL,
  goods_amount BIGINT UNSIGNED NOT NULL,
  discount_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  points_deduct_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  payable_amount BIGINT UNSIGNED NOT NULL,
  currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_order_sku (order_id, sku_id),
  KEY idx_sku (sku_id),
  CONSTRAINT fk_order_item_main FOREIGN KEY (order_id) REFERENCES order_main(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE order_status_log (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  order_id BIGINT UNSIGNED NOT NULL,
  from_status VARCHAR(32) NULL,
  to_status VARCHAR(32) NOT NULL,
  reason VARCHAR(512) NULL,
  operator_type VARCHAR(32) NOT NULL,
  operator_id BIGINT UNSIGNED NULL,
  trace_id VARCHAR(64) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_order_created (order_id, created_at),
  CONSTRAINT fk_order_status_main FOREIGN KEY (order_id) REFERENCES order_main(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE order_cancel_key (
 user_id BIGINT UNSIGNED NOT NULL,
 idempotency_key VARBINARY(128) NOT NULL,
 order_no VARCHAR(64) NOT NULL,
 request_digest BINARY(32) NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY(user_id,order_no,idempotency_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE order_payment_exception (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  order_no VARCHAR(64) NOT NULL,
  payment_no VARCHAR(64) NOT NULL,
  exception_type VARCHAR(32) NOT NULL,
  channel_trade_no VARCHAR(128) NOT NULL,
  amount BIGINT UNSIGNED NULL,
  detail JSON NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'OPEN',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_payment_anomaly (order_no,payment_no,channel_trade_no,exception_type),
  KEY idx_order_status (order_no, status),
  KEY idx_status_created (status, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
```

### 23.5 支付模块

``` sql
CREATE TABLE payment_gate (
 order_no VARCHAR(64) PRIMARY KEY,
 closing BOOLEAN NOT NULL DEFAULT FALSE,
 active_payment_no VARCHAR(64) NULL,
 winner_trade_id BIGINT UNSIGNED NULL,
 version BIGINT UNSIGNED NOT NULL DEFAULT 0
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_key (
 user_id BIGINT UNSIGNED NOT NULL,
 order_no VARCHAR(64) NOT NULL,
 idempotency_key VARBINARY(512) NOT NULL,
 request_digest BINARY(32) NOT NULL,
 payment_no VARCHAR(64) NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY(user_id,order_no,idempotency_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_trade (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
 channel_code VARCHAR(32) NOT NULL,
 merchant_no VARCHAR(64) NOT NULL,
 environment VARCHAR(16) NOT NULL,
 channel_trade_no VARCHAR(128) NOT NULL,
 payment_no VARCHAR(64) NOT NULL,
 order_no VARCHAR(64) NOT NULL,
 amount BIGINT UNSIGNED NOT NULL,
 currency_code CHAR(3) NOT NULL,
 paid_at DATETIME(3) NOT NULL,
 confirmed_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_trade(channel_code,merchant_no,environment,channel_trade_no),
 KEY idx_trade_order(order_no,id),
 KEY idx_trade_payment(payment_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_mock_channel (
 request_no VARCHAR(128) PRIMARY KEY,
 payment_no VARCHAR(64) NOT NULL UNIQUE,
 order_no VARCHAR(64) NOT NULL,
 amount BIGINT UNSIGNED NOT NULL,
 environment VARCHAR(16) NOT NULL,
 expires_at DATETIME(3) NOT NULL,
 status VARCHAR(16) NOT NULL,
 occurred_at DATETIME(3) NOT NULL,
 scenario VARCHAR(32) NULL,
 due_at DATETIME(3) NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_mock_operation (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
 operation_no VARCHAR(64) NOT NULL UNIQUE,
 operator_id BIGINT UNSIGNED NOT NULL,
 payment_no VARCHAR(64) NOT NULL,
 idempotency_key VARBINARY(512) NOT NULL,
 request_digest BINARY(32) NOT NULL,
 scenario VARCHAR(32) NOT NULL,
 delay_ms INT UNSIGNED NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_control(operator_id,payment_no,idempotency_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_order (
  manual_at DATETIME(3) NULL,
  check_token VARCHAR(64) NULL,
  check_until DATETIME(3) NULL,
  KEY idx_due(next_check_at,check_until),
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  payment_no VARCHAR(64) NOT NULL,
  request_digest BINARY(32) NOT NULL,
  unknown_since DATETIME(3) NULL,
  next_check_at DATETIME(3) NULL,
  order_id BIGINT UNSIGNED NOT NULL,
  order_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  amount BIGINT UNSIGNED NOT NULL,
  paid_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
  channel_code VARCHAR(32) NOT NULL,
  channel_trade_no VARCHAR(128) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'INIT',
  idempotency_key VARBINARY(512) NOT NULL,
  expire_at DATETIME(3) NULL,
  paid_at DATETIME(3) NULL,
  closed_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_payment_no (payment_no),
  UNIQUE KEY uk_payment_idempotency (user_id,order_no,idempotency_key),
  KEY idx_order_status (order_id, status),
  KEY idx_channel_trade (channel_trade_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE payment_attempt (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  payment_id BIGINT UNSIGNED NOT NULL,
  attempt_no VARCHAR(64) NOT NULL,
  channel_code VARCHAR(32) NOT NULL,
  channel_request_no VARCHAR(128) NOT NULL,
  request_data JSON NULL,
  response_data JSON NULL,
  status VARCHAR(32) NOT NULL,
  error_message VARCHAR(512) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_attempt_no (attempt_no),
  UNIQUE KEY uk_channel_request (channel_code, channel_request_no),
  KEY idx_payment_created (payment_id, created_at),
  CONSTRAINT fk_payment_attempt FOREIGN KEY (payment_id) REFERENCES payment_order(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE payment_mock_delivery (
 operation_no VARCHAR(64) PRIMARY KEY,
 payment_no VARCHAR(64) NOT NULL,
 position_no INT UNSIGNED NOT NULL DEFAULT 0,
 attempts INT UNSIGNED NOT NULL DEFAULT 0,
 status VARCHAR(16) NOT NULL DEFAULT 'PENDING',
 next_at DATETIME(3) NOT NULL,
 lease_token VARCHAR(64) NULL,
 KEY idx_delivery(status,next_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE payment_callback_conflict (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
 fingerprint BINARY(32) NOT NULL UNIQUE,
 reason VARCHAR(64) NOT NULL,
 received_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE order_payment_review (
 event_id VARCHAR(64) PRIMARY KEY,
 order_no VARCHAR(64) NOT NULL,
 payment_no VARCHAR(64) NOT NULL,
 channel_trade_no VARCHAR(128) NOT NULL,
 reason VARCHAR(64) NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_review(payment_no,channel_trade_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_callback_log (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  channel_code VARCHAR(32) NOT NULL,
  channel_event_id VARCHAR(128) NULL,
  callback_fingerprint BINARY(32) NOT NULL,
  payment_no VARCHAR(64) NULL,
  callback_kind VARCHAR(16) NOT NULL,
  refund_no VARCHAR(64) NULL,
  KEY idx_callback_refund (refund_no),
  channel_trade_no VARCHAR(128) NULL,
  signature_verified TINYINT NOT NULL DEFAULT 0,
  process_status VARCHAR(32) NOT NULL DEFAULT 'RECEIVED',
  payload JSON NOT NULL,
  received_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  processed_at DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_callback_fingerprint (channel_code, callback_fingerprint),
  UNIQUE KEY uk_channel_event (channel_code, channel_event_id),
  KEY idx_callback_payment (payment_no),
  KEY idx_callback_trade (channel_trade_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE payment_refund (
  active_request VARCHAR(64), manual_at DATETIME(3), failure_code VARCHAR(64), failed_at DATETIME(3),
  check_token VARCHAR(64), KEY due_refund(status,next_check_at),
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  refund_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  refund_kind VARCHAR(32) NOT NULL,
  request_digest BINARY(32) NOT NULL,
  source_trade_id BIGINT UNSIGNED NOT NULL,
  accepted_at DATETIME(3) NULL,
  unknown_since DATETIME(3) NULL,
  next_check_at DATETIME(3) NULL,
  auto_retries INT UNSIGNED NOT NULL DEFAULT 0,
  payment_id BIGINT UNSIGNED NOT NULL,
  order_id BIGINT UNSIGNED NOT NULL,
  order_no VARCHAR(64) NOT NULL,
  refund_amount BIGINT UNSIGNED NOT NULL,
  currency_code CHAR(3) NOT NULL DEFAULT 'CNY',
  reason VARCHAR(512) NULL,
  channel_refund_no VARCHAR(128) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'PENDING',
  idempotency_key VARBINARY(512) NOT NULL,
  succeeded_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_refund_no (refund_no),
  UNIQUE KEY uk_refund_idempotency (user_id,refund_kind,idempotency_key),
  KEY idx_refund_trade (source_trade_id, status),
  KEY idx_refund_payment (payment_id, status),
  KEY idx_refund_order (order_id, created_at),
  CONSTRAINT fk_refund_payment FOREIGN KEY (payment_id) REFERENCES payment_order(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
```

#### TRD-007 退款执行与恢复

下列 order_refund、order_refund_item、order_refund_credit、refund_review、order_refund_receipt 归 Order，其余归 Payment。next_sync 是审核执行和结果回查任务。receipt 关联 Inbox，待关联事实按 next_check_at 重查。payment_refund.active_request 指向当前尝试，next_check_at 兼作领取到期时间，check_token 防止旧查证覆盖新结果。SYSTEM 保留原退款号，manual_at 标记人工跟进。MOCK 按请求号隔离各次尝试。

``` sql
CREATE TABLE order_refund (
 refund_no VARCHAR(64) PRIMARY KEY, user_id BIGINT UNSIGNED NOT NULL, order_no VARCHAR(64) NOT NULL, payment_no VARCHAR(64) NOT NULL,
 refund_kind VARCHAR(16) NOT NULL, refund_type VARCHAR(16) NULL, reason VARCHAR(500), status VARCHAR(32) NOT NULL,
 refund_amount BIGINT UNSIGNED NOT NULL, request_digest BINARY(32), idempotency_key VARBINARY(128),
 failure_code VARCHAR(64), reapply_until DATETIME(3), created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 next_sync DATETIME(3), UNIQUE KEY uk_application(user_id,idempotency_key), KEY due_sync(next_sync), KEY by_order(order_no,created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE order_refund_item (
 refund_no VARCHAR(64) NOT NULL, order_item_id BIGINT UNSIGNED NOT NULL, quantity INT UNSIGNED NOT NULL,
 unit_price BIGINT UNSIGNED NOT NULL, amount BIGINT UNSIGNED NOT NULL, extension_qty INT UNSIGNED NOT NULL DEFAULT 0,
 PRIMARY KEY(refund_no,order_item_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE order_refund_credit (
 refund_no VARCHAR(64) NOT NULL, source_no VARCHAR(64) NOT NULL, order_item_id BIGINT UNSIGNED NOT NULL, quantity INT UNSIGNED NOT NULL,
 PRIMARY KEY(refund_no,source_no,order_item_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE refund_review (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, refund_no VARCHAR(64) NOT NULL UNIQUE,
 reviewer_id BIGINT UNSIGNED NOT NULL, decision VARCHAR(16) NOT NULL, reason VARCHAR(500) NOT NULL,
 reject_reason_code VARCHAR(64), reject_reason VARCHAR(500), internal_remark VARCHAR(1000),
 reviewed_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3), idempotency_key VARBINARY(128) NOT NULL, request_digest BINARY(32) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE order_refund_receipt (
 event_id VARCHAR(64) PRIMARY KEY, refund_no VARCHAR(64) NOT NULL, payload JSON NOT NULL, status VARCHAR(16) NOT NULL,
 next_check_at DATETIME(3), KEY due_receipt(next_check_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE refund_attempt (
 attempt_no VARCHAR(64) PRIMARY KEY, channel_code VARCHAR(32) NOT NULL, channel_request_no VARCHAR(64) NOT NULL,
 refund_no VARCHAR(64) NOT NULL, attempt_kind VARCHAR(16) NOT NULL, status VARCHAR(32) NOT NULL,
 error_code VARCHAR(64), request_digest BINARY(32) NOT NULL, created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_request(channel_code,channel_request_no), KEY refund_idx(refund_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE payment_refund_operation (
 id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, operation_no VARCHAR(64) NOT NULL UNIQUE, refund_no VARCHAR(64) NOT NULL,
 operator_id BIGINT UNSIGNED NOT NULL, action VARCHAR(32) NOT NULL, reason VARCHAR(500) NOT NULL, idempotency_key VARBINARY(128) NOT NULL,
 request_digest BINARY(32) NOT NULL, result VARCHAR(32) NOT NULL, created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_operation(operator_id,action,refund_no,idempotency_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE payment_mock_refund (
 request_no VARCHAR(64) PRIMARY KEY, refund_no VARCHAR(64) NOT NULL, environment VARCHAR(16) NOT NULL,
 status VARCHAR(32) NOT NULL, amount BIGINT UNSIGNED NOT NULL, occurred_at DATETIME(3) NOT NULL,
 due_at DATETIME(3), retryable BOOLEAN NOT NULL DEFAULT TRUE, resolved BOOLEAN NOT NULL DEFAULT TRUE,
 KEY refund_idx(refund_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE payment_refund_delivery (
 operation_no VARCHAR(64) NOT NULL, position_no INT NOT NULL, notice JSON NOT NULL, attempts INT NOT NULL DEFAULT 0,
 status VARCHAR(16) NOT NULL DEFAULT 'PENDING', next_at DATETIME(3) NOT NULL, lease_token VARCHAR(64),
 PRIMARY KEY(operation_no,position_no), KEY due_delivery(status,next_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
```

### 23.6 秒杀模块

``` sql
CREATE TABLE seckill_activity (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  publish_task_no VARCHAR(64) NULL,
  published_at DATETIME(3) NULL,
  activity_no VARCHAR(64) NOT NULL,
  activity_name VARCHAR(128) NOT NULL,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  start_at DATETIME(3) NOT NULL,
  end_at DATETIME(3) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'DRAFT',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_activity_no (activity_no),
  KEY idx_activity_status_time (status, start_at, end_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE seckill_session (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  session_no VARCHAR(64) NOT NULL,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  epoch BIGINT UNSIGNED NOT NULL DEFAULT 1,
  warmed_at DATETIME(3) NULL,
  admission_enabled TINYINT UNSIGNED NOT NULL DEFAULT 0,
  activity_id BIGINT UNSIGNED NOT NULL,
  start_at DATETIME(3) NOT NULL,
  end_at DATETIME(3) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'DRAFT',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_session_no (session_no),
  UNIQUE KEY uk_activity_start (activity_id, start_at),
  KEY idx_session_status_time (status, start_at, end_at),
  CONSTRAINT fk_seckill_session_activity FOREIGN KEY (activity_id) REFERENCES seckill_activity(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE seckill_session_sku (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  session_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  seckill_price BIGINT UNSIGNED NOT NULL,
  planned_quota BIGINT UNSIGNED NOT NULL,
  per_user_limit INT UNSIGNED NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'ENABLED',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_session_sku (session_id, sku_id),
  CONSTRAINT fk_session_sku FOREIGN KEY (session_id) REFERENCES seckill_session(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE seckill_request (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  request_no VARCHAR(64) NOT NULL,
  session_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  quantity INT UNSIGNED NOT NULL,
  request_key VARBINARY(128) NOT NULL,
  request_digest BINARY(32) NOT NULL,
  snapshot_digest BINARY(32) NOT NULL,
  session_version BIGINT UNSIGNED NOT NULL,
  epoch BIGINT UNSIGNED NOT NULL,
  address_id BIGINT UNSIGNED NOT NULL,
  address_snapshot JSON NOT NULL,
  sku_snapshot JSON NOT NULL,
  unit_price BIGINT UNSIGNED NOT NULL,
  currency_code CHAR(3) NOT NULL,
  trace_id VARCHAR(64) NOT NULL,
  event_id CHAR(36) NOT NULL,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  locked_until DATETIME(3) NULL,
  order_no VARCHAR(64) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'PREPARED',
  failure_code VARCHAR(64) NULL,
  accepted_at DATETIME(3) NULL,
  processed_at DATETIME(3) NULL,
  compensated_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_request_no (request_no),
  UNIQUE KEY uk_request_order (order_no),
  UNIQUE KEY uk_request_event (event_id),
  KEY idx_request_recovery (status, locked_until),
  UNIQUE KEY uk_user_request (user_id, session_id, request_key),
  KEY idx_session_status (session_id, status, accepted_at),
  KEY idx_user_session (user_id, session_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE seckill_user_quota (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  session_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  limit_qty INT UNSIGNED NOT NULL,
  reserved_qty INT UNSIGNED NOT NULL DEFAULT 0,
  purchased_qty INT UNSIGNED NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_user_session_sku (session_id, sku_id, user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
```

### 23.7 积分与等级模块

``` sql
CREATE TABLE point_account (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  available_points BIGINT UNSIGNED NOT NULL DEFAULT 0,
  frozen_points BIGINT UNSIGNED NOT NULL DEFAULT 0,
  total_earned_points BIGINT UNSIGNED NOT NULL DEFAULT 0,
  total_spent_points BIGINT UNSIGNED NOT NULL DEFAULT 0,
  version INT UNSIGNED NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_point_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE point_freeze (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  freeze_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  biz_type VARCHAR(32) NOT NULL,
  biz_no VARCHAR(64) NOT NULL,
  points BIGINT UNSIGNED NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'FROZEN',
  idempotency_key VARCHAR(128) NOT NULL,
  consumed_at DATETIME(3) NULL,
  released_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_freeze_no (freeze_no),
  UNIQUE KEY uk_freeze_biz (biz_type, biz_no),
  UNIQUE KEY uk_freeze_idempotency (idempotency_key),
  KEY idx_freeze_user_status (user_id, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE point_ledger (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  ledger_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  change_type VARCHAR(32) NOT NULL,
  points BIGINT UNSIGNED NOT NULL,
  delta_available BIGINT NOT NULL,
  delta_frozen BIGINT NOT NULL,
  available_before BIGINT UNSIGNED NOT NULL,
  available_after BIGINT UNSIGNED NOT NULL,
  frozen_before BIGINT UNSIGNED NOT NULL,
  frozen_after BIGINT UNSIGNED NOT NULL,
  source_type VARCHAR(32) NOT NULL,
  source_no VARCHAR(64) NOT NULL,
  idempotency_key VARCHAR(128) NOT NULL,
  remark VARCHAR(512) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_point_ledger_no (ledger_no),
  UNIQUE KEY uk_point_idempotency (idempotency_key),
  KEY idx_point_user_created (user_id, created_at),
  KEY idx_point_source (source_type, source_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE level_rule_version (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  version_code VARCHAR(64) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'DRAFT',
  effective_from DATETIME(3) NOT NULL,
  effective_to DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_level_version (version_code),
  KEY idx_level_version_status (status, effective_from)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE level_rule (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  rule_version_id BIGINT UNSIGNED NOT NULL,
  level_code VARCHAR(32) NOT NULL,
  level_name VARCHAR(64) NOT NULL,
  min_contribution_amount BIGINT UNSIGNED NOT NULL,
  weight BIGINT UNSIGNED NOT NULL,
  sort_order INT NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_version_level (rule_version_id, level_code),
  UNIQUE KEY uk_version_threshold (rule_version_id, min_contribution_amount),
  CONSTRAINT fk_level_rule_version FOREIGN KEY (rule_version_id) REFERENCES level_rule_version(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE level_user (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  rule_version_id BIGINT UNSIGNED NOT NULL,
  level_code VARCHAR(32) NOT NULL,
  level_name VARCHAR(64) NOT NULL,
  contribution_amount BIGINT UNSIGNED NOT NULL DEFAULT 0,
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_level_user (user_id),
  KEY idx_level_code (level_code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE level_contribution_ledger (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  source_type VARCHAR(32) NOT NULL,
  source_no VARCHAR(64) NOT NULL,
  change_amount BIGINT NOT NULL,
  contribution_before BIGINT UNSIGNED NOT NULL,
  contribution_after BIGINT UNSIGNED NOT NULL,
  idempotency_key VARCHAR(128) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_contribution_idempotency (idempotency_key),
  KEY idx_contribution_user (user_id, created_at),
  KEY idx_contribution_source (source_type, source_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE level_change_log (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NOT NULL,
  from_level_code VARCHAR(32) NULL,
  to_level_code VARCHAR(32) NOT NULL,
  rule_version_id BIGINT UNSIGNED NOT NULL,
  contribution_amount BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_level_change_user (user_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
```

### 23.8 抽奖模块

``` sql
CREATE TABLE lottery_activity (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  activity_no VARCHAR(64) NOT NULL,
  activity_name VARCHAR(128) NOT NULL,
  description VARCHAR(512) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'DRAFT',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_lottery_activity_no (activity_no),
  KEY idx_lottery_activity_status (status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE lottery_session (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  session_no VARCHAR(64) NOT NULL,
  activity_id BIGINT UNSIGNED NOT NULL,
  start_at DATETIME(3) NOT NULL,
  end_at DATETIME(3) NOT NULL,
  planned_winner_count INT UNSIGNED NOT NULL,
  reward_points BIGINT UNSIGNED NOT NULL,
  publish_delay_seconds INT UNSIGNED NOT NULL DEFAULT 300,
  status VARCHAR(32) NOT NULL DEFAULT 'PENDING',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_lottery_session_no (session_no),
  UNIQUE KEY uk_lottery_activity_start (activity_id, start_at),
  KEY idx_lottery_session_status (status, end_at),
  CONSTRAINT fk_lottery_session_activity FOREIGN KEY (activity_id) REFERENCES lottery_activity(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE lottery_participation (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  session_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  nickname_snapshot VARCHAR(64) NOT NULL,
  level_code_snapshot VARCHAR(32) NOT NULL,
  level_name_snapshot VARCHAR(64) NOT NULL,
  weight_snapshot BIGINT UNSIGNED NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'VALID',
  joined_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_lottery_participation (session_id, user_id),
  KEY idx_lottery_user (user_id, joined_at),
  CONSTRAINT fk_lottery_participation_session FOREIGN KEY (session_id) REFERENCES lottery_session(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE lottery_draw (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  draw_no VARCHAR(64) NOT NULL,
  session_id BIGINT UNSIGNED NOT NULL,
  algorithm_version VARCHAR(32) NOT NULL,
  participant_count INT UNSIGNED NOT NULL,
  winner_count INT UNSIGNED NOT NULL,
  participant_snapshot_hash BINARY(32) NOT NULL,
  seed_commitment VARCHAR(128) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'HIDDEN',
  drawn_at DATETIME(3) NOT NULL,
  publish_at DATETIME(3) NOT NULL,
  published_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_draw_no (draw_no),
  UNIQUE KEY uk_draw_session (session_id),
  KEY idx_draw_publish (status, publish_at),
  CONSTRAINT fk_lottery_draw_session FOREIGN KEY (session_id) REFERENCES lottery_session(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE lottery_winner (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  draw_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  `rank` INT UNSIGNED NOT NULL,
  nickname_snapshot VARCHAR(64) NOT NULL,
  level_code_snapshot VARCHAR(32) NOT NULL,
  level_name_snapshot VARCHAR(64) NOT NULL,
  weight_snapshot BIGINT UNSIGNED NOT NULL,
  reward_points BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_draw_user (draw_id, user_id),
  UNIQUE KEY uk_draw_rank (draw_id, `rank`),
  CONSTRAINT fk_lottery_winner_draw FOREIGN KEY (draw_id) REFERENCES lottery_draw(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE lottery_reward (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  reward_no VARCHAR(64) NOT NULL,
  draw_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  points BIGINT UNSIGNED NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'PENDING',
  idempotency_key VARCHAR(128) NOT NULL,
  point_ledger_no VARCHAR(64) NULL,
  retry_count INT UNSIGNED NOT NULL DEFAULT 0,
  last_error VARCHAR(512) NULL,
  granted_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_reward_no (reward_no),
  UNIQUE KEY uk_reward_draw_user (draw_id, user_id),
  UNIQUE KEY uk_reward_idempotency (idempotency_key),
  KEY idx_reward_status (status, created_at),
  CONSTRAINT fk_lottery_reward_draw FOREIGN KEY (draw_id) REFERENCES lottery_draw(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
```

### 23.9 风控、通知、审计和配置模块

``` sql
CREATE TABLE risk_blacklist (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  subject_type VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  subject_value VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  reason VARCHAR(512) NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'ACTIVE',
  starts_at DATETIME(3) NOT NULL,
  expires_at DATETIME(3) NULL,
  operator_id BIGINT UNSIGNED NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_blacklist_subject (subject_type, subject_value, status),
  KEY idx_blacklist_expire (status, expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE risk_rule (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  rule_code VARCHAR(64) NOT NULL,
  rule_name VARCHAR(128) NOT NULL,
  dimension VARCHAR(32) NOT NULL,
  window_seconds INT UNSIGNED NOT NULL,
  max_requests INT UNSIGNED NOT NULL,
  action VARCHAR(32) NOT NULL,
  config JSON NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'ENABLED',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_risk_rule_code (rule_code),
  KEY idx_risk_rule_status (status, dimension)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE risk_access_log (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  user_id BIGINT UNSIGNED NULL,
  ip_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  account_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  realm VARCHAR(16) NOT NULL,
  request_id VARCHAR(64) NOT NULL,
  device_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  scene VARCHAR(64) NOT NULL,
  rule_code VARCHAR(64) NULL,
  decision VARCHAR(32) NOT NULL,
  reason VARCHAR(512) NULL,
  trace_id VARCHAR(64) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_risk_user_created (user_id, created_at),
  KEY idx_risk_scene_decision (scene, decision, created_at),
  KEY idx_risk_ip_created (ip_hash, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;


CREATE TABLE notify_template (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  template_code VARCHAR(64) NOT NULL,
  channel_code VARCHAR(32) NOT NULL,
  title_template VARCHAR(255) NULL,
  content_template TEXT NOT NULL,
  version INT UNSIGNED NOT NULL DEFAULT 1,
  status VARCHAR(32) NOT NULL DEFAULT 'ENABLED',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_notify_template_version (template_code, channel_code, version),
  KEY idx_notify_template_status (status, channel_code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE notify_message (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  message_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  channel_code VARCHAR(32) NOT NULL,
  template_code VARCHAR(64) NOT NULL,
  biz_type VARCHAR(32) NOT NULL,
  biz_no VARCHAR(64) NOT NULL,
  payload JSON NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'PENDING',
  retry_count INT UNSIGNED NOT NULL DEFAULT 0,
  scheduled_at DATETIME(3) NOT NULL,
  sent_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_notify_message_no (message_no),
  KEY idx_notify_status_schedule (status, scheduled_at),
  KEY idx_notify_user_created (user_id, created_at),
  KEY idx_notify_biz (biz_type, biz_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE notify_delivery_log (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  message_id BIGINT UNSIGNED NOT NULL,
  provider_message_id VARCHAR(128) NULL,
  status VARCHAR(32) NOT NULL,
  response_data JSON NULL,
  error_message VARCHAR(512) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_notify_delivery_message (message_id, created_at),
  KEY idx_notify_provider_message (provider_message_id),
  CONSTRAINT fk_notify_delivery_message FOREIGN KEY (message_id) REFERENCES notify_message(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE audit_operation_log (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  operator_type VARCHAR(32) NOT NULL,
  operator_id BIGINT UNSIGNED NULL,
  module VARCHAR(64) NOT NULL,
  action VARCHAR(64) NOT NULL,
  target_type VARCHAR(64) NOT NULL,
  target_id VARCHAR(64) NOT NULL,
  before_data JSON NULL,
  after_data JSON NULL,
  trace_id VARCHAR(64) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_audit_operator (operator_id, created_at),
  KEY idx_audit_module_action (module, action, created_at),
  KEY idx_audit_target (target_type, target_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE config_item (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  config_key VARCHAR(128) NOT NULL,
  config_value JSON NOT NULL,
  description VARCHAR(512) NULL,
  version INT UNSIGNED NOT NULL DEFAULT 1,
  status VARCHAR(32) NOT NULL DEFAULT 'ENABLED',
  updated_by BIGINT UNSIGNED NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_config_key (config_key),
  KEY idx_config_status (status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
```

### 23.10 基础设施模块

``` sql
CREATE TABLE outbox_events (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  event_id CHAR(36) NOT NULL,
  event_type VARCHAR(128) NOT NULL,
  producer VARCHAR(64) NOT NULL,
  occurred_at DATETIME(3) NOT NULL,
  event_version INT UNSIGNED NOT NULL DEFAULT 1,
  aggregate_type VARCHAR(64) NOT NULL,
  aggregate_id VARCHAR(64) NOT NULL,
  aggregate_version BIGINT UNSIGNED NULL,
  routing_key VARCHAR(128) NOT NULL,
  trace_id VARCHAR(64) NULL,
  payload JSON NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'NEW',
  locked_by VARCHAR(128) NULL,
  locked_until DATETIME(3) NULL,
  claim_version BIGINT UNSIGNED NOT NULL DEFAULT 0,
  retry_count INT UNSIGNED NOT NULL DEFAULT 0,
  next_retry_at DATETIME(3) NULL,
  published_at DATETIME(3) NULL,
  last_error VARCHAR(512) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_event_id (event_id),
  KEY idx_outbox_lease (status, locked_until),
  KEY idx_outbox_status_retry (status, next_retry_at),
  KEY idx_outbox_aggregate (aggregate_type, aggregate_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE inbox_events (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  consumer_name VARCHAR(128) NOT NULL,
  event_id CHAR(36) NOT NULL,
  event_type VARCHAR(128) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'PROCESSING',
  error_message VARCHAR(512) NULL,
  processed_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_consumer_event (consumer_name, event_id),
  KEY idx_inbox_status (status, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE idempotent_records (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  scope VARBINARY(512) NOT NULL,
  idempotency_key VARBINARY(512) NOT NULL,
  request_hash BINARY(32) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'IN_PROGRESS',
  response_code VARCHAR(64) NULL,
  response_body JSON NULL,
  expires_at DATETIME(3) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_scope_key (scope, idempotency_key),
  KEY idx_idempotent_expire (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE worker_tasks (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  task_no VARCHAR(64) NOT NULL,
  task_key VARBINARY(512) NOT NULL,
  task_type VARCHAR(64) NOT NULL,
  biz_key VARCHAR(128) NOT NULL,
  payload JSON NOT NULL,
  request_hash BINARY(32) NOT NULL,
  trace_id VARCHAR(64) NULL,
  claim_version BIGINT UNSIGNED NOT NULL DEFAULT 0,
  status VARCHAR(32) NOT NULL DEFAULT 'PENDING',
  attempts INT UNSIGNED NOT NULL DEFAULT 0,
  max_attempts INT UNSIGNED NOT NULL,
  next_run_at DATETIME(3) NOT NULL,
  locked_by VARCHAR(128) NULL,
  locked_until DATETIME(3) NULL,
  last_error VARCHAR(512) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_task_no (task_no),
  UNIQUE KEY uk_task_key (task_key),
  KEY idx_task_run (status, next_run_at),
  KEY idx_task_lock (status, locked_until),
  KEY idx_task_type_run (task_type, status, next_run_at),
  KEY idx_task_type_lock (task_type, status, locked_until)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
```

------------------------------------------------------------------------

### 23.11 行内不变量触发器（MySQL 8.0.12+）

本节是 §23.2～23.10 建表设计的组成部分，各表迁移必须同时安装对应的 BEFORE INSERT 和 BEFORE UPDATE 触发器，禁止只复制 CREATE TABLE。以本节取代原 8 项 CHECK；即使部署到较新版本也统一使用该实现，不维护两套约束。触发器仅校验 NEW 行并拒绝非法值，不自动修正值、不查询其他业务表、不写日志或发消息。

| 表 | 保留的行内不变量 | 实施任务 |
| --- | --- | --- |
| cart_item | quantity BETWEEN 1 AND 999 | BAS-006 |
| inventory_stock | 总库存 = 可用 + 预占 + 秒杀锁定 + 已售 | TRD-002 |
| inventory_reservation_item | quantity 在 1～999 | TRD-002 |
| inventory_adjustment_item | delta 非零 | TRD-002 |
| inventory_seckill_quota | 总配额 = 可用 + 预占 + 已售 + 已释放 | SEC-003 |
| order_item | quantity > 0 | TRD-003 |
| outbox_events | 正事件版本、合法状态、PUBLISHING 租约非空/其余租约为空 | FND-004 |

SQL 中保留原约束名称作为稳定错误标识。IF NOT(COALESCE(..., FALSE)) 对未知值也拒绝；本次原表达式涉及的普通数值/状态字段均 NOT NULL，租约字段显式检查 NULL，未改变业务允许值。库存求和转换为 DECIMAL(65,0)，防止无符号加法中间值溢出；写入列仍为 BIGINT UNSIGNED。严格 SQL 模式为前提：建触发器和所有应用连接均启用 STRICT_TRANS_TABLES，拒绝截断/非法数值，不以 INSERT IGNORE/UPDATE IGNORE 掩盖错误。

以下 DELIMITER 仅供 mysql 客户端执行文档示例；Goose SQL 迁移移除 DELIMITER，并用 StatementBegin/StatementEnd 包裹每个完整 CREATE TRIGGER。下迁移先 DROP TRIGGER IF EXISTS，再删除对应表。迁移账户具备 TRIGGER 及目标环境所需权限，应用账户不得拥有 DDL/触发器删除权限；不写死 root/主机的 DEFINER，必须验证部署账户和备份恢复后的触发器可用性。

```sql
DELIMITER $$
CREATE TRIGGER trg_cart_item_bi
BEFORE INSERT ON cart_item
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.quantity BETWEEN 1 AND 999), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_cart_quantity';
  END IF;
END$$

CREATE TRIGGER trg_cart_item_bu
BEFORE UPDATE ON cart_item
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.quantity BETWEEN 1 AND 999), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_cart_quantity';
  END IF;
END$$

CREATE TRIGGER trg_inventory_stock_bi
BEFORE INSERT ON inventory_stock
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((CAST(NEW.total_stock AS DECIMAL(65,0)) = CAST(NEW.available_stock AS DECIMAL(65,0)) + CAST(NEW.reserved_stock AS DECIMAL(65,0)) + CAST(NEW.seckill_locked_stock AS DECIMAL(65,0)) + CAST(NEW.sold_stock AS DECIMAL(65,0))), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_inventory_balance';
  END IF;
END$$

CREATE TRIGGER trg_inventory_stock_bu
BEFORE UPDATE ON inventory_stock
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((CAST(NEW.total_stock AS DECIMAL(65,0)) = CAST(NEW.available_stock AS DECIMAL(65,0)) + CAST(NEW.reserved_stock AS DECIMAL(65,0)) + CAST(NEW.seckill_locked_stock AS DECIMAL(65,0)) + CAST(NEW.sold_stock AS DECIMAL(65,0))), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_inventory_balance';
  END IF;
END$$

CREATE TRIGGER trg_inventory_reservation_item_bi
BEFORE INSERT ON inventory_reservation_item
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.quantity BETWEEN 1 AND 999), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_reservation_quantity';
  END IF;
END$$

CREATE TRIGGER trg_inventory_reservation_item_bu
BEFORE UPDATE ON inventory_reservation_item
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.quantity BETWEEN 1 AND 999), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_reservation_quantity';
  END IF;
END$$

CREATE TRIGGER trg_inventory_adjustment_item_bi
BEFORE INSERT ON inventory_adjustment_item
FOR EACH ROW
BEGIN
  IF NEW.delta = 0 THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_adjustment_nonzero';
  END IF;
END$$

CREATE TRIGGER trg_inventory_adjustment_item_bu
BEFORE UPDATE ON inventory_adjustment_item
FOR EACH ROW
BEGIN
  IF NEW.delta = 0 THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_adjustment_nonzero';
  END IF;
END$$

CREATE TRIGGER trg_inventory_seckill_quota_bi
BEFORE INSERT ON inventory_seckill_quota
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((CAST(NEW.total_quota AS DECIMAL(65,0)) = CAST(NEW.available_quota AS DECIMAL(65,0)) + CAST(NEW.reserved_quota AS DECIMAL(65,0)) + CAST(NEW.sold_quota AS DECIMAL(65,0)) + CAST(NEW.released_quota AS DECIMAL(65,0))), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_quota_balance';
  END IF;
END$$

CREATE TRIGGER trg_inventory_seckill_quota_bu
BEFORE UPDATE ON inventory_seckill_quota
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((CAST(NEW.total_quota AS DECIMAL(65,0)) = CAST(NEW.available_quota AS DECIMAL(65,0)) + CAST(NEW.reserved_quota AS DECIMAL(65,0)) + CAST(NEW.sold_quota AS DECIMAL(65,0)) + CAST(NEW.released_quota AS DECIMAL(65,0))), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_quota_balance';
  END IF;
END$$

CREATE TRIGGER trg_order_item_bi
BEFORE INSERT ON order_item
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.quantity > 0), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_order_item_quantity';
  END IF;
END$$

CREATE TRIGGER trg_order_item_bu
BEFORE UPDATE ON order_item
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.quantity > 0), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'chk_order_item_quantity';
  END IF;
END$$

CREATE TRIGGER trg_outbox_events_bi
BEFORE INSERT ON outbox_events
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.event_version > 0), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_version';
  END IF;
  IF NOT (COALESCE((NEW.status IN ('NEW','PUBLISHING','RETRY_WAIT','PUBLISHED','DEAD')), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_state';
  END IF;
  IF NOT (COALESCE(((NEW.status = 'PUBLISHING' AND NEW.locked_by IS NOT NULL AND NEW.locked_until IS NOT NULL) OR (NEW.status <> 'PUBLISHING' AND NEW.locked_by IS NULL AND NEW.locked_until IS NULL)), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_lease';
  END IF;
END$$

CREATE TRIGGER trg_outbox_events_bu
BEFORE UPDATE ON outbox_events
FOR EACH ROW
BEGIN
  IF NOT (COALESCE((NEW.event_version > 0), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_version';
  END IF;
  IF NOT (COALESCE((NEW.status IN ('NEW','PUBLISHING','RETRY_WAIT','PUBLISHED','DEAD')), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_state';
  END IF;
  IF NOT (COALESCE(((NEW.status = 'PUBLISHING' AND NEW.locked_by IS NOT NULL AND NEW.locked_until IS NOT NULL) OR (NEW.status <> 'PUBLISHING' AND NEW.locked_by IS NULL AND NEW.locked_until IS NULL)), FALSE)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'ck_outbox_lease';
  END IF;
END$$

DELIMITER ;
```

数据库触发器报错使当前写语句失败；Application 必须回滚整个用例事务，不能捕获后继续提交此前写入。Infrastructure 将已知错误标识转成模块内部错误，客户端映射见 API 契约；不能把原始 SQL 异常透传。

## 24. 测试与验收标准

### 24.0 MySQL 8.0.12 替代保障验收

- FND-003 在独立 8.0.12 库验证测试表触发器及完整文档 DDL（包括 §23.11、带引号的 `rank`）；不得以较新服务端通过替代最低版本证据。触发器不支持 TEMPORARY 表，必须使用独立测试库中的普通测试表。
- 对 8 项原不变量分别执行合法/非法 INSERT 和 UPDATE，断言非法写入被拒绝且原行不变；测试批量写入中途失败、应用事务回滚、最大整数求和，以及 Outbox 合法领取/释放与非法空租约。
- 测试严格 SQL 模式、触发器安装完整性（7 表、14 个触发器）、迁移 up/down/up、备份恢复后的触发器，禁止缺失触发器仍通过验收。
- FND-004/交易/秒杀任务验证真实表、并发争抢和条件更新；同一库存两请求竞争不超卖，故障不留下中间守恒破坏。连接断连和 SKIP LOCKED 仍需验证。
- 本次是设计修订，尚未执行任何上述 SQL；验收证据在各任务完成时记录。

### 24.1 表结构验收

-   所有业务表有唯一模块归属。
-   业务编号和幂等键具备唯一约束。
-   高频查询具备合理索引。
-   金额和积分无浮点字段。
-   跨模块不存在外键。
-   关键流水表不允许物理删除。
-   状态字段具备 Go 侧合法值定义。

### 24.2 事务验收

-   多 SKU 库存预占整体成功或失败。
-   积分冻结失败能够回滚。
-   积分账户变更和流水同事务。
-   支付回调处理和 Outbox 同事务。
-   抽奖开奖、中奖名单和发奖任务同事务。
-   Worker 失败后可恢复处理。

### 24.3 并发验收

-   并发库存扣减不超卖。
-   并发积分扣减不出现负数。
-   重复订单请求不重复创建订单。
-   重复支付回调不重复更新支付状态。
-   同一用户不能重复参与抽奖。
-   同一场次不能重复开奖。
-   同一中奖用户不能重复发奖。

### 24.4 数据核对

定期核对：

``` text
库存主表与库存流水
积分账户与积分流水
订单支付金额与支付记录
退款累计与原支付金额
秒杀配额与库存锁定数量
消费贡献账户与贡献流水
中奖记录与发奖记录
```

差异应生成异常记录和补偿任务，不直接篡改历史流水。

------------------------------------------------------------------------

## 25. 待确认业务规则

  --------------------------------------------------------------------------------
  事项                    当前设计                待确认内容
  ----------------------- ----------------------- --------------------------------
  仓库                    支持 warehouse_code     S2 仅 DEFAULT

  积分抵扣                支持积分冻结和消费      积分兑换金额比例

  等级计算                有效消费贡献            实付、优惠、积分抵扣的具体口径

  退款                    支持部分退款            退款后消费贡献的反向调整方式

  秒杀限购                预占和已购数量分离      未支付关闭恢复，已购不恢复（SEC-001）

  秒杀配额                独立配额记录            活动结束后的释放规则

  抽奖奖励                首期积分奖励            各等级权重和奖励规则

  抽奖参与                一场次一用户一次        是否需要消耗积分

  支付                    多渠道 Adapter          首期实际接入渠道

  用户认证                持久会话已确认          见 BAS-001 身份增量

  管理端权限              独立管理员/RBAC 已确认  见 BAS-001 身份增量
  --------------------------------------------------------------------------------

未确认的规则不能直接固化为数据库约束。

------------------------------------------------------------------------

## 26. 最终设计原则

OrderSys
数据库以模块为边界进行数据隔离，以业务编号和唯一约束保障幂等，以本地事务保障模块内部一致性，以
Outbox、Inbox 和补偿任务实现跨模块最终一致性。

数据库需要完整记录库存变化、订单状态、支付结果、积分变化、消费贡献、抽奖参与、开奖和发奖过程，使关键业务行为可追踪、可核对、可恢复。

**本文件是 OrderSys 数据库结构的唯一权威设计文档。后续 Go
Model、Repository、SQL、Goose
迁移文件和数据库测试均以本文件为基准。任何数据库结构调整都必须先更新本文件，再实施代码变更。**


### FND-003 实测环境补充

本机 MySQL 8.0.12 的全局默认存储引擎实测为 MyISAM。项目连接显式设置会话 default_storage_engine=InnoDB、time_zone='+00:00' 与 STRICT_TRANS_TABLES；建表 SQL（包括迁移测试表）仍必须声明 ENGINE=InnoDB。该设置不修改服务全局配置，不能仅因服务器支持事务而假定所有表可回滚。Goose 元数据表也通过此会话使用 InnoDB。


## BAS-001：S1 数据结构冻结增量（2026-11-13）

以下是后续迁移的完整增量设计，不是已应用迁移。§23 中未覆盖的新增表按本节实现，已有已应用迁移不改写。所有新表 InnoDB；时间 DATETIME(3) UTC，ID BIGINT UNSIGNED；除明确可空字段外均 NOT NULL。本次没有执行 DDL，不宣称 MySQL 8.0.12 运行验收。

### 身份与 RBAC

| 表 | 字段与约束 | 索引 / 所属任务 |
| --- | --- | --- |
| user_session | id PK；user_id；created_at；expires_at（创建+7天，不滑动）；revoked_at NULL；revoke_reason VARCHAR(32) NULL；updated_at | INDEX(user_id,revoked_at)、INDEX(expires_at)；BAS-002 |
| user_refresh_token | id PK；session_id；token_hash BINARY(32)；issued_at；used_at NULL | UNIQUE(token_hash)、INDEX(session_id)；BAS-002 |
| admin_account | id PK；username VARCHAR(32) ascii_bin；password_hash VARCHAR(255)；status VARCHAR(32) NORMAL/DISABLED/LOCKED；last_login_at NULL；created_at/updated_at；deleted_at NULL | UNIQUE(username)，删除后仍占用；BAS-004 |
| admin_session / admin_refresh_token | 与 user_session/user_refresh_token 同构，将 user_id 替换 admin_id；分别归 admin 所有 | 相同索引及会话规则；BAS-004 |
| admin_role | role_code VARCHAR(32) PK；固定 SUPER_ADMIN/PRODUCT_OPERATOR/AUDITOR | BAS-004 |
| admin_permission | permission_code VARCHAR(64) PK；固定 product.read/product.write/audit.read/admin.manage | BAS-004 |
| admin_role_permission | role_code VARCHAR(32)、permission_code VARCHAR(64) | 联合 PK；BAS-004 |
| admin_account_role | admin_id、role_code VARCHAR(32) | 联合 PK；BAS-004 |

会话与主体、Refresh 与会话、RBAC 关系使用同模块外键 ON DELETE RESTRICT。已使用 Refresh 摘要至少保留至会话绝对到期，以区分重放和随机无效 Token。只保留当前摘要会丢失重放撤销能力，不允许该实现。Refresh 原文不落库；随机 32 字节 base64url，摘要 SHA-256。密码使用 bcrypt cost=12（Go x/crypto 已有依赖），同时校验字符/字节上限；哈希只存在身份所属模块，不进入 DTO/审计。

访问令牌声明 sub（主体 ID）、sid（会话 ID）、realm（USER/ADMIN）、iss=ordersys、aud=ordersys-user/ ordersys-admin、jti（每次签发唯一）、iat、exp；算法固定 HS256，两个域独立密钥，配置注入且无内置默认密钥。exp 不晚于会话 expires_at。每次鉴权查询 MySQL 会话及主体状态，撤销不能依赖 Redis 缓存 TTL。禁用/锁定、创建/刷新会话固定先锁主体再锁会话，事务内复核状态，避免禁用竞争产生新有效会话。

### 地址与商品

- user_address 沿用字段；所有增删改/设默认先锁 user_user 当前主体行，再锁地址。统计 deleted_at IS NULL 限额 20；首次创建按有效地址数为零判断并强制默认。删除默认清除标记；设置 false 允许无默认。不依赖 MySQL 8.0.12 的 CHECK。
- product_tree_lock：id TINYINT UNSIGNED PRIMARY KEY，迁移初始化唯一锁行 1。类目写及依赖类目链的写入先锁此行。product_spu.cache_version 为从 1 起的静态详情缓存版本，资料与上下架更新同事务递增。
- product_spu_image：id PK、spu_id、position TINYINT UNSIGNED（1～9）、url VARCHAR(512)；UNIQUE(spu_id,position)，同模块外键到 product_spu。每次 images 全量替换，连续位置从 1 开始；同事务更新 main_image=首张，空数组则 NULL。
- product_category：根 parent_id=0，接口 NULL；level 由父链派生，范围 1～3，禁止环；层级调整锁定受影响树并检查整个子树深度。category_code 全局唯一且软删除不释放。status=ENABLED/DISABLED。
- product_spu：status 使用已有 DRAFT/ON_SALE 两种；unpublish 回到 DRAFT，不新增状态。名称映射 product_name。description 限 UTF-8 65535 字节（TEXT）；SKU attributes 为字符串值对象或 NULL。
- product_sku：ENABLED/DISABLED；sale_price 1～18446744073709551615，market_price 0～同上；currency_code 固定 CNY；weight_gram 可空；不得借价格调整更新库存。BAS-005 迁移按 ADR-008 增加拒绝非法金额/币种/图片位置的行内 INSERT/UPDATE 触发器，不依赖 CHECK；跨行图片数和类目树由模块锁保护。
- cart_main 的 UNIQUE(user_id) 与 cart_item 的 UNIQUE(cart_id,sku_id) 保持；先创建/取得并锁车行，再检查 200 种上限、累加 1～999，更新检查 RowsAffected，超限整体回滚。删除明细为物理删除；车保留。BAS-006 在原数量触发器基础补足 999 上限。

### 审计持久化映射

audit_operation_log 保留 §16/§23 的字段；新增 event_id CHAR(36) ascii_bin NOT NULL UNIQUE、reason VARCHAR(512) NOT NULL、request_id VARCHAR(64) NOT NULL、occurred_at DATETIME(3) NOT NULL。created_at 为消费落库时间；occurred_at 来自事件时间。operator_type ADMIN/BOOTSTRAP；bootstrap 的 operator_id NULL，其余必须有效管理员 ID。字段来自 AdminOperationRecorded.payload，同名映射；trace_id/event_id/occurred_at 来自 envelope。before_data/after_data 只接受白名单 AuditSnapshot，不存密码、Token、邮箱、电话或地址。Inbox 与日志唯一约束双重保障重复消息不重复效果；不对跨模块管理员建外键。

### API 与存储映射

| DTO 字段 | 来源 / 写入 |
| --- | --- |
| account / username | 规范化后 user_user.username 或 admin_account.username；account 仅输入 |
| user_id/admin_id/address_id/category_id/product_id/sku_id/item_id | 所属表 id 十进制字符串；输入另校验 uint64 上限 |
| recipient_name / phone / detail | user_address.receiver_name / receiver_mobile / detail_address |
| is_default、selected | TINYINT 0/1 ↔ JSON boolean |
| category.name / parent_id | category_name / parent_id；0 ↔ NULL |
| product.name / images | product_name / product_spu_image 按 position 排序；main_image 首张派生 |
| sku.currency / attributes | currency_code / JSON（不把 JSON 数字当金额） |
| product.skus | product 模块自有 SKU；公开详情过滤不可售 SKU，管理详情全部 |
| CartItem.product / sku / available | product.GetSKUViews 派生，不在 cart 表存成交价；缺失对象返回 NULL/false |
| CartItem.unavailable_reason | 可售为 NULL，否则 PRODUCT_UNAVAILABLE；不返回伪造库存 |
| tokens.expires_in / session_expires_at | 900 秒访问寿命上限（临近绝对到期见 I）；会话 expires_at UTC 毫秒 |

未在本表单列的同名业务字段直接映射相应所属表；reason 不混入业务表，进入同事务 Outbox；分页 total 为同过滤条件计数。金额不转浮点数。生命周期、默认值和字段可空性见 B 规则及对应 JSON Schema。


## BAS-007 风控落地增量（2026-11-13）

迁移 00003_risk.sql 新建 §14 三表，保持黑名单原字段/索引，subject_type/subject_value 使用 ascii/utf8mb4_bin 精确比较；reason 可空。risk_rule 三个必需 code 为 AUTH_IP（60秒30次）、REGISTER_IP（3600秒10次）、PASSWORD_FAILURE（900秒5次，config.cooldown_seconds=900）。dimension 为 IP/IP/ACCOUNT；action 为 LIMIT/LIMIT/COOLDOWN；config 存 realm/scene 明确枚举。只接受冻结值和 ENABLED，非法/缺失配置构造服务失败，不实现运营热更新。

risk_access_log 用 ip_hash/account_hash/device_hash CHAR(64) ascii_bin 替代原 ip/device_id，新增 realm VARCHAR(16)、request_id VARCHAR(64)；保留 user_id 可空、scene/rule_code/decision/reason/trace_id/created_at。reason 只存固定分类，不存黑名单原始原因或请求文本。时间 UTC 毫秒。索引(user_id,created_at)、(scene,decision,created_at)、(ip_hash,created_at)。日志只追加且只记拒绝，不自动删除；保留期仍待后续确认。

无跨模块外键或 JOIN。黑名单生效区间 [starts_at, expires_at)，NULL 截止为无限；状态 ACTIVE 生效，INACTIVE 不生效。迁移 down 仅回滚本任务三表，属于破坏性操作，限测试库或先备份日志/规则/黑名单再执行。现有 00001/00002 不改写。


## BAS-002 用户表与会话迁移（2026-11-13）

00004_user_auth.sql 落地 §4.1 user_user、BAS-001 增量的 user_session/user_refresh_token；不创建地址或管理员表。所有表显式 InnoDB，时间 DATETIME(3) UTC，用户名 ASCII 小写唯一且软删除不释放。user_no 由随机字节生成业务编号，唯一约束兜底。会话外键 user_id→user_user.id、Refresh 外键 session_id→user_session.id，均 ON DELETE RESTRICT。token_hash 为 BINARY(32) 全局唯一；已用摘要保留，不在本任务自动清理。

固定锁顺序用户→会话→Refresh。刷新先通过摘要只读定位，再按该顺序锁定重新验证；消费旧摘要与插入新摘要同事务，失败全部回滚；重放分支提交会话撤销后才返回 401。所有写操作检查影响行数；资料同值更新通过已锁行判断存在，不能把零变化当不存在。禁用/锁定与全会话撤销同事务，恢复 NORMAL 不复活旧会话。down 按 Refresh→session→user 删除，仅用于独立测试库；实际业务回滚须先备份三表并停认证流量，不改写已应用迁移。

## BAS-004 迁移实施补充（2026-11-14）

00005_admin_audit 新增 admin_account、admin_session、admin_refresh_token、admin_role、admin_permission、admin_role_permission、admin_account_role、audit_operation_log。身份字段沿用已冻结定义；关系表使用模块内外键，审计不建立跨模块外键。SUPER_ADMIN 种子角色行作为身份维护串行化锁，不新增锁表。审计事件 event_id 唯一；按 occurred_at/id 排序，操作人/模块过滤索引均使用 occurred_at。不预置管理员、密码或签名密钥。Down 逆序删除本迁移表，仅限独立测试库，正式回退关闭功能保留数据。

### BAS-003 地址迁移

00006_user_address 按 §4.2 及既有 DDL 建表。所有地址写入先锁所属用户行，再按 ID 升序锁有效地址。Down 会删除地址，仅供隔离测试。

## TRD-001 · S2 字段与约束补充（设计，不是已应用的迁移）

以下与 §7～9、§23.3～23.5 合用。业务号 VARCHAR(64) 区分大小写，HTTP 幂等键为 UUID，存储按原始 UTF-8 字节精确比较（最多 128 字符），摘要 BINARY(32)，内部 ID 和金额 BIGINT UNSIGNED，件数 INT UNSIGNED，时间 DATETIME(3) UTC，状态 VARCHAR(32)。未注明可空的必需字段写入时非空。业务数据分模块持有，只用业务编号关联，不建立跨模块外键。

| 所有者与承载 | 关键字段与索引 | 写入及约束 |
| --- | --- | --- |
| Cart.cart_item | 在 §6 的 S1 表上新增 version BIGINT UNSIGNED NOT NULL DEFAULT 1 | 00010 迁移。每次数量或选择改变原子递增，GetSelection 返回版本。按所属车、id、version 条件删除，零行按缺失或变更跳过。 |
| Order.order_quote | quote_id 主键，user_id、address_id、source、items_snapshot JSON、goods_amount、freight_amount、currency_code、issued_at、expires_at，索引 (user_id,expires_at) | 快照按 SKU 记录数量、单价、购物车明细 ID 与版本。创建事务锁报价并检查有效期及所有权。普通订单 quote_id 必填且唯一，其他来源可空。过期清理不得删除订单绑定。 |
| Order.order_main / order_item | §23.4，地址快照含地址 ID、收件人、电话和完整地址，商品名、SKU 规格、图片、成交单价、数量按行保存 | 仅本人订单详情展示地址。订单号、报价、用户幂等键分别唯一。支付截止自待支付起算，售后截止取有效渠道成功时刻加冻结期限。关闭原因 USER_CANCEL / TIMEOUT，release_phase 为 NONE、STARTED、DONE。 |
| Inventory.inventory_adjustment / inventory_adjustment_item | adjustment_no 主键，request_digest、operator_id、reason、created_at，行键 (adjustment_no,warehouse_code,sku_id)，delta BIGINT 非零 | 固定仓库、SKU 升序锁定。初始化从零起算。总量和可用量同增减，检查溢出和受影响行数。整单、所有库存行、§23.3 只追加流水、审计 Outbox 同事务。locked 对应 seckill_locked_stock。 |
| Inventory.inventory_reservation | (biz_type=NORMAL,biz_no=order_no) 唯一，明细按仓及 SKU，与原请求摘要一致 | 预占 available→reserved，确认 reserved→sold，释放 reserved→available。仅 RESERVED 可转终态，反向操作拒绝，每步同事务记完整前后值。过期扫描只通知 Order 查证。 |
| Payment.payment_gate | order_no 主键，closing 布尔，active_payment_no、winner_trade_id 可空，version | 先创建或锁行，再检查关单标志、已付与有效尝试。关单即使查无支付也建禁止新尝试的标志。登记中的请求也须查清，不能据本地空响应释放。 |
| Payment.payment_key | 主键 (user_id,order_no,idempotency_key)，request_digest、payment_no、created_at | 首键写 payment_order，首键与所有复用键映射同事务保存。原键永久指向原单。payment_attempt 按原渠道请求号查证，不重开失败单。 |
| Payment.payment_trade | id 主键，唯一 (channel_code,merchant_no,environment,channel_trade_no)，payment_no、order_no、amount、currency_code、paid_at、confirmed_at | 已验证的独立扣款逐笔只追加。支付单只投影主交易，额外交易不得覆盖。与回调记录、事件原子提交。 |
| Order.order_refund / order_refund_item | refund_no 主键，唯一 (user_id,idempotency_key)，request_digest、order_no、payment_no、refund_type、reason、status、refund_amount、created_at、补期来源；行键 (refund_no,order_item_id)，quantity、unit_price、amount | 锁订单后按明细 ID 升序锁行。订单条件进入 REFUNDING 与申请、明细和金额占用同事务。补期按来源退款号、明细 ID 保存截止和剩余件数，重申不能重复使用同一份额度。 |
| Order.refund_review | refund_no 唯一，reviewer_id、decision、reviewed_at、reason，拒绝时 reject_reason_code、reject_reason 必填，internal_remark 可空 | 审核条件迁移、审核记录、审计 Outbox 及通过后的执行任务或拒绝后的释放同事务。内部备注不外发。 |
| Payment.payment_refund / refund_attempt | §23.5，refund_kind 仅 USER 或 SYSTEM，FULL 和 PARTIAL 共用 USER。尝试表主键 attempt_no，唯一 (channel_code,channel_request_no)，refund_no、status、attempt_kind、error_code、created_at | USER 复用订单申请号及原键，SYSTEM 按独立 source_trade_id 派生固定键。每笔锁原扣款校验已退和在途合计。一个退款业务一次只登记一个活动尝试，明确终止后才可换请求号。查证复用原请求号。 |
| Payment.payment_callback_log / Order.order_payment_exception | callback_kind 取 PAYMENT 或 REFUND，按 refund_no 和 payment_no 关联，事件 ID 与指纹按渠道去重。异常记录按原交易标识防重，detail 存关联退款号和原因 | 回调只存脱敏摘要。异常单按交易跟踪，不因订单 CLOSED 丢失。通过原退款号查证结清，人工操作用操作键唯一并记录操作者、原因和审计。 |

客户端键在不同操作域独立。订单与用户退款各按 (user_id,key)，支付按 (user_id,order_no,key)。先验身份再查权威绑定。拒绝未知字段及重复项后，把路径目标、规范化请求体（含报价、地址、备注、原因、明细和类型等实际输入）按字段名排序，明细按 ID 升序，缺省零积分归零，字符串保留原值，使用 UTF-8 紧凑 JSON 的 SHA-256 摘要。排除请求时间、追踪号和服务端动态价格。相同摘要重放原业务号及当前状态，异摘要冲突。§17.3 只可加速查询，业务绑定与记录同寿命，S2 不自动清理，不能因缓存过期重建。

§23 为目标设计。退款申请审核属于 Order，渠道退款属于 Payment。两边以 refund_no 关联并独立提交，禁止跨库联写。退款单 status 承载 PENDING、PROCESSING、UNKNOWN、FAILED、SUCCEEDED，审核拒绝只落 Order。恢复任务以操作和业务号防重，保存阶段、next_check_at、首次未知及受理时间、转人工时间和原请求号，按状态和下次检查时间扫描，重启不得重置。

### S2 补充记录及一致性检查

- Order.order_payment_exception 以 (order_no,payment_no,channel_trade_no,exception_type) 对已核实的非空交易号唯一，记录关联退款号。额外扣款退款的业务键仅由原交易标识派生，多个异常原因不得派生多个退款。Payment 锁定对应的 payment_trade 行，对该交易下所有在途及成功退款汇总后校验，唯一渠道交易标识含商户和环境。payment_gate.winner_trade_id 只表示首个已核验的按时付款候选，Order 最终决定是否履约。
- Order.refund_extension 主键 (source_refund_no,order_item_id)，记录 expires_at、eligible_qty、held_qty、used_qty，后续普通申请也必须扣除已使用的相同件数。按原明细总量和可用补期取较小值，失败重申不能把同一件累加到多个有效补期。审核拒绝释放临时占用，不重置截止时间。
- Payment 的 refund_attempt 记录 request_digest、attempt_no、退款号、渠道请求号、结果和调用时刻。人工动作按 (operator_id,action,target_no,key) 唯一，保留 request_digest、operation_no、reason、result、created_at，关联审计 Outbox。Order 取消同理按用户、订单和键保留请求摘要。MOCK 以渠道请求号唯一保存模拟结果、事件 ID、投递次数和下次投递时间，独立于业务状态。
- S2 后续迁移必须在目标 MySQL 验证。按 ADR-008 校验非负、数量、币种、金额、库存守恒与成功加在途上界，不能仅依赖 CHECK。按规范化业务号匹配，敏感快照与回调明文不得进入日志。S1 已应用迁移保持不变。

## TRD-002 · 普通库存迁移 00009

§23.3 普通库存记录（预占及调整各含主从表，共六张表）使用仓库 DEFAULT。业务号大小写敏感，不接受首尾空白。预占摘要包含用户、业务类型、业务号、UTC 毫秒过期时间及排序后的仓库、SKU、数量。过期时间仅供查证，不自动释放。调整摘要包含操作者、原因及排序明细，不含链路信息。调整单数字副键供审计定位。普通预占件数 1～999，调整增量为非零 int64，数量均 uint64，流水 quantity_delta 在预占、确认时为负，释放为正，调整沿用原增量，分项变化以五项前后值为准，锁内核算前后值。库存按版本条件写，明细校验与总量守恒由 INSERT/UPDATE 触发器兜底。审计和释放事件写公共 Outbox。权限种子见 B05，新增 INVENTORY_OPERATOR。秒杀配额表、其触发器和业务均不随本次迁移。

### TRD-003 迁移 00010

本次应用 §23.4 的 order_quote、order_main、order_item、order_status_log，order_item 配套数量触发器，已有 cart_item 新增版本。订单幂等摘要按上文规则，以 path 和 body 组成对象，path 固定 /api/v1/orders。SKU、购物车 ID 按数值升序，空缺积分按 0。order_quote.items_snapshot 记录 SKU、成交前的预览单价、数量及来源信息。只有 order_main 的唯一绑定表示报价消耗。CREATING 与恢复任务同事务，首次待支付与状态日志、OrderCreated、购物车清理任务同事务。

### TRD-004 迁移 00011

§23.5 的 payment_gate、payment_key、payment_order、payment_attempt、payment_trade 及独立模拟渠道记录 payment_mock_channel、payment_mock_operation 在本次迁移落地。服务端生成的订单号与支付号按原值使用。首次登记和复用键映射在 gate 锁内提交，支付尝试的 channel_request_no 在外部调用前即持久化，后续恢复沿用原号。支付参数由 MOCK 以原号生成，不保存敏感报文。

payment_order.next_check_at 表示下次查证，check_token 和 check_until 控制领取和迟到结果，unknown_since 和 manual_at 分别记录首次未知及告警转人工时间。由状态查询确认的独立扣款只追加，payment_trade 与成功事件同事务提交。模拟渠道只读写自己的状态与控制记录，并通过事务 Outbox 记审计。控制幂等范围为操作人、支付单号和键。

### TRD-005 迁移 00012

payment_callback_log 按渠道事件 ID 和指纹防重，业务编号使用区分大小写的排序规则。payload 仅记录状态，原始签名、密钥及敏感正文不入库。签名合法但关联信息或金额冲突的通知在 payment_callback_conflict 按指纹保留原因。payment_mock_delivery 由模拟渠道控制事务登记，按操作号定位序列，position_no 区分乱序及重复投递，next_at 兼作领取到期时间，lease_token 防止旧任务回写。发送前计次，崩溃不重置重试上限。

order_payment_review 属 Order，保留金额不符、非履约候选、迟到或状态冲突的事件及业务编号。按事件及支付渠道交易防重，作为后续异常处理输入，不代表已退款。订单及库存各自使用 inbox_events，与本地业务同事务。

### TRD-006 关单与异常追踪

取消摘要按用户、订单和键绑定，原文原因写状态流水。异常按原交易及原因唯一，OPEN 由 Worker 扫描，Payment 锁原交易并用 SYSTEM 和原交易 ID 唯一登记全额 PENDING 退款单。Order 回查同一业务键后写 REFUND_CREATED 及 detail.refund_no。order_payment_review 保留历史证据，迁移回填异常。order_main.release_phase 是释放决定，worker_tasks 使用 order.close，扫描补偿不依赖消息到达。

### REL-001 平台重试凭据（00015）

task_retry_authorization 使用 InnoDB，id BIGINT UNSIGNED 自增主键，task_no VARCHAR(32) ASCII 二进制唯一（T 加 worker_tasks.id 或 O 加 outbox_events.id，消费沿用 T），admin_id BIGINT UNSIGNED，idempotency_key BINARY(36)，request_hash BINARY(32)，created_at DATETIME(3) UTC。管理员与幂等键组合唯一。凭据只追加，操作原因写同事务审计 Outbox。原任务失败后追加一次 max_attempts，原 Outbox 使用 manual_retry 标记单次待发布，保留累计计数及 claim_version。死信以 worker_tasks 的 FAILED 或 outbox_events 的 DEAD 持久保存；消费任务类型 mq. 加队列摘要，键按队列与消息摘要去重，业务号保留合法 event_id，无法解析的消息仅留摘要。回退须先停止写入、备份并核对授权和在途记录，清空新授权表前不得回退，避免丢失一次性凭据。

### REL-002 支付退款对账（00016）

Payment 持有 payment_reconcile_result，以 environment、kind、request_no 二进制精确唯一，id BIGINT UNSIGNED 自增。保存业务编号、订单号、双方状态和金额（整数分，可缺失）、差异码、处置状态、首次发现时间及最近检查时间。原请求重复核对更新当前结论，曾有差异的记录保留首次发现时间。payment_reconcile_cursor 以 environment、kind 为主键，记录已扫描请求号、下次执行时间、租约令牌。领取后在事务外查证，提交检查点以令牌和有效租约为条件。表均为 InnoDB、UTC DATETIME(3)，不记录渠道密钥和原始报文，不建立跨模块外键。

### REL-003 一致性跟进（00017）

平台自有 inspection_cursor 按来源保存已扫描的自增 ID、下轮 UTC 毫秒时间及乐观版本。inspection_issue 按规则和原业务号二进制唯一，记录来源与源行 ID、责任模块、任务状态、固定建议、脱敏证据 JSON、发现和复核时间。WATCH 表示待第二轮确认，CLEAR 表示观察期间已恢复，两者只用于跨轮判定，OPEN、RECHECK、RESOLVED 为跟进状态。inspection_history 只追加状态和事实快照、管理员与处理说明，管理员加幂等键唯一；自动记录管理员和键均为空。三表均为 InnoDB，不引用业务表外键。处理记录与可靠审计同事务。回退前停止巡检和管理写入，保留跟进历史。

### SEC-003 · 00018 配额与限购

§7.5、§10.5 和 §10.6 在 00018 落地。Inventory 复用预占主表（biz_type=SECKILL，biz_no 为订单号，普通记录新增列为空），单件明细来源 SECKILL 并记录场次。REJECTED 仅封存明确拒绝的原请求，不产生占用。OPEN → STOPPED（在途仍可预占，释放直退普通库存）→ DRAINED 由相同关闭版本推进，清退前由调用方确认无未决创建。初始版本 1，每次转换对应一条配额流水。划拨操作键为配额维度内的场次号，停回流与清退用关闭版本，其余用 request_no。主库存流水以配额流水号关联，超过有符号 BIGINT 的单笔库存变化在同事务分段，续段附序号。用户限购键绑定场次、SKU、用户、件数和配置上限，终态绑定订单号。未成单释放允许无订单号。

```sql
ALTER TABLE inventory_reservation
  ADD COLUMN seckill_request_no VARCHAR(64) COLLATE utf8mb4_bin NULL,
  ADD UNIQUE KEY uk_seckill_request(seckill_request_no);
CREATE TABLE inventory_seckill_ledger (
  ledger_no CHAR(36) NOT NULL PRIMARY KEY,
  session_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  warehouse_code VARCHAR(64) NOT NULL,
  operation_type VARCHAR(24) NOT NULL,
  operation_key VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  reservation_no VARCHAR(64) COLLATE utf8mb4_bin NULL,
  quantity BIGINT UNSIGNED NOT NULL,
  available_before BIGINT UNSIGNED NOT NULL,
  reserved_before BIGINT UNSIGNED NOT NULL,
  sold_before BIGINT UNSIGNED NOT NULL,
  released_before BIGINT UNSIGNED NOT NULL,
  available_after BIGINT UNSIGNED NOT NULL,
  reserved_after BIGINT UNSIGNED NOT NULL,
  sold_after BIGINT UNSIGNED NOT NULL,
  released_after BIGINT UNSIGNED NOT NULL,
  version BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_quota_step(session_id,sku_id,warehouse_code,operation_type,operation_key),
  UNIQUE KEY uk_quota_version(session_id,sku_id,warehouse_code,version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE seckill_limit_operation (
  request_no VARCHAR(64) COLLATE utf8mb4_bin PRIMARY KEY,
  session_id BIGINT UNSIGNED NOT NULL,
  sku_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  quantity INT UNSIGNED NOT NULL,
  request_digest BINARY(32) NOT NULL,
  order_no VARCHAR(64) COLLATE utf8mb4_bin NULL,
  status VARCHAR(16) NOT NULL,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_limit_order(order_no),
  KEY idx_limit_user(session_id,sku_id,user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
```

### SEC-002 · 00019 活动预热

§23.6 的活动、场次及 SKU 三表落地。publish_task_no 非空且 published_at 为空表示冻结草稿。published_at 只在全量核验成功后赋值。活动版本在修改、场次新增、申请发布、停用时递增，自动时间流转不改配置版本。管理写记录在业务与审计事务内保存摘要和响应，创建活动资源键为 0，其余为活动 ID。Inventory 独立维护划拨屏障，防止未发布停用清退后迟到划拨。划拨与取消均按屏障、主库存、配额顺序加锁。
```sql
CREATE TABLE seckill_admin_write (
 admin_id BIGINT UNSIGNED NOT NULL,
 action_code VARCHAR(64) NOT NULL,
 resource_id BIGINT UNSIGNED NOT NULL,
 request_key BINARY(36) NOT NULL,
 request_digest BINARY(32) NOT NULL,
 response JSON NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY(admin_id,action_code,resource_id,request_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE inventory_allocation_fence (
 session_id BIGINT UNSIGNED NOT NULL,
 sku_id BIGINT UNSIGNED NOT NULL,
 warehouse_code VARCHAR(64) NOT NULL,
 cancelled TINYINT UNSIGNED NOT NULL DEFAULT 0,
 PRIMARY KEY(session_id,sku_id,warehouse_code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
```

### SEC-007 秒杀订单与消息隔离

订单侧 request_no 与 order_no 一一关联。command_snapshot 保存冻结命令，command_digest 为该命令的规范 JSON 摘要。订单状态以同模块 order_main 为准，待支付与 reservation_no 一并提交。Seckill 按场次、代次和消息 ID 去重隔离异常消息，仅保存摘要。处理租约复用 seckill_request.version、locked_until。

```sql
CREATE TABLE order_seckill_link (
  request_no VARBINARY(64) NOT NULL PRIMARY KEY,
  order_no VARCHAR(64) NOT NULL,
  session_id BIGINT UNSIGNED NOT NULL,
  session_version BIGINT UNSIGNED NOT NULL,
  accepted_at DATETIME(3) NOT NULL,
  command_digest BINARY(32) NOT NULL,
  command_snapshot JSON NOT NULL,
  reservation_no VARCHAR(64) NULL,
  UNIQUE KEY uk_link_order(order_no),
  UNIQUE KEY uk_link_reservation(reservation_no),
  CONSTRAINT fk_link_order FOREIGN KEY (order_no) REFERENCES order_main(order_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE seckill_stream_quarantine (
  session_id BIGINT UNSIGNED NOT NULL,
  epoch BIGINT UNSIGNED NOT NULL,
  stream_id VARBINARY(64) NOT NULL,
  message_digest BINARY(32) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY(session_id,epoch,stream_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
```

00022 将 order_item.spu_no、sku_no 调整为可空，仅所属 order_main.order_type 为 SECKILL 可缺失。MySQL 8.0.12 使用 BEFORE INSERT 和 BEFORE UPDATE 触发器校验，订单类型创建后不可变。普通订单仍须写入两个非空编号。秒杀行保留 spu_id、sku_id 和名称，规格保存在同事务 order_seckill_link.command_snapshot.sku_snapshot.attributes。

### SEC-005 恢复字段

00023 复用请求状态、持久限购、Inbox 与 worker_tasks。rebuild_until 非空表示暂停，恢复者以 epoch 为写入令牌，重建租约过期后须再推进代次。close_epoch 固定首次停回流版本，drained_at 标记全部 SKU 清退，settled_at 标记无在途、无未确认消息且满足延迟清理条件。return_pending 与释放限购同事务置位，回补确认后清除，未完成不设过期。按请求号和原代生成回补任务。
```sql
ALTER TABLE seckill_session
 ADD COLUMN rebuild_until DATETIME(3) NULL,
 ADD COLUMN close_epoch BIGINT UNSIGNED NULL,
 ADD COLUMN drained_at DATETIME(3) NULL,
 ADD COLUMN settled_at DATETIME(3) NULL,
 ADD KEY idx_session_maintenance(settled_at,id);
ALTER TABLE seckill_request ADD COLUMN return_pending TINYINT UNSIGNED NOT NULL DEFAULT 0, ADD KEY idx_transport(session_id,epoch,status);
```

## PNT-001 §11～12 迁移约束

00025 采用 §11 point_account、point_ledger，00026 采用 point_freeze。编号区分大小写，utf8mb4_bin，拒绝空白键。积分和累计量限制在 0..2^63−1，version 用 BIGINT UNSIGNED。流水增加 UNIQUE(source_type,source_no,change_type) 和 (user_id,id) 索引，冻结按 ORDER + 订单号唯一。以账户行、冻结行顺序加锁，每次变更版本递增，流水记录前后双余额和有符号差额；point 巡检游标随 00025 初始化。回退只适用于空库或已备份、停写并完成恢复验证的环境。
后续订单按件保存 SKU、件序、原价分、积分数及现金分。等级贡献流水按来源类型和业务号唯一，保存有符号现金分，用户累计贡献字段保留净分，整贡献由净分 div 100 得出，等级门槛按整贡献，版本快照不可覆盖。

## PNT-004 迁移 00027

复用 order_main 的 points_used、points_deduct_amount、point_freeze_no 及 order_item 积分金额和实付。order_quote 增加 points_used。按 SKU 行总积分整除数量为每件基础积分，余数给前若干件，已退数量为下一件起点，等价于逐件不可变快照。order_refund 增加 points_returned、points_posted，order_main 增加 points_consumed。point_freeze 的 DENIED 为余额不足的持久拒绝凭证，不产生冻结余额或流水。订单本地事务投递消费及返还任务，按订单号、退款号幂等。

## PNT-005 迁移 00028

§23.7 五表。门槛和净额按分，贡献流水使用 DECIMAL(21,0) 保存正反差额、来源类型+号唯一、order_no 关联原单。版本增加 ACTIVE 唯一生成列、发布管理员与幂等键、请求摘要、原因，首版固定 ID 1 为发布串行锁。order_contribution_fact 是 Order 自有已入账事实及投递进度表，唯一 (kind,source_no)，含 order_no、user_id、amount、posted、next_at。迁移补录已入账订单及对应成功用户退款；升级时停旧写入，先迁移再启新版本。level 巡检游标接入 REL-003。
