# ForgePilot 运行手册

Linux 容器部署见 [Docker 操作指南](docker.md)。看板左上角的运行环境可查看最近扫描、运行状态、预算预留和令牌退出入口。

## 建议的第一轮

用独立仓库和专用 GitHub App 验证权限。先把 `daily_prs`、`workers` 都设为 1，`max_retries` 设为 1，`scanners` 只保留 `issue`。给目标仓库准备一个已有测试、可在断网环境运行的小模块。选择一个人工核实过的 Issue，写清预期行为、文件和边界条件。确认模型端点获准处理源码，再运行扫描。

一次完整验证应看到以下结果。

1. 队列中只有一个对应任务，重复扫描不增加任务。
2. 测试失败时没有发布记录，详情里有失败摘要。重试请求包含最近一次的反馈。
3. 审查通过后，若启用人工审批，在看板批准该补丁。发布成功后，目标仓库出现 `forgepilot/<任务 ID>` 分支和一个草稿 PR。
4. 对当前提交正式要求修改，下一轮状态检查应把原任务放回队列。返修使用同一 PR 和分支。
5. 在 GitHub 手动合并或关闭。等待一次轮询后任务显示对应终态。

## 配置与费用

| 参数 | 示例 | 行为 |
|---|---:|---|
| workers | 2 | 同时执行的任务数。每个 Worker 同时最多启动一个测试容器 |
| daily_tasks | 20 | 当日新建任务数，重试不创建新任务 |
| daily_prs | 5 | 当日新草稿发布名额。准备写入时占用，发布错误仍可能占用名额，更新已知 PR 不占新名额 |
| max_retries | 2 | 一轮最多执行三次，包括测试失败、审查退回和 PR 返修。人工重试重新分配次数 |
| timeout_minutes | 20 | 单次执行总时限。模型请求默认各限 3 分钟，容器测试最多 15 分钟，取剩余时限与各自上限中的较小值 |
| max_files / max_lines | 5 / 300 | 完整补丁上限，新增和删除行合计。跨度极大的编辑会被保守拒绝 |
| scan_minutes / poll_minutes | 0 / 5 | 自动发现关闭，已发布 PR 每 5 分钟检查一次 |
| daily_usd | 10 | 调度预算，按 UTC 日切换。服务商的实际扣费以账单为准 |

费用按每个角色的输入和输出 Token 数分别乘以对应的每百万单价。没有单独配置的角色继承全局单价。没有 usage 的响应以字节数除以三估算。

未新增角色或调整默认上下文与输出额度时，每次尝试预留 120,000 个输入 Token 与 9,728 个输出 Token 的估计费用。按单服务商示例价格预留 0.33728 美元。多角色按 [实际配置和执行路线](agents.md) 估算。余额不足时任务留在队列等待。服务重启、服务商额外计费、超时而未返回 usage 的响应都可能造成偏差，硬性限额需同时在模型服务端设置。已审核的发布重放不再次调用模型。

## 任务与故障处理

- `queued → running → testing → reviewing → publishing → pr_open` 是自动路径。开启人工审批后，审查通过进入 `awaiting_approval`，批准后重新排队发布。PR 状态来自 GitHub。测试或审查失败会退避后重新尝试，超过次数转到 `failed`。策略调整见 [设置指南](console.md)。
- 手动任务按仓库和标题去重，历史合并或关闭后可再提。扫描任务按来源、仓库和稳定标识去重，历史已关闭记录会抑制同一条扫描结果。取消的任务可重新发现。
- 并发任务已知的相交路径会互斥，运行后才发现冲突时重新排队。开放 PR 不会长期锁住文件。实际合并顺序仍由维护者控制。
- 发布前持久化已验证的完整变更和触及文件原文。发生不确定的写入结果时，重试优先重放同一请求。发现外部改动时不会强推，请到 GitHub 核对实际分支和 PR。
- 暂停阻止新调度，不能撤回已发送的外部请求。取消仅作用于排队、编码、测试和审查。取消返修不会关闭已存在的 PR。
- 任务卡在等待时检查暂停状态、UTC 额度、预算预留、退避时间、同路径活动任务。扫描出现错误时已成功入队的任务仍保留。
- Docker 测试失败先确认镜像已拉取、含 `/bin/sh` 和 `tar`，可用 UID 65534 写入 `/workspace` 和 `/tmp`。镜像所需依赖要在断网情况下可用。容器默认限制为 2 CPU、1 GiB 内存、256 个进程。默认临时工作目录上限 128 MiB，临时编译空间上限 768 MiB。使用部署级 `sandbox` 配置调整。
- 运行期间勿修改状态文件。停止服务后备份整个 `data_dir`，恢复时使用相同配置和原目录的副本。状态写入失败后服务会停止派发并取消活动任务，排除磁盘故障后重启。务必核对中断前后的分支状态。
- 状态存储为单机 JSON 快照，读取看板会返回完整任务历史。长期高吞吐部署前应迁移到事务数据库和分页 API。无自动清理历史记录的后台任务。

## HTTP API

`GET /healthz` 返回进程存活状态。`GET /readyz` 返回调度就绪状态，遇到状态存储故障或独立执行器失联时返回 503。人为暂停仍算就绪。其余接口在设置令牌后要求 `Authorization: Bearer <FORGEPILOT_TOKEN>`。POST 必须带 `Content-Type: application/json`，请求体最多 128 KiB。变更成功返回带 `message` 的 JSON，错误返回 `error` 和非 2xx 状态。

| 请求 | 请求体或结果 |
|---|---|
| GET /api/state | 模式、已启用仓库、并发、UTC 配额、任务、日志、补丁、各任务可用操作和最近扫描 |
| GET /api/settings | 有效设置、部署默认值、revision、覆盖字段、变更历史和运行状态 |
| POST /api/settings | `{"revision":"当前版本","values":{"workers":3}}` 或 `{"revision":"当前版本","reset":true}` |
| POST /api/diagnostics | `{}` 返回 checks 数组，实仓会查询分支与模型目录 |
| POST /api/models | `{"provider":""}` 查询默认目录，也可填部署服务商 ID。返回 models 数组。演示不对外连接 |
| POST /api/config/validate | 实仓 config.json 对象，只验证配置，不写入 |
| POST /api/scan | `{}` 扫描全部已启用来源，或 `{"source":"issue","repo":"owner/name"}` 指定来源和仓库，两个字段均可选 |
| POST /api/tasks | `{"repo":"demo/checkout","title":"修正收据","description":"验收条件"}` |
| POST /api/pause | `{"paused":true}` 暂停，传 false 恢复 |
| POST /api/tasks/{id}/cancel | `{}` |
| POST /api/tasks/{id}/retry | `{}`，失败或取消后重试。也支持 prioritize、archive 和 restore |
| POST /api/batch | `{"ids":["任务 ID"],"action":"archive"}`，支持上述五种任务操作，最多 200 项 |
| POST /api/decide | `{"id":"任务 ID","approval_id":"当前审批 ID","decision":"approve"}`，退回时使用 reject 并填写 feedback |
| POST /api/sync | `{"id":"任务 ID"}`，主动检查该 PR 最新状态，按反馈可能触发返修 |

本地无令牌演示示例

```sh
curl -s http://127.0.0.1:8080/api/state
curl -s -H 'Content-Type: application/json' -d '{"source":"duplicate"}' http://127.0.0.1:8080/api/scan
```

如果在公网前端提供访问，请使用独立的身份网关与 TLS，拒绝匿名访问。令牌持有者有权触发真实模型请求和草稿发布。项目没有匿名公网 Webhook 接收器。
