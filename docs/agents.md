# 自定义 Agent 和工作流

## 从看板开始

1. 打开 **系统设置 → Agent 控制台**，展开主 Agent，填写模型 ID。实仓可点击 **读取模型目录**，从当前服务商选择或手动输入。离线演示只模拟路线和调用记录，不会对外发送代码。
2. 展开审查 Agent，选用适合评审的模型。需要单独规划或返修时，打开相应角色开关。可点击 **添加子 Agent**，为其命名、选择分析或复审阶段，用上下箭头调整顺序。
3. 展开 **高级参数与附加指令**，配置采样、推理强度、上下文、费用等。不同模型支持的参数可能不同。拿不准时让采样与推理参数保持空白。
4. 看顶部执行路线和单次预留额。实仓在 **模型与预算** 中填写默认模型、价格和每日预算，**状态与诊断** 可检查已启用角色对应的模型目录。保存设置，再创建一个小任务验证。
5. 打开任务详情查看 **Agent 调用**。每轮工作结束后显示角色、服务商、模型、结果、耗时、Token 用量和费用，最多保留最近 100 条。退回并重新执行可以验证是否切换到了返修模型。运行中的活动可先看执行记录。

在线设置按模式保存。演示与实仓数据库互相独立。要带着演示中保存的角色和工作流进入实仓，请从 **部署信息 → 打开向导** 导出 `config.json`。在向导第 2 步核对默认模型、服务商和 Agent，第 3 步调整工作流与沙箱，最后执行 [Linux 部署步骤](docker.md)。下载配置不会更改当前模式。

## 角色如何协作

| 顺序 | 配置 | 作用 | 默认 |
|---|---|---|---|
| 1 | `agents.planner` | 只读规划，分析验收条件和改动范围 | 关闭 |
| 2 | `agents.specialists` 中 `stage=plan` | 默认顺序分析，可参考上一批建议，可按依赖并行 | 无 |
| 3 | `agents.main` 或 `agents.repair` | 主 Agent 编码。启用返修且任务含上次反馈时，改用返修 Agent 编写完整补丁 | 主 Agent 必选，返修关闭 |
| 4 | 路径、改动规模及测试 | 检查实际文件并在隔离容器中运行允许的测试命令 | 实仓必经 |
| 5 | `agents.reviewer` | 独立审查已测试的补丁 | 必选 |
| 6 | `agents.specialists` 中 `stage=review` | 可并行复审，任一角色拒绝即停止本轮发布 | 无 |
| 7 | `require_approval` | 启用时由操作员审阅并批准草稿 | 以部署和看板设置为准 |

最多 6 个自定义角色，每个名称不超过 64 个 UTF-8 字节，忽略大小写后唯一。用 `enabled` 控制可选角色。默认相同阶段按列表排序，开启并行后按[依赖和条件](orchestration.md)分批执行。角色复制、导入导出和预置模板见[角色库](role-library.md)。规划建议作为独立的数据字段传递，每人最多返回 4096 字节，总共最多传递 16 KiB。上下文不足时本次请求会失败，审查不会通过裁掉变更内容来绕过上限。

任务领取时保存配置快照，已在执行的任务不会中途换模型或价格。新一轮重试重新读取配置。已验证补丁的发布重放不发起新的模型调用。模型只能提交结构化建议、文本改动或审查结论，不能直接控制宿主机命令、测试隔离、仓库授权或合并。

## 角色参数速查

下列参数均可用于四个内置角色和自定义子 Agent。参数名与 JSON 一致。

