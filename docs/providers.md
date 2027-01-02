# 模型服务商与协议

## 云端 Agent SDK

在实仓接入向导的「模型与预算」选择「云端 Agent SDK」。默认服务商与额外服务商可分别选择。填写网关根地址，编码、审查及其他角色分别填已部署的 Agent 别名，例如 `writer`、`reviewer`、`planner`。部署后可在「模型服务商」检查目录，在「Agent 控制台」为主备角色读目录、选别名。目录检查不运行任务。

例如网关实际提供 `https://agents.example.com/team/v1/models` 和 `https://agents.example.com/team/v1/runs`，请在根地址中填写 `https://agents.example.com/team/v1`。控制面会自行追加 `/models` 或 `/runs`。1.105.0 向导会提示检查以这两个路径结尾的地址。若路径确实是自建服务的挂载前缀，可以保留。编辑时不会自动连接网关。

| 网关适配器 | 实际调用 | 模型配置 |
|---|---|---|
| `openai-agents` | [OpenAI Agents SDK](https://openai.github.io/openai-agents-python/usage/) | OpenAI Chat Completions 模型。兼容服务可填写 `base_url`，必须支持 SDK 实际发送的参数和完整用量 |
| `pydantic-anthropic` | [Pydantic AI 与 Anthropic](https://ai.pydantic.dev/models/anthropic/) | Anthropic Messages 模型 |
| `pydantic-google` | [Pydantic AI 与 Google](https://ai.pydantic.dev/models/google/) | 使用 API Key 的 Gemini 模型 |

每个别名绑定一个部署端的模型、凭据和可选 HTTPS 基础地址。不同别名可在同一服务中混用。每次调用只运行一个角色、一个模型轮次。不加载仓库插件，不提供 Shell、GitHub、工具、持久记忆或自动转交。代理生成建议、补丁或审查意见，由控制面按原有格式、路径、预算、测试和审批策略处理。若需要异步会话或多步外部执行，请先在自有网关侧实现受限的同步接口并验证费用上限。

### Linux 部署 SDK 网关

使用独立的 [Compose 项目](../gateway/compose.yaml)，不需要改动主服务和执行器镜像。已有兼容网关可跳到控制面配置。首次安装时进入源码根目录，准备只供该网关使用的凭据目录。

```sh
cd gateway
umask 077
mkdir -p keys
test -f agents.json || cp agents.example.json agents.json
test -f keys/gateway || openssl rand -hex 32 > keys/gateway
```

1. 编辑 `agents.json`，将[示例](../gateway/agents.example.json)中的模型 ID 换成账户可以使用的型号。只保留需要的别名。每项的 `credential` 对应 `keys/` 下的文件名。在服务器上用凭据管理系统分别提供 `keys/openai`、`keys/anthropic` 或 `keys/gemini`。每个文件一把密钥，16–4096 个可见 ASCII 字符。网关令牌须和所有模型密钥不同。不要放入 Git 或镜像。
2. 容器以 UID、GID 10001 运行。让这个用户能读取 `agents.json` 及专用密钥并能进入 `keys/`。例如在普通 Linux Docker 上用 `sudo chgrp 10001 agents.json keys keys/*`、`sudo chmod 750 keys` 和 `sudo chmod 640 agents.json keys/*`。启用用户映射的 Docker 需匹配映射后的组。
3. 按下面的命令从 `gateway/` 构建镜像，检查映射和密钥文件，然后再启动。预检命令不调用模型。将最后三个别名替换成所有启用角色及其备用、路由实际使用的名称。只配置一个别名时只写这一个。若使用[固定别名](#固定云端-agent)，构建后先用 `--resolve` 得到完整标识，再将下方预检命令中的相应名称替换为该值。没有参数的 `--check` 仅检查映射与凭据。示例模型名必须替换。缺少别名时按给出的参数序号核对。单核主机先把 [Compose 文件](../gateway/compose.yaml) 中的 `cpus` 调整为 1。

   ```sh
   docker compose -p forgepilot-sdk config -q
   docker compose -p forgepilot-sdk build gateway
   docker compose -p forgepilot-sdk run --rm --no-deps -T gateway /opt/venv/bin/python server.py --check writer reviewer planner
   docker compose -p forgepilot-sdk up -d --wait
   curl -fsS http://127.0.0.1:9090/healthz
   ```

   如果已[拉取网关镜像](docker.md#从-ghcr-拉取镜像)，请在同一终端先设置 `export FORGEPILOT_SDK_IMAGE="ghcr.io/destoryd/forgepilot-gateway:$version"`，跳过 `build gateway`，保留映射与密钥预检。启动时使用 `docker compose -p forgepilot-sdk up -d --no-build --pull never --wait`。后续操作也要指向同一镜像。

   上一步成功后再执行下一步。默认端口仅绑定到主机回环。健康检查只验证进程。预检无法验证云端账户授权、模型存在性、额度和真实单价。网关同时运行最多 4 个请求，单次最多 180 秒。独立目标拆解另有 90 秒上限，请为其选用能及时响应的模型。
4. 控制面与网关不在同一网络命名空间时，使用受信任的 HTTPS 反向代理，例如让网关主机上的 Caddy 从 `https://agents.example.org` 反向代理到 `127.0.0.1:9090`。请使用实际域名。保留 Authorization 请求头，关闭生成请求的自动重放和正文日志，代理超时应长于网关运行上限。不要把 HTTP 端口直接暴露到公网。主服务容器中的 localhost 指向容器自身。
5. 从 `gateway/` 回到项目根目录。首次在同一台普通 Linux 主机上部署时，可按下方命令准备[控制面配置](../gateway/forgepilot.example.json)和专用令牌副本。已有文件应逐项核对。不要把整个 `gateway/keys` 挂给主服务。

   ```sh
   cd ..
   test -e config.json || cp gateway/forgepilot.example.json config.json
   sudo chgrp 10001 config.json
   sudo chmod 640 config.json
   sudo install -d -m 0750 -g 10001 secrets
   sudo test -e secrets/model-key || sudo install -m 0640 -g 10001 gateway/keys/gateway secrets/model-key
   ```

   替换仓库、允许路径、测试镜像与命令、网关 HTTPS 地址和别名。示例中的普通输入、输出与缓存单价仅用于演示。主角色沿用全局输入和输出价，审查和规划分别覆盖。请按实际模型填入每百万 Token 的美元单价。缓存单价为零或省略时沿用普通输入价。只部署 `writer` 时，把 `model`、`review_model` 和 `agents.planner.model` 都改为 `writer`，或关闭不用的规划角色，并同步修改各自价格。多个别名即使指向同一模型，也分别计算模型并发。

   按 [Linux 部署说明](docker.md#选择一种凭证方式)准备控制台令牌、GitHub 凭据及 `.env`。在文件挂载模式下设置 `FORGEPILOT_MODEL_KEY_FILE=/run/secrets/forgepilot/model-key` 并执行 `sh scripts/deploy.sh live doctor --secrets`。核对通过后使用 `sh scripts/deploy.sh live up --secrets`。异机部署用密钥管理系统向两端分别分发同一网关令牌。额外网关使用[独立凭据](agents.md#多服务商和独立密钥)。先在控制面检查目录，再授权试运行。
6. 修改映射或密钥前先暂停派发、等待空闲并备份配置。在 `gateway/` 重新预检后运行 `docker compose -p forgepilot-sdk up -d --force-recreate --wait`。只换上游密钥时主服务无需改动。更换网关令牌须同步替换控制面的 `secrets/model-key` 且在项目根目录按[同路径更新](deployment.md#同路径更新密钥和配置)执行 `sh scripts/deploy.sh live reload --secrets`。停用网关前先将所有角色切往其他服务并确认空闲，再在 `gateway/` 中执行 `docker compose -p forgepilot-sdk down`。

### 别名输出上限

网关映射文件的每个别名都可以指定 `max_output_tokens`，例如[示例映射](../gateway/agents.example.json)中 `writer` 为 8192。只接受 1–65536 的整数。省略时不额外限制，仍有请求协议的 65536 上限。请自行核实所接模型和账户的实际限制。修改后运行网关预检并重建实例。修改上限不改变固定别名的指纹。

在「Agent 控制台」读取主用或备用目录。设置页会分别显示对应别名的网关上限和本次配置的输出值，不会自动改写设置。主 Agent 和返修默认 8192，任务规划 2048，审查 1536。独立目标拆解只使用规划主模型，留空或填 0 时请求 4096，显式设置时取该值和 4096 中较小者。比如网关限制为 3072 时，默认任务规划可用，独立拆解需调低规划角色的输出上限。

1.105.0 还可以通过[模型服务商](provider-center-ui.md#核对-sdk-输出上限11050)一次检查同一网关的各个绑定，包括当前未触发的备用和路由。某一行超限不代表所有任务都会使用该行。

任务启动时，控制面会核对本轮启用的固定主用别名和目录上限，包括尚未运行的审查角色。1.105.0 还会将同一服务商目录中明确给出的上限用于本轮普通主用别名。比如编码角色固定了模型，审查角色使用普通别名，目录只允许审查输出 1024 Token。即使审查排在编码之后，默认的 1536 也会在第一次生成前被拦下。调整配置后再手动重试。

全是普通别名的服务商不会增加目录查询。普通别名未列出或没有上限时，控制面不猜测限制。备用调用和独立拆解由网关在实际请求时检查。超限返回 HTTP 422 和单字段 `{"status":"rejected"}`，不调用上游、不截短请求、不自动重试。此前已执行的角色仍按实际用量结算。目录内容可能在检查后变化，最终以网关接收请求时的部署为准。


### 固定云端 Agent

1.87 起可为每个部署单独选择是否固定模型。普通别名沿用原有语义。启用后只有带指纹的完整标识有效，旧的同名调用将停止。需要同时服务新旧任务时，先创建一个新别名，保留旧映射至任务结束。

在 `gateway/agents.json` 对应条目中增加 `"pin": true`，例如下方的编码角色。模型名须替换成账户可访问的实际型号。其余模型可以独立设置。

```json
{
  "writer": {
    "sdk": "openai-agents",
    "model": "REPLACE_OPENAI_MODEL_ID",
    "credential": "openai",
    "pin": true
  }
}
```

在 `gateway/` 中按前文构建并准备好凭据后，先解析别名，再用完整结果预检。此处示例只启用编码别名。其他角色须使用已部署的别名。

```sh
writer=$(docker compose -p forgepilot-sdk run --rm --no-deps -T gateway /opt/venv/bin/python server.py --resolve writer) &&
  docker compose -p forgepilot-sdk run --rm --no-deps -T gateway /opt/venv/bin/python server.py --check "$writer" &&
  printf '%s\n' "$writer"
```

只有预检成功后才启动或重建网关。部署中的实例先暂停并等到空闲。将输出的完整值粘贴到向导的模型输入框，或在已部署控制面的「Agent 控制台」读取对应的主用或备用目录后选择。列表只简写指纹，保存和导出使用完整值。重新选择服务商时会取消原目录请求。检查默认模型、审查模型、目标规划、各角色主备和路由覆盖，逐项更新单价。保存后重新核对报价再授权。

- 完整标识由原名称、`@` 和 64 位小写十六进制指纹组成。网关按别名、适配器、模型 ID 和去掉末尾斜线的实际基础地址计算。缺省地址与显式填写相同地址等价。密钥、凭据文件名和费率不参与计算。换钥不需要更换标识。指纹无法识别厂商对同名模型的内部更新、账户权限或费率变化。
- 执行任务时，在首个付费角色前按实际路线检查启用的主用固定别名，每个服务商读取一次目录，合计限时 8 秒。未列出完整值、无权读取或目录无效均停止。单次重审只核对该次审查角色。备用模型仅在切换时由网关核对。独立目标拆解直接由网关检查，不额外读取目录。
- 映射失效后，网关在调用厂商前拒绝，控制面不改用同名普通别名。明确的绑定拒绝不自动换钥、切备用或重新编码。已完成的其他角色正常结算。未通过的单次重审需要重新确认费用。缺少可信回执时仍须核账。
- 任务收到明确的其他 4xx 拒绝时，401 或 403 先按配置轮换凭据，仍失败则人工处理。408、429 与 5xx 的明确拒绝沿用临时故障策略。网关错误和已计费失败均不能替代审查意见。重试保留原有反馈，首轮必需角色继续执行。[独立目标拆解](goal-planning-ui.md#规划被网关拒绝)仅发送一次请求。1.88 起，网关在生成前明确拒绝且没有用量时释放本次预留。缺失可信回执时仍按保守估算记账。
- 回退到 1.86 或更早版本前，先暂停并备份，移除活动配置中所有固定标识，确认旧网关能识别的映射和价格。旧版网关配置不支持 `pin` 键，即使为 `false` 也要移除。按[部署与恢复](deployment.md)使用目标镜像验证配置和存量数据。无法读取时使用升级前备份，保留历史记录原样。

### 切换别名和计价

未启用固定别名时，快照中的别名和单价无法反映网关的映射变化。换模型时建议新增 `writer-v2` 并暂留旧别名。预检两者，在控制面核对目录，更新默认、角色、路由和备用配置的别名及单价，重新核对预算和待审报价。确认旧任务结束、没有配置引用旧别名后再移除旧映射。

### 网关用量核对

内置适配器按原始回执核对 SDK 计数。接入兼容服务时须提供完整用量，不能用字符串、布尔值或缺省值代替计数。重复字段和有矛盾的用量进入核账。明确拒绝、截断或要求续写时，保留已核实的用量并停止。回执和本地计价仍需与厂商账单核对。

#### 生成结果超过响应上限

1.107.0 自带网关在发送成功结果前，检查整个 UTF-8 JSON 响应是否超过 256 KiB（262,144 字节）。上限包括状态、用量和转义后的输出。换行、引号和反斜杠较多的补丁，即使原文小于上限，也可能超出可传输的大小。模型的输出 Token 上限无法保证响应字节数。

超过上限时，网关只返回 `failed` 和已核实的用量。系统不会截取补丁、采纳审批意见或自动重发。先查看该次调用的记账金额，再缩小变更范围或拆分任务。手动重试会产生新的请求。

这项保护需要更新网关镜像。单独更新控制面无法取回旧回执。直连模型、旧网关和第三方网关若直接发来超限响应，控制面仍会丢弃完整响应，按[中断处理](call-recovery.md#非-200-响应报告用量)核账。

#### 各协议的用量字段

| 接口 | 自带网关核对方式 |
|---|---|
| [OpenAI Chat Completions](https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create) | 提示与输出合计等于总数，缓存读写分别来自提示明细。兼容服务必须支持所用字段及参数 |
| [Anthropic Messages](https://platform.claude.com/docs/en/api/messages/create) | 普通输入加上缓存读取和创建构成总输入。若提供缓存创建时长明细，还要与创建总量核对 |
| [Gemini](https://aistudio.google.com/api-reference/generate-content) | 在单轮无工具模式下，提示、候选输出和思考用量之和等于总数。缓存读取已包含在提示中 |

### 按角色分配不同 SDK

可以在同一网关中为规划、编码和审查分别配置不同的模型别名。先核对目录里的输出上限，再在角色配置中选择对应别名并填写该模型的单价。新建一条需审批的任务，在用量分析中按任务核对三个角色的费用。缓存读写已经包含在输入中。要在无云账户的环境验证这一流程，参见[跨 SDK 工作流](testing.md#跨-sdk-工作流)。

### SDK 缓存计量

1.107.0 自带网关可通过 `openai-agents` 识别 DeepSeek 兼容回执中的 `usage.prompt_cache_hit_tokens`。它与 `prompt_tokens_details.cached_tokens` 表示同一批读取，两者同时出现时必须一致。`prompt_cache_miss_tokens` 仅用于核对输入总量，不能按缓存写入计费。若只报告未命中却没有任何读取计数，网关不会反推折扣。

假设每百万 Token 的普通输入、读取和输出单价分别为 2、0.5 和 5 美元。输入 43，其中读取 18，输出 10。普通输入是 25，合计 0.000109 美元。若没有可用的缓存拆分，同样的输入输出按普通价格记 0.000136 美元。

Anthropic 的 `cache_read_input_tokens`、`cache_creation_input_tokens` 和 Gemini 的 `cachedContentTokenCount` 为 `null` 时，按未提供该项处理。数值 0 仍是明确的计数。必填总量、缓存拆分之和、别名冲突、负数和类型检查仍然生效。错误响应的用量只能用于核账。升级网关前已入账的记录不会重新计价。

### 空缓存明细

`openai-agents` 网关要求 `prompt_tokens`、`completion_tokens` 和 `total_tokens` 均为整数且总数吻合。兼容服务返回的 `prompt_tokens_details` 可以缺失或为 `null`。其中 `cached_tokens`、`cache_write_tokens` 也可分别为 `null`，表示该项未提供。至少一项提供了有效数字才算上报拆分，包括明确提供的 0。两项都未提供时，全部输入按普通输入单价核算。

这项兼容处理同样适用于上游错误里的完整计量。网关不会把 429 响应中的正文用作批准意见。负数、布尔值、数字字符串、计数冲突和重复字段仍不能作为已核实的用量。更新网关后生效，旧回执保持原样。


### 自建 SDK 网关协议

如果未发布 PR 的补丁已经通过测试，独立审查收到明确、不可重试的执行前拒绝时，系统会尝试保留补丁供[单次重审](agents.md#单次重审)。例如 HTTP 401 且完整响应仅为 `{"status":"rejected"}`。此时先检查网关令牌。响应含 `usage`、不完整、混有其他字段或已有审查角色要求修改时，不依据该回执保留补丁。408、429 和 5xx 的临时拒绝仍按现有退避、备用模型和工作流设置处理。

所有请求均使用 `Authorization: Bearer <网关令牌>`。部署端必须只允许预置的别名。控制面不向网关提供 GitHub 访问令牌、执行器套接字或任意工具权限。请求会包含授权范围内的代码和任务上下文，先确认上游有权处理这些内容。

- `GET /models` 返回 `{"data":[{"id":"writer"},{"id":"reviewer"}]}`。普通别名长度为 1–64，以英文字母或数字开头，其余字符可用字母、数字、点、短横线和下划线。支持固定绑定时，每个固定条目只返回一个完整的 `名称@指纹`。自建服务须按前述字段顺序，将 `["forgepilot.agent.v1", name, sdk, model, base_url]` 编码为无额外空白的 ASCII JSON 数组，指纹为其 SHA-256 小写十六进制值。 各条目可选 `max_output_tokens` 整数，详见[别名输出上限](#别名输出上限)。
- `POST /runs` 使用 JSON 对象，必填 `model`、`instructions`、`input` 和 `max_output_tokens`。前两项为别名和系统指令，`input` 是已序列化的任务 JSON 字符串。可选 `temperature` 或 `top_p`，范围 0–1，不能同时提供。不要设置 `reasoning_effort`、`token_field` 或 `response_format=json_object`。网关拒绝被 SDK 静默省略的采样或输出上限设置。
- 对固定名称必须精确匹配。若绑定已变更、已撤下或仅提交了其普通名称，应在发起生成前返回 HTTP 412 及单字段 `{"status":"rejected"}`。禁止自动退回普通名称。带指纹请求在旧网关遇到 HTTP 400 和同一拒绝体时也会停止。若返回真实失败用量、额外字段或响应不完整，则按下方费用与未知结果规则判断。
- 成功时 HTTP 200 返回唯一终态。下例是审查结果。实际输出内容必须遵循本次角色的 JSON 指令，不允许额外工具调用。输入总数包含缓存读写，输出包含计费的推理 Token。不要按缓存重复加总。

```json
{"status":"completed","output":"{\"approved\":true,\"feedback\":\"ok\"}","usage":{"input_tokens":43,"output_tokens":10,"cache_read_tokens":2,"cache_write_tokens":3}}
```

已执行但没有合格输出时，返回 `{"status":"failed","usage":{"input_tokens":43,"output_tokens":0}}`，控制面按用量结算并停止自动重发。只有确定未执行的请求才可用 4xx 或 5xx 返回单字段 `{"status":"rejected"}`，接下来按原有状态码策略判断是否换钥、重试或切备用。结果未知时返回 502 和 `{"status":"unknown"}`，控制面停止自动重发并要求核账。不要返回 202、轮询地址、流式片段或未经确认的成功。

1.104.0 自带网关在上游 HTTP 4xx 或 5xx 时也会检查顶层 `usage` 或 `usageMetadata`。输入、输出及适用的总量和缓存拆分校验通过时，网关可返回 HTTP 502 和 `{"status":"unknown","usage":{"input_tokens":43,"output_tokens":10,"cache_read_tokens":2,"cache_write_tokens":0}}`。即使上游附带批准意见，网关也只保留用量。计数缺失、字段重复或总数矛盾时仍只返回 `unknown`。详见[失败请求核账](call-recovery.md#非-200-响应报告用量)。

## 选择服务地址

把完整 API 基础地址填入 `model_endpoint`，把对应协议填入 `model_protocol`。额外服务商分别使用 `model_providers[].endpoint` 与 `model_providers[].protocol`。省略协议时沿用 OpenAI Chat Completions。地址中应保留 API 版本号或网关前缀，由 ForgePilot 自动追加生成路径或 `/models`。

| 服务及协议参考 | 协议值 | API 基础地址示例 | 鉴权 |
|---|---|---|---|
| [OpenAI Chat Completions](https://developers.openai.com/api/reference/resources/chat) | `openai` | `https://api.openai.com/v1` | Bearer |
| [Anthropic Messages](https://platform.claude.com/docs/en/api/messages/create) | `anthropic` | `https://api.anthropic.com/v1` | `x-api-key` |
| [Google Gemini generateContent](https://ai.google.dev/api/generate-content) | `gemini` | `https://generativelanguage.googleapis.com/v1beta` | `x-goog-api-key` |
| [DeepSeek](https://api-docs.deepseek.com/) | `openai` | `https://api.deepseek.com` | Bearer |
| [OpenRouter](https://openrouter.ai/docs/api_reference/overview) | `openai` | `https://openrouter.ai/api/v1` | Bearer |
| [Ollama](https://docs.ollama.com/api/openai-compatibility) | `openai` | `http://127.0.0.1:11434/v1` | 可使用匿名额外服务商 |
| [vLLM](https://docs.vllm.ai/en/stable/serving/online_serving/openai_compatible_server/) | `openai` | `http://127.0.0.1:8000/v1` | 由部署决定 |
| 自建 Chat Completions 网关 | `openai` | `https://gateway.example.org/v1` | Bearer |

最后三行需以实际部署为准。本机示例要求 ForgePilot 与模型进程能通过同一回环地址通信。在 Docker 中，`127.0.0.1` 指控制面容器本身。其他主机或容器上的服务应使用有可信证书的 HTTPS 地址，避免将模型推理端口暴露到公网。模型地址不允许内嵌用户名、密码、查询参数或片段。客户端拒绝重定向。

## 接入两个原生协议

把下面的字段合并到 [实仓配置样例](../config.example.json)。用账户已授权的真实模型 ID 替换示例值，并按服务商账单填写全局和角色级输入输出单价。切换服务商后要核对每个角色实际使用的模型、参数及授权范围。

```json
{
  "model_protocol": "anthropic",
  "model_endpoint": "https://api.anthropic.com/v1",
  "model": "claude-sonnet-4-6",
  "model_providers": [
    {
      "id": "quality",
      "protocol": "gemini",
      "endpoint": "https://generativelanguage.googleapis.com/v1beta"
    }
  ],
  "agents": {
    "main": {},
    "reviewer": {
      "provider": "quality",
      "model": "gemini-2.5-flash"
    }
  }
}
```

1. 按 [独立密钥配置](agents.md#多服务商和独立密钥) 设置默认密钥和 `quality` 的独立密钥。额外服务商不会自动使用默认密钥。仅将代码和反馈发送到已获授权的服务商，包含启用的备用服务。不要将任何密钥写入配置、Prompt、代码仓库或任务描述。
2. 运行 `forgepilot -config config.json -check` 检查配置，按 [Docker 实仓部署](docker.md) 应用地址、协议与凭据。通过在线设置调整模型 ID 时，确认服务商与协议仍匹配。
3. 在实仓模式使用 **读取模型目录**。该操作只向指定地址发出 GET 请求，不包含代码和 Prompt。目录查询最多 8 秒，原生协议按每页 100 个模型请求，最多 8 页。服务商可能关闭目录或省略模型别名，可手动填写模型 ID。Google 目录若声明支持的 API，界面只列出可用 `generateContent` 的项目。
4. 目录读取成功仅表明服务返回了模型列表。需要验证实际生成时，请先确认费用、代码披露和 GitHub 写入授权，启用人工审批，再使用隔离的测试仓库创建小任务。在任务详情核对调用角色、模型、状态和用量。

## 同一服务商的备用密钥

管理员在实仓接入向导的「模型与预算」页为默认服务商及每个额外服务商分别填写备用密钥的**环境变量名**。多个名称用英文逗号分隔，留空保持单密钥行为。仅在服务器上设置密钥值。下面的片段可以合并到上例。

```json
{
  "model_key_envs": {
    "default": ["FORGEPILOT_MODEL_KEY_2", "FORGEPILOT_MODEL_KEY_3"],
    "quality": ["FORGEPILOT_PROVIDER_QUALITY_KEY_2"]
  }
}
```

| 服务商 | 主密钥变量 | 备用变量前缀 |
|---|---|---|
| 默认 | `FORGEPILOT_MODEL_KEY` | `FORGEPILOT_MODEL_KEY_` |
| 额外服务商 `quality` | `FORGEPILOT_PROVIDER_QUALITY_KEY` | `FORGEPILOT_PROVIDER_QUALITY_KEY_` |

每个服务商最多配置 3 个备用名称。额外服务商的前缀包含其大写 ID。后缀只允许 1–16 位大写字母或数字，保留 `KEY` 和 `FILE`。匿名服务商不能使用备用密钥。启用后需提供主密钥和所有备用密钥，同一组内的值必须各不相同，长度为 8–65536 字节，限可打印 ASCII 且不含空格。缺失、重复或格式异常会阻止启动。配置中只保存名称，不能通过在线策略修改或读取密钥值。

### Linux 和 Docker

- 采用项目自带 Compose 时按 [实仓文件挂载](docker.md) 配置主密钥。上例的默认主密钥放在 `secrets/model-key`，通过 `FORGEPILOT_MODEL_KEY_FILE` 指定容器路径。`quality` 的主密钥放在 `secrets/provider-quality`。再创建下面三个同名文件，每个文件一把备用密钥，允许末尾换行。确保容器 UID 10001 可读。使用 `sh scripts/deploy.sh live up --secrets` 将目录只读挂载到主服务。内置 Compose 不会把新增的任意 `.env` 变量自动传入容器。

  ```text
  secrets/FORGEPILOT_MODEL_KEY_2
  secrets/FORGEPILOT_MODEL_KEY_3
  secrets/FORGEPILOT_PROVIDER_QUALITY_KEY_2
  ```

- 直接运行二进制时，可以在服务进程环境中注入每个备用名称对应的值，或在该名称后追加 `_FILE` 指定文件路径，同一把密钥只能选一种。配置里的名称始终不带 `_FILE`。两者都未设置时读取 `/run/secrets/forgepilot/` 下的同名文件。
- `-check` 和向导仅校验变量名。实际读取发生在实仓服务启动时。更换密钥后请在任务结束后重启服务，容器改动环境变量时需重建容器。修改 `model_key_envs` 会改变部署配置，原在线覆盖可能被清除并暂停调度，请复核后再恢复。

### 失败和用量

默认先用主密钥。完整收到未超限的 HTTP 401、403 或 429 拒绝且无可识别的生成用量时，在同一服务商内按配置顺序轮换，轮换阶段每把最多一次，共用本次请求的超时与并发名额。后续请求优先使用最近成功的密钥。目录读取中途切换时会从第一页重新读取，避免跨账户传递分页标记。每把密钥必须有权处理相同的仓库代码，并遵守服务商的账户和限流规则。

网络错误、超时、5xx、生成截断和 JSON 解析失败均不会触发同服务商换钥重发。完成轮换后最后一次明确返回 429 时，可以先按[角色退避设置](agents.md#角色限流重试)重试最后一把密钥。仍限流时可以切到已配置的备用模型，返回 403 则停止。若生成请求已经发出而[网络中断导致结果未知](call-recovery.md)，不会切到备用模型。主模型和备用模型仍分别预留额度。换钥按生成前被拒绝处理，只统计实际生成的用量，失败请求不另开生成预算。若网关对拒绝请求收费，请在网关另设支出限制并核对账单。

在「连接检查」查看密钥编号、当前首选、切换次数、鉴权失败和限流次数。主密钥为 #1，其余编号对应配置顺序。统计包含目录和生成请求，服务重启后清零。检查只查询已分配给角色的服务商目录，未使用的服务商只显示历史统计。该检查不会逐把验证全部密钥，也不发送生成请求。

## 检查目录与服务商费用

在[模型服务商](provider-center-ui.md)选择一个已部署服务商。只读汇总包括未分配角色的服务商，点击「读取目录」才向该服务商发起 GET。每次操作共用 8 秒，单把密钥最多 8 页，每页最多 2 MiB，适配器最多收集 4,096 个模型 ID，中心最多核对 1,024 个。遇到原生翻页标记按协议继续。兼容网关的未知链接不会被自动跟随。已识别的翻页提示、过滤和上限都会影响核对范围。静默截断、别名及生成权限只能通过服务商确认。

检查只返回统计与当前绑定的核对结果。密钥轮换后从第一页重读，空目录、不支持查询或格式有误的响应不会将该密钥标为首选。角色模型选择器与诊断也会过滤已识别的密钥。管理员可以用设置调整绑定，密钥本身仍由服务器管理。

首选密钥在检查过程中被其他请求切换，或在检查后发生变更时，已有匹配结果会失效。切回原编号也需要重新读取目录。只有失败尝试而首选未发生变化时，不会仅因切换计数增加而丢弃已有结论。修改绑定条件后，可按来源和轮次找出需要核对的行。

留存调用中的「限流重试」汇总角色在正常密钥轮换以外实际发起的额外请求。同一主调用只计一次，延迟含退避等待。该数字与密钥健康状态的限流响应次数含义不同。独立规划和备用模型不增加这个数字。

## 参数与调用记录

| 协议 | 请求 | 参数限制与用量 |
|---|---|---|
| `openai` | `POST /chat/completions` | 默认发送 `max_tokens` 与 JSON 对象格式。可按模型改为 `max_completion_tokens`，或选择 `text` 省略格式声明。按 `prompt_tokens` 和 `completion_tokens` 记录 |
| `anthropic` | `POST /messages` | 使用 [2023-06-01 版本](https://platform.claude.com/docs/en/api/versioning) 兼容既有模型。温度 0–1，不能与 Top P 同发。部分型号[只接受默认采样设置](https://platform.claude.com/docs/en/build-with-claude/thinking/reference/configuration)，建议留空。`response_format` 留空或选 `text`，依靠固定指令和本地校验约束 JSON。输入包含缓存读写 Token，输出采用 `output_tokens` |
| `gemini` | `POST /models/{id}:generateContent` | 允许短 ID 或 `models/ID`，ID 以字母或数字开头，可含点、下划线、连字符。默认声明 JSON MIME，`text` 会省略。输入采用 `promptTokenCount`，输出合计候选文本及思考 Token |

原生协议均使用角色的 `max_tokens` 配置生成上限，`token_field` 和 `reasoning_effort` 保持空白。不同模型支持的输出规模可能更小。所有模式仍要求返回唯一、完整的角色 JSON 结果。带未知字段或重复字段的答案、截断输出和未完成的工具请求会被拒绝。模型返回的思考块不进入角色结果。

用量缺失时使用字节估算。遇到 HTTP 401 或 403 请先核对凭据及模型授权。遇到 429 请核对限额与请求频率。错误信息不会包含上游错误正文。

角色表单按当前适配器可传递的字段调整。主备模型共享生成参数，只有两条路线都能使用的选项才适合配置。已填写但不再兼容的字段会保留并提示清空。目录查询仅确认模型 ID，无法判断具体型号与账户的全部能力。部分 [Gemini 型号](https://ai.google.dev/api/generate-content) 可能忽略采样参数，不确定时请留空。

## 缓存用量与计费

缓存单价只用于核算服务商已报告的 Token。配置价格不会向请求添加缓存控制指令，也不会创建、预热或延长第三方缓存。

| 协议与官方依据 | 输入总量 | 读取与写入 |
|---|---|---|
| [OpenAI Chat Completions](https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create) | `usage.prompt_tokens` | `usage.prompt_tokens_details` 下的 `cached_tokens` 和 `cache_write_tokens` 均已计入输入总量 |
| [DeepSeek 兼容服务](https://api-docs.deepseek.com/guides/kv_cache/) | `usage.prompt_tokens` | `prompt_cache_hit_tokens` 计为读取。同一读取量只算一次。`prompt_cache_miss_tokens` 仅用于核对，不代表缓存写入 |
| [Anthropic Messages](https://platform.claude.com/docs/en/build-with-claude/prompt-caching) | 将 `usage.input_tokens`、`cache_read_input_tokens`、`cache_creation_input_tokens` 相加 | 后两项分别是读取和写入。嵌套的时长细分不再重复相加 |
| [Gemini generateContent](https://ai.google.dev/api/generate-content) | `usageMetadata.promptTokenCount` | `cachedContentTokenCount` 是输入中已缓存的部分。此接口未提供可单列的写入量，因此不接受缓存写入单价 |

1.104.0 按原始响应判断本次是否提供缓存拆分。直连模型和配套 SDK 网关都保留明确上报的零值。未返回任一拆分字段时，SDK 内部默认的零不会作为命中数据写入明细。请到[Token 用量](reports.md#token-用量)按服务商或角色查看有拆分的调用占比。

普通输入量等于输入总量减去缓存读取和写入。读取和写入可以分别设置每百万 Token 的美元价格。某一项留空或填 0，按该路线的普通输入价计费。缓存细分缺失、不符合格式、彼此冲突或合计超过输入总量时，不使用未经确认的折扣。没有细分的兼容网关可继续使用普通输入单价。

例子采用假设单价。输入总量 100，其中读取 40、写入 20、普通输入 40，输出 10。若普通输入、读取、写入和输出的单价依次为 10、2、30 和 10 美元，则本次费用为 `(40 × 10 + 40 × 2 + 20 × 30 + 10 × 10) ÷ 1,000,000 = 0.00118` 美元。读取与写入合计 0.00068 美元，已包含在总额中。

每条路线使用一个读取价、一个写入价。不同缓存存续时间可能采用不同定价，详见 [OpenAI 缓存计费示例](https://developers.openai.com/api/docs/guides/prompt-caching/) 和 [Anthropic 缓存说明](https://platform.claude.com/docs/en/build-with-claude/prompt-caching)。如混用多档时长，建议按适用的较高单价设置预算。存储时长、阶梯价格、折扣及网关附加费仍需核对账单。

在「状态与诊断」里，可查看设置了缓存单价的启用路线数和留存实仓调用的读取、写入总数。没有相关配置或记录时省略此项。调用报表支持按模型和角色筛选。JSON 统计包含 `cache_read_tokens`、`cache_write_tokens`、`cache_read_usd` 和 `cache_write_usd`。Prometheus 的 `forgepilot_model_cache_tokens` 按 `operation="read"` 和 `operation="write"` 两组提供留存调用计数。缓存计数已经包含在输入总量内，不能再次相加。升级前的旧调用不会按新价格追溯重算。

## 验证边界

运行 `go test -count=1 ./internal/agent ./internal/pilot ./cmd/forgepilot`。测试覆盖本地模拟 HTTP 的三阶段调用、鉴权头、生成参数、模型分页与过滤、Token 计量、失败分类、拒绝重定向、密钥回显检测、异常 JSON、文件加载、切换及备用模型计费。测试不需要真实密钥。不同厂商的账户权限、实时可用模型、价格与第三方兼容差异仍需按实际部署核对。
