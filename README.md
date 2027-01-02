<p align="center">
  <img src="internal/web/static/mark.svg" width="72" height="72" alt="">
</p>
<h1 align="center">ForgePilot</h1>
<p align="center"><strong>自托管的多 Agent 研发平台，把 GitHub Issue 变成经过测试和审查的草稿 PR。</strong></p>
<p align="center">
  <a href="https://github.com/destoryD/forgepilot/actions/workflows/ci.yml"><img src="https://github.com/destoryD/forgepilot/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/destoryD/forgepilot/actions/workflows/compose.yml"><img src="https://github.com/destoryD/forgepilot/actions/workflows/compose.yml/badge.svg?branch=main" alt="Compose"></a>
</p>
<p align="center">
  简体中文 · <a href="README.en.md">English</a><br>
  <a href="#快速开始">快速开始</a> ·
  <a href="#核对-token-用量与费用">Token 用量</a> ·
  <a href="#接入真实项目">实仓接入</a> ·
  <a href="docs/README.md">文档</a> ·
  <a href="CONTRIBUTING.md">参与贡献</a>
</p>

为仓库设定文件范围、测试命令和预算，再给 Issue 加上 `forgepilot` 标签。扫描后，ForgePilot 生成补丁，在断网容器中测试，再交给独立的 Agent 审查。你可以退回修改或批准发布草稿。**维护者在 GitHub 上决定是否合并。**

[![ForgePilot 本地演示看板，显示测试中、待审批和已提 PR 的任务，以及当天的预算和执行器用量](docs/images/dashboard.png)](docs/images/dashboard.png)

<p align="center">
  本地演示数据 · <a href="docs/images/task-review.png">查看补丁与审批</a> · <a href="docs/images/dashboard-mobile.png">手机看板</a>
</p>

## 快速开始

两种方式任选一种。内置演示使用样例仓库和固定补丁，无需 GitHub 凭据或模型密钥。运行时不调用外部服务，不产生模型费用。

### Linux 服务器部署

