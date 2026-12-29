# OrderSys API 接口设计契约

**版本：** V1.0\
**项目：** OrderSys\
**架构：** Go 模块化单体 + RESTful API + 异步 Worker\
**状态：** 开发基线；待确认业务规则见最后一节。

## 1. 文档定位

本文定义 OrderSys
用户端、管理端、支付回调和内部模块应用接口的路径、请求响应、权限、幂等、错误语义及开发约束。

关联文档： - 《OrderSys Go
项目开发总设计文档》：工程架构、技术选型和模块边界。 - 《OrderSys
数据库详细设计方案》：表结构、字段、索引和约束。 - 《OrderSys
核心业务详细设计方案》：业务规则、状态机、事务和补偿。

三者必须保持一致。API DTO 不等同于数据库实体；禁止直接将数据库 Model
暴露为请求或响应结构。

## 2. API 分组与模块归属

  分组       前缀                  调用方             认证
  ---------- --------------------- ------------------ ---------------------
  用户端     `/api/v1`             App/H5/小程序      用户 Bearer Token
  管理端     `/admin/api/v1`       运营后台           管理员 Token + RBAC
  支付回调   `/callbacks/v1`       支付渠道           渠道签名验签
  内部接口   `/internal/v1`        受信任内部调用方   内部身份
  健康检查   `/health`、`/ready`   LB/监控            按部署环境限制

模块归属：Auth/User、Product、Cart、Inventory、Order、Payment、Seckill、Point、Level、Lottery、Risk、Notification、Audit/Config。

模块化单体内部优先通过 Go interface/application service
调用，不要求每个模块接口都暴露为
HTTP。只有跨进程或明确需要网络边界时才采用内部 HTTP。

## 3. 通用协议

### 3.1 请求约定

-   HTTPS；JSON UTF-8；API 主版本放在 URL。
-   时间使用 RFC 3339，带时区；服务端统一输出 UTC。
-   金额使用整数分，积分和数量使用整数。
-   对外 ID 使用字符串，避免 JavaScript 大整数精度问题。
-   用户端接口从认证上下文取得 `user_id`，不接受客户端指定其他用户身份。
-   请求头：
    -   `Authorization: Bearer <access_token>`
    -   `Content-Type: application/json`
    -   `Idempotency-Key: <UUID>`：指定写接口必需
    -   `X-Request-ID`、`X-Trace-ID`：可选追踪字段

### 3.2 统一成功响应

``` json
{
  "code": "OK",
  "message": "success",
  "data": {},
  "request_id": "req_xxx",
  "timestamp": "2026-11-10T10:00:00.000Z"
}
```

列表响应的 `data`：

``` json
{
  "items": [],
  "page": 1,
  "page_size": 20,
  "total": 0
}
```

### 3.3 统一错误响应

``` json
{
  "code": "ORDER_STATUS_CONFLICT",
  "message": "当前订单状态不允许执行该操作",
  "details": {},
  "request_id": "req_xxx",
  "timestamp": "2026-11-10T10:00:00.000Z"
}
```

`code` 为稳定机器码；`message` 可供展示；`details` 不得包含
SQL、堆栈、密钥或敏感信息。

### 3.4 HTTP 状态码

  HTTP          语义
  ------------- ----------------------------------
  200           查询、更新或业务操作成功
  201           资源创建成功
  202           请求已受理，异步处理中
  204           成功且无响应体（仅在明确约定时）
  400           请求格式错误
  401           未认证
  403           无权限或风控拒绝
  404           资源不存在或当前用户不可访问
  409           幂等、状态或重复操作冲突
  422           参数格式正确但不满足业务规则
  429           限流
  500           未预期服务端错误
  502/503/504   依赖异常、不可用或超时

超时不代表业务失败。结果可能未知时，客户端应使用原业务编号查询，不得随意生成新幂等键重试。

### 3.5 分页和筛选

-   `page` 从 1 开始，默认 1。
-   `page_size` 默认 20，最大建议 100，由每个接口显式确定；不是全局强制上限。显式零、负数、超过接口上限及分页偏移溢出均为参数错误。
-   时间筛选使用 `created_from`、`created_to`。
-   排序字段使用服务端白名单，不允许传入任意 SQL 字段。
-   大规模流水后续可采用游标分页。

## 4. 认证与安全

### 4.1 用户认证

Access Token 至少包含 `sub`、`iat`、`exp`、`jti`、`iss`、`aud`；S1 另携带 `sid`、`realm`。S1 启用 Refresh Token，由认证模块负责轮换、撤销和过期管理。

### 4.2 数据隔离

用户只能访问自己的地址、购物车、订单、积分和抽奖记录。资源查询必须按认证上下文中的用户
ID 过滤，不得仅凭资源 ID 判断权限。

### 4.3 管理端权限

至少区分商品、库存、订单、退款、秒杀、抽奖、积分调整、等级规则、风控、通知模板和审计权限。退款、积分人工调整、库存调整、开奖干预和规则发布必须记录操作者、原因及审计信息。

### 4.4 支付回调

必须验签并校验商户、环境、支付单号、订单号、金额、币种和渠道交易状态；通过回调事件
ID 或指纹防重。回调处理记录、支付状态和 Outbox
事件应在支付模块本地事务中提交。

## 5. 认证与用户 API

  方法    路径                      说明
  ------- ------------------------- ----------------------
  POST    `/api/v1/auth/register`   注册
  POST    `/api/v1/auth/login`      登录
  POST    `/api/v1/auth/refresh`    刷新 Token（S1 启用）
  POST    `/api/v1/auth/logout`     退出
  GET     `/api/v1/users/me`        当前用户资料
  PATCH   `/api/v1/users/me`        修改当前用户资料

注册请求示例：

``` json
{
  "account": "alice_01",
  "password": "StrongPassword"
}
```

S1 注册仅用户名和密码，无短信/邮箱验证码；注册响应为 User 资料，不隐式登录。密码仅通过 HTTPS
传输，服务端使用安全哈希保存，禁止明文存储。

登录请求：

``` json
{
  "account": "alice_01",
  "password": "StrongPassword"
}
```

登录响应：

``` json
{
  "access_token": "token",
  "token_type": "Bearer",
  "expires_in": 900,
  "refresh_token": "fixture-refresh-token",
  "session_expires_at": "2026-11-20T00:00:00.000Z",
  "user": {
    "user_id": "10001",
    "username": "alice_01",
    "nickname": "用户昵称",
    "avatar_url": null
  }
}
```

用户资料 PATCH
仅允许修改昵称、头像等白名单字段；不能通过此接口修改用户状态、积分或等级。

## 6. 收货地址 API

  方法     路径                                                说明
  -------- --------------------------------------------------- ----------
  GET      `/api/v1/users/me/addresses`                        地址列表
  POST     `/api/v1/users/me/addresses`                        新增地址
  GET      `/api/v1/users/me/addresses/{address_id}`           地址详情
  PATCH    `/api/v1/users/me/addresses/{address_id}`           修改地址
  DELETE   `/api/v1/users/me/addresses/{address_id}`           删除地址
  PUT      `/api/v1/users/me/addresses/{address_id}/default`   设为默认

地址请求字段：`recipient_name`、`phone`、`province`、`city`、`district`、`detail`、`postal_code`、`is_default`。

订单必须保存收货地址快照，历史订单不随地址修改而变化。一个用户最多一个有效默认地址。

## 7. 商品 API

  方法   路径                              说明
  ------ --------------------------------- ----------
  GET    `/api/v1/categories`              类目列表
  GET    `/api/v1/products`                商品列表
  GET    `/api/v1/products/{product_id}`   商品详情
  GET    `/api/v1/skus/{sku_id}`           SKU 详情

商品列表支持 `category_id`、`keyword`、`page`、`page_size`、白名单
`sort`。

商品详情示例：

``` json
{
  "product_id": "20001",
  "name": "商品名称",
  "description": "商品描述",
  "images": ["https://cdn.example.com/p1.png"],
  "status": "ON_SALE",
  "skus": [
    {
      "sku_id": "30001",
      "sku_name": "规格 A",
      "attributes": {"color": "黑色"},
      "sale_price": 19900,
      "currency": "CNY"
    }
  ]
}
```

价格单位为分。商品模块只维护商品和价格，不维护库存。下单必须重新校验 SKU
状态和价格；客户端价格只用于展示。

## 8. 购物车 API

  方法     路径                              说明
  -------- --------------------------------- -------------------
  GET      `/api/v1/cart`                    查询购物车
  POST     `/api/v1/cart/items`              添加 SKU
  PATCH    `/api/v1/cart/items/{item_id}`    修改数量/选中状态
  DELETE   `/api/v1/cart/items/{item_id}`    删除明细
  POST     `/api/v1/cart/checkout-preview`   S2 结算预览（不属于 S1）

添加请求：

``` json
{"sku_id": "30001", "quantity": 2}
```

