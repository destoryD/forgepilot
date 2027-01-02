// Client-only editor. The server validates the draft but never installs it.
(() => {
  'use strict';

  const steps = ['仓库与测试', '模型与预算', '调度与审批', '导出与部署'];
  const maxProviders = 8;
  const protocols = '<option value="">OpenAI 兼容 · Chat Completions</option><option value="anthropic">Anthropic · Messages</option><option value="gemini">Google Gemini · GenerateContent</option><option value="agent_sdk">云端 Agent SDK</option>';
  const sdkHint = '可使用 OpenAI Agents、Pydantic AI 或自建服务的兼容网关。填写 HTTPS 根地址，本机回环地址可用 HTTP。系统自动追加 POST /runs 和 GET /models。必须在服务器配置 Bearer 密钥。使用内置网关时，可在网关容器中运行 /opt/venv/bin/python server.py --resolve writer，将 writer 换为实际名称，粘贴完整结果。';
  const providerID = /^[a-z][a-z0-9_]{0,31}$/;
  const defaultListen = '127.0.0.1:8080';
  const defaultData = 'data';
  const sandboxFields = [
    ['cpu', 'CPU（核）', 0.25, 16, 2],
    ['memory_mib', '内存（MiB）', 256, 32768, 1024],
    ['pids', '进程数', 32, 4096, 256],
    ['workspace_mib', '工作区（MiB）', 32, 4096, 128],
    ['tmp_mib', '临时目录（MiB）', 64, 16384, 768],
    ['slots', '测试并发上限', 1, 64, '并行执行器数'],
  ];
  const scanners = [
    ['issue', 'GitHub Issue', '带指定标签的开放 Issue'],
    ['ci', 'CI 失败', '基准分支上的失败检查'],
    ['fixme', '修复标记', '带 FIXME(forgepilot) 标记的注释'],
    ['missing_doc', '缺失文档', '缺少文档注释的 Go 导出声明'],
    ['todo', '代码待办', '带 TODO(forgepilot) 标记的注释'],
    ['duplicate', '重复分支', 'Go 中内容相同的 if / else 分支'],
    ['missing_test', '缺失测试', '可能缺少相关测试的 Go 导出函数'],
  ];
  const fields = [
    ['input_per_million_usd', '输入单价（美元 / 百万 Token）'],
    ['output_per_million_usd', '输出单价（美元 / 百万 Token）'],
    ['daily_usd', '每日费用上限（美元）'],
    ['scan_minutes', '扫描间隔（分钟）', 0, 525600],
    ['poll_minutes', 'PR 轮询间隔（分钟）', 1, 525600],
    ['workers', '并行执行器', 1, 64],
    ['daily_tasks', '每日新增任务', 1, 1e6],
    ['daily_prs', '每日新建 PR', 1, 1e6],
    ['timeout_minutes', '任务超时（分钟）', 1, 180],
    ['max_retries', '自动重试次数', 0, 8],
    ['max_files', '每次最多改动文件', 1, 50],
    ['max_lines', '每次最多改动行数', 1, 5000],
    ['model_concurrency','单模型并发上限（0 不另设上限）',0,64],
  ];
  const numbers = (start, end) => fields.slice(start, end).map(([name, label, min, max]) =>
    `<label>${label}<input id="setup-${name}" type="number" step="${min == null ? 'any' : 1}"
      min="${min ?? 0}" max="${max ?? 1e9}" required></label>`).join('');

  // Never interpolate user, repository or server strings in markup.
  const controls = `
    <section class="setup-step">
      <h3>允许 ForgePilot 修改哪些文件？</h3>
      <p class="muted">每个仓库单独设置改动范围和离线测试命令。模型可能读取范围外的相关代码片段，请先确认仓库允许发送到模型服务。</p>
      <div id="setup-repos"></div>
      <button type="button" class="btn" id="setup-add-repo">＋ 添加仓库</button>
      <div class="setup-box">
        <label>GitHub 身份（用于生成部署指引）
          <select id="setup-auth"><option value="app">GitHub App · 推荐</option><option value="token">GitHub 访问令牌</option></select>
        </label>
        <p class="muted">只授权选定仓库。Contents、Pull requests 需读写，Issues、Checks、Commit statuses 需只读。凭证请在服务器上单独配置。</p>
      </div>
    </section>

    <section class="setup-step" hidden>
      <h3>默认模型服务</h3>
      <p class="muted">服务需要能按角色约定返回 JSON。密钥仅在服务器上配置。</p>
      <label>接口协议<select id="setup-model_protocol">${protocols}</select></label>
      <label>接口根地址<input id="setup-model_endpoint" type="url" placeholder="https://models.example.com/v1" aria-label="接口根地址" required>
        <small id="setup-sdk-endpoint-warning" class="setup-alert" role="status" hidden></small>
        <small id="setup-endpoint-hint">按服务商填写带版本的根地址，如 /v1 或 Gemini 的 /v1beta。容器内 127.0.0.1 指向容器自身。</small>
        <small id="setup-sdk-hint" hidden>${sdkHint}容器内 127.0.0.1 指向容器自身。</small>
      </label>
      <label>备用密钥变量名（选填）<input id="setup-model_keys" spellcheck="false" placeholder="FORGEPILOT_MODEL_KEY_2, FORGEPILOT_MODEL_KEY_3">
        <small>只填变量名，禁止粘贴密钥。主密钥保留，最多增加 3 把，使用英文逗号分隔。仅遇到 401、403 或 429 时切换。SDK 生成请求还须由网关明确拒绝且未计费。</small>
      </label>
      <div class="setup-grid">
        <label>编码模型<input id="setup-model" placeholder="服务商提供的模型 ID" required></label>
        <label>审查模型（选填）<input id="setup-review_model" placeholder="留空时复用编码模型"></label>
      </div>
      <p class="muted" id="setup-alias-hint" hidden></p>
      <p class="muted" id="setup-pin-hint" role="status" hidden></p>
      <div class="setup-box">
        <h4>默认费率与每日预算</h4>
        <p class="muted">各 Agent 默认使用此费率，可在下方单独调整。每日额度在 UTC 00:00 重置。</p>
        <div class="setup-grid">${numbers(0, 3)}
          <div class="setup-cost"><span>单次最高预留（含重审）</span><strong id="setup-reserve">—</strong></div>
        </div>
        <p class="muted">完整执行与单次重审分别试算，取较高预留额。重审需有可用补丁并经人工确认。重试需再次预留，实际费用以模型服务商账单为准。</p>
        <p class="error" id="setup-review-limit" role="status" hidden></p>
      </div>
      <div class="setup-provider-group">
        <div class="setup-provider-title">
          <h4>额外服务商 <span id="setup-provider-count" class="muted"></span></h4>
          <button type="button" class="btn" id="setup-add-provider">＋ 添加服务商</button>
        </div>
        <p class="muted">可选。先添加服务商，再为 Agent 指定模型。请确认各服务商均有权接收仓库代码和任务内容。</p>
        <div id="setup-provider-list"></div>
      </div>
      <details class="setup-advanced" id="setup-prompts-panel">
        <summary>提示词库</summary>
        <label>提示词库 JSON
          <textarea id="setup-prompts" rows="6" maxlength="131072" spellcheck="false" placeholder="粘贴从系统设置导出的提示词库文件"></textarea>
          <small>包含模板正文。导入引用模板的角色文件前，请先在这里配置对应 ID 并核对内容。</small>
        </label>
      </details>
      <details class="setup-advanced" id="setup-agents-panel">
        <summary>多 Agent 协作与模型参数</summary>
        <div class="setup-embedded" id="setup-agents"></div>
      </details>
      <details class="setup-advanced" id="setup-routes-panel">
        <summary>模型路由规则</summary>
        <label>路由 JSON
          <textarea id="setup-routes" rows="6" maxlength="98304" spellcheck="false" placeholder="粘贴从系统设置导出的模型路由文件"></textarea>
          <small>留空使用各角色的默认模型。迁移到其他仓库前，请核对仓库名、服务商、单价和代码授权范围。部署后可在系统设置中逐条编辑。</small>
        </label>
      </details>
    </section>

    <section class="setup-step" hidden>
      <h3>设置任务来源与发布权限</h3>
      <label class="setup-check setup-approval">
        <input id="setup-require_approval" type="checkbox">
        <span>发布到 GitHub 前需要人工批准<small id="setup-approval-hint"></small></span>
      </label>
      <div class="setup-grid">
        ${scanners.map(([key, label, desc]) => `
          <label class="setup-check"><input type="checkbox" name="scanner" value="${key}">
            <span>${label}<small>${desc}</small></span></label>`).join('')}
        <label>Issue 标签<input id="setup-issue_label" required></label>
      </div>
      <div class="setup-grid">${numbers(3, 5)}</div>
      <p class="muted" id="setup-schedule-hint"></p>
      <div class="setup-box">
        <h4>执行与改动上限</h4>
        <div class="setup-grid limits">${numbers(5)}</div>
      </div>
      <details class="setup-advanced" id="setup-workflow-panel">
        <summary>高级工作流设置</summary>
        <div class="setup-embedded" id="setup-workflow"></div>
      </details>
      <details class="setup-advanced" id="setup-policies-panel">
        <summary>仓库策略</summary>
        <div class="setup-embedded" id="setup-policies"></div>
      </details>
      <details class="setup-advanced" id="setup-deployment-panel">
        <summary>部署主机与 Docker 沙箱</summary>
        <div class="setup-deployment">
          <h4>直接运行服务</h4>
          <p>通过 Go 程序直接启动时使用以下设置。Compose 会通过启动参数覆盖监听地址和数据目录，宿主机端口由 FORGEPILOT_PORT 指定。</p>
          <div class="setup-grid">
            <label>监听地址<input id="setup-listen" spellcheck="false" placeholder="${defaultListen}"></label>
            <label>数据目录<input id="setup-data_dir" spellcheck="false" placeholder="${defaultData}"></label>
          </div>
          <p id="setup-listen-hint" role="status"></p>
          <h4>测试沙箱资源上限</h4>
          <p>前五项限制单个测试容器。并发上限控制同时运行的测试数量，默认与部署时的并行执行器数一致。留空或填 0 使用默认值。</p>
          <p>每个测试容器的 CPU 上限不能超过 Docker 守护进程可用的核数。单核服务器请填 1，留空或填 0 会使用 2 核。</p>
          <div class="setup-grid limits">
            ${sandboxFields.map(([name, label, min, max, fallback]) => `
              <label>${label}
                <input type="number" id="setup-sandbox-${name}" min="0" max="${max}" step="${name === 'cpu' ? 'any' : 1}" placeholder="${fallback}">
                <small>${min} – ${max}</small>
              </label>`).join('')}
          </div>
          <p class="setup-isolation"><strong>固定隔离策略</strong>Docker 测试容器断网、以非 root 用户运行、根文件系统只读，仅执行已配置的白名单命令。这些限制不可关闭。</p>
        </div>
      </details>
    </section>

    <section class="setup-step" hidden>
      <div class="setup-pass"><strong>配置校验通过</strong><p id="setup-summary"></p></div>
      <p class="muted">仅检查配置格式与限制，未验证授权、模型连通性或镜像可用性。下载不会改变当前服务。</p>
      <details class="setup-preview" open>
        <summary>预览 config.json</summary>
        <pre id="setup-preview" tabindex="0"></pre>
      </details>
      <h3>Linux 实仓部署</h3>
      <p class="muted">向导只展示命令，不会执行。下方四步用于首次安装。已有实仓请按镜像来源查看维护指引。</p>
      <div class="setup-box" id="setup-install">
        <div class="setup-source" role="group" aria-label="服务镜像来源">
          <button type="button" id="setup-build" aria-pressed="true">在线构建</button>
          <button type="button" id="setup-prebuilt" aria-pressed="false">已导入本地镜像</button>
          <button type="button" id="setup-ghcr" aria-pressed="false" aria-controls="setup-ghcr-panel">从 GHCR 拉取</button>
        </div>
        <p id="setup-source-hint" role="status"></p>
        <div id="setup-ghcr-panel" hidden>
          <label>正式版本号或主分支预览标签
            <textarea id="setup-ghcr-version" rows="1" placeholder="粘贴 Actions 摘要中的标签" spellcheck="false"
              autocapitalize="none" autocomplete="off" aria-describedby="setup-ghcr-hint"></textarea>
          </label>
          <p id="setup-ghcr-hint" role="status"></p>
          <div id="setup-ghcr-commands" hidden>
            <div class="setup-command-title">
              <h4>拉取控制服务和执行器</h4>
              <button type="button" class="btn" id="setup-copy-pull">复制拉取命令</button>
            </div>
            <pre id="setup-ghcr-pull" tabindex="0" aria-label="拉取两个 GHCR 镜像"></pre>
            <p>两次拉取都成功后，按发布工作流摘要逐一核对镜像摘要。任一失败或不一致，请停止部署。SDK 网关单独配置。</p>
            <div class="setup-command-title">
              <h4>仅全新安装 · 设置项目标签</h4>
              <button type="button" class="btn" id="setup-copy-tag">复制标签命令</button>
            </div>
            <p>示例使用新项目名 <code>fp-prod</code>。改名时请同步替换命令中所有 <code>fp-prod</code> 和 .env 中的项目名。命令先检查两个标签是否空闲，执行期间请勿并发修改。任一步失败都请停止并核对本地标签。已有部署请按下方维护指引升级。</p>
            <pre id="setup-ghcr-tag" tabindex="0" aria-label="仅新装时设置 fp-prod 项目标签"></pre>
            <p id="setup-copy-status" role="status"></p>
          </div>
        </div>
        <details id="setup-maintenance">
          <summary>已有实仓 · 升级、重载与回滚</summary>
          <div class="setup-deployment">
            <p>沿用原部署目录和数据卷，将原项目名保存在 .env 的 <code>COMPOSE_PROJECT_NAME</code>。终端导出的同名变量优先，请先排除冲突。</p>
            <p>先暂停调度，等待任务、扫描和模型调用结束，备份数据、配置和密钥。保留原容器运行，由脚本停机重建。原部署未挂载密钥目录时，省略 <code>--secrets</code>。</p>
            <p><strong>升级运行中的服务</strong><br><span id="setup-upgrade-hint"></span><br><code id="setup-upgrade"></code></p>
            <p><strong>仅轮换密钥</strong><br>替换同路径的密钥文件后，用当前镜像重载服务。期间会短暂停机。<br><code id="setup-reload">sh scripts/deploy.sh live reload --secrets</code></p>
            <p><strong>回滚成功后，服务已启动。</strong>请保留回滚记录和镜像标签。<code>doctor --prebuilt</code>、<code>up --prebuilt</code> 和 <code>reload</code> 沿用回滚镜像。普通 <code>up</code> 会构建并尝试切换到当前源码。</p>
            <p>回滚期间，<code>doctor --prebuilt</code> 只预检回滚镜像。要预检并切换到项目标签对应的新镜像，请用 <code>upgrade --prebuilt</code>。</p>
            <p>已有容器（包括已停止的容器）时，<code>up --prebuilt</code> 会拒绝启动。仅在容器已移除且原卷中的调度已暂停时用它重建。若只停了服务，请按原 Compose 配置执行 <code>start</code>。详见 docs/deployment.md。</p>
          </div>
        </details>
      </div>
      <ol class="setup-guide">
        <li><h4>确认项目名、端口和文件</h4>
          <p>在 Linux 主机使用本机 Docker Engine、支持 up --wait 的 Compose 和 flock。若 demo 已占用端口，请先在原目录停止 demo，或为实仓另选空闲端口。</p>
          <p id="setup-new-project"><strong>仅全新安装</strong>使用独立目录和未被占用的项目名。在新目录的 .env 中分别设置 <code>COMPOSE_PROJECT_NAME=fp-prod</code> 和 <code>FORGEPILOT_PORT=8080</code>，按需调整示例值。终端导出的同名变量优先，请清除演示环境遗留的覆盖值。</p>
          <p>将下载的 config.json 放在 compose.yaml 同级，允许容器用户 UID 10001 读取。先备份已有文件，不要覆盖原配置。</p>
          <p>提前准备以下测试镜像，包含 /bin/sh、tar 和离线依赖。执行器不会自动拉取。</p>
          <pre id="setup-prepare" aria-label="测试镜像清单" tabindex="0"></pre>
        </li>
        <li><h4>单独配置密钥</h4>
          <p id="setup-secrets"></p>
          <div id="setup-provider-secrets" hidden>
            <p>额外服务商各自使用独立密钥。将密钥分别写入以下文件，备用密钥文件名与变量名相同。使用 --secrets 时会挂载到 /run/secrets/forgepilot/。匿名服务商不需要文件。</p>
            <pre id="setup-provider-files" tabindex="0"></pre>
          </div>
          <p>限制 secrets/ 目录和密钥文件的读取权限，只允许管理者和容器用户 UID 10001 访问。将以下变量写入权限为 0600 的 .env，移除对应的明文变量。不要提交密钥。</p>
          <p id="setup-model-secret">将默认模型的主密钥写入 <code>model-key</code>。使用备用密钥时必须提供主密钥。默认网关无需密钥且未配置默认备用密钥时，跳过该文件，从 .env 和终端环境中移除 <code>FORGEPILOT_MODEL_KEY</code> 和 <code>FORGEPILOT_MODEL_KEY_FILE</code>，复制示例时也请省略对应行。</p>
          <pre id="setup-env" tabindex="0" aria-label=".env 文件示例"></pre>
        </li>
        <li><h4>在部署目录预检并启动</h4>
          <p id="setup-ghcr-missing" hidden>请先在镜像来源处填写有效的版本号或预览标签，生成拉取、预检和启动命令。</p>
          <p>预检会运行临时容器，可能创建卷和网络。检查文件权限、凭据配置、Docker 和测试镜像，失败请先排查。</p>
          <pre id="setup-doctor" tabindex="0" aria-label="实仓预检命令"></pre>
          <p>通过后再启动。up 会重复预检。启动后可按配置访问 GitHub、调用模型并产生费用。</p>
          <pre id="setup-up" tabindex="0" aria-label="实仓启动命令"></pre>
        </li>
        <li><h4>只读核验</h4>
          <p>在服务器执行，按启动输出替换示例端口。确认 forgepilot 和 runner 均为 healthy，两次请求都返回 200 和 ok。</p>
          <pre id="setup-verify" tabindex="0" aria-label="只读状态与健康检查">sh scripts/deploy.sh live status --secrets
curl -q --noproxy '*' -fsS -w 'HTTP %{http_code}\\n' http://127.0.0.1:8080/healthz
curl -q --noproxy '*' -fsS -w 'HTTP %{http_code}\\n' http://127.0.0.1:8080/readyz</pre>
          <p>存活和就绪检查不验证 GitHub 权限或模型额度。远程管理请用 SSH 隧道。完整步骤见 docs/docker.md。</p>
        </li>
      </ol>
    </section>`;

  function repoCard(repo = {}) {
    const row = document.createElement('fieldset');
    row.className = 'setup-repo';
    row.innerHTML = `
      <legend></legend>
      <button class="plain setup-remove" type="button">移除仓库</button>
      <div class="setup-grid name">
        <label>GitHub 仓库<input name="name" required placeholder="组织或用户名/仓库名"></label>
        <label>基准分支<input name="base" required></label>
      </div>
      <label>允许修改的路径<textarea name="paths" rows="2" required placeholder="internal/&#10;pkg/checkout.go"></textarea>
        <small>每行一个相对路径，目录以 / 结尾。请避开根目录、隐藏文件和依赖清单。</small>
      </label>
      <label>排除路径（可选）<textarea name="exclude_paths" rows="2" placeholder="internal/private/&#10;fixtures/local.json"></textarea>
        <small>每行一个文件或目录，最多 128 项。目录以 / 结尾，区分大小写，不支持通配符。排除项优先，模型、扫描和测试沙箱都无法使用这些文件，可能影响构建。</small>
      </label>
      <div class="setup-grid">
        <label>Linux 测试镜像<input name="test_image" required></label>
        <label>测试命令<input name="test_command" required></label>
      </div>
      <p class="muted">镜像需内含 sh、tar 和离线测试依赖。参数按空白分隔，含空格的参数请使用 JSON 数组，如 ["sh","check.sh"]。</p>
      <div class="setup-grid">
        <label>仓库并发上限<input type="number" name="repo_workers" min="0" max="64" step="1" placeholder="继承全局设置"></label>
        <label>仓库每日预算（美元）<input type="number" name="repo_budget" min="0" max="1000000000" step="any" placeholder="共享全局预算"></label>
      </div>
      <small>留空或填 0 使用全局限制。启用单仓库上限后，仍需满足全局限制。</small>
      <label class="setup-enabled"><input type="checkbox" name="enabled" checked>启用此仓库</label>`;
    const set = (name, value) => { row.querySelector(`[name="${name}"]`).value = value; };
    set('name', repo.name || '');
    set('base', repo.base || 'main');
    set('repo_workers',repo.workers || '');
    set('repo_budget',repo.daily_usd || '');
    set('paths', (repo.paths || []).join('\n'));
    set('exclude_paths', (repo.exclude_paths || []).join('\n'));
    set('test_image', repo.test_image || 'golang:1.24-bookworm');
    set('test_command', repo.test_command ? JSON.stringify(repo.test_command) : 'go test ./...');
    return row;
  }

  function providerCard(provider = {}) {
    const row = document.createElement('fieldset');
    row.className = 'setup-provider';
    row.innerHTML = `
      <legend></legend>
      <button class="plain setup-remove-provider" type="button">移除服务商</button>
      <div class="setup-grid">
        <label>服务商 ID<input name="provider_id" required autocapitalize="none" spellcheck="false" placeholder="例如 reviewer_eu"></label>
        <label>接口根地址<input name="provider_endpoint" type="url" required placeholder="https://models.example.com/v1" aria-label="接口根地址">
          <small class="setup-alert setup-sdk-endpoint-warning" role="status" hidden></small>
        </label>
      </div>
      <label>接口协议<select name="provider_protocol">${protocols}</select></label>
      <p class="muted setup-sdk-hint" hidden>${sdkHint}在角色中填入已部署的 Agent 别名。</p>
      <label>备用密钥变量名（选填）<input name="provider_keys" spellcheck="false">
        <small>只填本服务商的变量名，禁止粘贴密钥。最多 3 个，使用英文逗号分隔。匿名服务商请留空。</small>
      </label>
      <label class="setup-enabled"><input name="provider_anonymous" type="checkbox">此服务商无需 API 密钥</label>
      <p class="muted setup-provider-key"></p>`;
    row.querySelector('[name="provider_id"]').value = provider.id || '';
    row.querySelector('[name="provider_endpoint"]').value = provider.endpoint || '';
    row.querySelector('[name="provider_protocol"]').value = provider.protocol || '';
    row.querySelector('[name="provider_anonymous"]').checked = !!provider.anonymous;
    return row;
  }

  function readProvider(row, seen) {
    const idInput = row.querySelector('[name="provider_id"]');
    const endpoint = row.querySelector('[name="provider_endpoint"]');
    const id = idInput.value.trim();
    if (seen) {
      if (!providerID.test(id) || id === 'default')
        problem(idInput, '服务商 ID 需以小写字母开头，仅含小写字母、数字和下划线，最多 32 位，不能使用 default。');
      if (seen.has(id)) problem(idInput, '服务商 ID 重复。每个服务商需设置独立 ID。');
      seen.add(id);
      validateModel(endpoint);
    }
    const provider = {id, endpoint: endpoint.value.trim()};
    const protocol = row.querySelector('[name="provider_protocol"]').value;
    if (protocol) provider.protocol = protocol;
    if (row.querySelector('[name="provider_anonymous"]').checked) {
      if (seen && protocol==='agent_sdk') problem(row.querySelector('[name="provider_protocol"]'), '云端 Agent SDK 需要 Bearer 密钥，无法使用匿名访问。');
      provider.anonymous = true;
    }
    return provider;
  }

  function dialogShell() {
    const dlg = document.createElement('dialog');
    dlg.id = 'setup-wizard';
    dlg.setAttribute('aria-labelledby', 'setup-title');
    dlg.innerHTML = `
      <header class="dialog-title">
        <h2 id="setup-title">实仓接入向导</h2>
        <button class="plain square" type="button" id="setup-close" aria-label="关闭接入向导">×</button>
      </header>
      <nav aria-label="配置步骤">${steps.map((step, i) =>
        `<button class="plain" type="button" disabled><b>${i + 1}</b>${step}</button>`).join('')}</nav>
      <form autocomplete="off" novalidate>
        <div class="body">
          <p class="muted" id="setup-loading" role="status">正在读取当前配置…</p>
          <div id="setup-panels" hidden>${controls}</div>
        </div>
        <div class="error" id="setup-error" role="alert" hidden></div>
        <footer>
          <span class="muted" id="setup-note" role="status"></span>
          <button class="btn" type="button" id="setup-back" hidden>上一步</button>
          <button class="btn primary" type="submit" id="setup-next" disabled>下一步</button>
        </footer>
      </form>`;
    return dlg;
  }

  const secretPattern = /-----BEGIN [A-Z ]*PRIVATE KEY-----|(?:gh[opsur]_|github_pat_|sk-)[a-z\d_-]{12,}|(?:token|secret|password|api[_-]?key)\s*[:=]|bearer\s+\S+|:\/\/[^/\s]*@/i;

  function problem(input, message) {
    const advanced = input.closest('.setup-advanced');
    if (advanced) advanced.open = true;
    input.setAttribute('aria-invalid', 'true');
    input.focus();
    throw new Error(message);
  }

  function command(input) {
    const text = input.value.trim();
    let args;
    if (text.startsWith('[')) {
      try { args = JSON.parse(text); } catch { problem(input, '测试命令的 JSON 数组格式有误。'); }
    } else {
      if (/[|;&><\x60'"\\]/.test(text)) problem(input, '测试命令按参数执行，不自动调用 Shell。复杂参数请使用 JSON 数组。');
      args = text.split(/\s+/);
    }
    if (!Array.isArray(args) || args.length < 1 || args.length > 128 ||
        args.some(arg => typeof arg !== 'string' || /[\u0000-\u001f\u007f]/.test(arg) ||
          new TextEncoder().encode(arg).length > 4096 || secretPattern.test(arg)) ||
        !args[0].trim() || args[0].startsWith('-')) {
      problem(input, '请提供不含密钥的有效测试命令和字符串参数。');
    }
    return args;
  }

  function repoBudget(input) {
    if (!input.validity.valid) return NaN;
    if (!input.value) return 0;
    // Do not let the live estimate or export fall back to a shared budget.
    return window.ForgeAgents.losesAmount(input.value) ? NaN : Number(input.value);
  }

  function readRepo(row, seen) {
    const input = name => row.querySelector(`[name="${name}"]`);
    const name = input('name').value.trim();
    if (!/^[a-z\d][a-z\d-]*\/[a-z\d_][a-z\d_.-]*$/i.test(name))
      problem(input('name'), '仓库请填写 owner/repo，不含 GitHub 网址。');
    if (seen.has(name.toLowerCase())) problem(input('name'), '仓库重复，请合并同一仓库的路径设置。');
    seen.add(name.toLowerCase());
    const base = input('base').value.trim();
    if (!/^[a-z\d_][a-z\d_./-]{0,254}$/i.test(base) || base.includes('..') ||
        base.endsWith('.') || base.split('/').some(p => !p || p.startsWith('.') || p.endsWith('.lock')))
      problem(input('base'), '请填写有效分支名，例如 main 或 release/v2。');
    const paths = input('paths').value.split('\n').map(p => p.trim()).filter(Boolean);
    if (!paths.length || paths.some(p => /[\\:*?\x00-\x1f]/.test(p) ||
        p.replace(/\/$/, '').split('/').some(part => !part || part.startsWith('.') || part.trim() !== part)))
      problem(input('paths'), '路径必须相对于仓库，每行一项，不支持通配符、隐藏目录或上级目录。');
    const image = input('test_image').value.trim();
    if (image.length > 512 || !/^[a-zA-Z0-9][a-zA-Z0-9./_:-]*(@sha256:[a-f0-9]{64})?$/.test(image))
      problem(input('test_image'), '请填写镜像名称，可带标签或 sha256 摘要。');
    const result={name, base, paths: [...new Set(paths)], test_image: image, test_command: command(input('test_command'))};
    const excluded=input('exclude_paths').value.split('\n').filter(p=>p.length);
    const size=s=>new TextEncoder().encode(s).length;
    if (excluded.length>128 || new Set(excluded).size!==excluded.length)
      problem(input('exclude_paths'), '最多可排除 128 个不同的路径，请移除重复项。');
    for (const path of excluded) {
      const trimmed=path.replace(/\/$/,'');
      if (size(trimmed)>512 || /[\\:*?\[\]{}"<>|\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/u.test(trimmed) ||
          trimmed.split('/').some(p=>!p || p.trim()!==p || p.endsWith('.') || size(p)>255))
        problem(input('exclude_paths'), '排除项须为有效相对路径，不能使用通配符或上级目录。');
    }
    if (paths.every(p=>excluded.some(x=>x===p || x.endsWith('/') && p.startsWith(x))))
      problem(input('exclude_paths'), '请至少保留一项允许路径。');
    if (excluded.length) result.exclude_paths=excluded;
    const workers=input('repo_workers'), budget=input('repo_budget');
    if (!workers.validity.valid) problem(workers,'请检查仓库并发数。');
    if (workers.valueAsNumber>0) result.workers=workers.valueAsNumber;
    const daily=repoBudget(budget);
    if (!Number.isFinite(daily)) problem(budget,'仓库每日预算无效或过小。请检查金额，若要共享全局预算请留空或明确填 0。');
    if (daily>0) result.daily_usd=daily;
    return result;
  }

  // A custom gateway can use either route name as a mount point. Warn
  // without rewriting the base URL or repeating any part of it in the UI.
  function sdkEndpointWarning(input, warning, sdk) {
    let show = false;
    if (sdk) {
      try {
        const url = new URL(input.value.trim());
        show = /^https?:$/.test(url.protocol) && /\/(?:models|runs)\/*$/.test(url.pathname);
      } catch { /* Incomplete input is checked by validateModel on submit. */ }
    }
    const message = show ? '请核对根地址，避免重复追加 /models 或 /runs。若这是自建网关的挂载前缀，可以保留。' : '';
    if (warning.textContent === message) return;
    warning.hidden = !show;
    warning.textContent = message;
  }

  function validateModel(input) {
    let url;
    try { url = new URL(input.value.trim()); } catch { problem(input, '请填写完整的模型接口根地址。'); }
    const local = /^(localhost|127\.\d+\.\d+\.\d+|\[::1\])$/.test(url.hostname);
    if (url.username || url.password || /[?#\\\s]/.test(input.value.trim()) ||
        (url.protocol !== 'https:' && !(local && url.protocol === 'http:')))
      problem(input, '远程服务需使用 HTTPS。地址不能含账号、口令、查询参数或片段。');
    if (/\/chat\/completions\/?$/.test(url.pathname))
      problem(input, '请删除地址末尾的 /chat/completions，系统会自动追加。');
  }

  function showPreview(dlg, config, app) {
    const show = (id, txt) => { dlg.querySelector('#setup-' + id).textContent = txt; };
    const repos = config.repositories;
    const scan = !config.scanners.length ? '仅手动建任务' : config.scan_minutes ? `每 ${config.scan_minutes} 分钟扫描` : '手动扫描';
    const providers = config.model_providers || [];
    const team = config.agents || {};
    const roles = 2 + [team.planner, team.repair, ...(team.specialists || [])].filter(r => r?.enabled).length;
    const enabled=repos.map(r=>r.name).filter(name=>!config.disabled_repos.includes(name));
    const mode=window.ForgeRepoPolicies.approvalMode(config,enabled);
    const approval=!enabled.length?'所有仓库已停用':mode==='manual'?'人工批准后发布':mode==='mixed'?'按仓库分别审批或自动发布草稿':'自动发布草稿';
    show('summary', `已启用 ${repos.length - config.disabled_repos.length} / ${repos.length} 个仓库 · ${roles} 个 Agent · ${providers.length + 1} 个模型服务商 · ${scan} · ${approval}`);
    show('preview', JSON.stringify(config, null, 2));
    const images = [...new Set(repos.map(repo => repo.test_image))];
    // Keep repository inputs in a plain inventory, outside shell commands.
    show('prepare', images.join('\n'));
    const common = '使用密钥管理工具，在项目 secrets/ 目录准备 dashboard-token（至少 24 个随机可打印 ASCII 字符，首尾不能有空格）和 ';
    show('secrets', common + (app
      ? 'app.pem（GitHub App 的 PEM 私钥）。为目标仓库启用 Checks 和 Commit statuses 读取权限。安装 App 后将下方两个占位符换成实际的 App ID 和安装 ID。请清除旧的 GitHub 令牌变量。'
      : 'github-token（有指定仓库权限的访问令牌）。细粒度 PAT 无法读取私仓 Checks，建议改用 GitHub App。使用令牌时请清除旧的 App 变量。'));
    const files = providers.filter(p => !p.anonymous).map(p => 'secrets/provider-' + p.id);
    for (const name of Object.values(config.model_key_envs || {}).flat()) files.push('secrets/' + name);
    dlg.querySelector('#setup-provider-secrets').hidden = !files.length;
    show('provider-files', files.join('\n'));
    show('env', [
      'FORGEPILOT_TOKEN_FILE=/run/secrets/forgepilot/dashboard-token',
      'FORGEPILOT_MODEL_KEY_FILE=/run/secrets/forgepilot/model-key',
      ...(app ? [
        'FORGEPILOT_APP_ID=<APP_ID>',
        'FORGEPILOT_INSTALLATION_ID=<INSTALLATION_ID>',
        'FORGEPILOT_PRIVATE_KEY_FILE=/run/secrets/forgepilot/app.pem',
      ] : ['FORGEPILOT_GITHUB_TOKEN_FILE=/run/secrets/forgepilot/github-token']),
    ].join('\n'));
  }

  function download(json) {
    const a = document.createElement('a');
    const uri = URL.createObjectURL(new Blob([json + '\n'], {type: 'application/json'}));
    a.href = uri;
    a.download = 'config.json';
    try { a.click(); }
    finally { setTimeout(() => URL.revokeObjectURL(uri), 1000); }
  }

  window.openSetupWizard = function openSetupWizard() {
    if (!window.pilotIsAdmin?.() || document.getElementById('setup-wizard')) return;
    const dlg = dialogShell();
    const session = new AbortController();
    const {signal} = session;
    const get = id => dlg.querySelector('#setup-' + id);
    const all = selector => Array.from(dlg.querySelectorAll(selector));
    const value = key => get(key).value.trim();
    const nav = all('nav button');
    const panels = all('.setup-step');
    const textFields = ['issue_label', 'model_endpoint', 'model', 'review_model'];
    const repos = get('repos');
    const next = get('next');
    const back = get('back');
    const note = get('note');
    const error = get('error');
    let step = 0;
    let busy = false;
    let initialized = false;
    let agentEditor, workflowEditor, policyEditor;
    let initialAgents, initialWorkflow;
    let original, exported, preview;

    // Deployment instructions are local to this dialog. Do not include the
    // version or selected source in the draft, request or downloaded file.
    const sources = {
      build: {
        hint: '服务器需启用 BuildKit，能拉取基础镜像。预检和启动均会构建服务镜像，可能更新本地标签。',
        upgrade: '先将工作目录切到已核验的发布版本。升级命令会构建并预检新镜像。',
      },
      prebuilt: {
        hint: '需 Python 3.8+ 和支持 !reset 的 Compose。请核验并导入同版本、同架构的可信镜像。已有部署沿用原项目名。新装示例标签为 fp-prod-forgepilot:latest 和 fp-prod-runner:latest。不会构建或拉取服务镜像。',
        upgrade: '离线升级请同步同版本的脚本和 Compose 文件，核验并导入控制服务和执行器镜像，按原项目名打标签。升级命令会预检并切换到这两个标签对应的镜像。',
      },
      ghcr: {
        hint: '确认 GitHub Actions 已成功上传镜像，准备同一提交的脚本和 Compose 文件。需能访问 ghcr.io，安装 Python 3.8+ 和支持 !reset 的 Compose。私有包需先登录。向导不会联网查询。',
        upgrade: '核对拉取的两个镜像与发布摘要，使用同版本的脚本和 Compose 文件，按原项目名成对更新控制服务和执行器标签。升级命令会预检并切换到这两个标签对应的镜像。',
      },
    };
    let source = 'build';
    let copyRequest = 0;
    const release = get('ghcr-version');

    function imageCommands() {
      // The textarea preserves pasted newlines. Reject the entire value,
      // including whitespace, before it can become part of a shell command.
      const ghcr = source === 'ghcr';
      const raw = ghcr ? release.value : '';
      const tag = raw.replace(/^v/, '');
      const match = tag.length <= 128 && /^(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}(?:-preview-([a-f0-9]{12}))?$/.exec(tag);
      const commit = match && match[1];
      const valid = !!match && (!commit || raw === tag);
      const missing = ghcr && !valid;
      const hint = get('ghcr-hint');
      if (raw && !valid) release.setAttribute('aria-invalid', 'true');
      else release.removeAttribute('aria-invalid');
      hint.classList.toggle('setup-alert', !!raw && (!valid || !!commit));
      if (!raw) hint.textContent = ghcr ? '正式版可填 X.Y.Z 或 vX.Y.Z。预览标签以 -preview- 和 12 位提交号结尾。' : '';
      else if (!valid) hint.textContent = '正式版请填 X.Y.Z 或 vX.Y.Z。预览版请粘贴完整标签，格式如 1.97.0-preview-b688a5c01f5d。最多 128 位，不含空格、换行或数字前导零。';
      else if (commit) hint.textContent = '主分支预览版，提交 ' + commit + '。请配套使用该提交的部署文件。生产环境建议使用正式版。';
      else hint.textContent = '将使用固定版本 ' + tag + '。请在服务器上执行命令。';
      get('ghcr-commands').hidden = !valid;
      copyRequest++;
      get('copy-status').textContent = '';
      const server = 'ghcr.io/destoryd/forgepilot-server:' + tag;
      const runner = 'ghcr.io/destoryd/forgepilot-runner:' + tag;
      get('ghcr-pull').textContent = valid ? 'docker pull ' + server + ' &&\ndocker pull ' + runner : '';
      // Resolve both IDs and check both destinations before writing either tag.
      get('ghcr-tag').textContent = valid ? `(
  server=$(docker image inspect -f '{{.Id}}' ${server}) || exit 1
  runner=$(docker image inspect -f '{{.Id}}' ${runner}) || exit 1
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
)` : '';
      get('ghcr-missing').hidden = !missing;
      get('upgrade-hint').textContent = missing ? '请先填写有效的版本号或预览标签，再生成升级命令。' : sources[source].upgrade;
      for (const action of ['doctor','up','upgrade']) {
        get(action).hidden = missing;
        get(action).textContent = missing ? '' : 'sh scripts/deploy.sh live ' + action +
          (source === 'build' ? '' : ' --prebuilt') + ' --secrets';
      }
    }
    function installation() {
      for (const id of Object.keys(sources)) get(id).setAttribute('aria-pressed', String(id === source));
      get('source-hint').textContent = sources[source].hint;
      get('ghcr-panel').hidden = source !== 'ghcr';
      imageCommands();
    }
    for (const id of Object.keys(sources)) get(id).onclick = () => {
      source = id;
      installation();
    };
    for (const id of ['pull','tag']) get('copy-' + id).onclick = async () => {
      const attempt = ++copyRequest;
      const block = get('ghcr-' + id);
      const text = block.textContent;
      const active = () => attempt === copyRequest && current() && step === 3 && source === 'ghcr' && text && block.textContent === text;
      if (!active()) return;
      const status = get('copy-status');
      status.textContent = '';
      block.before(status);
      try {
        await navigator.clipboard.writeText(text);
        if (active()) status.textContent = id === 'pull' ? '已复制拉取命令。' : '已复制新装标签命令。';
      } catch {
        if (!active()) return;
        block.focus();
        window.getSelection()?.selectAllChildren(block);
        status.textContent = '浏览器无法写入剪贴板，请手动复制选中的命令。';
      }
    };

    // Compare raw fields even if they are incomplete. Embedded editors own
    // their drafts, including policies for repositories outside the current
    // selector. Folding a card or changing the GitHub setup guide is UI only.
    function signature() {
      const values = all('#setup-panels :is(input, textarea, select)')
        .filter(el => el.id !== 'setup-auth' && el !== release && !el.closest('.setup-embedded'))
        .map(el => [el.name || el.id, el.type === 'checkbox' ? el.checked : el.value, el.validity.badInput]);
      return JSON.stringify([values, agentEditor?.getValue(), workflowEditor?.getValue(), policyEditor?.getValue(),
        all('.setup-embedded input[type="number"]').some(el => el.validity.badInput)]);
    }
    function dirty() {
      if (!initialized) return false;
      const current = signature();
      return current !== original && current !== exported;
    }
    function dispose() {
      if (signal.aborted) return;
      session.abort();
      initialized = false;
      original = exported = preview = promptCache = undefined;
      initialAgents = initialWorkflow = agentEditor = workflowEditor = policyEditor = undefined;
      const toast = dlg.querySelector('#toast');
      if (toast) document.body.append(toast);
      if (dlg.open) dlg.close();
      dlg.remove();
      dlg.replaceChildren();
    }
    function current(err) {
      if (!signal.aborted && dlg.open && dlg.isConnected && window.pilotIsAdmin?.() &&
          err?.status !== 401 && err?.status !== 403) return true;
      dispose();
      return false;
    }
    function requestClose() {
      if (current() && (!dirty() || window.confirm('接入配置尚未导出。放弃本次修改并关闭向导？'))) dispose();
    }

    function refreshRepos() {
      const list = all('.setup-repo');
      list.forEach((row, i) => {
        row.querySelector('legend').textContent = '仓库 ' + String(i + 1).padStart(2, '0');
        row.querySelector('.setup-remove').hidden = list.length === 1;
      });
    }
    function addRepo(repo) {
      const row = repoCard(repo);
      row.querySelector('.setup-remove').onclick = () => {
        row.remove();
        refreshRepos();
        error.hidden = true;
        get('add-repo').focus();
      };
      repos.append(row);
      return row;
    }
    get('add-repo').onclick = () => {
      const row = addRepo();
      refreshRepos();
      row.querySelector('[name="name"]').focus();
    };

    function refreshProtocol() {
      const sdk = value('model_protocol')==='agent_sdk';
      get('endpoint-hint').hidden = sdk;
      get('sdk-hint').hidden = get('alias-hint').hidden = !sdk;
      get('alias-hint').textContent = sdk ? window.ForgeAgents.agentSDK.aliasHint : '';
      get('model_endpoint').placeholder = sdk ? 'https://agents.example.com' : 'https://models.example.com/v1';
      get('model_endpoint').setAttribute('aria-describedby', sdk ? 'setup-sdk-endpoint-warning setup-sdk-hint' : 'setup-endpoint-hint');
      get('model').placeholder = sdk ? '例如 writer-v1' : '服务商提供的模型 ID';
      get('review_model').placeholder = sdk ? '例如 reviewer-v1，可留空' : '留空时复用编码模型';
      for (const key of ['model', 'review_model']) get(key).removeAttribute('aria-invalid');
    }
    function refreshProviders() {
      const rows = all('.setup-provider');
      get('add-provider').disabled = rows.length >= maxProviders;
      get('provider-count').textContent = rows.length + ' / ' + maxProviders;
      rows.forEach((row, i) => {
        row.querySelector('legend').textContent = '服务商 ' + String(i + 1).padStart(2, '0');
        const sdk = row.querySelector('[name="provider_protocol"]').value==='agent_sdk';
        const checkbox = row.querySelector('[name="provider_anonymous"]');
        if (sdk) checkbox.checked = false;
        checkbox.disabled = sdk;
        row.querySelector('.setup-sdk-hint').hidden = !sdk;
        const endpoint = row.querySelector('[name="provider_endpoint"]');
        const warning = row.querySelector('.setup-sdk-endpoint-warning');
        warning.id = 'setup-sdk-endpoint-warning-' + i;
        endpoint.setAttribute('aria-describedby', warning.id);
        endpoint.placeholder = sdk ? 'https://agents.example.com' : 'https://models.example.com/v1';
        sdkEndpointWarning(endpoint, warning, sdk);
        const {id, anonymous} = readProvider(row);
        row.querySelector('[name="provider_keys"]').placeholder = anonymous ? '' :
          providerID.test(id) && id !== 'default' ? 'FORGEPILOT_PROVIDER_' + id.toUpperCase() + '_KEY_2' : '请先填写服务商 ID';
        row.querySelector('.setup-provider-key').textContent = anonymous
          ? '请求不会附带 API 密钥。仅在已确认服务允许匿名访问时勾选。'
          : providerID.test(id) && id !== 'default'
            ? `部署时需单独准备 secrets/provider-${id}，不会复用默认服务商的密钥。`
            : 'ID 以小写字母开头，仅含小写字母、数字和下划线，最多 32 位。';
      });
      agentEditor?.refresh();
      agentEditor?.validate();
    }
    function addProvider(provider) {
      const row = providerCard(provider);
      row.querySelector('.setup-remove-provider').onclick = () => {
        row.remove();
        refreshProviders();
        editorChanged();
        get('add-provider').focus();
      };
      get('provider-list').append(row);
      return row;
    }
    get('add-provider').onclick = () => {
      if (all('.setup-provider').length >= maxProviders) return;
      const row = addProvider();
      refreshProviders();
      editorChanged();
      row.querySelector('[name="provider_id"]').focus();
    };

    function modelKeys() {
      const envs = Object.create(null);
      function read(input, id, anonymous = false) {
        const text = input.value.trim();
        if (!text) return;
        if (anonymous) problem(input, '匿名服务商不能配置备用密钥，请清空变量名或取消匿名访问。');
        const names = text.split(',').map(name => name.trim());
        if (names.length > 3 || new Set(names).size !== names.length)
          problem(input, '每个服务商最多配置 3 个不同的备用变量名。');
        const prefix = id === 'default' ? 'FORGEPILOT_MODEL_KEY_' : 'FORGEPILOT_PROVIDER_' + id.toUpperCase() + '_KEY_';
        for (const name of names) {
          const suffix = name.slice(prefix.length);
          if (!name.startsWith(prefix) || !/^[A-Z0-9]{1,16}$/.test(suffix) || suffix === 'FILE' || suffix === 'KEY')
            problem(input, '请填写类似 ' + prefix + '2 的变量名。后缀限 1 至 16 位大写字母或数字，不能使用 FILE 或 KEY。');
        }
        envs[id] = names;
      }
      read(get('model_keys'), 'default');
      for (const row of all('.setup-provider')) {
        const {id, anonymous} = readProvider(row);
        read(row.querySelector('[name="provider_keys"]'), id, anonymous);
      }
      return envs;
    }

    // Called by the shared editors while fields are still being edited.
    // Do not call getValue() from this callback or validate incomplete input here.
    let promptCache;
    function optionsConfig() {
      const cfg = {mode: 'live',repositories:all('.setup-repo').map(row=>({
        name:row.querySelector('[name="name"]').value.trim(),daily_usd:repoBudget(row.querySelector('[name="repo_budget"]'))
      }))};
      const raw=value('prompts');
      if (raw) {
        if (promptCache?.raw!==raw) {
          try {promptCache={raw,templates:window.ForgePrompts.parse(raw)};}
          catch (e) {promptCache={raw,error:e.message};}
        }
        if (promptCache.error) cfg.invalidPrompts=promptCache.error;
        else cfg.prompt_templates=promptCache.templates;
      }
      if (value('model_protocol')) cfg.model_protocol = value('model_protocol');
      for (const name of textFields) cfg[name] = value(name);
      for (const [name] of fields) cfg[name] = Number(value(name));
      cfg.model_providers = all('.setup-provider').map(row => readProvider(row));
      cfg.scanners = all('[name="scanner"]:checked').map(box => box.value);
      cfg.require_approval = get('require_approval').checked;
      return cfg;
    }
    function agentValue() {
      return agentEditor ? agentEditor.getValue() : initialAgents;
    }
    function workflowConfig(strict=false) {
      const cfg={...optionsConfig(),agents:agentValue()};
      if (strict===true && cfg.invalidPrompts) problem(get('prompts'),cfg.invalidPrompts);
      if (value('routes')) {
        try {cfg.model_routes=window.ForgeRoutes.parse(value('routes'), cfg);}
        catch (e) {
          if (strict===true) problem(get('routes'), e.message);
          cfg.invalidRoutes=true;
        }
      }
      return cfg;
    }
    function loadDeployment(draft) {
      // Container overrides are unsuitable defaults for a standalone server.
      const compose = draft.listen === ':8080';
      get('listen').value = compose ? defaultListen : draft.listen || defaultListen;
      get('data_dir').value = compose && draft.data_dir === '/var/lib/forgepilot'
        ? defaultData : draft.data_dir || defaultData;
      for (const [name] of sandboxFields) get('sandbox-' + name).value = draft.sandbox?.[name] || '';
    }
    function deploymentConfig() {
      const listen = value('listen') || defaultListen;
      const address = /^(?:\[[\da-f:.]+]|[a-z\d._-]*):(\d{1,5})$/i.exec(listen);
      if (!address || Number(address[1]) < 1 || Number(address[1]) > 65535)
        problem(get('listen'), '请填写监听地址和 1 到 65535 之间的端口，例如 127.0.0.1:8080 或 [::1]:8080。');
      const data_dir = value('data_dir') || defaultData;
      if (/[\x00-\x1f\x7f]/.test(data_dir)) problem(get('data_dir'), '数据目录不能包含控制字符。');
      const sandbox = {};
      for (const [name, label, min, max] of sandboxFields) {
        const input = get('sandbox-' + name);
        const n = Number(input.value);
        if (!input.validity.valid || (n !== 0 && n < min))
          problem(input, `${label}需填写 ${min} 到 ${max} 之间的${name === 'cpu' ? '数字' : '整数'}，留空或填 0 使用默认值。`);
        if (n) sandbox[name] = n;
      }
      return Object.keys(sandbox).length ? {listen, data_dir, sandbox} : {listen, data_dir};
    }
    function editorChanged() {
      if (!initialized) return;
      error.hidden = true;
      updateHints();
    }
    function reservation(required=false) {
      const cfg=workflowConfig();
      const hint=get('review-limit');
      hint.hidden=true;
      if (cfg.invalidRoutes || cfg.repositories.some(repo=>!Number.isFinite(repo.daily_usd))) return null;
      if (window.ForgeAgents) {
        const costs=window.ForgeAgents.budget(cfg);
        hint.textContent=costs.warning;
        hint.hidden=!costs.warning;
        return required ? costs.required : costs.highest;
      }
      if (initialAgents) return null;
      return (120000 * Number(value('input_per_million_usd')) + 9728 * Number(value('output_per_million_usd'))) / 1e6;
    }
    function reserveLabel() {
      const price = reservation();
      if (!(Number(value('input_per_million_usd')) > 0 && Number(value('output_per_million_usd')) > 0)) return '待填写单价';
      if (!Number.isFinite(price) || price <= 0) return '待校验';
      return price < 1e-8 ? '< $0.00000001' : '$' + price.toLocaleString('zh-CN', {
        minimumFractionDigits: 2, maximumFractionDigits: 8,
      });
    }
    function updateHints() {
      if (step===2) policyEditor?.validate();
      const pinned=[];
      const sdk = value('model_protocol')==='agent_sdk';
      sdkEndpointWarning(get('model_endpoint'), get('sdk-endpoint-warning'), sdk);
      if (sdk) {
        if (window.ForgeAgents.agentSDK.pinned(value('model'))) pinned.push('编码');
        if (window.ForgeAgents.agentSDK.pinned(value('review_model'))) pinned.push('审查');
      }
      const pinHint=get('pin-hint');
      pinHint.hidden=!pinned.length;
      pinHint.textContent=pinned.length ? pinned.join('、')+'使用固定别名。'+window.ForgeAgents.agentSDK.pinHint : '';
      get('reserve').textContent = reserveLabel();
      if (step === 1) note.textContent = '单次最高预留 ' + get('reserve').textContent;
      get('sandbox-slots').placeholder = value('workers') || '并行执行器数';
      const local = /^(localhost|127\.\d+\.\d+\.\d+|\[::1\]):/i.test(value('listen') || defaultListen);
      const hint = get('listen-hint');
      hint.textContent = local
        ? '默认仅允许本机访问。请使用持久化目录，切换目录前先备份原有数据。'
        : '此监听地址可能允许外部访问。请限制网络入口并保护看板令牌，远程管理建议使用回环地址和 SSH 隧道。';
      hint.classList.toggle('setup-alert', !local);
      const approval = get('require_approval').checked;
      get('approval-hint').textContent = approval
        ? '验证和模型审查完成后，先在看板核对补丁。合并仍由维护者决定。'
        : policyEditor?.getValue().some(p=>p.require_approval) ? '仓库策略要求审批的仓库仍需人工批准。其余仓库会自动发布草稿 PR。'
        : '关闭后，验证和审查通过即自动推送并创建或更新草稿 PR。';
      get('approval-hint').classList.toggle('setup-alert', !approval);
      const scan = get('schedule-hint');
      const count = all('[name="scanner"]:checked').length;
      scan.textContent = !count ? '未启用扫描器，仅接受手动创建的任务。'
        : Number(value('scan_minutes')) > 0 ? '定时扫描会自动安排任务并可能产生模型费用。设为 0 可关闭定时扫描。'
          : '扫描间隔为 0，仅手动触发扫描。PR 轮询仍会处理冲突、CI 失败和审查意见。';
    }

    function validateEditor(id, editor) {
      if (!editor) return;
      const message = editor.validate();
      if (!message) return;
      get(id + '-panel').open = true;
      editor.focusError?.();
      throw new Error(message);
    }

    function validate(index) {
      const panel = panels[index];
      for (const input of panel.querySelectorAll('input, textarea')) {
        if(input.matches('[data-orch="repo-search"]')) continue;
        const text = input.value.trim();
        if (secretPattern.test(text)) {
          if (input.closest('#setup-agents')) agentEditor?.focusError(input);
          problem(input, '字段疑似包含密钥，请移除敏感内容后再继续。');
        }
        if (input.closest('.setup-advanced')) continue;
        if (input.required && !text) problem(input, '请填写' + input.closest('label').firstChild.textContent.trim() + '。');
        if (input.type === 'number' && !input.validity.valid)
          problem(input, `${input.closest('label').firstChild.textContent.trim()}需填写 ${input.min} 到 ${input.max} 之间的${input.step === 'any' ? '数字' : '整数'}。`);
      }
      if (index === 0) {
        const seen = new Set();
        return all('.setup-repo').map(row => readRepo(row, seen));
      }
      if (index === 1) {
        validateModel(get('model_endpoint'));
        if (value('model_protocol')==='agent_sdk') {
          const {validAlias,aliasHint} = window.ForgeAgents.agentSDK;
          for (const key of ['model','review_model']) {
            const input = get(key);
            if (input.value && !validAlias(input.value)) problem(input, aliasHint);
          }
        }
        for (const [key, label] of fields.slice(0, 3)) {
          if (window.ForgeAgents.isPrice(key) && window.ForgeAgents.losesAmount(value(key)))
            problem(get(key), label + '过小，会被读作 0。请核对每百万 Token 的单价。');
          if (!(Number(value(key)) > 0)) problem(get(key), '预算和模型单价必须大于 0。');
        }
        const seen = new Set();
        for (const row of all('.setup-provider')) readProvider(row, seen);
        const keyEnvs = modelKeys();
        workflowConfig(true);
        validateEditor('agents', agentEditor);
        const price = reservation(true);
        const {exceedsCostCeiling} = window.ForgeAgents;
        if (Number.isFinite(price) && exceedsCostCeiling(price, Number(value('daily_usd')))) {
          // Avoid suggesting an extra cent fraction for binary rounding alone.
          const hint = Math.floor(price * 1e8) / 1e8;
          const minimum = hint > 0 && !exceedsCostCeiling(price, hint) ? hint : Math.ceil(price * 1e8) / 1e8;
          problem(get('daily_usd'), '预算不足一次尝试，请提高到至少 $' + minimum + '。');
        }
        return keyEnvs;
      }
      if (index === 2) {
        if (value('issue_label').includes(',')) problem(get('issue_label'), '请填写单个 Issue 标签。');
        validateEditor('workflow', workflowEditor);
        validateEditor('policies', policyEditor);
        return deploymentConfig();
      }
    }

    function buildConfig() {
      const repositories = validate(0);
      const keyEnvs = validate(1);
      const deployment = validate(2);
      const cfg = {...workflowConfig(true), ...deployment, repositories};
      if (!cfg.model_providers.length) delete cfg.model_providers;
      if (Object.keys(keyEnvs).length) cfg.model_key_envs = keyEnvs;
      cfg.workflow = workflowEditor ? workflowEditor.getValue() : initialWorkflow;
      const policies=policyEditor.getValue();
      if (policies.length) cfg.repo_policies=policies;
      cfg.disabled_repos = all('.setup-repo').flatMap((row, i) =>
        row.querySelector('[name="enabled"]').checked ? [] : [cfg.repositories[i].name]);
      return cfg;
    }
    function draw() {
      panels.forEach((p, i) => { p.hidden = step !== i; });
      nav.forEach((button, i) => {
        button.disabled = busy || i >= step;
        if (i === step) button.setAttribute('aria-current', 'step');
        else button.removeAttribute('aria-current');
        button.firstElementChild.textContent = i < step ? '✓' : String(i + 1);
      });
      next.disabled = busy;
      back.disabled = busy;
      back.hidden = step === 0;
      get('panels').inert = busy;
      next.textContent = busy ? '正在校验…' : ['下一步', '下一步', '校验并预览', '下载 config.json'][step];
      note.textContent = step === 3 ? '文件不包含凭证'
        : step === 1 ? '每次预留 ' + get('reserve').textContent : '临时编辑，关闭后清除';
    }
    function move(to) {
      if (step === 3 && to !== 3) {
        copyRequest++;
        preview = undefined;
        for (const id of ['summary', 'preview', 'prepare', 'secrets', 'provider-files', 'env', 'source-hint',
          'doctor', 'up', 'upgrade-hint', 'upgrade', 'ghcr-pull', 'ghcr-tag', 'ghcr-hint', 'copy-status']) get(id).textContent = '';
      }
      step = to;
      error.hidden = true;
      draw();
      if (step === 1) {
        agentEditor?.refresh();
        agentEditor?.validate();
        updateHints();
      }
      if (step === 2) {workflowEditor?.refresh?.();updateHints();}
      const body = dlg.querySelector('.body');
      body.scrollTop = 0;
      body.tabIndex = -1;
      body.focus({preventScroll: true});
    }
    function report(err) {
      if (!dlg.open) return;
      error.textContent = err.message || '操作未完成，请重试。';
      error.hidden = false;
      // The alert reduces the space available after the input first gains
      // focus. Keep the entire invalid control visible in the resized body.
      const control=dlg.querySelector('.body [aria-invalid="true"]:focus');
      if (control) control.scrollIntoView({block:"center",inline:"nearest",behavior:"instant"});
    }
    async function load() {
      get('loading').textContent = '正在读取当前配置…';
      next.disabled = true;
      error.hidden = true;
      try {
        const {config, runtime} = await window.pilotAPI('/api/settings', undefined, signal);
        if (!current()) return;
        const live = config.mode === 'live';
        const draft = live ? config : {
          ...config, repositories: [{}], require_approval: true, workers: 1,
          sandbox: {...config.sandbox, cpu: 1},
          daily_prs: 1, scan_minutes: 0, scanners: ['issue'], model: '', review_model: '',
          model_endpoint: '', input_per_million_usd: '', output_per_million_usd: '',
        };
        repos.replaceChildren();
        draft.repositories.forEach(repo => {
          const row = addRepo(repo);
          row.querySelector('[name="enabled"]').checked = !live || !(draft.disabled_repos || []).includes(repo.name);
        });
        get('auth').value = runtime?.github === 'GitHub 访问令牌' ? 'token' : 'app';
        refreshRepos();
        for (const key of [...textFields, ...fields.map(([name]) => name)]) get(key).value = draft[key] ?? '';
        get('model_protocol').value = draft.model_protocol || '';
        refreshProtocol();
        get('model_keys').value = (draft.model_key_envs?.default || []).join(', ');
        get('prompts').value = draft.prompt_templates?.length
          ? JSON.stringify({schema:window.ForgePrompts.schema,prompt_templates:draft.prompt_templates},null,2) : '';
        get('routes').value = live && draft.model_routes?.length
          ? JSON.stringify({schema:"forgepilot.model_routes.v1",model_routes:draft.model_routes},null,2) : '';
        get('model_concurrency').value = draft.model_concurrency || 0;
        loadDeployment(draft);
        for (const box of all('[name="scanner"]')) box.checked = (draft.scanners || []).includes(box.value);
        get('require_approval').checked = !!draft.require_approval;
        agentEditor = workflowEditor = null;
        initialAgents = draft.agents;
        initialWorkflow = draft.workflow;
        get('provider-list').replaceChildren();
        (draft.model_providers || []).forEach(provider => {
          const row = addProvider(provider);
          const names = draft.model_key_envs?.[provider.id];
          if (Array.isArray(names)) row.querySelector('[name="provider_keys"]').value = names.join(', ');
        });
        refreshProviders();
        get('agents-panel').hidden = !window.ForgeAgents;
        get('workflow-panel').hidden = !window.ForgeWorkflow;
        agentEditor = window.ForgeAgents?.mount(get('agents'), draft.agents || {}, editorChanged, {
          config: optionsConfig, allowModels: false, defaultRoutes:true,
        });
        workflowEditor = window.ForgeWorkflow?.mount(get('workflow'), draft.workflow || {}, editorChanged, {
          config: workflowConfig,
        });
        policyEditor=window.ForgeRepoPolicies.mount(get('policies'),live?draft.repo_policies:[],editorChanged,{
          setup:true,
          config:()=>({...workflowConfig(),workflow:workflowEditor?.getValue() || initialWorkflow,
            disabled_repos:all('.setup-repo').filter(row=>!row.querySelector('[name="enabled"]').checked)
              .map(row=>row.querySelector('[name="name"]').value.trim())})
        });
        updateHints();
        original = signature();
        initialized = true;
        get('loading').hidden = true;
        get('panels').hidden = false;
        move(0);
      } catch (e) {
        if (!current(e)) return;
        report(e);
        next.disabled = false;
        next.textContent = '重新读取';
        get('loading').textContent = '无法读取当前配置。请确认服务可用后重试。';
      }
    }

    nav.forEach((btn, i) => { btn.onclick = () => move(i); });
    back.onclick = () => move(step - 1);
    dlg.oninput = event => {
      if (event.target.closest('.setup-embedded')) return;
      if (event.target === release) {
        if (step === 3 && source === 'ghcr') imageCommands();
        return;
      }
      event.target.removeAttribute('aria-invalid');
      error.hidden = true;
      if (step === 1) {
        if (event.target.closest('.setup-provider')) refreshProviders();
        else {
          if (event.target===get('model_protocol')) refreshProtocol();
          agentEditor?.refresh();
          if (['prompts', 'model', 'review_model', 'model_protocol'].some(key => event.target === get(key))) {
            agentEditor?.validate();
          }
        }
      }
      if (step === 2) workflowEditor?.refresh?.();
      updateHints();
    };
    dlg.querySelector('form').onsubmit = async event => {
      event.preventDefault();
      if (!current() || busy || next.disabled) return;
      if (!initialized) return load();
      error.hidden = true;
      try {
        if (step === 3) {
          if (!preview || signature() !== preview.signature || get('preview').textContent !== preview.json) {
            move(2);
            throw new Error('配置已变化，请重新校验后下载。');
          }
          download(preview.json);
          exported = preview.signature;
          note.textContent = '已请求下载';
        } else if (step < 2) {
          validate(step);
          move(step + 1);
        } else {
          const config = buildConfig();
          const submitted = signature();
          busy = true;
          draw();
          await window.pilotAPI('/api/config/validate', config, signal);
          if (!current()) return;
          if (submitted !== signature()) throw new Error('校验期间配置已变化，请重新校验。');
          showPreview(dlg, config, value('auth') === 'app');
          installation();
          preview = {signature: submitted, json: get('preview').textContent};
          busy = false;
          move(3);
        }
      } catch (e) {
        if (!current(e)) return;
        busy = false;
        draw();
        report(e);
      }
    };
    get('close').onclick = requestClose;
    dlg.oncancel = event => {
      if (event.target !== dlg) return;
      event.preventDefault();
      requestClose();
    };
    window.addEventListener('beforeunload', event => {
      if (event.defaultPrevented || !current() || !dirty()) return;
      event.preventDefault();
      event.returnValue = true;
    }, {signal});
    // Session loss, parent-page teardown and BFCache eviction cannot wait
    // for consent. Abort pending reads so a later login starts cleanly.
    window.addEventListener('forgepilot:logout', dispose, {signal});
    window.addEventListener('pagehide', dispose, {signal});
    document.getElementById('settings')?.addEventListener('close', dispose, {signal});
    dlg.addEventListener('close', dispose, {signal});
    document.body.append(dlg);
    dlg.showModal();
    load();
  };
})();
