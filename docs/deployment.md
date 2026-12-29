# ForgePilot 生产部署与恢复

首次安装、初始化控制台、配置真实模型、接入仓库和提交首个草稿 PR，按 [Docker 操作指南](docker.md) 执行。下文以已运行的同名 Compose 项目、`live` 模式和文件密钥为例。使用环境变量时去掉 `--secrets`。演示环境将 `live` 换成 `demo`。

恢复备份将暂停调度，并清空委派令牌，防止备份时有效、随后已撤销的令牌重新生效。审计保留。请在核对 GitHub 和权限后再重新签发。普通升级保留现有令牌。

## 部署边界

- 使用 Linux AMD64 或 ARM64 的本机 Docker Engine、BuildKit、支持 `--wait` 的 Compose 插件、`flock`（util-linux）。备份等维护操作需要主机 Python 3.8 以上标准库。切勿在公网开放 Docker 守护进程。Docker 管理员、runner 和部署目录写入者均属于受信任管理员。
- 服务和 runner 在本机原生构建。Dockerfile 用 `BUILDPLATFORM` 编译两个 Go 程序，按 `TARGETARCH` 选择目标 CPU。基础镜像、Docker CLI 及项目测试镜像都要提供对应架构。CI 检查 Linux ARM64 二进制文件的 ELF 机器类型。ARM64 真机仍需按第 3 节验收。
- 固定部署目录和 Compose 项目名。搬迁时保留原有 `COMPOSE_PROJECT_NAME`、配置路径、凭证挂载方式。脚本对部署目录加互斥锁。维护窗口内停止手动写入，避免同时直接运行其他 Compose 命令。
- 单机只运行一份主服务及一个配套 runner。在线 `workers` 设置并发任务数，`sandbox.slots` 设置独立测试执行器并发上限。单机扩容前结合部署配置、主机资源和每日预算评估。共享 JSON 卷上的多副本、跨主机租约和分布式 Worker 尚未实现。

### 1. 主机资源

| Compose 变量 | 默认值 | 作用 |
|---|---|---|
| `FORGEPILOT_API_CPUS` / `FORGEPILOT_RUNNER_CPUS` | 1 / 1 | API / runner CPU 配额，不能大于守护进程可用 CPU |
| `FORGEPILOT_API_MEMORY` / `FORGEPILOT_RUNNER_MEMORY` | 1g / 512m | 常驻服务内存上限 |
| `FORGEPILOT_API_PIDS` / `FORGEPILOT_RUNNER_PIDS` | 256 / 256 | 常驻服务进程和线程数上限 |

在 `.env` 调整，重建对应服务生效。以上限额与 [测试沙箱限额](agents.md) 分开计算。每个测试容器独立使用 CPU 和内存。给操作系统、Docker、并发测试和构建缓存预留空间，先从单并发开始。长历史和大补丁会增加 JSON 快照的峰值内存，定期检查 `docker stats --no-stream`、数据卷及备份目录剩余空间。容器设置自动重启，JSON 日志单文件 10 MiB，保留 3 份。单独的健康检查失败会报告异常，值班人员仍需排查。

### 2. HTTPS 访问

