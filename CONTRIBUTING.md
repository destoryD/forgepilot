# 参与 ForgePilot

修复缺陷时，请说明复现步骤、预期结果和当前行为。涉及模型或 GitHub 时，优先用本地模拟接口复现。请把一组可以独立测试、独立回退的修改放在同一次提交里。

[项目首页](README.md) · [问题列表](https://github.com/destoryD/forgepilot/issues) · [路线图](ROADMAP.md) · [测试指南](docs/testing.md)

## 准备开发环境

项目使用 Go 1.24 或更高版本。主服务只依赖 Go 标准库，控制台资源随二进制文件发布。请从最新的 `main` 创建分支，在自己的克隆中运行以下命令。

```sh
git switch -c docs/quick-start
go run ./cmd/forgepilot
```

打开 [本地演示](http://127.0.0.1:8080)，使用内置仓库验证交互。请勿把本地演示直接暴露到公网。独立测试可以使用 `-data` 指定新的目录。

## 启用提交模板

在仓库根目录执行一次。下面两项设置只作用于当前克隆及其关联的工作树。先检查是否已有自定义模板或钩子，避免覆盖团队配置。

```sh
git config --show-origin --get commit.template
git config --show-origin --get core.hooksPath
```

未配置时，查询没有输出。用下面的命令启用[提交模板](.gitmessage)。

```sh
git config --local commit.template .gitmessage
```

编辑好文件并暂存后，运行 `git commit`，编辑器会打开标题和正文模板。`git commit -m`、`git commit -F` 以及部分图形客户端会跳过模板。

如需自动检查格式，先阅读 [commit-msg](.githooks/commit-msg)。确认没有需要沿用的钩子后再启用。该设置会切换整个钩子目录，已有钩子请保留原目录并单独调用 `sh .githooks/commit-msg "$1"`。校验使用 Git、POSIX Shell 和 awk，Windows 可使用 Git Bash。

```sh
sh scripts/test-commit-message.sh
git config --local core.hooksPath .githooks
```

若之前没有本地配置，可用 `git config --local --unset commit.template` 和 `git config --local --unset core.hooksPath` 分别关闭。已有配置请恢复原值。

## 提交规范

标题采用 Conventional Commits 风格。ForgePilot 要求填写范围和三段正文。中文或英文摘要均可，正文使用下列固定小标题。

```text
type(scope): 摘要

背景
谁在什么情况下遇到什么问题。

改动
说明关键改动和影响范围，必要时附迁移或回退方法。

验证
列出实际执行的检查及结果。无法验证时说明原因和剩余风险。
```

- **标题** 用动词说明结果，建议整行不超过 72 个字符。使用英文括号和冒号，冒号后留一个空格。避免只写“更新”“修复问题”或版本号。
- **范围** 选一个主要模块，以小写英文字母开头，其余字符可用小写字母、数字和短横线。例如 `agent`、`github`、`scheduler`、`web`、`gateway`、`deploy` 和 `readme`。
- **关联与兼容性** 可在正文后空一行附 `Refs: #123`。破坏性变更在冒号前加 `!`，并在末尾用 `BREAKING CHANGE:` 说明影响与迁移方式。示例标题为 `feat(api)!: 调整任务查询的分页参数`。
- **校验范围** 本地钩子检查标题、段落顺序、非空内容及破坏性变更说明。Git 自动合并、自动还原和 autosquash 的临时消息保留原格式。合并前请检查最终提交。此规范适用于本仓库的贡献，ForgePilot 向受管仓库发布的提交沿用各自的发布流程。

| 类型 | 适用改动 |
| --- | --- |
| `feat` / `fix` | 新增能力 / 修复用户可见的缺陷 |
| `refactor` / `perf` | 保持行为的重构 / 性能改进 |
| `docs` / `test` | 文档 / 测试和测试数据 |
| `build` / `ci` | 依赖、镜像或构建 / 持续集成 |
| `style` / `chore` / `revert` | 纯格式整理 / 工程维护 / 手动回退 |

### 完整示例

```text
fix(agent): 在网关拒绝请求后保留原审查阶段

背景
网关错误被当作返修意见，重试时可能跳过仅在首轮执行的审查。

改动
将网关错误与代码审查意见分开处理，保留已有返修反馈。

验证
go test -count=3 -run TestAgentSDKReceiptKeepsReviewPhase ./internal/pilot 通过。
首次与返修场景均重新执行原审查组。
```

## 提交前检查

```sh
git diff --cached --check
go vet ./...
go test ./...
```

| 改动 | 额外检查 |
| --- | --- |
| Go 代码 | 对修改的文件运行 `gofmt`。涉及并发时运行 `go test -race ./...` |
| 界面 | 使用真实浏览器检查桌面端和手机端。按 [dashboard 作业](.github/workflows/ci.yml) 运行浏览器测试 |
| 部署、配置或状态 | 核对升级、回退及旧状态兼容性。参考 [Compose 作业](.github/workflows/compose.yml) 和 [迁移说明](docs/database.md) |
| 云端 Agent 网关 | 运行[协议和用量测试](docs/testing.md#固定别名验收)，区分模拟端点与已授权的真实服务 |
| 文档、模板或钩子 | 检查相对链接、命令和示例。涉及提交规则时运行 `sh scripts/test-commit-message.sh` |

## 版本与发布节奏

日常开发按功能分开提交。小修复、文档调整和测试补充先归入[更新记录](CHANGELOG.md)的「未发布」部分，保留当前版本号。完成一项较大的功能改进，或积累多项值得一起交付的变化后，再统一验收、选择语义化版本号并整理版本索引。

集中发版时更新 `internal/pilot/settings.go` 中的 `SoftwareVersion`。推送到 `main` 后，核对 [CI](.github/workflows/ci.yml)、[Compose](.github/workflows/compose.yml) 和[镜像工作流](.github/workflows/release-images.yml)。主分支版本更新使用独立的预览标签，只有正式 Release 更新 `latest`。

## 发起 Pull Request

使用与提交相同的标题格式，按 [PR 模板](.github/pull_request_template.md) 填写背景、改动与验证结果。界面变化请附脱敏截图。涉及运维行为时同步修改相应指南，发布版本时维护 [更新记录](CHANGELOG.md) 与 [版本索引](docs/versions.md)。

请检查暂存区和提交历史。不要上传 `.env`、真实 `config.json`、密钥、运行数据、备份、私有源码或未脱敏的调用记录。安全敏感信息请通过维护者认可的私密渠道报告。
