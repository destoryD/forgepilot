(() => {
  "use strict";
  const {day,date,malformed,addCost}=window.ForgeReportData;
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
  // Date.parse resolves offsets but truncates Go's RFC3339Nano timestamps
  // to milliseconds. Compare only the remaining fraction when those tie.
  const subMillis=time=>Number((time.match(/\.\d{3}(\d{1,6})/)?.[1] || "").padEnd(6,"0"));
  const callOrder=field=>(a,b)=>(callMetric(b,field)??-1)-(callMetric(a,field)??-1) ||
    b.at-a.at || subMillis(b.time)-subMillis(a.time);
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
      addCost(retained,"cost_usd",c.cost_usd);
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
    addCost(row,"cost",c.cost_usd);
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
    // Only names from this authorized snapshot are eligible. A group can
    // have non-adjacent steps or costs without any surviving receipts.
    const milestones=new Map();
    for(const {task,step,cost_usd} of steps) {
      const name=s.milestones?.get(task);
      if(!name) continue;
      if(!milestones.has(name)) milestones.set(name,{name,steps:[],cost_usd:0,retained:empty()});
      const group=milestones.get(name);
      group.steps.push(step);
      addCost(group,"cost_usd",cost_usd);
    }
    const retained=empty();
    for(const c of s.calls) {
      if(s.demo || c.status==="simulated") continue;
      const row=steps[s.steps.get(c.task)-1];
      if(!row) throw malformed;
      add(row.retained,c);
      const group=milestones.get(s.milestones?.get(c.task));
      if(group) add(group.retained,c);
      add(retained,c);
    }
    if(!Number.isFinite(retained.cost)) throw malformed;
    return {retained,steps,...(milestones.size?{milestones:[...milestones.values()]}:{})};
  }
  function validate(s,{start,end,kind="all",meter="all",filters={}}) {
    if (!Number.isInteger(start)||!Number.isInteger(end)||start>end||end>s.end ||
        (s.steps && Object.hasOwn(filters,"task") && !s.steps.has(filters.task)) ||
        (Object.hasOwn(filters,"milestone") && (Object.hasOwn(filters,"task") ||
          !s.milestones || ![...s.milestones.values()].includes(filters.milestone))) ||
        !Object.hasOwn(kinds,kind) || !["all","measured","estimated"].includes(meter)) throw malformed;
  }
  function scan(s,{start,end,filters={},kind="all",meter="all",compareRoles=false},visit) {
    const span=end-start+1;
    const roles=compareRoles?new Map():null;
    const {milestone,...other}=filters;
    const match=Object.entries(other);
    let simulated=0;
    for (const c of s.calls) {
      if (c.day<start-span || c.day>end || (milestone && s.milestones.get(c.task)!==milestone) ||
          match.some(([k,v])=>v!==c[k])) continue;
      if (s.demo || c.status==="simulated") {
        if (c.day>=start && kind==="all") simulated++;
        continue;
      }
      if (!kinds[kind](c) || (meter==="estimated" && !c.estimated) ||
          (meter==="measured" && (c.estimated || kinds.missing(c)))) continue;
      // Compare the same filtered calls even when the ranking groups by
      // another dimension. Keep only counters for roles in either period.
      if (roles) {
        const key=c.agent;
        let role=roles.get(key);
        if (!role) {
          role={key,name:label(s,"agent",key),current:empty(),previous:empty()};
          roles.set(key,role);
        }
        add(c.day<start?role.previous:role.current,c);
      }
      visit?.(c);
    }
    return {simulated,roles:roles && Array.from(roles.values())};
  }
  // Expanding the comparison for the first time needs no new group lists,
  // row sorting, chart or change to an export already being authorized.
  function roleTotals(s,options) {
    validate(s,options);
    return scan(s,{...options,compareRoles:true}).roles;
  }
  function analyze(s,options) {
    validate(s,options);
    const {start,end,filters={},kind="all",group="model",sort="total"}=options;
    if (![...dimensions,"task"].includes(group) ||
        !["total","input","output","read","write","calls","cost"].includes(sort)) throw malformed;
    const span=end-start+1, width=Math.ceil(span/31);
    const bins=Array.from({length:Math.ceil(span/width)},(_,i)=>({
      start:start+i*width,end:Math.min(end,start+(i+1)*width-1),...empty()
    }));
    const total=empty(),previous=empty(),groups=new Map();
    const {simulated,roles}=scan(s,options,c=>{
      if (c.day<start) {add(previous,c);return;}
      add(total,c);
      add(bins[Math.floor((c.day-start)/width)],c);
      const key=c[group];
      if (!groups.has(key)) groups.set(key,{key,name:label(s,group,key),rows:[],...empty()});
      const row=groups.get(key);
      add(row,c);
      row.rows.push(c);
    });
    if (!Number.isFinite(total.cost) || !Number.isFinite(previous.cost)) throw malformed;
    const ranked=Array.from(groups.values()).sort((a,b)=>Number(hasMetric(b,sort))-Number(hasMetric(a,sort)) || b[sort]-a[sort] ||
      b.total-a.total || b.calls-a.calls || a.name.localeCompare(b.name,"zh-CN"));
    // A role key includes its stage. Independent plans and task planners
    // have separate retention limits even when their display names match.
    const stage=s.agents.has(filters.agent) ? JSON.parse(filters.agent)[0] : "";
    const includePlanning=kind!=="task" && kind!=="fallback" && (!stage || stage==="goal");
    const includeTasks=kind!=="planning" && stage!=="goal";
    const incomplete=s.issues.some(r=>(!filters.repo || filters.repo===r.repo) &&
      (!s.steps || !filters.task || r.task===filters.task) &&
      (!filters.milestone || s.milestones.get(r.task)===filters.milestone) &&
      (r.planning ? includePlanning : includeTasks) &&
      (r.capped || r.omitted || r.mismatch)) || (includePlanning && s.planningAtCap);
    const result={start,end,span,width,total,previous,bins,ranked,simulated,incomplete};
    if (roles) result.roles=roles;
    return result;
  }
  // Quoting alone does not stop spreadsheet applications from evaluating
  // formulas. Protect text fields even when preceded by invisible characters.
  function csvText(value) {
    if(!value) return "";
    if(/^[\s\p{Cc}\p{Cf}]*[=+@\-＝＋＠－]/u.test(value) || /^[\t\r\n]/.test(value)) value="'"+value;
    return /[",;\r\n]/.test(value)?'"'+value.replaceAll('"','""')+'"':value;
  }
  // Emit only the authorized, filtered receipt columns. Use chunks so a
  // large selection does not need a second full-size string before download.
  function* callCSV(s,result,sort) {
    yield "\uFEFFday_utc,time,repo,task_id,goal_id,step,stage,agent,provider,model,status,source,review_rejection_recorded,fallback,estimated,"+
      "usage_reported,input_tokens,output_tokens,total_tokens,cache_status,cache_read_tokens,cache_write_tokens,cost_usd\r\n";
    const lines=[],order=callOrder(sort);
    for(const group of result.ranked) for(const c of group.rows.slice().sort(order)) {
      const [stage,agent]=JSON.parse(c.agent);
      const [provider,model]=JSON.parse(c.model);
      const reported=!kinds.missing(c);
      lines.push([date(c.day),c.time,csvText(c.repo),csvText(c.task),csvText(s.goal?.id),s.steps?.get(c.task),
        csvText(stage),csvText(agent),csvText(provider),csvText(model),c.status,c.task===null?"planning":"task",
        c.rejected,c.fallback,c.estimated,reported,
        reported?c.input:null,reported?c.output:null,reported?c.input+c.output:null,
        c.cacheInvalid?"invalid":c.cacheReported?"reported":"unknown",
        c.cacheReported?c.read:null,c.cacheReported?c.write:null,c.cost_usd].join(",")+"\r\n");
      if(lines.length===512) {
        yield lines.join("");
        lines.length=0;
      }
    }
    if(lines.length) yield lines.join("");
  }
  // Use the complete authorized ranking in its original order. A legacy
  // positive cache count does not prove the other counter was reported.
  function* repoCSV(report,bin,rows) {
    yield "\uFEFFfrom_utc,to_utc,source,metric,rank,repo,calls,archived_calls,missing_calls,estimated_calls,failed_calls,"+
      "input_tokens,output_tokens,total_tokens,cache_read_tokens,cache_write_tokens,cost_usd,"+
      "archived_input_tokens,archived_output_tokens,archived_cost_usd,cache_known_calls,cache_reported_calls,cache_unknown_calls,partial\r\n";
    const {from,to}=bin || report;
    for(const [i,r] of rows.entries()) {
      const measured=r.calls>r.missing,c=r.cache_coverage;
      // No evictions means an exact zero. With evictions the archived
      // charge can be known even if none of those calls reported tokens.
      const archive=r.archived ? r.archived_usage : {input:0,output:0,cost_usd:0};
      const archivedTokensKnown=!r.archived || archive?.input>0 || archive?.output>0;
      yield [from,to,report.kind,report.metric,i+1,csvText(r.repo),r.calls,r.archived,r.missing,r.estimated,r.failed,
        measured?r.input:null,measured?r.output:null,measured?r.total:null,
        (r.read || c.reported)?r.read:null,(r.write || c.reported)?r.write:null,r.cost_usd,
        archivedTokensKnown?archive.input:null,archivedTokensKnown?archive.output:null,archive?.cost_usd,
        c.known,c.reported,c.unknown,report.partial].join(",")+"\r\n";
    }
  }
  window.ForgeTokenData=Object.freeze({analyze,roleTotals,bounds,dimensions,hasMetric,callMetric,callOrder,retained,traceTotals,taskTotals,goalTotals,callCSV,repoCSV});
})();