默认仅发布至主机 `127.0.0.1`。个人使用优先选择 [SSH 隧道](docker.md#1-启动演示)。团队访问可在同一主机使用 Nginx 和有效证书，将下列示例中的域名与证书路径换成实际值。建议在受控网络或访问网关后开放。不要在代理日志里记录 Authorization、请求体、URL 中的凭证。

```nginx
server {
    listen 443 ssl;
    server_name pilot.example.org;
    ssl_certificate     /etc/nginx/tls/fullchain.pem;
    ssl_certificate_key /etc/nginx/tls/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $http_host;
        proxy_set_header Authorization $http_authorization;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 250s;
        proxy_buffering off;
    }
}
```

使用 `nginx -t` 校验配置并按站点流程安全重载。保留原 Host 和端口以通过同源校验。确认匿名访问 `/api/state` 返回 401，登录后方能读取任务数据。

### 3. 部署验收

```sh
sh scripts/deploy.sh live status --secrets
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
sh scripts/deploy.sh live logs --secrets
```

主服务和 runner 应为 healthy，两个探针均应返回 `ok`。在控制台确认当前模式、仓库、模型目录、测试镜像、并发、预算和人工审批。对新安装先用一个低风险、已授权的 Issue 做验收。探针不会验证模型账单、GitHub 写入权限和测试镜像内的项目依赖。

## 维护流程

### 备份与校验

```sh
sh scripts/deploy.sh live backup --secrets
snapshot=backups/实际输出的备份名.json
sh scripts/deploy.sh live verify "$snapshot"
```

`backup` 导出当前运行模式的原子状态快照，写入 `backups/` 内权限 0600 的 JSON 和同名 `.sha256` 文件，随后回读校验。可在线备份，计划维护时建议先暂停调度并等待活动任务结束。状态包含任务、工作流设置、审查记录、源码片段及待重放的发布记录。将备份及校验文件一同加密保存到独立位置，限制读取权限。部署配置、密钥及镜像不在快照内，请单独安全备份。定期清理前先演练恢复并保留近期可用副本。

`verify` 可离线检查校验和、模式、快照版本、重复任务及孤立发布记录。校验和用于发现传输或存储损坏，无法证明来源可信。只恢复可信备份。旧版无校验文件的快照应先核验可信原件，并在受控目录使用 `umask 077` 与 `sha256sum < "$snapshot" | cut -d ' ' -f 1 > "$snapshot.sha256"` 创建旁文件。

### 升级

1. 在控制台暂停调度，等运行任务结束。限制其他用户写入，备份配置、密钥和数据。先审阅升级说明，再将工作目录切换到已审核的新版本。Git 部署可使用 `git pull --ff-only`。保留原有项目名和 `backups/` 目录。
2. 执行 `sh scripts/deploy.sh live upgrade --secrets`。脚本要求原模式服务正在运行、已暂停且没有活动任务。记录现有镜像 ID 和本机保留标签，在旧容器运行时构建新镜像，复查暂停状态后停机，保存最终快照和版本回退清单，再重建容器并等待就绪。
3. 按部署验收步骤确认模式、任务和配置。检查 GitHub 上的分支和草稿，再手动恢复调度。若升级失败，先查看 `status`、`logs` 和本次备份。构建失败时旧容器仍在运行，停机后的异常可能需要手动修复或回退。

1.6 使用格式 3。旧格式 0、1、2 升级时分别保留 `<mode>.json.v0.bak`、`<mode>.json.v1.bak` 或 `<mode>.json.v2.bak`。如原文件与已有迁移副本不同，应在停机时妥善保存两份数据，核实来源后处理。使用下方恢复脚本导入旧格式时，对应迁移副本会另存。跨格式升级前必须备份，回退时使用匹配的数据及镜像。旧程序可能忽略单项暂停或仓库令牌限制。正常升级保留旧令牌的全局授权，恢复备份会清空委派令牌。

### 回退镜像

1.7 仍使用格式 3。1.6 不识别批量创建的幂等回执，会在状态写入后丢弃该字段。若需回退到 1.6，请先停止批量提交，留存备份、批次编号和任务列表。恢复后先比对已入队任务和远端 PR，再决定是否重新提交。跨越回执保留窗口时也按此处理。

1.8 沿用格式 3。升级时同步重建控制服务和执行器，旧执行器无法区分测试命令失败和环境异常。反向代理须传递 `ETag`、`If-None-Match` 和 `X-State-Tag`，包括 304 响应，API 不应使用共享缓存。切换后刷新浏览器。若回退到 1.7，应先备份并移除部署配置中的 `workflow.repeat_failure_limit`。旧版无法执行连续失败保护，写回后也会丢失新计数及对应在线设置。恢复调度前逐项检查正在重试的任务。

1.9 仍使用格式 3。[日志格式和级别](logging.md)随进程启动读取。反向代理应为目标规划留出超过 90 秒的响应时间。停机前暂停并确认 running 为 0，其中包括规划占用。回退到 1.8 时旧代码会在写回时丢弃规划回执和草稿，恢复较早备份也可能缺失最近调用，请先保留快照，对照服务商账单和结果再决定是否重新生成。

1.10 使用[格式 4](database.md)。先暂停调度、等待活动任务和规划结束并备份整个卷。更新控制服务、执行器和维护脚本。首次启动时为格式 3 保留 `<mode>.json.v3.bak`，请为旧文件副本和临时快照预留磁盘空间。核对[中断任务](call-recovery.md)、账本和远端 PR 后再恢复调度。运行日志检索使用请求 URL，建议代理访问日志省略查询串。

1.11 维护工具与 `scripts/state-fields.json` 配套。升级时使用完整发布目录。若旧手写配置包含大小写别名或重复字段，请在切换容器前使用新版本的 `-check` 校验并按示例修正。不要在损坏的数据卷上直接处理冲突字段，操作前保全原件并检查备份。

1.11 仍使用格式 4。回退 1.10 前先暂停并备份。若已启用新路由条件，先用当前控制台移除所有在线规则中的 `complexity` 和 `max_attempt_usd`，再同步核对部署文件。旧版无法执行这些条件，回退后请先核对模型、预算与排队任务，避免因上限失效而产生额外费用。含新字段的历史设置可能无法在旧版回放。

1.12 沿用格式 4。先用新版 `-check` 检查部署文件。模板及原有附加指令均要通过敏感信息筛查，启用或停用的角色都不得引用不存在的模板。请在升级前修正有问题的配置。保存备份、旧版配置和配套镜像，限制含模板正文的数据卷访问。

新脚本在无网络、不挂载数据卷、不传递服务密钥的临时容器里检查候选程序。它将部署文件和应用在线设置后的配置分别交给目标程序校验。回滚会核对升级时记录的镜像、备份和配置摘要。不要移动或单独替换备份及清单。

即使同为格式 4，不同程序也可能支持不同字段。若只是新增普通任务，在线设置、设置历史与回执仍符合兼容条件，可以保留任务回滚。若回滚因新增模板、变更历史或无法确认的估价字段被拒绝，先单独备份当前数据，再核对原配置、备份时点后的任务和外部写入。需要退回旧数据时按还原流程操作，不能仅改版本号。较早脚本的清单缺少程序标识时，请准备原始匹配备份。

回滚切换前先做只读检查，停机后再读取最后的卷快照。控制程序不同且需要保留新增任务时，要求原始部署配置一致，当前在线覆盖与升级前相同或为空，历史覆盖均有旧版记录，且批次回执不含此前未验证的路由字段。如果最后一次检查因并发变更失败，服务会保持停止。请保全当前卷并核对失败原因，使用兼容版本重新启动。脚本不会自动改写格式编号。

**跨格式回退**需先停机，保全当前卷以及升级后新增的任务、费用和 PR 记录，按下文恢复对应旧版本备份，再回滚镜像。还原后委派令牌需重新签发。不要把旧控制服务直接指向格式 4 的数据卷。以下直接回滚命令仅适用于镜像与卷格式匹配时。

```sh
# 在控制台暂停并等待活动任务结束
sh scripts/deploy.sh live rollback --secrets
```

按本机 `backups/rollback-<项目>-live.json` 回到上次升级前的镜像，核对两个镜像 ID、暂停状态和数据版本，并在启动旧版前保存当前数据。该命令保留当前任务数据，沿用当前部署配置。请确保配置内容兼容旧版本，必要时先恢复相应配置。镜像标签丢失、模式或数据版本不一致会阻止回退。升级后应保留本机 `forgepilot-rollback` 标签，避免清理所需镜像。回退后将源码也切回目标版本，否则下次 `up` 会重新构建工作目录中的代码。

若版本不兼容，先保存当前数据，确认哪些新任务可能丢失，再使用下方恢复步骤导入清单中记录的旧快照。保持停机并执行 `rollback`。旧版本启动前不会自动抛弃新字段。若异常容器在持续重启，先用 `down` 停止。缺少回退清单或旧镜像时，使用已保存的原版本源码和兼容快照重新部署。

### 离线恢复

此操作会替换当前模式的状态。先导出当前数据，核对已有 GitHub 分支、PR 和模型实际账单。新快照中的操作或审批可能尚未反映在旧数据内。

```sh
snapshot=backups/实际输出的备份名.json
sh scripts/deploy.sh live verify "$snapshot"
sh scripts/deploy.sh live down --secrets
sh scripts/deploy.sh live restore "$snapshot" --secrets
# 同版本恢复用 up，跨版本降级改用 rollback
sh scripts/deploy.sh live up --secrets
```

`restore` 要求同名数据卷和本机已构建的新版主服务镜像。在全新主机上先准备原部署的配置、测试镜像和密钥，按 [Docker 操作指南](docker.md) 设置套接字 GID，再运行以下命令创建未启动的主服务及数据卷。

```sh
docker compose -f compose.yaml build forgepilot
docker compose -f compose.yaml create --no-build forgepilot
```

恢复容器断网，仅挂载数据卷。它取得与主服务相同的排他文件锁，校验传输内容，调用 `forgepilot -check-state live` 检查数据一致性，将卷内原状态保留为 `live.json.before-restore-*` 后原子替换并回读。恢复的调度状态强制暂停。服务启动后检查任务、审批、预算、GitHub 上已经发生的写入和实际部署策略，再恢复调度。保留原始快照，按数据保留策略管理卷内副本。普通 `down` 保留命名卷，禁止在生产项目中使用 `down -v` 或清理数据卷。

## 自动化验证范围

- `python3 -I -B scripts/test-maintenance.py -v` 在临时目录验证校验和、无效数据、暂停恢复、版本回退保护及构建失败路径。
- [Compose CI](../.github/workflows/compose.yml) 在一次性 Linux 环境中执行 [Compose 脚本](../scripts/test-compose.sh)，检查服务限额、令牌文件、状态保留、独立 runner、沙箱及健康探针。独立的初始化步骤对带测试标签的前一镜像做实际升级和回退，检查任务保留与离线恢复。该步骤验证镜像切换，历史格式迁移另由 Go 测试覆盖。
- 实仓演练配置使用无效外部凭证且关闭自动扫描。真实凭证、费用、GitHub 写入和特定服务器的 HTTPS 证书需在授权环境单独验收。
