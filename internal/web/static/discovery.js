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
          <div class="ds-pick">
            <button id="discovery-select-page" class="plain" type="button">全选可用项</button>
            <button id="discovery-clear" class="plain" type="button">清空选择</button>
            <span id="discovery-count" role="status"></span>
          </div>
          <ol id="discovery-list"></ol>
          <p id="discovery-empty" hidden></p>
          <p id="discovery-cap"></p>
        </section>
        <div class="ds-finish">
          <p id="discovery-help"></p>
          <button id="discovery-submit" type="button" class="btn" disabled>扫描全部匹配项…</button>
          <button id="discovery-selected" type="button" class="btn primary" disabled>所选入队…</button>
        </div>
      </div>`;
    const get=key=>page.querySelector("#discovery-"+key);
    const repo=get("repo"), source=get("source"), filter=get("filter");
    const submit=get("submit"),preview=get("preview"),status=get("status");
    const chosen=new Set(),selected=get("selected"),pick=get("select-page"),clear=get("clear");
    let active, result, fingerprint, initialLoad=true, pending, quota;
    const allowed=()=>page.open && state && window.pilotCanOperate();
    const canRead=()=>allowed() && !document.getElementById("scan").disabled && repo.value;
    const visible=row=>!filter.value || row.status===filter.value;
    const indices=()=>[...chosen].sort((a,b)=>a-b);
    function buttons() {
      preview.disabled=!!active || !canRead();
      submit.disabled=preview.disabled || !result?.eligible || chosen.size>0;
      selected.disabled=preview.disabled || !result || !chosen.size;
      if (result) {
        const hidden=indices().filter(i=>!visible(result.items[i-1])).length;
        const canPick=result.items.some((row,i)=>visible(row) && row.selectable && !chosen.has(i+1));
        pick.disabled=!canPick || !!pending;
        clear.disabled=!chosen.size || !!pending;
        get("count").textContent="已选 "+chosen.size+" 项"+(hidden?" · "+hidden+" 项不在当前筛选中":"");
        selected.textContent=pending?"核对原提交…":chosen.size?"将 "+chosen.size+" 项加入队列…":"提交所选任务…";
        get("help").textContent=pending?"上次提交尚未确认。重试将核对同一批任务，已创建的任务不会重复入队。":
          chosen.size?"仅提交勾选项。切换筛选会保留选择。仓库或名额变化时需重新预览。":
          "勾选任务可单独入队。扫描全部会重新读取所选仓库和来源，不受列表筛选影响。";
        for(const box of page.querySelectorAll("input[data-discovery-index]")) {
          box.disabled=!!pending || !result.items[+box.dataset.discoveryIndex-1].selectable;
        }
      }
      get("form").setAttribute("aria-busy",String(!!active));
    }
    function resetResults(message="") {
      active?.abort();
      active=result=pending=undefined;
      chosen.clear();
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
      const key=JSON.stringify([repos,choices,state.mode,state.restore_required,state.storage_fault]);
      const balance=JSON.stringify([state.today_tasks,state.daily_limit]);
      if (key===fingerprint && quota!==balance && result && !pending) {
        resetResults("可用名额已变化，请重新预览。");
      }
      quota=balance;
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
      const matches=result.items.map((row,i)=>[row,i+1]).filter(([row])=>visible(row));
      list.replaceChildren(...matches.map(([row,index])=>{
        const li=document.createElement("li");
        li.dataset.discoveryStatus=row.status;
        const box=document.createElement("input");
        box.type="checkbox";
        box.dataset.discoveryIndex=index;
        box.checked=chosen.has(index);
        box.disabled=!row.selectable || !!pending;
        box.setAttribute("aria-label","选择第 "+index+" 项 "+row.title);
        box.onchange=()=>{
          if (pending || !row.selectable) return;
          if (box.checked) chosen.add(index); else chosen.delete(index);
          buttons();
        };
        const origin=document.createElement("small"),name=document.createElement("span"),badge=document.createElement("strong");
        origin.textContent=sources.get(row.source)+(row.issue_number?" #"+row.issue_number:"");
        name.textContent=row.title;
        badge.textContent=row.status==="eligible" && !row.selectable?"不可勾选":kinds.get(row.status);
        li.append(box,origin,name,badge);
        return li;
      }));
      empty.hidden=!!matches.length;
      empty.textContent=result.items.length?"当前筛选没有匹配项。":"没有发现符合条件的任务。";
      get("cap").textContent=(result.truncated?"仅展示前 100 条，统计包含整批候选。":"")+
        "本次新增上限"+(result.scan_limit?" "+result.scan_limit+" 项":"未单独设置")+"，仍受每日名额限制。"+
        (result.items.some(row=>row.status==="eligible" && !row.selectable)?"部分候选含隐藏内容，无法勾选。":"");
      buttons();
    }
    function valid(data,scope) {
      if (data?.mode!==state.mode || data.repo!==scope.repo || data.source!==scope.source ||
          typeof data.preview_id!=="string" || !/^[a-f0-9]{64}$/.test(data.preview_id) ||
          ![data.eligible,data.duplicates,data.limited,data.remaining,data.scan_limit].every(count) ||
          typeof data.truncated!=="boolean" || !Array.isArray(data.items) || data.items.length>100) return false;
      const total=data.eligible+data.duplicates+data.limited;
      return data.items.length===Math.min(100,total) && data.truncated===(total>100) &&
        data.items.every(row=>row && kinds.has(row.status) && state.scanners.includes(row.source) &&
          typeof row.selectable==="boolean" && (!row.selectable || row.status==="eligible") &&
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
      ask("扫描全部匹配项","确认扫描",scope.repo+" · "+name+"。将重新扫描所有匹配项，不限于当前筛选结果。"+
        (state.mode==="live"?"新任务将自动入队，可能产生模型费用并创建 GitHub 草稿 PR。":"新增任务只在本地模拟执行。"),()=>{
          if (!canRead() || chosen.size || shown!==result || scope.repo!==repo.value || scope.source!==source.value) {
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
    function selectQueue() {
      if (!canRead() || selected.disabled || !result) return;
      const shown=result, rows=indices();
      const titles=rows.map(i=>i+". "+shown.items[i-1].title).join("\n");
      const text=shown.repo+" · "+(sources.get(shown.source)||"全部已启用来源")+
        "\n"+(pending?"按原提交核对。已成功的请求只返回原结果，未成功时仍会尝试入队。":"将重新核对并仅提交以下 "+rows.length+" 项。")+
        (state.mode==="live"?"任务运行后可能产生模型费用并发布 GitHub 草稿 PR。":"仅在本地模拟执行。")+"\n\n"+titles;
      ask(pending?"核对原提交":"确认所选任务",pending?"核对并重试":"确认入队",text,()=>{
        if (!canRead() || shown!==result || shown.repo!==repo.value || shown.source!==source.value ||
            rows.join()!==indices().join()) {
          notify("选择已变化，请重新核对。",true);
          return;
        }
        pending ??= {repo:shown.repo,source:shown.source,preview_id:shown.preview_id,indices:rows,
          idempotency_key:Array.from(crypto.getRandomValues(new Uint8Array(16)),n=>n.toString(16).padStart(2,"0")).join("")};
        const sent=pending;
        status.className="";
        status.textContent="正在核对 "+rows.length+" 项任务…";
        post("scan/selected",sent,"已确认 "+rows.length+" 项任务入队",()=>{
          if (allowed() && pending===sent) window.ForgeNavigation.open("tasks");
        },err=>{
          if (!allowed() || pending!==sent) return;
          if ([400,403,409].includes(err.status)) {
            resetResults(err.message.includes("预览") ? err.message : err.message+" 请重新预览。");
          } else {
            status.textContent=err.status===429?"扫描繁忙或请求受限，请稍后核对原提交。":
              "未能确认入队结果，请核对原提交或到看板检查。重新预览会清除本次提交信息。";
          }
          status.className="error";
          buttons();
        });
      });
    }
    pick.onclick=()=>{
      if (!result || pending) return;
      result.items.forEach((row,i)=>{if(visible(row) && row.selectable) chosen.add(i+1);});
      render();
    };
    clear.onclick=()=>{if (!pending) {chosen.clear();render();}};
    selected.onclick=selectQueue;
    get("close").onclick=()=>page.close();
    repo.onchange=source.onchange=()=>resetResults();
    filter.onchange=render;
    get("form").onsubmit=read;
    submit.onclick=queue;
    page.addEventListener("close",()=>{
      active?.abort();
      chosen.clear();
      active=result=pending=update=undefined;
      page.remove();
    },{once:true});
    window.ForgePages.open(page);
    update=refresh;
    refresh();
  }
  window.ForgeDiscovery={open,refresh:()=>update?.()};
})();
