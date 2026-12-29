# 可选的 GitHub Webhook

默认关闭。只在 `live` 部署设置密钥后开放 `POST /hooks/github`。仅需周期扫描、轮询或手动操作时，无需对外开放入站流量。启用后，即便 `scan_minutes` 为零，受支持的事件也可以触发扫描，进而消耗模型预算、生成草稿 PR。首次接入建议在测试仓库开启 `require_approval`，限制 `daily_tasks`、`daily_usd` 和 `daily_prs`。

## Linux 和 Docker Compose 接入

1. 先按 [GitHub 接入](github.md) 配好实仓和授权。仓库必须在配置清单里，且在控制台中保持启用。
2. 生成独立随机密钥，例如在安全的终端执行 `openssl rand -hex 32`，将同一个值保存在部署密钥库与 GitHub Webhook 设置中。长度限 32–256 个 UTF-8 字节，不能包含空白或控制字符。不要复用控制台令牌、GitHub 凭证或模型密钥。
3. 在服务的部署环境中二选一设置 `FORGEPILOT_WEBHOOK_SECRET` 或 `FORGEPILOT_WEBHOOK_SECRET_FILE`。文件方式会去掉文件末尾换行符。密钥仅在启动时加载，无法通过控制台动态启用。不要把密钥写入仓库、配置 JSON、URL 或日志。
4. 用 HTTPS 反向代理仅转发精确的 `POST /hooks/github` 路径到 `http://127.0.0.1:8080/hooks/github`。保持请求体字节和签名头原样，限制请求大小及连接数。控制台和 `/api/` 继续通过内网或 SSH 隧道访问。公网使用可信证书，在 GitHub 保持 SSL 验证开启。
5. 在 GitHub 仓库或 GitHub App 的 Webhook 设置中填入 `https://你的域名/hooks/github`，内容类型选择 `application/json`，输入专用密钥，按需勾选下表事件。GitHub App 只能订阅其权限所允许的事件。初次保存后的 `ping` 应返回 202，且不会创建任务。

使用 [文件挂载](../compose.secrets.yaml) 时，在已有 `live` 部署的 `.env` 中加入下方两行。宿主机密钥目录中的 `github-webhook` 文件仅供服务账号读取，容器内该账号的 UID 为 10001。目录只挂到 API 服务，运行测试的容器不需要访问它。

```dotenv
FORGEPILOT_SECRETS_DIR=./secrets
FORGEPILOT_WEBHOOK_SECRET_FILE=/run/secrets/forgepilot/github-webhook
```

```sh
docker compose -f compose.yaml -f compose.live.yaml -f compose.secrets.yaml up -d --build
```

更换密钥文件内容后重启 API 服务，并同步更新 GitHub 端设置。停用时清空两种部署变量并重建服务。停用期间已有待处理记录保留在数据卷中，重新启用后会按当前仓库、基准分支及扫描器设置重新检查。

## 从事件到任务

| GitHub 事件 | 支持的动作 | 服务执行的操作 |
| --- | --- | --- |
| `issues` | `opened`、`reopened`、`labeled`、`edited` | 仅当启用 `issue` 扫描器时，重新查询该仓库当前带 `issue_label` 标签的开放 Issue |
| `workflow_run`、`check_suite`、`check_run` | `completed` | 提交与本系统管理的开放 PR 头提交一致时，仅同步该 PR。其他情况下，只在配置的基准分支上收到 `failure`、`timed_out` 或 `startup_failure` 且启用 `ci` 时，重新核实该分支当前检查 |
| `pull_request` | `opened`、`reopened`、`synchronize`、`closed`、`ready_for_review` | 只同步该仓库与编号对应的、由本系统管理的开放 PR |
| `pull_request_review` | `submitted`、`dismissed` | 重新读取该 PR 的状态和正式审查结果 |

事件只负责提醒服务重查。Webhook 正文中的指令、链接、补丁、评论、合并声明和审批结果不会直接写入任务。GitHub API 返回的 Issue 及审查文本仍属于不可信输入。扫描沿用任务去重、路径限制、并发、成本预算、沙箱、审批与发布流程。PR 状态同步使用既有返修策略。普通评论命令、`push` 等事件不会启动工作。一个仓库扫描可能发现多个符合条件的任务。保留周期扫描与 PR 轮询可覆盖漏投和暂时不可用的情况。

## 验签、限流与恢复

按 [GitHub 验签规范](https://docs.github.com/en/webhooks/using-webhooks/validating-webhook-deliveries)，服务在解析 JSON 前对原始字节计算 HMAC-SHA256，用恒定时间比较校验 `X-Hub-Signature-256`。同时要求唯一的 `X-GitHub-Event` 和 UUID 格式的 `X-GitHub-Delivery` 头。只接收未压缩的 JSON 对象，最大 1 MiB。每进程最多同时处理 4 个接收请求，每分钟直连来源 IP 最多 120 次，全进程最多 240 次。经过代理时直连来源为代理地址。

服务按 [GitHub 投递建议](https://docs.github.com/en/webhooks/using-webhooks/best-practices-for-using-webhooks) 先持久化有效信号，再异步处理。保留最多 256 条投递记录，按投递编号与原始内容摘要分别去重。原始请求体、签名和密钥不会写入队列。历史满后优先淘汰最早的已结束记录，去重只覆盖保留窗口。队列最多有 32 条待处理或运行中的记录。相同仓库、分支、来源和目标的待处理请求会合并。

服务串行处理信号，两次处理之间至少间隔一秒。暂停时仍接收，恢复后再取新信号。停机取消正在进行的读取，重启后可恢复。遇到扫描或同步忙、读取失败等情况，分别等待 5 秒和 30 秒后重试，最多尝试 3 次。每日任务额度用尽不自动重试。此处的重试与生成代码的任务重试独立。后台处理失败时，[运行日志](logging.md)记录 `webhook_failed` 事件，省略投递编号。请结合事件时间、GitHub 投递记录和任务状态排查。

| HTTP 响应 | 含义与处理 |
| --- | --- |
| 202 | 已受理、重复或忽略。此响应不保证已产生任务。检查扫描器、仓库状态和事件类型 |
| 400、401 | 检查 JSON、事件头、投递编号、密钥，以及代理是否改写请求体 |
| 404 | 检查是否为 `live` 模式、是否启用该入口及代理路径 |
| 413、415 | 请求超限或内容类型不支持。可手动扫描或同步 |
| 429、503 | 等待限流解除或恢复存储后，从 GitHub 的 Recent Deliveries 手动重投 |

对已受理后在后台重试耗尽的事件，应手动扫描对应仓库或同步目标 PR。GitHub 重投会沿用原始投递编号，命中本地去重窗口时不会再执行。
