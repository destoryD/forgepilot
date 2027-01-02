# ForgePilot 文档

[快速开始](../README.md#快速开始) · [操作与故障排查](how-to.md) · [API 参考](api.md) · [贡献指南](../CONTRIBUTING.md) · [版本索引](versions.md)

## 日常使用

| 目标 | 操作指南 |
| --- | --- |
| 在多个项目间安排工作 | [侧栏与快捷键](navigation.md) · [长期目标与步骤依赖](goals.md) · [仓库索引和历史检索](knowledge.md) |
| 批量发现问题 | [扫描来源和文档边界](discovery.md) · [按仓库设置 UTC Cron](schedules.md) · [仓库并发和预算](limits.md) |
| 一次准备多条草稿 PR | 在新建任务中选择[批量创建](bulk-ui.md)，或使用[批量 API](bulk-tasks.md)。每个任务独立测试与审查，入队后仍受预算、并发和发布条件限制 |
| 管理排队任务 | [复制、标签、单项暂停与批量恢复](task-controls.md) · [从清单拆分目标](goals.md#从清单生成计划) |
| 将需求拆成多个 PR | 在正式环境启用规划角色，进入[长期目标](goal-planning-ui.md)查看估价。管理员确认后生成草稿，检查依赖并手动创建目标。也可免费找回最近成功的草稿 |
| 核对今日、本月或单个任务消耗 | [看板与任务详情](reports.md#看板今日-token) · [今日汇总 API](api.md#看板今日-token) · [本月汇总 API](api.md#看板本月-token) |
| 提交前核对每一步的成本 | [试算首轮预留](goals.md#试算首轮预留) · [确认接口](api.md#目标首轮试算) |
| 核对一个目标的费用和 Token | [按步骤核对费用](goals.md#核对目标用量) · [筛选与导出留存用量](reports.md#查看单个目标的用量) · [单个目标用量 API](api.md#单个目标用量) |
| 对账与规划预算 | [核对整期及归档费用](reports.md#费用分析) · [任务规划与独立拆解](goal-planning-ui.md#规划预算上限) · [逐笔 CSV](reports.md#导出逐笔-csv) |
| 查看大量历史任务 | 看板只加载摘要，打开任务再取日志和差异。外部客户端可按仓库、时间和状态[分页查询](task-queries.md)，用[运行报告](reports.md)核对费用 |
| 跟踪进度 | [GitHub Webhook](webhooks.md) · [每轮执行与补丁历史](attempts.md) · [运行报告](reports.md) · [站内通知](inbox.md) |

## 模型与工作流

| 目标 | 操作指南 |
| --- | --- |
| 查看服务商与模型可用性 | 管理员从[模型服务商](provider-center-ui.md)核对角色、轮换密钥、用量及延迟。点击「读取目录」只查模型列表，使用生产模型前仍需核对生成权限 |
| 定制模型调用 | [服务商协议与备用模型](providers.md) · [角色库](role-library.md) · [并行、条件和独立复审](orchestration.md) · [模型与角色限额](allowance.md) |
| 共享角色指令 | 在[提示词库](prompt-library-ui.md)添加模板并分配给角色，预览真实组合文本后保存。独立目标拆解仍使用固定指令 |
| 按需求复杂度和费用选用模型 | 在[模型路由](model-routes-ui.md)中试算首轮和返修成本。超过上限时改用原角色配置，仍超限则保留排队 |
| 预览工作流 | 在[工作流细节](workflow-templates.md)中模拟首次执行和返修，核对角色、费用和审批 |
| 避免无效返修 | 实仓默认在相同补丁连续两次测试失败或被同一组角色退回后停止自动重试，可在[工作流细节](repeated-failures.md)调整 |

## 审查与协作

| 目标 | 操作指南 |
| --- | --- |
| 看懂自动返修 | [返修前核对](github.md#返修前核对)发现 PR 已关闭、合并或不再需要返修时，不调用模型。执行历史记录核对结果和实际费用 |
| GitHub 发布遇到断线 | 从任务详情查看[发布进度与核对流程](github.md#发布和故障恢复)。创建或更新 PR 的请求结果未知时，重试只读取仓库，不重发请求 |
| 给关键仓库增加审批 | 在[仓库策略](repository-policies-ui.md)选择仓库，收紧改动规模、测试时限及返修规则。可给编码与审查角色分别追加模板，在提示词库核对实际内容 |
| 邀请团队成员 | 用管理员令牌打开「运行环境 → 权限与审计 → 本地账户」。按仓库分配只读、操作或审批权限。[激活与改密](user-accounts-ui.md) · [身份与会话策略](user-accounts.md) |
| 多仓库分工和计费 | [签发指定仓库令牌](access.md) · [排除文件和目录](path-policy.md) · [按任务选择模型](model-routes.md) |
| 开放给团队 | [只读、操作和审批权限](access.md) · [API v1](api.md) · [Prometheus 指标](monitoring.md) |

## 部署与排查

| 目标 | 操作指南 |
| --- | --- |
| 查找失败阶段和模型调用 | [运行日志与查询条件](execution-logs.md) |
| 请求发出后失去响应 | [核对已返回的用量或估算费用](call-recovery.md)，再决定是否手动重试 |
| 进程中断后核对费用、决定是否重试 | [未完成的模型调用](call-recovery.md) |
| 排查服务异常 | 用响应头中的请求编号查找[结构化日志](logging.md)。控制服务和独立执行器支持文本或 JSON |
| 运维和升级 | [单机部署与恢复](deployment.md) · [配置](configuration.md) · [存储迁移](database.md) · [架构](architecture.md) |
| 验证适用范围 | [测试与已知限制](testing.md) · [功能矩阵](../TASKS.md) · [路线图](../ROADMAP.md) · [变更记录](../CHANGELOG.md) |

## 任务从哪里来

| 扫描器 | 候选问题 |
|---|---|
| `issue` | 具有指定 `issue_label` 的开放 Issue，按仓库与编号去重 |
| `ci` | 可选，在 `scanners` 中加入后扫描基准分支最新提交的失败检查，按提交 SHA 去重。修复任务仅可改动白名单源码 |
| `todo` | 源文件中的 `// TODO(forgepilot): ...` 或 `# TODO(forgepilot): ...`，每文件最多四条 |
| `fixme` | 可选，只处理明确标注给 ForgePilot 的 FIXME 注释 |
| `missing_doc` | 可选，按文件汇总缺少文档注释的 Go 导出声明 |
| `duplicate` | Go 函数中两个分支正文完全相同的 if/else |
| `missing_test` | 导出 Go 函数缺少对应测试文件且同目录测试中未发现直接调用。属于启发式判断 |

`scan_minutes` 默认为 0，表示关闭间隔扫描。独立设置的 Cron 计划仍可运行。设置正数后每隔指定分钟扫描全部已配置仓库。定时扫描不影响 `poll_minutes` 控制的已发布 PR 轮询。**暂停调度**停止领取新任务、定时扫描和轮询，运行中的任务会继续，手动提交仍可排队。进入发布阶段后不再允许取消。

## 执行流程

```mermaid
flowchart TB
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

## 代码结构

| 目录 | 职责 |
|---|---|
| [cmd/forgepilot](../cmd/forgepilot) | 入口、环境变量、文件凭证、HTTP 生命周期 |
| [cmd/forgepilot-runner](../cmd/forgepilot-runner) 和 [internal/runner](../internal/runner) | Linux 独立测试服务、私有套接字、镜像与命令校验 |
| [internal/pilot](../internal/pilot) | 任务状态、调度、扫描、策略、费用、恢复 |
| [internal/agent](../internal/agent) | 模型请求、上下文选择、编辑匹配、Docker 沙箱 |
| [internal/forge](../internal/forge) | GitHub App 签名、快照、分支、草稿与检查 |
| [internal/web](../internal/web) | 嵌入式看板、API、鉴权 |
| [gateway](../gateway) | 可选的云端 Agent SDK 网关、别名和用量校验 |
| [scripts](../scripts) | 部署、升级、回退校验和端到端测试 |