修改请求：

``` json
{"quantity": 3, "selected": true}
```

结算预览请求：

``` json
{
  "items": [{"sku_id": "30001", "quantity": 2}],
  "address_id": "40001",
  "points_to_use": 0
}
```

预览只用于展示，不锁库存、不冻结积分，也不保证下单时价格不变。

## 9. 订单 API

### 9.1 创建订单

`POST /api/v1/orders`\
必需请求头：`Idempotency-Key`

``` json
{
  "order_type": "NORMAL",
  "quote_id": "Q10001",
  "address_id": "40001",
  "items": [{"sku_id": "30001", "quantity": 2}],
  "points_to_use": 0,
  "remark": "请尽快发货"
}
```

客户端不得提交可信单价、优惠金额、订单总额或实付金额。`order_type`
用户端首期只允许 `NORMAL`；秒杀订单由 Seckill 流程调用 Order
应用服务创建。

成功响应：

``` json
{
  "order_no": "ORD202611100001",
  "status": "PENDING_PAYMENT",
  "order_type": "NORMAL",
  "created_at": "2026-11-10T10:00:00.000Z",
  "freight_amount": 0,
  "paid_amount": 0,
  "refunded_amount": 0,
  "refunding_amount": 0,
  "goods_amount": 39800,
  "discount_amount": 0,
  "points_deduct_amount": 0,
  "payable_amount": 39800,
  "currency": "CNY",
  "payment_deadline": "2026-11-10T10:30:00.000Z"
}
```

同步创建成功返回 201；仍在可靠处理中返回 202，并提供 order_no
和当前状态。

### 9.2 查询和取消

  方法   路径                                 说明
  ------ ------------------------------------ ------------------
  GET    `/api/v1/orders`                     当前用户订单列表
  GET    `/api/v1/orders/{order_no}`          订单详情
  GET    `/api/v1/orders/{order_no}/status`   订单状态
  POST   `/api/v1/orders/{order_no}/cancel`   发起取消

列表支持 `status`、`order_type`、`created_from`、`created_to`
和分页。详情返回订单项快照、地址快照、金额、币种、支付截止时间和状态时间。

取消接口只发起关闭流程。支付状态未确认前不能承诺订单已关闭或库存已释放。

订单状态：`CREATING`、`CREATE_FAILED`、`PENDING_PAYMENT`、`CLOSING`、`PAID`、`CLOSED`、`REFUNDING`、`PARTIALLY_REFUNDED`、`REFUNDED`。客户端不得通过通用
PATCH 修改状态。

## 10. 支付与退款 API

  方法   路径                                    说明
  ------ --------------------------------------- ----------------------
  POST   `/api/v1/orders/{order_no}/payments`    创建支付
  GET    `/api/v1/payments/{payment_no}`         支付单详情
  GET    `/api/v1/orders/{order_no}/payments`    订单支付记录
  内部   Payment.CloseAndQuery(order_no)         仅订单关单编排调用，无 HTTP 路由
  POST   `/api/v1/orders/{order_no}/refunds`     申请退款
  GET    `/api/v1/refunds/{refund_no}`           退款详情
  GET    `/api/v1/orders/{order_no}/refunds`     订单退款列表
  POST   `/callbacks/v1/payments/{channel}`      支付回调
  POST   `/callbacks/v1/refunds/{channel}`       退款回调

创建支付必需 `Idempotency-Key`：

``` json
{
  "channel": "MOCK",
  "payment_method": "TEST"
}
```

响应：

``` json
{
  "payment_no": "PAY202611100001",
  "order_no": "ORD202611100001",
  "status": "PROCESSING",
  "amount": 39800,
  "currency": "CNY",
  "expires_at": "2026-11-10T10:30:00.000Z",
  "payment_payload": {"type": "MOCK", "value": "test-token"}
}
```

渠道和支付方式按实际支付渠道定义。渠道密钥、商户密钥不得传入或返回客户端。

退款申请（必需 Idempotency-Key），示例二选一。

```json
{"refund_type":"PARTIAL","reason":"部分商品退款","items":[{"order_item_id":"70001","quantity":1}]}
```

```json
{"refund_type":"FULL","reason":"退清全部剩余明细"}
```

禁止请求 amount。服务端按成交快照计分，成功加在途金额及件数均不得超出原交易。普通售后须超级管理员审核，自动异常退款免审。申请含 PENDING_REVIEW 和 REJECTED，渠道执行状态如下。

支付状态：`INIT`、`PROCESSING`、`SUCCEEDED`、`FAILED`、`CLOSED`、`UNKNOWN`。退款状态：`PENDING`、`PROCESSING`、`SUCCEEDED`、`FAILED`、`UNKNOWN`。渠道超时不能直接判定失败，必须查询渠道事实。

## 11. 秒杀 API

  方法   路径                                               说明
  ------ -------------------------------------------------- --------------
  GET    `/api/v1/seckill/activities`                       活动列表
  GET    `/api/v1/seckill/activities/{activity_id}`         活动详情
  GET    `/api/v1/seckill/sessions/{session_id}`            场次详情
  POST   `/api/v1/seckill/sessions/{session_id}/requests`   提交抢购
  GET    `/api/v1/seckill/requests/{request_no}`            查询抢购结果

抢购请求必需 `Idempotency-Key`：

``` json
{"sku_id":"30001","quantity":1,"address_id":"90001","session_version":"3"}
```

首次成功受理返回 202，以下为公共成功响应的 data：

``` json
{
  "request_no": "SKR202611100001",
  "status": "ACCEPTED",
  "message": "抢购请求已受理，请查询处理结果"
}
```

202 仅表示通过准入并进入异步处理，不代表订单创建成功。user_id 从 Token
获取，客户端不得提交秒杀价格、配额或库存。

查询结果的 data：

``` json
{
  "request_no": "SKR202611100001",
  "status": "ORDER_CREATED",
  "order_no": "ORD202611100002",
  "failure_code": null,
  "failure_message": null,
  "updated_at": "2026-11-10T10:01:00.000Z"
}
```

请求状态：`ACCEPTED`、`PROCESSING`、`ORDER_CREATED`、`FAILED`、`COMPENSATED`。

管理端：

  ----------------------------------------------------------------------------------------------------------
  方法                    路径                                                       说明
  ----------------------- ---------------------------------------------------------- -----------------------
  POST                    `/admin/api/v1/seckill/activities`                         创建活动

  PATCH                   `/admin/api/v1/seckill/activities/{activity_id}`           修改活动

  POST                    `/admin/api/v1/seckill/activities/{activity_id}/publish`   发布活动

  POST                    `/admin/api/v1/seckill/activities/{activity_id}/disable`   停用活动

  POST                    `/admin/api/v1/seckill/sessions`                           创建场次

  GET                     `/admin/api/v1/seckill/sessions/{session_id}/metrics`      场次指标

  GET                     `/admin/api/v1/seckill/requests`                           抢购请求和异常查询
  ----------------------------------------------------------------------------------------------------------

发布活动前必须完成库存配额划拨和 Redis 预热；管理端不得直接修改 Redis
库存。

### 11.1 SEC-001 冻结边界

[OpenAPI](../api/openapi/seckill.yaml) 和 [DTO](../api/schemas/seckill.json) 按 x-implemented-task 标明活动管理和查询的 8 个接口，默认关闭。抢购提交和本人结果查询仅在 test 环境且 seckill.enabled、seckill.admission 均开启时注册。Worker 显式开启 seckill.consume 后自动消费，依赖订单与 MOCK 支付。首次提交仍返回 202，查询和重放可见 PROCESSING、ORDER_CREATED 及订单号。指标和异常查询随活动接口启用，仅超级管理员可访问。指标反映当前传输代次的 Pending 和数据库请求状态，异常查询排除 PREPARED、REJECTED，按 ID 倒序分页，不返回地址、支付信息或消息原文。ID 与版本为正整数字符串，校验 uint64 范围；时间 UTC 毫秒。用户接口使用 UserBearer，管理接口使用 AdminBearer。分页沿用公共规范。活动列表和详情只展示已发布配置，场次返回 session_version、价格、计划配额和每人限购，不承诺实时可用。

