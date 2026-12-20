# 模型 API 请求限流与并发控制

本文定义 API Token 模型调用的请求频率、在途并发准入和流式响应输出速度。限额在 Router 入口生效，供给渠道、分组和计费来源不改变用户与 Token 的准入边界。

## 控制范围

| 范围 | 控制内容 | 配置位置 | 作用范围 |
| --- | --- | --- | --- |
| 用户 | 每分钟请求数、同时在途请求数、流式输出估算 TPS | `rate_limit.model_api_user_rpm`、`rate_limit.model_api_user_concurrency`、`rate_limit.model_api_user_output_tps` | 同一用户的全部 API Token 合计 |
| API Token | 每分钟请求数、同时在途请求数、流式输出估算 TPS | Token 的 `rpm_limit`、`concurrency_limit`、`output_tps_limit`，以及服务端 `rate_limit.model_api_token_*` 上限 | 单个 Token |
| 购买权益 | 套餐或充值配置的并发数 | 现有套餐、充值配置 | 对应权益计数范围，继续生效 |

所有配置的 `0` 表示不启用这一层限制。Token 的 `0` 表示继承服务端 Token 限制。Token 显式配置的正数可以进一步收紧服务端 Token 限制，不能放宽服务端设置。用户级和 Token 级限制同时生效，实际可用额度取所有适用限制的交集。

RPM 是以通过 Token 鉴权并进入已实现的模型中继端点的请求为单位的 60 秒滑动窗口。一个用户的一次渠道重试或跨组故障转移仍然只占一个 RPM 请求。模型目录读取、管理 API、未实现的兼容端点和无效 Token 请求不计入模型调用 RPM。

并发槽位从模型中继准入开始占用，直到完整响应、流式响应结束、WebSocket 连接关闭或请求失败后释放。并发占用使用 Redis 租约并定时续租。实例意外退出后租约到期自动释放，正常完成及断连则立即释放。新请求需要共享准入计数而 Redis 不可用时拒绝准入，避免各实例分别放行。

用户、Token 和权益并发是叠加的独立限制。任一适用层达到上限时返回 HTTP 429，错误码为 `rate_limit_exceeded`，并提供 `Retry-After`。新请求需要共享准入计数而 Redis 操作失败时返回 HTTP 503。在途请求的租约续期失败不会中断已开始的响应，改用实例内保护继续完成，具体边界见 Redis 故障降级。上游服务本身的速率或并发额度仍按上游错误处理规则处理。

## 请求准入流程

```plantuml
@startuml
title 模型 API 限流与并发准入
actor Client
participant "TokenAuth" as Auth
participant "Redis admission" as Redis
participant "Distributor" as Route
participant "Upstream" as Upstream

Client -> Auth : 模型调用
Auth -> Auth : 验证 API Token 与用户
Auth -> Redis : 预留用户和 Token RPM
Redis --> Auth : 通过 / 429
Auth -> Redis : 预留用户并发租约
Redis --> Auth : 通过 / 429
Auth -> Redis : 预留 Token 并发租约
Redis --> Auth : 通过 / 429
Auth -> Route : 进入分组和渠道选路
Route -> Upstream : 调用上游
Upstream --> Route : 普通响应 / SSE / WebSocket
Auth -> Redis : 在途期间续租
Route --> Client : 完整转发响应
Auth -> Redis : 请求结束时释放租约
@enduml
```

RPM 和并发检查位于 Token 鉴权之后、渠道选路之前。限流拒绝不会进入分组选择或访问上游。故障转移仍在同一准入占用内完成，不会为内部候选重试重复计数。

## 配置

```yaml
rate_limit:
  model_api_user_rpm: 0
  model_api_user_concurrency: 0
  model_api_user_output_tps: 0
  model_api_token_rpm: 0
  model_api_token_concurrency: 0
  model_api_token_output_tps: 0
  model_api_concurrency_lease_seconds: 120
```