| 参数 | 范围与默认行为 |
|---|---|
| `model` | 角色模型 ID，最多 256 字节。主 Agent 继承全局 `model`。审查与复审优先继承全局 `review_model`，为空再用主 Agent 模型。规划、分析和返修继承主 Agent 模型 |
| `provider` | 已部署的服务商 ID。留空使用全局 `model_endpoint`。角色只继承模型名，服务商均需各自选择 |
| `prompt_template` | [提示词库](prompt-library-ui.md)中的共享模板 ID，省略或留空不引用。角色停用时保留引用。独立的目标拆解仍执行固定指令 |
| `prompt` | 附加指令，和引用模板合计最多 6000 字节。两者同时存在时，模板在前，中间加入两个换行。不能替换内置的角色约束和 JSON 格式。设置、快照及配置文件均可见，请勿放密钥 |
| `temperature` / `top_p` | 0–2 / 0–1。留空不发送，明确输入的 0 会保留 |
| `reasoning_effort` | 留空不发送，或使用 minimal、low、medium、high、xhigh |
| `max_tokens` | 1–65536。默认编码和返修 8192，规划和分析 2048，审查和复审 1536 |
| `token_field` | 输出上限传输字段，默认 max_tokens，也可选 max_completion_tokens。模型服务每次只收到其中一项 |
| `context_kib` | 8–256 KiB，默认编码与规划 48，审查 64。计算系统指令和序列化用户内容的 UTF-8 字节数，与模型的 Token 窗口单位不同 |
| `timeout_seconds` | 1–1800，默认 180。任务剩余时间可能更短 |
| `rate_limit_retries` | 0–2，默认 0。主调用完成密钥轮换后，最后收到 HTTP 429 时可增加的请求次数 |
| `retry_delay_seconds` | 0–60 秒。启用限流重试时，留空或 0 表示 2 秒。关闭时只能省略或为 0 |
| `response_format` | 默认 json_object。text 省略该请求字段，依然严格解析返回的 JSON |
| `input_per_million_usd` / `output_per_million_usd` | 每百万输入和输出 Token 的美元价格，分别覆盖全局单价。0 表示继承 |
| `cache_read_per_million_usd` / `cache_write_per_million_usd` | 每百万缓存读取和写入 Token 的美元价格，范围 0–10 亿。留空或填 0 使用本路线普通输入价。Gemini 只支持读取 |

输出上限、上下文和超时填 0 会恢复角色默认值。采样参数、超时、附加指令和服务商不会从其他角色继承。全局默认模型和默认价格仍是实仓必填项，旧配置可直接使用。

费用预留按每个角色的 `context_kib × 1024 + 2656` 作为估算输入量，乘以普通输入、缓存读取、缓存写入三者中的最高单价。输出按该角色上限计算。备用模型独立计算一次预留额并加入本轮预算。主 Agent 与返修二选一，预留取两者较高值，再加所有启用的前置分析和审查。模型返回用量后按每个角色各自的单价结算。未返回用量时按字节估算。额度控制不能代替服务商账单和实际硬限额。

### 角色限流重试

在「高级参数与附加指令」为每个角色单独填写次数和首次等待时间。工作流试算展示主调用与备用模型的超时和重试顺序。保存只影响新领取的任务。下例设置的是 `agents.reviewer` 对象。

```json
{
  "model": "reviewer",
  "timeout_seconds": 90,
  "rate_limit_retries": 2,
  "retry_delay_seconds": 5
}
```

若最后一把密钥返回 429，先等 5 秒。它再次返回 429 时再等 10 秒。服务商的 Retry-After 更长时遵守更长的等待时间。共用 90 秒调用时限、并发名额和费用预留，剩余时间不足时跳过重试。一次主调用最多发送「密钥数 + 限流重试次数」个请求。服务商应明确拒绝生成后才返回 429。若网关也向被拒绝的请求计费，请关闭此选项并核对账单。

- 这次重试只重发当前角色的同一个请求。返修任务还会重新确认 PR 状态。任务取消、预算不足、原 PR 或返修策略改变时停止重发。
- 其他失败、备用模型、目录读取和独立目标拆解不使用该策略。限流仍未解除时，按现有规则尝试备用模型或进入任务级失败处理。结果未知时停止自动调用并保留费用核对记录。
- 任务详情和运行日志显示实际限流重试次数。`workflow.retry_delay_seconds` 另行控制整轮任务失败后的等待，下一轮可能重新执行整个工作流。

### 为主备模型分别设置缓存价

下面是 `agents.main` 的示例，使用假设的模型 ID 和单价。请按实际账单替换。切换服务商时，先检查高级参数和单价是否与新模型一致。

```json
{
  "model": "writer",
  "input_per_million_usd": 10,
  "output_per_million_usd": 10,
  "cache_read_per_million_usd": 2,
  "cache_write_per_million_usd": 30,
  "fallback": {
    "provider": "",
    "model": "standby",
    "input_per_million_usd": 20,
    "cache_read_per_million_usd": 4
  }
}
```

示例中的备用模型沿用角色的输出价 10，普通输入价为 20，缓存读取价为 4。备用写入价未设置，按备用输入价 20 结算。主路线的缓存价格不会传给备用模型。表单在选择备用路线后展示独立的备用缓存价格。生成参数则由主备共用，涉及 Anthropic 时，温度与 Top P 只能填写其中一项。

