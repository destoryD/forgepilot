<p align="center">
  <img src="internal/web/static/mark.svg" width="72" height="72" alt="">
</p>
<h1 align="center">ForgePilot</h1>
<p align="center"><strong>Self-hosted AI agents for turning GitHub issues into tested, reviewed draft pull requests.</strong></p>
<p align="center">
  <a href="https://github.com/destoryD/forgepilot/actions/workflows/ci.yml"><img src="https://github.com/destoryD/forgepilot/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/destoryD/forgepilot/actions/workflows/compose.yml"><img src="https://github.com/destoryD/forgepilot/actions/workflows/compose.yml/badge.svg?branch=main" alt="Compose"></a>
</p>
<p align="center">
  <a href="README.md">简体中文</a> · English<br>
  <a href="#quick-start">Start</a> ·
  <a href="#check-token-usage-and-costs">Token usage</a> ·
  <a href="#connect-a-repository">Deploy</a> ·
  <a href="docs/README.md">Docs</a> ·
  <a href="CONTRIBUTING.md">Contribute</a>
</p>

Label an issue, choose the files the agent can change, and set a test command and budget. ForgePilot checks each patch in an offline container and passes it to a separate reviewer. You can inspect the diff, request changes, or approve a draft PR. **Maintainers decide what to merge on GitHub.**

[![ForgePilot demo dashboard showing a test in progress, pending approvals and a simulated pull request](docs/images/dashboard.png)](docs/images/dashboard.png)

<p align="center">
  Local demo · <a href="docs/images/task-review.png">Review a patch</a> · <a href="docs/images/dashboard-mobile.png">Mobile dashboard</a>
</p>

## Quick start

Choose one of the following setups. The dashboard and detailed guides are in Chinese. The demo runs offline with sample code and fixed patches. It requires no model key or GitHub credentials.

### Linux with Docker Compose