限制值未指定或为 `0` 时不增加对应的全局限制。配置了正数后，各实例使用共享 Redis 统一计数。并发租约有效期默认为 120 秒，并在请求期间自动续租。

Token 编辑页可以为单枚 Token 设置 `rpm_limit`、`concurrency_limit` 和 `output_tps_limit`。设为 `0` 时继承服务端 Token 限制。正数为该 Token 设置自己的限制，服务端设有正数上限时不能放宽它。若服务端 Token 限制为 `0`，该 Token 可以自行设置正数限制，也可以保持不限制。

## 响应速度的边界

阶段一的请求频率与在途并发控制，以及阶段二的流式文本输出 TPS 已实现。三类限制独立配置，默认均为 `0`。升级不会自动为现有用户或 Token 开启限制。没有配置输出 TPS 时，上游生成快慢保持原样向客户端转发。

输出速度控制是独立能力。它限制 Router 向客户端交付流式文本内容的速度，不能降低上游模型生成速度，也不能减少已经发生的上游费用。每分钟输出 Token 总量属于用量预算，和输出速度限制是不同能力，本方案不包含用量预算。

输出 TPS 也不改变 YYC 计费、Token 余额或上游结算数量。计费仍按现有用量和价格规则执行。

## 阶段二，流式文本输出 TPS

### 控制目标

阶段二增加流式文本响应的输出速度上限，单位为估算输出 Token 每秒（TPS）。请求继续正常进入上游，Router 在响应过程中按配置控制内容交付节奏。达到速度上限时，Router 暂停向客户端发送后续内容，并对上游读取施加背压。

此控制发生在 Router 到客户端的响应链路上。上游可能继续生成并缓冲内容，因此不能承诺减少上游生成费用，也不能用它替代用户并发限制。

### 限制范围

| 范围 | 控制方式 | 配置入口 | 生效范围 |
| --- | --- | --- | --- |
| 用户 | 用户所有 Token、所有 Router 实例的流式输出合计上限 | `rate_limit.model_api_user_output_tps` | 同一用户的流式文本请求共享一个速度预算 |
| API Token | 单个 Token 的流式输出上限 | Token 的 `output_tps_limit`，受 `rate_limit.model_api_token_output_tps` 服务端上限约束 | 同一 Token 的流式文本请求合计 |

沿用阶段一的配置语义。配置值为 `0` 时不增加对应层的限制；Token 值为 `0` 时继承服务端 Token 上限。用户级限制和 Token 级限制同时生效，较严格的一层决定实际速度。购买权益已有并发限制保持独立。

正常运行时，速度预算跨用户的多个 Token、跨 Router 实例共享。Router 使用 Redis 协调速度预算，用户桶和 Token 桶在同一个 Redis 原子操作中预留，避免其中一层扣减成功、另一层失败后产生计量偏差。

### 协议边界

首期按客户端收到的协议结构判断支持范围，不按上游供应商名称判断。纳入 OpenAI Chat Completions、OpenAI Responses 和 Anthropic Messages 的文本流，以及已转换为这些响应结构的供应商适配器。按增量中的可见文本、推理文本和工具参数估算输出 Token。Responses 的增量事件参与速度计量，`response.output_text.done`、`response.output_item.done` 和 `response.completed` 等最终状态事件保留完整快照并按上游顺序发送，避免拆坏协议事件或对同一段文本重复计量。符合 SSE 规范的多行 `data` 字段会先按事件规则合并，再作为一个 JSON 增量解析。大型增量拆分为多个事件时，Router 会连续调整 `sequence_number`，并同步修正后续 Responses 事件的序号。最终状态事件在对应增量之后处理，因此客户端仍需等待受 TPS 控制的增量完成后才会收到快照。其他协议须有对应的结构解析与 E2E 覆盖后才能纳入，避免解析不到文本时限速被静默绕过。

