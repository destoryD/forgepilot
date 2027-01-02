"use strict";
(() => {
  const {readUsage,modelOptions,malformed,usd,addCost,costShare,costMismatch,date}=window.ForgeReportData;
  const labels={repo:"仓库",provider:"服务商",model:"模型",agent:"角色"};
  const states={ok:"成功",failed:"失败",interrupted:"中断",simulated:"模拟"};
  const failed=c=>c.status==="failed" || c.status==="interrupted";
  const kinds={all:()=>true,estimated:c=>c.estimated,fallback:c=>c.fallback,failed,rejected:c=>c.rejected};
  const count=n=>n.toLocaleString("zh-CN");
  const stamp=s=>new Date(s).toISOString().slice(0,19).replace("T"," ");
  const element=(tag,cls,content)=>{
    const node=document.createElement(tag);
    if(cls) node.className=cls;
    if(content!==undefined) node.textContent=content;
    return node;
  };
  function accumulate(calls,start,filters,group,kind) {
    const rows=new Map();
    const terms={total:0,estimated:0,unmarked:0,failed:0,fallback:0};
    const totals={calls:0,total:0,estimated:0,unmarked:0,failed:0,fallback:0,terms};
    for (const c of calls) {
      if (c.day<start || !kinds[kind](c) || filters.some(([key,value])=>c[key]!==value)) continue;
      const key=c[group];
      if (!rows.has(key)) rows.set(key,{key,rows:[],total:0,estimated:0,live:0,estimatedCalls:0});
      const row=rows.get(key);
      row.rows.push(c);
      totals.calls++;
      if(c.status==="simulated") continue;
      terms.total++;
      row.live++;
      addCost(totals,"total",c.cost_usd);
      addCost(row,"total",c.cost_usd);
      if(c.estimated) {
        terms.estimated++;
        row.estimatedCalls++;
        addCost(totals,"estimated",c.cost_usd);
        addCost(row,"estimated",c.cost_usd);
      } else {
        terms.unmarked++;
        addCost(totals,"unmarked",c.cost_usd);
      }
      if(failed(c)) {
        terms.failed++;
        addCost(totals,"failed",c.cost_usd);
      }
      if(c.fallback) {
        terms.fallback++;
        addCost(totals,"fallback",c.cost_usd);
      }
    }
    const ranked=Array.from(rows.values()).sort((a,b)=>b.total-a.total ||
      b.rows.length-a.rows.length || a.key.localeCompare(b.key,"zh-CN"));
    return {ranked,totals};
  }

  function open() {
    if (window.ForgePages.current) return;
    const page=element("section");
    page.id="costs-page";
    page.setAttribute("aria-labelledby","costs-title");
    page.innerHTML=`
      <header class="dialog-title">
        <h2 id="costs-title">费用分析</h2>
        <button type="button" id="costs-refresh" class="btn">${icon("refresh")}刷新</button>
        <button type="button" id="costs-close">返回</button>
      </header>
      <div id="costs-loading" role="status">正在读取授权范围内的费用记录…</div>
      <div id="costs-error" role="alert" hidden></div>
      <div id="costs-content" hidden>
        <div class="cs-filter">
          <label>记账时段<select id="costs-period">
            <option value="month">本月至今</option><option value="today">今天</option>
            <option value="week">近 7 天</option><option value="30">近 30 天</option><option value="all">全部时间</option>
          </select></label>
          <label>仓库<select id="costs-repo"></select></label>
          <label>调用类型<select id="costs-kind">
            <option value="all">全部调用</option><option value="estimated">仅估算</option>
            <option value="fallback">仅备用</option><option value="failed">失败及中断</option>
            <option value="rejected">审查要求修改</option>
          </select></label>
          <button class="plain" type="button" id="costs-advanced" aria-controls="costs-extra" aria-expanded="false">更多筛选</button>
          <button class="plain" id="costs-reset" type="button">重置</button>
          <div id="costs-extra" hidden>
            <label>服务商<select id="costs-provider"></select></label>
            <label>服务商与模型<select id="costs-model"></select></label>
            <label>阶段与角色<select id="costs-agent"></select></label>
          </div>
        </div>
        <div class="cs-readout">
          <p id="costs-info" role="status"></p>
          <button type="button" class="plain" id="costs-reconcile" aria-controls="costs-breakdown" aria-expanded="false" hidden>核对归档费用</button>
        </div>
        <p id="costs-warning" hidden></p>
        <section id="costs-breakdown" class="cs-card" aria-label="整期费用对账" hidden>
          <dl>
            <div><dt>整期费用</dt><dd id="costs-period-sum"></dd><small id="costs-period-count"></small></div>
            <div><dt>留存明细</dt><dd id="costs-retained-sum"></dd><small id="costs-retained-count"></small></div>
            <div><dt>已归档</dt><dd id="costs-archived-sum"></dd><small id="costs-archived-count"></small></div>
          </dl>
        </section>
        <p id="costs-reconcile-note" role="status" hidden></p>
        <dl class="cs-stats">
          <div><dt>留存调用费用</dt><dd id="costs-total"></dd></div>
          <div><dt>未标估算</dt><dd id="costs-unmarked"></dd></div>
          <div><dt>估算金额</dt><dd id="costs-estimated"></dd></div>
          <div><dt>备用调用</dt><dd id="costs-fallback"></dd></div>
          <div><dt>失败及中断</dt><dd id="costs-failed"></dd></div>
        </dl>
        <p id="costs-ledger" hidden></p>
        <div class="cs-grid">
          <section class="cs-card cs-ranking" aria-labelledby="costs-rank">
            <header>
              <h3 id="costs-rank">费用排名</h3>
              <select id="costs-group" aria-label="费用分组">
                <option value="provider">按服务商</option><option value="model">按模型</option>
                <option value="agent">按角色</option><option value="repo">按仓库</option>
              </select>
            </header>
            <div id="costs-groups"></div>
            <p id="costs-empty" hidden></p>
            <nav id="costs-rank-pager" aria-label="排名翻页"></nav>
          </section>
          <section id="costs-detail" class="cs-card" aria-labelledby="costs-name">
            <header><h3 id="costs-name"></h3><span id="costs-summary"></span></header>
            <ol id="costs-list"></ol>
            <nav id="costs-call-pager" aria-label="明细翻页"></nav>
          </section>
        </div>
        <p id="costs-note"></p>
      </div>`;
    const el=id=>page.querySelector("#costs-"+id);
    const fields=Object.keys(labels);
    const period=el("period"),group=el("group"),kind=el("kind");
    const all="", pageSize=8;
    let s,active,validated,ranking=[],totals,chosen,rankPage=0,callPage=0;
    let reading,history,expanded=false;
    const choices=new Map();
    const display=(dim,key)=>dim==="repo"?key:s[dim+"s"].get(key);
    function setOptions(id,options,previous) {
      const select=el(id);
      if(id==="model") {
        const provider=el("provider").value;
        options=provider==="!"?[]:modelOptions(options,provider?provider.slice(2):undefined);
      }
      const entries=Array.from(options,([k,v])=>[id==="provider"?"p:"+k:k,v]);
      entries.sort((a,b)=>a[1].localeCompare(b[1],"zh-CN"));
      select.replaceChildren(new Option("全部"+labels[id],all),...entries.map(([k,v])=>new Option(v,k)));
      if(previous && !entries.some(([k])=>k===previous)) {
        // Do not broaden the previous filter or repeat a revoked repository's name.
        const missing=new Option("原筛选不可用，请重新选择","!");
        missing.disabled=true;
        select.add(missing);
        select.value="!";
      } else select.value=previous||all;
    }
    function pager(id,n,current,move) {
      const box=el(id),last=Math.ceil(n/pageSize)-1;
      box.replaceChildren();
      box.hidden=last<=0;
      if (box.hidden) return;
      const back=element("button","btn","上页"),next=element("button","btn","下页");
      back.type=next.type="button";
      back.disabled=current===0;
      next.disabled=current===last;
      back.onclick=()=>move(current-1);
      next.onclick=()=>move(current+1);
      box.append(back,element("span","",current+1+" / "+(last+1)),next);
    }
    function callItem(c) {
      const row=element("li");
      row.dataset.costCall="";
      const primary=element("div","cs-line"),secondary=element("div","cs-line"),facts=element("div","cs-tags");
      const role=element("span","cs-role",s.agents.get(c.agent));
      primary.append(role,element("strong","",usd(c.cost_usd)));
      secondary.append(element("span","",s.models.get(c.model)),element("span","",c.repo));
      const badge=element("span","cs-badge",c.rejected?"要求修改":states[c.status]);
      badge.dataset.tone=c.rejected?"rejected":failed(c)?"failed":c.status==="ok"?"ok":"demo";
      facts.append(badge);
      if (c.estimated) facts.append(element("span","cs-est","估算"));
      if (c.fallback) facts.append(element("span","cs-alt","备用"));
      if (c.status!=="simulated") {
        const tokens=c.input || c.output ? "输入 "+count(c.input)+" · 输出 "+count(c.output) : "用量未记录";
        facts.append(element("span","",tokens));
      }
      const stampNode=element("time","",stamp(c.time));
      stampNode.dateTime=c.time;
      facts.append(stampNode);
      if (c.task===null) facts.append(element("span","","独立规划"));
      else if (available.has(c.task)) {
        const task=element("button","plain","任务 "+c.task.slice(0,8));
        task.type="button";
        task.setAttribute("aria-label","查看任务 "+c.task);
        task.onclick=()=>{
          if (state?.tasks?.some(t=>t.id===c.task)) window.openPilotTask(c.task);
          else notify("任务已不可用，请刷新费用分析。",true);
        };
        facts.append(task);
      } else facts.append(element("span","","任务 "+c.task.slice(0,8)));
      row.append(primary,secondary,facts);
      return row;
    }
    let available=new Set();
    function detail() {
      const row=ranking[chosen];
      el("detail").hidden=!row;
      el("list").replaceChildren();
      if (!row) {
        el("summary").textContent=el("name").textContent="";
        el("call-pager").replaceChildren();
        return;
      }
      el("name").textContent=display(group.value,row.key);
      el("summary").textContent=count(row.rows.length)+" 次 · 估算 "+usd(row.estimated,row.estimatedCalls);
      const start=callPage*pageSize;
      el("list").replaceChildren(...row.rows.slice(start,start+pageSize).map(callItem));
      pager("call-pager",row.rows.length,callPage,n=>{
        callPage=n;detail();
        el("name").tabIndex=-1;
        el("name").focus();
      });
    }
    function select(i) {
      chosen=i;
      callPage=0;
      const row=ranking[i];
      if (row && !row.sorted) {
        row.rows.sort((a,b)=>b.at-a.at);
        row.sorted=true;
      }
      for (const b of el("groups").children) b.setAttribute("aria-pressed",String(+b.dataset.costGroup===chosen));
      detail();
    }
    function ranks() {
      const start=rankPage*pageSize;
      const split=ranking[1]?.total>0;
      const buttons=ranking.slice(start,start+pageSize).map((row,i)=>{
        const b=element("button","cs-rank");
        b.type="button";
        b.dataset.costGroup=start+i;
        b.setAttribute("aria-controls","costs-detail");
        const name=element("span","cs-line");
        name.append(element("strong","",display(group.value,row.key)),element("strong","",usd(row.total,row.live)));
        const meter=element("meter");
        meter.min=0;meter.max=totals.total||1;meter.value=row.total;
        const share=costShare(row.total,totals.total,split);
        meter.hidden=!totals.total;
        meter.setAttribute("aria-label","费用占比");
        meter.setAttribute("aria-valuetext",share);
        const sub=element("span","cs-line");
        sub.append(element("span","",count(row.rows.length)+" 次调用"),element("span","",share));
        b.append(name,meter,sub);
        b.onclick=()=>{
          select(start+i);
          if (matchMedia("(max-width: 820px)").matches) el("detail").scrollIntoView({block:"start"});
        };
        return b;
      });
      el("groups").replaceChildren(...buttons);
      pager("rank-pager",ranking.length,rankPage,n=>{
        rankPage=n;ranks();
        el("groups").firstElementChild?.focus();
      });
      select(start);
    }
    function updateAdvanced() {
      const n=fields.filter(id=>id!=="repo" && el(id).value).length;
      const caption=el("extra").hidden?"更多筛选":"收起筛选";
      el("advanced").textContent=caption+(n?" ("+n+")":"");
      el("advanced").setAttribute("aria-expanded",String(!el("extra").hidden));
      return n;
    }
    const reconcile=el("reconcile"),note=el("reconcile-note");
    function resetComparison() {
      reading?.abort();
      reading=undefined;
      reconcile.hidden=true;
      reconcile.disabled=false;
      reconcile.setAttribute("aria-expanded","false");
      reconcile.textContent="核对归档费用";
      el("breakdown").hidden=true;
      for(const key of ["period","retained","archived"]) {
        el(key+"-sum").textContent="";
        el(key+"-count").textContent="";
      }
      note.hidden=true;
      note.textContent="";
    }
    function comparison(eligible) {
      resetComparison();
      if(!eligible || !validated?.tag || s.demo || period.value==="all") return;
      reconcile.hidden=false;
      if(!expanded || !history) return;
      const range={today:"1",week:"7",month:"month","30":"30"}[period.value];
      let result;
      try {
        result=window.ForgeTokenHistoryData.costPeriod(validated,history,range,el("repo").value);
      } catch {
        comparisonError();
        return;
      }
      note.hidden=false;
      reconcile.textContent="收起对账";
      reconcile.setAttribute("aria-expanded","true");
      if(!result || result.retained.calls!==totals.terms.total ||
          costMismatch(result.retained.cost_usd,totals.total,totals.terms.total)) {
        note.textContent="历史范围不完整、缺少归档拆分或记录无法对齐。下方仅列留存费用，不推算差额。";
        return;
      }
      for(const key of ["period","retained","archived"]) {
        const row=result[key];
        el(key+"-sum").textContent=usd(row.cost_usd,row.calls);
        const used=row.input+row.output;
        el(key+"-count").textContent=count(row.calls)+" 次调用 · "+
          (row.calls && !used?"未记录用量":"已记录 "+count(used)+" Token");
      }
      el("breakdown").hidden=false;
      note.textContent="整期费用已包含归档部分。下方分类和排名仅统计留存调用。";
    }
    function comparisonError(status) {
      rememberFilters();
      clearSnapshot();
      el("error").hidden=false;
      el("error").textContent=status===403?"当前身份无权核对费用，请刷新后重试。":
        "费用记录或可见范围已变化，或长期数据不可用。请刷新后重新核对。";
    }
    reconcile.onclick=async()=>{
      if(!s || active || reading || reconcile.hidden) return;
      if(history) {
        expanded=!expanded;
        comparison(true);
        return;
      }
      const controller=reading=new AbortController();
      reconcile.disabled=true;
      note.textContent="正在核对整期和归档费用…";
      note.hidden=false;
      try {
        const {data,tag}=await resource("tokens/history",undefined,controller.signal);
        if(!page.open || reading!==controller) return;
        history={data:window.ForgeTokenHistoryData.snapshot(data),tag};
        reading=undefined;
        expanded=true;
        comparison(true);
      } catch(err) {
        if(page.open && reading===controller) comparisonError(err.status);
      }
    };
    function render() {
      if(!s) return;
      const unavailable=fields.some(id=>el(id).value==="!");
      const filters=fields.filter(id=>el(id).value).map(id=>[id,id==="provider"?el(id).value.slice(2):el(id).value]);
      const days={today:s.end,month:s.month,week:s.end-6,"30":s.end-29,all:-Infinity};
      const start=days[period.value];
      ({ranked:ranking,totals}=accumulate(unavailable?[]:s.calls,start,filters,group.value,kind.value));
      const fine=updateAdvanced();
      comparison(!unavailable && !fine && kind.value==="all");
      if(!s) return;
      for (const id of ["total","estimated","unmarked","fallback","failed"]) {
        el(id).textContent=unavailable?"—":usd(totals[id],totals.terms[id]);
      }
      const repo=el("repo").value;
      const coverage=s.issues.some(i=>!repo || i.repo===repo);
      const missing=!s.demo && !s.planning;
      const warnings=[];
      if(unavailable) {
        warnings.push(el("model").value==="!" && el("provider").value.startsWith("p:")?
          "原模型在当前服务商下不可用，请重新选择模型或重置筛选。":"原筛选条件已不可用，请重新选择或重置。");
        el("extra").hidden=false;
        updateAdvanced();
      }
      if(coverage || s.planningAtCap) warnings.push("部分调用可能已归档或缺少记录。费用排名仅统计能确定记账日期的留存明细。");
      if(missing) warnings.push("当前范围不含独立目标规划明细。");
      el("warning").hidden=!warnings.length;
      el("warning").textContent=warnings.join(" ");
      const range=period.value==="all"?"全部时间":start===s.end?date(s.end):date(start)+" 至 "+date(s.end);
      el("info").textContent=(s.demo?"离线演示 · ":"")+range+" UTC · 留存 "+count(totals.calls)+" 次调用";
      el("info").append(element("span","","读取于 "+stamp(s.snapshot)+" UTC"));
      const ledger=el("ledger");
      ledger.hidden=unavailable || period.value!=="today" || !!fine || kind.value!=="all" || !s.ledger.has(repo);
      ledger.textContent="";
      if(!ledger.hidden) {
        const value=s.ledger.get(repo);
        const terms=totals.terms.total,diff=window.ForgeReportData.costChange(value,totals.total,terms);
        ledger.textContent="当日调度账本 "+usd(value,terms)+" · "+
          (costMismatch(value,totals.total,terms)?"比留存费用"+(diff>0?"多 ":"少 ")+usd(Math.abs(diff),terms)+"。差额不分配给具体调用。":"与留存费用一致");
      }
      el("empty").hidden=ranking.length>0;
      el("empty").textContent=unavailable?"请先更新筛选条件。":"该范围暂无调用记录。";
      if (!unavailable && !ranking.length && s.demo && !fine && kind.value==="all" &&
          !s.calls.some(c=>!repo || c.repo===repo)) {
        const previous=s.history.filter(h=>h.missingCalls && (!repo || h.repo===repo)).length;
        if (previous) {
          el("empty").textContent="所选仓库有 "+count(previous)+" 个任务生成过模拟 PR，但未保存调用明细。运行新任务后，点击刷新即可查看模拟调用。";
          const report=element("button","btn","查看运行报告");
          report.type="button";
          report.onclick=()=>window.ForgeNavigation.open("reports");
          el("empty").append(report);
        }
      }
      el("note").textContent=s.demo?"演示使用本地样例，模拟调用不产生模型费用。":
        el("kind").value==="rejected"?"只统计明确记录了「要求修改」的审查调用。历史失败记录没有单独标记，无法追溯结论。":
        "按调用记账日统计，含归档任务。估算、备用和失败金额可能重叠，均已计入总额。每个任务最多保留最近 100 次调用，独立规划最多保留 64 条。核账请以服务商账单为准。";
      rankPage=0;
      ranks();
    }
    function clearSnapshot() {
      resetComparison();
      history=undefined;
      expanded=false;
      s=totals=validated=undefined;
      ranking=[];
      available.clear();
      for(const id of [...fields,"groups","list","summary","name","info","ledger","warning","total","estimated","unmarked","fallback","failed","rank-pager","call-pager","note","empty"]) el(id).replaceChildren();
      el("content").hidden=true;
    }
    function rememberFilters() {
      if (s) for(const id of fields) choices.set(id,el(id).value);
    }
    async function load() {
      if(active || !page.open) return;
      rememberFilters();
      const prior=validated;
      clearSnapshot();
      el("error").hidden=true;
      el("refresh").disabled=true;
      el("loading").hidden=false;
      const controller=active=new AbortController();
      try {
        const next=await readUsage(controller.signal,prior);
        if(!page.open || controller!==active) return;
        if(next.etag) validated=next;
        s=next.data;
        available=new Set(state?.tasks?.map(t=>t.id));
        setOptions("repo",new Map([...s.repos.values()].map(name=>[name,name])),choices.get("repo"));
        for (const key of ["provider","agent","model"]) setOptions(key,s[key+"s"],choices.get(key));
        choices.clear();
        render();
        el("content").hidden=false;
      } catch (err) {
        if(!page.open || controller!==active) return;
        clearSnapshot();
        el("error").hidden=false;
        el("error").textContent=err===malformed?"费用数据不完整，请核对服务版本后刷新。":
          err.status===403?"当前身份无权读取报告。":"暂时无法读取费用记录，请刷新重试。";
      } finally {
        if(controller===active) {
          active=undefined;
          el("refresh").disabled=false;
          el("loading").hidden=true;
        }
      }
    }
    for(const id of [...fields,"period","group","kind"]) el(id).onchange=()=>{
      if(id==="provider") setOptions("model",s.models,el("model").value);
      render();
    };
    el("refresh").onclick=load;
    el("close").onclick=()=>page.close();
    el("advanced").onclick=()=>{
      el("extra").hidden=!el("extra").hidden;
      updateAdvanced();
    };
    el("reset").onclick=()=>{
      for(const id of fields) el(id).value="";
      setOptions("model",s.models,"");
      period.value="month";
      group.value="provider";
      kind.value="all";
      el("extra").hidden=true;
      render();
    };
    page.addEventListener("close",()=>{
      active?.abort();
      active=undefined;
      choices.clear();
      clearSnapshot();
      page.remove();
    },{once:true});
    window.ForgePages.open(page);
    load();
  }
  window.ForgeCosts={open};
})();
