# 任务查询与按需加载

## 待结算调用

实仓中，拥有全局权限的管理员请求 `GET /api/v1/tasks/{id}` 或 `GET /api/tasks/{id}`，可能收到非空的 `pending_calls` 数组。每项字段如下。

| 字段 | 含义 |
|---|---|
| `attempt`、`stage` | 当前执行序号，阶段为 `plan`、`code` 或 `review` |
| `name`、`provider`、`model` | 登记时的角色、服务商和模型，后续编辑设置不会改写 |
| `fallback` | 为真时表示这次已选择备用模型 |
| `started_at` | 登记时间，UTC RFC 3339，可含小数秒 |
| `estimate_usd` | 单次调用预估美元金额，已计入任务预留。不要再加到支出或预留上 |

同组的角色可以先后结算。已经结算的调用移至 `agent_calls`。字段省略可能表示当前没有登记、权限受限、任务已停止、处于恢复确认或无法核实记录。批量查询、报表和历史不会返回待结算列表。使用上次详情响应的 ETag 轮询，收到 304 时沿用同一用户、同一任务的详情。

## 读取任务

看板用摘要同步任务列表，打开任务详情时单独取回代码差异和日志，打开报表时读取调用记录。需要独立检索任务历史的客户端可直接分页，不必拉取整个看板。

在控制台可直接访问 `#/tasks/<id>`。独立页和快速查看都先检查当前摘要的可见范围，再按任务编号加载详情。切换任务时取消上一个请求，历史和补丁不会带入下一个任务。详情接口的 ETag 和看板状态标识分别校验。

所有请求均支持 `/api/` 和 `/api/v1/` 前缀，使用与[现有 API](api.md)相同的身份验证。管理员、操作员、审批人和观察员都能读取其授权范围内的任务。写入和[执行历史](attempts.md)继续使用各自的权限。