- POST 抢购只接收示例四字段。本人显式地址、场次 SKU、场次版本及数量 1～999 必填。未知字段、客户端价格、身份或配额、缺失或重复 UUID 请求头均 400。未登录 401，黑名单 403，越权地址、他人请求和资源不存在统一 404。风控阈值、时间边界和快照见核心业务 §8。
- 同用户同场次同键异摘要 409 IDEMPOTENCY_CONFLICT。已受理同摘要重放 200 返回当前 Result，不再验证已变化的活动或地址。准备中或提交未明 503 SYSTEM_BUSY，保持原键重试。GET 以认证用户和 request_no 读主库，已受理尚未消费也能 200。仅 ORDER_CREATED 返回 order_no。FAILED 有失败原因，补偿完成仍保留原因。结果从不暴露地址或内部异常。
- 409 包括 SECKILL_VERSION_CONFLICT、SECKILL_STATE_CONFLICT、SECKILL_SOLD_OUT、SECKILL_LIMIT_EXCEEDED。422 包括 SECKILL_NOT_STARTED、SECKILL_ENDED（含停用）、SKU_NOT_AVAILABLE、PRODUCT_OFF_SHELF、AMOUNT_OVERFLOW。限流 429 RATE_LIMITED，依赖故障 503，内部不变量异常 500。数量、状态和金额均需在服务端复核。
- 仅 SUPER_ADMIN 管理，其他角色 403。管理写要求 reason、UUID 键和可靠审计。以管理员＋操作＋资源＋键防重，摘要含正文，重放 200，冲突 409。新建活动/场次 201，PATCH 同时替换草稿名称和时间。创建场次一次提交 SKU 配置。版本对应父活动，冲突重新读取。发布 202 仅表示预热任务已落库，已发布状态须待校验成功后可见。停用 200 表示已阻断新受理。指标按场次统计当前各状态请求数及 Stream Pending，异常查询支持场次、请求号、状态筛选。
- 订单列表筛选及订单响应允许 NORMAL、SECKILL。支付、关单与退款路径支持已关联的 SECKILL，普通创建请求只允许 NORMAL。库存按预占来源处理。沿用原交易事件，不给已有 v1 增加必填字段。活动管理写入 AdminOperationRecorded.v1，producer 和 module 为 seckill，目标为 SeckillActivity 或 SeckillSession，after_data 仅含目标版本字符串。

### 11.2 内部协议

- SEC-004 将完整 v1 信封编码为 JSON 放入 Redis Stream 的 event 字段，键为 `ordersys:seckill:{场次ID}:epoch值:requests`。同槽预热哈希以 request:请求号 保存 Stream ID 或拒绝标记。查证任务 seckill.verify.v1 的 biz_key 为请求号，payload 仅含 request_no。
- Lua XADD 写入 [SeckillRequestAccepted.v1](../api/events/seckill-request-accepted.v1.json)，按场次和 epoch 组队，组名 seckill-order-v1。aggregate_id 为 request_no，trace_id 非空。队列只携带快照关联，snapshot_digest 为固定顺序规范化身份、场次和版本、SKU、数量、地址快照、商品快照、单价与币种的 SHA-256 小写十六进制，不含 epoch。仅同原号 DB 已受理且摘要匹配才执行。重建沿用原 event_id 和初始 occurred_at，epoch 为传输代次。occurred_at 使用原准备记录 created_at，accepted_at 使用数据库受理时间。快照摘要输入按 CreateOrderCommand 的身份、场次、版本、SKU、数量、地址、商品、单价、币种顺序组成 JSON 数组，UTF-8 紧凑编码，对象按键排序，保留 null，金额和数量用十进制整数。
- Order.CreateSeckillOrder 通过公开 Go api 接收可信命令，参数见核心业务 §8.5 和 DTO CreateOrderCommand，仅内部调用。Order 按 request_no 返回唯一订单，预占和释放不由 Seckill 直写。Seckill 关联待支付订单后同事务 Outbox 发布 [SeckillOrderCreated.v1](../api/events/seckill-order-created.v1.json)，路由 seckill.order.created.v1，aggregate_id 为 request_no，event_id 独立，供通知消费。创建失败通过请求状态可查。
- 内部消息和命令的身份、金额、版本、数量必须与原请求一致。非 v1 不按 v1 处理。结果事件按事件号防重、业务号防重复效果。重复或乱序支付、关闭、释放事件按核心业务 §8.7 核对。

## 12. 积分与等级 API

用户端：

  方法   路径                       说明
  ------ -------------------------- ------------------
  GET    `/api/v1/points/account`   积分账户
  GET    `/api/v1/points/ledgers`   积分流水
  GET    `/api/v1/levels/me`        当前等级
  GET    `/api/v1/levels/rules`     当前公开等级规则

积分账户：

``` json
{
  "available_points": 1200,
  "frozen_points": 100,
  "total_earned_points": 5000,
  "total_spent_points": 3700
}
```

流水应返回
ledger_no、direction、amount、balance_after、biz_type、biz_no、description、created_at。

等级：

``` json
{
  "level_code": "GOLD",
  "level_name": "黄金会员",
  "contribution_amount": 500000,
  "next_level": {
    "level_code": "PLATINUM",
    "level_name": "铂金会员",
    "required_contribution_amount": 1000000,
    "remaining_amount": 500000
  }
}
```

金额单位为分。消费贡献计算口径须由产品确认。

内部积分接口：

  ---------------------------------------------------------------------------------------------------
  方法                    路径                                                说明
  ----------------------- --------------------------------------------------- -----------------------
  POST                    `/internal/v1/points/freezes`                       冻结积分

  POST                    `/internal/v1/points/freezes/{freeze_no}/consume`   消费冻结积分

  POST                    `/internal/v1/points/freezes/{freeze_no}/release`   释放冻结积分

  POST                    `/internal/v1/points/grants`                        增加积分

  GET                     `/internal/v1/points/operations/{biz_no}`           查询业务操作
  ---------------------------------------------------------------------------------------------------

冻结请求：

``` json
{
  "user_id": "10001",
  "biz_type": "ORDER",
  "biz_no": "ORD202611100001",
  "points": 100
}
```

发放请求：

``` json
{
  "user_id": "10001",
  "biz_type": "LOTTERY_REWARD",
  "biz_no": "REWARD202611100001",
  "idempotency_key": "reward-idempotency-key",
  "points": 50,
  "description": "抽奖奖励"
}
```

内部等级接口：

  方法   路径                                          说明
  ------ --------------------------------------------- ------------------
  GET    `/internal/v1/levels/users/{user_id}`         查询等级和权重
  POST   `/internal/v1/levels/contributions`           记录消费贡献变化
  GET    `/internal/v1/levels/rule-versions/current`   当前规则版本

内部接口不得暴露给普通客户端。贡献变更必须带来源事件或业务编号，调用方不得直接指定计算后的等级。

## 13. 抽奖 API

用户端：

  ----------------------------------------------------------------------------------------------------------
  方法                    路径                                                       说明
  ----------------------- ---------------------------------------------------------- -----------------------
  GET                     `/api/v1/lottery/activities`                               活动列表

  GET                     `/api/v1/lottery/sessions/{session_id}`                    场次详情

  POST                    `/api/v1/lottery/sessions/{session_id}/participations`     参与抽奖

  GET                     `/api/v1/lottery/sessions/{session_id}/my-participation`   我的参与记录

  GET                     `/api/v1/lottery/sessions/{session_id}/result`             公布后的结果

  GET                     `/api/v1/lottery/sessions/{session_id}/winners`            中奖名单

  GET                     `/api/v1/lottery/rewards`                                  我的奖励记录
  ----------------------------------------------------------------------------------------------------------

参与请求首期可为空对象。服务端校验场次、风控和资格，查询当前等级与权重并保存快照。`UNIQUE(session_id,user_id)`
防止重复参与。

参与响应：

``` json
{
  "participation_no": "LP202611100001",
  "session_id": "LS202611100001",
  "status": "JOINED",
  "joined_at": "2026-11-10T10:00:00.000Z"
}
```

未公布结果：

``` json
{
  "session_id": "LS202611100001",
  "status": "HIDDEN",
  "publish_at": "2026-11-10T10:05:00.000Z",
  "winners": null
}
```

公布后中奖名单仅返回昵称快照、等级名称快照、奖励积分、奖励状态和公布时间。不得泄露手机号、邮箱等身份信息。

管理端：

  -------------------------------------------------------------------------------------------------------------
  方法                    路径                                                          说明
  ----------------------- ------------------------------------------------------------- -----------------------
  POST                    `/admin/api/v1/lottery/activities`                            创建活动

  PATCH                   `/admin/api/v1/lottery/activities/{activity_id}`              修改活动

  POST                    `/admin/api/v1/lottery/sessions`                              创建场次

  POST                    `/admin/api/v1/lottery/sessions/{session_id}/open`            开放场次

  POST                    `/admin/api/v1/lottery/sessions/{session_id}/close`           关闭参与

  GET                     `/admin/api/v1/lottery/sessions/{session_id}/draw`            查询开奖

  POST                    `/admin/api/v1/lottery/sessions/{session_id}/retry-rewards`   补偿失败奖励

  GET                     `/admin/api/v1/lottery/rewards`                               查询发奖记录
  -------------------------------------------------------------------------------------------------------------

开奖由 Worker
执行，不提供普通运营人员任意指定中奖人的接口。人工干预必须走高权限和审计。

## 14. 通知、管理和运维 API

