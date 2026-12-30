"use strict";
(() => {
  const allowed = () => !!state && window.pilotCanOperate();
  const node = (tag, text, cls) => {
    const el = document.createElement(tag);
    if (cls) el.className = cls;
    if (text != null) el.textContent = text;
    return el;
  };
  const clock = new Intl.DateTimeFormat("zh-CN", {hour:"2-digit", minute:"2-digit", second:"2-digit", hourCycle:"h23"});
  const date = new Intl.DateTimeFormat("zh-CN", {year:"numeric", month:"2-digit", day:"2-digit"});
  const usd = n => n>0 && n<1e-8 ? "< $0.00000001" :
    "$"+n.toLocaleString("en-US",{minimumFractionDigits:2,maximumFractionDigits:8});
  const statuses = new Map([["ok","调用成功"],["failed","调用失败"],["simulated","模拟调用"]]);

  function row(event) {
    const item=node("li"), when=new Date(event.time), call=event.kind==="call";
    const at=node("time",clock.format(when));
    at.dateTime=event.time;
    at.append(node("small",date.format(when)));
    const rejected=call && state.mode==="live" && event.status==="ok" && event.review_rejected===true;
    const badge=node("span",rejected?"要求修改":call?statuses.get(event.status)||"模型调用":"任务事件","lg-type");
    if (call) badge.dataset.status=rejected?"rejected":event.status;
    const detail=node("div",null,"lg-detail");
    if (call) {
      const name=node("strong",event.agent || "Agent");
      const model=node("span",[event.provider,event.model].filter(Boolean).join(" / "),"lg-model");
      const metrics=[];
      if (Number.isFinite(event.duration_ms)) metrics.push((event.duration_ms/1000).toFixed(2)+" 秒");
      if (event.status!=="simulated" && Number.isFinite(event.cost_usd)) {
        metrics.push((event.estimated?"估算 ":"")+usd(event.cost_usd));
      }
      detail.append(name,model);
      if (event.message || metrics.length) detail.append(node("small",[event.message,...metrics].filter(Boolean).join(" · ")));
    } else {
      detail.textContent=event.message;
    }
    const task=node("button",null,"lg-task");
    task.type="button";
    task.dataset.logTask=event.task;
    task.title="打开任务 "+event.task;
    task.setAttribute("aria-haspopup","dialog");
    const title=node("strong",event.title || "查看任务");
    const info=node("small",event.repo);
    info.append(" · ",node("code",event.task));
    task.append(title,info);
    task.insertAdjacentHTML("beforeend",icon("right"));
    item.append(at,badge,detail,task);
    return item;
  }

  function open(taskID="") {
    if (!allowed() || document.getElementById("logs-dialog")?.open) return;
    const dialog=node("section");
    dialog.id="logs-dialog";
    dialog.setAttribute("aria-labelledby","logs-heading");
    dialog.innerHTML=`
      <header class="dialog-title">
        <h2 id="logs-heading">运行日志</h2>
        <button type="button" id="logs-refresh" class="btn" title="刷新到最新一页">${icon("refresh")}刷新</button>
        <button type="button" id="logs-close" class="plain square" aria-label="关闭运行日志">${icon("close")}</button>
      </header>
      <form id="logs-search" role="search" autocomplete="off" novalidate>
        <label>仓库<select id="logs-repo"><option value="">全部仓库</option></select></label>
        <label>日志类型<select id="logs-kind">
          <option value="">全部类型</option><option value="log">任务事件</option><option value="call">模型调用</option>
        </select></label>
        <label>任务编号<input id="logs-task" type="search" maxlength="16" spellcheck="false" placeholder="至少前 4 位"></label>
        <label>Agent 名称<input id="logs-agent" type="search" maxlength="64" list="logs-names" placeholder="完整名称"></label>
        <datalist id="logs-names"></datalist>
        <label class="lg-phrase">关键词<input id="logs-q" type="search" maxlength="160" placeholder="搜索日志"></label>
        <div class="lg-buttons">
          <button id="logs-submit" class="btn primary" type="submit">${icon("search")}检索</button>
          <button id="logs-reset" class="plain" type="button">重置</button>
        </div>
      </form>
      <p id="logs-status" role="status"></p>
      <div id="logs-scroll" tabindex="0" aria-label="运行日志结果">
        <ol id="logs-results"></ol>
        <div id="logs-empty" hidden>
          ${icon("search")}<h3>没有匹配的记录</h3>
          <p>可调整筛选条件，或在任务开始执行后刷新。</p>
        </div>
      </div>
      <footer>
        <span id="logs-count"></span>
        <button type="button" class="plain square" id="logs-prev" aria-label="上一页">${icon("left")}</button>
        <span id="logs-page"></span>
        <button type="button" class="plain square" id="logs-next" aria-label="下一页">${icon("right")}</button>
      </footer>`;
    window.ForgePages.register(dialog);
    const el=id=>dialog.querySelector("#logs-"+id);
    const form=el("search"),results=el("results"),repo=el("repo"),agent=el("agent"),task=el("task");
    const agents=new Set(["主 Agent","规划","审查","返修"]);
    const names=new Set([...(state.repositories||[]),...state.tasks.map(t=>t.repo)]);
    for (const name of [...names].sort()) repo.add(new Option(name,name));
    task.value=taskID;
    let active, disposed=false, trail=[""], next="";
    const current=controller=>!disposed && dialog.open && allowed() && active===controller;
    function setPhase(phase,message) {
      dialog.dataset.phase=phase;
      el("status").textContent=message;
      const busy=phase==="loading" || phase==="opening";
      el("scroll").setAttribute("aria-busy",String(busy));
      el("refresh").disabled=el("submit").disabled=busy;
      el("prev").disabled=phase!=="ready" || trail.length<2;
      el("next").disabled=phase!=="ready" || !next;
      results.inert=busy;
    }
    function clear() {
      active?.abort();
      active=undefined;
      trail=[""];
      next="";
      el("count").textContent=el("page").textContent="";
      results.replaceChildren();
      el("empty").hidden=true;
    }
    function params() {
      const out=new URLSearchParams({limit:"25"});
      for (const key of ["repo","task","kind","agent","q"]) {
        const input=el(key),value=input.value.trim();
        if (!input.disabled && value) out.set(key,key==="task"?value.toLowerCase():value);
      }
      return out;
    }
    function changed() {
      clear();
      agent.disabled=el("kind").value==="log";
      agent.placeholder=agent.disabled?"仅模型调用":"完整名称";
      task.removeAttribute("aria-invalid");
      setPhase("editing","筛选条件已更改。点击检索或按回车键查看结果。");
    }
    function render(data, message) {
      if (!Array.isArray(data?.events) || !Number.isInteger(data.total) || data.total<0 ||
          !Number.isInteger(data.limit) || data.limit<1 || data.events.length>data.limit ||
          data.events.some(v=>!v?.repo || !v.task || !["call","log"].includes(v.kind))) {
        throw new Error("日志响应不完整，请刷新重试。");
      }
      const offset=(trail.length-1)*data.limit, count=data.events.length;
      results.replaceChildren(...data.events.map(row));
      for (const v of data.events) if (v.agent) agents.add(v.agent);
      el("names").replaceChildren(...[...agents].map(name=>new Option(name,name)));
      el("empty").hidden=!!count;
      el("count").textContent=count?(offset+1)+"–"+(offset+count)+" / "+data.total+" 条":"0 条记录";
      el("page").textContent=count?trail.length+" / "+Math.ceil(data.total/data.limit):"";
      next=data.next_cursor || "";
      setPhase("ready",message || "最新记录在前 · 本地时间 "+clock.format(new Date())+" 更新");
    }
    async function load(pages=[""]) {
      if (!allowed() || !dialog.open || disposed) return;
      clear();
      const query=params();
      if (query.has("task") && !/^[0-9a-f]{4,16}$/.test(query.get("task"))) {
        task.setAttribute("aria-invalid","true");
        task.focus();
        return setPhase("error","任务编号应为 4 至 16 位十六进制字符。");
      }
      const controller=new AbortController();
      active=controller;
      setPhase("loading","正在读取运行日志…");
      const read=()=>window.pilotAPI("logs?"+query,undefined,controller.signal);
      try {
        if (pages.length>1) query.set("cursor",pages.at(-1));
        let data,message;
        try {
          data=await read();
        } catch (error) {
          if (!current(controller) || error.status!==409 || pages.length===1) throw error;
          // Discard the old cursor chain and retry the first page only once.
          pages=[""];
          query.delete("cursor");
          message="日志已更新，已返回最新第一页。";
          data=await read();
        }
        if (!current(controller)) return;
        trail=pages;
        render(data,message);
      } catch (error) {
        if (!current(controller)) return;
        clear();
        setPhase("error",error.status===403?"当前账号无权查看运行日志。":
          error.status===429?"运行日志查询繁忙，请稍后刷新。":
          error.status===400?error.message:"运行日志读取失败，请稍后刷新。");
      }
    }
    form.oninput=changed;
    form.onsubmit=event=>{event.preventDefault();load();};
    el("refresh").onclick=()=>load();
    el("reset").onclick=()=>{form.reset();task.value="";changed();load();};
    function turn(pages) {
      dialog.scrollIntoView({block:"start"});
      el("scroll").focus({preventScroll:true});
      load(pages);
    }
    el("prev").onclick=()=>turn(trail.slice(0,-1));
    el("next").onclick=()=>turn([...trail,next]);
    results.onclick=async event=>{
      const id=event.target.closest("[data-log-task]")?.dataset.logTask;
      if (!id || !allowed() || !dialog.open) return;
      const controller=new AbortController();
      active=controller;
      setPhase("opening","正在打开任务…");
      if (!state.tasks.some(t=>t.id===id)) {
        try {await window.refreshPilot();} catch {
          if (current(controller)) setPhase("ready","任务列表更新失败，请稍后重试。");
          return;
        }
      }
      if (!current(controller)) return;
      if (!state.tasks.some(t=>t.id===id)) return setPhase("ready","暂时无法打开此任务，请刷新后再试。");
      setPhase("ready","最新记录在前 · 点击任务查看详情");
      window.openPilotTask(id);
    };
    function close() {
      if (disposed) return;
      disposed=true;
      clear();
      dialog.close();
      window.removeEventListener("forgepilot:logout",close);
      dialog.remove();
    }
    el("close").onclick=close;
    dialog.onclose=close;
    window.addEventListener("forgepilot:logout",close);
    window.ForgePages.open(dialog);
    load();
  }
  window.ForgeLogs={open};
})();
