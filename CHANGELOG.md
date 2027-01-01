# Changelog

## [1.21.3](https://github.com/Yachiiiiyo/xLyra/compare/v1.21.2...v1.21.3) (2027-01-02)

本版本正式扩展 Google Gemini 多平台接入能力，统一支持 Google AI Studio、Vertex AI（Google Cloud 项目）与 Vertex AI Express Mode，并配套模型自动探测与站点批量加模面板；同时新增站点级并发排队等待与最小请求间隔限速，并优化 Google Gemini `429` 限流冷却与退避重排，显著提升连续 Agent 调用的稳定性。

### Features

* ✨ Google Gemini 多平台接入（AI Studio / Vertex AI / Express Mode）：`google_gemini` 站点类型新增接入平台选择，支持配置 API 版本、Project ID 与区域（Location）并实时预览生效端点；Vertex AI 支持粘贴 Service Account JSON（自动签发并缓存 OAuth2 Token，未填 Project ID 时自动提取）或直接填入 Bearer Access Token；模型发现支持 AI Studio 分页拉取与 Vertex AI 列表拉取，在 Express Mode 或列表接口不可用时通过免费的 `:countTokens` 自动并发探测可用模型，并同步适配网关转发与模型诊断
* ✨ 站点模型批量勾选添加：新增 `POST /api/v1/sites/{siteID}/models/batch` 接口与站点「模型」面板的「批量勾选」模式，支持按名称搜索、切换「仅 Google 候选 / 全部活跃模型」、全选可见与已添加状态标记，一键批量创建并绑定站点模型与凭据
* ✨ 站点并发排队与请求限速：站点表单新增「并发与限速」配置区，支持按站点设置最大并发、单 Key 最大并发、并发排队等待时长（`concurrency_wait_timeout_ms`，`1–120000` ms）与最小请求间隔（`min_request_interval_ms`，`1–60000` ms），平滑突发及连续 Agent 请求；排队超时返回 `upstream_concurrency_wait_timeout`，不触发路由冷却也不计入无响应连败

### Bug Fixes

* 🐛 优化 Google Gemini `429 RESOURCE_EXHAUSTED` 限流冷却与退避重试：支持解析 Google 错误详情中的 protobuf `retryDelay` 字段；非密钥或账号配额耗尽的通用 `429` 改为模型级半开冷却（`google_rate_limited`，默认 15 秒或按上游退避提示钳制，不升级退避、不扩大至整把 Key）并纳入 2/4/8 秒退避重新选路，减少短时突发限流对多轮对话与 Agent 任务的中断

## [1.21.2](https://github.com/Yachiiiiyo/xLyra/compare/v1.21.1...v1.21.2) (2026-12-30)

### Bug Fixes

* 🐛 修复下游 OpenAI Responses 跨协议转发至上游 Anthropic Messages 时因空文本块导致请求报错的问题：当历史消息中 `reasoning` 直接衔接工具调用（无助手文本输出）或消息与工具结果包含空文本分段时，不再向发往上游的 `messages[].content` 插入空的 `{"type":"text","text":""}` 块，避免严格校验的 Anthropic 兼容上游以缺少 `messages.content.text` 参数拒单
* 🐛 补全 OpenAI 兼容站点下 DeepSeek V4 系列与 `deepseek-flash` 模型的 Responses 协议支持与目录能力回填：代际端点推断默认纳入 `openai-response`（以 `/anthropic` 结尾的地址仍保持仅 `anthropic-messages`）；模型名归一化兼容连字符版本号写法（如 `deepseek-v4-1-flash` 自动对齐 `deepseek-v4.1-flash`），站点全量刷新、单 Key 刷新与模型重建统一补齐目录能力回填并尊重手动标准模型绑定，避免凭据级端点覆盖配置泄漏至站点模型

## [1.21.1](https://github.com/Yachiiiiyo/xLyra/compare/v1.21.0...v1.21.1) (2026-12-26)

本版本大幅简化并优化了路由组的配置交互与调度体验，改为按「模型 → 站点」顺序编排并新增自定义每轮最多尝试次数与故障模拟预览，同时修复路由组及下游 API Key 模型列表展示大量不可用模型的问题。

### Changes

* ⚡ 路由组配置交互与调度体验优化：列表与表单改为按「模型 → 站点」先后顺序编排，支持模型拖拽排序、按站点或站点分组选取并设置首选/故障切换/负载均衡与权重，且可将站点配置一键应用到其他模型；成员与层级上限均提升至 200，条件规则支持模型级作用域（覆盖该模型在组内的全部可用站点，成员移除时自动迁移至同模型其余成员）；路由预览新增模拟站点故障功能，多模型分层调度时自动为后续备用模型预留尝试额度
* ⚡ 路由组支持自定义每轮最多尝试次数：新增「每轮最多尝试次数」配置项（范围 `1–20`，默认 `6`），同步纳入数据库迁移、加密备份恢复（旧归档自动回填默认值）、路由预览展示及内置 Agent `xlyra` 控制面查询

### Bug Fixes

* 🐛 修复路由组与下游 API Key 模型列表显示大量不可用模型的问题：下游密钥可用模型抽屉改为按密钥允许且启用的站点范围过滤活跃模型（补充加载态与错误提示），路由组模型选择器同步过滤无可用站点服务的模型
* 🐛 修复手动删除站点模型时未同步清理路由组关联成员的问题，避免残留无效成员引用

## [1.21.0](https://github.com/Yachiiiiyo/xLyra/compare/v1.20.8...v1.21.0) (2026-12-26)

本版本正式上线「路由组」功能体系，支持将多个模型、站点渠道与固定密钥组合为统一对外模型名，并配备五种分配策略、会话保持、条件规则、独立管理界面与实时选路预览；同时全面升级网关选路、故障转移与冷却治理机制，新增同级上游密钥按会话分摊、全协议流式首输出前容灾切换与跨模型历史思考内容兼容重试，并升级存在高危安全漏洞的前端第三方依赖。

### Features

#### 路由组
* ✨ 路由组编排与权限隔离：支持将多个标准模型、指定站点模型或固定上游 Key 按层级（Tier）与权重组合为统一对外模型名（可接管已有同名模型），并配置「所有 Key」或「仅指定 Key」访问范围；下游 API Key 表单支持独立勾选授权路由组，受限 Key 可直接通过路由组调度成员而无需放开成员模型直连，同步支持加密备份恢复（兼容旧版归档）及内置 Agent `xlyra` 控制面查询
* ✨ 多维度分配策略与会话保持：路由组支持「按权重」「按顺序」「价格优先」「最快」（按首字返回速度分档）与「智能」（综合健康度、速度、价格与剩余额度动态调权）五种策略，并支持自定义首字输出超时；新增「自动」「固定」「关闭」三种会话保持模式，在提示词缓存有效、工具调用进行中或 Responses `previous_response_id` 续接对话时优先回到原渠道
* ✨ 条件规则路由：支持为路由组配置最多 20 条有序条件规则，可按请求接口类型（Chat Completions / Responses / Messages / Gemini）、输入 token 长度区间、是否包含图片、推理强度及服务器时段（支持跨零点）匹配并优先路由至指定成员
* ✨ 独立管理页面与选路观测：新增「路由组」独立导航页与居中配置弹窗，支持拖拽/键盘排序成员、对比近 24 小时实际占比与配置权重，并在实时预览中按会话标识与模拟请求特征查看命中规则、各维度评分因子、预期占比与未参与原因；请求详情页同步展示命中的路由组、会话保持判定与规则信息

#### 网关选路与高可用
* ✨ 同级上游密钥按会话分摊：同一站点下同优先级且同额度状态的多个上游 Key 改为按会话标识或对话谱系稳定分摊，同一会话固定复用同一 Key 以提升并发利用率与上游缓存命中率（Responses 未携带会话标识或 `prompt_cache_key` 时保持固定顺序）
* ✨ 统一选路规划与候选快照缓存：统一网关真实选路与路由预览规划逻辑并引入短周期内存快照缓存（写入自动失效），路由页与预览结果与真实调度保持一致并补齐未参与渠道的排除原因展示；对话与图片生成统一走同一候选故障切换流程

### Bug Fixes

* 🐛 修复流式响应在首输出前报错或为空时无法切换渠道的问题：将首输出前缓冲与故障拦截扩展至 OpenAI Chat Completions、Anthropic Messages 与 Google Gemini 流式转发及跨协议转换链路，上游在输出实质内容前返回错误、空流或首字超时时可自动切换至下一候选渠道
* 🐛 修复切换模型后因历史思考内容不被新模型接受而导致对话失败的问题：请求仍默认原样携带历史思考内容，仅当上游在输出任何内容前明确拒绝跨模型历史思考或签名时，自动在当前渠道剥离不兼容的历史思考块并重发一次，避免中断多轮会话
* 🐛 修复上游短暂故障时请求过早失败的问题：首座候选遇到 5xx 或过载时先短暂等待原地重试一次（首次失败不触发冷却）；本轮候选全部失败且含瞬态故障时，在容灾预算内按 2/4/8 秒退避（或尊重上游较长退避提示）自动重新规划选路（最多 3 轮），已拒绝请求本身的渠道不再重复尝试
* 🐛 修复密钥限流、403 拒单与冷却退避的多项误判：429 限流仅在明确指向密钥或账号级限额时冷却整个密钥，否则仅冷却「密钥 + 模型」并在同密钥多模型同时限流时自动扩大；403 改为暂存冷却并先尝试同站其余密钥，全部返回 403 时视为请求本身被拒并放弃冷却；自动冷却改为只延长不缩短（防止较短冷却覆盖较长冷却），渠道恢复成功后重置退避升级计数，全候选均处于软冷却时按最早恢复时间优先尝试
* 🐛 升级前端 `es-toolkit`（`1.54.0`）、`parse5`（`8.1.1`）、`hast-util-from-html`（`2.1.0`）与 `entities`（`9.0.0`）依赖，修复 `GHSA-mc5p-3gj7-h877` 与 `GHSA-wp8c-jm64-5g84` 高危安全漏洞，清零前端生产依赖 `npm audit` 高危及严重告警

## [1.20.8](https://github.com/Yachiiiiyo/xLyra/compare/v1.20.7...v1.20.8) (2026-12-19)

### Bug Fixes

* 🐛 修复跨渠道切换至 DeepSeek 思考模式对话时因历史思考内容缺失或格式不规范导致的请求失败：发往 DeepSeek 思考模式上游的 Responses 请求会按轮次自动规整历史 `reasoning` 项位置与 `reasoning_text` 内容，优先通过工具调用 ID 跨协议回填缓存的历史思考内容（覆盖 OpenAI Chat 与 Responses 非流式/流式链路，并兼容 `reasoning_content`、`thinking`、`reasoning` 字段），仍缺失时自动补全合规占位内容以避免上游拒单
* 🐛 修复跨协议转换为 OpenAI Responses 流式输出时的思考事件格式与末尾分片丢失问题：将默认思考增量事件名规范为 `response.reasoning_text.delta` 并补齐思考项完整的开始/结束生命周期事件（支持多段思考并在正文或工具调用前正确闭合），同时修复 Chat 流式解码在携带 `finish_reason` 的末尾分片中忽略同包内容与思考增量的问题

## [1.20.7](https://github.com/Yachiiiiyo/xLyra/compare/v1.20.6...v1.20.7) (2026-12-17)

### Bug Fixes

* 🐛 修复流式输出与跨协议转换时丢失纯空白增量或裁剪文本空白的问题：覆盖 OpenAI Chat Completions、OpenAI Responses、Anthropic Messages 与 Google Gemini 的请求/响应正文、思维内容及工具调用参数片段，完整保留前导/尾随空白、缩进与换行，并确保 Responses 流式首输出前缓冲与增量合并不会忽略纯空白分片

## [1.20.6](https://github.com/Yachiiiiyo/xLyra/compare/v1.20.5...v1.20.6) (2026-12-16)

### Bug Fixes