通知：

  方法   路径                                             说明
  ------ ------------------------------------------------ ----------
  GET    `/api/v1/notifications`                          通知列表
  GET    `/api/v1/notifications/{notification_id}`        通知详情
  POST   `/api/v1/notifications/{notification_id}/read`   标记已读
  POST   `/api/v1/notifications/read-all`                 全部已读

管理端商品、库存：

  方法    路径                                              说明
  ------- ------------------------------------------------- ------------
  POST    `/admin/api/v1/products`                          创建商品
  PATCH   `/admin/api/v1/products/{product_id}`             修改商品
  POST    `/admin/api/v1/products/{product_id}/publish`     上架
  POST    `/admin/api/v1/products/{product_id}/unpublish`   下架
  GET     `/admin/api/v1/inventory/stocks`                  库存查询
  POST    `/admin/api/v1/inventory/adjustments`             库存调整单
  GET     `/admin/api/v1/inventory/reservations`            预占记录

管理端订单、退款：

  ----------------------------------------------------------------------------------------------
  方法                    路径                                           说明
  ----------------------- ---------------------------------------------- -----------------------
  GET                     `/admin/api/v1/orders`                         订单查询

  GET                     `/admin/api/v1/orders/{order_no}`              订单详情

  GET                     `/admin/api/v1/orders/{order_no}/exceptions`   异常记录

  GET                     `/admin/api/v1/refunds`                        退款查询

  POST                    `/admin/api/v1/refunds/{refund_no}/approve`    普通退款审核通过（超级管理员）

  POST                    `/admin/api/v1/refunds/{refund_no}/reject`     拒绝退款（超级管理员）
  ----------------------------------------------------------------------------------------------

配置、审计和补偿：

  方法   路径                                    说明
  ------ --------------------------------------- --------------
  GET    `/admin/api/v1/configs`                 配置列表
  GET    `/admin/api/v1/configs/{key}`           配置详情
  PUT    `/admin/api/v1/configs/{key}`           修改配置
  GET    `/admin/api/v1/audit-logs`              审计查询
  GET    `/admin/api/v1/tasks`                   补偿任务列表
  GET    `/admin/api/v1/tasks/{task_no}`         补偿任务详情
  POST   `/admin/api/v1/tasks/{task_no}/retry`   授权重试

健康检查：`GET /health` 为存活检查；`GET /ready` 为就绪检查；`/metrics`
仅允许监控网络访问。

FND-001 探针使用独立响应，不套业务响应信封：`GET /health` 返回 HTTP 200
和 `{"status":"ok"}`；`GET /ready` 在 API 初始化完成后返回 HTTP 200
和 `{"status":"ready"}`，进入停止流程后返回 HTTP 503 和
`{"status":"not_ready"}`（监听关闭后不再响应）。当前没有数据库或消息依赖，
就绪仅代表 API 自身已初始化；不表示未来业务或外部设施就绪。Worker 当前不开 HTTP 端口。

库存调整、业务补偿不得通过直接修改业务状态完成，必须生成调整单/补偿任务并保留审计。

## 15. 内部模块应用契约

Go 模块化单体优先通过 interface 暴露应用能力，例如：

``` go
type InventoryService interface {
    Reserve(ctx context.Context, cmd ReserveCommand) (ReservationResult, error)
    Confirm(ctx context.Context, reservationNo string) error
    Release(ctx context.Context, reservationNo string) error
}
```

关键依赖：

  调用方             目标           能力
  ------------------ -------------- ------------------------------
  Order              Product        查询 SKU、价格和快照
  Order              Inventory      普通及秒杀预占、确认、释放
  Order              Point          S5 才接入积分冻结、消费、释放
  入口与 Order        Payment        入口创建支付，Order 内部关单查证
  Seckill            Risk           风控校验
  Seckill            Inventory      秒杀划拨、停用清退和查询
  Seckill            Order          创建秒杀订单
  Lottery            Level          查询等级和权重快照
  Lottery            Point          中奖积分发放
  Order 事件消费者   Level          消费贡献更新
  各业务模块         Notification   发布通知事件

禁止跨模块直接访问 Repository/DAO、读写对方表、跨模块 JOIN
或在一个事务中直接修改多个模块的业务表。支付模块不直接改订单表；秒杀模块不直接写订单表；抽奖模块不直接写积分账户。

## 16. 错误码目录

  错误码                      HTTP 含义
  ------------------------- ------ ------------------------
  VALIDATION_ERROR             400 参数格式错误
  UNAUTHORIZED                 401 未认证
  FORBIDDEN                    403 无权限
  RESOURCE_NOT_FOUND           404 资源不存在
  IDEMPOTENCY_CONFLICT         409 同键不同请求
  USER_DISABLED                403 用户不可用
  PRODUCT_OFF_SHELF            422 商品下架
  SKU_NOT_AVAILABLE            422 SKU 不可售
  INVENTORY_INSUFFICIENT       409 库存不足
  RESERVATION_CONFLICT         409 预占状态冲突
  ORDER_STATUS_CONFLICT        409 订单状态冲突
  PAYMENT_AMOUNT_MISMATCH      409 支付金额不符
  PAYMENT_STATUS_UNKNOWN       409 支付结果未知
  REFUND_AMOUNT_EXCEEDED       422 超出可退金额
  SECKILL_NOT_STARTED          422 秒杀未开始
  SECKILL_ENDED                422 秒杀已结束
  SECKILL_SOLD_OUT             409 秒杀售罄
  SECKILL_LIMIT_EXCEEDED       409 超过限购
  POINT_INSUFFICIENT           409 积分不足
  POINT_FREEZE_CONFLICT        409 冻结状态冲突
  LOTTERY_NOT_OPEN             422 抽奖未开放
  LOTTERY_ALREADY_JOINED       409 已参与
  LOTTERY_NOT_PUBLISHED        409 结果未公布
  RISK_REJECTED                403 风控拒绝
  RATE_LIMITED                 429 请求过频
  DEPENDENCY_TIMEOUT           504 依赖超时，结果可能未知
  SYSTEM_BUSY                  503 系统繁忙
  INTERNAL_ERROR               500 未预期错误

业务错误码必须稳定。对于可能已在下游成功的超时操作，返回业务查询标识，不能建议客户端换新幂等键重试。

## 17. 幂等与并发规范

  操作            幂等依据
  --------------- ------------------------------------------
  创建订单        `user_id + Idempotency-Key`
  创建支付        `user_id + Idempotency-Key + order_no`
  申请退款        `user_id + Idempotency-Key`
  秒杀请求        `user_id + Idempotency-Key + session_id`
  抽奖参与        `session_id + user_id`
  积分冻结        `biz_type + biz_no`
  积分消费/释放   `freeze_no + operation`
  积分发放        `reward_no` 或稳定 grant key
  库存调整        `adjustment_no`
  消息消费        `consumer_name + event_id`

同一幂等键、相同请求返回原结果；同键不同请求返回冲突；处理中返回业务编号和状态。余额、库存和限购的最终并发正确性由模块内条件更新、唯一索引、行锁和状态机保障，不能只依赖
API 层。

## 18. Go 实现规范

建议 DTO 与领域模型隔离：

``` text
internal/
  modules/
    order/
      api/                  # 公开 Go 契约，无传输依赖
      transport/
        http/
          handler.go
          request.go
          response.go
      application/
        command.go
        query.go
        service.go
      domain/
      infrastructure/
```

Handler 只负责解析请求、基础校验、身份提取、调用 Application
Service、映射响应和错误；不得实现订单状态机、库存扣减、积分计算或开奖算法。

所有应用服务接收 `context.Context`。数据库、Redis、MQ
和外部渠道调用设置超时。HTTP Request Context 不得保存到长期 Worker
任务中。

建议维护 OpenAPI 3.1：

``` text
api/
  openapi/
    public.yaml
    admin.yaml
    callbacks.yaml
    internal.yaml
  schemas/
    common.json
    order.yaml
    payment.yaml
    seckill.yaml
    point.yaml
    lottery.yaml
```

OpenAPI、Go DTO、Handler 行为和测试必须一致。

## 19. 接口验收标准

每个接口至少满足：

-   [ ] 路径、方法、模块归属正确。
-   [ ] 请求字段、类型、必填和枚举明确。
-   [ ] 响应字段和 HTTP 状态码明确。
-   [ ] 权限和用户数据隔离完成。
-   [ ] 金额、积分和数量单位明确。
-   [ ] 幂等机制实现且有唯一约束兜底。
-   [ ] 并发由业务层正确处理。
-   [ ] 错误码稳定，不泄露内部信息。
-   [ ] 日志含 request_id、trace_id 和关键业务编号。
-   [ ] OpenAPI 与实际接口一致。
-   [ ] 单元、集成、异常测试通过。
-   [ ] 异步接口支持状态查询、重复请求和失败恢复。

