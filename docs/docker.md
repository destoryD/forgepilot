# 在 Linux 上运行 ForgePilot

切换终端或部署目录后，先检查[部署环境文件](deployment.md#部署环境文件)。如需使用本地 `.env`，请取消导出的 `COMPOSE_ENV_FILES` 与 `COMPOSE_DISABLE_ENV_FILE`。

已有服务升级时先读[部署与恢复](deployment.md)。同步控制面、执行器和脚本，在首次启动迁移数据卷前备份。

## 先选部署方式

能联网构建时，按下文默认方式部署。要跳过编译，可以[从 GHCR 拉取镜像](#从-ghcr-拉取镜像)或[导入离线镜像](#使用预构建镜像)。

| 方式 | 容器 | 连接 Docker 守护进程 | 外部调用 |
|---|---|---|---|
| 演示 `demo` | forgepilot | 无 | 无 GitHub 和模型调用 |
| 实仓 `live` | forgepilot + runner | 只有 runner | 按配置调用 GitHub 和模型，可能产生费用 |

使用 Docker Engine 的 Linux 容器、BuildKit 和支持 `--wait-timeout` 和 [`up --wait`](https://docs.docker.com/reference/cli/docker/compose/up/) 的 Compose 插件。部署脚本使用 util-linux 的 `flock` 避免重复启动。备份、校验、恢复、升级和回滚另需主机 Python 3.8 以上标准库。构建需能拉取基础镜像。示例使用普通 Linux Docker Engine 及本地 Unix 套接字。不要使用远程 Docker 上下文，挂载路径与套接字组号必须对应部署主机。宿主机无需安装 Go。

```sh
docker version
docker compose version
docker compose up --help | grep -- --wait
flock --version
python3 --version
git clone https://github.com/destoryD/forgepilot.git
cd forgepilot
```

也可以直接解压源码包，进入包含 `compose.yaml` 的目录。

## 1. 启动演示

下面以默认端口 8080 为例。如需指定端口，将第一条命令替换为 `FORGEPILOT_PORT=9090 sh scripts/deploy.sh demo`，并把就绪检查和隧道的服务端端口改成 9090。首次自动生成 `.env` 时会保存所选端口和明确指定的项目名，离线演示 `demo up --prebuilt` 同样适用。已有 `.env` 时，临时传入的端口只影响当前命令。若文件写明固定项目名，先运行 `unset COMPOSE_PROJECT_NAME`，避免终端覆盖目标。设为 0 会让 Docker 自动分配宿主机端口，重新创建容器后请用 `docker compose -f compose.yaml port forgepilot 8080` 查询。

```sh
sh scripts/deploy.sh demo
sh scripts/deploy.sh demo status
curl -fsS http://127.0.0.1:8080/readyz
```

没有已有 `.env` 或外部令牌时，脚本使用系统随机源生成 32 字节的控制台令牌，写入本机 `.env`，权限 0600。脚本不会覆盖已有的 `.env`。在私密终端中查看 `FORGEPILOT_TOKEN`，不要把它贴进日志、工单或聊天。管理员在「令牌登录」输入令牌值。如需多人访问，请配置 HTTPS 并[逐人发出邀请](user-accounts-ui.md)。

服务在容器中监听 8080，宿主机仅发布至 `127.0.0.1:8080`。在你的电脑上建立隧道，将示例用户名和主机名替换为实际值。

```sh
ssh -N -L 18080:127.0.0.1:8080 user@server
```

访问 [http://127.0.0.1:18080](http://127.0.0.1:18080)，点击 **扫描仓库 → 全部样例**。三个任务均应生成模拟草稿。服务端端口被占用时，在 `.env` 里设置 `FORGEPILOT_PORT=9090` 并重新启动，隧道右侧的端口也要改为 9090。若使用 HTTPS 反向代理，保留原始 Host 和端口，转发 Authorization，避免记录敏感请求头。不建议把管理接口直接暴露在公网。

也可直接使用 Compose，启动前先准备非空令牌（至少 24 个可打印 ASCII 字符）。

```sh
docker compose up -d --build --wait
docker compose ps
docker compose logs --tail 100
```

## 2. 切换到真实仓库

### 配置仓库和镜像

接入云端 Agent SDK 时先完成[网关预检和令牌配置](providers.md#linux-部署-sdk-网关)，使用 `gateway/forgepilot.example.json` 作为初始配置。下方 `cp -n` 会保留已生成的 `config.json`。

如果演示正在运行，可先打开 **部署与服务商 → 打开向导**，逐步添加仓库并下载 `config.json`。将它放到服务器的部署目录、与 `compose.yaml` 同级。再用 `sh scripts/deploy.sh demo down` 停止演示。保留同一项目目录与项目名称，数据卷会继续使用。下方的 `cp -n` 会保留已有文件。

```sh
cp -n config.example.json config.json
cp -n .env.example .env
chmod 600 .env
docker pull golang:1.24-bookworm
```

编辑 `config.json`，替换仓库、基准分支、允许改动的路径、模型 API 地址、价格和模型名。配置文件需要容器用户 UID 10001 可读，**不要写任何密钥**。第一次建议使用以下参数。

| 项 | 初次建议 |
|---|---|
| mode | `live` |
| scanners | `["issue"]` |
| scan_minutes | `0`，只手动触发扫描 |
| workers / daily_prs | 均为 1 |
| require_approval | `true`，检查通过后等操作员批准再写入 GitHub |
| repositories[].test_image | 与已拉取的 Linux 镜像完全一致 |
| repositories[].test_command | 适合项目且能离线运行的参数数组，如 `["go","test","./..."]` |

示例镜像适合 Go 1.24 且无外部依赖的仓库。测试容器没有网络，需提前缓存依赖，或使用含依赖的镜像。镜像须提供 `/bin/sh` 与 `tar`。建议生产固定镜像摘要，并为每个仓库预拉取对应镜像。执行器不会自动下载缺失镜像。

容器内的 `127.0.0.1` 指向容器自己。远程模型请使用容器可达的 HTTPS 端点。不要将 GitHub 密钥作为模型密钥，避免在模型地址中携带密钥。

多模型配置见 [Agent 控制台与工作流](agents.md)。在向导第 2 步可以添加独立服务商，为主 Agent、返修、规划、审查或自定义分析角色指定模型。第 3 步可设置沙箱 CPU、内存、进程、工作区、临时目录和测试并发上限。主机监听和数据目录在 Compose 中由容器启动参数覆盖。改动部署级配置后按第 4 节重建服务。

### 选择一种凭证方式

**推荐文件挂载。** 在部署目录内创建专用的 `secrets/`，只挂载到主服务。下面使用 GitHub App，具体权限见 [GitHub 接入](github.md)。让密钥管理工具将控制台随机令牌、模型密钥和 App 私钥分别写入 `dashboard-token`、`model-key`、`app.pem`。单行令牌可带换行，PEM 保留原格式。让容器 UID 10001 可读，例如在标准 Linux 主机上将目录和文件的属组设为 10001，目录 0750、文件 0640。确保宿主机该组不含不可信用户。

在 `.env` 中移除非空的同名明文凭证，保留以下设置。替换两个示例 ID。 全新实仓请另加一行 `COMPOSE_PROJECT_NAME=fp-prod`，确认项目名未被占用并清除终端中的同名变量。已有部署务必沿用原项目名和卷。

```dotenv
FORGEPILOT_PORT=8080
FORGEPILOT_TOKEN_FILE=/run/secrets/forgepilot/dashboard-token
FORGEPILOT_MODEL_KEY_FILE=/run/secrets/forgepilot/model-key
FORGEPILOT_APP_ID=1234
FORGEPILOT_INSTALLATION_ID=5678
FORGEPILOT_PRIVATE_KEY_FILE=/run/secrets/forgepilot/app.pem
```

## 部署预检

1.51 的一次性预检只在内部 Docker 探测超时时重新检查一次。两轮各有五秒时限，前一轮进程退出后才会启动下一轮。第二次仍失败时中止，请先排查主机压力。CPU 限额、镜像缺失、权限或配置错误不触发复查。

```sh
# 只运行预检可停在第一条命令。up 会自动重复检查。
sh scripts/deploy.sh live doctor --secrets
sh scripts/deploy.sh live up --secrets
sh scripts/deploy.sh live status --secrets
```

`doctor` 先校验 Compose 并构建镜像，然后用 [`compose run --rm --no-deps -T`](https://docs.docker.com/reference/cli/docker/compose/run/) 启动一次性检查。它可能拉取构建依赖、更新本地标签、创建卷和网络。程序不打开状态文件，不生成 `.env`，不发布端口或执行仓库代码。演示用 `demo doctor`，已有管理员令牌才会通过。首次演示可直接 `demo up` 自动生成令牌。

- `Control preflight` 提示配置、文件读取权限、令牌冲突、GitHub App 签名或服务商密钥问题。管理员令牌至少 24 个可打印 ASCII 字符。使用 GitHub 令牌时，任何一项非空 App 配置都会令检查失败。`-check` 只校验配置文件，不检查运行时凭据。`agent_sdk` 必须提供网关 Bearer 令牌，其他协议按服务商是否允许匿名访问配置。不会联网验证 GitHub 权限、模型额度或连通性。
- `Runner preflight` 提示 Docker 权限、`sandbox.cpu` 或 `test_image` 问题。用 `docker info --format '{{.NCPU}}'` 检查核数，显式设置不超过该值的 CPU 配额。使用 `docker pull` 准备每个测试镜像。在 `.env` 使用自定义 `FORGEPILOT_DOCKER_SOCKET` 时同时填写数字 `FORGEPILOT_DOCKER_GID`。执行器不应收到应用凭据。
- `up` 只有在两端适用检查通过后才会启动服务并等待就绪。预检不证明服务端口可用、卷可写或沙箱内测试命令正确。仍应检查 `/readyz` 并运行首个任务。

私仓请优先安装 GitHub App，确保 Checks 和 Commit statuses 可读。细粒度 PAT 无法读取私仓 Checks。使用其他受支持的 GitHub 令牌时，可将 App 的三项设置换成 `FORGEPILOT_GITHUB_TOKEN_FILE=/run/secrets/forgepilot/github-token`。不要同时设置同一个密钥的明文和文件变量。

每个非匿名的额外服务商使用独立文件。例如 [多服务商样例](../examples/multi-agent.json) 中的 `quality` 要求 `secrets/provider-quality`。使用相同的 UID 10001 可读权限及 `--secrets` 启动。此目录只挂载给主服务。密钥缺失会阻止启动，额外服务商不会借用默认模型密钥。

**临时验证也可使用环境变量。** 将 `FORGEPILOT_TOKEN`、`FORGEPILOT_GITHUB_TOKEN` 和 `FORGEPILOT_MODEL_KEY` 放入受保护的 `.env`，再执行 `sh scripts/deploy.sh live`。有 Docker 管理权限的人可读取容器环境变量，避免在 CI 日志中打印 `docker compose config` 或完整 `docker inspect`。

脚本默认从 `/var/run/docker.sock` 读取实际组号。使用自定义套接字时，在 `.env` 同时设置 `FORGEPILOT_DOCKER_SOCKET` 为绝对路径、`FORGEPILOT_DOCKER_GID` 为对应数字组号。不要将套接字权限改为全员可写。

直接使用 Compose 的等价命令如下，省略最后一个 `-f` 即为环境变量方式。

```sh
export FORGEPILOT_DOCKER_GID="$(stat -c '%g' /var/run/docker.sock)"
docker compose -f compose.yaml -f compose.live.yaml -f compose.secrets.yaml up -d --build --wait
```

## 3. 验收和故障排查

```sh
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
sh scripts/deploy.sh live logs --secrets
```

- `/healthz` 表示 HTTP 进程存活。`/readyz` 同时检查已知状态写入故障和独立执行器或本机 Docker 最近一次探测结果。正常为 200，未就绪为 503。不验证 GitHub 权限或模型额度。
- 初次启动应看到两个健康容器。若执行器失联，主服务会在探测失败后停止领取新任务，连接恢复后继续。探测周期约 10 秒，已开始的任务仍可能失败。手动暂停不影响健康状态。
- 登录后打开 **系统设置 → 状态与诊断**，检查实仓模式、仓库基准分支、执行器和模型目录。只对授权测试仓库的一个小 Issue 加标签，手动扫描。在 **待审批** 中检查补丁，批准后再核对 GitHub 草稿。
- runner 启动失败时，检查 `docker image inspect 镜像名`、套接字组号、配置可读权限和 0700 的 IPC 目录。确认镜像不需要在运行时下载依赖。禁止为解决权限问题挂载整个宿主机或改用 privileged。
- 令牌错误时检查是否误把变量名也粘贴进输入框。更换密钥或同一路径的部署配置前，先暂停调度，等待空闲并备份。请保留原容器运行。由下一节的 `reload` 负责停机和重建，单独 `restart` 不会重新解析 Compose 环境变量。

## 从 GHCR 拉取镜像

**试用主分支预览版。** 打开 [Release Docker images](https://github.com/destoryD/forgepilot/actions/workflows/release-images.yml)，选择对应 `main` 提交且上传作业通过的运行，复制摘要中的 `docker pull` 命令。三个包使用同一个 `X.Y.Z-preview-<提交前12位>` 标签。下载与该提交匹配的部署脚本。私有包需要先用有读取权限的账号[登录 GHCR](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry#authenticating-to-the-container-registry)。1.98 起，可把完整预览标签粘贴到向导。


例如，[这次预览](https://github.com/destoryD/forgepilot/actions/runs/53123603621)对应 [2f6c2cbe0fb1](https://github.com/destoryD/forgepilot/tree/2f6c2cbe0fb1892813d1409fe94d5cdd9e907807)。以下命令会拉取控制面和执行器，使用云端 SDK 时再按需拉取网关。

```sh
version=1.101.0-preview-2f6c2cbe0fb1
docker pull "ghcr.io/destoryd/forgepilot-server:$version" &&
docker pull "ghcr.io/destoryd/forgepilot-runner:$version"
# 可选
docker pull "ghcr.io/destoryd/forgepilot-gateway:$version"
```

如已打开演示控制台，可在「部署与服务商 → 打开向导」最后一步选择 **从 GHCR 拉取**。输入已发布的 `X.Y.Z`、`vX.Y.Z` 或完整预览标签，复制拉取命令到 Linux 主机运行。核对两份摘要后，全新实仓再复制标签命令。向导仅生成命令，无法检查包是否存在、是否公开或本机是否已登录。

**实仓请固定同一版本。** 控制面和执行器分两个包发布，连续拉取两次 `latest` 可能跨过一次更新。1.91 起，`doctor`、`up` 和 `upgrade` 使用 `--prebuilt` 时会检查本地镜像的组件、来源、版本和提交。若提示组件或版本不一致，请重新拉取同一正式版的两个包，核对摘要和项目标签，重新运行预检。维护期间不要同时改动标签。

选择[正式版](https://github.com/destoryD/forgepilot/releases)，确认对应的 [Release Docker images](https://github.com/destoryD/forgepilot/actions/workflows/release-images.yml) 已成功发布。进入同一版本的项目目录，使用支持 `!reset` 和 `up --wait` 的 Compose 插件、Python 3.8 以上、`sh` 和 `flock`。Docker 根据宿主机自动选择 Linux AMD64 或 ARM64。生产环境建议固定版本，按工作流摘要核对镜像摘要。

下面的安装步骤和向导均按版本标签引用镜像。1.96 起还可从发版摘要复制 [Docker 按摘要拉取](https://docs.docker.com/reference/cli/docker/image/pull/#pull-an-image-by-digest-immutable-identifier) 的命令，固定到经过验证的内容。仅按摘要拉取时，请在检查和设置本地标签的命令中将源镜像引用换成同一份 `镜像名@sha256:…`，不要假定本机的同名版本标签已经更新。

以下用 `v1.101.1` 举例。将 `version` 换成已发布的版本号，去掉开头的 `v`。所有部署都先拉取控制面。每次拉取后核对工作流摘要，命令失败或摘要不符时先停止。

```sh
set -e
version=1.101.1
docker pull "ghcr.io/destoryd/forgepilot-server:$version"
```

实仓再拉取执行器。

```sh
docker pull "ghcr.io/destoryd/forgepilot-runner:$version"
```

只有独立部署 SDK 网关时才需要第三个镜像。

```sh
docker pull "ghcr.io/destoryd/forgepilot-gateway:$version"
```

**新建演示**时，给控制面设置 Compose 项目标签。启动后按[演示登录说明](#1-启动演示)读取令牌。

```sh
export COMPOSE_PROJECT_NAME=fp-demo
present=$(docker image ls -q fp-demo-forgepilot:latest) || exit 1
[ -z "$present" ] || { echo "演示标签已占用，请先核对原项目" >&2; exit 1; }
docker image tag "ghcr.io/destoryd/forgepilot-server:$version" fp-demo-forgepilot:latest
sh scripts/deploy.sh demo up --prebuilt
curl -fsS http://127.0.0.1:8080/readyz
```

**全新实仓**使用独立目录。若演示占用了 8080 端口，请先停止演示，或在实仓 `.env` 中另设 `FORGEPILOT_PORT=9090`，同步调整访问地址。完成仓库授权、配置、文件密钥及测试镜像准备，把 `COMPOSE_PROJECT_NAME=fp-prod` 写入该目录的 `.env`，确认项目名未占用。自定义名称时须同步替换以下所有 `fp-prod`。核对摘要后执行，期间不要并发修改镜像。两个标签分两次写入，第二次失败时，先核对第一个标签再处理，切勿继续启动。

```sh
unset COMPOSE_PROJECT_NAME
grep -qx 'COMPOSE_PROJECT_NAME=fp-prod' .env || exit 1
(
  server=$(docker image inspect -f '{{.Id}}' "ghcr.io/destoryd/forgepilot-server:$version") || exit 1
  runner=$(docker image inspect -f '{{.Id}}' "ghcr.io/destoryd/forgepilot-runner:$version") || exit 1
  [ -n "$server" ] && [ -n "$runner" ] || exit 1
  for target in fp-prod-forgepilot:latest fp-prod-runner:latest; do
    present=$(docker image ls -q "$target") || exit 1
    if [ -n "$present" ]; then
      echo "标签已占用，停止新装 $target" >&2
      exit 1
    fi
  done
  docker image tag "$server" fp-prod-forgepilot:latest &&
  docker image tag "$runner" fp-prod-runner:latest
) || exit 1
# 两个标签均已设置，再预检并启动。
sh scripts/deploy.sh live doctor --prebuilt --secrets
sh scripts/deploy.sh live up --prebuilt --secrets
```

**已有服务**应保留原项目名和数据卷。先暂停并备份，按[预构建升级与回退](deployment.md#预构建升级与回退)替换对应项目标签并使用 `upgrade --prebuilt`。网关单独按 [SDK 网关部署步骤](providers.md#linux-部署-sdk-网关)配置。

遇到 `denied` 时，核对包名、发布状态与可见性。公开包支持匿名拉取。私有包需要有读取权限的账户先按 [GitHub 说明](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)登录 `ghcr.io`。

## 使用预构建镜像

当服务器不能访问镜像仓库时，在可信的同架构 Linux 构建机上用同一发布版准备镜像。构建机需要 BuildKit 及基础镜像访问权限，目标机需要 Docker Engine、支持 `!reset` 与 `up --wait` 的 Compose 插件、Python 3.8 以上、`sh`、`flock`。先核对两机器架构与目标代码版本。将输出放在项目目录以外，保留目标机自己的配置和密钥。

```sh
set -e
docker build --target server -t forgepilot-server:1.101.1 .
docker build --target runner -t forgepilot-runner:1.101.1 .
docker image save -o ../forgepilot-1.101.1.tar forgepilot-server:1.101.1 forgepilot-runner:1.101.1
(cd .. && sha256sum forgepilot-1.101.1.tar > forgepilot-1.101.1.tar.sha256)
```

将镜像归档和对应版本的项目文件传到目标机，独立核实来源及校验值。项目的 Linux 源码压缩包与 `docker image load` 所需的镜像归档格式不同。以下假设镜像与校验文件位于项目上一级目录。**已有部署沿用原项目名**，否则 Compose 会使用不同的数据卷。新环境为演示和实仓各用独立目录及项目名，之后的每次操作保持一致。

```sh
set -e
(cd .. && sha256sum -c forgepilot-1.101.1.tar.sha256)
docker image load -i ../forgepilot-1.101.1.tar
export COMPOSE_PROJECT_NAME=fp-demo
present=$(docker image ls -q fp-demo-forgepilot:latest) || exit 1
[ -z "$present" ] || { echo "演示标签已占用，请先核对原项目" >&2; exit 1; }
docker image tag forgepilot-server:1.101.1 fp-demo-forgepilot:latest
sh scripts/deploy.sh demo up --prebuilt
sh scripts/deploy.sh demo status
```

演示首次启动可自动创建仅属主可读写的 `.env`。从中读取令牌登录。已有容器时会拒绝再次执行 `up --prebuilt`。停过但尚未移除的容器可用原 Compose 项目的 `docker compose start` 启动。正常升级请按[预构建升级流程](deployment.md#预构建升级与回退)操作。

1.63 起，上例若由脚本新建 `.env`，会自动保存 `COMPOSE_PROJECT_NAME=fp-demo`。已有环境文件时，请核对实际项目名并按需手工补入。不要覆盖令牌等已有设置。实仓请在独立目录的 `.env` 固定实仓项目名。仅在终端里 `export` 会在重新登录后失效，直接执行 Compose 时终端中的同名变量会覆盖文件中的值。使用 1.67 或更新的 `deploy.sh` 时，如果 `.env` 写明固定的项目名，终端中的冲突值会被拦截。从演示切换到实仓或执行维护前，先检查并清除冲突的覆盖值。已有部署一律使用原项目名，核对原卷和镜像标签，避免指向新的空卷。

**切换前先确认宿主机端口。** 示例中的演示和实仓都默认绑定 `127.0.0.1:8080`。在上述演示目录仍选中 `fp-demo` 时执行 `sh scripts/deploy.sh demo down`，保留卷。希望同时运行两套服务时，改在另一个部署目录和独立终端设置 `COMPOSE_PROJECT_NAME=fp-prod`，并在实仓 `.env` 指定不同端口，例如 `FORGEPILOT_PORT=9090`，对应调整隧道和健康检查地址。请确保终端没有环境变量覆盖所选端口。

**如果要在新主机还原现有备份**，先给下面两张实仓镜像打标签，再按[从备份恢复](deployment.md#在新主机还原实仓备份)操作。还原前不要执行下面的启动命令。

实仓另需在目标机准备所有配置引用的测试镜像与离线依赖，完成前述配置、仓库授权和文件密钥准备后再启动。先导入镜像，以下示例假定在单独的实仓目录中首次部署。演示不连接第三方，实仓启动后按配置访问 GitHub 和模型服务，可能产生费用。 将 `COMPOSE_PROJECT_NAME=fp-prod` 固定在新项目的 `.env` 中。标签已存在时请停止并核实项目归属。

```sh
set -e
unset COMPOSE_PROJECT_NAME
grep -qx 'COMPOSE_PROJECT_NAME=fp-prod' .env || exit 1
for target in fp-prod-forgepilot:latest fp-prod-runner:latest; do
  present=$(docker image ls -q "$target") || exit 1
  [ -z "$present" ] || { echo "标签已占用，停止新装 $target" >&2; exit 1; }
done
docker image tag forgepilot-server:1.101.1 fp-prod-forgepilot:latest
docker image tag forgepilot-runner:1.101.1 fp-prod-runner:latest
sh scripts/deploy.sh live doctor --prebuilt --secrets
sh scripts/deploy.sh live up --prebuilt --secrets
sh scripts/deploy.sh live status --secrets
```

如果首次启动遇到端口占用，执行 `sh scripts/deploy.sh live status --secrets` 核对该项目的所有容器。控制服务可能尚未启动，执行器却已在运行。先查看[诊断和恢复步骤](deployment.md#首次启动失败后检查服务)。恢复时保留原数据卷、项目名和密钥。

单独执行 `doctor` 需要已有管理员令牌。预检会创建临时容器及命名卷。缺少镜像、文件权限不符或 Compose 无法移除构建配置时，命令停止并报告原因。可在各命令中省略 `--secrets` 使用原有环境变量配置。不要向未知来源的镜像提供凭据或 Docker 套接字。

## 4. 更新、备份、回滚

更新仓库清单或部署策略时先保留原配置和备份，用原子重命名替换文件后再重载。避免原地覆盖单文件挂载，详见[更换部署配置](deployment.md#更换部署配置)。

1.55 的维护脚本会保留已经确认的回退版本。回退后离线启动用 `up --prebuilt`，重新部署项目标签用 `upgrade --prebuilt`。普通 `up` 重新构建源码。请保留原卷、两份回退记录和回退镜像。详见[回退后如何重启](deployment.md#回退后如何重启)。

要核对已导入的控制服务与执行器程序版本，可[离线读取镜像版本](deployment.md#离线核对镜像版本)。

实仓 Compose 从 1.54 起默认直接查询本机 Docker 引擎，执行沙箱仍需 Docker CLI。兼容配置见[执行器启动失败](deployment.md#执行器启动失败)。独立执行器在开始监听前检查 Docker。当内部五秒时限耗尽时，会等检查结束后复查一次。日常健康检查保持单次。日志分类见[事件和级别](logging.md#事件和级别)。

只替换了挂载目录中的密钥或同一路径的部署配置时，普通 `up` 可能保留已加载的旧值。先暂停、等待空闲、备份，再按[同路径更新密钥和配置](deployment.md#同路径更新密钥和配置)执行 `reload`。镜像已更新则按原部署方式在下方选择一种升级流程。

详见[生产部署与恢复手册](deployment.md)。下面以文件凭证为例。环境变量模式省略 `--secrets`。演示改用 `demo`。切换模式前先用**原模式**执行 down，确保不会留下旧执行器。

**预构建镜像升级**

暂停调度，等现有任务、扫描和模型调用全部结束。保留现有服务运行，备份原配置、密钥和数据。核对原项目名与原卷。按上节校验并导入下一版的两个镜像，标记到原项目的服务标签，同步该版本的维护脚本与 Compose 文件。此路径不需要拉取 Git 仓库或在目标机编译源码。

```sh
sh scripts/deploy.sh live backup --secrets
sh scripts/deploy.sh live upgrade --prebuilt --secrets
sh scripts/deploy.sh live status --secrets
```

**源码升级**

```sh
# 在看板暂停调度，等待执行中的任务完成
sh scripts/deploy.sh live backup --secrets
git pull --ff-only
sh scripts/deploy.sh live upgrade --secrets
sh scripts/deploy.sh live status --secrets
```

数据保存在 [Docker 命名卷](https://docs.docker.com/engine/storage/volumes/) `data` 中，演示和实仓分别写入 `demo.json`、`live.json`。部署目录改名时保持 `COMPOSE_PROJECT_NAME` 不变。普通 down 保留卷，**不要使用 down -v**。备份命令导出指定模式的状态快照至 `backups/`，包括在线设置、审批记录、源码片段、失败日志和待恢复的发布请求。请妥善加密保存，单独保存配置和密钥。若部署策略变化且有在线覆盖，启动时会清除覆盖并暂停，按 [设置指南](console.md) 核对后再恢复。

升级成功后核对任务和分支再恢复调度。镜像回滚使用 `rollback`，数据恢复使用 `restore`。实仓普通还原后须由部署管理员核对 GitHub、账单和队列，确认后仍暂停。旧版回退另有[限制和操作顺序](deployment.md#退回格式-10-以前的实仓版本)。单机快照使用独占文件锁，不要给服务增加副本。

## 5. 隔离边界与 CI

主服务和执行器以 UID 10001、只读根文件系统、无额外 Linux capabilities 运行。主服务没有 Docker CLI 或 Docker 套接字。它通过私有 Unix 套接字传输测试文本，执行器仅允许配置中已有的镜像和命令组合，不接收 GitHub 或模型密钥。测试容器使用 UID 65534，断网、限额，不挂载宿主机目录或 Docker 套接字。

**执行器仍是受信任的高权限组件。** 能操作宿主 Docker 守护进程就可能获得宿主机控制权，参见 [Docker 守护进程安全说明](https://docs.docker.com/engine/security/)。请放在专用测试主机，只使用可信镜像和受审查的配置。不要对公网发布 Docker API。仓库内容和任务描述会送往配置的模型，接入前确认数据使用授权。

[Compose CI](../.github/workflows/compose.yml) 在独立 Linux 环境中使用一次性测试数据验证部署与故障恢复。手动运行 `bash scripts/test-compose.sh` 需要空闲的 18081 端口、Python 3、curl 和专用 Docker 测试环境，测试结束会清理该次临时项目和卷。不要在生产机上运行。