* 🐛 修复 OpenAI 对话补全接口接入 Gemini 上游时多轮工具调用缺少思维签名的问题：在非流式与流式响应中同时透出 `thought_signature` 与 `extra_content.google.thought_signature`，兼容解析并校验客户端通过上述字段回传的思维签名，对未携带签名的历史工具调用自动补充 `skip_thought_signature_validator` 占位签名以避免被上游拒绝
* 🐛 修复跨协议转换为 OpenAI 对话补全格式时正文与工具调用并存的响应异常：当上游同时返回文本内容与工具调用时正确保留 `tool_calls` 字段，并将非流式与流式响应的默认 `finish_reason` 修正为 `tool_calls`

## [1.20.5](https://github.com/Yachiiiiyo/xLyra/compare/v1.20.4...v1.20.5) (2026-12-16)

本版本修复 Responses 流式遥测事件过早开闸与流终态原因误判问题，进一步消除标准模型归档与站点凭据同步中的全表扫描与冗余写库，并修复站点健康快照超时落盘失败及内置 Agent 隔离自检偶发竞态。

### Bug Fixes

* 🐛 修复流式遥测事件过早开闸与流终态归因误判：将上游下发的无业务输出遥测与心跳事件（`timing`、`heartbeat`、`metadata` 及 `*.timing`、`*.heartbeat`、`*.keepalive`、`*.ping`、`*.metadata`）纳入 Responses 首输出前延迟缓冲，避免提前开闸导致首包前故障无法切换；跨协议流式转发保留首个上游流错误或工具参数 JSON 异常原因，不再被后续客户端断开或 EOF 覆盖，也不再误记为客户端取消（`499`）
* 🐛 优化标准模型归档与站点凭据同步数据库开销：归档未使用的自动创建标准模型时改为按候选模型分批查询有效引用，消除全表扫描；站点模型自动匹配跳过不可用模型并避免误恢复已归档标准模型，目录来源标准模型跳过重复分类对账；站点 API Key 模型的同步、不可用标记与模型绑定在无实质变更时跳过冗余写入
* 🐛 修复站点健康检查超时后快照落盘失败：健康检查结果写入改用独立的 5 秒超时上下文，避免探测本身超时或临近截止时状态快照与健康冷却写入中断
* 🐛 修复内置 Agent 隔离自检启动时序竞态：环境隔离自检在读取探测进程环境变量对照项时增加截止时间内的就绪等待，消除进程刚启动导致的偶发自检误报

## [1.20.4](https://github.com/Yachiiiiyo/xLyra/compare/v1.20.3...v1.20.4) (2026-12-14)

本版本聚焦线上高负载场景的稳定性与数据库负载治理，修复用量汇总并发写入与缓存观测查询等高频数据库报错，优化大站点刷新、模型目录同步与后台轮询开销，同时补齐流式故障转移、路由冷却持久化以及管理端与模型列表接口的偶发异常处理。

### Bug Fixes

* 🐛 消除线上高频数据库报错并降低读写放大：修复高并发下用量日/小时汇总首次建桶的唯一键冲突报错及请求缓存观测查询的字段扫描异常与重复记录；为标准模型键补充索引并自动规范化小写，将标准模型同步、站点模型匹配、分类对账及站点请求检查改为批量加载、内存索引与无变更跳过写入，并将后台同步队列改为轻量探测、指数退避轮询（1–10 秒）与入队即时唤醒
* 🐛 优化高负载站点刷新与自动禁用退避：对因刷新失败被自动禁用的站点引入指数退避重试（30 分钟起步，最高 24 小时），避免故障站点在批量刷新中反复拖慢整体进度，并在恢复成功、手动启用或编辑保存后自动重置退避；同时将管理端 `/api/v1/sites/*/refresh` 与 `/api/v1/sites/*/sync-models` 接口超时放宽至 2 分钟
* 🐛 修复流式故障转移与路由冷却失效：将 Responses 流式 `response.metadata` 事件纳入首输出前延迟缓冲，避免提前开闸导致首包前故障无法切换；流式语义错误解析完整保留上游报错中的 `Retry-After` / `Retry-After-Ms`、`reset_at` 等退避字段并按上限钳制（5 秒–5 分钟）生效于瞬态模型冷却；网关模型冷却、站点熔断写入及恢复清理改用独立上下文，避免客户端提前断开导致冷却状态丢失
* 🐛 修复网关模型列表与管理端接口偶发异常：当模型列表缓存因同步或冷却并发失效取消构建时，`/v1/models` 请求会自动重试（最多 3 次）而非偶发返回 `500`；单凭据刷新成功后立即失效模型缓存；网关模型列表与管理端站点相关接口正确区分客户端主动取消（返回 `499`）与服务端超时（返回 `504`），不再误报 `500` 或 `404`

## [1.20.3](https://github.com/Yachiiiiyo/xLyra/compare/v1.20.2...v1.20.3) (2026-12-14)

本版本聚焦 OpenAI Responses API 流式请求的容灾与排查体验优化，修复流式过载错误识别与首输出前空容器事件过早开闸的问题，同时升级 Go 运行时与基础依赖以修复多项安全漏洞。

### Bug Fixes