关键专项验收： -
订单：客户端价格不可信；重复请求不重复下单；库存/积分补偿可靠。 -
支付：签名、金额和币种校验；重复回调不重复处理；UNKNOWN 可对账。 -
秒杀：202 仅表示受理；数据库再次校验配额；失败回补幂等。 -
抽奖：参与防重；快照不可被后续等级变化覆盖；公布前结果不可见；发奖不重复入账。

## 20. 待确认事项

  编号     事项                             影响接口
  -------- -------------------------------- ------------------
  API-01   S1 用户名密码，已确认             见 BAS-001
  API-02   S1 启用轮换 Refresh，已确认       见 BAS-001
  API-03   S2 单仓 DEFAULT                   商品、结算、订单
  API-04   S2 不开放优惠券及满减          结算、订单
  API-05   S2 禁止抵扣，S5 定比例及上限     结算、订单
  API-06   秒杀首期禁用积分（§11）             秒杀下单
  API-07   未支付恢复、已购不恢复（§11）     秒杀、取消
  API-08   S2 MOCK / TEST，真实渠道留 OPS-006           支付、回调
  API-09   普通售后仅超级管理员审核             退款
  API-10   消费贡献计算口径                 等级
  API-11   抽奖是否需要积分门槛/消耗        抽奖参与
  API-12   各等级抽奖权重                   等级、抽奖
  API-13   奖励是否仅积分                   奖励查询
  API-14   是否要求公开可验证开奖           开奖结果
  API-15   S2 仅基础售后，不建物流或退货入库         订单、退款、库存

规则确认后应更新接口 Schema、示例和测试用例，再冻结契约。

## 21. 建议开发顺序

  阶段   接口范围                           验收目标
  ------ ---------------------------------- ------------------------
  1      Auth、User、Address                认证和用户基础资料
  2      Category、Product、SKU、Cart       商品浏览和购物车
  3      Inventory 内部能力、Order          普通订单和库存预占
  4      Payment、Callback、Refund          支付、回调和退款
  5      Outbox/Inbox、Worker、补偿         超时关闭和异常恢复
  6      Seckill                            抢购、异步下单和查询
  7      Point、Level                       积分账户和消费等级
  8      Lottery                            参与、开奖、公布和发奖
  9      Admin、Risk、Notification、Audit   运营、风控和审计

## 22. 契约冻结原则

1.  本文定义调用方可见行为；核心业务文档定义业务规则；数据库文档定义持久化结构。
2.  接口不能绕过所属模块的领域规则和状态机。
3.  异步接口必须定义受理状态、最终结果查询和失败恢复。
4.  库存、资金、积分和发奖接口必须具备幂等及审计能力。
5.  对结果未知的操作，先查询业务事实，再决定重试或补偿。
6.  破坏性接口变更应升级主版本或提供迁移期。
7.  OpenAPI、Go DTO、Handler 和自动化测试必须保持一致。

**目标：** 让前端、后端、测试和 Worker
对每个接口的输入、输出、权限、状态变化、幂等要求和失败语义形成一致理解。

## FND-002 公共契约落地（2026-11-11）

公共 Schema 是 api/schemas/common.json；api/openapi/public.yaml 仅引用公共组件，paths 为空不表示已有业务 API。其余分组随任务创建。共享 Go 值在 internal/shared/contract；健康探针维持 FND-001 的独立响应。

输出时间固定 UTC 三位毫秒；带时区输入规范化并截断到毫秒，拒绝无时区和无效日期。ID 是字符串，金额仍为 JSON 整数分；无符号值 uint64、有符号变动 int64，计算必须检查边界。数值范围是工程表示范围，不代表业务允许额度。客户端金额解析也应保留整数精度。

分页缺省值只用于省略参数；显式零不能表示省略。Page.Items 必须初始化为空数组而非 null。共享错误映射仅包含通用码；业务码由所属模块按 §16 映射，未知错误统一 INTERNAL_ERROR，原始错误只供脱敏日志，不进入 message/details。

## 数据库替代约束与 API 错误衔接（ADR-008）

开发数据库改为 MySQL 8.0.12+，行内不变量由数据库设计 §23.11 的触发器保障，不依赖 CHECK。此技术变更不修改现有请求/响应 Schema、业务规则或 §16 错误码。

条件更新失败必须由应用层按具体用例识别库存不足/状态冲突等已定义错误。触发器 SQLSTATE 45000 的原始 MESSAGE_TEXT 仅供 Infrastructure 按数据库约束标识识别和脱敏诊断；不按 45000 一概映射 400/409。领域/应用预校验之后仍触发守恒或租约不变量错误时，作为内部一致性失败回滚并映射 INTERNAL_ERROR，不向客户端泄露表名、触发器名或 SQL。某业务存在可预期映射时在该模块冻结任务明确定义，不能本次臆造新的业务错误政策。

## FND-003 readiness 实现衔接

启用的 MySQL/Redis 在 API/Worker 启动时检查版本及连接。/ready 对每个已启用依赖执行有界 PING，总预算由 dependency_timeout 决定；任一失败或进程关闭期间返回 503 {"status":"not_ready"}，恢复后返回 200 {"status":"ready"}。未启用依赖时维持进程就绪语义。/health 不检查数据库。不得输出地址、用户名、密码或 SQL 错误。真实 MySQL 故障验收见 FND-003 记录，接口实现不等于该验收已通过。


### FND-004 通用幂等存储边界

调用者显式提供作用域、幂等键、规范化请求的 SHA-256 摘要和 expires_at。作用域与键按原始 UTF-8 精确匹配，区分大小写、重音和尾部空格；非空且至多 128 字符。同键异摘要使用 IDEMPOTENCY_CONFLICT（HTTP 409）；同摘要读取原结果或处理中业务查询锚点。记录与本地业务事实同事务提交；过期不会自动删除、抢占或触发重做，业务唯一约束始终保留。具体业务作用域、保留期、查询锚点及外部未知结果恢复由所属业务任务确认。本任务不新增业务 HTTP 路由。


FND-005：显式启用 RabbitMQ 后，API readiness 将其作为当前必需依赖检查；连接不可用时返回现有未就绪响应。业务路由、公共错误 Schema、事件 envelope 均无新增或变更。


FND-006 仅提供内部 Go 任务入队、查询与 handler 注册接口，不增加 HTTP 路由或业务事件。task_key 为调用者提供的全局作用域精确键；同内容重复返回原任务，异内容或 task_no 占用返回内部冲突错误，具体业务端点映射留所属任务。管理重试/恢复接口仍归 REL-001，不开放无鉴权临时入口。


## BAS-001：S1 可执行契约索引（2026-11-13）

完整字段及操作在 [OpenAPI](../api/openapi/public.yaml)、[业务 Schema](../api/schemas/bas.json)、[正例](../api/examples/bas.json)；本文描述语义，字段限制同步维护。接口冻结不表示已上线；S1 不包含 checkout-preview、库存和后续运营入口。

公共 envelope 沿用 common.json。成功为 200，注册、创建地址/类目/SPU/SKU 为 201；空结果返回 data={}，不用 204。未知字段、空 PATCH、字段格式/边界非法为 400 VALIDATION_ERROR。不存在/跨用户单项为 404 RESOURCE_NOT_FOUND（重复删除购物车例外见 B）。数据库或 Redis 必需依赖故障为 503 SYSTEM_BUSY，不泄露连接信息。

### 认证与用户资源

- /api/v1/auth/register/login 使用 Credentials；register→User，login→UserTokens；refresh 输入 RefreshRequest→UserTokens，无 Bearer；logout 需要 UserBearer→Empty。/users/me GET→User，PATCH ProfilePatch→User。
- /admin/api/v1/auth/login/refresh/logout 与用户接口同构，使用 AdminTokens/AdminBearer，管理员无注册入口。JWT realm/aud 不符或失效为 401 UNAUTHORIZED。用户名冲突 409 CONFLICT；密码错误及不存在账号统一 401；限流 429 RATE_LIMITED，返回 Retry-After 剩余整秒向上取整。
- Access 的 expires_in 为实际签发寿命秒数，1～900；临近会话到期取 min(900, floor(剩余秒数))，不足 1 秒返回 401。Refresh 不延长 session_expires_at。Token 响应禁止缓存（Cache-Control: no-store），原文不进日志。刷新请求不需要仍有效的 Access。
- 地址列表返回 AddressList；新增/详情/修改/设默认返回 Address；删除返回 Empty。is_default 默认、数量和并发规则见 B；超限 409 ADDRESS_LIMIT_EXCEEDED。

### 商品、管理和购物车

BAS-006 使用当前用户会话。首次读返回空 items。新增项默认选中，重复添加保留 selected。单次 quantity 超出 1～999 返回 400，累计超过 999 或新增第 201 种返回 409。不可售项仅可修改 selected 或删除。合法 ID 删除始终返回 200 和空 data（含缺失、越权和重复删除），PATCH 缺失或越权为 404。查询仅展示当前商品信息，价格与库存未锁定。