旧 `/v1/completions` 目前没有对应的供应商、渠道和模型端点能力配置，不能因为渠道支持 Chat 就推断它支持旧 Completions。旧入口通过 Token 鉴权后返回 HTTP 501 和 `api_not_implemented`，不占用模型准入额度，不访问上游，也不触发渠道故障处理。限速解析器保留对 `choices[].text` 的单元覆盖，这不代表旧入口已经具备端到端支持。此前将 OpenAI Completions 并列为已支持协议的描述超出了当前端点方案，现予以订正。完整开放旧入口需要另行评审并补齐能力声明、渠道验证和同端点路由。

以下请求首期不纳入输出 TPS 控制：

- 非流式请求。响应一次性返回完整 JSON，逐字节延迟会增加等待时间，却不会形成客户端可见的逐 Token 输出。
- 音频、图片、视频及其他二进制输出。这些响应没有通用的文本 Token 计量单位。
- Realtime WebSocket。其双向事件流需要独立定义计量和节流行为。
- 没有被 Router 识别和验证过输出增量结构的供应商协议。

未纳入的请求继续按现有行为返回。管理界面和配置说明需明确列出实际支持的协议，避免用户误以为所有响应类型都已限速。

Token 估算不等同于上游账单中的精确 Token 数。不同供应商可能使用不同 tokenizer，首期应使用 Router 现有模型 tokenizer 估算并在界面标注“估算 TPS”。如果某协议不能稳定提取输出增量或无法进行合理估算，应保持原样转发，不应用猜测值限制请求。

#### 协议完整性验收约束

- Anthropic 的 `text_delta.text`、`thinking_delta.thinking` 和 `input_json_delta.partial_json` 分别参与计量。`signature_delta`、块索引和结束事件原样保留，不能把签名当作推理文本。
- SSE 未提供 `event` 字段时，根据 JSON 的 `type` 识别 Responses 和 Messages 增量。Responses 拆分后的 `sequence_number` 与后续结束事件连续递增，保持上游采用的事件字段格式。
- SSE 的多行 `data` 与省略冒号后空格的写法同时用于内容交付和上游用量解析。限速分块不能导致官方 `usage` 丢失或被重复累计，原生 Messages 流也须设置禁用代理缓冲的响应头。
- Chat 工具调用拆分后，工具 ID、工具类型、函数名和 assistant 角色在一个上游增量中只交付一次。函数参数片段按原顺序拼接，重组后的调用与原始调用相同。多个 choice、多个工具和旧式 `function_call` 均遵守这一规则。
- 一个上游增量中的 `finish_reason`、`logprobs` 和 `usage` 只交付一次，并位于该增量的所有拆分内容之后。Responses 的完成快照不拆分、不重复计量。
- UTF-8 字符不能拆成无效字节序列。单个字符的估算 Token 数大于一秒桶容量时，先分批预留完整预算，再交付这个字符，不能下调其估算数量。极低 TPS 下单个事件可能包含超过一秒容量的不可拆字符，长期速度仍按完整预算控制。
- 客户端取消或响应写入失败后，停止继续读取和交付拆分内容，关闭上游响应并释放并发占用。取消后的流不补发完成事件。

这些约束属于已确认的文本流限速范围，不增加新的协议或用量预算能力。实际验证状态在文末单独记录。

### 超限、突发与故障行为

TPS 使用共享令牌桶速率，桶容量最多为一秒的配置额度，允许短时突发，持续输出受配置速率约束。它表示平滑平均速度上限，不保证任意瞬间都不超过该数值。超过桶容量的单个增量按协议拆成多个合法的文本增量再交付，不能因为上游把大量文本放入一个 SSE 事件就绕过速度限制。拆分只改变增量分块，不改变事件顺序、最终文本和工具参数内容。

流式响应开始后，TPS 超限不返回 HTTP 429，因为响应状态码和响应头已经发送。Router 应延迟后续流内容，保持 SSE 事件顺序与内容完整。并发准入槽位在限速等待期间继续占用。

