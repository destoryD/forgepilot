"use strict";
(() => {
  // Opening the page and changing a filter are local. Fetch a single
  // repository only after the operator requests a fresh preview.
  const kinds=new Map([["eligible","可入队"],["duplicate","已存在"],["limit","超出名额"]]);
  const count=n=>Number.isSafeInteger(n) && n>=0;
  let update;
  function open(initial={}) {
    if (!state || !window.pilotCanOperate() || window.ForgePages.current) return;
    const page=document.createElement("section");
    page.id="discovery-page";
    page.setAttribute("aria-labelledby","discovery-title");
    page.innerHTML=`
      <header class="dialog-title">
        <h2 id="discovery-title">任务发现</h2>
        <button id="discovery-close" type="button">返回</button>
      </header>
      <div class="ds-scope">
        <form id="discovery-form">
          <label>目标仓库<select id="discovery-repo" required></select></label>
          <label>扫描来源<select id="discovery-source"></select></label>
          <button type="submit" class="btn primary" id="discovery-preview">${icon("search")}预览候选</button>
        </form>
        <p id="discovery-guide"></p>
      </div>
      <div id="discovery-live" aria-live="polite" aria-atomic="true">
        <p id="discovery-status"></p>
      </div>
      <div id="discovery-start">
        <div>${icon("scan")}</div>
        <h3>先查看候选任务</h3>
        <p>选择一个仓库，检查本次可能新增的任务、重复项和剩余名额。</p>
      </div>
      <div id="discovery-result" hidden>
        <dl class="ds-stats">
          <div><dt>预计可入队</dt><dd id="discovery-eligible"></dd></div>
          <div><dt>已存在</dt><dd id="discovery-duplicates"></dd></div>
          <div><dt>超出名额</dt><dd id="discovery-limited"></dd></div>
          <div><dt>今日剩余名额</dt><dd id="discovery-remaining"></dd></div>
        </dl>
        <section class="ds-items" aria-labelledby="discovery-heading">
          <div class="ds-row">
            <h3 id="discovery-heading">候选任务</h3>
            <label><span>仅查看</span><select id="discovery-filter"><option value="">全部结果</option>
              <option value="eligible">可入队</option><option value="duplicate">已存在</option><option value="limit">超出名额</option>
            </select></label>
          </div>
          <ol id="discovery-list"></ol>
          <p id="discovery-empty" hidden></p>
          <p id="discovery-cap"></p>
        </section>
        <div class="ds-finish">
          <p>正式扫描会重新读取仓库。筛选只影响当前列表，入队结果可能变化。</p>
          <button id="discovery-submit" type="button" class="btn" disabled>扫描并入队…</button>
        </div>
      </div>`;
    const get=key=>page.querySelector("#discovery-"+key);
    const repo=get("repo"), source=get("source"), filter=get("filter");
    const submit=get("submit"),preview=get("preview"),status=get("status");
    let active, result, fingerprint, initialLoad=true;
    const allowed=()=>page.open && state && window.pilotCanOperate();
    const canRead=()=>allowed() && !document.getElementById("scan").disabled && repo.value;
    function buttons() {
      preview.disabled=!!active || !canRead();
      submit.disabled=!canRead() || !result?.eligible || !!active;
      get("form").setAttribute("aria-busy",String(!!active));
    }
    function resetResults(message="") {
      active?.abort();
      active=result=undefined;
      get("result").hidden=true;
      get("list").replaceChildren();
      for(const id of ["eligible","duplicates","limited","remaining","cap"]) get(id).textContent="";
      get("start").hidden=!!message;
      filter.value="";
      status.className="";
      status.textContent=message;
      buttons();
    }
    function refresh() {
      if (!allowed()) return;
      const repos=state.repositories, choices=scanOptions();
      const key=JSON.stringify([repos,choices,state.mode,state.restore_required,state.storage_fault,
        state.today_tasks,state.daily_limit]);
      if (key!==fingerprint) {
        fingerprint=key;
        const selected=initialLoad ? initial?.repo || document.getElementById("repo-filter").value : repo.value;
        const kind=initialLoad ? initial?.source : source.value;
        repo.replaceChildren(...repos.map(name=>new Option(name,name)));
        if (repos.includes(selected)) repo.value=selected;
        source.replaceChildren(new Option("全部已启用来源",""),...choices.map(([id])=>new Option(sources.get(id),id)));
        if (choices.some(([id])=>kind===id)) source.value=kind;
        repo.disabled=!repos.length;
        source.disabled=!choices.length;
        get("guide").textContent=state.mode==="demo" ?
          "演示模式只读取本地样例。预览不创建任务，不占用名额。" :
          "预览会读取所选 GitHub 仓库并记录操作。不会创建任务、调用模型或发布 PR。";
        const issue=state.restore_required ? "请先由管理员核对还原记录。" :
          state.storage_fault ? "存储异常，暂时无法预览。" :
          !repos.length || !choices.length ? "请管理员先启用仓库和扫描来源。" :
          initialLoad || !active && !result ? "" : "仓库、来源或可用名额已变化，请重新预览。";
        resetResults(issue);
        initialLoad=false;
      }
      buttons();
    }
    function render() {
      if (!result) return;
      const list=get("list"),empty=get("empty");
      const matches=result.items.filter(row=>!filter.value || row.status===filter.value);
      list.replaceChildren(...matches.map(row=>{
        const li=document.createElement("li");
        li.dataset.discoveryStatus=row.status;
        const origin=document.createElement("small"),name=document.createElement("span"),badge=document.createElement("strong");
        origin.textContent=sources.get(row.source)+(row.issue_number?" #"+row.issue_number:"");
        name.textContent=row.title;
        badge.textContent=kinds.get(row.status);
        li.append(origin,name,badge);
        return li;
      }));
      empty.hidden=!!matches.length;
      empty.textContent=result.items.length?"当前筛选没有匹配项。":"没有发现符合条件的任务。";
      get("cap").textContent=(result.truncated?"仅展示前 100 条，统计包含整批候选。":"")+
        "本次新增上限"+(result.scan_limit?" "+result.scan_limit+" 项":"未单独设置")+"，仍受每日名额限制。";
    }
    function valid(data,scope) {
      if (data?.mode!==state.mode || data.repo!==scope.repo || data.source!==scope.source ||
          ![data.eligible,data.duplicates,data.limited,data.remaining,data.scan_limit].every(count) ||
          typeof data.truncated!=="boolean" || !Array.isArray(data.items) || data.items.length>100) return false;
      const total=data.eligible+data.duplicates+data.limited;
      return data.items.length===Math.min(100,total) && data.truncated===(total>100) &&
        data.items.every(row=>row && kinds.has(row.status) && state.scanners.includes(row.source) &&
          (!scope.source || scope.source===row.source) && typeof row.title==="string" &&
          (row.issue_number===undefined || row.source==="issue" && count(row.issue_number)));
    }
    async function read(event) {
      event.preventDefault();
      if (!canRead() || active) return;
      resetResults("正在读取候选任务…");
      const controller=active=new AbortController();
      const scope={repo:repo.value,source:source.value};
      buttons();
      try {
        const next=await window.pilotAPI("scan/preview",scope,controller.signal);
        if (!allowed() || controller!==active) return;
        if (!valid(next,scope)) throw new Error("预览结果不完整，请重新读取。");
        result=next;
        for(const id of ["eligible","duplicates","limited","remaining"]) get(id).textContent=String(next[id]);
        get("result").hidden=false;
        status.textContent=new Date().toLocaleTimeString("zh-CN")+" 预览 · "+next.repo+" · 未创建任务";
        render();
      } catch (err) {
        if (controller!==active || !allowed()) return;
        status.className="error";
        status.textContent=err.status===429?"当前请求受限，请稍后重新预览。":
          err.status===403?"没有此仓库的预览权限。":err.status===409?err.message:"未能读取完整结果，请稍后重试。";
      } finally {
        if (controller===active) {active=undefined;buttons();}
      }
    }
    function queue() {
      if (!canRead() || submit.disabled || !result) return;
      const shown=result, scope={repo:shown.repo,source:shown.source};
      const name=sources.get(scope.source) || "全部已启用来源";
      ask("扫描并入队","确认扫描",scope.repo+" · "+name+"。将重新扫描所有匹配项，不限于当前筛选结果。"+
        (state.mode==="live"?"新任务将自动入队，可能产生模型费用并创建 GitHub 草稿 PR。":"新增任务只在本地模拟执行。"),()=>{
          if (!canRead() || shown!==result || scope.repo!==repo.value || scope.source!==source.value) {
            notify("扫描范围已改变，请重新预览。",true);
            return;
          }
          resetResults("已提交扫描请求，请在任务看板核对结果。");
          post("scan",scope,"已完成扫描",()=>{
            if (allowed()) window.ForgeNavigation.open("tasks");
          },err=>{
            if (allowed()) resetResults("扫描未完整结束，请核对看板后重新预览。");
            notify(err.message,true);
          });
        });
    }
    get("close").onclick=()=>page.close();
    repo.onchange=source.onchange=()=>resetResults();
    filter.onchange=render;
    get("form").onsubmit=read;
    submit.onclick=queue;
    page.addEventListener("close",()=>{
      active?.abort();
      active=result=update=undefined;
      page.remove();
    },{once:true});
    window.ForgePages.open(page);
    update=refresh;
    refresh();
  }
  window.ForgeDiscovery={open,refresh:()=>update?.()};
})();
