# 配置参考

独立目标拆解使用规划角色和已配置的服务商。SDK 网关[明确拒绝执行](goal-planning-ui.md#规划被网关拒绝)的请求不计费，无需新增配置。标记未执行的依据是网关回执，不能由用户填写。

1.78 的审查返修汇总上限为 16 KiB。每位角色的 `context_kib` 还要容纳其他必需输入和 JSON 转义。只要有后续角色的必需输入已确定放不下，就停止新的调用。详见[返修输入限制](agents.md#返修输入限制)。

部署脚本需要读取本地 `.env` 时，请取消导出 `COMPOSE_ENV_FILES` 与 `COMPOSE_DISABLE_ENV_FILE`。前者为非空值时会被拒绝。后者为空或为 `0`、`f`、`false`、`n`、`no`、`off` 时，脚本会在当前进程清除此变量，忽略大小写。其余值均会拦截。

只有首次启动演示且脚本新建 `.env` 时，脚本才会清除当前进程中的空 `FORGEPILOT_TOKEN`，让 Compose 读到新凭据。此操作不会修改父终端。后续若希望继续使用文件中的令牌，先在父终端运行 `unset FORGEPILOT_TOKEN`。请勿打印或分享该文件。

遇到存储故障时，系统设置页保留当前页面的输入并禁用写入。草稿仅在页面内存中。离开页面前先记录需要恢复的修改。修复存储后重新加载，核对生效值、历史版本和未领取的复审授权，再决定是否提交。

可选角色未启用且 `model` 为空时，保存和导入配置只校验实际填写的模型。启用规划、返修或自定义角色后，按照执行路径解析继承的模型 ID，再核对服务商格式及主备是否重复。例如，停用的规划角色只填写了备用模型 `writer-b`，此时主 Agent 可切换到 `writer-b`。若计划启用规划角色，请先换一个备用模型或明确指定不同的主模型。

从 1.67 起，`deploy.sh` 对照 `COMPOSE_PROJECT_NAME` 的终端导出值和 `.env` 明确写入的项目名。两个值不同会中止操作，包括终端导出空值的情况。文件中没有固定项目名、包含插值或无法明确识别时，仍交由 Compose 解析。脚本不会执行环境文件，也不会把冲突的值打印到终端。离线校验备份无需解析项目。

1.63 起，演示首装在需要自动创建 `.env` 时，将 `FORGEPILOT_PORT` 校验为一至五位十进制数字，范围为 0 至 65535。未指定或留空时保存 8080，0 代表由 Docker 动态分配。已有 `.env` 不会被重写。容器内端口仍为 8080。 首次创建文件时如已明确设置 `COMPOSE_PROJECT_NAME`，项目名也会一并写入。首字符须为小写英文字母或数字，其余字符还可用下划线、短横线。未指定时仍由 Compose 推导项目名。

1.62 继续使用 `model_routes[].max_attempt_usd` 作为单轮费用上限。合计恰好等于上限时无须手动调高预算。设为 0 或省略仍表示不限制本轮路由费用。每日预算和角色上限仍分别校验。 首选组原先因舍入误差回退，并且每日上限低于修正后的报价时，继续回退到默认组。不会根据当天剩余金额切换模型。

执行历史以读取时生效的在线设置为比较基准。1.61 按顶层设置项汇总差异，例如某个角色更换了主模型时只列出“Agent 角色与模型”。本次没有增加配置参数。

1.60 在实仓任务领取时记录生效的设置引用，无需新增设置。执行历史中的版本为系统设置版本，与控制器的发行版本不同。旧版本被清理或部署配置改变后，对应记录可能显示为已不可查。

## 重审授权与设置

`workflow.pause_review_failure` 控制审查服务临时故障时是否暂停整单重试。1.89 起，SDK 网关在执行前明确拒绝且不可自动重试时，无论此项是否启用都停止，并在满足保留条件时提供[单次重审](agents.md#单次重审)。HTTP 429 等暂时拒绝仍按原配置处理。没有新增密钥或环境变量。

1.101.1 起，审查回复缺少有效结论时，即使 `workflow.pause_review_failure` 关闭且还有自动重试次数，也会停止自动派发。未新增设置。先按[审查结论与重试](agents.md#审查结论与重试)核对记录。

1.90 起，测试通过后若审查输入在本地检查中超限，任务会停止并尝试保留补丁，不受上述开关影响。检查 `agents.reviewer.context_kib` 和本轮启用的审查专家。固定指令、仓库模板、角色指令和 JSON 转义都会占用空间。单个角色可配置 8 至 256 KiB，0 沿用默认值。若超过最大可用空间，请拆分任务。已有 PR 返修保留原意见，不另存补丁。

实仓管理员保存有效修改、恢复默认值或回滚会使未领取的单次重审授权失效，已暂停但仍在排队的任务也包括在内。保存前页面会显示受影响数量。若只想保留当前授权，请取消保存。已领取的任务继续使用派发时的配置。设置没有实际变化时不会撤销授权。

保存成功后，在变更历史查看数量，到相关任务查看生效的配置版本。原补丁和已有费用仍在，需要重新核价并单独确认后才能再次排队。仅回滚到原来的设置不会恢复已撤销的授权。

1.58 复用现有的 `repositories`、`disabled_repos` 和 `scanners` 设置。启停仓库或来源后，正在确认全部范围的用户须重新选择。已存在的定时计划按实际触发时的配置执行。

1.57 继续执行每条规划建议 4096 字节、合计 16 KiB 的限制。汇总不按角色平均分配。单角色 `context_kib` 校验还需要计算序列化后的其他输入。两种限制独立生效。

在 `agents.specialists[]` 可设置 `advice_from`。[多角色示例](../examples/multi-agent.json)中，接口分析接收 `["规划"]`，回归复审使用 `[]` 关闭直接建议。省略此字段时仍接收此前已完成的全部批次。禁止 `null`、重复名称、未知来源和无法保证先完成的角色。`sources` 筛选任务，`depends_on` 决定执行顺序，三者分别生效。详见[角色约束](orchestration.md#选择规划建议)。

从 1.56 起，维护脚本直接用目标控制器核对部署设置指纹。监听地址和数据目录不参与这个比较。实际部署策略发生变化时，程序清除在线覆盖及其历史。若先前有在线覆盖，还会暂停调度。仅更换密钥文件不会改变部署策略。请另行核对凭据是否生效。

1.55 不增加环境变量。回退后的部署目录、Compose 项目名、数据卷、模式和 `--secrets` 选项共同决定能否沿用已核对的镜像。切换项目需要独立核对备份、镜像与配置，不能只复制回退选择记录。

`FORGEPILOT_RUNNER_PROBE` 只影响独立执行器的部署预检、启动与日常健康检查。Compose 默认 `engine`，直接运行 `forgepilot-runner` 未设置时使用 `cli`。其他值会阻止就绪。不会通过控制台下发该变量。详见[部署说明](deployment.md#执行器启动失败)。

1.54 的预算提示包含首轮、返修及其单次重审的独立预留。已有配置仍按完整任务校验最低必要日预算。若需要保留单次重审能力，请特别核对[独立重审的模型路由](model-routes.md#重审如何独立选路)。无需新增配置。

1.53 的[知识库返修记录](knowledge.md#检索返修记录)沿用已启用仓库、当前允许路径和排除路径，不增加配置项。缩小路径范围后，涉及原路径的历史会从该筛选结果和计数中消失。

1.52 在派发前预览及运行中复用角色的 `context_kib`、已解析的模板和当前仓库规则。配置单位为 KiB，按实际 UTF-8 与 JSON 转义开销检查。若任务页提示上下文不足，检查当轮所有适用角色的上限。增加上下文可能提高预留费用，仍应核对供应商模型的 Token 限制。

1.51 沿用 `workflow.pause_review_failure`、连续失败上限和仓库级文件限制。服务停止时已确定的结果也遵循这些设置。修改设置不会恢复已使用的重审授权。

1.50 没有新增配置。独立审查明确要求修改时沿用返修和连续失败限制。`workflow.pause_review_failure` 面向符合条件的审查服务暂时不可用场景，不会把明确退回转成复用原补丁的单次重审。

1.49 沿用现有工作流、模型路由和管理员权限，无需新增配置。待结算信息由登记的角色和模型生成。修改设置只影响后续派发，当前执行仍显示原来的选择。

1.48 的独立详情页不需要额外设置。访问范围取决于当前登录身份和仓库授权。点击新标签页图标时不会复制当前标签页的会话。使用浏览器允许的剪贴板权限即可复制任务链接。

1.47 不新增配置项。排队任务的[执行计划](task-queries.md#本轮执行计划)读取已生效的 `agents`、`model_routes`、`workflow`、`repo_policies` 等设置。仓库可收紧测试时间和审批要求。修改在线设置后刷新详情，在派发前核对，已被领取的任务仍按领取时配置执行。

1.46 新增仅供主机维护命令读取的环境变量 `FORGEPILOT_ROLLBACK_VOLUME`，默认不设置。仅在旧版回退清单缺少卷名、原控制容器已移除且当前数据不足以确认来源时使用。取值是已核实的 Docker 实际卷名，区分大小写，不能只填 Compose 逻辑键 `data`。在单次命令前赋值，写入 Compose 的 `.env` 不会自动传给主机维护脚本。详见[升级和回退核对](deployment.md#升级和回退核对)。

1.45 的[单次重审](agents.md#单次重审)恢复不需要新开关。原有的 `workflow.pause_review_failure` 决定独立审查临时出错时是否提前停止整单重试。已经进入单次重审的任务在复测前遇到快照限流时，始终需要重新确认费用。

1.44 的[排队原因](task-controls.md#查看排队原因)使用已保存的全局、仓库及角色配置。没有新增参数。未保存的预算草稿不会影响派发检查，确认设置后可刷新任务详情核对。

1.43 的 [GitHub 请求限流](github.md#请求限流)由实仓客户端自动处理，无需配置。截止时间跟随服务数据目录，更换令牌或 GitHub App 后同卷仍沿用原等待时间。请保持宿主机时钟同步。此规则与模型服务商的 429 重试及控制台的访问频率限制分别生效。

1.40 接入向导的镜像来源只改变最后一步的操作说明。两种方式导出的 `config.json` 一致。向导单独列出测试镜像，供管理员核对镜像来源与离线依赖。示例项目名和端口只用于新环境，请按实际部署调整 `COMPOSE_PROJECT_NAME` 和 `FORGEPILOT_PORT`。

1.39 的分层视图按原目标的前置关系计算，无需调整配置。模型响应有冲突时按[未确认调用](call-recovery.md#模型响应含有冲突字段)核账，已配置的自动重试与备用模型不会强制继续这一轮。

1.38 的[侧栏分组](navigation.md#整理侧栏)仅在当前浏览器按站点保存。键 `forgepilot-ui-groups` 只记录手动收起的分组，清除站点偏好后默认全部展开。共用浏览器配置时会共用布局，角色与仓库访问权仍按当前身份计算。

1.37 增加显式部署参数 `--prebuilt`，用于 `doctor`、`up` 和 `upgrade`。每次操作单独指定，不写入模型设置、状态卷或 `.env`。默认保留本机构建。原版 Compose 通过 `COMPOSE_PROJECT_NAME` 确定服务镜像标签与卷名，原部署必须保留原项目名。首次安装参阅[使用预构建镜像](docker.md#使用预构建镜像)。

1.36 的费用分析跟随既有模型单价、预算与访问范围。历史金额取自记账记录，调价不会重算历史。过滤时段、分组与明细分页临时保存在当前页面，不改变调度额度。示例配置及环境变量无需修改。

1.30 延续 `issue_label`、`scanners` 与仓库权限配置。停用 Issue 来源后，已固定提交的任务在新的写入前也会检查当前授权。升级时校验现有凭据挂载、沙箱 CPU 和测试镜像，无需新参数。

1.29 管理员可在 `#/runner` 对照在线 `workers` 和部署上限。测试槽位由 `sandbox.slots` 决定，省略时使用部署文件生效的初始并发数。在线增减任务并发不会重设槽位。沙箱 CPU、内存、进程上限与镜像集合随部署生效。页面自动刷新开关仅影响当前页面的读取频率，不改后台检查周期。

1.28 的侧栏设置页面共用原有在线草稿，保存时仍整体校验。Issue 列表没有同步开关。实仓中已批准但未写入分支的 `ready` 任务重新派发时使用当前 `issue_label`、`scanners` 与仓库配置，见[审批后的来源复核](discovery.md#批准后核对-issue)。

1.23 的[发布文件重叠](github.md#发布文件重叠)检查在实仓自动生效，即使全局和仓库都未要求人工审批也会拦截。有工作进程占用目标路径时，执行中的新补丁可能提前停止，普通自动重试次数不会放开此限制。无需新增配置、密钥或容器。

1.20 引入[角色限流重试](agents.md#角色限流重试)。在 `agents.main`、`reviewer`、`planner`、`repair` 及 `specialists[]` 内分别设置整数 `rate_limit_retries`（0–2，默认 0）和 `retry_delay_seconds`（0–60 秒，启用后 0 等同 2 秒）。次数为 0 时只能省略等待或填 0。两项均拒绝 null。工作流级同名等待字段仅控制任务级重试，范围不同。配置可在线保存、导出和回滚。完整示例见[多角色部署](../examples/multi-agent.json)。

1.19 的 PR 身份核对和 GitHub 限流处理随实仓模式启用，无需改动现有配置、容器或环境变量。旧记录预览和确认沿用工作流的 PR 轮询超时。两个请求均只读 GitHub，不使用模型额度。仓库须已启用，基准分支与原任务一致。见[旧 PR 核对](github.md#核对旧-pr)。

1.18 的实仓备份核对由维护脚本随还原写入，没有在线开关，无需新环境变量。普通升级会保留有效授权。还原实仓后，重新核对部署密钥、在线覆盖、仓库范围与预算。若还原的基础配置摘要与当前部署不符，仍按原规则清除旧覆盖并暂停。普通还原和显式旧版回退的区别见[离线恢复](deployment.md#离线恢复)。

使用 [最小实仓示例](../config.example.json) 或 [多角色示例](../examples/multi-agent.json)。用 `forgepilot -config config.json -check` 校验，未知字段会被拒绝。默认值由 [Defaults](../internal/pilot/config.go) 给出。

1.10 的实仓调用登记默认生效，无需新增环境变量或密钥。登记与任务使用同一个持久卷。部署时请遵循[升级与回退说明](deployment.md)，发生异常退出后按[中断核账指南](call-recovery.md)检查估价。

1.11 起部署 JSON 与在线覆盖按文档所列大小写拼写配置字段。每个对象的字段名只能出现一次。使用合法 UTF-8，避免单独的 Unicode 代理转义。扩展维护脚本时请保留同版本的字段清单。

1.17 沿用 `workflow.poll_timeout_seconds` 限制单次 PR 状态读取过程，包括对可能触发返修的反馈复核。全局和仓库的 `manual_ci`、`manual_review`、`manual_conflict` 任一匹配就暂停自动返修。未能确定是否冲突且已要求人工处理冲突时，其他反馈也不会触发自动生成。详见[返修前核对](github.md#返修前核对)。

1.16 不增加发布配置项。实仓使用已有 GitHub App 或 PAT 核对发布身份，保留正文中的受管内容和回执注释。先读[发布恢复规则](github.md#发布和故障恢复)，切换发布账号前请确认没有待处理的任务分支。

1.14 的[服务商中心](provider-center-ui.md)读取现有部署值、角色与模型路由，无需新增配置。控制服务在加载密钥后检查配置中的字符串和映射键。单独配置的模型密钥在长度达到 8 字节时检查子串，更短的只检查整个字段相同的情况。轮换池按子串检查。出现冲突时从部署文件、模板或在线设置移除误填值，并轮换已暴露的密钥。仅当前加载的模型凭据参与比对，离线 `-check`、尚未加载的候选凭据和已经撤销的旧值不在范围内。不要把密钥放入普通字段。

1.13 的[本地账户](user-accounts.md)使用原有 `FORGEPILOT_TOKEN` 或 `FORGEPILOT_TOKEN_FILE` 启用管理入口。无需修改模型配置或向 Compose 传入用户密码。账户按模式保存在状态卷，在线设置导出不包含账户、邀请码、密码和会话。

合并请求列表无需新增配置。「核对原 PR」使用当前仓库凭据与工作流 PR 同步超时，遵守仓库停用、路径范围及 GitHub 冷却限制。不会变更自动返修策略。

## 启动凭据

从 1.32 起，`FORGEPILOT_TOKEN` 或 `FORGEPILOT_TOKEN_FILE` 的值只能包含可打印 ASCII 字符，不允许首尾空白。文件末尾的回车和换行会被移除。实仓、非本机监听及 `-doctor` 要求至少 24 个字符。建议使用 32 字节随机值的十六进制表示。实仓的 GitHub 令牌和 App 参数互斥，切换方式请参阅 [GitHub 接入](github.md)。这些凭据在启动时读取。原路径下替换文件后按[凭据轮换流程](deployment.md#同路径更新密钥和配置)重建服务并确认新值生效。

## 任务发现的有效设置

1.35 勾选入队跟随相同的仓库、来源、工作流和每日任务限额。单批最多选择预览中的 100 项，保留最近 128 批成功记录。两者是当前接口和存储上限，无需新增配置。预览只在当前服务进程内有效，升级或重建后请重新预览。已成功的提交仍可以原请求核对。

[任务发现](discovery.md#预览单仓候选)复用当前仓库开关、扫描器、路径范围、Issue 标签和工作流的扫描超时与上限。设置里的 `workflow.scan_limit` 为 0 时不单独限制本批数量，仍受 `daily_tasks` 约束。手动预览没有定时计划，故不应用某条 Cron 独有的上限。调度暂停期间仍可预览。还原待核对时不能预览。无需新增环境变量。

## 生效顺序

内置基础值 → 部署 JSON → -listen 与 -data 覆盖路径 → 已保存的在线策略 → 角色参数。角色独立选择服务商，不继承主角色密钥。仓库与全局并发、预算取更严格限制，不能扩大已有范围。领取后冻结参数；发布检查当前与领取时的审批要求。仅部署参数需要重启，在线参数可热更新，历史与重置见 [控制台](console.md)。

| 参数 | 缺省及约束 | 生效方式 |
|---|---|---|
| mode、listen、data_dir | demo 或 live，默认 demo、127.0.0.1:8080、data | 部署 |
| repositories | 实仓非空。每项 name 为 owner/repo，base 为基准分支，paths 为相对目录或文件，test_image 和 test_command 指定镜像和参数数组。可附 workers、daily_usd 收紧每仓额度 | 部署 |
| disabled_repos | 已配置仓库名数组，默认空 | 在线 |
| workers、model_concurrency | 任务并发 1–64 默认 2，单模型并发 0–64 默认 0，0 不额外限制 | 在线 |
| daily_tasks、daily_prs | 各 1–1000000，默认 20、5。UTC 零点重置。更新原 PR 不占新名额。实仓任务通过审查时若已满额，保留补丁并[等待审批](task-controls.md#新-pr-名额与审批) | 在线 |
| timeout_minutes、max_retries | 1–180 分钟、0–8 次，默认 20、2 | 在线 |
| scan_minutes、poll_minutes | 自动扫描 0–525600 默认 0 关闭，PR 轮询 1–525600 默认 5 | 在线 |
| issue_label、scanners | 默认 forgepilot 与 issue、todo、duplicate、missing_test。实仓使用单个不含英文逗号的标签。关闭 issue 也会阻止已入队 Issue 任务的后续模型调用，见[核对规则](discovery.md#调用模型前核对-issue)。ci、fixme、missing_doc 须主动选择，空数组只接受主动任务 | 在线 |
| max_files、max_lines、require_approval | 1–50、1–5000、布尔值。内置默认 5、300、false。实仓示例启用人工审批。始终草稿 PR 和人工合并 | 在线 |
| model_endpoint、model_protocol | 默认地址实仓必填，协议 openai、anthropic、gemini、[agent_sdk](providers.md#云端-agent-sdk)。SDK 的 model 和 review_model 使用已部署别名，支持带指纹的[固定别名](providers.md#固定云端-agent)。必须配置网关令牌并核对[各角色价格](providers.md#切换别名和计价)。HTTPS 或本机回环 HTTP | 部署 |
| model_providers | 最多 8 个额外服务商，每项 id、endpoint 及可选 protocol、anonymous。凭据单独注入 | 部署 |
| model_key_envs | 按 default 或服务商 ID 声明最多 3 把备用密钥的变量名，详见 [服务商配置](providers.md)。不含密钥值 | 部署 |
| model、review_model | 实仓编码模型必填，未设置审查模型时继承主角色的有效模型，均为单行 ≤256 字节 | 实仓在线 |
| input_per_million_usd、output_per_million_usd、daily_usd | 每百万 Token 美元单价实仓必填，总预算默认 10 美元。均须大于零且 ≤10 亿。预算须足够预留一次 | 在线 |
| agents | 角色、模型与指令见下文 | 在线 |
| 工作流模板 | [试算](workflow-templates.md)不会写入配置，应用并保存后使用现有 agents 字段记录指令和子角色。对全部仓库生效 | 在线 |
| prompt_templates | 全局可复用的[附加指令](prompt-templates.md)。最多 24 条，总正文 36 KiB，每个角色可通过 prompt_template 指向其中一个 ID。单项正文最多 4000 字节，与角色自己的 prompt 组合不超过 6000 字节 | 在线 |
| repo_policies | 最多 256 条，默认空数组。按部署的 repo 名称收紧审批、补丁和测试限制，引用角色附加模板。详见[仓库策略](repository-policies-ui.md) | 在线 |
| model_routes | 最多 32 条。按仓库、来源及 complexity 选择模型。max_attempt_usd 为单轮预估上限，0 或省略表示不设规则上限。显式单价不得低于角色有效单价。见[路由字段及示例](model-routes.md) | 在线 |
| repositories[].exclude_paths | 最多 128 个相对路径，排除项优先。目录以 / 结尾，测试沙箱同样排除。见[目录和文件规则](path-policy.md) | 部署 |
| workflow | 超时、分支、扫描及人工介入策略见下文 | 在线 |
| workflow.repeat_failure_limit | [连续失败保护](repeated-failures.md)。省略取 2，0 关闭，接受 2–9 的整数。与总重试次数同时生效 | 在线 |
| sandbox | CPU、内存、临时目录、进程及执行槽位见下文 | 部署 |

## 长期目标列表

搜索与进度筛选只影响当前页面。每页 20 个目标，打开列表时每 3 秒核对一次状态，页面转到后台或进入编辑时暂停。此处的刷新与仓库自动扫描、PR 同步周期各自独立，无需调整部署配置。 开发分支超过 20 个可见目标时按需展开详情，沿用原有仓库权限和路径规则。


## 核对模型绑定

管理员可在[模型服务商](provider-center-ui.md)中核对现有 `agents.specialists[].when`、`sources` 和 `model_routes[]` 条件，无需增加参数。单独启用 `agents.repair.enabled` 后，主 Agent 的编码绑定只用于首轮，返修角色只用于返修。未单独启用时，主 Agent 可承担两轮编码。保存条件后刷新列表，按需重新读取目录。

## 预算金额

所有上限均使用美元。JSON 中填写数值，拒绝 `null`、数字字符串和读入后会变成 0 的非零数，例如 `1e-900`。`0e-900` 仍是明确的 0。

| 所在位置 | 设为 0 时的行为 |
|---|---|
| 全局 `daily_usd` | 不能用 0 取消每日上限，实仓必须能预留至少一次执行费用 |
| 仓库 `daily_usd` | 共享全局上限 |
| 角色 `daily_usd`、`attempt_usd` | 不单独限制角色每日或单次费用 |
| 模型路由 `max_attempt_usd` | 不单独限制这条路由的单轮费用 |
| 实仓默认输入与输出单价 | 必须大于 0 |
| 角色与备用模型的普通输入和输出单价 | 继承原有定价 |
| 角色与备用模型的缓存单价 | 使用该模型的普通输入单价 |
| 模型路由覆盖的单价 | 保留对应角色的原有规则 |

输入、输出、缓存读取和缓存写入单价均按每百万 Token 计价。省略可选单价或填 0 可以继承，`null`、数字字符串、`1e-999` 等读成 0 的非零金额会被拒绝。若路由试算要求修正默认单价，请先修正「模型与预算」的输入，再判断仓库预算是否足够。见[路由配置](model-routes.md#配置规则)。

在线设置仅提交改动项，省略顶层字段保留当前值。角色组整体保存，省略角色的单次或每日上限表示取消对应角色限制。


## 角色与工作流

`agents.specialists[].sources` 可选，填写一个或多个[任务来源](orchestration.md#按来源选择角色)。与 `when` 同时生效，省略表示所有来源。管理员可在线修改，保存后新领取的尝试生效，无需重启。[多角色示例](../examples/multi-agent.json)只在手动、长期目标和 Issue 的首次编码前执行接口分析，回归测试复审仍覆盖所有来源。

`rate_limit_retries` 只用于允许重试的限流响应。若生成响应超过 256 KiB 或读取中断，增加该参数也不会让系统重新发送。先按[中断处理](call-recovery.md#非-200-响应报告用量)核对费用。

角色和 fallback 可分别配置 cache_read_per_million_usd 和 cache_write_per_million_usd，以每百万缓存 Token 美元计。各自为 0 或省略时按该路线普通输入单价，Gemini 仅支持读取。预留时取该路线三种输入单价的最高值。见 [缓存计费](providers.md)。

[定时扫描](schedules.md) 由管理员单独维护，独立于 scan_minutes。两个机制都遵守启用的扫描器、仓库范围、任务去重、暂停与额度限制。默认无 Cron 计划。`workflow.scan_limit` 是所有扫描的单次全局新增数上限。每条计划可在「定时扫描」调整 `max_new_tasks`，单独保存在卷内，不能写入部署 JSON。两者均为 0 至 10000 的整数，拒绝 null。0 或省略表示该层不限制，多个正值取最小。到期时生效，单计划开关和限额独立于全局设置版本回滚。详见[生效示例](schedules.md#单次新增上限)。

`daily_tasks` 是共享的每日入队上限。若当日可用 1 项，即使单次上限为 10，定时扫描也最多新增 1 项。若当日可用 0 项，Cron 跳过仓库读取并保留分钟记录。调高限额不重跑已领取的分钟。见[每日任务名额](schedules.md#每日任务名额)。

- agents.main 与 reviewer 分别为编码和独立审查。planner、repair 另带 enabled，默认关闭。specialists 最多 6 个，name 唯一且不超过 64 字节，stage 为 plan 或 review，enabled 控制启用。when 为 first、repair 或空。parallel 控制并行，depends_on 指向同阶段之前的角色名称。见 [编排规则](orchestration.md)。
- 每个角色可覆盖 provider、model、prompt、temperature、top_p、reasoning_effort、token_field、response_format、max_tokens、context_kib、timeout_seconds 和输入输出单价。prompt 为附加指令，最多 6000 字节。温度 0–2、Top P 0–1，显式 0 有效。max_tokens 0–65536，context_kib 为 0 或 8–256，timeout_seconds 0–1800，0 继承默认。推理强度可空或 minimal、low、medium、high、xhigh。协议限制和 Token 字段见 [服务商](providers.md) 与 [Agent 参数](agents.md)。
- 角色 fallback 为备用 provider、model，可独立覆盖 input_per_million_usd 和 output_per_million_usd。显式授权其读取同一代码。仅暂时性故障最多切换一次。备用费率未填时沿用本角色实际费率。角色 max_concurrency、daily_usd、attempt_usd 默认 0 不另设限制。
- `workflow.goal_context_files` 可在线修改，0 至 8 的整数，省略或 0 表示关闭。值为 1–8 时，实仓目标的规划和编码会优先考虑至多该数量的直接前置改动路径，仅用于同分排序。领取时生效，保留当前模型上下文上限。见[使用前置任务文件](goals.md#使用前置任务文件)。
- `workflow.pause_review_failure` 是可在线修改的布尔值，默认 false。开启后，未发布的实仓任务若通过测试且独立审查仅发生临时服务故障，立即停止整单重试。关闭时，整单次数耗尽后仍会尝试保留候选。可在[任务详情](agents.md#单次重审)核对费用后提交单次复测和重审。配置发生变化会撤销已排队的重审授权。 独立审查等待并发名额超时会单独停止自动重写，此开关不影响该保护。
- workflow 的 retry_delay_seconds、retry_cap_seconds 默认 5、320，上限 3600、86400。scan_timeout_seconds、poll_timeout_seconds、test_timeout_seconds 默认 180、45、900，上限 220、120、900。0 取默认。scan_limit 单轮上限 0–10000。branch_group 最多 48 字符，pr_title_prefix 最多 80 字节，pr_body_suffix 最多 4000 字节。manual_ci、manual_review、manual_conflict 各自控制是否遇到相应反馈即暂停自动返修。1.41 起可用 manual_unexplained_ci 仅限制[无诊断或启动失败的 PR 检查](github.md#没有诊断信息的失败检查)。布尔值，默认 false。任意层级开启 manual_ci 时，所有 CI 失败均交给人跟进。
- sandbox 的 cpu 省略或为 0 时按 2 核运行，显式范围 0.25–16。1.27 起向导与样例显式使用 1 核。实际配额不能超过 Docker 主机可用 CPU 核数。memory_mib 默认 1024，范围 256–32768。pids 默认 256，范围 32–4096。workspace_mib 默认 128，范围 32–16384。tmp_mib 默认 768，范围 64–32768。slots 为 1–64，默认继承部署 workers。0 代表使用原默认值，在线编辑不能更改这些项。

## 仓库策略字段

每项必填 `repo`，须精确匹配已部署仓库，不得重复。可选 `max_files`（0–50）、`max_lines`（0–5000）、`test_timeout_seconds`（0–900）。省略或 0 表示继承，正数与全局有效值取较小值。`require_approval`、`manual_ci`、`manual_unexplained_ci`、`manual_review`、`manual_conflict` 分别与全局值取逻辑或，默认 false。

`code_prompt_template` 对主 Agent 和独立返修角色生效，`review_prompt_template` 对内置审查角色生效。缺省或空字符串表示不追加。依次拼接角色模板、角色附加指令和仓库模板，非空段以两个换行分隔。相同模板 ID 仅使用一次。每个组合上限 6000 UTF-8 字节，包括停用角色。详见[部署示例](../examples/multi-agent.json)。

在线提交 `repo_policies` 会替换完整数组。省略保留当前值，显式 `[]` 清空所有仓库策略，恢复部署默认值会重新使用部署文件的配置。不接受 null。更改测试命令、授权范围或密钥仍需部署权限。

## 凭据与服务器

使用 [GHCR 预构建镜像](docker.md#从-ghcr-拉取镜像)时，控制面和执行器须来自同一版本与提交。1.91 的配对检查只使用本地镜像信息，无须添加配置项、访问令牌或数据库字段。

1.93 起接入向导可用正式版本号生成 GHCR 命令。1.98 起也接受 Actions 预览标签。镜像标签和来源仅在当前向导打开期间保留，不参与配置校验、导出和运行时覆盖。实仓项目名需在部署目录的 `.env` 里单独固定。

- `FORGEPILOT_LOG_FORMAT` 可选 text 或 json，`FORGEPILOT_LOG_LEVEL` 可选 debug、info、warn、error、off。默认 text 和 info，重建服务后生效。详见[日志说明](logging.md)。
- [独立目标规划](goal-planning-ui.md)要求正式环境启用 `agents.planner.enabled`。使用该角色的服务商、主模型、价格和预算。使用固定的任务拆解指令。可对单次预览勾选 1–8 个索引文件名，不能通过配置默认开启。系统指令与 JSON 用户内容合计限制 8 KiB，输出最多 4096 Token，超时最多 90 秒。角色配置更低的输出或超时上限时按较低值执行。该入口不应用附加提示、备用模型或轮换密钥，只使用主密钥。

实仓如需事件驱动扫描，设置独立的 FORGEPILOT_WEBHOOK_SECRET 或 FORGEPILOT_WEBHOOK_SECRET_FILE。32–256 字节，禁止空白和控制字符，密钥须与其他用途分开。默认不启用，部署前请阅读 [Webhook](webhooks.md)。

环境变量见 [.env.example](../.env.example) 与 [Docker 指南](docker.md)。FORGEPILOT_TOKEN、FORGEPILOT_MODEL_KEY、FORGEPILOT_GITHUB_TOKEN 支持对应 _FILE。App 使用 FORGEPILOT_APP_ID、FORGEPILOT_INSTALLATION_ID 与 FORGEPILOT_PRIVATE_KEY_FILE。额外服务商使用 FORGEPILOT_PROVIDER_大写ID_KEY 或其 _FILE。禁止把密钥写入 URL、指令、命令、输入文本或角色导出文件。