### Redis 故障降级

Redis 发生运行时故障时，区分新请求和已经开始的请求。

- 新请求的 RPM 或并发准入需要 Redis 计数时，沿用阶段一的 fail-closed 行为，返回 HTTP 503，不进入上游。未配置阶段一准入限制时，新请求行为继续由 Router readiness 和部署流量管理决定。
- Token 鉴权查询用户启停状态时，Redis 缓存回填失败不能覆盖已经成功取得的数据库结果，也不能将 Redis 连接错误直接返回客户端。数据库判定停用的用户仍然拒绝。数据库判定启用的用户继续进入后续检查，需要共享准入而 Redis 不可用时由准入层返回约定的 503。
- 已经开始的流式响应不因输出 TPS 的 Redis 操作失败而终止。该流固定切换到当前实例内的用户与 Token 速度桶，按相同 TPS 尽力继续发送，并记录降级日志。一个流在结束前保持本地模式，避免 Redis 短暂恢复时在共享计数和本地计数间反复切换。
- 阶段一的在途并发租约续期失败或租约丢失时，已经开始的请求转为本地降级并继续。新请求在 Redis 不可用期间仍按上面的规则准入。
- 本地降级只能限制单个 Router 实例上的同一用户和 Token。多个实例同时降级时，集群总输出速度与在途并发可能暂时达到单实例上限乘以参与处理的实例数。跨实例保证在 Redis 恢复前暂停。这是保留已有流的明确容量取舍，结构化日志应记录降级原因、用户和 Token 标识。当前 Router 没有独立的输出 TPS 降级指标端点。
- Redis 恢复后，已经降级的流保持本地模式直至结束。新请求恢复共享 Redis 准入。每个实例的本地在途计数可防止该实例对降级中的用户和 Token 继续过量接入，但无法获知其他实例的降级请求。

这套降级行为优先保留已经交付部分内容的流，同时维持单实例内的速度约束。它不保证 Redis 故障期间的集群级严格限额。若产品要求集群限额绝不超出，则必须终止未能续约或计量的流，和“不终止已有流”的目标存在直接冲突。

### 请求流程

```plantuml
@startuml
title 流式响应输出速度控制
actor Client
participant "Router API" as Router
participant "Redis output limiter" as Redis
participant Upstream

Client -> Router : 发起流式模型请求
Router -> Redis : 阶段一 RPM 与并发准入
Redis --> Router : 允许
Router -> Upstream : 转发请求
loop 收到每个可识别的输出增量
  Upstream --> Router : 文本、推理或工具参数增量
  Router -> Router : 估算输出 Token 数
  Router -> Redis : 预留用户与 Token 速度预算
  Redis --> Router : 等待时长 / Redis 错误
  alt Redis 可用
    Router -> Router : 按共享预算等待并保持事件顺序
  else Redis 错误
    Router -> Router : 切换当前流到本地用户与 Token 速度桶
  end
  Router --> Client : 按预算交付流内容
end
Router -> Redis : 释放阶段一并发租约
@enduml
```

### 验收场景

Router 单元测试和 Tester E2E 应分别覆盖以下行为：

1. 单个流式请求的交付速度在所配置的估算 TPS 附近受控，SSE 事件可被客户端完整解析。
2. 同一用户使用多个 Token 发起并发流式请求时，共享用户速度预算。
3. 同一 Token 的并发流式请求共享 Token 速度预算，其他 Token 的独立预算不串扰。
4. 两个 Router 实例连接同一 Redis 时，用户与 Token 的速度预算跨实例共享。
5. 未配置速度限制时，响应行为与当前版本一致。
6. 非流式、音频、图片、视频和 WebSocket 请求保持原行为。
7. SSE 断连、上游失败和取消时，清理请求与并发租约，不遗留占用；Router 单元测试注入 Redis 故障，验证新请求在需要共享准入时返回 503，已有流切换本地限制并正常完成。
8. 超长输出增量、工具调用增量、推理增量以及没有文本增量的事件不会破坏 SSE 格式或错误计数。
9. 单个上游增量大于令牌桶容量时，分块交付也满足 TPS 上限，重组后的文本与原始输出逐字节一致。
10. 未受限请求在无速率配置时不触发逐事件 Redis 调用；开启限速后的 Redis 操作量和等待延迟需通过并发负载测试。
11. 多个实例同时进入本地降级时，已有流继续完成并受各自实例的本地速度与并发计数约束；测试和告警明确显示集群限额可能按降级实例数放大。

