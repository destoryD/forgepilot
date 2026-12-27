// Client-only editor. The server validates the draft but never installs it.
(() => {
  'use strict';

  const steps = ['仓库与测试', '模型与预算', '调度与审批', '导出与部署'];
  const scanners = [
    ['issue', 'GitHub Issue', '带指定标签的开放 Issue'],
    ['ci', 'CI 失败', '基准分支上的失败检查'],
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
      <h3>连接模型服务</h3>
      <p class="muted">使用兼容 Chat Completions 的服务，支持 JSON 对象响应。请勿在任何字段输入 API 密钥。</p>
      <label>接口根地址<input id="setup-model_endpoint" type="url" placeholder="https://models.example.com/v1" required>
        <small>系统会追加 /chat/completions。容器内 127.0.0.1 指向容器自身。</small>
      </label>
      <div class="setup-grid">
        <label>编码模型<input id="setup-model" placeholder="服务商提供的模型 ID" required></label>
        <label>审查模型（选填）<input id="setup-review_model" placeholder="留空时复用编码模型"></label>
      </div>
      <div class="setup-box">
        <h4>用量与价格</h4>
        <p class="muted">填写实际费率。两种模型价格不同时，建议分别填写较高的输入和输出单价。每日额度在 UTC 00:00 重置。</p>
        <div class="setup-grid">${numbers(0, 3)}
          <div class="setup-cost"><span>每次尝试预计预留</span><strong id="setup-reserve">—</strong></div>
        </div>
        <p class="muted">含一次生成和一次审查，重试会再次计费。预算仅限制调度，实际账单以模型服务商为准。</p>
      </div>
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
    </section>

    <section class="setup-step" hidden>
      <div class="setup-pass"><strong>配置校验通过</strong><p id="setup-summary"></p></div>
      <p class="muted">仅检查配置格式与限制，未验证授权、模型连通性或镜像可用性。下载不会改变当前服务。</p>
      <details class="setup-preview" open>
        <summary>预览 config.json</summary>
        <pre id="setup-preview" tabindex="0"></pre>
      </details>
      <h3>在 Linux 服务器部署</h3>
      <ol class="setup-guide">
        <li><h4>放置配置和准备镜像</h4>
          <p>将下载的文件放在项目根目录，与 compose.yaml 同级，命名为 config.json。已有配置请先备份。确保容器用户 UID 10001 可读。</p>
          <pre id="setup-prepare"></pre>
        </li>
        <li><h4>单独配置密钥</h4>
          <p id="setup-secrets"></p>
          <p>限制 secrets/ 目录和密钥文件的读取权限，只允许管理者和容器用户 UID 10001 访问。将以下变量写入权限为 0600 的 .env，移除对应的明文变量。不要提交密钥。</p>
          <pre id="setup-env"></pre>
        </li>
        <li><h4>运行服务</h4>
          <p>如已有实例，先等待任务完成并停止原实例。运行下方命令后，检查两个服务均为 healthy。首次使用建议从单个可复现的问题开始。</p>
          <pre>sh scripts/deploy.sh live up --secrets
sh scripts/deploy.sh live status --secrets</pre>
          <p>默认仅绑定主机回环地址。远程管理请使用 SSH 隧道。完整说明见项目 docs/ 目录。</p>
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
      <div class="setup-grid">
        <label>Linux 测试镜像<input name="test_image" required></label>
        <label>测试命令<input name="test_command" required></label>
      </div>
      <p class="muted">镜像需内含 sh、tar 和离线测试依赖。参数按空白分隔，含空格的参数请使用 JSON 数组，如 ["sh","check.sh"]。</p>
      <label class="setup-enabled"><input type="checkbox" name="enabled" checked>启用此仓库</label>`;
    const set = (name, value) => { row.querySelector(`[name="${name}"]`).value = value; };
    set('name', repo.name || '');
    set('base', repo.base || 'main');
    set('paths', (repo.paths || []).join('\n'));
    set('test_image', repo.test_image || 'golang:1.24-bookworm');
    set('test_command', repo.test_command ? JSON.stringify(repo.test_command) : 'go test ./...');
    return row;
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
    return {name, base, paths: [...new Set(paths)], test_image: image, test_command: command(input('test_command'))};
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
    show('summary', `已启用 ${repos.length - config.disabled_repos.length} / ${repos.length} 个仓库 · ${scan} · ${config.require_approval ? '人工批准后发布' : '自动发布草稿'}`);
    show('preview', JSON.stringify(config, null, 2));
    const images = [...new Set(repos.map(repo => repo.test_image))];
    show('prepare', images.map(image => `docker image inspect '${image}' >/dev/null || docker pull '${image}'`).join('\n'));
    const common = '使用密钥管理工具，在项目 secrets/ 目录准备 dashboard-token（至少 24 字节的随机看板令牌）、model-key（模型服务密钥）和 ';
    show('secrets', common + (app
      ? 'app.pem（GitHub App 的 PEM 私钥）。安装 App 后将下方两个占位符换成实际的 App ID 和安装 ID。'
      : 'github-token（有指定仓库权限的访问令牌）。请清除旧的 App 变量。'));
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
    a.click();
    setTimeout(() => URL.revokeObjectURL(uri), 1000);
  }

  window.openSetupWizard = function openSetupWizard() {
    if (document.getElementById('setup-wizard')) return;
    const dlg = dialogShell();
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

    function reservation() {
      return (120000 * Number(value('input_per_million_usd')) + 9728 * Number(value('output_per_million_usd'))) / 1e6;
    }
    function updateHints() {
      const price = reservation();
      get('reserve').textContent = Number(value('input_per_million_usd')) > 0 && Number(value('output_per_million_usd')) > 0
        ? '$' + price.toFixed(4) : '待填写单价';
      const approval = get('require_approval').checked;
      get('approval-hint').textContent = approval
        ? '验证和模型审查完成后，先在看板核对补丁。合并仍由维护者决定。'
        : '关闭后，验证和审查通过即自动推送并创建或更新草稿 PR。';
      get('approval-hint').classList.toggle('setup-alert', !approval);
      const scan = get('schedule-hint');
      const count = all('[name="scanner"]:checked').length;
      scan.textContent = !count ? '未启用扫描器，仅接受手动创建的任务。'
        : Number(value('scan_minutes')) > 0 ? '定时扫描会自动安排任务并可能产生模型费用。设为 0 可关闭定时扫描。'
          : '扫描间隔为 0，仅手动触发扫描。PR 轮询仍会处理冲突、CI 失败和审查意见。';
    }

    function validate(index) {
      const panel = panels[index];
      for (const input of panel.querySelectorAll('input, textarea')) {
        const text = input.value.trim();
        if (input.required && !text) problem(input, '请填写' + input.closest('label').firstChild.textContent.trim() + '。');
        if (secretPattern.test(text)) problem(input, '字段疑似包含密钥，请移除敏感内容后再继续。');
        if (input.type === 'number' && !input.validity.valid)
          problem(input, `${input.closest('label').firstChild.textContent.trim()}需填写 ${input.min} 到 ${input.max} 之间的${input.step === 'any' ? '数字' : '整数'}。`);
      }
      if (index === 0) {
        const seen = new Set();
        return all('.setup-repo').map(row => readRepo(row, seen));
      }
      if (index === 1) {
        validateModel(get('model_endpoint'));
        for (const [key] of fields.slice(0, 3)) {
          if (!(Number(value(key)) > 0)) problem(get(key), '预算和模型单价必须大于 0。');
        }
        if (Number(value('daily_usd')) < reservation())
          problem(get('daily_usd'), '预算不足一次尝试，请提高到至少 $' + Math.ceil(reservation() * 10000) / 10000 + '。');
      }
      if (index === 2 && value('issue_label').includes(',')) problem(get('issue_label'), '请填写单个 Issue 标签。');
    }

    function buildConfig() {
      const cfg = {mode:'live', listen:'127.0.0.1:8080', data_dir:'data', repositories:validate(0)};
      validate(1);
      validate(2);
      for (const name of textFields) cfg[name] = value(name);
      for (const [name] of fields) cfg[name] = Number(value(name));
      cfg.scanners = all('[name="scanner"]:checked').map(box => box.value);
      cfg.require_approval = get('require_approval').checked;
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
      note.textContent = step === 3 ? '文件不包含凭证' : '临时编辑，关闭后清除';
    }
    function move(to) {
      step = to;
      error.hidden = true;
      draw();
      const body = dlg.querySelector('.body');
      body.scrollTop = 0;
      body.tabIndex = -1;
      body.focus({preventScroll: true});
    }
    function report(err) {
      if (!dlg.open) return;
      error.textContent = err.message || '操作未完成，请重试。';
      error.hidden = false;
    }
    async function load() {
      get('loading').textContent = '正在读取当前配置…';
      next.disabled = true;
      error.hidden = true;
      try {
        const {config, runtime} = await window.pilotAPI('/api/settings');
        if (!dlg.open) return;
        const live = config.mode === 'live';
        const draft = live ? config : {
          ...config, repositories: [{}], require_approval: true, workers: 1,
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
        for (const box of all('[name="scanner"]')) box.checked = (draft.scanners || []).includes(box.value);
        get('require_approval').checked = !!draft.require_approval;
        get('loading').hidden = true;
        get('panels').hidden = false;
        initialized = true;
        updateHints();
        move(0);
      } catch (e) {
        report(e);
        next.disabled = false;
        next.textContent = '重新读取';
        get('loading').textContent = '无法读取当前配置。请确认服务可用后重试。';
      }
    }

    nav.forEach((btn, i) => { btn.onclick = () => move(i); });
    back.onclick = () => move(step - 1);
    dlg.oninput = event => {
      event.target.removeAttribute('aria-invalid');
      error.hidden = true;
      updateHints();
    };
    dlg.querySelector('form').onsubmit = async event => {
      event.preventDefault();
      if (busy || next.disabled) return;
      if (!initialized) return load();
      error.hidden = true;
      try {
        if (step === 3) {
          download(get('preview').textContent);
          note.textContent = '已请求下载';
        } else if (step < 2) {
          validate(step);
          move(step + 1);
        } else {
          const config = buildConfig();
          busy = true;
          draw();
          await window.pilotAPI('/api/config/validate', config);
          if (!dlg.open) return;
          showPreview(dlg, config, value('auth') === 'app');
          busy = false;
          move(3);
        }
      } catch (e) {
        busy = false;
        draw();
        report(e);
      }
    };
    const close = () => dlg.close();
    get('close').onclick = close;
    window.addEventListener('forgepilot:logout', close);
    dlg.onclose = () => {
      window.removeEventListener('forgepilot:logout', close);
      const toast = dlg.querySelector('#toast');
      if (toast) document.body.append(toast);
      dlg.remove();
    };
    document.body.append(dlg);
    dlg.showModal();
    load();
  };
})();