商品操作的审计快照按 target_type 区分 name 上限。Product 为 255 个字符，Category 为 128 个字符。SKU 使用 sku_name。管理读取含禁用项，公开查询在每次请求按当前可售性筛选。

| 入口 | 请求 / 响应 | 权限 |
| --- | --- | --- |
| GET /api/v1/categories、/products、/products/{product_id}、/skus/{sku_id} | CategoryList、ProductPage、Product、SKU | 匿名；仅可售数据 |
| GET/POST /admin/api/v1/categories；GET/PATCH /categories/{category_id} | CategoryCreate/Patch；CategoryList/Category | product.read/write |
| GET/POST /admin/api/v1/products；GET/PATCH /products/{product_id} | ProductCreate/Patch；ProductPage/Product | product.read/write |
| POST /admin/api/v1/products/{product_id}/publish 或 /unpublish | Reason→Product | product.write |
| GET/POST /admin/api/v1/products/{product_id}/skus；GET/PATCH /admin/api/v1/skus/{sku_id} | SKUCreate/Patch；SKUPage/SKU | product.read/write |
| GET /admin/api/v1/audit-logs | AuditPage；operator_id/module/target_id/created_from/created_to/page/page_size | audit.read |
| GET /api/v1/cart；POST /api/v1/cart/items；PATCH/DELETE /api/v1/cart/items/{item_id} | Cart；CartAdd/Patch→CartItem；删除→Empty | 当前用户 |

表中简写的管理路径沿用 /admin/api/v1 前缀，完整路径以同步的 OpenAPI 为准。所有管理写请求含 reason。身份、所有权、权限判定优先于业务资源读取。商品上架前置不满足返回 409 INVALID_STATE；SKU/类目编码冲突为 CONFLICT；购物车超限 CART_LIMIT_EXCEEDED、不可售 PRODUCT_UNAVAILABLE。S1 写接口不承诺自动请求幂等：POST 重试可能重复执行；默认切换和数量 PATCH 是状态赋值，重复添加会累加。客户端不得盲重试不确定 POST。购物车并发效果由数据库约束/事务保障，不等于网络请求去重。

所有 JSON ID 是 uint64 十进制字符串（非零，应用检查最大值）；时间 UTC 毫秒。密码与 TEXT 字节长度用自定义 format 校验，通用 OpenAPI 客户端可能忽略，服务端必须复核。默认值、排序、NULL/省略、下架可见性及 DTO→存储映射分别见 B 和 D 的 BAS-001 节。不得将旧章节简化示例当作完整响应 Schema。


### BAS-007 内部风控契约与 HTTP 适配

`risk/api.Service` 提供 Check(context.Context, Input) 和 RecordPasswordResult(context.Context, Attempt, bool)，返回 Decision 和 error；Decision.Code 空且 error=nil 才允许继续，不能忽略 error 或只检查 Allowed。Check 输入 Scene/Realm/Account/IP/UserID/DeviceID/RequestID/TraceID，可信 IP 和身份由入口产生。LOGIN 放行结果包含 900 秒有效 Attempt，认证后原样回传，失败重试不得更换 attempt 来重复记账。

无公开 Risk HTTP 接口或新的业务事件。认证路由尚未实现；BAS-002 必须先调用 Check，再验证密码并调用 RecordPasswordResult，再进入用户/会话事务。适配器 risk/transport/http.Reject 返回统一响应，错误码 RISK_REJECTED=403、RATE_LIMITED=429、SYSTEM_BUSY=503、VALIDATION_ERROR=400；429 携带 Retry-After 向上取整秒，客户端不可得到命中规则或账号是否存在。OpenAPI 已补认证入口的 403 响应。退出不接此限流，已登录业务调用不隐式使用认证 IP 配额。


### BAS-002 六个用户接口落地

现有注册/登录/刷新/退出、GET/PATCH users/me 已实现，字段与 BAS-001 Schema 保持一致；其他接口仍按所属任务实施。auth.enabled=false 时这些路由不存在（404），启用配置错误导致启动失败，不降级成无鉴权接口。JWT 仅从单个 Authorization: Bearer 请求头读取，拒绝错误/缺失签名算法、声明、身份域和会话归属。

JSON 请求必须为单个对象，拒绝未知/重复字段、非 UTF-8 和超出 16 KiB 的正文，统一 400；PATCH 区分省略与 NULL。认证和资料响应均设置 Cache-Control: no-store。请求/链路 ID 使用现有风控约束，缺省生成随机值，非法输入拒绝；日志只记录路由、状态、请求/链路及已认证用户 ID，不记录凭证或完整正文。

user/api 公开 Register/Login/Refresh/ResolveSession/Logout/Profile/UpdateProfile 及受信任 SetStatus；后续模块不读 user 表。Identity 仅由可信入口 ResolveSession 产生，不从客户端 ID 绑定。未来管理账户状态操作的授权/审计归 BAS-004。新增真实响应验收脚本 scripts/check_user_contracts.py，读取隔离测试的 HTTP 输出，失败也不打印 Token。

## BAS-004 实现入口（2026-11-15）

admin.enabled 显式启用 POST /admin/api/v1/auth/login、refresh、logout 及 GET /admin/api/v1/audit-logs；默认关闭。认证沿用冻结 AdminTokens/AdminBearer，查询要求 audit.read，使用冻结 AuditPage。拒绝未知/重复输入字段，401 身份无效、403 权限不足、400 参数错误、503 必需依赖失败。管理员角色与权限不从 JWT 快照信任。CLI 不是新增 HTTP 契约；命令不接受密码/Token 参数或环境变量，使用终端隐藏输入，新密码二次确认。

### BAS-003 地址列表顺序

用户确认默认地址优先，其余按创建时间倒序，同毫秒按 ID 倒序。仅列本人有效地址，不分页，空列表 items 为 []。

地址六个操作沿用 auth.enabled 与 UserBearer。部署前迁移至 00006。首条有效地址强制默认，显式 PATCH false 可取消默认，删除后不补选。重复设默认与同值更新成功。PATCH 省略字段保持原值，仅 postal_code 允许 null。跨用户、已删除和不存在的地址均返回 404 RESOURCE_NOT_FOUND，含重复删除。地址 ID 必须为规范非零十进制 uint64 字符串。

## TRD-001 · S2 普通交易 HTTP 契约与字段映射

[trade.yaml](../api/openapi/trade.yaml) 为 OpenAPI 3.1 设计契约，和 S1 public.yaml 并列，已实现操作以 x-implemented-task 标记。三个库存管理操作由 inventory.enabled 开启。结算预览、普通创建、本人列表、详情和状态查询由 order.enabled 开启。§8～10 示例是 data 或请求体。成功沿用 common.Success，错误 common.Failure，MOCK 成功回调单独应答。所有 ID 按字符串传输，金额整数分，时间 UTC 毫秒。写入 JSON 禁止未列字段，明确拒绝客户端金额、优惠券、满减与非零积分。ID 非空，数据库数值 ID 另校验正 uint64，金额运算检查 uint64 溢出。

### 入口与返回

