# 接入 GitHub

ForgePilot 使用 GitHub.com REST API，支持在同一次安装授权下管理多个仓库。`demo` 模式不访问 GitHub。第一次接入建议选一个已有提交、已启用 Issue、支持创建草稿 PR 的测试仓库。

## Issue 读取权限

实仓从 Issue 派发任务时，保留 [Issues 读取权限](https://docs.github.com/en/rest/issues/issues?apiVersion=2022-11-28#get-an-issue)。每次发送模型请求前与新建发布记录前会读取单条 Issue。人工批准后重新派发未写入分支的 `ready` 记录前，也会[复核来源](discovery.md#批准后核对-issue)。检查不写评论、不修改标签，也不关闭 Issue。详见[来源失效时的处置](discovery.md#调用模型前核对-issue)。

## 查找关联的合并请求

侧栏「合并请求」或 `#/prs` 可以搜索标题、任务 ID、仓库名、PR 号或关联 Issue 号。点击标题看本地任务，点击编号打开 GitHub。刷新只会重新读取本地记录。要获取远端进展，使用任务详情里的同步或核对操作。编号链接仅指向对应仓库、对应编号的标准 GitHub 地址。

| 分组 | 本地依据 |
|---|---|
| 跟踪中 | 已绑定数字身份的 pr_open，或演示生成的模拟 PR |
| 需关注 | 有 PR 编号，仍在排队、运行、待审批、返修失败、取消，或缺少身份绑定等 |
| 已合并、已关闭 | 任务已记录对应终态 |

一个任务一条记录，默认包含归档。这里只能查找由本系统记录、当前可见的 PR。旧版编号不支持详情的记录仍可查看摘要。「跟踪中」不保证实时状态、测试成功或具备合并权限。任务看板的「已提 PR」仅按 pr_open 筛选。

### 返修失败后核对原 PR

打开「需关注」中的失败任务。如果原 PR 已绑定身份且没有待核对的发布进度，操作员可点击「核对原 PR」。服务只查询该 PR，复核仓库与 PR 数字身份、头分支和提交、目标分支。若结果为已合并或已关闭，任务转为对应状态，仅保留最后发布过的文件列表。失败补丁不会变成已合并内容。原 PR 仍开放时任务保持失败，便于继续排查。只有合并会满足长期目标的前置依赖，后续任务按现有调度与预算规则执行。

核对不会调用模型、读取 CI 与审查反馈或写入 GitHub。若原分支已被他人更新、目标不一致或权限变化，先在 GitHub 核对真实内容，系统不会自动认领变更。常规轮询和 Webhook 不会执行此操作。

## 核对旧 PR

1.19 起，实仓发布成功时同时保存仓库 ID、PR ID、PR 编号和提交。仓库名称和 PR 编号可能在同名新仓库中再次出现。已绑定的 ID 不可在线替换。发现不一致时暂停对该 PR 的自动处理，请先查明 GitHub 上的变更。

旧版没有保存数字 ID 的普通 PR 不能直接同步、返修或审批发布。界面只对能继续核对的任务提供入口。旧发布进度不明确时仍按原来的发布恢复规则处理。

1. 使用部署管理员令牌，完成可能存在的还原核对。打开已启用仓库的任务详情，选择「核对 PR 身份」。预览只查询当前 PR。
2. 对照原始发布时保存的 GitHub API 响应、可信备份或审计记录。逐项检查仓库 ID、PR ID、目标分支、任务分支、提交 SHA 和 PR 状态。单凭当前页面的同名仓库和 PR 编号无法证明原身份。缺少证据时取消操作。若 PR 已合并或关闭，先退回尚待审批的旧补丁，再重新核对。
3. 确认后服务再次查询 GitHub。配置、原任务或远端内容变化时需重新预览。确认只更新本地记录并写入审计。若已合并，依赖任务可能开始执行。
4. 已排队的返修会单独暂停，核对后按需恢复。旧待审补丁会使用新的审批编号。已核对身份的历史发布进度继续按原进度对账。身份确认不会重发任何 PR 写入。

## 请求限流

按 [GitHub REST API 限流说明](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#exceeding-the-rate-limit) 处理 429 和有明确限流证据的 403。普通权限不足不会触发全局等待。优先使用 Retry-After 和额度耗尽时的重置时间，取较晚者。缺失有效时间时首次等一分钟，连续触发时指数退避至一小时。成功响应耗尽最后一次额度时保留结果。

同一实仓客户端的请求共享等待时间。等待期间不主动探测 GitHub，诊断页显示可重试的 UTC 时间。扫描与轮询等待后续触发，Webhook 和尚未调用模型的普通任务预检可保存下次时间并保留尝试次数。已调用模型或正在重放的发布沿用既有计费和发布保护。

从 1.43 起，管理员可在「模型与预算」中查看截止时间。多个响应并发到达时采用较晚的时间。使用原数据卷重启或替换凭据仍沿用已保存的截止时间。只保存时间，不记录响应内容和账号信息。连续退避的次数不会跨进程保留。独立迁移 JSON 快照不会带入共享时间，已保存的单任务和投递时间仍然有效。详见[同卷重启与备份](deployment.md)。

## 选择凭证

**长期运行推荐 GitHub App。** 在 [GitHub App 注册页](https://github.com/settings/apps/new) 为自己的账号或组织创建专用 App。主页可以填项目主页。服务通过定时轮询接收状态，无需公网回调地址，可取消 Webhook 的 Active 选项。参见 [GitHub 注册步骤](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/registering-a-github-app)。

| Repository permissions | 访问级别 | 目的 |
| --- | --- | --- |
| Contents | Read and write | 下载快照、构建 Git 对象、创建和快进任务分支 |
| Pull requests | Read and write | 创建草稿 PR、更新描述、获取审查与合并状态 |
| Issues | Read-only | 读取带指定标签的 Issue |
| Checks | Read-only | 读取任务分支最新检查结果 |
| Commit statuses | Read-only | 读取传统 CI 状态 |
| Metadata | Read-only | GitHub 自动授予的仓库元数据访问权 |

1. 点 **Install App**，使用 **Only select repositories** 授权目标仓库。不要授予管理员、Secrets、Workflows 权限或主分支保护豁免。
2. 记录 App 设置页上的 App ID 和安装详情 URL 中的 Installation ID。例如 `/settings/installations/12345` 对应 `12345`。两者不同。
3. 在 App 设置页生成私钥，把 PEM 文件保存在仓库、工作区和共享卷之外，限制为仅服务账号可读。
4. 通过服务的密钥管理工具注入以下环境变量。程序会用私钥签署 JWT，获取[短期安装令牌](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-an-installation-access-token-for-a-github-app)，在到期前两分钟内按需刷新。若 GitHub 提前返回 HTTP 401，服务会丢弃该安装令牌。读取请求可换新令牌再试一次，写入请求则交由任务的发布记录恢复。个人令牌失效时需由管理员轮换。


```sh
export FORGEPILOT_APP_ID=1234
export FORGEPILOT_INSTALLATION_ID=12345
export FORGEPILOT_PRIVATE_KEY_FILE=/run/secrets/forgepilot-app.pem
```

**也可注入单个 GitHub 令牌** `FORGEPILOT_GITHUB_TOKEN`。程序不会自动续期。从 1.32 起，令牌和 App 配置互斥。选择令牌或其 `_FILE` 时，请清空 `FORGEPILOT_APP_ID`、`FORGEPILOT_INSTALLATION_ID`、`FORGEPILOT_PRIVATE_KEY_FILE` 三项。选择 App 时清空两个令牌变量。私仓建议使用 GitHub App 并授予 Checks 和 Commit statuses 读取权限。[细粒度 PAT 的限制](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens)包含不支持 Checks API。[私仓读取检查运行](https://docs.github.com/en/rest/checks/runs#list-check-runs-for-a-git-reference)要求传统 PAT 具备范围较大的 `repo` 权限。只读分支诊断成功不能证明能读取检查。读取检查失败时，开放 PR 的同步会报错，自动返修在调用模型前停止。不要将 GitHub 令牌填入控制台或模型配置。

## 第一次验证

1. 将 [配置示例](../config.example.json) 复制为本机配置，填写目标仓库、基准分支、允许修改的路径、可离线运行的测试镜像和命令、实际模型地址及费率。为控制成本，先设 `"scanners": ["issue"]`、`"workers": 1`、`"daily_prs": 1` 和 `"scan_minutes": 0`。
2. 按 [README](../README.md) 注入独立的控制台令牌 `FORGEPILOT_TOKEN` 和模型凭证 `FORGEPILOT_MODEL_KEY`。先执行 `go run ./cmd/forgepilot -config config.json -check`。这一步仅验证配置结构，不会连接 GitHub、模型或 Docker。
3. 在目标仓库新建一个可用单元测试复现的 Issue，标注配置中的 `issue_label`，默认为 `forgepilot`。使用 `go run ./cmd/forgepilot -config config.json` 启动后手动扫描。扫描真实仓库会启动任务，可能产生模型费用并创建草稿 PR。
4. 从任务详情进入草稿 PR，检查变更和 CI。需要返修时，在 GitHub 上对当前提交正式提交 **Request changes**。普通讨论评论不会触发返修。按 `poll_minutes` 等待轮询。如果已达重试上限，请人工检查。最终由维护者决定是否合并。

## 发布和故障恢复

每个任务使用固定的 `forgepilot/` 分支，默认创建草稿，由维护者审阅、合并。请预留这个分支前缀，保留仓库保护与审批规则。返修会用最新基准重建完整改动，以上一次任务提交和当前基准为双亲，沿原分支[非强制快进](https://docs.github.com/en/rest/git/refs#update-a-reference)。只允许线性提交的分支无法进行这种返修。

发布前，服务在私有状态文件中保存经验证的变更、基准提交、预期分支头、PR 编号及准备时间。重试时复用这份记录。为防止[创建提交](https://docs.github.com/en/rest/git/commits#create-a-commit)的响应丢失后因时间不同而生成多个 Git 对象，作者和提交者固定为 `ForgePilot <automation@forgepilot.invalid>`，时间固定为准备时间。这种提交不具备 [GitHub App 自动签名](https://docs.github.com/en/authentication/managing-commit-signature-verification/about-commit-signature-verification#signature-verification-for-bots)。需要强制签名的任务分支暂不支持，接入前请核对仓库规则。

### 发布文件重叠

批量生成的补丁可能同时改动一个文件。打开待审批任务，对照「发布文件重叠」中的任务编号、原 PR 和当前补丁路径，检查有无重复修复或相互覆盖。页面最多列出 8 项，每项预览 5 个路径，需结合双方完整差异判断。实际处理方式如下。

| 看到的情况 | 处理方法 |
|---|---|
| 不同补丁改同一个文件 | 确认范围互不干扰后，审批人可勾选确认并批准。一次只授权一个任务。也可以先合并其中一个，再更新另一项。 |
| 同基准提交、原文件和改动完全相同的待审补丁 | 退回重复的一份，刷新另一份。 |
| 文件路径被另一项当作目录 | 不能批准。等待相关 PR 处理完，或退回后调整路径再生成。 |
| 另一项已获准发布，或远端结果未知 | 先处理已获准的任务，按下表核对进度。只要存在未核对的写入就不能批准另一份。 |
| 有不可见的任务或可见项超过 8 个 | 请管理员核对仓库、分支、路径权限和任务记录，先处理其他任务，不可跳过。 |

检查范围限当前数据卷内同一仓库和目标分支。文件按 Git 路径区分大小写。已发布的 PR 在确认关闭或合并前一直参与比较，取消和归档不能解除保护。返修期间会同时比较原 PR 与候选改动。旧任务缺少已发布路径时采用现存文件列表，可能不完整。检查不会读取 GitHub 上其他人创建的 PR，不能发现不同文件内相互抵触的业务逻辑。合并前仍须读取最新 PR 和 CI。

若并发执行到生成后才发现活动任务占用同一文件或目录，本轮会停止，已经发生的模型调用照常计费。等待另一任务结束，核对后按需重新执行。未发布的争用补丁无法直接重审。

### 查看任务的发布进度

进入任务详情，查看「GitHub 发布待核对」。按任务分支在 GitHub 搜索全部状态的 PR，核对来源与目标仓库、分支、作者、提交和文件变化。若能确认原请求已成功，保留原 PR 的受管正文与 HTML 注释。在原任务点击「重新执行」时，调度器复用已核准的补丁，不再次调用模型。只有当前任务可用操作中包含重试时才能执行。

| 阶段或现场 | 恢复行为 |
| --- | --- |
| 已通过检查，尚未保存具体提交 | 先确认目标分支和 PR 情况。初次发布要求此前没有同名分支或 PR。返修要求仍是同一开放 PR、原作者和原分支头。 |
| 返修尚未尝试写分支，发布时遇到冲突 | 若原 PR 已关闭或合并，系统额外读取 PR 详情，核对数字身份、原始分支头和目标分支。核对通过才记录原 PR 终态并清除未写入的返修，保留其已发生费用。失败仍保留发布记录。 |
| `ref` 已固定提交 | 重新读取精确的提交 SHA、树和有序父提交，核对仓库及当前发布账号。任务分支仍在原位置时可写分支，已经指向本次提交时不重复推送。Issue 任务在写分支和封存 PR 请求前分别复核来源。已撤权时保留提交记录，恢复授权后再重试。 |
| `create` 或 `patch` 创建或更新结果不明 | 不重复发送 PR 写请求。读取所有状态的同分支 PR 列表，要求候选唯一。与[单项详情](https://docs.github.com/en/rest/pulls/pulls#get-a-pull-request)、作者编号、仓库编号、分支、提交和本次受管正文逐一核对。已确认关闭或合并的 PR 可以直接记录终态。 |
| `legacy` 来自格式 0 至 5 的已授权发布 | 旧进度不足以证明是否已发送。保存原补丁，转为失败，锁定重试、取消和归档。请人工核实并在 GitHub 上处理。待审批的旧补丁仍可正常审批。 |
| 返修与原 PR 的树相同 | 停止自动返修，不创建空提交。先检查 CI、需求和反馈。 |
| 基准前移 | 固定提交前可按剩余次数基于新快照重做并重新审批。已固定提交后保留进度，遇到无法安全写入的变化时停止。 |
| 相同来源分支有多个 PR、作者不符、描述被改写或提交不一致 | 保留原记录，停止写入。核实是否有他人提交或人工改动，避免复制任务、强推、删除卷或清理记录来绕过保护。 |

服务对 PAT 查询[当前用户](https://docs.github.com/en/rest/users/users#get-the-authenticated-user)，对 GitHub App 查询[应用身份](https://docs.github.com/en/rest/apps/apps#get-the-authenticated-app)并按应用名称查找对应机器人。返修时若更换发布主体，作者校验可能失败。只读核对仓库时，App 仍可能需要向 GitHub 申请安装令牌。

**保守恢复的限制**　随机标记在写 PR 前保存，写入后随受管正文公开。标记不能替代仓库、账号和提交校验。若在进度保存后、请求发出前断电，系统无法确认写入，后续也不会自动补发。找不到 PR 或正文标记丢失时只能人工核实，目前没有手工解除锁定或强制认领接口。普通返修保留维护者在受管段外添加的备注。

GitHub 的分支与 PR 分属不同 REST 请求。服务在写入前后复核状态，但无法与其他客户端原子地锁定分支或描述。请避免同时编辑正在发布的分支和 PR 正文。

## 没有诊断信息的失败检查

管理员可在「工作流」全局启用 `manual_unexplained_ci`，或在「仓库管理 → 仓库策略」只对指定仓库开启。保存后对下一次同步和即将开始的返修生效。策略仅用于已跟踪的 PR，不影响基准分支上的失败发现。默认关闭，原有 `manual_ci` 仍可要求任意 CI 失败都由人处理。

| 读取到的失败项 | 只开启新规则时的处理 |
|---|---|
| 所有失败项均为无标题和摘要的普通失败、无描述的传统提交状态，或明确为 `startup_failure` | 转到失败任务，保留原 PR，不自动安排模型返修 |
| 有普通失败带标题或摘要、传统失败状态带描述，或任何 `timed_out` | 沿用原有重试、额度和人工审批规则 |
| 同时有审查意见或合并冲突 | 任何适用的人工处理要求都会生效 |
| 读取失败或两次核对结果不一致 | 等待重新核对，不用旧反馈开始付费调用 |

检查名称、注释数量以及成功检查的输出均不能说明失败原因。只有 `startup_failure` 明确表示启动失败。标题或摘要可能只包含笼统提示，系统不会据此判断代码是否有问题。此策略不额外读取 Actions 日志、错误注释或拉取新的权限。

先打开 GitHub 对应提交的失败检查，核对运行步骤、日志和注释。如果只是运行环境有误，处理环境后在 GitHub 重跑检查。确认代码需要改动时，操作员可以[主动返修原 PR](task-controls.md#主动返修原-pr)。授权只对下一次派发生效，仍受仓库范围、提交身份、预算与审批限制。

## 返修前核对

GitHub 可能在开放 PR 上给出临时合并提交，`mergeable` 也可能暂时未知。ForgePilot 以[PR 详情](https://docs.github.com/en/rest/pulls/pulls#get-a-pull-request)核对分支和当前提交。已合并需要明确的合并标志、关闭时间、合并时间与合并提交。身份不明或状态矛盾时，不解锁依赖该 PR 的目标步骤。

- 对开放 PR 核对当前提交的[正式审查](https://docs.github.com/en/rest/pulls/reviews#list-reviews-for-a-pull-request)、[检查运行](https://docs.github.com/en/rest/checks/runs#list-check-runs-for-a-git-reference)和[传统状态汇总](https://docs.github.com/en/rest/commits/statuses#get-the-combined-status-for-a-specific-reference)。可能触发返修时再次读取反馈，再取 PR 详情。检查重跑、修改请求撤销或提交变动时，不沿用旧结果。
- 按仓库合并所有适用的人工处理条件。即便首要问题是合并冲突，人工审查要求仍有效。启用人工处理冲突且合并能力未知时，其他失败信号也需人工跟进。
- 自动返修派发后，在调用模型前再次读原 PR。若已关闭或合并则直接记录终态。若触发条件消失则回到跟踪状态。两种情况均计入一次派发，模型调用和写入次数为零。操作员[主动重试](task-controls.md#主动返修原-pr)只适用于下一次派发，仍要核实原分支、提交和基准。
- 不分页时，开放 PR 无反馈通常需要 4 次读取。有返修条件通常需要 8 次，有正式修改要求且需读取行评论时通常需要 10 次。返修前和等待模型名额后会再次核对。分页、凭证更新、仓库快照和后续实际发布另计。上述核对无法锁住远端，其他人仍能在最后一次读取后修改或关闭 PR。

## 行为和限制

- **来源和保密**。归档固定到基准分支的提交 SHA。服务会读取仓库快照，项目路径限制控制可修改的文件，并不限制 GitHub 凭证的实际权限。文件名和常见密钥格式过滤无法识别所有敏感内容。应仅接入允许相关模型服务处理的代码和反馈。在授权任务前审查外部 Issue，并核对 CI 是否会向同仓库分支暴露生产凭证或执行自动部署。
- **仓库大小**。压缩包最多 50 MiB、40,000 条目，候选普通文件累计展开上限 128 MiB。忽略软链接、非 UTF-8 或含 NUL 的文件、超过 1 MiB 的单文件、`.github` 及常见凭证路径等。可用文本合计最多 20 MiB。不展开子模块，测试只使用过滤后的快照。GitHub 返回被截断的 Git 树会阻止发布。
- **路径与脱敏**。拒绝目录大小写冲突、文件与目录同名、Windows 保留设备名等不安全路径。识别到常见密钥、私钥段的文件会被过滤，Issue 标题、正文、审查及 CI 摘要中的匹配内容会替换为 `[redacted]`。发布前还会检查补丁和 PR 标题、正文。
- **轮询范围**。每轮读取最多 500 个带标签的开放条目并排除 PR。每个 PR 最多读取 500 个审批记录，超限或不能确认已读完时需人工检查。反馈只取当前提交的正式修改请求及对应行评论（每次最多检查 500 条）。[Check Runs](https://docs.github.com/en/rest/checks/runs#list-check-runs-for-a-git-reference) 按提交分页读取，最多 500 项。超出上限则报告错误。另取 GitHub 汇总状态和最多 500 个传统状态详情。开放状态不代表已通过 CI。GitHub 权限、频率限制或网络故障会影响轮询，需检查服务日志。
- **本地回归**。`go test ./internal/forge -count=1` 使用进程内模拟 GitHub，覆盖 App 鉴权与失效、快照筛选、Issue、审批、跨页 CI 失败、草稿 PR 的创建与返修。`TestTrackedPublicationRecovery` 和 `TestTrackedTerminalAfterInterruption` 核对网络中断、返修及终态。`TestLostResponseGitHubPublication` 在本机 TCP 测试中验证服务重启及实际写请求次数。未使用真实凭证，未向外部仓库写入。这些测试无法证明特定仓库的分支规则或权限与上述配置一致。
