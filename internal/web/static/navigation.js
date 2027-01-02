"use strict";
(() => {
  const root = document.documentElement;
  const by = id => document.getElementById(id);
  const mobile = window.matchMedia("(max-width:1023px)");
  const preference = (name, value) => {
    try {
      const key = "forgepilot-ui-" + name;
      if (value === undefined) return localStorage.getItem(key);
      localStorage.setItem(key, value);
    } catch { /* A private browser can still use in-memory preferences. */ }
  };
  const shapes = {
    tokens:"M3 20h18M5 16V9h3v7zM11 16V3h3v13zM17 16v-5h3v5z",
    issue:"M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0ZM14 12a2 2 0 1 1-4 0 2 2 0 1 1 4 0Z",
    menu:"M3 5h18M3 12h18M3 19h18",
    collapse:"M5 3h14M5 21h14M8 7l4 3 4-3M8 17l4-3 4 3",
    expand:"M5 3h14M5 21h14M8 10l4-3 4 3M8 14l4 3 4-3",
    bell:"M5 10a7 7 0 0 1 14 0v3l2 4H3l2-4ZM10 20a2.5 2.5 0 0 0 4 0",
    sidebar:"M3 4h18v16H3zM9 4v16",
    grid:"M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z",
    goals:"M5 21V4m0 1c5-5 9 4 15-1v11c-6 4-10-5-15 0",
    approval:"M20 8v11a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h3m0-2h6v5H9zM8 14l3 3 5-6",
    failure:"M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM12 7v6m0 4v-.5",
    workflow:"M4 3h6v5H4zM14 16h6v5h-6zM7 8v10h7M7 12h8q2 0 2 2v2",
    user:"M14 7a4 4 0 1 1-8 0 4 4 0 0 1 8 0ZM3 20a7 7 0 0 1 14 0m0-17a4 4 0 0 1 0 8m1 3q3 1 3 5",
    sun:"M16 12a4 4 0 1 1-8 0 4 4 0 0 1 8 0ZM12 2v2m0 16v2M2 12h2m16 0h2M5 5l1 1m12 12 1 1M5 19l1-1M18 6l1-1",
    moon:"M20.5 14.5A9 9 0 0 1 9.5 3.5a9 9 0 1 0 11 11Z",
    server:"M3 4h18v6H3zM3 14h18v6H3zM6 7h2M6 17h2",
    providers:"M8 3h8v6H8zM3 15h7v6H3zM14 15h7v6h-7zM12 9v3m-5.5 3v-3h11v3",
    runner:"M5 4h14v16H5zM5 12h14M8 8h3m-3 8h3m5-8h.01M16 16h.01",
    agents:"M5 7h14a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V9a2 2 0 0 1 2-2ZM12 7V3m-2 0h4M8 12v2m8-2v2m-6 3h4",
    book:"M12 5Q8 2 2 4v15q6-2 10 1 4-3 10-1V4Q16 2 12 5Zm0 0v15",
    prompts:"M4 4h16v13H9l-5 4V4Zm4 5h8m-8 4h5",
    logs:"M5 4h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Zm2 5 3 3-3 3m6 0h4",
    history:"M3 10a9 9 0 1 1 2 8M3 4v6h6m3-3v5l3 2"
  };
  const glyph = key => Object.hasOwn(shapes,key) ?
    `<svg class="icon" aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="${shapes[key]}"/></svg>` : icon(key);

  const views = [
    {id:"tasks",title:"任务看板",icon:"grid",tab:"全部",keywords:"dashboard 工作台"},
    {id:"goals",title:"长期目标",icon:"goals",trigger:"goals-open",modal:"goals-dialog",keywords:"goals"},
    {id:"approvals",title:"待审批",icon:"approval",tab:"待审批",count:"awaiting_approval"},
    {id:"discovery",title:"任务发现",icon:"scan",open:window.ForgeDiscovery?.open,modal:"discovery-page",privilege:"operator",keywords:"预览 扫描 新增 候选 重复 discovery scan"},
    {id:"issues",title:"Issues",icon:"issue",open:window.ForgeIssues?.open,modal:"issues-dialog",keywords:"GitHub Issue 议题 问题 关联任务"},
    {id:"prs",title:"合并请求",icon:"pr",open:window.ForgePulls?.open,modal:"pulls-dialog",keywords:"pull requests 已提 PR 草稿 需关注 已合并 已关闭"},
    {id:"failed",title:"失败任务",icon:"failure",tab:"失败",count:"failed",keywords:"错误"},
    {id:"knowledge",title:"项目知识库",icon:"book",trigger:"knowledge-open",modal:"knowledge",privilege:"operator",keywords:"搜索 代码 符号 历史"},
    {id:"logs",title:"运行日志",icon:"logs",open:window.ForgeLogs?.open,modal:"logs-dialog",privilege:"operator",keywords:"日志 执行记录 Agent 模型调用 logs"},
    {id:"reports",title:"运行报告",icon:"report",trigger:"report-open",modal:"pilot-report",keywords:"报表 费用 统计"},
    {id:"tokens",title:"Token 用量",icon:"tokens",open:window.ForgeTokens?.open,modal:"tokens-page",keywords:"Token用量分析 令牌消耗 输入 输出 缓存 趋势 模型 token usage"},
    {id:"costs",title:"费用分析",icon:"wallet",open:window.ForgeCosts?.open,modal:"costs-page",keywords:"开销 记账 估算 成本 Token 备用 模型 服务商 usage costs"},
    {id:"inbox",title:"站内通知",icon:"bell",trigger:"inbox-open",modal:"inbox-dialog",keywords:"订阅 消息 未读"},
    {id:"agents",title:"Agent 控制台",icon:"agents",settings:true,keywords:"智能体 角色"},
    {id:"prompts",title:"提示词库",icon:"prompts",settings:true,keywords:"提示词 模板 指令 prompt library"},
    {id:"workflow",title:"工作流",icon:"workflow",settings:true,keywords:"重试 流程"},
    {id:"repos",title:"仓库管理",icon:"repo",settings:true,keywords:"repository GitHub"},
    {id:"repo-policies",title:"仓库策略",icon:"repo",settings:true,near:"repos",keywords:"仓库工作流 审批 返修 限制 模板"},
    {id:"models",title:"模型与预算",icon:"wallet",settings:true,keywords:"费用 models"},
    {id:"providers",title:"模型服务商",icon:"providers",open:window.ForgeProviders?.open,modal:"providers-dialog",privilege:"admin",keywords:"服务商中心 模型目录 密钥 协议 延迟 费用 providers"},
    {id:"routes",title:"模型路由",icon:"workflow",settings:true,near:"models",keywords:"模型 来源 覆盖 服务商"},
    {id:"deploy",title:"部署与服务商",icon:"server",settings:true,keywords:"部署信息 向导 providers API"},
    {id:"runner",title:"执行器",icon:"runner",open:window.ForgeRunner?.open,modal:"runner-page",privilege:"admin",keywords:"Runner Docker 测试沙箱 健康检查 探针 并发 槽位 镜像"},
    {id:"schedules",title:"定时扫描",icon:"history",trigger:"schedules-open",modal:"schedules-dialog",privilege:"admin",keywords:"定时任务 周期 调度 计划"},
    {id:"access",title:"权限与审计",icon:"user",trigger:"access-open",modal:"access",privilege:"admin",keywords:"用户 令牌 RBAC"},
    {id:"system",title:"运行环境",icon:"cpu",trigger:"environment",modal:"system",keywords:"执行器 退出 账号"},
    {id:"archive",title:"已归档任务",icon:"box",tab:"归档",near:"tasks"},
    {id:"queue",title:"排队中",icon:"tasks",tab:"排队中",near:"tasks"},
    {id:"running",title:"执行中",icon:"play",tab:"执行中",near:"tasks"},
    {id:"ended",title:"已结束任务",icon:"tasks",tab:"已结束",near:"tasks"},
    {id:"jobs",title:"调度与限额",icon:"settings",settings:true,near:"workflow"},
    {id:"scan",title:"扫描与轮询",icon:"scan",settings:true,near:"schedules"},
    {id:"policy",title:"发布策略",icon:"approval",settings:true,near:"workflow"},
    {id:"checks",title:"状态与诊断",icon:"cpu",settings:true,near:"deploy"},
    {id:"history",title:"变更历史",icon:"history",settings:true,near:"deploy"}
  ];
  const items = new Map(views.map(v => [v.id, v]));
  // Keep the full path as the history key. Task links are not menu entries
  // and the page must check visibility against the current signed-in state.
  const taskPath = /^tasks\/([0-9a-f]{16})$/;
  const goalUsagePath = /^goals\/([0-9a-f]{16})\/usage$/;
  function resolveView(id) {
    const usage = typeof id === "string" && goalUsagePath.exec(id);
    if (usage) return {...items.get("tokens"),id,title:"目标用量",open:()=>window.ForgeTokens.openGoal(usage[1])};
    const match = typeof id === "string" && taskPath.exec(id);
    if (!match) return items.get(id);
    return {id,title:"任务详情",modal:"task-detail-page",taskID:match[1],open:window.ForgeTaskPage?.open};
  }
  const keyHint = /Mac|iPhone|iPad/.test(navigator.platform) ? "⌘ K" : "Ctrl K";
  const toggle = document.createElement("button"), panel = document.createElement("nav");
  const drawer = document.createElement("dialog"), launcher = document.createElement("dialog");
  toggle.id = "nav-toggle";
  toggle.type = "button";
  toggle.className = "plain square";
  toggle.hidden = true;
  toggle.setAttribute("aria-controls","nav-panel");
  document.querySelector(".mast-inner").prepend(toggle);
  panel.id = "nav-panel";
  panel.setAttribute("aria-label","主导航");
  panel.hidden = true;
  const section = (key,title,ids) => `<section hidden>
    <h2><button type="button" data-nav-group="${key}" aria-expanded="true" aria-controls="nav-links-${key}">
      ${title}${glyph("down")}</button></h2>
    <div class="nav-links" id="nav-links-${key}">${ids.map(id=>items.get(id)).map(v =>
      `<button type="button" data-nav="${v.id}" title="${v.title}" aria-label="${v.title}" hidden>${glyph(v.icon)}<span>${v.title}</span>${v.count ? '<small hidden></small>' : ""}</button>`).join("")}</div></section>`;
  panel.innerHTML = `
    <div class="nav-mobile-head"><strong>导航</strong><button type="button" id="nav-close" aria-label="关闭导航">${glyph("close")}</button></div>
    <div class="nav-tools">
      <button type="button" id="nav-search" title="快速查找" aria-label="快速查找" aria-keyshortcuts="Control+k Meta+k" aria-haspopup="dialog">${glyph("search")}<span>快速查找</span><kbd>${keyHint}</kbd></button>
      <button type="button" id="nav-groups" aria-controls="nav-sections">${glyph("collapse")}${glyph("expand")}</button>
    </div>
    <div class="nav-scroll" id="nav-sections">
      ${section("workspace","工作区",["tasks","goals","approvals","discovery","issues","prs","failed","knowledge"])}
      ${section("insights","分析与通知",["logs","reports","tokens","costs","inbox"])}
      ${section("development","研发配置",["agents","prompts","workflow","repos","models","providers"])}
      ${section("operations","运维管理",["deploy","runner","schedules","access"])}
    </div>
    <div class="nav-bottom"><button data-nav="system" title="运行环境" aria-label="运行环境">${glyph("cpu")}<span>运行环境</span></button>
      <button id="nav-theme" type="button"></button>
    </div>`;
  drawer.id = "nav-drawer";
  drawer.setAttribute("aria-label","工作区导航");
  launcher.id = "nav-launcher";
  launcher.setAttribute("aria-label","快速查找");
  launcher.innerHTML = `
    <div class="nav-input">${glyph("search")}
      <input type="search" id="nav-command" role="combobox" aria-label="查找页面或任务" placeholder="查找页面、任务或仓库…" autocomplete="off" maxlength="120" aria-autocomplete="list" aria-expanded="true" aria-controls="nav-results" autofocus>
      <button id="nav-cancel" class="plain square" aria-label="关闭快速查找">${glyph("close")}</button>
    </div>
    <div id="nav-results" role="listbox" aria-label="匹配结果"></div>
    <footer><span>↑ ↓ 选择</span><span>Enter 打开</span><span>Esc 关闭</span></footer>`;
  document.body.append(drawer,launcher);
  const command = by("nav-command"), results = by("nav-results");
  const main = document.querySelector("main.wrap");
  let data, identity = "", connected = false, folded = preference("collapsed") === "true";
  let current = "tasks", choices = [], active = 0;
  const menu = panel.querySelector(".nav-scroll"), allGroups = panel.querySelector("#nav-groups");
  const groups = [...menu.querySelectorAll("[data-nav-group]")].map(button=>({
    key:button.dataset.navGroup, button, section:button.closest("section"), links:button.closest("section").querySelector(".nav-links")
  }));
  const groupLabels=new Map();
  for (const {button,links} of groups) {
    for (const item of links.querySelectorAll("[data-nav]")) groupLabels.set(item.dataset.nav,button.textContent.trim());
  }
  const category=view=>groupLabels.get(view.near || view.id) || "运行环境";
  const saved = (preference("groups") || "").split(",");
  const collapsed = new Set(groups.map(g=>g.key).filter(key=>saved.includes(key)));
  // Navigation may reveal the current page without changing the user's
  // saved layout. Only an explicit disclosure action writes a preference.
  let revealed, destination;
  function renderGroups() {
    const compact = folded && !mobile.matches;
    let expanded = false;
    for (const group of groups) {
      group.section.hidden = !group.links.querySelector("[data-nav]:not([hidden])");
      const open = compact || group===revealed || !collapsed.has(group.key);
      group.links.hidden = !open;
      group.button.setAttribute("aria-expanded",String(open));
      if (open && !group.section.hidden) expanded = true;
    }
    allGroups.title = allGroups.ariaLabel = expanded ? "收起全部分组" : "展开全部分组";
    allGroups.dataset.next = expanded ? "collapse" : "expand";
  }
  // Scroll only the menu. scrollIntoView can shift the workspace behind
  // the drawer or move the keyboard focus away from a settings field.
  function revealItem(item) {
    if (!item || !menu.contains(item) || !menu.clientHeight) return;
    const box = menu.getBoundingClientRect(), row = item.getBoundingClientRect();
    if (!row.height) return;
    if (row.top<box.top) menu.scrollTop += row.top-box.top-2;
    else if (row.bottom>box.bottom) menu.scrollTop += row.bottom-box.bottom+2;
  }
  function setGroups(list,open) {
    for (const group of list) {
      if (group===revealed) revealed = undefined;
      if (open) collapsed.delete(group.key);
      else collapsed.add(group.key);
    }
    preference("groups",[...collapsed].join(","));
    renderGroups();
    if (list.length===1) {
      const {button,links} = list[0];
      revealItem(open ? links.querySelector("[data-nav]:not([hidden])") : button);
    } else menu.scrollTop = 0;
  }
  for (const group of groups) {
    group.button.onclick = () => setGroups([group],group.links.hidden);
    group.button.onkeydown = event => {
      if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || event.isComposing ||
          !["ArrowLeft","ArrowRight"].includes(event.key)) return;
      event.preventDefault();
      setGroups([group],event.key==="ArrowRight");
    };
  }
  allGroups.onclick = () => setGroups(groups.filter(g=>!g.section.hidden),allGroups.dataset.next==="expand");

  function applyTheme(value) {
    const dark = value === "dark";
    // Paint foreground and background together, even on controls with hover transitions.
    root.classList.add("nav-recolor");
    root.dataset.theme = dark ? "dark" : "light";
    document.querySelector('meta[name="theme-color"]').content = dark ? "#111722" : "#f6f7f9";
    const button = panel.querySelector("#nav-theme");
    button.innerHTML = glyph(dark ? "sun":"moon") + `<span>${dark ? "浅色外观" : "深色外观"}</span>`;
    button.title = button.ariaLabel = dark ? "切换为浅色外观" : "切换为深色外观";
    requestAnimationFrame(() => requestAnimationFrame(() => root.classList.remove("nav-recolor")));
  }
  function sidebar() {
    root.classList.toggle("nav-compact",folded);
    const expanded = mobile.matches ? drawer.open : !folded;
    toggle.innerHTML = glyph(mobile.matches ? "menu" : "sidebar");
    toggle.setAttribute("aria-expanded", String(expanded));
    toggle.title = toggle.ariaLabel = expanded ? "收起导航" : "展开导航";
    if (mobile.matches) {
      if (panel.parentElement !== drawer) drawer.append(panel);
    } else {
      if (drawer.open) drawer.close();
      if (panel.parentElement !== main.parentElement) main.before(panel);
    }
    renderGroups();
    revealItem(destination);
  }
  applyTheme(preference("theme"));
  sidebar();
  panel.querySelector("#nav-theme").onclick = () => {
    const value = root.dataset.theme === "dark" ? "light" : "dark";
    preference("theme",value);
    applyTheme(value);
  };
  toggle.onclick = () => {
    if (!data) return;
    if (mobile.matches) drawer.showModal();
    else {
      folded = !folded;
      preference("collapsed",String(folded));
    }
    sidebar();
    if (mobile.matches || !folded) mark(shown);
  };
  mobile.addEventListener("change", sidebar);
  drawer.onclose = sidebar;
  by("nav-close").onclick = () => drawer.close();
  drawer.onclick = e => { if (e.target === drawer) drawer.close(); };

  function permitted(v) {
    if (!data || !v) return false;
    if (v.settings || v.privilege === "admin") return identity === "admin";
    return v.privilege !== "operator" || ["admin","operator"].includes(identity);
  }
  function ready(v) {
    if (!permitted(v)) return false;
    if (Object.hasOwn(v,"open")) return typeof v.open === "function";
    const trigger = v.settings ? "settings-open" : v.trigger;
    return !trigger || !!by(trigger) && !by(trigger).disabled && !by(trigger).hidden;
  }
  function mark(id) {
    if (taskPath.test(id)) id = "tasks";
    if (goalUsagePath.test(id)) id = "tokens";
    const anchor = items.get(id)?.near || id;
    destination = undefined;
    for (const b of panel.querySelectorAll("[data-nav]")) {
      if (!b.hidden && b.dataset.nav===anchor) destination = b;
      if (!b.hidden && b.dataset.nav === id) b.setAttribute("aria-current","page");
      else b.removeAttribute("aria-current");
    }
    revealed = destination && groups.find(g=>g.links.contains(destination));
    renderGroups();
    revealItem(destination);
  }
  const pages = window.ForgePages;
  let shown = "tasks", opening = null, changing = false, returnTo = "tasks";
  // The board remains mounted while details are open. Keep just its origin
  // and focus target in this document, never a copy of filters or task data.
  let taskOrigin = null;
  function backToTasks() {
    go(items.get(taskOrigin?.id || "tasks"));
  }
  // Keep the position of the last accepted page. On Back/Forward the browser
  // has already moved by the time a dirty editor gets to veto navigation.
  const entryPosition = () => Number.isSafeInteger(history.state?.fpPos) ? history.state.fpPos : null;
  let position = entryPosition() ?? 0;
  if (entryPosition() === null) history.replaceState({fpPos:position},"");
  function undoTraversal() {
    const target = entryPosition();
    if (target !== null && target !== position) {
      history.go(position-target);
    } else if (location.hash !== "#/"+shown) {
      // An older, unnumbered entry cannot safely be traversed by offset.
      history.replaceState({forgepilot:shown,fpPos:position},"","#/"+shown);
    }
  }
  function route(id, push = true) {
    const view = resolveView(id);
    if (!view) return;
    const add = push && location.hash !== "#/"+id;
    position = add ? position+1 : entryPosition() ?? position;
    if (add || location.hash !== "#/"+id || history.state?.forgepilot !== id) {
      history[add ? "pushState" : "replaceState"]({forgepilot:id,fpPos:position},"","#/"+id);
    }
    shown = id;
    root.dataset.route = id;
    document.title = view.title + " · ForgePilot";
    mark(id);
    window.dispatchEvent(new CustomEvent("forgepilot:route",{detail:{id}}));
  }
  function tabSelected() {
    if (!data || changing || pages.current) return;
    const selected = by("tabs").querySelector('[aria-pressed="true"]')?.firstChild?.textContent;
    if (!selected) return;
    const tab = views.find(v => v.tab === selected) || items.get("tasks");
    if (current === tab.id) return;
    current = tab.id;
    route(current);
  }
  new MutationObserver(tabSelected).observe(by("tabs"),{subtree:true,attributes:true,attributeFilter:["aria-pressed"]});

  function setting(id) {
    if (changing || pages.current!==by("settings") || !ready(items.get(id))) return;
    route(id);
  }
  function pageClosed() {
    if (changing || !data || !state) return;
    if (goalUsagePath.test(shown) && ready(items.get("goals"))) return go(items.get("goals"));
    const target=returnTo;
    returnTo=current;
    if (target==="system" && ready(items.get(target))) {
      go(items.get(target));
      return;
    }
    route(current);
    window.scrollTo(0,0);
    // The mobile panel is inside a closed drawer. Return focus to a visible
    // control without moving a phone user past the dashboard overview.
    const targetButton=mobile.matches ? by("tabs").querySelector('[aria-pressed="true"]') :
      panel.querySelector("[aria-current]");
    const rect=targetButton?.getBoundingClientRect();
    const visible=rect?.height && rect.top>=0 && rect.bottom<=innerHeight &&
      rect.left>=0 && rect.right<=innerWidth;
    (visible ? targetButton : toggle).focus({preventScroll:true});
  }
  window.addEventListener("forgepilot:page-close",pageClosed);
  function mount(view, param, push) {
    if (!ready(view)) return;
    changing=true;
    const last=shown;
    const resume=view.tab && pages.current===by("task-detail-page") &&
      taskOrigin?.id===view.id ? taskOrigin : null;
    try {
      if (view.taskID) {
        if (!pages.current && items.get(last)?.tab && root.dataset.route===last) {
          const focus=document.activeElement?.closest(".task-id-link") ? ".task-id-link" : ".task-link";
          taskOrigin={id:last,task:view.taskID,focus,top:window.scrollY};
        } else if (!taskPath.test(last)) {
          // Back from a task tool (e.g. logs) must restore the same detail
          // entry. A new deep link from another page has no list origin.
          if (push || taskOrigin?.position!==entryPosition() || taskOrigin?.detail!==view.id ||
              history.state?.forgepilot!==view.id) taskOrigin=null;
        }
        const origin=items.get(taskOrigin?.id);
        by("task-page-back").textContent=origin && origin.id!=="tasks" ? "返回"+origin.title : "返回看板";
      }
      if (view.settings && pages.current===by("settings")) {
        pages.current.selectPage(view.id);
      } else {
        pages.reset();
        returnTo=view.id==="access" && last==="system" ? "system" : current;
        if (view.tab) {
          const tab = [...by("tabs").children].find(b => b.firstChild.textContent === view.tab);
          if (!tab) return;
          taskOrigin=null;
          // Resetting here would widen the next scan to all repositories
          // and reset pagination on the way back from a task.
          if (!resume) {
            by("reset").click();
            tab.click();
            tab.focus({preventScroll:true});
            tab.scrollIntoView({block:"nearest",inline:"nearest"});
          }
          current = view.id;
        } else {
          opening=view;
          if (view.open) view.open(view.taskID ?? param);
          else by(view.settings ? "settings-open" : view.trigger).dispatchEvent(
            new MouseEvent("click",{bubbles:true,cancelable:true}));
          const node = by(view.settings ? "settings" : view.modal);
          if (!node?.open) { route(current,false);return; }
          if (returnTo==="system") node.querySelector(".page-back")?.setAttribute("aria-label","返回运行环境");
        }
      }
      route(view.id,push);
      if (view.taskID && taskOrigin) {
        taskOrigin.position=position;
        taskOrigin.detail=view.id;
      }
      window.scrollTo(0,resume?.top ?? 0);
      if (resume) {
        const row=by("rows").querySelector('tr[data-id="'+resume.task+'"]');
        const focus=row?.querySelector(resume.focus) || by("task-filter-reselect") ||
          by("tabs").querySelector('[aria-pressed="true"]');
        focus?.focus({preventScroll:true});
        focus?.scrollIntoView({block:"nearest",inline:"nearest"});
      }
    } finally {
      opening=null;
      changing=false;
    }
  }
  function go(view, param, push=true) {
    if (!ready(view)) return;
    if (drawer.open) drawer.close();
    if (launcher.open) launcher.close();
    if (document.querySelector("dialog[open]")) return;
    if (!param && pages.current && shown===view.id) {
      mark(view.id);
      window.scrollTo(0,0);
      return;
    }
    const next=()=>mount(view,param,push);
    if (view.settings && pages.current===by("settings")) return next();
    // Preserve the route on a refused transition, including native history
    // changes while an editor asks the user to discard unsaved settings.
    if (!push && pages.current && location.hash!=="#/"+shown) {
      const old=shown;
      const page=pages.current;
      const restore=()=>{
        if (pages.current===page && shown===old) undoTraversal();
      };
      const prompt=by("pref-prompt");
      if (prompt) prompt.addEventListener("close",restore,{once:true});
      changing=true;
      try {pages.leave(next);} finally {changing=false;}
      if (!prompt?.open) {
        prompt?.removeEventListener("close",restore);
        restore();
      }
      return;
    }
    changing=true;
    try {pages.leave(next);} finally {changing=false;}
  }
  function followHash() {
    if (!data || by("login").open) return;
    // A manually entered fragment creates a browser entry with null state.
    if (entryPosition() === null) history.replaceState({fpPos:position+1},"");
    if (location.hash==="#/"+shown && root.dataset.route===shown) {
      position=entryPosition();
      return;
    }
    // Back closes the mobile drawer first and leaves the current editor
    // untouched. A second Back follows normal draft and permission checks.
    if (document.querySelector("dialog[open]")) {
      if (drawer.open) drawer.close();
      return undoTraversal();
    }
    const view = resolveView(location.hash.slice(2));
    if (!view && location.hash.startsWith("#/tasks/")) return go(items.get("tasks"),undefined,false);
    if (!location.hash.startsWith("#/") || !ready(view)) {
      route(shown,false);
      return;
    }
    go(view,undefined,false);
  }
  window.addEventListener("hashchange",followHash);
  panel.addEventListener("click",e => {
    const action = e.target.closest("[data-nav]");
    if (action) go(items.get(action.dataset.nav));
  });
  // Dashboard shortcuts, system menus and sidebar links share the same
  // transition guard and history, even when entered via a keyboard shortcut.
  const shortcuts=new Map(views.filter(v=>v.trigger).map(v=>[v.trigger,v]));
  shortcuts.set("settings-open",items.get("jobs"));
  for (const [id,view] of shortcuts) {
    const button=by(id);
    if (!button) continue;
    button.removeAttribute("aria-haspopup");
    button.addEventListener("click",e=>{
      if (opening) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      go(view);
    },true);
  }
  document.addEventListener("keydown",e=>{
    if (e.key!=="Escape" || e.isComposing || e.defaultPrevented || e.repeat ||
        !pages.current || document.querySelector("dialog[open]")) return;
    e.preventDefault();
    const field=e.target;
    if (field instanceof HTMLInputElement && field.type==="search" && field.value &&
        !field.readOnly && pages.current.contains(field)) {
      field.value="";
      field.dispatchEvent(new Event("input",{bubbles:true}));
      return;
    }
    pages.leave(()=>pages.reset());
  });

  function highlight(index) {
    if (!choices.length) return;
    active = (index + choices.length) % choices.length;
    const option = results.children[active];
    command.setAttribute("aria-activedescendant",option.id);
    for (const row of results.children) row.setAttribute("aria-selected", String(row === option));
    option.scrollIntoView({block:"nearest"});
  }
  function suggest() {
    const terms = command.value.trim().toLowerCase().split(/\s+/);
    const matches = text => terms.every(word => text.toLowerCase().includes(word));
    choices = views.filter(v => ready(v) && matches([v.title,v.id,v.keywords,category(v)].join(" ")));
    if (command.value.trim()) {
      for (const task of data.tasks) {
        if (!matches([task.title,task.id,task.repo,task.pr_number ? "#"+task.pr_number : ""].join(" "))) continue;
        choices.push({task:task.id, title:task.title, icon:"tasks", repo:task.repo});
        if (choices.length >= 32) break;
      }
    }
    results.replaceChildren();
    command.removeAttribute("aria-activedescendant");
    if (!choices.length) {
      results.textContent = "找不到匹配的页面或任务";
      return;
    }
    for (const [i,item] of choices.entries()) {
      const row = document.createElement("div");
      row.id = "nav-option-"+i;
      row.setAttribute("role","option");
      row.dataset.index = String(i);
      row.innerHTML = glyph(item.icon) + "<span></span><small></small>";
      row.querySelector("span").textContent = item.title;
      row.querySelector("small").textContent = item.task ? item.repo : category(item);
      results.append(row);
    }
    highlight(0);
  }
  function runChoice(i) {
    const item = choices[i];
    if (!data || !item) return;
    if (!item.task) return go(item);
    if (taskPath.test(shown)) return go(resolveView("tasks/"+item.task));
    launcher.close();
    window.openPilotTask(item.task);
  }
  function launch() {
    if (!data) return;
    if (drawer.open) drawer.close();
    if (document.querySelector("dialog[open]")) return;
    command.value = "";
    launcher.showModal();
    suggest();
    command.focus();
  }
  by("nav-search").onclick = launch;
  by("nav-cancel").onclick = () => launcher.close();
  command.oninput = suggest;
  command.onkeydown = e => {
    if (e.isComposing || !["Enter","ArrowUp","ArrowDown","Escape"].includes(e.key)) return;
    e.preventDefault();
    if (e.key === "Escape") launcher.close();
    else if (e.key === "Enter") runChoice(active);
    else highlight(active+(e.key === "ArrowUp" ? -1 : 1));
  };
  results.onclick = e => {
    const row = e.target.closest("[data-index]");
    if (row) runChoice(Number(row.dataset.index));
  };
  function clearSearch() {
    command.value = "";
    choices = [];
    results.replaceChildren();
    command.removeAttribute("aria-activedescendant");
  }
  launcher.onclose = () => { if (!launcher.open) clearSearch(); };
  document.addEventListener("keydown",e => {
    if (!data || e.defaultPrevented || e.isComposing || e.altKey || e.repeat || document.querySelector("dialog[open]")) return;
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      launch();
    }
  });

  let connection=0;
  function refresh({state,role}) {
    const changed = data!==state || role!==identity;
    data = state;
    identity = role;
    root.classList.toggle("nav-active",!!data);
    panel.hidden = toggle.hidden = !data;
    if (!data) {
      connected = false;
      taskOrigin = null;
      current = "tasks";
      changing=true;
      try {pages.reset();} finally {changing=false;}
      document.title="ForgePilot";
      shown=returnTo="tasks";
      delete root.dataset.route;
      if (drawer.open) drawer.close();
      if (launcher.open) launcher.close();
      clearSearch();
      for (const button of panel.querySelectorAll("[data-nav]")) {
        button.hidden = true;
        button.removeAttribute("aria-current");
      }
      destination = revealed = undefined;
      renderGroups();
      for (const counter of panel.querySelectorAll("small")) {
        counter.textContent = "";
        counter.parentElement.ariaLabel = counter.parentElement.title;
      }
      return;
    }
    const counts = {};
    for (const task of data.tasks) {
      if (!task.archived) counts[task.status] = (counts[task.status] || 0) + 1;
    }
    for (const button of panel.querySelectorAll("[data-nav]")) {
      const item = items.get(button.dataset.nav);
      button.hidden = !permitted(item);
      button.disabled = !ready(item);
      if (item.count) {
        const count = counts[item.count] || 0, label = button.querySelector("small");
        label.textContent = count;
        label.hidden = !count;
        button.ariaLabel = item.title + (count ? " " + count : "");
      }
    }
    renderGroups();
    if (changed && launcher.open) {
      const choice = choices[active];
      suggest();
      const index = choices.findIndex(item=>item===choice || item.task && item.task===choice?.task);
      if (index>=0) highlight(index);
    }
    if (connected && !permitted(resolveView(shown))) {
      // A revoked session must not retain an editor or wait for a discard
      // confirmation before removing the privileged view.
      changing=true;
      try {pages.reset();} finally {changing=false;}
      route(current,false);
    }
    if (!connected) {
      connected = true;
      mark(current);
      if (!location.hash) route(current,false);
      // The first dashboard render may already have accepted Ctrl+K or
      // opened the drawer. Do not let deferred routing dismiss user input.
      const initialHash = location.hash, epoch = ++connection;
      function resume() {
        if (!connected || epoch!==connection || initialHash!==location.hash) return;
        const active=document.querySelector("dialog[open]");
        if (active) active.addEventListener("close",()=>requestAnimationFrame(resume),{once:true});
        else followHash();
      }
      requestAnimationFrame(resume);
    }
  }
  window.ForgeNavigation = {refresh,setting,backToTasks,pendingSetting:()=>opening?.settings ? opening.id : "",
    pendingGoal:()=>opening?.id==="goals"?goalUsagePath.exec(shown)?.[1]:undefined,
    open:(id,param)=>go(resolveView(id),param)};
  window.addEventListener("forgepilot:logout",() => refresh({}));
  if (typeof state !== "undefined" && state) refresh({state,role: accessRole});
})();