| GET 请求 | 返回内容 |
| --- | --- |
| `/api/state` 或 `/api/state?view=full` | 兼容原有完整响应，包括所有可见任务的公开详情 |
| `/api/state?view=summary` | `view` 为 `summary`。保留看板顶层字段，包括仓库、调度、配额、`actions`、`task_estimates` 和 `inbox_events`。`tasks` 只含摘要，含归档任务 |
| `/api/issues` | 本地 Issue 任务，见[Issue 查询](#issue-查询) |
| `/api/pulls` | 本地关联 PR，按任务计数。见[合并请求查询](#合并请求查询) |
| `/api/tasks` | 服务端筛选、排序的摘要页。返回 `tasks`、`total`、`limit`、`next_cursor` |
| `/api/tasks/{id}` | 单个任务对象，除完整响应中的公开内容外，按权限增加身份、发布进度、重审等详情专用字段。使用服务生成的 16 位小写十六进制 ID。任务不存在或仓库未授权时统一返回 404 |
| `/api/state?view=report` | `view` 为 `report`。只含模式、UTC 日期、今日支出、可用仓库、仓库支出和报表所需任务及调用记录。限定仓库身份的今日支出是授权仓库账本之和 |
| `/api/state?view=usage` | [精简用量快照](api.md#留存用量快照)。保留调用顺序、角色与模型、费用、缓存拆分和授权可见的独立规划 |
| `/api/state?view=token_today` | [今日 Token](api.md#看板今日-token) 仅包含授权仓库的单日汇总，不返回模型、仓库名或调用明细 |
| `/api/state?view=token_month` | [本月用量](api.md#看板本月-token) 按 UTC 月初至当前记账日合计 Token 和费用，不含逐笔调用 |
| `/api/state?view=usage&goal={id}` | [单个目标用量](api.md#单个目标用量)。`id` 使用目标编号，返回 `view` 为 `goal_usage` 的步骤快照 |

请求完整状态时可直接使用 `/api/state`。1.107.0 对状态查询中的空参数段返回 400，包括末尾单独的 `?` 或 `&`。反向代理须完整转发 `view` 和 `goal`，避免丢失目标范围。

摘要每条包含 `id`、`title`、`repo`、`source`、`status`、`archived`、`prioritized`、`attempt`、`max_attempts`、`created_at`、`updated_at`、`next_run`、`pr_number`、`pr_url`、`cost_usd`。可选字段有 `paused`、`labels`、`goal_id`、`depends_on` 和 `issue_number`。审批、复制任务和查看补丁都须先读取最新详情。

`view=report` 中每个任务包含 `id`、`repo`、`source`、`status`、`archived`、`attempt`、`created_at`、`updated_at`、`cost_usd`、`pr_number` 及可选 `agent_calls`。它保留已有的调用记录上限，可能无法完整反推历史账单。调用包含角色、服务商和模型名称，仅在需要核对时读取。标题、描述、标签、链接、日志和补丁都不进入报表响应。

## 本轮执行计划

1.89 起，实仓全局管理员还可以在单次重审排队前查看同一格式的 [`review_retry.plan`](api.md#单次重审)。仅展示当前可确认的审查报价，适用的首次或返修条件沿用原补丁。计划包含复测超时、当前路由、审查角色与主备预留。查看计划不会创建授权或占用预算。

1.47 在单条任务详情增加可选对象 `dispatch_plan`。仅实仓、未限制仓库范围的当前管理员可以读取，且须是当前可解析工作流的未归档排队任务。不会写入任务列表、状态快照、报表或执行历史。省略此对象时可继续显示普通估算。不能据此推断可以启动、重审或发布。

| 字段 | 含义 |
|---|---|
| `repair`、`review_only` | 布尔值，分别表示适用返修条件、只复测并独立审查。两者可同时为真 |
| `context_limit_stage` | 可选的首个确定超限阶段，`plan` 为规划、`code` 为编码、`review` 为审查。只检查现有固定输入。字段省略时，后续的反馈、规划建议和实际变更仍可能超限 |
| `complexity`、`route` | 复杂度为 `simple`、`standard` 或 `complex`。实际使用的规则编号从 1 起，0 为各角色默认配置 |
| `matched_route`、`max_attempt_usd` | 因超出上限改用默认配置时的原规则编号，以及适用的单次上限。无值时省略 |
| `attempt_usd`、`reserved_usd` | 两者相等，预计全组预留美元金额，尚未入账 |
| `waves[]` | 按执行顺序排列。每项含 `stage`（`plan`、`code`、`review`）、该阶段从 1 起的 `wave` 和并行的 `roles[]`。单次重审只含审查组 |
| `test_timeout_seconds` | 适用的测试超时秒数，测试在编码后、审查前。单次重审首先复测 |
| `approval` | `required` 必须人工批准，`conditional` 取决于后续检查 |

角色对象包含 `name`、`provider`、`model`、`timeout_seconds`、`rate_limit_retries`、`retry_delay_seconds` 和 `reserved_usd`。可选的 `fallback` 复用同一格式，省略名称且不嵌套。计算总额时只加一次每个角色的预留，不另加备用部分。重审授权无效、无法采用任何路由、已有发布记录、存储或还原异常、标签无法安全呈现时不提供计划。计划变化会更新详情 ETag。读取不会创建新的模型调用，也不包含提示词、服务地址和凭据。

## 派发条件

从 1.44 起，实仓部署管理员读取单个 `queued` 任务时，`queue_gate` 表示调度器当前最先遇到的条件。未返回该字段时不能推断任务可运行。已移除的仓库和路径范围变化导致内容隐藏的任务可能省略具体诊断。仅限单条详情，其他身份、任务列表及其他状态均不提供。该字段不授予操作权限。

| 值 | 含义 |
|---|---|
| `storage`、`runner`、`restore`、`paused`、`workers` | 存储异常、执行环境未就绪、还原待核对、调度暂停、全局执行名额已满 |
| `github` | 客户端正在等待 GitHub 恢复请求额度。仅在已知有效时间时附带 `github_retry_at`，为 UTC RFC3339 时间，最多 9 位小数 |
| `task_paused`、`identity`、`repo_disabled`、`finishing` | 任务暂停、旧 PR 身份待核对、仓库停用、上轮占用尚未释放 |
| `backoff`、`dependencies`、`files`、`goal` | 尚未到 `next_run`、依赖未完成、活动任务占用同一路径或上下级路径、目标范围需核对 |
| `pr_limit`、`review`、`route` | 今日新 PR 额度已满、重审授权或候选需重新核对、无符合价格上限的路由 |
| `repo_workers`、`repo_budget`、`budget` | 仓库并发已满、仓库可用日预算不足、全局可用日预算不足 |
| `policy`、`role_budget` | 当前策略无法应用或角色配置不满足条件、特定角色的日预算不足 |
| `ready` | 当前派发检查通过。未占用名额，也未执行远程预检 |

重新核实时请使用详情自己的 `If-None-Match`，不能仅根据 `X-State-Tag` 判定。GitHub 等待时间和执行环境可能在任务记录未变时改变。对角色剩余额度的补充提示见下节。

## 排队任务的角色预算

实仓模式下，部署管理员读取单条排队任务详情时，可选字段 `role_budget_slot` 指出本轮预估首先无法足额预留的[角色位置](api.md#今日用量与额度)。它只回答按当前角色日账本能否支付本轮，不承诺调度顺序。调度全局暂停时仍可展示。无受限角色、缺少有效路由、仓库停用、路径已隐藏、发布重放或重审授权过期时省略。列表、摘要、普通账户和委派凭据不提供此字段。字段变化会改变详情的 ETag。

## 分页检索

从 1.9 起，实仓管理员的报表额外返回 `planning_calls`，仅包含[独立目标规划](goal-planning-ui.md)的已结束调用摘要。管理员和全仓委派令牌的报表 ETag 不同。所有客户端在切换身份后都应清除本地缓存。

例如，查询指定仓库中按最近更新排序、尚未归档且已单独暂停的排队任务。

```http
GET /api/v1/tasks?repo=demo%2Fcheckout&status=queued&paused=true&archived=false&sort=updated_at&limit=25
```

不同参数间取交集。未使用的参数直接省略。每个参数只允许一次，使用 URL 编码。未知参数、重复键、空值、无效值或原始查询串超过 4,096 字节均返回 400。

| 参数 | 规则 |
| --- | --- |
| `repo` | 完整仓库名，精确区分大小写。授权范围外的仓库不会产生匹配项 |
| `source` | `manual`、`goal`、`issue`、`ci`、`todo`、`fixme`、`missing_doc`、`duplicate` 或 `missing_test` |
| `status` | `queued`、`running`、`testing`、`reviewing`、`publishing`、`awaiting_approval`、`pr_open`、`merged`、`closed`、`failed` 或 `cancelled` |
| `label` | 单个[本地标签](task-controls.md)，完整匹配，忽略大小写 |
| `q` | 最多 160 字符，忽略大小写的子串匹配，搜索可见标题、ID、仓库、原始来源、标签和 PR 编号。搜索 `#42` 时使用 `%2342`。不搜索描述、文件、补丁或调用记录 |
| `archived`、`paused` | 各自可为 `all`（默认）、`true`、`false`。`paused` 指单项暂停，`paused=false` 也包括已结束任务 |
| `sort` | `created_at`（默认）或 `updated_at`。时间倒序，相同时间按 ID 倒序。调度优先级不改变查询排序 |
| `limit` | 1 至 100 的十进制整数，默认 25 |
| `cursor` | 上次返回的 `next_cursor`，原样带入后续请求。第一页省略 |

`total` 统计授权和筛选后的全部匹配项。空结果含 `tasks: []`。`next_cursor` 为空字符串表示已到末页。服务器只保留当前页及一个用于判断下一页的候选项，计算总数仍需扫描历史。其内存开销不会随任务的补丁或日志大小增加。

游标绑定身份、筛选条件、排序、页大小和当前状态版本。状态变化、服务重启、改动筛选条件或切换账号后，原游标可能返回 409。客户端应丢弃之前拼接的页面，从第一页重新读取，避免错页或重复。持续繁忙时可先查看单页，或缩小筛选范围。服务端不保存长时间冻结的历史快照。

## Issue 查询

`GET /api/v1/issues` 及 `/api/issues` 只读当前卷，按任务计数。只纳入 `source=issue` 且 `issue_number` 为正的可见任务。相同 Issue 的不同任务分别列出。不会请求 GitHub 或推断远端状态。按更新时间和任务 ID 倒序。`repo`、`q`、`archived`、`limit`、`cursor` 与[合并请求查询](#合并请求查询)共用校验。不同之处是默认 `archived=false`，关键词查标题、任务 ID、仓库和带 # 的 Issue 或 PR 编号。游标不能跨接口使用。

`status` 可用 `all`（默认）、`active`（排队和执行阶段）、`approval`（等待审批）、`linked`（已提 PR、已关闭、已合并）、`failed` 或 `cancelled`。返修任务可能在其他分组仍有关联 PR。响应包含 `mode, total, limit, next_cursor, counts, issues`。每行含 `id, repo, title, source, issue_number, status, group, archived, updated_at`，按需附 `paused, issue_guard, pr_number, pr_url, pr_identity`。不含正文、补丁和错误原文。`issue_guard` 沿用[详情定义](api.md#issue-来源)。

## 合并请求查询

`GET /api/v1/pulls?repo=owner%2Frepo&status=attention&archived=all&q=%23314&limit=25` 检索该仓库中需关注且匹配 `#314` 的本地任务，包括已归档记录。请求只读取本地状态。

| 参数 | 范围 |
|---|---|
| repo | 可选，完整仓库名，精确匹配 |
| status | all、tracking、attention、merged、closed，默认 all。见[分组规则](github.md#查找关联的合并请求) |
| archived | all、true、false，默认 all |
| q | 最多 160 个 Unicode 字符，无控制字符。去除两端空白后按子串匹配脱敏标题、任务 ID、仓库、来源、带 # 的 PR 号和 Issue 号，不区分大小写。空白视为无关键词 |
| limit | 1 至 100，默认 25 |
| cursor | 原样传上一页的 next_cursor。返回空串表示结束 |

响应包含 `mode`、`limit`、`total`、`next_cursor`、`counts` 和 `pulls`。每个任务最多一行，同一 PR 关联两项任务时会有两行。`counts` 先应用权限、仓库、归档和搜索条件，返回全部五个分组的条数。`total` 只计所选分组。每行包含 `id, repo, title, source, status, group, archived, pr_number, updated_at`，可能另有 `issue_number, pr_identity, pr_url`。status 保留任务原状态。演示可没有 PR 号或链接。

按更新时间、任务编号依次倒序。翻页时保持登录身份、过滤条件与页大小不变。快照变化、重启或混用任务列表游标会返回 409，此时从第一页重新读取。非法参数返回 400。未授权或受历史路径限制的记录不参与统计。不要在 URL 中输入秘密，代理可能保留查询字符串。

## 缓存和权限

看板摘要 `GET /api/state?view=summary`、调用报告 `GET /api/state?view=report`、用量快照 `GET /api/state?view=usage`（含按目标查询）、Token 趋势 `GET /api/tokens/history` 和相应的 `/api/v1/` 别名支持传输压缩。客户端显式接受 gzip 且未优先指定 identity 时，达到 16 KiB 的 JSON 会带 `Content-Encoding: gzip`。服务端先按当前权限筛选、脱敏，再压缩。浏览器自动解压，命令行可使用 `curl --compressed`。

保留 `Vary: Accept-Encoding`。参与压缩协商和直接返回原文的请求使用不同的 `ETag`，包括不足 16 KiB 的响应。对同一协商方式下的未变更数据，返回 304 时不重新生成正文。完整状态、任务列表和任务详情不经过该压缩路径。

- 读取报告、用量快照与长期趋势时，服务端在选取数据和检查 `ETag` 前，用同一把锁复核当前凭据。已撤销的凭据不能命中 304。管理员和全局查看者的实仓报告分别验证，即使两者的 `X-State-Tag` 一致。单个目标用量还按目标编号分别验证，仓库授权撤销后不能沿用旧快照。
- 每个成功响应包含 `ETag` 和 `X-State-Tag`。按当前账号和完整请求路径在内存中保留结果，重查时把原 `ETag` 原样放进 `If-None-Match`。304 没有正文，仍携带这两个响应头。反向代理应透传这些头并遵守 `Cache-Control: no-store`。
- `X-State-Tag` 与同一身份的 `/api/events` 状态通知一致，用来判断摘要和详情是否属于同一代状态。不同视图使用不同的 `ETag`。任务详情内容未变时，其他任务的变更可使详情返回 304 和新的 `X-State-Tag`。单凭 `updated_at` 不能可靠发现标签或调用记录变化。
- 切换账号、退出或令牌失效时清除内存缓存。详情的状态代号与摘要不一致时先重新同步。导致审批的操作必须携带实际审阅详情中的 `approval_id`。
- 服务端先过滤仓库权限。检索标题和标签时仅匹配按[当前路径策略](path-policy.md)脱敏后的可见文本，查看旧任务详情也遵守相同规则。路径来源记录、重试签名、待发布私有记录和令牌注册表不会进入任务查询结果。

## 本地验证

```sh
go test ./internal/pilot ./internal/web -run '^TestTask(View|Query)' -count=1
go test ./internal/pilot -run '^$' -bench '^BenchmarkTaskViews$' -benchmem
```

基准使用 1,000 条归档任务，每条含约 7 KiB 补丁、1 KiB 说明、日志和 8 条调用。`response-B` 表示单次返回的 JSON 字节数，不含传输开销。可比较完整响应、摘要、摘要 304、报表、25 项分页和单条详情。
