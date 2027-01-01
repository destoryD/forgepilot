"use strict";
(() => {
  const byId = id => document.getElementById(id);
  const roles = {admin:"管理员", operator:"操作员", approver:"审批员", viewer:"只读"};
  const help = {
    viewer:"可查看授权仓库的任务、补丁和目标。不能提交或审批。",
    operator:"可管理任务与目标、调度、扫描和同步，读取知识库。不能审批或更改设置。",
    approver:"可查看任务和目标，批准或退回补丁。不能创建任务或更改设置。"
  };
  const actions = {
    "restore.confirm":"确认实仓还原记录",
    "pr.identity":"核对旧 PR 数字身份",
    "publication.overlap":"核对文件重叠并批准发布",
    "token.create":"创建令牌", "token.revoke":"撤销令牌", tasks:"创建任务", batch:"批量操作",
    "account.invite":"邀请用户","account.update":"修改用户","account.reset":"重新邀请","account.disable":"停用账户",
    "account.activate":"激活账户","account.login":"账户登录","account.logout":"退出会话",
    "account.logout_all":"退出全部会话","account.password":"修改密码",
    "tasks.bulk":"批量创建任务",
    "goals.pause":"暂停目标步骤", "goals.resume":"恢复目标步骤排队", "goals.prioritize":"优先执行目标步骤",
    "tasks.review-retry":"提交单次重审",
    "tasks.cancel":"取消任务", "tasks.retry":"重新执行", "tasks.prioritize":"调整优先级",
    "tasks.pause":"暂停单项", "tasks.resume":"恢复排队", "tasks.labels":"编辑任务标签",
    "tasks.archive":"归档任务", "tasks.restore":"恢复任务", decide:"处理审批", settings:"更改设置",
    scan:"扫描仓库", "scan.preview":"预览候选任务", "scan.selected":"候选任务选择入队", sync:"同步 PR", pause:"切换调度状态", goals:"创建目标", knowledge:"更新知识库"
  };
  const stamp = new Intl.DateTimeFormat("zh-CN",{year:"numeric", month:"2-digit", day:"2-digit", hour:"2-digit", minute:"2-digit", hourCycle:"h23"});
  const format = value => stamp.format(new Date(value));
  const dialog = document.createElement("section");
  dialog.id = "access";
  dialog.setAttribute("aria-labelledby","access-title");
  dialog.innerHTML = `
    <header class="dialog-title">
      <h2 id="access-title">访问权限</h2>
      <button type="button" class="plain square" id="access-close" aria-label="关闭访问权限">×</button>
    </header>
    <div class="body">
      <div class="access-bar">
        <div class="access-switch">
          <button id="access-tokens-tab" type="button" aria-pressed="true">访问令牌</button>
          <button id="access-users-tab" type="button" aria-pressed="false">本地账户</button>
          <button id="access-audit-tab" type="button" aria-pressed="false">操作审计</button>
        </div>
        <button class="plain" type="button" id="access-refresh">刷新</button>
      </div>
      <p id="access-message" role="status" hidden></p>
      <section id="access-tokens">
        <form id="access-form" autocomplete="off" hidden>
          <label>令牌名称<input id="access-name" placeholder="例如　发布值班组" required maxlength="48" autocomplete="off"></label>
          <label>访问角色<select id="access-role" aria-describedby="access-hint">
            <option value="viewer">只读</option><option value="operator">操作员</option><option value="approver">审批员</option>
          </select></label>
          <label>有效天数<input type="number" id="access-days" min="1" max="365" required value="30"></label>
          <label class="access-scope">仓库范围<select id="access-scope">
            <option value="selected">指定仓库</option><option value="all">全部仓库，含将来新增</option>
          </select></label>
          <fieldset id="access-grants">
            <legend>选择仓库</legend>
            <div id="access-repos"></div>
          </fieldset>
          <button class="btn primary" type="submit" id="access-mint">创建令牌</button>
          <p class="muted" id="access-hint"></p>
        </form>
        <p class="banner" id="access-unmanaged" hidden>本地免登录模式。请在服务器配置 FORGEPILOT_TOKEN 并重启，再分配访问权限。</p>
        <div id="access-issued" hidden>
          <label>完整令牌仅显示一次，请妥善保存
            <input id="access-token" readonly autocomplete="off" spellcheck="false">
          </label>
          <div class="access-inline">
            <button class="btn" id="access-copy" type="button">复制令牌</button>
            <button class="plain" id="access-dismiss" type="button">已保存，清除明文</button>
          </div>
        </div>
        <div class="access-bar">
          <h3>已签发的令牌</h3><span id="access-count" class="muted"></span>
        </div>
        <div id="access-confirmation" class="banner" hidden>
          <p id="access-confirm-copy"></p>
          <div class="access-inline">
            <button class="btn danger" id="access-confirm" type="button">确认撤销</button>
            <button class="plain" id="access-cancel" type="button">取消</button>
          </div>
        </div>
        <ul class="access-rows" id="access-list"></ul>
      </section>
      <section id="access-users" hidden aria-label="本地账户"></section>
      <section id="access-history" hidden>
        <p class="muted">保留最近 500 条记录。令牌和账户操作记录保存结果，其他记录仅表示写入请求通过授权。时间按本地时区显示。</p>
        <ul class="access-rows" id="access-audit"></ul>
      </section>
      <div class="access-bar" id="access-pages" hidden>
        <span class="muted" id="access-page"></span>
        <div class="access-inline">
          <button class="plain" id="access-prev" type="button">上一页</button>
          <button class="plain" id="access-next" type="button">下一页</button>
        </div>
      </div>
    </div>`;
  window.ForgePages.register(dialog);
  let data, pending, page = 1, history = false, userView=false, busy = false, epoch = 0;
  let requestController, resumeTab, writing=false;
  const users=window.ForgeUsers.mount(byId("access-users"),{roles,help,format,
    setBusy:value=>{
      for (const button of dialog.querySelectorAll(".access-switch button,#access-refresh")) button.disabled=value;
    }
  });
  const count = 10;
  const form = byId("access-form"), issued = byId("access-token");
  function message(text, error = false) {
    const box = byId("access-message");
    box.textContent = text;
    box.hidden = !text;
    box.classList.toggle("bad",error);
  }
  function clearKey() {
    issued.value = "";
    byId("access-issued").hidden = true;
    byId("access-mint").disabled = busy;
  }
  function cancel() {
    pending = undefined;
    byId("access-confirmation").hidden = true;
    byId("access-confirm-copy").textContent = "";
  }
  function wipe() {
    epoch++;
    requestController?.abort();
    requestController=resumeTab=undefined;
    writing=false;
    users.reset();
    userView=false;
    busy = history = false;
    page = 1;
    data = undefined;
    clearKey();
    cancel();
    form.reset();
    byId("access-repos").replaceChildren();
    form.hidden = byId("access-unmanaged").hidden = byId("access-pages").hidden = true;
    byId("access-list").replaceChildren();
    byId("access-audit").replaceChildren();
    byId("access-count").textContent = "";
    message("");
  }
  function disabled(value) {
    busy = value;
    for(const el of dialog.querySelectorAll("button:not(#access-close), #access-form :is(input, select)")) {
      if (!el.closest("#access-users")) el.disabled = value;
    }
    if(!busy) {
      byId("access-mint").disabled = !!issued.value;
      byId("access-prev").disabled = page <= 1;
      byId("access-next").disabled = !data || page * count >= (history ? data.audit : data.tokens).length;
    }
  }
  function element(tag,text,className) {
    const node = document.createElement(tag);
    node.textContent = text;
    if(className) node.className = className;
    return node;
  }
  function tokenRow(item) {
    const row = element("li","");
    const expired = Date.parse(item.expires_at) <= Date.now();
    const main = element("div","");
    main.append(element("strong",item.name),element("code",item.id));
    main.append(element("small",item.scope==="selected" ? (item.repositories || []).join("、") : "全部仓库，含将来新增"));
    const info = element("div","");
    info.append(element("span",roles[item.role]),element("small",item.revoked_at ? "已撤销 · "+format(item.revoked_at) : (expired ? "已过期 · " : "到期 · ")+format(item.expires_at)));
    row.append(main,info);
    if(!expired && !item.revoked_at) {
      const button = element("button","撤销","plain access-danger");
      button.type = "button";
      button.dataset.revoke = item.id;
      button.setAttribute("aria-label","撤销 "+item.name);
      button.onclick = () => {
        pending = item.id;
        byId("access-confirm-copy").textContent = "撤销「"+item.name+"」后，该令牌的后续请求将被拒绝。";
        byId("access-confirmation").hidden = false;
        byId("access-cancel").focus();
      };
      row.append(button);
    }
    return row;
  }
  function auditRow(event) {
    const row = element("li","");
    const actor = element("div","");
    actor.append(element("strong",event.name+" · "+roles[event.role]),element("code",event.actor_id));
    const action = element("div","");
    action.append(element("span",actions[event.action] || event.action));
    if(event.target_id) action.append(element("code",event.target_id));
    row.append(actor,action,element("small",format(event.at)));
    return row;
  }
  function drawScope() {
    const selected = byId("access-scope").value === "selected";
    byId("access-grants").hidden = !selected;
    byId("access-hint").textContent = help[byId("access-role").value] + (selected
      ? " 指定仓库的令牌不能暂停全局调度或读取全局监控指标。共享额度和执行器总量仍可见。"
      : " 授权所有现有和未来的仓库。");
  }
  function drawRepos() {
    const list=byId("access-repos");
    const checked=new Set([...list.querySelectorAll("input:checked")].map(el=>el.value));
    list.replaceChildren();
    for (const repo of data.repositories || []) {
      const box=element("input","");
      box.type="checkbox";
      box.value=repo;
      box.checked=checked.has(repo);
      const label=element("label","");
      label.append(box,document.createTextNode(repo));
      list.append(label);
    }
    if (!list.childElementCount) list.append(element("span","暂无启用的仓库，请先配置仓库。","muted"));
  }
  function draw() {
    byId("access-tokens-tab").setAttribute("aria-pressed",String(!history && !userView));
    byId("access-users-tab").setAttribute("aria-pressed",String(userView));
    byId("access-audit-tab").setAttribute("aria-pressed",String(history));
    byId("access-tokens").hidden = history || userView;
    byId("access-users").hidden = !userView;
    byId("access-history").hidden = !history;
    if (userView) {
      byId("access-pages").hidden=true;
      return;
    }
    drawScope();
    if(!data) return;
    form.hidden = !data.managed;
    byId("access-unmanaged").hidden = data.managed;
    const active = data.tokens.filter(x=>!x.revoked_at && Date.parse(x.expires_at)>Date.now()).length;
    byId("access-count").textContent = active+" 个有效 · 共 "+data.tokens.length+" 个";
    const list = byId(history ? "access-audit" : "access-list");
    const items = history ? data.audit : data.tokens;
    const pages = Math.max(1, Math.ceil(items.length/count));
    page = Math.max(1, Math.min(page,pages));
    list.replaceChildren(...items.slice((page-1)*count,page*count).map(history ? auditRow : tokenRow));
    if(!items.length) list.append(element("li",history ? "暂无授权写入记录" : "尚未签发访问令牌","muted"));
    byId("access-pages").hidden = pages === 1;
    byId("access-page").textContent = "第 "+page+" / "+pages+" 页";
    disabled(busy);
  }
  async function refresh(change) {
    if(busy || resumeTab || !dialog.open || !window.pilotIsAdmin()) return;
    const request = ++epoch;
    requestController=new AbortController();
    const {signal}=requestController;
    writing=!!change;
    message(change ? "正在保存…" : "正在读取权限…");
    disabled(true);
    try {
      if(change) await change(signal);
      if(request!==epoch) return;
      const received = await window.pilotAPI("/api/access",undefined,signal);
      if(request!==epoch) return;
      data = received;
      drawRepos();
      message(change?"已更新访问权限":"");
      draw();
    } catch(err) {
      if(request===epoch) message(err.message,true);
    } finally {
      if(request===epoch) {
        requestController=undefined;
        writing=false;
        disabled(false);
      }
    }
  }
  function switchView(next,accounts=false) {
    if (busy || next===history && accounts===userView) return;
    if(issued.value) {
      message("请先保存令牌并清除明文。",true);
      issued.focus();
      return;
    }
    if (userView && !users.canLeave()) return;
    const returnFromUsers=userView;
    if (returnFromUsers) users.reset();
    cancel();
    message("");
    history = next;
    userView=accounts;
    page = 1;
    draw();
    if (userView) users.refresh();
    else if (returnFromUsers) refresh();
  }
  byId("access-role").onchange = byId("access-scope").onchange = drawScope;
  byId("access-tokens-tab").onclick = () => switchView(false);
  byId("access-users-tab").onclick = () => switchView(false,true);
  byId("access-audit-tab").onclick = () => switchView(true);
  byId("access-prev").onclick = () => {cancel(); page--; draw()};
  byId("access-next").onclick = () => {cancel(); page++; draw()};
  byId("access-refresh").onclick = () => {cancel(); if (userView) users.refresh(); else refresh();};
  byId("access-dismiss").onclick = () => {clearKey(); message(""); byId("access-name").focus()};
  byId("access-copy").onclick = async () => {
    const request=epoch;
    try {
      await navigator.clipboard.writeText(issued.value);
      if(dialog.open && request===epoch && issued.value) message("已复制。保存后请清除明文。");
    } catch {
      if(dialog.open && request===epoch && issued.value) {issued.focus(); issued.select(); message("浏览器不允许直接复制，已选中令牌，请手动复制。",true)}
    }
  };
  byId("access-cancel").onclick = cancel;
  byId("access-confirm").onclick = () => {
    const id = pending;
    if(!id) return;
    refresh(async signal => {
      const request = epoch;
      await window.pilotAPI("/api/access/tokens/"+encodeURIComponent(id)+"/revoke",{},signal);
      if(request!==epoch) return;
      cancel();
      if(issued.value.startsWith("fp1_"+id+"_")) clearKey();
    });
  };
  form.onsubmit = event => {
    event.preventDefault();
    if(!data?.managed || issued.value || busy) return;
    const input = {name:byId("access-name").value.trim(),role:byId("access-role").value,days:byId("access-days").valueAsNumber};
    if(!input.name) {message("请填写访问令牌的名称。",true); return}
    if (byId("access-scope").value === "selected") {
      input.repositories=[...byId("access-repos").querySelectorAll("input:checked")].map(el=>el.value);
      if(!input.repositories.length || input.repositories.length>256) {
        message("请选择 1–256 个仓库。", true);
        byId("access-repos").querySelector("input")?.focus();
        return;
      }
    }
    cancel();
    refresh(async signal => {
      const request = epoch;
      const created = await window.pilotAPI("/api/access/tokens",input,signal);
      if(!dialog.open || request!==epoch) return;
      page = 1;
      form.reset();
      issued.value = created.token;
      byId("access-issued").hidden = false;
      issued.focus();
      issued.select();
    });
  };
  function tokenDraft() {
    if (!data?.managed) return false;
    return [...form.querySelectorAll("input,select")].some(field=>{
      if (field.tagName==="SELECT") return field.selectedIndex!==0;
      if (field.type==="checkbox") return field.checked!==field.defaultChecked;
      return field.value!==field.defaultValue || field.validity.badInput;
    });
  }
  function close(event) {
    if(busy || userView && !users.canLeave() ||
        (issued.value && !window.confirm("关闭后将无法再次查看完整令牌，确定关闭吗？")) ||
        (tokenDraft() && !window.confirm("访问令牌尚未创建，放弃已填写的授权设置？"))) {
      event.preventDefault();
      return;
    }
    users.reset();
    clearKey();
    dialog.close();
  }
  dialog.oncancel = close;
  dialog.onclose = () => {if (!dialog.open) wipe();};
  byId("access-close").onclick = close;
  byId("access-open").addEventListener("click",() => {
    wipe();
    draw();
    window.ForgePages.open(dialog);
    refresh();
  });
  window.addEventListener("forgepilot:logout",() => {wipe(); dialog.close()});
  window.addEventListener("beforeunload",event=>{
    if (!dialog.open || !(issued.value || writing || users.hasDraft() || tokenDraft())) return;
    event.preventDefault();
    event.returnValue=true;
  });
  // A discarded page may remain in the browser's back/forward cache.
  // Retain the tab name only. In-flight writes must never be replayed.
  window.addEventListener("pagehide",event=>{
    if (!dialog.open) return;
    const tab=userView ? "users" : history ? "audit" : "tokens";
    wipe();
    if (event.persisted) resumeTab=tab;
  });
  window.addEventListener("pageshow",event=>{
    if (!event.persisted || !resumeTab || !dialog.open || !window.pilotIsAdmin()) return;
    // A later document in this tab may have logged out or switched identity.
    // Let normal startup reauthenticate instead of using the old in-memory key.
    try {
      if ((sessionStorage.getItem(tokenKey) || "")!==token) return location.reload();
    } catch { /* Storage blocked: the server still authenticates the read. */ }
    userView=resumeTab==="users";
    history=resumeTab==="audit";
    resumeTab=undefined;
    draw();
    if (userView) users.refresh();
    else refresh();
  });
})();
