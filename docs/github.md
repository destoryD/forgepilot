# 接入 GitHub

ForgePilot 使用 GitHub.com REST API，支持在同一次安装授权下管理多个仓库。`demo` 模式不访问 GitHub。第一次接入建议选一个已有提交、已启用 Issue、支持创建草稿 PR 的测试仓库。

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

**也可注入单个 GitHub 令牌** `FORGEPILOT_GITHUB_TOKEN`。它优先于 App 配置，程序不会自动续期。确保令牌能调用上表涉及的接口，部分个人令牌无法读取 Checks。不要将 GitHub 令牌填入控制台或模型配置。

## 第一次验证

1. 将 [配置示例](../config.example.json) 复制为本机配置，填写目标仓库、基准分支、允许修改的路径、可离线运行的测试镜像和命令、实际模型地址及费率。为控制成本，先设 `"scanners": ["issue"]`、`"workers": 1`、`"daily_prs": 1` 和 `"scan_minutes": 0`。
2. 按 [README](../README.md) 注入独立的控制台令牌 `FORGEPILOT_TOKEN` 和模型凭证 `FORGEPILOT_MODEL_KEY`。先执行 `go run ./cmd/forgepilot -config config.json -check`。这一步仅验证配置结构，不会连接 GitHub、模型或 Docker。
3. 在目标仓库新建一个可用单元测试复现的 Issue，标注配置中的 `issue_label`，默认为 `forgepilot`。使用 `go run ./cmd/forgepilot -config config.json` 启动后手动扫描。扫描真实仓库会启动任务，可能产生模型费用并创建草稿 PR。
4. 从任务详情进入草稿 PR，检查变更和 CI。需要返修时，在 GitHub 上对当前提交正式提交 **Request changes**。普通讨论评论不会触发返修。按 `poll_minutes` 等待轮询。如果已达重试上限，请人工检查。最终由维护者决定是否合并。

## 发布和故障恢复

每个任务使用固定的 `forgepilot/` 分支，默认创建草稿，由维护者审阅、合并。请预留这个分支前缀，保留仓库保护与审批规则。返修会用最新基准重建完整改动，以上一次任务提交和当前基准为双亲，沿原分支[非强制快进](https://docs.github.com/en/rest/git/refs#update-a-reference)。只允许线性提交的分支无法进行这种返修。

发布前，服务在私有状态文件中保存经验证的变更、基准提交、预期分支头、PR 编号及准备时间。重试时复用这份记录。为防止[创建提交](https://docs.github.com/en/rest/git/commits#create-a-commit)的响应丢失后因时间不同而生成多个 Git 对象，作者和提交者固定为 `ForgePilot <automation@forgepilot.invalid>`，时间固定为准备时间。这种提交不具备 [GitHub App 自动签名](https://docs.github.com/en/authentication/managing-commit-signature-verification/about-commit-signature-verification#signature-verification-for-bots)。需要强制签名的任务分支暂不支持，接入前请核对仓库规则。

| 现场 | 行为与处理 |
| --- | --- |
| 分支或 PR 已创建，客户端未收到确认 | 重新读取 GitHub。只有任务标记、树和有序父提交匹配时才沿用现有提交。已创建的 PR 可以在基准前移后重新关联。 |
| 返修已推送，描述更新失败 | 重试时补写原 PR 描述。HTML 注释记录该段对应的提交和摘要。保留维护者备注、被人工改写的段落和旧版本无标记的描述。 |
| 返修产生与当前 PR 完全一致的树 | 停止本轮自动返修，不创建空提交。检查 CI 环境、需求和反馈，再决定是否重试。 |
| 基准在更新任务分支前变化 | 丢弃过期的发布记录，剩余次数允许时基于最新快照重做。启用人工审批后，新补丁仍需再次审批。 |
| 初次推送分支后、创建 PR 前基准变化 | 保留发布记录并中止。维护者需在 GitHub 核对未发布的任务分支，确认是否需要基于最新代码单独重新执行。 |
| PR 关闭、改向、编号变化、来源仓库不符或分支遭外部修改 | 停止自动更新，核对 GitHub 上的分支历史和目标 PR。不会强推、重新打开或接管其他 PR。 |

GitHub 的分支与 PR 分属不同 REST 请求。服务在写入前后复核状态，但无法与其他客户端原子地锁定分支或描述。请避免同时编辑正在发布的分支和 PR 正文。

## 行为和限制

- **来源和保密**。归档固定到基准分支的提交 SHA。服务会读取仓库快照，项目路径限制控制可修改的文件，并不限制 GitHub 凭证的实际权限。文件名和常见密钥格式过滤无法识别所有敏感内容。应仅接入允许相关模型服务处理的代码和反馈。在授权任务前审查外部 Issue，并核对 CI 是否会向同仓库分支暴露生产凭证或执行自动部署。
- **仓库大小**。压缩包最多 50 MiB、40,000 条目，候选普通文件累计展开上限 128 MiB。忽略软链接、非 UTF-8 或含 NUL 的文件、超过 1 MiB 的单文件、`.github` 及常见凭证路径等。可用文本合计最多 20 MiB。不展开子模块，测试只使用过滤后的快照。GitHub 返回被截断的 Git 树会阻止发布。
- **路径与脱敏**。拒绝目录大小写冲突、文件与目录同名、Windows 保留设备名等不安全路径。识别到常见密钥、私钥段的文件会被过滤，Issue 标题、正文、审查及 CI 摘要中的匹配内容会替换为 `[redacted]`。发布前还会检查补丁和 PR 标题、正文。
- **轮询范围**。每轮读取最多 500 个带标签的开放条目并排除 PR。每个 PR 最多读取 500 个审批记录，达到上限需人工检查。反馈只取当前提交的正式修改请求及对应行评论（最近 100 条内）。[Check Runs](https://docs.github.com/en/rest/checks/runs#list-check-runs-for-a-git-reference) 按提交分页读取，最多 500 项。超出上限则报告错误。另取 GitHub 汇总状态和前 100 个传统状态详情。开放状态不代表已通过 CI。GitHub 权限、频率限制或网络故障会影响轮询，需检查服务日志。
- **本地回归**。`go test ./internal/forge -count=1` 使用进程内模拟 GitHub，覆盖 App 鉴权与失效、快照筛选、Issue、审批、跨页 CI 失败、草稿 PR 的创建与返修。`TestPublicationRecovery` 模拟五处写入成功后丢失响应，并从序列化的发布记录重试。`TestPublicationConflicts` 检查并发修改和无进展返修。未使用真实凭证，未向外部仓库写入。这些测试无法证明特定仓库的分支规则或权限与上述配置一致。
