# 开发任务与验收矩阵

基线为 `544fcfc`。核对 main 的 push 工作流，Windows Go 1.24、Ubuntu race 与隔离测试、Chrome 控制台和 Compose smoke 均为 success，开放 Issue 与 PR 搜索为空。Windows 本地重跑 go test、go vet 通过。旧版文档散见于 agents、console、docker、github、operations。原始数据是单机 JSON，单一管理员口令，固定顺序的调用链。未使用真实第三方密钥验证。

## 正在推进

- [ ] P0 状态格式迁移、损坏检测、运行中计费与重启。
- [ ] P0 设置版本保留、差异预览、防过期回滚、恢复后重新验证。
- [ ] P0 原生模型协议、密钥隔离、连接与模型目录验证。
- [ ] P0 发布中断和重试、快照边界、卷备份恢复和升级验证。
- [ ] P1 多阶段编排、角色库、任务树、按仓库与模型限流。
- [ ] P2 权限、可观测性、数据扩展、通知、分布式恢复。
- [ ] P3 可访问性、国际化、性能、扩展和高可用。

## 功能矩阵

“有”表示已有实现，测试栏仅说明覆盖范围。验收证据指向可复查用例或代码，未验收部分不能据此推断通过。横线表示该层不适用。

| 模块 | 使用场景 | 实现 | 前端 | 后端 | 持久化 | API | 测试 | 缺口 | 优先级 | 验收标准 | 证据 |
|---|---|---|---|---|---|---|---|---|---|---|---|
| 状态恢复 | 容器重启 | 部分 | 故障提示 | 单写锁 | JSON | 状态 | 中断 | 无显式迁移，整库写 | P0 | 拒绝未知版本，恢复排队 | TestCrashRecovery |
| 设置 | 管理员调度 | 部分 | 可编辑 | 并发版本 | 覆盖值 | 读写 | 重启 | 历史只有字段名 | P0 | 预览回滚并拒绝过期请求 | TestSettingsPersistConflictAndReset |
| 预算 | 阻止超支 | 部分 | 有 | 派发预留 | 结束记账 | 状态 | 超限 | 中断前的用量可能丢失 | P0 | 中断后仍有调用记录 | TestBudgetAndBlockedTest |
| 服务商 | 分配不同模型 | 部分 | 目录 | 兼容接口 | 部署文件 | 目录 | 模拟 | 原生协议、路由、轮换 | P0 | 各协议独立调用、拒绝串钥 | TestCatalogUsesOnlyDeployedCredentials |
| 沙箱 | 运行不可信测试 | 有 | 向导 | Unix socket | 部署文件 | 内部 | Linux | 依赖专机 Docker | P0 | 失败阻止发布，断网限制可验证 | TestLiveDockerFlow |
| GitHub 草稿 | 人工合并 | 部分 | 可同步 | App/PAT | 发布日志 | 同步 | 模拟 | 远端并发、真实写未验 | P0 | 重试复用原 PR | TestPublishReplay |
| 发布审批 | 核对补丁 | 有 | 审批/退回 | 绑定摘要 | 待发布 | decide | E2E | 未分角色 | P0 | 旧决定无效，批准不重调模型 | TestApprovalReplayAndPRRevision |
| Linux 安装 | 独立主机 | 部分 | 向导 | 两服务 | 卷 | 就绪 | Compose | 升级还原需演练 | P0 | 空机启动、回滚后保留任务 | scripts/test-compose.sh |
| Agent | 编码、分析、审查 | 部分 | 角色编辑 | 固定四类及自定义 | 有 | settings | 调用链 | 复制排序、模板、独立预算和回退 | P1 | 角色配置改变实际调用 | TestTeamDispatchReviewVetoAndRepair |
| 工作流 | 按业务编排 | 部分 | 参数 | 串行 | 有 | settings | 重试 | 图、依赖、条件、并行、版本、断点 | P1 | 节点失败安全停止和重放 | TestWorkflowManualHandlingByTrigger |
| 任务中心 | 批量运维 | 部分 | 筛选归档 | 排队重试 | 有 | batch | E2E | 批量创建、标签、定时、暂停单项 | P1 | 原子批处理、恢复顺序 | TestPrioritizeSurvivesRestart |
| 长期目标 | 分阶段交付 | 缺 | 无 | 无 | 无 | 无 | 无 | 任务树、拆解、里程碑、停滞保护 | P1 | 上游合并后下游读最新快照 | 待验 |
| 仓库与发现 | 从 Issue/CI 分派 | 部分 | 向导 | 五种扫描 | 有 | scan | 模拟 | OAuth、多组织、Webhook、依赖与文档 | P1 | 重复投递不新增 | TestCIScanner |
| PR 跟踪 | CI 和审查返修 | 部分 | 详情 | 轮询 | 有 | sync | 模拟 | 检查汇总、关闭和受保护自动合并 | P1 | 外部改动停止写入 | TestReviewAndFeedback |
| 看板与详情 | 审查执行证据 | 部分 | 报告、Diff | 任务状态 | 有 | state | 浏览器 | 时间线、历史版本、模型筛选 | P1 | 真实数据和移动端操作 | scripts/test-ui.cjs |
| 提示词与知识 | 跨会话复用 | 部分 | 角色指令 | 单次上下文 | 指令 | settings | 角色 | 索引、反馈、历史检索 | P1 | 切换仓库不能混用 | internal/agent/context.go |
| 身份与权限 | 团队协作 | 部分 | 令牌 | 单管理员 | 部署环境 | Bearer | 鉴权 | 用户、组织、RBAC、会话、审计、2FA | P2 | 读者不能审批或读取秘密 | internal/web/server_test.go |
| 存储与 Worker | 多节点 | 部分 | 就绪 | 进程内 | 文件 | readyz | 离线 | 数据库、租约、分页和心跳 | P2 | 失联接管不重复写入 | TestReadinessBlocksDispatch |
| 监控与通知 | 排障告警 | 部分 | 任务日志 | 健康检查 | 80 条日志 | healthz | 就绪 | 指标、追踪、推送、通知渠道 | P2 | 指标与调度状态一致，无秘密 | internal/pilot/readiness.go |
| 前端通用 | 跨设备和偏好 | 部分 | 响应式 | 静态资源 | 部分 | — | 浏览器 | 导航、主题、语言、快捷键和无障碍 | P3 | 各页面键盘与移动端可操作 | scripts/test-ui.cjs |
| 规模质量 | 百仓长期运行 | 缺 | — | 未测 | 未测 | 未测 | 无压力基线 | 吞吐、容量与容灾 | P3 | 发布可复现基准与恢复时间 | 待验 |
