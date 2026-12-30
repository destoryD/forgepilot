"use strict";
(() => {
  const descriptions = new Map([
    ["awaiting_approval",["待审批","检查已通过，等待人工审批。","tasks"]],
    ["failed",["任务失败","当前处于失败状态的任务。","tasks"]],
    ["pr_open",["PR 已发布","已创建或更新草稿 PR。","pr"]],
    ["merged",["PR 已合并","看板已同步到合并状态。","pr"]],
    ["paused",["调度已暂停","新的任务将等到恢复调度后执行。","pause"]],
    ["storage_fault",["存储故障","状态写入失败。请检查服务器数据卷。","cpu"]],
    ["budget",["预算提醒","今日花费与预留合计达到预算的 80% 或 100%。","wallet"]]
  ]);
  const bell = '<svg class="icon" aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M5 10a7 7 0 0 1 14 0v3l2 4H3l2-4ZM10 20a2.5 2.5 0 0 0 4 0"/></svg>';
  const by = id => document.getElementById("inbox-"+id);
  const open = by("open");
  open.innerHTML = bell+'<span id="inbox-count" hidden></span>';
  const dialog = document.createElement("section");
  dialog.id = "inbox-dialog";
  dialog.setAttribute("aria-labelledby","inbox-title");
  dialog.innerHTML = `
    <header class="dialog-title">
      <h2 id="inbox-title">站内通知</h2><small id="inbox-summary" aria-live="polite"></small>
      <button id="inbox-refresh" class="plain square" aria-label="刷新通知偏好" title="刷新通知偏好">${icon("refresh")}</button>
      <button id="inbox-close" class="plain square" aria-label="关闭通知" autofocus>${icon("close")}</button>
    </header>
    <div class="ib-controls">
      <div role="group" aria-label="通知视图">
        <button id="inbox-all" class="plain">全部</button>
        <button id="inbox-unread" class="plain">未读</button>
        <button id="inbox-subscriptions" class="plain">订阅设置</button>
      </div>
      <button id="inbox-read-all" class="plain">全部标为已读</button>
    </div>
    <p id="inbox-warning" role="alert" hidden></p>
    <div id="inbox-body">
      <ul id="inbox-list" aria-label="当前提醒"></ul>
      <div id="inbox-empty" hidden>${bell}<h3></h3><p></p></div>
      <section id="inbox-options" hidden>
        <p>选择接收的通知。更改自动保存到当前账号，仅影响站内显示。</p>
        ${[...descriptions].map(([kind,[name,note]]) =>
          `<label><input type="checkbox" data-inbox-kind="${kind}"><span><b>${name}</b><small>${note}</small></span></label>`).join("")}
        <button id="inbox-reset" class="btn">重置订阅和已读记录</button>
      </section>
    </div>
    <footer>仅显示当前系统提醒及未归档任务的最新状态，最多 100 条。状态解除后提醒会消失。</footer>`;
  window.ForgePages.register(dialog);

  // One preference fetch per authenticated session. The state feed already
  // has the public events. Re-renders and feed pulses must never fetch or save.
  let dashboard, prefs, view = "all", generation = 0, busy = false, problem = "";
  let visible = [], unread = [];
  const datetime = new Intl.DateTimeFormat("zh-CN",{year:"numeric",month:"2-digit",day:"2-digit",hour:"2-digit",minute:"2-digit",hour12:false});

  function line(event,task,isRead) {
    const [name,hint,glyph] = descriptions.get(event.kind);
    const item = document.createElement("li");
    item.dataset.kind = event.kind;
    item.className = isRead ? "ib-seen" : "ib-new";
    item.innerHTML = `<span class="ib-icon">${icon(glyph)}</span>
      <div><div class="ib-heading"><strong></strong><small></small></div>
      <button class="plain ib-task"></button><p></p></div>
      <button class="plain ib-read">${isRead?"标为未读":"标为已读"}</button>`;
    item.querySelector("strong").textContent = event.kind==="pr_open" && dashboard.mode==="demo" ? "模拟 PR 已生成" : name;
    const stamp = item.querySelector("small");
    if (event.time) stamp.textContent = datetime.format(new Date(event.time));
    const link = item.querySelector(".ib-task"), detail = item.querySelector("p");
    link.hidden = !task;
    if (task) {
      link.dataset.inboxTask = task.id;
      link.setAttribute("aria-haspopup","dialog");
      link.textContent = task.title;
      detail.textContent = task.repo + (task.pr_number ? " · PR #"+task.pr_number : "") + " · "+task.id;
    } else if (event.kind==="budget") {
      const spent = dashboard.spent_usd, hold = dashboard.reserved_usd;
      const amount = number=>"$"+number.toLocaleString("en-US",{minimumFractionDigits:2,maximumFractionDigits:6});
      detail.textContent = "今日已用 "+amount(spent)+"，预留 "+amount(hold)+"，预算 "+amount(dashboard.budget_usd)+"。";
      stamp.textContent = dashboard.day+" UTC";
    } else detail.textContent = hint;
    const action = item.querySelector(".ib-read");
    action.dataset.inboxRead = event.id;
    action.disabled = busy || !prefs || dashboard.storage_fault;
    return item;
  }

  function draw() {
    if (!dashboard) return;
    visible = (dashboard.inbox_events || []).filter(item=>descriptions.has(item.kind) && !prefs?.muted.includes(item.kind));
    const read = new Set(prefs?.read);
    unread = visible.filter(item=>!read.has(item.id));
    const total = unread.length;
    by("count").textContent = String(total);
    by("count").hidden = !prefs || !total;
    open.title = open.ariaLabel = "站内通知" + (prefs ? "，"+total+" 条未读" : "");
    if (!dialog.open) return;
    const options = view==="subscriptions", blocked = busy || !prefs || dashboard.storage_fault;
    by("summary").textContent = prefs ? total+" 条未读" : busy ? "读取中…" : "未同步";
    by("refresh").disabled = busy;
    by("read-all").hidden = options;
    by("read-all").disabled = blocked || !total;
    by("warning").textContent = problem || (dashboard.storage_fault ? "存储不可用，暂时无法保存通知偏好。" : "");
    by("warning").hidden = !by("warning").textContent;
    for (const mode of ["all","unread","subscriptions"]) by(mode).setAttribute("aria-pressed",String(view===mode));
    by("options").hidden = !options;
    for (const checkbox of dialog.querySelectorAll("[data-inbox-kind]")) {
      checkbox.disabled = blocked;
      if (!busy) checkbox.checked = !!prefs && !prefs.muted.includes(checkbox.dataset.inboxKind);
    }
    by("reset").disabled = blocked;
    const rows = view==="unread" ? unread : visible;
    const list = by("list");
    list.hidden = options || !rows.length;
    by("empty").hidden = options || rows.length>0;
    by("empty").querySelector("h3").textContent = view==="unread" ? "暂无未读通知" : "暂无通知";
    by("empty").querySelector("p").textContent = "可在订阅设置中选择要关注的事件。";
    if (list.hidden) return;
    const tasks = new Map(dashboard.tasks.map(t=>[t.id,t]));
    const focused = document.activeElement;
    const target = focused?.dataset.inboxTask, mark = focused?.dataset.inboxRead;
    list.replaceChildren(...rows.map(item=>line(item,tasks.get(item.task_id),read.has(item.id))));
    if (target || mark) {
      const replacement = [...list.querySelectorAll("button")].find(b=>target ?
        b.dataset.inboxTask===target : b.dataset.inboxRead===mark);
      (replacement && !replacement.disabled ? replacement : by(view)).focus({preventScroll:true});
    }
  }

  async function sync(action) {
    if (!dashboard || busy || action && (!prefs || dashboard.storage_fault)) return;
    const expected = generation;
    busy = true;
    problem = "";
    draw();
    try {
      const next = await window.pilotAPI("inbox",action);
      if (generation===expected) prefs = next;
    } catch (error) {
      if (generation===expected) problem = error.message+" 请用刷新按钮重试。";
    } finally {
      if (generation===expected) {
        busy = false;
        draw();
      }
    }
  }

  function refresh(next) {
    if (!next) {
      generation++;
      dashboard = prefs = undefined;
      visible = unread = [];
      busy = false;
      problem = "";
      if (dialog.open) dialog.close();
      open.hidden = true;
      open.title = open.ariaLabel = "站内通知";
      by("count").hidden = true;
      for (const id of ["summary","warning","list","count"]) by(id).replaceChildren();
      for (const checkbox of dialog.querySelectorAll("[data-inbox-kind]")) checkbox.checked = false;
      return;
    }
    const first = !dashboard;
    if (dashboard===next) return;
    dashboard = next;
    open.hidden = false;
    if (first) sync();
    else draw();
  }

  function changeView(mode) {
    view = mode;
    draw();
    by("body").scrollTop = 0;
  }
  open.onclick = () => {
    if (!dashboard || dialog.open) return;
    window.ForgePages.open(dialog);
    changeView("all");
  };
  by("close").onclick = () => dialog.close();
  by("refresh").onclick = () => sync();
  for (const mode of ["all","unread","subscriptions"]) by(mode).onclick = () => changeView(mode);
  by("read-all").onclick = () => sync({action:"read",ids:unread.map(item=>item.id)});
  by("list").onclick = e => {
    const action = e.target.closest("button")?.dataset;
    if (!action || !dashboard) return;
    if (action.inboxTask) {
      // Details are transient. Keep the inbox page, selected tab and history
      // entry intact, even when a feed update replaces the original button.
      const id=action.inboxTask, session=generation, detail=document.getElementById("detail");
      window.openPilotTask(id);
      if (detail.open) detail.addEventListener("close",()=>{
        const focused=document.activeElement;
        if (!dialog.open || session!==generation || document.querySelector("dialog[open]") ||
            (focused && focused!==document.body && !detail.contains(focused))) return;
        const link=[...by("list").querySelectorAll("[data-inbox-task]")].find(b=>b.dataset.inboxTask===id);
        const target=link && !by("list").hidden ? link : by(view);
        target.focus({preventScroll:true});
        target.scrollIntoView({block:"nearest",inline:"nearest"});
      },{once:true});
    } else if (action.inboxRead) {
      sync({action:prefs.read.includes(action.inboxRead)?"unread":"read",ids:[action.inboxRead]});
    }
  };
  by("options").onchange = e => {
    const kind = e.target.dataset.inboxKind;
    if (kind) sync({action:e.target.checked?"unmute":"mute",kind});
  };
  by("reset").onclick = () => {
    if (confirm("恢复全部订阅，并清除当前账号的已读记录？")) sync({action:"reset"});
  };
  window.addEventListener("forgepilot:logout",()=>refresh());
  window.ForgeInbox = {refresh};
  if (typeof state!=="undefined" && state) refresh(state);
})();
