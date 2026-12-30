# 运行日志与请求追踪

控制服务和独立 Runner 都把运行日志写入标准错误流。每条日志占一行。直接运行时设置进程环境变量，使用 Docker Compose 时在部署目录的 `.env` 中设置。

| 环境变量 | 默认值 | 可选值 |
| --- | --- | --- |
| `FORGEPILOT_LOG_FORMAT` | `text` | `text` 输出键值对，`json` 输出 JSON 对象 |
| `FORGEPILOT_LOG_LEVEL` | `info` | `debug`、`info`、`warn`、`error`、`off` |

例如，接入日志采集服务时可使用以下配置。

```dotenv
FORGEPILOT_LOG_FORMAT=json
FORGEPILOT_LOG_LEVEL=info
```

配置在进程启动时读取。未知格式或级别会拒绝启动，只说明变量名。选择 `off` 会关闭正常配置下的应用日志，包括错误日志，命令仍通过退出码报告失败。请求编号、权限检查、[操作审计](access.md)和[监控指标](monitoring.md)继续生效。

修改后，沿用原部署使用的 Compose 文件组合重建服务。以下示例针对常规实仓部署，使用密钥覆盖文件时需保留原有的额外 `-f` 选项。重建前请暂停调度并等待在途任务结束。

```sh
docker compose -f compose.yaml -f compose.live.yaml up -d
docker compose -f compose.yaml -f compose.live.yaml logs --no-color --no-log-prefix --tail 100 forgepilot runner
```

单独运行演示时使用 `docker compose up -d` 和 `docker compose logs --no-log-prefix --tail 100 forgepilot`。Compose 的日志驱动、轮转和保留设置见[部署说明](docker.md)。应用输出格式和 Docker 的日志驱动可分别设置。

## 按请求编号定位问题

打开浏览器开发者工具，在网络面板找到失败请求，复制响应头 `X-Request-ID`。控制服务的标准 JSON 错误也包含同一 `request_id`。只需提供请求编号和发生时间，请勿分享整套请求头、令牌或包含请求内容的网络抓包。

服务端为每次处理的请求生成新的 32 位十六进制编号，忽略客户端传入的编号。控制服务和 Runner 各自生成编号。两者通过异步调度衔接，一个控制台请求可以触发多个后续任务。跨服务排查时请结合 UTC 时间、队列状态和执行历史。

示例中的编号为演示值。

```json
{"time":"2026-12-29T12:00:00Z","level":"WARN","msg":"http_request","service":"control","request_id":"0123456789abcdef0123456789abcdef","method":"POST","route":"/api/tasks/{id}/{action}","status":403,"duration_ms":2}
```

- `service` 区分 `control` 与 `runner`。时间带有时区。日志级别按最低阈值过滤。
- `route` 使用注册的固定路径模板。`/api/v1/` 与对应 `/api/` 接口共用模板。静态资源归到 `static`，未匹配请求归到 `unmatched`。方法只记录 GET、HEAD、POST，其他方法统一为 `OTHER`。
- `status` 表示写出的最终响应状态。取消或中止且尚未写入响应时为 0。处理函数发生异常时记录 `http_panic`，尚未开始响应时返回通用 500。已发送响应时中止连接，保留先前的状态码。
- `duration_ms` 从处理请求到处理函数结束，以毫秒计。SSE 在连接结束时才记录一次，时长包括等待事件的时间。普通创建请求的耗时不含后续任务执行时间。

## 事件和级别

1.54 起，独立执行器的服务启动失败沿用 `service_failed`，增加 `reason` 字段。取值限于 `daemon`、`cpu`、`image`、`timeout`、`canceled`、`listen` 和 `unknown`。日志不带底层错误、镜像名或路径。具体排查步骤见[执行器启动失败](deployment.md#执行器启动失败)。

| 级别 | 常见事件 | 排查方向 |
| --- | --- | --- |
| `debug` | 健康、就绪、看板状态、指标及静态资源的成功请求 | 临时检查探针、轮询与缓存命中 |
| `info` | `service_started`、`service_stopped`、`configuration_checked`、`runner_ready` 及其他成功请求 | 检查启动和请求时间 |
| `warn` | 4xx、`http_aborted`、`runner_unavailable`、`scan_failed`、`pr_sync_failed`、`webhook_failed` | 核对授权、输入、配额、Runner 健康和外部服务状态 |
| `error` | 5xx、`http_panic`、`internal_diagnostic`、`state_write_failed` | 检查容器健康、磁盘空间、状态卷权限和部署版本 |

启动失败可先按事件分类处理。遇到 `invalid_flags` 查看 `-help`。遇到 `configuration_failed` 检查配置格式和部署规则。遇到 `credentials_invalid` 核对凭据来源、文件权限和互斥选项。遇到 `runtime_unavailable` 检查 Docker、Linux 与 Runner 用户。遇到 `state_open_failed` 或 `state_check_failed` 先保护原数据卷和备份，按[恢复流程](deployment.md)验证。遇到 `listen_failed` 检查监听地址和端口占用。

## 隐私边界

应用运行日志不写入请求正文、响应正文、原始 URL、查询参数、客户端地址、仓库名、实际任务编号、代码、令牌、文件路径、原始异常或堆栈。开启 `debug` 只增加事件数量。任务详情、操作审计和状态卷仍含业务数据，应分别保护。代理、Docker 守护进程、操作系统和外部采集器有各自的日志策略，请单独排查敏感字段和访问权限。

## 验证方式

本地运行 `go test -count=1 ./internal/observability ./internal/web ./internal/runner`，可检查输出格式、级别、权限拒绝、请求编号、并发、SSE 和异常脱敏。支持 Go 竞态检测的环境还可以加上 `-race`。

仅在一次性 Linux Docker 测试主机上运行 `bash scripts/test-compose.sh`。该脚本使用临时 Compose 项目、测试配置和模拟凭据，仅为这次测试启用 JSON 输出。脚本从控制服务读取 200 和 401 响应，从 Runner 私有套接字读取 200、403 和 422 响应。它将响应头中的请求编号与容器日志逐一比对，核验固定模板、时延、状态和级别，并检查凭据、伪造请求编号、仓库名、测试命令与输出是否泄漏。测试失败时仅列出容器状态，避免把未经检查的日志复制到 CI 输出。
