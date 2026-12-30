"use strict";
(() => {
  const groups=new Map([
    ["all","全部"],["active","待办与执行"],["approval","待审批"],
    ["linked","已提 PR"],["failed","失败"],["cancelled","已取消"]
  ]);
  const allowed=()=>!!state && ["admin","operator","approver","viewer"].includes(accessRole);
  const positive=n=>Number.isSafeInteger(n) && n>0;
  const validID=id=>/^[0-9a-f]{16}$/.test(id);
  const positiveCount=n=>Number.isSafeInteger(n) && n>=0;

  // Construct a GitHub link only from the local identity. A stored title,
  // supplied URL or model output must never supply a destination.
  function url(t) {
    if (state?.mode!=="live" || t?.source!=="issue" || !positive(t.issue_number) ||
        typeof t.repo!=="string" || !/^[A-Za-z0-9][A-Za-z0-9-]*\/[A-Za-z0-9_.-]+$/.test(t.repo) ||
        [".",".."].includes(t.repo.split("/")[1])) return "";
    return "https://github.com/"+t.repo+"/issues/"+t.issue_number;
  }
  function reference(label,href,repo) {
    if (!href) return `<span class="is-ref">${label}</span>`;
    return `<a class="is-ref" href="${esc(href)}" target="_blank" rel="noopener noreferrer" referrerpolicy="no-referrer"
      aria-label="在新标签页打开 ${esc(repo)} 的 ${label}">${label} ${icon("external")}</a>`;
  }
  function row(t) {
    const title=esc(t.title.trim() || "未命名任务"), open=validID(t.id);
    const number=positive(t.issue_number)?"Issue #"+t.issue_number:"编号待核对";
    const pr=positive(t.pr_number)?reference("PR #"+t.pr_number,window.ForgePulls?.url(t),t.repo):"";
    const details=[t.paused && "排队已暂停",t.archived && "已归档",pr && t.pr_identity==="legacy" && "PR 身份待核对"].filter(Boolean);
    const status=["closed","merged"].includes(t.status)?"PR "+labels.get(t.status):labels.get(t.status);
    const stamp=new Date(t.updated_at);
    return `<li>
      <div class="is-identity">${reference(number,url(t),t.repo)}<small>${esc(t.repo)}</small></div>
      ${open?`<button class="is-task" type="button" data-issue-task="${t.id}" aria-haspopup="dialog" title="查看任务 · ${title}">`:'<div class="is-task">'}
        <strong>${title}</strong><small><code>${esc(t.id)}</code>${open?"":" · 旧编号，详情不可用"}</small>
        ${open?icon("right")+"</button>":"</div>"}
      <div class="is-state"><span class="status ${processing.includes(t.status)?"processing":t.status}">${status}</span>
        ${details.length?`<small>${details.join(" · ")}</small>`:""}</div>
      <div class="is-pr">${pr || '<span aria-label="暂无关联 PR">—</span>'}</div>
      <time datetime="${esc(t.updated_at)}">${date.format(stamp)}<small>${clock.format(stamp)}</small></time>
    </li>`;
  }
  function valid(data,group) {
    const counts=data?.counts;
    return data?.mode===state.mode && counts && [...groups.keys()].every(k=>positiveCount(counts[k])) &&
      counts.all===counts.active+counts.approval+counts.linked+counts.failed+counts.cancelled &&
      data.total===counts[group] && positive(data.limit) && data.limit<=100 &&
      typeof data.next_cursor==="string" && Array.isArray(data.issues) &&
      data.issues.length<=Math.min(data.limit,data.total) &&
      data.issues.every(t=>t?.source==="issue" && typeof t.repo==="string" && t.repo &&
        typeof t.id==="string" && t.id && typeof t.title==="string" && labels.has(t.status) &&
        groups.has(t.group) && t.group!=="all" && (group==="all" || group===t.group) &&
        Number.isFinite(Date.parse(t.updated_at)));
  }
  function open() {
    if (!allowed() || document.getElementById("issues-dialog")?.open) return;
    const page=document.createElement("section");
    page.id="issues-dialog";
    page.setAttribute("aria-labelledby","issues-title");
    page.innerHTML=`
      <header class="is-heading">
        <div><h1 id="issues-title">Issues</h1>
          <p>按本地关联任务统计，同一 Issue 可有多条记录。刷新不会访问 GitHub。</p>
        </div>
        <button class="btn" type="button" id="issues-refresh" title="刷新本地记录并返回第一页">${icon("refresh")}刷新</button>
      </header>
      <div class="is-board">
        <div id="issues-groups" role="group" aria-label="按本地任务进度筛选">
          ${[...groups].map(([key,title])=>`<button type="button" data-issue-group="${key}" aria-pressed="${key==="all"}">${title}<span>–</span></button>`).join("")}
        </div>
        <form id="issues-search" role="search" autocomplete="off">
          <label>仓库<select id="issues-repo"><option value="">全部仓库</option></select></label>
          <label>归档状态<select id="issues-archived">
            <option value="false">未归档</option><option value="all">全部任务</option><option value="true">已归档</option>
          </select></label>
          <label>关键词<input type="search" id="issues-q" placeholder="标题、任务 ID 或 #编号" spellcheck="false"></label>
          <div class="is-actions"><button class="btn primary" type="submit" id="issues-submit">${icon("search")}搜索</button>
            <button class="plain" type="button" id="issues-reset">重置</button></div>
        </form>
        <div id="issues-status" role="status"></div>
        <div id="issues-scroll" aria-label="Issue 关联任务" role="region">
          <div class="is-columns" aria-hidden="true"><span>Issue / 仓库</span><span>关联任务</span><span>任务状态</span><span>合并请求</span><span>更新于 ↓</span></div>
          <ol id="issues-results"></ol>
          <div id="issues-empty" hidden>${icon("tasks")}<h2></h2><p></p></div>
        </div>
        <footer><span id="issues-count"></span>
          <button type="button" class="plain square" id="issues-prev" aria-label="上一页">${icon("left")}</button>
          <span id="issues-page"></span>
          <button type="button" class="plain square" id="issues-next" aria-label="下一页">${icon("right")}</button>
        </footer>
      </div>`;
    const el=id=>page.querySelector("#issues-"+id);
    const form=el("search"),repo=el("repo"),q=el("q"),archived=el("archived"),results=el("results");
    const buttons=[...el("groups").querySelectorAll("button")];
    const repos=new Set();
    function addRepo(name) {
      if (repos.has(name)) return;
      repos.add(name);
      repo.add(new Option(name,name));
    }
    [...state.repositories].sort().forEach(addRepo);
    let group="all", trail=[""], next="", active, disposed=false;
    const current=controller=>!disposed && page.open && allowed() && controller===active;
    function phase(name,message) {
      const busy=name==="loading" || name==="opening";
      page.dataset.phase=name;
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
      trail=[""];
      next="";
      for (const button of buttons) button.querySelector("span").textContent="–";
      results.replaceChildren();
      el("page").textContent=el("count").textContent="";
      el("empty").hidden=true;
    }
    function render(data,message) {
      if (!valid(data,group)) throw new Error("invalid issues response");
      const offset=(trail.length-1)*data.limit, count=data.issues.length;
      next=data.next_cursor;
      for (const button of buttons) button.querySelector("span").textContent=data.counts[button.dataset.issueGroup];
      // A disabled repository may still have authorized historical records.
      for (const t of data.issues) addRepo(t.repo);
      results.innerHTML=data.issues.map(row).join("");
      el("empty").hidden=!!count;
      if (!count) {
        const filtered=group!=="all" || repo.value || q.value.trim() || archived.value==="true";
        el("empty").querySelector("h2").textContent=filtered?"未找到匹配任务":"暂无关联的 Issue 任务";
        el("empty").querySelector("p").textContent=filtered?"请调整条件或重置筛选。":state.mode==="demo"?
          "演示模式仅显示已有的本地任务。":archived.value==="false"?"可切换到全部任务查看归档记录。":"此处仅列出通过 Issue 创建的任务。";
      }
      el("count").textContent=count?(offset+1)+"–"+(offset+count)+" / "+data.total+" 条任务":"0 条任务";
      el("page").textContent=count?trail.length+" / "+Math.ceil(data.total/data.limit):"";
      phase("ready",message || "按任务更新时间倒序 · 点击标题查看详情");
    }
    async function load(pages=[""]) {
      if (!allowed() || disposed || !page.open) return;
      clear();
      const query=new URLSearchParams({status:group,archived:archived.value,limit:"25"});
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
      phase("loading","正在读取本地任务…");
      const read=()=>window.pilotAPI("issues?"+query,undefined,controller.signal);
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
        phase("error",error.status===403?"当前账号无权查看 Issue 任务。":
          error.status===429?"查询繁忙，请稍后刷新。":"读取失败，请刷新重试。");
      }
    }
    function select(value) {
      group=value;
      for (const button of buttons) button.setAttribute("aria-pressed",String(button.dataset.issueGroup===group));
      load();
    }
    for (const button of buttons) button.onclick=()=>select(button.dataset.issueGroup);
    q.oninput=()=>{
      q.removeAttribute("aria-invalid");
      clear();
      phase("editing","按回车键或点击搜索查看结果。");
    };
    form.onsubmit=e=>{e.preventDefault();load();};
    el("refresh").onclick=repo.onchange=archived.onchange=()=>load();
    el("reset").onclick=()=>{form.reset();q.removeAttribute("aria-invalid");select("all");};
    function turn(pages) {
      page.scrollIntoView({block:"start"});
      el("groups").querySelector("[aria-pressed=true]").focus({preventScroll:true});
      load(pages);
    }
    el("prev").onclick=()=>turn(trail.slice(0,-1));
    el("next").onclick=()=>turn([...trail,next]);
    results.onclick=async event=>{
      const id=event.target.closest("[data-issue-task]")?.dataset.issueTask;
      if (!id || !allowed() || !page.open || disposed) return;
      const controller=new AbortController();
      active=controller;
      phase("opening","正在打开任务…");
      if (!state.tasks.some(t=>t.id===id)) {
        try { await window.refreshPilot(); } catch {
          if (current(controller)) phase("ready","任务列表更新失败，请稍后重试。");
          return;
        }
      }
      if (!current(controller)) return;
      if (!state.tasks.some(t=>t.id===id)) return phase("ready","暂时无法打开此任务，请刷新后再试。");
      phase("ready","按任务更新时间倒序 · 点击标题查看详情");
      window.openPilotTask(id);
    };
    function dispose() {
      if (disposed) return;
      disposed=true;
      clear();
      window.removeEventListener("forgepilot:logout",dispose);
      page.remove();
    }
    page.addEventListener("close",dispose,{once:true});
    window.addEventListener("forgepilot:logout",dispose);
    document.body.append(page);
    window.ForgePages.register(page);
    window.ForgePages.open(page);
    load();
  }
  window.ForgeIssues={open,url};
})();
