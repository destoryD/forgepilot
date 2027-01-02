"use strict";
(() => {
  const {readUsage,readGoalUsage,modelOptions,date,usd,costShare,costMismatch,malformed}=window.ForgeReportData;
  const {analyze,bounds,dimensions,hasMetric,callMetric,callOrder,retained,traceTotals}=window.ForgeTokenData;
  const labels={repo:"仓库",provider:"服务商",model:"模型",agent:"角色","goal-step":"步骤"};
  const number=n=>n.toLocaleString("zh-CN");
  const percent=(a,b)=>b?(100*a/b).toFixed(1)+"%":"—";
  const value=(row,field="total")=>row.reported?number(row[field]):"—";
  const interval=b=>b.start===b.end?date(b.start):date(b.start)+" 至 "+date(b.end);
  const rangeLabel=b=>interval(b)+" · "+(b.reported?
    "输入 "+number(b.input)+" · 输出 "+number(b.output)+" · 共 "+number(b.total):
    b.missing?"用量未记录":"暂无调用")+(b.reported && b.missing?" · 另有 "+number(b.missing)+" 次未记录":"");
  function node(tag,cls,text) {
    const n=document.createElement(tag);
    if(cls) n.className=cls;
    if(text!==undefined) n.textContent=text;
    return n;
  }
  function button(cls,label,onClick) {
    const b=node("button",cls,label);
    b.type="button";
    b.onclick=onClick;
    return b;
  }
  function open(goalID,historyPeriod) {
    if(window.ForgePages.current) return;
    const page=node("section");
    page.id="tokens-page";
    page.setAttribute("aria-labelledby","tokens-title");
    page.innerHTML=`
      <header class="dialog-title">
        <h2 id="tokens-title">Token 用量</h2>
        <button id="tokens-refresh" class="btn" type="button">刷新</button>
        <button id="tokens-export" class="btn" type="button" disabled>导出 JSON</button>
        <button id="tokens-close" type="button">返回</button>
      </header>
      <section id="tokens-goal" class="tu-panel" aria-labelledby="tokens-goal-title" hidden>
        <div class="tu-line">
          <h3 id="tokens-goal-title"></h3>
          <span id="tokens-goal-steps"></span>
        </div>
        <dl>
          <div><dt>步骤累计费用</dt><dd id="tokens-goal-cost"></dd></div>
          <div><dt>留存调用费用</dt><dd id="tokens-goal-retained"></dd></div>
          <div><dt>留存调用次数</dt><dd id="tokens-goal-calls"></dd></div>
        </dl>
        <p id="tokens-goal-note"></p>
        <details id="tokens-goal-milestones" hidden>
          <summary>按里程碑核对费用和 Token</summary>
          <p id="tokens-goal-milestone-note"></p>
          <ol id="tokens-goal-milestone-rows"></ol>
        </details>
        <details id="tokens-goal-breakdown">
          <summary>逐步核对费用和 Token</summary>
          <ol id="tokens-goal-rows"></ol>
        </details>
      </section>
      <div class="tu-switch" role="group" aria-label="用量视图">
        <button id="tokens-tab-detail" type="button" aria-pressed="true" aria-controls="tokens-content">调用明细</button>
        <button id="tokens-tab-history" type="button" aria-pressed="false" aria-controls="tokens-history">长期趋势</button>
      </div>
      <p id="tokens-loading" role="status"></p>
      <p id="tokens-error" role="alert" hidden></p>
      <section id="tokens-trace" class="tu-panel tu-line" aria-labelledby="tokens-trace-title" tabindex="-1" hidden>
        <div>
          <h3 id="tokens-trace-title"></h3>
          <p id="tokens-trace-note"></p>
        </div>
        <div class="tu-line">
          <button id="tokens-trace-back" type="button" class="btn">返回长期趋势</button>
          <button id="tokens-trace-clear" type="button" class="plain">退出追溯</button>
        </div>
        <dl id="tokens-trace-ledger" aria-label="追溯时段用量与费用，追加筛选前" hidden></dl>
      </section>
      <section id="tokens-history" aria-labelledby="tokens-tab-history" hidden></section>
      <div id="tokens-content" hidden>
        <section class="tu-filters" aria-label="筛选调用">
          <label>统计时段<select id="tokens-period">
            <option value="week">近 7 天</option><option value="today">今天</option>
            <option value="month">本月至今</option><option value="30">近 30 天</option>
            <option value="all">全部时间</option><option value="custom">自定义日期</option>
          </select></label>
          <label>仓库<select id="tokens-repo"></select></label>
          <label hidden><span id="tokens-goal-scope">目标步骤</span><select id="tokens-goal-step"></select></label>
          <label>调用范围<select id="tokens-kind">
            <option value="all">全部调用</option><option value="task">研发任务</option>
            <option value="planning">独立目标规划</option><option value="fallback">备用模型</option>
            <option value="failed">失败及中断</option><option value="missing">用量未记录</option>
          </select></label>
          <button type="button" class="plain" id="tokens-advanced" aria-controls="tokens-extra" aria-expanded="false">更多筛选</button>
          <button type="button" class="plain" id="tokens-reset">重置</button>
          <div id="tokens-dates" hidden>
            <label>开始日期（UTC）<input type="date" id="tokens-from"></label>
            <label>结束日期（UTC）<input type="date" id="tokens-to"></label>
          </div>
          <div id="tokens-extra" hidden>
            <label>计量方式<select id="tokens-meter">
              <option value="all">全部方式</option><option value="measured">仅实报</option>
              <option value="estimated">含估算的调用</option>
            </select></label>
            <label>服务商<select id="tokens-provider"></select></label>
            <label>服务商与模型<select id="tokens-model"></select></label>
            <label>阶段与角色<select id="tokens-agent"></select></label>
          </div>
        </section>
        <div class="tu-line tu-context">
          <span id="tokens-period-label"></span><span id="tokens-coverage" role="status"></span>
          <button id="tokens-roles-toggle" class="plain" type="button" aria-controls="tokens-roles" aria-expanded="false" hidden>对比上期角色用量</button>
          <button id="tokens-csv" class="plain" type="button" disabled aria-describedby="tokens-csv-note">导出逐笔 CSV</button>
        </div>
        <p id="tokens-csv-note" role="status" hidden></p>
        <p id="tokens-warning" hidden></p>
        <div id="tokens-results">
          <dl class="tu-stats">
            <div><dt>已记录 Token</dt><dd id="tokens-total"></dd><small id="tokens-compare"></small></div>
            <div><dt>输入 Token</dt><dd id="tokens-input"></dd><small id="tokens-input-share"></small></div>
            <div><dt>输出 Token</dt><dd id="tokens-output"></dd><small id="tokens-output-share"></small></div>
            <div><dt>单次平均 Token</dt><dd id="tokens-average"></dd><small id="tokens-cost"></small></div>
          </dl>
          <section id="tokens-roles" class="tu-panel" aria-labelledby="tokens-roles-title" hidden>
            <div class="tu-line">
              <h3 id="tokens-roles-title" tabindex="-1">角色对比</h3>
              <select id="tokens-roles-metric" aria-label="角色对比指标">
                <option value="total">总 Token</option><option value="cost">记账费用</option><option value="calls">调用次数</option>
              </select>
            </div>
            <p id="tokens-roles-range"></p>
            <p id="tokens-roles-note" role="status"></p>
            <table aria-labelledby="tokens-roles-title" aria-describedby="tokens-roles-range tokens-roles-note">
              <thead><tr><th scope="col">阶段与角色</th><th scope="col">上期</th><th scope="col">本期</th><th scope="col">变化</th></tr></thead>
              <tbody id="tokens-roles-rows"></tbody>
            </table>
            <nav id="tokens-roles-pager" aria-label="角色对比翻页"></nav>
          </section>
          <section id="tokens-trend" class="tu-panel" aria-labelledby="tokens-trend-title">
            <div class="tu-line"><h3 id="tokens-trend-title">用量趋势</h3>
              <div class="tu-legend"><span>输入</span><span>输出</span></div>
            </div>
            <div id="tokens-chart" role="group" aria-label="用量趋势，选择日期查看该时段"></div>
            <div class="tu-line"><span id="tokens-point"></span>
              <button id="tokens-return" type="button" class="plain" hidden>返回原时段</button>
            </div>
          </section>
          <dl class="tu-cache">
            <div><dt>缓存读取</dt><dd id="tokens-read"></dd></div>
            <div><dt>缓存写入</dt><dd id="tokens-write"></dd></div>
            <div><dt>已知缓存读取占输入</dt><dd id="tokens-share"></dd></div>
            <div><dt>缓存统计口径</dt><dd id="tokens-cache-note"></dd></div>
          </dl>
          <p id="tokens-empty" hidden></p>
          <div id="tokens-breakdown">
            <section class="tu-panel" aria-labelledby="tokens-rank">
              <div class="tu-line"><h3 id="tokens-rank">用量排行</h3>
                <select id="tokens-group" aria-label="用量分组">
                  <option value="model">按模型</option><option value="agent">按角色</option>
                  <option value="repo">按仓库</option><option value="provider">按服务商</option>
                  <option value="task">按任务</option>
                </select>
                <select id="tokens-sort" aria-label="排行依据">
                  <option value="total">总 Token</option><option value="input">输入</option>
                  <option value="output">输出</option><option value="read">缓存读取</option>
                  <option value="write">缓存写入</option><option value="calls">调用次数</option><option value="cost">记账费用</option>
                </select>
              </div>
              <p id="tokens-cost-basis" hidden></p>
              <div id="tokens-groups"></div>
              <nav id="tokens-group-pager" aria-label="用量排行翻页"></nav>
            </section>
            <section class="tu-panel" id="tokens-detail" aria-labelledby="tokens-name">
              <h3 id="tokens-name" tabindex="-1"></h3>
              <p id="tokens-detail-summary"></p>
              <ol id="tokens-calls"></ol>
              <nav id="tokens-call-pager" aria-label="调用明细翻页"></nav>
            </section>
          </div>
          <p id="tokens-notes"></p>
        </div>
      </div>`;
    const el=id=>page.querySelector("#tokens-"+id);
    const set=(id,text)=>{el(id).textContent=text;};
    const size=6;
    let s,active,result,selected,groupStart,callStart,back,validated,csvCheck;
    let longTerm=false,returning=false,trace,historyTag,ledger,goalLedger,compareRoles=false;
    const history=window.ForgeTokenHistory(el("history"),(error,canExport)=>{
      set("error",error);
      el("error").hidden=!error;
      el("export").disabled=!canExport;
    },target=>{
      if(page.open && longTerm && !active) switchView(false,{...target,tag:historyTag});
    },historyPeriod,bindRankCSV);
    const choices=new Map();
    const selectors=goalID?[...dimensions,"goal-step"]:dimensions;
    function filters() {
      const selected=Object.fromEntries(dimensions.filter(k=>el(k).value.startsWith(":"))
        .map(k=>[k,el(k).value.slice(1)]));
      const step=el("goal-step").value;
      if(step.startsWith(":")) selected.task=step.slice(1);
      if(step.startsWith("@")) selected.milestone=step.slice(1);
      return selected;
    }
    function options(key,items,prior=choices.get(key)||"") {
      const select=el(key),provider=el("provider").value;
      const candidates=key!=="model"?Array.from(items):provider==="!"?[]:
        modelOptions(items,provider?provider.slice(1):undefined);
      candidates.sort((a,b)=>a[1].localeCompare(b[1],"zh-CN"));
      select.replaceChildren(new Option("全部"+labels[key],""),...candidates.map(([k,v])=>new Option(v,":"+k)));
      restoreChoice(key,prior);
    }
    function restoreChoice(key,prior) {
      const select=el(key);
      select.value=prior;
      if(prior && !select.value) {
        const missing=new Option("原筛选不可用，请重新选择","!");
        missing.disabled=true;
        select.add(missing);
        select.value="!";
        if(key!=="repo" && key!=="goal-step") el("extra").hidden=false;
      }
    }
    function pager(target,start,total,change) {
      const box=el(target);
      box.replaceChildren();
      box.hidden=total<=size;
      if(box.hidden) return;
      const prev=button("btn","上页",()=>change(start-size)),next=button("btn","下页",()=>change(start+size));
      prev.disabled=!start;
      next.disabled=start+size>=total;
      box.append(prev,node("span","",(start/size+1)+" / "+Math.ceil(total/size)),next);
    }
    function showCalls() {
      const r=result.ranked[selected];
      if(!r) return;
      set("name",r.name);
      const field=el("sort").value;
      const metric=el("sort").selectedOptions[0].textContent;
      const order=field==="calls"?"按时间倒序":field==="cost"?"按费用降序":"按"+metric+"降序";
      const component=["input","output","read","write"].includes(field);
      set("detail-summary",number(r.calls)+" 次调用 · "+(r.reported?number(r.total)+" Token":"用量未记录")+" · "+usd(r.cost,r.calls)+" · "+order);
      el("calls").replaceChildren(...r.rows.slice(callStart,callStart+size).map(c=>{
        const li=node("li"),top=node("div","tu-line"),meta=node("div","tu-meta");
        const used=c.input+c.output, total=used?number(used)+" Token":"用量未记录";
        const amount=callMetric(c,field);
        const primary=component?metric+" "+(amount===null?"—":number(amount)):total;
        top.append(node("strong","",s.agents.get(c.agent)),node("b","",primary));
        const flags=[c.rejected?"要求修改":({ok:"成功",failed:"失败",interrupted:"中断"})[c.status]];
        if(c.fallback) flags.push("备用");
        if(c.estimated) flags.push(used?"含估算":"费用估算");
        if(c.task===null) flags.push("独立目标规划");
        const when=new Date(c.at).toISOString().slice(0,19).replace("T"," ");
        meta.append(node("span","",when+" UTC · "+flags.join(" · ")+" · "+usd(c.cost_usd)));
        if(c.task!==null && state?.tasks?.some(t=>t.id===c.task)) {
          meta.append(button("plain","任务 "+c.task.slice(0,8),()=>{
            if(state?.tasks?.some(t=>t.id===c.task)) window.openPilotTask(c.task);
            else notify("任务已不可用，请刷新 Token 用量。",true);
          }));
        } else if(c.task!==null) meta.append(node("span","","任务 "+c.task.slice(0,8)));
        li.append(top,node("span","tu-sub",s.models.get(c.model)+" · "+c.repo+(component?" · "+total:"")));
        if(used) {
          const usage=node("span","tu-sub tu-usage");
          usage.append(node("span","","输入 "+number(c.input)),node("span","","输出 "+number(c.output)));
          if(c.cacheReported) usage.append(node("span","","缓存读 / 写 "+number(c.read)+" / "+number(c.write)));
          li.append(usage);
        }
        li.append(meta);
        return li;
      }));
      pager("call-pager",callStart,r.calls,n=>{callStart=n;showCalls();el("name").focus();});
    }
    function choose(index,jump) {
      selected=index;
      callStart=0;
      result.ranked[index].rows.sort(callOrder(el("sort").value));
      for(const item of el("groups").children) item.setAttribute("aria-pressed",String(+item.dataset.tokenGroup===index));
      showCalls();
      if(jump && matchMedia("(max-width:820px)").matches) el("name").focus();
    }
    function groups(start=0) {
      groupStart=start;
      const field=el("sort").value;
      const byCost=field==="cost";
      // Cost order is descending, so the second group tells us whether
      // more than one group contributed a nonzero charge across all pages.
      const split=byCost && result.ranked[1]?.cost>0;
      set("rank",byCost?"费用排行":"用量排行");
      el("cost-basis").hidden=!byCost;
      set("cost-basis",byCost?"筛选后留存费用 "+usd(result.total.cost,result.total.calls)+
        (result.total.cost?" · 占比按此金额计算":" · 合计为零，无费用占比")+
        (result.total.estimated?" · 含 "+number(result.total.estimated)+" 次估算":""):"");
      el("groups").replaceChildren(...result.ranked.slice(start,start+size).map((r,i)=>{
        const index=start+i;
        const b=button("tu-group","",()=>choose(index,true));
        b.dataset.tokenGroup=index;
        b.setAttribute("aria-controls","tokens-detail");
        const line=node("div","tu-line"),bar=node("meter");
        const known=hasMetric(r,field);
        line.append(node("strong","",r.name),node("b","",byCost?usd(r.cost,r.calls):known?number(r[field]):"—"));
        bar.min=0;bar.max=result.total[field]||1;bar.value=r[field];
        bar.hidden=!known || !result.total[field];
        bar.setAttribute("aria-label",el("sort").selectedOptions[0].textContent+"占比");
        const share=byCost?costShare(r.cost,result.total.cost,split):known?percent(r[field],result.total[field]):"—";
        if(!bar.hidden) bar.setAttribute("aria-valuetext",share);
        const sub=node("div","tu-line");
        const usage=byCost && !r.reported?"用量未记录":"输入 "+value(r,"input")+" · 输出 "+value(r,"output");
        sub.append(node("span","",usage+(byCost && r.estimated?" · 含估算":"")),
          node("span","",number(r.calls)+" 次 · "+share));
        b.append(line,bar,sub);
        return b;
      }));
      pager("group-pager",groupStart,result.ranked.length,n=>{groups(n);el("groups").firstChild.focus();});
      if(result.ranked.length) choose(start,false);
    }
    function roleComparison() {
      const expanded=compareRoles && !!result?.roles?.length;
      el("roles-toggle").setAttribute("aria-expanded",String(expanded));
      set("roles-toggle",expanded?"收起角色对比":"对比上期角色用量");
      el("roles").hidden=!expanded;
      if(!expanded) return;
      const snapshot=result;
      const {start,span,incomplete,roles}=snapshot,metric=el("roles-metric").value;
      const cost=metric==="cost",tokens=metric==="total";
      const format=(n,calls)=>cost?usd(n,calls):number(n);
      function period(row) {
        if(!row.calls) return incomplete?"无留存":"无调用";
        if(tokens && !row.reported) return "—";
        return format(row[metric],row.calls);
      }
      function evaluate({name,current:a,previous:b}) {
        const notes=[];
        if(!a.calls || !b.calls) notes.push(a.calls?"仅本期有记录":"仅上期有记录");
        if(a.missing || b.missing) notes.push(number(a.missing+b.missing)+" 次用量缺报");
        if(a.estimated || b.estimated) notes.push(number(a.estimated+b.estimated)+" 次含估算");
        // A booked charge can be available without a token count. Call
        // counts stay meaningful when an estimate replaces a receipt.
        const comparable=!incomplete && !(tokens && (a.missing || b.missing)) &&
          !(metric!=="calls" && (a.estimated || b.estimated));
        const n=a.calls+b.calls;
        const diff=cost?window.ForgeReportData.costChange(a.cost,b.cost,n):a[metric]-b[metric];
        return {name,a,b,n,notes,comparable,diff};
      }
      const ordered=roles.map(evaluate).sort((x,y)=>Number(y.comparable)-Number(x.comparable) ||
        (x.comparable && Math.abs(y.diff)-Math.abs(x.diff)) ||
        Math.max(y.a[metric],y.b[metric])-Math.max(x.a[metric],x.b[metric]) || x.name.localeCompare(y.name,"zh-CN"));
      const previous=interval({start:start-span,end:start-1});
      set("roles-range","上期 "+previous+" · 本期 "+interval(snapshot)+" · UTC");
      const hint=incomplete?"部分历史明细可能缺失。仅列两期留存值，按两期较高值排列，不计算差额。":
        "按变化幅度排列。"+(tokens?"缺报或含估算的角色不计算 Token 差额。":
          cost?"费用含未报告用量的调用，含估算的角色不计算费用差额。":"按已结算的留存调用计数，包含失败及中断。");
      set("roles-note",number(ordered.length)+" 个角色 · "+hint);
      function show(offset) {
        if(snapshot!==result || !compareRoles || metric!==el("roles-metric").value) return;
        el("roles-rows").replaceChildren(...ordered.slice(offset,offset+size).map(({name,a,b,n,notes,comparable,diff})=>{
          const row=node("tr"),title=node("th","",name);
          title.scope="row";
          if(notes.length) title.append(node("small","",notes.join(" · ")));
          const sign=diff>0?"+":diff<0?"−":"";
          const change=comparable?sign+format(Math.abs(diff),n):"—";
          row.append(title,node("td","",period(b)),node("td","",period(a)),
            node("td",comparable && diff?(diff>0?"tu-gain":"tu-drop"):"",change));
          return row;
        }));
        pager("roles-pager",offset,ordered.length,next=>{
          show(next);
          el("roles-title").focus();
        });
      }
      show(0);
    }
    function chart() {
      const {bins,width,span,total}=result;
      const high=Math.max(1,...bins.map(b=>b.total));
      const peak=bins.find(b=>b.total===high);
      set("trend-title",width===1?"每日用量":width+" 天一组");
      const caption=peak?"峰值 · "+rangeLabel(peak):"没有可绘制的用量";
      el("chart").classList.toggle("tu-week",bins.length<=7);
      set("point",caption);
      el("return").hidden=!back;
      el("trend").hidden=!total.reported && !back;
      el("chart").replaceChildren(...bins.map((b,i)=>{
        const label=rangeLabel(b);
        const item=button("tu-day","",()=>{
          if(span===1) return;
          back??=[el("period").value,el("from").value,el("to").value,i];
          el("period").value="custom";
          el("from").value=date(b.start);
          el("to").value=date(b.end);
          render();
          el("return").focus({preventScroll:true});
        });
        item.setAttribute("aria-label",label);
        item.title=label;
        item.disabled=span===1;
        const svg=document.createElementNS("http://www.w3.org/2000/svg","svg");
        svg.setAttribute("viewBox","0 0 10 100");
        svg.setAttribute("preserveAspectRatio","none");
        svg.setAttribute("aria-hidden","true");
        for(const field of ["input","output"]) {
          const rect=document.createElementNS(svg.namespaceURI,"rect");
          rect.setAttribute("class","tu-"+field);
          rect.setAttribute("width","10");
          rect.setAttribute("height",String(100*b[field]/high));
          rect.setAttribute("y",String(100-100*(field==="input"?b.input:b.total)/high));
          svg.append(rect);
        }
        const tick=node("span","",date(b.start).slice(5));
        if(bins.length>7 && i && i!==bins.length-1 && (i%Math.ceil(bins.length/6)!==0 || bins.length-1-i<Math.ceil(bins.length/6))) tick.className="tu-skip";
        if(bins.length<=7 && b.reported && b.total<=99999999) item.append(node("b","tu-amount",number(b.total)));
        item.append(svg,tick);
        item.onfocus=item.onmouseenter=()=>set("point",label);
        item.onblur=item.onmouseleave=()=>set("point",caption);
        return item;
      }));
    }
    function toggleFilters() {
      el("advanced").setAttribute("aria-expanded",String(!el("extra").hidden));
      const fine=dimensions.slice(1).filter(k=>el(k).value).length+Number(el("meter").value!=="all");
      set("advanced",(el("extra").hidden?"更多筛选":"收起筛选")+(fine?" ("+fine+")":""));
    }
    function cancelCSV() {
      csvCheck?.abort();
      csvCheck=undefined;
    }
    function clearResults() {
      cancelCSV();
      el("csv").disabled=true;
      set("csv","导出逐笔 CSV");
      el("csv-note").hidden=true;
      set("csv-note","");
      result=undefined;
      el("roles").hidden=el("roles-toggle").hidden=true;
      el("roles-toggle").setAttribute("aria-expanded","false");
      for(const id of ["roles-rows","roles-range","roles-note","roles-pager"]) el(id).replaceChildren();
      el("export").disabled=true;
      el("results").hidden=true;
      el("warning").hidden=true;
      for(const id of ["groups","calls","chart","name","detail-summary","warning","point","coverage",
        "group-pager","call-pager","period-label","total","input","output","average","compare","input-share","cost-basis",
        "output-share","cost","read","write","share","cache-note","empty","notes","trend-title"]) el(id).replaceChildren();
    }
    function showTrace(tag) {
      const scope=trace.kind==="task"?"研发任务":trace.kind==="planning"?"独立目标规划":"全部来源";
      const period=trace.from===trace.to?trace.from:trace.from+" 至 "+trace.to;
      const repo=trace.repo?s.repos.get(trace.repo.toLowerCase()):"全部仓库";
      set("trace-title",period+" UTC · "+repo+" · "+scope);
      // Report and history are authorized separately. Only cite archive
      // counts from the same scope and state generation as the new report.
      const matches=tag && tag===trace.tag && trace.planning===s.planning &&
        trace.calls-trace.archived===s.calls.length;
      ledger=traceTotals(s,trace,tag);
      const entries=el("trace-ledger");
      let extra="";
      if(ledger) {
        for(const [key,title] of [["period","整期"],["retained","留存明细"],["archived","已归档"]]) {
          const item=ledger[key], n=item.input+item.output;
          const group=node("div");
          group.append(node("dt","",title+" · "+number(item.calls)+" 次"),
            node("dd","",n || !item.calls?number(n)+" Token":"用量未记录"),
            node("dd","",usd(item.cost_usd,item.calls)));
          entries.append(group);
        }
        entries.hidden=false;
        extra="下方筛选仅影响留存明细。";
        if(trace.estimated) extra+="整期含 "+number(trace.estimated)+" 次费用估算。";
        if(trace.missing) extra+=number(trace.missing)+" 次未记录用量。";
      } else if(matches) {
        extra=trace.partial?"长期趋势可能不完整，暂不对账。":
          trace.archived && !trace.archived_usage?"历史数据缺少归档金额与用量，暂不对账。":
          "分期与明细未能对上，请返回趋势刷新。";
      }
      set("trace-note","时段内留存 "+number(s.calls.length)+" 次调用。"+
        (matches?(trace.archived?"另有 "+number(trace.archived)+" 次已归档，仅计入长期趋势。":""):
          "以本次读取为准，归档数量请返回趋势核对。")+extra);
      el("trace").hidden=false;
    }
    // A restored filter must select exactly the same immutable tasks. Never
    // use an old name to reconstruct a group missing from the new snapshot.
    function members(snapshot,choice) {
      return [...snapshot.milestones].filter(([,name])=>name===choice.slice(1)).map(([task])=>task).join(",");
    }
    function goalOptions(steps,milestones) {
      const select=el("goal-step");
      select.replaceChildren(new Option("全部步骤",""));
      set("goal-scope",milestones.length?"里程碑或步骤":"目标步骤");
      function group(title) {
        const list=node("optgroup");
        list.label=title;
        select.append(list);
        return list;
      }
      if(milestones.length) {
        const list=group("里程碑");
        for(const {name} of milestones) list.append(new Option(name,"@"+name));
      }
      const list=milestones.length?group("单个步骤"):select;
      for(const {step,task} of steps) list.append(new Option("步骤 "+step+" · "+task,":"+task));
      const prior=choices.get("goal-step")||"";
      const changed=prior.startsWith("@") && choices.get("members")!==members(s,prior);
      restoreChoice("goal-step",changed?"!":prior);
    }
    function showGoal() {
      const {goal}=s;
      goalLedger=window.ForgeTokenData.goalTotals(s);
      const {retained,steps,milestones=[]}=goalLedger;
      goalOptions(steps,milestones);
      set("goal-title",goal.repo+" · 目标 "+goal.id);
      set("goal-steps",number(goal.step_count)+" 个步骤");
      set("goal-cost",usd(goal.cost_usd,retained.calls));
      set("goal-retained",usd(retained.cost,retained.calls));
      set("goal-calls",number(retained.calls));
      const gap=window.ForgeReportData.costChange(goal.cost_usd,retained.cost,retained.calls);
      const limits=m=>(m.missing?" · "+number(m.missing)+" 次用量未记录":"")+
        (m.estimated?" · "+number(m.estimated)+" 次估算":"");
      set("goal-note","含归档步骤，不含独立规划。下方筛选仅影响留存明细。"+
        (retained.missing || retained.estimated?"留存调用"+limits(retained)+"。":"")+
        (costMismatch(goal.cost_usd,retained.cost,retained.calls)?
          "两项费用差额 "+usd(Math.abs(gap),retained.calls)+"，可逐步核对。":""));
      function ledgerRow({step,task,name,steps:indices,cost_usd,retained:m}) {
        const row=node("li");
        const mismatch=costMismatch(cost_usd,m.cost,m.calls);
        const title=node("div");
        if(name) {
          const view=button("plain",name,()=>{
            el("goal-step").value="@"+name;
            render();
            el("goal-step").focus();
          });
          view.setAttribute("aria-label","筛选里程碑 "+name);
          title.append(view,node("small","","步骤 "+indices.join("、")));
        } else {
          title.append(node("strong","","步骤 "+step),node("small","",task));
        }
        const usage=m.calls?(m.reported?number(m.total)+" Token":"用量未记录"):"无留存调用";
        row.append(title,node("span","","累计 "+usd(cost_usd,m.calls)),
          node("span",mismatch?"tu-different":"","留存 "+usd(m.cost,m.calls)+(mismatch?" · 有差额":"")),
          node("span","",usage+(m.calls?" · "+number(m.calls)+" 次":"")+limits(m)));
        return row;
      }
      el("goal-rows").replaceChildren(...steps.map(ledgerRow));
      el("goal-milestones").hidden=!milestones.length;
      if(milestones.length) {
        set("goal-milestone-note","点名称筛选留存明细。里程碑覆盖 "+number(s.milestones.size)+" / "+number(steps.length)+
          " 个步骤。"+(s.milestones.size===steps.length?"":"其余步骤仍计入目标总量。"));
        el("goal-milestone-rows").replaceChildren(...milestones.map(ledgerRow));
      }
      el("goal").hidden=false;
    }
    function bookedOnly() {
      return goalID && s && !s.demo && s.goal.cost_usd>0 && goalLedger?.retained.calls===0 &&
        el("period").value==="all" && el("kind").value==="all" && el("meter").value==="all" &&
        selectors.slice(1).every(key=>!el(key).value);
    }
    function render() {
      if(!s) return;
      clearResults();
      el("error").hidden=true;
      if(goalLedger?.milestones) {
        const value=el("goal-step").value;
        el("goal-milestone-rows").querySelectorAll("button").forEach(button=>{
          button.setAttribute("aria-current",String(value==="@"+button.textContent));
        });
      }
      el("dates").hidden=!!trace || el("period").value!=="custom";
      toggleFilters();
      const missing=selectors.find(key=>el(key).value==="!");
      const range=bounds(s,el("period").value,el("from").value,el("to").value);
      if(missing || !range) {
        set("error",missing==="model" && el("provider").value?
          "原模型在当前服务商下不可用，请重新选择模型或重置筛选。":
          missing==="goal-step"?"原步骤或里程碑已变化，请重新选择或重置。":
          missing?"原"+labels[missing]+"筛选已不可用，请重新选择或重置。":
          "请填写有效的起止日期，最晚可选 "+date(s.end)+"。");
        el("error").hidden=false;
        return;
      }
      // A history trace contains only the chosen bin. Its truncated
      // receipts cannot establish that the previous period had no calls.
      const canCompare=!trace && !s.demo && el("period").value!=="all" &&
        range.start-(range.end-range.start+1)>=window.ForgeReportData.day("0001-01-01");
      const selection=filters();
      try {
        result=analyze(s,{...range,compareRoles:canCompare && compareRoles,filters:selection,kind:el("kind").value,meter:el("meter").value,
          group:el("group").value,sort:el("sort").value});
      } catch {
        set("error","无法精确汇总用量，请核对源记录。");
        el("error").hidden=false;
        return;
      }
      const {total:m,previous:p,incomplete}=result;
      el("roles-toggle").hidden=!canCompare || !(m.calls || p.calls);
      roleComparison();
      const selectedScope=selection.milestone?goalLedger.milestones.find(g=>g.name===selection.milestone):
        selection.task && goalLedger.steps[s.steps.get(selection.task)-1];
      const scopeName=selectedScope && (selectedScope.name?"里程碑 "+selectedScope.name:"步骤 "+selectedScope.step);
      set("period-label",(scopeName?scopeName+" · ":"")+interval(range)+" · UTC");
      set("coverage",s.demo?"演示环境 · 模拟调用不计入用量":
        "已记录用量 "+number(m.reported)+" / "+number(m.calls)+" 次 · "+number(m.missing)+" 次未记录");
      const warnings=[];
      if(bookedOnly()) warnings.push("此目标有累计费用，未留存调用明细。导出的步骤对账包含累计费用，无法还原 Token 数或调用日期。");
      if(m.estimatedCallTokens) warnings.push("总量和单次平均值含估算。带估算标记的调用共计 "+number(m.estimatedCallTokens)+" Token。");
      if(m.missing) warnings.push("未记录用量的调用仍可能产生费用，计算单次平均值时已排除这些调用。");
      if(m.invalidCache) warnings.push("有 "+m.invalidCache+" 次缓存拆分无效，仅计入原始输入和输出。");
      if(incomplete) warnings.push("部分历史记录可能缺失，统计仅覆盖留存明细。");
      if(!s.demo && !s.planning && !goalID) warnings.push("当前权限范围不含独立目标规划记录。");
      el("warning").hidden=!warnings.length;
      set("warning",warnings.join(""));
      for(const id of ["total","input","output"]) set(id,value(m,id));
      set("average",m.reported?number(Math.round(m.total/m.reported)):"—");
      set("cost",m.calls?"时段费用 "+usd(m.cost,m.calls)+(m.estimated?" · 含 "+m.estimated+" 次估算":""):"仅按有用量的调用计算");
      for(const field of ["input","output"]) set(field+"-share","占总量 "+percent(m[field],m.total));
      set("compare",p.total && m.reported && !p.missing && !m.missing && !p.estimated && !m.estimated && !incomplete?
        "较前 "+result.span+" 天 "+(m.total>=p.total?"+":"")+percent(m.total-p.total,p.total):
        p.estimated && !m.estimated?"上期含估算，未作比较":"输入与输出之和");
      for(const field of ["read","write"]) set(field,m.cacheReported?number(m[field]):"—");
      set("share",m.cacheReported?percent(m.read,m.input):"—");
      set("cache-note",m.cacheReported?number(m.cacheReported)+" / "+number(m.reported)+
        " 次有拆分，读写均已含在输入中。":"没有可用的缓存拆分记录。");
      el("empty").hidden=!!m.calls;
      set("empty",trace && !s.calls.length?"此时段已无可见的留存明细，请返回长期趋势核对归档情况。":
        bookedOnly()?"可导出步骤对账，留存区间与模型排行没有数据。":
        s.demo?"演示环境的模拟调用不产生实际 Token 用量。":
        selectedScope && !selectedScope.retained.calls?scopeName+" 暂无留存调用。累计费用 "+usd(selectedScope.cost_usd)+"。":
        "当前范围没有匹配的实仓调用，请调整时段或筛选条件。");
      el("breakdown").hidden=!m.calls;
      set("notes",goalID?"按 UTC 记账日汇总，每个步骤最多保留 100 条调用。已移出明细的调用不再按模型分摊。":
        "按 UTC 记账日汇总，每个任务最多保留 100 条调用，独立规划最多保留 64 条。"+
        "费用包含所选范围内未记录用量的调用。统计不包含运行中的独立规划，实际费用以服务商账单为准。");
      el("results").hidden=false;
      chart();
      groups();
      el("export").disabled=!m.calls && !bookedOnly();
      el("csv").disabled=!m.calls || !validated;
      if(m.calls) {
        set("csv","导出逐笔 CSV（"+number(m.calls)+" 条）");
        if(!validated) csvNote("无法验证数据版本，逐笔导出需要服务端返回 ETag。");
      }
    }
    function clear() {
      validated=undefined;
      historyTag=undefined;
      ledger=undefined;
      el("trace-ledger").hidden=true;
      el("trace-ledger").replaceChildren();
      const choice=el("goal-step").value;
      if(s && choice.startsWith("@")) choices.set("members",members(s,choice));
      s=undefined;
      el("content").hidden=true;
      el("goal").hidden=true;
      goalLedger=undefined;
      el("goal-rows").replaceChildren();
      el("goal-milestones").hidden=true;
      el("goal-milestones").open=false;
      el("goal-milestone-rows").replaceChildren();
      set("goal-milestone-note","");
      el("goal-breakdown").open=false;
      for(const key of ["title","steps","cost","retained","calls","note"]) set("goal-"+key,"");
      el("trace").hidden=true;
      set("trace-title","");
      set("trace-note","");
      clearResults();
      history.clear();
      set("error","");
      for(const key of selectors) {
        if(el(key).options.length) choices.set(key,el(key).value);
        el(key).replaceChildren();
      }
    }
    function resetRanking() {
      el("group").value=goalID?"task":"model";
      const metric=trace?.metric;
      el("sort").value=metric==="cost_usd"?"cost":metric && metric!=="tokens"?metric:"total";
    }
    function resetScope() {
      choices.clear();
      for(const key of dimensions) el(key).replaceChildren();
      if(trace?.repo) choices.set("repo",":"+trace.repo);
      el("period").value=trace?"custom":"week";
      el("period").disabled=!!trace;
      el("repo").disabled=!!trace?.repo;
      el("from").value=trace?.from||"";
      el("to").value=trace?.to||"";
      el("kind").value=trace?.kind||"all";
      for(const option of el("kind").options) {
        // Allow further filtering without silently switching sources.
        const fixed=trace && trace.kind!=="all";
        option.disabled=!!fixed && (["task","planning","all"].includes(option.value) && option.value!==trace.kind ||
          trace.kind==="planning" && option.value==="fallback");
      }
      el("meter").selectedIndex=0;
      resetRanking();
      el("extra").hidden=true;
      back=undefined;
    }
    function switchView(showHistory,target) {
      if(goalID) return;
      returning=showHistory && !!trace;
      const changeScope=trace || target;
      trace=target;
      if(changeScope) resetScope();
      longTerm=showHistory;
      el("tab-detail").setAttribute("aria-pressed",String(!longTerm));
      el("tab-history").setAttribute("aria-pressed",String(longTerm));
      load(!!target);
    }
    async function load(entering=false) {
      active?.abort();
      const controller=active=new AbortController();
      const path=longTerm?"tokens/history":"state?view=usage"+(goalID?"&goal="+goalID:"");
      // Clear the page immediately. Only the same tab's in-flight request
      // may reuse its prior data, after a matching, authenticated 304.
      const prior=validated?.path===path?validated:undefined;
      clear();
      el("refresh").disabled=true;
      set("loading",longTerm?"正在读取授权范围内的长期用量…":"正在读取授权范围内的调用记录…");
      el("loading").hidden=false;
      el("error").hidden=true;
      try {
        const {data,etag,tag}=goalID ? await readGoalUsage(goalID,controller.signal,prior) :
          longTerm ? await resource(path,undefined,controller.signal,prior) : await readUsage(controller.signal,prior);
        if(!page.open || active!==controller) return;
        if(etag) validated={path,etag,data};
        if(longTerm) {
          historyTag=tag;
          history.show(data,returning);
          returning=false;
          return;
        }
        s=trace?retained(data,trace):data;
        if(!s) {
          validated=undefined;
          set("error","原时段、仓库或规划权限已不可用，请返回长期趋势重新选择。");
          el("error").hidden=false;
          return;
        }
        if(goalID) choices.set("repo",":"+s.goal.repo);
        if(trace?.repo) choices.set("repo",":"+s.repos.get(trace.repo.toLowerCase()));
        options("repo",new Map([...s.repos.values()].map(name=>[name,name])));
        for(const key of dimensions.slice(1)) options(key,s[key+"s"]);
        el("to").max=el("from").max=date(s.end);
        if(!el("to").value && el("period").value!=="custom") {
          el("from").value=date(s.end-6);
          el("to").value=date(s.end);
        }
        el("content").hidden=false;
        if(goalID) showGoal();
        if(trace) showTrace(tag);
        render();
      } catch(err) {
        if(!page.open || active!==controller) return;
        clear();
        set("error",err===malformed?"Token 数据不完整，请检查服务版本后刷新。":
          goalID && err.status===404?"目标不存在或已不可见，请返回长期目标。":
          err.status===403?"当前身份无权读取报告。":"暂时无法读取用量，请刷新重试。");
        el("error").hidden=false;
      } finally {
        if(active===controller) {
          active=undefined;
          el("refresh").disabled=false;
          el("loading").hidden=true;
          if(trace && !s) {
            set("trace-title","留存明细不可用");
            el("trace").hidden=false;
          }
          if(entering) el("trace").focus();
        }
      }
    }
    function details() {
      if(!result || !result.total.calls && !bookedOnly()) return;
      return {from:date(result.start),to:date(result.end),timezone:"UTC",snapshot:s.snapshot,
        ...(goalID?{goal:s.goal,goal_totals:goalLedger}:{}),
        ...(trace?{trace:{from:trace.from,to:trace.to,repo:trace.repo?s.repos.get(trace.repo.toLowerCase()):"",kind:trace.kind},
          trace_note:"追加筛选前，"+el("trace-note").textContent+"导出统计仅包含筛选后的留存调用。"}:{}),
        ...(ledger?{trace_totals:ledger}:{}),
        group:el("group").value,sort:el("sort").value,kind:el("kind").value,meter:el("meter").value,filters:filters(),warnings:el("warning").textContent,
        metrics:result.total,trend:result.bins.map(({start,end,...m})=>({from:date(start),to:date(end),...m})),
        groups:result.ranked.map(({key,rows,...entry})=>entry)};
    }
    function download(blob,name) {
      const a=node("a");
      a.href=URL.createObjectURL(blob);
      a.download=name;
      a.click();
      setTimeout(()=>URL.revokeObjectURL(a.href),1000);
    }
    el("export").onclick=()=>{
      const data=longTerm?history.exportData():details();
      if(!data) return;
      download(new Blob([JSON.stringify(data,null,2)+"\n"],{type:"application/json"}),
        "forgepilot-tokens-"+(longTerm?"history-":"")+data.from+"-"+data.to+".json");
    };
    function csvNote(message) {
      set("csv-note",message);
      el("csv-note").hidden=false;
    }
    function bindRankCSV(selection) {
      cancelCSV();
      if(!selection) return;
      const button=el("history-rank-csv"),message=el("history-rank-csv-note");
      const {report,bin,rows}=selection;
      const note=text=>{
        message.textContent=text;
        message.hidden=!text;
      };
      button.disabled=!rows.length || !validated;
      note(rows.length && !validated?"无法验证数据版本，仓库导出需要服务端返回 ETag。":"");
      button.onclick=function exportRanking() {
        if(!longTerm || !rows.length || !page.contains(button) || button.onclick!==exportRanking) return;
        return exportCSV(button,note,()=>{
          const {from,to}=bin || report;
          const parts=window.ForgeTokenData.repoCSV(report,bin,rows);
          download(new Blob(parts,{type:"text/csv;charset=utf-8"}),
            "forgepilot-token-repositories-"+from+"-"+to+".csv");
          note("已生成 "+number(rows.length)+" 个仓库的汇总，含归档。空白数值表示未知。");
        });
      };
    }
    async function exportCSV(button,note,generate) {
      if(!page.open || active || csvCheck || !validated || button.disabled) return;
      const controller=csvCheck=new AbortController();
      const prior=validated;
      button.disabled=true;
      note("正在核对当前权限和用量记录…");
      const current=()=>page.open && controller===csvCheck && validated===prior;
      function blocked(message) {
        clear();
        set("error",message);
        el("error").hidden=false;
      }
      try {
        // Only a matching authenticated 304 can authorize the exact rows
        // being viewed. A 200 may narrow the scope or remap label indices.
        const next=longTerm?await resource(prior.path,undefined,controller.signal,prior):
          goalID?await readGoalUsage(goalID,controller.signal,prior):await readUsage(controller.signal,prior);
        if(!current()) return;
        if(next.data!==prior.data || next.etag!==prior.etag) {
          blocked("用量记录或可见范围已变化。请刷新并核对筛选后再导出。");
          return;
        }
      } catch(err) {
        if(current()) blocked(err.status===403 || err.status===404 ?
          "当前身份无法读取这些用量记录，已取消导出。":"未能验证用量记录，请刷新后重试。");
        return;
      }
      try {
        generate();
      } catch {
        note("无法生成 CSV，请缩小日期范围后重试。");
      } finally {
        csvCheck=undefined;
        button.disabled=false;
      }
    }
    el("csv").onclick=()=>{
      if(longTerm || !result?.total.calls) return;
      return exportCSV(el("csv"),csvNote,()=>{
        const parts=window.ForgeTokenData.callCSV(s,result,el("sort").value);
        download(new Blob(parts,{type:"text/csv;charset=utf-8"}),
          "forgepilot-token-calls-"+date(result.start)+"-"+date(result.end)+".csv");
        csvNote("已生成 "+number(result.total.calls)+" 条留存调用。空白用量表示未知，缓存已计入输入。");
      });
    };
    for(const id of [...selectors,"group","kind","meter","sort","period","from","to"]) el(id).onchange=()=>{
      if(["period","from","to"].includes(id)) back=undefined;
      if(id==="provider") options("model",s.models,el("model").value);
      render();
    };
    el("reset").onclick=()=>{
      compareRoles=false;
      el("roles-metric").value="total";
      for(const id of [...selectors,"period","kind","meter"]) el(id).selectedIndex=0;
      resetRanking();
      if(goalID) {
        el("period").value="all";
        el("repo").value=":"+s.goal.repo;
      }
      if(trace) {
        el("period").value="custom";
        el("from").value=trace.from;
        el("to").value=trace.to;
        el("kind").value=trace.kind;
        if(trace.repo) el("repo").value=":"+s.repos.get(trace.repo.toLowerCase());
      }
      options("model",s.models,"");
      el("extra").hidden=true;
      back=undefined;
      render();
    };
    el("return").onclick=()=>{
      if(!back) return;
      const index=back[3];
      [el("period").value,el("from").value,el("to").value]=back;
      back=undefined;
      render();
      if(!trace) el("period").focus();
      else (el("trend").hidden ? el("trace") : el("chart").children[index] || el("trace")).focus();
    };
    el("roles-toggle").onclick=()=>{
      if(!result || el("roles-toggle").hidden) return;
      result.roles??=window.ForgeTokenData.roleTotals(s,{start:result.start,end:result.end,
        filters:filters(),kind:el("kind").value,meter:el("meter").value});
      compareRoles=!compareRoles;
      roleComparison();
      el("roles-toggle").focus({preventScroll:true});
    };
    el("roles-metric").onchange=roleComparison;
    el("advanced").onclick=()=>{
      el("extra").hidden=!el("extra").hidden;
      toggleFilters();
    };
    el("close").onclick=()=>page.close();
    el("refresh").onclick=()=>load();
    el("trace-back").onclick=()=>switchView(true);
    el("trace-clear").onclick=()=>switchView(false);
    for(const view of ["detail","history"]) el("tab-"+view).onclick=()=>{
      if(longTerm===(view==="history")) return;
      switchView(view==="history");
    };
    page.addEventListener("close",()=>{
      active?.abort();
      active=undefined;
      clear();
      page.remove();
    },{once:true});
    window.ForgePages.open(page);
    if(goalID) {
      set("title","目标用量");
      el("close").setAttribute("aria-label","返回长期目标");
      el("tab-detail").parentElement.hidden=true;
      el("period").value="all";
      el("repo").disabled=true;
      el("repo").parentElement.hidden=true;
      el("goal-step").parentElement.hidden=false;
      el("kind").querySelector('option[value="planning"]').remove();
      el("group").querySelector('option[value="repo"]').remove();
      resetRanking();
    }
    if(historyPeriod) switchView(true);
    else load();
  }
  window.ForgeTokens={open:period=>open(undefined,period==="today"?"1":period==="month"?"month":undefined),openGoal:id=>{
    if(typeof id==="string" && /^[0-9a-f]{16}$/.test(id)) open(id);
  }};
})();
