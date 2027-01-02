(() => {
  "use strict";

  // Shared by the live configuration wizard and the settings dialog.
  const roles = {
    main:["主 Agent","编写代码补丁，未配置返修角色时也负责处理反馈。","M8 6 2 12l6 6m8-12 6 6-6 6M14 4l-4 16"],
    reviewer:["审查 Agent","独立审查补丁，给出通过或返修建议。","M12 2 4 5v6q0 7 8 11 8-4 8-11V5ZM8 12l3 3 5-6"],
    planner:["规划 Agent","编码前分解需求，提出修改方案。","M5 4h14v16H5zM9 9h6m-6 4h6m-6 4h3"],
    repair:["返修 Agent","收到反馈时替代主 Agent 编写修复。","M3 11a9 9 0 1 1 3 8M3 5v6h6"],
    specialist:["自定义子 Agent","默认按列表顺序执行，可设置并行和前置依赖。","M12 3v18M3 12h18M6 6l12 12M6 18 18 6"]
  };
  const numeric = {
    max_concurrency:["角色并发",64,true],
    daily_usd:["角色每日预算",1e9],
    attempt_usd:["单次预算",1e9],
    max_tokens:["输出上限（Token）",65536,true],
    context_kib:["上下文（KiB）",256,true],
    timeout_seconds:["超时（秒）",1800,true],
    rate_limit_retries:["限流重试次数",2,true],
    retry_delay_seconds:["首次等待（秒）",60,true],
    temperature:["温度（0–2）",2],
    top_p:["Top P（0–1）",1],
    input_per_million_usd:["输入单价",1e9],
    output_per_million_usd:["输出单价",1e9],
    cache_read_per_million_usd:["缓存读取单价",1e9],
    cache_write_per_million_usd:["缓存写入单价",1e9]
  };
  const options = {
    reasoning_effort:["推理强度",{"":"模型默认",minimal:"极简 · minimal",low:"低 · low",medium:"中 · medium",high:"高 · high",xhigh:"极高 · xhigh"}],
    token_field:["输出参数名（OpenAI）",{"":"默认 · max_tokens",max_tokens:"max_tokens",max_completion_tokens:"max_completion_tokens"}],
    response_format:["返回格式",{"":"默认 · JSON",json_object:"json_object",text:"text"}],
    stage:["执行阶段",{plan:"编码前 · 分析",review:"审查阶段 · 复审"}]
  };
  const byteLength = s => new TextEncoder().encode(s).length;
  // A textarea displays LF for every line break. Keep saved CRLF verbatim
  // when changing an unrelated field such as a template reference.
  const originalPrompts = new WeakMap();
  const money = value => value>0 && value<1e-8 ? "< $0.00000001" :
    "$" + value.toLocaleString("zh-CN",{minimumFractionDigits:2,maximumFractionDigits:8});
  const control = (card,key) => card.querySelector(`[data-key="${key}"]`);
  const find = (el,selector) => [...el.querySelectorAll(selector)];
  const specialist = role => role === "specialist";
  const optional = role => !["main","reviewer"].includes(role);
  const roleBudget = key => key==="daily_usd" || key==="attempt_usd";

  // A zero limit can mean unlimited and a zero price can mean inherit.
  // Check the original significand before accepting either interpretation.
  const isPrice = key => Object.hasOwn(numeric,key) && key.endsWith("_per_million_usd");
  const losesAmount = raw => Number(raw)===0 && /[1-9]/.test(raw.split(/[eE]/,1)[0]);
  const draftAmount = raw => losesAmount(raw) ? raw : Number(raw);
  const priceWarning = title => title+"过小，会被读作 0。请核对单价，留空或填 0 表示继承。";

  function inheritedModel(config, role, profile) {
    if (role === "main") return config.model || "";
    const main = config.agents?.main?.model || config.model || "";
    return (role === "reviewer" || profile.stage === "review") && config.review_model || main;
  }

  // As in Config.validateAgents, validate explicit IDs on every profile.
  // Only enabled roles participate in the second, inherited-model check.
  function validationModel(config, role, profile) {
    if (profile.model) return profile.model;
    return optional(role) && !profile.enabled ? "" : inheritedModel(config,role,profile);
  }

  function resolve(config, role, profile = {}) {
    const review = role === "reviewer" || profile.stage === "review";
    const plan = role === "planner" || profile.stage === "plan";
    const inherited = inheritedModel(config,role,profile);
    const context = review ? 64 : 48;
    const output = review ? 1536 : plan ? 2048 : 8192;
    const inputPrice = profile.input_per_million_usd || Number(config.input_per_million_usd) || 0;
    const outputPrice = profile.output_per_million_usd || Number(config.output_per_million_usd) || 0;
    const highest = route => Math.max(route.input_per_million_usd || inputPrice,
      route.cache_read_per_million_usd || 0, route.cache_write_per_million_usd || 0);
    let cost = (((profile.context_kib || context)*1024 + 2656)*highest(profile) +
      (profile.max_tokens || output)*outputPrice)/1e6;
    if (profile.fallback) {
      const f = profile.fallback;
      cost += (((profile.context_kib || context)*1024 + 2656)*highest(f) +
        (profile.max_tokens || output)*(f.output_per_million_usd || outputPrice))/1e6;
    }
    return {cost,context,output,model:profile.model || inherited || (config.mode==="demo" ? "内置样例" : "未指定"),
      inherited, priced:inputPrice > 0 && outputPrice > 0};
  }

  // Match offerLocked in goal_plans.go. This is a separate, optional
  // purchase, never part of a task's reservation or a reason to block save.
  const goalOutputLimit=p=>Math.min(p.max_tokens || 4096,4096);
  function plannerPrices(cfg,p,task) {
    const output=goalOutputLimit(p);
    const goal=resolve(cfg,"planner",{...p,context_kib:8,max_tokens:output,fallback:undefined});
    const limits=[["角色单次预算",p.attempt_usd],["角色每日预算",p.daily_usd],["全局每日预算",cfg.daily_usd]];
    const blocked=limits.filter(([,cap])=>exceedsCostCeiling(goal.cost,cap));
    return {task:task.cost,goal:goal.cost,output,blocked};
  }
  function showPlannerPrices(card,cfg,p,task) {
    const box=card.querySelector(".ag-plan-prices");
    box.hidden=!p.enabled;
    if(!p.enabled) return false;
    const demo=cfg.mode==="demo";
    const invalid=find(card,'input[type="number"]').some(el=>{
      const key=el.dataset.key || el.dataset.fb;
      return (roleBudget(key) || isPrice(key) || key==="max_tokens" || key==="context_kib") &&
        (!el.validity.valid || losesAmount(el.value));
    });
    const quote=!demo && task.priced && !invalid && plannerPrices(cfg,p,task);
    box.querySelector('[data-plan-cost="task"]').textContent=demo?"$0.00":quote?money(quote.task):"—";
    box.querySelector('[data-plan-cost="goal"]').textContent=quote?money(quote.goal):"—";
    box.querySelector(".ag-plan-basis").textContent=demo?"演示环境只模拟任务规划，不支持独立拆解。":
      !quote?"请核对规划角色的参数和计费单价后再查看预留。":
      (p.fallback?"任务规划含备用预留。":"")+`独立拆解只用规划主模型，固定 8 KiB 上下文，最多输出 ${quote.output} Token。`+
      "仓库限制和当前可用余额以长期目标页的报价为准。";
    const warning=box.querySelector(".ag-plan-warning");
    const blocked=quote && quote.blocked.length>0;
    warning.hidden=!blocked;
    let text="";
    if(blocked) {
      const caps=quote.blocked.map(([name,n])=>name+" "+money(n)).join("、");
      text=`独立拆解需要 ${money(quote.goal)}，超过${caps}。请提高相应上限或调低输出上限。`;
    }
    if(warning.textContent!==text) warning.textContent=text;
    return !!blocked;
  }

  const routeSources = {manual:"手动创建",goal:"长期目标",issue:"GitHub Issue",ci:"CI 失败",todo:"代码待办",
    fixme:"修复标记",missing_doc:"缺失文档",duplicate:"重复代码",missing_test:"缺失测试"};
  const complexities = {simple:"简单",standard:"标准",complex:"复杂"};
  function previewComplexity(select,source) {
    if (!select.options.length) {
      for (const [id,label] of Object.entries(complexities)) select.add(new Option(label,id));
      select.value="standard";
    }
    // Preserve the administrator's previous choice when testing CI.
    if (source==="ci") {
      select.dataset.prior ||= select.value;
      select.value="complex";
    } else if (select.dataset.prior) {
      select.value=select.dataset.prior;
      delete select.dataset.prior;
    }
    select.disabled=source==="ci";
  }
  function match(cfg,repo,source,complexity="standard") {
    if (source==="ci") complexity="complex";
    let rank = 0, index = 0;
    for (const [i,rule] of (cfg.model_routes || []).entries()) {
      if (rule.repo && rule.repo!==repo || rule.source && rule.source!==source ||
          rule.complexity && rule.complexity!==complexity) continue;
      const score = (rule.repo ? 4 : 0) + (rule.source ? 2 : 0) + (rule.complexity ? 1 : 0);
      if (score>rank) {rank=score;index=i+1;}
    }
    return index;
  }
  // Six specialist slots bound the number of price combinations. Omit the
  // source only when grouping repositories for the full budget scan.
  function specialistMask(cfg,repo,source) {
    let mask=0;
    for (const [i,p] of (cfg.agents?.specialists || []).entries()) {
      if (p.enabled && (!p.repositories || p.repositories.includes(repo)) &&
          (source===undefined || !p.sources || p.sources.includes(source))) mask|=1<<i;
    }
    return mask;
  }
  function projected(cfg,index,source="",repo="",mask=specialistMask(cfg,repo,source)) {
    const team = cfg.agents || {}, rule = cfg.model_routes?.[index-1] || {};
    // Overlay only the winning rule on the selected roles. Leave cfg intact
    // so implicit review/repair models still inherit the original writer.
    const target = role => {
      const p = {...team[role]};
      const override = role!=="repair" && rule[role];
      if (override) {
        p.model = override.model;
        if (Object.hasOwn(override,"provider")) p.provider=override.provider;
        for (const key of ["input_per_million_usd","output_per_million_usd","cache_read_per_million_usd","cache_write_per_million_usd"]) {
          if (override[key]>0) p[key]=override[key];
        }
      }
      return {...resolve(cfg,role,p),provider:p.provider || "",profile:p};
    };
    const main=target("main"), reviewer=target("reviewer");
    const repairer=team.repair?.enabled ? target("repair") : main;
    function attempt(when) {
      if (cfg.mode==="demo") return {full:[],review:[]};
      const full=[(when==="repair" ? repairer : main).cost], review=[reviewer.cost];
      if (team.planner?.enabled) full.push(resolve(cfg,"planner",team.planner).cost);
      const enabled = (team.specialists || []).filter((p,i)=>(mask & (1<<i)) && (!p.when || p.when===when));
      for (const p of enabled) if (p.stage==="plan") full.push(resolve(cfg,"specialist",p).cost);
      for (const p of enabled) if (p.stage==="review") review.push(resolve(cfg,"specialist",p).cost);
      return {full:full.concat(review),review};
    }
    const initial=attempt("first"), retry=attempt("repair");
    const costs={first:initial.full,repair:retry.full,review_first:initial.review,review_repair:retry.review};
    // Keep the original role order for ordinary quotes and uncapped reserves.
    const total=list=>list.reduce((sum,cost)=>sum+cost,0);
    const first=total(initial.full), repair=total(retry.full);
    return {index,main,reviewer,repairer,costs,first,repair,
      review_first:total(initial.review),review_repair:total(retry.review),reserve:Math.max(first,repair)};
  }
  // Match pilot.sumCosts for nonnegative per-role prices, including each
  // role's fallback. Do not reorder the cached quote used by other rules.
  function sumCosts(costs) {
    let sum=0, correction=0;
    for (const cost of [...costs].sort((a,b)=>a-b)) {
      const next=sum+cost;
      correction+=sum>=cost ? (sum-next)+cost : (cost-next)+sum;
      sum=next;
    }
    return sum+correction;
  }
  // Two consecutive nextafter steps toward +Infinity for positive limits.
  function roundedCeiling(limit) {
    const value=new Float64Array([limit]);
    new BigUint64Array(value.buffer)[0]+=2n;
    return value[0];
  }
  function teamPrice(cfg,repo,source,index,cache) {
    const mask=specialistMask(cfg,repo,source);
    const key=index+":"+mask;
    if (!cache.has(key)) cache.set(key,projected(cfg,index,source,repo,mask));
    return cache.get(key);
  }
  function routeEstimate(cfg,repo,source,complexity,phase,cache=new Map(),repoDaily) {
    const price=index=>teamPrice(cfg,repo,source,index,cache);
    if (phase==="repair" || phase==="review_repair" || source==="ci") complexity="complex";
    const index=match(cfg,repo,source,complexity);
    const limit=cfg.model_routes?.[index-1]?.max_attempt_usd || 0;
    // Match the scheduler's capped quote without changing cached prices used
    // by other rules. A genuine overrun must keep its full amount.
    let dailyFallback=false;
    const quote=i=>{
      const plan=price(i), amount=plan[phase];
      if (!(limit>0 && amount>limit)) return amount;
      // Preserve a previous fallback if the preferred team would invalidate
      // a configured daily limit. Today's spend never affects model choice.
      if (sumCosts(plan.costs[phase])>roundedCeiling(limit)) return amount;
      if (i) {
        const daily=repoDaily ?? cfg.repositories?.find(r=>r.name===repo)?.daily_usd;
        if (cfg.daily_usd>0 && cfg.daily_usd<limit || daily>0 && daily<limit) {
          dailyFallback=true;
          return amount;
        }
      }
      return limit;
    };
    const candidate=quote(index);
    // The cap applies to this entire attempt. Do not try lower ranked rules.
    const fallback=limit>0 && candidate>limit;
    const route=fallback ? 0 : index;
    const amount=fallback ? quote(0) : candidate;
    return {route,complexity,plan:price(route),attempt_usd:amount,max_attempt_usd:limit,
      matched_route:fallback?index:0,matched_usd:candidate,dailyFallback,blocked:fallback && amount>limit};
  }
  function describeRoute(estimate,format) {
    const details=[];
    if (Object.hasOwn(complexities,estimate.complexity)) details.push(complexities[estimate.complexity]);
    const cap=estimate.max_attempt_usd>0 ? "本轮上限 "+format(estimate.max_attempt_usd) : "";
    if (estimate.matched_route) {
      const rule="规则 #"+estimate.matched_route;
      if (estimate.dailyFallback) details.push(rule+" 超出已设每日预算",cap);
      else if (estimate.blocked || estimate.matched_usd>estimate.max_attempt_usd) details.push(rule+" 超出"+cap);
      else details.push(rule+" 未通过预算检查",cap);
      details.push(estimate.blocked?"默认模型也超限，暂不调度":"改用角色默认模型");
    } else {
      details.push(estimate.route ? "规则 #"+estimate.route : "角色默认模型");
      if (cap) details.push(cap);
    }
    return details.join(" · ");
  }
  // Match the scheduler's two-ULP allowance at a fixed cost ceiling.
  function exceedsCostCeiling(amount,limit) {
    return limit>0 && amount>limit && amount>roundedCeiling(limit);
  }
  function reviewLimit(amount,global,repo) {
    const scope=exceedsCostCeiling(amount,global)?"全局":exceedsCostCeiling(amount,repo)?"仓库":"";
    return scope ? "重审预留超过"+scope+"每日预算，请调整预算或审查模型配置后重新确认。" : "";
  }

  // Full execution and a separately authorized review use independent cap
  // decisions. A costly reviewer can fit a cap only after skipping the writer.
  function budget(cfg,repo,source) {
    if (cfg.mode==="demo") return {required:0,review:0,highest:0,warning:""};
    const kinds = source===undefined ? ["",...Object.keys(routeSources)] : [source];
    const cache=new Map(), reviews=new Map();
    let required=0, review=0;
    const rules=cfg.model_routes || [];
    const named = new Set(rules.map(rule=>rule.repo));
    // Generic routes can share prices only for the same eligible team
    // and the same set of caps covered by fixed daily limits.
    const caps=rules.filter(rule=>!rule.repo && rule.max_attempt_usd>0)
      .map(rule=>rule.max_attempt_usd).sort((a,b)=>a-b);
    const groupFor=r=>repo!==undefined || named.has(r.name) ? r.name :
      specialistMask(cfg,r.name)+":"+caps.findIndex(cap=>r.daily_usd>0 && r.daily_usd<cap);
    const repositories=repo===undefined ? cfg.repositories || [] :
      [cfg.repositories?.find(r=>r.name===repo) || {name:repo}];
    const targets=new Map();
    for (const r of repositories) targets.set(groupFor(r),r);
    if (!targets.size) targets.set("",{name:""});
    for (const [group,target] of targets) {
      let local=0;
      function include(kind,level,phase) {
        const quote=routeEstimate(cfg,target.name,kind,level,phase,cache,target.daily_usd || 0);
        required=Math.max(required,quote.attempt_usd);
        const retry=routeEstimate(cfg,target.name,kind,level,"review_"+phase,cache,target.daily_usd || 0);
        if (!retry.blocked) local=Math.max(local,retry.attempt_usd);
      }
      for (const kind of kinds) {
        // Include the unrouted team even if all matching routes block.
        const base=teamPrice(cfg,target.name,kind,0,cache);
        required=Math.max(required,base.reserve);
        if (!rules.length) {
          local=Math.max(local,base.review_first,base.review_repair);
          continue;
        }
        for (const level of kind==="ci" ? ["complex"] : Object.keys(complexities)) {
          include(kind,level,"first");
        }
        include(kind,"complex","repair");
      }
      reviews.set(group,local);
      review=Math.max(review,local);
    }
    if (!rules.length) return {required,review,highest:required,warning:""};
    let warning=reviewLimit(review,cfg.daily_usd);
    if (!warning) {
      for (const r of repositories) {
        const message=reviewLimit(reviews.get(groupFor(r)),0,r.daily_usd);
        if (message) { warning=r.name+" · "+message; break; }
      }
    }
    return {required,review,highest:Math.max(required,review),warning};
  }
  const reservation=(cfg,repo,source)=>budget(cfg,repo,source).highest;

  function selector(key) {
    const [label,choices] = options[key];
    return `<label>${label}<select data-key="${key}">${Object.entries(choices).map(([value,text]) =>
      `<option value="${value}">${text}</option>`).join("")}</select></label>`;
  }
  function number(key) {
    const [title,max,integer] = numeric[key];
    return `<label>${title}<input type="number" data-key="${key}" min="0" max="${max}"
      step="${integer?"1":"any"}" placeholder="${roleBudget(key)?"留空或 0 表示不限":"模型默认"}" inputmode="${integer?"numeric":"decimal"}"></label>`;
  }
  function retrySchedule(p) {
    const count = p.rate_limit_retries || 0, delay = p.retry_delay_seconds || 2;
    if (!Number.isInteger(count) || count<0 || count>2 || !Number.isInteger(delay) || delay<1 || delay>60) return "请检查限流重试参数";
    if (!count) return "未启用限流重试";
    const timeout = p.timeout_seconds || 180;
    // Backoff alone can exhaust the deadline, even before request latency.
    if (delay>=timeout) return `限流后需等 ${delay} 秒，已达到超时，无法重试`;
    const first=`遇 429 最多重试 ${count} 次 · 先等 ${delay} 秒`;
    if (count===1) return first;
    if (delay*3>=timeout) return `两次等待合计 ${delay*3} 秒，超时前最多能重试 1 次`;
    return first+`，再等 ${delay*2} 秒`;
  }
  const action = (id,label,title = label) => `<button type="button" class="ag-action" data-action="${id}"
    aria-label="${title}" title="${title}">${label}</button>`;

  function cardFor(role, profile, allowModels, source) {
    const card = document.createElement("article");
    card.className = "ag-card";
    card.dataset.role = role;
    const [title,help,path] = roles[role];
    card.innerHTML = `
      <header>
        <button type="button" class="ag-fold" data-action="fold" aria-expanded="false">
          <svg class="ag-symbol" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${path}"/></svg>
          <span><b>${title}</b><small></small></span>
        </button>
        ${optional(role) ? `<label class="ag-switch"><input type="checkbox" role="switch" data-key="enabled"
          aria-label="启用${title}"></label>` : '<span class="ag-required">必选</span>'}
      </header>
      <div class="ag-body" hidden>
        <button type="button" class="ag-action orch-back" data-route-back hidden>↑ 返回执行路线</button>
        ${specialist(role) ? `<div class="ag-order"><span>${help}</span>${action("up","↑","上移子 Agent")}${action("down","↓","下移子 Agent")}${action("remove","移除")}</div>
        <div class="ag-pair"><label>名称<input data-key="name" type="text" placeholder="如：接口兼容性" autocomplete="off"></label>${selector("stage")}</div>`
        : `<p>${help}</p>`}
        <div class="ag-pair">
          <label>模型服务商<select data-key="provider"></select></label>
          <label>模型 ID<input type="text" data-key="model" autocomplete="off" spellcheck="false" placeholder="继承默认模型"></label>
        </div>
        ${allowModels ? `<div class="ag-catalog" data-ag-catalog="primary">${action("models","读取模型目录")}
          <select aria-label="从目录选择模型" hidden></select><output></output>
          <span data-ag-limit="primary" role="status" hidden></span></div>` : ""}
        <p class="ag-pin" data-ag-pin="primary" hidden></p>
        ${role==="planner" ? `<div class="ag-plan-prices" hidden>
          <dl>
            <div><dt>任务规划预留</dt><dd data-plan-cost="task"></dd></div>
            <div><dt>独立拆解预留</dt><dd data-plan-cost="goal"></dd></div>
          </dl>
          <p class="ag-plan-basis"></p>
          <p class="ag-plan-warning" role="status" hidden></p>
        </div>`:""}
        <div class="ag-prompt-link">
          <label>提示词模板<select data-key="prompt_template"></select></label>
          <button type="button" class="ag-action" data-action="prompts" hidden>管理提示词库</button>
        </div>
        <details class="ag-advanced">
          <summary>高级参数与附加指令</summary>
          <div class="ag-advanced-body">
            <div class="ag-triple">${number("max_tokens")}${number("context_kib")}${number("timeout_seconds")}</div>
            ${allowModels ? '<p class="ag-limit-warning" hidden></p>' : ""}
            <p>留空或填 0 使用默认值。输出最多 65,536 Token，上下文 8–256 KiB，超时不超过 1,800 秒。</p>
            <div class="ag-retry" role="group" aria-label="主调用限流重试">
              <div class="ag-pair">${number("rate_limit_retries")}${number("retry_delay_seconds")}</div>
              <div class="ag-retry-plan" role="status"></div>
              <p>仅在主模型返回 HTTP 429 时重试。多密钥轮换后只重试最后受限的密钥。备用模型、目标拆解和其他错误不适用。</p>
              <p class="ag-retry-note" hidden>首次等待留空或填 0 时默认为 2 秒。若 Retry-After 更长，按服务商要求等待。剩余时间不足时跳过重试。</p>
            </div>
            <div class="ag-triple">${number("temperature")}${number("top_p")}${selector("reasoning_effort")}</div>
            <div class="ag-pair">${selector("token_field")}${selector("response_format")}</div>
            <p class="ag-protocol"></p>
            <div class="ag-pair">${number("input_per_million_usd")}${number("output_per_million_usd")}</div>
            <p>每百万 Token 的美元单价。输入和输出留空或填 0 继承全局单价。</p>
            <div class="ag-pair ag-cache">${number("cache_read_per_million_usd")}${number("cache_write_per_million_usd")}</div>
            <p class="ag-cache-note"></p>
            <div class="ag-triple">${number("max_concurrency")}${number("daily_usd")}${number("attempt_usd")}</div>
            <p>预算单位为美元，须覆盖一次调用及其备用请求。角色并发最多 64。留空或填 0 不另设限制。</p>
            <div class="ag-pair">
              <label>备用模型 ID<input type="text" data-fb="model" autocomplete="off" placeholder="留空关闭故障切换"></label>
              <label>备用服务商<select data-fb="provider"></select></label>
            </div>
            ${allowModels ? `<div data-ag-catalog="backup" hidden>${action("backup-models","读取备用 Agent 目录")}
              <select aria-label="从目录选择备用 Agent 别名" hidden></select><output></output>
              <span data-ag-limit="backup" role="status" hidden></span></div>` : ""}
            <p class="ag-pin" data-ag-pin="backup" hidden></p>
            <div class="ag-pair">
              <label>备用输入单价<input data-fb="input_per_million_usd" type="number" min="0" max="1000000000" step="any" placeholder="继承角色单价"></label>
              <label>备用输出单价<input data-fb="output_per_million_usd" type="number" min="0" max="1000000000" step="any" placeholder="继承角色单价"></label>
            </div>
            <div class="ag-pair ag-cache ag-cache-backup" hidden>
              <label>备用缓存读取单价<input data-fb="cache_read_per_million_usd" type="number" min="0" max="1000000000" step="any" placeholder="使用备用输入单价"></label>
              <label>备用缓存写入单价<input data-fb="cache_write_per_million_usd" type="number" min="0" max="1000000000" step="any" placeholder="使用备用输入单价"></label>
            </div>
            <p class="ag-cache-backup-note" hidden></p>
            <p>限流重试结束或遇到可切换的临时故障时，最多切换一次。已发送但结果未知时停止。主备分别预留预算，备用服务商也会收到相同的代码和任务内容。</p>
            <label>附加系统指令<textarea data-key="prompt" rows="3" placeholder="补充角色关注点，请勿填入密钥或个人数据。"></textarea></label>
            <p class="ag-counter"></p>
          </div>
        </details>
        <div class="ag-summary"></div>
        <div class="ag-error" role="alert" hidden></div>
      </div>`;
    for (const input of find(card,"[data-key]")) {
      const key = input.dataset.key;
      if (key === "enabled") input.checked = Boolean(profile.enabled);
      else if (key === "provider" || key === "prompt_template") input.add(new Option(profile[key] || "",profile[key] || ""));
      else input.value = profile[key] ?? (key==="stage" ? "plan" : "");
      if (key==="prompt" && profile.prompt?.includes("\r")) originalPrompts.set(input,profile.prompt);
    }
    for (const el of find(card,"[data-fb]")) {
      const val=profile.fallback?.[el.dataset.fb] ?? "";
      if (el.dataset.fb==="provider") el.add(new Option(val,val)); else el.value=val;
    }
    if(specialist(role)) window.ForgeOrchestration.mount(card,profile,source);
    return card;
  }

  function readCard(card) {
    const data = {};
    for (const el of find(card,"[data-key]")) {
      const key = el.dataset.key;
      if (key === "enabled") data.enabled = el.checked;
      else if (key==="prompt" && originalPrompts.has(el)) data.prompt=originalPrompts.get(el);
      else if ((roleBudget(key) || isPrice(key)) && el.value!=="") {
        // Keep invalid input distinct from an intentional zero or an omitted
        // amount in the draft. Validation blocks saving, copying and export.
        data[key]=draftAmount(el.value);
      } else if (numeric[key]) {
        const value = Number(el.value);
        // Preserve explicit zeroes in role files. A disabled delay stays in
        // this draft only, so temporarily clearing the count does not lose it.
        if (key==="retry_delay_seconds" && !data.rate_limit_retries && value!==0) continue;
        if (el.value !== "" && (value !== 0 || ["temperature","top_p","rate_limit_retries","retry_delay_seconds"].includes(key))) data[key] = value;
      } else if (el.value !== "" || key==="name") data[key] = el.value;
    }
    const fallback = {};
    for (const el of find(card,"[data-fb]")) {
      if (el.type==="number") {
        if (el.value!=="") fallback[el.dataset.fb]=draftAmount(el.value);
      } else fallback[el.dataset.fb]=el.value;
    }
    if (fallback.model || fallback.provider || Object.keys(fallback).length>2) data.fallback=fallback;
    if(specialist(card.dataset.role)) window.ForgeOrchestration.read(card,data);
    return data;
  }

  function providers(select, list) {
    const previous = select.value;
    const ids = [...new Set((list || []).map(p=>p.id).filter(Boolean))];
    const signature = JSON.stringify(ids);
    if (select.dataset.choices !== signature) {
      select.replaceChildren(new Option("默认服务商",""),...ids.map(id=>new Option(id,id)));
      if (previous && !ids.includes(previous)) select.add(new Option("已失效 · "+previous,previous));
      select.value = previous;
      select.dataset.choices = signature;
    }
  }

  function protocol(cfg,id) {
    return (id ? cfg.model_providers?.find(v=>v.id===id)?.protocol : cfg.model_protocol) || "openai";
  }
  const agentSDK = {
    name:"云端 Agent SDK",
    aliasHint:"Agent 别名限 1–64 位，以英文字母或数字开头，可含点、下划线和连字符。固定别名须在名称后附加 @ 和 64 位小写十六进制指纹。",
    pinHint:"更换模型或上游地址后，旧指纹失效。请重新读取目录，核对单价和预算，再替换完整别名。",
    validAlias:id=>typeof id==="string" && /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}(?:@[a-f0-9]{64})?$/.test(id),
    pinned:id=>agentSDK.validAlias(id) && id.includes("@"),
    short:id=>agentSDK.pinned(id) ? id.slice(0,-56)+"…"+id.slice(-6) : id,
    label:id=>agentSDK.pinned(id) ? "固定别名 · "+agentSDK.short(id) : id
  };
  function protocolSet(cfg,p) {
    return new Set([protocol(cfg,p.provider),...(p.fallback?[protocol(cfg,p.fallback.provider)]:[])]);
  }

  // Keep incompatible nonempty controls visible until the operator clears
  // them. Changing a provider must not silently discard a saved setting.
  function capabilities(card,cfg,p) {
    const set = protocolSet(cfg,p), anth = set.has("anthropic"), gem = set.has("gemini");
    const sdk = set.has("agent_sdk"), singleSample = anth || sdk;
    const mainSDK = protocol(cfg,p.provider)==="agent_sdk";
    const backupSDK = protocol(cfg,p.fallback?.provider)==="agent_sdk";
    const primary = validationModel(cfg,card.dataset.role,p);
    for (const [side,id] of [["primary",mainSDK && primary],["backup",backupSDK && p.fallback?.model]]) {
      const note=card.querySelector('[data-ag-pin="'+side+'"]');
      note.hidden=!agentSDK.pinned(id);
      note.textContent=note.hidden ? "" : (side==="primary" && !p.model ? "继承" : "")+
        agentSDK.label(id)+"。"+agentSDK.pinHint;
      note.title=note.hidden ? "" : id;
    }
    control(card,"model").closest("label").firstChild.nodeValue = mainSDK ? "Agent 别名（模型 ID）" : "模型 ID";
    card.querySelector('[data-fb="model"]').closest("label").firstChild.nodeValue = backupSDK ? "备用 Agent 别名" : "备用模型 ID";
    const catalog = card.querySelector(".ag-catalog");
    if (catalog) {
      const button = catalog.querySelector("button");
      button.title = button.textContent = mainSDK ? "读取 Agent 目录" : "读取模型目录";
      button.setAttribute("aria-label",button.title);
      catalog.querySelector("select").setAttribute("aria-label", mainSDK ? "从目录选择 Agent 别名" : "从目录选择模型");
      card.querySelector('[data-ag-catalog="backup"]').hidden = !backupSDK;
    }
    for (const key of ["reasoning_effort","token_field"]) {
      const el = control(card,key);
      el.closest("label").hidden = (singleSample || gem) && !el.value;
    }
    const temp = control(card,"temperature"), top = control(card,"top_p");
    temp.max = singleSample ? "1" : "2";
    temp.closest("label").firstChild.nodeValue = singleSample ? "温度（0–1）" : "温度（0–2）";
    temp.disabled = singleSample && !temp.value && !!top.value;
    top.disabled = singleSample && !top.value && !!temp.value;
    const format = control(card,"response_format");
    format.options[0].text = singleSample ? set.size>1 ? "各协议默认" : "默认 · 文本" : "默认 · JSON";
    format.querySelector('option[value="json_object"]').disabled = singleSample;
    const hints = [];
    if (set.size>1) hints.push("生成参数需同时兼容主备协议。");
    if (singleSample) hints.push("温度与 Top P 只能选择一项，清空后可切换。");
    if (anth) hints.push("Anthropic 由提示词约束 JSON。");
    if (sdk) hints.push("云端 Agent SDK 使用已部署的 Agent 别名，返回格式请选择默认或 text。");
    if (gem) hints.push("Gemini 使用 maxOutputTokens，模型 ID 可带 models/ 前缀。");
    if (singleSample || gem) hints.push("推理强度和输出参数名请保留默认值。可设置输出上限（Token）。");
    else hints.push("推理强度与输出参数名依模型而定。不确定时保留默认值。");
    hints.push("采样支持因型号而异，所有结果均需符合角色 JSON 格式。");
    card.querySelector(".ag-protocol").textContent = [...set].map(v=>v==="agent_sdk"?agentSDK.name:v).join(" / ") + " · " + hints.join("");

    const write = control(card,"cache_write_per_million_usd");
    const readOnly = protocol(cfg,p.provider)==="gemini";
    write.closest("label").hidden = readOnly && !write.value;
    write.placeholder = control(card,"cache_read_per_million_usd").placeholder = "使用输入单价";
    card.querySelector(".ag-cache-note").textContent =
      (readOnly?"Gemini 只报告缓存读取。":"缓存读取和写入可分别定价。") +
      "留空或填 0 使用普通输入单价。预留按最高输入单价计算。";
    const backup = card.querySelector(".ag-cache-backup"), note = card.querySelector(".ag-cache-backup-note");
    const backupWrite = backup.querySelector('[data-fb="cache_write_per_million_usd"]');
    const backupReadOnly = protocol(cfg,p.fallback?.provider)==="gemini";
    backup.hidden = note.hidden = !p.fallback;
    backupWrite.closest("label").hidden = backupReadOnly && !backupWrite.value;
    note.textContent = (backupReadOnly?"Gemini 只报告缓存读取。":"") +
      "备用缓存单价独立设置，留空或填 0 使用备用模型的普通输入单价。";
  }

  // The two selectors are independent. A provider can change back before
  // an earlier request settles, so comparing the provider alone is unsafe.
  const catalogRequests = new WeakMap();
  const catalogLimits = new WeakMap();
  function resetCatalog(box) {
    catalogRequests.get(box)?.abort();
    catalogRequests.delete(box);
    catalogLimits.delete(box);
    box.querySelector("button").disabled=false;
    const select=box.querySelector("select");
    select.hidden=true;
    select.title="";
    select.replaceChildren();
    box.querySelector("output").textContent="";
  }

  // Catalog limits describe a particular deployment, not a constraint on
  // the saved role. Compare the full (possibly pinned) alias on each edit.
  function showOutputLimits(card,cfg,p,defaultOutput) {
    const role=card.dataset.role, valid=control(card,"max_tokens").validity.valid;
    const warnings=[];
    for (const box of find(card,"[data-ag-catalog]")) {
      const backup=box.dataset.agCatalog==="backup", route=backup?p.fallback:p;
      const id=backup?route?.model:validationModel(cfg,role,p);
      const limit=protocol(cfg,route?.provider)==="agent_sdk" && catalogLimits.get(box)?.get(id);
      const note=box.querySelector("[data-ag-limit]");
      const name=backup?"备用模型":"主模型";
      let text="",over=false;
      if (limit) {
        text=(!backup && !p.model?"继承别名 "+agentSDK.short(id)+" · ":"")+name+"网关最大输出 "+limit+" Token";
        if (valid) {
          const compare=(label,n)=>{
            if (n>limit) over=true;
            text+=" · "+label+" "+n+" Token"+(n>limit?"（超限）":"");
          };
          compare("任务",p.max_tokens || defaultOutput);
          // Standalone goal decomposition uses only the planner's primary.
          if (!backup && role==="planner") compare("独立拆解",goalOutputLimit(p));
        }
        if (over) {
          const onlyGoal=!backup && role==="planner" && (p.max_tokens || defaultOutput)<=limit;
          warnings.push((onlyGoal?"独立拆解使用的":"")+name+" "+limit+" Token");
        }
      }
      note.hidden=!text;
      note.classList.toggle("ag-over-limit",over);
      if (note.textContent!==text) note.textContent=text;
    }
    const warning=card.querySelector(".ag-limit-warning");
    warning.hidden=!warnings.length;
    warning.textContent=warnings.length ? "请求超过网关上限（"+warnings.join("、")+"），可能被拒绝。请调低输出上限或切换别名。" : "";
  }

  function syncCatalog(box,id) {
    const select=box.querySelector("select");
    if (select.hidden) return;
    select.value=id;
    if (select.selectedIndex<0) select.value="";
    select.title=select.value;
    const sdk=box.dataset.sdk==="true";
    box.querySelector("output").textContent=(select.options.length-1)+(sdk ? " 个 Agent" : " 个模型")+
      (sdk && id && !select.value ? " · 本次目录未列出当前别名，请核对部署和单价。" : "");
  }

  async function catalog(card,cfg,box,refresh) {
    const backup = box.dataset.agCatalog==="backup";
    const source = backup ? card.querySelector('[data-fb="provider"]') : control(card,"provider");
    const model = backup ? card.querySelector('[data-fb="model"]') : control(card,"model");
    const select = box.querySelector("select"), out = box.querySelector("output");
    const button = box.querySelector("button"), provider = source.value;
    const sdk = protocol(cfg,provider)==="agent_sdk";
    resetCatalog(box);
    refresh();
    const request=new AbortController();
    catalogRequests.set(box,request);
    const current=()=>card.isConnected && source.value===provider && catalogRequests.get(box)===request;
    out.textContent = "正在读取…";
    button.disabled = select.hidden = true;
    try {
      const {models,output_limits:limits} = await window.pilotAPI("/api/models",{provider},request.signal);
      if (!current()) return;
      const ids = [...new Set((models || []).filter(x => sdk ? agentSDK.validAlias(x) : typeof x === "string" && x.trim()))];
      if (!ids.length) {
        out.textContent = sdk ? "目录中没有可用的别名，请手动填写。" : "目录为空，请手动填写模型 ID。";
        return;
      }
      const prompt = new Option(sdk ? "选择 Agent 别名" : "选择模型 ID","");
      prompt.disabled=true;
      select.replaceChildren(prompt,...ids.map(id=>{
        const option=new Option(sdk ? agentSDK.label(id) : id,id);
        option.title=id;
        return option;
      }));
      box.dataset.sdk=String(sdk);
      select.hidden=false;
      syncCatalog(box,model.value);
      if (sdk && limits && typeof limits==="object" && !Array.isArray(limits)) {
        const valid=new Map();
        for (const id of ids) {
          const n=Object.hasOwn(limits,id) && limits[id];
          if (Number.isInteger(n) && n>=1 && n<=65536) valid.set(id,n);
        }
        catalogLimits.set(box,valid);
        refresh();
      }
    } catch (error) {
      if (current()) out.textContent = error.message;
    } finally {
      if (catalogRequests.get(box)===request) {
        catalogRequests.delete(box);
        button.disabled=false;
      }
    }
  }

  function mount(root, initial = {}, onChange = () => {}, options = {}) {
    const config = () => options.config?.() || {};
    const allowModels = options.allowModels === true && config().mode === "live";
    const cards = () => find(root,".ag-card");
    const extras = () => find(root,'[data-role="specialist"]');
    const expand = (card,open) => {
      card.querySelector(".ag-body").hidden = !open;
      card.querySelector(".ag-fold").setAttribute("aria-expanded",open);
    };
    const getValue = () => {
      const value = {};
      for (const card of cards()) {
        if (specialist(card.dataset.role)) (value.specialists ??= []).push(readCard(card));
        else value[card.dataset.role] = readCard(card);
      }
      return value;
    };
    let firstInvalid;
    function validate() {
      firstInvalid = null;
      const names = new Set(["主 agent","规划","返修","审查"]);
      const cfg = {...config(),agents:getValue()};
      const ids = (cfg.model_providers || []).map(p=>p.id);
      let error = "";
      for (const card of cards()) {
        const role = card.dataset.role;
        const issues = [];
        const problem = (el,text) => {
          firstInvalid ??= el;
          error ||= roles[role][0] + " · " + text;
          el.setAttribute("aria-invalid","true");
          issues.push(text);
        };
        for (const el of find(card,"[data-key]")) {
          el.removeAttribute("aria-invalid");
          const key = el.dataset.key, raw = el.value;
          if (key==="retry_delay_seconds" && el.disabled) continue;
          if (key==="name" || key==="model") {
            const limit = key==="name" ? 64 : 256;
            const normalized = raw.toLowerCase();
            if (key==="name" && !raw.trim()) problem(el,"请填写子 Agent 名称。");
            else if (raw.trim() !== raw || /[\p{Cc}]/u.test(raw) || byteLength(raw)>limit) {
              problem(el,`${key==="name"?"名称":"模型 ID"}不得超过 ${limit} 字节，不能含首尾空格或控制字符。`);
            } else if (key==="name" && names.has(normalized)) problem(el,"子 Agent 名称不可重复或使用内置角色名称。");
            if (key==="name") names.add(normalized);
          } else if (key==="provider" && raw && !ids.includes(raw)) problem(el,"请重新选择已配置的模型服务商。");
          else if (numeric[key]) {
            const [title,max,integer] = numeric[key], n = Number(raw);
            const retryField=key==="rate_limit_retries" || key==="retry_delay_seconds";
            if (el.validity.badInput || !Number.isFinite(n) || n<0 || n>max || integer && !Number.isInteger(n) ||
                retryField && raw!=="" && !/^-?\d+$/.test(raw)) {
              problem(el,`${title}应为 0 到 ${max} 之间的${integer?"整数":"数字"}。`);
            } else if (roleBudget(key) && losesAmount(raw)) {
              problem(el,title+"过小，会被读作 0。请提高预算，或明确填 0 取消该限制。");
            } else if (isPrice(key) && losesAmount(raw)) {
              problem(el,priceWarning(title));
            } else if (key==="context_kib" && n>0 && n<8) problem(el,"上下文为 0 或 8–256 KiB。");
          }
        }
        const p=readCard(card), f=p.fallback;
        const prompt=window.ForgePrompts.resolve(p,cfg.prompt_templates);
        if (prompt.message) problem(control(card,prompt.missing?"prompt_template":"prompt"),prompt.message);
        if(specialist(role)) window.ForgeOrchestration.validate(card,p,problem);
        for (const el of find(card,"[data-fb]")) {
          el.removeAttribute("aria-invalid");
          if (el.type!=="number") continue;
          if (losesAmount(el.value)) problem(el,priceWarning("备用"+numeric[el.dataset.fb][0]));
          else if (!el.validity.valid) problem(el,"请检查备用单价。");
        }
        const primary = validationModel(cfg,role,p);
        if (f) {
          const input=card.querySelector('[data-fb="model"]');
          if (!f.model || f.model.trim()!==f.model || /[\p{Cc}]/u.test(f.model) || byteLength(f.model)>256) problem(input,"请填写有效的备用模型 ID，或清空所有备用字段。");
          if (f.provider && !ids.includes(f.provider)) problem(card.querySelector('[data-fb="provider"]'),"请重新选择备用服务商。");
          const normalize = id => protocol(cfg,p.provider)==="gemini" ? id.replace(/^models\//,"") : id;
          if ((p.provider||"")===f.provider && normalize(primary)===normalize(f.model)) problem(input,"备用模型与主模型重复。");
        }
        for (const [route,attr] of [[p,"data-key"],[f,"data-fb"]]) {
          if (!route) continue;
          const kind = protocol(cfg,route.provider);
          const id = route===p ? primary : route.model;
          if (kind==="agent_sdk" && id && !agentSDK.validAlias(id))
            problem(card.querySelector("["+attr+"=model]"),agentSDK.aliasHint);
          if (kind!=="gemini") continue;
          if (id && !/^(?:models\/)?[a-zA-Z0-9][a-zA-Z0-9._-]*$/.test(id))
            problem(card.querySelector("["+attr+"=model]"),"请核对 Gemini 模型 ID，可使用 models/ 前缀。");
          if (route.cache_write_per_million_usd)
            problem(card.querySelector("["+attr+"=cache_write_per_million_usd]"),"Gemini 不提供缓存写入数量，请清空写入单价。");
        }
        const set = protocolSet(cfg,p);
        if (set.has("anthropic") || set.has("agent_sdk")) {
          const name=set.has("agent_sdk") ? agentSDK.name : "Anthropic";
          if (p.temperature>1 || p.temperature!=null && p.top_p!=null) problem(control(card,"temperature"),name+" 温度最大为 1，与 Top P 只能选择一项。");
          if (p.response_format==="json_object") problem(control(card,"response_format"),name+" 请使用默认或 text。");
        }
        if (set.has("anthropic") || set.has("gemini") || set.has("agent_sdk")) for (const key of ["reasoning_effort","token_field"]) {
          if (p[key]) problem(control(card,key),set.has("agent_sdk") ? "云端 Agent SDK 的推理强度和输出参数名请保留默认值。" : "原生协议需要留空此参数。");
        }
        const box = card.querySelector(".ag-error");
        box.hidden = !issues.length;
        box.textContent = issues.join(" ");
        card.classList.toggle("ag-invalid",!!issues.length);
      }
      return error;
    }

    function focusError(input = firstInvalid) {
      if (!input) return;
      expand(input.closest(".ag-card"),true);
      const advanced = input.closest("details");
      if (advanced) advanced.open = true;
      input.focus();
    }

    function refresh() {
      const cfg = {...config(),agents:getValue()};
      const custom = extras();
      let priced = true;
      for (const card of cards()) {
        const role = card.dataset.role;
        providers(control(card,"provider"),cfg.model_providers);
        window.ForgePrompts.populate(control(card,"prompt_template"),cfg.prompt_templates);
        card.querySelector('[data-action="prompts"]').hidden=!options.openPrompts;
        providers(card.querySelector('[data-fb="provider"]'),cfg.model_providers);
        const p = readCard(card);
        capabilities(card,cfg,p);
        const resolved = resolve(cfg,role,p);
        const goalBlocked=role==="planner" && showPlannerPrices(card,cfg,p,resolved);
        if (allowModels) showOutputLimits(card,cfg,p,resolved.output);
        if (!optional(role) || p.enabled) priced &&= resolved.priced;
        const name = p.name || roles[role][0];
        const title = card.querySelector(".ag-fold b");
        const subtitle = card.querySelector(".ag-fold small");
        if (specialist(role)) {
          const index = custom.indexOf(card);
          title.textContent = `${index+1}. ${name}`;
          card.querySelector('[data-action="up"]').disabled = index===0;
          card.querySelector('[data-action="down"]').disabled = index===custom.length-1;
        }
        const stage = specialist(role) ? (p.stage==="plan" ? "分析" : "复审") + " · " : "";
        const scope=p.sources ? (p.sources.length===1 ? routeSources[p.sources[0]] : p.sources.length+" 个来源")+" · " : "";
        const repos=p.repositories ? (p.repositories.length ? p.repositories.length+" 个仓库" : "待选仓库")+" · " : "";
        const prefix=stage + (optional(role) && !p.enabled ? "未启用 · " : goalBlocked ? "独立拆解超限 · " : "") + repos + scope;
        subtitle.textContent = prefix + (protocol(cfg,p.provider)==="agent_sdk" ? agentSDK.label(resolved.model) : resolved.model);
        subtitle.title = prefix + resolved.model;
        control(card,"model").placeholder = resolved.inherited ? "继承 · "+resolved.inherited : "填入模型 ID 或继承默认值";
        control(card,"context_kib").placeholder = resolved.context;
        control(card,"max_tokens").placeholder = resolved.output;
        control(card,"timeout_seconds").placeholder = "180";
        const count=control(card,"rate_limit_retries"), delay=control(card,"retry_delay_seconds");
        count.placeholder="0 · 关闭";
        delay.disabled=!p.rate_limit_retries;
        delay.placeholder=delay.disabled ? "启用重试后可选" : "2";
        const retryPlan=card.querySelector(".ag-retry-plan");
        const text=count.validity.badInput || !delay.disabled && delay.validity.badInput
          ? "请检查限流重试参数" : retrySchedule(p)+(p.rate_limit_retries ? ` · 共用 ${p.timeout_seconds || 180} 秒超时` : " · 可选 1 或 2 次");
        if(retryPlan.textContent!==text) retryPlan.textContent=text;
        card.querySelector(".ag-retry-note").hidden=delay.disabled;
        for (const key of ["input_per_million_usd","output_per_million_usd"]) {
          control(card,key).placeholder = cfg[key] ? "继承 · "+cfg[key] : "继承默认单价";
        }
        const combined=window.ForgePrompts.resolve(p,cfg.prompt_templates);
        card.querySelector(".ag-counter").textContent=(p.prompt_template?"含模板合计 ":"")+combined.length+" / 6,000 字节";
        const price = cfg.mode==="demo" ? "演示 · $0.00" : resolved.priced ? "预留 "+money(resolved.cost) : "单价未配置";
        const retry=p.rate_limit_retries ? ` · 限流重试上限 ${p.rate_limit_retries} 次` : "";
        card.querySelector(".ag-summary").textContent = `${p.context_kib || resolved.context} KiB 上下文 · ${p.max_tokens || resolved.output} Token 输出 · ${p.timeout_seconds || 180} 秒${retry} · ${price}`;
      }
      window.ForgeOrchestration.refresh(root,cfg.agents,cfg.repositories,previewRepo);
      const scope = cfg.repositories && !options.defaultRoutes ? "最高预留 " : "默认角色预留 ";
      root.querySelector(".ag-total").textContent = cfg.mode==="demo" ? "$0.00 · 演示" :
        priced ? scope+money(reservation(cfg))+" / 次" : "单价未配置";
      root.querySelector('[data-action="add"]').disabled = custom.length>=6;
      root.querySelector(".ag-count").textContent = custom.length + " / 6";
    }

    // A local edit must keep the other cards mounted. The serialized team
    // intentionally omits draft-only fields such as serial dependencies.
    function appendSpecialist(profile,source) {
      if (source) {
        profile={...profile,depends_on:window.ForgeOrchestration.selectedDependencies(source)};
        // Keep the form's exact numbers, including a paused retry delay.
        for (const key of Object.keys(numeric)) profile[key]=control(source,key).value;
      }
      const card=cardFor("specialist",profile,allowModels,source);
      root.querySelector(".ag-custom").append(card);
      expand(card,true);
      return card;
    }

    function applyPrompt(role,prompt) {
      const card=root.querySelector('[data-role="'+role+'"]');
      const input=control(card,"prompt");
      originalPrompts.delete(input);
      input.value=prompt;
      if (optional(role)) control(card,"enabled").checked=true;
      expand(card,true);
      return card;
    }

    function reveal(element) {
      element.focus({preventScroll:true});
      element.scrollIntoView({block:"center",inline:"nearest"});
    }

    function editNode(node) {
      const role=node.dataset.routeRole;
      const card=specialist(role) ? extras()[Number(node.dataset.roleIndex)] :
        cards().find(item=>item.dataset.role===role);
      if (!card) return;
      expand(card,true);
      const back=card.querySelector("[data-route-back]");
      back.dataset.routeBack=node.closest("[data-route-phase]").dataset.routePhase;
      back.hidden=false;
      reveal(card.querySelector(".ag-fold"));
    }

    function returnToRoute(card,phase) {
      // Look up the card afresh. The user can reorder, rename, disable, or
      // move it to a different phase while working on its settings.
      const role=card.dataset.role, index=extras().indexOf(card);
      const route=root.querySelector(".ag-route");
      const nodes=find(route,"[data-route-role]").filter(node=>
        node.dataset.routeRole===role && (!specialist(role) || Number(node.dataset.roleIndex)===index));
      const match=nodes.find(node=>node.closest("[data-route-phase]").dataset.routePhase===phase);
      reveal(match || nodes[0] || route);
    }

    // Recipes extend the current draft. The server sees only active settings,
    // so restore suspended controls on the same roles for this render only.
    // Ordinary setValue (including a full import) starts with a clean slate.
    function applyWorkflow(team) {
      const draft={...team,specialists:[...(team.specialists || [])]};
      const prior=[];
      let index=0;
      for (const card of cards()) {
        const role=card.dataset.role, custom=specialist(role);
        const target=custom ? draft.specialists : draft;
        const key=custom ? index++ : role;
        const profile=target[key];
        if (!profile || custom && (profile.name!==control(card,"name").value ||
            profile.stage!==control(card,"stage").value)) continue;
        const next={...profile};
        const delay=control(card,"retry_delay_seconds");
        if (delay.disabled && !profile.rate_limit_retries && !profile.retry_delay_seconds) {
          next.retry_delay_seconds=delay.value;
        }
        if (custom) {
          prior[key]=card;
          if (!profile.parallel && !card.querySelector('[data-orch="parallel"]').checked) {
            next.depends_on=window.ForgeOrchestration.selectedDependencies(card);
          }
          // Recipes extend a team. Keep any explicit input restriction,
          // including an intentionally empty list, on existing roles.
          const {advice_from,repositories}=readCard(card);
          if (advice_from!==undefined) next.advice_from=advice_from;
          if (repositories!==undefined) next.repositories=repositories;
        }
        target[key]=next;
      }
      setValue(draft,prior);
    }

    let previewSource = "manual",previewRepo;
    function setValue(value = {},prior=[]) {
      for (const box of find(root,"[data-ag-catalog]")) resetCatalog(box);
      root.innerHTML = `<div class="ag-agents">
        <div class="ag-preview"><div><b>执行路线</b><span class="ag-total"></span></div>
          <div class="orch-filters">
            <div class="orch-toolbar" role="group" aria-label="预览执行方式">
              <button type="button" data-route-view="full" aria-pressed="true">完整执行</button>
              <button type="button" data-route-view="review" aria-pressed="false">单次重审</button>
            </div>
            <label>预览仓库<select data-route-repo></select></label>
            <label>预览来源<select data-route-source></select></label>
          </div>
          <div class="ag-route" role="group" aria-label="执行路线" tabindex="-1"></div>
          <p class="orch-guide"></p>
          <p>${config().mode==="demo" ? "本地演示用内置样例模拟完整执行，不产生费用。单次重审仅供预览，模型配置在实仓部署后生效。" :
            options.defaultRoutes || !config().repositories ? "这里显示默认角色的预留额。导入模型路由后，请以实仓向导的预算预估为准。" :
            "完整执行与单次重审分别试算，取较高预留额。下方为默认角色，匹配结果请见模型路由。"}</p>
        </div>
        <div class="ag-fixed"></div>
        <div class="ag-extra-head"><b>自定义子 Agent</b><span class="ag-count"></span>
          <button type="button" class="btn" data-action="add">＋ 添加子 Agent</button></div>
        <p>可在编码前分析，或在审查阶段复审。默认按列表顺序执行，可设置并行和前置依赖。</p>
        <div class="ag-custom"></div></div>`;
      const source = root.querySelector("[data-route-source]");
      for (const [id,name] of Object.entries(routeSources)) source.add(new Option(name,id));
      source.value=previewSource;
      for (const role of Object.keys(roles).filter(r=>!specialist(r))) {
        root.querySelector(".ag-fixed").append(cardFor(role,value[role] || {},allowModels));
      }
      for (const [i,item] of (value.specialists || []).entries()) {
        root.querySelector(".ag-custom").append(cardFor("specialist",item,allowModels,prior[i]));
      }
      expand(cards()[0],true);
      refresh();
      validate();
      window.ForgeRoleLibrary?.mount({root,getValue,setValue,appendSpecialist,applyPrompt,changed,config,validate});
    }
    const changed = () => { refresh(); validate(); onChange(); };
    function setPromptTemplate(index,id) {
      const select=control(cards()[index],"prompt_template");
      select.value=id;
      changed();
    }
    root.oninput = e => {
      if (e.target.matches("[data-route-source],[data-route-repo]")) {
        if(e.target.hasAttribute("data-route-repo")) previewRepo=e.target.value;
        else previewSource=e.target.value;
        return window.ForgeOrchestration.drawRoute(root,getValue());
      }
      const card = e.target.closest(".ag-card");
      if (!card) return;
      if (e.target.dataset.key==="prompt") originalPrompts.delete(e.target);
      if (e.target.dataset.key==="enabled" && e.target.checked) expand(card,true);
      const field=e.target.dataset.key || e.target.dataset.fb;
      if (allowModels && (field==="provider" || field==="model")) {
        const box=card.querySelector(e.target.dataset.fb ? '[data-ag-catalog="backup"]' : ".ag-catalog");
        if (field==="provider") resetCatalog(box);
        else syncCatalog(box,e.target.value);
      }
      const box=e.target.closest("[data-ag-catalog]");
      if (box && e.target.value) {
        const model=box.dataset.agCatalog==="backup" ? card.querySelector('[data-fb="model"]') : control(card,"model");
        model.value=e.target.value;
        syncCatalog(box,model.value);
      }
      changed();
    };
    root.onclick = event => {
      const view=event.target.closest("[data-route-view]");
      if (view) return window.ForgeOrchestration.chooseView(root,view,getValue());
      const node=event.target.closest("[data-route-role]");
      if (node) return editNode(node);
      const back=event.target.closest("[data-route-back]");
      if (back) return returnToRoute(back.closest(".ag-card"),back.dataset.routeBack);
      const button = event.target.closest("[data-action]");
      if (!button || button.disabled) return;
      const actionName = button.dataset.action, card = button.closest(".ag-card");
      if (actionName==="fold") return expand(card,button.getAttribute("aria-expanded")!=="true");
      if (actionName==="models" || actionName==="backup-models") return catalog(card,config(),button.closest("[data-ag-catalog]"),refresh);
      if (actionName==="prompts") return options.openPrompts?.(control(card,"prompt_template").value);
      if (actionName==="add" && extras().length<6) {
        const item = appendSpecialist({enabled:true,stage:"plan"});
        control(item,"name").focus();
      } else if (actionName==="remove") {
        for (const box of find(card,"[data-ag-catalog]")) resetCatalog(box);
        card.remove();
      } else if (actionName==="up" && card.previousElementSibling) card.previousElementSibling.before(card);
      else if (actionName==="down" && card.nextElementSibling) card.nextElementSibling.after(card);
      else return;
      changed();
    };
    setValue(initial || {});
    return {getValue, setValue, applyWorkflow, validate, refresh, focusError,setPromptTemplate};
  }
  window.ForgeAgents = {mount,validationModel,protocol,agentSDK,reservation,budget,losesAmount,isPrice,reviewLimit,exceedsCostCeiling,routeSources,match,projected,complexities,previewComplexity,routeEstimate,describeRoute,retrySchedule};
})();