## 后续阶段边界

输出 TPS 不限制一段时间内的总输出 Token 数。每分钟 Token 用量、用户消费预算及流式音频/视频速率需要另行定义和评审。

## 验收

Tester 源码模式启动两台共享 PostgreSQL 和 Redis 的 Router API 实例，并额外启动一对低额度准入实例。自动化用例覆盖同一用户跨 Token、跨实例共享 RPM 和并发上限、Token 独立限制及持久化、响应完成后释放槽位、长请求续租、限流拒绝不访问上游、Responses 大增量限速与完整重组、跨 Token 和实例共享用户输出速度，以及 Token 编辑页配置保存。

### 2026-12-20 验证记录

生产只读检查确认 API 和 Web 均部署 `v1.0.11-b1237ed`，`/healthz`、`/readyz` 正常，PostgreSQL 与 Redis 就绪，两项 Token 限额迁移已经执行。检查时全部 57 枚 Token 的新增限额均为 `0`，全局模型 API 限额未设置正数。因此本次生产检查确认升级和原有请求链路正常，不能证明这些新限制已经在线生效。套餐等既有限制继续独立生效。

候选代码在以 Router `c79499eb`、Tester `80bb37f` 为基线的本地工作树中完成以下验证。这些结果包含本次尚未发布的修复，与上述生产版本分开记录。

- `go test ./...`、`go vet ./...` 和相关包的 race 测试通过。缓存回填失败、协议拆分、写入错误、取消、多行 SSE 和官方用量解析均有回归断言。
- Tester 的 `rate-limits.spec.ts`、`output-speed.spec.ts`、`responses-transport.spec.ts` 和 `token-ui.spec.ts` 共执行 24 项，全部通过，零跳过。使用真实 Router、隔离 PostgreSQL、Redis、浏览器与受控上游，包含真实 Codex CLI 的 HTTP 回退和续聊。
- 新增 RT-E2E-020 至 026，共 7 个用例编号、8 次执行。覆盖 Chat 工具元数据与参数、Messages 推理与工具参数及签名、data-only 与多行 SSE、同 Token 跨实例共享输出速度、限速等待中断连，以及 1 TPS 的不可拆 Unicode 字符。Responses、Chat 和 Messages 的最终消费记录均按受控上游的用量断言。
- 另在本次独占的隔离 Redis 容器执行实际中断与恢复演练。两台实例各有一条已开始的 8 TPS 流，Redis 中断后两条流都保持内容完整并各完成一次。故障期间新请求返回 `503 rate_limit_storage_unavailable`，`/readyz` 返回 503，恢复 Redis 后新请求返回 200。演练没有操作生产 Redis，也没有调用付费上游。

Redis 容器中断演练属于本次真实环境验证，尚未加入 Tester 常规自动化套件。Router 单元回归持续验证故障分支，常规 E2E 持续验证协议、速度和准入。以上 24 项是本次专项回归，不能作为 Router 全部用例已通过的结论。

### 尚未完成的容量验证

生产规模的并发负载、Redis 操作量与等待延迟分布仍需专项压测。双实例故障演练验证了保留已有流和恢复准入的行为，没有测定多实例同时降级时的最大承载能力。扩大实例数或设置全站低 TPS 前，应按预期流量完成容量评估。
