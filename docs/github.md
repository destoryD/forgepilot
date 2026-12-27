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
4. 通过服务的密钥管理工具注入以下环境变量。程序会用私钥签署 JWT，获取[短期安装令牌](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-an-installation-access-token-for-a-github-app)，在到期前两分钟内按需刷新。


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

## 行为和限制

- **来源和保密**。归档固定到基准分支的提交 SHA。服务会读取仓库快照，项目路径限制控制可修改的文件，并不限制 GitHub 凭证的实际权限。文件名和常见密钥格式过滤无法识别所有敏感内容。应仅接入允许相关模型服务处理的代码和反馈。在授权任务前审查外部 Issue，并核对 CI 是否会向同仓库分支暴露生产凭证或执行自动部署。
- **仓库大小**。压缩包最多 50 MiB、40,000 条目，候选普通文件累计展开上限 128 MiB。忽略软链接、非 UTF-8 或含 NUL 的文件、超过 1 MiB 的单文件、`.github` 及常见凭证路径等。可用文本合计最多 20 MiB。不展开子模块，测试只使用过滤后的快照。GitHub 返回被截断的 Git 树会阻止发布。
- **分支保护**。请预留 `forgepilot/` 分支前缀，避免要求该前缀只能线性提交。每次更新从最新基准快照重建完整改动，必要时以旧任务分支和最新基准为双亲创建合并提交，沿原分支快进。拒绝强推、删除文件、覆盖外部修改、重开已关闭的 PR 或在基准已过期时发布。请求中断后，若已推送提交的树、提交信息和父提交完全匹配，可以复用。提交不匹配时需要人工核对。
- **轮询范围**。每轮读取最多 500 个带标签的开放条目并排除 PR。每个 PR 最多读取 500 个审批记录，超过上限需人工检查。反馈只取当前提交的正式修改请求及对应行评论（最近 100 条内）。检查读取前 100 个最新 Check Runs 和 GitHub 汇总状态。开放状态不代表已通过 CI。GitHub 权限、频率限制或网络故障会影响轮询，需检查服务日志。
- **本地回归**。`go test ./internal/forge` 使用进程内模拟 GitHub，覆盖 App 鉴权、快照筛选、Issue、审批、检查失败和草稿 PR 的创建与返修，不使用真实凭证。
