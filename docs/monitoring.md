# 监控与告警

`GET /api/metrics` 返回 [Prometheus 文本格式 0.0.4](https://prometheus.io/docs/instrumenting/exposition_formats/)。生产部署通过 API 身份验证后才能读取。接口按当前状态和保留的调用记录生成固定数量的时间序列。不会暴露仓库名、任务 ID、Agent 名称、模型名、密钥、日志、提示词、补丁或外部链接。

## 执行器页面

管理员从侧栏打开「执行器」或访问 `#/runner`。本页从控制服务读取[最近一次检查](api.md#执行器状态)，可手动刷新，默认每 12 秒刷新一次。切走页面、隐藏标签或关闭自动刷新后停止定时读取。离线演示只显示模拟任务和调度状态。

「执行中」包含占用调度并发的规划等工作。「测试中」按任务阶段统计，可能包含等待槽位的任务。单项暂停从排队数中单列。资源栏说明配置上限，主机实时 CPU 使用率和内存占用需通过宿主机监控获取。执行器就绪时，存储故障仍可使整体服务未就绪。全局暂停不改变就绪状态。

| 故障类别 | 建议 |
|---|---|
| `unreachable` | 检查独立执行器服务、共享套接字挂载和权限 |
| `daemon` | 检查 Docker 守护进程、套接字和用户组 |
| `cpu` | 对照 Docker 可用核数调低 `sandbox.cpu` 并重新部署 |
| `image` | 在执行器主机核对每个测试镜像是否已拉取、可读取 |
| `timeout` | 核对主机负载和 Docker 响应时间 |
| `unknown` | 旧版或无法分类的错误，查看控制服务与执行器日志 |

当执行中的任务多于测试槽位时，来自同一控制服务的后续测试会等待空位。等待计入测试超时。若持续出现测试超时，请同时检查任务耗时、槽位和在线并发上限。独立执行器仍会拒绝超过其自身上限的请求。

## 接入

下例适用于与 ForgePilot 同机运行的 Prometheus 进程。将受保护的令牌文件部署到仅采集器可读的位置，使用 [authorization.credentials_file](https://prometheus.io/docs/prometheus/latest/configuration/configuration/#http_config) 引用。若采集器在另一台主机或容器内，请使用受控网络中的 HTTPS 反向代理和验证通过的证书。容器内的 127.0.0.1 指向容器自身。请勿为采集暴露 Docker API 或关闭身份验证。

```yaml
scrape_configs:
  - job_name: forgepilot
    scrape_interval: 30s
    metrics_path: /api/metrics
    authorization:
      type: Bearer
      credentials_file: /etc/prometheus/secrets/forgepilot-token
    static_configs:
      - targets: ['127.0.0.1:8080']
```

控制台的管理令牌也允许变更业务状态。若采集器无权持有该凭证，通过受信任的鉴权代理限制方法和路径，仅开放 `GET /api/metrics`。使用 `promtool check config` 校验采集配置，重载后确认目标为 UP。可直接用 `/healthz` 和 `/readyz` 检查存活与就绪。

## 指标含义

新增的六项检查指标在实仓首次完成检查后才出现。重启服务或更换检查器会重置，UTC 换日不重置。检查失败时可以用 `forgepilot_runner_consecutive_failures >= 3` 区分持续故障和单次波动。监控指标不携带故障文本或原因标签。

所有名称均以 `forgepilot_` 开头。除显式注明的计数器外，均为即时值 gauge。历史保留范围、恢复、任务重试和 UTC 换日会改变数值，不应对这些即时值使用 `rate()`。

| 名称，省略公共前缀 | 解释 |
|---|---|
| `ready`、`paused`、`demo`、`storage_fault` | 就绪、人工或故障暂停、演示模式、状态写入异常。1 表示成立。暂停与就绪互相独立 |
| `github_cooldown_seconds` | 当前 GitHub 客户端距离恢复请求的秒数。1.43 起同卷重启会读取已保存的共享截止时间。持续大于零时检查[限流处理](github.md#请求限流)。出现 `github_cooldown_failed` 告警时共享时间可能无法跨重启保留，当前进程内的限流仍生效 |
| `runner_checks_total`、`runner_failed_checks_total` | counter，分别为已完成及失败的检查次数 |
| `runner_consecutive_failures` | 连续失败数，成功后归零 |
| `runner_last_check_timestamp_seconds`、`runner_last_change_timestamp_seconds` | 最近一次检查完成和就绪状态变化的 Unix 秒数，初次检查同时设置两项 |
| `runner_last_check_duration_seconds` | 最近一次检查耗时，按毫秒换算为秒 |
| `runner_configured`、`runner_unavailable` | 前者表示配置了独立执行器，后者表示独立执行器或本机 Docker 探测尚未成功或当前不可用 |
| `workers`、`workers_active` | 调度并发上限和已领取的任务数 |
| `tasks{state="queued"}` 等 | 每种当前状态的任务数，包含归档任务 |
| `oldest_queued_seconds` | 队列内最久未更新的等待任务距当前的秒数，包括退避和暂停时间 |
| `task_failure_ratio` | failed / (failed + pr_open + merged + closed)，排除取消、等待和进行中任务 |
| `daily_tasks`、`daily_task_limit` | UTC 当日新建任务和上限 |
| `daily_pr_slots_used`、`daily_pr_limit` | 当日已占用的新草稿发布名额和上限。发布失败也可能占用名额 |
| `daily_budget_usd`、`daily_spent_usd`、`reserved_usd` | 当日调度预算、当日估算支出、仍在运行任务预留金额。服务商实际费用以账单为准 |
| `agent_rate_limit_retries` | 留存角色调用中因 HTTP 429 在原密钥上实际发起的重试数，不计正常换钥、备用和整轮重试。等待耗时包含在原调用内 |
| `agent_calls{outcome="ok"}` 等 | 每个任务最近 100 条调用，以及独立规划最近 64 条中的成功与失败。排除运行中和进程中断的规划 |
| `task_calls_inflight` | 实仓任务已持久登记且未结算的模型请求数。持续不降时先排查上游和超时 |
| `task_calls_estimated`、`task_calls_estimated_usd` | 各任务保留的用量估算调用数和估算部分的美元金额。含异常退出后恢复的登记，已计入费用。窗口裁剪可能使数值下降 |
| `goal_plans_interrupted` | 最近保留的独立规划中因进程退出而中断的次数 |
| `goal_plans_estimated`、`goal_plans_estimated_usd` | 保留的独立规划中用量不完整或中断的调用数和已计入账本的金额，不重复累加 |
| `agent_call_failure_ratio`、`agent_call_mean_duration_seconds` | 保留的非模拟调用中失败的占比和平均耗时。中断恢复的任务调用计入失败。估算且无输入输出 Token 的调用不参与平均耗时，独立规划同时检查回执与调用上的估算标志。1.50 起，明确要求修改的审查计入已完成调用，不计入失败。旧数据仍可能含审查退回，协议错误仍算失败。此值不能直接代表服务商故障率 |
| `model_tokens{direction="input"}` / `output` | 保留的非模拟调用中记录的输入、输出 Token，缺少 usage 时可能为估算值 |
| `go_goroutines`、`go_heap_objects_bytes` | 主服务的 Go 协程数和堆对象字节数 |
| `go_user_cpu_seconds_total` | Go 运行时估算用户代码累计 CPU 秒数，类型为 counter。详细口径参见 [runtime/metrics](https://pkg.go.dev/runtime/metrics) |

比例在没有样本时返回 0。针对演示和真实记录采用不同口径时先检查 `forgepilot_demo`。模型数据按调用阶段记录，内部网络重试可能合并为一条。采集成本随保留的任务和调用总数增长。Go 运行时指标仅覆盖主服务，容器级内存、CPU 和 runner 资源需另用 `docker stats` 或基础设施监控核实。

## 排查顺序

使用 `forgepilot_model_cache_tokens{operation="read"}` 或 `operation="write"` 查看已保留调用的缓存 Token 分项。这两项已包含在总输入中。排队总数包含单项暂停的任务，排查积压时请结合看板筛选器。

| PromQL 示例 | 建议处理 |
|---|---|
| `up{job="forgepilot"} == 0` | 确认网络、令牌、端口、代理和主进程 |
| `forgepilot_storage_fault == 1` | 保持暂停，检查数据卷权限、剩余容量和写入错误，遵循[恢复手册](deployment.md) |
| `forgepilot_runner_unavailable == 1` | 确认探针连续异常后，检查 runner 容器、IPC 挂载和 Docker 套接字组号 |
| `(forgepilot_daily_spent_usd + forgepilot_reserved_usd) / forgepilot_daily_budget_usd > 0.9` | 检查剩余额度和运行中的预留，不要直接提高上限 |
| `forgepilot_oldest_queued_seconds > 900 and forgepilot_paused == 0` | 核对限额、审批、退避、文件冲突与执行器状态 |

示例阈值需按生产负载调整。配置规则不会自动向外部联系人发消息。
