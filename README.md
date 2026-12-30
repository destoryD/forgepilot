# ForgePilot

[![CI](https://github.com/destoryD/forgepilot/actions/workflows/ci.yml/badge.svg)](https://github.com/destoryD/forgepilot/actions/workflows/ci.yml)
[![Compose](https://github.com/destoryD/forgepilot/actions/workflows/compose.yml/badge.svg)](https://github.com/destoryD/forgepilot/actions/workflows/compose.yml)

用 Go 构建的单机 AI 仓库维护服务。把有明确验收条件的小改动交给执行器，自动跑测试、独立审查并发布 GitHub 草稿 PR。维护者在 GitHub 上决定是否合并。

- 一个 Go 二进制文件内嵌中文看板和 JSON API，只有标准库依赖。
- 可同时管理多个仓库，支持手动提交、带标签的 Issue、定时扫描和 PR 状态轮询。
- 每个任务一个稳定分支。CI 失败、正式要求修改或基准冲突时，取新快照重新生成完整补丁，沿原分支更新。
- **系统设置**支持在线修改并发、限额、模型、扫描器、仓库开关与发布审批，提供变更历史、恢复默认值和连接诊断。
- **[Agent 控制台](docs/agents.md)** 可分别配置主 Agent、规划、返修、审查和最多 6 个自定义子 Agent。每个角色可单独选择模型、服务商、指令、推理与采样参数、超时及单价。
- **工作流细节** 支持扫描上限、测试超时、重试退避、分支分组、PR 标题前缀和正文附言。接入向导还可配置 Docker 资源上限。
- **运行报告**按仓库和时间查看任务趋势、PR 状态、失败分布与费用。可按筛选导出不含源码和日志的 JSON 摘要。
- 默认 `demo` 完全离线。启动 `live` 需要明确选择目标仓库、允许修改的路径、模型和测试环境。

### 1.46 使用指南

**升级前发现数据卷不一致。** 保留原容器、卷和备份。先核对 Compose 项目、控制服务的实际挂载和实仓配置文件路径。恢复原部署配置后再重试。见[升级和回退核对](docs/deployment.md#升级和回退核对)。

**模型返回了答案，任务却已停止。** 若同一响应也报告错误，系统会拒绝使用该答案，记录可确认的用量。先在「费用分析」和任务详情核对调用，再对照服务商账单决定是否重新执行。见[模型响应冲突](docs/call-recovery.md#模型响应含有冲突字段)。

**单次重审在复测前遇到 GitHub 限流。** 若详情提示已保留补丁，本轮未调用模型。核对变更与费用，重新提交[单次重审](docs/agents.md#单次重审)即可跳过规划和编码。如果详情仍显示「单次重审已排队」，请等待调度，无需再次确认。

**排队任务迟迟没有启动。** 实仓管理员从「任务看板」打开任务，在「排队原因」查看调度器当前遇到的首个阻碍，点击旁边的「刷新」重新核对。刷新不会重试任务或调用模型。显示满足条件时仍要等调度，其他任务可能先领走名额。详见[查看排队原因](docs/task-controls.md#查看排队原因)。

**GitHub 限流后任务一直在排队。** 管理员可打开「模型与预算 → 今日用量与额度」，查看预计可以继续请求的 UTC 时间。到时点击「刷新额度」核实。同一实仓数据卷上的重启和升级会保留等待时间。详见[GitHub 请求限流](docs/github.md#请求限流)。

**当天新 PR 名额用完了。** 如果另一个任务在你审查期间用掉最后的名额，请到「待审批」核对保留的补丁。现在就可以批准。它会等到 UTC 零点或限额提高后再核验，不会因为排队重新编码。基准提交变更可能导致重新生成并计费。详见[新 PR 名额与审批](docs/task-controls.md#新-pr-名额与审批)。

**临时试算串行配置。** 在「Agent 控制台」取消子 Agent 的「允许并行执行」，原先勾选的依赖会暂留在当前草稿中。改回并行即可恢复，保存串行配置则不保留。详见[角色编排](docs/orchestration.md#执行方式)。

**在 CI 没有给出原因时暂停自动返修。** 从「工作流 → 需要人工跟进的情况」开启「CI 失败均无诊断或明确启动失败」，也可以只在一个仓库开启。遇到这种情况，先去 GitHub 查看对应检查的注释和日志，再决定是否[重试原 PR](docs/github.md#没有诊断信息的失败检查)。默认关闭。

**在 Linux 上首次接入实仓。** 打开「部署与服务商 → 打开向导」，在最后一步选择「在线构建」或「已导入本地镜像」，按顺序预检、启动和核验。向导只生成部署说明和配置文件。若端口被占用，查看[启动状态与恢复步骤](docs/deployment.md#首次启动失败后检查服务)。

**找出目标卡在哪一步。** 从「长期目标」打开一个有依赖的计划，切换为[依赖分层](docs/goals.md#查看依赖和受阻原因)。点「定位」查看影响最多后续步骤的受阻源。下游任务会分别列出尚未完成的前置步骤和更上游的阻塞原因。

**精简左侧菜单。** 点组名收起不常用的入口，或用快速查找旁的按钮一键收起全部。按 Ctrl+K 输入页面或组名即可打开对应页面。书签也能自动定位，不会改掉手动保存的布局。详见[侧栏与快捷键](docs/navigation.md#整理侧栏)。

**已有可信镜像的 Linux 服务器**可以[离线安装或升级](docs/docker.md#使用预构建镜像)。导入对应架构的镜像，按部署项目名打标签，再执行 `sh scripts/deploy.sh demo up --prebuilt`。已有服务先暂停并备份，使用 `upgrade --prebuilt`。省略该选项仍在服务器上构建。

**找到费用最高的调用。** 从左侧打开[费用分析](docs/reports.md#费用分析)，选择时段和仓库，按服务商、模型、角色或仓库排名。点一组看每次调用的时间、Token、费用和关联任务。演示模式只显示模拟调用，费用为零。实仓金额来自留存记录，核账时请与服务商账单比对。

**先看候选，再决定是否入队。** 从左侧进入[任务发现](docs/discovery.md#预览单仓候选)，选择一个仓库和来源，点「预览候选」。页面显示可入队、已存在、超出名额和今日余量。预览不会启动 Agent。勾选要处理的行，核对标题后提交。仓库内容、配置或名额变化可能使预览失效。需要整批运行时，清空选择，单独确认「扫描全部匹配项」。[重试与旧版本兼容](docs/deployment.md#保留选择入队的回执)

**从通知追到每次调用。** 在「站内通知」打开任务，点「执行历史」，在同一个详情面板展开[逐轮调用](docs/attempts.md#单次调用明细)。可核对角色、备用切换、限流重试、用量、耗时及费用。Esc 返回任务详情，再按一次回到通知列表。

**轮换文件里的密钥。** 管理员先暂停调度、等待空闲并备份，替换同一路径的文件，然后按[维护流程](docs/deployment.md#同路径更新密钥和配置)运行 `sh scripts/deploy.sh live reload --secrets`。该操作短暂停机，保留当前镜像和升级回滚记录。

**核对今日额度。** 管理员从左侧进入「模型与预算」或直接打开 `#/models`，可查看每个角色的已记账费用、在途预留、剩余金额和调用并发。「刷新额度」保留正在编辑的配置。排队任务在详情中标出预计额度不足的角色。[如何定位排队原因](docs/allowance.md#核对今日额度)

**升级前检查凭据。** GitHub 令牌与 App 只保留一组。控制台管理员令牌须为可打印 ASCII 字符。请先完成[升级前检查](docs/deployment.md#版本兼容与索引)。

**选取规划所需的文件名。** 在「长期目标 → 新建目标 → 用 AI 拆分目标」中，可以从项目知识库勾选至多 8 条文件路径。默认关闭。先检查路径、模型和费用，确认后才调用模型。文件名也可能含有内部信息，请先看[发送范围与草稿找回](docs/goal-planning-ui.md#选择项目文件)。

**查看站内通知。** 左侧「站内通知」和右上角铃铛都进入 `#/inbox`，可以筛选未读、调整个人订阅、打开对应任务。权限范围根据登录身份确定。

**查看执行器。** 管理员点侧栏「执行器」可以查看排队、测试和单项暂停的任务数，对比任务并发上限与测试槽位。当执行器不可用时，页面显示最近一次检查结果和排查建议。[如何读懂执行器状态](docs/monitoring.md#执行器页面)

**侧栏直接切换页面。** 待审批和失败任务现在有各自的摘要，长期目标、Issues、合并请求、运行日志、Agent 和设置等都在主内容区展开。可前进、后退、刷新或复制[页面地址](docs/navigation.md)。查看任务详情后，原列表的筛选与页码会保留。

**实仓发布复核。** 侧栏 [Issues](docs/task-queries.md#issue-查询) 只展示本地关联记录。人工批准后，未写入分支的补丁复核失败会回到人工审批。任务中断后，系统仍会在推送分支和准备创建或更新 PR 前复核授权。见[适用阶段](docs/discovery.md#批准后核对-issue)。

**启动前检查。** `sh scripts/deploy.sh live doctor --secrets` 构建镜像，并用临时容器检查挂载、凭据、Docker 权限、CPU 与本地测试镜像。首次启动和升级停机前也会自动检查。新向导按 1 核生成配置，旧配置未指定 `sandbox.cpu` 时继续使用 2 核。见[部署预检](docs/docker.md#部署预检)。

升级前暂停调度，等待任务、规划与定时扫描结束，核对未完成的 GitHub 发布并备份卷。同步更新控制服务、执行器和整个 `scripts` 目录。1.31 沿用 1.24 的[格式 10](docs/deployment.md#升级到-124)，首次启动会备份格式 0 至 9 的原文件。普通升级保留用户与令牌，服务重启后需重新登录。1.6 之前的令牌仍有全部仓库权限，请审核并按需换发。

**控制 Issue 的模型费用。** 在「系统设置 → 扫描」指定一个 GitHub 标签，仅给允许自动处理的开放 Issue 加上它。现在每次模型请求前都会[核对来源](docs/discovery.md#调用模型前核对-issue)，关闭 Issue、撤掉标签或更改任务使用的正文会阻止后续调用。系统不会撤回已经发出的请求。审批已提交的补丁前，请再核对最新需求。

**跟踪批量维护结果。** 打开「[合并请求](docs/github.md#查找关联的合并请求)」，按仓库、状态和 Issue 编号筛选。为避免不必要的模型费用，返修失败后可以先点「核对原 PR」。若原 PR 已合并，这一步会更新任务并解除相应依赖。仍开放时，系统保留失败原因，是否返修由操作员决定。

**控制每轮自动维护的规模。** 在「定时扫描」选择一个仓库和来源，将「每次最多新增任务数」填为 `1`。例如 `0 9 * * 1-5` 在每个工作日 09:00 UTC 最多新增一项。要仅使用这条计划，请将间隔扫描设为 0，检查其他计划、Webhook 与原有队列，再启用计划。该上限只统计成功新增的任务，详见[计划限额](docs/schedules.md#单次新增上限)。

**批量维护同一仓库时，请先检查重叠文件。** 当两项任务改动同一路径，打开「任务详情 → 发布文件重叠」，先核对其他待审补丁和已发布的 PR。不同改动需额外确认，一样的待审补丁请退回一份。若另一项操作已经开始发布，先等待它完成或[核对发布结果](docs/github.md#发布文件重叠)。

**让后续任务找到前置改动。** 在「工作流 → 长期目标的前置任务文件」设置优先选用的文件数，建议先填 3。实仓任务根据[已合并的直接前置任务](docs/goals.md#使用前置任务文件)选择当前快照中的源码，相关性评分相同时优先。设置 0 可关闭。任务详情展示候选，Agent 调用展示实际纳入数量。

**保留已测试的补丁。** 在「工作流」勾选「独立审查暂不可用时，暂停整单重试」。遇到符合条件的临时故障，在失败任务详情核对基准、补丁和费用，提交[单次重审](docs/agents.md#单次重审)。系统重新测试并执行全部独立审查，发布前一定要人工批准。

**模型限流可按角色重试。** 进入「Agent 控制台 → 高级参数与附加指令」设置[限流重试](docs/agents.md#角色限流重试)。默认关闭。先给审查角色设置 1 次、等待 2 秒，试算核对超时和备用模型，再保存。已执行的规划、编码和测试不会因这次重试而重复执行。旧镜像不认识新增字段，回退前请查看[升级说明](docs/deployment.md#升级到-120)。

**旧 PR 需要核对。** 新发布的任务会保存 GitHub 仓库和 PR 的数字 ID。升级后，缺少身份记录的旧 PR 将暂停同步和返修。部署管理员可在任务详情对照原始发布记录[核对旧 PR](docs/github.md#核对旧-pr)。GitHub 限流期间系统会延后预检，诊断页面显示重试时间。

**还原实仓备份前先核对恢复点。** 还原会清除本地账户和委派令牌，保留审计，隔离旧事件，刷新待审批凭据。部署管理员须在看板核对 GitHub、账单和队列，逐项恢复仍要执行且已单独暂停的任务，再恢复调度。跨格式降级另有严格条件，详见[离线恢复手册](docs/deployment.md#离线恢复)。

| 目标 | 操作指南 |
|---|---|
| 看懂自动返修 | [返修前核对](docs/github.md#返修前核对)发现 PR 已关闭、合并或不再需要返修时，不调用模型。执行历史记录核对结果和实际费用 |
| GitHub 发布遇到断线 | 从任务详情查看[发布进度与核对流程](docs/github.md#发布和故障恢复)。创建或更新 PR 的请求结果未知时，重试只读取仓库，不重发请求 |
| 给关键仓库增加审批 | 在[仓库策略](docs/repository-policies-ui.md)选择仓库，收紧改动规模、测试时限及返修规则。可给编码与审查角色分别追加模板，在提示词库核对实际内容 |
| 查看服务商与模型可用性 | 管理员从[模型服务商](docs/provider-center-ui.md)核对角色、轮换密钥、用量及延迟。点击「读取目录」只查模型列表，使用生产模型前仍需核对生成权限 |
| 邀请团队成员 | 用管理员令牌打开「运行环境 → 权限与审计 → 本地账户」。按仓库分配只读、操作或审批权限。[激活与改密](docs/user-accounts-ui.md) · [身份与会话策略](docs/user-accounts.md) |
| 共享角色指令 | 在[提示词库](docs/prompt-library-ui.md)添加模板并分配给角色，预览真实组合文本后保存。独立目标拆解仍使用固定指令 |
| 请求发出后失去响应 | [核对已返回的用量或估算费用](docs/call-recovery.md)，再决定是否手动重试 |
| 按需求复杂度和费用选用模型 | 在[模型路由](docs/model-routes-ui.md)中试算首轮和返修成本。超过上限时改用原角色配置，仍超限则保留排队 |
| 查找失败阶段和模型调用 | [运行日志与查询条件](docs/execution-logs.md) |
| 进程中断后核对费用、决定是否重试 | [未完成的模型调用](docs/call-recovery.md) |
| 将需求拆成多个 PR | 在正式环境启用规划角色，进入[长期目标](docs/goal-planning-ui.md)查看估价。管理员确认后生成草稿，检查依赖并手动创建目标。也可免费找回最近成功的草稿 |
| 排查服务异常 | 用响应头中的请求编号查找[结构化日志](docs/logging.md)。控制服务和独立执行器支持文本或 JSON |
| 避免无效返修 | 实仓默认在相同补丁连续两次测试失败或被同一组角色退回后停止自动重试，可在[工作流细节](docs/repeated-failures.md)调整 |
| 查看大量历史任务 | 看板只加载摘要，打开任务再取日志和差异。外部客户端可按仓库、时间和状态[分页查询](docs/task-queries.md)，用[运行报告](docs/reports.md)核对费用 |
| 一次准备多条草稿 PR | 在新建任务中选择[批量创建](docs/bulk-ui.md)，或使用[批量 API](docs/bulk-tasks.md)。每个任务独立测试与审查，入队后仍受预算、并发和发布条件限制 |
| 预览工作流 | 在系统设置的[工作流细节](docs/workflow-templates.md)中模拟首次执行和返修，核对角色、费用和审批 |
| 多仓库分工和计费 | [签发指定仓库令牌](docs/access.md) · [排除文件和目录](docs/path-policy.md) · [按任务选择模型](docs/model-routes.md) |
| 管理排队任务 | [复制、标签、单项暂停与批量恢复](docs/task-controls.md) · [从清单拆分目标](docs/goals.md#从清单生成计划) |
| 在多个项目间安排工作 | [侧栏与快捷键](docs/navigation.md) · [长期目标与步骤依赖](docs/goals.md) · [仓库索引和历史检索](docs/knowledge.md) |
| 批量发现问题 | [扫描来源和文档边界](docs/discovery.md) · [按仓库设置 UTC Cron](docs/schedules.md) · [仓库并发和预算](docs/limits.md) |
| 定制模型调用 | [服务商协议与备用模型](docs/providers.md) · [角色库](docs/role-library.md) · [并行、条件和独立复审](docs/orchestration.md) · [模型与角色限额](docs/allowance.md) |
| 开放给团队 | [只读、操作和审批权限](docs/access.md) · [API v1](docs/api.md) · [Prometheus 指标](docs/monitoring.md) |
| 跟踪进度 | [GitHub Webhook](docs/webhooks.md) · [每轮执行与补丁历史](docs/attempts.md) · [运行报告](docs/reports.md) · [站内通知](docs/inbox.md) |
| 运维和升级 | [单机部署与恢复](docs/deployment.md) · [配置](docs/configuration.md) · [存储迁移](docs/database.md) · [架构](docs/architecture.md) |
| 验证适用范围 | [测试与已知限制](docs/testing.md) · [功能矩阵](TASKS.md) · [路线图](ROADMAP.md) · [变更记录](CHANGELOG.md) |

## Linux 服务器部署

启动需要 Docker Engine 和支持 `up --wait` 的 Docker Compose 插件，以及 util-linux 的 `flock`。备份、校验、升级和恢复另需 Python 3.8+。下面的命令启动离线演示，无需在宿主机安装 Go、Node.js 或数据库。私有仓库需要读取权限，也可以解压源码包后直接进入 forgepilot 目录。

```sh
git clone https://github.com/destoryD/forgepilot.git
cd forgepilot
sh scripts/deploy.sh demo
curl -fsS http://127.0.0.1:8080/readyz
```

首次启动时，如果没有 `.env` 且未提供令牌，脚本会生成权限为 0600 的 `.env`。在自己的电脑上运行 `ssh -N -L 18080:127.0.0.1:8080 user@server`，打开 [看板](http://127.0.0.1:18080)，使用服务器 `.env` 中的 `FORGEPILOT_TOKEN` 登录。将 `user@server` 换成实际 SSH 目标。

**[首次接入实仓](docs/docker.md#选择一种凭证方式)**。在同一个项目切换模式前，先执行 `sh scripts/deploy.sh demo down`，保留数据卷。按向导准备 `config.json`、测试镜像、`.env` 与文件凭据。完成 GitHub 授权、费用和审批设置核对后，在部署目录执行以下命令。

```sh
sh scripts/deploy.sh live doctor --secrets
sh scripts/deploy.sh live up --secrets
sh scripts/deploy.sh live status --secrets
```

单独执行 `doctor` 只做预检。实仓启动后可能访问 GitHub、调用付费模型并提交草稿 PR。仅使用环境变量且无需挂载凭据时，三条命令均省略 `--secrets`。已导入镜像的服务器见[预构建安装和升级](docs/docker.md#使用预构建镜像)。只有独立的 `runner` 服务挂载 Docker 套接字，Web 服务通过私有 Unix 套接字请求测试。

## 本地源码体验

需要 Go 1.24 或更新版本。克隆私有仓库时使用已授权账号。

```sh
git clone https://github.com/destoryD/forgepilot.git
cd forgepilot
go run ./cmd/forgepilot
```

打开 [本地看板](http://127.0.0.1:8080)，点击 **扫描仓库 → 全部样例 → 开始扫描**。打开任务行查看日志、修改文件和补丁。再次扫描相同样例会去重。可以暂停调度，再创建一个手动任务，观察排队和取消。

演示使用内置 Go 样例和固定补丁，实际执行扫描、队列、策略检查、Go 语法解析、非测试文件类型检查及持久化。手动演示任务统一修正收据拼写。模型审查和草稿发布均为模拟，不执行仓库测试、不访问 GitHub、不收费。演示数据保留在 `data/demo.json`。如需全新体验，用 `-data` 选择新目录。

```sh
go build -trimpath -o forgepilot ./cmd/forgepilot
./forgepilot -listen 127.0.0.1:9090 -data ./trial
```

Windows 使用 `go build -trimpath -o forgepilot.exe ./cmd/forgepilot`，运行 `.\forgepilot.exe`。按 Ctrl+C 停止服务。

## 从看板试用完整流程

1. 打开右上角 **系统设置 → 发布策略**，勾选发布前人工批准并保存。回到看板扫描全部样例。
2. 选择 **待审批**，打开一项检查补丁。批准会排队发布模拟草稿。要验证返修，选择 **退回修改**，填写意见，再点击 **重新执行**。
3. 打开 **批量**，选择本页同一阶段的任务进行归档或恢复。**运行报告**保留归档任务的统计。
4. 进入 **系统设置 → 部署信息 → 打开向导**，配置一个或多个仓库、测试命令、模型和预算，下载经过服务端校验的 `config.json`。向导不会修改当前服务。

更多操作及生效范围见 [设置、审批和运行报告](docs/console.md)。从 **系统设置 → Agent 控制台** 选择模型组合，在演示模式可先用固定样例检查角色顺序，之后用向导导出实仓配置。可参考 [单服务商配置](config.example.json) 与 [多服务商及自定义子 Agent 样例](examples/multi-agent.json)。

## 接入真实项目

先选一个测试仓库，推荐第一轮只开启 `issue` 扫描器，设置一个并发、一个草稿额度。当前为单进程部署，建议在专用 Linux 主机以普通用户身份运行二进制，使用可信的隔离 Docker 环境。

1. 按 [GitHub 接入指南](docs/github.md) 安装 GitHub App，建议仅授权目标仓库。细粒度 PAT 无法读取私仓 Checks，会阻止开放 PR 的完整同步和自动返修。建议对默认分支启用人工审查和必需 CI。不要赋予机器人绕过保护的权限。
2. 使用向导生成的 `config.json`，或复制 [config.example.json](config.example.json) 后替换仓库、分支、路径、模型地址、模型名和实际计价。目录必须以 `/` 结尾，单文件按完整仓库相对路径匹配。示例价格仅用于演示计算。
3. 准备能在断网环境完成测试的 Linux 镜像。示例适合只有标准库依赖的 Go 1.24 仓库。按项目需要换成已预装依赖的镜像或将依赖纳入仓库。镜像需带 `/bin/sh` 和 `tar`，建议固定镜像摘要。先在宿主机拉取，运行时不会自动下载。
4. 通过密钥管理器或进程环境注入下表中的值。不要提交私钥、令牌或真实运行数据。
5. Docker 部署按[上面的预检和启动步骤](#linux-服务器部署)操作。使用控制台令牌登录，选择**新建任务**或给目标仓库的 Issue 加上 `forgepilot` 标签后手动扫描。进入真实模式会向配置的模型服务发送代码片段和任务信息，可能产生费用并创建 GitHub 草稿 PR。

### 可选的本机 Go 启动

仅在直接运行本机二进制时使用此流程。需要本机 Go 和 Docker，凭据文件路径必须替换为本机可读的位置。若已下载向导配置，将文件放在项目根目录。缺少配置时可先复制样例，修改其中的示例值后再继续。

```sh
cp -n config.example.json config.json
```

确认配置、镜像名与环境变量正确后，以下示例使用指定的 Go 测试镜像。

```sh
docker pull golang:1.24-bookworm
go run ./cmd/forgepilot -config config.json -check
go run ./cmd/forgepilot -config config.json
```

`-doctor` 还会从部署环境读取凭据，使用独立执行器时需同时对执行器运行 `-doctor`。`-check` 只校验配置结构。它不会验证令牌、网络、模型兼容性或容器运行时。

| 环境变量 | 用途 |
|---|---|
| `FORGEPILOT_TOKEN` | 控制台 Bearer 令牌。真实模式或非本地监听时至少 24 个可打印 ASCII 字符。使用独立高熵值 |
| `FORGEPILOT_MODEL_KEY` | 模型服务密钥，支持无密钥的本地服务 |
| `FORGEPILOT_APP_ID`、`FORGEPILOT_INSTALLATION_ID`、`FORGEPILOT_PRIVATE_KEY_FILE` | GitHub App 认证三项 |
| `FORGEPILOT_GITHUB_TOKEN` | 备选 GitHub 令牌。与三项 App 配置互斥 |

模型接口使用 `POST {model_endpoint}/chat/completions`。地址应包含服务需要的版本前缀，如 `/v1`。每个角色可选用 `max_tokens` 或 `max_completion_tokens`，也可省略 `response_format` 请求字段。输出始终需要符合角色的 JSON 格式。旧配置默认只调用编码和审查，省略 `review_model` 时两次请求使用相同模型。服务不会执行模型返回的任意命令。详见 [服务商、密钥和参数说明](docs/agents.md)。

## 执行流程

```mermaid
flowchart LR
  A[手动 / Issue / 扫描] --> B[去重与持久化]
  B --> C[并发与预算检查]
  C --> D[固定提交快照]
  D --> P[可选规划与分析子 Agent]
  P --> E[主 Agent 或返修 Agent 生成补丁]
  E --> F[范围与规模检查]
  F --> G[断网 Docker 测试]
  G --> H[独立审查及可选复审]
  H --> K{需要人工批准}
  K -->|否| I[GitHub 草稿 PR]
  K -->|是| L[待审批]
  L -->|批准| I
  L -->|退回并重新执行| B
  I --> J[人工合并或关闭]
  G -- 测试失败 --> B
  H -- 要求修改 --> B
  I -- CI 失败或审查要求 --> B
```

| 扫描器 | 候选问题 |
|---|---|
| `issue` | 具有指定 `issue_label` 的开放 Issue，按仓库与编号去重 |
| `ci` | 可选，在 `scanners` 中加入后扫描基准分支最新提交的失败检查，按提交 SHA 去重。修复任务仅可改动白名单源码 |
| `todo` | 源文件中的 `// TODO(forgepilot): ...` 或 `# TODO(forgepilot): ...`，每文件最多四条 |
| `duplicate` | Go 函数中两个分支正文完全相同的 if/else |
| `missing_test` | 导出 Go 函数缺少对应测试文件且同目录测试中未发现直接调用。属于启发式判断 |

`scan_minutes` 默认为 0，表示关闭间隔扫描。独立设置的 Cron 计划仍可运行。设置正数后每隔指定分钟扫描全部已配置仓库。定时扫描不影响 `poll_minutes` 控制的已发布 PR 轮询。**暂停调度**停止领取新任务、定时扫描和轮询，运行中的任务会继续，手动提交仍可排队。进入发布阶段后不再允许取消。

## 安全与运行边界

- 服务默认只监听回环接口。远程使用请在可信私网部署 HTTPS 反向代理并保留原 Host。当前采用单一操作员令牌，无多租户权限隔离。
- 只接入有权处理且允许模型服务读取的仓库。路径白名单控制**写入**，上下文可能包含白名单之外的源码、Issue、测试报错及反馈。文件名和敏感值过滤不能保证发现所有密钥。
- Docker 使用临时工作目录、无网络、非 root、只读根文件系统、CPU/内存/进程上限。源文件通过 tar 流传入，不挂载宿主目录，不注入 GitHub 或模型凭证。文件按 0644 处理，脚本请显式调用解释器。测试基于过滤后的文本快照，合并前还需完整仓库 CI。
- 草稿分支也可能触发 CI。先检查目标仓库的工作流，避免向未审核代码提供部署凭证。不要将本服务的 Docker 接口暴露给不可信用户。
- `data/live.json` 含任务、失败原因、补丁和待恢复发布内容。应限制目录权限并加密备份。单机文件锁、临时文件同步及同目录替换用于保护状态，勿跨主机共享同一目录。
- [运行手册](docs/operations.md) 说明预算、恢复策略、API、调试和已知限制。

## 开发与测试

```sh
go test ./...
go vet ./...
# Linux + Docker 可选集成测试
docker pull alpine:3.22
FORGEPILOT_TEST_IMAGE=alpine:3.22 go test -race -count=1 ./...
```

本地单元测试不需要真实凭证。Linux CI 还会用模拟的模型和仓库接口运行真实容器，验证失败补丁被拦截、反馈返修和审查后发布。Windows CI 检查最低 Go 版本。[浏览器测试](scripts/test-ui.cjs) 在临时数据目录验证登录、设置、向导下载、审批、归档、报告与移动端布局。仅此测试需要 Node.js、playwright-core 及 Chrome 或 Edge，运行方式见 [CI 工作流](.github/workflows/ci.yml)。

| 目录 | 职责 |
|---|---|
| [cmd/forgepilot](cmd/forgepilot) | 入口、环境变量、文件凭证、HTTP 生命周期 |
| [cmd/forgepilot-runner](cmd/forgepilot-runner) 和 [internal/runner](internal/runner) | Linux 独立测试服务、私有套接字、镜像与命令校验 |
| [internal/pilot](internal/pilot) | 任务状态、调度、扫描、策略、费用、恢复 |
| [internal/agent](internal/agent) | 模型请求、上下文选择、编辑匹配、Docker 沙箱 |
| [internal/forge](internal/forge) | GitHub App 签名、快照、分支、草稿与检查 |
| [internal/web](internal/web) | 嵌入式看板、API、鉴权 |

这是独立实现的维护工具，未使用 Kilo 的私有工作流。适用于单机、小规模、有明确测试命令的仓库。分布式执行、多租户、自动合并及通用监控平台接入不在当前版本内。