* 🐛 流式过载错误识别与请求详情可观测性优化：兼容解析 Responses API `response.failed` 中嵌套的 `response.error`，将 `server_is_overloaded`、`overloaded_error`、`service_unavailable`、`capacity_exceeded` 等上游过载错误归类为瞬态故障；管理端请求日志及故障切换链路新增透出 `upstream_error_code` 与流式错误详情（避免被流封装字段遮蔽并自动格式化合法 JSON），请求详情页准确展示上游失败原因、上游错误码与报错载荷并同步补齐中/英/日三语文案（[#19](https://github.com/Yachiiiiyo/xLyra/pull/19)，@zkl2333）
* 🐛 补全 Responses 流式首输出前空容器事件缓冲并记录首次开闸事件：对推理模型与内置工具在正式输出前下发的空 `reasoning` 项、空思考摘要容器、内置工具 `in_progress` 准备态及空增量事件延后开闸（同时保留未知高级事件与工具执行态即时放行），确保首包前遇到上游 `response.failed` 时仍可正常故障切换；在请求日志中新增 `pre_output_commit_event` 字段记录首次触发开闸的事件类型以便排查（[#20](https://github.com/Yachiiiiyo/xLyra/pull/20)，@zkl2333）
* 🐛 升级 Go 至 `1.26.12` 及 `golang.org/x/net`（`v0.64.0`）等基础依赖，修复 `GO-2026-7052`、`GO-2026-7051`、`GO-2026-7049`、`GO-2026-7039`、`GO-2026-7037` 安全漏洞，同步更新 `Dockerfile`、文档及 Linux 沙箱依赖适配

## [1.20.2](https://github.com/Yachiiiiyo/xLyra/compare/v1.20.1...v1.20.2) (2026-12-04)


### Bug Fixes

* 🐛 修复手动创建带前缀标准模型时覆盖已有模型及解析误匹配的问题 ([8547394](https://github.com/Yachiiiiyo/xLyra/commit/8547394bd85512eab83422e8d0bd70c7c1809625))

## [1.20.1](https://github.com/Yachiiiiyo/xLyra/compare/v1.20.0...v1.20.1) (2026-12-02)

本版本完整剥离内置 Antigravity OAuth 接入并新增存量数据自动清理，同步将 JS 插件宿主运行时对齐至 `moejs v0.1.0-yachiyo.4`（补齐原生 `Uint8Array`、有状态流过滤器、步数与堆限额、静态校验/分析与 `CompileTS`），并升级前端生产依赖以修复高危及严重安全漏洞。

### Changes

* 🔥 完整剥离 Antigravity OAuth 接入：移除 Antigravity 授权、回调、刷新与批量导入接口，清理站点类型、适配器、网关协议、前端界面/图标/多语言入口及相关文档；将共享 Gemini Canonical 编解码独立至 `protocol_gemini_codec`，保留 Google Gemini 下的 `-tiered` 后缀模型规范化与路由逻辑，并修正 `google_generate_content` 协议规范匹配
* 🧹 新增幂等存量数据清理迁移：在服务启动升级及手动/自动备份恢复后自动执行，软删除历史 `antigravity` 站点以保留请求日志与用量记录外键完整，硬删除其 OAuth 连接、会话、路由/冷却/权限及插件绑定输入关联，并归档不再被引用的自动创建标准模型

### Bug Fixes

* 🐛 JS 插件宿主运行时对齐 `moejs v0.1.0-yachiyo.4`：接入原生 `Uint8Array`、`RunContext`、对象模板（`ObjectTemplate`）、存活与累计堆限额及步数预算，支持有状态流过滤器（`createStreamFilter`）、静态 `verify`/`analyze` 检查与 `CompileTS`；同步更新插件 SDK TypeScript 类型声明、脚手架模板与开发者文档
* 🐛 修复 JS 插件宿主多轮安全与稳定性审计问题：补齐 `ToGo` 超时控制、堆内存与统计口径、`bytes.concat` 边界及流过滤器并发与异常路径保护，并为流式堆泄漏测试补齐超时预算
* 🐛 升级前端 `react-router-dom` 至 `^7.18.7` 并更新生产依赖锁文件，修复 `cross-spawn`、`react-router` 与 `i18next` 安全漏洞，清零前端生产依赖 `npm audit` 高危及严重告警

## [1.20.0](https://github.com/Yachiiiiyo/xLyra/compare/v1.19.0...v1.20.0) (2026-11-26)

本版本新增通用插件网关双向文本管线与内置 Agent 的 `xlyra` 控制面：支持基于声明式规则与钩子的跨协议请求/响应双向内容处理及控制台 Dry-Run 预览；内置 Agent 可通过隔离的 Unix Domain Socket 直连主程序控制面完成自省与单次结构化 Diff 审批变更；同时上线真实流量站点熔断与会话粘滞选路、标准模型合并与别名回退修复、空 API Key 站点凭据支持，并治理了上游路由 Failover、Seedream 生图端点识别与用量分析无计费模型展示。

### Features

#### 插件基座与网关管线
* ✨ 通用插件网关双向文本管线：新增宿主能力规范、纯 Go 文本匹配引擎（RE2 / 词典 / 格式校验器 / 缓存）、会话变换引擎与跨协议片段编解码内核；支持清单 `gatewayPipeline` 声明、`payload.inspect_raw` 权限门禁（强制受信签名与静态互斥校验）、`fail_closed` / `exclusive` 作用域绑定及 `inspectSegments` 钩子，打通网关入口拦截与缓冲响应、Canonical 流、透传 SSE、WebSocket 出口双向还原闭环
* ✨ 管线工具链与管理控制台：新增管线 Dry-Run 试跑接口与端到端 Fixture 引擎，`xlyra-plugin` 新增 `dry-run` 命令与 `gateway_pipeline` 模板；Web 管理控制台支持管线绑定管理、Dry-Run 预览与下游 API Key 绑定徽章
* ✨ 空凭据站点支持：支持 `api_key` 类型站点插件通过 `credential.allowEmpty` 声明允许空 API Key 凭据，打通站点与密钥表单、健康检查、网关上游调用及加密备份

#### 内置 Agent 与控制面
* ✨ 接入内置 Agent 的 `xlyra` 控制面：新增基于 Unix Domain Socket 的控制面引擎与 Schema 版本协商（Tier 0–3 风险分级与敏感字段脱敏），覆盖全局配置、站点、标准模型（含模型合并与矩阵视图）、路由诊断、冷却与观测查询；单条纯净 `xlyra` 命令走控制面直通通道（读操作免审批、写操作单次结构化 Diff 审批），镜像构建时自动拉取并校验最新 `xLyra-cli` 产物及内置 `xlyra` 技能

#### 网关选路与标准模型
* ✨ 真实流量站点熔断与会话粘滞选路：按近 5 分钟真实请求统计站点自身故障，失败率达 60% 时触发整站指数退避软冷却（1–5 分钟，仅降级排序不隐藏模型，探测成功即恢复）；同优先级且同冷却态候选采用加权 Rendezvous Hashing 与会话粘滞选路，请求日志新增 `route_pick` 元数据
* ✨ 标准模型合并接口：管理后台与控制面新增模型合并能力，支持将分叉或旧模型的站点模型绑定与别名合并至目标标准模型并归档源模型

### Bug Fixes

* 🐛 修复上游路由 Failover 与冷却的多处问题：统一识别余额不足并冷却至少 30 分钟；识别 502 包装的上游鉴权失败并冷却对应 Key；流式响应头返回后长时间无输出主动中止并切换（后续仍有候选站点默认 50 秒、最后一个候选站点默认 120 秒兜底，支持站点 `first_output_timeout_ms` 覆盖）；客户端在上游无响应时连续放弃 3 次触发站点模型 2 分钟软冷却；4xx 临时错误打模型软冷却；单候选协议解析失败改为跳过继续选路；单站点单请求最多尝试 8 个 Key 且检查 Failover 预算；无 Key-模型绑定站点以全部可用 Key 作为故障转移池；429 仅在 `Retry-After <= 30s` 时等待重试；非 JSON 上游错误体（如 Cloudflare HTML）转标准 JSON 错误返回；路由候选查询改为按目标模型过滤
* 🐛 修复标准模型别名解析导致的 `503`、站点匹配分叉与空壳归档限制：归档模型不再遮蔽活跃别名，手动别名优先于同名标准模型并保留回退，空壳标准模型自动回退至有可路由站点模型的别名目标
* 🐛 将 Seedream 系列模型正确识别为 `openai-image` 生图端点与 `image` 分类，修复 OpenAI 兼容站点同步后生图路由返回 `503` 的问题，且不误伤 `doubao-seed` 与 `seedance`（[#10](https://github.com/Yachiiiiyo/xLyra/pull/10)，@dysobo）
* 🐛 用量分析不再静默丢弃无计费/免费模型：桌面与移动端费用构成列表保留无计费项并支持下钻，全部无估算费用时自动回退按 Tokens/请求数展示构成；趋势图切至 Tokens/请求数时按当前指标排 TopN，Breakdown 与矩阵在费用相同时按 Tokens 与请求数兜底排序；同步修正站点缺价警告文案为 `will omit estimated cost`（[#11](https://github.com/Yachiiiiyo/xLyra/issues/11)）
* 🐛 修复站点模型列表按条件过滤时的分页与去重统计口径不一致问题

## [1.19.0](https://github.com/Yachiiiiyo/xLyra/compare/v1.18.0...v1.19.0) (2026-11-19)

本版本重点升级插件基座并补齐移动端配对与推送能力：支持设备扫码配对、独立设备管理页与经 xLyra Cloud 转发的手机推送通知；插件基座支持去 `kind` 清单、多插件有序组合、私有存储与配置覆盖、全站点请求改写/签名、流转换与周期计划；同时新增 OpenCode Zen 免费车道 Bun 传输伪装，并增强了网关 DSML 清洗与 OAuth 临时错误保活。

### Features

#### 插件基座
* ✨ 新增 `hostApi 2` 宿主原语（`bytes` / `encoding` / `crypto`、冷热双池隔离）、按 `global` / `site` / `credential` 作用域隔离且拦截秘密值写入的私有 KV `storage`、`settings` 三级配置合并（站点覆盖 > 插件全局 > 清单默认值）与全钩子自检
* ✨ 插件清单去 `kind` 化（按导出钩子自动接入、`classify`/`classifyError` 与 `handle`/`onEvent` 互为别名），启用确认合并为单步弹窗并落库权限授予（声明站点类型或 `secret.use` 强制受信签名）；插件详情新增设置与站点级覆盖表单，熔断按插件 × 版本 × 钩子独立计数
* ✨ 全站点请求改写与签名：`signRequest` 支持直接改写与代签双模式（支持非 JSON 正文与跨端点签名拉取），顶层 `request` 头模板开放给叠加插件并新增 `random.hex` / `uuid` / `now` / `model` / `setting` / `session.key` 占位符与底座头注入，模型 `meta` 持久化并支持凭据级元数据透传
* ✨ 传输指纹与流处理：支持声明式 `transport.profile`（`claude_code` / `bun`，按管理员开关 > 挂载插件 > 底座插件生效）与单层子域主机白名单通配（`*.example.com`）；支持声明式 SSE 流解包（`protocol.stream` 的 `unwrap` / `done` / `usage` 映射）与 `transformStream` 流钩子
* ✨ 多插件组合编排：单站点支持有序挂载多个插件，`rewritePayload` 链式执行，`listModels` / `parsePricing` / `probe` / `describeModels` / `check` / `classifyError` 按优先级合并或回退，并支持区域多端点；站点编辑页新增插件优先级排序（支持拖拽、上下按钮与键盘排序）
* ✨ 周期任务：新增清单 `schedule` 周期计划、`onSchedule` 账号动作与 `http` 代发能力，同步更新插件 SDK 类型声明与示例包

#### 设备配对与手机推送
* ✨ 新增设备令牌与扫码配对：一次性配对码 5 分钟有效，设备令牌支持手机长期登录（默认闲置 180 天失效、改密码自动作废，且受限于无法修改账号或管理设备）；默认仅信任内网代理转发的客户端 IP
* ✨ Web 设置新增「设备」页：配对前先确认服务地址再弹窗展示二维码、地址与配对码；列表展示已配对设备的登记时间、推送状态与已关闭的通知类型，支持发送测试通知与吊销设备
* ✨ 手机推送与 xLyra Cloud：设备登记 APNs 令牌后，经 xLyra Cloud 转发待审批、待回答、完成与出错通知并随心跳同步状态；未绑定 xLyra Cloud 时跳过推送且不占用去重窗口，设备页展示未绑定状态并禁用测试通知；xLyra Cloud 配对窗口新增二维码、操作步骤及隐私说明中的手机设备信息

#### 内置 Agent
* ✨ 审批与会话管理：「询问」模式下的命令审批标出命中的高危规则，已在会话内允许的工具遇到高危命令仍需逐条确认，转录记录保留审批说明与风险标记；支持重命名会话（手动修改后不再被自动标题覆盖）
* ✨ 移动端与模型接口：系统版本接口返回 Agent 契约版本，会话列表带上等待审批和提问的数量；新增 Agent 可用模型接口，一次返回按范围策略过滤后的聊天模型与推理档位
* ✨ 优化 Agent 可用模型弹窗为一级扁平列表，支持模型筛选与两行展示

#### 网关
* ✨ 新增 OpenCode Zen 免费车道的 Bun 线上形状传输与 `impersonate_opencode_client` 站点开关（[#5](https://github.com/Yachiiiiyo/xLyra/pull/5)，@zkl2333）：实现 `BunTransport`（uTLS BoringSSL 握手、HTTP/1.1 ALPN、Bun 请求头布局、gzip/deflate/br/zstd 解码与连接池），开启后按官方客户端形状发送请求头与降序时间戳 session ID（拦截旧编码 session 透传），未开启时既有站点零行为变化

### Bug Fixes

* 🐛 OAuth 刷新与批量导入遇到限流（429）、网关错误（502）等临时错误时不再将连接标记为需重连并关闭站点，仅在永久性认证失败（401、`invalid_grant`、`refresh_token_reused` 等）时禁用，并补齐 Token 刷新保活与站点状态同步（[#7](https://github.com/Yachiiiiyo/xLyra/pull/7)，@anlostyle）
* 🐛 在网关层清洗泄漏的 DSML 标签残壳，防止多轮对话触发 400 中断
* 🐛 Grok 站点放行 Responses 的缓存提示与推理历史字段（`prompt_cache_key`、`client_metadata`、`reasoning.encrypted_content` 等），选路兼容检查不再误跳过 Grok 站点
* 🐛 修复插件账号池登录完成时的轮询竞态，并将转发链路钩子请求体上限上调至 16 MiB
* 🐛 Cloud 推送发送失败时按返回的 `result` 归类，修复「最近推送失败」不记录及限流丢失 `Retry-After` 的问题
* 🐛 统计与仪表盘接口在请求被客户端取消时不再误报为 500
* 🐛 修复 Agent HTML 预览面板被液态玻璃折射滤镜叠盖导致模糊的问题
* 🐛 升级 Go 至 `1.26.11` 修复 `net/http` 漏洞 `GO-2026-6859`，Dockerfile 基础镜像与文档同步

## [1.18.0](https://github.com/Yachiiiiyo/xLyra/compare/v1.17.0...v1.18.0) (2026-11-09)

本版本把内置 Agent（基于 Pi）作为正式功能上线：支持会话、分叉与引用、权限审批、提问、文件预览与文生图，命令沙箱改为可选；同时新增自定义实例背景、按类别备份与恢复，并移除「模型体验」页。

### Features

#### 内置 Agent
* ✨ 内置 Agent 接入 `/api/v1/agent`：新增运行编排（Pi 进程生命周期、令牌、审批、停止、重试、手动压缩、并发排队与配额）、会话存储与 transcript、分叉与引用其他会话、Skills / AGENTS.md 能力存储；`AGENT_ENGINE` 默认 `pi`，并提供健康状态与启动自检
* ✨ 新增 `agent-runtime`（锁定 Pi 1.4.0）与 xLyra 扩展：路径约束、write/edit/bash 审批、沙箱 bash 执行器协议
* ✨ 全局共享工作区：所有会话共用同一个 workspace（默认 `<数据目录>/workspace`，可用 `AGENT_WORKSPACE_DIR` 覆盖），旧会话的非空 workspace 启动时迁入 `_legacy/<会话ID>`
* ✨ 重写默认系统提示，并新增 `question` 提问工具（单选/多选/其他补充，前端分步向导作答，超时自动跳过）
* ✨ 输入预测（Ghost Text）：每轮结束后预测下一条消息，Tab / → 接受；新增「快速模型」设置，用于输入预测、`summarize_file` 文件摘要工具和 AI 会话标题，未配置时回退当前对话模型
* ✨ 文生图：扩展提供 `generate_image`，网关新增文生图执行器（按候选模型与站点依次故障转移），Agent 页可渲染、放大查看与下载生成的图片，设置里可选图片模型
* ✨ 会话统计行：输入框下方显示轮/步、累计 token、缓存命中率、上下文占用与实测生成速度（tok/s）
* ✨ 会话内的文件：每轮前后对工作区做清单求差，回复底部显示「本轮变更」，支持 diff / 源码查看；文件预览支持 Markdown、沙箱 HTML、图片、SVG、CSV 与文本，并可下载（含 `artifacts.zip`）
* ✨ Agent 会话目录瘦身：Pi 配置与 AGENTS.md 改经环境变量传入，系统提示直接传文本，每次运行清理历史残留文件

#### 权限与沙箱
* ✨ 「替我审批」权限级别：新增 `auto` 权限（询问与完全访问之间），由分类器模型代为判定；新增独立的「审批模型」，权限卡片改为三档（允许 / 会话内允许 / 拒绝）
* ✨ Agent 命令沙箱改为可选（默认关闭，可在 Agent 设置「环境」面板开启，重启后生效）；开启后行为不变，`required` 仍强制沙箱
* ✨ 新增 Agent 进程隔离（每会话专属 uid、目录属主与权限、启动自检）和命令沙箱执行器（Landlock、seccomp、资源限制、降权）

#### 备份
* ✨ 备份按内容类别导出与恢复：9 个可选类别，类别间依赖自动联动；格式升到 v4（旧 v2/v3 备份仍可导入）；恢复前可预览将恢复 / 将清空 / 无法恢复的内容
* ✨ 备份纳入此前遗漏的插件表、模型端点覆盖表和 Agent 能力文件（Skills、AGENTS.md、配置）；定时备份补上 Agent 目录，自动备份可配置备份内容

#### 外观与前端
* ✨ 自定义实例背景：新增外观设置页，整页背景图层与可读性遮罩，侧栏、抽屉与输入框在有背景图时改用玻璃材质；外观设置新增菜单设置，可自定义显示的菜单项与程序首页（仪表盘 / Agent）
* ✨ Agent 前端改用主程序设计：设置弹窗改版（范围改为可用模型、新增运行环境面板）、站点/模型选择器重做为胶囊 Tabs + 模型列表、导航图标改为 Sparkles、回复底部显示时间与复制会话 ID
* ✨ 删除「模型体验」页（路由、导航入口、`/api/playground` 代理），附件菜单与推理设置选择器迁到 `components/chat`；旧历史数据与浏览器本地存储不动
* ✨ 抽屉默认支持上滑扩展到全屏；抽屉按钮、代码块复制按钮和表格表头改为透明磨砂样式

### Bug Fixes

* 🐛 网关 Anthropic 协议输出的 `input_tokens` 改为不含缓存读写（官方语义）：此前与 `cache_read_input_tokens` 重复计数，导致下游（如 Pi）缓存命中率偏低、自动压缩触发偏早；内部记录与计费口径、OpenAI 协议输出不变，已写入的旧会话数据不迁移
* 🐛 网关流式转发推理增量时原样保留空白，修复思考文本词间空格丢失
* 🐛 完全访问不再对高危命令二次确认；修复「下载脚本直接执行」规则对 `wget|node -e`、`curl|python -c`、`curl|bash -c` 等内联脚本管道的误报
* 🐛 Agent 提问默认一直等待用户回答，同时运行的 Agent 上限从 4 个提高到 16 个
* 🐛 Agent 回复里不再渲染模型编造的 `images/` 图片引用；已处理的权限请求收成一行
* 🐛 Agent 页打开默认停在无对话初始页，不再恢复上次会话；移动端对话顶部留白按安全区计算，首条消息不再被顶栏遮挡
* 🐛 Agent 输入框：引用会话并入「+」菜单，窄屏下模型选择器可收缩不再把发送按钮挤出，小螃蟹不再被裁切
* 🐛 程序首页设为 Agent 后左上角返回失效：有应用内上一页则回退，否则跳转到仪表盘
* 🐛 表格表头样式收口到全局组件，模型价格页等手写的不透明表头统一为 `DataTableHeader`
* 🐛 升级 brotli 与 compress 依赖，消除 govulncheck 报出的漏洞；扩展拒绝路径时不再在提示里泄露宿主机真实路径

### Performance Improvements

* ⚡ 前端加载提速：背景图 WebP 转码 / 预加载 / 淡入 / SW 缓存，Agent 路由并行预取与查询快照
* ⚡ 后端静态资源 br/gzip 压缩与 Agent 会话列表缓存
* ⚡ Agent 配置取数改用批量接口：站点列表新增 `lite` 参数，新增 `/site-models` 一次返回全部站点模型

## [1.17.0](https://github.com/Yachiiiiyo/xLyra/compare/v1.16.0...v1.17.0) (2026-11-02)

本版本新增「插件市场」与「xLyra Cloud」：实例可以绑定 xLyra Cloud、从市场安装和更新插件，并一键提交自己开发的插件；同时补强了网关流式输出的稳定性，并优化了移动端与启动体验。

### Features

#### 插件市场
* ✨ 引入插件市场协议 v1 校验包与测试向量；新增插件市场与实例绑定的数据表、仓储与设置项
* ✨ 市场后端：目录同步、图标中转、安装、marketplace 信任、更新提示、自动升级失败回退与吊销执行；启动时立即同步，避免刚重启时因未缓存 root 而连接失败
* ✨ 插件顶层 `icon`：深色背景可读性检查、图标接口泛化，`xlyra-plugin` 支持同步检查与打包
* ✨ 管理接口：插件市场、实例绑定、开发者身份与一键提交；已安装列表补充图标、归属、领先判定与信任状态
* ✨ `xlyra-plugin publish`：用 API 令牌提交已签名插件包并轮询审核状态，补充命令行与发布文档

#### xLyra Cloud
* ✨ 实例绑定客户端：配对轮询、签名心跳与上报、开发者身份与提交转发
* ✨ Hub 统一改名为 xLyra Cloud：`cloudclient` 包、`/cloud-binding` 接口、`cloud_binding` 表、`xlyra-plugin --cloud` 参数与发布文档，前端接口、字段、标识符与三语文案同步
* ✨ Cloud 错误状态码改为 424，避免被 Cloudflare 替换成 HTML 页面

#### 设置与前端
* ✨ 设置新增「系统」分组与 xLyra Cloud 页，插件页迁到 `/system/plugins`，含配对弹窗、连接状态与开发者身份
* ✨ 插件页：市场列表与详情、安装与更新提示、插件图标、一键提交到市场；已安装改为卡片式、标签换胶囊、受信公钥删除二次确认；去掉市场设置及前后端接口（配置内置默认），「已上传」文案改为「已安装」并补充市场安装说明
* ✨ xLyra Cloud 页重构为横条实例卡、开发者身份双栏与独立危险区
* ✨ 前端通用组件：SplitButton、共享 Notice、InputOTP；备份页提示块改用 Notice

#### 启动与状态页
* ✨ 新增全局启动遮罩（星空背景 + 中央呼吸 logo，最短展示 1s，鉴权与首屏路由就绪后淡出），移除开屏 Loading 文案
* ✨ 404 与 502 改为全屏独立状态页（不带侧边栏与顶栏，登录页同款玻璃卡片），404 增加返回首页按钮，502 增加刷新页面按钮

#### 移动端
* ✨ 抽屉支持上滑长高、下拉缩回、下拉关闭（保存类抽屉禁止下拉关闭）；更多菜单限高可滚动；调整顶栏用户区、模型测试抽屉与路由详情布局

### Bug Fixes

* 🐛 网关流式出口新增 SSE 规整器：补全 response 信封（`created_at` 等）、转义控制字符、丢弃无法修复的事件、断流时合成 `response.failed`，并在请求日志记录 `stream_sanitized`
* 🐛 移动端更多菜单顶部留足空间，避免最上面一项旋转后被容器上边裁掉
* 🐛 账号池额度测试改用当前时间，不再依赖固定日期

## [1.16.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.15.2...v1.16.0) (2026-10-24)

本版本是一次大更新：新增「站点类型插件」与「插件账号池」，并把前端整体重构为新的深色视觉（Apple HIG + Liquid Glass）。

### Features

#### 插件：站点类型（site_provider）
* ✨ 新增插件类型 site_provider（API Key 站点类型）：manifest 校验、必须受信签名、启用时确认主机列表、CLI 脚手架
* ✨ 站点类型注册表支持合并插件站点类型（ID 格式校验、原子快照）；已启用插件在目录重载后自动接入站点类型、协议覆盖表与 adapter 动态模块，并在多实例间数秒内同步
* ✨ 钩子：`listModels` / `check` / `probe` / `classify` / `rewritePayload`，请求头模板（`request.headers` / `stripDownstreamHeaders`），`quota.aggregate`（sum/min/none）；fixtures 按 hook 自检，`xlyra-plugin run --hook`
* ✨ 生命周期与安全：停用后不参与路由与下游模型目录；站点类型 ID 锁定、卸载保护；出站主机白名单（创建/更新、通用适配器、网关转发含重定向均按精确主机名校验）
* ✨ 插件图标服务 `GET /api/v1/plugin-icons/{pluginID}`；插件详情按当前版本展示站点提供方并标注版本状态；近 24 小时统计改为彩色圆点加成功/失败次数
* ✨ adapter 注册表支持动态模块替换，新增通用 API Key 适配器 GenericProvider，插件站点类型不再按模型名推断端点；协议规格增加运行时覆盖表

#### 插件账号池（account_pool）
* ✨ 声明式账号池：设备码/自定义登录、令牌刷新、账号导入（containers + fieldMap、valueMap）、账号摘要、按账号模型同步（`models.perAccount`），令牌经占位符注入、不进入 JS
* ✨ 网关接入：通用凭据解析、401/传输切换、upstreamStreamOnly 与 SSE 聚合、quota_weighted 选择、额度耗尽冷却、刷新租约
* ✨ 后台与前端：定时刷新与健康检查覆盖插件账号、额度汇总；统一 `/accounts/*` API；账号抽屉支持行状态、区域、设备码登录与图标
* ✨ 抽出凭据解析与 Grok 账号池，统一账号接口和抽屉；Grok 账号同步官方套餐剩余额度并输出标准 entries（额度探测 entries 增加可选的 kind 与 name）

#### 网关与协议
* ✨ 支持跨协议转换模型原生 web_search（请求/响应/流式/历史折叠/用量统计）
* ✨ Claude Code 客户端伪装：对齐真实 CLI 指纹（请求头、billing 块、账号级内存身份、Node TLS 指纹）

#### 界面重构
* ✨ 前端视觉重构为单一深色主题（Apple HIG + Liquid Glass）：全局半透明材质与星空背景、近黑色调、统一的 Dialog / Draw / Sheet 覆盖层、统一的 Card 与表格卡片布局、天琴座登录注册页与流量驾驶舱
* ✨ 各页面按新设计调整：仪表盘、站点、路由、模型、模型价格、请求、审计、用量分析、API 密钥、OAuth、开发者、全局/分组/限流/代理/配置备份/个人信息等设置页
* ✨ 移动端：沉浸式头部与侧边抽屉、新的模型与推理强度选择器、统一的 MobileFilterBar 筛选区与卡片列表
* ✨ 模型体验：输入框浮起质感，右上角新增会动的小螃蟹（Clawd）

#### 账号与安全
* ✨ 会话取真实客户端 IP（优先 CF-Connecting-IP），个人设置会话表格新增设备列（浏览器与系统）
* ✨ OAuth 接入前增加风险免责声明弹窗，需勾选确认后才能继续

### Bug Fixes

* 🐛 Responses 下游对接 Anthropic 上游：thinking 签名经 encrypted_content 往返，缺签名的 thinking 块与工具调用轮降级处理；工具 `input_schema` 顶层 oneOf/anyOf/allOf 合并规整
* 🐛 Responses 转 chat 时合并并行工具调用为同一条 assistant 消息
* 🐛 DeepSeek v4 的 max_tokens 兜底只保留给 Messages 协议并调大到 32768
* 🐛 修正 OpenCode 请求头、默认工具和模型端点映射
* 🐛 Grok 新周期用量为 0 时额度被当作获取失败，改按 0% 已用处理
* 🐛 插件账号池稳定性：刷新换到的新令牌在同一租约内原子落库；刷新失败记账语义修正（取消不掩盖重新授权、落库失败保留上游错误）；账号池刷新改用数据库租约表，修复多实例并发刷新竞争；`site_credentials` 更新改为按列写入避免丢失更新；零账号站点保持正常状态；请求日志不再显示内部 uuid
* 🐛 账号池出站安全：出站请求接入拨号前内网与元数据地址拦截（保留环境代理并放行代理自身地址）；错误文本清洗覆盖单引号 URL 与 userinfo；登录会话加上限并在回收时擦除令牌
* 🐛 插件提供方不可用时，站点刷新与健康检查改为跳过并说明原因，不再自动停用站点或累计失败冷却；调度器、同步 worker 与路由器共用同一个站点服务实例
* 🐛 插件图标与展示：停用后站点图标回退到插件图标接口，提供方不可用时灰化；站点类型显示名与副标题按界面语言展示；`xlyra-plugin` 打包带上声明的站点类型图标
* 🐛 插件列表与受信公钥列表接口在请求被客户端取消时不再记 ERROR 日志，也不再返回 500；调用方取消后仍写入超时健康快照和刷新结果的问题
* 🐛 自动化事件的到期与重试时间只用数据库时钟，消除时钟偏差导致的事件延迟
* 🐛 升级 Go 至 1.26.10，Dockerfile 固定 golang:1.26.10-alpine
* 🐛 前端：开发者页站点查询缓存 key 冲突导致 `sites is not iterable`；悬停浮层同一时间只显示一个；外壳页脚固定在底部；手机端抽屉按钮与返回逻辑、底部胶囊位置、playground 侧边栏与 PWA 顶部留空；登录注册页收起/展开表现；配置备份按钮与开关布局；补回 OAuth 导入的 JSON 拖放、嵌套对话框和刷新图标
* 🐛 升级 zod 至 4.6.7，修复前端生产依赖 npm audit 的高危漏洞

## [1.15.2](https://github.com/Yachiyo-5i/xLyra/compare/v1.15.1...v1.15.2) (2026-10-15)


### Bug Fixes

* 🐛 修复生成的插件类型里泛型被逗号截断的问题 ([c084bba](https://github.com/Yachiyo-5i/xLyra/commit/c084bba532c2d657217a2e6ca61be095f35071d8))

## [1.15.1](https://github.com/Yachiyo-5i/xLyra/compare/v1.15.0...v1.15.1) (2026-10-15)


### Bug Fixes

* 🐛 automation 插件支持站点对象与通用 HTTP 请求，表单控件由 manifest 声明 ([e087657](https://github.com/Yachiyo-5i/xLyra/commit/e087657697a42c16d436144fb65c526dc589d7f0))

## [1.15.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.14.2...v1.15.0) (2026-10-15)


### Features

* 🎸 JS 插件运行时：沙箱、包格式、签名、类型注册表、catalog、automation 运行时与内置插件包 ([0c3c4cc](https://github.com/Yachiyo-5i/xLyra/commit/0c3c4cc4a7f2eee1e47115ac3945c919200b94a4))
* 🎸 xlyra-plugin 命令行工具：init、build、test、run、pack、verify 与各类型脚手架 ([f91ac3a](https://github.com/Yachiyo-5i/xLyra/commit/f91ac3abb3344530f17c75e5ee18ed4e09265e12))
* 🎸 发布插件 SDK 包 @yachiyo-5i/xlyra-plugin-sdk ([978922b](https://github.com/Yachiyo-5i/xLyra/commit/978922badb7af0fc5d0512fc0e17adbd20acb38f))
* 🎸 开发者设置页：插件列表、版本管理、试跑与入口 ([4456a8e](https://github.com/Yachiyo-5i/xLyra/commit/4456a8e348da58220d61280ebe4b1ead523e26b5))
* 🎸 开发者页 automation 配置与权限授予 ([78e498c](https://github.com/Yachiyo-5i/xLyra/commit/78e498ce56f6328839bb82b07308e743ae796fe6))
* 🎸 开发者页中英日文案 ([7a0ddfe](https://github.com/Yachiyo-5i/xLyra/commit/7a0ddfe53a4817ac8243499775226b3bb2b7dd7c))
* 🎸 开发者页数据层与基础组件：插件接口、本地化文本、权限、多选与弹窗视口适配 ([a53b902](https://github.com/Yachiyo-5i/xLyra/commit/a53b902774cb4ed1b718145b91ac582b9540cd2c))
* 🎸 开发者页移动端卡片与版本操作菜单 ([642a3c7](https://github.com/Yachiyo-5i/xLyra/commit/642a3c743a14435205fd1c4de6d57b1ebcc366c0))
* 🎸 开发者页站点多选绑定 ([c1efa97](https://github.com/Yachiyo-5i/xLyra/commit/c1efa9738ab7b8266241f037b0b8c429a4bedb34))
* 🎸 插件管理 API、受信公钥 API 与 automation 事件接入（含额度同步事件） ([6f4b141](https://github.com/Yachiyo-5i/xLyra/commit/6f4b1416458af17b6bc51213a2071af49dab5047))
* 🎸 新增 JS 插件存储与挂载模型 ([5868987](https://github.com/Yachiyo-5i/xLyra/commit/58689875a6b113361558888d54d6a08d56208b98))
* 🎸 新增插件自动化存储 ([a7b633f](https://github.com/Yachiyo-5i/xLyra/commit/a7b633fbfb0fda52f397948dc8adcfed0139e933))
* 🎸 站点与路由接入 JS 插件：额度探测内置化、站点类型插件绑定、错误分类 ([4709653](https://github.com/Yachiyo-5i/xLyra/commit/4709653107f3ed639bed20922f03d16db8243c26))
* 🎸 网关接入 JS 协议插件：端点注册表、协议适配器、签名与错误改写、SystemOne 内置化 ([180c128](https://github.com/Yachiyo-5i/xLyra/commit/180c128e6fbe83bbe33bdccfacb966938118a08e))


### Bug Fixes

* 🐛 .gitignore 的 dev* 不再忽略开发者设置页，并放行 docs/plugins ([874db6d](https://github.com/Yachiyo-5i/xLyra/commit/874db6d1ca642af0d036291784c7ceee5963b267))
* 🐛 Codex 刷新连接时合并而非覆盖已有 metadata，保留 quota 等同步字段 ([8126df8](https://github.com/Yachiyo-5i/xLyra/commit/8126df88c1058175e9667c9522018ec14a97b5fd))
* 🐛 server-run 不再依赖被忽略的 dev-server.sh ([e514dbe](https://github.com/Yachiyo-5i/xLyra/commit/e514dbe1040e5a7d6beec4e3333723c78beb39d5))
* 🐛 全新数据库首次启动时建表改用简单协议 ([7eba484](https://github.com/Yachiyo-5i/xLyra/commit/7eba484f8803071609aa97193cb8d5d5492738e8))
* 🐛 升级 Go 至 1.26.9 及 x/net、x/text，修复 govulncheck 报告的漏洞 ([6663578](https://github.com/Yachiyo-5i/xLyra/commit/666357866fec17ed71995456ebc6ab531871380b))

## [1.14.2](https://github.com/Yachiyo-5i/xLyra/compare/v1.14.1...v1.14.2) (2026-10-05)


### Bug Fixes

* 🐛 按模型应用国模请求体与参数处理 ([a8a6fce](https://github.com/Yachiyo-5i/xLyra/commit/a8a6fce2f9e20f2a529762536f5b5a1391a1e341))

## [1.14.1](https://github.com/Yachiyo-5i/xLyra/compare/v1.14.0...v1.14.1) (2026-09-30)


### Bug Fixes

* 🐛 修复 TypeSafe 模型协议与品牌图标无法识别的问题 ([35c6d53](https://github.com/Yachiyo-5i/xLyra/commit/35c6d539d392946ed09bd49f41a4720ed9eeb2a9))

## [1.14.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.13.2...v1.14.0) (2026-09-30)


### Features

* 🎸 接入 TypeSafe Jev 决策模型并完善品牌展示 ([f00769e](https://github.com/Yachiyo-5i/xLyra/commit/f00769eaefe2526446f44dd2c18c5667eace3711))


### Bug Fixes

* 🐛 让模型缓存价格严格跟随上游目录同步 ([34dd364](https://github.com/Yachiyo-5i/xLyra/commit/34dd36498748773672f113eb948099baefd5f710))

## [1.13.2](https://github.com/Yachiyo-5i/xLyra/compare/v1.13.1...v1.13.2) (2026-09-29)


### Bug Fixes

* 🐛 Playground 按模型站点选择 Gemini 协议 ([52b466f](https://github.com/Yachiyo-5i/xLyra/commit/52b466fb3513f3600cac737b912d5470f091bf73))
* 🐛 修复 Antigravity 额度持久化与面板展示 ([e04bdef](https://github.com/Yachiyo-5i/xLyra/commit/e04bdef1da6c38d486e29220b04088b6527f618b))
* 🐛 修复 Gemini 历史系统消息发送失败 ([3c3e597](https://github.com/Yachiyo-5i/xLyra/commit/3c3e59783300fb46da252597fe8fa20e91a8d770))
* 🐛 修正 Gemini/Antigravity thinkingBudget 字段名 ([870fa9a](https://github.com/Yachiyo-5i/xLyra/commit/870fa9aabbc603ed9f700a0a191f9882ec1ba94f))
* 🐛 将 Antigravity -tiered 归入标准 canonical ([654b98a](https://github.com/Yachiyo-5i/xLyra/commit/654b98a45193463039781a7755b8c930102ad273))

## [1.13.1](https://github.com/Yachiyo-5i/xLyra/compare/v1.13.0...v1.13.1) (2026-09-26)


### Bug Fixes

* 🐛 修复转 Responses 上游时多轮思考回放因缺少 summary 被拒的问题 ([fc72496](https://github.com/Yachiyo-5i/xLyra/commit/fc72496d6388be2a3ee52d8a8bb5008f0fa56858))

## [1.13.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.12.0...v1.13.0) (2026-09-25)

### Features

* 🎸 为 Codex OAuth 增加额度预估 ([d42f1ca](https://github.com/Yachiyo-5i/xLyra/commit/d42f1caec9624fd611fd2b0e0c04791d08308438))

### Bug Fixes

* 🐛 修复下游 completions 转 Gemini 时因用户标识等字段被拒的问题 ([02f3fb5](https://github.com/Yachiyo-5i/xLyra/commit/02f3fb57efc3e82c49e223e3a3ac9f253c57c557))
* 🐛 修复缓存观测数据的备份与升级问题 ([29196fc](https://github.com/Yachiyo-5i/xLyra/commit/29196fc2b8eca960bf583cac04f46f35a269eec4), [026d666](https://github.com/Yachiyo-5i/xLyra/commit/026d666c36fd5d9455c3a51ae5cadbaabb1fce58))
* 🐛 恢复总览页加载时的骨架屏 ([ec422ea](https://github.com/Yachiyo-5i/xLyra/commit/ec422eafa5a70892611cde732105957ec7bb4cdb))
* 🐛 修复超过 32 MiB 的网关请求被拒绝的问题，支持最大 256 MiB 请求体 ([c436f5e](https://github.com/Yachiyo-5i/xLyra/commit/c436f5eefac2790846f3d81a113e884706173c2c))

## [1.12.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.11.0...v1.12.0) (2026-09-23)


### Features

* 🎸 增强模型协议兼容与模型发现能力 ([ae510b5](https://github.com/Yachiyo-5i/xLyra/commit/ae510b58346b37e564726247baf2fefcccbd9b87))


### Bug Fixes

* 🐛 保留 Codex 回调提交的代理 ([551cbe1](https://github.com/Yachiyo-5i/xLyra/commit/551cbe1b925b6ab32008559f2de25515794377e7))
* 🐛 修复前端版本更新后页面未及时切换的问题 ([759a996](https://github.com/Yachiyo-5i/xLyra/commit/759a996465c1ca63d1af910767d9631e379a8ad1))
* 🐛 修复站点筛选配置与下拉显示问题 ([9e3fba9](https://github.com/Yachiyo-5i/xLyra/commit/9e3fba933718865df5e52dd49dd7d03e0d8255bc))
* 🐛 修正冷却 Key 的站点名称显示 ([97c9f9a](https://github.com/Yachiyo-5i/xLyra/commit/97c9f9a7b2c5af1709f3cd5266cbacbd8fe6f745))
* 🐛 修正模型测试的协议和密钥筛选 ([b2f33b1](https://github.com/Yachiyo-5i/xLyra/commit/b2f33b13d2c4c3bc71f07ca13c86aabf5126732f))
* 🐛 加速管理员初始化并改善页面加载缓存 ([7143f14](https://github.com/Yachiyo-5i/xLyra/commit/7143f14c8ad5f081e0104501be22f0901782d89a))
* 🐛 修复 Codex OAuth 令牌交换未遵循所选代理的问题 ([89d254a](https://github.com/Yachiyo-5i/xLyra/commit/89d254a072e11fdf089410f5a351aea8954f7439))
* 🐛 在 Codex 令牌交换前应用提交的代理配置 ([0c58d68](https://github.com/Yachiyo-5i/xLyra/commit/0c58d6842ae0bad4db7eb9e006d3d8a14c2585e5))
* 🐛 修复 Codex OAuth 令牌交换未经过站点代理的问题 ([6597abe](https://github.com/Yachiyo-5i/xLyra/commit/6597abea58d8181354cb38f9fdb59ef7ea756492))

## [1.11.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.10.0...v1.11.0) (2026-09-22)


### Features

* track upstream response models in request logs ([30dba61](https://github.com/Yachiyo-5i/xLyra/commit/30dba61bbacb32045d7626abf53a31c90b2a306a))


### Bug Fixes

* 🐛 修复站点同步丢失模型协议能力的问题 ([428e258](https://github.com/Yachiyo-5i/xLyra/commit/428e2581e20b5df1c47cbe52b39c1fc5be40f1a7))

## [1.10.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.9.1...v1.10.0) (2026-09-20)


### Features

* ✨ 为窗口 Tokens 增加多维明细，并展开节点卡片查看在途数据 ([12f92f1](https://github.com/Yachiyo-5i/xLyra/commit/12f92f11e28a7313d943b24bcea1adad807f17b2))
* ✨ 将流量驾驶舱改为 2.5D 拓扑并按厂商着色 ([d61bab3](https://github.com/Yachiyo-5i/xLyra/commit/d61bab3903bb3aa08eb741171dddd3e27fbafeaf))
* ✨ 按单条请求高亮拓扑，并以穿越网关的粒子表现请求往返 ([9cf0256](https://github.com/Yachiyo-5i/xLyra/commit/9cf0256b4110d582dc1f7e6e57c561a7a890eaa0))
* ✨ 统一驾驶舱圆角与间距，并精简窗口 Tokens 弹窗层次 ([5232aee](https://github.com/Yachiyo-5i/xLyra/commit/5232aeed501a417c593a2d3ac5c9b9fe5eeb3193))
* ✨ 让拓扑节点 hover 时浮起靠近网关，并避免座位跳动 ([e12139a](https://github.com/Yachiyo-5i/xLyra/commit/e12139a1a5f0ca19448dc77117208f4c9b9c15ba))


### Bug Fixes

* 🐛 修复流量驾驶舱合入后无法通过代码检查的问题 ([31ca646](https://github.com/Yachiyo-5i/xLyra/commit/31ca64666bbb56a3ec07d475f81a9361e0a38191))
* 🐛 修复路由页通道列表漏行，并按开启状态与优先级排序 ([c2a83df](https://github.com/Yachiyo-5i/xLyra/commit/c2a83dff480f2183fd1be17edd4247e4438edc11))
* 🐛 加快前端发版检测并避免旧 Service Worker 挡住更新 ([0af9b69](https://github.com/Yachiyo-5i/xLyra/commit/0af9b69371b8c34d12dba8ac24865a83c45314c3))

## [1.9.1](https://github.com/Yachiyo-5i/xLyra/compare/v1.9.0...v1.9.1) (2026-09-20)


### Bug Fixes

* 🐛 修复 API 密钥排序保存失败并简化排序操作 ([a372dd2](https://github.com/Yachiyo-5i/xLyra/commit/a372dd2fb219037360023a766d7bbd28d4a4e886))
* 🐛 修复 DeepSeek 对话请求的历史消息标识兼容问题 ([beab4ca](https://github.com/Yachiyo-5i/xLyra/commit/beab4ca19325cc121855d2caad291efb61069771))
* 🐛 修正 GLM 国内站 Responses 请求端点 ([3459a1e](https://github.com/Yachiyo-5i/xLyra/commit/3459a1e6ce81d41dbd65f941e74f3a9205e18e07))
* 🐛 更新 Codex 图像生成默认宿主模型 ([2f1fb8e](https://github.com/Yachiyo-5i/xLyra/commit/2f1fb8ec542a48372fe0ba09dae3bbf2c3a209fe))
* 🐛 统一文本协议转换与模型可用协议展示 ([34a27ff](https://github.com/Yachiyo-5i/xLyra/commit/34a27ff4010d34297688884b7ce12464fd50a2b0))

## [1.9.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.8.1...v1.9.0) (2026-09-19)


### Features

* 🎸 新增 DeepSeek 账户余额探测 ([8018ad6](https://github.com/Yachiyo-5i/xLyra/commit/8018ad6247244a7577fda241ee0d42dc3b143386), [2ff22ed](https://github.com/Yachiyo-5i/xLyra/commit/2ff22ed93a5e160959c066312f28cdcfb9c5c22a))
* 🎸 新增 Moonshot 账户余额探测 ([33abd21](https://github.com/Yachiyo-5i/xLyra/commit/33abd210b4c4878124b7132ed0feda1aa876ab3c), [25e8a26](https://github.com/Yachiyo-5i/xLyra/commit/25e8a26146cd94f8cf3b3b824695ff18f2a47afb))
* 🎸 智谱模型列表改为动态拉取上游 /models ([140222a](https://github.com/Yachiyo-5i/xLyra/commit/140222a1972862bd586a672446899d80c6cf03b6), [25346c9](https://github.com/Yachiyo-5i/xLyra/commit/25346c92d66eaeaf8dc537cb7b77863004151c6b))


### Bug Fixes

* 🐛 修复 APIKey 权限变更后可用模型未及时更新的问题 ([dc976f6](https://github.com/Yachiyo-5i/xLyra/commit/dc976f643d9b9e47f5c2c7fb6479035eb71eff6f))
* 🐛 修复 Claude Code 和 Codex 自动同步版本后后续请求未使用新版本的问题 ([638224b](https://github.com/Yachiyo-5i/xLyra/commit/638224b69be8005539b84d0f2d552ae179e9a07b))
* 🐛 修复 Codex 账号图像模型协议缺失及权限校验异常导致无法生图的问题 ([2d6e3c8](https://github.com/Yachiyo-5i/xLyra/commit/2d6e3c89d09d527b8ef5341210f40648bd1b0231))
* 🐛 修复 DeepSeek 零余额和负余额更新异常并完善多币种余额展示 ([99d2298](https://github.com/Yachiyo-5i/xLyra/commit/99d2298c2166dff5370b183d2a5e20424974e973))
* 🐛 修复 GLM Coding Plan 积分制套餐额度探测失败 ([9730619](https://github.com/Yachiyo-5i/xLyra/commit/973061972c1c638af01702c581144247d9b03cb8), [7398c5c](https://github.com/Yachiyo-5i/xLyra/commit/7398c5c66382957651ffac408d35a4fa34d5c5cd))
* 🐛 修复 Kimi 兼容适配误改聊天输出上限和自定义站点地址的问题 ([5de8add](https://github.com/Yachiyo-5i/xLyra/commit/5de8add92e8cf172ee518090458cc8bd414e1b21))
* 🐛 修复 Kimi 开放平台 Anthropic Messages 端点缺少 /anthropic 前缀 ([56e63c9](https://github.com/Yachiyo-5i/xLyra/commit/56e63c93760ef6ae21baca8d7f3de0e901f55b76), [8f3c5b7](https://github.com/Yachiyo-5i/xLyra/commit/8f3c5b7b82b1b98a9aad33f6e14dfdd26889e5a9))
* 🐛 修复 Moonshot 零余额更新和欠费余额展示的问题 ([1fe6d26](https://github.com/Yachiyo-5i/xLyra/commit/1fe6d267a4595fb52784d547af3ec7d2a7e28824))
* 🐛 修复同名站点创建失败并统一错误与额度详情提示 ([b3d75aa](https://github.com/Yachiyo-5i/xLyra/commit/b3d75aac0a8477afd120ebc3b9e8d111d792c411))
* 🐛 修复密钥配置返回流程并支持 Gemini 组倍率 ([8fb0def](https://github.com/Yachiyo-5i/xLyra/commit/8fb0def0ed02292ab7c4b6d869ffe8a27012f5b6))
* 🐛 修复思考预算与输出上限冲突导致请求失败的问题 ([f66f357](https://github.com/Yachiyo-5i/xLyra/commit/f66f3575eb17b669044e835347f1f989caeded92))
* 🐛 修复智谱工具额度耗尽误停聊天并补全额度明细展示 ([0bbe10e](https://github.com/Yachiyo-5i/xLyra/commit/0bbe10eef113dacbb8ec050b022bd87ad8c2fa1c))
* 🐛 修复智谱模型列表与上游返回结果不一致的问题 ([eb3f8a2](https://github.com/Yachiyo-5i/xLyra/commit/eb3f8a2cd0efe3108c9d5174deab7c6ae745baff))
* 🐛 修复模型测试使用禁用协议并统一错误详情样式 ([d8057e6](https://github.com/Yachiyo-5i/xLyra/commit/d8057e61fd7a62cdd0636381ab5259b75bfe1957))
* 🐛 修复站点和 OAuth 页面恢复焦点后未自动更新数据的问题 ([7f4929a](https://github.com/Yachiyo-5i/xLyra/commit/7f4929a82b638891d6234fa908fc8040a1abf673))
* 🐛 支持 APIKey 手动排序并同步各设备和相关页面的显示顺序 ([b5dd58a](https://github.com/Yachiyo-5i/xLyra/commit/b5dd58ae6f761cc3a3be0fa1243c890d42fc0852))
* 🐛 统一各页面表格的列宽调整与表头吸顶表现 ([5f9f20e](https://github.com/Yachiyo-5i/xLyra/commit/5f9f20e426bc5465192eaab9b88be9a2b20394e7))
* 🐛 解决余额展示改动的合并冲突 ([acbaed5](https://github.com/Yachiyo-5i/xLyra/commit/acbaed52da06ca1b07ff11910df5f5993d7d8863))

## [1.8.1](https://github.com/Yachiyo-5i/xLyra/compare/v1.8.0...v1.8.1) (2026-09-16)


### Bug Fixes

* 🐛 修复 Codex 图片模型下游请求无可用路由的问题 ([f418d1c](https://github.com/Yachiyo-5i/xLyra/commit/f418d1c34800f6a079e5bf4b00b4d61f187be540))
* 🐛 修复 DeepSeek 工具参数正则导致请求失败 ([bdb2d30](https://github.com/Yachiyo-5i/xLyra/commit/bdb2d30c43c5d89fa304416793d8f2d287b02e41))
* 🐛 修复 DeepSeek 工具参数正则导致请求失败的问题 ([581bcd0](https://github.com/Yachiyo-5i/xLyra/commit/581bcd08b6669b4b73d93d906bf36c723acc4038))
* 🐛 修复智谱和 DeepSeek Responses 端点地址 ([d746aa8](https://github.com/Yachiyo-5i/xLyra/commit/d746aa873d67b4c3fb552103c6a56d3f70918b50))

## [1.8.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.7.2...v1.8.0) (2026-09-14)


### Features

* 🎸 切换模型目录为自维护数据同步 ([9898c22](https://github.com/Yachiyo-5i/xLyra/commit/9898c22aa865609b4ca625f9d731dc1819cd45bc))
* 🎸 完成模型目录协议价格与路由配置接入 ([b1b183f](https://github.com/Yachiyo-5i/xLyra/commit/b1b183f3d0b99a449db063d10a29b80db9d120cb))
* 🎸 完成自维护模型目录同步闭环 ([bc6a813](https://github.com/Yachiyo-5i/xLyra/commit/bc6a813547a8aa801bc249cc45a8e0ba3e1b6f0d))
* 🎸 对齐模型目录价格与站点协议路由 ([cc345a4](https://github.com/Yachiyo-5i/xLyra/commit/cc345a4df3a59142adc4c10b32aef99537b474f3))
* 🎸 接入目录价格与协议能力计费 ([3a1f6e0](https://github.com/Yachiyo-5i/xLyra/commit/3a1f6e0781f446af0364e618a924a56e22ffd4a2))
* 🎸 支持按 API Key 配置模型协议能力 ([fa1fd81](https://github.com/Yachiyo-5i/xLyra/commit/fa1fd81e7aa4c06691731e2da629ad8fc6609dc4))
* 🎸 支持按API Key配置模型协议能力 ([76439fe](https://github.com/Yachiyo-5i/xLyra/commit/76439fe14eb60c8d1b56341e7597360a635da6d1))
* 🎸 移除外部模型信息来源 ([c14962d](https://github.com/Yachiyo-5i/xLyra/commit/c14962d2215965a0779a1015aaa7f2e0e5232ce5))


### Bug Fixes

* 🐛 优化上游链路复用与故障切换等待 ([cbe911f](https://github.com/Yachiyo-5i/xLyra/commit/cbe911fbdf63af6a828f34aa9dbbaf4c6d9debf1))
* 🐛 修复上游余额耗尽后的凭据冷却与恢复 ([7e823f6](https://github.com/Yachiyo-5i/xLyra/commit/7e823f6ec1301589607d5429c556cd528e4885c5))
* 🐛 修复标准模型键不一致导致价格未同步 ([a7369f8](https://github.com/Yachiyo-5i/xLyra/commit/a7369f8af937c2e7a91cef8e0aedc4d0df007e6f))
* 🐛 修正模型目录远程地址 ([bbe3a0c](https://github.com/Yachiyo-5i/xLyra/commit/bbe3a0cdc1d69a1063e4ba21f0aa850549f97abc))

## [1.7.2](https://github.com/Yachiyo-5i/xLyra/compare/v1.7.1...v1.7.2) (2026-09-11)


### Bug Fixes

* 🐛 修复 DeepSeek thinking 与工具调用在同一消息中被拆分导致 400 错误 ([543fd82](https://github.com/Yachiyo-5i/xLyra/commit/543fd82994cb3119d342277b1e2c79759928af59))
* 修复 DeepSeek thinking 与工具调用被拆分到两条消息导致 400 错误 ([1467211](https://github.com/Yachiyo-5i/xLyra/commit/1467211c8f26d050f84889ec360018978e711c71))

## [1.7.1](https://github.com/Yachiyo-5i/xLyra/compare/v1.7.0...v1.7.1) (2026-09-11)


### Bug Fixes

* 🐛 修复 DeepSeek 思考内容在跨协议请求中的回传 ([3a0667e](https://github.com/Yachiyo-5i/xLyra/commit/3a0667ee4b2be7e70ad0e2c4bc6936a49fe18ffa))
* 🐛 修复 DeepSeek 思考内容跨协议回传 ([ea48907](https://github.com/Yachiyo-5i/xLyra/commit/ea48907c4846abc9643e85e4934f4f2ab452ed84))
* 🐛 修复模型体验会话 ID 必须为 UUID ([c099bfe](https://github.com/Yachiyo-5i/xLyra/commit/c099bfe049ceb57e95a485f229b1365c2f866280))
* 🐛 修复模型体验会话 ID 必须为 UUID ([2e82b8a](https://github.com/Yachiyo-5i/xLyra/commit/2e82b8ab549b96152886a8fb390d2a9c88d4951e))

## [1.7.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.6.0...v1.7.0) (2026-09-08)


### Features

* 🎸 GLM Code 站点支持 Coding Plan 额度探测 ([d7e87bd](https://github.com/Yachiyo-5i/xLyra/commit/d7e87bdb51c9dd73e023387320d2a75d1dfaffe6))
* 🎸 GLM Code 站点支持 Coding Plan 额度探测 ([f452cbc](https://github.com/Yachiyo-5i/xLyra/commit/f452cbc45cc1e9cf298fe5ba0b46817ee7d66d7a))
* 🎸 Kimi 与 GLM 订阅额度耗尽时自动暂停调用直至额度重置 ([260ddd4](https://github.com/Yachiyo-5i/xLyra/commit/260ddd4de89ee46c15fd95cbbed462cdb4a018cc))
* 🎸 Kimi 与 GLM 订阅额度耗尽时自动暂停调用直至额度重置 ([af9ee82](https://github.com/Yachiyo-5i/xLyra/commit/af9ee8233458550f3736d8f92300c0c6db1706a5))
* **server,web:** ✨ 推理强度档位规范、映射与前端选择器联动 ([55bf307](https://github.com/Yachiyo-5i/xLyra/commit/55bf3071b8d0cc70d6f098dcbda86769a83c9323))
* **server,web:** ✨ 推理强度档位规范、映射与前端选择器联动 ([dd7f524](https://github.com/Yachiyo-5i/xLyra/commit/dd7f52469534d3071cb406bf3db126ae1df81344))


### Bug Fixes

* 🐛 修复额度探测在中转站点误开启及订阅窗口信息异常的问题 ([7775b0d](https://github.com/Yachiyo-5i/xLyra/commit/7775b0db4cc8c8e477b5ca738906e171a94ed63f))

## [1.6.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.5.2...v1.6.0) (2026-09-06)


### Features

* 🎸 支持为 API 密钥设置计费倍率 ([cc82051](https://github.com/Yachiyo-5i/xLyra/commit/cc820512c18bc1b67cb206b5f17c785a0f1b3884))
* 🎸 统一数据库迁移执行与版本追踪 ([3f69d42](https://github.com/Yachiyo-5i/xLyra/commit/3f69d42a4b4a4dcf4132c1beeb217dd8660c5e7c))
* 支持 API 密钥计费倍率 ([86beca8](https://github.com/Yachiyo-5i/xLyra/commit/86beca87a4e6e6473d43a2a6523d39462c4b2521))


### Bug Fixes

* 🐛 将 OAuth 刷新并发修复合入主分支 ([b528957](https://github.com/Yachiyo-5i/xLyra/commit/b528957f07790893f6938d190bdcbe47146385e3))
* 🐛 避免并发 OAuth 刷新失败后重复请求上游 ([854adf7](https://github.com/Yachiyo-5i/xLyra/commit/854adf79160dcbade47fd8395ab444d1fff8b599))

## [1.5.2](https://github.com/Yachiyo-5i/xLyra/compare/v1.5.1...v1.5.2) (2026-09-05)


### Bug Fixes

* 🐛 补上 codex OAuth 刷新路径的 gpt-image-2 路由模型 ([20cc6be](https://github.com/Yachiyo-5i/xLyra/commit/20cc6bec92a7fb402eac48f46a5d0a5777d0424d))
* 🐛 补上 codex OAuth 刷新路径的 gpt-image-2 路由模型 ([be130d9](https://github.com/Yachiyo-5i/xLyra/commit/be130d9830be9645ed09af5cf8653989ecf4a18a))

## [1.5.1](https://github.com/Yachiyo-5i/xLyra/compare/v1.5.0...v1.5.1) (2026-09-05)


### Bug Fixes

* 🐛 gpt-image-2 路由条目补 id 字段，避免被站点层解析丢弃 ([823db4c](https://github.com/Yachiyo-5i/xLyra/commit/823db4cbdf12336c667edf9472543e779ad155f2))
* gpt-image-2 路由条目补 id 字段，避免被站点层解析丢弃 ([a294099](https://github.com/Yachiyo-5i/xLyra/commit/a294099f377b4830a3545d43c4fd29f56108ba4c))

## [1.5.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.4.0...v1.5.0) (2026-09-04)


### Features

* 🎸 Codex 客户端版本动态化，模型列表不再用静态兜底 ([85a4894](https://github.com/Yachiyo-5i/xLyra/commit/85a4894bde184d0c21b7139b7c08ace48a3c3bed))
* Codex 客户端版本动态化，模型列表不再用静态兜底 ([c715ea0](https://github.com/Yachiyo-5i/xLyra/commit/c715ea051df181b3542aa2601648d7213d550c09))


### Bug Fixes

* 🐛 Codex 模型价格改为跟随价格目录自动更新，官方调价可自动生效 ([bb73757](https://github.com/Yachiyo-5i/xLyra/commit/bb7375765b5dfe2f2654c1a506197509d63c5cb3))
* 🐛 Codex 模型价格改为跟随价格目录自动更新，官方调价可自动生效 ([729e4db](https://github.com/Yachiyo-5i/xLyra/commit/729e4dbcee6f8e844547552e19a0518ac36c492a))

## [1.4.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.3.1...v1.4.0) (2026-08-27)


### Features

* 🎸 API 密钥轮换与分钟级到期 ([e61b215](https://github.com/Yachiyo-5i/xLyra/commit/e61b21526ae78e8c8f44779cb14c10629e551bef))
* 🎸 支持轮换 API 密钥，一键更换密钥并保留站点模型用量等全部配置 ([078bdc5](https://github.com/Yachiyo-5i/xLyra/commit/078bdc5c4dce849ed4a403f5a00224af7724fd72))


### Bug Fixes

* 🐛 密钥到期时间支持精确到分钟，到期后自动置为停用状态 ([02f3244](https://github.com/Yachiyo-5i/xLyra/commit/02f324498592502ca0b843a747cd1673e79a372f))

## [1.3.1](https://github.com/Yachiyo-5i/xLyra/compare/v1.3.0...v1.3.1) (2026-08-27)


### Bug Fixes

* 🐛 优化 Playground 操作布局并完善代码复制与生图结果信息展示 ([1d37ac0](https://github.com/Yachiyo-5i/xLyra/commit/1d37ac03d37fd058bd691c764697f2f1ad68797a))
* 🐛 修复弹窗面板内下拉列表无法滚动导致选项显示不全的问题 ([8b71f29](https://github.com/Yachiyo-5i/xLyra/commit/8b71f291c60b97c93d8cf8aae9e364145836b942))

## [1.3.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.2.3...v1.3.0) (2026-08-24)


### Features

* 🎸 新增模型体验记录跨浏览器持久化与断点续传 ([74815a5](https://github.com/Yachiyo-5i/xLyra/commit/74815a54a1ed1561c4ff5f8d05dd506eebe59ad7))


### Bug Fixes

* 🐛 修复备份恢复未覆盖模型体验会话记录与图片附件的问题 ([8225a03](https://github.com/Yachiyo-5i/xLyra/commit/8225a036773d567844e16d94a8d5ffe8ae2a4cbf))
* 🐛 修复大文件备份还原限制并完善后台恢复体验 ([48fb46d](https://github.com/Yachiyo-5i/xLyra/commit/48fb46d783cbedc19ff94973ea89d2dee2d4abbd))
* 🐛 修复站点与 API 密钥提交阻塞并完善后台同步体验 ([7516eb4](https://github.com/Yachiyo-5i/xLyra/commit/7516eb4ab429314d32de423e8c32671b9c51e38d))
* 🐛 修正订阅限额冷却校准的查询写法以符合项目数据库访问规范 ([a7e48d4](https://github.com/Yachiyo-5i/xLyra/commit/a7e48d4906918fe018d93db744c768dc80481f95))
* 🐛 修复 TokenPlan 周限额冷却时间计算错误 ([5d963e1](https://github.com/Yachiyo-5i/xLyra/commit/5d963e1151884e61acdc381ce6bb8d9e24e73622))

## [1.2.3](https://github.com/Yachiyo-5i/xLyra/compare/v1.2.2...v1.2.3) (2026-08-23)


### Bug Fixes

* 🐛 修复推理强度错误提示并兼容完整枚举 ([fe411f2](https://github.com/Yachiyo-5i/xLyra/commit/fe411f271e54b84f799de4b9b732796246d17f77))
* 🐛 修复跨协议请求的缓存用量回传与上游协议选择 ([5bf3af7](https://github.com/Yachiyo-5i/xLyra/commit/5bf3af7ade801294be920f1862c35164d52335f3))
* 🐛 减少页面认证初始化等待并防止登录状态被错误缓存 ([5cba9ea](https://github.com/Yachiyo-5i/xLyra/commit/5cba9ea27f3cfb34f39aee9f070ddd263d14c361))

## [1.2.2](https://github.com/Yachiyo-5i/xLyra/compare/v1.2.1...v1.2.2) (2026-08-18)


### Bug Fixes

* 🐛 修复 Grok 请求在不同协议间的参数兼容问题 ([3d91bb2](https://github.com/Yachiyo-5i/xLyra/commit/3d91bb293d2d0c83dd7c013111add8cba388afff))
* 🐛 修复中等屏幕下仪表盘指标卡布局不一致和内容换行的问题 ([f882361](https://github.com/Yachiyo-5i/xLyra/commit/f882361b8be73d9f29d240c724a62ab653ff1f88))
* 🐛 修复费用构成浮层层级及移动端无法关闭的问题 ([fabf448](https://github.com/Yachiyo-5i/xLyra/commit/fabf4481878f713b8636f6029cff13e1bb6c724d))
* 🐛 完善上游站点套餐额度详情与移动端查看体验 ([f5b622f](https://github.com/Yachiyo-5i/xLyra/commit/f5b622f810fb76a0357decc449601c1418be9ddf))
* 🐛 用量分析新增昨天时间范围与单日按小时查看，筛选切换即时生效 ([aa70a7b](https://github.com/Yachiyo-5i/xLyra/commit/aa70a7b7381b425986163fb1bce9ab1b7f5c4c8e))
* 🐛 用量分析新增昨天时间范围与单日按小时查看，筛选切换即时生效 ([a2684b5](https://github.com/Yachiyo-5i/xLyra/commit/a2684b536d441dd72c541f3bda6196d20a4c345c))
* 修复 Grok Responses 跨协议参数兼容问题 ([d55a605](https://github.com/Yachiyo-5i/xLyra/commit/d55a605fa66377125074b56c9acd4405a5184b49))

## [1.2.1](https://github.com/Yachiyo-5i/xLyra/compare/v1.2.0...v1.2.1) (2026-08-16)


### Bug Fixes

* 🐛 修复推理强度选择错误及失败请求无法显示模型的问题 ([e8f097b](https://github.com/Yachiyo-5i/xLyra/commit/e8f097b937f6773c26459c0b838e93c1cd93f212))

## [1.2.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.1.3...v1.2.0) (2026-08-15)


### Features

* 🎸 新增用量分析独立页面与接口 ([481ac74](https://github.com/Yachiyo-5i/xLyra/commit/481ac7445aff0bc010c6a8bb96498abe2617dc45))


### Bug Fixes

* 🐛 优化前端页面交互与展示体验 ([c460b06](https://github.com/Yachiyo-5i/xLyra/commit/c460b06520da7de56c9a66209e788467b0b7fc1e))
* 🐛 修复 Codex 上游拒绝新版提示缓存参数的问题 ([f6e99a9](https://github.com/Yachiyo-5i/xLyra/commit/f6e99a912e3bacdaaac456bbee416be606ab0822))
* 🐛 修复 Codex 上游拒绝新版提示缓存参数的问题 ([ac4be61](https://github.com/Yachiyo-5i/xLyra/commit/ac4be61c3805232605e96a96fafcbce852a6babb))
* 🐛 修复服务模式和推理强度识别及长上下文计费展示 ([74e0109](https://github.com/Yachiyo-5i/xLyra/commit/74e01096a1cb8ac312a239a0002262ed6d9eb0f9))
* 🐛 修复缓存用量统计与缓存写入汇总缺失 ([c2dfa88](https://github.com/Yachiyo-5i/xLyra/commit/c2dfa88298980d2ca72b34783cc386eca28a7a83))
* 🐛 修复缓存观测亲和在多凭据轮转时永久失效及相关问题 ([ba40d7f](https://github.com/Yachiyo-5i/xLyra/commit/ba40d7fa433929df57695241a5d7868a0ab0c639))
* 🐛 修复缓存路由观测、凭据缓存域更新和历史缓存费用统计异常 ([a2be711](https://github.com/Yachiyo-5i/xLyra/commit/a2be71184e9825a2756242eefdc0fba9b76dd49d))
* 🐛 修复请求切换记录不准确并优化切换过程展示 ([ad5e9d7](https://github.com/Yachiyo-5i/xLyra/commit/ad5e9d7b92583f266125428dee37ed4b6b19f3fd))
* 🐛 修正缓存观测的亲和判定与过期边界 ([4ab1815](https://github.com/Yachiyo-5i/xLyra/commit/4ab18156a71126f70c5fca093f96edd7e56a8ce4))
* 🐛 升级 Go 版本至 1.26.6 修复标准库安全漏洞 ([6593a94](https://github.com/Yachiyo-5i/xLyra/commit/6593a94beabb0359024060ea22f65960b9aab829))
* 🐛 合并主分支并解决缓存统计与请求记录冲突 ([485abf3](https://github.com/Yachiyo-5i/xLyra/commit/485abf380f03bc8dc4d197e72fdd2bea74710664))
* 🐛 增加多轮请求的缓存命中观测 ([b6245c3](https://github.com/Yachiyo-5i/xLyra/commit/b6245c3c0213c7e08b1a1d06547f6ff68ff53c86))
* 🐛 精简 Dashboard 页面并减少首屏加载的数据量 ([a58fd3d](https://github.com/Yachiyo-5i/xLyra/commit/a58fd3ded5dfaa880fd7369b69ff3ff5a42c83cd))
* 🐛 补齐缓存写入的结构化成本统计 ([b0fd71f](https://github.com/Yachiyo-5i/xLyra/commit/b0fd71f7591b116ab4532c5f085837531a506a97))
* improve gateway failover diagnostics ([34a6275](https://github.com/Yachiyo-5i/xLyra/commit/34a6275bb24f7bcd76459054fb17f48368947295))


### Performance Improvements

* ⚡️ 加快大数据备份恢复并展示实时进度 ([708eea7](https://github.com/Yachiyo-5i/xLyra/commit/708eea78e0b407e63e018f5b5eb5955efe329737))

## [1.1.3](https://github.com/Yachiyo-5i/xLyra/compare/v1.1.2...v1.1.3) (2026-08-13)


### Bug Fixes

* 🐛 修复多级代理连接 Codex OAuth 时命名空间工具调用被拒绝的问题 ([02d51a0](https://github.com/Yachiyo-5i/xLyra/commit/02d51a041e80f56514dd7c82d151e31839914efb))
* 🐛 修复站点自定义请求头删除后仍被保留的问题 ([07cc9b2](https://github.com/Yachiyo-5i/xLyra/commit/07cc9b25458772f6c6b6821c355ff7959b3373d5))

## [1.1.2](https://github.com/Yachiyo-5i/xLyra/compare/v1.1.1...v1.1.2) (2026-08-12)


### Bug Fixes

* 🐛 优化模型体验区的附件粘贴和生图参数选择体验 ([f58756b](https://github.com/Yachiyo-5i/xLyra/commit/f58756bc5664e4a657f714f8500e73d93d60b6fb))
* 🐛 修复流式响应在业务输出前无法自动切换路由的问题 ([6e15c32](https://github.com/Yachiyo-5i/xLyra/commit/6e15c3200d489a8ec23b7be8ad5ac880ccbacbf2))

## [1.1.1](https://github.com/Yachiyo-5i/xLyra/compare/v1.1.0...v1.1.1) (2026-08-11)


### Bug Fixes

* 🐛 修复流式响应空输出被误判并确保过载后正常切换的问题 ([4cf4019](https://github.com/Yachiyo-5i/xLyra/commit/4cf4019fd760e783b8f4370fe944fa8c96319c43))
* fail over pre-output response overloads ([add5a77](https://github.com/Yachiyo-5i/xLyra/commit/add5a77e11b4392310413218c68f7017895734e5))
* fail over pre-output response overloads ([d7af1f2](https://github.com/Yachiyo-5i/xLyra/commit/d7af1f2b6ca3cce73356f75e8b0649f49ac6c062))
* preserve pre-output stream failure semantics ([c1816f4](https://github.com/Yachiyo-5i/xLyra/commit/c1816f445b264d7a49126b113f52293c08854288))

## [1.1.0](https://github.com/Yachiyo-5i/xLyra/compare/v1.0.6...v1.1.0) (2026-08-10)


### Features

* ✨ 增强请求日志列表与详情 ([ab152bb](https://github.com/Yachiyo-5i/xLyra/commit/ab152bbe43d5500a01375e1b298034145161343a))
* ✨ 增强请求日志列表与详情 ([d58ac9c](https://github.com/Yachiyo-5i/xLyra/commit/d58ac9cd755c719ece7fdaed996bf7da8296979b))


### Bug Fixes

* 🐛 优化请求日志的计费展示与移动端布局 ([a18832e](https://github.com/Yachiyo-5i/xLyra/commit/a18832eafe03f6fb01100faaab6c53ef6643fb91))
* 🐛 修复 OpenCode 冷门模型无法路由的问题 ([578f65f](https://github.com/Yachiyo-5i/xLyra/commit/578f65f881aca82633e8f9d7ffae18e8d4d2c91a))
* 🐛 修复超长工具调用标识冲突导致的请求失败 ([35735fa](https://github.com/Yachiyo-5i/xLyra/commit/35735fa02b0a1867416a9ef783ea938291310026))

## [1.0.6](https://github.com/Yachiyo-5i/xLyra/compare/v1.0.5...v1.0.6) (2026-08-09)


### Bug Fixes

* 🐛 优化 Playground 模型选择体验 ([3bfbb73](https://github.com/Yachiyo-5i/xLyra/commit/3bfbb7305cf6e22f1dce6453607f8dc19941a152))
* 🐛 修复上游非成功响应被误判为语义失败导致触发错误冷却的问题 ([b2febf3](https://github.com/Yachiyo-5i/xLyra/commit/b2febf3d0006e494151be2d7e18b2b1eb6118e8b))
* 🐛 修复自动备份未清理历史版本导致存储空间占满的问题 ([b413996](https://github.com/Yachiyo-5i/xLyra/commit/b41399666c0688fa22e54100fd0c93c7c9ff21eb))
* **gateway:** classify semantic upstream failures ([7b4f449](https://github.com/Yachiyo-5i/xLyra/commit/7b4f449181c5a186bb500ffd68f4267724c36f98))
* **gateway:** 正确处理 2xx 响应中的语义上游失败 ([bd59404](https://github.com/Yachiyo-5i/xLyra/commit/bd59404e89474cbb5ede860cbd89b4a3aa3c81a3))

## [1.0.5](https://github.com/Yachiyo-5i/xLyra/compare/v1.0.4...v1.0.5) (2026-08-07)


### Bug Fixes

* 🐛 修复跨协议请求因缺少输出长度导致上游调用失败 ([eec7dd1](https://github.com/Yachiyo-5i/xLyra/commit/eec7dd166b61a44dd6eda50f982641457646f16b))

## [1.0.4](https://github.com/Yachiyo-5i/xLyra/compare/v1.0.3...v1.0.4) (2026-08-07)


### Bug Fixes

* 🐛 支持下游密钥可重置总限额并保留累计消耗 ([b1ece74](https://github.com/Yachiyo-5i/xLyra/commit/b1ece74a663993d1ed446c5944fdbd0c431ef18e))

## [1.0.3](https://github.com/Yachiyo-5i/xLyra/compare/v1.0.2...v1.0.3) (2026-08-06)


### Bug Fixes

* 🐛 修复 MiMo TTS 模型无法通过语音合成接口调用的问题 ([c8d3ed8](https://github.com/Yachiyo-5i/xLyra/commit/c8d3ed8de0d134d5fe0b3569be391e0658d354f2))
* 🐛 修复小米 MiMo V2.5 语音合成模型的调用兼容问题 ([4f7aaf1](https://github.com/Yachiyo-5i/xLyra/commit/4f7aaf1639faabdaa11f3ec3d1dc45de724fb9b2))
* 🐛 避免订阅额度耗尽后持续请求上游 ([ed384ec](https://github.com/Yachiyo-5i/xLyra/commit/ed384ec004ad56b45d57e36d9d38da6b5c7de31e))

## [1.0.2](https://github.com/Yachiyo-5i/xLyra/compare/v1.0.1...v1.0.2) (2026-08-05)


### Bug Fixes

* 🐛 Anthropic 类型站点支持余额探测配置与 Apikey 组倍率，新增 Apikey 时明文显示输入内容 ([0ee215c](https://github.com/Yachiyo-5i/xLyra/commit/0ee215c87a73d6e800057bd023ff305e2bda0f3f))
* 🐛 修复 Anthropic 模型缓存用量统计错误及模型映射后缓存失效的问题，并优化请求列表缓存数据展示 ([b4ae4b0](https://github.com/Yachiyo-5i/xLyra/commit/b4ae4b076b0748c43db71f116e8dc125813c47d3))
* 🐛 修复 Codex 等 OAuth 站点模型价格未随标准价格变更实时同步的问题 ([4064a10](https://github.com/Yachiyo-5i/xLyra/commit/4064a10f26523fe86f7939175defe06b99eba67d))

## [1.0.1](https://github.com/Yachiyo-5i/xLyra/compare/v1.0.0...v1.0.1) (2026-08-05)


### Bug Fixes

* 修复 OAuth 账号站点的模型价格未随标准价格变更自动更新的问题 ([542e90e](https://github.com/Yachiyo-5i/xLyra/commit/542e90e5540ef68d5df4dc2d07421a5f89ab87a0))
* 修复下游 responses 协议转发上游任意协议时响应内容可能丢失空格的问题 ([5542358](https://github.com/Yachiyo-5i/xLyra/commit/55423582501bdebb9c6af6fc84dc22e712a47cb1))

## 1.0.0 (2026-08-04)


### Features

* initial public release ([d6ee5c5](https://github.com/Yachiyo-5i/xLyra/commit/d6ee5c5e1b4049f9283b8f3bf2393c52d291851a))