**[升级到 1.108.0 预览版](docs/deployment.md#从-11070-升级到-11080main-预览)前**，暂停调度，等待在途任务结束并备份数据卷。状态格式仍为 10。升级后刷新页面，再次试算未提交的目标。若从 1.106.0 或更早版本升级，同时核对 [SDK 网关和回执兼容性](docs/deployment.md#从-11060-升级到-11070main-预览)。

正式版可从 [GHCR 拉取镜像](docs/docker.md#从-ghcr-拉取镜像)，支持 Linux AMD64 和 ARM64。实仓部署请使用同一正式版的控制面和执行器，`--prebuilt` 会先核对镜像。隔离网络可用[离线部署](docs/docker.md#使用预构建镜像)。在「部署与服务商 → 打开向导」最后一步选 **从 GHCR 拉取**，可输入正式版本号或粘贴 Actions 预览标签，复制配套的拉取命令。

`main` 版本号变更时，[GitHub Actions](https://github.com/destoryD/forgepilot/actions/workflows/release-images.yml) 会将预览镜像上传到 GitHub Packages。请从成功的运行记录复制完整标签和拉取命令，可参考已验证的 [`1.107.0-preview-da0cb0b0471f`](https://github.com/destoryD/forgepilot/actions/runs/53231583974)。只有[正式发版](docs/deployment.md#发布-docker-镜像)会写入 `X.Y.Z`，且仅当前正式版会更新 `latest`。

以下命令从源码构建，首次需要联网。准备 Git、Docker Engine、BuildKit、支持 `up --wait` 和 `--wait-timeout` 的 Docker Compose 插件，以及 util-linux 的 `flock`。

```sh
git clone https://github.com/destoryD/forgepilot.git
cd forgepilot
sh scripts/deploy.sh demo
curl -fsS http://127.0.0.1:8080/readyz
```

全新安装时请让脚本生成 `.env`。未预设令牌时，脚本会把管理员令牌写入该文件并设置权限 `0600`。就绪检查返回 HTTP 200 后，在自己的电脑上另开终端，将 `user@server` 换成 SSH 登录目标。

```sh
ssh -N -L 18080:127.0.0.1:8080 user@server
```

打开 [http://127.0.0.1:18080](http://127.0.0.1:18080)，通过「令牌登录」输入服务器 `.env` 中的 `FORGEPILOT_TOKEN` 值。请勿分享令牌。用 `sh scripts/deploy.sh demo down` 停止演示并保留数据卷。

### 本地源码体验

安装 Go 1.24 或更高版本，在本机运行以下命令。

```sh
git clone https://github.com/destoryD/forgepilot.git
cd forgepilot
go run ./cmd/forgepilot
```

打开 [http://127.0.0.1:8080](http://127.0.0.1:8080)。未设置进程令牌时，本机演示允许免登录管理，请勿对外转发。按 Ctrl+C 停止，任务保存在 `data/demo.json`。

### 验证第一项任务

1. 点击 **扫描仓库 → 代码待办 · 修正负库存 → 开始扫描**。
2. 打开任务编号，在补丁中找到 `checkout/limit.go`，检查返回值是否改为 `max(0, n)`。
3. 默认设置下，任务会显示 **已提 PR** 和 **模拟**。要体验人工审批，请先在「系统设置 → 发布策略」开启「发布前人工批准」，再扫描其他样例。

演示会实际执行排队、策略检查、Go 语法与非测试文件的类型检查以及状态保存。模型生成、仓库测试和 GitHub 发布使用模拟流程。更多操作见[控制台指南](docs/console.md)。

## 核心能力

| 使用场景 | ForgePilot 如何处理 |
| --- | --- |
| [批量维护多个仓库](docs/discovery.md) | 从 Issue、失败的 CI、TODO、FIXME 或缺少测试与文档的代码发现候选。预览、去重、批量创建，按仓库[定时扫描并核对每日名额](docs/schedules.md#每日任务名额)。中断后可核实[已入队的数量](docs/schedules.md#中断后的新增数) |
| [筛选和复制任务](docs/navigation.md) | 从速览复制任务后保留原列表位置。筛选项消失时可重新选择或清除，避免误看其他仓库的任务 |
| [拆分长期目标](docs/goals.md) | 按里程碑和任务依赖拆分需求，按[仓库和进度筛选](docs/goals.md#查找长期目标)，[批量调整排队步骤](docs/goals.md#管理排队步骤)。可以[按原请求找回草稿](docs/goal-planning-ui.md#按原请求找回)，若网关明确拒绝且未计费，可[重新估价](docs/goal-planning-ui.md#规划被网关拒绝) |
| [安排 Agent 分工](docs/agents.md) | 配置规划、编码、返修、审查和最多 6 个自定义角色。选择主备模型、并行依赖和[规划建议](docs/orchestration.md#选择规划建议)。为子角色[指定仓库](docs/orchestration.md#按仓库选择角色)，也可[按仓库和来源应用模板](docs/workflow-templates.md#限定仓库和来源)，例如仅为一个仓库的 GitHub Issue 增加依赖分析和复核 |
| [核对退回意见](docs/task-controls.md#人工退回与重试) | 已有 PR 的返修会合并最新 PR 反馈与人工意见。[补丁生成前](docs/call-recovery.md#生成补丁前的重试)或[审查服务故障后](docs/configuration.md#审查服务恢复后)重试时保留原阶段和修改意见。整单重试可能再次计费 |
| [复用已测试的补丁](docs/agents.md#单次重审) | 审查输入超限或网关明确拒绝时，可保留符合条件的补丁。调整配置、核对角色和费用后，单独复测和重审，省去重新编码 |
| [跟进草稿 PR](docs/github.md) | 跟踪 CI 与审查反馈，返修时更新原分支。[发布登记前中断](docs/call-recovery.md#发布前中断)时先核账，手动重试保留原审查阶段和反馈 |
| [控制费用](docs/allowance.md) | 配置[单价与预算](docs/configuration.md#预算金额)。[角色预算](docs/allowance.md#角色预算边界)可恰好覆盖主备预留，达到单次或每日上限后停止调用备用模型。中断后先[核对调用](docs/call-recovery.md#非-200-响应报告用量)与[规划记录](docs/goal-planning-ui.md)，再决定是否重试 |
| [团队协作](docs/access.md) | 给本地账户和委派令牌划分仓库范围与操作权限，记录审批和配置变更 |

## 核对 Token 用量与费用

在[任务看板](docs/reports.md#看板今日-token)切换**今日**和**本月**，查看输入、输出和本月记账费用。打开任务详情可核对单项任务的留存用量与累计费用。演示调用不计入统计。

打开 **分析与通知 → Token 用量**（`#/tokens`）。[调用明细](docs/reports.md#token-用量)默认展示最近 7 个 UTC 记账日，可按模型、角色、仓库、服务商或任务排行。

- **下载账单明细。** 选择时段和仓库，导出 JSON 汇总或[逐笔 CSV](docs/reports.md#导出逐笔-csv)。CSV 包含所有分页的留存调用。滚出窗口的费用可在[费用分析](docs/reports.md#费用分析)中按时段核对。

- **定位增长来源。** 在「长期趋势」按[仓库查看含归档的贡献](docs/reports.md#按仓库核对整期贡献)，可按整期或某一天、某个月[下载仓库汇总 CSV](docs/reports.md#导出仓库汇总-csv)。在「调用明细」[按角色对比上期](docs/reports.md#按角色对比上期)，查看两期留存的 Token、记账费用和调用次数。
- **找出最贵的调用。** 在「长期趋势」查看近 366 天内的[每日或每月峰值](docs/reports.md#按输入输出和缓存查看趋势)。选择「记账费用」，再点「查看留存明细」，调用会[按费用降序排列](docs/reports.md#按记账费用排序)。[整期合计](docs/reports.md#核对整期和归档费用)包含已归档调用，逐笔排行只覆盖仍有明细的调用。未记录 Token 的失败请求也可能产生费用。
- **看缓存用了多少。** [比较输入、输出和缓存读写](docs/reports.md#按输入输出和缓存排行)。总 Token 等于输入加输出，缓存读写已计入输入。没有拆分数据时先看[上报覆盖次数](docs/reports.md#核对用量覆盖)，无法据此确认缓存命中为零。
- **先试算再创建。** 在「长期目标 → 新建目标」填好各步骤，点[试算首轮预留](docs/goals.md#试算首轮预留)，检查模型路由上限和任务名额。试算不调用模型。
- **核对一个目标。** 在「长期目标」选中计划，点 [**查看 Token 用量**](docs/reports.md#查看单个目标的用量)，比较累计费用和留存费用。可[按里程碑汇总](docs/reports.md#按里程碑核对用量)或[选择单个步骤](docs/reports.md#只看一个步骤)，分析角色变化并下载匹配的调用。每步最多保留 100 次调用，累计费用包含已移出明细的调用。独立拆分目标的规划费用另计。

## 接入真实项目

> **实仓模式会将任务上下文发送给指定模型，可能产生费用并写入 GitHub。** 建议先选一个有明确测试命令的小型测试仓库，保留人工审批。

1. **限定授权。** 按 [GitHub 接入指南](docs/github.md) 安装 GitHub App，仅授权目标仓库。检查分支保护和草稿分支触发的 CI，不向待审代码提供部署凭据。
2. **生成配置。** 在演示看板打开「部署与服务商 → 打开向导」，设置仓库、基准分支、允许路径、测试镜像与命令、模型和真实费率。将下载的 `config.json` 放到服务器 `compose.yaml` 同级目录。首次可将 `workers` 和 `daily_prs` 设为 1，只启用 `issue` 扫描器，关闭间隔扫描，启用 `require_approval`。
3. **准备执行环境。** 在宿主机预拉配置中的每个测试镜像，确保镜像含 `/bin/sh`、`tar` 和断网测试所需的依赖。导出配置后再运行 `sh scripts/deploy.sh demo down`。
4. **配置凭据。** 按[文件凭据示例](docs/docker.md#选择一种凭证方式)挂载控制台令牌、模型或网关密钥、GitHub App 私钥。改用 `FORGEPILOT_TOKEN_FILE` 时移除演示生成的 `FORGEPILOT_TOKEN` 值。模型凭据使用 `FORGEPILOT_MODEL_KEY_FILE`。确认容器用户 UID 10001 可读取配置和凭据文件。

下面使用文件凭据。第一条命令仅预检部署条件，无法证明 GitHub 授权和模型额度有效。确认后再启动。

```sh
sh scripts/deploy.sh live doctor --secrets
sh scripts/deploy.sh live up --secrets
sh scripts/deploy.sh live status --secrets
curl -fsS http://127.0.0.1:8080/readyz
```

确认控制面和执行器均健康后，登录控制台检查仓库与模型连接。给一个开放的 Issue 加上配置中的标签，手动扫描并查看「待审批」。核对补丁、测试结果和费用后批准，在 GitHub 验证草稿。详见[首轮验收](docs/operations.md#建议的第一轮)。

仅使用环境变量时，采用独立的 `FORGEPILOT_TOKEN` 和 `FORGEPILOT_MODEL_KEY`，省略 `--secrets`。GitHub App 与 `FORGEPILOT_GITHUB_TOKEN` 二选一。请勿把凭据写入 `config.json` 或提交到 Git。

### 选择模型和云端 Agent

| 接入方式 | 配置入口 |
| --- | --- |
| OpenAI 兼容接口、Anthropic、Gemini | [协议与地址](docs/providers.md#选择服务地址) · [单服务商示例](config.example.json) · [多角色示例](examples/multi-agent.json) |
| OpenAI Agents SDK、Pydantic AI 对接 Anthropic 或 Google | [部署可选网关](docs/providers.md#linux-部署-sdk-网关) · [角色别名](gateway/agents.example.json) · [控制面配置](gateway/forgepilot.example.json) |
| 自有 SDK 服务 | 按[同步网关协议](docs/providers.md#自建-sdk-网关协议)提供 `GET /models` 与 `POST /runs` |

网关每次只运行一个角色的一轮模型请求。厂商密钥放在网关侧。需要防止旧任务误用改绑后的模型时，可启用[固定别名](docs/providers.md#固定云端-agent)。可[按别名限制输出 Token](docs/providers.md#别名输出上限)，并在[模型服务商](docs/provider-center-ui.md#核对-sdk-输出上限11050)核对各角色的请求量与网关上限。

在[模型服务商](docs/provider-center-ui.md)中，可按「仅返修」「CI 失败」等条件筛选角色和备用模型。首选密钥发生切换后，重新读取目录即可核对当前密钥能看到的模型。在[留存调用](docs/provider-center-ui.md#按模型查看用量)中可按模型核对 Token、缓存覆盖、延迟和费用。

## 架构与边界

- **单机运行。** Go 控制面内嵌看板与 API，任务、费用和审批保存在持久化数据目录。请勿让多个控制面实例共用同一数据卷。升级前按[运维指南](docs/deployment.md)备份。
- **隔离测试。** 实仓 Compose 部署中仅 runner 挂载 Docker 套接字。测试容器禁用网络，以非 root 身份运行。合并前仍应运行完整仓库 CI。
- **数据范围。** [路径策略](docs/path-policy.md)约束可读写的文件。Issue、测试输出和审查反馈也可能包含敏感信息。请只接入获准处理这些内容的模型，限制备份和日志的访问权限。

[系统架构](docs/architecture.md) · [执行流程](docs/README.md#执行流程) · [配置参考](docs/configuration.md) · [API](docs/api.md) · [监控](docs/monitoring.md) · [故障排查](docs/how-to.md)

## 参与贡献

从[现有 Issue](https://github.com/destoryD/forgepilot/issues) 或[路线图](ROADMAP.md)选择任务。提交前请阅读[贡献指南](CONTRIBUTING.md)，按 `type(scope): 摘要` 编写标题，正文说明背景、改动和验证结果。

```sh
go vet ./...
go test ./...
```

[提交模板](.gitmessage) · [测试与验收](docs/testing.md) · [功能矩阵](TASKS.md) · [版本速览](docs/versions.md) · [更新记录](CHANGELOG.md)
