"use strict";
(() => {
  const statuses={invited:"待激活",active:"已激活",disabled:"已停用"};
  const node=(tag,text,cls)=>{
    const el=document.createElement(tag);
    if (cls) el.className=cls;
    if (text!=null) el.textContent=text;
    return el;
  };
  const validName=/^[a-z][a-z0-9._-]{2,39}$/;
  const signature=user=>JSON.stringify([user.id,user.revision,user.username,user.name,user.role,user.scope,user.status,
    user.updated_at,[...(user.repositories || [])].sort()]);

  function mount(root,{roles,help,format,setBusy}) {
    root.innerHTML=`
      <p class="muted">管理员手动交付一次性邀请码。激活后，用户可通过用户名和密码登录。</p>
      <p id="user-message" role="status" hidden></p>
      <p id="user-unmanaged" class="banner" hidden>服务器未配置看板管理令牌，无法开通本地账户。</p>
      <div id="user-issued" hidden>
        <h3 id="user-invite-name"></h3>
        <label>一次性邀请码<input id="user-invite-code" readonly autocomplete="off" spellcheck="false"></label>
        <p id="user-invite-until"></p>
        <div class="access-inline">
          <button class="btn" id="user-select-code" type="button">选中邀请码</button>
          <button type="button" class="plain" id="user-dismiss">已保存，清除明文</button>
        </div>
      </div>
      <form id="user-form" autocomplete="off" method="post" hidden>
        <h3 id="user-form-title"></h3>
        <div class="ua-pair">
          <label>用户名<input id="user-username" required maxlength="40" autocapitalize="none" spellcheck="false" placeholder="如 release.qa" aria-describedby="user-username-help"></label>
          <label>显示名称<input id="user-name" required placeholder="1 至 48 个字符"></label>
        </div>
        <p id="user-username-help" class="muted">3 至 40 位，以小写字母开头，可用小写字母、数字、点、下划线和连字符。创建后不可更改。</p>
        <div class="ua-pair">
          <label>角色<select id="user-role" aria-describedby="user-hint">
            <option value="viewer">只读</option><option value="operator">操作员</option><option value="approver">审批员</option>
          </select></label>
          <label>仓库范围<select id="user-scope" aria-describedby="user-hint">
            <option value="selected">指定仓库</option><option value="all">全部仓库，含将来新增</option>
          </select></label>
        </div>
        <fieldset id="user-grants"><legend>选择仓库</legend><div id="user-repos"></div></fieldset>
        <p class="muted" id="user-hint"></p>
        <p class="banner" id="user-impact" hidden></p>
        <div class="access-inline">
          <button class="btn primary" id="user-save" type="submit">创建并生成邀请码</button>
          <button class="plain" id="user-cancel" type="button">取消</button>
        </div>
      </form>
      <div class="banner" id="user-confirmation" hidden>
        <p id="user-confirm-copy"></p>
        <div class="access-inline">
          <button type="button" class="btn danger" id="user-confirm"></button>
          <button type="button" class="plain" id="user-cancel-action">取消</button>
        </div>
      </div>
      <div class="ua-tools">
        <label>查找账户<input type="search" id="user-search" placeholder="用户名或显示名称" autocomplete="off"></label>
        <button class="btn primary" type="button" id="user-add" hidden>邀请用户</button>
      </div>
      <span class="muted" id="user-count"></span>
      <ul class="access-rows" id="user-list"></ul>
      <div class="access-bar" id="user-pages" hidden>
        <span id="user-page" class="muted"></span>
        <div class="access-inline">
          <button type="button" class="plain" id="user-prev">上一页</button>
          <button type="button" class="plain" id="user-next">下一页</button>
        </div>
      </div>`;
    const el=id=>root.querySelector("#user-"+id);
    const dialog=root.closest(".workspace-page"),form=el("form"),code=el("invite-code"),size=10;
    let data,target,action="",page=1,busy=false,epoch=0,request;
    const valid=id=>id===epoch && dialog.open && !root.hidden && window.pilotIsAdmin();
    const active=()=>!form.hidden || !el("confirmation").hidden || !!code.value;
    const note=(text="",bad=false)=>{
      const box=el("message");
      box.textContent=text;
      box.hidden=!text;
      box.classList.toggle("ua-error",bad);
      if (bad) box.scrollIntoView({block:"nearest"});
    };
    function clearAction() {
      action="";
      target=undefined;
      form.hidden=el("confirmation").hidden=el("issued").hidden=true;
      code.value="";
      form.reset();
      el("repos").replaceChildren();
      for (const id of ["confirm-copy","invite-name","invite-until","impact"]) el(id).textContent="";
    }
    function clearList() {
      data=undefined;
      page=1;
      el("list").replaceChildren();
      el("page").textContent=el("count").textContent="";
      el("unmanaged").hidden=el("add").hidden=el("pages").hidden=true;
    }
    function reset() {
      epoch++;
      request?.abort();
      request=undefined;
      busy=false;
      setBusy(false);
      root.setAttribute("aria-busy","false");
      clearAction();
      clearList();
      el("search").value="";
      note();
    }
    function canLeave() {
      if (busy) return false;
      if (code.value) return confirm("离开后无法再次查看该邀请码。确认已妥善交付或保存？");
      return form.hidden || confirm("放弃未提交的账户编辑？");
    }
    function hasDraft() {
      return !!code.value || !form.hidden || (busy && !!action);
    }
    function disable(value) {
      busy=value;
      setBusy(value);
      root.setAttribute("aria-busy",String(value));
      for (const c of root.querySelectorAll("button,input:not([readonly]),select")) c.disabled=value;
      if (!value) draw();
    }
    function row(item) {
      const li=node("li"),info=node("div"),state=node("div"),buttons=node("div",null,"ua-actions");
      li.dataset.userId=item.id;
      info.append(node("strong",item.name),node("code",item.username));
      if (item.scope==="selected") {
        const repos=item.repositories || [];
        const scope=node("small",repos.join("、") || "无可用仓库");
        if (repos.length>3) {
          const more=node("details");
          more.append(node("summary",repos.length+" 个指定仓库"),scope);
          info.append(more);
        } else info.append(scope);
      } else info.append(node("small","全部仓库，含将来新增"));
      const badge=node("span",statuses[item.status],"ua-status");
      badge.dataset.userStatus=item.status;
      const status=node("span");
      status.append(badge," · "+roles[item.role]);
      state.append(status);
      if (item.status==="active") state.append(node("small",item.sessions+" 个有效会话"));
      else if (item.status==="invited") {
        const expires=Date.parse(item.invite_expires_at);
        state.append(node("small",expires>Date.now() ? "邀请码到期 "+format(expires) : "邀请码已过期"));
      }
      function operation(key,title,danger=false) {
        const b=node("button",title,danger?"plain access-danger":"plain");
        b.type="button";
        b.setAttribute("data-user-"+key,item.id);
        b.setAttribute("aria-label",title+" "+item.username);
        b.disabled=busy || active();
        b.onclick=()=>begin(key,item);
        buttons.append(b);
      }
      if (data.managed) {
        if (item.status==="active") operation("edit","编辑");
        operation("reset","重新邀请");
        if (item.status!=="disabled") operation("disable","停用",true);
      }
      li.append(info,state,buttons);
      return li;
    }
    function draw() {
      el("add").hidden=!data?.managed;
      el("add").disabled=busy || active();
      el("unmanaged").hidden=!data || data.managed;
      if (!data) return;
      const query=el("search").value.trim().toLowerCase();
      const list=data.users.filter(u=>!query || [u.username,u.name].some(s=>s.toLowerCase().includes(query)));
      const pages=Math.max(1,Math.ceil(list.length/size));
      page=Math.min(pages,Math.max(1,page));
      el("count").textContent=query?"匹配 "+list.length+" 个账户":"共 "+data.users.length+" 个账户";
      el("pages").hidden=pages===1;
      el("page").textContent="第 "+page+" / "+pages+" 页";
      el("prev").disabled=busy || page===1;
      el("next").disabled=busy || page===pages;
      el("list").replaceChildren(...list.slice((page-1)*size,page*size).map(row));
      if (!list.length) el("list").append(node("li",query?"未找到匹配的账户":"尚未邀请用户","muted"));
    }
    function drawScope() {
      const selected=el("scope").value==="selected";
      el("grants").hidden=!selected;
      el("hint").textContent=help[el("role").value]+(selected?
        " 仅限指定仓库，不能暂停全局调度。共享额度和执行器总量仍可见。":" 将授权全部现有仓库与未来新增的仓库。");
    }
    function begin(kind,user) {
      if (busy || active() || !data?.managed) return;
      if (kind==="edit" && user.status!=="active" || kind==="disable" && user.status==="disabled") return;
      action=kind;
      target=user;
      note();
      if (kind==="disable" || kind==="reset") {
        const stop=kind==="disable";
        el("confirm-copy").textContent="对 "+user.username+" "+(stop ?
          "执行停用？所有会话、密码和邀请码都会失效。如需恢复，请重新邀请。" :
          "重新签发邀请码？旧密码、会话和旧邀请码都会失效。用户需重新激活才能登录。");
        el("confirm").textContent=stop?"确认停用":"确认重新邀请";
        el("confirmation").hidden=false;
        el("cancel-action").focus();
      } else {
        const edit=kind==="edit";
        form.hidden=false;
        el("form-title").textContent=edit?"编辑账户":"邀请本地用户";
        el("username").value=user?.username || "";
        el("username").readOnly=edit;
        el("name").value=user?.name || "";
        el("role").value=user?.role || "viewer";
        el("scope").value=user?.scope==="all"?"all":"selected";
        const checked=new Set(user?.repositories || []);
        const choices=(data.repositories || []).map(repo=>{
          const label=node("label"),box=node("input");
          box.type="checkbox";
          box.value=repo;
          box.checked=checked.has(repo);
          checked.delete(repo);
          label.append(box,repo);
          return label;
        });
        el("repos").replaceChildren(...(choices.length ? choices : ["暂无启用的仓库。"]));
        el("impact").hidden=!edit;
        el("impact").textContent="更改显示名称、角色或仓库范围后，该用户的全部会话将失效。"+
          (checked.size?" 当前有 "+checked.size+" 个已停用或移除的仓库，保存指定范围时将移除这些授权。":"");
        el("save").textContent=edit?"保存更改":"创建并生成邀请码";
        drawScope();
        el(edit?"name":"username").focus();
      }
      draw();
    }
    function cancel() {
      clearAction();
      note();
      draw();
      el("add").focus();
    }
    async function listUsers(signal) {
      const result=await window.pilotAPI("users",undefined,AbortSignal.any([signal,AbortSignal.timeout(15000)]));
      if (!result || !Array.isArray(result.users) || typeof result.managed!=="boolean" ||
          result.users.some(u=>!u?.id || typeof u.revision!=="string" || !u.revision ||
            !["selected","all"].includes(u.scope) ||
            !Object.hasOwn(statuses,u.status) || !["viewer","operator","approver"].includes(u.role)))
        throw new Error("账户列表响应不完整，请刷新重试。");
      return result;
    }
    async function refresh() {
      if (!canLeave()) return;
      clearAction();
      const id=++epoch;
      request=new AbortController();
      const {signal}=request;
      disable(true);
      note("正在读取账户…");
      try {
        const latest=await listUsers(signal);
        if (!valid(id)) return;
        data=latest;
        note();
      } catch (err) {
        if (valid(id)) {clearList();note(err.message,true);}
      } finally {
        if (valid(id)) {request=undefined;disable(false);}
      }
    }
    function issue(reply) {
      if (!reply?.invite_code || !reply.user?.username) throw new Error("未能读取邀请码，请刷新并重新邀请。");
      el("invite-name").textContent="登录用户名 · "+reply.user.username;
      el("invite-until").textContent="请通过安全渠道手动交付用户名和邀请码。仅显示一次，"+
        (reply.user.invite_expires_at ? "有效至 "+format(reply.user.invite_expires_at)+"（本地时间）。":"24 小时内有效。");
      code.value=reply.invite_code;
      el("issued").hidden=false;
      code.focus();
      code.select();
    }
    async function save(body) {
      if (busy || !action || !data?.managed) return;
      const id=++epoch, op=action, item=target;
      request=new AbortController();
      const {signal}=request;
      let posted=false, accepted=false;
      disable(true);
      note("正在核对账户…");
      try {
        if (item) {
          // Catch visible changes early. The server checks the original
          // revision atomically even if another tab writes after this read.
          const latest=await listUsers(signal);
          if (!valid(id)) return;
          data=latest;
          const now=latest.users.find(v=>v.id===item.id);
          if (!latest.managed || !now || signature(now)!==signature(item) ||
              body.repositories?.some(repo=>!latest.repositories?.includes(repo))) {
            clearAction();
            note("账户或仓库已变化。已刷新列表，请重新核对后操作。",true);
            return;
          }
          body.revision=item.revision;
        }
        const path=item ? "users/"+encodeURIComponent(item.id)+"/"+(op==="edit"?"update":op) : "users";
        posted=true;
        const reply=await window.pilotAPI(path,body,AbortSignal.any([signal,AbortSignal.timeout(30000)]));
        if (!valid(id)) return;
        accepted=true;
        clearAction();
        if (op==="new" || op==="reset") issue(reply);
        const latest=await listUsers(signal);
        if (!valid(id)) return;
        data=latest;
        if (op==="new") {page=1;el("search").value="";}
        note(op==="disable"?"账户已停用。":op==="edit"?"账户设置已保存。":"已生成一次性邀请码。");
      } catch (err) {
        if (!valid(id)) return;
        if (accepted) {
          clearList();
          note("操作已保存，但无法完整读取结果。"+(code.value?"请先保存邀请码，再刷新列表。":"请刷新列表核对，必要时重新邀请。"),true);
        } else if (posted && item && err.status===409) {
          clearAction();
          clearList();
          note(err.message+"。请刷新账户列表，核对最新信息后重新操作。",true);
        } else if (posted && !err.status) {
          clearAction();
          clearList();
          note("未能确认保存结果，请刷新账户列表。若已创建但未收到邀请码，请重新邀请。",true);
        } else note(err.status ? err.message : "无法核对最新账户，请稍后刷新。",true);
      } finally {
        if (valid(id)) {request=undefined;disable(false);}
      }
    }
    form.onsubmit=event=>{
      event.preventDefault();
      if (busy || form.hidden) return;
      const input={username:el("username").value.trim(),name:el("name").value.trim(),role:el("role").value};
      if (!validName.test(input.username) || ["root","admin"].includes(input.username))
        return note("请检查用户名格式，不能使用 root 或 admin。",true);
      if (!input.name || Array.from(input.name).length>48 || /[\p{Cc}\p{Cs}]/u.test(input.name))
        return note("显示名称须为 1 至 48 个字符的单行文本。",true);
      input.scope=el("scope").value;
      if (input.scope==="selected") {
        input.repositories=[...el("repos").querySelectorAll("input:checked")].map(el=>el.value);
        if (!input.repositories.length || input.repositories.length>256) return note("请选择 1 至 256 个仓库。",true);
      } else if (input.scope!=="all") return note("请选择有效的仓库范围。",true);
      save(input);
    };
    el("scope").onchange=el("role").onchange=drawScope;
    el("add").onclick=()=>begin("new");
    el("cancel").onclick=el("cancel-action").onclick=el("dismiss").onclick=cancel;
    el("confirm").onclick=()=>save({});
    el("select-code").onclick=()=>{code.focus();code.select();};
    el("search").oninput=()=>{page=1;draw();};
    el("prev").onclick=()=>{page--;draw();};
    el("next").onclick=()=>{page++;draw();};
    return {refresh,canLeave,hasDraft,reset};
  }
  window.ForgeUsers={mount};
})();