任务详情中的 `agent_calls[].usage.prompt_tokens` 是包含缓存的输入总量。`usage.cache_read_tokens`、`usage.cache_write_tokens` 按可识别用量记录，金额分项 `cache_read_usd`、`cache_write_usd` 已计入 `cost_usd`。零值分项可以省略。各服务商字段与估算范围见[缓存用量与计费](providers.md#缓存用量与计费)。

## 多服务商和独立密钥

可使用兼容 `POST /chat/completions` 的服务或 [Anthropic 和 Gemini 原生协议](providers.md)。模型并发与主备预算见[额度说明](allowance.md)。默认地址与密钥沿用 `model_endpoint` 和 `FORGEPILOT_MODEL_KEY` 或对应文件变量。顶层 `model_providers` 最多添加 8 个额外服务商，ID 使用小写字母开头，后续可含数字和下划线，最多 32 位，不使用 default。地址需要 HTTPS，回环地址允许 HTTP。

例如 [多 Agent 完整样例](../examples/multi-agent.json) 中的 quality 使用独立密钥。替换仓库、模型、价格和示例地址，确认所有接收代码和评审内容的服务商均已获得授权。

- Compose 文件部署时，额外密钥放在 `secrets/provider-quality`，使用 `sh scripts/deploy.sh live up --secrets`。文件需可被 UID 10001 读取，不能提交到 Git。
- 直接运行程序时，可用 `FORGEPILOT_PROVIDER_QUALITY_KEY` 或 `FORGEPILOT_PROVIDER_QUALITY_KEY_FILE`。两者只能指定一个。若没有显式提供，服务会查找 `/run/secrets/forgepilot/provider-quality`。
- 只有明确设置 `anonymous: true` 的额外服务商可以不提供密钥。该模式不发送认证头。缺少其他服务商的密钥会使实仓启动失败，绝不借用默认服务商密钥。
- **读取模型目录** 只访问已部署服务商的 `GET /models`，不发起生成请求。服务商未提供目录时可手动输入。目录可读并不能验证具体模型对采样、推理和 JSON 参数的支持。

## 调整工作流与部署

**工作流细节** 对应顶层 `workflow`。可以修改每轮新增任务上限、重试等待、扫描和 PR 同步超时、单次沙箱测试超时、分支分组、PR 标题前缀和正文附言。分支分组只对新任务生效，分支固定在 `forgepilot/` 下。启用 `manual_ci`、`manual_review` 或 `manual_conflict` 时，遇到 CI 失败、要求修改或合并冲突会转入失败状态，等待手动处理。未开启时继续按重试策略返修。

| 字段 | 取值 | 留空或 0 |
|---|---|---|
| retry_delay_seconds / retry_cap_seconds | 1–3600 / 1–86400，后者不小于前者 | 5 / 320 秒，间隔逐次翻倍 |
| scan_limit | 1–10000 | 仍遵守每日任务上限 |
| scan_timeout_seconds / poll_timeout_seconds | 1–220 / 1–120 | 180 / 45 秒 |
| test_timeout_seconds | 1–900 | 900 秒，仍受任务和执行器时限约束 |
| branch_group | 1–48 位，可用字母、数字、下划线、短横线，不能以短横线开头 | 不添加分组 |
| pr_title_prefix / pr_body_suffix | 单行 80 字节 / 4000 字节 | 无 |

服务商地址、凭据、测试镜像、命令、仓库范围和资源上限随部署生效。接入向导可配置原生监听地址与数据目录。Compose 会覆盖这两项，外部端口在服务器的 `.env` 中配置。沙箱资源只能在部署时配置。

| sandbox 字段 | 范围 | 默认 |
|---|---|---|
| cpu | 0.25–16 核 | 2 |
| memory_mib | 256–32768 MiB | 1024 |
| pids | 32–4096 | 256 |
| workspace_mib | 32–4096 MiB | 128 |
| tmp_mib | 64–16384 MiB | 768 |
| slots | 1–64 个并行测试 | 部署时的 workers |

沙箱各项填 0 表示采用默认值。在线更改 workers 不会提高部署时设定的测试并发上限。断网、只读根文件系统、非 root、禁止额外特权和命令白名单保持开启。

## 通过 API 修改

先用 `GET /api/settings` 获取 revision 和当前 config。向 `POST /api/settings` 提交 revision 和 values，其中 agents 与 workflow 分别按**整个对象替换**。只想修改主模型时，应在最新 agents 对象的副本里修改 `main.model`，保留其余角色。部署文件中的服务商和沙箱字段不能通过此接口替换。版本冲突时重新读取配置后再保存。