| 接口组 | 调用条件和字段映射 | 正常与失败结果 |
| --- | --- | --- |
| POST /api/v1/cart/checkout-preview | UserBearer。直接购买用 items，购物车用 cart_item_ids，两者只能有一项。显式 ID 可含未选中项，按本人读取。address_id 查本人地址。SKU 去重并校验 1～200 种，每种 1～999 件 | 200 Quote，quote_id、expires_at、SKU 和单价、金额来自 order_quote，15 分钟不锁价。重复 ID、重复 SKU 或混用 400，缺失或越权 404，不可售 422 |
| POST /api/v1/orders | Submit 绑定用户、地址 ID、来源、商品及数量，购物车还核对原明细和版本。重新取价和地址，校验风控。order_type=NORMAL，remark 写 order_main，商品字段写 order_item | 201 Summary，202 CREATING，重放 200 或原业务失败。过期、已用、不匹配、缺货 409；涨价 409 PRICE_INCREASED，details.quote 为新报价，显示后由用户确认再提交。已落 CREATE_FAILED 的错误带 details.order_no |
| GET orders、详情、status 与 POST cancel | 本人范围。Summary 来自 order_main，Order 追加 address_snapshot 与 items，order_item_id 取明细主键，product_name、sku_name、image 来自快照。退款状态按订单关联的退款记录投影，完整明细查退款列表 | 列表按创建时间及 ID 倒序，时间筛选左闭右开。取消仅待付受理 202，重放显示当前状态，不承诺释放完成。已支付走退款，冲突 409。关闭可与退款处理中并存 |
| 创建、查询支付及订单支付列表 | 从 Order 读取用户、截止与金额，Payment 独立登记。channel→channel_code，expires_at→expire_at，payment_payload 仅当前有效尝试的渠道参数，不得记录敏感值 | 201 新建、200 复用、202 已登记待查。UNKNOWN 返回原号及状态，过期或已关闭拒绝新建。关闭只由内部 Order 调用，不公开 close |
| 创建、查询退款及订单退款列表 | Order 生成 refund_no，关联原有效 payment_no。明细 amount=成交单价×件数，总额映射 refund_amount。FULL 展开余量，PARTIAL 禁空、重复 ID、越界。SYSTEM 异常按独立原交易全额，不生成虚假商品 | 202 已受理，原键 200 重放。同单在途、到期 409，超额 422，越权 404。reapply_until 表示失败明细补期截止。拒绝说明仅本人可读，internal_remark 不进用户响应 |
| 管理库存 | inventory.read 查 stocks、reservations，inventory.adjust 写 adjustments。SUPER_ADMIN、INVENTORY_OPERATOR 可读写，PRODUCT_OPERATOR 和 AUDITOR 只读。warehouse_code 固定 DEFAULT，order_no 对应 NORMAL 的 biz_no | 调整单 adjustment_no 防重，非零有符号 delta，禁重复 SKU，原因必填。201 创建，200 重放，异内容同号或下溢 409，溢出 422，依赖异常 503，不部分执行 |
| 管理订单与退款 | S2 最小授权 SUPER_ADMIN，GET orders、详情、exceptions、refunds。POST /admin/api/v1/refunds/{refund_no}/approve、reject 仅 PENDING_REVIEW 可裁决。审核在 Order，退款渠道在 Payment | 通过 202，拒绝 200，冲突 409。拒绝码及说明必填，说明 1～500 非空白字符，可选内部备注最多 1000 字。审核只改变申请决定，不能改金额 |
| 异常退款 query、retry | 同前缀 POST，SUPER_ADMIN 必填 reason。query 只查原请求，retry 仅已转人工 SYSTEM，重查原尝试后条件登记单次操作。人工审计与操作任务同提交 | 200 当前记录或 202 接受。普通退款、已成功、存在有效尝试、未知、未排除故障均禁止 retry，409。不得手工覆盖结果 |
| POST /admin/api/v1/mock/payments/{payment_no}/trigger、mock/refunds/{refund_no}/trigger | SUPER_ADMIN 独立权限检查和审计。仅在 local/test 显式启用。普通 API 不接受 scenario。夹具可指定初始化结果，默认等待触发 | 202 接受或 200 重放。DELAY 必填 delay_ms。DROP 抑制通知，DUPLICATE 重投同事件，DOUBLE_CHARGE 为支付独立交易，OUT_OF_ORDER 注入乱序。不得绕过渠道直接改业务表 |

写操作除预览、渠道回调、以 adjustment_no 防重的调整单外均需 Idempotency-Key（UUID）。订单、支付和退款作用域见 §17 和 01；其他写按主体、操作、路径目标与键持久防重。请求摘要包含路径和规范化正文。相同键异内容 409 IDEMPOTENCY_CONFLICT。普通认证失败 401，角色不足或风险拒绝 403，缺失及用户越权 404，限流 429，依赖未知 504 时携带可用业务编号或原键查证，不提示换键。列表 page 默认 1，page_size 1～100（默认 20），返回 items、page、page_size、total。未知状态不得显示为已退款。

### MOCK 通知与内部能力

- POST /callbacks/v1/payments/MOCK 和 /callbacks/v1/refunds/MOCK 仅限已启用环境。按渠道配置的独立测试密钥对 X-Mock-Timestamp、路径、原始正文三段以 LF 分隔做 HMAC-SHA256，X-Mock-Signature 用小写十六进制。验签失败 401。核对环境、商户、应用号、订单号、支付单号、渠道交易、币种、金额和退款编号。occurred_at 是该次状态发生时间，成功时为渠道成功时间。禁止以客户端时间或通知接收时间替代。
- 渠道事件 ID 在 MOCK 内跨支付退款唯一，指纹取业务种类、渠道、事件和原始业务字段的规范摘要，不含投递时间及签名。已提交同事实重投返回 HTTP 200 {"code":"SUCCESS"}，相同 ID 不同事实或金额冲突 409，保留异常。无事件 ID 的真实渠道规则属 OPS-006。只有提交回调日志、资金状态和所需 Outbox 后才应答。暂时故障 5xx 或无应答按 02 B08 重投，明确校验错误停止。
- 内部能力均传 context、超时和稳定业务号。入口查 Order 支付资格再调用 Payment.Create，Order 关单调用 Payment.CloseAndQuery，恢复查原订单的支付事实及关闭门禁。Order 调用 Inventory.Reserve/GetReservation/Release，Inventory 消费 OrderPaid 确认，Cart.GetSelection 增加 version，Cart.RemoveIfVersion 接收用户和原明细版本对。Order 调用 Payment.CreateRefund/GetRefund，按原 refund_no 恢复。均禁止共享写事务。

### 事件 v1 目录

复用 [统一信封](../api/events/envelope.json)，event_version=1。aggregate_id 与下表的业务号一致，payload 为严格字段集。每次事实用稳定 event_id，重放不重新生成；消费按 consumer_name 和 event_id 去重，独立校验状态与原业务号。乱序按 02 事务矩阵恢复。不暴露个人地址、密钥或完整支付凭据。

| 事件及 Schema | 唯一生产者 / 聚合编号 | 事实来源及 S2 消费边界 |
| --- | --- | --- |
| [OrderCreated](../api/events/order-created.v1.json) | order / Order / order_no | 首次待支付，用户、预占、应付及截止来自订单。保留事实，不触发二次预占 |
| [PaymentSucceeded](../api/events/payment-succeeded.v1.json) | payment / Payment / payment_no | payment_trade 的独立渠道成功事实、金额及实付时间。Order 按 gate 候选和关单规则裁决 |
| [OrderPaid](../api/events/order-paid.v1.json) | order / Order / order_no | winning_payment_no 映射 payment_no，携带原预占和付款快照。Inventory 确认一次 |
| [OrderCloseRequested](../api/events/order-close-requested.v1.json) | order / Order / order_no | 关单原因、预占号、用户和币种。仅唤醒订单关单任务 |
| [OrderClosed](../api/events/order-closed.v1.json) | order / Order / order_no | 原因、关闭时间、预占号。不得触发重复释放 |
| [RefundSucceeded](../api/events/refund-succeeded.v1.json) | payment / Refund / refund_no | 原渠道交易、退款种类、金额和成功时间。仅 Order 入账，不直接驱动库存或等级 |

库存调整、审核、人工查证与重试、模拟控制的管理写操作须随所属业务写可靠审计 Outbox。AdminOperationRecorded v1 已支持 inventory.adjust，目标为 InventoryAdjustment 数字 ID，after 仅含 adjustment_no，原因单独记录。后续管理写接口实现前必须同时扩展生产与消费验证、动作和脱敏快照白名单及契约测试，禁止伪装成商品操作或跳过审计。

### TRD-003 接口补充

下单前先按用户及 Idempotency-Key 查已落单请求。新请求经地址、销售状态、服务端金额校验后执行 B17 风控。黑名单拒绝 403 RISK_REJECTED，限流 429 RATE_LIMITED，交易依赖不可用 503 SERVICE_UNAVAILABLE。报价过期、原报价已用、数量或购物车版本不符分别返回 QUOTE_EXPIRED、QUOTE_USED、QUOTE_MISMATCH。涨价返回新报价，用户重新确认后提交。进入 CREATING 后结果未知返回 202，查询原订单或原键重放。CREATE_FAILED 详情及状态保留 create_failure_code。

普通订单的 address_snapshot.address 由省、市、区和详细地址以空格拼接。订单列表只列本人普通订单，空页返回空数组。支付、取消、退款与管理端订单查询尚未注册。

### TRD-004 已接入的支付操作

显式启用 payment.mock_enabled 后，开放 trade.yaml 标为 TRD-004 的支付创建、订单支付列表、本人支付详情及超级管理员 MOCK 支付控制四个操作。订单支付 POST 须携带 UUID 幂等键，仅接受 channel=MOCK 和 payment_method=TEST。有效支付复用返回 200，新增 201，INIT 或 UNKNOWN 返回 202。支付参数仅在 PROCESSING、未过期且未封门禁时返回。控制操作首次接受 202，重放 200，异内容同键 409。管理审计模块 payment、动作 payment.mock.trigger、目标 MockPaymentOperation，脱敏快照只保留 payment_no 与 scenario。没有独立 HTTP 关支付入口。

模拟渠道默认等待触发。控制端仅更新渠道并记录审计，支付通过原号查证取得结果。DELAY 在约定时间产生成功事实，DROP、DUPLICATE、OUT_OF_ORDER 生成相应通知夹具，DOUBLE_CHARGE 生成两笔独立扣款。HTTP 回调投递、验签及消费者由 TRD-005 接续。

### TRD-005 支付回调已接入

