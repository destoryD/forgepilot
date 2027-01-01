"use strict";
(() => {
  const allowed=()=>!!state && window.pilotIsAdmin();
  const protocols=new Map([["openai","OpenAI"],["anthropic","Anthropic"],["gemini","Gemini"],["agent_sdk","云端 Agent SDK"]]);
  const stages=new Map([["code","编码"],["plan","规划"],["review","审查"],["goal","目标拆解"]]);
  const clock=new Intl.DateTimeFormat("zh-CN",{year:"numeric",month:"2-digit",day:"2-digit",
    hour:"2-digit",minute:"2-digit",second:"2-digit",hourCycle:"h23"});
  const count=n=>n.toLocaleString("zh-CN");
  const usd=n=>n>0 && n<1e-9?"< $0.000000001":"$"+n.toLocaleString("en-US",{minimumFractionDigits:2,maximumFractionDigits:9});
  const latency=n=>n>=1000?(n/1000).toFixed(2)+" 秒":count(n)+" 毫秒";
  const archive="_unassigned";
  // A redacted ID is only a display label. It need not be unique or valid
  // as a check target, and must never be sent back to the server.
  const rowID=(p,i)=>p.check_blocked?"_blocked"+i:p.id;
  const rowName=(p,i)=>p.check_blocked?"服务商 "+(i+1)+"（ID 已隐藏）":p.id;
  const changedKey=p=>p.last_check?.stale===true ||
    !p.anonymous && p.last_check?.key_number!=null && p.last_check.key_number!==p.keys.preferred;
  const {routeSources,complexities}=window.ForgeAgents;
  const rounds={first:"仅首轮",repair:"仅返修"};
  const known=(table,key)=>typeof key==="string" && Object.hasOwn(table,key);
  function validConditions(b) {
    return (b.when===undefined || known(rounds,b.when)) &&
      (b.sources===undefined || Array.isArray(b.sources) && b.sources.length>0 &&
        b.sources.length<=Object.keys(routeSources).length && new Set(b.sources).size===b.sources.length &&
        b.sources.every(s=>known(routeSources,s))) &&
      (b.complexity===undefined || known(complexities,b.complexity)) &&
      (b.repo_scoped===undefined || typeof b.repo_scoped==="boolean");
  }
  function conditions(b) {
    return [b.when && rounds[b.when], b.repo_scoped && "仅指定仓库",
      b.sources?.map(s=>routeSources[s]).join("、"), b.complexity && complexities[b.complexity]+"任务"]
      .filter(Boolean).join(" · ");
  }
  const node=(tag,text,cls)=>{
    const e=document.createElement(tag);
    if (cls) e.className=cls;
    if (text!=null) e.textContent=text;
    return e;
  };

  // Only consume known summary fields. Never echo gateway errors, diagnostic
  // text, full endpoints or unrecognized response objects into the dashboard.
  const counts=(v,keys)=>keys.every(k=>Number.isSafeInteger(v?.[k]) && v[k]>=0);
  const counters=["calls","errors","estimated","planning_calls","prompt_tokens","completion_tokens",
    "cache_read_tokens","cache_write_tokens","duration_samples"];
  const coverage=["usage_calls","cache_reported_calls"];
  const prices=["cost_usd","cache_read_usd","cache_write_usd"];
  function validUsage(v) {
    if (!counts(v,[...counters,"p50_ms","p95_ms"]) ||
        v.rate_limit_retries!==undefined && !counts(v,["rate_limit_retries"]) ||
        !prices.every(k=>Number.isFinite(v[k]) && v[k]>=0)) return false;
    // Older summaries provide token totals but no per-call coverage.
    if (coverage.every(k=>v[k]===undefined)) return true;
    const used=v.prompt_tokens+v.completion_tokens;
    return counts(v,coverage) && ["errors","estimated","planning_calls","duration_samples","usage_calls"].every(k=>v[k]<=v.calls) &&
      (v.usage_calls===0)===(used===0) && v.usage_calls<=used && v.p50_ms<=v.p95_ms &&
      v.cache_reported_calls<=v.usage_calls && v.cache_reported_calls<=v.prompt_tokens &&
      v.cache_read_tokens+v.cache_write_tokens<=v.prompt_tokens &&
      (v.cache_reported_calls>0 || !v.cache_read_tokens && !v.cache_write_tokens);
  }
  const modelKey=model=>model?":"+model:"other";
  function validModelUsage(p) {
    const rows=p.model_usage;
    if (rows===undefined) return true;
    if (p.check_blocked || !Array.isArray(rows) || p.usage.usage_calls===undefined) return false;
    const bound=new Set(p.bindings.map(b=>b.model));
    bound.delete("已隐藏");
    const seen=new Set();
    for (const r of rows) {
      if (!r || r.model!=="" && !bound.has(r.model) || seen.has(r.model) ||
          !validUsage(r.usage) || !r.usage.calls || r.usage.usage_calls===undefined ||
          (r.usage.rate_limit_retries===undefined)!==(p.usage.rate_limit_retries===undefined)) return false;
      seen.add(r.model);
    }
    // Latency percentiles are computed independently for each group. Only
    // additive fields can be checked against the provider's totals.
    const sum=k=>rows.reduce((n,r)=>n+r.usage[k],0);
    return [...counters,...coverage].every(k=>sum(k)===p.usage[k]) &&
      (p.usage.rate_limit_retries===undefined || sum("rate_limit_retries")===p.usage.rate_limit_retries) &&
      prices.every(k=>{
        const n=sum(k),total=p.usage[k];
        return Number.isFinite(n) && Math.abs(n-total)<=1e-9*Math.max(n,total);
      });
  }
  const label=v=>typeof v==="string" && v && !/[\p{Cc}]|:\/\/|^\/\//u.test(v);
  const tokenLimit=n=>Number.isSafeInteger(n) && n>=1 && n<=65536;
  function validOutput(p,b) {
    const requested=b.requested_output_tokens, max=b.max_output_tokens;
    if(requested===undefined) return max===undefined;
    return p.protocol==="agent_sdk" && tokenLimit(requested) &&
      (b.stage!=="goal" || requested<=4096) &&
      (max===undefined || b.matched===true && tokenLimit(max));
  }
  function validProvider(p) {
    const c=p?.last_check;
    return typeof p?.id==="string" && (p.check_blocked===true || /^[a-z][a-z0-9_]{0,31}$/.test(p.id)) &&
      protocols.has(p.protocol) && !(p.protocol==="agent_sdk" && p.anonymous) &&
      label(p.host) && !/[\\/@?#\s]/.test(p.host) && typeof p.anonymous==="boolean" &&
      counts(p.keys,["total","preferred","rejected","limited","switches"]) && validUsage(p.usage) &&
      Array.isArray(p.bindings) && p.bindings.every(b=>label(b?.name) && label(b.model) && stages.has(b.stage) &&
        counts(b,["route"]) && typeof b.fallback==="boolean" && validConditions(b) && validOutput(p,b)) && validModelUsage(p) &&
      (!c || ["ok","failed","unsupported"].includes(c.status) && counts(c,["model_count","duration_ms"]) &&
        (c.stale===undefined || typeof c.stale==="boolean") &&
        (c.key_number===undefined || counts(c,["key_number"])) &&
        Number.isFinite(Date.parse(c.at)) && Number.isFinite(Date.parse(c.retry_at)));
  }
  function directory(p) {
    const check=p.last_check;
    if (p.check_blocked) return ["检查已禁用","warn"];
    if (p.checking) return ["正在检查",""];
    if (!check) return ["尚未检查",""];
    if (check.status==="failed") return ["读取失败","bad"];
    if (check.status==="unsupported") return ["目录不可用","warn"];
    if (changedKey(p)) return ["需重新核对","warn"];
    if (check.limited) return ["部分目录","warn"];
    return check.model_count?["已读取目录","ok"]:["目录为空","warn"];
  }
  const currentDirectory=p=>!p.check_blocked && !p.checking && !changedKey(p) &&
    p.last_check?.status==="ok" && p.last_check.model_count>0;
  const exceeded=(p,b)=>currentDirectory(p) && b.matched===true &&
    b.max_output_tokens!==undefined && b.requested_output_tokens>b.max_output_tokens;
  function match(p,b) {
    if (currentDirectory(p)) {
      if (exceeded(p,b)) return ["输出超限","warn"];
      if (b.matched===true) return ["已列出","ok"];
      if (b.matched===false && !p.last_check.limited) return ["未列出","warn"];
    }
    return ["未确认",""];
  }
  function badge([text,kind]) {
    const tag=node("span",text,"pv-badge");
    if (kind) tag.dataset.tone=kind;
    return tag;
  }
  function renderUsage(root,u,provider,filters) {
    const header=node("div",null,"pv-usage-header"),body=node("div");
    header.append(node("h4","留存调用"));
    body.setAttribute("aria-live","polite");
    root.replaceChildren(header,body);
    const id=provider?.id;
    if (!provider || provider.check_blocked || !provider.model_usage?.length && !filters.has(id)) {
      renderMetrics(body,u,!provider);
      return;
    }
    const select=node("select"),label=node("label","按模型查看");
    select.id="provider-usage-model";
    label.htmlFor=select.id;
    select.append(new Option("所有模型","all"));
    const groups=new Map([["all",u]]);
    for (const row of provider.model_usage||[]) {
      const key=modelKey(row.model);
      groups.set(key,row.usage);
      select.append(new Option(row.model||"其他历史调用",key));
    }
    header.append(label,select);
    const prior=filters.get(id)||"all";
    if (!groups.has(prior)) {
      const removed=new Option("原分组不可用","!");
      removed.disabled=true;
      select.add(removed);
      filters.set(id,"!");
    }
    select.value=filters.get(id)||"all";
    function display() {
      const usage=groups.get(select.value);
      body.replaceChildren();
      if (!usage) {
        const note=node("p","原模型分组已不可用，请重新选择。","pv-note");
        note.id="provider-coverage";
        body.append(note);
        return;
      }
      if (select.value==="all") filters.delete(id);
      else filters.set(id,select.value);
      renderMetrics(body,usage,false,select.value);
    }
    select.onchange=display;
    display();
  }
  function renderMetrics(root,u,archived,filter="all") {
    if (!u.calls) {
      root.append(node("p","暂无留存的任务或目标拆解调用。","pv-note"));
      return;
    }
    if (!archived) root.append(node("p",filter==="all"?
      "按服务商 ID 汇总。更换地址或协议后，同一 ID 的历史记录仍计入。":filter==="other"?
      "汇总未匹配当前可见绑定的历史调用，包含已移除或已隐藏的模型。":
      "按模型名称精确匹配，合并使用此模型的角色、路由和目标拆解调用。","pv-note"));
    const stats=node("dl",null,"pv-stats");
    const metric=(name,value,hint)=>{
      const item=node("div");
      item.append(node("dt",name),node("dd",value),node("small",hint));
      stats.append(item);
    };
    metric("调用次数",count(u.calls),"含目标拆解 "+count(u.planning_calls)+" 次");
    metric("错误次数",count(u.errors),"错误率 "+(u.errors/u.calls).toLocaleString("zh-CN",{style:"percent",maximumFractionDigits:2}));
    metric("累计费用",usd(u.cost_usd),count(u.estimated)+" 次按估算计入");
    metric("P95 延迟",u.duration_samples?latency(u.p95_ms):"—",u.duration_samples?"P50 "+latency(u.p50_ms):"暂无耗时样本");
    const known=u.usage_calls!==undefined;
    const measured=u.prompt_tokens>0 || u.completion_tokens>0;
    const split=known?u.cache_reported_calls>0:u.cache_read_tokens>0 || u.cache_write_tokens>0;
    const tokens=node("dl",null,"pv-tokens");
    for (const [title,amount,cost] of [["输入",u.prompt_tokens],["输出",u.completion_tokens],
        ["缓存读取",u.cache_read_tokens,u.cache_read_usd],["缓存写入",u.cache_write_tokens,u.cache_write_usd]]) {
      const item=node("div");
      item.append(node("dt",title+" Token"),node("dd",(cost===undefined?measured:split)?count(amount):"—"));
      if (cost!==undefined && split) item.append(node("small",usd(cost)));
      tokens.append(item);
    }
    const details=node("dl");
    details.id="provider-coverage";
    const info=(id,title,value)=>{
      const row=node("div"),dd=node("dd",value);
      dd.id=id;
      row.append(node("dt",title),dd);
      details.append(row);
    };
    info("provider-cache-coverage","缓存拆分 / 有用量调用",known && measured?
      count(u.cache_reported_calls)+" / "+count(u.usage_calls):"—");
    info("provider-cache-share","已知缓存读取占输入",split && u.prompt_tokens?
      (100*u.cache_read_tokens/u.prompt_tokens).toFixed(1)+"%":"—");
    info("provider-usage-missing","用量未记录",known?count(u.calls-u.usage_calls)+" 次":"—");
    const hint=!known?"当前版本未提供缓存拆分覆盖次数和用量缺失次数。":
      !measured?"没有可用的 Token 记录，费用仍按调用记录汇总。":
      !split?"没有可用的缓存拆分记录。":u.cache_reported_calls<u.usage_calls?
      "仅部分调用有缓存拆分，读取占比以全部已记录输入为分母。":"";
    const retry=u.rate_limit_retries===undefined?"":"限流重试 "+count(u.rate_limit_retries)+" 次，计入原调用耗时。";
    root.append(stats,tokens,details);
    if (hint) root.append(node("p",hint,"pv-usage-hint"));
    root.append(node("p",retry+"延迟样本 "+count(u.duration_samples)+" 次。缓存已计入输入与总费用。仅统计留存记录，实际费用请核对服务商账单。","pv-note"));
  }

  function renderBindings(root,p) {
    const title=node("h4","模型绑定 · "+count(p.bindings.length));
    root.replaceChildren(title);
    if (!p.bindings.length) {
      root.append(node("p","当前没有角色或路由绑定此服务商。","pv-note"));
      return;
    }
    const list=node("ul",null,"pv-bindings");
    const rows=p.bindings.map(b=>{
      const item=node("li"),role=node("div"),model=node("div");
      role.append(node("strong",b.name));
      if (b.name!==stages.get(b.stage)) role.append(node("small",stages.get(b.stage)));
      const route=b.route?"路由 #"+b.route:"默认配置";
      const pinned=p.protocol==="agent_sdk" && window.ForgeAgents.agentSDK.pinned(b.model);
      model.append(node("code",b.model),node("small",route+" · "+(b.fallback?"备用":"主选")+(pinned?" · 固定别名":"")));
      const limits=conditions(b);
      if (limits) model.append(node("small",limits,"pv-conditions"));
      if (b.requested_output_tokens) {
        const request="请求 "+count(b.requested_output_tokens);
        const listed=currentDirectory(p) && b.matched===true;
        const text=listed && b.max_output_tokens ? request+" · 网关上限 "+count(b.max_output_tokens)+" Token" :
          request+" Token"+(listed?" · 网关未声明上限":"");
        model.append(node("small",text,"pv-output-limit"));
      }
      item.append(role,model,badge(match(p,b)));
      return item;
    });
    if (rows.length>8 || p.bindings.some(conditions)) {
      const input=node("input"),empty=node("p","没有匹配的绑定。","pv-note");
      input.type="search";
      input.id="provider-filter";
      input.placeholder="筛选角色、模型、路由或条件…";
      input.autocomplete="off";
      input.setAttribute("aria-label","筛选模型绑定");
      empty.hidden=true;
      input.oninput=()=>{
        const term=input.value.trim().toLowerCase();
        let found=0;
        for (const row of rows) {
          row.hidden=!row.textContent.toLowerCase().includes(term);
          if (!row.hidden) found++;
        }
        title.textContent="模型绑定 · "+found+" / "+rows.length;
        empty.hidden=found>0;
        list.hidden=found===0;
      };
      root.append(input,empty);
    }
    list.append(...rows);
    const hint=p.protocol==="agent_sdk" ? "固定别名需与目录中的完整指纹一致。"+window.ForgeAgents.agentSDK.pinHint :
      "目录仅供核对模型 ID，可能省略别名。";
    root.append(list,node("p",hint+"实际生成权限请向服务商确认。","pv-note"));
  }

  function open() {
    if (!allowed() || document.getElementById("providers-dialog")?.open) return;
    const dialog=node("section");
    dialog.id="providers-dialog";
    dialog.setAttribute("aria-labelledby","providers-title");
    dialog.innerHTML=`
      <header class="dialog-title">
        <h2 id="providers-title">模型服务商</h2>
        <button type="button" id="providers-refresh" class="btn" title="刷新本地汇总">${icon("refresh")}刷新</button>
        <button type="button" id="providers-close" class="plain square" aria-label="关闭模型服务商">${icon("close")}</button>
      </header>
      <div id="providers-status" role="status" hidden></div>
      <section id="providers-demo" hidden>
        <span class="pv-logo">${icon("cpu")}</span>
        <h3>本地演示不连接模型服务商</h3>
        <p>演示任务使用固定样例，不发送模型请求。这里没有实仓密钥状态、模型目录或真实调用费用。</p>
        <ol>
          <li>打开「部署与服务商」，使用实仓配置向导填写服务商和协议。</li>
          <li>在服务器配置密钥，按部署说明启动实仓服务。</li>
          <li>回到此页核对角色绑定，按需读取模型目录。</li>
        </ol>
      </section>
      <div id="providers-panel" hidden>
        <aside>
          <h3 id="providers-count"></h3>
          <div id="providers-list" role="group" aria-label="切换服务商"></div>
          <select id="providers-select" aria-label="切换服务商"></select>
        </aside>
        <div id="provider-detail" tabindex="0" role="region" aria-label="服务商详情">
          <div class="pv-title">
            <h3 id="provider-name"></h3>
            <span id="provider-protocol" class="pv-badge"></span>
          </div>
          <p id="provider-host"></p>
          <div id="provider-keys"></div>
          <section id="provider-directory">
            <div class="pv-check-row">
              <h4>模型目录</h4>
              <span id="provider-check-status" tabindex="-1"></span>
              <button id="provider-check" type="button" class="btn primary" aria-describedby="provider-check-hint">读取目录</button>
            </div>
            <p id="provider-check-info"></p>
            <p id="provider-check-hint" class="pv-note"></p>
            <p id="provider-check-result" role="status" hidden></p>
          </section>
          <section id="provider-usage"></section>
          <section id="provider-bindings"></section>
        </div>
      </div>
      <footer>
        <span id="providers-at"></span>
        <button id="providers-agents" type="button" class="plain">Agent 控制台</button>
        <button id="providers-routes" type="button" class="plain">模型路由</button>
        <button id="providers-deploy" type="button" class="btn">${icon("settings")}部署与服务商</button>
      </footer>`;
    window.ForgePages.register(dialog);
    const by=id=>dialog.querySelector("#"+id);
    const panel=by("providers-panel"), select=by("providers-select"), list=by("providers-list");
    const detail=by("provider-detail"), check=by("provider-check"), refresh=by("providers-refresh");
    const status=by("providers-status"), result=by("provider-check-result");
    const filters=new Map();
    let data, current="", request, timer, disposed=false;
    const valid=controller=>!disposed && dialog.open && allowed() && request===controller;
    function notice(box,text="",bad=false) {
      box.textContent=text;
      box.hidden=!text;
      box.classList.toggle("pv-error",bad);
    }
    function busy(value) {
      refresh.disabled=select.disabled=value;
      for (const b of list.children) b.disabled=value;
      detail.setAttribute("aria-busy",String(value));
    }
    function cooldown(p,until) {
      clearTimeout(timer);
      if (p.check_blocked || p.checking) {
        check.disabled=true;
        check.textContent=p.check_blocked?"无法检查":"检查中";
        return;
      }
      // A slow workstation clock must not disable the control indefinitely.
      // Admission is always enforced by the server.
      const left=Math.ceil((until-Date.now())/1000);
      check.disabled=left>0;
      check.textContent=left>0?left+" 秒后可检查":"读取目录";
      if (left>0) timer=setTimeout(()=>cooldown(p,until),1000);
    }
    function directoryInfo(p) {
      const c=p.last_check, extra=[];
      by("provider-check-status").replaceChildren(badge(directory(p)));
      if (p.check_blocked) extra.push("服务商 ID 可能包含凭据。请核对部署配置，改用不含敏感信息的 ID 并重启。");
      else if (p.checking) extra.push("有检查正在进行，请稍后点击刷新。");
      else if (c) {
        extra.push(clock.format(new Date(c.at))+" · "+latency(c.duration_ms));
        if (c.key_number>0) extra.push("检查使用密钥 #"+c.key_number);
        if (c.status==="failed") extra.push("请核对网络、服务地址和访问凭据。");
        else if (c.status==="unsupported") extra.push("服务未提供可核对的目录，模型仍可能可用。");
        else if (!c.model_count && !c.limited) extra.push("未返回模型 ID，服务商可能不支持目录查询。");
        else {
          extra.push(count(c.model_count)+" 个模型");
          if (c.limited) extra.push("部分条目被过滤或超出上限，未确认项请手动核对。");
        }
        if (changedKey(p) && c.key_number>0) extra.push("首选密钥已变更，请重新读取目录以核对模型绑定。");
        const over=p.bindings.filter(b=>exceeded(p,b)).length;
        if(over) extra.push(count(over)+" 项绑定输出超限。请在 Agent 控制台调低输出上限。若要更换路由指定的别名，请打开模型路由。");
      }
      const info=by("provider-check-info");
      info.hidden=!extra.length;
      info.textContent=extra.join(" · ");
      cooldown(p,c?Math.min(Date.parse(c.retry_at),Date.now()+30000):0);
    }
    function clearDetail() {
      clearTimeout(timer);
      for (const id of ["name","host","protocol","keys","check-status","check-info","check-hint","usage","bindings"]) {
        by("provider-"+id).replaceChildren();
      }
      notice(result);
    }
    function clearPanel() {
      clearDetail();
      data=undefined;
      panel.hidden=true;
      list.replaceChildren();
      select.replaceChildren();
      by("providers-at").textContent="";
      by("providers-count").textContent="";
    }
    function show(id,reset=true) {
      clearDetail();
      current=select.value=id;
      for (const button of list.children) button.setAttribute("aria-pressed",String(button.dataset.provider===id));
      if (reset) detail.scrollTop=0;
      const historical=id===archive;
      const i=data.providers.findIndex((p,n)=>rowID(p,n)===id);
      for (const part of ["provider-protocol","provider-keys","provider-directory","provider-bindings"]) by(part).hidden=i<0;
      if (id==="!") {
        by("provider-name").textContent="原服务商不可用，请重新选择。";
        return;
      }
      by("provider-name").textContent=historical?"未归属调用":rowName(data.providers[i],i);
      if (historical) {
        by("provider-host").textContent="服务商已移除或记录缺少可识别的服务商信息。";
        renderUsage(by("provider-usage"),data.unassigned);
        return;
      }
      const p=data.providers[i],k=p.keys;
      by("provider-protocol").textContent=protocols.get(p.protocol);
      by("provider-check-hint").textContent=p.protocol==="agent_sdk"
        ? "使用 Bearer 密钥通过 GET /models 核对 Agent 别名。不会调用 POST /runs，也不会发送代码或提示词。"
        : "点击后仅读取该服务商的模型目录，不发送代码或提示词，不调用生成接口。";
      by("provider-host").textContent=p.host;
      const keys=by("provider-keys");
      keys.replaceChildren();
      if (p.anonymous) keys.append(badge(["匿名访问",""]));
      else if (!k.preferred) keys.append(badge(["未载入密钥","bad"]));
      else if (k.total===1) keys.append(badge(["单密钥 · 首选 #1",""]),node("small","单密钥不提供轮换统计。"));
      else {
        keys.append(badge(["首选 #"+k.preferred+" / "+k.total+" 把密钥",""]));
        keys.append(node("span","鉴权失败 "+count(k.rejected)+" 次"),node("span","限流 "+count(k.limited)+" 次"),
          node("span","切换 "+count(k.switches)+" 次"),node("small","本次服务启动以来，包含目录和生成请求。"));
      }
      directoryInfo(p);
      renderUsage(by("provider-usage"),p.usage,p,filters);
      renderBindings(by("provider-bindings"),p);
    }
    function menu() {
      const choices=data.providers.map((p,i)=>[rowID(p,i),rowName(p,i),protocols.get(p.protocol),directory(p)]);
      if (data.unassigned.calls>0) choices.push([archive,"未归属调用","历史记录",null]);
      by("providers-count").textContent="已部署 · "+data.providers.length;
      list.replaceChildren();
      select.replaceChildren();
      for (const [id,name,info,tag] of choices) {
        const button=node("button");
        button.type="button";
        button.dataset.provider=id;
        button.append(node("strong",name),node("small",info));
        if (tag) button.append(badge(tag));
        list.append(button);
        select.append(new Option(name+" · "+info,id));
      }
      for (const [id,key] of filters) {
        const p=data.providers.find(p=>!p.check_blocked && p.id===id);
        if (!p) filters.delete(id);
        else if (!p.model_usage?.some(r=>modelKey(r.model)===key)) filters.set(id,"!");
      }
      if (!current) current=choices[0][0];
      if (!choices.some(([id])=>id===current)) {
        current="!";
        const removed=new Option("原服务商不可用","!");
        removed.disabled=true;
        select.add(removed);
      }
    }
    async function load() {
      if (request || disposed || !allowed()) return;
      clearPanel();
      request=new AbortController();
      const controller=request;
      busy(true);
      by("providers-demo").hidden=true;
      notice(status,"正在读取本地部署和调用记录…");
      try {
        const res=await window.pilotAPI("providers",undefined,controller.signal);
        if (!valid(controller)) return;
        if (res?.mode!==state.mode || !Array.isArray(res.providers)) throw new Error();
        if (res.mode==="demo") {
          by("providers-demo").hidden=false;
        } else {
          if (res.mode!=="live" || !res.providers.length || !res.providers.every(validProvider) ||
              new Set(res.providers.map(rowID)).size!==res.providers.length ||
              !validUsage(res.unassigned)) throw new Error();
          data=res;
          menu();
          show(current);
          panel.hidden=false;
        }
        by("providers-at").textContent="本地汇总 · "+clock.format(new Date());
        notice(status);
      } catch (err) {
        if (valid(controller)) notice(status,err.status===403?"需要管理员权限。":
          err.status===429?"查询频繁，请稍后刷新。":"服务商汇总不可用，请检查服务版本或稍后刷新。",true);
      } finally {
        if (valid(controller)) {request=null;busy(false);}
      }
    }
    async function probe() {
      if (disposed || request || !allowed() || !dialog.open || check.disabled || panel.hidden ||
          state.mode!=="live" || current===archive) return;
      const i=data.providers.findIndex(p=>!p.check_blocked && p.id===current);
      if (i<0) return;
      request=new AbortController();
      const controller=request;
      busy(true);
      const pending={...data.providers[i],checking:true};
      cooldown(pending,0);
      by("provider-check-status").replaceChildren(badge(directory(pending)));
      list.children[i].querySelector(".pv-badge").replaceWith(badge(directory(pending)));
      notice(by("provider-check-info"));
      by("provider-usage").replaceChildren();
      by("provider-bindings").replaceChildren();
      notice(result,"正在读取目录…");
      try {
        const res=await window.pilotAPI("providers/check",{provider:current},
          AbortSignal.any([controller.signal,AbortSignal.timeout(20000)]));
        if (!valid(controller)) return;
        if (res?.id!==current || !validProvider(res) || res.check_blocked || !res.last_check) throw new Error();
        data.providers[i]=res;
        menu();
        show(current,false);
        const c=res.last_check;
        notice(result,c.status==="failed"?"目录读取失败。":c.status==="unsupported" || !c.model_count ||
          changedKey(res)?"暂时无法核对当前模型绑定。":
          "已更新本次目录结果和模型绑定。",c.status==="failed");
      } catch (err) {
        if (!valid(controller)) return;
        clearPanel();
        notice(status,err.status===429?"检查处于冷却或限流中，请稍后刷新。":
          err.status===409?"检查暂不可用或已在运行，请稍后刷新。":
          err.status===404?"未找到该服务商，请刷新部署列表。":
          err.status===403?"需要管理员权限。":"未能确认检查结果，请刷新本地汇总。",true);
      } finally {
        if (valid(controller)) {
          request=null;
          busy(false);
          (panel.hidden?refresh:by("provider-check-status")).focus({preventScroll:true});
        }
      }
    }
    function close() {
      if (disposed) return;
      disposed=true;
      request?.abort();
      clearTimeout(timer);
      window.removeEventListener("forgepilot:logout",close);
      dialog.close();
      dialog.remove();
      data=undefined;
    }
    for (const id of ["agents","routes","deploy"]) by("providers-"+id).onclick=()=>{
      if (!allowed() || disposed) return;
      window.ForgeNavigation.open(id);
    };
    list.onclick=event=>{
      const b=event.target.closest("[data-provider]");
      if (b && !request && b.dataset.provider!==current) show(b.dataset.provider);
    };
    select.onchange=()=>{if (!request) show(select.value);};
    by("providers-close").onclick=close;
    refresh.onclick=load;
    check.onclick=probe;
    dialog.onclose=close;
    window.addEventListener("forgepilot:logout",close);
    window.ForgePages.open(dialog);
    load();
  }
  window.ForgeProviders={open};
})();
