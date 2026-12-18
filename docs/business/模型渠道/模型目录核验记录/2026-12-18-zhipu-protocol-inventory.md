# 智谱协议与模型目录核验记录

核验日期为 2026-12-18。核验对象为官网公开资料、本地 `zhipu-01` 渠道的上游接口，以及 Router 当前实现。API Key 未写入请求记录或文档。真实请求使用短输入和小输出限制，Responses 请求显式设置 `store=false`，没有执行模型返回的工具动作。

## 官网目录核验

智谱[模型概览](https://docs.bigmodel.cn/cn/guide/start/model-overview)和[价格页面](https://docs.bigmodel.cn/cn/guide/start/pricing)已列出 GLM-5.4、GLM-5.3-FlashX-Legal、GLM-OCR、GLM-ASR-2512、GLM-TTS、GLM-TTS-Clone、CogVideoX-3 等模型。官网还列有 GLM-Image、Embedding-3、CogView-4、CogVideoX-2 等模型。

本地 `provider_models` 有 27 个智谱活跃模型，当前缺少以下 7 个官网模型。

| 模型 | 官网类型与标准价格 | Router 当前适配状态 |
| --- | --- | --- |
| `glm-5.4` | 文本，输入 ¥8、输出 ¥28、缓存命中 ¥2，每百万 Tokens | Chat Completions 已可路由；Messages 已出现在官方列表，受限请求已返回；Responses 上游可用，Router 适配器尚未接入 |
| `glm-5.3-flashx-legal` | 文本，输入 ¥2、输出 ¥7、缓存命中 ¥0.57，每百万 Tokens | Chat Completions 与 Messages 模型列表均返回该模型 |
| `glm-ocr` | OCR，输入和输出均 ¥0.2，每百万 Tokens | 官网使用专用文档解析接口，Router 尚无对应智谱路由 |
| `glm-asr-2512` | 语音识别，输入 ¥16，每百万 Tokens，官网同时给出约 ¥0.0002 每秒的说明 | 该渠道的实际授权与 Router 原生语音路由未验证 |
| `glm-tts` | 语音合成，¥2 每万字符 | Router 尚无对应智谱原生语音路由 |
| `glm-tts-clone` | 音色克隆，¥6 每次请求 | Router 尚无对应智谱原生语音路由 |
| `cogvideox-3` | 视频生成，¥1 每次请求 | Router 尚无对应智谱视频路由 |

上述价格来自[智谱官方价格页面](https://docs.bigmodel.cn/cn/guide/start/pricing)。官网价格和产品目录不能单独证明 `zhipu-01` 当前账号获得了相应产品权限。

## 上游接口实测

所有请求直接发往智谱官网，没有经过 Router。各接口返回如下。

| 协议或模型类型 | 接口 | 结果 |
| --- | --- | --- |
| Chat Completions | `GET /api/paas/v4/models` | HTTP 200，返回 13 个模型 |
| Anthropic Messages | `GET /api/anthropic/v1/models` | HTTP 200，返回相同的 13 个模型，`hasMore=false` |
| Responses / Codex | `GET /api/v1/models` | HTTP 200，返回 4 个模型 |
| Embeddings | `POST /api/paas/v4/embeddings`，模型为 `embedding-3` | 使用 Router 相同的 JWT 鉴权方式得到 HTTP 200，返回 2048 维向量 |

Chat Completions 与 Messages 列表的 13 个模型为 `glm-4.5`、`glm-4.5-air`、`glm-4.6`、`glm-4.7`、`glm-5`、`glm-5-turbo`、`glm-5.1`、`glm-5.2`、`glm-5.3`、`glm-5.3-flash`、`glm-5.3-flashx`、`glm-5.3-flashx-legal`、`glm-5.4`。

Responses 列表为 `glm-5.4`、`glm-5.3`、`glm-5.3-flash`、`glm-5-turbo`。四个模型各自的非流式与流式 Responses 请求均返回成功响应，流式工具调用也返回了 function-call 事件。`embedding-3` 可通过 Embeddings API 调用，却没有出现在上述三份模型列表中。这证明模型列表只覆盖各自 API 范围，不能代表该账号全部可调用模型或完整供应商目录。

Anthropic Messages 的 `glm-5.3-flash` 短文本请求返回 HTTP 200 和文本响应。`glm-5.4` 在 Messages 接口也接受请求，但默认思考消耗了受限输出预算。关闭思考被上游拒绝，错误提示该模型始终思考，因此本次没有把这个失败当作协议不支持。

## Router 现状

### 渠道模型同步

`internal/admin/controller/channel/model_sync.go` 当前将 `zhipu` 归为使用供应商本地官方目录同步。点击智谱渠道的模型同步时，读取 Router 的 `provider_models`，不会请求渠道上游 `models` 接口。当前本地目录缺少上表列出的 7 个官网模型。

### 模型可用性核对

`internal/admin/controller/channel/availability_catalogue.go` 的完整目录核对目前不覆盖 `zhipu`。这避免用某个范围有限的模型列表把其他 API 产品模型误判为不存在，同时也意味着当前没有基于智谱目录的自动下线核对。

### Responses 路由

上游的[Responses API 文档](https://docs.bigmodel.cn/cn/guide/develop/responses/introduction)已明确提供 `/api/v1/responses`。但 `internal/relay/adaptor/zhipu/adaptor.go` 没有针对 `relaymode.Responses` 生成该地址的分支，Responses 请求会落到 Chat Completions 地址。当前 Router 不应向智谱渠道暴露 Responses 端点。上游直接调用成功不能替代 Router 适配器与端到端测试。

## 设计建议

建议把“供应商官方目录”“渠道上游发现结果”和“模型端点可用性”分别表达。

1. 供应商目录按官网维护产品类别、价格、状态、能力和官方端点信息。未实现原生路由的产品可以进入目录，但要标记为当前不可路由。
2. 渠道同步结果记录查询的 API 协议和端点范围。只有明确覆盖某个类别的完整列表，才可以把未返回模型记为缺失。
3. 可用性核对只比较该渠道已启用且由被核对接口覆盖的模型端点。无法确认覆盖关系时保留未知状态，不发下线告警。
4. 智谱 Responses 应作为独立 Router 适配工作评审，完成请求地址、鉴权、响应和流式处理、计费及 Tester E2E 后，再允许在智谱渠道启用。
5. 新增供应商目录 migration 时，只补齐经官网核实的模型及价格，不自动启用渠道模型、端点或分组。

```plantuml
@startuml
left to right direction
rectangle "智谱官方产品目录" as Catalog
rectangle "Chat models\n13" as Chat
rectangle "Messages models\n13" as Messages
rectangle "Responses models\n4" as Responses
rectangle "Embedding API\nembedding-3 可调用" as Embedding
rectangle "Router 渠道模型\n人工选择并测试端点" as Channel
rectangle "可用性核对\n只对明确覆盖范围判定" as Health
Catalog --> Chat
Catalog --> Messages
Catalog --> Responses
Catalog --> Embedding
Chat --> Channel
Messages --> Channel
Responses --> Channel
Embedding --> Channel
Channel --> Health
@enduml
```

## 官网来源

- [模型概览](https://docs.bigmodel.cn/cn/guide/start/model-overview)
- [模型定价](https://docs.bigmodel.cn/cn/guide/start/pricing)
- [API 接入说明](https://docs.bigmodel.cn/cn/api/introduction)
- [Claude API 兼容](https://docs.bigmodel.cn/cn/guide/develop/claude/introduction)
- [Responses API 接入说明](https://docs.bigmodel.cn/cn/guide/develop/responses/introduction)
