# HTTP 接口参考

控制面调用外部 Agent 时使用 [SDK 网关协议](providers.md#自建-sdk-网关协议)中的 `GET /models` 和 `POST /runs`。这两个路径属于网关，使用独立的 Bearer 令牌。浏览器沿用已有服务商目录和配置检查接口。

`agent_sdk` 的模型字段可保存[固定别名](providers.md#固定云端-agent)。目录与任务请求采用同一完整标识。HTTP 412 与严格未执行拒绝体代表绑定不匹配，控制面停止自动重试。普通 4xx 的严格拒绝在凭据轮换后停止本轮，408、429 仍按临时故障处理。带实际用量的失败和不完整回执分别按已计费、需核账处理。新增网关部署命令 `server.py --resolve NAME` 只输出所指定的已配置标识。

SDK 目录可以在 `data[]` 上声明[输出上限](providers.md#别名输出上限)。同名条目上限有冲突、类型或范围不合法时，丢弃该目录。网关收到超限请求时返回 422 和严格的未执行拒绝体。网关忙时也优先检查绑定和限额。

自带网关对已确认的截断、内容拒绝和要求续写的结果返回 `failed` 与核实后的用量，不提交下一轮。用量冲突、计数类型错误或字段重复时返回 HTTP 502 和 `unknown`，交由控制面核账。`server.py --check` 仅在部署端检查，不新增 HTTP 管理接口。

1.107.0 的自带网关在 `POST /runs` 返回 `completed` 前按最终编码长度检查 [256 KiB 响应上限](providers.md#生成结果超过响应上限)。恰好达到上限的结果照常返回。超出后返回 HTTP 200、`status=failed` 与原始已校验的 `usage`，不含 `output`。该回执表明请求已经执行，不能按未执行拒绝处理。

`usage` 保持原有字段。自带网关把[已核实的兼容缓存命中](providers.md#sdk-缓存计量)计入 `cache_read_tokens`，命中量已包含在 `input_tokens` 中。若两个缓存计数都未提供，响应省略拆分。任一有效计数为零时仍保留拆分。

`POST /runs` 的 HTTP 502 响应在 `status=unknown` 时允许携带[已校验的用量](providers.md#云端-agent-sdk)。控制面只将计数用于结算。不得从中取得补丁、审批或规划步骤。直连生成请求的[部分计量](call-recovery.md#非-200-响应报告用量)也会阻止自动重发。任务记录的 `estimated` 表示计量是否含估算，独立于调用的成功或失败。

批量提交遇到响应丢失且仓库已停用时，可将冻结的原请求（含 `idempotency_key` 和 `preview_id`）发给 `POST /api/tasks/bulk/preview`。同一身份且仍在访问范围内的匹配回执返回 `replayed: true` 和原 `batch_id`。缺少回执时可能得到新预览。不能据此推断提交从未到达，请先核对任务与审计记录。该预览接口不会创建任务。

实仓的 `POST /api/v1/workflows/preview` 顶层返回 `budget_at`（服务端 UTC 试算时间）和 `budget_day`（实际记账日）。四种执行阶段可以各自返回 `budget_gate`。仓库有效额度不足时为 `repo_budget`，否则全局不足时为 `budget`。该值可以与 `role_budget_slot` 同时出现。已触发固定上限的阶段不重复给出临时判断。返回空值不表示一定有空闲执行器或发布名额。

实仓的 `POST /api/v1/workflows/preview` 与短路径在 `first`、`repair`、`review_first` 和 `review_repair` 中可返回 `role_budget_slot`。值为 `main`、`planner`、`repair`、`reviewer` 或 `specialist:1` 至 `specialist:6`。它表示当前账本下首个每日额度暂不足的角色。固定上限拦截时优先展示原有原因。该字段缺省不能证明可以派发。

设置变更失败后，可调用 `GET /api/v1/settings` 核对 `runtime.storage_fault`。即使 `revision` 仍与提交前相同，存储也可能已故障。应保留未保存输入、停止写入并通知管理员。恢复后重新读取当前设置并执行新的影响预览，勿重放旧授权。

1.68 保留 `POST /api/workflows/preview` 的响应结构。`require_approval` 表示常规执行的审批要求。`review_first` 和 `review_repair` 为单次重审，成功后仍需人工批准才能发布或更新草稿 PR。

1.100.1 为管理员 `GET /api/schedules` 和 `GET /api/v1/schedules` 增加顶层 `quota_day`（UTC 记账日，`YYYY-MM-DD`）和 `remaining`（共享剩余任务数，非负整数）。例如 `{"quota_day":"2027-01-01","remaining":0}` 表示该记账日已满。计划的 `effective_limit` 和 `next_group.effective_limit` 仍为单次上限，0 表示无单次限制。满额跳过与没有新候选都可返回 `last_status="ok"`、`last_added=0`，详见[每日任务名额](schedules.md#每日任务名额)。

管理员读取上述计划列表时，`schedules[]` 可以包含 `last_added_known: true`。在 `last_status` 为 `running` 或 `interrupted` 时，只有带此标记且包含有效 `last_added` 才表示已核实的入队数。旧记录缺少标记时请显示「新增数未核实」。其他已结束状态保留原计数语义，合并项不重复计数。详见[中断后的新增数](schedules.md#中断后的新增数)。

1.66 在管理员 `GET /api/schedules` 和 `GET /api/v1/schedules` 中为每个计划增加可选的 `next_group`。只有下次预计与其他计划合并时才返回。`plans` 是参与数，包含当前计划。`effective_limit` 为该次合并后的共同上限，0 表示无额外单次上限。计划本身的 `effective_limit` 仍只合并全局和本计划的限制。预测不会更新 `revision`。 服务器时间回拨时，`next_run` 跳过同一仓库、分支和来源已有领取记录的分钟。

1.65 的长期目标页在 `remaining` 为 0 时仍可调用 `POST /api/goals/plan/lookup` 读取已保存的成功结果。该操作只查找现有记录，不要求剩余任务名额。管理员身份、输入匹配和仓库范围检查不变。 索引被清理后，可在找回请求中提供原来的 `context_paths`。原输入、仓库范围与当前许可仍须匹配。估价与生成继续要求当前索引中有对应文件。

1.64 沿用任务详情与扫描接口。返回任务列表使用当前页面中的筛选状态，详情链接仍只带任务编号。浏览器恢复筛选不代表取得扫描授权，提交时服务端仍会检查可用范围。

1.63 沿用现有 HTTP 接口。演示首次启动后，使用脚本打印的 Dashboard 地址访问 `/readyz`。宿主机选择动态端口时，容器重新创建后请先查询端口映射。

1.62 的任务、批量及工作流报价保持原字段。命中的规则或默认组因浮点舍入略高而按等额通过时，`attempt_usd` 等于 `max_attempt_usd`。旧批次回执不会重新计算。 对受影响的已排队重审，重启后任务回到 `failed`，原补丁仍保留。重新读取任务详情中的 `review_retry`，向用户展示最新费用并获得确认后再提交。旧确认值会失效。

## 预算与仓库开关校验

`POST /api/config/validate` 对无效的预算数字返回 400。`POST /api/settings` 和工作流试算拒绝将 `null` 或转换为 0 的非零数作为上限。提交金额请使用 JSON 数字。角色 `attempt_usd`、`daily_usd`，仓库 `daily_usd` 和路由 `max_attempt_usd` 的零值规则见[配置说明](configuration.md#预算金额)。

1.100.2 将相同的数字检查用于模型单价。路由匹配字段、主选与审查目标、角色及路由目标中的模型和服务商、子角色的 `when` 都拒绝显式 `null`。配置校验返回 400，在线保存拒绝不合法的修改并保留当前版本。详见[路由字段含义](model-routes.md#配置规则)。

`values.disabled_repos` 可填空数组来启用全部仓库，不接受 `null`。当前没有停用仓库时重复提交空数组不会生成新版本。若没有其他实际改动，设置影响预览不会列出待撤销的重审授权，执行历史对比也不会把等效列表列为差异。


## 子 Agent 的适用仓库

可在 `values.agents.specialists[]` 提交 `"repositories":["demo/checkout"]`。省略时匹配所有仓库。数组接受 1 至 256 个已部署仓库的精确名称，禁止空值、空数组、通配符和大小写重复。固定角色、备用模型和模型路由目标不能设置此字段。保存时仍须提交完整的 `agents`。此字段仅筛选执行角色，不改变用户访问范围。

`POST /api/v1/workflows/preview` 以顶层 `repo`、`source` 及首次或返修条件筛选批次和预留。模板按仓库应用时会将所选仓库写入子角色的 `repositories` 数组。试算、任务分配、目标首轮和单次重审复用相同的角色条件。详见[操作示例](orchestration.md#按仓库选择角色)。


## 子 Agent 的任务来源

管理员向 `POST /api/v1/settings` 或 `POST /api/v1/workflows/preview` 提交最新 `revision` 和完整的 `values.agents`。在每个自定义角色里可指定 `"sources":["issue","ci"]`。取值与约束见[来源条件](orchestration.md#按来源选择角色)。内置角色不接受该字段。角色停用时仍要通过校验。

试算请求的顶层 `repo` 与 `source` 指定测试场景。使用[限定模板](workflow-templates.md#限定仓库和来源)时，`template_scope` 接受 `repo`、`source`、`repo_source`，分别限定仓库、任务来源或两者的交集。成功响应原样返回范围，添加或启用的子角色具有相符的 `repositories` 和 `sources`，未限定的字段省略。固定角色保持不变。

省略 `template_scope` 使用原全局行为，响应也省略该字段。显式空字符串、`null`、其他枚举和错误类型返回 400。限定范围时缺少模板、仓库或来源无效、已有角色范围不符或修订过期返回 409。

响应的 `agents` 是全量候选草稿，`first`、`repair` 和实仓的 `review_first`、`review_repair` 仅返回适用角色的执行批次和报价。试算不会写入配置。保存设置时提交候选 `agents` 和其他差量，不要把 `template_scope` 写入设置。


## 领取设置差异

在 `GET /api/v1/attempts?id=任务编号` 和同名短路径中，`settings_snapshot.state` 为 `retained` 时，可同级返回 `settings_comparison`。下面这条记录显示两个设置项有差异。

```json
{"settings_snapshot":{"version":0,"state":"retained"},"settings_comparison":{"current_version":2,"changed_fields":["agents","workers"]}}
```

`current_version` 是读取时的在线设置版本号。`changed_fields` 按字段名升序列出全局在线设置差异，嵌套项只列顶层字段。数组为空表示配置内容一致。对象缺失时不能推断一致。仅全范围管理员可见，沿用原有仓库、路径和内容隐藏规则。

## 任务领取时的设置

`GET /api/v1/attempts?id=任务编号` 和 `GET /api/attempts?id=任务编号` 的执行记录可包含 `settings_snapshot`。对象含数值 `version` 和枚举 `state`，取值为 `current`、`retained` 或 `unavailable`。版本 0 是有效值，字段缺失时不要推断当前设置。

只对通过权限核对的全范围管理员返回该字段。响应中不返回存储用的 `settings_at_claim`、指纹或配置正文。版本号不得当作回滚 ID。受限凭据和非管理员沿用原有视图。

## 预览设置变更的影响

管理员向 `POST /api/v1/settings/impact` 或 `POST /api/settings/impact` 提交与保存相同的 `revision` 和以下三种内容之一。

- 修改字段时提交非空的 `values` 对象。
- 恢复部署默认值时提交 `reset: true`。
- 恢复历史版本时提交 `rollback`，其值为目标版本 ID。

返回 `revision`、非负整数 `queued_reviews` 和 64 位小写十六进制 `review_guard`。已限定仓库的子角色改变仓库集合、改名或移除时，还返回 `role_scope_changes`，表示受影响的原角色数量。仅调整列表顺序不计入。预览不撤销授权，不保存设置，不写操作审计。预览时传非空 `review_guard` 或 `confirm_role_scopes: true` 返回 400。

用户确认后，在相同请求中加入原样的 `review_guard`，提交到 `POST /api/v1/settings` 或 `POST /api/settings`。当 `queued_reviews` 或 `role_scope_changes` 大于零时必须携带凭据。后者大于零还须明确提交 `"confirm_role_scopes":true`。同样适用于重置和回滚。没有这两类影响时兼容未提供凭据的旧客户端。只要提供就会核对。漏确认、版本变化、预期操作或重审授权不一致均返回 409。请重新读取并预览，勿自动重放确认。

预览和实际提交的请求体分别限制为 512 KiB。保存时需要为 `review_guard` 留出空间。超限返回 413，可移除多余的空格或缩小本次提交的字段范围后重新预览。预览不会写入访问审计，实际保存即使因冲突失败也可能记录操作尝试。

## 直接扫描的范围核对

`POST /api/v1/scan` 和 `POST /api/scan` 接受可选的 `expected_scope`。它约束当前扫描，不授予额外权限。指定单仓或单来源时，列表只放那一项。省略某一项或给空字符串表示全部，此时把确认时启用的对应完整列表放在 `expected_scope` 中。示例为只扫描一个仓库的所有已启用来源。

```json
{
  "repo": "team/checkout",
  "source": "",
  "expected_scope": {
    "repositories": ["team/checkout"],
    "sources": ["issue", "todo"]
  }
}
```

两个列表都是必填的非空字符串数组，不能有空白项和重复项，顺序不限。格式无效返回 400，缺少操作权限返回 403。范围不一致时返回 409、`code=conflict` 和响应头 `X-Scan-Scope: changed`，尚未读取仓库或新增任务。其他 409 可能已处理部分候选，需先查看队列和扫描结果，勿自动重放。

省略整个 `expected_scope` 的旧客户端仍按服务器当时启用的仓库和来源执行。演示页面沿用原请求。如果客户端主动约束演示扫描，来源只列本地文件扫描器。预览和按候选入队仍使用原契约。

1.57 的任务执行计划使用原有字段标记确定超限的最早阶段。计算时会考虑尚未执行的规划角色至少需要提供的非空建议及标记开销。执行计划和任务历史不会返回规划建议原文。

`POST /api/settings` 和 `POST /api/workflows/preview` 接受 `agents.specialists[].advice_from`。省略表示全部已完成的规划批次，`[]` 表示不接收，非空数组按角色名选择。使用完整的 `agents` 对象更新，删除字段即可恢复默认。[选择限制](orchestration.md#选择规划建议)也适用于部署配置和历史回滚。

工作流试算各阶段与管理员任务详情的 `dispatch_plan` 中，`waves[].roles[].advice_from` 返回本轮预计直接传入的来源名称，按执行批次和配置顺序排列。第一批和单次重审返回 `[]`。备用模型沿用所属角色的输入。此数组是试算结果，不能据此反推用户选择的接收模式。

1.56 没有新增 HTTP 写接口。部署工具在离线容器中使用 `forgepilot -check -config <文件> -settings-base <原指纹>`。只有确认配置指纹变化时才输出单行 `FORGEPILOT_SETTINGS_BASE_CHANGED_V1`。空输出、运行失败或其他输出均不能作为丢弃旧覆盖的依据。

1.55 的 HTTP 接口与权限不变，页面不会调用 Docker。管理员可在 `GET /api/v1/settings` 的 `runtime.version` 中核对控制服务版本。执行器需另查实际容器镜像与就绪状态。

从 1.55 起可单独运行 `forgepilot -version` 和 `forgepilot-runner -version`。这两条命令使用与设置页面相同的版本号，不依赖 HTTP 服务。

1.52 的 `POST /api/v1/tasks`、批量预览和创建共用输入校验。标题去掉首尾空格后须为 1–160 个 Unicode 码点，拒绝换行和控制字符。描述最多 4000 个码点，允许制表和换行。手动任务引用排除路径时，单项和批量写入均返回 409。批量预览在对应行提示错误。详细执行计划中的 [context_limit_stage](task-queries.md#本轮执行计划) 仅供有权限的管理员读取。

1.51 保留任务操作和执行历史的原有字段。停机前完成的测试失败或审查结果按正常规则返回 `retry` 或 `failed`，达到停止条件的任务不会因重启自动再次调用编码模型。对重审前确定限流且复核通过的候选，重新读取详情和报价后确认，带旧报价版本的请求返回 409。

1.50 为实仓任务的 `agent_calls[]` 和模型调用日志事件增加可选的 `review_rejected: true`。单任务、执行历史和报告中，同一调用的 `stage` 为 `review`，`status` 为 `ok`。表示请求正常完成，审查要求修改。任务能否发布仍取决于任务状态、审批和发布校验。旧记录、受限内容和未明确退回的调用省略该字段，缺少字段不能用来推断审查通过。

1.49 在 `GET /api/v1/tasks/{id}` 和同名短路径中增加可选的 [`pending_calls`](task-queries.md#待结算调用)。它只描述当前执行轮次的未结算登记。计算支出仍使用已结算的 `agent_calls` 和账本。没有新增写入接口。

1.48 的 `#/tasks/<id>` 是[浏览器内的任务页面](navigation.md#打开任务详情页)。程序读取数据应使用 `GET /api/v1/tasks/{id}`。页面不会将凭据附加到复制的链接。未登录需要认证，登录后的仓库授权和写入校验继续生效。

1.47 为 `GET /api/v1/tasks/{id}` 和同名短路径增加[本轮执行计划](task-queries.md#本轮执行计划)。实仓管理员可核对有效的模型路由、角色分组和费用。其他身份以及不适用的任务省略 `dispatch_plan`。没有新增写入接口。

1.46 继续沿用现有 API 和格式。模型适配器收到同时报告错误和结果的成功响应时，任务调用记录为 `failed`，费用按可核实的用量或已有保守估算结算。独立目标拆解不能取得该次失败请求的步骤。状态和日志不包含服务商的错误正文。参见[处理方法](call-recovery.md#模型响应含有冲突字段)。

1.44 为实仓部署管理员的 `GET /api/v1/tasks/{id}` 与 `GET /api/tasks/{id}` 增加可选的 `queue_gate` 和 `github_retry_at`。它们只出现在排队任务详情。看板版本未变化时，详情 ETag 仍可能变化。参见[派发条件](task-queries.md#派发条件)。

1.42 保留现有请求格式。每日新 PR 额度在审查期间耗尽时，实仓任务可从 `reviewing` 进入 `awaiting_approval`。按当前详情提供的 `approval_id` 调用 `POST /api/v1/decide`。批准后任务进入 `queued`，不保证立即发布。只有首次创建且未预留的任务才等待新 PR 名额。参阅[新 PR 名额与审批](task-controls.md#新-pr-名额与审批)。

1.41 沿用管理员接口。向 `POST /api/v1/settings` 的 `values.workflow` 或 `values.repo_policies[]` 提交布尔字段 `manual_unexplained_ci`。须携带最新 `revision` 并完整提交受影响的对象或列表。省略即关闭该层要求。GET 读取时 false 可省略。配置类型不符或版本过旧返回 409。可先通过 `POST /api/v1/workflows/preview` 查看 `policy.manual_unexplained_ci` 和优先适用的 `policy.manual_ci`。命中策略时，PR 同步请求本身可成功，任务为 `failed`，从任务详情读取停止原因。

1.40 无 HTTP 接口变更。接入向导切换构建方式不触发请求。状态核对和恢复建议仅在部署主机的命令行提供，见[首次启动诊断](deployment.md#首次启动失败后检查服务)。

1.39 的 `GET /api/v1/goals` 在 `goals[].steps[]` 增加三个只读字段。编号从 1 起，指向同一目标的原始步骤顺序。详见[依赖说明](goals.md#查看依赖和受阻原因)。

| 字段 | 类型 | 含义 |
|---|---|---|
| `completed` | 布尔 | 始终返回。正式任务已合并或演示草稿已就绪。目标层的同名字段仍为已完成数量 |
| `waiting_on` | 整数数组 | 排队步骤未完成的直接前置编号，包括已经受阻的队列项。空时省略 |
| `blocked_by` | 整数数组 | 导致阻塞的失败、取消或关闭步骤，包括本步已进入这些状态的情况。递归汇总，升序去重，空时省略 |

例如 `{"waiting":false,"blocked":true,"waiting_on":[2,3],"blocked_by":[1]}` 表示步骤 2、3 均未完成，根因是更上游的步骤 1。原来的等待和受阻计数仍互斥。任务摘要的 `depends_on` 仍使用任务 ID。

1.38 保持 `GET /api/v1/state?view=summary` 的字段和条件请求不变。服务在同一状态快照上完成授权和路径筛选，随后处理本次响应的文本脱敏。一个响应不会混入随后更新的标题、标签或 PR。导航的折叠和查找没有写操作。

看板摘要、`GET /api/state?view=report`、`GET /api/state?view=usage`、`GET /api/tokens/history` 及相应的 `/api/v1/` 别名可按 `Accept-Encoding` 使用 gzip。响应包含 `Vary: Accept-Encoding`。压缩协商使用独立的 `ETag`，`X-State-Tag` 仍标识同一权限范围内的状态。报表、用量和趋势端点在读取快照和判断 304 前再次核对身份与授权，凭据已撤销或过期返回 401。详情见[缓存和权限](task-queries.md#缓存和权限)。

1.37 保持路由与响应字段兼容。原 PR 核对通过后，当前任务的 `files` 反映已知发布路径，未发布的返修详情按执行历史授权访问。任务和日志接口会过滤不可证明路径权限的旧文本，检索总数相应变化。预构建镜像选择仅由 Linux 维护命令控制，无远程部署 API。

基础 URL 默认为 `http://127.0.0.1:8080`。所有接口返回 X-Request-ID。令牌通过 Authorization 请求头提交。除健康检查、账户激活和登录外，只有未启用认证的本机演示免登录。鉴权和权限矩阵见 [访问控制](access.md)，委派令牌使用同一 Bearer 格式。控制台和静态资源位于根路径。

## HTTP API

1.20 的 Agent 配置沿用 `agents`，支持 `rate_limit_retries` 和 `retry_delay_seconds`，范围见[角色设置](agents.md#角色限流重试)。`POST /api/workflows/preview` 在 first 和 repair 的 `waves[].roles[]` 与备用路线返回实际 `timeout_seconds`、`rate_limit_retries` 和 `retry_delay_seconds`。未启用时后两项为 0。超时是主调用的总时限，备用调用另计，均受任务剩余时限限制。

任务详情的 `agent_calls[]` 与运行日志的 call 事件可含实际重发次数 `rate_limit_retries`，没有发生时通常省略。服务商汇总在每项 `usage.rate_limit_retries` 及 `unassigned.rate_limit_retries` 中返回留存的实际重试总次数。密钥轮换次数另计。

任务详情 `GET /api/tasks/{id}` 可返回 `pr_identity`。值 `legacy` 表示仍须人工核对原目标，`verified` 表示已有数字 ID 记录。字段省略时不能推断身份已核实。两个身份接口都读取当前 PR，确认只更新本地数据，合并状态可能影响任务依赖。确认版本随重启、配置或目标变更失效。详见[核对旧 PR](github.md#核对旧-pr)。

表中所有 /api/ 路径都可替换为 /api/v1/。两种地址共用鉴权、审计、限流与状态，响应携带 X-API-Version 头，当前值为 1。JSON 错误示例为 `{"error":"请求格式有误","code":"bad_request","request_id":"…"}`，其中 request_id 与服务端生成的 X-Request-ID 一致。JSON 须为单个 UTF-8 对象，嵌套不超过 32 层，不接受同一对象中重复或仅大小写不同的字段。413 表示请求过大。

启用令牌时，同一直接连接地址一分钟内认证失败达到 20 次会暂时被拒绝。已授权身份每分钟最多 120 次 POST，业务校验失败也计数。限流返回 429 和 Retry-After 秒数。窗口从首个计数开始，重启清空。服务不采信转发地址，多人共用反向代理时共用认证失败限额，建议代理侧也按客户端限流。

`GET /healthz` 返回进程存活状态。`GET /readyz` 返回调度就绪状态，遇到状态存储故障、独立执行器失联或本机 Docker 未就绪时返回 503。1.27 起 Docker 检查包含 CPU 配额与测试镜像。`-doctor` 仅在部署端执行。人为暂停仍算就绪。除下表的激活和登录外，业务接口在设置令牌后要求 `Authorization: Bearer <token>`。POST 必须带 `Content-Type: application/json`，请求体通常最多 128 KiB。登录、激活为 4 KiB，设置保存、部署配置校验、提示词和工作流试算为 512 KiB。常规变更成功返回带 `message` 的 JSON，目标和令牌创建返回独立结果，错误返回 `error` 和非 2xx 状态。

| 请求 | 请求体或结果 |
|---|---|
| POST /api/tasks/{id}/identity/preview | 仅部署管理员。传 `{}`，只读核对旧 PR，返回 repo、pr_number、branch、base、head、state、repo_id、pr_id、revision。两个数字 ID 均为十进制字符串。state 为 open、closed 或 merged |
| POST /api/tasks/{id}/identity | 仅部署管理员。传 `{"revision":"预览返回的64位摘要","confirmed":true}`。再次读取 GitHub，校验通过后保存并审计。返回 message。未核对、记录变化或已绑定返回 409，委派身份返回 403 |
| GET /api/logs | 管理员和操作员。按 repo、task、agent、kind、q 过滤，使用 limit 和 cursor 翻页。返回 events、total、limit、next_cursor，支持 ETag，游标失效返回 409。[完整参数](execution-logs.md) |
| GET /api/state | 模式、已启用仓库、并发、UTC 配额、任务、日志、补丁、各任务可用操作和最近扫描 |
| POST /api/goals/plan/preview | 仅管理员。传 repo、title、description。1.103.0 只读返回 revision、receipt_window、provider、model、estimate_usd 和 remaining。可选 context_paths 为 1–8 个不同的当前索引路径。附带时额外返回按 UTF-8 字节排序的 context_paths、indexed_at、truncated 和 prompt_bytes。预算不足返回 409，1.108.0区分[固定上限与剩余额度](goal-planning-ui.md#规划预算上限)，不返回余额。详见[规划调用](goal-planning-ui.md) |
| POST /api/goals/plan | 仅管理员。携带预览输入、revision、confirm 为 true 和 idempotency_key。包含 context_paths 时还要传 context_confirmed 为 true。选择变化、权限收紧或报价失效时请求被拒绝。可能产生费用，返回 steps、provider、model、cost_usd、estimated、remaining 及 replayed，不创建任务 |
| POST /api/goals/plan/lookup | 仅管理员。使用完全相同的预览输入查找近期最近一条成功草稿，响应同上。无匹配时返回 404，不调用模型 |
| POST /api/goals/plan/replay | 1.103.0 起，仅管理员。原预览输入加 idempotency_key，精确找回原请求。仅返回仍可读取的成功草稿，replayed 为 true。无匹配时返回 404，不改查其他请求，不调用模型 |
| GET /api/goals/plan/history | 仅管理员。返回 plans 数组，包含 repo、estimate_usd、estimated、call 和可选 [rejection](#规划拒绝原因)，不返回输入、草稿或幂等键 |
| GET /api/state?view=summary | [看板摘要](task-queries.md)，不返回任务原文、差异、审批凭据、调用明细与运行日志 |
| GET /api/state?view=token_today | [看板今日 Token](#看板今日-token)，仅返回当前身份可见的 UTC 当日合计 |
| GET /api/state?view=token_month | [看板本月 Token](#看板本月-token)，包含本月已记录的用量和费用 |
| GET /api/state?view=report | 运行报告的只读快照，按授权仓库返回 `tasks[].agent_calls`。仅未限制仓库的实仓管理员可读 `planning_calls[].call`。独立规划已占满 64 个保留位置时，这些管理员可见 `planning_at_cap: true`，运行中的回执仍不返回。读取 `usage.prompt_tokens` 和 `usage.completion_tokens`，可选的 `cache_read_tokens`、`cache_write_tokens` 已含在输入中 |
| GET /api/state?view=usage | [Token 用量](reports.md#token-用量)与[费用分析](reports.md#费用分析)的[留存用量快照](#留存用量快照)，返回已授权的调用、标签和今日账本 |
| GET /api/state?view=usage&goal={id} | [单个目标用量](#单个目标用量)，按计划顺序返回各步骤的累计费用和留存调用 |
| GET /api/tokens/history | [Token 长期趋势](#token-长期趋势)，返回授权仓库最近 366 天内的每日用量、费用和覆盖情况 |
| GET /api/issues | [本地 Issue 关联任务](task-queries.md#issue-查询)，支持 repo、status、q、archived、limit、cursor。默认不含归档，只读 |
| GET /api/pulls | [关联 PR 分页与统计](task-queries.md#合并请求查询)，支持 repo、status、q、archived、limit、cursor。读取本地记录，不请求 GitHub |
| GET /api/tasks | [分页查询](task-queries.md)，支持 repo、source、status、q、label、archived、paused、sort、limit 和 cursor。快照变化返回 409 |
| GET /api/tasks/{id} | 读取单项任务的公开详情，保留当前仓库与路径过滤。无权访问的仓库和不存在的任务均返回 404。可见的未完成发布可含 `publication_stage`，不返回私有进度或回执 |
| GET /api/events | 受保护的 SSE 变更提醒。仅包含快照标识，使用下方的刷新规则 |
| GET /api/attempts?id=任务ID | 管理员和操作员按需查阅[执行历史](attempts.md)，返回 attempts 倒序数组，每轮可含已结算的 `agent_calls`，仅有汇总时可标记 `calls_incomplete`。管理员可额外核对 [`settings_snapshot`](#任务领取时的设置)。已留存的版本可带 [`settings_comparison`](#领取设置差异)。 |
| GET /api/inbox | 当前登录身份的订阅和已读偏好，返回 muted 与 read 数组。事件引用由 state.inbox_events 提供 |
| POST /api/inbox | `{"action":"read","ids":["事件ID"]}` 或 unread，`{"action":"mute","kind":"pr_open"}` 或 unmute，`{"action":"reset"}` 恢复默认。仅操作本人偏好 |
| POST /api/agents/prompts/preview | 仅管理员。提交 revision 与 values 草稿，可传 repo 核对仓库策略，返回选中的 repo 和 roles 中各角色的 name、stage、enabled、prompt_template、prompt 和 bytes。无模型调用和写入。[模板与限制](prompt-templates.md) |
| GET /api/settings | 有效设置、部署默认值、revision、覆盖字段、变更历史和运行状态 |
| GET /api/workflows/templates | 管理员读取内置 templates 列表与可试算的来源 sources |
| POST /api/workflows/preview | 管理员提交 `{"revision":"当前版本","template":"tests","repo":"demo/checkout","source":"manual","values":{}}`。返回 agents、changes、warnings、first、repair、实仓的 review_first 和 review_repair、route、test、require_approval 和 policy（所选仓库的生效限制与模板 ID）。template 留空检查当前草稿，不修改设置。见[模板和试算](workflow-templates.md) |
| POST /api/settings/impact | 管理员[预览设置变更的影响](#预览设置变更的影响)，请求与保存相同，返回 `revision`、`queued_reviews` 和 `review_guard`。 |
| POST /api/settings | `{"revision":"当前版本","values":{"workers":3}}` 或 `{"revision":"当前版本","reset":true}`。有排队授权受影响时须加上预览的 `review_guard`。 |
| GET /api/providers | 仅管理员。本地汇总 mode、message、providers、unassigned，演示返回空数组。见[字段和检查规则](#服务商检查) |
| POST /api/providers/check | 仅管理员。提交 `{"provider":"default"}` 或已部署的服务商 ID。只请求该服务商的目录，返回对应服务商的单项汇总 |
| POST /api/diagnostics | `{}` 返回 checks 数组，实仓会查询分支与模型目录 |
| POST /api/models | `{"provider":""}` 查询默认目录，也可填部署服务商 ID。管理员可用。返回 `models` 数组。SDK 目录可附带 `output_limits`，如 `{"models":["writer"],"output_limits":{"writer":8192}}`。键与返回的完整别名一致，没有可见限额时省略。演示不对外连接 |
| POST /api/config/validate | 实仓 config.json 对象，只验证配置，不写入 |
| POST /api/scan/preview | [单仓预览](#单仓扫描预览)，必填 `repo`，可选 `source`，不创建任务 |
| POST /api/scan/selected | [按预览选择入队](#按预览选择入队)，管理员或操作员 |
| POST /api/scan | `{}` 扫描全部已启用来源，或 `{"source":"issue","repo":"owner/name"}` 指定来源和仓库，两个字段均可选。已确认范围的客户端应提交 [`expected_scope`](#直接扫描的范围核对)。 |
| POST /api/tasks | `{"repo":"demo/checkout","title":"修正收据","description":"验收条件"}`。取消后仍有费用、PR 或待结算记录的任务继续去重，重复请求返回 409，见[取消与重试](task-controls.md) |
| POST /api/tasks/bulk/preview | `{"items":[{"repo":"demo/checkout","title":"补充退款测试","priority":true,"labels":["QA"]}]}`，返回逐行查重、每日余量、首轮费用和 preview_id。提交前检查 ready 是否为 true |
| POST /api/tasks/bulk | 提交同一 items、必填随机 idempotency_key 和可选 preview_id。跨仓库整批入队，最多 100 行。默认阻止重复，可显式传 skip_duplicates。最近 256 个成功批次支持幂等核对，详见[批量创建](bulk-tasks.md) |
| POST /api/pause | `{"paused":true}` 暂停，传 false 恢复。需要还原核对时禁止恢复 |
| GET /api/restore-review | 仅部署管理员。[读取还原记录](#实仓还原核对)和当前确认编号 |
| POST /api/restore-review | 仅部署管理员。提交当前编号与三项核对结果，成功后仍需单独恢复调度 |
| GET /api/schedules | 管理员列出 [UTC 定时计划](schedules.md)、启用的仓库和扫描器、最近结果、下次运行时间、记账日 `quota_day` 和剩余任务数 `remaining`、全局 `scan_limit`、各计划的 `max_new_tasks`、`effective_limit` 和 `revision` |
| POST /api/schedules | `{"action":"create","repo":"demo/checkout","source":"duplicate","cron":"0 9 * * 1-5","enabled":true,"max_new_tasks":1}`，或 `{"action":"disable","id":"计划 ID"}`。支持 enable、disable、remove。修改[单次上限](schedules.md#管理-api)传 `action=limit`、id、revision 和 0–10000 的整数 max_new_tasks。实仓创建、启用及调整上限另传 confirm_live 为 true。返回 id |
| POST /api/tasks/{id}/review-retry | 管理员或有仓库权限的操作员提交 `{"revision":"任务详情返回的64位摘要","confirmed":true}`。单次排队与审计同时保存，详见[重审约定](#单次重审) |
| POST /api/tasks/{id}/cancel | `{}` |
| POST /api/tasks/{id}/retry | `{}`，失败或取消后重试。[复核后停机](call-recovery.md#发布前中断)的任务无发布登记时沿用首轮或返修阶段，批量重试同样适用。无发布日志的已关联 PR 可提交一次手动返修。旧版锁定的发布拒绝重试，其他阶段参见[发布恢复](github.md#发布和故障恢复)。也支持 prioritize、archive 和 restore |
| POST /api/tasks/{id}/pause 或 resume | `{}`，只对 queued 生效，保留退避及审批记录，重复相同状态不改任务 |
| POST /api/tasks/{id}/labels | `{"labels":["P1","结算"]}` 替换任务标签，空数组清空。详见 [任务控制](task-controls.md) |
| POST /api/batch | `{"ids":["任务 ID"],"action":"archive"}`，支持 cancel、retry、prioritize、archive、restore、pause 和 resume，最多 200 项 |
| POST /api/decide | `{"id":"任务 ID","approval_id":"当前审批 ID","decision":"approve"}`，有[文件重叠](#发布文件重叠)时须额外确认。退回时使用 reject 并填写 feedback |
| POST /api/sync | `{"id":"任务 ID"}`，主动检查该 PR 最新状态，按反馈可能触发返修。已取消的返修任务只跟踪经分支与提交核实的关闭或合并，不再触发返修。另可显式指定 `check_failed:true` [核对失败返修的原 PR](#核对失败返修的原-pr) |
| GET /api/settings/versions/{id} | 管理员预览历史版本。ID 来自 settings.versions，返回当前 revision 与 changes，只有差异字段 |
| POST /api/settings（回滚） | `{"revision":"预览时版本","rollback":"历史版本 ID"}`，不能同时提交 reset 或 values。受影响的排队授权也需要先预览和确认。 |
| GET /api/goals | [目标和进度](goals.md)，包含仓库、剩余任务数、等待依赖、费用、步骤状态。1.103.0 的完整和摘要视图均返回 repository_bases，仅包含 repositories 中启用且获授权仓库的当前基准分支 |
| POST /api/goals/queue | 管理员或操作员在单个目标内[调整排队步骤](#调整目标排队步骤)。一次请求执行一种操作，全部选中项一起生效 |
| POST /api/goals/preview | `{"repo":"demo/checkout","outline":"- 核对接口\n- 补充文档","order":"serial"}` 返回 steps、skipped、remaining。只供操作员与管理员预览，支持 phase、serial、independent。不写入任务 |
| POST /api/goals/estimate | [试算首轮预留](#目标首轮试算)，按已授权仓库只读计算每步费用、剩余名额和路由限制 |
| POST /api/goals | `{"repo":"demo/checkout","title":"结算","steps":[{"title":"确认边界"},{"title":"补充测试","depends_on":[1]}]}`。返回 id 和 created，同一基准分支重复提交相同计划不扣额度。1.103.0 可带 expected_base 校验分支，详见[基准分支](goals.md#核对基准分支) |
| GET /api/knowledge | 参数 repo 必填，q、kind、page 可选。kind 可选 all、files、tasks、prs、failures、lessons。lessons 仅返回有证据的返修记录。返回文件、符号、历史和分页，见 [项目知识库](knowledge.md) |
| POST /api/knowledge | `{"repo":"demo/checkout"}` 重新读取允许范围的仓库索引 |
| POST /api/auth/activate | 不带 Authorization。传 invite_code、password。应答成功后另行登录 |
| POST /api/auth/login | 不带 Authorization。传 username、password。返回 session 和 expires_at，后续使用 `Authorization: Bearer <session>` |
| POST /api/auth/logout | 仅账户会话。传 `{}` 退出当前会话，传 `{"all":true}` 退出所有设备 |
| POST /api/auth/password | 仅账户会话。传 current_password、password。成功后撤销本账户全部会话 |
| GET /api/users | 仅管理员，返回 managed、repositories 和 users。每名用户包含 id、username、name、role、scope、status、revision、sessions、created_at、updated_at，按需要包含 repositories、invite_expires_at |
| POST /api/users | 管理员传 `{"username":"qa.read","name":"测试人员","role":"viewer","repositories":["org/repo"]}`。返回 user、invite_code |
| POST /api/users/{id}/update | 仅管理员。传最新 revision、name、role 与仓库范围，username 可省略且不可变。仅已激活用户可修改，返回 user |
| POST /api/users/{id}/reset | 管理员传 `{"revision":"…"}`，立即清除旧凭据，保留原有角色和仓库范围，返回 user 与新 invite_code |
| POST /api/users/{id}/disable | 管理员传 `{"revision":"…"}`，停用该用户，撤销凭据 |
| GET /api/access/me | 当前身份 id、name、role、managed、scope。selected 另含当前可见 repositories，有效期有限时含 expires_at。账户会话另有 username 和 session=true |
| GET /api/access | 管理员读取 tokens、audit、managed、repositories。无秘密和摘要 |
| POST /api/access/tokens | `{"name":"发布值班","role":"approver","days":7,"repositories":["org/repo"]}`。省略 repositories 授予全部仓库。返回 entry 与一次性显示的 token。支持 viewer、operator、approver，有效期 1–365 天 |
| POST /api/access/tokens/{id}/revoke | `{}` 撤销指定委派令牌，重复撤销有效记录安全 |
| GET /api/runner | 管理员只读[执行器状态](#执行器状态)，不触发检查 |
| GET /api/metrics | 受保护的 [Prometheus 文本指标](monitoring.md) |

## 单仓扫描预览

管理员或操作员向 `POST /api/v1/scan/preview` 或 `POST /api/scan/preview` 提交 JSON。请求示例为 `{"repo":"demo/checkout","source":"duplicate"}`。必须指定一个已启用且已授权的仓库。省略来源或给空字符串表示全部已启用来源。禁止附加查询参数。

成功返回 `preview_id`、`repo`、`source`、`mode`、`items`、`truncated`、`eligible`、`duplicates`、`limited`、`scan_limit` 与 `remaining`。三项分类总数按完整扫描批次计，余量为本次预览前 UTC 当天可新建的任务数。单次上限为 0 表示仅受其他配额约束。前 100 项逐条给出 `source`、脱敏 `title`、`status`（`eligible`、`duplicate` 或 `limit`），每项还有布尔值 `selectable`。Issue 另带 `issue_number`。不返回正文、补丁和文件清单。

未登录、凭据过期或撤销返回 401，权限不足或越界返回 403，参数不合法返回 400。扫描忙、来源关闭、还原待核对、读取超时或设置中途变更返回 409。限流返回 429，按 `Retry-After` 等待。预览不会为后续调用保留名额。另行提交 `POST /api/scan` 仍按传入范围重新读取并可部分成功。[查看操作说明](discovery.md#预览单仓候选)。

## 按预览选择入队

使用同一身份向 `POST /api/v1/scan/selected` 或 `POST /api/scan/selected` 提交 JSON。仓库、来源与预览一致。禁止查询参数、附加字段和空值。以下片段从刚取得的预览组装请求，需要先确认原始列表第 1 和第 3 项均可勾选，并已获得操作授权。

```js
const request = {
  repo: preview.repo,
  source: preview.source,
  preview_id: preview.preview_id,
  indices: [1, 3],
  idempotency_key: crypto.randomUUID()
}
```

- `preview_id` 是服务返回的 64 位小写十六进制字符串。只在本次服务启动期间、当前 UTC 日和授权范围内使用。提交会重新读取扫描器可见的数据并核对准入。预览不能锁定外部仓库。上游未返回的字段，以及超出适配器摘录的改动，可能无法识别。
- `indices` 为原始 `items` 中从 **1** 开始的序号，1–100 项、互不重复，只能选择 `selectable=true` 的行。按原始顺序入队，不能由客户端改写任务标题、正文或路径。未选项不会因本次请求自动入队。原有定时扫描、Webhook 和完整扫描仍独立生效。
- `idempotency_key` 是客户端新建的随机标识，16–80 位英文字母、数字、短横线或下划线。重试时保留整个原请求。同一身份与键只适用于同一内容，顺序变化视为相同选择。
- 成功返回 `batch_id`、`task_ids`、`created` 和 `replayed`。后者为真表示返回原批次，`created` 仍是原始创建数。服务在重启后仍可重放最近 128 批的成功请求。重放不读取 GitHub、不再次计数。超过保留窗口需先核对原任务。
- 错误包括 400 格式不符、401 凭据失效、403 越权、409 预览失效或键冲突、429 忙碌或限流、503 回执或存储不可用。429 按 `Retry-After` 等待。断线、超时或 503 后先检查服务与数据卷，再用原请求核对。409 后检查任务和审计记录，必要时重新预览。

## 今日用量与额度

部署管理员使用 `GET /api/v1/allowance` 或 `GET /api/allowance`。无参数。只读本机内存，不派发、保存或触发外部探测。未认证返回 401，委派令牌与普通账户返回 403。返回以下 JSON 字段。

| 字段 | 含义 |
|---|---|
| `mode`、`day` | demo 或 live、UTC 日期 YYYY-MM-DD |
| `daily_usd`、`spent_usd`、`reserved_usd`、`available_usd` | 全局日上限、入账额、在途预留、可用额 |
| `unattributed_usd` | 旧账本中无法归属角色的已入账金额，计算角色可用额时保守扣除 |
| `workers`、`running` | 执行器名额与当前占用 |
| `model_concurrency`、`active_calls` | 每个模型配置的并发上限与所有模型当前占用总数，两者范围不同 |
| `queue_status`、`blocked` | 检查状态、当前仅因角色日上限无法派发的任务数 |
| `github_retry_at` | 1.43 起可选。实仓客户端已知且仍在未来的共享限流截止时间，UTC RFC3339，最多 9 位小数。即使同时暂停也可返回。未设置时省略 |
| `roles` | 固定位置与已配置或保留费用、活动记录的自定义位置。演示返回空数组 |

`queue_status` 为 `demo`、`storage`、`runner`、`paused`、`workers`、`github` 或 `checked`。仅 `checked` 时解读全局和角色的 `blocked`，其余状态返回零。每个候选任务仅计入一个角色。缺少被选定的角色日上限时无需逐任务扫描。

每个角色返回 `slot`、`configured`、`enabled`、`attempt_usd`、`daily_usd`、`spent_usd`、`reserved_usd`、`available_usd`、`max_concurrency`、`effective_concurrency`、`active_calls`、`blocked`。角色上限 0 表示未限制，角色日上限为零时可用额也返回零。有效并发取配置和在途旧限制中更严格的正值。位置固定为 `main`、`planner`、`repair`、`reviewer` 或 `specialist:1` 至 `specialist:6`。不返回角色名、模型、供应商、仓库或任务标识。

任务详情可另带 [role_budget_slot](task-queries.md#排队任务的角色预算)。参见[用量口径](allowance.md#核对今日额度)。

## 执行器状态

`GET /api/v1/runner` 和 `GET /api/runner` 使用相同的管理员权限。未认证返回 401，非管理员返回 403。即使 `/readyz` 为 503，只要控制服务仍可处理查询，管理员也能以 200 获取诊断。响应不含任务明细、路径、镜像名、密钥和原始错误。

| 字段 | 含义 |
|---|---|
| `mode`、`kind` | 部署模式为 `demo` 或 `live`。执行方式为 `demo`、`local` 或 `sidecar` |
| `status`、`reason` | `demo`、`unconfigured`、`pending`、`ready` 或 `unavailable`。仅失败时提供[原因类别](monitoring.md#执行器页面) |
| `ready`、`paused`、`storage_fault` | 服务整体就绪、全局暂停、存储写入故障，均为布尔值 |
| `active`、`workers`、`queued`、`held`、`testing` | 当前并发占用、调度并发上限、未单独暂停的排队数、单独暂停的排队数、测试阶段的任务数 |
| `slots`、`cpu`、`memory_mib`、`pids`、`required_images` | 部署测试槽位、每个测试容器的 CPU 核数和内存及进程上限、部署的去重镜像数。演示模式均为 0 |
| `started_at`、`checked_at`、`changed_at`、`latency_ms` | 控制服务启动时间、最近一次检查完成时间、首次检查或上次就绪切换时间、最近检查耗时。时间戳用 RFC 3339，首轮完成前省略后三项 |
| `checks`、`failed_checks`、`consecutive_failures` | 本次检查器累计检查数、失败数与连续失败数。首轮检查前和演示模式均为 0 |

## Issue 来源

重新派发已批准且未写分支的 Issue 补丁前会额外读取一次来源。复核失败时任务可从 `running` 或 `publishing` 返回 `awaiting_approval`，必须读取新的 `approval_id` 再决定批准或退回。`/api/decide` 返回后仍须以实际任务状态为准。

从 `ref` 继续执行的 Issue 任务如需写分支或准备 PR 请求，会在相应操作前重新读取 Issue。撤权时保留 `ref` 和失败原因。再次派发同一发布记录不会重新生成代码。`create` 与 `patch` 阶段只读核对，查询任务详情不会访问 GitHub。

`GET /api/tasks/{id}` 对可见、具有正编号且尚无 PR 与发布记录的实仓 Issue 任务附加 `issue_guard: "preflight"`。它表示后续模型请求适用[来源复查](discovery.md#调用模型前核对-issue)，不表示已查询或通过，也不授予执行权限。界面使用 repo 和 issue_number 构造本站支持的 GitHub 链接。查询详情不访问 GitHub。

实仓 `POST /api/settings` 修改 issue_label 时仅接受单个标签。既有的旧设置仍能加载，含英文逗号的无效值需要更正。重试原任务仍须通过核对。

## 核对失败返修的原 PR

仅操作员或管理员在授权仓库中使用。先读取 `GET /api/tasks/{id}`。只有返回 `can_check_failed_pr: true` 时才显示按钮。失败任务必须满足实仓、原 PR 身份已绑定、分支与路径授权仍匹配、没有待审批、未完成写入或运行中尝试。归档状态不影响该权限。还原核对期间禁止使用。

```http
POST /api/v1/sync
Content-Type: application/json

{"id":"0123456789abcdef","check_failed":true}
```

返回 200 时读取 `message`，随后重新获取详情判断实际状态。PR 仍开放时也会成功，保留任务失败状态。参数必须为布尔值，显式 null、重复或错误类型返回 400。状态变化、目标不匹配、冷却期间或写盘失败等返回 409，重新读取任务后处理。省略开关或传 false 沿用普通同步，可能启动返修。旧版不支持新字段，客户端不能在出错后自动去掉该字段再次提交。

## 发布文件重叠

`GET /api/tasks/{id}` 在可见的实仓待审批任务有路径重叠时提供 `publication_overlap`。还原核对期间、仓库停用或当前任务受路径限制时省略。全量状态和列表均不提供该对象。详情只检查本地记录，见[范围与处置](github.md#发布文件重叠)。

- `total` 为可见任务总数，`items` 最多 8 项。存在无法披露的任务时仅返回 `hidden:true`，不计入总数，不提供其内容。
- 每项含 `task_id`、`kind`（`approval` 待审、`publishing` 已授权或待核对、`pull` 原 PR 尚未确认结束）、`shared`（当前受影响路径数）、`paths`（按文件名排序的前 5 条）。可选 `pr_number`、`same_patch`（两份待发布内容相同）、`tree_conflict`（文件与目录冲突）。
- `blocked:true` 时不能批准。未阻止时，具有审批权限的身份可读取 `revision`，它绑定该身份、服务启动、配置、当前审批和全部相关路径与发布证据。存储故障时不提供确认版本。
- `POST /api/decide` 批准时，在原字段上加 `"overlap_confirmed":true` 和 `"overlap_revision":"当前 revision"`。服务端在同一把锁内重新核验，缺少确认、清单失效或禁止批准返回 409。应重新获取详情并由审批人核对。无重叠及退回均省略两项。成功仅授权排队，审计动作 `publication.overlap` 与排队记录一起保存。

## 目标首轮试算

1.108.0支持 `POST /api/goals/estimate` 及 `/api/v1/goals/estimate`。管理员和操作员可在授权仓库提交与[创建目标](goals.md#api)相同的 JSON，建议带 `expected_base`。试算请求不接受 `preview_id`。清单解析和单次模型拆解报价仍分别使用 `goals/preview` 与 `goals/plan/preview`。

| 字段 | 含义 |
| --- | --- |
| `mode`、`day`、`base` | 当前模式、UTC 记账日和基准分支 |
| `remaining`、`existing` | 当日剩余任务名额，以及该计划是否已经创建 |
| `attempt_usd`、`blocked` | 所有新步骤的首轮预留合计和受模型路由上限阻挡的步骤数。含受阻估值 |
| `steps[]` | 按计划原顺序。`step` 从 1 开始，`attempt_usd` 为首轮预留，`route` 为实际规则编号，0 表示默认。可带 `complexity`、`max_attempt_usd`、`matched_route` 和 `blocked`。退回默认方案时 `matched_route` 保留所匹配的规则 |
| `preview_id` | 本次试算的确认标识，64 个小写十六进制字符 |

试算成功为 200。余量不足或命中超限规则时仍可查看全部估值。已有目标返回 `existing=true`、空步骤数组、合计和阻塞数均为零。结果不含目标原文或模型配置。

要按试算结果创建，用同一身份向 `POST /api/goals` 提交原计划并附上 `preview_id`。重启、换日、身份、配置、分支或计划内容变动后，应重新试算。提交时重新核对当日名额。未创建且确认失效、受路由阻挡或名额不足返回 409，不创建部分任务。同一已创建计划可幂等找回，不重复占用名额。

两次请求分别受 128 KiB 限制。格式错误或显式空确认标识返回 400，未登录或会话失效返回 401，无权限返回 403，请求过大返回 413，试算所需存储不可用返回 503。


## 看板今日 Token

1.108.0支持 `GET /api/state?view=token_today` 和 `GET /api/v1/state?view=token_today`。无需提交日期，额外参数或重复视图返回 400。接口沿用[长期趋势](#token-长期趋势)的可见范围。

```json
{"view":"token_today","mode":"live","day":"2026-06-17","planning":true,"partial":false,"calls":3,"missing":1,"estimated":1,"archived":1,"input":11000,"output":1500}
```

- `day` 为 UTC 记账日。`planning` 表示是否包含独立规划，仅不限仓库的实仓管理员有此范围。演示模式返回零计数。
- `calls` 统计已结算调用，含失败和已归档的调用。`missing` 表示用量未记录，`estimated` 表示含估算，`archived` 为已移出明细窗口的调用。这三项均包含在 `calls` 内，彼此可能重叠。
- `input` 包含缓存读写，和 `output` 相加是已记录总量。示例有两条用量记录，合计 12,500 Token。若 `partial` 为真，已知数据可能不完整。所有调用均缺报时不能据零值判断没有消耗。
- 独立 `ETag` 用于条件请求，先复验授权，再决定是否返回 304。用 `X-State-Tag` 及 `day` 与看板摘要核对。返回错误、越权或状态不匹配时清除旧数字。调用次数或合计超出安全整数范围返回 500，不返回伪造的零用量。

## 看板本月 Token

1.108.0支持 `GET /api/state?view=token_month` 和 `GET /api/v1/state?view=token_month`。与[今日](#看板今日-token)使用相同字段、权限和条件读取规则。`view` 为 `token_month`，`from` 取当前 UTC 记账月的首日，`cost_usd` 是可见调用的已记账费用，含归档和未记录用量的收费调用。统计包括首尾两日，月度与今日各自使用独立的 `ETag`。不会按任务创建日或浏览器本地时区归月。

```json
{"view":"token_month","mode":"live","day":"2027-06-17","planning":true,"partial":false,"calls":8,"missing":2,"estimated":1,"archived":2,"input":60000,"output":7500,"from":"2027-06-01","cost_usd":2.1305}
```


## 留存用量快照

`GET /api/state?view=usage` 与 `GET /api/v1/state?view=usage` 返回 `view: "usage"`。与 `view=report` 的仓库范围、账本和规划权限相同。快照包含归档任务中仍留存的调用，滚出明细窗口的调用只计入[长期趋势](#token-长期趋势)。

| 字段 | 读取方式 |
| --- | --- |
| `mode`、`day`、`repositories`、`spent_usd`、`repo_limits` | 模式、UTC 记账日、启用的可见仓库、授权范围内的今日支出和各仓库支出。已停用仓库仍可能有支出或历史任务 |
| `labels` | 本次响应内的标签数组，每项含 `stage`、`name`、`provider`、`model` 四个字符串。允许空字符串。仅对脱敏后的相同组合复用下标 |
| `tasks` | 每项含 `id`、`repo`、`created_at`、`status`、`cost_usd` 和 `agent_calls` 数组。任务总费用可能含已移出留存窗口的调用 |
| `planning_calls` | 仅未限制仓库的实仓管理员可见。每项含 `repo`、`estimated`、`call`。不含运行中的记录，已占满 64 个位置时另有 `planning_at_cap: true` |
| `agent_calls[]` 与 `planning_calls[].call` | 必有 `label`、`time`、`status`、`cost_usd`、`input`、`output`。可选 `read`、`write`、`estimated`、`fallback`、`review_rejected` |

用 `labels[call.label]` 解析本次响应里的调用，索引从 0 开始。下次读取时同一个下标可以表示另一组标签。数组为空时返回 `[]`，无规划权限时省略 `planning_calls`。`read` 和 `write` 已包含在 `input` 中，明确的 0 与字段缺失含义不同。计算费用直接取 `cost_usd`。核对调用耗时、尝试次数和缓存分项金额时读取 `view=report`。

报告、留存用量、各目标用量和长期趋势分别使用独立的 `ETag`。相同授权范围内的同一状态仍可通过 `X-State-Tag` 核对。客户端不能把缺失标签或无效下标算作零用量。

## 单个目标用量

1.107.0 支持 `GET /api/state?view=usage&goal={id}` 和 `GET /api/v1/state?view=usage&goal={id}`。从 `GET /api/goals` 的 `goals[].id` 取 16 位小写十六进制目标编号。所有获准查看该仓库的角色均可读取。凭据无效返回 401，目标不存在或仓库不可见统一返回 404。

响应的 `view` 为 `goal_usage`，`goal_id` 为请求的目标编号。

| 字段 | 含义 |
| --- | --- |
| `mode`、`day`、`repo` | 运行模式、UTC 记账日和目标所属仓库 |
| `step_count`、`cost_usd` | 步骤总数和全部步骤的累计费用，含已移出明细窗口的调用。为兼容旧客户端，金额保持按步骤顺序直接相加的结果 |
| `settled_cost_usd` | 可选。按相同步骤做补偿求和，只有结果与 `cost_usd` 存在浮点差异时才返回。核对目标看板时优先用此值，两者不可相加 |
| `labels`、`tasks` | 沿用[留存用量快照](#留存用量快照)的字段和标签下标规则。每个步骤对应一项任务，按原计划顺序排列，含归档步骤。每步最多保留 100 次调用，没有留存调用时 `agent_calls` 为 `[]` |
| `tasks[].milestone` | 可选。目标原计划中的里程碑名称，仅用于同一目标内分组。未填写、包含应隐藏的内容或任一步超出当前路径范围时省略。普通 `view=usage` 无此字段 |

例如三个步骤的累计费用为 0.1、0.2 和 0.3 美元。响应保留 `cost_usd=0.6000000000000001`，并返回 `settled_cost_usd=0.6`。页面从 `tasks[].cost_usd` 重新核算，检查旧字段及可选字段。旧服务未返回新字段时，仍能用步骤金额得到补偿后的合计。


快照不含其他目标、独立规划或今日账本。累计费用与留存调用费用可能有差额，详见[查看单个目标的用量](reports.md#查看单个目标的用量)。

`goal` 只能与 `view=usage` 一起提交。编号格式错误、空值、重复参数、未知参数或混用其他视图均返回 400。单独使用 `view=usage` 仍返回授权范围内所有仓库的用量。旧服务可能拒绝目标查询，客户端应核对响应中的 `view` 和 `goal_id`，读取失败或不匹配时停止展示，不要去掉 `goal` 重试。


## Token 长期趋势

`GET /api/tokens/history` 和 `GET /api/v1/tokens/history` 需要读取权限，不接受查询参数。额外参数返回 400。认证和仓库授权在条件请求命中前核对，传回相同视图的 `If-None-Match` 可获得 304。请勿跨用户复用缓存。

`view` 固定为 `token_history`。`day` 和 `from` 是包含两端的 UTC 记账日期。`mode` 为 `live` 或 `demo`，演示模式返回空数组。`planning` 表示是否包含已结算的独立目标规划，只有全仓实仓管理员可见此来源。`partial` 是报告级提示，表示旧版历史、容量、异常记录或存储故障可能影响完整性。缺失 Token 的次数另记。

在授权可见的任务中，若旧任务有费用但没有足够回执解释这笔金额，`partial` 也可能为 `true`。只核对有可能涉及当前历史窗口、尚未达到单任务 100 条留存上限的任务。核对时包含窗口外的留存回执，排除正常的跨期差异。无法定位的费用不追加到 `rows`，也不会据此推算调用次数。升级后客户端需重新获取一次历史快照。

`rows` 按 `day`、`repo` 和 `kind` 升序。每行都是一天内一个仓库和一种来源（`task` 或 `planning`）的合计，包含仍可查到的调用及已移出明细的用量。`calls` 含 `archived` 次归档。`missing`、`estimated`、`failed` 分别记录无用量、带估算、失败或中断的次数，三者可重叠。Token 总数为 `input + output`，缓存读写 `read`、`write` 均已计入输入。`cost_usd` 为账本记录的美元费用。下例中的归档次数和缓存无需再相加。

有归档记录的行会带 `archived_usage`，其中 `input`、`output` 和 `cost_usd` 来自合并留存明细之前的归档汇总。即使归档费用为零也会明确返回。`archived` 为零时省略整个对象。旧服务在归档次数非零时如缺少该对象，拆分金额未知。归档值包含在行合计中，不应再加到总额。


1.105.0 的行可带 `cache_coverage`。`known` 是有用量且可检查拆分的调用数，`reported` 是其中保留有效拆分的次数，包括正输入时明确上报的零。整个对象缺省时两个计数按零处理。旧行仍可含正数读写。下例中 65 次都有用量，均未见有效拆分。

- 未见拆分为 `known - reported`，无法核对为 `calls - missing - known`。后者主要来自旧归档。
- 跨期时分别累加计数，以 `sum(reported) / sum(known)` 计算覆盖率。分母为零时比例未知。页面导出的 `total` 与 `series` 各项在 `cache_coverage` 中额外给出 `unknown`，接口和数据卷只存两项计数。

1.105.0 长期趋势导出的 `metric` 表示当前图表，取值为 `tokens`、`cost_usd`，无可绘制数值时为 `null`。切换图表不会改变 `total` 和按时间升序排列的 `series`。所有费用都取自已记录的 `cost_usd`，无须追加估算或归档金额。此字段仅存在于下载文件中。

从趋势进入留存明细后，浏览器下载的汇总 JSON 增加 `trace`。其中 `from`、`to` 是原分期内含首尾的 UTC 日期，`repo` 是原筛选的仓库名（沿用当前授权明细中的大小写，空串表示全部可见仓库），`kind` 为 `all`、`task` 或 `planning`。外层日期、`kind` 和 `filters` 表示当前进一步筛选后的范围。例如 `trace.kind` 为 `task`、外层 `kind` 为 `failed` 时，只汇总研发任务中留存的失败及中断调用。普通明细、趋势导出和服务端响应不增加该字段。

长期趋势 JSON 的 `total` 和每项 `series` 分别汇总 `archived_usage`，分期不含归档或任一归档行缺拆分时省略。追溯导出的 `trace_note` 解释留存范围。仅通过对账后，另有 `trace_totals.period`、`trace_totals.retained`、`trace_totals.archived`，各含 `calls`、`input`、`output` 和 `cost_usd`，反映原时段、仓库和来源。追加筛选不改变这三个小计。筛选后的费用见 `metrics.cost`，单位同为美元。

```json
{"view":"token_history","mode":"live","day":"2027-01-01","from":"2026-01-01","planning":true,"partial":false,"rows":[{"day":"2027-01-01","repo":"demo/checkout","kind":"planning","calls":65,"missing":0,"estimated":0,"failed":0,"input":22100,"output":5330,"read":0,"write":0,"cost_usd":0.03276,"cache_coverage":{"known":65,"reported":0},"archived":1,"archived_usage":{"input":340,"output":82,"cost_usd":0.000504}}]}
```

## 按原请求找回规划（1.103.0）

带版本前缀的 `/api/v1/goals/plan/replay` 和无前缀路径语义一致。正文只允许 `repo`、`title`、可选的 `description`、`context_paths` 和必填的 `idempotency_key`。键限 16–80 个 ASCII 字母、数字、横线或下划线。缺键、非法键或额外的确认、报价字段返回 400。用原键和原输入找不到符合当前权限的成功结果时返回 404，包括处理中、失败和已被逐出的记录。**404 无法证明之前没有发生费用。**

```json
{"repo":"team/service","title":"拆分归档任务","idempotency_key":"example-request-0001"}
```

报价新增 `receipt_window`，为不透明的 64 位小写十六进制字符串。仅供比较，任何请求都无需回传。最近 64 条记录淘汰旧条目或进程重启后，先前的 `revision` 无法再授权新调用。`POST /api/goals/plan` 仍优先处理匹配的保留回执。旧确认未命中且报价过期时返回 409。禁止自动刷新报价并重试。新报价可能产生新费用，须重新确认。见[断网恢复](goal-planning-ui.md#按原请求找回)。


## 规划拒绝原因

1.92 起，直连模型错误响应超限或读取中断且没有可用计数时，规划历史保留 `call.status="failed"`、`estimated=true` 和原始预留费用。此时省略 `rejection`。已有完整计量时仍保留用量，不使用返回的步骤。无需变更请求格式。SDK 网关按原协议处理不确定的回执。

管理员读取 `GET /api/v1/goals/plan/history` 时，`plans[]` 可含 `rejection`。值为 `binding`（部署绑定失效）、`request`（请求不被接受）或 `unavailable`（网关暂不可用）。只有 `call.status` 为 `failed`、`estimated` 为 false、用量与结算金额全部为零时才返回。`estimate_usd` 保留原报价。旧记录可省略该字段，客户端应只展示已知枚举的说明。参见[未执行的规划](goal-planning-ui.md#规划被网关拒绝)。

`POST /api/v1/goals/plan` 对该请求及同编号、同输入的再次提交仍返回 HTTP 409，保留 `code: "conflict"`、`error` 和 `request_id`。只有已保存的拒绝回执同时满足上述条件时，错误响应才附带同名 `rejection` 枚举。旧记录、估算、已计费、普通冲突和只读找回失败都不提供该标记。不得从错误文案推断可换编号。

重新调用前应使用 `/goals/plan/preview` 读取最新报价，重新取得确认，在提交时生成新编号。重复提交已保留的编号只读取原结果。响应不含网关原文或凭据。

## 长期目标条件请求

`GET /api/v1/goals` 和 `GET /api/goals` 的 200 响应包含 `ETag` 与 `X-State-Tag`，正文见[目标接口](goals.md#api)。后续请求可将完整的 `ETag` 值原样放入 `If-None-Match`。服务核对身份、会话、可访问仓库、当前记账日及状态版本。完全匹配时返回 304 和相同标识，不返回正文。账号或令牌已失效时仍会拒绝请求。

请只在原会话内复用对应请求的上次成功响应。完整列表、摘要视图及不同的 `focus` 各自有独立的 `ETag`。筛选和翻页由浏览器完成。

1.102.0 支持 `GET /api/v1/goals?view=summary`。可选参数 `focus` 为 16 位小写十六进制目标 ID。沿用顶层字段，按权限计算可见目标数。20 个以内返回全部详情。超过 20 个时，指定目标返回完整记录，其余目标只含 `id`、`repo`、`title`、`completed`、`blocked`、`summary: true` 和 `steps`。这些步骤只含 `title` 和可选的 `milestone`。获取完整步骤时使用 `GET /api/v1/goals?view=summary&focus=0123456789abcdef`，代入实际目标 ID。

未指定、已不存在和超出访问范围的目标统一回退到第一个可见目标。没有可见目标时返回空列表。未知、重复或无效参数返回 400。无参数请求继续返回完整目标。


## 调整目标排队步骤

1.102.0 支持 `POST /api/v1/goals/queue` 和 `POST /api/goals/queue`。先用同一身份和会话读取 `GET /api/v1/goals`，或读取[目标摘要](#长期目标条件请求)中已展开的目标。提交前核对以下可选字段。

| 字段 | 用法 |
| --- | --- |
| `goals[].queue_revision` | 64 位小写十六进制队列版本，原样传入 `revision`。不能用 `ETag`、`X-State-Tag` 或设置版本替代 |
| `steps[].queue_actions` | 该步骤当前允许的操作数组。`pause` 暂停，`resume` 恢复，`prioritize` 按计划编号移到队首。只有未暂停且尚未优先的步骤才可设为优先 |
| `steps[].queue_publication` | 为 `true` 表示已保留待发布补丁。恢复或设为优先后可能直接发布或更新 PR。即使字段缺省，正式任务仍可能产生费用并写入 GitHub |

没有队列版本时隐藏该目标的管理入口。只选 `queue_actions` 包含所需操作的步骤。用实际目标 ID、版本和步骤的任务 ID 替换示例值。`goal_id` 与每个任务 ID 都是 16 位小写十六进制字符串，`ids` 接受同一目标的 1–24 个不同任务 ID。列表顺序不影响调度顺序。

```json
{
  "goal_id": "0123456789abcdef",
  "revision": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "action": "pause",
  "ids": ["1111111111111111", "2222222222222222"]
}
```

成功返回 200 和 `{"updated":2,"message":"已更新 2 个排队步骤"}`。请求格式错误返回 400，登录失效返回 401，缺少权限或选中其他目标的任务返回 403，版本过期或操作已不适用返回 409，存储故障返回 503。冲突后重新读取并确认选择。超时、连接中断或更新数与所选数量不符时，先核对最新步骤和[审计记录](database.md#目标队列审计)，不要自动重发。

## 长期目标上下文

`GET /api/tasks/{id}` 对符合条件的实仓目标任务增加可选的 `goal_context` 对象。包含配置上限 limit、直接依赖数 dependencies、已完成数 completed、去重候选数 candidates 和最多 limit 个路径 paths。前置任务完成时子任务 ETag 可能变化。此预览只读已记录的路径，不查询远端。演示、关闭功能、无依赖、路径不可见、仓库停用或等待还原核对时省略。当前用户仍须有该仓库的读取权限。

`agent_calls[]` 和日志事件的可选 `goal_context_files` 为实际打包的前置文件数，0 时省略。主备调用分别计算，仅适用于规划和编码。设置接口通过 `values.workflow.goal_context_files` 修改，传 0–8 的整数，提交时保留 workflow 中需要的其他配置。详见[长期目标](goals.md#使用前置任务文件)。

## 单次重审

1.90 起，若当前角色无法容纳待重审的补丁，任务详情返回 `review_retry.context_blocked=true` 和 `blocked_reason`，仍提供 `estimate_usd`，省略 `revision`、`plan`、`wait_until`。提交旧报价返回 409，不排队、不预留费用。固定预算阻止时优先显示预算原因，省略 `context_blocked`。配置调整后重新读取详情并确认。当前端没有报价时，不能根据估价自行请求重审。

1.89 起，实仓全局管理员在 `GET /api/v1/tasks/{id}` 或短路径读取失败任务时，若报价可确认，`review_retry.plan` 可预览[本轮执行计划](task-queries.md#本轮执行计划)。其中 `review_only=true`、`approval="required"`，仅含审查组，`attempt_usd` 和 `reserved_usd` 均等于 `review_retry.estimate_usd`。操作员、固定预算阻止、排队后或模型信息无法安全显示时省略该字段。确认仍然只提交 `revision` 和 `confirmed`，不接收客户端指定的模型或价格。排队后由顶层 `dispatch_plan` 提供计划。

1.54 起，若该次重审超出固定预算，`review_retry` 返回 `blocked_reason` 和本次预留 `estimate_usd`，不签发 `revision`。此时提交确认返回 409。当天余额不足仍可排队。`POST /api/v1/workflows/preview` 在实仓增加 `review_first` 和 `review_repair`，包含分别选路的金额、组次和可选的 `blocked_reason`。

1.45 起，实仓全局管理员读取 `GET /api/v1/tasks/{id}` 或旧路径时，处于已知 GitHub 等待期的报价可附带 `review_retry.wait_until`（RFC 3339 UTC）。未排队和已排队均可出现。只有第一项排队原因是 GitHub 限流时，详情顶层才有机会返回 `github_retry_at`。操作员无权查看全局等待时间。截止时间变化会更新详情 ETag，不会自行改变费用授权。

若任务在复测前因快照限流停止且候选有效，任务回到 `failed`，原确认失效。再次读取详情核对新 `revision`，经人工确认后可在等待期内排队。到期仍需满足其他调度条件。没有新报价时不能套用旧授权。

仅在当前身份有操作权限、任务及补丁仍在授权范围且满足条件时，`GET /api/tasks/{id}` 才附带 `review_retry`。包含来源轮次 `source_attempt`、40 位基准 `base_sha`、审查预留金额 `estimate_usd` 和排队标志 `queued`。待确认且预算、上下文检查通过时有 `revision`，排队后省略。报价随服务重启、操作者、配置、任务或补丁变化失效。查看报价不产生模型调用，快照和详情不返回私有候选文件。 独立审查等待名额超时后仍以此字段为准。归档再恢复不恢复补丁，手动重试保留原审查条件。停止原因标记仅供服务内部使用。

POST 成功返回 200 和 message，审计动作 `tasks.review-retry`。请求体格式错误返回 400，权限不足返回 403，未确认、条件变化、重复或旧报价返回 409。响应丢失先重读详情，不自动重发。队列、执行中任务与历史中的 `review_source_attempt` 标记重审来源，重审通过仍要使用新 approval_id 审批。常规 retry、archive 和取消此次排队会移除候选。

## 实仓还原核对

全量和摘要看板的 `restore_required` 对所有角色可见。核对接口仅限部署管理员，其他登录身份返回 403。无待核对记录时 GET 只返回 `{"required":false}`。有记录时返回 `required:true`、确认编号 `id`、原文件摘要 `source_sha256`、还原时间 `restored_at`、当前排队数 `queued`、待审批数 `approvals`、其余未处理发布记录数 `publications`。排队和发布可能重叠。另返回备份内原有的未完成事件数 `webhooks`、中断调用数 `interrupted_calls`、快照当日已记账金额 `spent_usd`。

完成[人工核对](deployment.md#离线恢复)后提交 `{"id":"GET 返回的当前编号","github_checked":true,"billing_checked":true,"queue_checked":true}`。漏勾、无记录、已提交或编号失效返回 409。队列、配置、发布进度和计划的变化可能使旧编号失效。响应丢失时重新读取 GET，仍需核对时重新检查。成功后审计写入 `restore.confirm`，需分别恢复被单独暂停的任务和全局调度。

核对期间允许普通本地入队、单项暂停及符合条件的取消。扫描、PR 同步、目标规划试算与付费调用、审批、任务重试及恢复排队、全局恢复均受限。有效 GitHub 投递暂时返回 503。确认后主动重扫或重新投递需要处理的事件。

## 人工退回意见

具有相应仓库权限的管理员或审批人可对待审批任务调用 `POST /api/v1/decide`，提交当前 `id`、`approval_id`、`"decision":"reject"` 和 `feedback`。去除首尾空白后，意见必须有 1–1000 个 Unicode 码点。允许换行、回车和制表符，不接受其他控制字符。无效意见返回 409，审批仍有效。成功退回后任务进入 `failed`，原审批 ID 失效。重复提交同一决定返回 409。修改意见不带重叠确认字段。

审查模型已返回但未给出有效判断的调用记录为 `failed`，保留用量。不要依据任务摘要推断审批结论。详见[审查结论与重试](agents.md#审查结论与重试)。

## 服务商检查

每个服务商返回 id、protocol、host（主机和可选端口）、anonymous、keys、bindings、usage、checking 和可选的 last_check、check_blocked。keys 给出 total、preferred、rejected、limited、switches，编号从 1 开始，0 表示没有凭据。bindings 每项包含 name、stage（code、plan、review、goal）、model、fallback、route（0 表示默认配置）。仅在检查对当前绑定和首选密钥仍有效时提供 matched。缺省表示未确认。check_blocked 表示标识已隐藏且不能检查。

1.105.0 的 `GET /api/providers` 和 `POST /api/providers/check` 及 v1 别名在可见的 SDK 绑定上返回 `requested_output_tokens`，表示当前角色请求的输出上限。任务规划采用任务参数，独立目标拆解沿用报价逻辑，最多 4096。只有有效目录中 `matched:true` 且明确提供上限的别名才返回 `max_output_tokens`。两项都是 1–65536 的整数。请求量大于网关上限表示超限。目录未列出、上限未声明或检查失效时请按未知处理，不能把缺省值当成零。

从 1.101.0 起，`bindings[]` 可含 `when`（`first` 或 `repair`）、`sources`（原任务来源数组）、`complexity`（`simple`、`standard`、`complex`）和 `repo_scoped: true`。未指定的条件省略。路由来源存在时以单元素数组返回。该接口不提供仓库名或其摘要。主备模型共享作用条件，独立目标拆解只用规划主选。

若非空目录对应的首选密钥已变更，`last_check.stale` 为 `true`，省略所有 `matched`，即使密钥编号已切回。保留检查时间、数量和冷却信息。绑定条件变化时仅省略不再匹配的绑定结论。刷新列表和读取目录是两个独立操作。

usage 与未归属的 unassigned 都包含 calls、errors、estimated、planning_calls、prompt_tokens、completion_tokens、cache_read_tokens、cache_write_tokens、cost_usd、cache_read_usd、cache_write_usd、duration_samples、p50_ms 和 p95_ms。样本数为 0 时请隐藏延迟。缓存金额已包含在 cost_usd。[统计口径](provider-center-ui.md)

1.104.0 在服务商的 `usage`、模型的 `usage` 和 `unassigned` 返回两个整数。`usage_calls` 是有正输入或输出的调用数，`cache_reported_calls` 是其中具有有效缓存拆分的次数，含明确的零。缺少用量的次数为 `calls - usage_calls`。旧服务器可能不提供这两个字段。没有拆分时，累计读写数为零，不能由此判断曾报告零命中。

`GET /api/providers` 和 `POST /api/providers/check` 返回的服务商条目可含 `model_usage` 数组。每项包含 `model` 和完整的 `usage`。名称仅取自当前可见的 `bindings[].model`，区分大小写。仅列有调用的组，调用数多的优先，同数按名称升序。空名组排在末尾，合并[其他历史调用](provider-center-ui.md#按模型查看用量)。未归属调用、被隐藏的服务商及无调用的服务商不提供此列表。每项是服务商合计的子集，费用和 Token 无需再加到总计。分位数不可相加。`/api/v1` 路径相同。

HTTP 200 表示检查已执行。请读取 last_check 的 status（ok、failed 或 unsupported）、at、retry_at、duration_ms、model_count、limited 与 key_number。目录为空、不可用或不完整时不推断缺失。请求格式错误返回 400，未知服务商 404，演示或正在检查返回 409。检查结束后同一服务商 30 秒内返回 429 和 Retry-After。客户端不要提交 URL 或密钥。此入口独立于角色编辑器的模型选择器和系统诊断。

## 本地账户约定

- 设置管理员令牌后才能启用[邀请与登录](user-accounts.md)。邀请有效期 24 小时，激活与登录请求体最多 4 KiB，二者共用每个直接来源每分钟 20 次的限额。每个用户名另有每分钟 10 次登录限额，每个用户每分钟最多 10 次改密操作。成功与失败均计数。忙时返回 429。不要携带其他身份，禁止在 URL 中传凭据。
- 仓库授权可用 `"scope":"selected"` 配合非空 repositories，指定列表时可省略 scope。全部仓库含将来新增的仓库，须传 `"scope":"all"` 且省略列表。创建和编辑都不能同时省略范围与仓库列表。编辑、重置和停用必须原样回传该用户最新的字符串 revision。版本过期返回 409，请重新核对用户资料，勿自动覆盖。
- 登录失败统一返回 401。已登录用户改密时原密码错误返回 409。服务端不设置 Cookie，会话有效期 8 小时，重启后需重新登录。连接断开时不能假设创建、重置或退出已经失败。请根据[操作指南](user-accounts-ui.md)核对结果。

## 客户端约定

- 指定仓库的令牌和账户必须在扫描时传入 repo，不能访问全局暂停或监控接口。单项、批量、审批、目标与查询都按[仓库范围](access.md#仓库范围)检查。越界返回 403。共享总计仍可见，任务通知、预留和动作按仓库过滤，last_scan 为空，role_spend_usd 省略。更换身份后请重新获取状态。
- 任务调用、执行轮次和检索到的调用可含 `estimated: true`，表示记账包含估算，金额已计入总计。[中断恢复](call-recovery.md)记录不含可确认的耗时和 Token 数。状态查询不公开 `inflight_calls`。
- 排队任务的 `task_estimates` 按 ID 返回 `route`、`attempt_usd` 与 `complexity`。编号 0 表示默认角色。超限时另有 `matched_route` 标明原规则，`max_attempt_usd` 表示本轮上限，`blocked=true` 时默认组也超限。授权内容被隐藏的任务不提供估价。发布重放费用为零，不分类。设置接口可整组替换 `values.model_routes`，空数组清空规则。[匹配规则和计价](model-routes.md)。
- 工作流预览接受可选 `complexity`，默认 `standard`。首轮与返修分别返回估价字段，顶层 `route` 指首轮。批量创建的可创建项也包含相同的首轮估价字段。

tasks[].paused 表示单项暂停，缺省为 false。顶层 paused 仍表示整个调度器暂停。tasks[].labels 为本地分类数组。agent_calls 中的 usage.cache_read_tokens、usage.cache_write_tokens 是 prompt_tokens 的子集，cache_read_usd 和 cache_write_usd 均已计入 cost_usd。1.104.0 在输入量为正且已获有效缓存拆分时，读写均为零也保留至少一个明确上报的计数字段。两个计数字段都缺失表示没有可用拆分。旧版可能省略零值，金额为零的分项仍可省略。

GET /api/state 返回 ETag。再次读取时通过 If-None-Match 提交上次标识，版本未变化返回 304 无响应体。每次重启都会更新标识。GET /api/events 为 text/event-stream，使用带 Authorization 请求头的 fetch 读取，不在 URL 中传令牌。连接开始和状态变更时发送 state 事件，data 与 X-State-Tag 一致，等于完整状态的 ETag。收到新标识时重新请求所需视图。各视图应独立保存 ETag，304 响应也应更新 X-State-Tag。委派身份被撤销或过期时发送 expired 并断开，清除本地会话。服务最多接受 64 个事件流，每 12 秒心跳，单连接最长 90 秒。客户端应支持重连和条件轮询，事件可能合并，无逐条重放保证。

可选的 [GitHub 事件入口](webhooks.md) 使用 `POST /hooks/github` 和独立签名，不使用控制台 Bearer，不提供 v1 别名。默认关闭。

- 任务详情 `manual_repair=true` 表示手动返修等待领取。`GET /api/attempts` 的 `pr_rechecked=true` 表示本轮仅核对原 PR，无新模型调用。`pr_open` 只表示继续跟踪。两项都是响应字段，重试请求不接受客户端指定授权标记。
- `GET /api/tasks/{id}` 中 `publication_stage` 可取 `ref`（可能继续写分支和 PR）、`create` 或 `patch`（仅核对仓库）、`legacy`（锁定）。未进入上述阶段、路径被隐藏时省略。进度变化会使该详情的 ETag 失效。以 `actions` 和当前用户权限共同决定可用操作。
- GET /api/state 的 tasks 是快照。空集合可为 null。actions 按任务 ID 给出状态允许的动作，还需应用登录角色约束。repo_limits 按授权仓库名给出并发、预留、费用和 require_approval。settings 的 repo_policies 按[完整数组](configuration.md)替换。role_spend_usd 按角色槽位计费。详情包含源代码，仅授权人员可见。
- GET /api/settings 的 defaults 为部署值，config 为当前生效值，overrides 为在线覆盖字段，versions 为最多 20 个变更前版本，changes 为最多 100 条变更说明。写入应使用最新 revision。agents 和 workflow 更新提交完整子对象，未提交的顶层字段不变。服务地址、仓库、沙箱和凭据只能在部署侧调整。
- 普通请求只接受一个 JSON 对象。未知字段、非法值、跨站请求会被拒绝。HTTP 400 表示格式错误，401 为认证无效，403 为权限或来源不符，409 为状态冲突或业务校验失败，415 为请求类型不符，503 表示当前服务不可用。错误体中 error 可供展示，探针使用 status。
- 扫描、排队任务和权限操作可产生副作用。任务重名冲突时先查状态。创建令牌响应丢失需核对并撤销旧令牌后重建。决定审批时必须传当前 approval_id，批准后异步发布。无需给前端 GitHub 凭据。

本地无令牌演示示例

```sh
curl -s http://127.0.0.1:8080/api/state
curl -s -H 'Content-Type: application/json' -d '{"source":"duplicate"}' http://127.0.0.1:8080/api/scan
```

如果在公网前端提供访问，请使用独立的身份网关与 TLS，拒绝匿名访问。操作员和管理员可触发真实模型请求，审批员可以批准草稿发布。可选的 Webhook 入口单独校验签名。