**Before [upgrading to the 1.109.0 preview](docs/deployment.md#从-11080-升级到-11090main-预览)**, pause scheduling, let active tasks finish and back up the volume and deployment configuration. The state format stays at 10. Older servers cannot enforce repository restrictions saved for specialist roles. Update the maintenance script, field list, server and runner together, then reload the dashboard and refresh pending estimates. For earlier versions, check the [upgrade notes](docs/deployment.md).

Stable releases publish [GHCR images](docs/docker.md#从-ghcr-拉取镜像) for Linux AMD64 and ARM64. Use the server and runner from the same release. The `--prebuilt` installer checks the pair before starting either service. See [offline installation](docs/docker.md#使用预构建镜像) for isolated servers. To copy both pull commands, choose **从 GHCR 拉取** in the last step of the deployment wizard and enter a stable version or paste the full preview tag from Actions.

When the version changes on `main`, [GitHub Actions](https://github.com/destoryD/forgepilot/actions/workflows/release-images.yml) uploads preview images to GitHub Packages. Copy the full tag and pull commands from a successful run. See [`1.108.0-preview-3765f9b706e2`](https://github.com/destoryD/forgepilot/actions/runs/53242857958) for a verified example. Only [stable releases](docs/deployment.md#发布-docker-镜像) publish `X.Y.Z`. Only the release marked Latest updates `latest`.

To build from source, use a local Linux Docker Engine with BuildKit, the Compose plugin supporting `up --wait` and `--wait-timeout`, Git, and `flock` from util-linux. The first build needs network access.

```sh
git clone https://github.com/destoryD/forgepilot.git
cd forgepilot
sh scripts/deploy.sh demo
curl -fsS http://127.0.0.1:8080/readyz
```

On a fresh install without a preconfigured token, let the script create `.env` with mode `0600`. Once the readiness check returns HTTP 200, open a tunnel from your computer, replacing `user@server` with your SSH destination.

```sh
ssh -N -L 18080:127.0.0.1:8080 user@server
```

Open [the dashboard](http://127.0.0.1:18080), choose **令牌登录** and enter the value of `FORGEPILOT_TOKEN` from the server's `.env` file. Keep the token private. Run `sh scripts/deploy.sh demo down` to stop the demo and keep its volume.

### Local development

With Go 1.24 or later installed, run the following commands.

```sh
git clone https://github.com/destoryD/forgepilot.git
cd forgepilot
go run ./cmd/forgepilot
```

Open [localhost](http://127.0.0.1:8080). Without an explicit process token the local demo allows administrative access without signing in. Keep it on loopback. Press Ctrl+C to stop. State persists in `data/demo.json`.

### Check the first patch

1. Select **扫描仓库 → 代码待办 · 修正负库存 → 开始扫描** to scan for the negative inventory example.
2. Open the task ID. The diff for `checkout/limit.go` should now return `max(0, n)`.
3. Look for **已提 PR** and **模拟**. To try manual approval, enable **系统设置 → 发布策略 → 发布前人工批准** before scanning another example.

The demo exercises scheduling, policy checks, Go parsing, type checking of non-test files and persistence. Model calls, project tests and GitHub publication are simulated.

## What you can run

- [Discover work](docs/discovery.md) from labelled issues, failing CI, TODO and FIXME markers, and missing Go tests or docs. Preview candidates, [schedule scans](docs/schedules.md#每日任务名额) and check how many tasks you can still queue for the day.
- [Filter and copy tasks](docs/navigation.md) without losing your place in the list. If a filter becomes unavailable, choose a replacement or clear the filters.
- [Plan larger changes](docs/goals.md) as dependent tasks. Search goals, tasks and milestones, filter by repository or progress, and see which steps are blocked. Large boards load the selected plan in full and keep other step titles and milestones searchable. [Pause, resume or prioritize queued steps](docs/goals.md#管理排队步骤) by milestone. You can [recover the exact planning request](docs/goal-planning-ui.md#按原请求找回) after a lost response and [verify the base branch](docs/goals.md#核对基准分支) before queueing tasks.
- [Configure agents](docs/agents.md) for planning, coding, repair, review and up to six custom roles. Choose primary and fallback models, parallel groups and [which planning notes to share](docs/orchestration.md#选择规划建议). [Select repositories for a role](docs/orchestration.md#按仓库选择角色) or [apply a template by repository and task source](docs/workflow-templates.md#限定仓库和来源) to add dependency checks only to GitHub issues in one repository.
- [Review requested changes](docs/task-controls.md#人工退回与重试) before retrying an existing PR. ForgePilot combines PR feedback with the operator’s note. Retries [before a patch exists](docs/call-recovery.md#生成补丁前的重试) or [after a review service outage](docs/configuration.md#审查服务恢复后) preserve the original stage and feedback. Rerunning the task can incur new charges.
- [Retry a review](docs/agents.md#单次重审) when the input exceeds a reviewer's context limit or the gateway declines the request. Adjust the configuration and confirm the cost to retest and review a retained patch without repeating the coding pass.
- [Follow each PR](docs/github.md) and update its branch after an actionable check failure or review request.
- If work [stops before publication](docs/call-recovery.md#发布前中断), check the branch and charges first. Manual retries preserve the first-pass or repair workflow and the original feedback. Running the task again may incur new charges.
- [Control costs](docs/allowance.md) with [prices and limits](docs/configuration.md#预算金额). A [role budget](docs/allowance.md#角色预算边界) can exactly match the combined primary and fallback reserve. Reaching the per-call or daily limit stops fallback calls. Check [interrupted calls](docs/call-recovery.md#非-200-响应报告用量) and [planning history](docs/goal-planning-ui.md) before retrying.
- [Recover a rejected plan](docs/goal-planning-ui.md#规划被网关拒绝) by requesting a new quote after the gateway confirms it never started the run. Only explicit confirmation sends a new paid request.
- [Check how many tasks were queued](docs/schedules.md#中断后的新增数) before a scheduled scan stopped.
- [Delegate access](docs/access.md) through local accounts or repository-scoped tokens.

## Check token usage and costs

On the [task board](docs/reports.md#看板今日-token), switch between today and the current UTC month to see input, output and month-to-date charges. Open a task to compare retained usage with cumulative charges. Simulated calls are excluded.

Open **分析与通知 → Token 用量** (`#/tokens`). [Call details](docs/reports.md#token-用量) default to the last seven UTC days. Rank usage by model, role, repository, provider or task.

- **Reconcile a bill.** Export a JSON summary or [download a CSV](docs/reports.md#导出逐笔-csv) of all retained calls matching the filters across pages. Check the [cost report](docs/reports.md#费用分析) for charges that aged out of the details.
- **Estimate a goal before queueing it.** In **长期目标 → 新建目标**, select [试算首轮预留](docs/goals.md#试算首轮预留) to check each step’s first attempt, route ceiling and available task slots. Estimates do not invoke a model.

- **Trace changes in usage.** [Rank repositories](docs/reports.md#按仓库核对整期贡献) including archived calls. [Download a repository CSV](docs/reports.md#导出仓库汇总-csv) for the full period, a day or a month. In the call details, [compare roles](docs/reports.md#按角色对比上期) across two consecutive UTC periods using retained token counts, charges and call counts.
- **Find expensive calls.** In **长期趋势**, compare [daily or monthly peaks](docs/reports.md#按输入输出和缓存查看趋势) over the last 366 days. Choose **记账费用**, then **查看留存明细** to [rank retained calls by cost](docs/reports.md#按记账费用排序). [Period totals](docs/reports.md#核对整期和归档费用) include archived calls. Failed requests can incur charges even when token counts are missing.
- **Check cache usage.** [Compare input, output, cache reads and writes](docs/reports.md#按输入输出和缓存排行). Total tokens equal input plus output. Input already includes cache reads and writes. Check [reporting coverage](docs/reports.md#核对用量覆盖) before concluding that a model had no cache hits.
- **Check one goal.** In **长期目标**, select a goal and click [**查看 Token 用量**](docs/reports.md#查看单个目标的用量). Compare each step’s cumulative cost with the cost of its retained calls. [Group calls by milestone](docs/reports.md#按里程碑核对用量) or [select a step](docs/reports.md#只看一个步骤) to compare usage by role and download the matching calls. Each step keeps up to 100 calls. Cumulative costs include older calls and exclude independent planning.

## Connect a repository

> Live mode can send source and task context to a model provider, incur charges and write to GitHub. Start with a dedicated test repository and manual approval.

1. [Install a GitHub App](docs/github.md) with access limited to the selected repository. Check branch protections and the workflows that run on draft branches.
2. While the demo is running, open **部署与服务商 → 打开向导**. Configure the base branch, allowed paths, test image, test command, model and actual rates. Download `config.json` to the server directory containing `compose.yaml`. Start with one worker, one daily PR, only the `issue` scanner, no interval scans and `require_approval` enabled.
3. Pull the configured test images on the host. Include `/bin/sh`, `tar` and all offline dependencies. After exporting your configuration, stop the demo with `sh scripts/deploy.sh demo down`.
4. Follow the [file credential setup](docs/docker.md#选择一种凭证方式). Replace the demo's inline `FORGEPILOT_TOKEN` with `FORGEPILOT_TOKEN_FILE` and use `FORGEPILOT_MODEL_KEY_FILE` for the model or gateway credential. Mount the GitHub App private key separately. Make sure UID 10001 can read the configuration and credential files.

The first command checks deployment requirements. Confirm GitHub access, model permissions and budget separately before you start a task.

```sh
sh scripts/deploy.sh live doctor --secrets
sh scripts/deploy.sh live up --secrets
sh scripts/deploy.sh live status --secrets
curl -fsS http://127.0.0.1:8080/readyz
```

Once both services are healthy, label one open issue with the configured label (default `forgepilot`), run a manual scan and inspect **待审批**. Check the diff, tests and cost before approving the draft on ForgePilot. Review the resulting PR on GitHub.

### Models and SDKs

- [Direct protocols](docs/providers.md#选择服务地址) support OpenAI-compatible endpoints, Anthropic and Gemini. See the [basic](config.example.json) and [multi-agent](examples/multi-agent.json) configurations.
- The optional [SDK gateway](docs/providers.md#linux-部署-sdk-网关) runs OpenAI Agents SDK or Pydantic AI for Anthropic and Google. Each request runs one turn for one role. Keep vendor keys on the gateway and optionally [pin aliases](docs/providers.md#固定云端-agent) to a specific deployment. Set an [output limit per alias](docs/providers.md#别名输出上限) and [check each role against the gateway limit](docs/provider-center-ui.md#核对-sdk-输出上限11050) before running a task.
- A custom service can implement [the synchronous SDK contract](docs/providers.md#自建-sdk-网关协议) using `GET /models` and `POST /runs`.

In the [provider view](docs/provider-center-ui.md), filter primary and fallback bindings by task source, round or route. If the preferred key changes, refresh the catalog to check the models listed for the current key. The view also shows [retained usage by model](docs/provider-center-ui.md#按模型查看用量), including cache coverage, token counts, latency and cost.

## Operating boundaries

Run one Go control plane per persistent data volume. In live Compose deployments, only the runner mounts the Docker socket. Tests run without network access as a non-root user. Keep full repository CI in place. Treat issues, feedback, logs and backups as potentially sensitive even with [path filters](docs/path-policy.md) enabled.

[Architecture](docs/architecture.md) · [Deployment and recovery](docs/deployment.md) · [Configuration](docs/configuration.md) · [API](docs/api.md) · [Monitoring](docs/monitoring.md) · [Troubleshooting](docs/how-to.md)

## Contributing

Read the [contribution guide](CONTRIBUTING.md) and [commit template](.gitmessage). Use `type(scope): summary` and the three section headings `背景` (context), `改动` (changes) and `验证` (verification).

```sh
go vet ./...
go test ./...
```

[Issues](https://github.com/destoryD/forgepilot/issues) · [Testing](docs/testing.md) · [Roadmap](ROADMAP.md) · [Version history](docs/versions.md) · [Changelog](CHANGELOG.md)
