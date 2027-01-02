(() => {
  "use strict";
  const {day,date,malformed}=window.ForgeReportData;
  const dimensions=["repo","provider","model","agent"];
  // A cache count is meaningful only if at least one call supplied a split.
  // Every settled call has a booked cost (including zero), even without usage.
  const cacheMetric=field=>field==="read" || field==="write";
  const hasMetric=(row,field)=>field==="calls" || field==="cost" || (cacheMetric(field)?row.cacheReported:row.reported)>0;
  function callMetric(c,field) {
    if(field==="cost") return c.cost_usd;
    if(field==="calls") return 1;
    if(cacheMetric(field)) return c.cacheReported?c[field]:null;
    const total=c.input+c.output;
    return total ? (field==="total"?total:c[field]) : null;
  }
  // Missing ranks below a real zero. Only sort the selected group's own
  // list, never the snapshot used by other filters and exports.
  const callOrder=field=>(a,b)=>(callMetric(b,field)??-1)-(callMetric(a,field)??-1) || b.at-a.at;
  const kinds={
    all:()=>true, task:c=>c.task!==null, planning:c=>c.task===null,
    fallback:c=>c.fallback, failed:c=>c.status==="failed" || c.status==="interrupted",
    missing:c=>!c.input && !c.output
  };
  const label=(s,group,key)=>group==="repo" ? key : group==="task" ?
    (key===null?"独立目标规划":s.steps?.has(key)?"步骤 "+s.steps.get(key)+" · "+key:"任务 "+key) : s[group+"s"].get(key);
  function bounds(s,period,from,to) {
    if (period==="custom") {
      const start=day(from),end=day(to);
      if (!Number.isFinite(start) || !Number.isFinite(end) || date(start)!==from || date(end)!==to ||
          start>end || end>s.end) return null;
      return {start,end};
    }
    const start=period==="all" ? s.calls.reduce((n,c)=>Math.min(n,c.day),s.end) :
      ({today:s.end,week:s.end-6,month:s.month,"30":s.end-29})[period];
    if (!Number.isInteger(start)) return null;
    return {start,end:s.end};
  }
  // A trend can outlive its receipts. Never synthesize missing calls, reuse
  // old labels, or let the "failed"/"missing" filters widen the source.
  function retained(s,{from,to,repo,kind,planning}) {
    const range=bounds(s,"custom",from,to);
    if (!range || s.demo || typeof repo!=="string" || !["all","task","planning"].includes(kind) ||
        (kind==="planning" && !s.planning) || (kind==="all" && planning!==s.planning)) return null;
    const name=repo && s.repos.get(repo.toLowerCase());
    if (repo && !name) return null;
    const matches=r=>!name || r.repo===name;
    const calls=[],repos=new Map(),models=new Map(),agents=new Map(),providers=new Map();
    if (name) repos.set(name.toLowerCase(),name);
    for (const c of s.calls) {
      if (c.day<range.start || c.day>range.end || c.status==="simulated" || !matches(c) || !kinds[kind](c)) continue;
      calls.push(c);
      repos.set(c.repo.toLowerCase(),c.repo);
      models.set(c.model,s.models.get(c.model));
      agents.set(c.agent,s.agents.get(c.agent));
      providers.set(c.provider,s.providers.get(c.provider));
    }
    return {snapshot:s.snapshot,end:s.end,month:s.month,demo:s.demo,planning:s.planning,
      planningAtCap:kind!=="task" && s.planningAtCap,
      issues:s.issues.filter(r=>matches(r) && (r.planning?kind!=="task":kind!=="planning")),
      calls,repos,models,agents,providers};
  }
  // Compare the complete retained slice, before the user narrows the view.
  // Never infer the archived charge by subtracting two rounded totals.
  function traceTotals(s,trace,tag) {
    if(!tag || tag!==trace.tag || trace.partial!==false || trace.planning!==s.planning ||
        trace.calls-trace.archived!==s.calls.length || (trace.archived && !trace.archived_usage)) return;
    const {calls,input,output,cost_usd}=trace;
    const period={calls,input,output,cost_usd};
    const archived={calls:trace.archived,input:0,output:0,cost_usd:0,...trace.archived_usage};
    const retained={calls:s.calls.length,input:0,output:0,cost_usd:0};
    for(const c of s.calls) {
      retained.input+=c.input;
      retained.output+=c.output;
      retained.cost_usd+=c.cost_usd;
    }
    if(retained.input+archived.input!==input || retained.output+archived.output!==output ||
        !Number.isFinite(retained.cost_usd) ||
        window.ForgeReportData.costMismatch(cost_usd,retained.cost_usd+archived.cost_usd,calls)) return;
    return {period,retained,archived};
  }
  function empty() {
    return {calls:0,reported:0,missing:0,input:0,output:0,total:0,read:0,write:0,
      cacheReported:0,invalidCache:0,estimated:0,estimatedCallTokens:0,fallback:0,failed:0,cost:0};
  }
  function add(row,c) {
    row.calls++;
    row.cost+=c.cost_usd;
    if (c.estimated) row.estimated++;
    if (c.fallback) row.fallback++;
    if (kinds.failed(c)) row.failed++;
    if (c.cacheInvalid) row.invalidCache++;
    if (!c.input && !c.output) {
      row.missing++;
      return;
    }
    row.reported++;
    if(c.estimated) row.estimatedCallTokens+=c.input+c.output;
    row.input+=c.input;
    row.output+=c.output;
    // Cache reads and writes are already included in normalized input.
    row.total=row.input+row.output;
    row.read+=c.read;
    row.write+=c.write;
    if (c.cacheReported) row.cacheReported++;
    if (!Number.isSafeInteger(row.total)) throw malformed;
  }
  // The detail already contains this task's authorized receipt tail.
  // Attempt records repeat it, and pending calls have not settled yet.
  function taskTotals(task,{mode,day,spent_usd}) {
    if(mode==="demo" || (!task.agent_calls?.length && task.cost_usd===0)) return;
    const s=window.ForgeReportData.snapshotOf({
      view:"report",mode,day,spent_usd,repositories:[task.repo],tasks:[task]
    });
    const retained=empty();
    for(const c of s.calls) if(c.status!=="simulated") add(retained,c);
    if(!Number.isFinite(retained.cost)) throw malformed;
    const {capped=false,omitted=0}=s.issues.find(r=>r.capped || r.omitted) || {};
    if(!retained.calls && !omitted && !task.cost_usd) return;
    const mismatch=window.ForgeReportData.costMismatch(task.cost_usd,retained.cost,retained.calls);
    return {retained,capped,omitted,mismatch};
  }
  function goalTotals(s) {
    const steps=Array.from(s.steps,([task,step])=>({
      task,step,cost_usd:s.stepCosts[step-1],retained:empty()
    }));
    const retained=empty();
    for(const c of s.calls) {
      if(s.demo || c.status==="simulated") continue;
      const row=steps[s.steps.get(c.task)-1];
      if(!row) throw malformed;
      add(row.retained,c);
      add(retained,c);
    }
    if(!Number.isFinite(retained.cost)) throw malformed;
    return {retained,steps};
  }
  function analyze(s,{start,end,filters={},kind="all",meter="all",group="model",sort="total"}) {
    if (!Number.isInteger(start)||!Number.isInteger(end)||start>end||end>s.end ||
        ![...dimensions,"task"].includes(group) || !Object.hasOwn(kinds,kind) ||
        !["all","measured","estimated"].includes(meter) ||
        !["total","input","output","read","write","calls","cost"].includes(sort)) throw malformed;
    const span=end-start+1, width=Math.ceil(span/31);
    const bins=Array.from({length:Math.ceil(span/width)},(_,i)=>({
      start:start+i*width,end:Math.min(end,start+(i+1)*width-1),...empty()
    }));
    const total=empty(),previous=empty(),groups=new Map();
    const match=Object.entries(filters);
    let simulated=0;
    for (const c of s.calls) {
      if (c.day<start-span || c.day>end || match.some(([k,v])=>v!==c[k])) continue;
      if (s.demo || c.status==="simulated") {
        if (c.day>=start && kind==="all") simulated++;
        continue;
      }
      if (!kinds[kind](c) || (meter==="estimated" && !c.estimated) ||
          (meter==="measured" && (c.estimated || kinds.missing(c)))) continue;
      if (c.day<start) {add(previous,c);continue;}
      add(total,c);
      add(bins[Math.floor((c.day-start)/width)],c);
      const key=c[group];
      if (!groups.has(key)) groups.set(key,{key,name:label(s,group,key),rows:[],...empty()});
      const row=groups.get(key);
      add(row,c);
      row.rows.push(c);
    }
    if (!Number.isFinite(total.cost) || !Number.isFinite(previous.cost)) throw malformed;
    const ranked=Array.from(groups.values()).sort((a,b)=>Number(hasMetric(b,sort))-Number(hasMetric(a,sort)) || b[sort]-a[sort] ||
      b.total-a.total || b.calls-a.calls || a.name.localeCompare(b.name,"zh-CN"));
    // A role key includes its stage. Independent plans and task planners
    // have separate retention limits even when their display names match.
    const stage=s.agents.has(filters.agent) ? JSON.parse(filters.agent)[0] : "";
    const includePlanning=kind!=="task" && kind!=="fallback" && (!stage || stage==="goal");
    const includeTasks=kind!=="planning" && stage!=="goal";
    const incomplete=s.issues.some(r=>(!filters.repo || filters.repo===r.repo) &&
      (r.planning ? includePlanning : includeTasks) &&
      (r.capped || r.omitted || r.mismatch)) || (includePlanning && s.planningAtCap);
    return {start,end,span,width,total,previous,bins,ranked,simulated,incomplete};
  }
  window.ForgeTokenData=Object.freeze({analyze,bounds,dimensions,hasMetric,callMetric,callOrder,retained,traceTotals,taskTotals,goalTotals});
})();
