"use strict";
(() => {
  const {day,date,usd,addCost,costShare,malformed}=window.ForgeReportData;
  const counts=["calls","missing","estimated","failed","archived"];
  const fields=[...counts,"input","output","read","write"];
  const usageFields=["input","output","cost_usd"];
  const number=n=>n.toLocaleString("zh-CN");
  const amount=(r,k)=>r.calls>r.missing?number(r[k]):"—";
  function cacheAmount(r) {
    const read=available(r,"read"),write=available(r,"write");
    if(!read && !write) return "—";
    return (read?number(r.read):"—")+" / "+(write?number(r.write):"—");
  }
  function coverage({known,reported}) {
    if(!known) return "未知";
    const pct=100*reported/known;
    const rate=!reported?"0":reported===known?"100":pct<.1?"＜0.1":pct>99.9?"＞99.9":pct.toFixed(1);
    return number(reported)+" / "+number(known)+"（"+rate+"%）";
  }
  const defaults={period:"30",unit:"day",repo:"",kind:"all"};
  const metrics={tokens:"用量",input:"输入",output:"输出",read:"缓存读取",write:"缓存写入",cost_usd:"费用"};
  const cacheMetric=metric=>metric==="read" || metric==="write";
  function available(total,metric) {
    if(metric==="cost_usd") return total.cost_usd>0;
    // A legacy positive count is still useful, even when the number
    // of receipts with a cache breakdown is unknown.
    if(cacheMetric(metric)) return total[metric]>0 || total.cache_coverage.reported>0;
    return total.total>0;
  }
  function trend({total,series},preferred) {
    if(!total.total && !total.cost_usd) return {metric:null,key:null,peak:null};
    const metric=available(total,preferred)?preferred:total.total?"tokens":"cost_usd";
    const key=metric==="tokens"?"total":metric;
    // Never pick the first (possibly empty) date for an all-zero series.
    const peak=series.reduce((p,b)=>b[key]>(p?.[key]??0)?b:p,null);
    return {metric,key,peak};
  }
  function parseDay(text) {
    const n=day(text);
    if(!Number.isInteger(n) || date(n)!==text || text.startsWith("0000-")) throw malformed;
    return n;
  }
  function snapshot(raw) {
    if(raw?.view!=="token_history" || !["demo","live"].includes(raw.mode) ||
        typeof raw.planning!=="boolean" || typeof raw.partial!=="boolean" ||
        !Array.isArray(raw.rows) || (raw.mode==="demo" && raw.rows.length)) throw malformed;
    const first=parseDay(raw.from),last=parseDay(raw.day);
    if(first>last || last-first>=366) throw malformed;
    const seen=new Set(),repos=new Map();
    for(const r of raw.rows) {
      if(!r || typeof r.repo!=="string" || !r.repo.trim() || r.repo==="!" ||
          !(r.kind==="task" || (raw.planning && r.kind==="planning")) ||
          parseDay(r.day)<first || r.day>raw.day || !r.calls ||
          fields.some(k=>!Number.isSafeInteger(r[k]) || r[k]<0) || counts.some(k=>r[k]>r.calls) ||
          !Number.isFinite(r.cost_usd) || r.cost_usd<0 || r.read+r.write>r.input ||
          !Number.isSafeInteger(r.input+r.output) || r.input+r.output<r.calls-r.missing ||
          (r.missing===r.calls)!==(r.input+r.output===0)) throw malformed;
      if(Object.hasOwn(r,"archived_usage")) {
        const a=r.archived_usage;
        if(!r.archived || !a || typeof a!=="object" || Array.isArray(a) ||
            Object.keys(a).length!==usageFields.length || usageFields.some(k=>
              !Object.hasOwn(a,k) || !(k==="cost_usd"?Number.isFinite(a[k]):Number.isSafeInteger(a[k])) ||
              a[k]<0 || a[k]>r[k] || (r.archived===r.calls && a[k]!==r[k]))) throw malformed;
      }
      if(Object.hasOwn(r,"cache_coverage")) {
        const c=r.cache_coverage;
        if(!c || typeof c!=="object" || Array.isArray(c) || Object.keys(c).length!==2 ||
            !Number.isSafeInteger(c.known) || c.known<1 || c.known>r.calls-r.missing ||
            !Number.isSafeInteger(c.reported) || c.reported<0 || c.reported>Math.min(c.known,r.input) ||
            (c.known===r.calls-r.missing && !c.reported && r.read+r.write>0)) throw malformed;
      }
      const key=r.day+"/"+r.kind+"/"+r.repo;
      if(seen.has(key)) throw malformed;
      seen.add(key);
      // Keep storage keys exact. Like the detailed report, group only the
      // rows returned for this identity under the first visible spelling.
      const name=r.repo.toLowerCase();
      if(!repos.has(name)) repos.set(name,r.repo);
    }
    return {raw,first,last,repos};
  }
  function empty() {
    return {calls:0,missing:0,estimated:0,failed:0,archived:0,input:0,output:0,total:0,read:0,write:0,cost_usd:0,
      cache_coverage:{known:0,reported:0,unknown:0}};
  }
  function add(target,row) {
    // Once an older row lacks a split, later rows cannot make this period's
    // archived subtotal known. A row with no archived calls creates no gap.
    if(row.archived) {
      if(!row.archived_usage) delete target.archived_usage;
      else if(!target.archived) target.archived_usage={...row.archived_usage};
      else if(target.archived_usage) {
        target.archived_usage.input+=row.archived_usage.input;
        target.archived_usage.output+=row.archived_usage.output;
        addCost(target.archived_usage,"cost_usd",row.archived_usage.cost_usd);
      }
    }
    // Rolled-off calls already contribute to every metric. Cache tokens
    // likewise belong to input, not to a third category of tokens.
    for(const key of fields) {
      target[key]+=row[key];
      if(!Number.isSafeInteger(target[key])) throw malformed;
    }
    target.total=target.input+target.output;
    addCost(target,"cost_usd",row.cost_usd);
    // Older rows preserve token counts but cannot identify how many calls
    // supplied a cache split. Never infer a count from reads or writes.
    const c=target.cache_coverage;
    c.known+=row.cache_coverage?.known ?? 0;
    c.reported+=row.cache_coverage?.reported ?? 0;
    c.unknown=target.calls-target.missing-c.known;
    if(!Number.isSafeInteger(target.total) || !Number.isFinite(target.cost_usd)) throw malformed;
  }
  function summarize({raw,first,last,repos},choice,onRow) {
    const {period,unit,repo,kind}=choice;
    const requested=period==="month"?day(raw.day.slice(0,7)+"-01"):last-Number(period)+1;
    const start=Math.max(first,requested),total=empty(),series=[],bins=new Map();
    for(let d=start;d<=last;d++) {
      const stamp=date(d),prev=series.at(-1);
      if(unit==="day" || !prev || stamp.endsWith("-01")) series.push({from:stamp,to:stamp,...empty()});
      else prev.to=stamp;
      bins.set(stamp,series.at(-1));
    }
    for(const r of raw.rows) {
      const bin=bins.get(r.day);
      if(!bin || (repo && repos.get(r.repo.toLowerCase())!==repo) || (kind!=="all" && kind!==r.kind)) continue;
      add(bin,r);
      // Sum in source order. Regrouping floating-point costs by day or
      // month can otherwise change a displayed total at a rounding boundary.
      add(total,r);
      onRow?.(bin,r);
    }
    const {view,day:end,mode,planning,partial}=raw;
    return {view,mode,day:end,from:date(start),to:end,timezone:"UTC",planning,partial,...choice,
      clipped:requested<first,total,series};
  }
  // Keep the repository index out of exports and cost reconciliation. A
  // cursor move only needs the already filtered source rows for one bin.
  function rankedSummary(source,choice) {
    const period=new Map(),points=new Map();
    function collect(groups,r) {
      const repo=source.repos.get(r.repo.toLowerCase());
      if(!groups.has(repo)) groups.set(repo,{repo,...empty()});
      add(groups.get(repo),r);
    }
    const report=summarize(source,choice,(bin,r)=>{
      collect(period,r);
      if(!points.has(bin)) points.set(bin,[]);
      points.get(bin).push(r);
    });
    function rank(metric,point) {
      if(!Object.hasOwn(metrics,metric) || point && !report.series.includes(point)) throw malformed;
      const groups=point?new Map():period;
      if(point) for(const r of points.get(point) || []) collect(groups,r);
      const key=metric==="tokens"?"total":metric;
      const rows=Array.from(groups.values(),r=>{
        // A billed call may have no usage. A positive legacy cache count
        // is known, but its opposite field need not be a reported zero.
        const known=metric==="cost_usd" || available(r,metric);
        return {...r,value:known?r[key]:null};
      });
      rows.sort((a,b)=>(b.value??-1)-(a.value??-1) || a.repo.localeCompare(b.repo,"zh-CN"));
      const total=(point || report.total)[key],split=rows[1]?.value>0;
      for(const r of rows) r.share=r.value===null?"—":costShare(r.value,total,split);
      return rows;
    }
    return {report,rank};
  }
  function traceScope(report,bin) {
    const {repo,kind,planning,metric,partial}=report;
    const {from,to,archived,calls,missing,estimated,input,output,cost_usd,archived_usage}=bin;
    return {from,to,repo,kind,archived,calls,planning,metric,partial,missing,estimated,input,output,cost_usd,
      ...(archived_usage?{archived_usage:{...archived_usage}}:{})};
  }
  // The cost page can select an entire repo, never distribute its archived
  // charges by model, status or role. Verify both independent reads first.
  function costPeriod(usage,history,period,repo) {
    const s=usage.data,h=history.data;
    if(!usage.tag || usage.tag!==history.tag || s.demo || h.raw.mode!=="live" ||
        s.end!==h.last || s.planning!==h.raw.planning) throw malformed;
    if(!["month","1","7","30"].includes(period) ||
        (repo && s.repos.get(repo.toLowerCase())!==repo)) throw malformed;
    const selected=repo && (h.repos.get(repo.toLowerCase()) || repo);
    const report=summarize(h,{period,unit:"month",repo:selected,kind:"all"});
    if(report.partial || report.clipped) return;
    const dayStart=day(report.from);
    const calls=s.calls.filter(c=>c.day>=dayStart && c.status!=="simulated" && (!repo || c.repo===repo));
    return window.ForgeTokenData.traceTotals({calls,planning:s.planning},
      {...report.total,planning:report.planning,partial:false,tag:history.tag},usage.tag);
  }
  window.ForgeTokenHistoryData=Object.freeze({snapshot,summarize,rankedSummary,traceScope,trend,costPeriod});

  // Keep only view preferences and a return position across reloads. Do
  // not merge the aggregate with the separately authorized detail report.
  window.ForgeTokenHistory=(root,status,onTrace,period=defaults.period,onRank)=>{
    const el=id=>root.querySelector("#tokens-history-"+id);
    const set=(id,text)=>{el(id).textContent=text;};
    const choice={...defaults,period};
    let source,report,returnTo,preferredMetric="tokens";
    let rank,point,rankScope="period";
    // A refresh, page change or metric switch can detach a control before
    // its event runs. Only the controls in the current view can act.
    function bind(node,event,action) {
      node[event]=e=>{
        if(!root.hidden && node.isConnected && root.contains(node)) action(e);
      };
    }
    function clear() {
      source=report=rank=point=undefined;
      root.hidden=true;
      root.replaceChildren();
    }
    function options(id,items) {
      const select=el(id);
      select.replaceChildren(...items.map(([value,label])=>new Option(label,value)));
      if(!items.some(([key])=>key===choice[id])) {
        choice[id]="!";
        const missing=new Option("原筛选不可用，请重新选择","!");
        missing.disabled=true;
        select.add(missing);
      }
      select.value=choice[id];
    }
    function show(raw,restore=false) {
      // Carry only the entry point across the separate detail request.
      // Recompute its availability and page from the newly authorized data.
      const target=restore?returnTo:undefined;
      clear();
      source=snapshot(raw);
      root.innerHTML=`
        <section class="tu-filters" aria-label="筛选长期用量">
          <label>统计时段<select id="tokens-history-period">
            <option value="1">今日</option><option value="month">本月至今</option><option value="30">近 30 天</option>
            <option value="90">近 90 天</option><option value="366">近 366 天</option>
          </select></label>
          <label>仓库<select id="tokens-history-repo"></select></label>
          <label>来源<select id="tokens-history-kind"></select></label>
          <label>汇总方式<select id="tokens-history-unit">
            <option value="day">按日</option><option value="month">按月</option>
          </select></label>
          <button class="plain" type="button" id="tokens-history-reset">重置</button>
        </section>
        <div id="tokens-history-results" hidden></div>`;
      if(choice.repo) choice.repo=source.repos.get(choice.repo.toLowerCase())??"!";
      const names=[...source.repos.values()].sort((a,b)=>a.localeCompare(b,"zh-CN"));
      options("repo",[["","全部仓库"],...names.map(repo=>[repo,repo])]);
      const kinds=[["all","全部来源"],["task","研发任务"]];
      if(raw.planning) kinds.push(["planning","独立目标规划"]);
      options("kind",kinds);
      for(const id of Object.keys(defaults)) {
        el(id).value=choice[id];
        bind(el(id),"onchange",()=>{choice[id]=el(id).value;render();});
      }
      bind(el("reset"),"onclick",()=>{
        preferredMetric="tokens";
        rankScope="period";
        for(const [id,value] of Object.entries(defaults)) choice[id]=el(id).value=value;
        render();
      });
      root.hidden=false;
      render(target);
      returnTo=undefined;
    }

    function render(target,rankDate) {
      onRank?.();
      report=rank=point=undefined;
      const box=el("results");
      box.hidden=true;
      box.replaceChildren();
      if(choice.repo==="!" || choice.kind==="!") {
        return status("原筛选条件已不可用，请重新选择或重置。",false);
      }
      try {
        ({report,rank}=rankedSummary(source,choice));
      } catch {
        return status("无法精确汇总长期用量，请核对源记录。",false);
      }
      const {total:m,mode,from,to,partial,planning,clipped}=report;
      const demo=mode==="demo";
      box.innerHTML=`
        <div class="tu-line tu-context">
          <span id="tokens-history-range"></span>
          <span id="tokens-history-coverage" role="status"></span>
        </div>
        <p id="tokens-history-warning" hidden></p>
        <dl class="tu-stats">
          <div><dt>已记录 Token</dt><dd id="tokens-history-total"></dd>
            <small>调用 <span id="tokens-history-calls"></span> 次</small></div>
          <div><dt>输入 Token</dt><dd id="tokens-history-input"></dd>
            <small>缓存读 / 写 <span id="tokens-history-cache"></span></small></div>
          <div><dt>输出 Token</dt><dd id="tokens-history-output"></dd>
            <small>用量未记录 <span id="tokens-history-missing"></span> 次</small></div>
          <div><dt>记账费用</dt><dd id="tokens-history-cost"></dd>
            <small>含估算 <span id="tokens-history-estimated"></span> 次</small></div>
          <div id="tokens-history-cache-summary">
            <dt>缓存拆分覆盖（已上报 / 可核对）</dt>
            <dd><strong id="tokens-history-cache-coverage"></strong>
              <span>未见拆分 <b id="tokens-history-cache-unreported"></b> 次</span>
              <span>无法核对 <b id="tokens-history-cache-unknown"></b> 次</span></dd>
          </div>
        </dl>
        <p id="tokens-history-empty" class="tu-panel" hidden></p>
        <section class="tu-panel" id="tokens-history-trend" aria-labelledby="tokens-history-title">
          <div class="tu-line">
            <h3 id="tokens-history-title"></h3>
            <div class="tu-line tu-history-controls">
              <div class="tu-legend" id="tokens-history-legend"><span>输入</span><span>输出</span></div>
              <select id="tokens-history-metric" aria-label="趋势指标">
                <option value="tokens">Token 用量</option>
                <option value="input">输入 Token</option>
                <option value="output">输出 Token</option>
                <option value="read">缓存读取</option>
                <option value="write">缓存写入</option>
                <option value="cost_usd">记账费用</option>
              </select>
            </div>
          </div>
          <div id="tokens-history-chart" role="slider" tabindex="0" aria-valuemin="1" aria-describedby="tokens-history-help"></div>
          <div id="tokens-history-axis" class="tu-line tu-context" aria-hidden="true"></div>
          <div id="tokens-history-browse" class="tu-line">
            <small id="tokens-history-help">点选图表或用左右方向键查看分期</small>
            <div>
              <button type="button" class="plain" id="tokens-history-earlier">上一期</button>
              <button type="button" class="plain" id="tokens-history-later">下一期</button>
              <button type="button" class="plain" id="tokens-history-to-peak">回到峰值</button>
            </div>
          </div>
          <div class="tu-line tu-history-peak">
            <p id="tokens-history-peak" role="status"></p>
            <span id="tokens-history-peak-action"></span>
          </div>
          <p id="tokens-history-basis" hidden></p>
        </section>
        <section class="tu-panel" id="tokens-history-ranking" aria-labelledby="tokens-history-rank-title">
          <div class="tu-line">
            <h3 id="tokens-history-rank-title" tabindex="-1">仓库贡献排行</h3>
            <button type="button" class="plain" id="tokens-history-rank-all">返回全部仓库</button>
            <select id="tokens-history-rank-scope" aria-label="仓库排行范围">
              <option value="period">整个时段</option>
              <option value="point">图中分期</option>
            </select>
            <button type="button" class="plain" id="tokens-history-rank-csv" disabled
              aria-describedby="tokens-history-rank-range tokens-history-rank-csv-note">导出仓库 CSV</button>
          </div>
          <p id="tokens-history-rank-range"></p>
          <p id="tokens-history-rank-csv-note" role="status" hidden></p>
          <p id="tokens-history-rank-empty" hidden>当前范围暂无调用记录。</p>
          <ol id="tokens-history-rank-rows"></ol>
          <nav aria-label="仓库贡献排行翻页">
            <button class="btn" id="tokens-history-rank-prev" type="button">上页</button>
            <span id="tokens-history-rank-page" role="status"></span>
            <button class="btn" id="tokens-history-rank-next" type="button">下页</button>
          </nav>
        </section>
        <div id="tokens-history-notes">
          <p>已归档 <strong id="tokens-history-archived"></strong> 次，指已移出调用明细、仍计入长期汇总的调用。失败或中断 <strong id="tokens-history-failed"></strong> 次。</p>
          <p>缓存读写已含在输入中。明确记录零也计入拆分覆盖。未见拆分表示明细未保留有效拆分。旧汇总可能只保留读写数量，无法核对次数。无用量记录的调用不计入覆盖率。</p>
          <p>费用包含未记录用量的调用，以服务商账单为准。仅汇总可用记录，旧版未保留的调用无法补计。</p>
        </div>
        <section class="tu-panel" id="tokens-history-list" aria-labelledby="tokens-history-caption">
          <div class="tu-line">
            <h3 id="tokens-history-caption">分期用量</h3><small>仅列有调用的时段，导出包含空时段</small>
          </div>
          <ol id="tokens-history-rows"></ol>
          <nav aria-label="分期用量翻页">
            <button class="btn" id="tokens-history-prev" type="button">上页</button>
            <span id="tokens-history-page" role="status"></span>
            <button class="btn" id="tokens-history-next" type="button">下页</button>
          </nav>
        </section>`;
      set("range",from+" 至 "+to+" · UTC");
      set("coverage",demo?"演示环境":"已记录用量 "+number(m.calls-m.missing)+" / "+number(m.calls)+" 次");
      const warnings=[];
      if(partial) warnings.push("部分历史记录可能缺失，统计可能不完整。未能核实的调用和费用不分摊到各期。");
      if(clipped) warnings.push("所选时段超出可用范围，仅统计 "+from+" 起的记录。");
      if(!demo && !planning) warnings.push("当前权限范围不含独立目标规划记录。");
      if(m.estimated) warnings.push("部分调用的用量或费用含估算。");
      if(m.missing) warnings.push("未记录用量的调用仍可能产生费用。");
      el("warning").hidden=!warnings.length;
      set("warning",warnings.join(""));
      for(const k of counts) set(k,number(m[k]));
      for(const k of ["input","output","total"]) set(k,amount(m,k));
      const c=m.cache_coverage;
      set("cache",cacheAmount(m));
      set("cache-coverage",coverage(c));
      set("cache-unreported",number(c.known-c.reported));
      set("cache-unknown",number(c.unknown));
      set("cost",m.calls?usd(m.cost_usd,m.calls):"—");
      el("empty").hidden=!!m.calls;
      set("empty",demo?"演示环境的模拟调用不计入长期用量。":"当前范围没有匹配的调用记录，请调整时段或筛选条件。");
      el("notes").hidden=demo;
      el("list").hidden=!m.calls;
      el("ranking").hidden=demo || (!m.calls && !choice.repo);
      el("rank-all").hidden=!choice.repo;
      bind(el("rank-all"),"onclick",()=>selectRepo(""));
      bind(el("rank-scope"),"onchange",()=>{
        rankScope=el("rank-scope").value;
        ranking();
      });
      // An interrupted call can have a booked cost without any token count.
      // Pick the available metric without losing the user's preference.
      const select=el("metric");
      for(const option of select.options) option.disabled=!available(m,option.value);
      el("trend").hidden=!m.total && !m.cost_usd;
      report.metric=null;
      if(!el("trend").hidden) {
        bind(select,"onchange",()=>{
          preferredMetric=select.value;
          chart();
        });
        chart(target?.point,rankDate);
      } else if(!el("ranking").hidden) ranking(rankDate);
      if(m.calls) rows(0,target);
      box.hidden=false;
      status("",!!m.calls);
      if(target) {
        const button=target.chart?el("point-detail")||el("peak-detail"):root.querySelector(`[data-history-detail="${target.from}"]`);
        button?.focus();
      }
    }
    const label=b=>b.from===b.to?b.from:b.from+" 至 "+b.to;
    function selectRepo(repo) {
      const date=rankScope==="point"?point?.from:undefined;
      choice.repo=el("repo").value=repo;
      render(undefined,date);
      el("rank-title")?.focus({preventScroll:true});
      el("ranking")?.scrollIntoView({block:"nearest"});
    }
    function ranking(rankDate) {
      // A selected repository can have only zero values (or no usage
      // receipts). Keep its date even when there is no peak to draw.
      if(rankDate) point=report.series.find(b=>b.from===rankDate);
      const scope=el("rank-scope");
      scope.options[1].disabled=!point;
      scope.options[1].textContent=point && el("chart").hidden?"所选分期":"图中分期";
      scope.value=point?rankScope:"period";
      const bin=scope.value==="point"?point:undefined;
      const metric=report.metric || preferredMetric,cost=metric==="cost_usd";
      const ranked=rank(metric,bin),total=(bin || report.total)[metric==="tokens"?"total":metric];
      const basis=(report.partial?" · 记录可能不完整":"")+
        (metric!==preferredMetric?" · 原指标无可用数据，已切换为"+metrics[metric]:"");
      set("rank-range",label(bin || report)+" · UTC · "+(cost?"记账费用":metrics[metric]+"（Token）")+
        " · "+number(ranked.length)+" 个仓库 · 占比按已记录数值计算，含归档"+basis);
      el("rank-empty").hidden=!!ranked.length;
      // Export exactly this authorized ranking, including off-page rows.
      // Pin the metric as the chart can change without rebuilding the filters.
      onRank?.({report:{...report,metric},bin,rows:ranked});
      const size=6,prev=el("rank-prev"),next=el("rank-next");
      prev.parentElement.hidden=ranked.length<=size;
      function page(start) {
        el("rank-rows").replaceChildren(...ranked.slice(start,start+size).map((r,i)=>{
          const row=document.createElement("li");
          row.dataset.historyRepo=r.repo;
          row.innerHTML=`<div class="tu-rank-name"><small></small><button type="button" class="plain"></button></div>
            <div class="tu-rank-amount"><strong class="tu-rank-value"></strong><span class="tu-rank-share"></span>
              <meter min="0" max="1"></meter></div>
            <div><small class="tu-rank-note"></small><small class="tu-rank-cache"></small></div>`;
          const find=selector=>row.querySelector(selector),button=find("button"),bar=find("meter");
          find("small").textContent=number(start+i+1);
          button.dataset.rankRepo=button.textContent=r.repo;
          button.disabled=!!choice.repo;
          button.setAttribute("aria-label",(choice.repo?"当前仓库 ":"筛选仓库 ")+r.repo);
          bind(button,"onclick",()=>selectRepo(r.repo));
          find(".tu-rank-value").textContent=r.value===null?"—":cost?usd(r.value,r.calls):number(r.value);
          find(".tu-rank-share").textContent=r.share;
          bar.hidden=r.share==="—";
          if(!bar.hidden) {
            bar.value=Math.min(1,r.value/total);
            bar.setAttribute("aria-label",r.repo+" · "+metrics[metric]+"占比");
            bar.setAttribute("aria-valuetext",r.share);
          }
          find(".tu-rank-note").textContent=number(r.calls)+" 次调用 · 已归档 "+number(r.archived)+
            " 次 · 用量未记录 "+number(r.missing)+" 次"+(r.estimated?" · 估算 "+number(r.estimated)+" 次":"");
          find(".tu-rank-cache").textContent=cacheNote(r.cache_coverage);
          return row;
        }));
        prev.disabled=!start;
        next.disabled=start+size>=ranked.length;
        bind(prev,"onclick",()=>page(start-size));
        bind(next,"onclick",()=>page(start+size));
        set("rank-page",ranked.length?(1+start/size)+" / "+Math.ceil(ranked.length/size):"");
      }
      page(0);
    }
    const cacheNote=c=>"拆分覆盖 "+coverage(c)+
      (c.known>c.reported?" · 未见拆分 "+number(c.known-c.reported):"")+
      (c.unknown?" · 无法核对 "+number(c.unknown):"");
    function traceAction(parent,b,origin="row") {
      if(!b.calls || typeof onTrace!=="function") return;
      if(b.archived===b.calls) {
        const note=document.createElement("small");
        note.textContent="已全部归档";
        parent.append(note);
        return;
      }
      const button=document.createElement("button");
      button.type="button";
      button.className="plain tu-history-detail";
      button.textContent="查看留存明细";
      button.setAttribute("aria-label","查看留存明细 · "+(origin==="peak"?"峰值 ":"")+label(b));
      if(origin!=="row") button.id="tokens-history-"+origin+"-detail";
      else button.dataset.historyDetail=b.from;
      bind(button,"onclick",()=>{
        if(!report?.series.includes(b)) return;
        // Keep the list page separate from the date inspected on the chart.
        returnTo=origin==="row"?{from:b.from}:{chart:true,from:el("rows").firstElementChild?.dataset.historyFrom,
          point:origin==="point"?b.from:undefined};
        onTrace(traceScope(report,b));
      });
      parent.append(button);
    }
    function chart(restoreDate,rankDate) {
      const {series,unit,total}=report;
      const {metric,key,peak}=trend(report,preferredMetric);
      point=undefined;
      report.metric=el("metric").value=metric;
      const cost=metric==="cost_usd",stack=metric==="tokens",cache=cacheMetric(metric);
      const title=(unit==="day"?"每日":"每月")+metrics[metric];
      const notes=b=>(b.estimated?" · 估算 "+number(b.estimated)+" 次":"")+
        (b.missing?" · 用量未记录 "+number(b.missing)+" 次":"");
      const context=b=>cache?" · 拆分覆盖 "+coverage(b.cache_coverage):notes(b);
      const caption=!peak?"已记录的"+metrics[metric]+"合计 0 Token，无峰值。":
        (cost?"记账峰值 "+usd(peak.cost_usd,peak.calls):"已记录峰值 "+number(peak[key])+" Token")+
        " · "+label(peak)+context(peak);
      el("legend").hidden=!stack;
      set("title",title);
      set("peak",caption);
      const incomplete=cache && total.cache_coverage.reported<total.calls;
      el("basis").hidden=!incomplete;
      set("basis",incomplete?"按已记录的缓存数量比较。缺少拆分时，空白处不代表用量为零。":"");
      el("peak-action").replaceChildren();
      const graph=el("chart");
      graph.hidden=el("axis").hidden=!peak;
      el("browse").hidden=!peak || series.length===1;
      el("axis").replaceChildren();
      if(!peak) {
        graph.replaceChildren();
        for(const attr of ["aria-label","aria-valuemax","aria-valuenow","aria-valuetext"]) graph.removeAttribute(attr);
        graph.onkeydown=graph.onclick=null;
        ranking(rankDate);
        return;
      }
      graph.classList.toggle("tu-short",series.length<4);
      graph.setAttribute("aria-label",title+"，"+caption+"。各期数据见下方分期用量。");
      const svg=document.createElementNS("http://www.w3.org/2000/svg","svg");
      svg.setAttribute("viewBox","0 0 "+series.length*10+" 100");
      svg.setAttribute("preserveAspectRatio","none");
      svg.setAttribute("aria-hidden","true");
      const width=series.length>90?10:series.length>30?8:6;
      series.forEach((bin,i)=>{
        if(!bin[key]) return;
        const g=document.createElementNS(svg.namespaceURI,"g");
        const hint=document.createElementNS(svg.namespaceURI,"title");
        hint.textContent=label(bin)+(cost?" · 记账费用 "+usd(bin.cost_usd,bin.calls):
          stack?" · 输入 "+number(bin.input)+" · 输出 "+number(bin.output):
          " · "+metrics[metric]+" "+number(bin[key])+" Token")+context(bin);
        g.append(hint);
        for(const k of stack?["input","output"]:[key]) {
          const rect=document.createElementNS(svg.namespaceURI,"rect");
          rect.setAttribute("class","tu-"+k);
          rect.setAttribute("width",width);
          rect.setAttribute("x",i*10+(10-width)/2);
          const height=bin[k]/peak[key]*100;
          rect.setAttribute("height",height);
          rect.setAttribute("y",100-(stack && k==="output"?bin.total/peak.total*100:height));
          g.append(rect);
        }
        svg.append(g);
      });
      graph.replaceChildren(svg);
      const describe=b=>{
        if(!b.calls) return label(b)+" · "+(report.partial?"暂无可用记录":"暂无调用");
        const value=cost?"记账费用 "+usd(b.cost_usd,b.calls):b.calls===b.missing?"用量未记录":
          cache && !b[key] && !b.cache_coverage.reported?"无可核对的"+metrics[metric]+"记录":
          stack?"输入 "+number(b.input)+" · 输出 "+number(b.output):metrics[metric]+" "+number(b[key])+" Token";
        return label(b)+" · "+value+context(b);
      };
      inspect(series,peak,restoreDate,caption,describe,rankDate);
      const ticks=series.length>2?[0,Math.floor(series.length/2),series.length-1]:series.map((_,i)=>i);
      for(const i of ticks) {
        const tick=document.createElement("span");
        tick.textContent=unit==="day"?series[i].from.slice(5):series[i].from.slice(0,7);
        el("axis").append(tick);
      }
    }
    function inspect(series,peak,restoreDate,caption,describe,rankDate) {
      const graph=el("chart"), action=el("peak-action");
      const earlier=el("earlier"),later=el("later"),reset=el("to-peak");
      const peakIndex=series.indexOf(peak),last=series.length-1;
      graph.setAttribute("aria-valuemax",series.length);
      let current;
      function select(index) {
        index=Math.min(last,Math.max(0,index));
        if(current===index) return;
        current=index;
        const b=series[index],value=b===peak?caption:describe(b);
        graph.style.setProperty("--tu-position",100*(index+.5)/series.length+"%");
        graph.setAttribute("aria-valuenow",index+1);
        graph.setAttribute("aria-valuetext",value);
        earlier.disabled=!index;
        later.disabled=index===last;
        reset.disabled=b===peak;
        set("peak",value);
        action.replaceChildren();
        traceAction(action,b,b===peak?"peak":"point");
        const update=!point || rankScope==="point";
        point=b;
        if(update) ranking();
      }
      bind(earlier,"onclick",()=>select(current-1));
      bind(later,"onclick",()=>select(current+1));
      bind(reset,"onclick",()=>select(peakIndex));
      bind(graph,"onclick",event=>{
        const box=graph.getBoundingClientRect();
        if(box.width) select(Math.floor((event.clientX-box.left)*series.length/box.width));
      });
      bind(graph,"onkeydown",event=>{
        const moves={Home:0,End:last,ArrowLeft:current-1,ArrowDown:current-1,ArrowRight:current+1,
          ArrowUp:current+1,PageDown:current-10,PageUp:current+10};
        if(!Object.hasOwn(moves,event.key) || event.altKey || event.ctrlKey || event.metaKey) return;
        event.preventDefault();
        select(moves[event.key]);
      });
      // Repository drill-down works for fully archived periods too.
      const restored=series.findIndex(b=>b.from===rankDate || b.from===restoreDate && b.calls>b.archived);
      select(restored<0?peakIndex:restored);
    }
    function rows(start,target) {
      const size=8,list=report.series.filter(b=>b.calls).reverse();
      if(target) {
        const index=list.findIndex(b=>b.from===target.from && (target.chart || b.calls>b.archived));
        if(index>=0) start=Math.floor(index/size)*size;
      }
      el("rows").replaceChildren(...list.slice(start,start+size).map(b=>{
        const row=document.createElement("li");
        row.dataset.historyFrom=b.from;
        const item=(top,sub,cls="")=>{
          const column=document.createElement("div"),note=document.createElement("small");
          column.className=cls;
          note.textContent=sub;
          column.append(top,note);
          row.append(column);
        };
        item(label(b),number(b.calls)+" 次调用 · 已归档 "+number(b.archived)+" 次");
        traceAction(row.firstElementChild,b);
        item(b.calls>b.missing?number(b.total)+" Token":"用量未记录","输入 "+amount(b,"input")+" · 输出 "+amount(b,"output"));
        item("缓存读 / 写 "+cacheAmount(b),cacheNote(b.cache_coverage),"tu-history-cache");
        item(usd(b.cost_usd,b.calls),"估算 "+number(b.estimated)+" · 未记录 "+number(b.missing)+" · 失败 "+number(b.failed));
        return row;
      }));
      el("prev").parentElement.hidden=list.length<=size;
      el("prev").disabled=start===0;
      el("next").disabled=start+size>=list.length;
      bind(el("prev"),"onclick",()=>rows(start-size));
      bind(el("next"),"onclick",()=>rows(start+size));
      set("page",(1+start/size)+" / "+Math.ceil(list.length/size));
    }
    return {clear,show,exportData:()=>report?.total.calls?report:undefined};
  };
})();
