(() => {
  "use strict";

  const schema = "forgepilot.model_routes.v1", maxBytes = 96*1024;
  const {projected,budget,losesAmount,reviewLimit,exceedsCostCeiling,routeSources:sources,complexities,previewComplexity,routeEstimate,describeRoute} = window.ForgeAgents;
  const roles = {main:"主 Agent",reviewer:"审查 Agent"};
  const prices = {input_per_million_usd:"输入",output_per_million_usd:"输出",
    cache_read_per_million_usd:"缓存读取", cache_write_per_million_usd:"缓存写入"};
  const inherited = "__inherit__";
  const money = value => value>0 && value<1e-8 ? "＜$0.00000001" :
    "$"+value.toLocaleString("zh-CN",{minimumFractionDigits:2,maximumFractionDigits:8});
  const length = s => new TextEncoder().encode(s).length;
  const only = (value,keys) => value && typeof value==="object" &&
    !Array.isArray(value) && Object.keys(value).every(k=>keys.includes(k));
  const reason = (ok,message,key,role) => {
    if (!ok) throw Object.assign(new Error(message),{key,role});
  };
  const safe = text => typeof text==="string" && text.trim()===text && !/[\p{Cc}\p{Cs}]/u.test(text) &&
    !/(?:https?:\/\/|-----BEGIN [\w ]*PRIVATE KEY-----|github_pat_|gh[opsur]_[a-z0-9_]{20,}|sk-[a-z0-9_-]{16,}|AIza[a-z0-9_-]{30,}|AKIA[A-Z0-9]{16}|fp1_[a-f0-9]{24}_|bearer\s+\S{8,}|(?:api[_ -]?key|password|secret|token)\s*[:=]\s*\S+)/i.test(text);

  function floors(cfg,role) {
    const p=cfg?.agents?.[role] || {};
    const input=p.input_per_million_usd || Number(cfg?.input_per_million_usd) || 0;
    return {input_per_million_usd:input,output_per_million_usd:p.output_per_million_usd || Number(cfg?.output_per_million_usd) || 0,
      cache_read_per_million_usd:p.cache_read_per_million_usd || input,cache_write_per_million_usd:p.cache_write_per_million_usd || input};
  }

  function validateRule(rule,seen,cfg) {
    reason(only(rule,["repo","source","complexity","max_attempt_usd","main","reviewer"]),"规则含有未知字段或格式不正确。");
    const {repo="",source="",complexity="",max_attempt_usd:limit=0}=rule;
    reason(safe(repo) && (!cfg || !repo || cfg.repositories?.some(r=>r.name===repo)),"请选择已部署的仓库并核对大小写。","repo");
    reason(typeof source==="string" && (!source || Object.hasOwn(sources,source)),"请选择有效的来源。","source");
    reason(typeof complexity==="string" && (!complexity || Object.hasOwn(complexities,complexity)),"请选择有效的复杂度。","complexity");
    reason(repo || source || complexity,"请至少指定仓库、任务来源或复杂度。","repo");
    reason(source!=="ci" || !complexity || complexity==="complex","CI 失败始终按复杂任务处理，请选择「复杂」或「全部复杂度」。","complexity");
    reason(Number.isFinite(limit) && limit>=0 && limit<=1e9,"每轮费用上限应为 0 至 10 亿美元，留空或 0 表示不限。","max_attempt_usd");
    const key=JSON.stringify([repo,source,complexity]);
    reason(!seen.has(key),"每组仓库、来源和复杂度条件只能配置一次。","complexity");
    seen.add(key);
    reason(rule.main || rule.reviewer,"请至少选择一个需要覆盖的角色。","enabled","main");
    for (const [role,name] of Object.entries(roles)) {
      if (!Object.hasOwn(rule,role)) continue;
      const target=rule[role];
      const check=(ok,msg,field="model")=>reason(ok,name+" · "+msg,field,role);
      check(only(target,["provider","model",...Object.keys(prices)]),"只允许设置模型、服务商和单价。");
      check(target.model && safe(target.model) && length(target.model)<=256,"请填写不超过 256 字节的模型 ID，勿含首尾空格、网址或凭据。");
      if (Object.hasOwn(target,"provider")) {
        const id=target.provider;
        check(safe(id) && (!id || /^[a-z][a-z0-9_]{0,31}$/.test(id) && id!=="default" &&
          (!cfg || cfg.model_providers?.some(p=>p.id===id))),"请使用已部署的服务商。","provider");
      }
      const base=floors(cfg,role);
      for (const [k,title] of Object.entries(prices)) {
        if (!Object.hasOwn(target,k)) continue;
        const rate=target[k];
        check(Number.isFinite(rate) && rate>=0 && rate<=1e9,title+"单价须为 0 至 10 亿之间的数字。",k);
        check(!rate || rate>=base[k],title+"单价不能低于 "+base[k]+"，可留空继承。",k);
      }
      if (!cfg) continue;
      const result=projected({...cfg,model_routes:[rule]},1)[role];
      const p=result.profile;
      const {agentSDK}=window.ForgeAgents;
      const protocol=window.ForgeAgents.protocol(cfg,p.provider);
      if (protocol==="agent_sdk") check(agentSDK.validAlias(p.model),agentSDK.aliasHint);
      if (protocol==="gemini" || protocol==="anthropic" || protocol==="agent_sdk")
        check(!p.token_field && !p.reasoning_effort,"请先在角色中清空推理强度与输出上限字段。","provider");
      if (protocol==="gemini") {
        check(/^(?:models\/)?[a-zA-Z0-9][a-zA-Z0-9._-]*$/.test(p.model),"请检查 Gemini 模型 ID。");
        check(!p.cache_write_per_million_usd,"Gemini 不提供缓存写入量，请检查路由及角色缓存写入单价。","cache_write_per_million_usd");
      }
      if (protocol==="anthropic" || protocol==="agent_sdk") {
        const name=protocol==="agent_sdk" ? agentSDK.name : "Anthropic";
        check(!(p.temperature>1 || p.temperature!=null && p.top_p!=null) && p.response_format!=="json_object",
          "请核对 "+name+" 的采样和返回格式参数。","provider");
      }
      const normalize=id=>protocol==="gemini" ? id?.replace(/^models\//,"") : id;
      check(!p.fallback || (p.fallback.provider||"")!==(p.provider||"") ||
        normalize(p.fallback.model)!==normalize(p.model),"不能与角色的备用模型重复。");
      if (cfg.mode==="live")
        check(!exceedsCostCeiling(result.cost,p.attempt_usd) && !exceedsCostCeiling(result.cost,p.daily_usd),
          "角色单次及每日预算需覆盖 "+money(result.cost)+" 的主备预留。");
    }
  }

  function inspect(rules,cfg) {
    if (!Array.isArray(rules) || rules.length>32) return [{message:"请提供最多 32 条路由组成的数组。"}];
    const seen=new Set(), errors=[];
    for (const [index,rule] of rules.entries()) {
      try {validateRule(rule,seen,cfg);}
      catch (e) {errors.push({index,key:e.key,role:e.role,message:"规则 "+(index+1)+" · "+e.message});}
    }
    return errors;
  }

  function validateValue(rules,cfg) {
    return inspect(rules,cfg)[0]?.message || "";
  }

  function readAmount(input) {
    return input.validity.badInput || losesAmount(input.value) ? NaN : Number(input.value);
  }

  // Do not let JSON.parse silently replace one price or provider by another.
  function parse(raw,cfg) {
    reason(typeof raw==="string" && length(raw)<=maxBytes,"文件大小不能超过 96 KiB。");
    let value;
    try {value=JSON.parse(raw);} catch {throw new Error("无法读取 JSON，请检查文件内容。");}
    const stack=[];
    for (const token of raw.matchAll(/"(?:[^"\\]|\\.)*"|[{}]|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/g)) {
      const text=token[0];
      if (text==="{") stack.push(new Set());
      else if (text==="}") stack.pop();
      else if (!text.startsWith('"')) reason(!losesAmount(text),"金额过小，无法准确保存，请检查单价和每轮上限。");
      else if (/^\s*:/.test(raw.slice(token.index+text.length))) {
        const key=JSON.parse(text);
        reason(!stack.at(-1)?.has(key),"文件中出现了重复属性。");
        stack.at(-1).add(key);
      }
    }
    reason(only(value,["schema","model_routes"]) && value.schema===schema,"请使用 ForgePilot 模型路由文件。");
    const message=validateValue(value.model_routes,cfg);
    if (message) throw new Error(message);
    return value.model_routes;
  }

  const by = (node,key) => node.querySelector('[data-route="'+key+'"]');
  const side = (node,role) => node.querySelector('[data-route-role="'+role+'"]');
  function choices(select,items,value) {
    const signature=JSON.stringify(items);
    if (select.dataset.options===signature) return;
    select.dataset.options=signature;
    select.replaceChildren(...items.map(([id,title])=>new Option(title,id)));
    if (value && !items.some(([id])=>id===value)) select.add(new Option("未部署 · "+value,value));
    select.value=value;
  }
  function repoChoices(cfg) {return (cfg.repositories || []).map(r=>[r.name,r.name]);}


  function card(rule,cfg,open) {
    const node=document.createElement("details");
    node.className="mr-rule";
    node.open=open;
    node.innerHTML='<summary></summary><div class="mr-content"><div class="mr-pair">'+
      '<label>仓库<select data-route="repo"></select></label><label>任务来源<select data-route="source"></select></label>'+
      '<label>复杂度<select data-route="complexity" aria-describedby="route-levels"></select></label>'+
      '<label>每轮费用上限（美元）<input type="number" min="0" max="1000000000" step="any" inputmode="decimal" data-route="max_attempt_usd" placeholder="留空或 0 表示不限" aria-describedby="route-cap"></label></div>'+
      Object.entries(roles).map(([role,name])=>
        '<div data-route-role="'+role+'"><label class="mr-role"><input type="checkbox" data-route="enabled">指定'+name+'</label>'+
        '<div class="mr-fields"><div class="mr-pair"><label>服务商<select data-route="provider"></select></label>'+
        '<label>模型 ID<input type="text" data-route="model" autocomplete="off" spellcheck="false" placeholder="填写模型 ID"></label></div>'+
        '<div class="mr-rates">'+Object.entries(prices).map(([key,label])=>
          '<label>'+label+'单价<input type="number" min="0" max="1000000000" step="any" inputmode="decimal" data-route="'+key+'"></label>'
        ).join("")+'</div></div></div>').join("")+
      '<div class="mr-footer"><span class="mr-error"></span><button type="button" class="plain" data-route="remove">移除规则</button></div></div>';
    choices(by(node,"repo"),[["","所有仓库"],...repoChoices(cfg)],rule.repo || "");
    choices(by(node,"source"),[["","所有来源"],...Object.entries(sources)],rule.source || "");
    choices(by(node,"complexity"),[["","全部复杂度"],...Object.entries(complexities)],rule.complexity || "");
    by(node,"max_attempt_usd").value=rule.max_attempt_usd || "";
    for (const role of Object.keys(roles)) {
      const form=side(node,role), target=rule[role];
      by(form,"enabled").checked=!!target;
      choices(by(form,"provider"),[[inherited,"继承角色服务商"],["","默认服务商"],
        ...(cfg.model_providers || []).map(p=>[p.id,p.id])],target?.provider ?? inherited);
      by(form,"model").value=target?.model || "";
      for (const key in prices) by(form,key).value=target?.[key] || "";
    }
    return node;
  }

  function read(node) {
    const rule={};
    for (const key of ["repo","source","complexity"]) if (by(node,key).value) rule[key]=by(node,key).value;
    const limit=readAmount(by(node,"max_attempt_usd"));
    if (limit!==0) rule.max_attempt_usd=limit;
    for (const role of Object.keys(roles)) {
      const form=side(node,role);
      if (!by(form,"enabled").checked) continue;
      const target={model:by(form,"model").value};
      const provider=by(form,"provider").value;
      if (provider!==inherited) target.provider=provider;
      for (const key in prices) {
        const el=by(form,key);
        const amount=readAmount(el);
        if (amount!==0) target[key]=amount;
      }
      rule[role]=target;
    }
    return rule;
  }

  function mount(root,initial,changed,{config}) {
    root.innerHTML='<div class="mr-actions"><button type="button" class="btn primary" id="route-add">添加规则</button>'+
      '<button type="button" class="btn" id="route-choose">导入 JSON</button>'+
      '<input type="file" id="route-import" accept=".json,application/json" hidden aria-label="导入路由规则">'+
      '<button type="button" class="btn" id="route-export">导出 JSON</button><span id="route-count"></span></div>'+
      '<p id="route-message" role="status"></p><p>只应用一条匹配规则。优先选指定仓库的规则，再看是否指定来源，最后看是否指定复杂度。列表顺序不影响匹配。</p>'+
      '<section class="mr-preview"><h4>匹配预览</h4><div class="mr-tests"><label>测试仓库<select id="route-test-repo"></select></label>'+
      '<label>测试来源<select id="route-test-source"></select></label>'+
      '<label>首轮复杂度<select id="route-test-complexity" aria-describedby="route-levels"></select></label></div>'+
      '<div id="route-result" role="status" aria-atomic="true"></div></section>'+
      '<p id="route-levels">CI、带反馈的返修、至少 2 个前置任务或标题与描述共 600 字符以上均为复杂。无前置任务且最多 80 字符为简单，其余为标准。</p>'+
      '<p id="route-cap">每轮上限按本轮所有角色及备用模型的预留合计判断。超限改用默认角色配置，仍超限则不派发。单次重审只计算对应审查组，可能匹配不同模型。仅在有可重审补丁且人工确认后单独计费。</p>'+
      '<p>单价为美元 / 百万 Token，留空或 0 继承，不可低于原角色单价。未指定缓存价格时沿用角色缓存价，角色也未指定时按匹配后的输入单价计费。</p>'+
      '<p>预留包含原备用模型。实仓按返回的普通输入、缓存读取、缓存写入和输出用量分别计费。演示模式只模拟调用，费用为零。</p>'+
      '<p id="route-empty">尚未设置路由。所有任务沿用 Agent 控制台配置。</p><div id="route-list"></div>';
    const el=key=>root.querySelector("#route-"+key);
    const list=el("list"), repo=el("test-repo"), source=el("test-source"), result=el("result");
    const level=el("test-complexity");
    const getValue=()=>Array.from(list.children,read);
    const note=(text="",error=false)=>{
      el("message").textContent=text;
      el("message").classList.toggle("mr-error",error);
    };
    let generation=0;
    const notify=()=>{generation++;note();changed();};
    const setValue=rules=>{
      generation++;
      const cfg=config(), items=repoChoices(cfg);
      choices(repo,items,items[0]?.[0] || "");
      choices(source,Object.entries(sources),"manual");
      list.replaceChildren(...(rules || []).map((r,i)=>card(r,cfg,i===0)));
      note();
    };

    function validate() {
      previewComplexity(level,source.value);
      const rules=getValue(), cfg={...config(),model_routes:rules};
      const errors=inspect(rules,cfg);
      el("count").textContent=rules.length+" / 32";
      el("add").disabled=rules.length>=32;
      el("empty").hidden=!!rules.length;
      for (const item of list.querySelectorAll("[aria-invalid]")) {
        item.removeAttribute("aria-invalid");
        item.removeAttribute("aria-errormessage");
      }
      for (const [i,rule] of rules.entries()) {
        const node=list.children[i], error=errors.find(e=>e.index===i);
        const title="规则 "+(i+1)+" · "+(rule.repo || "所有仓库")+" / "+(sources[rule.source] || "所有来源")+
          (rule.complexity?" / "+complexities[rule.complexity]:"")+
          (rule.max_attempt_usd>0?" · 每轮上限 "+money(rule.max_attempt_usd):"");
        const summary=node.querySelector("summary");
        summary.textContent=title+(error?" · 需检查":"");
        const warning=node.querySelector(".mr-error");
        warning.id="route-error-"+i;
        warning.textContent=error?.message || "";
        by(node,"remove").setAttribute("aria-label","移除"+title);
        if (error) {
          const form=error.role ? side(node,error.role) : node;
          const invalid=by(form,error.key) || summary;
          invalid.setAttribute("aria-invalid","true");
          invalid.setAttribute("aria-errormessage",warning.id);
        }
        for (const role of Object.keys(roles)) {
          const form=side(node,role);
          form.querySelector(".mr-fields").hidden=!rule[role];
          if (!rule[role]) continue;
          const provider=rule[role].provider ?? cfg.agents?.[role]?.provider;
          by(form,"model").placeholder=window.ForgeAgents.protocol(cfg,provider)==="agent_sdk" ? "填写已部署的 Agent 别名" : "填写模型 ID";
          const rates=floors(cfg,role);
          for (const key in prices) {
            const price=key.startsWith("cache_") && !cfg.agents?.[role]?.[key] ?
              rule[role].input_per_million_usd || rates[key] : rates[key];
            by(form,key).placeholder=price ? "继承 "+price : "继承";
          }
        }
      }
      let error=errors[0]?.message || "";
      if (!error && cfg.mode==="live" && [cfg.input_per_million_usd,cfg.output_per_million_usd]
          .some(rate=>!Number.isFinite(rate) || rate<=0 || rate>1e9)) {
        error="请先在「模型与预算」中修正默认单价，再查看路由预估。";
      }
      if (!error && cfg.mode==="live") {
        const bad=cfg.repositories?.find(r=>r.daily_usd && exceedsCostCeiling(budget(cfg,r.name).required,r.daily_usd));
        if (bad) error="仓库 "+bad.name+" 的每日预算不足以覆盖完整执行最高预留 "+money(budget(cfg,bad.name).required)+"。";
      }
      if (error) {
        result.textContent=error;
        result.classList.add("mr-error");
        return error;
      }
      result.classList.remove("mr-error");
      result.replaceChildren();
      const name=role=>role.model+"（"+(role.provider || "默认服务商")+"）";
      const phases={first:"首轮",repair:"返修"};
      if (cfg.mode==="live") Object.assign(phases,{review_first:"首轮补丁重审",review_repair:"返修补丁重审"});
      const daily=cfg.repositories?.find(r=>r.name===repo.value)?.daily_usd;
      const cache=new Map();
      for (const [phase,title] of Object.entries(phases)) {
        const entry=document.createElement("div");
        entry.dataset.routePhase=phase;
        const estimate=routeEstimate(cfg,repo.value,source.value,level.value,phase,cache);
        const {plan,blocked,matched_route}=estimate;
        const review=phase.startsWith("review_");
        const limit=review && !blocked && reviewLimit(estimate.attempt_usd,cfg.daily_usd,daily);
        const headline=document.createElement("b");
        headline.textContent=title+(blocked || limit?"需":"预留")+" "+money(estimate.attempt_usd);
        const decision=document.createElement("div");
        decision.textContent=describeRoute(estimate,money);
        if (matched_route) decision.textContent+="（原规则需 "+money(estimate.matched_usd)+"）";
        if (blocked) decision.className="mr-error";
        const details=document.createElement("small");
        const repair=phase==="repair" && cfg.agents?.repair?.enabled;
        details.textContent=(review?"":(repair?"返修 Agent  "+name(plan.repairer):"主 Agent  "+name(plan.main))+" · ")+
          "审查  "+name(plan.reviewer);
        entry.append(headline,decision,details);
        if (limit) {
          const warning=document.createElement("div");
          warning.className="mr-error";
          warning.textContent=limit;
          entry.append(warning);
        }
        result.append(entry);
      }
      return "";
    }

    function focusError() {
      const invalid=list.querySelector("[aria-invalid]") || result;
      const parent=invalid.closest("details");
      if (parent) parent.open=true;
      if (invalid===result) result.tabIndex=-1;
      invalid.focus();
    }

    el("add").onclick=()=>{
      if (list.children.length>=32) return;
      const cfg=config(), node=card({repo:cfg.repositories?.[0]?.name,main:{model:""}},cfg,true);
      list.append(node);
      notify();
      by(node,"repo").focus();
    };
    list.onclick=event=>{
      const remove=event.target.closest('[data-route="remove"]');
      if (!remove) return;
      const node=remove.closest("details");
      const next=node.nextElementSibling || node.previousElementSibling;
      node.remove();
      notify();
      (next?.querySelector("summary") || el("add")).focus();
    };
    list.oninput=notify;
    repo.onchange=source.onchange=level.onchange=validate;
    el("export").onclick=()=>{
      if (validate()) {focusError();return;}
      const raw=JSON.stringify({schema,model_routes:getValue()},null,2);
      if (length(raw)>maxBytes) {note("导出内容超过 96 KiB。",true);return;}
      if (!confirm("导出当前路由草稿？文件含仓库名、模型 ID、服务商标识和单价，请妥善保管。")) return;
      const link=document.createElement("a");
      link.href=URL.createObjectURL(new Blob([raw],{type:"application/json"}));
      link.download="forgepilot-model-routes.json";
      link.click();
      setTimeout(()=>URL.revokeObjectURL(link.href),10000);
      note("已生成路由草稿文件。");
    };
    const fileInput=el("import");
    el("choose").onclick=()=>fileInput.click();
    fileInput.onchange=async()=>{
      const file=fileInput.files[0];
      fileInput.value="";
      if (!file) return;
      const current=++generation;
      try {
        reason(file.size<=maxBytes,"文件大小不能超过 96 KiB。");
        const data=await file.arrayBuffer();
        if (current!==generation || !root.isConnected || fileInput.matches(":disabled")) return;
        let raw;
        try {raw=new TextDecoder("utf-8",{fatal:true}).decode(data);}
        catch {throw new Error("请使用 UTF-8 编码的 JSON 文件。");}
        const rules=parse(raw,config());
        if (!confirm("用文件中的 "+rules.length+" 条规则替换当前路由草稿？请核对服务商是否有权接收对应仓库代码。保存设置后生效。")) return;
        setValue(rules);
        notify();
        note("已导入 "+rules.length+" 条规则，请核对后保存设置。");
      } catch(e) {
        if (current===generation) note(e.message,true);
      }
    };
    setValue(initial);
    validate();
    return {getValue,setValue,refresh:validate,validate,focusError};
  }
  window.ForgeRoutes={mount,parse,validateValue};
})();
