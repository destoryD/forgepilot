(() => {
  "use strict";

  const DAY = 86400000;
  const day = t => typeof t==="string" ? Math.floor(Date.parse(t) / DAY) : NaN;
  const date = n => new Date(n * DAY).toISOString().slice(0,10);
  const dollars = new Intl.NumberFormat("en-US",{minimumFractionDigits:2,maximumFractionDigits:6});
  function usd(n) {
    if (!Number.isFinite(n) || n<0) return "—";
    if (n>0 && n<1e-6) return "＜$0.000001";
    // Grouping the same receipts by day or source can put their sum just
    // below a half-microdollar. Correct only display ties, never the ledger.
    const micros=n*1e6;
    const gap=Math.floor(micros)+.5-micros;
    const tolerance=Math.min(2*Number.EPSILON*micros,1e-6);
    if (micros<Number.MAX_SAFE_INTEGER && gap>=0 && gap<=tolerance) n=Math.ceil(micros)/1e6;
    return "$"+dollars.format(n || 0);
  }
  const stages = new Map([["code","编码"],["review","审查"],["plan","规划"],["goal","目标规划"]]);
  const pullKey = t => t.repo.toLowerCase()+"#"+t.pr_number;
  // A completed request and a positive review are independent outcomes.
  // Never infer a verdict from a historical failure or a role name.
  const reviewRejected = (call,mode) => mode==="live" && call.stage==="review" &&
    call.status==="ok" && call.review_rejected===true;

  // A missing call list means no retained calls only in the dedicated report
  // view. Never treat a dashboard summary or an old server as a zero report.
  const malformed = Symbol("incomplete report");
  const recorded = n => Number.isFinite(n) && n >= 0;
  const units = n => Number.isSafeInteger(n) && n>=0;
  const text = s => typeof s==="string" && s.trim()!=="";
  const optionalString = s => s===undefined || typeof s==="string";
  const optionalFlag = b => b===undefined || typeof b==="boolean";
  // Missing or undated history is counted in coverage. Timestamps without
  // a zone must not drift between days according to the viewer's locale.
  const stamp = /^\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))?$/;
  function recordDay(time) {
    if (!optionalString(time)) throw malformed;
    if (!time || time.startsWith("0001-") || !stamp.test(time)) return NaN;
    const value=day(time);
    // Date.parse normalizes 24:00 and February 30 into the next day.
    if (!Number.isFinite(value) || time.slice(11,13)==="24") return NaN;
    if (time.slice(8,10)>="29") {
      const local=time.slice(0,10);
      if (date(day(local))!==local) return NaN;
    }
    return value;
  }
  function snapshotOf(state) {
    if (state?.view!=="report" || !["demo","live"].includes(state.mode) ||
        !Number.isFinite(day(state.day)) || date(day(state.day))!==state.day || !recorded(state.spent_usd) ||
        (state.repo_limits!==undefined && (!state.repo_limits || typeof state.repo_limits!=="object" || Array.isArray(state.repo_limits))) ||
        !optionalFlag(state.planning_at_cap) || !Array.isArray(state.tasks) || !Array.isArray(state.repositories)) throw malformed;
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
    for (const name of state.repositories) repository(name);
    const ledger = new Map([["",state.spent_usd]]);
    for (const [name,load] of Object.entries(state.repo_limits || {})) {
      const repo=repository(name);
      if (!recorded(load?.spent_usd) || ledger.has(repo)) throw malformed;
      ledger.set(repo,load.spent_usd);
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
      const completed=recordDay(r.time);
      const statuses=planning ? ["ok","failed","interrupted"] : ["ok","failed","simulated"];
      if (!Number.isFinite(completed) || completed>end || !statuses.includes(r.status)) return null;
      // The report API already filters private labels. Do not infer missing
      // values from today's configuration, or fold different providers.
      const provider=r.provider || "";
      const model=JSON.stringify([provider,r.model || ""]);
      const agent=JSON.stringify([r.stage || "",r.name || ""]);
      providers.set(provider,provider || "未知服务商");
      models.set(model,providers.get(provider)+" / "+(r.model || "未知模型"));
      agents.set(agent,(stages.get(r.stage) || "其他")+" / "+(r.name || "未知角色"));
      const input=r.usage.prompt_tokens;
      const read=r.usage.cache_read_tokens ?? 0, write=r.usage.cache_write_tokens ?? 0;
      const valid=units(read) && units(write) && read+write<=input;
      const cost=r.status==="simulated" ? 0 : r.cost_usd;
      calls.push({repo,day:completed,time:r.time,at:Date.parse(r.time),task,estimated,provider,model,agent,cost_usd:cost,status:r.status,
        rejected:!planning && reviewRejected(r,state.mode),
        fallback:!!r.fallback,ms:r.status!=="interrupted" && !(estimated && !input && !r.usage.completion_tokens) && recorded(r.duration_ms) ? r.duration_ms : null,
        input,output:r.usage.completion_tokens,
        cacheInvalid:!valid,cacheReported:input>0 && valid && (r.usage.cache_read_tokens!=null || r.usage.cache_write_tokens!=null),
        read:valid ? read : 0,write:valid ? write : 0,
        readUSD:valid && read ? (r.cache_read_usd ?? 0) : 0, writeUSD:valid && write ? (r.cache_write_usd ?? 0) : 0});
      return cost;
    }

    const ids=new Set();
    for (const t of state.tasks) {
      if (!text(t?.id) || ids.has(t.id) || !text(t.status) || !recorded(t.cost_usd) ||
          !optionalString(t.source) || !optionalString(t.updated_at) || !optionalFlag(t.archived) ||
          (t.pr_number!=null && !units(t.pr_number)) || (t.attempt!==undefined && !units(t.attempt)) ||
          (t.agent_calls!==undefined && !Array.isArray(t.agent_calls))) throw malformed;
      ids.add(t.id);
      const repo = repository(t.repo);
      // Only this explicit task projection is part of the overview download.
      const summary = {
        id:t.id, repo:t.repo, source:t.source, status:t.status, archived:!!t.archived,
        created_at:t.created_at, updated_at:t.updated_at, attempt:t.attempt,
        cost_usd:t.cost_usd, pr_number:t.pr_number || null
      };
      const created = recordDay(t.created_at);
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
      let omitted = 0, tracked = 0;
      for (const r of records) {
        const cost=appendCall(r,repo,t.id,r?.estimated===true);
        if (cost===null) omitted++;
        else tracked+=cost;
      }
      const capped = records.length >= 100;
      const mismatch = Math.abs(tracked-summary.cost_usd) > 1e-10 * Math.max(1,tracked);
      if (capped || omitted || mismatch) issues.push({repo,capped,omitted,mismatch});
    }
    const planning=!demo && Object.hasOwn(state,"planning_calls");
    if (planning) {
      if (!Array.isArray(state.planning_calls)) throw malformed;
      for (const p of state.planning_calls) {
        if (!text(p?.repo) || p.call?.stage!=="goal" || typeof p.estimated!=="boolean") throw malformed;
        if (p.call.status==="running") continue;
        const repo=repository(p.repo);
        if (appendCall(p.call,repo,null,p.estimated || p.call.estimated===true)===null) issues.push({repo,omitted:1,planning:true});
      }
    }
    return {snapshot,end,month:day(date(end).slice(0,7)+"-01"),demo,history,calls,issues,planning,
      planningAtCap:planning && (state.planning_at_cap===true || state.planning_calls.length>=64),
      repos,providers,models,agents,latest,ledger};
  }

  // Each open page owns its own validated snapshot. resource only returns
  // the previous object after checking the session and a matching 304.
  async function readReport(signal,prior) {
    const {etag,data,tag}=await resource("state?view=report",undefined,signal,prior);
    return {etag,tag,data:prior && data===prior.data ? data : snapshotOf(data)};
  }
  // A model's display name alone does not identify its provider. Preserve
  // the distinct unknown provider ("") when no filter is set (undefined).
  function modelOptions(models,provider) {
    const entries=Array.from(models);
    return provider===undefined?entries:entries.filter(([key])=>JSON.parse(key)[0]===provider);
  }
  window.ForgeReportData = Object.freeze({snapshotOf,readReport,modelOptions,malformed,usd,date,day,pullKey,reviewRejected});
})();
