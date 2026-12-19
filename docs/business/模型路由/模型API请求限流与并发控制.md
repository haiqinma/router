# 模型 API 请求限流与并发控制

本文定义 API Token 模型调用的请求频率和在途并发准入。限额在 Router 入口生效，供给渠道、分组和计费来源不改变用户与 Token 的准入边界。

## 控制范围

| 范围 | 控制内容 | 配置位置 | 作用范围 |
| --- | --- | --- | --- |
| 用户 | 每分钟请求数、同时在途请求数 | `rate_limit.model_api_user_rpm`、`rate_limit.model_api_user_concurrency` | 同一用户的全部 API Token 合计 |
| API Token | 每分钟请求数、同时在途请求数 | Token 的 `rpm_limit`、`concurrency_limit`，以及服务端 `rate_limit.model_api_token_*` 上限 | 单个 Token |
| 购买权益 | 套餐或充值配置的并发数 | 现有套餐、充值配置 | 对应权益计数范围，继续生效 |

所有配置的 `0` 表示不启用这一层限制。Token 的 `0` 表示继承服务端 Token 限制。Token 显式配置的正数可以进一步收紧服务端 Token 限制，不能放宽服务端设置。用户级和 Token 级限制同时生效，实际可用额度取所有适用限制的交集。

RPM 是以通过 Token 鉴权并进入已实现的模型中继端点的请求为单位的 60 秒滑动窗口。一个用户的一次渠道重试或跨组故障转移仍然只占一个 RPM 请求。模型目录读取、管理 API、未实现的兼容端点和无效 Token 请求不计入模型调用 RPM。

并发槽位从模型中继准入开始占用，直到完整响应、流式响应结束、WebSocket 连接关闭或请求失败后释放。并发占用使用 Redis 租约并定时续租。实例意外退出后租约到期自动释放，正常完成及断连则立即释放。Redis 不可用时拒绝新中继请求，避免各实例分别放行。

用户、Token 和权益并发是叠加的独立限制。任一适用层达到上限时返回 HTTP 429，错误码为 `rate_limit_exceeded`，并提供 `Retry-After`。Redis 准入或续租失败返回 HTTP 503。上游服务本身的速率或并发额度仍按上游错误处理规则处理。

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
  model_api_token_rpm: 0
  model_api_token_concurrency: 0
  model_api_concurrency_lease_seconds: 120
```

限制值未指定或为 `0` 时不增加对应的全局限制。配置了正数后，各实例使用共享 Redis 统一计数。并发租约有效期默认为 120 秒，并在请求期间自动续租。

Token 编辑页可以为单枚 Token 设置 `rpm_limit` 和 `concurrency_limit`。设为 `0` 时继承服务端 Token 限制。正数为该 Token 设置自己的限制，服务端设有正数上限时不能放宽它。若服务端 Token 限制为 `0`，该 Token 可以自行设置正数限制，也可以保持不限制。

## 响应速度的边界

本阶段不限制单次响应的输出速度。上游生成快慢保持原样向客户端转发。每分钟请求数限制调用频率，每分钟 Token 用量和输出 Token 每秒限制属于后续独立能力。

## 验收

Tester 源码模式启动两台共享 PostgreSQL 和 Redis 的 Router API 实例，并额外启动一对低额度准入实例。E2E 需要验证同一用户跨 Token、跨实例共享 RPM 和并发上限，单个 Token 可以进一步收紧限制，响应完成后释放槽位，超出租约周期的长请求续租，以及限流发生时没有请求到达上游。
