"use strict";
(() => {
  const groups = new Map([
    ["all","全部"],["tracking","跟踪中"],["attention","需关注"],["merged","已合并"],["closed","已关闭"]
  ]);
  const colors = {tracking:"pr_open",attention:"awaiting_approval",merged:"merged",closed:"closed"};
  const allowed = () => !!state && ["admin","operator","approver","viewer"].includes(accessRole);
  const positive = n => Number.isSafeInteger(n) && n>0;
  const nonnegative = n => Number.isSafeInteger(n) && n>=0;
  function url(p) {
    if (state?.mode!=="live" || !positive(p?.pr_number) || typeof p.repo!=="string" || typeof p.pr_url!=="string") return "";
    const path = "https://github.com/"+p.repo+"/pull/"+p.pr_number;
    const name = p.repo.split("/")[1];
    if (!/^[A-Za-z0-9][A-Za-z0-9-]*\/[A-Za-z0-9_.-]+$/.test(p.repo) || name==="." || name===".." ||
        /[^\x21-\x7e]/.test(p.pr_url) || p.pr_url.toLowerCase()!==path.toLowerCase()) return "";
    return path;
  }
  function reference(p, demo) {
    if (demo) return `<span class="pl-ref">${icon("pr")}模拟 PR${positive(p.pr_number)?" #"+p.pr_number:""}</span>`;
    if (!positive(p.pr_number)) return '<span class="pl-ref">编号待核对</span>';
    const path=url(p);
    if (!path) return `<span class="pl-ref">PR #${p.pr_number}</span>`;
    return `<a class="pl-ref" href="${esc(path)}" target="_blank" rel="noopener noreferrer"
      aria-label="在 GitHub 打开 ${esc(p.repo)} 的 PR #${p.pr_number}（新标签页）">#${p.pr_number} ${icon("external")}</a>`;
  }
  function row(p, demo) {
    const canOpen = /^[0-9a-f]{16}$/.test(p.id);
    const title = esc(p.title.trim() || "未命名任务");
    const origin = p.source==="issue" && positive(p.issue_number) ? "Issue #"+p.issue_number : source(p);
    const details = [];
    if (p.group==="attention") details.push(labels.get(p.status) || p.status);
    if (!demo && p.pr_identity==="legacy") details.push("身份待核对");
    if (!demo && p.pr_identity==="verified" && p.group==="tracking") details.push("身份已核对");
    if (p.archived) details.push("已归档");
    const stamp = new Date(p.updated_at);
    return `<li>
      <div class="pl-pr">${reference(p,demo)}<small>${esc(p.repo)}</small></div>
      ${canOpen?`<button class="pl-task" type="button" data-pull-task="${p.id}" aria-haspopup="dialog"
        title="查看任务 · ${title}">`:'<div class="pl-task">'}
        <strong>${title}</strong>
        <small>${esc(origin)} · <code>${esc(p.id)}</code>${canOpen?"":" · 旧编号，详情不可用"}</small>
      ${canOpen?icon("right")+"</button>":"</div>"}
      <div class="pl-state">
        <span class="status ${colors[p.group]}">${groups.get(p.group)}</span>
        ${details.length?"<small>"+esc(details.join(" · "))+"</small>":""}
      </div>
      <time datetime="${esc(p.updated_at)}">${date.format(stamp)}<small>${clock.format(stamp)}</small></time>
    </li>`;
  }
  function valid(data,group) {
    const counts = data?.counts;
    return data?.mode===state.mode && counts && [...groups.keys()].every(k=>nonnegative(counts[k])) &&
      counts.all===counts.tracking+counts.attention+counts.merged+counts.closed && data.total===counts[group] &&
      positive(data.limit) && data.limit<=100 && Array.isArray(data.pulls) &&
      data.pulls.length<=Math.min(data.limit,data.total) &&
      (!data.next_cursor || typeof data.next_cursor==="string") &&
      data.pulls.every(p=>p && typeof p.repo==="string" && p.repo && typeof p.id==="string" && p.id &&
        typeof p.title==="string" && p.status && groups.has(p.group) && p.group!=="all" && (group==="all" || group===p.group) &&
        Number.isFinite(Date.parse(p.updated_at)));
  }
  function open() {
    if (!allowed() || document.getElementById("pulls-dialog")?.open) return;
    const dialog = document.createElement("section");
    dialog.id = "pulls-dialog";
    dialog.setAttribute("aria-labelledby","pulls-title");
    dialog.innerHTML = `
      <header class="dialog-title">
        <h2 id="pulls-title">${icon("pr")}合并请求</h2>
        <button type="button" class="btn" id="pulls-refresh" title="刷新本地记录并返回第一页">${icon("refresh")}刷新</button>
        <button type="button" class="plain square" id="pulls-close" aria-label="关闭合并请求">${icon("close")}</button>
      </header>
      <div id="pulls-groups" role="group" aria-label="合并请求状态">
        ${[...groups].map(([key,title])=>`<button type="button" data-pull-group="${key}" aria-pressed="${key==="all"}">
          ${title}<span>–</span></button>`).join("")}
      </div>
      <form id="pulls-search" role="search" autocomplete="off">
        <label>仓库<select id="pulls-repo"><option value="">全部仓库</option></select></label>
        <label>归档状态<select id="pulls-archived">
          <option value="all">全部任务</option><option value="false">未归档</option><option value="true">已归档</option>
        </select></label>
        <label>关键词<input type="search" id="pulls-q" placeholder="标题或编号" spellcheck="false"></label>
        <div class="pl-buttons">
          <button class="btn primary" type="submit" id="pulls-submit">${icon("search")}搜索</button>
          <button class="plain" type="button" id="pulls-reset">重置</button>
        </div>
      </form>
      <div class="pl-info">
        <span id="pulls-hint">${state.mode==="demo"?"仅展示本地模拟记录。":"仅展示本地关联记录。刷新不会访问 GitHub。"}点击任务标题查看详情。</span>
        <span id="pulls-status" role="status"></span>
      </div>
      <div id="pulls-scroll" tabindex="0" aria-label="合并请求列表">
        <div class="pl-columns" aria-hidden="true"><span>合并请求 / 仓库</span><span>关联任务</span><span>本地状态</span><span>更新于 ↓</span></div>
        <ol id="pulls-results"></ol>
        <div id="pulls-empty" hidden>${icon("pr")}<h3></h3><p></p></div>
      </div>
      <footer>
        <span id="pulls-count"></span>
        <button type="button" class="plain square" id="pulls-prev" aria-label="上一页">${icon("left")}</button>
        <span id="pulls-page"></span>
        <button type="button" class="plain square" id="pulls-next" aria-label="下一页">${icon("right")}</button>
      </footer>`;
    window.ForgePages.register(dialog);
    const el = id=>dialog.querySelector("#pulls-"+id);
    const form=el("search"), repo=el("repo"), q=el("q"), results=el("results");
    const buttons=[...el("groups").querySelectorAll("button")];
    for (const name of [...state.repositories].sort()) repo.add(new Option(name,name));
    let group="all", trail=[""], next="", active, disposed=false;
    const current = controller=>!disposed && dialog.open && allowed() && controller===active;
    function phase(name,message) {
      const busy=name==="loading" || name==="opening";
      dialog.dataset.phase=name;
      el("status").textContent=message;
      el("scroll").setAttribute("aria-busy",String(busy));
      el("refresh").disabled=el("submit").disabled=busy;
      el("prev").disabled=name!=="ready" || trail.length===1;
      el("next").disabled=name!=="ready" || !next;
      results.inert=busy;
    }
    function clear() {
      active?.abort();
      active=undefined;
      next="";
      trail=[""];
      for (const button of buttons) button.querySelector("span").textContent="–";
      results.replaceChildren();
      el("page").textContent=el("count").textContent="";
      el("empty").hidden=true;
    }
    function render(data,message) {
      if (!valid(data,group)) throw new Error("invalid pull response");
      const offset=(trail.length-1)*data.limit, size=data.pulls.length;
      next=data.next_cursor || "";
      for (const button of buttons) button.querySelector("span").textContent=data.counts[button.dataset.pullGroup];
      results.innerHTML=data.pulls.map(p=>row(p,data.mode==="demo")).join("");
      el("empty").hidden=!!size;
      if (!size) {
        const filtered=group!=="all" || repo.value || q.value.trim() || el("archived").value!=="all";
        el("empty").querySelector("h3").textContent=filtered?"没有匹配的合并请求":"暂无关联的合并请求";
        el("empty").querySelector("p").textContent=filtered?"请调整条件或重置筛选。":"任务生成 PR 后，便可在这里跟踪进度。";
      }
      el("count").textContent=size?(offset+1)+"–"+(offset+size)+" / "+data.total+" 条":"0 条记录";
      el("page").textContent=size?trail.length+" / "+Math.ceil(data.total/data.limit):"";
      phase("ready",message || (group==="attention"?"含未核实状态，请在任务中核对。":"按任务更新时间倒序 · 本地时间"));
    }
    async function load(pages=[""]) {
      if (!allowed() || disposed || !dialog.open) return;
      clear();
      const query=new URLSearchParams({status:group,archived:el("archived").value,limit:"25"});
      if (repo.value) query.set("repo",repo.value);
      const text=q.value.trim();
      if ([...text].length>160) {
        q.setAttribute("aria-invalid","true");
        q.focus();
        return phase("error","关键词不能超过 160 个字符。");
      }
      if (text) query.set("q",text);
      if (pages.length>1) query.set("cursor",pages.at(-1));
      const controller=new AbortController();
      active=controller;
      phase("loading","正在读取合并请求…");
      const read=()=>window.pilotAPI("pulls?"+query,undefined,controller.signal);
      try {
        let data,message;
        try {
          data=await read();
        } catch (error) {
          if (!current(controller) || error.status!==409 || !query.has("cursor")) throw error;
          pages=[""];
          query.delete("cursor");
          message="记录已变化，已返回最新第一页。";
          data=await read();
        }
        if (!current(controller)) return;
        trail=pages;
        render(data,message);
      } catch (error) {
        if (!current(controller)) return;
        clear();
        phase("error",error.status===403?"当前账号无权查看合并请求。":
          error.status===429?"查询繁忙，请稍后刷新。":error.status===400?error.message:"读取失败，请刷新重试。");
      }
    }
    function select(value) {
      group=value;
      for (const button of buttons) button.setAttribute("aria-pressed",String(button.dataset.pullGroup===group));
      load();
    }
    for (const button of buttons) button.onclick=()=>select(button.dataset.pullGroup);
    q.oninput=()=>{
      q.removeAttribute("aria-invalid");
      clear();
      phase("editing","按回车键或点击搜索查看结果。");
    };
    form.onsubmit=e=>{e.preventDefault();load();};
    el("refresh").onclick=repo.onchange=el("archived").onchange=()=>load();
    el("reset").onclick=()=>{form.reset();q.removeAttribute("aria-invalid");select("all");};
    function turn(pages) {
      dialog.scrollIntoView({block:"start"});
      el("scroll").focus({preventScroll:true});
      load(pages);
    }
    el("prev").onclick=()=>turn(trail.slice(0,-1));
    el("next").onclick=()=>turn([...trail,next]);
    results.onclick=async event=>{
      const id=event.target.closest("[data-pull-task]")?.dataset.pullTask;
      if (!id || !allowed() || !dialog.open || disposed) return;
      const controller=new AbortController();
      active=controller;
      phase("opening","正在打开任务…");
      if (!state.tasks.some(t=>t.id===id)) {
        try {await window.refreshPilot();} catch {
          if (current(controller)) phase("ready","任务列表更新失败，请稍后重试。");
          return;
        }
      }
      if (!current(controller)) return;
      if (!state.tasks.some(t=>t.id===id)) return phase("ready","暂时无法打开此任务，请刷新后再试。");
      phase("ready",group==="attention"?"含未核实状态，请在任务中核对。":"按任务更新时间倒序 · 本地时间");
      window.openPilotTask(id);
    };
    function close() {
      if (disposed) return;
      disposed=true;
      clear();
      const toast=dialog.querySelector("#toast");
      if (toast) document.body.append(toast);
      dialog.close();
      window.removeEventListener("forgepilot:logout",close);
      dialog.remove();
    }
    dialog.onclose=el("close").onclick=close;
    window.addEventListener("forgepilot:logout",close);
    window.ForgePages.open(dialog);
    load();
  }
  window.ForgePulls={open,url};
})();
