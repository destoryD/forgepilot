(() => {
  "use strict";

  const modal = document.getElementById("settings");
  const trigger = document.getElementById("settings-open");
  const byId = name => document.getElementById("pref-" + name);
  const all = selector => Array.from(modal.querySelectorAll(selector));
  const escape = value => String(value ?? "").replace(/[&<>"']/g, c =>
    ({"&":"&amp;", "<":"&lt;", ">":"&gt;", '"':"&quot;", "'":"&#39;"})[c]);
  const when = iso => iso && !Number.isNaN(Date.parse(iso))
    ? new Date(iso).toLocaleString("zh-CN", {hour12:false}) : "暂无记录";

  const icons = {
    jobs:"M4 5h16M4 12h16M4 19h16M8 3v4m8 3v4m-6 3v4",
    agents:"M8 10a4 4 0 1 1 8 0 4 4 0 1 1-8 0ZM4 21a8 6 0 0 1 16 0M2 5h4M4 3v4m14 2h4m-2-2v4",
    prompts:"M4 4h16v13H9l-5 4V4Zm4 5h8m-8 4h5",
    workflow:"M4 3h6v5H4zM14 16h6v5h-6zM7 8v9q0 2 2 2h5M7 12h8q2 0 2 2v2",
    scan:"M3 9V4h5m8 0h5v5m0 6v5h-5m-8 0H3v-5M3 12h18",
    policy:"M12 2 3 6v5q0 7 9 11 9-4 9-11V6ZM8 12l3 3 5-6",
    models:"M12 2 3 7v10l9 5 9-5V7ZM3 7l9 5 9-5m-9 15V12",
    routes:"M5 6h7m-2-3 3 3-3 3M5 6v12h14m-3-3 3 3-3 3M19 6v5M17 6a2 2 0 1 0 4 0 2 2 0 1 0-4 0",
    repos:"M19 21V3H7a2 2 0 0 0-2 2v14m14-2H7a2 2 0 0 0 0 4h12M9 3v8l3-2 3 2V3",
    "repo-policies":"M4 4h16v16H4zM8 8h8m-8 5 3 3 5-5",
    deploy:"M3 4h18v7H3zM3 14h18v6H3zM6 7.5h2M6 17h2",
    checks:"M2 12h5l3-7 4 14 3-7h5",
    history:"M3 10a9 9 0 1 1 2 8M3 4v6h6m3-3v5l3 2",
    close:"M6 6l12 12M6 18 18 6",
    revert:"M4 11a8 8 0 1 1 1 6M4 5v6h6",
    arrow:"M5 12h14m-6-6 6 6-6 6"
  };
  const svg = name => `<svg class="icon" viewBox="0 0 24 24" fill="none" aria-hidden="true"
    stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="${icons[name]}"/></svg>`;
  const pages = {
    jobs:["调度与限额","控制执行器并发和每日任务量。每日限额在 UTC 00:00 重置。"],
    agents:["Agent 控制台","设置各角色使用的模型与参数。主 Agent 编写补丁，审查 Agent 独立检查结果。"],
    prompts:["提示词库","为角色复用附加指令。正文按原文发送，不执行变量或脚本。保存设置后生效。"],
    scan:["扫描与轮询","决定系统多久发现一次任务，以及哪些信号可以进入队列。"],
    workflow:["工作流细节","调整任务执行、重试与 PR 发布的规则。"],
    policy:["发布策略","限制单次补丁的规模，控制何时写入 GitHub。"],
    models:["模型与预算","设置每日费用上限，控制模型调用。"],
    routes:["模型路由","按仓库、任务来源和复杂度选择主 Agent 或审查模型，可为每条规则设置每轮费用上限。保存后从下次领取生效。"],
    repos:["仓库管理","启用或停用已部署的仓库。仓库和测试环境由部署配置指定。"],
    "repo-policies":["仓库策略","选择仓库即可调整审批、返修和附加指令。修改会自动加入草稿，保存设置后生效。"],
    deploy:["部署信息","以下是当前服务的启动参数。修改部署文件后需重载服务。"],
    checks:["状态与诊断","检查运行环境及已保存的连接配置。不会创建任务或提交 PR。"],
    history:["变更历史","查看已保存的设置与部署默认值的差异，以及近期的变更记录。"]
  };
  // Number constraints mirror the Go configuration validator.
  const specs = {
    model_concurrency:["jobs","单模型并发","每个服务商与模型组合的并发请求上限。0 表示不另设上限。","个",0,64],
    workers:["jobs","并行执行器","同时运行的任务上限。","个",1,64],
    timeout_minutes:["jobs","单次超时","一次执行超过时限后停止。","分钟",1,180],
    max_retries:["jobs","自动重试","适用于新建和手动重试的任务。设为 0 可关闭自动重试。","次",0,8],
    daily_tasks:["jobs","每日任务限额","手动创建和扫描发现的任务合计。","项",1,1000000],
    daily_prs:["jobs","每日新 PR 限额","已有关联 PR 的任务仍可更新。","个",1,1000000],
    scan_minutes:["scan","扫描间隔","设为 0 可关闭定时扫描，仍然可以手动扫描。","分钟",0,525600],
    poll_minutes:["scan","PR 轮询间隔","定期同步 GitHub 上的审查和检查结果，仅实仓生效。","分钟",1,525600],
    issue_label:["scan","Issue 标签","调用模型前会复查此标签。关闭 Issue 扫描也会阻止已入队的 Issue 继续调用模型。","text"],
    max_files:["policy","涉及文件上限","限制每次补丁修改的文件数量。","个",1,50],
    max_lines:["policy","变更行数上限","新增和删除的代码行数合计。","行",1,5000],
    daily_usd:["models","每日预算","任务开始时预留预计用量，按模型返回的 Token 用量计费。","美元",0,1e9],
    model:["models","默认编码模型","主 Agent 未指定模型时使用此模型 ID。","text"],
    review_model:["models","默认审查模型","留空时沿用主 Agent 的基础模型。仅覆盖主 Agent 的路由不会改变审查模型。","text"],
    input_per_million_usd:["models","默认输入单价","每百万输入 Token 的价格。","美元",0,1e9],
    output_per_million_usd:["models","默认输出单价","每百万输出 Token 的价格。","美元",0,1e9]
  };
  const scans = {
    fixme:["修复标记","读取含有 FIXME(forgepilot) 标记的修复请求。"],
    missing_doc:["缺失文档","查找缺少说明的 Go 导出声明，仅允许添加文档注释。"],
    todo:["代码待办","读取源文件中标有 TODO(forgepilot) 的注释。"],
    duplicate:["重复分支","查找 Go 函数中内容相同的 if 和 else 分支。"],
    missing_test:["缺失测试","为缺少测试的 Go 导出函数创建任务。"],
    issue:["GitHub Issue","从指定标签的未关闭 Issue 中发现任务。"],
    ci:["CI 失败","检查基准分支最近的失败记录。"]
  };
  const sets = {scanners:["scan","扫描来源"],disabled_repos:["repos","停用仓库"],require_approval:["policy","发布前人工批准"]};
  const names = {...specs,...sets,agents:["agents","Agent 控制台"],prompt_templates:["prompts","提示词库"],
    workflow:["workflow","工作流细节"],model_routes:["routes","模型路由"],repo_policies:["repo-policies","仓库策略"]};
  const liveOnly = ["model","review_model","input_per_million_usd","output_per_million_usd"];
  const decimal = key => key.endsWith("_usd");
  // String lists are sets. Structured lists preserve their saved order and
  // compare fields independently of the API's JSON property order.
  const serialized = obj => JSON.stringify(obj,(_,v) =>
    !v || typeof v !== "object" || Array.isArray(v) ? v :
    Object.fromEntries(Object.keys(v).sort().map(k=>[k,v[k]])));
  const equal = (a,b) => Array.isArray(a) && Array.isArray(b) && [...a,...b].every(x=>typeof x==="string")
    ? JSON.stringify([...a].sort()) === JSON.stringify([...b].sort()) : serialized(a) === serialized(b);
  const show = (key,value) => {
    if (key==="model_routes") return value?.length ? JSON.stringify(value,null,2) : "无路由规则";
    if (key==="repo_policies") return value?.length ? JSON.stringify(value,null,2) : "全部继承全局策略";
    if (key==="prompt_templates") return value?.length ? JSON.stringify(value,null,2) : "无提示词模板";
    if (Array.isArray(value)) return value.map(x => key === "scanners" ? scans[x]?.[0] || x : x).join("、") || "无";
    if (typeof value === "boolean") return value ? "开启" : "关闭";
    if (value === undefined || value === null || value === "") return "未设置";
    if (typeof value === "object") return Object.keys(value).length ? JSON.stringify(value,null,2) : "使用默认参数";
    return String(value);
  };

  let snapshot, page, generation = 0, busy = false, checking = false;
  let fields = [], values = {}, edits = {}, errors = {};
  let editors = {}, initialValues = {}, templates, allowance;
  let confirmation, denied = false;
  const isDemo = () => snapshot.config.mode === "demo";
  const dirty = () => Object.keys(edits).length > 0;
  const current = id => id === generation && modal.open;
  const writeLocked = () => !snapshot || snapshot.runtime.storage_fault || denied || !window.pilotIsAdmin();
  const setting = (key, cfg = snapshot.config) => {
    if (key === "agents" || key === "workflow") return cfg[key] || {};
    if (["scanners","disabled_repos","model_routes","prompt_templates","repo_policies"].includes(key)) return cfg[key] || [];
    if (key === "model_concurrency") return cfg[key] || 0;
    if (key === "require_approval") return Boolean(cfg[key]);
    return cfg[key] ?? "";
  };

  function field(key) {
    const [,title,help,unit,min,max] = specs[key];
    const text = unit === "text";
    const range = text ? "" : decimal(key) ? "大于 0" : (max ? `${min}–${max}` : `至少 ${min}`);
    return `<div class="pf-field" data-setting="${key}">
      <div><label for="pref-${key}">${title}</label><p id="pref-help-${key}">${help}</p></div>
      <div class="pf-input">
        <div class="pf-control">
          <input id="pref-${key}" name="${key}" autocomplete="off" spellcheck="false"
            value="${escape(setting(key))}" aria-describedby="pref-help-${key} pref-error-${key}"
            ${key === "review_model" ? 'placeholder="同编码模型"' : "required"}
            ${text ? 'type="text"' : `type="number" min="${min}" ${max ? 'max="'+max+'"' : ""}
              step="${decimal(key) ? "any" : "1"}" inputmode="${decimal(key) ? "decimal" : "numeric"}"`}>
          ${text ? "" : `<span>${unit}</span>`}
        </div>
        <div class="pf-value-help">${range}<button type="button" class="pf-default" data-default="${key}"
          title="恢复部署默认值" aria-label="恢复${title}的默认值" hidden>${svg("revert")} 默认 ${escape(show(key,setting(key,snapshot.defaults)))}</button></div>
        <span class="pf-error" id="pref-error-${key}" hidden></span>
      </div>
    </div>`;
  }

  function toggle(name, value, title, description, on, disabled = false) {
    return `<label class="pf-toggle${disabled ? " pf-locked" : ""}">
      <span><b>${escape(title)}</b>${disabled ? '<small>仅实仓</small>' : ""}
        <span>${escape(description)}</span></span>
      <input type="checkbox" role="switch" name="${name}" value="${escape(value)}"
        ${on ? "checked" : ""} ${disabled ? "disabled" : ""}>
    </label>`;
  }

  const block = (heading, content) => `<section class="pf-box"><h4>${heading}</h4>${content}</section>`;
  const note = (text, id = "") => `<p class="pf-note" ${id ? 'id="pref-'+id+'"' : ""}>${text}</p>`;
  function facts(items) {
    return `<dl class="pf-facts">${items.map(([label,value]) =>
      `<dt>${escape(label)}</dt><dd>${escape(value || "—")}</dd>`).join("")}</dl>`;
  }

  function workspace() {
    const cfg = snapshot.config, rt = snapshot.runtime;
    const protocolName = value => value==="agent_sdk" ? window.ForgeAgents.agentSDK.name : value || "openai";
    const origins = Object.entries(scans).map(([key,[name,desc]]) => {
      const disabled = isDemo() && ["issue","ci"].includes(key);
      return toggle("scanners",key,name,desc,!disabled && setting("scanners").includes(key),disabled);
    }).join("");
    const repos = (cfg.repositories || []).map(repo => {
      const details = [["允许路径",(repo.paths || []).join("、")],
        ["排除路径",(repo.exclude_paths || []).join("、") || "无"],
        ["仓库并发",repo.workers || "继承全局设置"],["每日预算",repo.daily_usd ? "$"+repo.daily_usd : "共享全局预算"]];
      if (!isDemo()) details.push(["测试镜像",repo.test_image],["测试命令",JSON.stringify(repo.test_command)]);
      return `<section class="pf-repo">${toggle("disabled_repos", repo.name,repo.name,
        "基准分支 · " + repo.base,!setting("disabled_repos").includes(repo.name))}
        <details><summary>查看工作范围</summary>${facts(details)}</details></section>`;
    }).join("");
    const overrides = (snapshot.overrides || []).filter(key => Object.hasOwn(names,key));
    const differences = overrides.length ? `<ul class="pf-deltas">${overrides.map(key =>
      `<li><b>${names[key][1]}</b>${comparison(key,setting(key,snapshot.defaults),setting(key))}</li>`).join("")}</ul>` :
      note("当前使用部署默认值。");
    const versions = (snapshot.versions || []).map(({id,version,saved,message}) =>
      `<li><div><b>版本 ${escape(version)}</b> · <time datetime="${escape(saved)}">${escape(when(saved))}</time>
        <p>变更前 · ${escape(message)}</p></div>
        <button type="button" class="btn" data-rollback="${escape(id)}">对比并回滚</button></li>`).join("");
    const history = (snapshot.changes || []).map(({time,message}) =>
      `<li><time datetime="${escape(time)}">${escape(when(time))}</time><p>${escape(message)}</p></li>`).join("");
    const sections = {
      agents:'<div id="pref-agents"></div>',
      prompts:'<div id="pref-prompts"></div>',
      routes:'<div id="pref-routes"></div>',
      workflow:'<section id="pref-templates" aria-label="工作流试算"></section><div id="pref-workflow"></div>',
      jobs: block("执行策略",field("workers")+field("model_concurrency")+field("timeout_minutes")+field("max_retries")) +
        block("每日限额",field("daily_tasks")+field("daily_prs")),
      scan: block("运行计划",field("scan_minutes")+field("poll_minutes")) +
        block("扫描来源",origins + (isDemo() ? "" : field("issue_label"))) +
        note("","scan-note"),
      policy: block("人工审批",toggle("require_approval","yes","发布前人工批准",
        "每次创建或更新草稿 PR 前，由操作员确认补丁。",setting("require_approval"))) +
        note("","approval-note") + block("补丁范围",field("max_files")+field("max_lines")),
      models: '<div id="allowance-panel" role="region" aria-label="生效中的额度"></div>' +
        block("成本控制",field("daily_usd")) + (isDemo()
        ? note("本地演示只运行固定样例，不调用模型，也不产生费用。可在 Agent 控制台预设各角色的模型与单价。")
        : note("","reservation") + block("模型选择",
          (cfg.model_protocol==="agent_sdk" ? note("云端 Agent SDK · "+window.ForgeAgents.agentSDK.aliasHint) : "")+
          field("model")+field("review_model")) +
          block("计费单价",field("input_per_million_usd")+field("output_per_million_usd"))),
      repos: '<button type="button" class="btn" id="pref-policies-link">编辑仓库策略 '+svg("arrow")+'</button>'+
        block("任务接入",repos || note("尚未部署仓库。")) + note("","repo-note"),
      "repo-policies":'<div id="pref-policies"></div>',
      deploy: `<div class="pf-setup"><div><h4>实仓配置向导</h4><p>生成用于连接 GitHub、模型和测试环境的配置。</p></div>
        <button type="button" class="btn" id="pref-wizard">打开向导 ${svg("arrow")}</button></div>` +
        `<details class="pf-note" id="pref-maintenance"><summary>已有实仓的维护命令（Linux）</summary>
          <p>沿用原部署目录和数据卷，将原项目名保存在 .env 的 <code>COMPOSE_PROJECT_NAME</code>。终端导出的同名变量优先，请先排除冲突。</p>
          <p>先暂停调度，等待任务、扫描和模型调用结束，备份数据、配置和密钥。保留原容器运行，由脚本停机重建。原部署未挂载密钥目录时，省略 <code>--secrets</code>。</p>
          <p><strong>离线升级</strong> · 同步同版本的脚本和 Compose 文件，核验并导入控制服务和执行器镜像，按原项目名打标签。<br><code>sh scripts/deploy.sh live upgrade --prebuilt --secrets</code></p>
          <p><strong>仅轮换密钥</strong> · 替换同路径的密钥文件后，用当前镜像重载。<br><code>sh scripts/deploy.sh live reload --secrets</code></p>
          <p><strong>回滚成功后，服务已启动。</strong>请保留回滚记录和镜像标签。<code>doctor --prebuilt</code>、<code>up --prebuilt</code> 和 <code>reload</code> 沿用回滚镜像。普通 <code>up</code> 会构建并尝试切换到当前源码。</p>
          <p>回滚期间，<code>doctor --prebuilt</code> 只预检回滚镜像。要预检并切换到项目标签对应的新镜像，请用 <code>upgrade --prebuilt</code>。</p>
          <p>已有容器（包括已停止的容器）时，<code>up --prebuilt</code> 会拒绝启动。仅在容器已移除且原卷中的调度已暂停时用它重建。若只停了服务，请按原 Compose 配置执行 <code>start</code>。核对服务健康后再恢复调度。</p>
        </details>` +
        block("服务信息",facts([["当前版本",rt.version], ["启动时间",when(rt.started_at)],
          ["监听地址",cfg.listen], ["数据目录",cfg.data_dir],["执行环境",rt.runner]])) +
        block("连接与凭据",facts([["看板认证",rt.auth ? "已启用" : "未启用"],["GitHub",rt.github],
          ["模型协议",protocolName(cfg.model_protocol)],["模型地址",cfg.model_endpoint],["模型密钥",rt.model_key ? "已配置" : "未配置"],
          ...(cfg.model_providers||[]).map(p=>[p.id,protocolName(p.protocol)+" · "+p.endpoint+" · "+(p.anonymous?"匿名访问":"独立密钥")])])) +
        block("测试沙箱",facts([["并发槽位",cfg.sandbox?.slots || snapshot.defaults.workers],
          ["CPU 上限",(cfg.sandbox?.cpu||2)+" 核"],["内存上限",(cfg.sandbox?.memory_mib||1024)+" MiB"],
          ["进程数",cfg.sandbox?.pids||256],["工作区",(cfg.sandbox?.workspace_mib||128)+" MiB"],
          ["临时目录",(cfg.sandbox?.tmp_mib||768)+" MiB"]]) +
          note("沙箱限额在部署时生效，演示模式不创建测试容器。")),
      checks: block("运行状态",`<div id="pref-readiness"></div>`) +
        `<div class="pf-diagnostic"><div><h4>连接检查</h4><p>${isDemo()
            ? "仅检查本地演示环境，不访问外部服务。"
            : "只读访问 GitHub 和模型目录，不消耗生成额度。"}未保存的修改不参与检查。</p></div>
        <button type="button" class="btn" id="pref-run">${svg("checks")}运行诊断</button></div>
        <div id="pref-results" role="status"></div>`,
      history: block("可恢复版本", versions ?
          '<ol class="pf-history pf-versions">'+versions+'</ol>' + note("保留最近 20 次变更前的设置。回滚会生成新版本。") :
          note("下一次保存时将自动保留当前设置。")) +
        block("已覆盖的部署默认值",differences) +
        block("近期操作",history ? `<ol class="pf-history">${history}</ol>` : note("尚无设置变更记录。"))
    };
    return Object.entries(pages).map(([id,[title,description]]) =>
      `<section id="pref-panel-${id}" role="tabpanel" aria-labelledby="pref-tab-${id}" hidden>
        <h3>${title}</h3><p class="pf-sub">${description}</p>${sections[id]}
      </section>`).join("");
  }

  function comparison(key, from, to) {
    if (["agents","workflow","model_routes","prompt_templates","repo_policies"].includes(key)) {
      return `<details class="pf-compare"><summary>查看参数差异</summary>
        <p>原值</p><pre>${escape(show(key,from))}</pre>
        <p>目标值</p><pre>${escape(show(key,to))}</pre></details>`;
    }
    return `<div class="pf-comparison"><span>${escape(show(key,from))}</span>${svg("arrow")}<span>${escape(show(key,to))}</span></div>`;
  }

  function shell() {
    const tabs = Object.entries(pages).map(([id,[label]]) =>
      `${id === "deploy" ? '<div class="pf-group">服务维护</div>' : ""}
      <button type="button" role="tab" data-page="${id}" id="pref-tab-${id}" aria-controls="pref-panel-${id}">
        ${svg(id)}${label}<span hidden></span></button>`).join("");
    modal.setAttribute("aria-labelledby","pref-title");
    modal.innerHTML = `
      <header class="dialog-title">
        <h2 id="pref-title">系统设置</h2>
        <span id="pref-mode"></span>
        <button type="button" id="pref-reload" class="plain square" title="重新加载设置" aria-label="重新加载设置">${svg("revert")}</button>
        <button type="button" id="pref-close" class="plain square" aria-label="关闭设置">${svg("close")}</button>
      </header>
      <form id="pref-form" novalidate>
        <div class="pf-grid">
          <nav id="pref-nav" aria-label="设置分组" role="tablist" aria-orientation="horizontal">
            <div class="pf-group">工作流设置</div>${tabs}
          </nav>
          <select id="pref-mobile" aria-label="选择设置分组">
            ${Object.entries(pages).map(([id,[label]]) => `<option value="${id}">${label}</option>`).join("")}
          </select>
          <fieldset id="pref-editor" aria-label="设置内容"><p class="pf-sub" role="status">正在读取设置…</p></fieldset>
        </div>
        <div id="pref-message" role="status" hidden></div>
        <footer>
          <button class="plain" id="pref-reset" type="button" disabled>${svg("revert")}恢复部署默认值</button>
          <span id="pref-dirty" aria-live="polite"></span>
          <button class="btn" id="pref-discard" type="button" disabled>放弃修改</button>
          <button class="btn primary" id="pref-save" type="submit" disabled>保存设置</button>
        </footer>
      </form>
      <dialog id="pref-prompt" aria-labelledby="pref-prompt-title">
        <header class="dialog-title"><h2 id="pref-prompt-title"></h2></header>
        <div id="pref-prompt-copy"></div>
        <footer><button type="button" class="btn" id="pref-back" autofocus>返回</button>
          <button type="button" class="btn" id="pref-latest" hidden>使用服务端版本</button>
          <button type="button" class="btn primary" id="pref-accept"></button></footer>
      </dialog>`;
    byId("form").onsubmit = event => {event.preventDefault(); save();};
    byId("close").onclick = requestClose;
    byId("reload").onclick = () => abandon(() => load());
    byId("discard").onclick = () => abandon(() => apply(snapshot));
    byId("reset").onclick = restore;
    byId("mobile").onchange = e => choose(e.target.value);
    byId("editor").oninput = e => {
      if (!e.target.closest("#pref-agents,#pref-workflow,#pref-routes,#pref-templates,#pref-prompts,#pref-policies")) modified();
    };
    byId("back").onclick = () => byId("prompt").close();
    byId("prompt").onclose = event => {
      if (!event.target.open && event.target === byId("prompt")) confirmation = null;
    };
    byId("accept").onclick = () => {
      if (!byId("prompt").open || !confirmation) return;
      const accept = confirmation;
      confirmation = null;
      byId("prompt").close();
      accept();
    };
    for (const tab of all("[data-page]")) tab.onclick = () => choose(tab.dataset.page);
    byId("nav").onkeydown = e => {
      const ids = Object.keys(pages), n = ids.indexOf(page);
      const moves = {ArrowRight:(n+1)%ids.length,ArrowLeft:(n+ids.length-1)%ids.length,ArrowDown:(n+1)%ids.length,ArrowUp:(n+ids.length-1)%ids.length,Home:0,End:ids.length-1};
      if (!Object.hasOwn(moves,e.key) || !snapshot) return;
      e.preventDefault();
      choose(ids[moves[e.key]]);
      byId("tab-"+page).focus();
    };
  }

  function choose(id) {
    if (!snapshot || !Object.hasOwn(pages,id)) return;
    const changed = page !== id;
    page = id;
    for (const tab of all("[data-page]")) {
      const selected = id === tab.dataset.page;
      tab.setAttribute("aria-selected",selected);
      tab.tabIndex = selected ? 0 : -1;
      byId("panel-" + tab.dataset.page).hidden = !selected;
    }
    byId("mobile").value = id;
    byId("title").textContent = pages[id][0];
    byId("editor").scrollTop = 0;
    if (id==="workflow") templates?.open(changed);
    if (id==="models") void allowance?.read();
    else allowance?.stop();
    if (changed && modal.open) {
      window.scrollTo(0,0);
      window.ForgeNavigation?.setting(id);
    }
  }

  function message(text, error = false) {
    const box = byId("message");
    // Editing a local field clears transient errors, never a confirmed fault.
    if (denied) {
      text = "当前账号无权管理设置，请使用管理员账号重新登录。";
      error = true;
    } else if (snapshot?.runtime.storage_fault) {
      text = "任务存储异常，已禁止写入设置。" + (dirty() ? "本地草稿已保留。" : "") +
        "请修复存储后重新加载设置，核对服务端状态。" + (error ? text : "");
      error = true;
    }
    box.textContent = text;
    box.classList.toggle("pf-warn",error);
    box.hidden = !text;
  }

  function accessDenied(err) {
    if (err?.status !== 403 && window.pilotIsAdmin()) return false;
    denied = true;
    message("");
    return true;
  }

  function modified() {
    message("");
    evaluate();
  }

  function modelConfig() {
    const cfg = {...snapshot.config};
    if (!isDemo()) for (const key of [...liveOnly,"daily_usd"]) cfg[key] = read(key);
    if (editors.model_routes) cfg.model_routes = editors.model_routes.getValue();
    if (editors.prompt_templates) cfg.prompt_templates = editors.prompt_templates.getValue();
    return cfg;
  }

  function apply(data, status = "") {
    allowance?.stop();
    templates?.dispose();
    editors.prompt_templates?.dispose();
    snapshot = data;
    fields = Object.keys(names).filter(key => !isDemo() || !(liveOnly.includes(key) || key === "issue_label"));
    byId("mode").textContent = isDemo() ? "本地演示" : "正式环境";
    byId("editor").innerHTML = workspace();
    allowance=window.ForgeAllowance(document.getElementById("allowance-panel"));
    editors = {};
    editors = {
      prompt_templates:window.ForgePrompts.mount(byId("prompts"),setting("prompt_templates"),modified,{
        team:()=>editors.agents?.getValue() || snapshot.config.agents || {},
        repositories:snapshot.config.repositories || [],
        policies:()=>editors.repo_policies,
        editPolicy:repo=>{choose("repo-policies");editors.repo_policies.show(repo);document.getElementById("rp-repo").focus();},
        assign:(index,id)=>editors.agents.setPromptTemplate(index,id),
        read:()=>({revision:snapshot.revision,values:edits,error:Object.values(errors)[0]})
      }),
      agents:window.ForgeAgents.mount(byId("agents"),setting("agents"),modified,{
        config:modelConfig,allowModels:!isDemo(),
        openPrompts:id=>{choose("prompts");editors.prompt_templates.show(id);}
      }),
      model_routes:window.ForgeRoutes.mount(byId("routes"),setting("model_routes"),modified,{
        config:()=>({...modelConfig(), agents:editors.agents?.getValue() || snapshot.config.agents})
      }),
      workflow:window.ForgeWorkflow.mount(byId("workflow"),setting("workflow"),modified)
    };
    editors.repo_policies=window.ForgeRepoPolicies.mount(byId("policies"),setting("repo_policies"),modified,{
      config:()=>({
        mode:snapshot.config.mode,repositories:snapshot.config.repositories,disabled_repos:read("disabled_repos"),
        max_files:read("max_files"),max_lines:read("max_lines"),require_approval:read("require_approval"),
        prompt_templates:editors.prompt_templates.getValue(),agents:editors.agents.getValue(),workflow:editors.workflow.getValue()
      }),
      preview:repo=>{choose("prompts");editors.prompt_templates.previewRepo(repo);},
      workflow:repo=>{choose("workflow");templates.forRepo(repo);}
    });
    byId("policies-link").onclick=()=>{choose("repo-policies");document.getElementById("rp-repo").focus();};
    // Editors may materialize defaults that were omitted in the deployment.
    initialValues = Object.fromEntries(Object.entries(editors).map(([k,editor])=>[k,editor.getValue()]));
    templates=window.ForgeTemplates.mount(byId("templates"),{
      read:()=>({
        revision:snapshot.revision,values:edits,agents:values.agents,error:Object.values(errors)[0],
        repos:snapshot.config.repositories || [],disabled:values.disabled_repos || []
      }),
      confirm:(fn,message)=>prompt("应用工作流模板？",message || "这会调整全局 Agent 草稿。所选仓库、来源和复杂度仅用于试算。保存设置后，所有仓库新领取的任务都会使用修改后的角色，可能增加模型费用。","应用到草稿",fn),
      setTeam:team=>{editors.agents.applyWorkflow(team); modified();}
    });
    for (const b of all("[data-default]")) b.onclick = () => {
      const key = b.dataset.default;
      byId(key).value = setting(key,snapshot.defaults);
      byId(key).focus();
      message("");
      evaluate();
    };
    byId("run").onclick = diagnose;
    for (const button of all("[data-rollback]")) button.onclick = () => preview(button.dataset.rollback);
    byId("wizard").onclick = () => {
      if (typeof window.openSetupWizard === "function") window.openSetupWizard();
      else message("实仓向导未加载。请刷新网页后重试。",true);
    };
    choose(page);
    evaluate();
    readiness();
    message(status);
  }

  function readiness() {
    const rt = snapshot.runtime;
    byId("readiness").innerHTML = facts([
      ["服务状态",rt.ready && !rt.storage_fault ? "已就绪" : "暂不可用"],
      ["任务存储",rt.storage_fault ? "写入失败" : "正常"],
      ["执行环境",rt.runner],["GitHub",rt.github],
      ["模型密钥",isDemo() ? "演示模式无需密钥" : rt.model_key ? "已配置" : "未配置"]
    ]);
  }

  function read(key) {
    if (Object.hasOwn(editors,key)) {
      const value = editors[key].getValue();
      return equal(value,initialValues[key]) ? setting(key) : value;
    }
    if (key === "require_approval") return modal.querySelector('[name="require_approval"]').checked;
    if (key === "scanners" || key === "disabled_repos") {
      const choices = all(`[name="${key}"]`).filter(el =>
        key === "disabled_repos" ? !el.checked : el.disabled ? setting(key).includes(el.value) : el.checked
      ).map(el => el.value);
      return equal(choices,setting(key,snapshot.defaults)) ? setting(key,snapshot.defaults) : choices;
    }
    const el = byId(key);
    if (el.type === "text") return el.value;
    return el.value === "" ? "" : Number(el.value);
  }

  function validate(key) {
    const [,title,,unit,min,max] = specs[key], val = values[key];
    if (unit === "text") {
      if (!val && key !== "review_model") return `请输入${title}。`;
      if (val !== val.trim()) return "请去除首尾空格。";
      if ((key==="model" || key==="review_model") && val && snapshot.config.model_protocol==="agent_sdk") {
        const {validAlias,aliasHint}=window.ForgeAgents.agentSDK;
        if (!validAlias(val)) return aliasHint;
      }
      if (key==="issue_label" && val.includes(",")) return "请填写单个 Issue 标签，不支持英文逗号。";
      if (new TextEncoder().encode(val).length > 256) return "最多 256 字节。";
    } else if (val === "" || !Number.isFinite(val)) return "请输入有效数字。";
    else if (decimal(key)) {
      if (window.ForgeAgents.isPrice(key) && window.ForgeAgents.losesAmount(byId(key).value))
        return title+"过小，会被读作 0。请核对每百万 Token 的单价。";
      if (val <= 0 || val > max) return "金额须大于 0，最多十亿美元。";
    } else if (!Number.isSafeInteger(val) || val < min || val > max) return `请输入 ${min} 到 ${max} 之间的整数。`;
    return "";
  }

  function evaluate() {
    editors.agents.refresh();
    values = Object.fromEntries(fields.map(key => [key,read(key)]));
    edits = Object.fromEntries(fields.filter(k => !equal(values[k],setting(k))).map(k => [k,values[k]]));
    errors = {};
    // Validate the base inputs before derived route and role estimates.
    // A bad unit price must focus the price field, not a dependent quote.
    for (const key of fields) {
      if (!specs[key]) continue;
      const error = validate(key);
      if (error) errors[key] = error;
    }
    for (const [key,editor] of Object.entries(editors)) {
      const invalid = editor.validate();
      if (invalid) errors[key] = invalid;
    }
    if (!isDemo()) {
      const costs = window.ForgeAgents.budget({...snapshot.config,...values});
      const box = byId("reservation");
      const bad = errors.input_per_million_usd || errors.output_per_million_usd || errors.agents || errors.model_routes;
      box.textContent = bad ? "请核对角色配置、路由和单价，以计算每次执行需要预留的预算。" :
        `单次最高预留 ${preciseMoney(costs.highest)}。完整执行最高 ${preciseMoney(costs.required)}（含默认角色），`+
        (costs.review ? "单次重审最高 "+preciseMoney(costs.review)+"，仅在有可重审补丁且人工确认后单独计费。" : "单次重审受路由上限限制。");
      if (!bad && costs.warning) {
        const alert=document.createElement("span");
        alert.className="pf-error";
        alert.textContent="部分重审无法提交。"+costs.warning;
        box.append(alert);
      }
      if (!bad && !errors.daily_usd && window.ForgeAgents.exceedsCostCeiling(costs.required,values.daily_usd))
        errors.daily_usd = "预算不足以启动一次执行。";
    }
    for (const key of fields) {
      if (!specs[key]) continue;
      const def = setting(key,snapshot.defaults);
      const input = byId(key);
      input.setAttribute("aria-invalid",Boolean(errors[key]));
      byId("error-"+key).textContent = errors[key] || "";
      byId("error-"+key).hidden = !errors[key];
      input.closest(".pf-field").querySelector("[data-default]").hidden = equal(values[key],def);
    }
    const anyScan = all('[name="scanners"]').some(el => el.checked && !el.disabled);
    byId("scan-note").hidden = anyScan;
    byId("scan-note").textContent = "没有启用扫描来源，仍可以手动创建任务。";
    byId("approval-note").textContent = values.require_approval
      ? "补丁通过检查后会等待人工批准。合并仍需在 GitHub 上操作。"
      : values.repo_policies.some(p=>p.require_approval) ? "部分仓库要求人工审批。其余仓库通过检查后将自动创建或更新草稿 PR，请在仓库策略中核对。"
      : "补丁通过检查后会自动创建或更新草稿 PR，不会自动合并。";
    const enabled = (snapshot.config.repositories || []).length - values.disabled_repos.length;
    byId("repo-note").textContent = (enabled ? `启用 ${enabled} 个仓库。` : "所有仓库已停用。") +
      "停用后不再接收新任务，暂停扫描、轮询和排队任务。已开始的任务继续运行。";
    const keys = Object.keys(edits);
    for (const tab of all("[data-page]")) {
      const count = keys.filter(k => names[k][0] === tab.dataset.page).length;
      const marker = tab.querySelector("span");
      marker.hidden = !count;
      marker.textContent = count ? count + " 项" : "";
      const option = byId("mobile").querySelector(`option[value="${tab.dataset.page}"]`);
      option.textContent = pages[tab.dataset.page][0] + (count ? ` · ${count} 项修改` : "");
    }
    byId("dirty").textContent = dirty() ? `${keys.length} 项未保存` : "";
    templates?.refresh();
    editors.prompt_templates?.refreshPreview();
    updateControls();
  }

  function updateControls() {
    const locked = busy || writeLocked();
    byId("editor").disabled = busy;
    byId("reload").disabled = busy;
    byId("close").disabled = busy && !!snapshot;
    byId("reset").disabled = locked || !(snapshot.overrides || []).length;
    byId("discard").disabled = busy || !dirty();
    byId("save").disabled = locked || !dirty();
    byId("mobile").disabled = !snapshot;
    for (const tab of all("[data-page]")) tab.disabled = !snapshot;
    if (byId("run")) byId("run").disabled = checking || denied;
    for (const b of all("[data-rollback]")) b.disabled = locked;
  }

  function prompt(title, copy, action, fn, alternate) {
    confirmation = fn;
    byId("prompt-title").textContent = title;
    byId("prompt-copy").innerHTML = copy;
    byId("prompt-copy").scrollTop = 0;
    const notices=["review-impact","role-scope-impact"].filter(name=>byId(name));
    if (notices.length) byId("prompt").setAttribute("aria-describedby",notices.map(name=>"pref-"+name).join(" "));
    else byId("prompt").removeAttribute("aria-describedby");
    byId("accept").textContent = action;
    byId("latest").hidden = !alternate;
    byId("latest").onclick = () => {
      byId("prompt").close();
      alternate();
    };
    byId("prompt").showModal();
  }

  function abandon(action) {
    if (!dirty()) return action();
    prompt("放弃未保存的修改？","本次编辑的内容将丢失，已保存的设置不受影响。","放弃修改",action);
  }

  function requestClose() {
    if (busy && snapshot) return;
    abandon(() => modal.close());
  }

  async function load() {
    const id = ++generation;
    busy = true;
    checking = false;
    updateControls();
    message(snapshot ? "正在重新加载…" : "");
    try {
      const next = await window.pilotAPI("/api/settings");
      if (current(id) && !accessDenied()) {
        denied = false;
        apply(next);
      }
    } catch (err) {
      if (!current(id)) return;
      if (!snapshot) byId("editor").innerHTML = note("无法读取系统设置。请检查连接后，点击右上角的重新加载按钮。");
      if (!accessDenied(err)) message(err.message,true);
    } finally {
      if (current(id)) {
        busy = false;
        updateControls();
      }
    }
  }

  async function diagnose() {
    if (checking || busy || denied) return;
    const id = generation;
    const runtime = snapshot.runtime;
    checking = true;
    updateControls();
    byId("results").textContent = "正在检查服务和连接…";
    try {
      const {checks} = await window.pilotAPI("/api/diagnostics",{});
      if (!current(id) || snapshot.runtime !== runtime) return;
      const labels = {ok:"通过",warn:"注意",error:"失败"};
      byId("results").innerHTML = (checks || []).map(item => {
        const status = Object.hasOwn(labels,item.status) ? item.status : "warn";
        return `<div class="pf-report"><span class="pf-${status}">${labels[status]}</span>
          <div><b>${escape(item.name)}</b><p>${escape(item.message)}</p></div></div>`;
      }).join("") || "未返回检查结果。";
    } catch (err) {
      if (current(id) && snapshot.runtime === runtime) byId("results").textContent = err.message;
    } finally {
      if (current(id)) {
        checking = false;
        updateControls();
      }
    }
  }

  function approvalWarning(changes) {
    const from=snapshot.config, to={...from,...changes};
    const {needsApproval}=window.ForgeRepoPolicies;
    const lost=(from.repositories || []).filter(r=>needsApproval(from,r.name) && !needsApproval(to,r.name));
    if (!lost.length && !(from.require_approval && !to.require_approval)) return "";
    return "<p><strong>"+(lost.length ? escape(lost.map(r=>r.name).join("、"))+
      " 将取消发布前人工审批。通过检查的补丁可直接写入草稿 PR。" : "将关闭全局审批。仓库单独要求的审批仍然有效。")+"</strong></p>";
  }

  function save() {
    if (busy || writeLocked() || byId("prompt").open) return;
    evaluate();
    const invalid = Object.keys(errors)[0];
    if (invalid) {
      choose(names[invalid][0]);
      message(names[invalid][1] + " · " + errors[invalid],true);
      if (editors[invalid]) editors[invalid].focusError?.();
      else byId(invalid).focus();
      return;
    }
    if (!dirty()) return;
    const warning = !isDemo() && approvalWarning(edits);
    prepare({revision:snapshot.revision,values:structuredClone(edits)}, warning ?
      {title:"关闭发布前审批？",copy:warning,action:"保存并关闭审批"} : null);
  }

  function preview(versionID) {
    const version = snapshot.versions.find(v => v.id === versionID);
    if (version) prepare({revision:snapshot.revision,rollback:versionID},{title:"回滚到版本 " + version.version + "？",action:"确认回滚"});
  }

  function restore() {
    const deltas = snapshot.overrides.map(key => `<li><b>${escape(names[key]?.[1] || key)}</b>${comparison(key,
      setting(key),setting(key,snapshot.defaults))}</li>`).join("");
    prepare({revision:snapshot.revision,reset:true},{
      title:"恢复部署默认值？",action:"确认恢复",
      copy:`这将清除已保存的覆盖值和当前未保存的修改。任务记录及部署文件会保留。${approvalWarning({...snapshot.defaults,repo_policies:snapshot.defaults.repo_policies || []})}<ul class="pf-deltas">${deltas}</ul>`
    });
  }

  // A live impact preview authorizes only the exact patch and queue it saw.
  // Keep it local to this attempt, including when the user cancels or edits.
  async function prepare(body, dialog) {
    if (busy || writeLocked() || byId("prompt").open) return;
    const id = generation;
    const draft = serialized(fields.map(read));
    function unchanged() {
      if (!current(id) || writeLocked() || snapshot.revision !== body.revision) return false;
      if (draft === serialized(fields.map(read))) return true;
      evaluate();
      message("草稿已变化，未保存。请重新核对后再试。",true);
      return false;
    }
    busy = true;
    updateControls();
    try {
      if (body.rollback) {
        message("正在对比版本…");
        const data = await window.pilotAPI("/api/settings/versions/" + encodeURIComponent(body.rollback));
        if (!unchanged()) return;
        if (data.revision !== body.revision) throw new Error("配置已更新，请重新加载后再对比。");
        const items = Object.keys(data.changes).map(key =>
          `<li><b>${escape(names[key]?.[1] || key)}</b>${comparison(key,setting(key),setting(key,data.changes))}</li>`).join("");
        if (!items) return message("当前设置与这个版本相同。");
        dialog.copy = "左侧为当前设置，右侧为目标设置。确认后立即生效，任务记录将保留。" +
          approvalWarning(data.changes) + (dirty() ? "<p>未保存的编辑将被丢弃。</p>" : "") +
          '<ul class="pf-deltas">' + items + '</ul>';
      }
      const scoped=snapshot.config.agents?.specialists?.some(p=>p.repositories);
      if (!isDemo() || scoped && (body.values?.agents || body.reset || body.rollback)) {
        message("正在核对角色范围和排队中的单次重审…");
        const impact = await window.pilotAPI("/api/settings/impact",body);
        if (!unchanged()) return;
        const changes=impact?.role_scope_changes===undefined ? 0 : impact.role_scope_changes;
        if (!impact || !impact.revision || impact.revision !== body.revision ||
            !Number.isSafeInteger(changes) || changes < 0 || changes > 6 ||
            !Number.isSafeInteger(impact.queued_reviews) || impact.queued_reviews < 0 ||
            typeof impact.review_guard !== "string" || !/^[0-9a-f]{64}$/.test(impact.review_guard)) {
          throw new Error("无法核实设置变更的影响，未写入修改。请刷新后重新核对。");
        }
        body = {...body,review_guard:impact.review_guard};
        if (changes>0) {
          body.confirm_role_scopes=true;
          dialog ??= {title:"确认调整子 Agent 的仓库范围？",action:"确认并保存",copy:""};
          dialog.copy = `<div id="pref-role-scope-impact"><strong>涉及 ${changes} 个已限定仓库的子 Agent</strong>
            <p>角色的仓库范围、名称或保留状态将改变。选择“所有仓库”会包含以后新增的仓库，可能增加模型用量和费用。</p></div>` + dialog.copy;
        }
        if (impact.queued_reviews > 0) {
          dialog ??= {title:"确认保存设置？",action:"保存并撤销授权",copy:""};
          dialog.copy = `<div id="pref-review-impact"><strong>将撤销 ${impact.queued_reviews} 项排队中的单次重审授权</strong>
            <p>原补丁会保留，相关任务将转为失败。请到任务详情重新核价确认后再排队。</p></div>` + dialog.copy;
        }
      }
      message("");
      if (dialog) prompt(dialog.title,dialog.copy,dialog.action,() => { if (unchanged()) persist(body); });
      else await persist(body);
    } catch (err) {
      if (current(id)) await failedChange(err,body,id);
    } finally {
      if (current(id)) { busy=false; updateControls(); }
    }
  }

  async function failedChange(err,body,id) {
    if (accessDenied(err)) return;
    message(err.message,true);
    if (![409,412,503].includes(err.status)) return;
    try {
      const latest = await window.pilotAPI("/api/settings");
      if (!current(id) || accessDenied()) return;
      const changed = latest.revision !== snapshot.revision;
      // A failed durable write rolls the revision back but leaves storage
      // faulted. Keep the original draft and its base revision together.
      if (latest.runtime.storage_fault) {
        snapshot = {...snapshot,runtime:latest.runtime};
        readiness();
        byId("results").replaceChildren();
        message(changed ? "服务端设置版本也已变化。" : err.message,true);
      } else if (changed) conflict(latest,body.reset || body.rollback);
    } catch (readError) {
      if (current(id) && !accessDenied(readError)) message("无法读取最新设置。请检查连接并核对服务端状态。",true);
    }
  }

  // Rebase only fields touched here. Conflicting fields are listed explicitly
  // and require a second save after reapplying our draft to the latest version.
  function conflict(latest, reset) {
    const patch = edits;
    const overlap = Object.keys(patch).filter(key =>
      !equal(setting(key),setting(key,latest.config)) && !equal(patch[key],setting(key,latest.config)));
    const reload = () => apply(latest,"已载入最新设置。");
    if (reset || latest.config.mode !== snapshot.config.mode || !equal(
      (latest.config.repositories || []).map(r=>r.name), (snapshot.config.repositories || []).map(r=>r.name))) {
      prompt("服务端配置已更新","未写入任何修改。请先加载最新版本，再重新核对设置。载入将放弃本地草稿。","载入最新版本",reload);
      return;
    }
    const summary = overlap.length ? `以下设置同时被修改。保留本地值后，请再次核对并保存。<ul class="pf-deltas">${overlap.map(k =>
      `<li><b>${names[k][1]} · 服务端与本地</b>${comparison(k,setting(k,latest.config),patch[k])}</li>`).join("")}</ul>`
      : "其他设置已被修改。可以将当前修改合并到最新版本，再检查并保存。";
    prompt("检测到更新冲突",summary,"保留本地修改",() => {
      apply(latest);
      for (const [key,value] of Object.entries(patch)) {
        if (editors[key]) editors[key].setValue(value);
        else if (specs[key]) byId(key).value = value;
        else for (const el of all(`[name="${key}"]`)) {
          if (el.disabled) continue;
          el.checked = key === "require_approval" ? value :
            key === "disabled_repos" ? !value.includes(el.value) : value.includes(el.value);
        }
      }
      evaluate();
      message(dirty() ? "已合并到最新设置。核对后请再次保存。" : "最新设置已包含当前修改。");
    },reload);
  }

  async function persist(body) {
    const id = ++generation;
    busy = true;
    checking = false;
    updateControls();
    message("正在保存设置…");
    let result;
    try {
      result = await window.pilotAPI("/api/settings",body);
      if (!current(id)) return;
      window.refreshPilot();
      const next = await window.pilotAPI("/api/settings");
      if (current(id) && !accessDenied()) apply(next,result.message || "设置已保存。");
    } catch (err) {
      if (!current(id)) return;
      if (result) {
        if (!accessDenied(err)) message("保存已完成，但无法重新获取设置。请重新加载后确认。",true);
      } else await failedChange(err,body,id);
    } finally {
      if (current(id)) {
        busy = false;
        updateControls();
      }
    }
  }

  function clear() {
    allowance?.stop();
    allowance=undefined;
    templates?.dispose();
    editors.prompt_templates?.dispose();
    templates=undefined;
    generation++;
    snapshot = confirmation = null;
    busy = checking = denied = false;
    values = edits = errors = {};
    editors = initialValues = {};
    byId("prompt")?.close();
    modal.replaceChildren();
  }
  modal.addEventListener("cancel",e => {
    if (e.target !== modal) return;
    e.preventDefault();
    requestClose();
  });
  modal.addEventListener("close",() => { if (!modal.open) clear(); });
  modal.addEventListener("keydown",e => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "s") {
      e.preventDefault();
      save();
    }
  });
  window.addEventListener("beforeunload",e => {
    if (!modal.open || !dirty()) return;
    e.preventDefault();
    e.returnValue = "";
  });
  window.addEventListener("forgepilot:logout",() => {
    modal.close();
    clear();
  });
  modal.beforeLeave = action => {
    if (!busy || !snapshot) abandon(action);
  };
  modal.selectPage = id => {
    if (!Object.hasOwn(pages,id)) return;
    if (snapshot) choose(id);
    else page = id;
  };
  trigger.addEventListener("click",() => {
    if (modal.open || !window.pilotIsAdmin()) return;
    page = window.ForgeNavigation?.pendingSetting() || "jobs";
    shell();
    window.ForgePages.open(modal);
    load();
  });
})();