POST /callbacks/v1/payments/MOCK 仅 local、test 显式启用。应用标识 ordersys，商户 ordersys-mock，使用独立回调密钥。签名按上文三段规则验证，时间戳为 UTC 毫秒，事件 ID 和业务摘要决定幂等。成功或同事实重放返回 200 及 `{"code":"SUCCESS"}`。非法输入 400，签名无效 401，支付不存在 404，金额币种不符或事件冲突 409，存储不可用 503。支付成功后可查询订单 paid_at 和 refund_deadline。退款回调未开放。

### TRD-006 取消与支付异常

本人 POST /api/v1/orders/{order_no}/cancel 必填 UUID Idempotency-Key，允许无正文、空对象或仅含 1～500 字且非纯空白的 reason。用户、订单、键共同定位本操作。同键同内容返回 200 当前 State，异内容返回 409 IDEMPOTENCY_CONFLICT。首次仅待付受理 202，其他状态返回 409 ORDER_STATUS_CONFLICT，非本人及不存在均为 404。截止时刻起可由 Worker 受理超时关闭，已受理原因不可覆盖。关闭后 State 含 closed_at，已建系统退款单的关单显示 refund_status=PENDING，执行结果由 TRD-007 接入。

GET /admin/api/v1/orders/{order_no}/exceptions 使用 AdminBearer 并实时校验 SUPER_ADMIN，按创建时间和 ID 倒序分页。OPEN 等待登记退款，REFUND_CREATED 含 refund_no。异常类型包括 LATE_PAYMENT、AMOUNT_MISMATCH、NON_WINNER、ORDER_STATE。响应不含渠道流水号及原始通知。

### TRD-007 退款接口已接入

见 [交易 OpenAPI](../api/openapi/trade.yaml) 标记 TRD-007 的十个操作。S2 沿用显式启用 MOCK 的 local/test 环境。用户申请、订单退款列表和本人退款详情按登录身份隔离，管理列表、审核、主动查询、单次重试和模拟控制实时校验 SUPER_ADMIN。申请与审核通过返回 202，拒绝返回 200。查询及受控重试首次受理返回 202，原键重放返回 200。拒绝说明供本人查看，内部备注仅出现在授权管理响应。

POST /callbacks/v1/refunds/MOCK 采用 §4.4 签名，channel_refund_no 对应当前或历史渠道尝试，channel_trade_no 为原扣款。与支付共享渠道事件唯一域，重复已提交事实应答 200。无效签名 401、关联或金额冲突 409、可恢复存储故障 503。管理审计新增 order 和 payment 下的 RefundOperation，摘要仅含退款号及适用的模拟场景。关单异常创建退款后按异步投影展示进度，状态 REFUND_SUCCEEDED 或 REFUND_FAILED 分别表示已退或需跟进。

### REL-001 管理失败队列

详见 [可靠性 OpenAPI](../api/openapi/reliability.yaml)。沿用 AdminBearer、统一响应和 UTC 毫秒时间。三个入口实时校验 tasks.manage，仅 SUPER_ADMIN 有权。未认证 401，权限不足 403，参数错误 400，记录不存在 404，设施不可用 503。

- GET /admin/api/v1/tasks 按创建时间及定位号倒序，page 默认 1、page_size 默认 20 且不超过 100。可按 source 过滤 WORKER、CONSUMER 或 OUTBOX。只列终止失败和已经授权的记录。GET /admin/api/v1/tasks/{task_no} 返回同结构详情。task_no 为管理定位号 T 或 O 加正整数，original_no 为原任务号或事件号。返回来源、类型、业务编号、状态、累计尝试、固定错误类别、创建时间和可用的下次运行时间。禁止返回 payload、凭据或原始错误。
- next_action 为 RETRY 可申请一次、WAIT 等待执行、VERIFY 原号查证、INVESTIGATE 排查或 NONE 已完成。POST /admin/api/v1/tasks/{task_no}/retry 只接受 JSON reason 字段（1～500 字，非纯空白），必填 UUID Idempotency-Key。同管理员同键绑定定位号和原因。首次 202，原请求重放 200，均返回 task_no 和 accepted=true，表示授权已登记。异内容冲突 409 IDEMPOTENCY_CONFLICT，不满足条件 409 TASK_RETRY_FORBIDDEN。不能修改原业务输入、金额或状态。
- 审计日志 module 查询新增 tasks，任务授权快照只允许 task_no。

### REL-002 内部查询

仅提供 Payment api.ReconciliationReader.Reconciliation(ctx, kind, no)，kind 为 PAYMENT 或 REFUND，no 为支付号或退款号。按当前环境精确查询每次渠道尝试的最新结论，包含原请求号、双方状态、可空金额（分）、原因、处置状态、首次差异时间与检查时间。无记录返回空结果。Order api.FundsReader 仅供内部批量只读核实。不新增管理 HTTP、OpenAPI 操作或事件类型。

### REL-003 巡检跟进

仅 SUPER_ADMIN 通过 tasks.manage 访问。契约见 api/openapi/reliability.yaml。

- GET /admin/api/v1/inspections 按 page、page_size 分页，返回 OPEN、RECHECK、RESOLVED 的业务号、规则、责任模块、时间、证据和处理建议。
- GET /admin/api/v1/inspections/{issue_id} 返回差异与按写入顺序排列的历史，包含处理人、原因与复核证据。
- POST /admin/api/v1/inspections/{issue_id}/recheck 仅对 OPEN 登记 reason 并要求 Idempotency-Key，首次 202，同一管理员同键同内容重放 200，键冲突或状态不允许 409。处理历史与 AdminOperationRecorded.v1 同事务，操作 inspection.recheck、对象 InspectionReview、after_data 仅含字符串 issue_id。受理后异步查证，无强制关闭或修账入口。

### SEC-003 内部 Go 配额与限购能力

未增加 HTTP。Inventory 的 api.QuotaService 接受 DEFAULT、场次与 SKU 组成的 QuotaKey，提供 AllocateQuota、QueryQuota、StopReturn、DrainQuota。ReserveQuota 在 §11.2 所述关联号之外携带可信 UserID，供 OrderPaid 校验。QueryReservation 按 request_no 查原预占，明确不足时返回 REJECTED 且 ReserveQuota 重放仍返回 ErrInsufficient。ConfirmQuota 和 ReleaseQuota 同时核对请求号、订单号、预占号。操作回执含配额流水号、版本，释放去向为 QUOTA 或 STOCK。操作键冲突 ErrConflict，反向终态 ErrTerminal，未查到为 ErrMissing，未查到不代表可释放。

Seckill 的 api.Limits 提供 HoldLimit、PurchaseLimit、ReleaseLimit、QueryLimit 和 QueryBalance。前四项按 request_no 识别操作，余额按场次、SKU 和用户读取。持有上限来自可信配置，拒绝同一余额行换上限。已购必须绑定订单号，未成单释放可空。超额返回 ErrExceeded，不写入限购占用。后续受理在 Seckill 自有事务中复用 Tx.Hold，不能开启第二个独立提交的限购事务。

## PNT-001 §12 补充

账户与流水 GET 仅使用登录身份。账户无参数，流水 page 默认 1、page_size 默认 20（1～100），按流水 ID 倒序，返回 items、total、page、page_size。direction 为 GRANT/FREEZE/CONSUME/RELEASE；amount 正数，balance_after 为可用与冻结之和，同时返回 available_after、frozen_after；biz_type、biz_no 和 description 映射来源及备注。内部仅 Go API，来源类型和编号、动作及幂等键核对，冲突拒绝。冻结按 ORDER 及订单号查询原操作，终态按冻结号幂等。PointGranted、PointFreezeConsumed、PointFreezeReleased v1 由 point 写事务 Outbox。
PNT-004 预览扩展 points_used（整数）、points_deduct_amount（分，100 倍）、payable_amount（分），此前非零积分仍拒绝。PNT-005 等级 contribution_amount 保留净分单位，整贡献 contribution_points 为净分 div 100，下一等级金额同样按分。

## PNT-004 普通单

points_to_use 为可选非负整数。报价与提交须一致；超限 422 POINT_LIMIT，余额不足 409 POINT_INSUFFICIENT。非零时返回 points_used、points_deduct_amount（分），支付消费写回前 points_pending=true。退款 amount 为现金分，points_returned 表示应返积分，points_pending 表示已批准成功后尚待入账。

## PNT-005 等级契约

GET /api/v1/levels/me、/api/v1/levels/rules 要求用户认证。等级快照含版本、整贡献、净分、权重与下一等级差额（最高级无下一等级）。POST /admin/api/v1/levels/rules/publish 仅超级管理员，要求 Idempotency-Key、原因、当前版本与四级规则，版本不符或幂等冲突 409。详见 [等级契约](../api/openapi/level.yaml)。

消息路由使用 point.granted.v1、point.freeze.consumed.v1、point.freeze.released.v1、level.changed.v1。Worker 建立 ordersys. 前缀持久队列，后续通知消费由 OPS-002 负责。规则发布 Idempotency-Key 为 UUID。
