(() => {
  "use strict";

  const {readReport,malformed,usd,addCost,costMismatch,date,pullKey} = window.ForgeReportData;
  const pct = (n,total) => total ? (100*n/total).toFixed(1)+"%" : "—";
  const count = n => n.toLocaleString("en-US");
  const latency = ms => ms == null ? "—" : ms < 1000 ? Math.round(ms)+" ms" : (ms/1000).toFixed(2)+" s";
  const escape = s => String(s).replace(/[&<>"']/g, c =>
    ({"&":"&amp;", "<":"&lt;", ">":"&gt;", '"':"&quot;", "'":"&#39;"})[c]);
  const sourceNames = new Map(Object.entries({
    manual:"手动创建", issue:"GitHub Issue", todo:"代码待办", ci:"持续集成", goal:"长期目标",
    duplicate:"重复代码", missing_test:"缺失测试", missing_doc:"缺失文档", fixme:"修复标记"
  }));
  const statusNames = new Map(Object.entries({
    queued:"排队中", running:"执行中", testing:"测试中", reviewing:"审查中", publishing:"发布中",
    awaiting_approval:"待审批", pr_open:"已提 PR", merged:"已合并", closed:"已关闭", failed:"失败", cancelled:"已取消"
  }));
  function sumCost(rows,key="cost_usd") {
    const result={total:0};
    for(const row of rows) addCost(result,"total",row[key]);
    return result.total;
  }

  function groups(rows,key) {
    const index = new Map();
    for (const row of rows) {
      const id = key(row);
      if (!index.has(id)) index.set(id,[]);
      index.get(id).push(row);
    }
    return [...index].sort((a,b) => b[1].length-a[1].length);
  }

  function counts(tasks,key,names) {
    return groups(tasks,t => names.get(t[key]) || "其他").map(([name,rows]) => [name,rows.length]);
  }

  function prs(tasks,s) {
    if (s.demo) {
      const total = tasks.filter(t => t.status==="pr_open").length;
      return {total,rate:"—",rows:[["模拟草稿",total]]};
    }
    const keys = new Set(tasks.filter(t => t.pr_number).map(pullKey));
    const totals = {merged:0,closed:0,pr_open:0};
    for (const key of keys) {
      const status = s.latest.get(key)?.status;
      if (Object.hasOwn(totals,status)) totals[status]++;
    }
    const known = totals.merged+totals.closed+totals.pr_open;
    return {total:keys.size, rate:pct(totals.merged,known), rows:[
      ["已合并",totals.merged],["关闭未合并",totals.closed],["待合并",totals.pr_open],["状态待确认",keys.size-known]
    ]};
  }

  function distribution(title,rows,description) {
    const total = rows.reduce((n,row)=>n+row[1],0);
    const bars = rows.map(([name,n]) => `<li><span>${name}</span><progress aria-label="${name}"
      max="${total||1}" value="${n}"></progress><b>${n}</b><small>${pct(n,total)}</small></li>`).join("");
    return `<section><h3>${title}</h3><ul class="rp-bars">${bars}</ul><p>${description}</p></section>`;
  }

  function buckets(rows,start,end) {
    const days = end-start+1;
    const width = Math.max(1,Math.ceil(days/30));
    const bins = Array.from({length:Math.ceil(days/width)},(_,i) => {
      const from = start+i*width;
      return {from_utc:date(from),through_utc:date(Math.min(end,from+width-1)),total:0,failed:0,cost_usd:0};
    });
    for (const row of rows) {
      const bin = bins[Math.floor((row.day-start)/width)];
      bin.total++;
      addCost(bin,"cost_usd",row.cost_usd || 0);
      if ((row.summary || row).status==="failed") bin.failed++;
    }
    return bins;
  }

  function trend(bins,cost=false) {
    const field=cost?"cost_usd":"total";
    const peak=bins.reduce((a,b)=>a[field]>=b[field]?a:b);
    const max=peak[field];
    const bars = bins.map(({from_utc,through_utc,total,failed,cost_usd}) => {
      const label = from_utc+(from_utc===through_utc ? "" : " 至 "+through_utc);
      const detail = label + (cost ? ` · 记录 ${total} 次，费用 ${usd(cost_usd,total)}` : ` · 创建 ${total} 项，当前失败 ${failed} 项`);
      const n = cost ? cost_usd : total;
      return `<button type="button" aria-label="${detail}" class="rp-column">
        <span style="height:${max ? 100*n/max : 0}%;min-height:${n?3:0}px">
          <i style="height:${!cost && total ? failed/total*100 : 0}%"></i></span></button>`;
    }).join("");
    const start = bins[0].from_utc, end = bins[bins.length-1].through_utc;
    return `<section class="rp-trend${cost ? " rp-cost" : ""}"><div class="rp-caption">
      ${cost ? "<h3>调用费用趋势</h3><span>已记录费用 · USD</span>" :
        "<h3>任务创建趋势</h3><span>全部任务</span><span>其中当前失败</span>"}</div>
      <div class="rp-plot"><span>${cost ? usd(max,peak.total) : max}</span>${bars}
        ${cost && !max ? '<small class="rp-zero">所选调用的已记录费用为零</small>' : ""}
      </div>
      <div class="rp-axis"><span>${start}</span><span>${start===end?"":end}</span></div>
      <p id="report-${cost?"cost-":""}point" aria-live="polite"></p></section>`;
  }

  function stats(rows) {
    return `<div class="rp-stats">${rows.map(([name,value,sub,id]) =>
      `<div><span>${name}</span><strong${id?' id="report-'+id+'"':""}>${value}</strong><small>${sub}</small></div>`).join("")}</div>`;
  }

  const pageSize = 10;
  function breakdown(tables,id,title,headers,rows,description) {
    if (!rows.length) return "";
    tables.push({id,headers,rows});
    return `<section id="report-${id}" class="rp-breakdown"><h3>${title}</h3>
      <div class="rp-scroll" tabindex="0" aria-label="${title}">
        <div>${headers.map(label=>"<span>"+label+"</span>").join("")}</div><ul></ul>
      </div>
      ${rows.length>pageSize ? `<div class="rp-pager" role="group" aria-label="${title}分页">
        <span role="status"></span>
        <button class="btn" data-rp-page="prev" aria-label="${title}上一页">上一页</button>
        <button class="btn" data-rp-page="next" aria-label="${title}下一页">下一页</button>
      </div>`:""}
      <p>${description}</p></section>`;
  }

  function pageTable(section,{id,headers,rows},pages) {
    const list=section.querySelector("ul"), pager=section.querySelector(".rp-pager");
    const label=value=>Array.isArray(value)?`${escape(value[0])}<small>${escape(value[1])}</small>`:escape(value);
    const last=Math.floor((rows.length-1)/pageSize);
    const prev=pager?.querySelector("[data-rp-page=prev]"), next=pager?.querySelector("[data-rp-page=next]");
    function show(page) {
      pages.set(id,page);
      const start=page*pageSize, end=Math.min(rows.length,start+pageSize);
      list.innerHTML=rows.slice(start,end).map(row=>`<li>${row.map((value,i)=>
        i ? `<span data-label="${headers[i]}">${escape(value)}</span>` : `<b>${label(value)}</b>`).join("")}</li>`).join("");
      list.parentElement.scrollTop=0;
      if (!pager) return;
      pager.querySelector("span").textContent=(start+1)+"–"+end+" / "+rows.length;
      prev.disabled=page===0;
      next.disabled=page===last;
      prev.onclick=()=>turn(page-1);
      next.onclick=()=>turn(page+1);
    }
    function turn(page) {
      show(page);
      const table=list.parentElement;
      table.focus({preventScroll:true});
      table.scrollIntoView({block:"start",inline:"nearest"});
    }
    show(Math.min(pages.get(id) || 0,last));
  }

  function overview(s,rows,bins,tables) {
    if (!rows.length) return `<section class="rp-empty"><h3>没有符合条件的任务</h3><p>请选择其他日期范围或仓库。</p></section>`;
    const tasks = rows.map(row=>row.summary);
    const failures = list => list.filter(t=>t.status==="failed");
    const failed = failures(tasks);
    const pulls = prs(tasks,s);
    const repoRows = groups(rows,row=>row.repo).map(([repo,items])=>{
      const subset = items.map(row=>row.summary);
      const p = prs(subset,s);
      return [repo,items.length,failures(subset).length,p.total,p.rate,usd(sumCost(subset),subset.length)];
    });
    return stats([
      ["任务总数",tasks.length,"含归档 "+tasks.filter(t=>t.archived).length+" 项"],
      [s.demo?"模拟 PR":"关联 PR",pulls.total,`已合并率 <b id="report-merge-rate">${pulls.rate}</b>`],
      ["当前失败",failed.length,"占任务 "+pct(failed.length,tasks.length)],
      ["任务累计费用",usd(sumCost(tasks),tasks.length),"含所选任务的全部尝试"]
    ]) + trend(bins) +
      breakdown(tables,"repositories","仓库活跃度",["仓库","新建任务","当前失败",s.demo?"模拟 PR":"关联 PR","已合并率","累计费用"],
        repoRows,"按所选时段新建的任务数排列，费用包括这些任务在其他日期的调用。") +
      `<div class="rp-panels">
        ${distribution("任务来源",counts(tasks,"source",sourceNames),"同一任务的多次执行只计一次。")}
        ${distribution("任务状态",counts(tasks,"status",statusNames),"归档保留原有状态，比例以全部所选任务为分母。")}
        ${distribution("PR 合并状态",pulls.rows,s.demo ? "本地演示按模拟草稿任务计数，不计算真实合并率。" :
          "按仓库和编号去重，读取快照中该 PR 最新任务的状态。已合并率分母为已合并、关闭未合并与待合并之和，排除状态待确认。")}
        ${distribution("失败任务来源",counts(failed,"source",sourceNames),failed.length ?
          "按当前失败任务数计算占比，不含重试后成功的任务。" : "所选任务中没有当前失败的任务。")}
      </div>`;
  }

  function summarizeCalls(rows,includePlanning=false) {
    const live = rows.filter(c=>c.status!=="simulated");
    const failed = live.filter(c=>c.status==="failed").length;
    const finished=live.filter(c=>c.status!=="interrupted").length;
    const plans=includePlanning ? live.filter(c=>c.task===null) : [];
    const estimates=plans.filter(c=>c.estimated);
    const taskEstimates=live.filter(c=>c.task && c.estimated);
    const ms = live.map(c=>c.ms).filter(n=>n!=null).sort((a,b)=>a-b);
    const usageCalls=live.filter(c=>c.input || c.output).length;
    return {
      calls:rows.length, tasks:new Set(rows.map(c=>c.task).filter(Boolean)).size, simulated:rows.length-live.length,
      live:live.length, finished, failed, fallback:live.filter(c=>c.fallback).length,
      task_estimated:taskEstimates.length,task_estimated_usd:sumCost(taskEstimates),
      failure_ratio:finished ? failed/finished : null,
      ...(includePlanning ? {
        planning_calls:plans.length, planning_usd:sumCost(plans),
        planning_estimated:estimates.length, planning_estimated_usd:sumCost(estimates),
        planning_interrupted:plans.filter(c=>c.status==="interrupted").length
      } : {}),
      duration_samples:ms.length,
      mean_ms:ms.length ? ms.reduce((v,n)=>v+n,0)/ms.length : null,
      p95_ms:ms.length ? ms[Math.ceil(ms.length*.95)-1] : null,
      usage_calls:usageCalls,cache_reported_calls:live.filter(c=>c.cacheReported).length,
      input_tokens:live.reduce((v,c)=>v+c.input,0), output_tokens:live.reduce((v,c)=>v+c.output,0),
      cache_read_tokens:live.reduce((v,c)=>v+c.read,0), cache_write_tokens:live.reduce((v,c)=>v+c.write,0),
      cache_read_usd:sumCost(live,"readUSD"), cache_write_usd:sumCost(live,"writeUSD"),
      no_tokens:live.length-usageCalls,cost_usd:sumCost(live)
    };
  }

  const pair=(a,b)=>count(a)+" / "+count(b);
  const tokens=m=>m.usage_calls ? pair(m.input_tokens,m.output_tokens) : "—";
  const measured=m=>pair(m.usage_calls,m.live);
  const split=m=>m.usage_calls ? pair(m.cache_reported_calls,m.usage_calls) : "—";
  function usageBreakdown(key,title,labels,rows,tables) {
    const details = groups(rows,c=>c[key]).map(([id,items])=>{
      const m = summarizeCalls(items);
      const name=labels.get(id);
      const label=m.live?[name,"用量 "+measured(m)+" · 缓存拆分 "+split(m)]:name;
      return [label,m.calls,pct(m.failed,m.finished),latency(m.mean_ms),tokens(m),usd(m.cost_usd,m.live)];
    });
    return breakdown(tables,"by-"+key,title,[key==="model"?"服务商 / 模型":"阶段 / Agent","次数","失败率","平均耗时","输入 / 输出","费用"],
      details,"按调用次数排序。备用模型和重试分别计入实际使用的模型、角色。");
  }

  function coverage(s,repo) {
    const list = s.issues.filter(i=>!repo || i.repo===repo);
    return {
      max_calls_per_task:100,
      includes_planning:s.planning,
      ...(s.planning ? {max_planning_records:64,planning_at_cap:s.planningAtCap} : {}),
      tasks_at_cap:list.filter(i=>i.capped).length,
      tasks_cost_mismatch:list.filter(i=>i.mismatch).length,
      omitted_calls:list.reduce((n,i)=>n+(i.omitted||0),0),
      omitted_tasks:list.filter(i=>i.noDate).length
    };
  }

  function notes(c,usage) {
    const alerts = [];
    if (usage) {
      if (c.daily_mismatch) alerts.push("今日可见调用费用与当日调度计费存在差额。");
      if (c.planning_at_cap) alerts.push("目标规划已达全局 64 条记录上限，早期调用可能被截断。");
      if (c.tasks_at_cap) alerts.push(c.tasks_at_cap+" 个任务已达记录上限，早期调用可能被截断。");
      if (c.omitted_calls) alerts.push(c.omitted_calls+" 条调用因时间或状态无效未计入。");
      if (c.tasks_cost_mismatch) alerts.push(c.tasks_cost_mismatch+" 个任务的累计费用与留存记录不符，差额无法归属到模型或日期。");
    } else if (c.omitted_tasks) alerts.push(c.omitted_tasks+" 个任务的创建时间无效，已排除。");
    const info = usage ? "每个任务最多保留最近 100 条调用。费用按留存记录估算，旧记录可能不完整。" : "";
    if (usage && (c.tasks_at_cap || c.omitted_calls || c.tasks_cost_mismatch || c.planning_at_cap)) alerts.unshift("当前仓库范围的历史记录存在缺口风险。");
    return `<p id="report-coverage" ${alerts.length?'class="rp-warning"':""}>${alerts.join("")}${info}</p>`;
  }

  function planningNote(s,m,period,terms) {
    if (s.demo) return "";
    if (!s.planning) return '<p id="report-planning" class="rp-description">当前报告不含目标规划调用，调度计费仍可能包含这部分费用。</p>';
    return `<p id="report-planning" class="rp-description">
      所选时段包含 <b id="report-planning-calls">${m.planning_calls}</b> 次独立目标规划，共 <b id="report-planning-cost">${usd(m.planning_usd,m.planning_calls)}</b>。
      其中 <b id="report-planning-estimated">${m.planning_estimated}</b> 次按估算记账（${usd(m.planning_estimated_usd,m.planning_estimated)}），
      <b id="report-planning-interrupted">${m.planning_interrupted}</b> 次中断。中断不计入失败率和耗时。
      今日与本月费用中的规划估算分别为 ${usd(period.today_planning_estimated_usd,terms.todayEstimates)} 和 ${usd(period.month_planning_estimated_usd,terms.monthEstimates)}。
      全局最多保留最近 64 条规划，不含运行中的调用。独立规划不计入任务数或 PR 数。</p>`;
  }

  function usagePanel(s,rows,bins,metrics,period,terms,tables) {
    const m = metrics;
    const cacheCost=value=>m.cache_reported_calls?usd(value,m.cache_reported_calls):"—";
    const today = period.today_usd;
    const ledger = period.daily_ledger_usd;
    const context = ledger == null ? "已记录 · "+date(s.end) : "当日调度计费 "+usd(ledger,terms.today);
    const description = s.demo ? "演示只记录模拟调用，不产生模型用量。" :
      "审查要求修改共 "+count(rows.filter(c=>c.rejected).length)+" 次，不计入调用失败。旧版失败记录可能包含审查退回。"+
      "平均耗时和 P95 取自 "+m.duration_samples+" 条实仓调用，不含调度排队。"+
      (m.no_tokens ? "有 "+m.no_tokens+" 条调用没有正数 Token 记录，实际用量可能更高。" : "");
    return stats([
      ["调用记录",m.calls,"涉及 "+m.tasks+" 个任务","calls"],
      ["平均耗时",latency(m.mean_ms),"P95 "+latency(m.p95_ms),"latency"],
      ["调用失败率",pct(m.failed,m.finished),"失败 "+m.failed+" / 已结束 "+m.finished,"errors"],
      ["输入 / 输出 Token",tokens(m),`<span id="report-token-coverage">${m.live?"用量已记录 "+measured(m)+" 次":"暂无实仓调用"}</span>`,"tokens"]
    ]) + stats([
      ["所选时段费用",usd(m.cost_usd,m.live),"含失败和重试","cost"],
      ["今日费用",usd(today,terms.today),context,"today"],
      ["备用模型调用",m.fallback,"实仓调用 "+m.live+" 次","fallback"],
      ["本月至今费用",usd(period.month_usd,terms.month),date(s.month)+" 起","month"]
    ]) + stats([
      ["缓存读取 / 写入 Token",m.cache_reported_calls ? pair(m.cache_read_tokens,m.cache_write_tokens) : "—",
        `<span id="report-cache-coverage">${m.usage_calls?"拆分已上报 "+split(m)+" 次":"暂无可核对的用量"}</span>`,"cache-tokens"],
      ["缓存费用",cacheCost(m.cache_read_usd+m.cache_write_usd),"已含在所选时段费用中","cache-cost"],
      ["读取费用",cacheCost(m.cache_read_usd),"按调用时生效的单价","cache-read"],
      ["写入费用",cacheCost(m.cache_write_usd),"仅统计已报告的写入","cache-write"]
    ]) + (m.task_estimated ? `<p class="rp-warning" id="report-task-estimates">其中 ${m.task_estimated} 次任务调用缺少完整用量，已按估算计入 ${usd(m.task_estimated_usd,m.task_estimated)}。请与服务商账单核对。</p>` : "") + planningNote(s,m,period,terms) +
      `<p class="rp-description">今日和本月按快照日计算，应用仓库、模型和 Agent 筛选，独立于所选时段。用量覆盖按实仓调用计算，缓存拆分覆盖按有用量的调用计算。缓存读写已含在输入中，明确上报的零值计入覆盖。${description}</p>` +
      (m.calls ? trend(bins,true) +
        usageBreakdown("model","模型用量",s.models,rows,tables) +
        usageBreakdown("agent","Agent 用量",s.agents,rows,tables) :
        '<section class="rp-empty"><h3>所选时段没有匹配的调用记录</h3><p>可调整时间范围、仓库、模型或 Agent。</p></section>');
  }

  function download(data,name) {
    const file = new Blob([JSON.stringify(data,null,2)+"\n"],{type:"application/json"});
    const a = document.createElement("a");
    a.href = URL.createObjectURL(file);
    a.download = name+".json";
    a.click();
    setTimeout(()=>URL.revokeObjectURL(a.href),1000);
  }

  function open() {
    const modal = document.createElement("section");
    modal.id = "pilot-report";
    modal.setAttribute("aria-labelledby","report-title");
    modal.innerHTML = `
      <header class="dialog-title"><h2 id="report-title">运行报告</h2>
        <small id="report-mode"></small>
        <button class="plain" id="report-refresh" aria-label="刷新运行报告">刷新</button>
        <button class="plain square" id="report-close" aria-label="关闭运行报告" autofocus>×</button>
      </header>
      <div class="rp-controls" id="report-filters" hidden>
        <div class="rp-switch" role="group" aria-label="报告类型">
          <button class="plain" id="report-overview" aria-controls="report-body">任务概览</button>
          <button class="plain" id="report-usage" aria-controls="report-body">模型调用</button>
        </div>
        <select id="report-range" aria-label="时间范围">
          <option value="7">近 7 天</option><option value="30">近 30 天</option>
          <option value="month">本月至今</option><option value="all">全部时间</option>
        </select>
        <select id="report-repo" aria-label="选择仓库"><option value="">全部仓库</option></select>
        <select id="report-model" aria-label="选择模型"><option value="">全部模型</option></select>
        <select id="report-agent" aria-label="选择 Agent"><option value="">全部 Agent</option></select>
      </div>
      <div id="report-body" tabindex="0" aria-label="运行统计"></div>
      <footer><span id="report-snapshot"></span>
        <button class="btn" id="report-export" disabled>导出 JSON</button>
      </footer>`;
    const el = id => modal.querySelector("#report-"+id);
    const range = el("range"), repo = el("repo"), body = el("body");
    const model = el("model"), agent = el("agent"), save = el("export");
    const pages=new Map(), selection=new Map();
    let usage=false, s, validated, generation=0, active, disposed=false;

    function populate(field,index) {
      const selected=selection.get(field);
      for (const [value,label] of [...index].sort((a,b)=>a[1].localeCompare(b[1]))) field.add(new Option(label,value));
      if (selected && index.has(selected)) field.value=selected;
      else if (selected) {
        // Do not broaden a selected repository or model after a permissions
        // change. Require an explicit choice without retaining the old label.
        const unavailable=new Option("原条件不可用","unavailable");
        unavailable.disabled=true;
        field.add(unavailable);
        field.value=unavailable.value;
      }
    }

    function refresh() {
      if (!s || !modal.open) return;
      const {end,month,snapshot} = s;
      el("overview").setAttribute("aria-pressed",String(!usage));
      el("usage").setAttribute("aria-pressed",String(usage));
      model.hidden = agent.hidden = !usage;
      if ([repo,...(usage?[model,agent]:[])].some(field=>field.selectedOptions[0]?.disabled)) {
        body.innerHTML='<section class="rp-empty" role="status"><h3>原筛选条件已不可用</h3><p>请选择新的筛选条件后查看报告。</p></section>';
        save.disabled=true;
        save.onclick=null;
        return;
      }

      // Select calls by completion date even when the task was created in an
      // earlier period. Never allocate an entire task's cost to one participant.
      const eligible = (usage ? s.calls : s.history).filter(row=>
        (!repo.value || row.repo===repo.value) && (!usage ||
          (!model.value || row.model===model.value) && (!agent.value || row.agent===agent.value)));
      const all = range.value==="all";
      const days = all ? null : range.value==="month" ? end-month+1 : Number(range.value);
      const start = all ? eligible.reduce((min,row)=>Math.min(min,row.day),end) : end-days+1;
      const rows = eligible.filter(row=>row.day>=start);
      const bins = buckets(rows,start,end);
      const bounds = coverage(s,repo.value);
      const data = {snapshot,mode:s.demo?"demo":"live",filter:{
        repo:repo.value||null,days,from_utc:date(start),through_utc:date(end),include_archived:true
      },coverage:bounds};
      let content = "";
      const tables=[];
      if (usage) {
        // These counts guide display rounding only. Keep them out of the
        // exported period, whose daily and monthly scopes differ from rows.
        const terms={};
        const amount=(key,items)=>{
          terms[key]=items.length;
          return sumCost(items);
        };
        const period = {
          today_usd:amount("today",eligible.filter(c=>c.day===end)),
          month_from_utc:date(month),month_usd:amount("month",eligible.filter(c=>c.day>=month)),
          daily_ledger_usd:!agent.value && !model.value ? s.ledger.get(repo.value) ?? null : null
        };
        if (s.planning) {
          period.today_planning_estimated_usd=amount("todayEstimates",eligible.filter(c=>c.task===null && c.estimated && c.day===end));
          period.month_planning_estimated_usd=amount("monthEstimates",eligible.filter(c=>c.task===null && c.estimated && c.day>=month));
        }
        const metrics = summarizeCalls(rows,s.planning);
        bounds.daily_mismatch = period.daily_ledger_usd != null && costMismatch(period.daily_ledger_usd,period.today_usd,terms.today);
        // A custom model or agent name can be sensitive. The aggregate export
        // records the applied dimensions without serializing those identifiers.
        data.filter.model_filtered = !!model.value;
        data.filter.agent_filtered = !!agent.value;
        Object.assign(data,{basis:"retained_call_completion",metrics,period,trend:bins});
        content = usagePanel(s,rows,bins,metrics,period,terms,tables);
        save.title = "仅导出调用汇总与趋势，不含模型和角色名称、任务或调用原文";
      } else {
        Object.assign(data,{basis:"task_creation",tasks:rows.map(row=>row.summary)});
        content = overview(s,rows,bins,tables);
        save.title = "导出所选任务摘要，不含代码、标题、描述、日志或模型调用";
      }
      body.innerHTML = `<p class="rp-period" role="status">${date(start)} 至 ${date(end)} UTC ·
        按${usage?"调用完成":"任务创建"}日 · 含归档</p>`+notes(bounds,usage)+content;
      for (const table of tables) pageTable(el(table.id),table,pages);
      body.scrollTop = 0;
      const bars = body.querySelectorAll(".rp-column");
      for (const bar of bars) {
        bar.onfocus = bar.onmouseenter = bar.onclick = () => {
          for (const b of bars) b.classList.toggle("active",bar===b);
          el(usage?"cost-point":"point").textContent = bar.getAttribute("aria-label");
        };
      }
      if (bars.length) bars[bars.length-1].onclick();
      save.disabled = !rows.length;
      save.onclick = () => download(data,"forgepilot-"+(usage?"usage-":"report-")+date(end));
    }
    function resetSnapshot() {
      s=validated=undefined;
      save.disabled=true;
      save.title="";
      save.onclick=null;
      el("filters").hidden=true;
      for (const field of [repo,model,agent]) field.options.length=1;
      body.replaceChildren();
      el("mode").textContent="";
      el("snapshot").textContent="";
    }

    async function load() {
      if (!modal.open || active) return;
      const id=++generation;
      const current=()=>id===generation && modal.open && modal.isConnected;
      active=new AbortController();
      if (s) for (const field of [repo,model,agent]) selection.set(field,field.value);
      const prior=validated;
      resetSnapshot();
      modal.dataset.phase="loading";
      el("refresh").disabled=true;
      body.setAttribute("aria-busy","true");
      body.innerHTML='<section class="rp-empty" id="report-loading" role="status">正在读取获授权仓库的任务与调用记录…</section>';
      try {
        const next=await readReport(active.signal,prior);
        if (!current()) return;
        if(next.etag) validated=next;
        s=next.data;
        populate(repo,new Map([...s.repos.values()].map(name=>[name,name])));
        populate(model,s.models);
        populate(agent,s.agents);
        selection.clear();
        el("filters").hidden=false;
        el("mode").textContent=s.demo ? "本地演示 · 模拟 PR" : "正式环境";
        el("snapshot").textContent="快照接收时间 · "+s.snapshot.slice(0,19).replace("T"," ")+" UTC";
        refresh();
        modal.dataset.phase="ready";
      } catch (err) {
        if (!current()) return;
        resetSnapshot();
        modal.dataset.phase="error";
        const message=err===malformed ? "报告数据不完整，请检查服务版本并重试。" :
          err?.status===403 ? "当前账号无权查看此报告，请核对权限。" : "请检查服务和网络后重试。";
        body.innerHTML='<section class="rp-empty" id="report-error"><h3 role="alert">运行报告读取失败</h3>'+
          '<p>'+message+'</p><button class="btn" id="report-retry">重试</button></section>';
        el("retry").onclick=load;
      } finally {
        if (current()) {
          active=undefined;
          body.setAttribute("aria-busy","false");
          el("refresh").disabled=false;
        }
      }
    }

    function dispose() {
      if (disposed) return;
      disposed=true;
      generation++;
      active?.abort();
      active=undefined;
      selection.clear();
      pages.clear();
      resetSnapshot();
      window.removeEventListener("forgepilot:logout",close);
      modal.remove();
    }
    function close() {
      modal.close();
      dispose();
    }
    el("close").onclick = close;
    el("refresh").onclick=load;
    el("overview").onclick = () => { usage = false; refresh(); };
    el("usage").onclick = () => { usage = true; refresh(); };
    repo.onchange = range.onchange = model.onchange = agent.onchange = () => { pages.clear();refresh(); };
    window.addEventListener("forgepilot:logout",close);
    modal.addEventListener("close",dispose,{once:true});
    window.ForgePages.register(modal);
    window.ForgePages.open(modal);
    load();
  }

  window.openPilotReport = () => {
    const old=document.getElementById("pilot-report");
    if (old?.open) return;
    old?.remove();
    open();
  };
})();
