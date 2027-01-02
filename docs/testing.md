# 测试与验收

## 1.109.0 容器升级与重建

在 Windows 上分别交叉编译 1.108.0 和 1.109.0 的控制面、执行器，在离线 Linux AMD64 虚拟机的 Docker Compose 内检查实际版本、健康状态、非 root 身份、执行器套接字和状态卷。使用本机模型模拟器，未调用收费服务或向 GitHub 创建 PR。

- 升级前写入 65 次独立规划。升级后重放已结算的请求，再写入两次。合计 1,675 Token、0.006030 美元，含 3 次已归档的 75 Token、0.000270 美元。
- 重建后暂停调度，试算并保存两步目标。第二次重建后重放提交仍返回原目标。核对里程碑与原任务顺序、普通用量不带名称、受限账户的条件读取及撤权。上游始终保持 67 次。维护工具 254 项测试通过。
- 另用 `scripts/test-linux.sh` 在独立的 Linux AMD64 与 ARM64 来宾验证启动、状态锁、模拟任务、重启恢复和旧数据备份。ARM64 此项覆盖控制面运行与执行器命令行，不包含 ARM64 Docker 沙箱。
- 发布前在 Windows 检查 `gofmt`、两套配置、`go vet`、全量及竞态测试、Node 数据检查、模拟回环协议及镜像工作流规则。Edge 交互证据详见[里程碑用量](#里程碑用量和可见范围)、[仓库汇总 CSV](#仓库汇总-csv) 和[按仓库应用工作流模板](#按仓库应用工作流模板)。


## 里程碑用量和可见范围

- `TestGoalUsageMilestones` 核对原始顺序及同名分组，覆盖未派发、已结算、受限仓库和路径收窄。检查敏感名称、其他目标及无关原文不会进入里程碑字段。`TestGoalBoardConfiguredText` 用合成标记验证展开、折叠与完整看板的文字过滤。
- `node scripts/test-token-data.cjs` 校验 40 字符边界、同名非连续步骤、只剩累计费用的里程碑、分组和单步互斥以及条件筛选。缺少名称时继续按步骤核对。
- Edge 运行 `scripts/test-token-milestones.cjs`。四个模拟步骤共 16,500 Token。步骤 1、3 同组，合计 6,000 Token、0.375 美元，两期相差 1,000 Token。另一个里程碑缺少回执时，前一组仍可比较。检查原步号、CSV、JSON、同名组成员变化、旧版未返回名称、下载时撤权及 320 像素布局。`scripts/test-ui.cjs` 另行检查本机演示目标执行时快照变化后的筛选和稳定时返回 304。
- 离线 Linux AMD64 的 Compose 实例先升级再重建，用两步目标核对看板与目标用量的里程碑名称和顺序。普通用量快照无里程碑字段。受限查看者复验 304，撤权后 401，再次重建后重放确认请求没有新增目标和模型调用。


## 单步用量与目标费用

- `TestGoalUsageSettledCost` 用 23 个步骤、每步规划、编码和审查各一次验证账本。每次输入 48,001、输出 1,860 Token，输入与输出的每百万单价为 400.5 和 1,201.5 美元。69 次共 1,480.6841445 美元，按六位小数显示为 1,480.684145。检查目标看板、重启、归档、受限读者及旧缓存失效。
- `TestGoalUsageDownwardCorrection`、`TestGoalUsageSettledCostAfterRestart` 核对 0.1、0.2、0.3 三步合计。检查旧字段仍满足严格等值校验，补偿金额为 0.6，有效会话可复用 304，撤权返回 401。总额相同则省略补偿字段。
- `node scripts/test-token-data.cjs` 复核两种响应。金额不一致时拒绝展示。步骤缺报不会阻断其他步骤核对，非法任务编号无法选取。
- Edge 在 `scripts/test-goal-usage.cjs` 中验证 23 步费用和三步目标。第 1 步无留存回执，第 2 步两笔合计 9,000 Token，第 3 步一笔 3,500 Token。检查角色对比、JSON 与逐笔 CSV、切换步骤中断下载、刷新后选择失效、撤权和 320 像素布局。`scripts/test-ui.cjs` 另用本机服务创建的演示目标验证按原任务编号恢复选择。
- 断网 Linux AMD64 虚拟机从 1.108.0 升至开发构建，测试目标记账、归档与授权。Compose 重建两次，检查容器内提供的步骤筛选和仓库 CSV 脚本、两步目标顺序、条件读取及撤权。独立规划模拟调用从 65 增至 67，重建后没有增加。254 项维护测试通过。


## 仓库汇总 CSV

- `node scripts/test-token-history-data.cjs` 验证 128 个仓库的顺序、整期和分期、旧归档缺少拆分、缺报与零值、费用原始精度、空时段及表格公式防护。
- Edge 运行 `scripts/test-token-repo-csv.cjs`。在第二页导出七仓，检查 24 列、10 次调用含 3 次归档、输入 9,015、输出 985 和合计 15 美元。另查非峰值日、单仓、变更指标及来源。请求中途改筛选应取消下载，权限撤回、数据变化、版本不一致均应清空旧内容。检查桌面和 320 像素宽度。
- `scripts/test-token-history.cjs` 检查旧汇总只有读取或只有写入数时，另一项显示「—」。另有明确拆分的零值与旧数据混合时保留已知值，并列出无法核对的次数。
- `scripts/test-token-history-volume.cjs` 通过本机模拟模型完成 65 次独立规划。重启后在浏览器下载仓库 CSV，确认登录态下的 `GET /api/tokens/history` 条件读取返回 304。对照 JSON 核对 22,100 输入、5,330 输出、合计 27,430 Token 和记账金额，已归档的一次计入 422 Token。


## 多仓费用求和与核对

- `go test ./internal/pilot -run 'TestTokenHistoryCostSum|TestTokenArchiveCostSumRestart|TestProviderModelChargeSums|TestReportVisibleLedgerSum'`。分别汇总 903 笔 0.1000005 和 0.1015435 美元的模拟调用。单仓、两仓和部分已归档时，按六位小数显示应为 90.300452 和 91.693781 美元。覆盖旧卷、重启、写入失败回退、缓存标识更新、200 仓授权范围，以及按模型拆分时保留缓存读写费用。
- `node scripts/test-report-data.cjs`。直接累加 903 笔可能得到 90.30045149999826。另用 301 天、每日三笔的单仓归档测试月度和整期汇总。验证原始精度和导出字段，金额真差一微美元时仍拒绝对账。保留 69 笔和 561 笔样例。
- Edge 在费用分析、长期趋势峰值追溯和运行报告中核对同一组 903 笔记录的金额与 JSON。检查小于一微美元、恰好一微美元和一微美元半的真实差额。浏览器脚本为 `test-cost-reconcile.cjs`、`test-token-trace.cjs` 和 `test-report-coverage.cjs`。
- 离线 Linux AMD64 虚拟机运行上述四组 Go 回归。Compose 从 1.108.0 升至开发构建，65 次模拟独立规划增加至 67 次，重建后总计 1,675 Token、0.006030 美元，含归档 75 Token、0.000270 美元。重放和重启没有增加调用。重跑 254 项维护测试。

## 按仓库应用工作流模板

- `TestWorkflowTemplateRepositoryCatalog` 组合 10 个模板、9 个来源和两种仓库范围。检查重复应用、已停用和改名的角色、六个名额上限，以及固定角色保持原样。`TestWorkflowTemplatesHTTP` 通过两条 API 路径检查权限、范围回显和错误状态。
- `TestWorkflowTemplateRepositoryDispatch` 使用两个模拟仓库。第二仓库日限为 0.14 美元，发布复核会将首轮预留从 0.129728 增至 0.199456 美元。选全局或只限来源时拒绝。限定第一仓库时通过，保存、重启后检查两个仓库的 Issue 和第一仓库的手动任务实际收到的角色、费用与审批。
- Edge 通过 `scripts/test-workflow-source.cjs`、`scripts/test-workflow-repositories.cjs` 检查切仓、迟到的试算、旧版服务忽略范围、重新启用和只改草稿。桌面与 320 像素宽度均已验证。
- 离线 Linux AMD64 Compose 从 1.108.0 升至开发构建，在已有单仓 Issue 复核上叠加仅本仓的发布复核、仅本仓 Issue 的依赖维护。保存并重建控制面和运行器，核对首轮、返修和两种重审。目标仓库 Issue、该仓库目标、其他仓库 Issue 首轮分别预留 1.040704、0.613120、0.461376 美元，重建前后一致。另核对模板及 Token 页面资源、旧镜像保护、254 项维护测试，模拟模型请求为零。

## Token 仓库排行和角色对比

- `node scripts/test-report-data.cjs` 覆盖同时段筛选、同名不同阶段、闰日、仅上期有记录、微美元差额和未知计量。历史用例覆盖 128 个全归档仓库、仓库名大小写合并、权限收窄与导出结构。
- `scripts/test-ui.cjs` 在 Edge 执行 `test-token-role-comparison.cjs` 与 `test-token-repo-ranking.cjs`。模拟 7 个角色，编码从 9,000 增至 24,150，审查从 11,000 降至 3,000。切换对比保留已选择的明细。缺报、估算、留存受限和撤权分别检查。
- 仓库样本共 9 笔、10,000 Token，含 6 笔归档。留存排行第一为 `demo/shop`，长期排行第一为 `demo/checkout`，共 6,000 Token。一笔未报用量的失败调用占 16 美元记账额的 75%。检查日月切换、选中零写入仓库再返回、下载内容、权限变化和 320 像素窄屏。
- `node scripts/bench-token-analysis.cjs` 对本地模拟快照预热 3 次再取 9 次中位数。改用补偿求和后，在 Windows AMD64、Node 24.24.0 实测 10 万笔调用首次展开角色对比 3.71 毫秒、与分组同时汇总 10.74 毫秒。100 仓库 × 366 天归档汇总及排行 40.16 毫秒，已建索引后查询指定日 0.08 毫秒。只计数据计算时间，结果供复测参考。

## 按仓库选择子角色

运行 `go test ./internal/pilot ./internal/web -run 'Test(SpecialistRepositories|RoleScopeConfirmationHTTP|SettingsImpactHTTP)'`、`node scripts/test-report-data.cjs`、`python3 -I -B scripts/test-maintenance.py` 和[真实浏览器测试](../scripts/test-ui.cjs)。检查以下情形。

- 三仓共享 Issue 规则。需要额外复核的仓库在首选报价超过上限时回退，首轮预留 0.199456 美元。另一仓使用首选规则，预留 0.197920 美元。额外角色日限耗尽时，只阻塞需要它的任务。覆盖返修、重启后单次重审、首轮目标预估和小上下文审查在收费前拦截。
- 历史设置允许已下线的仓库，激活时再校验。非空名单、依赖覆盖、固定角色误放字段、模板范围冲突和服务商摘要均有回归。两条 API 路径拒绝旧客户端遗漏限制、漏确认、换请求内容或重用旧版本。
- Edge 使用隔离控制面验证搜索 86 个仓库、保留跨页勾选、导入、向导改名、实际保存与重新读取、取消和确认、恢复默认值。桌面和 320 像素布局均检查横向溢出。浏览器脚本为 `scripts/test-specialist-repositories.cjs`，由 `scripts/test-ui.cjs` 调用。
- 离线 Linux AMD64 Compose 从 1.108.0 升至开发构建。指定仓库的 Issue 首轮预留由 0.461376 变为 0.613120 美元，同仓目标和其他仓库仍为 0.461376 美元。两次重建覆盖重置、历史回滚、旧窗口写入及凭据错配 409。旧镜像在当前或仅历史版本带条件时都被维护脚本拦截。模拟模型请求为零。
- `go test ./internal/pilot -run '^TestSpecialistRepositoriesRateGroups$' -bench '^BenchmarkSpecialistRepositoriesRates$' -benchmem` 覆盖 256 仓、32 条路由、6 个子角色。Windows AMD64 本机三轮各 3 次，优化后每次构造与求最大值约 2.0–2.2 毫秒，分配约 665 KB。此数据只供复测参考。


## 1.108.0 容器升级与重建

在断网的 Linux AMD64 虚拟机（QEMU）内使用 Docker Compose 和同一数据卷，从 1.107.0 升级至 1.108.0。上游使用本地模型模拟服务，未产生真实费用或 PR。

- 旧版 65 笔独立规划调用合计 0.005850 美元。升级后重放最后一次请求，再追加两次。上游共收到 67 次，今日和本月均为 1,675 Token、0.006030 美元。留存 64 笔共 1,600 Token、0.005760 美元，归档 3 笔共 75 Token、0.000270 美元。
- 重建后暂停调度，试算并确认两步目标，首轮预估 0.922752 美元。再次重建后重放同一请求，返回原目标，剩余名额仍为 18，未确认的旧报价返回 409，上游请求仍为 67 次。
- 核对授权范围、条件读取 304 和撤权后 401，检查回退保护与备份。另在 AMD64、ARM64 两个 Linux 来宾分别验证非 root 运行、状态锁、模拟任务与重启恢复。


## 目标首轮试算

运行 `go test ./internal/pilot ./internal/web -run 'Test(EstimateGoal|GoalEstimate|GoalsAPI|GoalQueue)'`。覆盖实际首次派发、双依赖复杂度、优先级、路由回退、阻塞、授权仓库、会话及配置变化、请求大小、跨日、并发占用任务名额、存储失败、重启和重放。两条 API 路径共用校验。

- `scripts/test-goal-estimate.cjs` 在隔离的 Edge 页面拦截写请求，检查桌面和 320 像素布局。覆盖金额不符、名额不足、过期响应、修改依赖、重试与显式退出。
- 在另一个暂停调度的本地实例，浏览器直接调用控制面创建三步测试目标。前两步为标准，最后一步因两个依赖为复杂。试算合计 1.01184 美元，试算前后都余 19 个任务名额，确认及重复提交后余 16 个。模型请求为零。
- 断网 Linux Compose 从 1.106.0 升级至开发构建，暂停调度后试算两步目标共 0.922752 美元，确认后余 18 个名额。重建服务后重放已创建目标仍返回原编号。另一个未提交计划的旧标识返回 409。独立规划累计请求保持 67 次，未因试算、确认或重放增加。


## 费用核对与独立规划

- 运行 `node scripts/test-token-data.cjs`。Edge 的 `scripts/test-cost-reconcile.cjs` 核对两个仓库的跨月记录。整月 67 次共 0.38085 美元，留存 66 次共 0.38076，归档 1 次为 0.00009。整期 5,250 Token，留存 5,180，归档 70。核对今天、近 7 天和近 30 天，覆盖细筛选、304 刷新、旧数据缺少拆分、跨日、状态变化、403 及恢复。
- 运行 `go test ./internal/pilot ./internal/web -run 'TestGoalPlan'`。两个 API 路径对单次额度低一微美元时返回 409，恰好够用时按原价报价，受托查看者无法获取报价。引擎测试覆盖角色、仓库和全局固定限制、在途占用、不同输出上限和缓存高价。拒绝报价不会请求模型、扣费或改变队列。
- `scripts/test-goal-price.cjs` 在暂停调度的隔离实例操作草稿，比较普通和独立预留，验证角色限额、价格继承、缺价、备用模型、切换服务商及演示模式。与费用对账一同验证桌面及 320 像素布局。仅使用本地模拟数据。


## 逐笔下载

运行 `node scripts/test-token-data.cjs` 检查跨时区的同毫秒排序、筛选后所有分组、单目标步骤映射、缺报和真实零、公式前缀、文本引号、极小费用及 810 条跨分块记录。Edge 套件的 `scripts/test-token-csv.cjs` 在两种分页都超出一页时验证 7 组共 14 条，逐字段读取浏览器下载文件，在桌面和 320 像素窄屏核对界面。条件校验为 304 才允许下载，403、快照更新、筛选切换及缺少版本标识均不生成旧文件。


## 看板和任务用量

运行 `go test ./internal/pilot ./internal/web -run 'TestTokenMonth'`。覆盖 UTC 闰年二月、时区偏移、次月归零、部分缺失、溢出拒绝、只读范围、撤权及两版 API 的独立条件读取。Edge 的 `scripts/test-month-tokens.cjs` 验证切换后才读取本月、旧请求取消、费用与 Token 分开显示和跳转趋势。隔离样例共 8 次，含归档 2 次、缺报 2 次，67,500 Token、2.1305 美元。

用下述基准的 `(today|month)` 筛选复测月度快照。10 万调用分布在 100 天，月初至记账日共 4 天时，月度响应 221 字节，三轮中位约 3.28 ms。全部在同一天时响应 227 字节，中位约 5.79 ms。按实际日期运行时，月内天数和样本量会变化。

运行 `go test ./internal/pilot ./internal/web -run 'TestTokenToday|TestTokenHistory'` 和 `node scripts/test-token-data.cjs`。两套 API 路径验证日切、归档、缺报、独立规划可见范围、条件读取、撤权和溢出。完整 Edge 回归包含 `scripts/test-today-tokens.cjs` 与 `scripts/test-task-usage.cjs`。

- 桌面和 320 像素宽的隔离样例中，从看板的 12,500 Token 打开今日趋势，再返回，原任务搜索词保留。另测零调用、全缺报、日期或权限不一致、失败重试。独立的任务样例包含 4 次调用、输入 10,000、输出 2,500、缓存读写 2,000 和 300，留存费用 0.625 美元、累计 0.75 美元。检查弹窗和独立页面。
- 断网 Linux 虚拟机中从 1.106.0 升级到开发构建，重建 Compose 服务后仍为 67 次模拟调用、1,675 Token，其中 3 次归档。看板和同日趋势相符，条件读取返回 304，受托人看不到独立规划，撤权返回 401。重建和查询未增加模型请求。
- 可用 `go test ./internal/pilot -run '^$' -bench '^BenchmarkTokenHistory$/.*/^(today|full)$' -benchmem -benchtime=15x -count=3` 比较相同调用量下的响应。Windows 本地 i5-12600KF、`GOMAXPROCS=3`，100 仓库、1 万任务、10 万调用。分布在 100 天时，今日与完整趋势的三次运行中位数分别约为 3.24 ms 和 15.44 ms，响应为 171 和 2,480,118 字节。集中在同一天时分别约为 5.68 ms 和 5.80 ms，响应为 177 和 26,118 字节。仅测服务端生成快照和编码，不含传输与渲染。非 304 读取仍扫描可见任务的留存调用，结果供复测参照。


## 模型调用前复验日限

运行 `go test ./internal/pilot -run '^TestCallDailyBudget' -count=1`。在全局和仓库两种限制下，先按估价派发写入，在测试阶段捕获实际结算和剩余审查预留，最后核对调用次数、拒绝原因、保留金额与释放的预留。覆盖日限 100 万美元时超出一微美元、更低单价下超出约 `1e-14` 美元、额度相等、备用模型、旧版七角色顺序求和与 UTC 跨日。原有合法报价只允许有限的浮点尾差，不能用前日支出抵消今日费用。


## 连续小额扣费

运行 `go test ./internal/pilot -run 'TestPlannerDailyLimitAfterRepeatedSettlements|TestDailySpend|TestGoalPlanningQuoteWindow'`。

1. 在临时卷完成 30 笔独立规划，每次 600 输入、200 输出、费用 0.001 美元。核对 0.042896 美元日限能覆盖第 31 次预留，低一微美元则拒绝，重启前后结果一致。对固定单价的窗口轮换用例，每次授权和重放都以笔数乘单价精确检查三个日账。
2. 同一任务 18 笔 0.004 美元，原始回执和任务金额在重启前后仍能覆盖下一次 0.038688 美元的预留。另验 1,000 对跨仓调用、极小费用、换日、历史大额计数和损坏备份中的溢出。

## 默认团队每日预算

运行 `go test ./internal/pilot -run 'TestDailyBudgetConfigPrecision|TestRouteCapPrecision'`、`node scripts/test-report-data.cjs` 和浏览器套件的 `test-review-budget.cjs`。不配置路由，给全局或仓库设置 0.296320 美元的日预算。核对设置、路由与向导正确接受，再执行编码、审查直至等待审批。第二个任务不得领取。调低一微美元、超出两个浮点步长或再申请一个输出 Token 应被拦截。

## 停机尝试次数

运行 `go test ./internal/pilot -run TestAllowanceShutdownUsesAttemptCost`。此前调用每轮实际结算 1 美元，本轮 100 个缓存 Token 合计 10⁻¹⁶ 美元。任务累计金额的浮点表示不变时，仍按本轮回执消耗尝试次数。核对仍有余量、已用尽最后一次、最后一次零费用三种状态，重新加载快照后验证实际派发。

## 跨日结算

运行 `go test ./internal/pilot -run 'TestChargeDayMidnight|TestAccountingDay'`。模拟旧账最后一次读取在 12 月 31 日结束前 1 纳秒，结算时已到次年 1 月 1 日第 1 纳秒。任务与独立规划分别检查回执、长期趋势及全局、仓库、角色日账。旧日 1 美元应清零，次日 0.125 美元应保留。主机回拨一小时后再次结算，仍归入同一记账日。启动恢复的未知调用按原登记日估算。

## 1.107.0 容器升级与重建

本机断网 Linux AMD64 虚拟机使用 Docker Compose、两组本地编译的控制面和执行器、一次性数据卷及模拟上游。此项验证状态兼容和计量，未访问云模型。页面筛选和导出另由 [Edge 用例](#目标步骤用量)覆盖。

1. 在 1.106.0 完成 65 次独立规划，再用同一卷启动 1.107.0，重放第 65 次后追加两次。总共只收到 67 次上游请求。留存的 64 条共 1,600 Token、0.005760 美元，其中 32 条明确报告零缓存读取，32 条未提供拆分。另有 3 条归档共 75 Token、0.000270 美元。长期趋势合计 1,675 Token、0.006030 美元。
2. 两组可执行文件均能校验升级前后的快照和带有已知定时扫描计数的副本。重建容器后，留存明细和标签与重建前相同。重放第 65 和 67 次未新增请求，已经移出明细的第 3 次返回 404。
3. 暂停调度，创建有前置依赖的两步目标。再重建一次，目标编号和步骤顺序保持不变，未把独立规划计入该目标。管理员和限定仓库的只读凭据分别以各自的 `ETag` 得到 304。撤销凭据后，即使带原标签也会收到 401。
4. 两个服务以 10001 身份和只读根文件系统运行，控制面不挂载 Docker 套接字。虚拟机内 247 项维护测试通过。另在 Linux AMD64 和 ARM64 各执行启动、状态锁、任务、用量读取与重启检查。

## 跨 SDK 工作流

运行 `python gateway/loopback.py` 时，`TestSDKGatewayLoopback/workflow` 会在一个临时数据卷里执行完整任务。三个 SDK 通过 HTTP 访问本机模拟服务。仓库、测试命令和发布目标使用本地替身。不会调用云模型或创建真实 PR。

1. OpenAI Agents 生成规划，Anthropic 适配器根据规划改动 `src/y`，测试通过后交给 Gemini 适配器审查。每个角色的输出上限均为 1,536。普通别名无需查目录，固定别名在执行前共核对一次目录。
2. 对照各角色、任务、仓库和每日账本。三次调用合计输入 129、输出 30，共 159 Token。缓存读取 20、写入 3，均包含在输入内。三次调用中两次报告了缓存拆分。按测试单价，预留 0.710272 美元，实际记账 0.000384 美元，剩余预留已释放。
3. 重启后核对补丁摘要、待审批编号和账本。仓库只读账号可以查用量，无法批准补丁。撤权后不能再读历史。审批通过后只向本地替身发布一次，补丁与批准时的摘要一致。再次重启后，发布、模型和测试均未重复执行。

## SDK 缓存计量

在已安装 `gateway/requirements.txt` 的环境运行以下两组测试。只向本机模拟上游发送请求。

1. 在 `gateway` 中执行 `python -m unittest discover -v`。覆盖成功、明确失败和 HTTP 429、503 错误，比较顶层与嵌套命中、未命中、明确零、空值和缺失。单独验证矛盾计数、无效类型、缺少必填总量和无效缓存时长拆分。
2. 在仓库根执行 `python gateway/loopback.py`。普通、固定别名各执行 20 次上游请求。三个 SDK 各 5 次，另有两次 OpenAI Agents 的空拆分响应和[跨 SDK 工作流](#跨-sdk-工作流)的三次调用。Go 控制面以相同单价核对 43 输入、10 输出，顶层命中 18 时计 0.000109 美元，另外两种协议的空缓存字段保留总量并按 0.000136 美元计价。

在 QEMU 的 Linux amd64 和 arm64 虚拟机里分别断网复验了网关镜像。每个架构核对 Python 3.12.16 slim 基础层摘要，构建时复制 50 个本地 wheel，并以 `PIP_NO_INDEX` 和 `PIP_FIND_LINKS` 代替联网安装。最终阶段与 Compose 配置未改。两边容器内均通过 42 项单测，文件系统只读，进程 UID 10001。健康检查返回 200，匿名读取目录返回 401。固定的 writer 别名声明上限 8,192，请求 8,193 时返回 422，未绑定和过期的 writer 别名均返回 412。该检查不覆盖物理 ARM 主机或真实云账户。

## 组内用量及费用占比

- `node scripts/test-report-data.cjs` 校验七种排序、明确零、无效缓存、未知用量、只返回输出的调用、同值时间顺序与原始数据不变。模拟 69 次各 340 输入、82 输出、0.0002725 美元的独立规划。留存 64 次，归档 5 次，整期与两个小计重组后均应显示 0.018803 美元。原值保留，另一笔 0.01880249999 美元仍不能对账。
- `node scripts/test-ui.cjs` 在桌面和 320 像素 Edge 上切换四种分量与次数。核对组内写入 300、200、100、0、缺失，导出三组写入共 2,200。费用页以 1.50、0.000504 和 0 美元核对三组占比、辅助技术读数、单独计费及全零时的占比条。
- 另在本机启动控制服务和模拟模型，按每百万输入 0.5、输出 1.25 美元生成上述 69 次独立规划。复用有效报价并使用独立确认键，窗口变化后重新报价。服务重启后重放最后一笔，模型请求仍为 69 次。桌面与 320 像素 Edge 均导出 29,118 Token，其中留存 27,008、归档 2,110。页面显示 0.018803 美元，整期导出保留 `0.01880249999999999`。

## SDK 超长回执

- 在 `gateway` 目录执行 `python -m unittest discover -v`。使用多字节字符、引号、换行和反斜杠生成恰好 262,144 和 262,145 字节的响应。前者原样返回，后者丢弃整个输出，保留实报读写、明确的零或缺失的拆分。两种情况均只调用一次。
- `python gateway/loopback.py` 以 Go 客户端、实际网关和三个 SDK 访问本机模拟上游。分别跑普通和固定别名，各轮的请求次数见[SDK 缓存计量](#sdk-缓存计量)。含 128 KiB 制表符的合法审批 JSON 在转义后超限，核对 HTTP 200、已计费失败、无审批结论、无重发和原始金额。
- `go test -count=2 -run '^Test(AgentSDKBindingRecovery|GoalPlanningSDKBindingRejection)$' ./internal/pilot`。编码失败后两次重启仍只计 43 输入、10 输出和 0.000120 美元，含缓存读取 2、写入 3。规划案例按另一套价格结算 0.000063 美元，明确零读取仍可核对，重复提交和重启不触发第二次生成。

## 多仓用量性能

用相同输入对照 `8acb082` 与 1.107.0 中的用量优化提交 `f4c759b`。以下是本机合成数据的中位数，不包含外网、磁盘加载和页面绘制，不作为 CI 耗时门槛。

| 层次 | 数据量 | 原耗时 | 优化后 |
|---|---|---:|---:|
| Edge 单次响应解码 | 100 仓、8,000 次调用、4 组标签 | 4.95 ms | 2.30 ms |
| Edge 单次响应解码 | 100 仓、40,000 次调用、4 组标签 | 26.65 ms | 14.75 ms |
| Go 长期趋势 | 100 仓、10 万次调用、同一天 | 12.45 ms | 6.01 ms |
| Go 长期趋势 | 100 仓、10 万次调用、100 个记账日 | 26.13 ms | 17.21 ms |

- `node scripts/bench-token-usage.cjs` 测试 1 组及 4 组标签。可附加旧版 `report-data.js` 路径。每任务 8 条调用，每次重新解析，预热 3 次后取 9 次中位数。Node 24 下 4 万次调用、4 组标签的解码从 39.67 ms 降至 13.72 ms。上表另用 Edge 159 离线交替运行两版的 `usageSnapshotOf`，各预热 4 次再测 16 次。JSON 解析单独计时，4 万次调用约 8.60 ms。
- `node scripts/test-report-data.cjs` 验证时间戳跨 UTC 闰日、同一编号跨响应变化、无效记录不产生筛选项、独立规划和任务调用共享标签时仍各自结算。
- `go test -run '^$' -bench '^BenchmarkTokenHistory$' -benchmem -cpu=1 -count=5 -benchtime=5x ./internal/pilot` 从锁内读取授权记录到锁外汇总并编码 JSON。每仓 100 项任务，每任务 10 次调用。单日分配次数从 100,063 降至 64，跨 100 天从 100,146 降至 245。完整响应分别保持 26,118 和 2,480,118 字节。逐行校验日期、来源、缓存、费用和计量，条件命中不返回正文。

## 目标步骤用量

1. `go test -run '^TestGoalUsage' ./internal/pilot ./internal/web` 验证按目标裁剪回执和标签，覆盖归档、重启、演示、同仓其他目标、无回执费用、撤权、压缩、版本化路径及条件读取。
2. `node scripts/test-report-data.cjs` 验证有序步骤、累计费用、留存与全局范围隔离，拒绝错误目标、跨仓任务、规划回执、缺步、无效金额及旧缓存误用。
3. `node scripts/test-ui.cjs` 在桌面和 320 像素下查看三步样例。目标累计 0.75 美元，留存 0.50 美元和 12,500 Token。仅看失败记录时筛选区剩 3,500 Token，导出的步骤对照仍是全部记录。加入缺用量的中断后，只看实报也要保留步骤的估算提示。验证 304、错误目标、完整仓库响应、权限失效、返回、刷新及真实演示任务。
4. 清空三步回执并保留累计费用，默认范围导出应含原三笔金额、零留存和缺失提示。切换日期或调用状态后没有匹配时禁用导出。用同编号、同仓库但已隐藏里程碑的目标替换返回结果，确认旧搜索词没有复现。

## 规划记录中的未知用量

`scripts/test-goal-plan-history.cjs` 由完整浏览器回归调用。核对拒绝、生成中、中断、零价格、已估算费用，以及 10 输入和 0 输出、0 输入和 9 输出。缺失用量不得显示为两项都是零。保留有真实用量的调用时长，恢复的预留金额不当成真实耗时。

## 分项趋势和图表点选

1. `node scripts/test-report-data.cjs` 验证旧记录只有正数、明确上报零、未报用量但有费用、全空、并列峰值、旧分期无拆分与原始汇总不变。
2. `node scripts/test-ui.cjs` 在 1360 和 320 像素下逐项核对柱高、日期和日月汇总。近 30 天样例的 12 月 27 日写入峰值为 450 Token。切换来源后，规划的读取峰值在 12 月 30 日，写入峰值在 1 月 1 日。点选、方向键、Home、End、跨十期切换和回到峰值都不额外访问接口。
3. 两天四个模型分别在输入、输出、缓存读取和写入排首位。进入明细后核对模型、失败筛选、重置、导出和返回位置。点选非峰值日期，返回后恢复焦点。重新授权的记录中缺少该日时，不展示旧的明细入口。

## 旧任务费用缺口与跨仓核对

- `go test -run '^Test(TokenHistory|TokenArchive)' ./internal/pilot`。旧卷重启后，调度账本有 3 美元，唯一的失败回执估算 1 美元且用量缺失。授权范围内的趋势必须提示不完整，只计 1 次、1 美元。不具备该仓库权限的读者看不到这个缺口。检查无回执、过期活动、旧期费用、满额归档、微小金额、舍入边界与条件缓存。
- `node scripts/test-report-data.cjs` 和 `node scripts/test-ui.cjs`。两个仓库分别有 94 和 93 个任务，每个任务包含三笔调用，每笔 340 输入、82 输出。核对总计 561 笔、190,740 输入、46,002 输出。分仓加总与逐笔加总的末位不同，页面都应显示 0.105188 美元。对账成功时 JSON 保留原始金额。把分期金额改成 0.10518749999 后应拒绝对账。

## 归档对账

1. `go test -run '^Test(TokenArchive|TokenHistory|ReportCurrentGrant)' ./internal/pilot ./internal/web`。核对旧桶原值、零费用、极小金额、全归档、混合记录、重启、跨仓库权限、独立规划、撤权、条件缓存与原卷不变。
2. `node scripts/test-token-data.cjs` 校验新旧数据混合、闰日、日月分期、错误拆分和极小正金额。已归档的 1e-18 美元与 12 美元合并后，即使减法得到零，也要保留原始小额。
3. `node scripts/test-ui.cjs` 在桌面与 320 像素 Edge 中对照分期 2,500 Token / 0.75 美元、留存 2,300 / 0.25、归档 200 / 0.50。筛选后只剩一次失败调用，导出仍可核对三个小计。测试旧版缺字段、分期不完整、分项不符、状态改变与撤权时清空。另以临时控制服务实测首笔独立规划和写入第 65 笔后的窗口，重启后按回执 UTC 日期核对归档与留存。
4. `scripts/test-token-coverage-upgrade.py` 用 1.104.0 生成 65 笔模拟规划。只读与重放后旧程序仍能读取，再记两笔并重启后合计 67 次、1,675 Token，旧归档中 1 次缓存拆分未知。此时旧程序拒绝读写它无法保留的新拆分。
5. 本地离线 Linux Docker Compose 由 1.105.0 升级至开发构建，复用数据卷再重建。核对模拟规划整期 67 次、1,675 Token、0.006030 美元，留存 64 次、1,600 Token、0.005760 美元，归档 3 次、75 Token、0.000270 美元。重建前后上游请求均为 67 次。


## 按记账费用追溯

- `node scripts/test-token-data.cjs` 以两种用量快照比对 7 个模型。未报 Token 的失败调用占 12 / 12.75 美元，费用排名从第七升为第一。检查仅实报 0.75 美元、全零金额、同价次序、非法字段以及隔离仓库和独立规划。
- `scripts/test-token-trace.cjs` 使用本机 Edge 和模拟只读数据。核对按日、按月、峰值与分期、明细排序、费用同价时按时间、筛选重置、归档范围和导出。对照 12、0.000125 和 0 美元三个模型的占比文字及无障碍值。快照更新后不得导出旧归档数。撤权后清空明细并禁用导出。
- `scripts/test-token-history-volume.cjs` 使用临时控制服务，重启后以 65 次回环规划验证留存窗口，导出分组总额必须等于时段内的留存回执。返回趋势不再触发模型调用。两份浏览器用例均由 `node scripts/test-ui.cjs` 执行。


## 趋势追溯

运行 `node scripts/test-report-data.cjs` 和完整的 `node scripts/test-ui.cjs`，浏览器测试需按下文配置临时控制面和 Chromium。分两种方式核对数据。

1. `test-token-trace.cjs` 在 Edge 中拦截只读响应。选择近 366 天、按月、`demo/checkout` 和研发任务。用量峰值已全部归档，费用峰值为 2026 年 1 月 15 至 31 日。两次留存调用合计 2,300 Token，另一次已归档。筛选失败后 JSON 只有 1 次、1,400 Token 的汇总。窗口外、其他仓库和独立规划均不计入。验证重置、键盘选择日期后返回、趋势请求遇到 503 后重试、第二页和焦点恢复、320 像素布局与退出追溯。
2. `test-token-history-volume.cjs` 使用临时数据卷、真实控制面和回环模型。重启后将 65 次调用的 27,430 Token 与留存 64 次的 27,008 Token 对账。按 UTC 分期核对明细，导出和返回趋势只触发读取，模型请求仍为 65 次。

`test-token-revalidate.cjs` 另测条件刷新和 403。请求等待期间清空旧结果，匹配的 304 才能复用同页快照。失去原仓库或所需规划权限后不展示旧内容、不允许下载。两次读取的状态标记不同时不沿用上次的归档数量。


## 服务商绑定输出上限

- `go test -race -count=3 -run '^TestProviderSDKOutput' ./internal/pilot`。核对固定与普通别名、规划主备、独立目标拆解、条件变化、跨服务商脱敏和密钥切回。1,025 条别名中超出视图上限的条目不得带出上限。刷新过程中隐藏旧匹配，新目录没有上限时不得沿用旧值。
- `node scripts/test-ui.cjs` 会运行 `scripts/test-provider-sdk-output.cjs`。独立实仓模式控制面、临时卷和回环网关，每次手动检查仅一次 `GET /models`。编码主选 8192 与限额相同，备用 8192 超过 4096。任务规划 2048 和独立拆解 4096 共用上限 3072，只有后者超限。规划备用未声明上限。核对默认和额外服务商切换、非 SDK 无字段、桌面及 320 像素、无生成请求和零新增费用。 等满 30 秒冷却后再次检查。暂缓回环响应时左右两处均显示正在检查，旧上限与超限汇总已清除。目录改为 16,384 后五行均更新，两次手动检查共读取两次目录。

## SDK 根地址提示

`scripts/test-agent-sdk.cjs` 在桌面与 320 像素下检查默认和额外服务商。覆盖末段 `/models`、`/runs`、尾斜杠、版本前缀、协议切换与更正地址。核对辅助说明与输入的关联、提示中不回显地址、编辑不发起探测，并通过控制面验证合法的自建挂载路径在导出时保留。

## 混合别名输出检查

`go test -race -count=3 -run '^TestAgentSDK(MixedAliasOutputLimits|BindingDispatch)$' ./internal/pilot`。用内存传输模拟网关，不连接外部模型。修复前，固定编码和普通审查共用目录，上限为 1024 的审查在编码后被拒，模拟账面已有 0.000064 美元费用。修复后，普通主用别名不论排在固定别名前还是后，输出超限时均只读取一次目录，生成、费用、剩余预留和发布数均为零。检查部分目录中的已知与缺失条目、未知上限、备用模型和跨服务商同名对照。

## 长期费用趋势

- `go test -count=3 -run '^TestTokenHistoryCostWithoutUsageHTTP$' ./internal/web`。使用内存传输返回 503 空响应，管理员账面、无版本接口和 v1 接口的费用等于报价，失败、估算、缺用量各 1 次。重启后用原键再次提交，模型请求总计 1 次。限定仓库的查看者只能看到历史成功任务的 19 个 Token 和零费用。
- `node scripts/test-ui.cjs` 在桌面和 320 像素下核对模拟的 30 天趋势。用量峰值为 12 月 27 日的 9,000 Token，费用峰值为 1 月 1 日的 0.625 美元。12 月 31 日两次调用没有 Token，但费用合计 0.25 美元，费用柱高应为峰值的 40%。切换指标后仍停在分期第 2 页，导出仅 `metric` 改变。再按月核实峰值，覆盖两种自动切换和零费用、无用量的组合。
- `scripts/test-token-history-volume.cjs` 从隔离实仓控制面读取 65 次回环规划的账面金额。重启后逐日比对费用柱高与导出的分期金额，确认切换图表后的总额、缓存覆盖和模型请求次数不变。

## 长期缓存覆盖

- `go test -count=1 -run 'Test(TokenArchive|TokenHistory)' ./internal/pilot ./internal/web`。验证同日新旧记录混合、明细滚动、并发结算、写失败回滚、重复读取、条件请求、权限撤销与重启。7 次调用中有 2 次缺用量，3 次旧归档无法核对，另 2 次中 1 次保留拆分，结果为 50%。
- `TestTokenArchivePlanAcrossMidnight` 用两个连续记账日验证跨日和重启。第一天的 64 次规划进入第二天后仍可按原键重放。用新键确认昨天的报价会被拒绝，模型计数不变。重新报价后第一条归档仍属于第一天，第二天只记 1 次。`test-token-history-volume.cjs` 和 `test-token-coverage-upgrade.py`仅在确认记账日已推进、模型请求数未增长且报价除版本标识外完全一致时，才能用原键重新确认一次。
- `node scripts/test-report-data.cjs` 核对输入为零且只有输出时的计数。`node scripts/test-ui.cjs` 在桌面与 320 像素下验证筛选、分期、数据缺口和 JSON。隔离控制面实测 65 次回环规划合计 27,430 Token，拆分覆盖为 0/65，重启后结果一致。
- `python3 scripts/test-token-coverage-upgrade.py /path/to/forgepilot-1.104.0 /path/to/forgepilot-candidate` 需要两份可在本机执行的控制面。脚本仅使用一次性目录和回环模型。先让 1.104.0 写入 65 次调用，再以候选版本读取并重放。覆盖为 32/64，1 次旧归档未知，此时旧版仍能读取。新增两次后共 1,675 Token，费用 0.00603 美元，覆盖为 33/66，重启后不变。旧版的 `-check-state live` 和 `-check-token-archive live` 均拒绝新卷。已在 Windows 上实测。
- 用候选程序的两种检查逐一验证 7 个有效样本和 `scripts/test-maintenance.py` 的 159 个非法样本。维护测试还覆盖备份、恢复和停机前后复检。`scripts/test-linux.sh` 已在离线 QEMU 的 AMD64、ARM64 上核对两种检查，旧行和混合行通过，越界行被拒，`/data` 保持空目录。`scripts/test-compose.sh` 另在 CI 中检查项目 Dockerfile 构建的镜像。
- Linux AMD64 离线回归使用 1.104.0（`eebad66`）和 1.105.0（`929f2eb`） 的控制面与执行器。在 QEMU 内运行 Docker 29.10.2 和 Compose 5.8.1，沿用 `compose.yaml` 和 `compose.live.yaml`。用本地 Alpine 与两组二进制装配镜像，未拉取 GHCR 镜像。两服务均以 UID 10001 和只读根目录启动，只有执行器挂载 Docker 套接字。
- 在一次性实仓卷执行 65 次回环规划，保留卷更换两个容器，再执行 2 次并再次重建。每一步都核对模型实际接收的请求数（65、67、67）。最终 64 条明细与 3 条归档合计 1,675 Token，含 8 个缓存读取 Token。模拟费用 0.00603 美元，拆分覆盖 33/66，1 次旧归档未知。受限查看者看不到规划明细，撤销后读取返回 401。维护工具用两版镜像核对快照，旧卷两版均通过，新统计落盘后仅新镜像通过。

## 缓存读取排行

`node scripts/test-token-data.cjs` 使用已知命中、明确零值、缺少缓存、非法拆分以及未记录用量等调用，检验当前指标可用性优先，调用次数仍计入所有调用。`scripts/test-token-usage.cjs` 在桌面和 320 像素下按缓存读取排序，核对 2560 个 Token 的四组明细。只保留失败调用后合计 2535 个 Token，默认选中零命中模型。逐组比对导出顺序、`sort` 和覆盖计数，不重复请求报表。

## SDK 别名限额

- `go test -count=1 -run 'Test(InspectCatalogSDKLimits|AgentSDKOutputLimitsHTTP|AgentSDKBindingDispatch)' ./internal/agent ./internal/web ./internal/pilot`。覆盖非法限额、相互矛盾的重复条目、可见别名、授权与普通协议兼容。固定审查别名上限 1535，默认审查请求 1536，预期只读一次目录、零次生成、零费用。重启不自动重试，改正后手工重试完成编码和审查。
- `scripts/test-sdk-limits.cjs` 在隔离的 Edge 会话中替换目录，核对主备与继承、同样缩写的不同指纹、过期提示清理、显式值与默认值、规划任务与独立拆解的差异、桌面与 320 像素布局。保存能力不受提示影响。
- `gateway/test_server.py` 核对配置类型、绑定不变、等于上限放行、繁忙时优先拒绝超限。`gateway/loopback.py` 在普通与固定别名下分别向三种 SDK 请求 1537 个输出，网关限额为 1536，六次均须被拒绝且没有上游请求。随后按上限发出常规请求并核对计量。

## 小额费用显示

`scripts/test-small-cost.cjs` 随 `scripts/test-ui.cjs` 运行。Edge 在本机演示会话临时替换只读响应，检查任务看板、运行环境、仓库和 7 个目标的费用。测试中预算 0.003126 美元、已用 0.003、预留 0.000001，可用应为 0.000125。再核对站内预算提醒、极小值、明确零、字段缺失、进度清理和读数恢复。在 1360 与 320 像素宽度检查金额和横向布局，退出后移除模拟数据。

`scripts/test-token-history.cjs` 对照同一天的任务与两次独立规划，均无归档。三次合计 160,001 Token。明细原值为 `0.08000049999999999`，按来源分组后为 `0.0800005`。核对明细、趋势总额、峰值和分期行均显示 `$0.080001`，两份下载分别保留各自的原值。`scripts/test-report-data.cjs` 还检查了略低于和高于舍入边界、低于显示精度、金额缺失以及大额费用。

## 错误响应与部分计量

- `go test -count=1 -run 'Test(ChargedSignal|PartialMeter|PartialCachePrice|AgentSDKDispatch)' ./internal/agent ./internal/pilot`。模拟拒绝、限流和上游故障，检查同钥退避、轮换、备用与任务重试均不会重复发送可能已计费的请求。对照明确零值、其他协议、嵌套错误与目录查询。重启后核对单次费用、尝试、任务、仓库、角色及全局预算。
- 保留 16,000 个缓存写入时，普通输入缺省、负数和文本三种回执的[示例费用](configuration.md#预算金额)应一致。独立规划报告 7 个输出、8,000 个缓存写入而未提供总输入时，按 10,848 个输入估算，费用为 0.802855 美元。已知写入超过预留时不截断。重复提交同一请求不得重发。
- 在已安装网关依赖的环境中，从 `gateway` 运行 `python -B -m unittest test_providers test_server`，再从仓库根目录运行 `python -B gateway/loopback.py`。使用三个真实 SDK 与本机模拟服务，对普通和固定别名核对正常、终止和 HTTP 错误三种响应。错误中即使带批准结果也只能结算 43 个输入和 10 个输出。缺失、重复、类型或总数异常时不得将回执视为已核实。以上不验证生产账单。

## 模板角色副本

`scripts/test-role-drafts.cjs` 从页面读取模板目录，组合所有已知子角色标记，在 Edge 中复制并核对导出的指令、未知标记、空建议列表及停用状态。保留原角色时重复试算应无变更，移除原角色再套用时应新增模板步骤。副本始终独立。检查角色文件重新导入与放弃草稿。


## 按来源应用工作流模板

- `go test -run '^TestWorkflow' ./internal/pilot ./internal/web`。10 个模板逐一试算 9 种来源。核对首次、返修和两类重审报价，保留已有角色的参数、来源、顺序和模型。检查改名后重新启用、幂等、跨范围冲突、无模板、非法字段、版本、权限和两个 API 路径。
- `TestWorkflowSourceTemplateRuntime` 使用真实模型客户端与本地模拟传输，载入保存后的角色。Issue 首轮被依赖复核退回，重启后返修，合计 8 次模拟调用、0.0008 美元。手动任务只调用主模型和内置审查，合计 0.0002 美元。两者均停在人工审批，核对预留、角色账本与实际调用顺序。
- `scripts/test-workflow-source.cjs` 通过 `node scripts/test-ui.cjs` 运行。Edge 桌面及 320 像素下核对来源、费用与应用确认，模拟旧服务端忽略范围与伪回显。切换来源、修改后还原草稿都要求重新试算。仅预览时没有设置写入。


## 生成补丁前的重试

- `TestPrePatchSnapshotRetryPhase` 覆盖首次执行、测试返修、审查返修各自的自动重试、重启恢复、耗尽次数后手动重试。快照故障没有调用或费用，历史只记录「仓库与发布」。恢复后对照任务预览、实际调用列表、输入建议、原反馈和人工审批。
- `TestPrePatchModelRetry` 在内存 HTTP 传输层模拟 400、401、403、429 和 503，分别走规划和编码，检查首次及返修。另用连接失败验证首次编码。重启后按原阶段执行，已计费的规划保留一次结算，核对总费用与发布次数。
- `TestManualContextBudgetBeforeAnyRole` 让仅首轮执行的审查专家使用 8 KiB 上下文，重启后手动重试仍提示超限，零次模型调用。`TestRoleCapBoundaryStopsUnfundedFallback` 核对备用预留不足时没有新反馈。`TestModelErrorsAndRedaction` 区分类型化错误和相同文本，保留不确定响应的计费与重试约束。


## 审查故障重试

`go test -count=2 -run '^TestReviewRetry(PhaseAfterAuthError|RoleBudgetAfterClaim|PhaseAfterRouteCap)$' ./internal/pilot`。模拟首轮 401、并行 401 与 503、返修 401 和次数耗尽后的手动重试。另让两个任务共同预留 0.14 美元角色额度，首个复核实报 0.08002 美元，第二个任务暂停派发。重启后仍不能省略仅首轮启用的 QA。调高至 0.20 美元后恢复完整复核。路由超支停止后，手动重试也必须经过 QA。

`go test -count=5 -shuffle=on -run '^TestReviewRetry(PhaseAfterTransientFailure|OutageExistingPR)$' ./internal/pilot`。模拟直连模型和仓库，核对主备 503、仅首轮角色 429、返修后再失败、并行多故障、并行部分通过、并行明确退回和已有 PR 手动重试。重启后按原来源、首轮或返修状态核对实际调用序列和费用，故障阶段不得发布。


## 角色预算边界

- `go test -count=2 -run '^TestRoleCapBoundary' ./internal/pilot`。使用模拟计量。配置 0.115904 美元可预留、结算主调用 0.06 和备用 0.055904，配置少一微美元会拒绝。主调用多计一个输入 Token 或已用尽额度时，不能再切换备用。核对调用次数、单次重审、独立规划、日账本与预留释放。
- `node scripts/test-report-data.cjs` 检查路由表单及两个和三个浮点表示步长的差别。`scripts/test-review-budget.cjs` 在完整浏览器回归中核对实仓模式下的审查角色、路由和两种重审试算。测试使用本地响应和临时草稿，不保存真实配置。


## 小额账本差额

`scripts/test-report-data.cjs` 核对加总顺序、账本与留存记录先后次序、零值和极小正数。`scripts/test-report-coverage.cjs` 对照无差额与有差额两种情况。留存费用为 50.000000499 美元、账本为 50.000000501 美元时，两笔金额分别显示 `$50.00` 和 `$50.000001`。费用页显示小于百万分之一美元的差额，运行报告给出相同警示。JSON 的 `coverage.daily_mismatch` 为 true，保留未舍入金额。


## 运行报告用量覆盖

`scripts/test-report-coverage.cjs` 在本地控制台向页面提供六次模拟调用，覆盖真实零缓存、未上报、估算中断和重试。核对任务详情、各轮尝试、模型与 Agent 分组、Token 页、报告及下载的 JSON。桌面和 320 像素视口下检查溢出。

预期用量覆盖为 3/6，缓存拆分覆盖为 2/3。输入 103、输出 23，读取 12、写入 2，费用 0.875 美元。未结束的中断不进入失败率分母，保留估算的 0.25 美元。切换模型分别核对明确零缓存、缺少拆分与缺少用量。


## 规划拒绝后重新估价

`TestGoalPlanRejectionCode` 排除没有明确拒绝、费用不为零、已估算和回执不完整的情况。`TestGoalPlanSDKReceiptsHTTP` 通过本机模拟网关验证 409 的原因、重启、原编号重放、未确认拦截和确认新编号后的一次实际派发。新旧编号分别返回各自结果。

`scripts/test-plan-requote.cjs` 在 Edge 拦截规划请求，用相同文案对照普通冲突、错误状态码和三类明确拒绝。验证重新估价断网、缺少回执窗口、重复报价、重新确认路径、修改输入、恢复旧编号，以及新请求断网后按新编号重放。在 1360 和 320 像素视口检查布局并保留人工清单。


## 无效角色输出

`TestAgentSDKInvalidRoleContent` 验证 SDK 输出无效时保留输入、输出和缓存读写量，不泄露摘要或回复。`TestAgentSDKInvalidContent` 对照九组任务，覆盖规划建议、补丁摘要、编辑列表以及真实匹配冲突。保留重试额度，核实无效回复只扣一次、重启不再调用、原反馈不变。人工重试返回有效补丁后仍需审查和审批。匹配冲突单独验证仍能自动返修。


## 明确零输出结算

运行 `go test -count=2 -run 'Test(AgentSDKMeteredUnknown|AgentSDKDispatchAndCosts|GoalPlanningSDKBindingRejection)' ./internal/agent ./internal/pilot`。使用模拟传输返回 502 和 `unknown`。编码任务输入 20，其中缓存读 4、写 3，输出 0，费用为 0.000042 美元。独立规划输入 7，输出 0，费用为 0.000007 美元。重启、原编号重放后检查回执、任务、仓库和角色账本，不得重发。另测缺失用量、空值、重复计数、越界缓存和混入输出文本。


## SDK 空缓存明细

按 [SDK 缓存计量](#sdk-缓存计量)运行两组网关测试。`test_openai_nullable_cache_details` 核对空对象、字段为 `null`、明确的零、部分有效缓存计数与非法类型。

- 两次均有 43 个输入、10 个输出。输入按每百万 2 美元、输出按每百万 5 美元计算，合计每次 0.000136 美元。缓存费用为零，拆分未上报。
- HTTP 200 接受有效的审查结果。HTTP 429 即使同时包含看似有效的批准结果，也只保留用量，状态不确定，无反馈、不批准、不自动重发。


## 目标基准分支

- `go test -count=2 -run 'Test(CreateGoalAtBase|GoalRepositoryBasesHTTP|GoalExpectedBaseHTTP)' ./internal/pilot ./internal/web`。覆盖同分支恢复、大小写、切换与切回、权限、摘要与完整视图、条件请求、格式校验和旧客户端。变更分支后旧请求应返回 409，任务数、配额和既有目标不变。
- `scripts/test-goal-base.cjs` 在 Edge 切换仓库、保留长分支名、处理冲突，检查取消和确认两条路径、优先级与依赖、320 像素布局及再次打开。`test-goal-unicode.cjs` 对实际提交的分支和全部文本逐字段断言。
- `scripts/test-goal-base-volume.cjs` 使用独立的暂停调度卷、实仓模式控制面、回环模型和空执行器。在原目标已创建但表单仍打开时切换配置并重启，核对旧提交、人工切换、再次提交和重启后的两个目标。不得产生模型费用或发出 GitHub 写入。

## 规划回执逐出与找回

- `go test -count=1 -run 'Test(GoalPlan|PlanQuote|PlanExact|GoalLookup)' ./internal/pilot ./internal/web`。1.102.0 在同一进程内完成 65 次模拟调用后，重发首条确认会触发第 66 次调用。开发版使用 130 次独立授权跨越两轮保留上限，核对真实请求计数、三层账本、审计、预留和回执。两个 API 前缀的过期确认均返回 409。按原键找回检查相同输入的多份草稿、错误键、权限、失败、逐出和重启。
- `scripts/test-ui.cjs` 中的 `test-plan-window.cjs` 在 Edge 拦截规划响应，模拟断网、404、409、版本切换及缺少记录范围，核对路径与费用的两项独立确认和 320 像素窄屏。`test-plan-receipt.cjs` 通过实际控制面和回环模型读取原回执，核对输入 340、输出 82、合计 422，确认找回与导出不增加调用，重启后缺少用量的估算不计入平均值。
- 本地兼容性实测使用同一临时卷，按 1.102.0 → 开发版 → 1.102.0 → 开发版交替启动。第一次调用记录 0.0015 美元，升级后按原键找回、重送已保留确认和拒绝未匹配的旧报价均未新增费用。显式用新报价和新编号授权第二次调用后，两版均读到 0.003 美元和两条记录。最后按两个编号分别取回对应草稿，无任务入队。仅使用本地模拟模型。


## 精简用量快照

- `TestUsageViewHTTP` 对比授权相同的 `report` 和 `usage`。核对顺序、标签、费用、空数组、规划回执、已知零和未提供的缓存拆分。缩小账户权限后，旧会话返回 401。重新登录并发送旧校验标识只能读到新范围内的记录。`TestUsageView` 系列还验证脱敏后标签合并和条件请求前的授权复核。
- `node scripts/test-report-data.cjs` 将同一批调用分别交给两种解析器，逐一核对筛选、分组、仓库、费用和留存警告。缺少标签、错用响应和非整数或越界下标必须被拒绝。`test-token-revalidate.cjs` 通过浏览器核对接收损坏下标后清空结果、禁止导出，再次刷新能恢复。
- `scripts/test-linux.sh` 在两个架构的 Linux 中检查任务创建后和重启后的相同任务编号、模拟状态、标签和零费用。`scripts/test-compose.sh` 在控制面容器外检查匿名调用、授权读取、任务范围和凭据泄漏。
- 另在无外网 Linux AMD64 虚拟机中以本地导入镜像运行 Docker Compose。1.104.0 的 65 次模拟规划升级后再执行两次，重建控制面与执行器。比较完整报告和用量快照，64 条留存回执合计 1,600 Token 和 0.005760 美元，32 条明确零拆分，32 条未知。条件请求返回 304，普通读者看不到独立规划，撤权后返回 401。未使用真实计费模型或远程镜像。
- 在同一台 Windows amd64 主机上以 Go 1.27.5、`GOMAXPROCS=3` 运行 `go test ./internal/web -run '^$' -bench '^Benchmark(Report|Usage)Encoding$' -benchmem -benchtime=300ms -count=2`。1,000 项任务各有 8 次合成调用，半数任务归档。下表是本机 HTTP 处理及响应记录器的结果，未计网络传输和页面解析。标签重复程度会影响压缩效果。

| 请求 | 完整报告字节 | 用量快照字节 | 用量快照两轮每次用时 |
| --- | ---: | ---: | ---: |
| 原文 | 2,169,695 | 1,014,745 | 5.10、5.07 ms |
| gzip | 103,427 | 61,251 | 6.12、6.01 ms |
| gzip 协商且未变更 | 0 | 0 | 3.79、3.99 µs |


## 分析页筛选与条件读取

- `go test -count=3 -race -run 'Test(UsageView|Report|TaskViews|AccountSession|Privacy|Token|DashboardSummaryGzip|SummaryGzip)' ./internal/pilot ./internal/web`。`TestReportCurrentGrant` 复现初次认证后、取得报表锁前撤销授权的情况。退出其中一个会话、撤销仓库令牌后，有无验证标识都必须拒绝旧身份，同一账户的独立会话仍能读取和复核。`TestReportEncoding` 覆盖两个接口前缀、三种报表视图、不同角色、错误、明文与 gzip、空正文 304 和任务更新。
- `scripts/test-token-filter.cjs` 和 `test-costs.cjs` 让两家服务商使用同名模型。切换后须清空旧排行、详情和金额，直到明确选择，不能静默套用同名型号。在各自的模拟数据中，重选后分别为 21,200 Token 和 3.50 美元。`test-token-revalidate.cjs` 覆盖等待中、304、403、缩小授权、旧服务没有验证标识，以及两个页签的隔离。
- `scripts/test-goal-summary.cjs` 通过 Edge 连接临时控制面。在 132 项任务的暂停调度卷上分别打开 Token 用量、费用分析和运行报告，核对压缩的 200、同页刷新 304 和切页后的重新读取。新增任务后，原页面必须收到新的 200 和 133 项任务。`test-ui.cjs` 另核对 503 后重试与过滤条件保留。
- `go test -run '^$' -bench '^BenchmarkReportEncoding$' -benchtime=20x -benchmem -count=2 ./internal/web`。本机 Windows amd64、Go 1.27.5、i5-12600KF、`GOMAXPROCS=3`。临时卷含 1000 项任务、8000 次合成模型调用，半数任务已归档。下表统计 HTTP 处理和响应记录器开销，不含请求头、网络延迟与浏览器解析。正文缩减 95.2% 是这组数据的结果，首次生成仍随明细数量增长。

| 明细报表请求 | 正文字节 | 两轮每次用时 |
| --- | ---: | ---: |
| 原文 | 2,169,695 | 12.09、11.21 ms |
| gzip | 103,427 | 12.81、12.31 ms |
| gzip 协商且未变更 | 0 | 4.59、4.83 µs |


## 服务商用量分组

- `go test -count=3 -race -run 'Test(Provider|Token|Cache|AgentSDK)' ./internal/agent ./internal/pilot ./internal/web`。核对管理员权限、两个接口前缀、并发快照、归档任务与独立规划去重、敏感名称过滤和重启。`TestProviderModelUsageBoundAndHidden` 将一万个旧型号合并到单个历史组。`TestProviderModelLatencyTransitions` 在九个边界改变分组，以独立排序结果核对每组和总体的 P50、P95。
- `scripts/test-ui.cjs` 中的 `test-provider-usage.cjs` 在临时卷上运行控制面，依次用三个绑定模型请求回环规划，每次输入 20、输出 5。缓存读取分别为 0、未上报和 10。合计 75 Token，覆盖 2/3，已知读取占全部输入 16.7%。切换单项应显示 0.0%、未知和 50.0%，不触发新请求。重启后复核，解绑后须重选。Edge 覆盖 1360 像素桌面、320 像素深色窄屏、旧版及异常响应。全程不调用外部模型，不校验真实账单。
- `go test -run '^$' -bench '^BenchmarkProvider(Overview|Models)$' -benchtime=20x -benchmem -count=1 ./internal/pilot`。Windows amd64、Go 1.27.5、i5-12600KF、`GOMAXPROCS=3`，每种场景 1000 个任务共 10 万条调用，两轮交替测量。`Overview` 使用两个服务商各一个历史组，1.103.0 每次 5.36–5.41 毫秒，1.104.0 候选版 5.41–5.49 毫秒，分配量均约 3.95 MB。`Models` 使用同一服务商的两个绑定模型与一组历史，含用量和缓存，1.104.0 候选版每次 10.09–10.39 毫秒，约 4.32 MB。仅测内存汇总，不含序列化、磁盘与网络。
- Linux amd64 与 arm64 在 QEMU 中通过启动、状态锁、中断保存与重启检查。`scripts/test-compose.sh` 新增空用量和页面资源断言，本地仅校验脚本语法，实际容器验收待运行。


## 缓存计量覆盖

- `go test -run 'Test(TokenCacheCoverageAfterRestart|CacheZeroProvenance)' -count=2 ./internal/agent ./internal/web` 检查直连、SDK、非法拆分和空响应。回环服务依次完成任务规划、编码和独立审查。三次调用的缓存读取分别为零、缺失和十。原价下每次记账 0.000025 美元，重启后授权报告完全保留这一区别，另一仓库无法读取。
- 在安装了网关依赖的环境下，进入 `gateway` 运行 `python -B -m unittest -v test_providers test_server`。30 项离线测试通过。真实 SDK 配合模拟传输，覆盖三种适配器的成功、失败、显式零和缺省字段，不核验真实服务商账单。
- `scripts/test-token-usage.cjs` 在 Edge 使用三次调用的受控报告，检查总计 75 Token、缓存读取 10、覆盖 2/3，逐角色切换得到 0%、未知和 50%。

## Token 长期趋势

- `go test -race -count=1 -run TestTokenArchive ./internal/pilot` 覆盖 107 条任务调用和 67 次独立规划、估算失败、回放、保存失败回滚、重启、UTC 闰日和容量。恰好达到 100 或 64 条时连续两次重启仍完整，旧卷满额但全过期时不重新制造缺失。并发结算时验证每份授权快照总额一致，撤销后持原 ETag 也无法读取。
- `TestTokenUsageReportAfterRestart` 对照两种 API 路径、三个授权范围和报告明细。`scripts/test-token-history.cjs` 用受控数据检查 1360 和 320 像素布局、跨年日月切换、峰值、空时段、金额舍入、仓库大小写、范围收窄、加载失败和 JSON 导出。
- `scripts/test-token-history-volume.cjs` 启动临时实仓控制面和回环模拟模型，不启动执行器。65 次独立授权只触发 65 次模型请求，旧确认返回 409，最后一条可免费回放。重启后明细有 64 条，长期趋势为 22,100 输入加 5,330 输出，共 27,430 Token，其中一次已归档。界面和导出均与模拟金额一致。未向真实服务商发送请求或核对账单。
- `scripts/test-maintenance.py` 覆盖停机后再次检查、回退、还原和目标镜像能力检查。对照 1.102.0 与开发版二进制，分别启动相同的临时归档副本，旧版通过普通状态检查但启动回写会丢失归档。新版保留原行，拒绝 137 个异常样本。`scripts/test-compose.sh` 在容器中复查探针、非法样本、静态资源及两种部署模式的访问权限。

## Token 用量验收

- `node scripts/test-report-data.cjs` 同时运行 `scripts/test-token-data.cjs`。验证 UTC 跨日、闰日、上期等长比较、缓存读写、计数溢出、估算与实报、未记录用量、模拟调用、留存上限与筛选隔离。 `TestTokenReportPlanningRetention` 验证有运行中的规划时，管理员仍能看到保留上限提示，其他身份看不到规划信息。
- 1.103.0 增加角色筛选对照。`scripts/test-token-data.cjs` 在 64 条独立规划旁保留前一天 100、当天 200 Token 的任务记录，核对三个任务阶段及同名规划角色。反向构造 100 条任务调用，确认独立规划可比较。另测两个仓库分别缺失记录。`scripts/test-token-usage.cjs` 通过 Edge 核对完整的编码角色恢复环比，切回实际达到上限的目标规划仍提示缺失，切换筛选不额外请求报告。
- `go test ./internal/web -run '^TestTokenUsageReportAfterRestart$' -count=1` 使用回环模型、临时账本和实际报告处理器。依次检查独立目标规划、任务规划、编码和审查的输入输出、缓存拆分、费用和权限。重启后逐条比较，确保读取报告不触发模型重跑。
- `scripts/test-ui.cjs` 通过 `scripts/test-token-usage.cjs` 在 Edge 读取受控报告。7 天样例有 10 次调用，其中 9 次记录用量。输入 49,900 加输出 9,700 等于 59,600，缓存读取 21,000 和写入 2,200 不重复加入。验证时间段、排行和明细分页、环比、过滤导出、授权收窄、403、错误报告和演示空状态。核对 1360 和 320 像素布局以及深色外观。
- `scripts/test-compose.sh` 检查容器静态资源、匿名访问拒绝和两种部署模式下的授权报告。回环测试未核对真实模型账单。

## 看板摘要传输

运行 `go test ./internal/web -run 'Test(SummaryGzip|DashboardSummaryGzip)' -bench '^BenchmarkDashboardEncoding$' -benchmem -benchtime=20x -count=2`。Windows AMD64、`GOMAXPROCS=3`，用批量接口在临时实例创建 1,000 条排队任务。每条任务的中文标题中包含不同编号。对同一批数据测本机 HTTP 处理函数，正文大小不含传输头。

| 请求 | 正文字节 | 两轮每次耗时 |
|---|---:|---:|
| 不压缩 | 490,376 | 6.69、6.89 ms |
| gzip | 36,235 | 7.42、7.34 ms |
| gzip 协商且未变化 | 0 | 3.99、4.64 µs |

此样本的正文减少约 93%，压缩会增加服务端计算和内存开销。标题重复度、时间、编号和实际网络会影响结果。当前看板仍下载全部可见任务摘要。

`scripts/test-goal-summary.cjs` 在暂停的本机演示实例中验证 Edge 使用 gzip、解码 131 条任务、按原 `ETag` 收到 304。增加一条任务后，核对状态和响应标识都已变化，浏览器状态更新至 132 条。Go 测试另行覆盖编码切换、跨仓库权限、16 KiB 边界与并发复用。


## 目标排队步骤验收

本地用 1.101.1 和开发版二进制对照 `scripts/test-maintenance.py` 中的 `goal_queue_audit_snapshot`。普通 24 位审计目标在两版均通过。加入 16 位队列审计目标后，旧版拒绝，新版通过。覆盖演示与实仓模式的原始、清理后快照和实仓还原检查。新版还拒绝六种非法事件。测试数据来自本地临时卷和脚本样例。

1. 运行 `go test ./internal/pilot ./internal/web -run '^TestGoalQueue' -count=1`。核对权限与会话变更、并发确认、整批回滚、原计划调度顺序和重启后的依赖与延迟。用本地替身检查已批准的补丁恢复后只发布原补丁，前置 PR 合并前不启动依赖步骤。
2. 通过 `scripts/test-ui.cjs` 调用 `scripts/test-goal-queue.cjs`。在独立、暂停调度的演示卷中按里程碑和单项选择，核对优先、暂停、恢复、切换目标与只读权限。检查 1360 和 320 像素宽度下无横向溢出，查看 `goal-queue` 和 `mobile-goal-queue` 截图。使未选步骤在确认前或提交途中变化，旧选择应失效。模拟不完整成功响应，核对页面提示结果未确认且不自动重发。
3. 对照目标详情、摘要、任务顺序和审计记录，重启同一临时演示卷，核对队列状态保留、旧版本失效、无模型调用和费用。用新版与仅接受 24 位审计目标的旧版分别执行 `forgepilot -check-state demo < demo.json`，输入含新队列审计事件的同一份离线快照，预期新版接受、旧版拒绝。该项不代替实际容器升级和回退验收。

## 长期目标查询与刷新

`go test ./internal/pilot ./internal/web -run TestGoalView` 核对条件请求、权限变化、撤销凭据、会话切换、记账日、依赖变化、暂停、配置、还原确认和重启。`scripts/test-goal-filters.cjs` 在桌面和 320 像素下使用临时目标响应验证组合条件、无匹配、43 项翻页、仓库移除与恢复。`scripts/test-goal-stale.cjs` 拦截写请求，模拟先关闭目标页再提交新表单，使旧请求后返回，检查新表单仍锁定。摘要接口返回 503 和刷新函数异常分别验证。

运行 `go test ./internal/pilot -run '^$' -bench '^BenchmarkGoalView$' -benchmem -benchtime=15x -count=2`。Windows AMD64、`GOMAXPROCS=3`，1,000 个合成目标各 10 个串行步骤。在同一开发分支对比无参数 GET 和按需展开时的构造与编码。

| 请求 | 正文字节 | 两轮单次平均耗时 |
|---|---:|---:|
| 完整列表 | 2,450,998 | 80.3–82.2 毫秒 |
| 只展开一个目标 | 401,178 | 2.56–2.63 毫秒 |
| 摘要未变化 | 0 | 3.8–10.5 微秒 |

上述样本包含重复标题，脱敏缓存能多次命中。再将命令中的基准名替换为 `BenchmarkGoalUniqueTitles`，使用互不重复的 1,000 个目标名和 10,000 个步骤名。两轮结果如下。

| 请求 | 正文字节 | 两轮单次平均耗时 |
|---|---:|---:|
| 完整列表 | 2,604,905 | 106.3–108.1 毫秒 |
| 只展开一个目标 | 555,001 | 59.6–60.4 毫秒 |
| 摘要未变化 | 0 | 3.5–3.8 微秒 |

不同标题样本的响应体减少约 79%。数字不含网络、代理和浏览器开销。切换目标时仍需重新传输全部可见目标的摘要。

使用 `go test ./internal/pilot ./internal/web -run 'TestGoalSummary|TestGoalView'` 核对可见目标数从 20 增至 21、仓库范围、隐藏路径、归档后阻断、授权撤销、跨日校验和恢复。`scripts/test-goal-summary.cjs` 启动暂停调度的独立演示实例，创建 43 个目标共 86 个步骤，用完整接口作对照，核对三页列表、里程碑筛选、目标切换、304 和零调用。


## 审查结论和人工退回

运行 `go test -count=2 -run 'TestInvalidReview|TestApprovalFeedback|TestPublicationOverlapHTTP' ./internal/agent ./internal/pilot ./internal/web`。检查串行和并行审查、首轮和返修、单次授权、模型缺失判断、有效否决、结算后中断、重启不自动重发、人工重试角色和费用。

已有 PR 的临时目标任务经过冲突、人工返修、退回和重启。核对编码与审查收到的中文、表情和引用原诊断的完整意见，旧诊断不累加，上下文超限不增加调用。HTTP 校验无效输入时审批仍有效，有效退回只能提交一次。

Edge 运行 `scripts/test-overlap-volume.cjs` 时，检查 1360 和 320 像素的意见框，验证拒绝空白、无效控制字符和 1001 个码点，粘贴原文不变，修正后提交 1000 个码点，核对实际请求体和任务状态。临时控制面暂停调度，不访问真实 GitHub。

## 服务商绑定和轮换

`TestProviderBindingConditions` 核对 18 条主备绑定、独立目标拆解、跨服务商备用和条件切片隔离。`TestProviderCatalogInvalidatesChangedConditions` 只改来源、轮次、复杂度或指定仓库，验证旧结论失效、未变绑定保留，结果不带仓库名或摘要。

`TestProviderCatalogReturningKey`、`TestInspectCatalogGenerationAtSelection` 及 `TestInspectCatalogGenerationIgnoresUnsuccessfulSwitches` 覆盖换回相同编号、并发请求晚到、当前目录请求选用备用密钥、失败但首选未变及重新核对。

`scripts/test-ui.cjs` 在临时卷中调用 `test-provider-conditions.cjs`。Edge 通过真实控制面保存设置，按条件检索，读取回环 Anthropic 目录，再用模型选择接口让首选从 1 切到 2 又切回 1。核对 5 次目录 GET、已列出和未确认的区别、无额外生成或扣费，并检查 1360 和 320 像素布局。未使用真实厂商账户。

## 预算、设置差异与目标输入

1.100.2 在 `TestBudgetJSONRejectsSilentRemoval`、`TestBudgetJSONExplicitZeroAndLegacyRestore` 和 `TestBudgetJSONWizardAndSettings` 中核对单价下溢、显式空值、角色轮次和路由条件。用原始配置确认省略服务商和选择默认服务商仍可区分。`test-review-budget.cjs` 在有仓库额度限制的场景检查单价错误定位，`test-role-budget-input.cjs` 覆盖主备模型、停用角色、转义字段和零值导入导出。`test-setup-draft.cjs` 检查向导生成前的输入。

运行 `go test ./internal/jsoncheck ./internal/pilot ./internal/web -run 'TestBudgetJSON|TestDisabledRepos|TestAttemptComparison|TestAttemptSettings|TestSchema'`。核对部署、向导、在线设置、停用角色、当前及历史快照。非零金额下溢时拒绝写入，真正的零沿用原规则。重启和历史回滚后仍可按原 ID 对比设置。空列表不影响已有重审授权，明确清空部署停用列表仍生效。

运行 `scripts/test-maintenance.py` 核对恢复前拦截。`scripts/test-ui.cjs` 中的 `test-role-budget-input.cjs` 和 `test-setup-draft.cjs` 检查角色输入、文件、导出和仓库预算。向导使用模拟校验响应，Go HTTP 用例另行检查服务端状态码。`test-goal-unicode.cjs` 在桌面和 320 像素宽度检查五项输入、粘贴、错误定位、依赖保留和提交内容。另向临时演示服务提交以表情符号填满上限的目标和步骤，检查创建及读回。


## 规划建议来源

- 运行 `go test -count=1 ./internal/pilot -run 'TestAdvice(Sources|From)'`。核对首轮、返修、单次重审、并行顺序、主备切换和角色范围。模拟模型读取真实 HTTP 请求体，验证未勾选角色的正文含其他角色标记时也不会被误选。模拟 GitHub 返回原 PR 返修信号，重启后检查输入和计费。
- `TestAdviceFromMinimumBeforeFirstCall` 和 `TestAdviceFromContext` 分别覆盖派发前的最低容量、收到建议及审查真实补丁时的检查。`TestAdviceFromGlobalLimit` 保证角色过滤不会取消全局 16 KiB 限制。
- `scripts/test-ui.cjs` 调用 `test-advice-sources.cjs` 和 `test-dispatch-plan.cjs`。临时演示实例检查改名、移动、复制、试算、保存及导入导出。分别检查 1360 和 320 像素布局。排队任务计划用受控的只读响应验证渲染，Go 测试单独核对实际任务详情。
- `scripts/test-maintenance.py` 覆盖空数组、无效角色位置、存量历史、仅历史带限制、升级中途修改和目标不支持。用 1.101.1 与开发分支分别编译控制面，向 `-check -config` 提交维护脚本中的 `SPECIALIST_ADVICE_PROBE`。旧版应拒绝，新版应接受。此项可离线执行，实际容器升级仍需单独验证。


## 子角色来源条件

运行 `go test ./internal/pilot -run TestSpecialistSources`。同一仓库分别派发 Issue 和手动任务，模拟模型拒绝后返修，核对调用顺序、预留释放、每日支出、审批、重启与单次重审。两种来源共用路由时，验证其中一组被额度拦下或触发模型回退后，另一组仍能独立选路和领取。

`scripts/test-report-data.cjs` 核对互斥角色的最大预留。`scripts/test-ui.cjs` 调用 `test-specialist-sources.cjs`，覆盖多选、恢复、依赖、预览和角色文件，在桌面及 320 像素宽度检查布局。保存后重新打开，核对设置和工作流试算。`scripts/test-maintenance.py` 覆盖当前和历史条件、非法来源和旧镜像。1.98.0 程序能读取仅历史保存来源条件的状态，但会拒绝含该字段的最小配置，验证了额外探测的必要性。


## GHCR 部署向导

[1.97.0 的上传作业](https://github.com/destoryD/forgepilot/actions/runs/53105398740/job/164449153462)使用内置身份上传并按摘要拉回控制面、执行器和网关。另从未登录环境使用 GHCR 匿名读取权限下载 `1.97.0-preview-b688a5c01f5d`。核对三个索引与作业摘要一致，逐个核对 AMD64、ARM64 的清单、配置和各层 SHA-256，确认组件名与完整提交号。该验收未发布正式版，也没有更新 `latest`。

另核对 [1.98.0 上传作业](https://github.com/destoryD/forgepilot/actions/runs/53107420552) 的 `1.98.0-preview-e1ea29c9af52` 三个公开包。将匿名下载并校验的两个版本控制面与执行器导入无网卡的 Linux AMD64 虚拟机。Docker 29.10.2 和 Compose 5.8.1 拒绝混用版本。演示环境写入任务、暂停并备份，从 1.97 升到 1.98 再回滚，逐次核对任务内容、额度、镜像及健康状态。此项没有调用付费模型或操作外部仓库。

用以上匿名下载的 AMD64 控制面与执行器配置及原始镜像层制作 Docker 导入归档。在没有网卡的全新 Linux 虚拟机中，用 Docker 29.10.2 和 Compose 5.8.1 导入两张镜像。两个程序均报告 1.97.0。1.98 向导生成的命令拒绝缺失的执行器和已被占用的两个目标标签，空闲时完成标记。配对检查通过，演示服务以 UID 10001 启动，清空终端覆盖并重启后项目名、端口和健康检查均符合预期。虚拟机内没有调用外部服务，未在该环境运行网关或实仓任务。

在没有网卡的 Linux AMD64 虚拟机上，以空白 Docker 29.10.2、Compose 5.8.1 和 Python 3.12.16 导入本地编译的 1.95.0 程序。使用模拟的发行标签，缺少执行器和任一目标已占用都在写入前停止。两个目标空闲时按镜像 ID 标记成功。演示以 `demo up --prebuilt` 启动，`.env` 权限 0600，服务用户为 10001。清空终端覆盖和重启容器后，原项目名与端口不变，`/healthz` 和 `/readyz` 均通过。此项不覆盖 GHCR 拉取。

运行 `scripts/test-ui.cjs` 中的 `test-setup-draft.cjs`。在桌面与 320 像素宽度检查正式版号、完整预览标签、提交号提示、命令换行、复制成功及剪贴板不可用时的选区。拒绝 `latest`、非规范预览标签、其他预发布标签、前导零、空白和超长输入。切换标签或来源不能触发校验请求、外部查询或改变下载文件。返回编辑后，应清空旧命令，重新校验时显示新草稿并保留所选版本。

使用 Docker 命令替身验证两张源镜像分别缺失、空 ID、两侧目标已占用或查询失败时，标签写入次数均为零。第一次写入失败后不写第二个标签。成功路径按两个源 ID 设置目标。真实 Docker 的两次写入不是原子操作，部署期间仍需协调并发操作。

`scripts/test-compose.sh` 在一次性项目内用本地镜像和测试凭据运行 `live up --prebuilt --secrets`，检查重建两项服务后执行器可用、队列保持暂停、还原确认和限流记录保留。此测试不访问 GHCR。执行器刚退出时若控制面显示不可用但原因尚未变为 `unreachable`，测试会等待下一次探测。期间必须持续不可用且失败计数正确，超时或下一次原因仍有误均失败。


## 错误响应中断与计费

```sh
FORGEPILOT_TEST_LOOPBACK=1 go test -count=3 -run 'Test(IncompleteRejection|ChargedRejection|LostResponseStopsPaidRetries|UncertainResult)' ./internal/agent ./internal/pilot
```

使用内存传输和本机 HTTP 服务模拟 401、403、429、503、超限正文和比声明长度短的响应。验证恰好 256 KiB 的完整拒绝仍能按规则处理，超过上限的可解析前缀不能作为用量依据。分别核对任务与规划的费用、密钥池状态、备用调用、审查候选、发布记录及重启后的同键请求。测试不接入付费模型。另用 `TestGoalPlanningSDKBindingRejection`、`TestGoalPlanSDKReceiptsHTTP` 核对 SDK 回执的估算规则。

## 审查输入上限与补丁恢复

```sh
go test -count=3 -run 'Test(ReviewInputBytes|CheckReviewInputBytes|ReviewContext|ReviewCandidate|ManualContext)' ./internal/agent ./internal/pilot
python3 -B -I scripts/test-maintenance.py
```

测试用本地模型替身生成需 JSON 转义的补丁。检查第一位审查员发起请求前整组停止，已有调用照常结算，复测不重做编码。通过修改角色模板与上下文、重启和重新确认，检查首次和返修角色选择。已有 PR 的回归另核对编码模型实际收到的 CI 意见。畸形字节数、过期授权和篡改摘要分别在存档、恢复和领取时检查。

浏览器回归使用隔离的暂停卷和本地控制面。核对超出全局上限时不显示确认按钮，旧确认返回 409，刷新页面后仍保留补丁和原费用。检查桌面和 320 像素宽的 `review-context-limit` 截图。该场景使用预置候选，不接入外部模型或实际 GitHub 仓库。

## 审查网关拒绝与单次重审报价

```sh
go test -count=3 -run 'TestAgentSDKRejectedReview|TestReviewQuotePlan|TestSDKReviewRetryHTTP|TestReviewBudgetHTTP|TestAgentSDKReceiptKeepsReviewPhase' ./internal/pilot ./internal/web
```

使用内存网关、固定基准快照和测试执行器，核对首次与返修补丁、重复拒绝、重启、旧授权拒绝、实际调用次数及费用。真实修改意见、已执行后失败、含歧义用量或已有 PR 时不能据此提供候选。再次复测通过后必须人工批准。未经外部模型账户和 GitHub 仓库验证。

`scripts/test-ui.cjs` 包含 `test-review-retry.cjs` 和 `test-review-volume.cjs`。前者注入角色权限与无效计划，后者在暂停的临时实仓卷里修改备用模型，验证旧报价失效、展开报价、键盘操作、320 像素布局、单次授权与重启后的排队计划一致。用新的临时卷运行，不使用实际业务数据。

## 发版镜像验收

```sh
python3 -I -B scripts/test-release-images.py -v
```

离线测试替代 Docker、Skopeo、Git 和 GitHub CLI 进程，覆盖跨提交的版本比较、构建输出、主分支以外的推送、无版本变更、强制推送、架构缺失、摘要不一致、回拉失败及旧版重跑。`main` 上变更 [工作流](../.github/workflows/release-images.yml)、发版脚本或 `internal/pilot/settings.go` 会触发构建。版本不变及手动试跑时，核对发布作业被跳过。

1.96 还会检查构建与发布之间传递的记录。测试覆盖归档互换、最后一个组件内容改变但索引相同、索引改变、缺少记录及仓库或版本不符。上述情况在写任何标签前失败。主分支试构建和手动试跑通过步骤输出复读本机三份归档。预览和正式版上传使用独立作业输出与下载的归档。

试跑应完成三份 OCI 归档，分别验证 Linux AMD64 和 ARM64。构建任务先在本机复制所有平台并比对摘要，再从副本中提取两种架构，在断网、只读容器内核对控制面与执行器的 `-version`，并导入网关模块。ARM64 通过 QEMU 运行。[主分支预览和正式发版](deployment.md#发布-docker-镜像)都检验 GHCR 写入，并在发布作业使用内置身份核对远端摘要、按摘要执行三个 `docker pull`。预览时检查三个标签都带相同的版本和 12 位提交号，不更新 `latest`。首次公开后另在未登录的环境中验证三个镜像均能拉取。

不同版本共用发布队列，避免并发更新 `latest`。本地 actionlint 1.7.12 尚不识别 [GitHub 的 `queue: max` 语法](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/control-workflow-concurrency)，请在 Actions 中确认工作流已被解析并执行。

## 规划拒绝回执验收

```sh
go test -count=3 -run 'TestGoalPlan|TestPlanRejectionsCLI|TestStorageFieldManifest' ./internal/pilot ./internal/web ./cmd/forgepilot
python3 -I -B scripts/test-maintenance.py
```

- 通过本地模拟的 SDK 端点检查绑定失效、鉴权拒绝、限流和过载。核对原报价、调用次数、角色和仓库费用、预留释放、重启与相同请求编号重放。
- 使用带用量失败、重复字段、附带额外信息的拒绝、空响应和不确定响应作对照。验证非管理员无法读取记录，服务商响应正文不会出现在 API 中。
- 运行 `scripts/test-ui.cjs`，检查桌面和手机端记录、网络失败后刷新、保留草稿和只读历史请求。`scripts/test-goal-plan-history.cjs` 使用合成记录，未调用真实模型。
- 维护测试覆盖快照、还原包装与回退。含标记时还须用目标镜像执行 `-check-plan-rejections live`。1.87 的通用状态检查可通过，但不支持专项检查，不能作为带标记快照的目标。

## 固定别名验收

运行 `go test -count=3 -run 'TestAgentSDK|TestGoalPlanningSDKBinding' ./internal/agent ./internal/pilot` 和下方 Python 命令。覆盖普通与带指纹目录、别名长度与格式、换钥、模型或地址更新、并发满载下的明确拒绝、预检失败、路由保存及回滚、重启和报价失效。使用同一提交生成的前后端执行 `scripts/test-ui.cjs`，检查向导中 129 字符完整导出、主备选择、手动编辑、快速切换服务商、过期响应和手机布局。

`TestAgentSDKReceiptKeepsReviewPhase` 分别设置仅首轮和仅返修启用的独立审查。覆盖 400、401、403、408、412、413、429、503 与有用量的失败回执，检查重试前后实际执行的角色、费用和发布次数。

`TestAgentSDKBindingRecovery` 模拟读取目录期间 PR 被合并，以及编码与审查收到绑定拒绝或已计费失败后中断。连续重启两次，核对费用、请求数和发布次数不变，显式重试才允许再次调用。`TestAgentSDKSettledStopValidation` 和 `scripts/test-maintenance.py` 覆盖标记与阶段、调用记录、并发在途和目标版本能力的关联。对合成现场使用 `-check-review-stop live`，1.86 拒绝含 `sdk` 的快照，1.87 支持规划、编码、审查和并行现场。两版都能读取原 `capacity` 和 `service`。

在隔离部署环境中启用一个固定别名。核对 `--resolve` 与已授权的目录一致，普通名称不再列出，普通名称和失效指纹均在调用厂商之前被拒绝。真实费用仍需与有授权的厂商账户分开核验。

1.87 网关已在隔离的 Linux AMD64 与 ARM64 虚拟机中用 Docker 29.10.2 和 Compose 5.8.1 构建并启动。离线构建阶段使用预下载的依赖包。两架构各通过 27 项测试，实际运行的容器以非 root 身份使用只读文件系统。两者均输出同一指纹，目录未授权返回 401，授权后只列完整固定标识和两个普通别名。对已固定条目提交普通名称和失效指纹均返回 412。有效生成链路另用本机官方 SDK 和模拟厂商端点验证，未连接真实云账户。

## 网关预检与计费

按下方命令运行网关测试。`GatewayConfigTests` 覆盖离线别名检查、模型占位符、密钥不可读或重复使用、未知启动选项以及预检不启动服务。`ProviderTests` 使用三个实际 SDK 和合成响应，检查重复字段、错误计数类型、缺失或冲突总量、缓存读写、思考用量和显式零输出。空文本截断、拒绝及续写最多发出一次请求，保留已确认的用量。联调用的计价常量仅为测试输入。

运行 [Linux 预检](providers.md#linux-部署-sdk-网关)时，按部署清单加入所有实际使用的别名。追加一个不存在的别名应以非零状态退出并指出位置，不显示密钥，不调用模型。

## 云端 SDK 接入验证

`go test -count=1 -run TestAgentSDK ./internal/agent ./internal/pilot` 检查从目录和别名到规划、编码、审查、目标拆分、用量结算、拒绝重试、未知结果和重启的行为。`scripts/test-ui.cjs` 中的 `test-agent-sdk.cjs` 使用临时控制面和模拟部署信息，验证主备目录、参数、协议切换、路由、手机和桌面布局，以及真实的配置校验。

在项目根目录可独立运行如下命令。使用 Python 3.12、Go 和本地回环端口，无需云端令牌。

```sh
python3.12 -m venv gateway/.venv
gateway/.venv/bin/python -m pip install --only-binary=:all: -r gateway/requirements.txt
gateway/.venv/bin/python -B -m unittest discover -s gateway
gateway/.venv/bin/python -B gateway/loopback.py
```

`loopback.py` 临时开启本机网关和模拟厂商 HTTP 服务，通过 Go 审查客户端调用三个实际 SDK 路径。检查别名、请求目的地、过滤后的代码、批准回复、缓存读写与费用。每种 SDK 分别用普通和固定别名追加一条缺少审查结论的响应，核对六次失败均保留用量，客户端不采纳反馈。服务端测试另外验证重定向、错误状态、截断、并发占满、超时、重复字段及凭据隔离。接口测试使用临时凭据，未验证实际云端账户、账单、线上模型能力或外部写入。

## 审查并发与反馈恢复

`TestReviewSeatTimeout` 占用实际并发名额并缩短测试等待，覆盖首次与返修、备用模型、重审、并行拒绝、不可保留补丁和已有 PR。`TestReviewRetryPhase` 清除执行历史再重启，检查归档恢复等条件下模型收到的反馈及实际运行的角色。另以 `test-review-retry.cjs` 和 `test-ui.cjs` 检查工作流和费用确认说明。命令行与维护回归验证旧镜像无法忽略停止原因。

## 执行路线编辑

`scripts/test-ui.cjs` 调用 `test-route-editor.cjs`。使用隔离服务打开 Agent 设置，检查首次和返修的编码角色、测试、重审时的复测与审批说明。通过键盘和鼠标定位角色，并在新增、停用、排序、改名、变更执行条件后检查焦点。核对 320 像素视口的长名称和并行批次，切换预览不得提交设置。 配置向导同样检查键盘定位与返回。`test-dispatch-plan.cjs` 保持重审来源编号不变，切换服务端的 `repair` 标签，核对计划显示正确的补丁来源。

## 发布登记前中断

`TestUnpublishedReviewManualRetry` 验证首次、返修和已有 PR 三种任务分别遇到停服、进程退出和设置历史过期。在没有旧执行历史可查的情况下，核对重启不会自动派发、手动重试后计划与实际角色一致、原有意见和费用保留、已有 PR 不会另建。`TestUnpublishedReviewRetryScope` 和 `TestUnpublishedReviewRetryPrivacy` 检查普通测试失败、旧轮次回执及敏感意见。Go 测试使用本地模型和仓库替身。

`scripts/test-review-volume.cjs` 在暂停的独立临时卷写入一次成功复核后中断的样例。浏览器通过实际的 `/api/batch` 确认重试，重启控制面后核对计划仍为「完整流程」，记录、费用和尝试数不变。桌面和手机均检查计划。没有启动执行器或调用外部服务。

`TestStopAfterSuccessfulReview` 模拟在发布前最后一次 Issue 核对时停服、中断工作任务或手动取消。`TestReviewSuccessSnapshot` 从实际保存的字节重启，覆盖首轮、返修、备用模型、未完成复核和调用失败。`TestReviewSuccessSnapshotSettings` 在领取任务后修改角色，检查历史配置可用和过期时的区别。核对额外调用次数、费用和模拟发布次数。`TestShutdownAfterPublicationJournal` 检查有登记的发布重放原补丁，暂停期间不运行。命令行和维护脚本另行验证镜像回退能力。 `TestReviewSuccessSnapshotBeforeFailureSettlement` 在运行中收紧文件数限制，再由另一笔设置写入保存尚未结束的审查摘要，核对重启不会重复生成或发布。

## 首次升级中断验证

`test-maintenance.py` 模拟源码与预构建升级。在候选容器启动后分别模拟等待失败或进程中断，确认切换状态保留，重试不会更改原回退清单。同格式应能回退到原镜像，跨格式需核对并还原精确备份。写入切换状态失败时，不能启动候选。补充测试在回退自身也中断后再次执行回退。

## 角色草稿编辑

`scripts/test-role-drafts.cjs` 在演示设置中创建两个审查角色，暂时关闭并行和限流重试，再复制第一张卡，给固定角色套用模板。导出文件应保留明确填写的零值。导出文件和工作流试算请求都应省略暂存的依赖和等待时间。

应用「发布前独立补丁复核」模板，再次试算应无重复新增。检查新角色没有继承暂存值，在 1360 和 320 像素宽度下核对副本上的依赖数量和布局。恢复开关后，检查改名、跨阶段的无效依赖能被识别，修改副本不影响其他卡片。整组导入和放弃草稿都应清除暂存值。`scripts/test-ui.cjs` 另核对保存请求和重新加载后的表单。

## 跨日部署和预算验证

`scripts/test-prebuilt.sh` 在升级前计算两个完整的演示任务摘要。若账本日期没有改变，要求原摘要和两个计数保持不变。若日期进入下一天，要求 `reserved_pr` 清零、`today_tasks` 和 `today_prs` 归零，任务中的其他字段与先前一致。检查日期不可倒退或超过测试机的 UTC 日期。

浏览器的暂停卷来自之前的测试步骤。`test-review-volume.cjs` 在副本跨日时先用控制器完成日切，再比对任务、执行历史、分账、规划回执和 PR 名额。当天的模拟支出只写入这个一次性副本。`test-workflow-role-budget.cjs` 核对服务端试算日。测试中途若控制器和测试主机都确认进入新的一天，最多重建一次场景。其他错误与断言失败直接报错。

## 审查意见与返修

`TestParallelReviewFeedbackRuntime` 经模型客户端与内存 HTTP 替身核对重启后规划、返修与两位审查角色收到的末尾要求。`TestParallelReviewFeedbackLimits` 检查 UTF-8 字节、JSON 转义、PR 诊断合并、重复预检和调大上下文后的恢复。`TestParallelReviewFeedbackBeforeSnapshot` 覆盖一次未付费的仓库读取失败。

`TestInterruptedRejectedReview` 从结算后尚未完成任务转换的真实快照连续恢复两次，核验任务、调用、费用和人工重试。`TestInterruptedReviewOnlyUsesCurrentCalls` 与 `TestInterruptedReviewPendingCallsSettleFirst` 核对旧轮次、零调用、批准记录和在途调用。

`TestReviewFeedbackCLI` 核验标准输入和互斥参数。`test-maintenance.py` 在升级、回退和恢复时模拟旧控制器，检查停机前后都能识别不兼容的状态。

## 批量任务回执核对

`TestBulkTasksReadOnlyRecovery` 对照已提交和未提交的请求，比较仓库停用、服务重启与重新启用后的结果。原操作员、另一身份和撤销后的令牌分别核对，检查读取前后状态摘要相同。

`test-bulk-recovery.cjs` 拦截测试页的批量写入，模拟响应丢失、仓库范围变化、冲突和拒绝访问。检查只读查询与原请求逐字一致，查不到回执不会新建任务，冲突后已失效的仓库必须重新选择。

## 部署环境文件检查

`scripts/test-deploy.sh` 用临时目录和命令替身检查源码与预构建首装、显式令牌、文件密钥、动态端口和导出的空值。冲突时校验没有调用 Docker、没有创建或覆盖 `.env`，同时验证离线 `verify` 和无本地文件时使用外部配置的分支。

`scripts/test-prebuilt.sh` 在一次性 Linux Docker 主机启动演示实例，再清除项目名，分别模拟禁用本地文件和改读其他环境文件。只读查询必须在冲突时失败，提示不含原项目名或外部文件名。核对环境文件和容器 ID 未发生变化后，再进行升级与回退。

## 试算可用额度

`TestWorkflowDailyBudgetHolds` 对照真实任务领取与结算，验证同仓和跨仓的预留。`TestWorkflowDailyBudgetDraft` 调整草稿并同时触发角色和全局限制。`TestWorkflowDailyBudgetPrecision` 核对已接受的封顶报价。`TestWorkflowDailyBudgetClock` 分开检查服务端时间与回拨后的记账日。

`test-workflow-role-budget.cjs` 使用暂停的临时卷核对真实的全局和角色额度，模拟仓库提示与前一日结果，检查刷新时轮次、金额和草稿未变。

## 跨日核对发布回执

`TestPublicationQuotaCreateReceipt` 在本地模拟丢失创建响应，跨日重启后分别核对有名额、已用完、领取后用完、回执冲突及再次读取。每次检查原有计费、请求次数与名额。`TestPublicationQuotaCreateReceiptExclusions` 核对尚可写入、日志不全、内容或身份变化以及审批未清的情况。

## 记账日回拨

`TestAccountingDayPRAndSpending` 先发布一个模拟 PR，并在已用完名额时重启。`TestAccountingDayPreviews` 核对批量创建和扫描选择共用最后两个名额。`TestAccountingDayWorkflow` 核对四种轮次的额度提示。`TestAccountingDayRecovery` 在任务和独立规划同时登记后模拟中断，连续两次打开状态，核对全局、仓库和两个角色的费用。`TestCallRecoveryUTCDayRollover` 另行检查正常换日时旧费用不会占用新一天。

## 试算角色额度

`TestWorkflowRoleBudgetRoutes` 覆盖两种重审各自命中的路由和固定上限。`TestWorkflowRoleBudgetUTCHolds` 核对主备预留、跨日占用和历史未归属支出。`TestWorkflowRoleBudgetDraftSlots` 调整自定义角色位置并核对启用条件。

`test-workflow-role-budget.cjs` 使用已暂停的实仓测试卷，令审查角色已用金额达到当日上限。逐个切换四个阶段，再只在草稿里清空上限，核对提示消失、报价一致、未提交配置。

## 已计量的模型错误

`TestChargedRejectionStopsAutomaticRequests` 检查三种协议、部分计量、缓存和冲突字段。`TestChargedRejectionScope` 验证普通拒绝仍可轮换，目录请求保留原语义。`TestModelErrorEnvelopeChargedStatus` 先返回未计量的限流，再模拟带完整计量但连接提前关闭的限流，验证第二次拒绝后停止发送。

`TestChargedRejectionStopsGeneration` 在首次调用失败后让所有意外重发均能成功完成，断言只发一次、从未发布、费用与各层账本相符。`TestChargedRejectionPaidGoal` 验证目标规划按已返回用量结算，重启后重复提交不会重新请求。

## 迁移备份验证

`TestLegacyBackupPublication` 在同步临时文件前后检查目标名，并注入写入失败和同名冲突。Linux 上还会模拟重试时原文件同步失败。`TestLegacyBackupRejectsDirectory` 和 `TestLegacyBackupRejectsSymlink` 分别验证目录和链接不能被作为正常备份。

`scripts/test-linux.sh` 在隔离的 Linux 内存卷中给出最早格式的演示数据。先把备份名指向内容相同的主文件，确认服务拒绝启动且未写入。移走测试链接后升级两次，两次均须产出格式 10，保留完全相同的原始备份字节和 inode。

## 写入中断验证

`TestStateCommitDirectoryFailure` 在新文件已经可见时注入目录同步错误。分别保存复审授权和设置，验证失败后原文件逐字节恢复、调度暂停、重启后授权与设置一致。`TestStateCommitBoundaries` 覆盖首次创建、写入前同步、重命名、恢复失败及标记清理。`TestStateCommitInterruptedStartup` 同时检查主文件缺失时不得新建队列。

`scripts/test-linux.sh` 在临时内存卷中注入已知的中断副本，核对拒绝启动且两个文件不变。维护脚本测试使用临时文件和本地 Shell 验证读写顺序，模拟卷锁、整机同步和控制器校验。浏览器的 `test-settings-storage.cjs` 使用暂停的临时实例，模拟设置接口及诊断的故障响应，校验草稿保留、锁定写入、重新加载与正常版本合并。

## 停用角色与重审审批

`TestTeamInactiveModelInheritance` 使用本地实仓测试配置，分别核对停用的规划、返修和自定义审查角色。检查启用后的冲突、停用时明确填写的冲突以及更正模型后派发使用的主备配置。

`test-inactive-agents.cjs` 在向导检查 Gemini 显式模型和继承模型。在演示实例设置备用模型并切换主 Agent 模型，验证停用角色可保存、其他设置能单独更新、导出再导入内容一致，以及重新启用或明确填写重复模型时拒绝保存。

`test-review-budget.cjs` 对暂停的本机实例提交只读试算，核对仓库默认自动发布时的完整执行和两种重审。切换阶段后，审批摘要和流程图须一致，仓库限制保留。没有创建真实 PR。

`TestWorkflowTemplateReviewApprovalWarning` 核对草稿关闭常规审批时仍保留单次重审提示。向导回归另外切换全局编码模型、审查模型及服务协议，确认错误标记随配置变化出现和消失。

## 回退启动前核对

`test_rollback_rejects_changed_config_after_switch_marker` 在写入切换记录后更换配置，确认不会启动容器。`test_rollback_rechecks_prepared_services_before_start` 模拟容器创建后项目、镜像、配置、卷和数据变化。`test_rollback_requires_the_prepared_containers_after_start` 检查启动后替换容器不能标记成功。`test_rollback_cli_preserves_checkpoint_when_creation_fails` 从命令行入口核对创建失败时的备份、记录和重启保护。

`test-deploy.sh` 对比冲突、空导出、项目相同、未导出、带引号或注释的值及离线校验。`test-prebuilt.sh` 在演示副本中使用不同名称运行只读状态查询，检查冲突提示、环境文件和原容器。

## 定时扫描中断计数

`TestScheduleDailyCrashAfterLastSlot` 在最后一个名额提交后模拟崩溃。重启后核对任务、当日已用名额、执行计划新增 1 项、合并计划新增 0 项，当前分钟不补跑。`TestScheduleAdmissionRollback` 在第二次入队替换文件后令目录同步失败，核对内存和重启后都只保留第一项。`TestScheduleInterruptedZeroAndLegacyCount` 对照未标记的旧状态及其他来源的入队。`TestScheduleInterruptedCountsHTTP` 将三组快照各打开两次，比对两个 API 的新增数和字段是否出现。

`scripts/test-schedule-limits.cjs` 使用暂停中的本机服务，对只读响应投影运行中、中断、合并和已结束的状态。核实真实 0、1、旧记录、错误类型和缺失数量，并检查 320 像素布局。`TestScheduleCountsCLI` 验证两种部署模式、还原封装、参数冲突和不完整计数。`scripts/test-maintenance.py` 核对备份、恢复、升级和回退在读写卷前的约束。

### 从 1.105.0 升级的容器验证

在断网的 QEMU Linux amd64 中以本地编译的控制面和执行器构建测试镜像，使用项目实仓 Compose 配置、一次性卷和本地模拟模型。1.105.0 完成 65 次独立规划，1.106.0 接续 2 次。升级和重建后在两个运行中的容器内核对控制面、执行器均返回 1.106.0。重建后仍有 67 次调用、64 条留存明细、3 条归档、1,675 个 Token 和 0.006030 美元模拟费用，34 次报告缓存拆分。找回草稿未增加请求。未授权与撤销的令牌均被拒绝。

另在副本加入新增 0 和 1 的中断记录。旧镜像能通过通用状态检查，但新版维护脚本对旧镜像的专项探针都拒绝放行。新镜像可读取这两种快照，两版都接受无标记快照。Linux 维护脚本 247 项测试全部通过。上述结果未覆盖真实外部账单或正式数据卷。


## 定时扫描每日名额

- 运行 `go test -count=3 -run '^Test(Schedule|AutomaticScan|Preview|Scan|Webhook|AccountingDay)' ./internal/pilot ./internal/web`。测试覆盖合并后剩一个或零个名额、与其他提交同时争用名额、预览交接、部分读取错误、存储异常、进程中断和恢复、时钟回拨与 UTC 换日。仓库读取使用本地替身计数。
- 浏览器回归在暂停的临时控制器中用手工任务占用最后一个名额，重新启动后从定时扫描与长期目标页核对剩余 0 项。`scripts/test-schedule-limits.cjs` 检查还有名额时的显示，并注入一次同步错误，确认余量隐藏、草稿保留，刷新后恢复显示。
- 另在独立演示目录将 `daily_tasks` 设为 1，`scan_minutes` 设为 0，启用 `todo` 和 `duplicate`。创建每分钟的 TODO 计划与覆盖当天的每分钟 TODO 计划，单次上限分别设为 6 和 3。最后再创建每分钟的重复代码计划。在下一个 UTC 整分核对依次新增 1、0、0 项，第二条为 `coalesced`。重启后等待下个整分，确认三条均为零新增，原任务 ID 和最后一次实际扫描记录不变。该演练不发起外部请求。
- `scripts/test-workflow-role-budget.cjs` 还用模拟的较晚记账日检查时钟回拨提示、重审报价与刷新后的恢复。`TestWorkflowDailyBudgetClock` 核对服务端日期逻辑。

## 定时扫描合并预告

`TestScheduleNextGroupMatchesAdmission` 将高低频计划放在同一个固定时段，核对预估、实际扫描一次的新增量及只读查询不改变卷。`TestScheduleNextGroupEligibility` 检查停用、暂停、错开分钟、不同目标、未来更新时间和已领取分钟。`TestScheduleNextGroupDuringScan` 核对上一轮仍在运行时，两条计划对未来同一分钟的预测保持一致，领取时仍检查实际运行状态。`TestScheduleNextGroupHTTP` 核对两个 API 前缀、管理员权限和省略规则。

`scripts/test-schedule-limits.cjs` 在临时演示服务创建两条不同日期范围的计划。下次同时运行时核对上限合并，停用一条后确认提示消失。检查桌面和 320 像素窄屏布局，随后移除本轮创建的计划。

`TestScheduleNextGroupAfterClockRollback` 在已领取分钟之前新增两条计划，确认页面预测跳过该分钟，实际不再读取仓库，后续重叠的分钟按较小的上限执行。`TestScheduleDisableBeforeAdmission` 模拟候选任务已通过外层检查但尚未拿到写锁，计划先停用，核对取消结果、剩余名额、任务队列和持久化文件，另行创建手工任务仍可用。

## 名额用尽后的规划草稿

`TestGoalLookupAfterTaskQuotaExhaustion` 使用本地规划模型替身生成一次草稿，再按每日上限实际创建其他任务。关闭并重开控制服务后确认不能继续创建任务。连续查找两次，核对剩余名额为零，建议及依赖仍然可读，费用、任务、草稿与模型请求次数未变。

`scripts/test-goal-recovery.cjs` 仅将目标列表响应中的剩余名额设为零，保留真实的本机草稿查找与账本响应。检查窄屏和桌面、回车与退出、只读建议及恢复名额后的普通编辑。浏览器端没有写入真实仓库，也不连接外部模型。

`scripts/test-goal-quota-volume.cjs` 在另一份暂停的控制面副本中通过设置 API 调整今日任务上限，创建一条任务耗尽名额并重启。浏览器实际读取零名额，发起唯一的规划查找请求。核对规划回执、任务数、费用、模型请求数与原数据卷均不变。模型由本机 HTTP 替身提供。

`scripts/test-plan-index-volume.cjs` 在一次性数据目录中验证路径选择、模型实际收到的输入、索引可用时的重启找回，再移除该临时索引并重启。原路径不匹配时不能找回，原路径匹配时返回旧结果。核对调用次数及账本金额。

## 任务列表往返验证

`scripts/test-task-scope.cjs` 在暂停的临时控制端读取任务，以本机浏览器拦截构造第二页、仓库变化与提交回执。核对任务编号、速览展开、运行日志往返、复制任务、浏览器后退和前进，以及详情页两个返回按钮。检查待审批与失败任务的筛选、页码、焦点和 320 像素宽度下的按钮布局。模拟仓库从列表消失，确认扫描与预览被阻止，重新选择或重置后可继续操作。搜索词与仓库名不写入历史记录。

1.95 增加速览复制后保持第二页、关键词和排序的检查。标签只变更大小写时沿用筛选，删除最后一个同名标签或仓库消失时收起筛选栏，确认列表保持为空且键盘焦点可移到重选入口。新建和批量操作不能擅自改选其他仓库。

独立链接和任务可见性仍由 `scripts/test-task-page.cjs` 覆盖。上述用例沿用现有浏览器作业，不新增 CI 作业。

## 首装和升级验证

`scripts/test-deploy.sh` 模拟 Docker 命令，覆盖首装默认端口、指定端口、动态端口、显式项目名、未设项目名、非法值、已有 `.env` 不变及凭据不回显。`scripts/test-prebuilt.sh` 在临时项目中验证 `.env` 保存动态端口和项目名，清除终端覆盖后只读查询并比较运行中的容器 ID。清理资源时仍指定测试项目。继续检查升级、回退和重启。

`scripts/test-maintenance.py` 在不同阶段替换镜像、配置或卷，检查停止时点、启动顺序和回退证据。源码构建仍使用已有 Compose 作业。

在隔离的 AMD64 Linux 虚拟机里用 Docker Compose 从 1.62.0 演示卷升级。首次指定项目名 `port163`、端口 18463 创建 `.env` 后，清除两项终端覆盖，核对控制服务容器 ID 和状态查询仍指向原项目。核对健康状态、版本、暂停、回退、移除容器后重启，以及 `.env` 内容不变。离线环境仅用预先编译的镜像打标签代替 `compose build`，创建、检查、重启与回退均调用真实 Docker。此项未验证在线构建。

## 路由等额验证

`TestRouteCapPrecision` 系列覆盖原路线、默认组、预估与实际派发、回执、三档临界值和模拟调用结算。额外消耗一个输入 Token 后，下一次审查应被阻止，第一笔费用只记一次。`scripts/test-report-data.cjs` 使用真实页面报价代码检查首轮、返修、两种重审和低价边界。`scripts/test-review-budget.cjs` 在暂停的临时服务上对照设置页与工作流试算，验证不修改配置、不创建真实付费调用。

`TestRouteCapPrecisionConcurrentReservations` 同时领取 11 个任务，在全局和仓库两个维度核对预留额，并验证少一微美元时仍会拒绝。`TestRouteCapPrecisionLegacyQuote` 验证复制旧报价的配置。`TestRouteCapPrecisionReviewConsent` 对照两组重审，旧报价 0.237344 美元变为 0.305536 美元时须重新确认，报价未变时仍可按原授权运行。

在 1.61.0 与 1.62.0 的独立测试程序之间双向交换已排队的重审快照。报价变化时，两个方向均保留补丁、撤销旧授权且未增加支出。报价相同的对照组保留授权。重新确认后再次启动，所选报价与排队状态均保留。使用本地模拟仓库与模型。

## 执行设置差异验证

`TestAttemptComparisonMatchesPreview` 对照回滚预览核对排序、可选项缺失、同一版本的多轮执行、重启后重新读取和恢复同样内容。`TestAttemptComparisonVisibility` 和 `TestAttemptSettingsHTTP` 检查字段边界、访问范围、隐藏状态和读取前后数据卷不变。浏览器用例 `test-attempt-volume.cjs` 覆盖实际设置修改、恢复一致、键盘展开、异常输入、权限以及 320 像素下的全部可选标签。

## 执行设置验证

`TestAttemptSettings` 系列覆盖版本 0、同号不同配置、领取后的修改、旧版状态、重放、历史清理、访问范围、重启和命令行。两套接口另由 `TestAttemptSettingsHTTP`、`TestLegacyAttemptSettingsHTTP` 核对。维护脚本覆盖升级及回退前后的兼容性检查、还原与异常字段。浏览器用例 `test-attempt-volume.cjs` 在临时控制器上检查状态转换、页面导航及手机布局。

## 设置影响验证

`TestSettingsImpactConfirmedChange`、`TestSettingsImpactQueueChanges` 和 `TestSettingsImpactFreshConsentAfterCooldown` 覆盖设置保存、恢复、历史回滚、授权数量相同但任务变化、限流后重新授权。另测无实际变动、写入失败与重启。双路径 `TestSettingsImpactHTTP` 验证只读预览、权限、冲突和保留原补丁。浏览器用例 `test-review-volume.cjs` 使用暂停的临时卷核对风险提示、取消、重新预览和成功反馈。

本地运行完整 Go 测试、三轮专项、竞态检测、两轮回环接口、部署模拟、161 项维护测试及 616 次离线命令检查。Edge 核对桌面和 320 像素宽度下的确认对话、撤销提示和临时卷重启。AMD64 与 ARM64 的离线 Linux 启动检查均验证低权限运行、卷锁和重启持久化。两套 QEMU 虚拟机通过 Docker 与本地镜像核对从 1.58.0 升级、设置影响预览、停机还原、重新启动与新卷恢复。ARM64 首次运行在沙箱套接字探测时超时，使用相同镜像重跑。第三方接口由本地替身提供，未运行该版 GitHub Actions。

## 扫描范围验证

`TestScanScopeBeforeReads` 和 `TestScanScopeUsesConfirmedSettings` 核对读取前验证、权限变化、扫描中增加仓库和扫描记录。`TestScanScopeHTTP` 与 `TestScanScopeDemoFileSources` 验证两个 API 前缀、冲突标记、部分成功后的 409、权限、无效输入及旧请求。`test-task-scope.cjs` 拦截写入，在暂停的本机服务中模拟停用仓库、已打开的确认、请求发送后范围变化、限仓操作员、草稿和演示。

本地运行完整 Go 测试、三轮专项、竞态检测、两轮回环接口、部署模拟、161 项维护测试及 616 次离线命令检查。Edge 从桌面与手机宽度验证停用仓库、确认期间改变范围以及受限操作员。AMD64 与 ARM64 的离线 Linux 启动检查均确认 UID 10001、重复实例被拦及重启保留任务。两套 QEMU 虚拟机使用 Docker 与本地镜像，另测预期扫描范围、隔离执行、从 1.57.0 升级、还原与重启。第三方调用由本机替身处理，未执行远端 Actions。

## 规划建议验证

`TestGoalAdviceHandoff` 运行五个规划角色，覆盖并行、条件角色、中文和四字节末尾、合计恰好 16 KiB、超一个字节和剩余空间不足的情况。检查编码与审查收到的内容、已结算调用数、失败后的停止及重启。`TestAdviceEscapedMinimumBeforePaidPlan` 验证角色名的 JSON 转义开销及首个付费调用之前的检查。

`TestShutdownBeforeAdviceSettlement` 让第四个规划角色在最后一次结算时触发停机。全部有效结果合计超限时，重启后不再重复派发。恰好容纳、未完成和人工取消的情况按原规则处理。

本地运行完整 Go 测试、三轮专项测试、竞态检测、两轮回环接口测试、部署模拟、161 项维护测试及 616 次离线命令检查。Edge 第一次进入页面时超时，原用例复跑通过。AMD64 与 ARM64 离线 Linux 虚拟机使用预构建镜像，验证非 root 运行、建议交接、沙箱、1.56.0 升级、备份还原和重启。ARM64 首轮沙箱探测超时，同一镜像和超时设置复跑通过。全程使用本地模型和 GitHub 替身，未核对真实第三方计费，未在远端运行该版 Actions。

## 配置指纹验证

`TestSettingsBaseMatchesStartupAfterRepositoryRemoval` 复现在线停用 B 后从部署列表删掉 B 的场景，核对真实启动、在线覆盖、暂停与历史。`TestSettingsBaseRejectsUncertainInputs` 和 `TestSettingsBaseCLI` 检查畸形参数、不读密钥、不写状态、旧指纹以及标准输出。维护脚本覆盖新旧镜像、移除仓库、校验超时、原地覆盖、原子替换以及回退记录。

分别检查旧版无法提供指纹、原挂载损坏、原配置合并失败和停机前后在线设置再次变化。失败时原回退点不得被覆盖。

1.56.0 在 Windows 使用 Go 1.27.5 通过配置样例、`go vet`、全量测试、三轮专项回归和全量 `-race`。模拟模型和 GitHub 的回环 HTTP 测试另跑两轮。161 项 Python 维护测试、部署脚本模拟和 616 次离线命令检查通过。Edge 全站回归包括设置表单、离线镜像切换说明和恢复调度。两种 Linux 架构均已核对控制服务与执行器的 ELF 类型，隔离系统以 UID 10001 启动，完成演示任务，重启后保留原任务和模拟 PR。

在 AMD64 和 ARM64 的 QEMU 虚拟机里，Docker Compose 使用本地镜像从 1.55.0 升级到 1.56.0。原地改写已挂载配置时，维护工具在停机前拒绝升级。原子替换配置并移除已停用仓库后，新版本能确认旧覆盖已失效，清理覆盖并暂停调度。旧镜像无此能力，预检仍会拒绝。重启、向新卷还原以及执行器隔离均通过。未在公网主机或 ARM64 实机复验。

接入向导的浏览器测试在连续两次放弃关闭时，曾在等待第二次原生确认框时超时。现在会等待上次对话框处理结束并在浏览器下一帧检查草稿，再操作关闭按钮。保留五次确认和下载内容等原有断言。Edge 连续三轮独立检查通过。

## 离线回退验证

1.55.0 的首轮离线演练达到 40 分钟的虚拟机总时限。第二轮将虚拟机时限调至 90 分钟，保留原断言和服务超时，两个架构均执行到最后一步。还原核对后重启仍处于暂停状态，向全新数据卷还原也保留了审查记录。此项使用 QEMU 和离线镜像，未计入 GitHub Actions 的通过次数。

在隔离的 AMD64 Linux 虚拟机中，用固定的 1.18.0 版本建立格式 7 数据卷。故意使用错误凭据后，原容器、镜像、启动时间、数据与环境文件均未变化。1.55.0 完成升级后，直接降级被拒绝。还原旧备份后可回退并再次升级，新旧格式的还原检查均通过。此演练使用本机编译的离线镜像，未覆盖 Actions 在线检出和构建。

`test-maintenance.py` 覆盖回退后镜像选择、原卷缺失、记录不匹配、部分服务、切换中断和再次升级。`test-prebuilt.sh` 对两个独立的控制服务镜像执行回退、离线预检、重载、停机后重启和显式升级，每次核对实际镜像和任务。`test-setup-draft.cjs` 在部署信息和接入向导中验证维护命令、凭据选项、保存保护与窄屏显示。

`TestControlVersion` 和 `TestRunnerVersion` 验证两个入口可独立查看版本，并且拒绝与其他参数混用。用 `-version` 核对版本号后，仍需比对镜像 ID 与校验和。

1.55.0 在 Windows 用 Go 1.27.5 完成 `go vet`、全量测试、三轮专项和全量 `-race`，本机回环接口另跑两轮。150 项维护测试、616 次离线命令校验和部署脚本模拟通过。Edge 验证已有部署的维护命令、接入向导和全站流程，并复查 320 像素宽度及桌面截图。

两种架构的控制器、执行器都已检查 ELF 类型。隔离的 AMD64 和 ARM64 Linux 系统均以 UID 10001 完成任务并重启核对。两套系统中另用真实 Docker Engine 和 Compose 对照 1.54 与 1.55 的镜像 ID，确认回退、`reload --secrets` 重建和移除容器后的离线重启仍使用回退的控制器和执行器。模拟模型及 GitHub，未连接外部仓库或付费模型，未在 ARM64 物理机上验证。两种架构均验证了显式升级切换回 1.55。AMD64 预检时将项目标签暂时改成没有程序的镜像，确认 `doctor --prebuilt` 仍使用固定的旧镜像，而且没有替换容器或改写项目标签。

## 执行器启动验证

`TestServeStartupLinux` 使用离线临时命令和实际 Unix 套接字覆盖首次镜像检查超时后恢复、两次超时、取消、权限、CPU、镜像、监听和日常单次检查，确认命令不重叠、未就绪时不监听。`TestServeStartupFailureReason` 与 `TestRunnerFailureLog` 检查错误类型、结构化日志和诊断脱敏。

`TestCheckEngineVersions`、`TestCheckEngineFailures`、`TestCheckEngineCancel` 和 `TestCheckEngineGuards` 使用临时 Unix 套接字覆盖多级仓库名、端口、镜像摘要、协议上下界、错误响应、取消和路径校验。`TestCheckEngineDocker` 在显式设置 `FORGEPILOT_TEST_IMAGE` 且使用默认本地 Docker 套接字的 Linux 测试环境中验证 CLI 和引擎两种检查方式，并确认第二个镜像缺失时阻止派发。

在离线 QEMU 客体中，对同一个测试镜像各做一次顺序检查。AMD64 的命令行检查约 988 毫秒，直接查询约 301 毫秒。ARM64 分别约 925 毫秒和 262 毫秒。单次观测受模拟器负载、调用顺序与缓存影响，不能用作生产延迟承诺。在默认套接字环境下分别验证两种 `-doctor` 模式并拒绝未知值。由独立执行器通过 Unix 套接字运行临时隔离容器，正常执行得到 200，测试命令退出 23 得到 422，未列入仓库配置的命令得到 403。检查 CPU、内存、进程数限制和挂载隔离。

## 重审预算验证

`TestWorkflowReviewBudget` 使用单轮上限 0.72 美元、全局日限 0.50 美元的工作流。完整执行回退到 0.129728 美元，首轮补丁单独重审选中 0.69728 美元的审查路线。复杂返修补丁按另一条规则报价 3.4864 美元。核对工作流阶段、最高金额、仓库可见范围以及读取后配置未变。

`TestReviewBudgetFixedCeiling`、`TestReviewBudgetExistingGrant`、`TestReviewBudgetWaitsForNextDay`、`TestReviewBudgetMatchesRoleAndDailyGates` 验证超全局或仓库日限、旧授权、角色上限、小数边界和 UTC 换日。确认后仍使用报价对应的模型。

`TestReviewBudgetHTTP` 通过实际处理器和本地模拟接口验证鉴权、报价和拒绝提交。`test-review-budget.cjs` 使用真实的只读工作流试算和本地模拟的任务、设置及身份读取，验证超限时无确认入口，日内余额不足时仍可排队。

1.54.0 通过 Go 全量与竞态检测、vet、三轮重点回归、两轮回环 TCP、Edge、138 项维护测试及 616 次离线 CLI 断言。两种 Linux 架构均验证非 root 进程与持久化，在 Docker Compose 中通过隔离沙箱、1.53.0 预构建演示升级与回退、服务和执行器重启、错卷保护、还原确认和新主机恢复。对暂停中的控制服务发送真实 HTTP 试算请求，核对首轮与返修均选默认组、两种重审各选规则 1，预留 0.69728 美元且不可确认，设置版本不变。未调用付费模型或向实仓发布 PR。早期 AMD64 恢复演练两次遇到执行器退出，旧日志未注明原因。加入故障分类后又复现一次，记录到连续两次检查超时。Compose 改用本机引擎读取容量与镜像，保持五秒上限、启动超时最多复查一次及日常单次检查。

## 知识库返修记录验证

`TestKnowledgeLessonsLive` 和 `TestKnowledgeLessonsHTTP` 通过本地引擎和 HTTP 处理器，分别验证测试失败、明确退回、重试、独立审查通过、审批、权限与重启。用模拟模型和 GitHub 传输核对原始响应中没有失败输出、补丁或敏感提示。

`TestKnowledgeLessonsRequireVisibleEvidence`、`TestKnowledgeLessonsStoredOrderAndPages` 和 `TestKnowledgeLessonsDetachedSnapshot` 检查缺失证据、顺序、重复编号、分页前过滤与并发修改。`TestKnowledgeLessonsManualTitleTail` 验证包含 155 个四字节字符的手动任务可按最后五个字查到。

`TestKnowledgeLessonsTypedFailure` 检验审查意见提到 Docker、测试或 timeout 时仍按明确的退回决定归类。首轮敏感摘要已被过滤或历史补丁截断时不计数。

`test-knowledge-lessons.cjs` 在暂停的本地实例中拦截知识库响应，验证桌面与手机上的切换、关键词、空状态、翻页、权限和详情入口。HTTP 用例另行覆盖实际返回内容。

1.53.0 本机通过 Go 全量与竞态检测、vet、三轮重点回归、两轮回环 TCP、Edge、138 项维护测试及 616 次离线 CLI 断言。AMD64 与 ARM64 在断网 Linux 虚拟机中验证非 root 启动、持久化和重启，使用实际 Docker 沙箱和 Compose，检查返修记录、1.52.0 预构建演示升级与回退、实仓双服务重建、错卷保护、还原确认及新主机恢复。GitHub 与模型接口使用本机模拟服务。

## 任务输入和上下文验证

`TestManualIntakeHTTP` 覆盖单项、批量和回执重放、只读与跨仓拒绝、排除路径、重启后中文与四字节字符完整性。`TestApprovalFeedbackSurvivesRetry` 验证原退回意见能在重新执行时传给编码与审查模型，普通失败与敏感输入另有保护测试。

`TestTaskDescriptionPreservedAcrossModelRequests` 在本地传输层解码模型实际收到的 JSON，逐字比对长中文、四字节字符和需转义符号。检查上限刚好能容纳最小改动的边界。`TestManualContextGrowthStopsBeforeNextPaidCall` 验证规划建议增大和实际补丁需要转义时，未执行角色不登记、不计费。已结算费用和停止状态在重启后保持。

`TestManualContextProjectionHTTP` 核对管理员预警、委派权限、条件请求、修改上限后重新计算及重启。`test-task-intake.cjs` 和 `test-dispatch-plan.cjs` 使用本机暂停实例和拦截的请求验证单项创建、复制、批量、失败重试、手机和桌面布局，以及浅色和深色的上下文预警。

1.52.0 本机通过 Go 全量测试与竞态检测、vet、三轮重点回归、两轮回环 TCP、Edge、138 项维护测试和 616 次离线 CLI 断言。桌面与 320 像素移动视口检查了失败表单与上下文提示。AMD64、ARM64 各核验两个 Linux 可执行文件，使用断网 QEMU 验证非 root 重启、模型请求和状态持久化。两种架构均运行 Docker Compose、沙箱及从 1.51.0 的预载镜像升级、错卷保护、回退、备份恢复和新主机重启。第三方接口使用本机模拟服务。

## 停机结算验证

`TestShutdownAfterReviewOutage`、`TestShutdownAfterRepeatedFailure` 和 `TestShutdownAfterTighterPatchLimit` 在执行返回、释放当前工作线程时停止调度器。重载保存的状态后，核对停止原因、重审候选、历史、已记费用和无新增模型请求。不同补丁、不同失败阶段和已关闭连续失败保护时仍按对应策略处理。

`TestShutdownBeforeReviewSettlement` 和 `TestShutdownBeforeTestSettlement` 在调用返回和计费之间停止，区分明确退回、已确认的暂时故障、测试失败、真实取消与超时。`TestShutdownDuringReview` 在模拟 HTTP 响应交回前中断，核对主动取消优先。

`TestShutdownAfterReviewSnapshotLimit` 和 `TestShutdownBeforeReviewSnapshotLimit` 覆盖快照请求直接限流和成功下载耗尽最后一次额度。前者验证已完成预检在释放时停机仍能取回原补丁、重新报价并拒绝旧确认，后者确保未完成预检的迟到错误不能恢复候选。

`TestDoctorFreshCheckAfterTimeout` 与父上下文用例覆盖内部超时后恢复、再次超时、失败或停机。Linux 的 `TestDoctorRechecksCPUAfterImageTimeout` 使用隔离目录内的模拟 Docker 命令，在首次镜像检查故意阻塞，核对实际的五秒取消以及第二轮完整的 CPU 与镜像命令顺序。

1.51.0 本地完成 Go 全量测试、vet、重点用例三轮、两轮回环 TCP、Edge、138 项维护测试和 616 次离线 CLI 断言。Windows 首次全量竞态检测中 `TestCheckDocker` 的模拟子进程未写出预期命令，原因未确定。原样定向重跑六轮和全量竞态重跑均通过。保留原断言，持续观察。

AMD64 和 ARM64 均完成 Linux 非 root 冒烟，以及断网 QEMU 中的停机结算、五秒超时复查、Docker Compose 双服务和沙箱验证。覆盖从 1.50.0 升级、回退、备份还原、新主机恢复、确认与重启。GitHub 和模型使用隔离模拟服务。

## 独立审查决定验证

`TestReviewDecisionSettlementAndRecovery` 覆盖正常计量、重启、连续拒绝和路径权限收窄。并行与备用用例分别组合审查要求修改、503、限流和混合错误，验证各次用量与预留释放。只有明确返回的角色决定能设置标记。非法字段、目标规划、演示模式和旧格式由存储校验拒绝。

`TestReviewDecisionHTTP` 启动本机引擎、处理器和模拟模型传输。验证任务停止、无发布、两个请求均完成、服务商错误为零、任务失败率为一。收窄授权并重启，再恢复权限重启，对照单任务、执行历史、费用报告、日志、服务商和监控数据。

Edge 下的 `scripts/test-review-decisions.cjs` 在暂停的隔离服务中替换 GET 响应，构造三轮、八条记录。核对新旧审查、调用失败、无效字段和模拟记录。总费用为 0.82 美元，要求修改为 0.25 美元，失败为 0.07 美元。核对日志、报告与 320 像素布局，拦截非读取请求。

Windows 全量 Go 测试、vet、竞态检测、两轮本机回环和 Edge 回归通过。三轮专项首次在 pilot 包的十分钟总时限结束时中止，正在运行的调度用例已执行一秒。保留原用例与断言，把测试进程总时限改为 35 分钟后，三轮均通过。Git Bash 部署测试、138 项维护测试和 616 次离线命令校验通过。没有修改生产超时配置。

控制端和执行器的 AMD64、ARM64 ELF 标识已核对。两种架构均在无外网的 Linux 虚拟机上以 UID 10001 启动、重启和核对状态，运行 Docker 沙箱、重审和并行任务。使用相同的带审查标记快照，1.49 的常规校验通过，但不识别专项校验选项，维护工具拒绝把带标记的状态交给它。1.50 通过两项检查。两种架构都验证了预载镜像的演示升级、错卷保护和回退。

实仓模式使用隔离测试凭据、预载镜像和临时卷。ARM64 首次启动时 Compose 报告健康，紧接着请求 `/readyz` 却返回 503。AMD64 首次升级的执行器预检超时，脚本中止，原服务仍在运行。两次都没有用容器状态替代接口结果。保留失败日志，重新运行实仓流程，在测试机为就绪请求加入有界重试。复测通过才继续升级。

两种架构都验证了错卷拒绝、升级后策略保留、备份还原、恢复确认和重启。另建没有数据卷的 Compose 项目，验证缺卷提示、未自动建卷、`doctor --prebuilt --secrets` 建卷后无常驻容器。还原带审查标记的备份后启动，在接口检查任务为失败、调度暂停、等待人工确认和零运行中任务，在卷中核对原有 `review_rejected`。使用真实 Docker 和 Compose，GitHub 与模型交互为本地模拟。没有验证物理 ARM 主机、在线镜像拉取、真实费用或远端 PR 写入。

## 待结算调用验证

`TestPendingCallsParallelSettlementAndRecovery` 在两个角色都登记、仅一个已结算和全部结算时读取详情。检查 ETag、当前费用、重启估算与不重发。另三组验证重审与备用路由、权限与敏感字段、并发任务隔离。`TestTaskPendingCallsHTTP` 在本机引擎和模拟模型之间暂停编码响应，核对详情的 200、304、401 和 404，检查委派访问、批量数据和进入审批后的结果。

Edge 的 `test-pending-calls.cjs` 仅在暂停的本地测试环境中替换读取结果，覆盖独立页与快速查看、刷新、部分结算、权限变化、桌面和手机布局。`test-goal-context.cjs` 验证执行历史中的毫秒、小额费用、缓存和实际前置文件数。页面用例与引擎测试分开，不对外发送模型请求。

Windows 上通过全量 Go、vet、三轮专项、两轮本机回环、Git Bash 部署脚本、130 项维护测试和 597 项离线命令检查。首次竞态测试中 `TestCheckDocker` 有一条模拟命令记录为空，未能确定原因。保留全部断言，单独连续三次复测和全量竞态复测均通过。Linux AMD64 与 ARM64 控制服务和执行器的 ELF 架构均已核实，离线虚拟机以 UID 10001 启动、验证状态锁和重启持久化。

Docker 双任务测试需要第一个模拟审查请求等待第二个容器跑完。AMD64 首次运行超出模拟客户端的五秒限制，现由该测试原有的 90 秒总时限约束。ARM64 首次实仓升级在执行器预检时超时，维护命令停止。AMD64 第二次运行触及虚拟机总时限。延长离线虚拟机的运行时间，未改生产超时设置。

在断网的 AMD64 和 ARM64 虚拟机中重跑。两端均通过待结算相关 Go 与 HTTP 用例、Docker 沙箱、预载镜像从 1.48 到 1.49 升级、回退、实仓卷错配保护、备份和还原确认。使用模拟服务和隔离卷，没有向第三方发送模型请求或写入 GitHub。

## 任务详情页验证

`scripts/test-ui.cjs` 运行真实的本地控制服务和 Edge。其子测试 `test-task-page.cjs` 使用演示任务验证点击编号和标题、同标签展开、新标签隔离与登录恢复、复制时清除查询参数、剪贴板拒绝、回到看板、前进后退、刷新、按任务查日志、快捷切换和审批历史。检查桌面与 320 像素深色布局。用同一服务缺失任务的真实 404 模拟过期摘要。拦截写请求，确保浏览和复制不提交操作。

在未完成的详情和执行历史请求中分别模拟浏览器缓存页面的隐藏与恢复事件。核对同标签会话恢复后不误报过期。首帧快速查找关闭后继续定位书签。另用独立临时只读令牌验证授权内详情、隐藏管理操作及撤销后的页面清除。`test-review-volume.cjs` 使用暂停的实仓测试卷，在单次重审入队、重启后打开独立页，复核排队原因、费用、执行计划和 304 刷新。

Windows 上通过全量 Go、vet、竞态、三轮专项、两轮回环、130 项维护测试、597 项离线命令检查及 Git Bash 部署脚本。AMD64 和 ARM64 均已核对 Linux 控制服务与执行器的 ELF 架构，在离线虚拟机以 UID 10001 启动、独占状态文件并重启。两种架构均使用预载镜像完成 Docker Compose 的 1.47 到 1.48 升级、回退、还原确认和再次启动。在实仓模式隔离卷上通过 HTTP 确认内嵌详情页、脚本和样式可读取，排队任务接口和预算检查正常。未调用外部模型或 GitHub 发布接口。

## 排队任务执行计划验证

`go test -count=1 -run 'TestDispatchPlan|TestTaskQueueGate' ./internal/pilot ./internal/web` 将模型路由、首轮和返修条件、并行组及主备费用与实际任务领取后的逐角色预留对照。还覆盖单次重审、已批准的待发布补丁、过期授权、路由上限、存储故障、隐藏正文、不可见名称和同价切换模型。核对 API 两个前缀、ETag、委派令牌、账户会话和各批量响应。

Edge 的 `test-dispatch-plan.cjs` 在暂停的控制服务前模拟多组详情响应，检查键盘开合、手动刷新、费用、异常字段、切换任务和 320 像素深色布局。`test-review-volume.cjs` 从一次性实仓状态卷读取真实报价，确认后重启并核对复测、独立审查、备用金额、强制人工审批和 304 刷新。测试不调用外部模型，不向 GitHub 创建 PR。

Windows 上完成 Go 全量、vet、三轮专项、全量竞态、两轮回环 HTTP、Edge 全量工作区、Git Bash 部署脚本、130 项维护测试和 597 项离线命令断言。Linux AMD64 与 ARM64 均验证 UID 10001 启动、状态独占及重启。两种架构的断网 Docker 虚拟机均使用预载镜像完成 1.46 至 1.47 迁移、回退、实仓还原和确认。还原后在暂停、GitHub 限流和取消之间切换，核对单条详情的计划、分组、实际模型、费用和清理，同时确认未发生派发。

## 模型错误与部署卷核验

`go test -count=1 -run TestModelErrorEnvelope ./internal/agent ./internal/pilot` 检查 HTTP 200 同时包含错误和正常回答的场景。OpenAI 兼容、Anthropic 和 Gemini 分别执行规划、编码、审查及付费目标拆解，使用 `error:null` 作为对照。通过内存连接和本机回环 HTTP 运行，核对服务商认证方式、请求数、缓存计价和停发行为。控制器的模拟模型覆盖首席审查、附加审查、单次重审、未发布队列、重启和计划重复请求。没有真实计费或外部 PR。

`python3 -I -B scripts/test-maintenance.py` 共 130 项，包含项目或配置发生变化、数据卷错配、子目录挂载、旧回退记录无控制容器、清理后的还原快照和指定卷名的边界。Windows 上 Go 全量、vet、竞态、三轮专项、两轮本机回环、Edge 全量工作区、Git Bash 部署脚本和 597 项离线命令断言通过。Linux AMD64 与 ARM64 使用断网虚拟机独立验证服务以 UID 10001 启动、独占锁和重启后保留演示 PR。

使用相同架构上的两个已载入控制镜像运行 `bash scripts/test-prebuilt.sh 新版镜像标签 旧版镜像标签`。脚本仅适用于一次性 Linux Docker 主机。它生成随机项目和两份有效的暂停数据，核对指错卷时没有停机、备份、重打标签或写入，再验证原卷从 1.45 升级至 1.46、停机回退与任务内容。旧清单同时覆盖保留停机容器和已移除容器的情况。AMD64 和 ARM64 均通过。另在两种架构的实仓模式临时卷上核对换卷后拒绝备份、升级和重载。使用预载镜像、模拟模型和 GitHub，未接外部仓库。

## 单次重审限流验证

`go test -count=1 -run 'TestReviewRetrySnapshot|TestReviewCandidateCapacity' ./internal/pilot` 使用模拟 GitHub 和模型。分支查询返回 429、快照下载返回配额为零的 403，以及成功下载后配额耗尽，均核对原候选摘要、调用记录、费用和授权。前两种还验证同卷重启后延续等待。再次确认后重跑测试、全部审查并进入人工审批。取消、变更基准或路径、差异不符、修改候选及沙箱报错都不能触发快照恢复。容量测试让另一个仓库在 32 份候选已满时尝试保存补丁。

`TestReviewRetrySnapshotWaitVisibility` 对比管理员与两类操作员的详情、ETag 和截止时间。`scripts/test-review-retry.cjs` 在 Edge 中验证异常时间、到期不提交、勾选保留、权限和 320 像素布局。`scripts/test-review-volume.cjs` 使用暂停的临时实仓卷和真实服务，重启后核对独立的排队原因、报价、截止时间、授权、304 和费用。Windows 上全量 Go 测试、vet、竞态、三轮专项、两轮回环 HTTP、115 项维护测试和 597 项离线命令断言均通过。

在断网 Linux 的 AMD64 与 ARM64 虚拟机中均以 UID 10001 启动、重启并核对演示任务。`TestReviewRetryDocker` 需要预载的本地 Alpine 镜像并设置 `FORGEPILOT_TEST_IMAGE`。两次成功测试分别使用新沙箱，中间的限流不会额外启动沙箱。两种架构均完成了该测试、1.44 到 1.45 的预构建升级、暂停恢复、授权核验与同卷重启。GitHub、模型和发布均为模拟。

## 派发诊断验证

1.44 的 `TestQueueGateResourceParity`、`TestQueueGateFileAndPRParity` 与 `TestQueueGateRouteParity` 在同一组条件下先两次读取任务，再由真实调度器尝试领取。检查仓库并发和预算、全局和角色预算、父子路径、单任务暂停、重试间隔、新 PR 限额和默认路由刚好可支付的临界值。读取前后比对状态、通知版本、调度缓存、活动任务和预留金额。另测重审授权过期、前置 PR 合并、目标授权路径改变及原补丁无需模型预算的发布重放。

`TestTaskQueueGateHTTP` 验证两个 API 前缀、详情 ETag、304、GitHub 截止时间改变 1 纳秒、委派凭据、账户和摘要隔离。Edge 在临时卷上验证重启后单次重审的排队原因、角色预算和手动刷新返回 304，任务次数与支出不变。另用 `test-queue-gate.cjs` 的受控响应逐项检查原因、非法值、迟到响应、执行器离线及恢复。桌面和 320 像素深色窄屏均核对了布局。

Windows 上全量 Go 测试、vet、竞态、三轮专项、两轮本机回环 HTTP、115 项维护测试和 597 项离线命令断言通过。在 i5-12600KF 单核上执行 `go test -run '^$' -bench '^BenchmarkBusyLargeQueue$' -benchmem -cpu=1 -benchtime=3x -count=3 ./internal/pilot`。63 个活动任务、1 万条排队任务，派发扫描约 3.07–3.46 毫秒，额度检查约 3.08–3.46 毫秒。仅衡量未产生写入的内存扫描。

AMD64 与 ARM64 断网 Linux 使用 UID 10001 启动、重启并保留演示任务。Docker 回归包含双任务审批名额、重审、目标和共享等待时间，模拟 GitHub 与模型。演示镜像从 1.43 升至 1.44。实仓模式使用测试凭据与临时卷，在还原后用控制服务的 HTTP 接口新建任务，核对暂停、解除暂停后的 GitHub 等待、再次暂停及取消。没有调用模型或写入外部 PR。

## 限流恢复验证

1.43 用 `TestGitHubCooldownRestart` 检验成功用完最后一个配额、有明确限流信息的 403、429。核对响应内容、任务状态版本和请求次数，换凭据重启后不可领取任务或访问 GitHub。另测乱序回调、并发写入、过期及损坏文件、独立迁移 JSON、演示隔离以及临时写入失败后在正常关机时补写。写失败且程序异常退出时仍可能丢失共享等待时间。

`TestRateLimitArchiveRedirect` 用内存 HTTP 传输模拟允许的源码包跳转。先复现只有限流跳转、下载给出更早时间和下载中断会漏记或缩短等待。修复后覆盖成功、限流和中断共六种组合。核对请求头、两次响应的关闭顺序、最终结果和最晚截止时间。未消耗真实 GitHub API 额度。

`TestAllowanceHTTPGitHubCooldown` 从扫描预览触发模拟限流，验证管理员两种读取路径、401、403、暂停优先、时间精度与零额外探测。Windows 上 Go 全量、vet、专项三轮、回环两轮、115 项维护测试和 597 项离线命令断言通过。首次竞态测试中 `TestCheckDocker` 一次返回 Docker 不可用而非预期超时，独立三轮与完整竞态复测通过，未改断言，首次失败原因未确定。

Edge 在桌面与 375、320 像素宽度下核对额度、时区和布局。使用模拟的额度响应测试暂停、缺少截止时间、非法日期、到时不自动发请求、刷新失败和未保存的预算草稿。实际执行测试时不接触外部模型或 GitHub 仓库。

断网 Linux AMD64 与 ARM64 以 UID 10001 启动并重启。两种架构在真实 Docker 沙箱与 Compose 环境中从 1.42 升至 1.43 演示镜像。在实仓模式的临时空任务卷上写入将来的 UTC 时间，执行同卷升级、备份、还原、确认、重启和解除暂停，核对管理员接口、指标及 `paused` 转为 `github`。实仓演练使用测试凭据。额外更新的 `scripts/test-compose.sh` 完整在线构建流程仍需在可用运行器上复验。

## 并发发布与审批

1.42 的 `TestPublicationQuotaWorkers` 协调两个真实工作协程，两个仓库各完成一次编码、测试与独立审查。每日新 PR 名额设为 1，生成重试设为 0，先让第二个任务完成。核对另一个任务待审批、批准后等候、模拟 UTC 跨日和重启后原样发布。合计四次模型请求，单项费用和补丁摘要保持不变。`TestPublicationQuotaDocker` 使用真实 Docker 沙箱，需设置 `FORGEPILOT_TEST_IMAGE` 指向本地 Alpine 镜像。GitHub、模型和跨日均使用测试数据。

`TestPublicationQuotaDurableApproval` 在保存后、工作协程返回前重开快照，覆盖普通审批和额度耗尽。`TestPublicationQuotaInterruptedReadyReplay` 检验原授权尚未发送时耗尽尝试次数的恢复。三项中断场景均先复现再修复。还原待核对、已计费、正在发布、可能已写入远端四种情况均排除。另测审批拒绝、已有 PR 返修、Issue 授权失效与多个已批准任务争用。

Edge 验证审批详情、确认提示和剩余额度变化。串行编辑不向试算和保存发送隐藏的依赖，切回并行恢复选择并重新检查合法性，保存串行后重新载入没有遗留依赖。桌面与手机宽度均保留截图。Windows 的 Go 全量、竞态、vet、回环 HTTP 两轮、115 项维护测试和 597 项离线命令断言通过。

断网 Linux AMD64 和 ARM64 均以 UID 10001 启动、重启并保留任务。双核 AMD64 和单核 ARM64 运行 Docker 并发发布用例，使用向导的单核沙箱配置。在单核虚拟机上首次测试的双核请求无法启动，调整测试资源后重新验证全部断言。

两个架构均在 Docker Compose 中从 1.41 升至 1.42。演示卷验证模拟任务和备份。实仓模式仅用测试凭据和空任务卷，保存两层策略并暂停后升级、备份、停机、还原、再启动。拒绝提前解除暂停、未完整勾选、错误核对编号和重复确认。匹配的确认生效后再次重启，仍暂停且不重复要求核对。未调用真实付费模型或操作外部 PR。

## 失败检查缺少诊断

1.41 的 `TestStatusCIUnexplained` 系列覆盖 Checks、传统状态、多来源、同名重跑、分页、空白、超时和反馈截断。`TestUnexplainedCISettingsHTTP` 验证管理员设置与试算、错误类型、权限、旧版本冲突和回滚。`TestUnexplainedCISyncHTTP` 对接本地 GitHub 应答，将空标题、空摘要、只有注释计数的结果从实际同步接口传入，再重启核验原 PR、任务、费用和次数。另以普通失败、显式启动失败及默认关闭为对照。调度测试检验等候名额和限流期间的变化，人工授权只覆盖一次派发。

桌面和 375 像素宽的 Edge 中验证全局及仓库覆盖、试算、部署向导下载、导入、回滚与重启。首次回归发现旧格式还原夹具混入了仅格式 9 起支持的工作流字段。保留当前格式通过、混入这些字段的格式 8 还原被拒绝、符合格式 8 的发布记录可迁移三项断言。该夹具不验证旧版配置历史回放。

Windows 上 Go 全量、三轮专项、竞态和 vet 通过。设置和 GitHub 反馈也用真实回环连接复测两轮。部署脚本、115 项维护测试、597 项离线 CLI 断言通过。断网 Linux AMD64 与 ARM64 虚拟机均完成 Docker 沙箱、1.40 → 1.41 演示卷升级、模拟任务与备份检查。实仓模式使用测试凭据，保存两层策略后再升级，复查控制器与执行器健康、调度暂停、配置仍生效。未访问真实模型或写入外部 PR。

还原演练使用两种架构的真实 Docker。创建没有新字段的暂停备份，再单独修改在线设置，将部署文件加入显式 false。切换到 1.40 镜像后，普通实仓还原被拒绝，卷内文件校验值和文件数不变。换回 1.41 后还原成功，核对还原前的设置仍在独立文件中，恢复的状态要求管理员复核，调度保持暂停。脚本的更早版本升级矩阵仍需在 GitHub Actions 验证。

每次验收都记录提交、系统、测试数据来源与边界。不能将离线模拟、回环 HTTP 协议验证、真实容器执行和生产第三方调用等同。当前版本及缺口见[功能矩阵](../TASKS.md)。工作流入口为 [CI](../.github/workflows/ci.yml) 和 [Compose](../.github/workflows/compose.yml)。

## 版本发布

每次版本更新先核对版本号、变更范围、敏感文件和工作树。推送前确认 `origin` 与目标分支，检查将公开的源码、测试、配置示例和文档。请勿上传本地数据卷、密钥或演示程序。只快进推送并核对远端提交。按提交检查 CI 与 Compose，若失败，按日志复现、修复并重新验证。未运行的检查不记为通过。

### 发布镜像与配对验收

`python3 -I -B scripts/test-release-images.py` 离线检查镜像、标签、版本与推送条件。`python3 -I -B scripts/test-maintenance.py` 核对组件对调、来源不同、版本或提交不同、标记缺失、旧版兼容、预检期间更换标签和回退目标。

[发版工作流](../.github/workflows/release-images.yml)在构建主机回读三个组件在两种架构下的镜像标签，并用维护脚本逐架构核对控制面和执行器。试构建只执行构建和验证。主分支版本预览和正式发版都会核对 GHCR 远端摘要，匿名拉取还取决于包的可见性。

1.91 在断网的 Linux AMD64 虚拟机内用 Docker 29.10.2 导入本地测试镜像，核对两个程序的版本和标签读取。无标签镜像可能根本没有 `Labels` 键，首次演练暴露了直接访问该键的错误。改用按键读取后，同版与无标签样本均通过，提交不同、组件对调、单边缺失标记及演示误用执行器均被拒绝。此演练未访问 GHCR。

## 首次部署与诊断

1.40 在 Edge 中以在线构建和预构建两条路径查看命令，切换后验证配置下载内容相同、不会触发额外校验或部署。覆盖桌面及 320 像素手机显示。维护脚本共 110 项测试，含错误元数据、部分运行、已停机、预检后发生并发创建等。部署脚本回归确认 `status` 使用 `ps --all`。预构建脚本在隔离项目先创建尚未启动的控制容器，断言重复安装会被拒绝且容器身份和未启动状态均保留，健康部署另应提示先暂停、备份再升级。

1.40 在断网的 Linux AMD64 与 ARM64 虚拟机上以 UID 10001 启动并重启，模拟 PR、任务和费用保持一致。两种架构均在真实 Docker 与 Compose 中占用回环端口，确认首次启动失败后，`status --secrets` 与再次 `up --prebuilt --secrets` 识别出控制服务尚未启动、执行器仍在运行。测试人员停止项目、释放端口后重新启动，核对数据卷名称、创建时间与密钥不变，再验证升级后保持暂停、两个服务健康。AMD64 另跑 1.39 → 1.40 的预构建升级与备份核验。容器中的服务凭证和第三方 API 使用测试夹具，未在 ARM64 物理服务器或付费模型上验证。

本地 Go 全量测试、vet、竞态检测、回环协议、597 项 CLI 断言、脚本语法和桌面及手机浏览器回归通过。发布后以 GitHub 实际作业为准，作业未获分配执行器时不计为通过。

## 目标进度与计量

1.39 的 `TestGoalDependencyDiamond`、`TestGoalDependencyLive`、`TestGoalDependencyScope` 与 `TestGoalsAPI` 覆盖前向编号、共享前置、暂停、取消、归档、重试、关闭、合并、重启和路径范围变化。Edge 使用实际演示 API 创建两步目标，核对分层次序和任务详情。另用只读响应夹具复现共享阻断源、多次轮询、焦点恢复、旧版数据与 320 像素暗色布局。

`TestAmbiguousCompletion` 模拟三种协议的截断、拒绝和完成字段重叠。`TestConflictingModelCounters` 等用例核对反向覆盖、分段计数、缓存与读取中断。`TestLostResponseStopsPaidRetries` 覆盖 HTTP 完整返回但结果冲突、无用量、重复计量等情形，断言没有切换备用模型、自动重试、重复记账或发布。保留实报输入 150,000、输出 20 的争议样例按测试单价计入 0.15002 美元，标记估算。重启后只在主动重试时重新生成。所有外部服务均为模拟。

在 Windows 上通过全量 Go、vet、逐包竞态、三轮专项、两轮回环协议、配置检查、脚本语法、108 项维护和 597 次离线 CLI 校验。新增计量测试后另跑两轮 Agent 包竞态回归。AMD64 和 ARM64 Linux 隔离虚拟机均通过目标依赖、回环模型异常结算、独立重审、1.38 至 1.39 容器升级、数据和备份核验，以及挂载模拟凭据启动和升级后保持暂停。AMD64 双核环境另通过 `TestLiveDockerFlow`。

## 摘要与侧栏

在 Windows AMD64、i5-12600KF 上，使用同一份 10,000 条任务夹具，包含四个仓库、归档任务、标签和受限路径。执行 `go test ./internal/pilot -run '^$' -bench '^BenchmarkSummaryLock$' -benchmem -cpu=1 -count=5 -benchtime=4x`。在 1.37 上只移植基准函数以对照，取五轮每次操作的中位时间。

| 可见范围 | 1.37 持锁 | 1.38 持锁 |
|---|---:|---:|
| 所有仓库 | 179.73 ms | 9.29 ms |
| 其中两个仓库 | 90.83 ms | 4.90 ms |

时间仅覆盖取锁、生成摘要快照和解锁。文本处理和序列化仍消耗 CPU，不能将此降幅当成完整 HTTP 请求或吞吐量的改善。`TestSummarySnapshotRedaction` 在生成快照后替换任务字段和路径策略，再核验输出与旧响应逐字节相同，原标签未被修改。

Edge 覆盖 1280 × 680 和 320 × 640、分组持久化、书签与历史、快捷查找、图标栏、暗色抽屉和键盘焦点。角色变化在页面内切换可见权限投影，后端授权另由 Go 测试核验。Windows 一次并行竞态检测因 ThreadSanitizer 分配失败退出，以 `go test -race -p 1 -count=1 ./...` 逐包完整重跑通过。另通过全量 Go、vet、三次专项、两次回环协议、108 项维护、597 次离线 CLI 校验及部署脚本测试。

在隔离的 AMD64 和 ARM64 Linux 虚拟机中，以 1.37 和 1.38 的真实控制程序构建本地镜像。两端在 Docker 29.10.2、Compose 5.8.1 上完成预构建跨版升级、任务和备份核验、独立重审、摘要脱敏回归、挂载测试凭据启动及升级后保持暂停。AMD64 双核环境另通过 `TestLiveDockerFlow`。容器和沙箱为实际执行，模型与仓库采用本地模拟，未连接第三方。ARM64 物理主机尚未实测。

## 预构建与独立重审

1.37 通过 Go 全量、vet、竞态、三轮专项、两轮本地回环、108 项维护测试、597 次离线 CLI 校验、两套配置、脚本语法、两架构 ELF 与非特权 Linux 启动检查。Edge 验证桌面端和 320 像素窄屏报告翻页、搜索框 Esc、手机返回焦点、旧模拟记录、乱序选择和快捷搜索不叠层。

在隔离的 Linux Docker 环境中使用可信的已加载镜像执行 `bash scripts/test-prebuilt.sh NEW_SERVER_TAG OLD_SERVER_TAG`。脚本使用随机项目、临时令牌、动态回环端口。检查缺镜像、重复安装、未暂停升级、两次镜像 ID、模拟 PR 的任务摘要与备份校验，结束时只清理本次测试资源。CI 使用新建的两个不同标签镜像，程序内容相同。另在 AMD64 与 ARM64 断网虚拟机实际使用 1.36.0 与 1.37.0 两个不同程序版本通过同一脚本。

虚拟机内使用本地导入镜像，原 Compose 端口和服务网络生效，实际可从虚拟机内的 `127.0.0.1` 访问。还验证了文件令牌模式下双服务预检、启动、同版升级及暂停保留。外网与 IPv4 转发关闭，未测试公网入口或真实第三方账户。虚拟化环境和 Linux 实机需分别记录。

AMD64 上 `FORGEPILOT_TEST_IMAGE=alpine:offline` 实际执行 `TestLiveDockerFlow` 和 `TestReviewRetryDocker`。前者先让测试失败再返修，后者在独立审查不可用后重启，拒绝过期报价，人工确认后重新启动真实隔离容器复测原补丁。两次模拟计费各 0.0002 美元，只调用一次编码，独立审查通过后仍需人工批准。GitHub 和模型使用替身。

## 费用分析与容器验收

1.36 在 Windows 的 Go 全量测试、vet、竞态检测、三轮专项、两轮回环 HTTP、99 项维护测试、597 次离线 CLI 校验、部署命令测试、配置示例和脚本语法检查均通过。

- `go test -run TestReportCostScopeHTTP ./internal/web` 在重启前后核对管理、只读和受限仓库视角。三条有效耗时合计 261 毫秒，缺少用量的 999 毫秒估算样本未计入耗时。独立规划估算 0.625 美元与任务估算 0.125 美元分别保留。
- `node scripts/test-report-data.cjs` 检查 UTC 日期、归档、缺失记录和畸形响应。`node scripts/test-ui.cjs` 在 Edge 确认 23 个入口、手机、深色、真实演示的零金额和任务返回。费用页另用本机 HTTP 样例检验 10 美元合计、9.25 美元未标估算、0.75 美元估算、1 美元备用、1.50 美元失败及中断。后两项不能再加到总额。覆盖同名模型、筛选失效、翻页和刷新失败。样例不代表实际账单。
- 两个架构的控制服务与执行器均经 ELF 检查。`scripts/test-linux.sh` 在断网 AMD64 和 ARM64 虚拟机验证非特权启动、状态锁、模拟任务、重启恢复及离线快照检查。
- 另在 QEMU 内启动 Alpine 3.23.8、Linux 6.18.60、Docker 29.10.2、Compose 5.8.1、Python 3.12.16。AMD64 两个虚拟 CPU、ARM64 一个虚拟 CPU。两次均验证真实沙箱、演示费用快照、容器重建、选择回执重放、1.34 旧镜像拒绝、实仓模式预检、执行器停止恢复、同路径令牌替换、同版本升级回滚和停机还原后的暂停核对。Unix 套接字测试分别返回 200、422 和 403。

这两次容器测试将本地交叉编译产物与 Alpine 根文件系统导入 Docker，在临时 Compose 覆盖文件中去掉构建和宿主端口，禁用外网。凭据均为合成值。虚拟内核提示不支持 swap 限额，沙箱实际检查内存、CPU、进程上限和挂载。本地测试未覆盖 ARM 实机、线上构建、生产网络、真实 GitHub 写入或计费。1.17 至 1.36 的本地提交随后一并上传。[远端检查](https://github.com/destoryD/forgepilot/commit/4b108991ad8c10b5091138091a39357fdea8b711/checks) 适用于 1.36.0 的发布提交。

## 选择入队与镜像兼容

1.35 的 Go 全量测试、vet、竞态检测、三轮专项、两轮回环、99 项维护测试和 597 次离线命令行校验均通过。回归覆盖同标题下文件改变、基准提交变化、长 Issue 标题、限流、撤销、并发入队、写入失败整体撤回、重启重放、错配与截断回执。Go 与 Python 均拒绝回执关联任务上显式的空 Issue 编号，不改变无关历史行的处理。

Edge 对独立临时演示库先验证筛选和选择，再模拟 409、429。浏览器拦截并丢弃真实成功响应，重新确认时原样发送请求，比较前后批次和任务编号。反序勾选第 3、1 项时按第 1、3 项创建，未选第 2 项保持可选，名额只扣两项。覆盖 1360、375 和 320 像素布局。

Linux AMD64 与 ARM64 断网虚拟机使用非特权控制服务验证启动、卷锁和模拟草稿恢复。另在 AMD64 双核虚拟机中运行 Docker 29.10.2 与 Compose 5.8.1。选择提交成功、重建容器、重放，检查任务、次数与单条成功审计。对同一含回执快照，1.35 镜像通过，1.34 普通状态检查接受但专用探测拒绝。另验沙箱、暂停、凭据重载、同版本升级回退与恢复。使用本地导入镜像与合成凭据。没有验证在线构建、公开端口、真实模型、GitHub 发布或 ARM64 Docker。

## 任务发现与自动扫描

1.34 在 Windows 通过 Go 全量测试、vet、竞态检测、三轮专项和两轮临时回环测试。另跑 94 项维护测试、部署命令模拟、545 次离线 CLI 校验及两份配置检查。用 `go test -race -count=3 -run 'TestPreviewHandoff|TestAutomaticScan|TestScanReadErrors' ./internal/pilot` 验证交接与超时。测试用内存 HTTP 传输暂挂真实适配器读取，检查自动扫描取消预览、旧请求退出后接手、取消计划不会遗留锁。无外部 GitHub 写入。

`scripts/test-discovery.cjs` 用真实控制器检查单仓预览前后任务、费用、余量与最后扫描不变，使用单独的标题夹具验证转义。Edge 检查 1360、375 和 320 像素宽度，刷新和后退不自动提交。`test-discovery-queue.cjs` 启动另一个暂停的空演示卷。先模拟 429 和迟到响应，再向真实扫描接口提交重复代码这一个来源。只新增一个排队任务，再次预览显示已存在，恢复调度后生成一个模拟草稿。实仓接口的权限、撤销、内容过滤与限流使用内存适配器。

离线 Linux AMD64 和 ARM64 虚拟机启动控制服务，验证 UID 10001、排他卷锁、模拟 PR 和重启恢复。另在双核 AMD64 断网虚拟机运行 Docker 29.10.2 和 Compose 5.8.1。实测预览无任务副作用、容器重建保留任务、沙箱返回 200、422 和 403、执行器恢复、同路径换令牌和同版本升级回滚与还原核对。容器用本地 Alpine 根文件系统与编译产物导入，不覆盖在线构建、外部凭据、ARM64 Docker 或远程 CI。

## 执行历史、派发与凭据轮换

1.33 在 Windows 运行 Go 全量测试、vet、竞态、三轮专项、两轮回环、94 项维护单测、离线部署脚本模拟和 545 次快照校验。Linux AMD64 与 ARM64 在断网虚拟机以 UID 10001 启动并完成卷锁、模拟任务和重启验证。

Edge 桌面及 375、320 像素布局实测通知跳转、活动列表刷新、焦点恢复、运行日志和浏览器前进后退。历史切换不叠加第二个模态框，任务详情拒绝读取时立即移除历史。历史测试在临时暂停的实仓模式卷内放入合成记录，控制服务真实执行中断恢复，计入一次 0.125 美元估价，两次启动后累计仍为 0.19 美元。调用与同号轮次互不串用，历史缺失只给汇总。未向外部模型付费。

在单个仓库放置 63 个活跃和 10000 个排队任务，每项 5 个文件，空余一个执行名额、角色日额度不足。用 `go test ./internal/pilot -run '^$' -bench '^BenchmarkBusyLargeQueue$' -benchtime=3x -count=3 -benchmem -cpu=1` 在本机单核测量。1.32 等价基准的派发扫描约 188 毫秒，额度查询约 116 毫秒。索引与复用后同组测试约 3–4 毫秒。仅度量内存中未发生派发的队列扫描，不代表真实 PR 吞吐。跨日 4 执行名额和同仓 12 并发均验证足额通过、少一微美元拒绝。

在 AMD64 的 Docker 29.10.2、Compose 5.8.1 上分别跑单核和双核断网演练。通过密钥目录挂载两份临时测试值，同路径替换后进程仍接受旧值。执行维护程序的 reload 后，新值返回 200，旧值返回 401，两个容器 ID 均已改变，卷内容一致，调度仍暂停。随后完成同版升级、回滚和还原复核。单核环境先测维护及界面变更，双核环境包含最终预算重算。脚本中的服务商密钥轮换用例另经本机协议测试，完整联网的 test-compose.sh、Dockerfile 构建、真实凭据和远端 CI 尚未验证。

## 角色预算与部署验证

1.32 在 Windows 完成全量 Go 测试、vet、竞态、三轮专项、两轮回环、全部前端脚本语法、89 项维护测试和 545 次离线 CLI 检查。可运行 `go test -count=3 -run 'Allowance|ReservationRelease|ControlDoctor' ./internal/pilot ./internal/web ./cmd/forgepilot` 复核预算与启动检查。0.54、0.06、0.06 的在途预留再加 0.06，日上限 0.72 允许派发，0.719999 拒绝。测试还覆盖已结算主请求超过原估价、成功后备用预留归零和并行伙伴仍能切换。

Edge 使用临时控制服务和本机模型，核对目标规划实际入账、未保存配置与当前额度分离、重启后单次重审的每日额度提示和移动端 375、320 像素布局。额度超限、在途并发与读取失败另用明确的接口样例验证画面。授权、派发、跨日和状态变更由 Go 测试验证。演示页不报告模型支出。

Linux AMD64 与 ARM64 在断网虚拟机以 UID 10001 运行，通过卷锁、模拟 PR 和重启。AMD64 的单核、双核环境各独立通过 Docker 29.10.2 与 Compose 5.8.1 验证。环境使用本地导入镜像、替代凭据、关闭外部网络和宿主端口。两端均拒绝 GitHub 身份混用，沙箱返回 200、422 和 403，额度检查状态随执行器变化依次为 checked、runner、checked、paused。错误镜像预检保留旧服务，同版升级、回滚和暂停还原通过。早先并行演练中双核虚拟机有一次预检超过 5 秒，改为依次跑两台机器后通过，未调整生产超时。未验证在线 Dockerfile 构建、端口映射、ARM64 容器、生产凭据或远端 CI。

## 目标规划、通知与草稿保护

1.31 在 Windows 运行 `go vet ./...`、全量测试、全量竞态和三轮专项，另以本地回环验证 GitHub 及模型适配器。运行 `go test -count=3 -run 'GoalPlan|GoalIndexPaths|Knowledge|Privacy|ExecutionLog' ./internal/agent ./internal/pilot ./internal/web` 可单独检查 8192 和 8193 字节边界、默认兼容、凭据轮换、权限变化、过时报价、幂等回执和 API 错误。两架构 Linux 通过非特权启动、锁冲突、模拟 PR 与重启恢复。

浏览器套件 `scripts/test-ui.cjs` 使用本地 Edge、临时控制服务和不可用的执行器套接字。独立控制服务上的异常就绪响应属于预期的离线场景。

- `test-plan-index.cjs` 在浏览器内拦截测试接口，验证搜索、翻页、8 条上限、删除、同意状态、409 和 320 / 375 像素深色布局。
- `test-plan-index-volume.cjs` 为已停机的临时服务单独准备格式 10 索引卷，不拦截接口。检查真实控制服务发给回环模型的消息和字节数，确认仅传所选路径、说明和标题。反向顺序重选后，重启找回不增加请求和费用，服务商统计保留原调用与路径规划两笔。
- `test-pages.cjs` 检查侧栏入口、通知直达、前进后退、抽屉及窄屏。令牌草稿、接入向导和历史恢复分别见 `test-token-draft.cjs`、`test-setup-draft.cjs`、`test-session-restore.cjs`。缓存恢复使用合成的持久化页面事件，服务端鉴权使用临时令牌。实际是否进入浏览器后退缓存取决于浏览器策略。
- 不调用商业模型、不向 GitHub 写入，不使用用户服务或生产数据。

### 跨版本 live 还原

在下述无外网的 AMD64 环境中，用 1.18、1.19 和 1.23 的实际控制器分别启动格式 7、8 和 9。各组共用本次构建的独立执行器，空任务、扫描关闭、假凭据，未接入外部仓库。先暂停并升级至 1.31，检查升级备份与迁移前的卷逐字节相同。旧控制器拒绝直接打开格式 10。跨格式回退失败时，当前容器 ID 和新卷内容不变。

三组均拒绝与升级记录不配对的备份。使用原快照分别完成新版还原和明确选择旧版的还原回退，控制器启动后检查还原摘要和管理员确认编号。未核对时禁止恢复调度，缺少账单确认、编号错误及重复提交均被拒绝。正确提交仅写一笔审计，调度仍暂停。未覆盖已有真实写入、第三方账单或异构硬件上的故障恢复。

## 发布授权与升级预检

在临时回环服务上运行 `FORGEPILOT_TEST_LOOPBACK=1 go test -race -count=3 -run 'TestLostResponseGitHubPublication|TestPublicationGuard|TestIssuePublication|TestIssueConcurrency' ./internal/forge ./internal/pilot`。记录分支与 PR 写入次数、提交证明、模型费用和重启后的只读核对。覆盖撤权、返修、丢响应及错误作者。测试不使用 GitHub 凭据或商业模型。

`scripts/test-maintenance.py` 覆盖两端预检故障、镜像替换、配置变更及旧版回退。标准容器测试增加短令牌和缺镜像的失败路径。未在实际服务更换凭据或停止用户部署。

1.30.0 本地复核使用无外网、无主机目录挂载的 AMD64 Linux 虚拟机，内核 6.18.60，Docker 29.10.2，Compose 5.8.1，Python 3.12.16。将 Alpine 和交叉编译的程序导入容器镜像，叠加 Compose 覆盖文件取消构建、端口映射和网络。在虚拟机内调用实际的 `scripts/maintenance.py` 和容器内 HTTP。该方法单独验证运维和卷恢复流程，不覆盖 Dockerfile 在线构建、宿主端口映射或完整的 `scripts/test-upgrade.sh`。

| 原版本 | 原格式 | 切换到 1.30 后的检查 |
|---|---|---|
| 1.18.0 · `815a7de` | 7 | 拒绝直接降级，显式还原后回退成功 |
| 1.19.0 · `10b2d69` | 8 | 拒绝直接降级，显式还原后回退成功 |
| 1.23.0 · `4c42a8f` | 9 | 拒绝直接降级，显式还原后回退成功 |
| 1.29.0 · `fbbe8b7` | 10 | 同格式直接回退成功 |

四组演示各创建一条模拟 PR 并暂停。候选令牌过短时，升级在停机前失败，容器 ID、原镜像和卷文件字节不变，未创建升级备份。有效配置升级后逐字节比对备份与原状态，检查格式 10、原任务编号、`pr_open` 和暂停标志。回退后复查原镜像、原格式和同一条任务。

同一环境单核、双核各跑一轮演示和 live 模式。live 使用不可达的占位域名、假令牌及禁用扫描的独立 live.json 文件。验证侧车执行命令成功、测试失败、越权拒绝，停机和重启后的就绪变化。暂停后指定本地不存在的测试镜像，候选执行器预检失败，旧服务和执行器 ID、卷内容均保持不变。有效配置下完成同版本升级、回退、离线还原和重新启动，核对 `/api/v1/restore-review` 的确认编号、备份 SHA-256 和暂停状态。没有发起外部调用。

## 执行器与页面保护

1.29 在下述 AMD64 离线 Linux 环境分别用 1 个和 2 个虚拟 CPU 复验。独立执行器停机时 `/api/v1/runner` 返回 `unavailable`、`unreachable`，重新启动后为 `ready`。两次 Prometheus 连续失败数均从 0 变为 2 再归零，累计失败数保留。测试容器的通过、命令失败和禁止命令分别得到 200、422、403。控制服务内的 `TestDeploymentTesterSlots` 使用阻塞测试函数验证两种部署方式的等待与取消，未通过外部模型并行生成补丁。

`go test -count=3 -run 'Runner|Metrics|Probe|CheckDocker' ./...` 验证取消、并发、探针替换、失败与恢复、受限协议、权限和指标。浏览器套件中的 `test-runner.cjs` 读取真实演示和独立套接字缺失的控制服务，检查手动刷新、请求取消与桌面、手机深浅色布局。其余故障、403 和本机恢复使用模拟响应。登录测试使用临时账户验证原生刷新提醒，往返缓存通过派发生命周期事件验证，未强制浏览器实际缓存文档。

`test-page-scroll.cjs` 使用分页样例检查新一页首条结果、切换目标和刷新焦点。`test-pages.cjs` 检查取消后退再后退、前进、服务商跳转和弹窗内的临时通知。`test-compose.sh` 在标准 Compose 演练中核对执行器接口、资源字段及停启后的失败计数。

## 工作区页面与 Issue 发布

`node scripts/test-ui.cjs` 调用 `test-pages.cjs` 逐项检查管理员导航、单页显示、URL、刷新、快捷键、前进后退、保留和放弃草稿，以及 320 和 375 像素宽度。`test-issues.cjs` 使用暂停卷内的 Issue 任务和本地模拟列表验证页码、可见范围变化、旧游标、安全链接与退出。`go test -count=3 -run 'IssueQuery|IssuePublication|IssueConcurrency|PublicationProofRecovery' ./internal/pilot ./internal/web` 覆盖权限、撤销、重新批准、退回、限流、重启和写入失败。全部实仓请求均使用本机替身。

## Linux 部署预检

1.28 复验下述离线镜像流程，增加工作区脚本、首页挂载点与 Issue 接口检查。首次双核运行在 runc 创建第一个 Alpine 容器时出现虚拟机内核异常，尚未运行项目容器。改用 QEMU 单线程 TCG 调度后，同一份启动包在 1 个和 2 个虚拟 CPU 环境都从头通过，含执行器停机、就绪失败和重新启动。首次异常原因未确认，仍需真机复验。

`bash scripts/test-deploy.sh` 用临时替身检查命令顺序、失败即停、令牌保护与首次初始化。`bash scripts/test-compose.sh` 需可丢弃的 Linux Docker 环境，包含镜像构建、错误凭据、两端 `-doctor` 和实容器测试。

在已有 Go、Python 3.8+、GNU timeout 和 QEMU TCG 的机器上，可运行 `bash scripts/test-linux.sh amd64 ./linux-amd64 arm64 ./linux-arm64`。只需一种架构时省略另一组参数。提供可信本地 Linux 内核，要求内置 gzip initramfs、devtmpfs、tmpfs、回环与串口。可在架构前加 `-L` 指定 QEMU 固件目录。脚本不下载依赖，临时虚拟机不接网卡、磁盘或宿主目录。核对非 root、卷锁、模拟任务至草稿、重启和离线状态校验。此脚本不启动 Docker。

1.27 的额外本地验收使用 QEMU AMD64、Alpine Linux 6.18.60-0-virt、Docker 29.10.2、Compose 5.8.1、cgroup v2 和 VFS。离线导入 Alpine 与本次构建的二进制，覆盖 Compose 的镜像来源，关闭网络和发布端口。验证演示卷重建保留同一模拟 PR、测试凭据 live 双服务、CPU 超配与缺镜像拒绝、执行器断开再恢复。通过只读 IPC 卷发起沙箱请求，成功、命令失败、未授权命令分别返回 200、422、403。沙箱内确认 UID 65534、1 核、512 MiB、256 个 PID 和无应用令牌。该环境缺少 swap 限制，未覆盖原始 Dockerfile 在线构建、主机发布端口、ARM64 Docker、真实凭据和外部写入。

## 可复现实验

1.26 使用 `go test -count=3 -run 'Issue|KeyPool|PublicationBindsFullContent|ReviewCandidate' ./internal/forge ./internal/agent ./internal/pilot` 验证扫描与单条 Issue 摘录一致、撤销、换钥、退避、备用模型、重审、审批恢复与历史去重。设置 `FORGEPILOT_TEST_LOOPBACK=1` 后运行 TestCheckIssueMatchesScan，使用本机 TCP 复验请求路径和响应。并发测试明确控制模型席位和角色完成顺序，需再跑 `go test -race ./...`。

`scripts/test-issue-source.cjs` 使用真实暂停服务和拦截的详情 GET 检查来源、只读用户、错链、手机布局及标签校验。`scripts/test-publication-volume.cjs` 另从真实临时卷读取 Issue 详情。均不会打开外部链接或启用生产调度。

1.25 运行 `go test -count=3 -run 'PullQuery|PullPagination|FailedPR|TaskQuery' ./internal/pilot ./internal/web`，覆盖分组与路径过滤、旧游标、角色权限、核对期间状态改变、回滚、归档、重启和依赖解锁。运行 `go test -run '^$' -bench BenchmarkPullQuery -benchmem ./internal/pilot` 测量 1,000 条本地记录分页与搜索。仅反映当前机器的内存查询和 JSON 编码。

浏览器脚本 `test-ui.cjs` 验证真实演示 PR。`test-pulls.cjs` 读取实际空列表后拦截列表 GET 测试 26 条样本、分页冲突、错链和移动布局。`test-publication-volume.cjs` 使用真实暂停卷读取失败任务和权限，浏览器拦截核对 POST。服务端提交与 GitHub 协议由 `TestSyncFailedPRHTTP` 在本地独立验证。

1.24 运行 `go test -count=3 -run TestSchedule ./internal/pilot ./internal/web`，对照重复 Issue、全局上限、计划上限、手动扫描、同分钟计划顺序、执行后移除、写入故障回滚、权限、并发修改和重启。旧格式 9 卷按字节验证备份。实仓浏览器用[暂停临时服务](../scripts/test-schedule-limits.cjs)检验创建、调整、其他管理员覆盖、移动深色和重新读取。运行中状态及全局 0 的展示使用本地响应模拟。

1.23 执行 `go test -count=3 -run 'PublicationOverlap|WorkflowScanPublishAndSync|UnsentCorrection' ./internal/pilot ./internal/web`。检查并发批准、活动任务争用、文件与目录冲突、发布中断、路径隐藏、角色撤销、存储失败及重启。浏览器主脚本使用 [界面用例](../scripts/test-publication-overlap.cjs) 注入权限与边界响应，另由[临时卷用例](../scripts/test-overlap-volume.cjs) 在暂停的实仓进程中提交真实 HTTP 审批，核实重叠变化、旧确认失效、审计与重启后的阻止状态。该临时卷不派发任务，不调用 GitHub 或模型。

1.22 使用 `go test -count=3 -run TestGoalContext ./internal/agent ./internal/pilot ./internal/web` 核对同分优先、窗口、主备计数、合并后新快照、间接依赖排除、路径撤权、配置冻结与权限。模拟传输捕获真实组装的请求。浏览器主脚本调用 [test-goal-context.cjs](../scripts/test-goal-context.cjs)，在临时后端验证向导、保存拒绝、开关与双任务依赖，用本地响应补测非空路径及调用计数。1.21 至 1.22 的同格式回退保护现由维护人员按需演练。

1.21 可执行 `go test -count=3 -run 'TestReviewRetry|TestReviewCandidate' ./internal/pilot ./internal/web`。模型和 GitHub 使用进程内适配器。核对审查专用计价及上限、首次与返修条件、复测和完整重审、强制审批、过期报价、并发提交、并行拒绝、停止与重启、损坏快照、满容量及还原撤权。另运行 `go test -race -count=1 ./...`。

浏览器主脚本包含 [重审交互](../scripts/test-review-retry.cjs) 和 [临时卷重启](../scripts/test-review-volume.cjs)。前者用模拟响应验证角色、手机、过期和断网。后者用隔离的暂停实仓夹具，实际修改设置并确认过期报价被拒，提交新报价、拒绝重放、核对审计，再重启确认单次排队和预估金额。期间不调用外部模型，不创建 PR。使用真实 Go 进程不代表已验证 Linux Docker。

1.20 使用 `go test -count=3 -run 'TestRateLimitRetries|TestAgentRateLimit' ./...`。测试覆盖三种协议、换钥上限、取消、超时、备用模型、已发送但结果未知、价格与调用次数、返修期间状态变化、历史配置及重启。将 `FORGEPILOT_TEST_LOOPBACK=1` 用于 Go 测试可在回环端口运行本机模型夹具。Edge 的 `scripts/test-rate-limit-retries.cjs` 验证角色导入导出、保存、回滚、工作流试算与手机布局，任务历史中的非零重试次数由本地响应夹具注入。Go 测试另行验证调用结算、日志与服务商统计。1.19 至 1.20 的同格式演练保留备份前后试算与旧镜像拒绝检查，现按需运行。

1.19 使用 `go test -count=3 -run 'Identity|Binding|RateLimit|Cooldown' ./...` 检查旧审批、并发确认、损坏卷、变更身份、限流与已付费调用。设置 `FORGEPILOT_TEST_LOOPBACK=1` 后运行 `go test -count=2 -run TestPullIdentityHTTP ./internal/web`，真实处理器和 GitHub 适配器会读取本机模拟 PR。检查超过 JavaScript 安全整数的 ID、授权、重读冲突及重启审计。Edge 套件的 `scripts/test-pr-identity.cjs` 拦截预览和确认接口验证交互，`scripts/test-publication-volume.cjs` 读取真实临时卷验证已核对和旧 PR 的操作限制。

1.18 使用 `go test -count=3 -run TestRestoreReview ./...`、`python3 -I -B scripts/test-maintenance.py` 和浏览器套件。还原确认覆盖并发重放、队列变化、存储故障、委派角色、旧 Webhook、付费编码后中断、旧版拒读及多次重启。`scripts/test-restore-review.cjs` 用隔离响应验证交互，`scripts/test-publication-volume.cjs` 在暂停的临时实仓卷验证真实 API、迁移和审计。预置仓库、模型和发布记录均为测试数据。

1.17 使用 `go test -count=3 -run 'Status|Repair|PublishedPR|BaseFailure|TrackedTerminal' ./internal/forge ./internal/pilot`。覆盖合并终态与父任务依赖、发布恢复的异常时间与空提交、仓库和提交归属、跨应用同名检查、CI 重跑、500 条分页边界、多类反馈、返修退避、等待模型名额以及旧授权的一次性消费。浏览器从暂停的临时实仓卷检查返修提示、历史和手动入队，切换向导的 App 与令牌文件提示，不调用外部服务。

1.16 使用 `go test -count=3 -run 'Tracked|PublicationProof' ./internal/forge ./internal/pilot`。测试用内存模拟 GitHub 验证首次发布、返修、身份和时间、多个写入断点以及禁止重复提交。另以 `FORGEPILOT_TEST_LOOPBACK=1 go test -count=2 -run TestLostResponseGitHubPublication ./internal/pilot` 经本机 TCP 核对磁盘落盘时点，再由模拟服务断开 PR 创建请求，重启验证合并、查无记录和作者不符。浏览器分别用[本机响应样例](../scripts/test-publication.cjs)和[暂停的临时卷](../scripts/test-publication-volume.cjs)验证详情及权限。无真实 GitHub 写入或模型扣费。

1.15 使用 `go test -count=3 -run 'RepoPolicy|Approval' ./...`。三仓并发测试通过本地模拟模型核对主备请求，另测超时、反馈、热更新、待审批旧补丁及缩小路径范围。[界面用例](../scripts/test-repo-policies.cjs)覆盖两仓审批提示、指令预览、版本回滚和移动端。手动运行 1.15 的升级脚本，从固定 1.14.0 升级，检查格式 5 下当前或历史策略阻止不兼容切换。远程结果按[提交](../TASKS.md)记录。

1.14 使用 `go test -count=3 -run 'Provider|Catalog|ConfigCredential|BudgetAfterSeat|Cancelled' ./...` 覆盖三种目录协议、错误响应、分页、异步轮换、跨服务商凭据隔离、权限、超额登记及取消去重。[浏览器测试](../scripts/test-providers.cjs)由主脚本调用，检查打开页面不访问网关、点击检查的实际请求数、冷却、费用、重启和移动布局。Linux Compose 使用虚拟凭据和不可解析的域名，仅读取本地汇总并检查配置错误不会回显密钥。

使用 `go test -run '^$' -bench '^BenchmarkProviderOverview$' -benchtime=5x -benchmem ./internal/pilot` 统计 1,000 个任务共 100,000 条模拟调用。Windows amd64、Go 1.27.5、i5-12600KF 本次五轮平均约 5.24 毫秒，每次约 3.95 MB 分配。不含 HTTP 编码、磁盘与上游延迟。

路径策略回归使用 `go test -count=3 -run 'Privacy|KnowledgeHistoryAndPagination' ./internal/pilot`，检查收窄权限后目标的关联步骤、日志、搜索计数、报表以及审批。保留原始私有数据。

1.13 使用 `go test -count=3 -run TestAccount ./internal/pilot ./internal/web` 验证并发激活、撤权、登录限流、会话上限、过期、改密、编辑版本冲突、审计、重启、格式 4 原件备份及实时连接关闭。浏览器脚本 [test-accounts.cjs](../scripts/test-accounts.cjs) 由主脚本调用，在管理员和普通用户的独立浏览器环境核对桌面、手机、跨页面冲突、重新登录与撤权。只使用随机临时密码和本机演示。

Compose 只运行 `smoke`，与 CI 中的浏览器、Linux、Windows 测试共 4 个作业。`smoke` 使用固定提交创建 1.5、1.8、1.11、1.12 的旧卷，覆盖格式 2、3、4 升至 10，以及 1.11 至 1.12 的同格式升级与回退。1.12 演练额外检查候选版本的凭据无效时，原服务未重启、配置和数据卷未变。

格式 5 至 9 的旧镜像不再由 CI 自动检出和构建。日常检查仍保留 Go、Python 和命令行兼容用例，发布前可按[手动升级演练](upgrade-test.md)检验指定旧卷。维护脚本单测覆盖邀请、账户和发布进度校验。容器测试包括普通升级保留用户、服务重启使会话过期、还原后清除旧授权、实仓还原核对及配套旧版回退。实际执行结果见[功能矩阵](../TASKS.md)。

1.12 的普通测试用内存连接运行真实 HTTP 客户端与服务端。Linux 和 Windows CI 还会运行本机 TCP 断连、超时、取消、已返回用量和备用模型测试。可在 Linux 复现。

```sh
go test -count=3 -run 'PromptTemplate|ModelPanic|LostResponse|UncertainResult' ./...
FORGEPILOT_TEST_LOOPBACK=1 go test -count=2 -run 'TestUncertainResult|TestLostResponse' ./internal/agent ./internal/pilot
```

真实浏览器验证提示词库的输入限制、引用、按原文显示、深浅色预览对比度、手机布局、导入导出及版本回滚。重启控制服务后再次读取库和已绑定角色，并确认预览期间模型请求计数不变。真实供应商计费及实仓授权仍需单独验证。

1.12 在 Linux 使用固定提交的 1.5、1.8 和 1.11 镜像分别验证旧卷迁移与同格式回退。1.11 的路径保留新任务，拒绝带新模板的在线策略或历史覆盖，检查候选镜像缺失时仍能通过原镜像还原。另有 33 项 Python 维护测试覆盖配置、镜像、回滚元数据、备份及异常分支。

1.11 使用 `go test -count=3 -run 'Storage|Ambiguous|ModelRouteAdaptive|ModelPanic' ./...` 检查重名字段、错误编码、模板配置、复杂度边界、费用上限、超支与停机同时发生、主备和并行适配器异常。可用 `go test -fuzz=FuzzRequest -fuzztime=10s ./internal/jsoncheck` 对 JSON 输入校验进行模糊测试。Go 结构变更后运行 `go generate ./internal/pilot` 并检查维护脚本字段清单。

Edge 与 Chrome 用隔离的正式模式测试费用上限。根据后端试算金额设置上限，检查工作流预览与任务实际估价，验证刷新、移动端、过小输入和热更新。测试期间调度暂停，无远端访问。另用内存 HTTP 传输核对执行时的模型、主备顺序和费用。

1.10 使用 `go test -count=3 -run 'CallRecovery|ExecutionLog|PartialUsage|UpgradeV3' ./...` 检查调用登记、缺失用量、并行结算、跨日、重复恢复、旧回执迁移、查询授权及翻页。使用 `go test -run '^$' -bench BenchmarkExecutionLogs -benchmem ./internal/pilot` 复测合成日志检索。浏览器测试包含桌面和移动端检索、过期游标、任务跳转，另从隔离的在途快照启动两次控制服务，核对同一笔估算费用和未重发请求。测试只使用本机模拟服务。

1.10 的 Linux 升级测试分别构建 1.5 和 1.8 的旧镜像，保留格式 2 和 3 的真实旧卷副本，验证旧镜像拒读格式 4、还原后回退与再次迁移。维护脚本测试使用 `python3 -B -I scripts/test-maintenance.py`。

1.9 使用 `go test -count=3 -run 'GoalPlan|Decompose|Trace|PanicAndCancellation' ./...`。覆盖三种模型协议的内存模拟、管理员权限、使用原请求重放、过期报价、估算与超额、存储故障、崩溃恢复及日志脱敏。浏览器在隔离的正式模式连接本机 HTTP 模型，验证未确认不发送、依赖重排、保留已有任务、刷新后找回成功草稿、费用导出及未自动入队。该场景故意不启动测试执行器，无真实模型或 GitHub 写入。

Compose 脚本在一次性环境启用 JSON 日志，核对控制服务和执行器的 HTTP 响应编号及对应日志，检查路径参数、密钥和请求正文没有进入日志。

1.8 的查询基准可用 `go test -run '^TestTask(View|Query)' -bench '^BenchmarkTaskViews$' -benchtime=5x ./internal/pilot` 复现。固定 1,000 条归档任务，仅比较未压缩 JSON 大小。Windows amd64 本机一次运行中完整响应 11,221,419 字节，摘要 361,436 字节，25 条分页 8,389 字节。具体载荷和时间会随数据变化。并发写入和长时间压力需另测。

用 `go test -count=3 -run Repeated ./internal/...` 验证相同补丁、失败来源变化、恢复与审批。浏览器脚本另测详情及报告读取失败、恢复、单任务 304、审批流程和登录切换。Compose 在容器升级、回滚和还原后校验摘要、按标签查询以及完整任务。

在隔离工作目录执行。测试使用临时状态目录，不读取或写入现有项目数据。下面的 Docker 步骤会拉取镜像和运行一次性测试容器。仅在专用 Linux 主机执行。

```sh
go vet ./...
go test -count=1 ./...
go run ./cmd/forgepilot -config config.example.json -check
go run ./cmd/forgepilot -config examples/multi-agent.json -check
python3 -B -I scripts/test-maintenance.py
docker pull alpine:3.22
FORGEPILOT_TEST_IMAGE=alpine:3.22 go test -count=1 -race -v ./...
```

没有 FORGEPILOT_TEST_IMAGE 时，真实容器用例会跳过。核对日志中的 TestLinuxSandbox、TestRunnerDocker、TestLiveDockerFlow 和 TestReviewRetryDocker 是否实际运行。Compose 工作流使用临时部署目录和演示卷，包含备份、拒绝在线覆盖、错误模式、升级、回滚、恢复和 ARM64 ELF 架构检查。真实 ARM64 主机运行仍需单独验收。

浏览器测试使用已安装的 Chrome 或 Edge、Node.js 和 playwright-core。临时目录内安装依赖，提供可执行文件路径，勿指向现存服务。可用 UI_SHOTS 指定已创建的本地截图目录，留存前需核对脱敏。

```sh
tmp="$(mktemp -d)"
npm install --prefix "$tmp" --no-package-lock --no-audit --no-fund --ignore-scripts playwright-core@1.56.1
export NODE_PATH="$tmp/node_modules"
export CHROME_BIN="$(command -v google-chrome)"
export PILOT_BIN="$tmp/forgepilot"
go build -o "$PILOT_BIN" ./cmd/forgepilot
node scripts/test-ui.cjs
```

脚本在本机临时端口新建令牌和模拟模型目录。演示走真实界面、调度、审批与文件持久化。实仓模式的目录测试仅对回环服务发送只读请求，不派发任务。覆盖移动端与桌面、导航、主题切换后文字对比、审批拒绝与重试、版本回滚、仓库限额、服务商、角色导入导出、目标、知识库、定时任务和只读撤权。

用 `go test -run '^$' -bench BenchmarkPublicationOverlap -benchtime=5x -count=2 ./internal/pilot` 测量本地重叠查询。基准为同仓库 1,000 个开放 PR，每个 50 个文件，当前 50 个文件与其无交集。计时包含索引和遍历，不含任务序列化、网络或持久化。

## 场景证据

测试名可通过 `go test -run 名称 -v ./...` 单独定位。每项的证据仅覆盖对应边界。

| 场景 | 证据 | 覆盖边界 |
|---|---|---|
| 1 安装初始化 | Compose smoke 与 scripts/test-ui.cjs | GitHub Ubuntu 托管环境，非任意发行版 |
| 2 管理员与普通用户 | TestAccessAuthorization、TestAccessRegistryPersistence、浏览器撤销测试 | 环境令牌与委派身份。注册、账户密码与 MFA 未实现 |
| 3 不同服务商 | TestNativeCatalogPagination、TestNativePlanProposeAndReview、TestCatalogUsesOnlyDeployedCredentials | 本地协议模拟，无真实余额与计费 |
| 4 自定义角色 | TestTeamSettingsValidationReplacementAndReset、浏览器导入与复制 | 角色生效和限制，非任意工具调用 |
| 5 多 Agent 流程 | TestOrchestrationParallelCallsAndVeto、TestOrchestrationWaveCancellation | 受控并发传输层、否决和取消 |
| 6 接入仓库 | TestCredentialsAndIssueFilter、TestSnapshot、TestArchiveRedirect | 模拟 GitHub，未验证实仓权限 |
| 7 从 Issue 发现 | TestCredentialsAndIssueFilter、TestReviewAndFeedback | 模拟 API 与引擎入队 |
| 8 生成补丁 | TestProposeAndIndependentReview、TestEditsAllOrNothing | 模拟模型，真实补丁应用和拒绝 |
| 9 执行测试 | TestLinuxSandbox、TestRunnerDocker | 独立 Linux Docker 测试，非演示模式运行 |
| 10 失败后返修 | TestTeamDispatchReviewVetoAndRepair、TestLiveDockerFlow | 受控反馈与隔离测试 |
| 11 独立审查 | TestOrchestrationParallelCallsAndVeto | 有否决即阻止发布 |
| 12 人工审批 | TestApprovalReplayAndPRRevision、TestApprovalRechecksPolicyAndStaleBase | 过期审批、基准漂移与重放 |
| 13 草稿 PR | TestPublicationLifecycle、TestPublicationRecovery | HTTP 仿真，非线上创建 |
| 14 CI 更新原 PR | TestReviewAndFeedback、TestPublicationReconciliation | 模拟 CI、已有 PR 与外部改动 |
| 15 重启恢复 | TestCrashRecovery、TestCallSurvivesInterruptedAttempt、TestStateUpgradeAndRecovery | 临时卷重新打开、迁移与记账 |
| 16 执行器离线 | TestReadinessBlocksDispatch、TestSocketCancellation | 就绪门控与取消，多节点租约接管未实现 |
| 17 模型故障切换 | TestFailoverAndNativeReview、TestAllowancePrimaryAndFailover | 超时与状态码模拟，费用按模拟用量 |
| 18 预算耗尽 | TestBudgetAndBlockedTest、TestRepoLimitsConcurrentClaims、TestAllowanceAdmissionPersistsAndRollsOver | 单实例预留、并发、重启与 UTC 跨日 |
| 19 设置回滚 | TestRollbackAndPreview、TestHistoryLimit、TestSettingsPersistConflictAndReset | 包含部署变化及并发修改，浏览器验证差异 |
| 20 升级保留数据 | Compose smoke、scripts/test-maintenance.py | 同格式镜像回滚、演示卷恢复，跨格式使用匹配备份 |

## 验收门槛

1.5 使用 `go test -count=1 -run 'Outline|Cache|TaskPause|TaskLabels|TaskControl|UpgradeV1' ./...`。Compose 演练检查标签和单项暂停，用单独构造的格式 1 样例验证重新启动后已迁移到当前格式，任务保留且卷内有来源备份。维护脚本测试验证格式不匹配时拒绝降级。

1.7 使用 `go test -count=1 -run 'BulkTasks|WorkflowTemplate|WorkflowPreview' ./...`。浏览器回归导入 CSV、选择跳过重复，在本地服务已接收请求后主动断开响应，核对重试内容与回执、任务数量、原单项草稿。工作流覆盖审批开关、首轮与返修条件和重复应用。Compose 先预览而不入队，随后检查实际重建、镜像回退后的回执和任务总数。这里的同格式镜像回退使用同一份代码和不同镜像标签。

补充回归使用 `go test -count=1 -run 'Audit|Webhook|Inbox|Attempt|ModelPool|EventStream|ViewSince' ./...`。检查并发保存与发布结果的顺序、确认超支后的阻断、PR 改投基准、签名和投递去重、站内偏好隔离、执行历史、密钥切换、事件撤权和重启版本失效。浏览器另用独立 API 请求暂停和恢复，检查页面的实时通知和 304 响应。Webhook 始终使用合成请求。

1.6 使用 `go test -count=1 -run 'ModelRoute|PathPolicy|ScopedToken|RepositoryGrant|MigrationPreserves' ./...`。以两个仓库核对权限、混合批次、范围收紧、通知与旧版全局授权，验证主备模型并发、条件费用、配置回滚与审批重放。浏览器测试校验规则预览、向导导出、指定仓库令牌与撤销。Compose 检查备份恢复后旧令牌失效，并用固定的 1.5.0 源码构建旧镜像进行[跨版本演练](upgrade-test.md)。

性能基线使用 `go test -run '^$' -bench BenchmarkDashboard -benchmem -benchtime=150ms ./internal/pilot`，比较 100 和 1000 个归档任务的完整序列化及无变化的条件检查。Windows amd64、i5-12600KF 上一次 1000 任务结果为完整快照约 3.38 毫秒和 5.08 MB 分配，未变化约 65 纳秒和 16 B 分配。数据仅衡量内存内的状态读取，未含 HTTP、磁盘和浏览器开销，未测试多节点。

- 任何失败需保留原断言和日志，按根因修复并重跑。浏览器需检查控制台异常、移动布局、刷新与重登。
- 使用生产前需另行授权测试仓库、限定写权限和费用上限。用非生产凭证逐项核实模型兼容性、仓库规则、草稿创建与同分支更新，记录 PR 与检查结果。禁止使用客户源码进行未授权验证。
- 尚无跨节点、百仓长稳、未预装依赖的裸机及真实付费模型数据。不要据此承诺吞吐、成本或可用性。
