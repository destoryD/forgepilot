(() => {
  "use strict";

  const DAY = 86400000;
  const day = t => typeof t==="string" ? Math.floor(Date.parse(t) / DAY) : NaN;
  const date = n => new Date(n * DAY).toISOString().slice(0,10);
  const dollars = new Intl.NumberFormat("en-US",{minimumFractionDigits:2,maximumFractionDigits:6});
  // Match the ledger's Neumaier sum for nonnegative charges. Keeping the
  // running correction outside the result also keeps it out of JSON and
  // object spreads. A group with a single charge needs no extra storage.
  const running=new WeakMap();
  function addCost(row,key,amount) {
    if(amount===0) return;
    if(row[key]===0) {
      row[key]=amount;
      return;
    }
    let sums=running.get(row);
    if(!sums) running.set(row,sums=Object.create(null));
    const s=sums[key]??={sum:row[key],correction:0};
    const next=s.sum+amount;
    s.correction+=amount>=s.sum?(amount-next)+s.sum:(s.sum-next)+amount;
    s.sum=next;
    row[key]=next+s.correction;
  }
  function usd(n,terms=0) {
    if (!Number.isFinite(n) || n<0) return "—";
    if (n>0 && n<1e-6) return "＜$0.000001";
    // Grouping the same receipts by day or source can put their sum just
    // below a half-microdollar. Correct only display ties, never the ledger.
    const micros=n*1e6;
    const gap=Math.floor(micros)+.5-micros;
    // A cross-repository total can span many more calls than a single
    // task. Allow half an epsilon per addition, with the original allowance
    // for short tails and a hard ceiling of one trillionth of a dollar.
    const tolerance=Math.min(Math.max(64,terms/2)*Number.EPSILON*micros,1e-6);
    if (micros<Number.MAX_SAFE_INTEGER && gap>=0 && gap<=tolerance) n=Math.ceil(micros)/1e6;
    return "$"+dollars.format(n || 0);
  }
  // A tiny second charge can disappear in the floating-point sum.
  // Both pages know whether more than one group has a positive cost.
  function costShare(cost,total,split) {
    if(!total) return "—";
    if(!cost) return "0.0%";
    if(!split) return "100.0%";
    const fraction=cost/total;
    return fraction<.001?"＜0.1%":fraction>.999?"＞99.9%":(fraction*100).toFixed(1)+"%";
  }
  // Allow summation noise, but never call visibly different charges equal.
  function costMismatch(a,b,terms=0) {
    return a!==b && (Math.abs(a-b)>1e-10*Math.max(1,a,b) || usd(a,terms)!==usd(b,terms));
  }
  // The subtraction may lose precision relative to the two *original*
  // amounts. Use their scale to recover presentation ties in the change
  // column only. Preserve real sub-microdollar changes and raw charges.
  function costChange(a,b,terms=0) {
    const delta=a-b;
    if(!a || !b || !delta) return delta;
    const micros=Math.abs(delta)*1e6;
    const tolerance=Math.min(Math.max(64,terms/2)*Number.EPSILON*Math.max(a,b)*1e6,1e-6);
    if(micros<=tolerance && usd(a,terms)===usd(b,terms)) return 0;
    const next=micros<1?1:Math.floor(micros)+.5;
    return next>=micros && next-micros<=tolerance ? Math.sign(delta)*next/1e6 : delta;
  }
  const stages = new Map([["code","编码"],["review","审查"],["plan","规划"],["goal","目标规划"]]);
  const pullKey = t => t.repo.toLowerCase()+"#"+t.pr_number;
  // A completed request and a positive review are independent outcomes.
  // Never infer a verdict from a historical failure or a role name.
  const reviewRejected = (call,mode) => mode==="live" && call.stage==="review" &&
    call.status==="ok" && call.review_rejected===true;

  // Never treat a dashboard summary or a mismatched view as an empty report.
  const malformed = Symbol("incomplete report");
  const recorded = n => Number.isFinite(n) && n >= 0;
  const units = n => Number.isSafeInteger(n) && n>=0;
  const text = s => typeof s==="string" && s.trim()!=="";
  const optionalString = s => s===undefined || typeof s==="string";
  const optionalFlag = b => b===undefined || typeof b==="boolean";
  // Missing or undated history is counted in coverage. Timestamps without
  // a zone must not drift between days according to the viewer's locale.
  const stamp = /^\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))?$/;
  function recordTime(time) {
    if (!optionalString(time)) throw malformed;
    if (!time || time.startsWith("0001-") || !stamp.test(time)) return NaN;
    const value=Date.parse(time);
    // Date.parse normalizes 24:00 and February 30 into the next day.
    if (!Number.isFinite(value) || time.slice(11,13)==="24") return NaN;
    if (time.slice(8,10)>="29") {
      const local=time.slice(0,10);
      if (date(day(local))!==local) return NaN;
    }
    return value;
  }
  const snapshotOf=state=>buildSnapshot(state,false);
  const usageSnapshotOf=state=>buildSnapshot(state,true);
  const validID=id=>typeof id==="string" && /^[0-9a-f]{16}$/.test(id);
  function goalUsageSnapshotOf(state,id) {
    if (!validID(id) || state?.goal_id!==id || !text(state.repo) || !recorded(state.cost_usd) ||
        !units(state.step_count) || !state.step_count || state.step_count>24 || state.step_count!==state.tasks?.length ||
        ["repositories","repo_limits","spent_usd","planning_calls","planning_at_cap"].some(k=>Object.hasOwn(state,k))) throw malformed;
    return buildSnapshot(state,true,id);
  }
  function buildSnapshot(state,compact,goalID) {
    if (state?.view!==(goalID?"goal_usage":compact?"usage":"report") || !["demo","live"].includes(state.mode) ||
        !Number.isFinite(day(state.day)) || date(day(state.day))!==state.day || !Array.isArray(state.tasks)) throw malformed;
    if (!goalID && (!recorded(state.spent_usd) || !Array.isArray(state.repositories) ||
        (state.repo_limits!==undefined && (!state.repo_limits || typeof state.repo_limits!=="object" || Array.isArray(state.repo_limits))) ||
        !optionalFlag(state.planning_at_cap) || (compact && !state.repo_limits))) throw malformed;
    if (compact && (!Array.isArray(state.labels) ||
        state.labels.some(l=>!l || typeof l.stage!=="string" || (goalID && l.stage==="goal") || typeof l.name!=="string" ||
          typeof l.provider!=="string" || typeof l.model!=="string"))) throw malformed;
    const snapshot = new Date().toISOString();
    const end = day(state.day), demo = state.mode === "demo";
    const history = [], calls = [], issues = [];
    const repos = new Map(), providers = new Map(), models = new Map(), agents = new Map(), latest = new Map();
    function repository(name) {
      if (!text(name)) throw malformed;
      const key = name.toLowerCase();
      if (!repos.has(key)) repos.set(key,name);
      return repos.get(key);
    }
    const ledger = new Map();
    if (!goalID) {
      for (const name of state.repositories) repository(name);
      ledger.set("",state.spent_usd);
      for (const [name,load] of Object.entries(state.repo_limits || {})) {
        const repo=repository(name);
        if (!recorded(load?.spent_usd) || ledger.has(repo)) throw malformed;
        ledger.set(repo,load.spent_usd);
      }
    }

    // Only register labels after a receipt passes the time and status
    // checks. A later response can reuse an index for a different model.
    const labelKeys=compact ? new Array(state.labels.length) : null;
    function dimensions(r) {
      if (compact && labelKeys[r.label]) return labelKeys[r.label];
      const provider=r.provider || "";
      const model=JSON.stringify([provider,r.model || ""]);
      const agent=JSON.stringify([r.stage || "",r.name || ""]);
      providers.set(provider,provider || "未知服务商");
      models.set(model,providers.get(provider)+" / "+(r.model || "未知模型"));
      agents.set(agent,(stages.get(r.stage) || "其他")+" / "+(r.name || "未知角色"));
      const keys={provider,model,agent};
      if (compact) labelKeys[r.label]=keys;
      return keys;
    }
    // Resolve one receipt at a time without keeping an expanded copy.
    function receipt(c) {
      if (!compact) return c;
      if (!units(c?.label) || c.label>=state.labels.length ||
          typeof c.time!=="string" || typeof c.status!=="string") throw malformed;
      const {stage,name,provider,model}=state.labels[c.label];
      return {label:c.label,stage,name,provider,model,time:c.time,status:c.status,cost_usd:c.cost_usd,
        estimated:c.estimated,fallback:c.fallback,review_rejected:c.review_rejected,
        usage:{prompt_tokens:c.input,completion_tokens:c.output,cache_read_tokens:c.read,cache_write_tokens:c.write}};
    }
    // Only task calls participate in a task's running total. Independent
    // planning receipts use their settled cost, never the quote on top of it.
    function appendCall(r,repo,task,estimated=false) {
      const planning=task===null;
      if (!recorded(r?.cost_usd) || !units(r.usage?.prompt_tokens) || !units(r.usage?.completion_tokens) ||
          !optionalFlag(r.estimated) || !optionalFlag(r.fallback) || !optionalString(r.provider) ||
          !optionalString(r.model) || !optionalString(r.stage) || !optionalString(r.name) ||
          !optionalString(r.status) || (r.cache_read_usd!==undefined && !recorded(r.cache_read_usd)) ||
          (r.cache_write_usd!==undefined && !recorded(r.cache_write_usd))) throw malformed;
      const at=recordTime(r.time), completed=Math.floor(at / DAY);
      const statuses=planning ? ["ok","failed","interrupted"] : ["ok","failed","simulated"];
      if (!Number.isFinite(completed) || completed>end || !statuses.includes(r.status)) return null;
      // The report API already filters private labels. Do not infer missing
      // values from today's configuration, or fold different providers.
      const {provider,model,agent}=dimensions(r);
      const input=r.usage.prompt_tokens;
      const read=r.usage.cache_read_tokens ?? 0, write=r.usage.cache_write_tokens ?? 0;
      const valid=units(read) && units(write) && read+write<=input;
      const cost=r.status==="simulated" ? 0 : r.cost_usd;
      calls.push({repo,day:completed,time:r.time,at,task,estimated,provider,model,agent,cost_usd:cost,status:r.status,
        rejected:!planning && reviewRejected(r,state.mode),
        fallback:!!r.fallback,ms:r.status!=="interrupted" && !(estimated && !input && !r.usage.completion_tokens) && recorded(r.duration_ms) ? r.duration_ms : null,
        input,output:r.usage.completion_tokens,
        cacheInvalid:!valid,cacheReported:input>0 && valid && (r.usage.cache_read_tokens!=null || r.usage.cache_write_tokens!=null),
        read:valid ? read : 0,write:valid ? write : 0,
        readUSD:valid && read ? (r.cache_read_usd ?? 0) : 0, writeUSD:valid && write ? (r.cache_write_usd ?? 0) : 0});
      return cost;
    }

    const ids=goalID ? new Map() : new Set();
    const milestones=goalID ? new Map() : null;
    // Older clients check the original sequential sum exactly. Independently
    // reconcile the higher precision total against the same ordered steps.
    let stepCost=0;
    const settled={cost:0};
    for (const t of state.tasks) {
      if (!text(t?.id) || ids.has(t.id) || !text(t.status) || !recorded(t.cost_usd) ||
          !optionalString(t.source) || !optionalString(t.updated_at) || !optionalFlag(t.archived) ||
          (t.pr_number!=null && !units(t.pr_number)) || (t.attempt!==undefined && !units(t.attempt)) ||
          (compact && typeof t.created_at!=="string") ||
          ((compact || t.agent_calls!==undefined) && !Array.isArray(t.agent_calls))) throw malformed;
      if (goalID) {
        if (!validID(t.id) || t.repo!==state.repo) throw malformed;
        ids.set(t.id,ids.size+1);
        if(Object.hasOwn(t,"milestone")) {
          const name=t.milestone;
          if(!text(name) || name.length>80 || [...name].length>40 || /[\u0000-\u001f\u007f-\u009f]/.test(name)) throw malformed;
          milestones.set(t.id,name);
        }
        stepCost+=t.cost_usd;
        addCost(settled,"cost",t.cost_usd);
      } else ids.add(t.id);
      const repo = repository(t.repo);
      // Only this explicit task projection is part of the overview download.
      const summary = {
        id:t.id, repo:t.repo, source:t.source, status:t.status, archived:!!t.archived,
        created_at:t.created_at, updated_at:t.updated_at, attempt:t.attempt,
        cost_usd:t.cost_usd, pr_number:t.pr_number || null
      };
      const created = Math.floor(recordTime(t.created_at) / DAY);
      if (Number.isFinite(created) && created <= end) {
        history.push({repo,day:created,summary,
          missingCalls:demo && !t.agent_calls?.length && ["pr_open","merged","closed"].includes(t.status)});
      } else issues.push({repo,noDate:true});
      if (t.pr_number) {
        const key = pullKey(t), prior = latest.get(key);
        const at = Date.parse(t.updated_at) || 0;
        if (!prior || at > prior.at) latest.set(key,{at,status:t.status});
        else if (at === prior.at && t.status !== prior.status) prior.status = "unknown";
      }
      const records = t.agent_calls || [];
      let omitted = 0;
      const tracked={cost:0};
      for (const r of records) {
        const cost=appendCall(receipt(r),repo,t.id,r?.estimated===true);
        if (cost===null) omitted++;
        else addCost(tracked,"cost",cost);
      }
      const capped = records.length >= 100;
      const mismatch = costMismatch(tracked.cost,summary.cost_usd,records.length);
      if (capped || omitted || mismatch) issues.push({repo,...(goalID?{task:t.id}:{}),capped,omitted,mismatch});
    }
    // The server sums these same task totals in step order. Retained
    // receipts may cover only part of the lifetime cost of a step.
    if (goalID && (stepCost!==state.cost_usd || !recorded(settled.cost) ||
        (Object.hasOwn(state,"settled_cost_usd") && state.settled_cost_usd!==settled.cost))) throw malformed;
    const planning=!goalID && !demo && Object.hasOwn(state,"planning_calls");
    if (planning) {
      if (!Array.isArray(state.planning_calls)) throw malformed;
      for (const p of state.planning_calls) {
        const call=receipt(p?.call);
        if (!text(p?.repo) || call?.stage!=="goal" || typeof p.estimated!=="boolean") throw malformed;
        if (call.status==="running") continue;
        const repo=repository(p.repo);
        if (appendCall(call,repo,null,p.estimated || call.estimated===true)===null) issues.push({repo,omitted:1,planning:true});
      }
    }
    const result={snapshot,end,month:day(date(end).slice(0,7)+"-01"),demo,history,calls,issues,planning,
      planningAtCap:planning && (state.planning_at_cap===true || state.planning_calls.length>=64),
      repos,providers,models,agents,latest,ledger};
    if (goalID) {
      result.goal={id:goalID,repo:state.repo,step_count:state.step_count,cost_usd:settled.cost};
      result.steps=ids;
      result.milestones=milestones;
      // The chronological task list can omit undated steps. The ordered
      // amounts come from the authorized goal, even for steps with no calls.
      result.stepCosts=state.tasks.map(t=>t.cost_usd);
    }
    return result;
  }

  // Each open page owns its own validated snapshot. resource only returns
  // the previous object after checking the session and a matching 304.
  const validators=new WeakMap();
  async function readView(view,decode,signal,prior) {
    const path="state?view="+view, cached=validators.get(prior?.data);
    if (!cached || cached.path!==path || cached.etag!==prior.etag ||
        (prior.path!==undefined && prior.path!==path)) prior=undefined;
    const {etag,data,tag}=await resource(path,undefined,signal,prior);
    if (prior && data===prior.data && etag===prior.etag) return {etag,tag,data};
    const result=decode(data);
    if (etag) validators.set(result,{path,etag});
    return {etag,tag,data:result};
  }
  const readReport=(signal,prior)=>readView("report",snapshotOf,signal,prior);
  const readUsage=(signal,prior)=>readView("usage",usageSnapshotOf,signal,prior);
  async function readGoalUsage(id,signal,prior) {
    if (!validID(id)) throw malformed;
    return readView("usage&goal="+id,state=>goalUsageSnapshotOf(state,id),signal,prior);
  }
  // A model's display name alone does not identify its provider. Preserve
  // the distinct unknown provider ("") when no filter is set (undefined).
  function modelOptions(models,provider) {
    const entries=Array.from(models);
    return provider===undefined?entries:entries.filter(([key])=>JSON.parse(key)[0]===provider);
  }
  window.ForgeReportData = Object.freeze({snapshotOf,usageSnapshotOf,goalUsageSnapshotOf,readReport,readUsage,readGoalUsage,
    modelOptions,malformed,usd,addCost,costShare,costMismatch,costChange,date,day,pullKey,reviewRejected});
})();
