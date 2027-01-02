# 开发任务与验收矩阵

上次基线为 `544fcfc`。原始扫描、审批和执行器可工作，状态为无版本 JSON，权限为单管理员。此后已实施下列改动。证据列按具体测试和版本记录，未验部分保持开放。

## 未发布

## 1.109.0 批次验收

- [x] P0 [1.109.0 容器升级与重建](docs/testing.md#11090-容器升级与重建)。核对 1.108.0 升级后的目标与用量、两次重建和维护检查，另在 AMD64、ARM64 验证启动与恢复。

- [x] P1 [里程碑用量与可见范围](docs/testing.md#里程碑用量和可见范围)。按同名步骤汇总、筛选并导出，成员变化后停止沿用旧选择。
- [x] P0 目标看板、折叠摘要和里程碑用量统一过滤受保护的配置文本，仍可核对原费用。
- [x] P0 [目标累计费用核对](docs/testing.md#单步用量与目标费用)。修复目标看板和留存用量在舍入边界的误差，保留旧客户端使用的字段。
- [x] P1 [按目标步骤分析用量](docs/reports.md#只看一个步骤)。按任务编号筛选，独立核对两期角色和逐笔文件。
- [x] P1 [仓库汇总 CSV](docs/testing.md#仓库汇总-csv)。导出全部分页，区分已归档与留存、缺报与零值。修正旧缓存单项缺失时页面显示为零的问题。
- [x] P0 [多仓费用求和与核对](docs/testing.md#多仓费用求和与核对)。修正多笔调用重复累加造成的对账误差，保留真实差额提示以及旧账本金额。
- [x] P1 [按仓库应用工作流模板](docs/testing.md#按仓库应用工作流模板)。限定单仓或与任务来源取交集，在试算前确定角色范围。
- [x] P1 [Token 仓库排行和角色对比](docs/testing.md#token-仓库排行和角色对比)。按整期或图中分期核对含归档的贡献，对比相邻时段各角色留存用量、记账费用和调用次数。
- [x] P1 [按仓库选择子角色](docs/testing.md#按仓库选择子角色)。按仓库、来源及执行阶段筛选，检查同一路由下的报价、实际调用、日限与重审。
- [x] P0 [角色范围变更确认](docs/api.md#预览设置变更的影响)。拦截旧窗口遗漏限制以及不匹配的确认，覆盖保存、重置和旧镜像保护。

## 1.108.0 批次验收

- [x] P0 [容器升级与重建](docs/testing.md#11080-容器升级与重建)。从 1.107.0 升级并重建，核对 67 笔模拟调用、归档与日月汇总，验证试算重放、撤权与恢复。

- [x] P0 [模型调用前复验日限](docs/testing.md#模型调用前复验日限)。验证主模型超支、备用切换、跨日和旧报价尾差。

- [x] P1 [目标首轮试算](docs/testing.md#目标首轮试算)。按最终任务内容、双依赖、路由和作用范围核对步骤，重启后区分重放与新建。
- [x] P1 [归档对账和规划预算](docs/testing.md#费用核对与独立规划)。分列留存与归档，区分固定超限和剩余不足。
- [x] P1 [逐笔下载](docs/testing.md#逐笔下载)。覆盖所有筛选结果，下载前复验权限。

- [x] P1 [看板和任务用量](docs/testing.md#看板和任务用量)。按授权读取今日和本月汇总，核对已归档的规划、无计量回执、条件请求及单任务费用差额。

- [x] P0 [连续小额扣费](docs/testing.md#连续小额扣费)。核对第 31 笔规划的日限、18 笔任务的重启、跨仓隔离及溢出拒绝。

- [x] P1 [默认团队每日预算](docs/testing.md#默认团队每日预算)。全局、仓库预算及部署向导按同一精度校验，实跑到人工审批并禁止后续超额派发。

- [x] P0 [停机尝试次数](docs/testing.md#停机尝试次数)。本次有正支出时不退回执行次数，最后一次已用尽时重启不自动重试。

- [x] P0 [跨日结算](docs/testing.md#跨日结算)。任务、独立规划和三项日账使用同一个结算时刻，保留中断恢复的登记日。

- [x] 1.108.0 的 [Compose](https://github.com/destoryD/forgepilot/actions/runs/53242857930) 和 [GitHub Packages 上传与回拉](https://github.com/destoryD/forgepilot/actions/runs/53242857958/job/164883705817) 均通过。匿名核对 `1.108.0-preview-3765f9b706e2` 的三个多架构清单，Linux AMD64、ARM64 齐全，摘要与回拉记录一致。首次 CI 在 `state.go` 的注释对齐检查失败，[仅补两处空格](https://github.com/destoryD/forgepilot/commit/1cc2ce9e6666855eb03d00ad7994ae135b9000ab) 后 [CI](https://github.com/destoryD/forgepilot/actions/runs/53243288232) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/53243288173) 均通过。未重建镜像或更新 `latest`。

## 1.107.0 批次验收

- [x] P0 [容器升级与重建](docs/testing.md#11070-容器升级与重建)。从 1.106.0 升级并重建两次，核对规划归档、目标顺序和撤权。
- [x] P1 [目标步骤用量](docs/reports.md#查看单个目标的用量)。只加载选择的目标，核对每一步费用、留存用量和缺失回执。
- [x] P1 [规划记录中的未知用量](docs/testing.md#规划记录中的未知用量)。保留有实际回执的单项零值，恢复的费用不再对应虚构的零用量与零秒。
- [x] P1 [分项趋势和图表点选](docs/testing.md#分项趋势和图表点选)。按输入、输出、缓存读写定位日月峰值，点选普通日期并按原指标查看留存明细。
- [x] P0 [旧任务费用缺口与跨仓核对](docs/testing.md#旧任务费用缺口与跨仓核对)。有账缺回执时提示不完整，按实际笔数处理跨仓金额的舍入边界。
- [x] P1 [跨 SDK 工作流](docs/testing.md#跨-sdk-工作流)。同一任务跨三种 SDK，核对角色计费、只读权限和重启后的审批。
- [x] P0 [SDK 缓存计量](docs/testing.md#sdk-缓存计量)。兼容顶层命中，避免空缓存字段丢失有效用量，保留冲突检查。
- [x] P1 [组内用量及费用占比](docs/testing.md#组内用量及费用占比)。新增写入排行，组内明细跟随排行指标，缺失值排在已知零之后。修复小额占比及分期对账误报。
- [x] P0 [SDK 超长回执](docs/testing.md#sdk-超长回执)。按发送字节数核对边界，保留有效计量，停止自动生成和审批。
- [x] P3 [多仓用量性能](docs/testing.md#多仓用量性能)。核对 100 仓用量解码、10 万次调用的长期趋势与条件读取。
- [x] P1 [归档对账](docs/testing.md#归档对账)。整期分为留存与归档，按原始金额核对，读取范围变化后清空。
- [x] P0 [生成补丁前的重试](docs/testing.md#生成补丁前的重试)。在仓库快照故障、模型 HTTP 或连接失败、上下文与费用拦截后恢复原角色和原反馈。
- [x] P1 [费用峰值追溯](docs/testing.md#按记账费用追溯)。按费用检查占比、无用量费用、组内明细、留存范围与 JSON。
- [x] P0 [模板角色副本](docs/testing.md#模板角色副本)。原步骤与独立副本可并存，重复套用不会误启用副本。
- [x] P0 [强制复核与费用拦截](docs/testing.md#审查故障重试)。已领取的任务因服务商拒绝、角色额度不足或路由超支而没有得到审查结论时，重试必须补齐原复核。
- [x] P1 [按来源应用工作流模板](docs/testing.md#按来源应用工作流模板)。新增依赖维护，保留默认全局方式，重启后返修按来源调用并计费。
- [x] P0 [审查故障重试](docs/testing.md#审查故障重试)。服务不可用时保留原意见和首轮复核要求。
- [x] P0 [角色预算边界](docs/testing.md#角色预算边界)。消除主备合计的浮点误拦截，并阻止已耗尽角色额度后的备用请求。
- [x] P1 [小额账本差额](docs/testing.md#小额账本差额)。费用页、运行报告及 JSON 差额标记使用相同规则。

- [x] 1.107.0 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53231583965)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53231583963) 和 [GitHub Packages 上传与回拉](https://github.com/destoryD/forgepilot/actions/runs/53231583974/job/164847377076) 均通过。匿名核对 `1.107.0-preview-da0cb0b0471f` 的 server、runner、gateway 双架构清单，Linux AMD64 和 ARM64 均在列，实际索引摘要与上传结果一致。未更新 `latest`。

## 1.106.0 批次验收

- [x] P1 [汇总费用显示](docs/testing.md#小额费用显示)。核对同一组调用的两种加总顺序、站内预算提醒与原始导出。
- [x] P1 [趋势追溯](docs/testing.md#趋势追溯)。核对 UTC 月份边界、归档数量、按来源收窄与导出。返回趋势时按新授权恢复原位置。
- [x] P1 [精简用量快照](docs/testing.md#精简用量快照)。固定 8,000 次调用基准下，gzip 响应减小 40.8%。另核对标签、撤权、重启、容器升级和新旧快照的统计结果。
- [x] P0 [SDK 空缓存明细](docs/testing.md#sdk-空缓存明细)。兼容服务可省略提示缓存信息，必需用量、错误响应和审查结果仍分开校验。
- [x] P0 [明确零输出结算](docs/testing.md#明确零输出结算)。已核实的零输出不再占用整笔预算，重启后仍只结算一次。
- [x] P0 [无效角色输出](docs/testing.md#无效角色输出)。付费 SDK 任务返回无效内容时停止重跑，保留原反馈和人工重试入口。
- [x] P0 [规划拒绝后重新估价](docs/testing.md#规划拒绝后重新估价)。仅在回执明确未执行时允许另起请求，重新核价并确认。
- [x] P1 [运行报告用量覆盖](docs/testing.md#运行报告用量覆盖)。已知零值与缺少计量分开显示，缺用量的收费调用仍纳入总费用。
- [x] P0 [定时扫描中断计数](docs/testing.md#定时扫描中断计数)。新扫描每次入队即保存新增数，旧记录缺少依据时保持未核实。

- [x] 1.106.0 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53207603757)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53207603778) 和 [GitHub Packages 上传与回拉](https://github.com/destoryD/forgepilot/actions/runs/53207603744/job/164770646394) 均通过。匿名核对 `1.106.0-preview-0e8390a3b475` 的 server、runner、gateway 清单，每个包都支持 Linux AMD64 和 ARM64，摘要与上传作业一致。未更新 `latest`。

## 1.105.0 批次验收

- [x] P0 [归档与重建](docs/testing.md#长期缓存覆盖)。在 Linux AMD64 一次性实仓卷核对两版镜像的升级、重建、旧版拒读和受限访问。验证跨记账日重放和归档。

- [x] P1 [服务商绑定输出上限](docs/testing.md#服务商绑定输出上限)。分别核对主备、路由、任务规划和独立拆解。

- [x] P1 [SDK 根地址提示](docs/testing.md#sdk-根地址提示)。校对默认与额外服务商的请求路径。

- [x] P0 [混合别名输出检查](docs/testing.md#混合别名输出检查)。同服务商已知的角色超限在首笔付费前停止。

- [x] P1 [缓存读取排行](docs/testing.md#缓存读取排行)。按当前指标区分可用值与未知值，桌面、窄屏和 JSON 顺序一致。
- [x] P1 [长期缓存覆盖](docs/testing.md#长期缓存覆盖)。日月汇总区分零命中、未见拆分与旧归档缺口，核对升级和重启。
- [x] P1 [长期费用趋势](docs/testing.md#长期费用趋势)。按日月对照费用峰值、缺用量和估算调用，保留分期页码。

- [x] 1.105.0 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53193650645)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53193650629) 和 [GitHub Packages 上传与回拉](https://github.com/destoryD/forgepilot/actions/runs/53193650675/job/164727008015) 均通过。匿名读取 `1.105.0-preview-929f2eb8e83d` 的 server、runner、gateway 清单，均包含 Linux AMD64 和 ARM64，摘要与上传作业一致。未更新 `latest`。

## 1.104.0 批次验收

- [x] P1 [缓存计量覆盖](docs/testing.md#缓存计量覆盖)。区分明确零命中与未提供，计费不变。已验证服务商协议、SDK 网关、重启、授权和浏览器显示。
- [x] P1 [服务商用量分组](docs/testing.md#服务商用量分组)。已验证真实控制面、模拟模型、目录响应、旧绑定隐藏、分组切换与失效、重启、权限、延迟分位数及窄屏布局。
- [x] P0 [报表授权与读取](docs/testing.md#分析页筛选与条件读取)。在同一份状态下复核资格与验证标识。校验退出与撤销、压缩与原文切换、独立规划可见性和同名模型。
- [x] P0 [错误响应与部分计量](docs/testing.md#错误响应与部分计量)。覆盖直连、三个 SDK、任务与独立规划的计费、重试判断和重启后的预算。
- [x] P1 [小额费用](docs/testing.md#小额费用显示)。核对桌面与窄屏上的看板、运行环境、仓库和目标，缺失时不沿用旧读数。
- [x] P1 [SDK 别名限额](docs/testing.md#sdk-别名限额)。网关、目录、编辑器和固定角色预检联调，拒绝前无上游请求。
- [x] 本地验收通过 Go 全量、vet、全量竞态、243 项维护测试、36 项网关测试、三种 SDK 回环、Edge 桌面与窄屏以及 Linux AMD64 / ARM64 离线启动与重启。模型使用模拟上游，未验证线上计费。
- [x] 1.104.0 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53180284197)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53180284147) 和 [GitHub Packages 上传与回拉](https://github.com/destoryD/forgepilot/actions/runs/53180284238/job/164684106687) 均通过。匿名读取 `1.104.0-preview-eebad6607508` 的 server、runner、gateway 索引，均包含 Linux AMD64 与 ARM64，摘要与上传作业一致。未更新 `latest`。

## 1.103.0 批次验收

- [x] P0 [规划回执逐出与找回](docs/testing.md#规划回执逐出与找回)。连续 130 次模拟授权验证回执滚动，旧确认无法再次发起调用。已在 1.102.0 与 1.103.0 候选版之间核对同卷回执和费用。未对接真实服务商账单。
- [x] P1 [Token 用量环比](docs/testing.md#token-用量验收)。按角色和调用范围区分任务与独立规划的留存上限。已验证同名阶段、两仓缺失范围和浏览器切换。
- [x] P1 [Token 长期趋势](docs/testing.md#token-长期趋势)。覆盖归档、跨日月汇总、权限、导出、重启及旧镜像回退保护。
- [x] P0 [创建目标前核对基准分支](docs/testing.md#目标基准分支)。服务端检查与任务创建在同一把锁内完成，重启到新分支后旧请求返回 409。兼容未提供分支的旧客户端。


- [x] 1.103.0 通过 [CI](https://github.com/destoryD/forgepilot/actions/runs/53165989969)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53165989958) 和 [GHCR 上传及拉取](https://github.com/destoryD/forgepilot/actions/runs/53165989923/job/164639817949)。已匿名核对服务器、执行器和网关的 `1.103.0-preview-6e3097f60af0` 清单，三个摘要均与上传作业一致，包含 AMD64 和 ARM64，`latest` 未更新。

## 1.102.0 批次验收

- [x] P1 [规划建议来源](docs/testing.md#规划建议来源)。角色可按需接收建议，容量校验、主备调用、工作流试算和任务计划按同一规则选择。维护脚本和服务端均拒绝放错位置的字段，历史配置保留显式空列表。已对照 1.101.1 和本批次程序的恢复兼容性。

- [x] P1 长期目标按需展开。在暂停调度的临时实例创建 43 个目标、86 个步骤，Edge 核对三页列表、里程碑检索、目标切换、304 和 320 像素布局。延迟旧响应的独立测试核对快速切换。全量 Go、竞态、vet 与 Linux 双架构启动恢复通过。[两轮对比测试](docs/testing.md#长期目标查询与刷新)覆盖重复和不同标题。
- [x] P1 [看板摘要传输](docs/testing.md#看板摘要传输)。按客户端能力压缩大摘要，浏览器核对首次请求、未变更与任务新增。全量状态、报告、任务详情保持原协议。看板仍需在浏览器中处理全部可见行。
- [x] P1 [管理目标排队步骤](docs/testing.md#目标排队步骤验收)。Edge 验证里程碑加选、操作切换、冲突处理、权限、审计和重启。已检查 1.101.1 的回退限制。
- [x] P1 [Token 用量分析](docs/testing.md#token-用量验收)。已核对调用协议、权限、重启、缓存拆分、环比、分页与汇总导出。真实第三方账单仍待授权。
- [x] 1.102.0 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53152610296)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53152610575) 和 [GHCR 预览](https://github.com/destoryD/forgepilot/actions/runs/53152610310/job/164597244550) 通过。三种镜像均已核对 `1.102.0-preview-14726bf56579` 的 AMD64、ARM64 摘要。未更新 `latest`。

## 交付记录

- [x] P0 防止非零单价下溢触发继承、空值清除模型路由条件和错误单价引发仓库预算误报。
- [x] P0 定时扫描用完当日最后一个名额时正常结束。名额不足时保留同分钟记录，保护手动预览。
- [x] P0 允许符合条件的已测试补丁在 SDK 网关拒绝审查请求后单独复测与重审。管理员在确认费用前能核对主备模型和角色分组。
- [x] P0 迁移旧格式并持久化每次调用。设置支持预览和回滚。发布中断后先对账再决定重放。
- [x] P0 在 Linux CI 验证镜像升级、备份校验、回滚及停机还原。拒绝跨模式恢复及运行中覆盖。
- [x] P1 接入原生协议、模型故障转移、角色模板、条件并行与限额。实仓访问仍以模拟传输测试为证。
- [x] P1 接入目标依赖、项目索引、委派令牌和按仓 Cron。深浅主题、快捷查找及移动交互有浏览器测试。
- [ ] P0 真实模型计费与第三方权限需要授权的测试账户、仓库和费用上限。没有发起真实生成或写入测试 PR。
- [x] P0 修复发布结果与日志并发写入、结算超额后继续请求、改投基准后释放依赖的问题。四项 TestAudit 回归通过。
- [x] P1 接入多密钥、签名事件队列、调用分析、执行历史、实时状态和站内通知。外部通知通道未发送。
- [x] P1 复制、单项与批量暂停、标签、结构化清单拆分，缓存计价与角色参数按协议联动。
- [x] P1 按仓库和来源选择模型，签发仓库范围令牌，控制排除路径，按实际路线和调用计费。
- [x] P1 多仓库批量创建、逐行预览与重试去重，工作流模板、阶段与费用试算。
- [x] P1 连续相同失败保护，按需读取任务与报表，服务端查询分页。
- [x] P1 管理员确认后用模型拆分需求，按原始输入找回草稿，独立记账。服务和执行器提供结构化日志。
- [x] P0 保护实仓任务中断时未结算的模型调用。新增状态格式 4 的离线校验、原样备份和跨格式回退保护。
- [x] P1 按任务和角色检索执行日志。估算用量可从任务详情追溯到当轮调用。
- [x] P0 保护适配器异常和并行未结算费用。启动、离线读取和备份恢复拒绝重复键与结构字段别名，保留区分大小写的用户映射。
- [x] P1 用复杂度和估价选择模型。超限提示覆盖任务详情、批量任务、工作流试算和设置预览。
- [x] P0 生成请求已写出但响应丢失时隔离失败，核对计费。升级和回退前验证目标程序和在线设置。
- [x] P1 提示词库、角色引用和版本回退。模板内容在领取时冻结。
- [x] P0 路径收紧后同步保护长期目标、历史、任务日志与审批，保留进度和费用。
- [x] P2 本地用户邀请、密码登录、角色管理和可撤销会话。升级与还原的不同授权策略由维护脚本测试覆盖，Linux 容器结果按提交单列。
- [x] P1 增加模型服务商中心，按服务商核对角色、密钥轮换、目录、留存调用与延迟。
- [x] P0 在启动、配置预览和保存前拦截已加载的模型密钥。修复并发超额结算与新调用登记的先后顺序。
- [x] P0 已取消且已发布或产生费用的任务继续去重。同步原 PR 时不自动触发返修。
- [x] P0 修复新增文件行数，保留旧审批差异并检查现在的上限。
- [x] P0 校验已发布 PR 的合并状态、CI 身份与审查时效，阻止退避期内已合并的 PR 继续自动付费，重查同时出现的人工处理信号。
- [x] P0 实仓还原要求管理员核对远端写入、费用与队列，隔离旧事件，刷新审批，单独暂停已尝试的任务。
- [x] P0 AMD64 离线 Docker 演练通过格式 7、8、9、10 的演示升级和旧版回退。另以假凭据完成 live 同版升级、回退和还原核对。
- [x] P0 已在 AMD64 离线 Docker 上验证格式 7、8、9 的 live 空卷检查点、新旧版还原核对与回退。均使用测试凭据。
- [x] P0 持久保存 GitHub 仓库和 PR 数字身份，阻止同名替换，处理限流后的派发与事件重试。实仓行为仍待独立验收。
- [x] P0 记录 GitHub 发布阶段、验证身份和精确提交。中断恢复覆盖已关闭、合并和第三方同分支 PR。
- [x] P1 按仓库控制审批、测试和补丁上限，按仓库追加角色模板，核对提示词及工作流试算。
- [x] P1 为角色主调用配置 HTTP 429 重试和退避，展示实际调用行为，保持现有预算、密钥轮换和响应丢失保护。
- [x] P1 支持复用已通过沙箱测试的补丁重新执行独立审查。重取同一基准，重新测试并运行全部审查，发布须人工批准。
- [x] P1 长期目标在前置任务完成后，从当前快照选取直接相关文件，在看板追溯上下文，控制预算和权限。
- [x] P0 同仓库同基准的开放 PR 和待审批补丁出现路径交集时，阻止静默发布，重新核对审批时的冲突清单。
- [x] P0 实仓生成后发现其他活动任务占用目标路径时停止自动收费重试。原 PR 确认终态后解除尚未尝试写分支的返修记录。
- [x] P1 限制定时计划新增数，合并同一分钟的候选，格式 10 阻止旧版忽略限额。实际容器升级仍待验证。
- [x] P0 支持对失败返修的原 PR 单独核对终态，避免必须主动重试或继续卡住相关任务。
- [x] P1 汇总已结束、返修中与状态待核对的 PR，提供按仓库及状态的检索。
- [x] P0 付费前核对 Issue 开放状态、标签、任务用到的文案，覆盖并发、换钥、备用模型、重审及返修。
- [x] P0 复核全新 Linux AMD64 本地镜像安装、项目名和端口保留，验证容器重启与健康检查。更新与回退另由 Compose 作业检查。
- [x] P0 在 `main` 版本变化时单独上传双架构预览镜像，校验远端摘要并用 Docker 回拉。
- [x] P0 记录首次 GitHub Packages 预览运行、实际拉取和包可见性。
- [x] P1 从 Actions 粘贴预览标签，显示提交号和对应的双镜像拉取、新装命令。
- [ ] P0 在首次正式发布后，验证新主机匿名拉取 GHCR 三个组件、配套脚本及文件密钥预检。
- [x] P0 对照构建作业输出复核三个发行归档，发现错包时停止发布。
- [ ] P2 扩展项目级身份、索引存储、Worker 租约和跨节点恢复。P3 扩展语言、可访问性、插件和高可用。

- [x] P1 侧栏页面支持直接定位与历史回退，管理员可查看执行器状态和部署上限。
- [x] P0 在控制服务内按部署槽位排队测试，避免常规并发直接撞上独立执行器的硬上限。
- [x] P0 在恢复分支和创建或更新 PR 前再次核对 Issue 来源，保留已有写入的只读核对能力。
- [x] P0 在旧服务停机前预检候选版本，预检失败时保留原服务。
- [x] P1 目标拆分支持从当前知识库选择文件路径，复查报价、权限和用户确认。
- [x] P0 过滤索引中的模型凭据，检查规划输入和历史调用。站内通知改为独立页面，保护权限与接入草稿。
- [x] P0 主模型成功后同步释放备用调用的角色、任务和全局预留。核对并行与失败切换。
- [x] P1 模型与预算显示生效中的角色额度与排队影响。
- [x] P0 统一控制服务启动和部署预检，拒绝混用 GitHub 身份与不可用的管理员令牌。
- [x] P0 降低万条队列在多活动任务和角色预算受限时的调度锁开销。
- [x] P0 相同路径替换配置或文件密钥后，安全重建容器并复查暂停与身份。
- [x] P1 执行历史按轮次查看各角色的调用、备用切换、费用和用量。
- [x] P0 修复跨日和高并发场景下可用预算的累计误差。通知列表在关闭任务详情后保留筛选与键盘焦点。
- [x] P1 允许操作员在单个授权仓库查看发现结果和可用配额，随后独立确认是否扫描入队。
- [x] P0 自动扫描可以中断未完成的预览，外部失败正文不保存在最后扫描与计划结果中。
- [x] P1 允许勾选单仓预览中的部分任务，确认时核对来源，整批保存，防止响应丢失后重复创建。
- [x] P0 维护脚本在使用带有勾选记录的数据卷前验证目标镜像的回执支持。
- [x] P1 按调用的记账日分析留存费用，按仓库、服务商、具体模型和角色定位估算与备用成本。
- [x] P0 统一估算且无输入输出 Token 的调用在监控与报告中的耗时样本口径。
- [x] P0 在 ARM64 Linux 断网虚拟机实际运行 Docker Compose，验证非特权服务、沙箱和维护恢复。
- [x] P0 显式使用本机可信镜像初装和升级，不拉取或构建，不绕过暂停与旧卷校验。
- [x] P0 双架构构建写入并检查组件标记，预构建安装和升级在启动候选容器前排除控制面与执行器混版。
- [x] P0 原 PR 合并或关闭后，不把未发布返修当作已发布内容，仍保护历史和日志。
- [x] P1 修正搜索框退出、手机返回、报告翻页和目标详情异步切换。
- [x] P0 缩短一万条任务生成看板摘要时对调度锁的占用，保留权限和脱敏。
- [x] P1 允许折叠导航分组，自动定位通过书签或快速查找打开的页面。
- [x] P0 三种模型协议出现互相冲突的完成或拒绝信号时停止采用结果，保留计量。
- [x] P1 从长期目标直接定位前置任务、阻断来源和仍需等待的步骤。
- [x] P0 修正安装说明中覆盖向导配置、缺少密钥挂载和端口复用的风险。
- [x] P0 首次启动端口被占用后，区分尚未启动的容器与运行中的服务，给出安全恢复步骤。
- [x] P1 在接入向导选择本机构建或预构建镜像，分开给出启动与检查命令。
- [x] P1 在实仓向导按正式版本生成 GHCR 镜像命令，检查两个新装标签并区分已有项目升级。
- [x] P0 逐次核对 1.39.0 至 1.54.0 的初次运行与两次重试。[运行注释核对](#历史运行注释核对)已确认未启动的原因。
- [ ] P0 原提交的恢复验证仍缺 1.39.0 至 1.54.0 的 CI 和 1.39.0 至 1.53.0 的 Compose 结果。涉及旧工作流重跑，尚未执行。
- [x] P1 可按全局和仓库策略要求缺少诊断的 PR 失败检查先人工核对。
- [x] P0 还原旧版实仓备份时，先确认安装的镜像能够读取当前部署文件和合并后的在线设置。
- [x] P0 争用每日最后一个 PR 名额时，保留已通过编码与审查的补丁，避免跨日重新付费。
- [x] P1 防止编辑子 Agent 时临时取消并行导致已勾选的依赖丢失。
- [x] P0 重启和同卷升级后继续遵守 GitHub API 限流截止时间，让管理员看到 UTC 截止时间。
- [x] P1 管理员从任务详情查看服务端实际的首个派发阻碍，支持不改变任务的手动刷新。
- [x] P0 单次重审在拉取基准时遇到明确限流且尚未复测时，保留候选并要求再次确认，避免重新编码。
- [x] P0 审查输入超过本地上限时保留符合条件的补丁，在报价、重启和领取时阻止无法完成的授权。已有 PR 保留原返修意见。
- [x] P0 确保升级、备份、回退核验的实仓或演示卷与运行服务实际使用的卷一致，防止同项目配置变动后切换到错误数据。
- [x] P0 对模型接口在成功响应中同时返回错误和可用答复的情况，核对付费、停发、重启和草稿缓存。
- [x] P1 让实仓管理员在排队任务中核对本轮计划、实际模型、备用费用及独立审查批次。
- [x] P1 直接从任务编号进入独立页面，保持刷新、历史、登录恢复和权限行为一致。
- [x] P1 在已领取的任务详情中区分已登记待结算的 Agent 调用和已结算费用。
- [x] P1 避免把独立审查明确要求修改的决定计入模型服务商故障率。
- [x] P0 停机时保留已经完成的审查、测试失败和永久停止结果，防止重启后重复付费。
- [x] P0 手动创建、编辑副本、批量提交和模型请求都保留中文验收条件，排除路径在入队前拒绝。
- [x] P1 知识库可检索有完整证据的测试或审查失败与后续审查通过记录。
- [x] P1 报价与工作流试算按重审实际角色选路，阻止永远无法执行的预算确认。
- [x] P0 保证离线回退后再次启动仍使用回退镜像，并覆盖执行器与配置重载。
- [x] P0 移除仓库后，维护预检对旧在线设置的判断和程序启动保持一致。
- [x] P0 规划建议在多角色之间不被提前截断，约束超限前停止后续模型调用。
- [x] P0 仓库或扫描来源停用后阻止静默扩大操作范围，覆盖确认前和提交中的变化。
- [x] P0 在设置变更前核对排队重审的影响，防止并发换入的新授权被无声撤销。
- [x] P1 追溯每次实仓派发使用的设置版本，覆盖重启、历史清理和同号配置切换。
- [x] P1 按任务来源选择子角色，统一试算、调度、返修、重审、额度和离线恢复的判断。
- [x] P1 在执行历史中对比领取时和当前的在线设置，只列出已变化的设置项名称。
- [x] P0 全局、仓库、角色与路由预算不接受转换为零的非零金额，旧状态核对当前及历史限制。
- [x] P0 空停用列表不会因表示不同撤销排队重审，真实仓库开关变更仍可保存和回滚。
- [x] P0 手填目标步骤按码点计数，超出上限时保留文本和已勾选依赖。
- [x] P1 在长期目标页按仓库、进度、任务或里程碑快速查找目标，保留当前草稿。
- [x] P0 目标同步失败时清除旧数据，旧创建请求完成后不解除新请求的提交锁。
- [x] P1 仅在身份和目标状态标识仍一致时复用目标列表，避免空闲时重复计算依赖。
- [x] P0 修复等额费用被路由上限误拦的问题，核对试算、实际领取、计费和旧版批量回执。
- [x] P0 保存演示首装端口，源码升级先核对已创建的容器、配置与数据卷再启动。
- [x] P0 从任务详情返回时保留列表筛选，原仓库消失后明确要求重新选择。
- [x] P0 任务名额用尽时允许管理员只读找回已生成的规划草稿。
- [x] P1 定时扫描提前说明下次合并运行的计划数与共同上限。
- [x] P0 防止终端覆盖部署目录中的明确项目名，回退时启动前核对容器。
- [x] P1 停用角色不参与模型继承校验，单次重审试算显示人工审批。
- [x] P0 保护目录同步失败后的任务与设置，拒绝从不确定的状态启动，保留草稿和恢复副本。
- [x] P0 升级前同步旧状态副本，重试保护原始备份并拒绝异常目标。
- [x] P0 拦截已报告用量的错误响应，停止自动重发并保全计量。
- [x] P1 让工作流试算在不同阶段说明角色的临时额度限制。
- [x] P0 防止跨日回拨重新发放任务、费用和 PR 名额，核对重启恢复。
- [x] P0 恢复创建请求回执时避免重复占用新 PR 名额。
- [x] P1 在工作流试算中标明额度核对时间，提示仓库与全局额度不足。
- [x] P0 检查部署目录的环境文件是否会被跳过或替换，核对演示首装和换终端维护。
- [x] P1 批次目标仓库被停用后，只读核对原批次，避免重新提交。
- [x] P0 核对并行审查意见、无调用预检失败、中断恢复和回退保护。
- [x] P0 验证 UTC 跨日时的任务保留、名额重置与浏览器预算试算。
- [x] P1 复制角色、套用工作流时保留暂存的依赖和限流等待时间，恢复开关后重新校验。
- [x] P0 保护首次升级中断后的回退清单，验证同格式回退和跨格式恢复。
- [x] P0 阻止复核通过后发布登记前的重复调用，核对正常停服、突然退出、配置变化、镜像回退和手动重试。
- [x] P1 从执行路线定位角色并返回，支持单次重审、条件分支和并行依赖。
- [x] P0 防止审查等待名额超时导致重复编码，整单重试保留原审查条件。
- [x] P1 模型服务商按轮次、来源和路由筛选主备模型，首选密钥切回原编号时仍隐藏旧结果，页面标明费用汇总范围。
- [x] P0 已有 PR 的人工退回意见包含引用和长中文时，重试按最新 PR 信号完整传入模型，审批页不截断。
- [x] P0 缺少有效审查结论时阻止自动切换到返修，保留实际用量和原审查阶段。
- [x] P1 接入多种云端 Agent SDK，按角色选别名并沿用预算、权限和审批。三种 SDK 已通过本地回环，云账户权限与真实账单另验。
- [x] P0 SDK 网关离线预检、解析原始用量、保留明确失败的费用。真实账户和账单另验。
- [x] P0 可选固定别名、任务预检、拦截失效绑定、目标拆解拒绝计费修复与主备目录切换回归。实际云账户仍待授权验证。

### 可复查的构建

[1.3 调度与控制台构建](https://github.com/destoryD/forgepilot/commit/d7daa40c52c7c8c3692f8d3822b66cfa979b33fe/checks) 在 GitHub 上的 Windows Go 1.24、Ubuntu race 与 Docker 沙箱、Chrome dashboard、Compose smoke 全部通过。结果仅适用于该提交。操作细节和 20 个验收路径见 [测试指南](docs/testing.md)。

[1.4 发布与额度回归](https://github.com/destoryD/forgepilot/commit/3b7b0398d24d12c58e43ef48bbcd7e35e2ca469d/checks) 的四项工作流检查均通过。后续站内订阅和权限恢复另行回归。

[1.5 控制台与迁移测试](https://github.com/destoryD/forgepilot/commit/06a3445b905d65f8e1535729ddfcbba65d78c405/checks) 已通过四项检查。Compose 验证了排队中的单项暂停与标签经镜像升级、回滚、备份还原后仍保留，格式 1 测试样例也成功迁移到 2。

[1.6.0 发布检查](https://github.com/destoryD/forgepilot/commit/7c5993798b7dbf307d0f37d4815dc78931cc275f/checks) 四项均通过。隔离的 Linux 容器使用真实 1.5.0 服务创建任务和令牌，升级后逐字节比对旧卷备份，校验角色、暂停、标签及跨格式回退保护。

[1.7.0 发布检查](https://github.com/destoryD/forgepilot/commit/7aa948d4bb0fde1b1f81c6d7a68e0b14e1c5a740/checks) 四项均通过。Linux 容器在升级和同格式镜像回滚后可用同一请求取回原批次编号。另一组测试从 1.5 真实旧卷迁移。

[1.8.0 发布检查](https://github.com/destoryD/forgepilot/commit/ffa8fa245238c15bf802dbd6853e00319f89ac25/checks) 四项均通过。Linux 在实际升级、回退、还原后校验任务摘要、筛选分页和按需详情。并发快照通过竞态检测。

[1.9.0 发布检查](https://github.com/destoryD/forgepilot/commit/0528aaa102a5c0cb25fa221497eeba1269e02bdb/checks) 四项均通过。Linux Compose 验证控制服务和执行器的请求关联及脱敏。Chrome 通过本机模拟模型验证规划、依赖编辑、刷新后找回及计费。

[1.10.0 发布检查](https://github.com/destoryD/forgepilot/commit/5a2b6ef2fd0ee4f1bdf8232dee505a45c2e37193/checks) 四项通过。Linux 上的 1.5 和 1.8 旧容器均通过升级、跨格式拒读、还原回滚和重新迁移。Chrome 验证按任务检索、过期游标与中断费用，ARM64 只检查了两个交叉编译的二进制文件。

[1.11.0 发布检查](https://github.com/destoryD/forgepilot/commit/a1a4600be4ceb08c8c04f96367d0652d8710b693/checks) 四项均通过。Linux Compose 验证复杂度和超限预览，容器离线检查拒绝歧义快照。1.5 和 1.8 实际旧镜像再次通过还原与迁移验证。

[1.12.0 发布检查](https://github.com/destoryD/forgepilot/commit/8246be75e0b20136a90df662f89104881f22ac7e/checks) 四项均通过。Linux Compose 实测从 1.11 升级、同格式兼容回退保留任务、拒绝不兼容提示词绑定和恢复。浏览器验证提示词库与重启读取，Linux 验证本地 TCP 模型响应中断。

[1.13.0 发布检查](https://github.com/destoryD/forgepilot/commit/46898f28559edbc4cc3ad983ac712f7a6274be19/checks) 四项均通过。Linux Compose 实测用户激活、重启与撤权，还原备份后旧密码、邀请和会话失效，审计保留。1.5、1.8、1.11、1.12 旧卷均经过升级、回退保护与再次迁移。ARM64 仅验证交叉编译。

[1.14.0 发布检查](https://github.com/destoryD/forgepilot/commit/2b369a256bd36e7fdf4eb483eee1938fe7d602bc/checks) 四项均通过。Linux 容器验证凭据防泄漏、无密钥的服务商汇总和旧版卷升级、回退、恢复。未使用商业模型。

[1.15.0 发布检查](https://github.com/destoryD/forgepilot/commit/74230df0602c5aeafd658b32595afc957fa0b831/checks) 四项均通过。Linux Compose 从固定 1.14 版本升级，验证策略存在于当前或历史时的回滚保护和恢复。Windows、Ubuntu 竞态检测与浏览器回归通过。

[1.16.0 发布检查](https://github.com/destoryD/forgepilot/commit/e464a8147bd62b91c0bceb19cb46d5b5b1925823/checks) 五项均通过。两个独立 Linux Compose 作业覆盖 1.5、1.8、1.11、1.12、1.14、1.15 到格式 6 的升级和旧程序拒读。Windows 和 Ubuntu 的回环 TCP 测试模拟 GitHub 丢失响应。

1.17.0 本地提交 `cdbf40b` 通过 Go 全量、三轮返修专项、两种部署配置、维护脚本及 Edge，打包解压后再次通过 Go 全量。1.18.0 本地通过 Go 全量、三轮恢复专项、53 项 Python 测试和 Edge 临时卷联调。1.16、1.17 真实旧程序拒绝格式 7 还原文件。控制面和执行器已交叉构建并核对 Linux AMD64、ARM64 ELF 文件。两个版本的远程 CI、格式 7 实际 Docker 升级恢复和真机 ARM64 运行仍未验证。

1.19.0 本机验证通过 Go 全量、三轮专项、两轮回环 TCP、两份部署配置、Edge 桌面与手机布局、57 项维护脚本测试、237 项离线 CLI 校验和 63 项 PR 关联对照。1.16 至 1.18 的旧版校验程序与新程序完成还原文件兼容性检查。Linux AMD64、ARM64 的控制面和执行器通过交叉构建及 ELF 核对。自 1.17 起推送受限，未运行远程 CI。本机缺少 Docker 和竞态检测所需的 C 工具链，容器演练和竞态结果保持未验证。

1.20.0 本机通过 Go 全量、三轮专项、两轮回环 TCP、两份部署配置和 Linux 双架构交叉构建。Windows 使用 Go 1.27.5 与 LLVM-MinGW 在独立副本和主工作树执行 `go test -race -count=1 ./...`，有测试的 8 个包全部通过。62 项 Python、300 项真实离线校验和 Edge 桌面及手机交互通过。修复首次加载关闭快速查找的时序问题后复跑 Edge 全套。本机两个真实版本通过 1.19 至 1.20 的七阶段升级、重试设置与历史回退保护、还原和再次升级，Docker 操作用临时本地程序模拟。模型请求使用本机模拟服务，浏览器非零重试历史使用夹具。真实费用、远程 CI、Linux 容器、ARM64 实机未验。

1.21.0 本机验证通过 Go 全量与三轮专项、Windows 全量竞态、两轮回环 TCP、两份配置、Edge 桌面与手机、67 项维护脚本测试、405 次 Go 离线校验、1.17 至 1.20 发布程序和新版的还原兼容模拟。Linux AMD64 和 ARM64 控制服务与执行器均已构建并核对 ELF。重审排队、冲突、审计与重启使用临时卷和真实 HTTP，模型与发布用模拟接口。远程推送受限，Linux Compose、Linux race、ARM64 实机和真实外部计费及发布仍待验证。

1.22.0 本机已通过两份配置、Go 全量、三轮专项、Windows 全量竞态、两轮回环 TCP、73 项 Python 维护测试及 454 次 CLI 离线检查。旧版 1.21 与新版程序验证同格式设置、历史和调用回退保护。Linux AMD64、ARM64 两个程序交叉构建及 ELF 校验通过。Edge 完成真实设置、向导与双任务依赖验证，非空候选与主备计数展示使用夹具。模型与 GitHub 仍为模拟接口，远程 CI、Linux Docker 和 ARM64 实机待验。

补充验证已用 1.21 和 1.22 发布程序在本机完成七阶段升级和回退演练。容器指令由模拟环境替代。

1.23.0 两份配置、Go 全量与三轮专项、Windows 全量竞态、两轮 TCP、73 项维护单测和 Edge 回归通过。已用隔离的暂停实仓临时卷验证多人审批、旧确认失效、单笔审计和重启。GitHub 和模型采用模拟接口。本机 1,000 个 PR、各 50 文件的无交集查询两组各 5 次平均约 3–4 毫秒。Linux 两架构 ELF 构建和 Bash 语法通过，远程 CI、Linux 容器、ARM64 实机与真实外部调用仍待验。

1.24.0 通过 Go 全量、三轮专项、Windows 全量竞态、两轮回环 TCP、84 项 Python 测试、545 个 Go CLI 离线场景、299 组 Go 与 Python 对照及 4 组备份恢复。Edge 桌面及手机完成真实临时服务限额编辑与冲突验收。1.21、1.22、1.23 三套旧程序各跑五阶段演示升级及回退，容器和卷操作模拟。Linux AMD64 和 ARM64 两程序交叉构建与 Bash 语法检查通过。远程推送受限，Linux Docker、ARM64 运行及真实外部调用待验。

1.25.0 通过 Go 全量、三轮专项、Windows 竞态、两轮回环 TCP、84 项 Python、545 个离线 CLI 场景以及 Linux 双架构交叉构建和部署脚本语法检查。Edge 实际打开模拟 PR 和暂停实仓卷的失败任务，核对请求用浏览器拦截，另以 Go 测试验证服务端。单机合成 1,000 条记录时，首 25 条约 0.4 毫秒，关键词检索约 2.3 毫秒。远程推送受限，Linux Docker、ARM64 运行及真实外部调用待验。

1.26.0 通过 Go 全量、三轮专项、Windows 全量竞态、两轮回环 TCP、84 项 Python、545 个离线 CLI 场景、Linux 双架构交叉构建和脚本语法检查。新增 10 个并发时序单独通过五轮竞态检测。Edge 核实暂停实仓测试卷的详情、扫描设置校验和窄屏深色展示。Issue 授权与模型费用使用本地协议模拟，尚未直接连接第三方服务。远程推送受限，本版未在 Linux Docker 上执行。

1.27.0 已验证 Windows 全量及竞态、三轮专项、回环 TCP 两轮、84 项维护、545 项离线 CLI、Edge 向导与桌面和移动端回归、部署脚本离线测试、两种架构的 QEMU Linux 启动。AMD64 离线虚拟机中 Docker 与 Compose 执行结果和限制见[验证记录](docs/testing.md#linux-部署预检)。远端 CI 未同步。

1.28.0 已验证 Windows Go 全量、三轮专项、全量竞态、两轮回环 TCP、84 项维护和 545 项离线检查。Edge 管理员侧栏 19 个入口、草稿切换、前进后退、刷新、窄屏、权限、Issue 详情与 PR 列表均已核实。AMD64 和 ARM64 Linux 离线启动成功。AMD64 单核、双核离线 Docker 实测见[测试边界](docs/testing.md#linux-部署预检)。远程 CI 尚未同步，真实 GitHub 写入与模型调用未执行。

1.29.0 在 Windows 通过 Go 全量、三轮专项、全量竞态、两轮回环 TCP、84 项维护和 545 次离线命令检查。Edge 验证 20 个侧栏入口、滚动焦点、取消离开、权限页、执行器断连和窄屏。Linux 两架构均完成非特权启动、状态锁和重启，AMD64 单核与双核离线 Docker 复验见[执行器与页面保护](docs/testing.md#执行器与页面保护)。未运行远程 CI 或使用第三方生成与发布凭据。

1.30.0 通过 Go 全量、vet、三轮专项及竞态、两轮回环传输、89 项运维与 545 次命令检查。Edge 验证了 Issue 来源提示、20 个侧栏页面、窄屏与登录隔离。两架构 Linux 命令行验证和 AMD64 离线 Docker 演练见[发布授权与升级预检](docs/testing.md#发布授权与升级预检)。尚未推送，未使用真实 GitHub 或模型凭据。

1.31.0 通过全量 Go、vet、竞态、三轮专项、两轮回环、89 项维护测试、545 次离线检查、Linux 两架构及 Edge 完整浏览器回归。[目标规划及导航的证据](docs/testing.md#目标规划通知与草稿保护)区分真实控制服务、模拟模型和浏览器事件。未推送或使用外部凭据。

1.32.0 完成全量 Go 与竞态、三轮专项、两轮回环、89 项运维测试、545 次快照校验、Linux 两架构启动和 Edge 回归。参见[角色预算与部署验证](docs/testing.md#角色预算与部署验证)。远端仍缺少主分支写入授权，未运行此版本的 GitHub CI。

1.33.0 通过全量 Go 与竞态、三轮专项、两轮回环、94 项维护测试、545 次离线 CLI 检查、Edge 和 Linux 两架构启动。AMD64 Docker 验证同路径令牌替换和升级回滚，详见[部署与调度实测范围](docs/testing.md#执行历史派发与凭据轮换)。不包含远端 CI。

1.34.0 的[实测证据](docs/testing.md#任务发现与自动扫描)包括全量 Go 与竞态、三轮专项、两轮回环、94 项维护、545 次离线命令校验、实际 Edge、Linux 两架构启动及 AMD64 离线 Compose。远端仓库主分支未获本轮推送授权，未验证此版本的远端 CI。

1.35.0 通过全量 Go、vet、竞态、三轮专项、两轮回环、99 项维护测试、597 次离线 CLI 检查、Edge 和 Linux 两架构启动。AMD64 离线容器完成[提交重放与镜像兼容检查](docs/testing.md#选择入队与镜像兼容)。尚未同步远端 CI 或连接真实付费服务。

1.36.0 的[费用分析与容器验收](docs/testing.md#费用分析与容器验收)覆盖估算样本、权限、桌面和手机页面、回环模拟及两架构 Linux。真实第三方权限与实际费用未核验。[1.36.0 发布提交](https://github.com/destoryD/forgepilot/commit/4b108991ad8c10b5091138091a39357fdea8b711) 已补传此前本地提交。[远端 CI](https://github.com/destoryD/forgepilot/actions/runs/52680646981) 的浏览器、Ubuntu 竞态与沙箱、Windows 回归通过。[Compose](https://github.com/destoryD/forgepilot/actions/runs/52680646952) 的格式 5、6、8、9 升级及综合测试全部通过。

1.37.0 在断网 AMD64、ARM64 Linux 上完成 [1.36 到 1.37 的预构建升级](docs/testing.md#预构建与独立重审)。AMD64 另实测容器返修和独立审查重试。桌面及手机、命令行、回环、重启和路径授权均有独立测试。[发布提交](https://github.com/destoryD/forgepilot/commit/e20f29043faf2892183bf4185c89ff0d0de5b350) 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/52681693472) 三项和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52681693447) 五项全部通过。

1.38.0 完成[万条摘要、旧快照和折叠导航验收](docs/testing.md#摘要与侧栏)。[发布提交](https://github.com/destoryD/forgepilot/commit/0d1255c05fa9f2eee240e340661ae4968597ffaf) 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/52685107605) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52685107653) 共八项全部通过。

1.39.0 增加[目标进度和计量验证](docs/testing.md#目标进度与计量)，覆盖真实演示 API、桌面及手机操作、三类本地模拟模型协议、核账后重试、重启和容器运行。未使用真实计费服务。[发布提交](https://github.com/destoryD/forgepilot/commit/94ee02b4f0a38d9f2513f2ead5245d2b6cf85f81) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52688002589) 与 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52688002580) 共 8 项报告失败，均无运行器名和执行步骤。单独重跑 dashboard 仍未开始。[第二次运行](https://github.com/destoryD/forgepilot/actions/runs/52688002589/attempts/2)仍有一条计费或消费限额提示。

1.40.0 完成[首次部署与诊断验证](docs/testing.md#首次部署与诊断)，覆盖模式切换、未启动容器、真实端口冲突与保留卷重新启动。[发布提交](https://github.com/destoryD/forgepilot/commit/f4737451e57b01a589a5e1272684ee8f8d8aaddc) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52690820423) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52690820516) 共 8 项失败。均无运行器和执行步骤，检查标题与摘要为空，首次运行的八条注释均提示计费或消费限额。

1.41.0 完成[返修策略验证](docs/testing.md#失败检查缺少诊断)，覆盖真实本地 HTTP、回环模拟的 GitHub API、旧格式还原、两种 Linux 架构和生成前的策略变化。[发布提交](https://github.com/destoryD/forgepilot/commit/313c1aca07e91727ded4b10d0e02242584295f5f) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52694845897) 与 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52694845913) 共 8 项在分配运行器前失败，均为 0 个执行步骤。

1.42.0 完成[并发发布与审批](docs/testing.md#并发发布与审批)验证，覆盖最后一个 PR 名额、跨日、重启、审批与串并行编辑。[发布提交](https://github.com/destoryD/forgepilot/commit/8d0437606c06d588d041218d85149ae1b8d6808c) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52700262811) 与 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52700262876) 的 8 项作业全部失败，运行器编号和执行步骤数均为零。

1.43.0 完成[限流恢复验证](docs/testing.md#限流恢复验证)，覆盖并发、重启、临时写入故障、下载重定向、管理员权限与浏览器到期提示。[发布提交](https://github.com/destoryD/forgepilot/commit/58980685684f48f42e4dd4248e3f0e0bae64deab) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52703942490) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52703942481) 共 8 项均无运行器及执行步骤，结果为失败。

1.44.0 完成[派发诊断验证](docs/testing.md#派发诊断验证)，覆盖实际领取与预算、角色权限、预留释放、手动刷新、执行器恢复、重启与大队列。[发布提交](https://github.com/destoryD/forgepilot/commit/25dbb39924538c9ac995b1d64c105bf6be809aa2) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52710106421) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52710106531) 共 8 项均在分配运行器前失败，没有执行步骤。每项的注释均提示计费或消费限额。

1.45.0 完成[单次重审限流验证](docs/testing.md#单次重审限流验证)，覆盖额度用尽、分支与下载限流、重新授权、零费用历史、容量竞争、委派权限和重启。[发布提交](https://github.com/destoryD/forgepilot/commit/763549cf58dc1e633a997c116bf5072ef47061f3) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52711394232) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52711394263) 共 8 项失败，均无运行器和执行步骤。

1.46.0 的[模型错误与部署卷核验](docs/testing.md#模型错误与部署卷核验)覆盖三种模型协议、独立审查、停发与计量、运行和停机状态下的卷错配，以及旧回退记录。[发布提交](https://github.com/destoryD/forgepilot/commit/b446e4f6ab095f64ee27b889504d8c28f51f94a4) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52717240177) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52717240163) 共 8 项均失败，未分配运行器，执行步骤为零。

1.47.0 的[排队任务执行计划验证](docs/testing.md#排队任务执行计划验证)核对初次领取、返修、预留、单次重审与备用费用、权限和浏览器行为。[发布提交](https://github.com/destoryD/forgepilot/commit/0eba372e98c13a8211fddcfbf7852e78a3df2a64) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52721657654) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52721657678) 共 8 项均未分配运行器，执行步骤为零，均失败。

1.48.0 的[任务详情页验证](docs/testing.md#任务详情页验证)覆盖浏览器导航、会话重新验证、审批历史、手动复制、任务缺失、委派权限和令牌撤销。[发布提交](https://github.com/destoryD/forgepilot/commit/14b9d658e552a222588aaa14a61507b8d7aa5f9b) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52724779917) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52724779878) 共 8 项均失败，未分配运行器，无执行步骤。

1.49.0 的[待结算调用验证](docs/testing.md#待结算调用验证)覆盖并行结算、备用模型、费用精度、身份变化、重启、单任务接口和浏览器。[发布提交](https://github.com/destoryD/forgepilot/commit/a06d5de2e499228a017a30ce8381e9c295032136) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52732802157) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52732802072) 共 8 项均失败，未分配运行器，无执行步骤。

1.50.0 的[独立审查决定验证](docs/testing.md#独立审查决定验证)覆盖正常退回、故障、备用、用量、权限、恢复与降级保护。[发布提交](https://github.com/destoryD/forgepilot/commit/a3ac369795ebb1fc17b5962f78483b59f5c5f55a) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52741010663) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52741010476) 共 8 个作业失败，均未分配运行器，执行步骤为零。

1.51.0 的[停机结算验证](docs/testing.md#停机结算验证)覆盖优雅停机、重复失败、原补丁、旧授权失效和一次性 Docker 预检。[发布提交](https://github.com/destoryD/forgepilot/commit/9e812279fac9779bf7ff5a524092e4bd3f9ae2f8) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52744356501) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52744356337) 共 8 项均失败，未分配运行器，执行步骤为零。

1.52.0 的[任务输入和上下文验证](docs/testing.md#任务输入和上下文验证)覆盖多字节描述、人工退回、按角色预检、真实 HTTP 请求体和排队提示。[发布提交](https://github.com/destoryD/forgepilot/commit/79b2a41b153ee1178e13e10b343078ef0d010695) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52747507795) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52747507763) 共 8 项均失败，未分配运行器，执行步骤为零。

1.53.0 的[知识库返修记录验证](docs/testing.md#知识库返修记录验证)覆盖独立审查结论、原始失败类别、历史保护、重复轮次、关键词、分页和权限。[发布提交](https://github.com/destoryD/forgepilot/commit/81aa84d3902c34a5a9dd05c10459264a5d05483f) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52758888755) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52758888666) 共 8 项均失败，未分配运行器，执行步骤为零。

1.54.0 的[重审预算验证](docs/testing.md#重审预算验证)覆盖模型路由、原补丁复用、固定日限、临时余额、旧授权处理与只读试算。[执行器启动验证](docs/testing.md#执行器启动验证)覆盖超时、取消、权限与镜像故障。[发布提交](https://github.com/destoryD/forgepilot/commit/08241e5f32d99369b2170deebbe587cbaf77f74e) 已核对远端分支。[CI](https://github.com/destoryD/forgepilot/actions/runs/52786408532) 和 [Compose](https://github.com/destoryD/forgepilot/actions/runs/52786408893) 首次运行合计 8 项均在分配运行器前失败，没有执行任何步骤。[dashboard 的作业注释](https://github.com/destoryD/forgepilot/actions/runs/52786408532/job/163388185474) 指向账户付款或消费限额。复核两份首次运行的公开摘要后，确认其他七项也有相同提示。[Compose 的第二次运行](https://github.com/destoryD/forgepilot/actions/runs/52786408893/attempts/2) 已通过全部五项，CI 的三个作业尚无成功记录。

1.55.0 的[离线回退验证](docs/testing.md#离线回退验证)覆盖镜像选择、原卷、回退清单、未确认的切换、预检、重载和两个程序的版本核对。两种架构均已完成回退、重载和移除容器后重启。第一轮虚拟机达到 40 分钟总时限，AMD64 停在重新升级，ARM64 停在新卷还原。延长本地虚拟机总时限后，两套环境均通过显式再次升级、还原核对、重启和新卷还原。

1.56.0 的[配置指纹验证](docs/testing.md#配置指纹验证)覆盖旧版兼容、移除仓库、配置重载、旧覆盖清理和回退配置核对。

1.57.0 的[规划建议验证](docs/testing.md#规划建议验证)覆盖不均等的角色输出、并行批次、末尾条件、16 KiB 边界与中断后的费用。

1.58.0 的[扫描范围验证](docs/testing.md#扫描范围验证)覆盖直接扫描、确认期间范围变化、权限、失效目标、显式重选、单项草稿和批量任务。

1.59.0 的[设置影响验证](docs/testing.md#设置影响验证)核对单次重审授权、临时冷却和再次授权，覆盖三种操作、写入冲突、失败恢复与权限。

1.60.0 的[执行设置验证](docs/testing.md#执行设置验证)核对任务领取与版本变更、权限、历史清理、重启、旧卷与旧程序的回退保护。

1.61.0 的[执行设置差异验证](docs/testing.md#执行设置差异验证)核对已有版本、回滚后一致、访问限制、字段映射和移动端展示。

1.62.0 的[路由等额验证](docs/testing.md#路由等额验证)覆盖预估、回退、费用结算、历史批量回执、并行预留和升降级时的重审授权。

1.63.0 的[首装和升级验证](docs/testing.md#首装和升级验证)覆盖首次生成环境文件、指定项目名、动态端口、离线部署和源码构建后的容器校验。

1.64.0 的[任务列表往返验证](docs/testing.md#任务列表往返验证)检查仓库、搜索词、页码、焦点、复制任务和查看日志后的扫描范围。

1.65.0 的[名额用尽后的规划草稿](docs/testing.md#名额用尽后的规划草稿)覆盖用完任务名额、重启、重复找回和恢复正常编辑。

1.66.0 的[定时扫描合并预告](docs/testing.md#定时扫描合并预告)核对不同执行频率、上限继承、实际新增数、访问权限、浏览器交互和停用变化。

1.67.0 的[回退启动前核对](docs/testing.md#回退启动前核对)覆盖终端残留项目名、停机数据变化、检查前后容器切换和证据保留。

1.68.0 的[停用角色与重审审批](docs/testing.md#停用角色与重审审批)覆盖主模型变更、启用校验、导入导出以及首轮、返修、重审的发布提示。

1.69.0 的[写入中断验证](docs/testing.md#写入中断验证)核对保存报错后的任务与设置、启动拦截、备份读写和设置草稿。

1.70.0 的[迁移备份验证](docs/testing.md#迁移备份验证)覆盖写入失败、原名冲突、重试和 Linux 临时卷升级。

1.71.0 的[已计量的模型错误](docs/testing.md#已计量的模型错误)覆盖模型协议、错误状态、失败请求的实际用量、重启后停止自动发送及正常拒绝。

1.72.0 的[试算角色额度](docs/testing.md#试算角色额度)覆盖路由、备用模型、阶段条件、自定义角色排序、UTC 换日、在途预留与重审。

1.73.0 的[记账日回拨](docs/testing.md#记账日回拨)覆盖 PR、任务、扫描、指标、角色费用与中断恢复。

1.74.0 的[跨日核对发布回执](docs/testing.md#跨日核对发布回执)覆盖名额已满、并发抢占、冲突重试和记录不全。

1.75.0 的[试算可用额度](docs/testing.md#试算可用额度)核对在途任务、草稿、预留精度、角色限制、时钟回拨和重新试算。

1.76.0 的[部署环境文件检查](docs/testing.md#部署环境文件检查)覆盖首次演示启动、终端切换、外部文件、项目名冲突与离线校验。

1.77.0 的[批量任务回执核对](docs/testing.md#批量任务回执核对)覆盖响应丢失、仓库停用或恢复、撤销权限、重启与提交冲突。

1.78.0 的[审查意见与返修](docs/testing.md#审查意见与返修)检查多角色输入、费用结算、快照错误、预检、重启和旧镜像兼容性。

1.79.0 的[跨日部署和预算验证](docs/testing.md#跨日部署和预算验证)区分账本归零、历史任务、PR 预留与重审设置。

1.80.0 的[角色草稿编辑](docs/testing.md#角色草稿编辑)检查复制、模板、未启用字段、导出及放弃草稿。

1.81.0 的[首次升级中断验证](docs/testing.md#首次升级中断验证)覆盖启动失败、等待超时、中断重试、旧镜像回退与跨格式恢复。

1.82.0 的[发布登记前中断](docs/testing.md#发布登记前中断)覆盖复核最后一组、工作中断、突然退出、设置版本变化和有登记的发布恢复。

1.83.0 的[执行路线编辑](docs/testing.md#执行路线编辑)覆盖键盘操作、条件分支、并行依赖、角色排序及重审预览。

1.84.0 的[审查并发与反馈恢复](docs/testing.md#审查并发与反馈恢复)覆盖已发布 PR、重启、归档、手动重试与带停止原因的镜像回退保护。

1.85.0 的[云端 SDK 接入验证](docs/testing.md#云端-sdk-接入验证)使用实际 SDK 和本机模拟上游，核对目录、审查、缓存费用、请求次数、失败隔离和移动布局。

1.86.0 的[网关预检与计费](docs/testing.md#网关预检与计费)验证别名、未替换的模型名、令牌文件、原始用量、重复字段和明确停止场景。

1.87.0 的[固定别名验收](docs/testing.md#固定别名验收)覆盖部署变化、旧绑定拦截、预检失败、重审、用量结算、重启与主备目录选择。读取目录期间 PR 已合并、结算后中断和旧版本拒绝新快照均有独立回归。

1.88.0 的[规划回执验收](docs/testing.md#规划拒绝回执验收)覆盖明确拒绝、模糊响应、预算释放、重启、历史权限和旧镜像拒绝。提交模板可用 `sh scripts/test-commit-message.sh` 验证。

1.88.0 的[镜像试构建](https://github.com/destoryD/forgepilot/actions/runs/53086799906)在 Linux AMD64 与 QEMU ARM64 核对控制面、执行器版本及 SDK 模块加载，发布任务跳过。GHCR 写入与匿名拉取留待[正式发版](docs/deployment.md#发布-docker-镜像)核验。

1.89.0 的[审查网关拒绝与报价验收](docs/testing.md#审查网关拒绝与单次重审报价)核对 SDK 回执、计费、候选恢复、重复授权、重审角色与权限边界。

1.90.0 的[审查输入验收](docs/testing.md#审查输入上限与补丁恢复)核对转义、裁剪、角色指令、确认、复测与旧候选。使用 1.89 和 1.90 控制面的 `-check-state live` 交叉检查。两版都接受旧候选，仅新版接受新增字节数的候选，两版都拒绝字节数与摘要不一致的样本。

1.91.0 的[镜像配对验收](docs/testing.md#发布镜像与配对验收)包含 9 项离线发版测试与 213 项维护测试。断网 Linux AMD64 上用真实 Docker 复核正常配对、无标签兼容和四种误配。正式版上传和外部拉取需在正式发布后核验。

[1.91.0 双架构构建](https://github.com/destoryD/forgepilot/actions/runs/53095547436)已在两种架构逐项核对控制面、执行器、网关和安装配对。此次推送跳过发布任务。

1.92.0 的[中断结算验收](docs/testing.md#错误响应中断与计费)核对普通模型、网关协议、任务和目标规划。另复查 `TestAccountingDay`、`TestPublicationQuotaCreateReceipt`、`TestReviewSeatTimeout` 和 `TestReviewRetryPhase` 系列的恢复边界。

1.93.0 的[部署向导验收](docs/testing.md#ghcr-部署向导)覆盖正式版输入、复制与降级、返回重验和手机布局。离线命令替身复查九种结果。部署回归见 `test-deploy.sh` 的 `reject_project`、`reject_override` 与 `test-maintenance.py` 的 `test_source_upgrade_rechecks_prepared_services_before_start`、`test_rollback_rechecks_prepared_services_before_start`、`test_first_prebuilt_upgrade_timeout_keeps_original_rollback_even_on_retry`、`test_first_upgrade_interrupted_after_migration_keeps_exact_legacy_restore`。文件持久化复查 `TestStateCommit` 与 `TestLegacyBackup` 系列。

1.94.0 的[发布登记前中断](docs/testing.md#发布登记前中断)核对手动重试时的角色、原反馈、费用与目标 PR。三轮专项和 213 项维护测试覆盖重启与镜像回退检查。另复查 `TestParallelReviewFeedback`、`TestInterruptedRejectedReview`、`TestRouteCapPrecision`、`TestCallRecoveryUTCDayRollover`、`TestWorkflowRoleBudgetUTCHolds` 和 `test-workflow-role-budget.cjs`。跨日使用可控时间和过期的浏览器快照，不依赖实际午夜。

1.95.0 的[任务列表往返](docs/testing.md#任务列表往返验证)在桌面与 320 像素手机检查失效筛选提示、焦点、速览复制和原列表。另用[名额用尽后的规划草稿](docs/testing.md#名额用尽后的规划草稿)验证真实队列名额耗尽和重启后的只读查找。

1.96.0 的[发版镜像验收](docs/testing.md#发版镜像验收)检查多架构索引、完整归档、提交和版本一致性。另复核[1.95.0 全新 Linux 安装](docs/testing.md#ghcr-部署向导)，使用本地导入镜像，不涉及真实发布。

1.97.0 用 15 项[发版测试](docs/testing.md#发版镜像验收)核对预览与正式标签隔离。对照 [1.96 双架构构建](https://github.com/destoryD/forgepilot/actions/runs/53103754217)和[停机检查失败记录](https://github.com/destoryD/forgepilot/actions/runs/53103754209)，补充下一次探测的验收。Edge 在桌面与 320 像素下验证[角色暂存](docs/testing.md#角色草稿编辑)，全量 Go 测试、竞态检测与 Linux 双架构离线启动通过。

1.97.0 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53105398584)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53105398675) 和[镜像发布](https://github.com/destoryD/forgepilot/actions/runs/53105398740)均通过。三份预览镜像经 Actions 上传和回拉后，在独立环境[匿名读取两种架构并核对各层](docs/testing.md#ghcr-部署向导)。

1.98.0 在 Edge 桌面及 320 像素下验证预览标签、命令复制、切换来源、非法输入清空与导出内容。用 1.97.0 实际预览镜像在隔离 Linux 主机验证配对和启动。

1.99.0 用模拟仓库及模型执行 Issue、手动任务、返修与重启后单次重审。在 Edge 桌面和 320 像素下检查角色卡片、依赖、导入导出及试算，保存后重新加载核对。另用 1.97 和 1.98 的真实 GHCR 预览镜像完成 [Compose 升级与回滚](docs/testing.md#ghcr-部署向导)。

1.99.0 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53112538347)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53112538321) 和 [镜像发布](https://github.com/destoryD/forgepilot/actions/runs/53112538341) 均通过。三个 `1.99.0-preview-e00a43f1bd32` 镜像的匿名双架构索引摘要与上传作业的 Docker 回拉记录一致。未写入 `latest`。

1.99.1 核对预算原文、历史版本、重启与回滚，运行 221 项维护测试。Edge 桌面与 320 像素检查错误定位、原文保留、向导及角色预算，补充[输入验收步骤](docs/testing.md#预算设置差异与目标输入)。

1.99.1 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53114338902)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53114338955) 和 [镜像上传](https://github.com/destoryD/forgepilot/actions/runs/53114338808) 通过。匿名核对三个 `1.99.1-preview-267dee5ed02a` 索引与双架构清单，三项均与 Docker 回拉摘要一致。

1.100.0 的[长期目标查询与刷新](docs/testing.md#长期目标查询与刷新)覆盖账号与仓库范围、过期请求、保存后刷新失败、全量读取与条件请求、桌面和 320 像素筛选、翻页及名额恢复。

1.100.0 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53116359756)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53116359721) 和 [镜像上传](https://github.com/destoryD/forgepilot/actions/runs/53116359707/job/164484055756) 通过。核对三个 `1.100.0-preview-fcc590e747f3` 索引、两个架构的镜像配置及各层。用实际预览镜像在无外网 Linux AMD64 虚拟机完成 1.99.1 新装、备份、升级到 1.100.0 和回退，核对长期目标依赖、角色来源、额度、原有任务、健康状态与升级后的条件读取。ARM64 仅做组件验证。

1.100.1 的[定时扫描每日名额](docs/testing.md#定时扫描每日名额)覆盖合并、名额竞争、掉电、恢复及桌面与窄屏。另复查角色继承、路线编辑、重审审批和批次找回。浏览器中工作流的仓库余额、时钟偏移和批量提交后的授权变化使用模拟响应，Go 测试单独覆盖实际判断。

1.100.1 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53119589380)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53119589295) 和 [GitHub Packages 上传](https://github.com/destoryD/forgepilot/actions/runs/53119589389/job/164493435063) 均通过。三个 `1.100.1-preview-f934153d8d29` 包的双架构索引可匿名读取，摘要与 Docker 回拉一致。

1.100.2 用 6 份临时配置核对命令行预检，显式空仓库、空来源、空服务商和下溢单价被拒绝，默认服务商空串及省略服务商均可通过。另运行 225 项维护测试，在 Edge 桌面和 320 像素核对[模型价格与路由校验](docs/testing.md#预算设置差异与目标输入)。

1.100.2 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53122002006)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53122002011) 和 [镜像上传](https://github.com/destoryD/forgepilot/actions/runs/53122002017/job/164500814146) 均通过。匿名核对三个组件的 `1.100.2-preview-c81318d6a2f5` 标签、双架构与摘要，未生成 `latest`。

1.101.0 完成[服务商绑定和轮换](docs/testing.md#服务商绑定和轮换)本地验证。Go 全量、竞态、vet、示例配置和 Edge 全流程通过。无网卡 Linux 虚拟机中 AMD64、ARM64 均验证控制面启动、演示任务、状态锁和重启恢复。真实密钥和付费调用未验证。

1.101.0 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53123603615)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53123603618) 和 [镜像上传](https://github.com/destoryD/forgepilot/actions/runs/53123603621/job/164505934415) 均通过。匿名核对三个组件的 `1.101.0-preview-2f6c2cbe0fb1` 标签、双架构及索引摘要，未生成 `latest`。

1.101.1 完成[审查结论和人工退回](docs/testing.md#审查结论和人工退回)两轮专项、Go 全量、竞态、vet、示例、报表、225 项维护测试、27 项网关测试、三种 SDK 各两种别名的回环联调、Edge 全流程与 Linux 双架构启动恢复测试。外部 PR 和真实账单仍未验证。

1.101.1 的 [CI](https://github.com/destoryD/forgepilot/actions/runs/53125315378)、[Compose](https://github.com/destoryD/forgepilot/actions/runs/53125315422) 和 [镜像上传](https://github.com/destoryD/forgepilot/actions/runs/53125315421/job/164511112724) 均通过。已核对三个组件的 `1.101.1-preview-834744f2dbc4` 标签、公开索引和双架构，未更新 `latest`。

### 历史运行注释核对

上方各版本的 CI 与 Compose 链接对应原提交。对 1.39.0 至 1.54.0 的 16 个版本逐一复核，32 次首次运行中，每版 CI 的 3 个作业和 Compose 的 5 个作业都未获分配运行器。公开摘要的 128 条注释均提示账户计费或消费限额问题，未指明具体是哪一种。每个作业均无执行步骤，不能据此判断代码是否通过测试。

两次重试分别为 [1.39.0 CI](https://github.com/destoryD/forgepilot/actions/runs/52688002589/attempts/2) 和 [1.54.0 Compose](https://github.com/destoryD/forgepilot/actions/runs/52786408893/attempts/2)。前者仅 dashboard 有同类注释，未见作业执行步骤。后者的五个作业均已实际运行并通过。后续版本的绿色结果不替代这些原提交的验证。

## 功能矩阵

“已有”仅指所列边界。部分表示仍有明确功能缺口。横线为不适用。

| 模块 | 使用场景 | 实现 | 前端 | 后端 | 持久化 | API | 测试 | 缺口 | 优先级 | 验收标准 | 证据 |
|---|---|---|---|---|---|---|---|---|---|---|---|
| 人工退回修订补丁 | 已有 PR 的修改意见进入返修 | 本地及 CI 已验 | 计数、超限、修正、提交 | 合并最新信号与人工原文 | 格式 10 保留反馈 | decide、任务重试 | HTTP、重启、Edge | 早期截断的文字无法恢复 | P0 | 引用冲突不丢验收要求，上下文不足不计费，未通过时目标依赖不释放 | TestApprovalFeedbackExistingPR、TestApprovalFeedbackHTTP、test-overlap-volume.cjs |
| 审查结论有效性 | 防止跳过首轮审查 | 本地及 CI 已验 | 任务失败和调用历史 | 直连及 SDK 校验、核账、暂停 | 复用格式 10 临时停止标记 | 任务详情、重试 | Go、SDK 回环、并行和重启 | 厂商真实用量待验 | P0 | 缺少有效结论不自动派发，重启后手工重试保留原轮次，真实拒绝正常处理 | TestInvalidReviewPreservesPhase、TestInvalidReviewCrashAfterSettlement、TestSDKGatewayLoopback |
| 服务商条件与密钥切换 | 查找会执行的主备角色 | 本地及 CI 已验 | 条件筛选、失效提示 | 轮换和绑定分别核对 | 配置入卷，检查仅在内存 | providers、providers/check | Go、竞态、Edge | 复用 ID 的历史费用无法按地址拆分 | P1 | 首选换回原编号和并发晚到均不恢复旧命中，不公开仓库名 | TestProviderCatalogReturningKey、TestProviderBindingConditions、test-provider-conditions.cjs |
| 模型价格与路由条件 | 导入多服务商的角色和选择规则 | 本地及 CI 已验 | 主备单价、导入、向导、错误定位 | 检查原始数字与显式空值 | 格式 10 当前和历史设置 | config/validate、settings、workflows/preview | Go、HTTP、维护、Edge | 已丢失的原始价格和选择条件无法重建 | P0 | 不误继承，不扩大范围，保留合法零值和默认服务商 | TestBudgetJSON、test-role-budget-input.cjs、test-review-budget.cjs、test-maintenance.py |
| 定时扫描每日名额 | 剩余任务数少于扫描候选数 | 本地已验 | 显示 UTC 记账日与全局余量 | 领取后核对名额，入队时复查 | 沿用格式 10 与整组分钟记录 | GET schedules | Go、HTTP、Edge、真实分钟与重启 | 历史零新增不能区分跳过和无候选 | P0 | 满额不读仓库或打断预览，最后一项入队不误报，真实错误可见 | TestScheduleDailyAdmission、TestScheduleDailyConcurrentAdmission、test-goal-quota-volume.cjs |
| 长期目标检索 | 在多个仓库中找出受阻里程碑 | 本地已验 | 关键词、进度、仓库、分页和按需展开 | 按授权读取摘要，当前目标返回完整步骤 | 复用格式 10，按顺序重建步骤索引 | GET goals、view=summary、focus | Go、HTTP、竞态、Edge、基准 | 切换目标仍会下载全部可见标题 | P1 | 无匹配不泄露旧详情，仓库移除不扩大选择，迟到结果不覆盖新目标 | TestGoalSummaryProjection、TestGoalSummaryHTTP、test-goal-filters.cjs、test-goal-summary.cjs |
| 目标队列 | 按里程碑调整执行顺序 | 本地已验 | 勾选、核对、发布提示、失败恢复 | 锁内校验权限和队列版本 | 状态、顺序、日志和审计一起写入 | POST goals/queue | Go、Edge、维护脚本、旧版对照 | 旧版拒绝含新审计的卷 | P1 | 过期整批拒绝，优先不跳过依赖，重启保持队列 | [验收](docs/testing.md#目标排队步骤验收) |
| 目标刷新与提交 | 在等待审批或网络恢复时跟踪进度 | 本地已验 | 条件轮询、草稿与提交保护 | 先核对身份和记账日再验证标识 | 沿用格式 10 | 目标接口、ETag | 身份变化、重启、跨日和模拟响应 | 其他任务变化可能使标识失效 | P0 | 旧响应不能解锁新提交，找回草稿后读取真实额度 | TestGoalView、test-goal-recovery.cjs、test-goal-stale.cjs |
| 预算数字校验 | 极小预算不得变为无上限 | 本地已验 | 角色、向导、文件导入 | 按字段检查原始数值 | 部署及格式 10 当前和历史设置 | 配置校验、设置、试算 | Go、HTTP、Edge、维护 | 旧版已保存为 0 的原值无法获知 | P0 | 拒绝下溢或空值，真正的 0 遵守各层规则 | TestBudgetJSON、test-role-budget-input.cjs、test-maintenance.py |
| 长期目标手动输入 | 多语言任务和里程碑说明 | 本地已验 | 五个字段计数、定位和纠错 | 沿用码点长度校验 | 成功创建时保存 | POST /api/goals | Edge 与临时演示服务 | 组合字形可含多个码点 | P0 | 粘贴不丢字，修正后依赖保留 | test-goal-unicode.cjs |
| 目标基准分支 | 防止旧草稿提交到已变更的分支 | 本地已验 | 分支展示、核对、切换确认 | 创建时按配置精确匹配 | 沿用目标 ID 和 base | GET、POST goals | Go、HTTP、Edge、重启 | 旧客户端省略字段仍用当前分支 | P0 | 冲突不入队、不消耗配额，手工任务、依赖和优先级保留 | [分支验收](docs/testing.md#目标基准分支) |
| 子角色来源条件 | 只对部分任务增加分析或复审 | 隔离验证通过 | 角色卡、执行路线与试算 | 按原来源领取和计费 | 设置与历史，格式 10 | 设置和工作流试算 | 模拟模型、Edge、离线预检 | 旧程序可能漏读历史条件 | P1 | 非匹配角色不调用、不占预算，前置范围不足拒绝保存 | TestSpecialistSources、test-specialist-sources.cjs、test-maintenance.py |
| 发版归档核对 | 确认发布包与受测镜像一致 | 预览已验 | Actions 运行摘要 | 发布前整组核对，复制后复读远端 | 单次构建的独立作业输出 | Actions、Skopeo | 离线脚本与实际 GHCR 回拉 | 跨组件写入非原子 | P0 | 文件、摘要或提交不符时不写入标签 | test-release-images.py、release-images.yml |
| GHCR 部署向导 | 为新 Linux 实仓生成安装命令 | 本地已验 | 选正式或预览标签、复制命令、提示升级 | 沿用预构建预检 | 仅当前向导 | 无新增 | Edge、离线命令、真实预览镜像 | 首次正式发布待验，标签写入非原子 | P1 | 拦截无效版本、已有标签或查询失败，保留原配置 | test-setup-draft.cjs、[测试步骤](docs/testing.md#ghcr-部署向导) |
| 发版镜像配对 | 服务器导入或拉取正式或预览镜像 | 本地已验 | 运维命令与发版工作流 | 按镜像 ID 比对组件、来源、版本、提交 | OCI 镜像标签，不改数据卷 | Docker CLI | 离线构建命令、预检与回退 | 旧标签无法识别组件对调，同一错误版本仍需人工核对摘要 | P0 | 混版时不启动候选、不停服、不覆盖回退记录 | test-release-images.py、test_prebuilt_mixed_release_stops_before_doctors_tags_or_downtime、test_prebuilt_release_check_follows_rollback_pins_but_checks_staged_upgrade |
| 执行器启动 | Docker 响应缓慢时仍要检查完毕再监听，失败可排查 | 本地已验 | 沿用执行器状态页面 | Compose 直接查询引擎，启动检查超时最多复查一次 | 仅服务日志 | 日常就绪检查保持单次 | Linux 进程、Unix 套接字、日志 | 旧版没有错误分类 | P0 | 未就绪时不监听，不重叠执行，不记录底层输出 | TestServeStartupLinux、TestRunnerFailureLog、TestCheckEngineDocker |
| 规划拒绝与费用 | 规划失败后确认是否调用模型、能否重试 | 本地已验 | 原因、费用和恢复提示 | 明确拒绝释放预留 | Schema 10 幂等回执及目标兼容性校验 | 管理员规划历史 | Go、HTTP、Edge、维护脚本 | 云端实账待授权验证 | P0 | 仅明确未执行且零用量才显示免计费，重放不再派发 | TestGoalPlanSDKReceiptsHTTP、TestPlanRejectionsCLI、test-goal-plan-history.cjs |
| 固定云端 Agent | 防止同一别名改绑后沿用旧价格和授权 | 验收中 | 主备目录、向导、路由、切换取消与核价提示 | 预检当前任务使用的主用绑定，网关派发前复核 | 使用完整模型标识，已有版本、报价与费用记录保留 | GET /models、POST /runs、离线解析 | Go、Python、Edge、回环模拟 | 无法感知厂商对同一型号的内部更新、账户或定价变化 | P0 | 旧部署不得执行，重启不重放，明确的拒绝结算零费用 | TestAgentSDKBindingDispatch、TestGoalPlanningSDKBindingRejection、TestAgentSDKBindingRecovery、TestAgentSDKReceiptKeepsReviewPhase、test-maintenance.py、test-agent-sdk.cjs |
| SDK 预检与回执核对 | 接入前检查部署，接入后核实每次用量 | 验收中 | 复用目录与费用查看 | SDK 原始计数及终态校验 | 复用调用记录与核账流程 | 本地预检，沿用 /runs | 离线运行三个 SDK、模拟上游回环 | 云厂商实账待验，网关侧别名变更须人工协调 | P0 | 缺少映射可发现，用量矛盾不重发，明确失败保留用量 | GatewayConfigTests、ProviderTests、TestSDKGatewayLoopback |
| 云端 Agent SDK | 不同角色接入不同的云端 Agent | 验收中 | 实仓接入向导、主备别名目录、模型路由 | Go 协议客户端与可选 Python 网关 | 沿用现有服务商、角色、调用和账本 | 网关目录与单次执行 | Go、Edge、Python、回环集成 | 未使用真实云凭据，暂不支持异步会话和远程工具 | P1 | 选择别名并完成审查，未知结果不重发、费用可追溯 | TestAgentSDK、gateway/loopback.py、test-agent-sdk.cjs |
| 审查并发与反馈恢复 | 同批审查等待模型或角色名额超时 | 本地已验 | 工作流和重审说明 | 区分等待超时、暂时故障与拒绝 | 格式 10 可选停止原因 | 原重试和重审接口 | Go、Edge、维护与命令行 | 旧版已覆盖的反馈无法恢复 | P0 | 保留原审查分支和指令，未经确认不重复付费 | TestReviewSeatTimeout、TestReviewRetryPhase、test-review-retry.cjs |
| 执行路线编辑 | 核对首轮、返修和重审分别由谁执行 | 本地已验 | 设置与向导共用角色卡片 | 沿用角色调度与复测逻辑 | 只保存角色配置 | 沿用设置检查与保存接口 | Edge、Go | 预览不能预测实时可用名额 | P1 | 切换预览不写入，点选后展开实际角色并能返回 | test-route-editor.cjs、test-ui.cjs |
| 发布登记前中断 | 复核通过后停服或进程退出 | 本地已验 | 执行记录与重试计划 | 重启核对派发设置，保留首轮或返修条件 | 沿用调用和发布登记，历史清理后仍可判断 | 原任务和批量重试 | Go、Edge、CLI、Python | 回执无法重建未保存的补丁 | P0 | 无登记不自动重发，手动重试保持阶段和意见，有登记只重放已审补丁 | TestUnpublishedReviewManualRetry、TestReviewSuccessSnapshot、test-review-volume.cjs、test-maintenance.py |
| 首次升级中断 | 新服务已启动但等待命令失败 | 验收中 | 命令行操作提示 | 维护脚本启动前持久化切换状态 | 原回退清单与切换记录 | 沿用维护命令 | Python、Linux Docker | 无法补建旧脚本已覆盖的回退点 | P0 | 保留原卷快照和旧镜像，未确认前不能再次升级 | test-maintenance.py、部署手册 |
| 角色草稿编辑 | 临时关闭并行和重试后复制子 Agent 或应用工作流 | 本地已验 | 角色卡和模板 | 现有配置校验 | 只保留在当前编辑页面 | 既有设置提交 | Edge、角色导出 | 放弃、刷新或整组导入会清除暂存项 | P1 | 恢复原值、独立编辑、禁用值不提交 | test-role-drafts.cjs、test-inactive-agents.cjs |
| 跨日部署和预算验证 | 防止长时间检查跨过午夜后误报 | 本地已验 | 浏览器验收 | 运行逻辑不变 | 只用一次性卷 | 现有状态及试算接口 | Python、Edge、Docker | 要求测试主机和控制器 UTC 日一致 | P0 | 同日保留原任务和计数，次日只清零日配额，历史与补丁不变 | test-prebuilt.sh、test-review-volume.cjs、test-workflow-role-budget.cjs |
| 审查意见与返修 | 多人拒绝后修复同一补丁 | 本地已验 | 原任务详情和执行记录显示停止原因 | 客户端、模型调度、启动恢复 | 格式 10 反馈、调用和历史 | 任务、离线校验 | Go、模拟模型、CLI 和维护脚本 | 超过 16 KiB 无法自动交接，原先丢失的文本不能补回 | P0 | 保留修改要求，超限不续费，无法确认完整反馈时不自动返修 | TestParallelReviewFeedback、TestInterruptedRejectedReview、TestReviewFeedbackCLI |
| 批量任务回执 | 响应丢失后仓库被停用 | 本地已验 | 看板恢复入口和仅核对原批次 | 沿用批量预览与原回执匹配 | 只读，最近 256 个成功批次 | tasks/bulk/preview | Go、浏览器 | 需要保留本页和原身份 | P1 | 同一请求找回回执，缺失时不提交，撤销权限清空原结果 | TestBulkTasksReadOnlyRecovery、test-bulk-recovery.cjs |
| 部署环境文件 | 首装、换终端与切换部署目录 | 验收中 | 命令行提示 | 首装使用生成的令牌，检查 Compose 环境 | 复用原文件和数据卷 | 不涉及 | 脚本、Compose | 不约束直接执行的 Docker 命令 | P0 | 配置来源冲突时不新建环境文件、不接触容器，明确提供的令牌不被替换 | test-deploy.sh、test-prebuilt.sh |
| 工作流试算时点 | 用草稿核对当前可用额度 | 本地已验 | 显示时点并按原轮次重算 | 仓库、全局、角色按预留判断 | 共用记账日，无写入 | workflows/preview | Go、浏览器 | 结果不保证新的调度名额 | P1 | 持有费用与派发一致，过期隐藏临时提示，保留固定限制 | TestWorkflowDailyBudget、test-workflow-role-budget.cjs |
| 跨日核对发布回执 | 创建响应丢失后读取结果 | 本地已验 | 任务详情使用统一名额判断 | 仅核实后的 create 可只读重查 | 沿用发布日志和检查点 | 任务详情与重试 | Go、模拟发布 | 远端身份冲突时仍需人工核实 | P0 | 请求只读，不再占用今日名额，写入仍受限 | TestPublicationQuotaCreateReceipt |
| 记账日回拨 | 服务器校时后保留已用额度 | 本地已验 | 用量和工作流沿用记账日 | 统一日期投影与中断恢复 | 格式 10 原字段 | allowance、metrics、试算与批量接口 | Go、模拟模型和 PR | 无法重建已丢弃的往日账本 | P0 | 回拨后不出现新的可用名额，正常换日仍重置 | TestAccountingDay、TestWorkflowDailyBudgetClock、test-workflow-role-budget.cjs |
| 工作流角色额度 | 保存草稿前了解各阶段的额度限制 | 本地已验 | 按轮次显示暂时受限的角色 | 按候选配置和当天账本判断 | 只读，不占用额度 | workflows/preview | Go、浏览器 | 派发时重新判断，试算不保证可执行 | P1 | 与实际角色和路由一致，报价与审批规则不变 | TestWorkflowRoleBudget、test-workflow-role-budget.cjs |
| 模型错误响应与中断 | 收到计量后报错、响应过长或读取失败 | 本地已验 | 调用记录与核对提示 | 停止自动换钥、限流重发与备用调用 | 复用中断结算与规划记录 | 任务、目标、费用 | Go、回环 HTTP、重启 | 完整返回且无可识别用量的普通拒绝沿用状态规则，云端账单未验 | P0 | 未确认的结果不得再次派发或用于发布，保留可识别用量 | TestChargedRejection、TestIncompleteRejection、TestLostResponseStopsPaidRetries |
| 迁移备份 | 首次升级遇到写入中断或同名文件 | 验收中 | 启动日志与运维说明 | 先同步再独占创建备份 | 原始字节与已有备份保留 | 启动时执行，接口不变 | Go、Linux | 不支持硬链接时需预留两份副本空间 | P0 | 同名异内容或异常目标拒绝迁移，同内容重试保留备份 | TestLegacyBackupPublication、TestLegacyBackupRejectsSymlink、test-linux.sh |
| 写入中断与恢复 | 保存失败后重启，或恢复中断的状态卷 | 验收中 | 设置草稿和故障诊断 | 目录同步失败后尝试恢复，遗留副本阻止启动 | 同目录暂存旧快照 | settings、readyz、维护脚本 | Go、浏览器、Python、Linux | 需管理员核对后恢复，旧版直启不识别标记 | P0 | 报错的批准不得在重启后生效，恢复保留证据 | TestStateCommit、test-settings-storage.cjs、test-maintenance.py |
| 停用角色与重审审批 | 更换主模型后保存设置并试算工作流 | 本地已验 | 向导、角色库、试算图 | 沿用实际启用路径与发布规则 | 设置历史与角色导入导出 | settings、workflows/preview | 浏览器、角色规则 | 仍需满足显式模型与服务商限制 | P1 | 继承仅约束启用角色，重审审批与流程图相符 | test-inactive-agents.cjs、test-review-budget.cjs |
| 部署项目与回退核对 | 维护多套环境及切回上一组镜像 | 验收中 | 命令行诊断 | 先创建后启动并复核 | 复用 switching、active 与升级备份 | 部署命令，HTTP 不变 | Python、Shell、Compose | 无显式项目名或插值交由 Compose | P0 | 冲突不调用 Docker，容器未核对不启动，失败后原记录可查 | test_rollback_rechecks_prepared_services_before_start、test-deploy.sh、test-prebuilt.sh |
| 定时扫描合并预告 | 解释下次扫描可新增的任务数 | 本地已验 | 定时扫描列表 | 预览与实际领取共用匹配规则 | 按需计算，不入卷 | schedules 的 next_group | Go、HTTP、Edge | 预估不保证届时必有任务或额度 | P1 | 覆盖不同频率与最小正上限，单独执行或停用不显示 | TestScheduleNextGroupMatchesAdmission、TestScheduleNextGroupHTTP、test-schedule-limits.cjs |
| 只读找回规划草稿 | 当日名额用尽时查看已保存的规划结果 | 本地已验 | 长期目标内找回与依赖列表 | 校验管理员与原输入 | 沿用规划记录 | 沿用 goals/plan/lookup | Go、HTTP、Edge | 仅可找回仍保留且范围有效的成功草稿 | P0 | 不调用模型、不扣费、不创建任务，恢复名额后能按原流程填入 | TestGoalLookupAfterTaskQuotaExhaustion、test-goal-recovery.cjs、test-goal-quota-volume.cjs |
| 规划确认防重 | 响应丢失后找回指定草稿 | 本地已验 | 原请求找回、重新授权 | 核对摘要、权限和报价 | 复用最近 64 条回执 | plan/preview、plan/replay、plan | Go、HTTP、Edge、跨版同卷 | 历史已逐出时须另核账单 | P0 | 旧确认不重复调用，相同输入的另一请求不被误取 | [回执验收](docs/testing.md#规划回执逐出与找回) |
| 任务列表往返 | 处理多页任务后继续核对同一批仓库 | 本地已验 | 详情返回、速览复制、失效提示与扫描确认 | 沿用扫描范围校验 | 仅限当前页面，不保存筛选内容 | 沿用任务和扫描接口 | 桌面、手机、浏览器历史、仓库变动 | 整页刷新后重新筛选 | P0 | 返回原列表保持筛选和有效页码，原仓库消失时要求重新选择 | test-task-scope.cjs、test-task-page.cjs |
| 首装端口与源码升级 | 重启沿用指定项目名和演示端口，源码升级只启动核对过的服务 | 验收中 | 沿用部署指引 | 部署脚本与维护工具 | 本地环境文件、原卷与回退记录 | 命令行 | Shell、Python、Compose | 其他终端导出的变量可覆盖环境文件 | P0 | 项目名与端口写入一次且可复用，容器与预检不一致时阻止启动 | test-deploy.sh、test-prebuilt.sh、test-maintenance.py |
| 路由等额判断 | 单轮上限恰好覆盖主模型和审查成本时仍可派发 | 本地已验 | 模型路由、工作流 | 首选和回退报价、并行预留、重审授权、付费前复查 | 保留原始账本和已有回执 | 任务、批量、工作流试算 | Go、Node、Edge | 模型返回的实际用量仍可能超出预留 | P0 | 相同额度不被误拦，确实超限仍阻止后续调用 | TestRouteCapPrecision、test-report-data.cjs、test-review-budget.cjs |
| 执行设置差异 | 识别领取时与当前不同的全局在线设置 | 本地已验 | 执行历史内只读展开 | 复用预览的字段比较 | 只读投影，沿用格式 10 | attempts 的 settings_comparison | Go、HTTP、Edge | 全局变更不证明本任务使用过某字段 | P1 | 只返回字段名，空数组表示与当前一致，不可核对则省略 | TestDisabledRepos、TestAttemptComparison、TestAttemptSettingsHTTP、test-attempt-volume.cjs |
| 执行设置追溯 | 管理员核对一次派发使用的配置 | 本地已验 | 执行历史、变更历史 | 按版本号和指纹精确匹配 | 格式 10 可选的版本引用 | attempts 的 settings_snapshot | Go、HTTP、Edge、CLI、维护脚本 | 旧记录不补写，历史可能已清理 | P1 | 只展示可核对的版本及状态，不返回指纹或旧配置 | TestAttemptSettings、test-attempt-volume.cjs |
| 设置变更影响 | 管理员在保存前核对会失效的单次重审 | 本地已验 | 设置、恢复与版本对比共用确认 | 按同一候选配置和授权集合核对 | 设置与任务同一次落盘 | settings/impact、settings | Go、HTTP、Edge | 已领取的任务继续使用原设置 | P0 | 授权变化须重新核对，撤销后保留补丁和费用 | TestSettingsImpact、test-review-volume.cjs |
| 扫描范围确认 | 筛选停用仓库时避免误扫其他项目 | 本地已验 | 看板、任务发现、创建与批量 | 配置锁内核对实际扫描集合 | 核对前不写卷，原格式不变 | scan 的 expected_scope | HTTP、Engine、Edge | 旧客户端不提供预期范围 | P0 | 未经用户确认的范围变化不导致读取和入队 | TestScanScopeBeforeReads、TestScanScopeHTTP、test-task-scope.cjs |
| 规划建议完整性 | 多个规划角色传递不同长度的分析 | 本地已验 | 执行计划、失败提示、费用与历史 | 逐组汇总和检查剩余上下文 | 沿用费用账本与任务状态 | 任务详情与执行计划 | 本地模型、条件、边界、重启 | 下游上下文可能小于合计建议上限 | P0 | 建议未超限则保留完整，超限不再派发 | TestGoalAdviceHandoff、TestAdviceEscapedMinimumBeforePaidPlan |
| 部署配置指纹 | 移除仓库后不被已失效的在线设置阻塞 | 本地已验 | 现有设置与暂停提示 | 离线与启动共用配置比较 | 沿用 settings.base 与格式 10 | 本地命令行 | CLI、Python、真实启动、Compose | 旧镜像无法证明会清除覆盖 | P0 | 仍生效的错误配置继续拒绝，明确失效才按新配置启动 | TestSettingsBaseCLI、TestSettingsBaseMatchesStartupAfterRepositoryRemoval、test-maintenance.py |
| 离线回退 | 升级回退后维持旧版本，明确升级才切换项目标签 | 本地已验 | 接入向导和部署维护说明 | 选择固定镜像，核对容器、卷和配置 | 外部回退选择记录，沿用格式 10 | 宿主机维护命令 | Python、Shell、Edge、Compose | 旧工具不创建选择记录，原镜像缺失须先恢复 | P0 | 重启和重载仍使用所选镜像，切换失败不覆盖恢复证据 | test-maintenance.py、test-prebuilt.sh、test-setup-draft.cjs、TestControlVersion、TestRunnerVersion |
| CI 作业精简 | 在保留日常检查的同时降低历史镜像构建次数 | 工作流已改，远端执行待验 | GitHub Actions | 浏览器、Linux、Windows 和 Compose smoke | 不改卷格式和旧卷读取 | 沿用推送和 PR 触发 | YAML 结构比对、10 段 Bash 语法、150 项维护测试 | 5 至 9 的真实旧卷演练转为手动 | P1 | 常规作业 8 减至 4，Compose 仅自动检出格式 2、3、4 | [Compose](.github/workflows/compose.yml)、[手动演练](docs/upgrade-test.md) |
| 重审预算 | 管理员规划单次复审与人工授权 | 本地已验 | 工作流、模型路由、任务重审和预算提示 | 分别定价，启动与领取复核旧授权 | 沿用格式 10，超限清除授权、保留补丁 | review_retry 与工作流试算 | 单元、HTTP、Edge、启动与换日 | 预留含备用额度，实际费用以结算为准 | P1 | 日限不足时不发确认凭据，临时不足仍可排队 | TestWorkflowReviewBudget、TestReviewBudgetHTTP、TestReviewBudgetWaitsForNextDay、test-review-budget.cjs |
| 返修记录 | 查询此前失败后通过审查的任务 | 本地已验 | 知识库筛选、分页与详情 | 对齐已保留的调用与两次执行 | 沿用格式 10，查询时生成 | knowledge 的 lessons 范围 | 历史、权限、重启、Edge | 不覆盖证据缺失或被截断的记录，不能证明合并 | P1 | 无证据时不展示，收窄权限不计数 | TestKnowledgeLessonsLive、TestKnowledgeLessonsHTTP、TestKnowledgeLessonsTypedFailure |
| 手动任务正文 | 需求末尾含中文验收条件 | 本地已验 | 创建、复制、批量与保留草稿 | 入队、模型输入、人工退回 | 格式 10 保留原文 | 单项和批量 | 权限、重启、模型传输和 Edge | 旧版已截断内容无法还原 | P0 | 尾部输入不丢失，禁止路径不消耗额度 | TestManualIntakeHTTP、TestApprovalFeedbackSurvivesRetry、TestTaskDescriptionPreservedAcrossModelRequests |
| 角色上下文 | 部分角色容纳不了当前任务 | 本地已验 | 排队任务阶段提示 | 按适用角色和实际变更检查输入 | 已完成调用照常计费 | context_limit_stage | 预警、条件请求、费用和重启 | 不能预知后续模型输出和供应商的 Token 限制 | P0 | 确定超限后不再触发付费调用和自动重试 | TestManualContextGrowthStopsBeforeNextPaidCall、TestManualContextProjectionHTTP |
| 停机结算 | 优雅停机恰逢失败、审查或限流结算 | 本地已验 | 复用历史和重审确认 | 区分已完成、取消和真正中断 | 沿用格式 10，结算时同次保存 | attempts、review-retry、详情 | 定向、重启、权限和计费 | 强制断电只能依赖最后已保存状态 | P0 | 触发停止的失败重启不再付费，旧重审确认失效 | TestShutdownAfterReviewOutage、TestShutdownAfterRepeatedFailure、TestShutdownAfterReviewSnapshotLimit |
| 预检超时复查 | Docker 对一次性命令响应缓慢 | 本地已验 | CLI 预检结果 | 等上一轮退出，只重查一次 CPU 和镜像 | 无新增状态 | 不改变服务就绪接口 | 模拟命令、取消和持续超时 | 持续缓慢仍需处理主机环境 | P0 | 仅内部探测超时复查，其他失败立即中止 | TestDoctorFreshCheckAfterTimeout、TestDoctorRechecksCPUAfterImageTimeout |
| 审查要求修改 | 区分调用故障与明确退回 | 本地已验 | 详情、执行历史、日志、费用筛选和运行报告 | 退回阻止发布，计量区分请求结果 | 格式 10 可选字段，旧镜像保护 | agent_calls 和日志的 review_rejected | 模型模拟、HTTP、Edge、重启、CLI | 无法重新判定历史失败 | P0 | 明确退回保留用量、无发布，错误率与执行失败分别统计 | TestReviewDecisionHTTP、TestReviewDecisionSettlementAndRecovery、test-review-decisions.cjs |
| 新机离线恢复 | 预载镜像恢复可信备份 | 本地已验 | 部署命令提示 | 卷名复核、离线校验、阻止自动建卷 | 原备份与命名卷 | 无 HTTP 写入 | 维护脚本、镜像校验、双架构离线 Compose | 需可靠备份、原配置与可信镜像 | P0 | 区分缺卷与查询失败，恢复前不启动服务，启动后仍需人工确认 | test-maintenance.py、[恢复操作](docs/deployment.md#在新主机还原实仓备份) |
| 待结算角色 | 核对本轮模型和单次预估 | 本地已验 | 单任务页、快速查看、刷新和执行历史 | 登记与当前预留交叉核对 | 复用格式 10 | tasks/{id} 的 pending_calls | HTTP、并行、权限、重启、Edge | 无法据此判断请求是否已发出 | P1 | 仅实仓全局管理员可见，已结算项及时移除，读取不记账 | TestPendingCallsParallelSettlementAndRecovery、TestTaskPendingCallsHTTP、test-pending-calls.cjs |
| 独立任务详情页 | 保存任务链接，在任务之间切换 | 本地已验 | 任务编号、完整页面、历史、复制和深浅主题 | 沿用摘要授权和单条请求 | 现有编号，浏览器历史 | tasks/{id}、attempts | 登录、重载、移动端、404、撤权和未完成请求 | 页面间不保留未提交数据，不保存历史展开状态 | P1 | 地址和任务一致，旧请求不串入新页，无权时清理 | test-task-page.cjs、test-review-volume.cjs、test-ui.cjs、test-session-restore.cjs |
| 排队任务执行计划 | 派发前确认工作流与模型开销 | 本地已验 | 角色分组、主备模型、重试、费用、测试与审批 | 复用工作流分组与实际路由 | 只读计算，格式 10 | tasks/{id} 的 dispatch_plan | 领取对照、权限、回环、Edge、Linux Docker | 设置或并发变化会影响实际派发，不预报执行时刻 | P1 | 分组和费用与实际领取相符，重审不含规划与编码，不写入状态 | TestDispatchPlanMatchesClaim、TestDispatchPlanReviewOnlyAndReplay、TestTaskQueueGateHTTP、test-dispatch-plan.cjs、test-review-volume.cjs |
| 维护前核对数据卷 | 同一项目的配置与当前服务使用不同数据 | 本地已验 | 运维命令和错误说明 | 核对完整卷、容器挂载、实仓配置路径及旧快照 | 新增回退记录 volume，旧记录可读 | 无新 HTTP 接口 | 130 项维护测试、双卷 Docker 升级回退 | 仅凭名称无法辨别删除后重建的同名卷 | P0 | 错卷拒绝停机或写入，正确目标保留任务并能回退 | test-prebuilt.sh、test_live_online_operations_check_volume_before_stop、test_older_rollback_record_checks_any_stopped_controller |
| 模型错误与可用答复并存 | 服务商 HTTP 200 同时返回错误和通过结论 | 本地已验 | 沿用调用失败与费用记录 | 核对三种协议，停止后续生成、重审和发布 | 失败记录与用量，拒绝复用计划 | 现有调用、目标和任务接口 | 三协议四种阶段、备用模型、重审、重启与回环 TCP | 未接真实计费服务 | P0 | 不采用结果、不重付、不泄漏正文，保留完整用量 | TestModelErrorEnvelopeProtocols、TestModelErrorEnvelopeStopsPublish、TestModelErrorEnvelopeStopsReviewRetry、TestModelErrorEnvelopeStopsPaidGoalPlan |
| 重审前限流 | 已测试的补丁在领取后遇到快照限流 | 本地已验 | 任务详情、等待时间、历史 | 保留合格候选，撤销一次性授权 | 格式 10 兼容，原摘要与无授权候选 | tasks/{id}、review-retry | 实际客户端模拟响应、Edge、两种架构 Docker | 恢复写盘前强制中断可能丢失补丁 | P0 | 不产生新调用或测试，旧授权失效，再次确认后复测并人工审批 | TestReviewRetrySnapshotHTTP、TestReviewRetrySnapshotReserveCapacity、TestReviewRetryDocker、test-review-volume.cjs |
| 排队原因 | 排查单条任务为何未派发 | 本地已验 | 管理员详情、手动刷新、执行器状态变化时复核 | 共用调度检查和独立角色预估 | 读取时计算 | tasks/{id}、详情 ETag | 实际派发对照、权限、重启、Edge、Docker | 仅当次检查，不预测排队顺序或远端授权 | P1 | 读取不占名额，首项阻碍消除后显示下一项，未授权身份不返回 | TestQueueGateResourceParity、TestTaskQueueGateHTTP、TestQueueGateGoalMerge、test-queue-gate.cjs |
| GitHub 请求限流 | 同一数据卷重启后继续等待 | 本地已验 | 模型与预算页面显示 UTC 时间，提示手动刷新 | 成功耗尽、限流与合法下载跳转，保留最晚时间 | 实仓卷独立文件，关机补写 | 管理员 allowance、监控秒数 | 回环、并发、故障、Docker、桌面与手机 | 非共享卷和单独迁移 JSON 不延续，未用真实配额 | P0 | 成功结果可用，暂停不遮盖限流，重启无需额外探测 | TestRateLimitArchiveRedirect、TestGitHubCooldownRestart、TestAllowanceHTTPGitHubCooldown、test-allowance.cjs |
| 并发发布 | 两个任务争用每日最后一个名额 | 本地已验 | 审批详情和确认提示 | 验证后再查名额，识别未发送的已批准补丁 | 一次保存待审补丁和本次结果 | 沿用审批及任务接口 | 并发、跨日、故障恢复、Edge 与 Docker | 基准变化仍可能需要再次生成，远端写入只做模拟 | P0 | 不丢补丁，不越过审批，原 PR 返修不占新名额 | TestPublicationQuotaDocker、TestPublicationQuotaDurableApproval、TestPublicationQuotaInterruptedExclusions、test-overlap-volume.cjs |
| 编排草稿 | 切换串并行后继续编辑 | 本地已验 | 恢复选项并校验依赖 | 沿用依赖检查 | 仅并行模式保存依赖 | 工作流试算和保存 | 桌面与移动浏览器 | 未保存的选择只在本次编辑中保留 | P1 | 串行试算及提交没有隐藏依赖，切回并行恢复并检查原选择 | scripts/test-ui.cjs |
| 实仓还原 | 旧卷配合新部署文件 | 本地已验 | 运维命令 | 固定镜像预检、写前复核配置 | 失败时原卷不变 | CLI 还原 | 旧镜像、缺配置、并发替换和有效设置 | 还原期间仍须停止其他写入 | P0 | 不兼容时不写卷，兼容时保留旧文件并暂停 | test_live_restore_old_volume_requires_new_deployment_field_support、test-upgrade.sh |
| CI 人工跟进 | 失败检查没有可用信息 | 本地已验 | 工作流、仓库、试算、向导 | 比较分页结果、等待后复核与一次性重试 | 配置、历史与任务状态 | settings、workflows/preview、sync | 模拟 GitHub、重启和浏览器 | 无法从标题推断根因，不读取 Actions 注释 | P1 | 默认不变，按仓库收紧，零额外模型调用，人工重试只生效一次 | TestUnexplainedCISyncHTTP、TestManualUnexplainedCIOnlyOnce、test-repo-policies.cjs |
| 启动诊断 | 预构建首次启动中断 | 本地已验 | 向导两种镜像来源 | 状态、容器与挂载核对 | 原卷不变 | 仅 CLI | Edge、110 项维护、Docker | 无法仅凭容器判断有无业务数据 | P0 | 未启动时不建议升级，不重建已有容器，不输出密钥 | test-setup-draft.cjs、test-prebuilt.sh、test_prebuilt_existing_service_diagnostics |
| 目标进度 | 多个步骤同时等待，定位共同原因 | 本地已验 | 列表、依赖分层、根因定位 | 同一任务快照按前置关系计算 | 读取既有目标、归档与执行历史 | goals | 菱形图、权限、重试、重启、桌面和手机 | 不支持运行中改图 | P1 | 统计去重，直接依赖与根因分开显示 | TestGoalDependencyDiamond、TestGoalsAPI、test-goal-dependencies.cjs |
| 模型响应核对 | 截断或重复结果，避免错误批准和重复收费 | 本地已验 | 详情和费用估算标记 | 三类协议解析，停止自动重发 | 复用调用与中断记录 | 原有调用明细与目标规划 | 内存、TCP、重启 | 无法据此确认上游实际收费 | P0 | 冲突不放行，计量不被低值覆盖，自动重试次数为零 | TestAmbiguousCompletion、TestConflictingModelCounters、TestLostResponseStopsPaidRetries |
| 摘要读取 | 大队列刷新时继续调度 | 本地已验 | 看板协议不变 | 快照后脱敏 | 不改卷 | state summary | 一万条、全量与受限角色 | 响应大小及脱敏总开销仍随任务量增长 | P0 | 减少持锁且可见字段一致 | TestSummarySnapshotRedaction、BenchmarkSummaryLock |
| 分组侧栏 | 快速定位常用页面 | 本地已验 | 四组、快捷查找和书签 | 原有权限接口 | 浏览器偏好 | 无新增 | 桌面、移动、角色变化 | 无跨设备同步 | P1 | 隐藏无权入口，定位当前页，保留手动选择 | scripts/test-sidebar.cjs |
| 离线安装 | 目标机无法拉取镜像 | 本地已验 | 运维 CLI | 预检、卷与镜像核对、暂停保护 | 复用卷和回退记录 | 无新 HTTP | 双架构容器、CLI、108 项维护 | 需先取得可信镜像 | P0 | 不拉取构建，旧镜像升级后任务和费用一致 | test-prebuilt.sh、test-deploy.sh、test-maintenance.py |
| 返修结果归属 | 未提交返修时原 PR 合并 | 本地已验 | 原目标和任务页 | 核对发布文件、依赖、日志和授权 | 复用发布路径及历史 | 状态、详情、历史、日志 | 取消、重试、归档、裁剪与重启 | 旧卷来源不明时保守隐藏 | P0 | 只有已核实合并放行，丢弃补丁不冒充已发布内容 | goal_repair_test.go |
| 导航与阅读位置 | 搜索、翻页、目标详情 | 本地已验 | 保留焦点，过期点击失效 | 原有服务 | 当前页面 | 复用报告与详情 | Edge 键盘、窄屏、延迟响应 | 会话结束不保留位置 | P1 | 旧响应不替换新选择，移动端首次翻页读到首条 | test-pages.cjs、test-page-scroll.cjs、test-report-paging.cjs、test-costs.cjs |
| 费用分析 | 追溯哪些调用产生费用 | 本地已验 | 独立页面、排名与明细 | 共用授权报表 | 沿用调用和账本 | state?view=report | Edge、HTTP、重启、容器 | 受留存限制，首次读完整快照 | P1 | 已标估算不重复记账，失效筛选不扩大范围，模拟合计为零 | test-costs.cjs、test-report-data.cjs、TestReportCostScopeHTTP |
| Token 用量 | 排查消耗峰值与缓存利用 | 本地已验 | 独立页面、趋势、排行、逐次查看、导出 | 按授权仓库提供报告 | 沿用任务调用与独立规划回执 | GET state?view=report | Node、回环模型、重启与 Edge | 仅留存记录，首次加载全量授权报告 | P1 | 总量等于输入加输出，缺失项不参与均值，模拟不计量，无关角色的留存上限不影响环比 | [验收](docs/testing.md#token-用量验收) |
| 缓存计量覆盖 | 判断未命中还是缺少拆分 | 本地已验 | 明细、任务和执行历史 | 直连及 SDK 网关保留上报情况 | 复用调用内可选计数字段 | GET state?view=report | 协议、网关、重启和 Edge | 旧版已省略的零值无法找回，长期趋势无拆分覆盖率 | P1 | 三次读取分别为零、缺失和十，覆盖率为 2/3，总用量与费用不变 | [验收](docs/testing.md#缓存计量覆盖) |
| Token 长期趋势 | 明细滚动后按月核对消耗 | 本地已验 | 时段、仓库、来源、日月趋势、分页及导出 | 按权限合并归档和明细 | 格式 10 可选日汇总 | GET tokens/history | Go、回环服务、Edge、维护脚本及双版本验证 | 无法补回升级前已丢失的调用，归档无法按模型细分 | P1 | 65 条规划仅保留 64 条明细，重启前后总量和费用一致，旧镜像无法通过能力检查 | [验收](docs/testing.md#token-长期趋势) |
| 耗时样本 | 规划未返回用量 | 本地已验 | 报告排除未知耗时 | 汇总前读取回执估算标记 | 读取不改原记录 | metrics、report | 独立规划、任务估算、重启 | 已记录金额仍需与账单核对 | P0 | 仅有效样本进平均值，估算金额仍保留 | metrics.go、report_cost_test.go |
| ARM64 容器 | 单机隔离与维护 | 虚拟机已验 | 内嵌资源可读 | 控制器与执行器 | 真实卷 | HTTP、Unix socket | 离线 Docker 与 Compose | 无实机、在线构建和外部端口验证 | P0 | 恢复模拟 PR，执行器离线可识别，升级回滚后还原待核对 | [容器验收](docs/testing.md#费用分析与容器验收) |
| 选择入队 | 只执行若干候选 | 本地已验 | 勾选、隐藏项提醒、核对原提交 | 原子准入与回执匹配 | 格式 10 新增可选记录 | scan/selected | 并发、撤销、响应丢失、重启、容器 | 保留 128 批，未提交预览重启失效 | P1 | 未选项不创建，内容变化拒绝，重放不重复计账 | scan_selected_test.go、test-discovery-selection.cjs |
| 回执兼容 | 防止回退丢失幂等记录 | 本地已验 | 运维 CLI | 校验原任务与回执关联 | 兼容旧卷 | check-scan-receipts | 备份、升级、旧镜像探测 | 直接运行旧版 up 不受新脚本保护 | P0 | 新版通过、旧版拒绝含回执的卷、旧卷仍可升级 | scan_receipts_test.go、test-maintenance.py、离线 Docker |
| 单仓预览 | 估算今天能入队多少项 | 本地已验 | 任务发现独立页、来源与状态筛选、确认 | 统一读取、限额去重、授权复核 | 只记访问审计 | scan/preview | 内核、HTTP、Edge、容器 | 仅展示前 100 项，完整扫描会重新读取全部匹配项 | P1 | 单仓读取不建任务，失败不返回部分候选，确认后才执行 | scan_preview_test.go、test-discovery.cjs、test-discovery-queue.cjs |
| 自动扫描优先 | 预览期间计划到点 | 本地已验 | 取消与重试提示 | 取消预览，等待安全退出再交接 | 复用调度状态 | 原有定时与事件入口 | 慢读取、取消竞态、Webhooks | 正式扫描间仍互斥 | P0 | 无并发重复读取，取消等待者后锁可用，上游响应不入卷 | scan_priority_test.go |
| 派发与在途金额 | 大队列与跨日补位 | 本地已验 | 沿用预算页 | 路径索引、单轮额度拒绝和并发预留重算 | 只用内存 | 沿用 allowance | 单核微基准、权限、竞态 | 整卷落盘与依赖查找仍受总规模影响 | P0 | 祖先、同名与兄弟路径判断保持一致，日切及同仓 12 并发足额可领 | busy_test.go、allowance_test.go、reservation_precision_test.go |
| 同路径凭据替换 | 暂停窗口重载 | 本地已验 | 运维 CLI | 双端预检、卷和镜像核对 | 沿用格式 10 | 无新 HTTP | 维护模拟、AMD64 Docker | 需要停机、外部凭据权能未验 | P0 | 旧值失效，新值可用，不恢复调度和覆盖回滚记录 | test-deploy.sh、test-maintenance.py、离线 Compose |
| 逐轮明细与通知返回 | 从提醒定位失败模型 | 本地已验 | 详情面板内切换，保留未读筛选 | 核对时间、次数、费用与可见范围 | 复用历史与调用，无新增字段 | attempts | 重启、鉴权、Edge 桌面与手机 | 截断或归属不明时只保留汇总 | P1 | 同号轮次不混用，重启估算只记一次，详情失效后清空 | attempt_views_test.go、test-attempt-volume.cjs、test-inbox-navigation.cjs |
| 备用预留与临界额度 | 费用紧张时继续独立审查 | 本地已验 | 排队原因 | 同步释放、稳定日上限 | 保留已入账费用 | 复用派发与目标报价 | 并行、故障切换、临界金额、重启 | 上游账单未核对 | P0 | 主成功释放备用，失败和其他任务保留，差一微美元拒绝 | reservation_release_test.go、allowance_precision_test.go |
| 角色用量 | 管理员诊断每日预算 | 本地已验 | 模型与预算、详情 | 复用派发口径 | 格式 10，快照仅读 | allowance、tasks | HTTP、Edge、并发和 UTC | 仅统计当前可评估候选，需手动刷新 | P1 | 全局门槛与单个任务预估分开，委派凭据无访问权限 | allowance_status_test.go、allowance_test.go、test-allowance.cjs、test-review-volume.cjs |
| 凭据预检 | Linux 初次启动和升级 | 本地已验 | 使用 CLI | doctor 与启动一致 | 部署凭据不入卷 | 无新增 | 离线 CLI 和 Compose | 真实身份与权限需另验 | P0 | 排斥冲突与不可用令牌且不输出值 | doctor_test.go、config_privacy_test.go、test-compose.sh |
| 通知和授权工作区 | 持续处理提醒与管理访问 | 本地已验 | 22 个入口、手机抽屉、草稿和会话 | 沿用鉴权与订阅 | 个人偏好持久化，输入留在页面内存 | inbox、access/me | Edge、失效、权限变化 | 真实 BFCache 命中依赖浏览器策略 | P1 | 通知可直达，历史账户切换不恢复原权限，取消离开保留输入 | test-pages.cjs、test-token-draft.cjs、test-setup-draft.cjs、test-session-restore.cjs |
| 规划附加路径 | 大目标按项目结构拆分 | 本地已验 | 搜索、清单、估价与授权 | 复验索引、凭据与 8 KiB 限额 | 格式 10 摘要与草稿 | knowledge、goals/plan | 协议、HTTP、回环模型、Edge 和重启 | 索引可过期，模型可能复述路径 | P1 | 默认不附带，变更后重新确认，重启找回不再付费 | TestGoalPlanIndexHTTP、TestGoalIndexPathsEncodedBudget、test-plan-index-volume.cjs |
| 索引及调用隐私 | 更换密钥后访问历史 | 本地已验 | 知识库、报告、日志 | 索引与回执筛查 | 清理命中凭据的旧索引 | knowledge、state、logs、goals/plan | 过滤、重放、计数、竞态 | 不清除已有备份或改写原始任务 | P0 | 不发送其他服务商密钥，不从索引与历史调用回显，重启后旧报价无效 | TestKnowledgeScrubOnRestart、TestPrivacyTaskCallCredentialsAcrossProjections、TestGoalPlanTextCrossProviderCredentials |
| 导航页面 | 查看和管理项目 | 已有 | 主工作区、待审批和失败专页、历史导航、离开保护 | 复用原权限接口 | URL 与既有浏览器偏好 | 沿用 | Edge 桌面与移动 | 重新载入不恢复临时草稿 | P1 | 取消离开后可再次后退，翻页定位到新内容 | test-pages.cjs、test-page-scroll.cjs |
| 权限页草稿 | 转交一次性凭据或编辑用户 | 已有 | 刷新提示、清除明文与重取列表 | 沿用访问控制 | 明文仅保留在当前文档 | 沿用 | Edge 原生刷新与模拟往返缓存 | 浏览器可能不允许提醒 | P0 | 旧响应不恢复凭据，退出后不可重放 | test-accounts.cjs |
| 执行器 | 诊断排队和运行故障 | 已有 | 管理员独立页面 | 就绪检查与监控快照 | 仅在内存 | GET /api/v1/runner | 角色、故障、恢复、桌面与窄屏 | 无主机实时负载 | P1 | 刷新不触发 Docker，故障与恢复可核对 | runner_status_test.go、runner_test.go、test-runner.cjs |
| 测试槽位 | 控制并发任务的测试请求 | 已有 | 执行器页展示部署槽位 | 两种模式先等待、可取消 | 使用部署配置 | 沿用执行器协议 | 并发与取消 | 等待计入超时，外部竞争仍可拒绝 | P0 | 在线调整并发不提高槽位 | TestDeploymentTesterSlots、TestClientAndHandler |
| Issues 页面 | 按来源跟踪工作 | 已有 | 检索、筛选、分页与详情 | 授权、脱敏、缓存 | 从任务计算 | GET /api/issues | 角色、缓存与 Edge | 仅含本地任务 | P1 | 同一 Issue 重扫分别列出，越权记录不参与匹配与统计 | TestIssueQueryHTTP、TestIssueQueryGroupsAndVisibility、test-issues.cjs |
| 审批后复核来源 | 过期授权或重启 | 已有 | 任务详情与重新审批 | 核对未写入补丁，轮换批准 | 沿用格式 10 | decide、任务详情 | 撤销、并发、限流与恢复 | ref 及后续沿用原恢复规则 | P0 | 失效补丁可退回，原批准失效，无模型重写 | TestIssuePublicationWithdrawAndReapprove、TestIssuePublicationFailureAndRejection、TestPublicationProofRecovery |
| Issue 发布授权 | 执行期间关闭或撤销标签 | 本地已验 | 来源提示、审批和恢复操作 | 核对分支和 PR 写入，保护已封存请求 | 沿用格式 10 的摘要和进度 | approve、retry、tasks/{id} | 模拟 GitHub、回环竞态、重启、Edge | 外部读取和写入之间仍有竞争窗口 | P0 | 未发送补丁可重新审批，已建分支不重写，封存请求只读核对 | TestIssuePublicationWriteBoundaries、TestLostResponseGitHubPublication、test-issue-source.cjs |
| 升级前验证 | 防止错误配置中断旧服务 | 本地已验 | 部署命令 | 核对控制服务、执行器与候选镜像 | 原卷、备份与回退凭据 | 两端 doctor | 维护夹具、AMD64 离线 Docker | 在线构建、ARM64 Docker 尚待实测 | P0 | 预检失败保持原容器和原卷，成功后保持暂停，降级前验证快照 | test-maintenance.py、test-upgrade.sh、[离线演练](docs/testing.md#发布授权与升级预检) |
| 部署预检 | 首次安装或运行环境变更 | 本地已验 | 向导显式单核 | 控制服务与执行器共用 Docker 检查 | 格式 10 不变 | readyz、metrics、两端 CLI | Windows、Linux 双架构服务、AMD64 容器 | ARM64 实机、镜像在线构建和端口回环待验 | P0 | 缺密钥、缺测试镜像或 CPU 超配阻止启动，掉线不领取任务，恢复后可用 | TestLocalDockerProbeGate、TestControlDoctor、TestRunnerDoctor、test-linux.sh、test-deploy.sh、TestRunnerDocker |
| 发布文件重叠 | 同仓多个草稿 | 已有 | 手动核对、异常关闭、移动端 | 重新校验全部路径，串行授权 | 格式 9 原发布记录及审计 | tasks/{id}、decide | 双审批、并发、重启、Edge、回滚 | 本卷可知路径，外部 PR 须另查 | P0 | 相同待审补丁和目录冲突禁止批准，普通重叠须额外确认，其他任务无法抢在授权发布前写入 | TestPublicationOverlapConcurrentReviewAndRecovery、TestPublicationOverlapBusyPatchStopsPaidRetries、TestPublicationOverlapHTTP、test-overlap-volume.cjs |
| 未写入返修 | 返修期间原 PR 已合并或关闭 | 已有 | 任务状态和历史摘要 | 只读复核身份、终态、进度 | 同次清理未发布记录，保留原路径和费用 | 沿用同步与重试 | 模拟、故障、重启 | 不能自动解除不确定写入 | P0 | 已尝试写入、身份异常或查询失败时保留原发布记录 | TestUnsentCorrectionTerminal、TestUnsentCorrectionPreservesJournal、TestUnsentCorrectionReleasesOverlappingApproval |
| 实仓备份核对 | 从旧快照还原 | 部分 | 提示、核对、移动端、审计 | 权限、过期保护、事件隔离、单独暂停 | 格式 7，首次迁移前拒绝旧程序 | restore-review 两种版本 | 临时卷、并发、旧程序、Edge、Python、Docker 空任务实仓卷 | 实际账单和远端写入仍需人工核对 | P0 | 核对前不能派发，确认后仍暂停，已付费阶段不自动重复 | TestRestoreReviewGuardAcrossUpgradeAndRestart、TestRestoreReviewAPI、TestRestoreReviewHoldAlreadyPaidStage、test-publication-volume.cjs |
| 服务商中心 | 排查密钥轮换和模型分配 | 已有 | 只读汇总、目录核对、筛选 | 协议识别与计量 | 调用在卷中，检查和轮换统计在内存 | providers、providers/check | 协议、并发、HTTP、Edge、基准 | 目录无法证明生成权限，静默截断不可判定 | P1 | 浏览不联网，跨角色隔离，部分目录不推断缺失，归档及独立规划不重复计费 | TestProviderCenterHTTP、TestInspectCatalogBounds、TestProviderCatalogChangeOfPreferredKey、scripts/test-providers.cjs |
| 服务商用量分组 | 核对单模型消耗与缓存上报缺口 | 本地已验 | 已绑定模型与历史分组、覆盖、错误、费用与延迟 | 分组复用同一份授权调用快照 | 沿用调用明细，无新字段入卷 | providers、providers/check | Go、HTTP、Edge、并发、10 万条基准 | 只有留存明细有模型标识，已解绑型号无法单查 | P1 | 多个角色共用模型只计一次，已解绑名称不回显，缺失和零值分开，保留服务商原总额 | [验收](docs/testing.md#服务商用量分组) |
| 分析页筛选与条件读取 | 按授权复核大批调用 | 本地已验 | 服务商与模型联动、刷新和失效清空 | 锁内复核身份、按需压缩 | 沿用原账本，页面内存短暂保留一份结果 | state 报告与 tokens/history | 权限、竞态、HTTP、Edge、8 千条调用基准 | 首次查询仍生成全部可见明细 | P0 | 撤权后不返回数据或 304，同名模型不误配，数据未变时省略正文 | [验收](docs/testing.md#分析页筛选与条件读取) |
| 失败请求核账 | 限流和上游错误后决定是否重发 | 本地已验 | 既有调用详情和费用分析 | 识别总量、保留部分分价与 SDK 回执 | 沿用账本，重启不重计 | 502 可带已核实用量 | Go、竞态、三个 SDK 回环 | 不追补旧账，线上计费未验 | P0 | 已有消耗信号时不重发或采纳结果，重启各级预算一致 | [验收](docs/testing.md#错误响应与部分计量) |
| 小额费用显示 | 区分低成本任务和零支出 | 本地已验 | 看板、系统、仓库、目标、通知和报表 | 沿用原金额 | 无变更 | state 与 goals | Edge 1360 和 320 像素、七组读数和两种加总顺序 | 低于百万分之一显示范围 | P1 | 明细与分期舍入一致，微小正数不显示为零，字段缺失时移除旧进度 | [验收](docs/testing.md#小额费用显示) |
| SDK 别名限额 | 预防规划或审查高于模型输出上限 | 本地已验 | 主备及独立拆解提示 | 预检固定主用别名及同目录普通主用别名，网关强制检查 | 部署映射，沿用任务账本 | models 目录、runs 拒绝 | HTTP、Edge、三个 SDK、重启 | 依赖部署者声明，未读取目录时由网关执行限制 | P1 | 上限相等可调用，超限不调用上游，已付费阶段不重复执行 | [验收](docs/testing.md#sdk-别名限额) |
| 混合别名输出检查 | 避免审查超限导致无效编码费用 | 本地已验 | 沿用任务错误与手动重试 | 按同一派发和服务商复用目录 | 沿用原调用与费用账本 | GET models 与 POST runs | 混合顺序、部分目录、备用、跨网关、竞态 | 只有普通别名时不额外读目录 | P0 | 已声明超限时不生成、不收费、不发布 | [验收](docs/testing.md#混合别名输出检查) |
| SDK 根地址提示 | 避免配置网关时重复填写操作路径 | 本地已验 | 两种服务商、输入联动、辅助说明 | 沿用实际请求拼接 | 配置原值 | config/validate | Edge、导出、窄屏 | 合法同名挂载仍需人工确认 | P1 | 提示不回显输入，编辑不访问网关，合法根路径可保留 | [验收](docs/testing.md#sdk-根地址提示) |
| 服务商绑定输出上限 | 派发前核对各角色与别名的兼容性 | 本地已验 | 角色请求、上限和超限提示 | 按绑定、有效输出与密钥核对 | 仅进程内，重启清空 | providers、providers/check | 截断、配置修改、密钥切换、回环 SDK、Edge | 远端变更需重读目录 | P1 | 超限、未知与匹配分开，过期结果不显示，检查不计费 | [验收](docs/testing.md#服务商绑定输出上限) |
| 缓存读取排行 | 核对未命中缓存的模型 | 本地已验 | 排序、默认选择、指标条与导出 | 复用调用快照 | 无变更 | 客户端 JSON 增加 sort | Node 与 Edge | 未报告拆分时没有已知占比 | P1 | 缺失值不排在已知零的前面，筛选后与导出顺序一致 | [验收](docs/testing.md#缓存读取排行) |
| 趋势追溯 | 找出用量或费用峰值对应的模型、角色和异常调用 | 本地已验 | 峰值、分期、留存筛选、JSON、返回定位 | 复用两次授权读取 | 沿用归档与调用窗口 | GET tokens/history 与 state | Node、Edge、临时卷重启、权限撤回 | 已移出窗口的调用只有汇总，首次读取仍需可见的留存调用 | P1 | 不扩大时段或来源，不重复计入归档，撤权后不能导出 | [验收](docs/testing.md#趋势追溯) |
| Token 费用排行 | 查找高收费、低用量和失败调用 | 本地已验 | 费用排序、占比、明细与 JSON | 沿用已授权的逐次金额 | 不改归档格式 | tokens/history 与 state 用量视图 | Node、Edge、回环、重启、权限变化 | 已归档费用不再按模型拆分 | P1 | 费用峰值按金额追溯，零值与缺用量可区分，导出不分摊归档金额 | [费用排序验收](docs/testing.md#按记账费用追溯) |
| 归档对账 | 核对明细与趋势的金额差异 | 本地已验 | 整期、留存、归档、明细导出 | 复制归档桶并按授权合并 | 格式 10 原桶不改写 | tokens/history 可选 archived_usage | Go、Node、Edge、回环重启 | 旧接口缺少拆分时只显示次数 | P1 | 原始小额保留，追加筛选不改整期，撤权不显示 | [对账验收](docs/testing.md#归档对账) |
| 旧账与跨仓核对 | 识别确有缺口与浮点差异 | 本地已验 | 费用、报告、Token 趋势与明细 | 按授权核对任务累计与留存 | 不回写旧卷 | tokens/history 的 partial 与 ETag | 旧卷重启、受限账号、561 笔、Edge | 不能重建已丢失回执 | P0 | 缺失不当成完整，等价合计能核对，真实差异不忽略 | [验收](docs/testing.md#旧任务费用缺口与跨仓核对) |
| 分项趋势 | 识别哪个日期、哪种模型推高读写 | 本地已验 | 六项指标、图表点选、键盘、明细与导出 | 复用按日授权汇总 | 无需迁移 | tokens/history 与 usage | Node、Edge 桌面及 320 像素、重新授权 | 旧归档不补推模型 | P1 | 逐期查看，区分缺失和零，返回保留筛选，明细排行随指标 | [趋势验收](docs/testing.md#分项趋势和图表点选) |
| 目标步骤用量 | 查单个长期目标和各步骤的消耗 | 本地已验 | 目标入口、独立页面、筛选与逐步对账 | 基于已授权步骤读取 | 沿用任务回执与累计金额 | state 的 usage 视图加 goal | Go、Node、Edge、缓存与撤权 | 独立规划及无任务编号的历史汇总无法分摊 | P1 | 原目标无法访问时清除数据，重置不扩大范围，筛选不改步骤总计 | [验收](docs/testing.md#目标步骤用量) |
| 长期目标首轮试算 | 建单前识别单步路由超限 | 1.108.0 | 草稿试算、修改失效、明确退出 | 共用实际任务构造和路由 | 试算不落盘，沿用建单事务 | goals/estimate 和 goals 两版 | Go、HTTP、Edge、Compose | 仅首轮，派发时按实时余额核定 | P1 | 估算不占名额，确认核对权限，重启不重复创建 | [验收](docs/testing.md#目标首轮试算) |
| 按期核对归档费用 | 找出费用排行与整期账单的差额 | 1.108.0 | 日期、仓库、三项金额和 Token | 共用用量与长期趋势 | 使用已有归档 | usage 和 tokens/history | Node、Edge 双布局 | 归档无法按角色细分，旧缺口不外推 | P1 | 归档一次只计一次，跨快照清空 | [验收](docs/testing.md#费用核对与独立规划) |
| 独立拆解预算诊断 | 判断调参还是等待结算 | 1.108.0 | 任务与独立拆解预留对照 | 逐层核对固定上限与余额 | 沿用角色和调度账本 | 预估接口两版路径 | Go、HTTP、Edge | 当前余额与仓库日限需在目标页核对 | P1 | 可只启用任务规划，拒绝报价不扣费 | [验收](docs/testing.md#费用核对与独立规划) |
| 逐笔用量 CSV | 按条件核对账单 | 1.108.0 | 全部分页、缺报与缓存状态、结算顺序 | 复用条件读取和脱敏标签 | 不另存导出文件 | usage 含单目标 | Node、Edge 实际下载 | 仅含留存记录，需要有效 ETag | P1 | 复验权限，范围变化或撤权时不下载 | [验收](docs/testing.md#逐笔下载) |
| 看板今日 Token | 快速核对今天的消耗 | 1.108.0 | 今日汇总、趋势跳转与重试 | 按身份汇总已结算和归档回执 | 沿用任务与规划归档 | state 的 token_today 视图 | Go、HTTP、Edge、10 万次调用 | 首次读取仍需扫描可见任务 | P1 | 不遗漏已归档部分，切换身份清空过期结果 | [验收](docs/testing.md#看板和任务用量) |
| 发送前复验日限 | 主调用超支后避免继续派发 | 1.108.0 | 沿用任务错误和费用记录 | 核对实际支出与剩余预留 | 结算照常保存，临时预留不跨重启 | 沿用任务详情 | Go 工作流、跨日、备用 | 无法撤回已发出的调用 | P0 | 阻止后续超额调用，恰好够用仍可审查 | [验收](docs/testing.md#模型调用前复验日限) |
| 看板本月 Token 与费用 | 在任务列表旁了解整月消耗 | 1.108.0 | 切换时段、月初至今、费用与缺报 | 共用授权和归档口径 | 沿用回执及归档 | token_month 视图 | Go、HTTP、Edge、10 万次调用 | 非 304 扫描授权任务留存调用 | P1 | 跨月自动切换，缺报收费保留，跳转后金额一致 | [验收](docs/testing.md#看板和任务用量) |
| 任务留存用量 | 核对一个任务的 Token 和费用 | 1.108.0 | 弹窗与独立详情共用 | 复用详情回执 | 保持单任务 100 条上限 | 任务详情 | Node、Edge、窄屏 | 无回执时无法还原 Token | P1 | 缺报与零值分开，旧账差额不填入模型 | [验收](docs/testing.md#看板和任务用量) |
| 跨日结算 | 核对午夜收到的回执 | 1.108.0 | 沿用趋势与预算 | 统一日切与调用时间 | 格式 10 | 沿用用量接口 | Go 换日、回拨和重启 | 不补算旧卷可能存在的历史差额 | P0 | 新日仅有本日结算，三账与趋势一致 | [验收](docs/testing.md#跨日结算) |
| 停机尝试次数 | 极小支出后的停机 | 1.108.0 | 沿用任务历史 | 同时核对本次和累计费用 | 已有尝试记录 | 任务详情 | Go 结算、停机和重启 | 无回执仍按原中断规则 | P0 | 已付最后一次重启不再调用模型 | [验收](docs/testing.md#停机尝试次数) |
| 规划中断 | 分辨预留金额和实际用量 | 本地已验 | 规划记录分别标注未知用量和耗时 | 沿用规划回执 | 不重写旧记录 | goals/plan/history | Edge、中断与零输出 | 无法推断已丢失数字 | P1 | 中断时明确未知，有单项零值时仍显示 | [记录验收](docs/testing.md#规划记录中的未知用量) |
| 组内用量及费用占比 | 定位消耗最大的调用 | 本地已验 | 写入排行、组内排序与极小占比 | 原始用量接口 | 原账本不变 | 导出 sort=write | Node、Edge 双尺寸 | 缺失拆分保持未知 | P1 | 组内与排行同指标，已知零优先于缺失，原始金额不改 | [用量验收](docs/testing.md#组内用量及费用占比) |
| 多仓用量性能 | 大批量调用后打开分析 | 本地已验 | 按响应复用标签与解析时间 | 按 UTC 日期和来源复用分组 | 无格式变化 | usage、tokens/history | 单日、跨日、时区、304、跨响应编号 | 首次读取仍需传输全部授权明细 | P3 | 时间与金额一致，异常记录不进入筛选项 | [性能复测](docs/testing.md#多仓用量性能) |
| SDK 超长回执 | 补丁或审查意见转义后过大 | 本地已验 | 复用失败和用量展示 | 已核实用量随失败返回 | 既有任务与规划回执 | POST /runs | 3 种 SDK、两类别名、边界、重启 | 旧网关、第三方超长响应仍需核账 | P0 | 不采用部分输出，不重发，费用和缓存原值保留 | [网关验收](docs/testing.md#sdk-超长回执) |
| SDK 缓存计量 | 核对缓存命中及普通输入费用 | 本地已验 | 沿用用量和费用分析 | 归一化兼容字段，核对原始回执和 SDK | 沿用历史账本 | POST /runs 现有 usage | 原生 SDK、Go 回环、成功和异常 | 旧账单不重算，未对接真实计费账户 | P0 | 兼容字段只计一次，空值不当成已报告的零 | [缓存验收](docs/testing.md#sdk-缓存计量) |
| 跨 SDK 工作流 | 不同模型协作完成单个任务 | 本地已验 | 沿用角色、用量与审批页 | 规划、编码、测试、审查、发布 | 临时卷重启核对审批与账本 | models、runs、用量历史 | 两种别名、三个 SDK、只读与撤权 | 模拟上游和发布目标 | P1 | 159 Token 计费一次，重启不重发，批准后仅发布一次 | [工作流验收](docs/testing.md#跨-sdk-工作流) |
| 用量快照 | 大量任务下核对 Token 和费用 | 本地已验 | 明细、追溯和费用页复用解析 | 先授权脱敏，再合并相同标签 | 只读原账本 | GET state?view=usage | Go、竞态、Node、Edge、Linux 双架构、AMD64 Compose 升级重建 | 首次响应仍随可见调用数增长 | P1 | 保持顺序、权限和缓存零值，响应小于原基准，旧校验标识不可混用 | [对照验证](docs/testing.md#精简用量快照) |
| SDK 空缓存明细 | 兼容服务返回可空缓存信息时核算实际用量 | 本地已验 | 沿用拆分覆盖展示 | OpenAI Agents 网关 | 保留已核实回执 | POST /runs | 真实 SDK、模拟 HTTP、Go 回环 | 不回填旧数据，真实账单待授权 | P0 | 保留输入输出，不伪造缓存命中，429 不给出审查结论或重发 | [回环验收](docs/testing.md#sdk-空缓存明细) |
| SDK 零输出 | 确认结果未知时的真实用量和费用 | 本地已验 | 现有费用与用量页 | 原请求停止，按确认回执计价 | 保留失败回执与账本 | 任务及独立规划 | Go、模拟 SDK、回放、重启 | 缺失或冲突的字段仍需核账 | P0 | 零输出与未报告分开，费用一致，不再次生成 | [结算验证](docs/testing.md#明确零输出结算) |
| SDK 无效角色输出 | 排查已经计费却无法使用的回复 | 本地已验 | 沿用失败详情和手动重试 | 区分缺失输出和补丁冲突 | 保留原反馈及费用 | 任务重试接口沿用 | Go、重启、人工重试 | 需修正网关输出 | P0 | 不自动重复计费，有效补丁仍过审查和审批 | [九组对照](docs/testing.md#无效角色输出) |
| 规划拒绝后重新估价 | 修正云端配置后重新生成草稿 | 本地已验 | 桌面与手机可重新估价，重新确认路径 | 识别明确拒绝的原回执 | 沿用原规划记录 | 409 可含 rejection | HTTP、重启、断网、Edge | 无标记时需核账 | P0 | 确认前不换编号，丢失回复时只重试新编号 | [重新估价](docs/testing.md#规划拒绝后重新估价) |
| 报告用量覆盖 | 按模型和角色排查缺数 | 本地已验 | 任务、尝试、运行报告、JSON | 沿用快照 | 不修改账本 | 报告与用量视图 | Edge、窄屏、导出 | 旧记录无法补齐未上报的拆分 | P1 | 明确零值计入覆盖，缺数留空，费用不漏记 | [六次调用核对](docs/testing.md#运行报告用量覆盖) |
| 小额账本差额 | 比对当日调度与留存费用 | 本地已验 | 费用页、运行报告、JSON | 沿用相同调用记录 | 不改账本 | 既有报告和用量快照 | Node、Edge、金额边界 | 受权限和留存范围影响 | P1 | 跨显示边界时两页均提示差额，忽略普通加总尾差 | [差额对照](docs/testing.md#小额账本差额) |
| 定时扫描中断 | 核实中断前成功入队的数量 | 本地已验 | 定时扫描页区分已知数字和旧记录 | 写锁内核对领取时段 | 与任务及每日名额一起保存 | 两版 schedules | 重启、目录同步失败、HTTP、Edge、Compose | 旧中断无法追溯 | P0 | 写入失败不虚增，重启不补跑，旧镜像不可静默丢失标记 | [恢复验证](docs/testing.md#定时扫描中断计数) |
| 长期缓存覆盖 | 核对归档后缓存拆分的可信范围 | 本地已验 | 日月总计、分期、JSON | 按授权合并可核对与上报次数 | 格式 10 可选计数 | GET tokens/history | Go、维护、双版本、Edge、Linux 双架构、AMD64 Compose 升级与重建 | 旧归档无法反推次数，新字段需兼容镜像，GHCR 跨版升级待验 | P1 | 旧记录不稀释分母，重放和重启不改账，回退前拒绝不兼容卷 | [验收](docs/testing.md#长期缓存覆盖) |
| 长期费用趋势 | 追查用量与费用峰值错开的日期 | 本地已验 | 费用图、峰值、保留筛选和分页、JSON | 复用按授权合并的记账额 | 复用既有费用和估算次数 | GET tokens/history | 503、零费用、重启、权限、Edge | 旧归档无法单列估算金额 | P1 | 无 Token 的收费日期仍可见，零费用任务不重新计价，切换仅改变图表指标 | [验收](docs/testing.md#长期费用趋势) |
| 密钥与配置 | 避免误把模型密钥写入可导出字段 | 已有 | 原表单显示错误 | 载入、预览、保存、回滚校验 | 拒绝错误写入 | settings、config/validate、预览 | 启动、HTTP、历史读取 | 仅核对已载入模型密钥 | P0 | 错误、目录和导出无已识别密钥，拒绝覆盖旧状态 | TestConfigCredentialGuardValidationEndpoint、TestConfigCredentialGuardStartupAndHistoricalRotation、TestProviderCatalogCrossPoolFiltering |
| 取消去重 | 停止返修后保留既有 PR | 已有 | 提示、重试、同步、复制防重 | 限定去重范围并核对 PR | 复用任务、PR、调用和费用 | tasks、tasks/bulk、batch、sync | 取消竞态、中断、归档、重启、Edge | 旧版已生成的重复任务须人工核对 | P0 | 已发布或已计费任务不重复建单，取消后的合并经核实才解锁目标 | TestCancelledPublishedCorrectionRetainsBranch、TestCancelledAmbiguousGenerationSurvivesRescan、TestCancelledGoalWaitsForVerifiedMerge、scripts/test-ui.cjs |
| 并发预算 | 等待期间其他任务结算超额 | 已有 | 沿用任务失败提示 | 记账前二次检查 | 拒绝超额登记 | 任务详情 | 双任务顺序控制 | 已发出的请求仍可被上游扣款 | P0 | 取得并发名额后的超额结算阻止登记 | TestBudgetAfterSeatBeforeIntent |
| 历史可见性 | 调整项目授权 | 已有 | 详情和搜索隐藏旧正文 | 关联目标整体复核、阻止调度 | 只保护读取，保留原件 | goals、tasks、state、logs、knowledge、attempts | 重启、查询、拒绝审批 | 自由文本识别有边界 | P0 | 收紧一个步骤后各视图不透露目标正文，不能借其他步骤批准，费用可见 | TestPrivacyGoalScopeAndApproval、TestPrivacySensitiveTextAcrossViewsAndSearch |
| 本地账户 | 团队成员网页登录 | 已有 | 邀请、激活、改密、停用、查找 | 密码校验、限流、会话、编辑版本 | 格式 5，重启后会话失效 | users、auth、access/me | HTTP、重启、并发、Edge | 仅邀请制、上限 100 个本地账户 | P2 | 邀请限一次，降权撤销会话，编辑版本冲突拒写，恢复不复活旧权限 | TestAccountHTTP、TestAccountSchemaValidationAndV4Upgrade、TestAccountRevocationClosesEventStream、scripts/test-accounts.cjs、scripts/test-maintenance.py |
| 提示词库 | 多角色共用指令 | 已有 | 编辑、引用、预览、导入导出 | 校验、解析与冻结 | 配置及其历史 | agents/prompts/preview、settings | HTTP、Edge、重启及回滚 | 仅字面文本，不插值 | P1 | 预览和送到模型的附加指令一致，跨仓权限不能读取模板 | TestPromptTemplatePreviewHTTP、TestPromptTemplateLiveDispatchIsolation、scripts/test-ui.cjs |
| 生成响应丢失 | 防止重复付费 | 已有 | 核账与重试提示 | 写出跟踪、保留已返回用量 | 在途调用与费用 | 任务详情与报告 | 内存连接、真实本机 TCP | 无法确认上游真实结算 | P0 | 已确认发出且结果未知的请求不自动重发，不授权发布 | TestLostResponseStopsPaidRetries、TestUncertainResultReadBoundary |
| AI 拆分需求 | 生成可编辑的计划 | 已有 | 估价、确认、找回、选择和记录 | 规划角色、预算、二次校验 | 64 条回执 | goals/plan | 协议、浏览器、进程恢复 | 只读用户输入，未接入仓库上下文 | P1 | 只确认一次付费，生成不自动排队，过期或未知账单不可自动重发 | TestGoalPlanHTTP、TestGoalPlanningCrashConsumesEstimateOnce、scripts/test-ui.cjs |
| 中断后记账 | 防止自动重发付费请求 | 已有 | 明细、报告、重试 | 调用前登记，完成时原子结算 | 格式 4 | 任务、指标 | 存储故障、重启、并行、跨日 | 无法获知上游实际扣款 | P0 | 登记仅结算一次，不自动重发，保留 PR 关联 | TestCallRecoveryParallelPartialAndCancelled、TestCallRecoveryPreservesPreviousPRAndFeedback、TestUpgradeV3RetainsPlanningReceipt |
| 运行日志 | 查询失败调用 | 已有 | 桌面和移动检索与翻页 | 按身份、仓库和路径过滤 | 复用任务记录 | GET logs | HTTP、浏览器、基准 | 每任务 80 条事件及 100 次调用，手动刷新 | P1 | 过期重查，禁止越权检索，无密钥及完整响应 | TestExecutionLogsHTTP、BenchmarkExecutionLogs、scripts/test-ui.cjs |
| 进程日志 | 从请求定位异常 | 部分 | 可取响应头 | 控制服务、执行器 | Docker 轮转 | X-Request-ID | 进程和 HTTP 测试 | 未集中采集 | P1 | 两个进程均不记录用户路径参数、密钥和业务输入 | TestHTTPTracePrivacyAndAuthorization、TestRunnerTraceRedactsJobAndResult |
| 连续失败保护 | 避免重复返修 | 已有 | 设置与向导 | 基准、补丁和失败阶段校验 | 任务摘要值及次数 | settings | 模型、执行器模拟与重启 | 不判断测试报错语义 | P0 | 相同失败停止，审批重放仍不调模型 | TestRepeatedReviewRestartAndManualRecovery、TestRepeatedFailuresStageSwitchApprovalAndReplay |
| 查询与详情 | 大量历史任务 | 部分 | 摘要、详情和报告分开读 | 游标、条件请求和摘要压缩 | 进程版本 | tasks、state | 并发、权限、浏览器、传输基准 | 看板仍取全部摘要 | P1 | 不可跨授权查阅，失效游标拒绝，旧补丁不可审批 | TestTaskQueryKeysetPagination、TestTaskViewsContentAndScope、TestDashboardSummaryGzip、test-goal-summary.cjs、scripts/test-ui.cjs |
| 批量创建 | 多仓库并行维护 | 已有 | 表格与清单导入 | 原子准入、幂等重放 | 256 批回执 | tasks/bulk | 模拟、并发、浏览器 | 恢复较早备份后需人工核对 | P1 | 断网重试返回相同 ID 和计数 | TestBulkTasksPreviewCommitOrderAndRestart、scripts/test-ui.cjs |
| 仓库策略 | 核心仓库需审批且审查规范不同 | 已有 | 策略、预览、导入及回滚 | 派发隔离、审批复核、反馈分流 | 设置及历史 | settings、两种 preview | 本地模型协议、Edge、恢复 | 不能替换自定义角色或覆盖测试命令 | P1 | 全局约束不放松，热更新不串仓，原审批仍可复核 | TestRepoPolicyRuntimePerRepoIsolation、TestRepoPolicyLegacyAdditionReview、test-repo-policies.cjs |
| 规划建议来源 | 分析只接收所需建议，复审可独立判断 | 本地已验 | 接收模式、依赖提示、试算及任务计划 | 按完成批次过滤并核对输入上限 | 格式 10 保存来源，正文仅在本轮内存中使用 | settings、workflows/preview、tasks/{id} | Go、维护、Edge、离线新旧程序 | 其他输出仍可间接携带内容，未覆盖通用节点映射 | P1 | 遗留配置兼容，空数组重启不丢，主备使用相同范围，重审无建议 | TestAdviceSourcesPersistAndRollback、TestAdviceFromRuntime、test-advice-sources.cjs |
| 生成补丁前的重试 | 恢复首次分析与复核、保留返修意见 | 本地已验 | 原派发计划与诊断 | 按请求失败类型保留阶段 | 原格式 10，重启实测 | 任务详情和手动重试 | 快照 9 例、模型 21 例、上下文与预算 | 不恢复旧版已覆盖的反馈，已结算费用仍保留 | P0 | 故障不覆盖反馈，无法靠重试跳过必需角色 | [阶段回归](docs/testing.md#生成补丁前的重试) |
| 审查故障重试 | 服务恢复后按原条件重试 | 本地已验 | 沿用任务历史与重试 | 区分退回、服务故障和费用拦截 | 保留原反馈，重启验证 | 现有任务重试 | 13 种模拟场景、重启、竞态 | 整单重试可能重复计费 | P0 | 不跳过首轮审查，已有 PR 不丢反馈，真退回走返修 | [审查故障重试](docs/testing.md#审查故障重试) |
| 角色预算边界 | 配置刚好覆盖主备的金额 | 本地已验 | 路由与重审试算 | 计价、派发、结算后复核 | 沿用角色日账本 | settings、workflows/preview | Go、Node、Edge | 未验证真实厂商结算 | P0 | 精确预算可用，少一微美元或余额耗尽时拒绝 | [边界回归](docs/testing.md#角色预算边界) |
| 默认团队每日预算 | 未设路由时按示例报价填写 | 1.108.0 | 设置、路由与向导 | 配置与实跑一致 | 沿用现有日限 | 设置与预检 | Go、Node、Edge | 独立规划的连续扣费另验 | P1 | 恰好足额可执行，少一微美元拒绝 | [验收](docs/testing.md#默认团队每日预算) |
| 连续小额扣费 | 刚好能预留下一次模型调用 | 1.108.0 | 沿用预算和估价 | 调用结算和日账使用补偿求和 | 磁盘金额仍是原字段 | 规划、任务和日限 | Go 全量与竞态、重启 | 已落盘的旧尾差不追溯 | P0 | 保持现有比较精度，足额允许、少一微美元拒绝 | [验收](docs/testing.md#连续小额扣费) |
| 模板角色副本 | 复制角色后再次套用模板 | 本地已验 | 解除标记、提示、默认停用 | 沿用标记识别 | 角色文件及现有版本 | 原设置接口 | Edge、预览与导入导出 | 旧副本保留原指令 | P0 | 保留正文，原角色和副本互不影响 | [复制验收](docs/testing.md#模板角色副本) |
| 里程碑用量 | 核对一次迭代下多个步骤的投入 | 1.109.0 | 展开、筛选、两期、逐笔导出 | 读取可见的里程碑并核对路径 | 沿用已有计划与调用 | state 目标用量可选字段 | Go、Node、Edge、Linux Compose | 未命名或已隐藏的步骤不参与分组 | P1 | 1、3 步合计 6,000 Token，成员变化后停止导出，不泄露名称 | [验收](docs/testing.md#里程碑用量和可见范围) |
| 目标文本保护 | 目标文字与受保护的配置文本重复 | 1.109.0 | 完整、展开、折叠与用量视图 | 解锁后过滤，缓存限单份响应 | 不修改原计划 | goals、state 目标用量 | Go、Linux | 过滤后无法按原文搜索 | P0 | 即使没有回执也不展示受限名称，费用保留 | TestGoalBoardConfiguredText、TestGoalUsageMilestones |
| 目标费用合计 | 确认总费用与步骤及留存是否相符 | 1.109.0 | 看板、目标用量、JSON | 逐步补偿求和、兼容旧字段 | 复用任务计费和账本 | goals 与 state 目标用量 | Go、Node、Edge、Linux | 旧回执无法恢复 | P0 | 23 步 69 笔显示与日账相符，旧字段仍可精确验证 | [验收](docs/testing.md#单步用量与目标费用) |
| 目标单步筛选 | 分析某一步使用的模型 | 1.109.0 | 时段、角色、费用、JSON 和 CSV | 复用可见步骤，缺报限当前步骤 | 格式 10，步骤与回执 | state 目标用量条件读取 | Node、Edge、Linux | 每步最多 100 次留存 | P1 | 同目标不同步骤独立比较，切换步骤取消下载，失效拒绝扩大范围 | [验收](docs/testing.md#单步用量与目标费用) |
| 仓库汇总 CSV | 下载整期或某日、某月的仓库明细 | 1.109.0 | 排行、跨页下载、权限复验 | 复用可见趋势与归档 | 格式 10，浏览器生成文件 | tokens/history 条件读取 | Node、Edge、重启 | 旧归档不可拆分时留空 | P1 | 跨页不遗漏，变更或撤权不导出，重启后 65 次含 1 次归档 | [验收](docs/testing.md#仓库汇总-csv) |
| 多仓小额核对 | 核对团队支出及归档费用 | 1.109.0 | 趋势、费用、报告、角色差额与导出 | 归档、可见账本及服务商分组补偿求和 | 格式 10，仅金额入盘 | tokens/history、state 用量和月度视图、providers | Go、Node、Edge、Linux Compose | 旧卷中已丢失的尾数无法恢复 | P0 | 903 笔跨仓与分期核对一致，真实差额仍拦截 | [验收](docs/testing.md#多仓费用求和与核对) |
| 仓库贡献与两期角色对比 | 区分历史高消耗仓库与近期增量角色 | 1.109.0 | 日月排行、单仓返回、角色差额及翻页 | 沿用两份授权快照 | 现有归档与留存回执 | tokens/history 与 state 用量视图 | Node、Edge、十万笔模拟 | 归档无法还原每个角色 | P1 | 含归档总量可核对，缺报不作零，撤权清空 | [验收](docs/testing.md#token-仓库排行和角色对比) |
| 单仓模板 | 避免给无关仓库引入额外步骤和费用 | 1.109.0 | 范围提示、重新试算、核对后应用 | 校验条件后生成角色和报价 | 沿用设置及版本历史 | workflows/preview | Go、Edge、Linux Compose | 模板一次选一个仓库 | P1 | 非目标仓使用原费用及审批，重建仍生效 | [验收](docs/testing.md#按仓库应用工作流模板) |
| 子角色适用仓库 | 只让指定项目承担额外分析与审查费 | 1.109.0 | 搜索、复制、导入、预览及确认 | 报价、范围校验、实际派发与重审 | 当前设置与历史版本 | settings、settings/impact、workflows/preview | Go、Edge、Linux Compose | 固定角色不支持按仓库启停 | P1 | 不匹配时无额外角色或占用，重启与回滚不扩大范围 | [三仓验证](docs/testing.md#按仓库选择子角色) |
| 工作流试算 | 按来源增补分析、复核并对比费用 | 本地已验 | 范围、执行图、确认及草稿 | 10 个模板，复用来源筛选 | 沿用角色来源、版本与回滚 | workflows/templates、workflows/preview | 90 组合、HTTP、重启、Edge | 同一来源覆盖所有仓库，不能按测试仓库限定 | P1 | 不影响其他来源和固定指令，冲突时禁止覆盖，保留审批 | [按来源应用工作流模板](docs/testing.md#按来源应用工作流模板) |
| 状态恢复 | 容器重建 | 已有 | 故障提示 | 单写锁与校验 | 旧格式分版备份 | state | 重启 | 整库快照写入 | P0 | 拒绝未知版本并保留原数据 | TestStateUpgradeAndRecovery、TestMigrationPreservesLegacyGlobalToken |
| 模型路由 | 按来源、复杂度和费用选择主模型与审查模型 | 已有 | 匹配、导入、超限提示 | 领取时冻结，调用前复核 | 在线覆盖与历史 | settings/state/workflows | HTTP、并发、浏览器 | 启发式分类，估价无法限制上游实际账单 | P1 | 超限回到默认模型，仍超限不派发，不消耗尝试次数 | TestModelRouteAdaptiveLiveHTTPAndFrozenPricing、TestModelRouteAdaptiveSettledOverage、scripts/test-ui.cjs |
| JSON 校验 | 安全迁移和还原 | 已有 | 配置错误反馈 | 字段清单、嵌套检查 | 失败保留原件 | 启动和离线校验 | Go、Python、模糊测试 | 不修复历史损坏文件 | P0 | 拒绝冲突拼写，保留不同大小写的路径 | TestStorageAmbiguousInputNeverRewritten、TestStorageFieldManifest、scripts/test-maintenance.py |
| 适配器异常 | 单次模型内部错误 | 已有 | 复用估算标记和手动重试 | 调用边界捕获 panic | 复用在途账本 | 任务详情 | 故障注入、取消、并行 | 普通网络超时仍遵守主备策略 | P0 | 原始异常不落盘，其他任务无影响，不重复调用 | TestModelPanicParallelReviewPreservesOtherTask、TestModelPanicSettlementStorageFault |
| 仓库路径 | 限制代码上下文 | 已有 | 向导及只读详情 | 过滤、重放复核 | 部署与路径指纹 | config/validate | 跨重启 | GitHub 整仓下载，自由文本可能有间接引用 | P0 | 排除内容不进入模型文件及测试目录 | TestPathPolicySnapshotSandboxAndModels、TestPathPolicyDeploymentNarrowing |
| 仓库授权 | 多团队分工 | 已有 | 勾选、签发及撤销 | 资源范围校验 | 格式 3 | access、业务接口 | 双仓、迁移、浏览器 | 共享平台总量，无组织隔离 | P0 | 跨仓读写及混合批次全部阻断 | TestScopedTokenCannotCrossRepositories、TestRepositoryGrantPersistence |
| 设置 | 参数误改 | 已有 | 比较与回滚 | 并发版本 | 20 版 | settings | 重启及浏览器 | 不能跨部署强行回滚 | P0 | 拒绝过期请求 | TestRollbackAndPreview |
| 预算 | 控制支出 | 部分 | 在线限额 | 四级准入 | 即时结算 | state/settings | 跨日和取消 | 上游未报用量可能有偏差 | P0 | 中断后保留已计费用 | TestCallSurvivesInterruptedAttempt、TestAllowancePaidShutdownConsumesAttempt |
| 服务商 | 按角色选模型 | 部分 | 向导和目录 | 三协议、主备 | 部署文件 | models | 回环测试 | 能力发现、真实权限 | P0 | 协议正确、拒绝串钥 | TestNativePlanProposeAndReview、TestFailoverAndNativeReview |
| 沙箱 | 执行不可信测试 | 已有 | 向导 | 私有套接字 | 部署资源限制 | 内部 | Linux 容器 | 需要隔离主机 | P0 | 断网并限制命令，失败阻止发布 | TestRunnerDocker、TestLinuxSandbox |
| PR 身份 | 旧仓库迁移、同名替换 | 已有 | 任务预览、二次确认 | ID 匹配、审批失效、终态复核 | 格式 8 私有映射与审计 | tasks/{id}/identity、preview | 回环 TCP、并发、重启、Edge | 旧任务需可信外部记录，真实 GitHub 未验 | P0 | 替换后拒绝同步与返修，竞态只保存一次，未确认不写分支 | TestPullIdentityHTTP、TestPullIdentityCompetingConfirmations、TestPullIdentityDurableGuard、test-pr-identity.cjs |
| GitHub 等待 | 共享 API 额度不足 | 已有 | 诊断时间 | 客户端共享、调度延后 | 事件及任务下次执行时间 | metrics、diagnostics | 并发、模拟协议、重启 | 进程共享窗口重启清空 | P0 | 未付费预检与投递保留次数，已付费记录不可丢失 | TestRateLimitSharedAcrossWorkersNoReplay、TestRateLimitDefersWebhookWithoutSpendingRetry、TestRateLimitUnpaidPreflight、TestRateLimitAfterPaymentKeepsPublicationJournal |
| 发布恢复 | 网络中断或服务重启 | 已有 | 详情提示、重试说明、历史结果 | 分步保存、只读确认、身份和提交校验 | 格式 6 私有进度 | tasks/{id}、retry | 本机 TCP 断线、重启、Edge | 未发送和结果未知均需保守处置，实仓待验 | P0 | 不重复写 PR，拒绝他人 PR，不重复扣费 | TestLostResponseGitHubPublication、TestTrackedTerminalAfterInterruption、TestPublicationProofUpgrade、test-publication-volume.cjs |
| 发布 | 维护一个 PR | 部分 | 详情 | App/PAT 与重放 | 完整发布日志 | sync | 丢响应 | 签名提交分支和实仓未验 | P0 | 保留人工编辑，复用原 PR | TestPublicationRecovery、TestManagedBodyKeepsHumanEdits |
| 审批 | 核对差异 | 已有 | 退回和批准 | 独立权限 | 待发布内容 | decide | 模拟与浏览器 | 实仓待验 | P0 | 旧审批失效，批准不重调模型 | TestApprovalReplayAndPRRevision |
| Linux | 独立服务器 | 部分 | 向导 | 控制面和执行器 | 命名卷 | 就绪 | 离线双架构启动、Docker 与 Compose | ARM64 实机待验 | P0 | 重建与回滚后保留任务 | scripts/test-linux.sh、scripts/test-prebuilt.sh、.github/workflows/compose.yml |
| 镜像发布 | 预览指定提交或安装正式版 | 部分 | Actions 摘要 | Buildx、Skopeo、Docker 回拉 | GHCR 版本与摘要 | push、GitHub Release | 发布规则、双架构构建、匿名下载 | 首次正式发布与 latest 待验 | P1 | 三镜像双架构摘要一致，试跑无写入，预览与旧版重跑保留最新标签 | scripts/test-release-images.py、.github/workflows/release-images.yml |
| 缓存计价 | 主备路线按量计费 | 已有 | 角色与报表 | 协议归一化 | 用量与费用 | settings/metrics | 模拟 | 无主动缓存或实账核对 | P0 | 不重复计价 | TestCacheAccountingHistoryAndDiagnostics |
| 角色限流重试 | 审查服务短暂限流 | 已有 | 设置、向导、试算、历史、服务商 | 共用时限、预算、退避后核对 | 格式 8 配置和调用可选字段 | settings、workflows/preview、tasks、logs、providers、metrics | TCP、重启、竞态、Edge、CLI | 等待占用并发名额，第三方拒绝请求计费待验 | P1 | 不重复规划和编码，不对不确定响应重发，限流次数可追溯 | TestRateLimitRetriesNativeProtocols、TestAgentRateLimitReviewDoesNotReplayPlanningOrCoding、TestAgentRateLimitRecheckBeforePaidRequest、test-rate-limit-retries.cjs |
| 角色管理 | 组织多角色 | 部分 | 复制、模板、导入导出 | 四个固定槽和六个自定义槽 | 配置历史 | settings | 协议、浏览器 | 模板按阶段执行，非独立工具，费用随槽位 | P1 | 调用使用已保存模型及价格 | TestTeamDispatchReviewVetoAndRepair |
| 工作流 | 独立质量复核 | 部分 | 依赖和路线预览 | 并行、条件、重试 | 配置和调用记录 | settings | 并发 | 子工作流、任意节点恢复和通用变量映射 | P1 | 否决阻断、并发可取消 | TestOrchestrationParallelCallsAndVeto |
| 审查输入上限 | 审查模型无法容纳补丁 | 已有 | 任务详情区分预算与上下文，提示恢复方法 | 比较当前角色实际可用空间，复测后仍检查实际请求 | 格式 10 可选字节数与候选摘要 | tasks/{id} 的 review_retry.context_blocked、review-retry | 模型替身、重启、维护工具与浏览器 | 未计量的旧补丁仅能提前检查固定内容 | P0 | 不丢原始 CI 意见，无法执行时不收费，调整后须重新确认 | TestReviewContextRetainsEscapedPatchAcrossRestart、TestReviewContextRetiresImpossibleGrant、TestReviewContextRetryPhaseExistingPR、test-review-volume.cjs |
| 单次重审 | 独立审查服务不可用 | 已有 | 设置、任务详情、历史与审计 | 单次领取、复测、全组重审与人审 | 格式 9，最多 32 份私有补丁 | tasks/{id}/review-retry | 模拟模型、HTTP、Edge、重启、竞态与 AMD64 Docker | 已发布 PR 和其他阶段不能复用 | P1 | 不重复编码，拒绝重复确认，过期、复测失败、收费未知均不能自动发布 | TestReviewRetryDocker、TestReviewRetryRestartsAndRechecksAllReviewers、TestReviewRetryHTTP、TestReviewCandidateCapacityNeverRequeuesPaidWork、test-review-volume.cjs |
| 云端审查请求被拒 | 复用已经测试的补丁 | 已有 | 管理员确认前核对角色和预留 | 逐分支检查、重新报价与强制人审 | 沿用格式 10 单次候选 | tasks/{id} 的 review_retry.plan | HTTP、权限、重启与浏览器 | 结算后保存候选前强制退出可能没有补丁，云账户未验 | P0 | 禁止混合拒绝、未知账单重用，费用与实际审查路线一致 | TestAgentSDKRejectedReviewRetainsTestedPatch、TestReviewQuotePlanMatchesGrant、TestSDKReviewRetryHTTP、test-review-volume.cjs |
| 任务中心 | 批量运维 | 部分 | 标签、复制、暂停和筛选 | 互斥、重试 | 格式 3 | tasks/batch | 浏览器及重启 | 审查以外的阶段重试和看板全量摘要 | P1 | 暂停保留退避与依赖 | TestTaskPauseRespectsDelayPriorityAndRestart、TestTaskPauseAtomicBatchAndDuplicates |
| 定时扫描 | 每轮限制新任务数 | 已有 | 创建、编辑、继承预览、冲突恢复 | UTC 五段 Cron、扫描后去重计数 | 格式 10 整组分钟和单项上限 | schedules | 并发、取消、重启、Edge、回退 | 不补跑错过时段，限额不控制其他来源 | P1 | 同分钟只扫一次且按最严值，重启、删除与修改不能重复领取 | TestScheduleLimitAtAdmission、TestScheduleLimitCoalescedAndDurable、TestScheduleLimitHTTP、test-schedule-limits.cjs |
| 目标前置文件 | 子任务选取当前源码 | 已有 | 工作流、向导、详情与调用 | 合并身份校验、同分排序和请求计数 | 格式 9 可选字段 | settings、tasks/{id}、logs | 协议、恢复、权限、Edge | 当前限直接依赖，不能证明模型引用了内容 | P1 | 不传历史正文，优先项不扩大窗口，计数与实际请求一致 | TestGoalContextUsesNewSnapshotAfterDependencyMerge、TestGoalContextWireAndUsage、TestGoalContextHTTP、test-goal-context.cjs |
| 长期目标 | 分阶段交付 | 部分 | 手工、清单和模型拆分 | 依赖图 | 目标与任务 | goals/preview、goals/plan | 并发、重启 | 随仓库变化跨轮调整 | P1 | 预览不入队，前置 PR 合并再派发 | TestPreviewOutline、TestGoalLiveRequiresMergedPR |
| Issue 费用保护 | 防止对关闭或撤标的需求继续消费 | 已有 | 任务来源、扫描设置 | 单项读取、并行阻止、去重与模型重发 | 格式 10 任务与调用账本 | tasks/{id}、settings | GitHub 模拟、回环、重启、竞态、浏览器 | 摘录外修改、同名仓库替换、外部请求发出后的变化无法完全识别 | P0 | 授权失效后拦截后续调用，已计费的任务不重扫，不妨碍发布核对 | TestCheckIssueMatchesScan、TestIssueGuardDenialBeforeResend、TestIssueConcurrencyParallelRoles、scripts/test-issue-source.cjs |
| 仓库与发现 | Issue、CI、FIXME | 部分 | 多仓向导 | 七类来源 | 仓库限额 | scan | 受控 GitHub | OAuth、自动发现、依赖更新 | P1 | 不重复创建，文档任务不能改实现 | TestDiscoveryDocumentationBoundary、TestCIScanner |
| 返修前核对 | CI 重跑、审查撤销、排队期间合并 | 已有 | 重试确认、任务详情、执行历史 | 当前反馈复查、混合条件与人工处理 | 格式 6 可选字段 | sync、retry、attempts | 模拟 GitHub、并发、重启及 Edge | 读取次数增加，实际平台额度待验 | P0 | 过时反馈不触发付费，人工意图只用一次，合并证据不全不解锁目标 | TestPublishedPRIdentityAndDependentAdmission、TestRepairChecksBeforeSpend、TestRepairWaitRevalidation、TestStatusRechecksBeforeRepair |
| PR 跟踪 | 批量维护、查找归档任务 | 部分 | 合并请求、详情 | 本地分组、过滤、分页、轮询 | 任务、分支、SHA、PR | pulls、sync | HTTP、权限、浏览器、千条分页 | 只覆盖本地关联记录，远端关闭与自动合并未开放 | P1 | 搜索和统计不暴露受限历史，错链退为纯文本 | TestPullQueryHTTP、TestPullQueryOrder、scripts/test-pulls.cjs |
| 失败返修核对 | 原 PR 已由维护者合并 | 已有 | 核对原 PR | 复核权限与数字身份、持久化终态 | 格式 10 原字段 | sync check_failed | 竞态、重启、模拟 GitHub、浏览器 | 需要原提交不变且身份已核实，未连实仓 | P0 | 无额外模型调用、PR 写入或尝试，合并才解锁目标 | TestSyncFailedPRTerminal、TestSyncFailedPRHTTP、scripts/test-publication-volume.cjs |
| 看板与详情 | 跟踪执行 | 部分 | 调用分析、日志、Diff | 按需查询 | 8 轮及 100 次调用 | state/attempts | 浏览器、重启 | 长期费用汇总、历史截断 | P1 | 真实任务刷新、历史权限与移动端操作 | scripts/test-ui.cjs、TestAttemptLifecycleAndReadScope |
| 凭据轮换 | 服务商限流 | 已有 | 导出变量名 | 拒绝后换钥 | 部署秘密 | models/diagnostics | 协议模拟 | 切换统计不跨重启 | P1 | 不把密钥值带入导出和日志 | TestModelPoolsAccountingAndFallback |
| GitHub Webhook | 触发仓库复查 | 已有 | 部署侧配置 | 签名、有界重试 | 最多 256 条 | hooks/github | 模拟 | 无实仓投递验证 | P1 | 重复信号不重排，拒绝伪造 | internal/web/webhook_test.go |
| 实时刷新 | 多人同步 | 已有 | SSE 与轮询 | 失效提醒 | 版本仅进程内 | events | 浏览器及流测试 | 变更时看板取全部摘要 | P2 | 撤权断开，未变化返回 304 | TestEventStreamAndConditionalSnapshots |
| 知识库 | 检索代码与经验 | 部分 | 文件、符号、历史 | 范围约束 | 按仓快照 | knowledge | 过滤、分页 | 反馈学习与上下文压缩 | P1 | 路径收紧后旧索引不可访问 | TestKnowledgeIndexPersistenceScopeAndPrivacy |
| 身份与权限 | 团队协作 | 部分 | 账户、令牌和审计 | 三种委派角色 | 摘要、授权事件 | users、auth、access | 撤销、越权 | 组织、项目隔离、MFA、第三方登录 | P2 | 读者不可审批或查看凭证 | TestAccessAuthorization |
| 请求防护 | 旧客户端升级 | 部分 | 提示错误 | 版本、限流 | 进程窗口 | v1 | 严格解码 | 代理共享地址限额 | P2 | 新旧路径权限一致 | TestAPIVersionGuard |
| 存储与 Worker | 多节点 | 部分 | 就绪 | 进程内 | JSON | readyz | 离线 | SQL 索引、租约及心跳 | P2 | 失联停止派发 | TestReadinessBlocksDispatch |
| 监控 | 排障 | 部分 | 任务日志 | Prometheus | 日计数 | metrics | 授权、恢复 | 持久告警、主机资源 | P2 | 指标无密钥，反映实际状态 | TestMetricsAuthAndLiveChanges |
| 通知 | 处理事件 | 部分 | 消息与个人订阅 | 身份隔离 | 偏好与已读 | inbox | 模拟与浏览器 | 缺少外部渠道，未发真实消息 | P2 | 只能写本人偏好，撤销时清理 | internal/web/inbox_test.go |
| 前端通用 | 跨设备访问 | 部分 | 导航、快捷键、主题 | 静态资源 | 本地偏好 | — | Edge 与 Chrome | 多语言及全站无障碍 | P3 | 桌面和移动可操作 | scripts/test-ui.cjs |
| 规模质量 | 百仓长期运行 | 部分 | — | 摘要和分页基线 | 未测 | 条件请求 | 1000 任务 | 长稳吞吐与容灾 | P3 | 发布可复现压力基准和恢复时间 | BenchmarkDashboard |
