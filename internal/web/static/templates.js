(() => {
  "use strict";
  const money = value => value > 0 && value < 1e-8 ? "< $0.00000001" : "$" +
    Number(value).toLocaleString("zh-CN",{minimumFractionDigits:2,maximumFractionDigits:8});
  const stageNames = {plan:"规划",code:"编写",review:"审查"};
  const phases = {first:"首次执行",repair:"返修",review_first:"首轮补丁重审",review_repair:"返修补丁重审"};
  // Go omits zero defaults for prices, limits and retry counts. Zero is
  // significant for sampling, and an empty advice list is an explicit opt-out.
  function sameProfile(draft,returned) {
    if (draft===returned) return true;
    if (!draft || !returned || typeof draft!=="object" || typeof returned!=="object" ||
        Array.isArray(draft)!==Array.isArray(returned)) return false;
    for (const key of new Set([...Object.keys(draft),...Object.keys(returned)])) {
      if (draft[key]===0 && returned[key]===undefined && key!=="temperature" && key!=="top_p") continue;
      if (!sameProfile(draft[key],returned[key])) return false;
    }
    return true;
  }
  const limitsRepo=scope=>scope==="repo" || scope==="repo_source";
  const limitsSource=scope=>scope==="source" || scope==="repo_source";
  // Older servers can ignore a scope or echo it without applying the
  // filters. Check both axes, including absence of each unrestricted one.
  function previewTeam(input,res,draft) {
    if(!res?.agents || !draft || !Array.isArray(res.changes) ||
        ["revision","template","template_scope","repo","source"].some(k=>res[k]!==input[k])) return;
    const previous=draft.specialists || [],roles=res.agents.specialists || [];
    if(!Array.isArray(roles) || roles.length<previous.length || roles.length>6) return;
    // A recipe never reorders or changes the scope of existing roles.
    for(const [i,prior] of previous.entries()) {
      const row=roles[i];
      if(!row || row.name!==prior.name || row.stage!==prior.stage ||
          !sameProfile(prior.repositories,row.repositories) || !sameProfile(prior.sources,row.sources)) return;
    }
    if(!input.template) return roles.length===previous.length ? res.agents : undefined;
    const scope=input.template_scope;
    const repos=limitsRepo(scope)?[input.repo]:undefined;
    const sources=limitsSource(scope)?[input.source]:undefined;
    const selected=new Set();
    const stages=input.template==="release" ? ["review"] : ["plan","review"];
    for (const stage of stages) {
      const mark="[ForgePilot/"+input.template+"/"+stage+"]";
      const matches=roles.filter(r=>typeof r?.prompt==="string" && r.prompt.includes(mark));
      const role=matches[0];
      if (matches.length!==1 || role.stage!==stage || role.enabled!==true || role.when!==undefined ||
          !sameProfile(repos,role.repositories) || !sameProfile(sources,role.sources)) return;
      selected.add(role);
    }
    if(roles.slice(previous.length).some(r=>!selected.has(r))) return;
    if(!scope) return res.agents;
    // A scoped recipe can only append or re-enable marked roles. Keep
    // draft values verbatim, even when a zero is omitted on the wire.
    const team={main:{},reviewer:{},planner:{enabled:false},repair:{enabled:false},...draft};
    team.specialists=roles.map((r,i)=>i>=previous.length ? r :
      selected.has(r) ? {...previous[i],enabled:true} : previous[i]);
    if (sameProfile(team,res.agents)) return team;
  }
  function element(tag, text, cls) {
    const el = document.createElement(tag);
    el.textContent = text;
    if (cls) el.className = cls;
    return el;
  }
  function diagram(root, data, phase, approval) {
    const flow=data[phase], demo=data.mode==="demo", review=phase.startsWith("review_");
    const timeline=element("ol","","wt-flow");
    function step(title,info) {
      const row=element("li","");
      const order=String(timeline.children.length+1).padStart(2,"0");
      const body=element("div","");
      body.append(element("strong",title));
      if (info) body.append(element("small",info));
      row.append(element("span",order,"wt-order"),body);
      timeline.append(row);
      return body;
    }
    const test=()=>step(review?"核对基准并复测":"补丁校验与测试",demo ? "演示环境仅解析样例并检查类型" :
      "隔离测试 · 最长 "+data.test.timeout_seconds+" 秒，失败会阻止发布");
    if (review) test();
    let hasPlans=false;
    for (const wave of flow.waves || []) {
      const label=stageNames[wave.stage] || wave.stage;
      const batch=wave.stage==="code"?"":" · 第 "+wave.wave+" 组";
      const body=step(label+batch+(wave.roles.length>1?" · 可并行，受可用名额限制":""));
      for (const role of wave.roles) {
        const node=element("div","","wt-role");
        node.append(element("span",role.name),element("code",role.provider+" / "+role.model),
          element("span",money(role.reserved_usd),"wt-cost"));
        if (role.timeout_seconds>0) {
          node.append(element("small",`主调用 ${role.timeout_seconds} 秒 · ${window.ForgeAgents.retrySchedule(role)}`,"wt-retry"));
        }
        if (hasPlans && Array.isArray(role.advice_from)) {
          const names=role.advice_from;
          node.append(element("small",names.length ? "规划建议来自 "+names.join("、") : "不接收规划建议","wt-advice"));
        }
        if (role.fallback) {
          const b=role.fallback;
          const timeout=b.timeout_seconds>0 ? ` · ${b.timeout_seconds} 秒` : "";
          node.append(element("small","含备用 "+b.provider+" / "+b.model+timeout+" · "+money(b.reserved_usd)));
        }
        body.append(node);
      }
      if (wave.stage==="plan") hasPlans=true;
      if (wave.stage==="code") test();
    }
    if (approval) step("人工审批","批准后复用已验证的补丁");
    step(demo?"模拟草稿 PR":"创建或更新草稿 PR",demo?"不会写入 GitHub":"由维护者在 GitHub 决定合并");
    root.replaceChildren(timeline);
    if (flow.waves?.some(wave=>wave.roles.some(r=>r.rate_limit_retries>0))) {
      root.append(element("p","限流重试与等待共用主调用超时，服务商要求更久时遵循 Retry-After。备用模型另计超时，所有阶段受任务总时限约束。"));
    }
  }
  function mount(root, {read, confirm, setTeam}) {
    root.innerHTML=`
      <div class="wt-heading"><h4>工作流模板与试算</h4><span>仅预览 · 不调用模型</span></div>
      <p id="wt-help">按仓库、来源和首轮复杂度试算执行顺序与费用。CI 和带反馈的返修始终按复杂任务计算。模板应用到草稿后，保存设置才生效。</p>
      <div class="wt-grid">
        <label>工作流<select id="wt-template" disabled></select></label>
        <label>测试仓库<select id="wt-repo" disabled></select></label>
        <label>任务来源<select id="wt-source" disabled></select></label>
        <label>首轮复杂度<select id="wt-complexity" aria-describedby="wt-help" disabled></select></label>
      </div>
      <p id="wt-info"></p>
      <div id="wt-scope" role="group" aria-label="模板应用范围" hidden>
        <label><input type="checkbox" id="wt-repo-only" aria-describedby="wt-scope-note" disabled>
          <span>仅应用于所选仓库</span></label>
        <label><input type="checkbox" id="wt-source-only" aria-describedby="wt-scope-note" disabled>
          <span>仅应用于所选任务来源</span></label>
        <small id="wt-scope-note" aria-live="polite"></small>
      </div>
      <div class="wt-actions">
        <button type="button" class="btn" id="wt-preview" disabled>试算工作流</button>
        <button type="button" class="btn" id="wt-reload" hidden>重新读取</button>
        <button type="button" class="btn primary" id="wt-apply" hidden>应用到草稿</button>
      </div>
      <p id="wt-status" role="status"></p>
      <div id="wt-result" hidden>
        <div id="wt-snapshot" hidden>
          <div>额度试算于 <time id="wt-budget-at"></time><p id="wt-freshness" role="status"></p></div>
          <button type="button" class="btn" id="wt-recalculate">重新试算</button>
        </div>
        <p id="wt-policy" hidden></p>
        <ul id="wt-changes"></ul>
        <div class="wt-heading"><h4 id="wt-match" role="status"></h4><span id="wt-cap"></span></div>
        <div class="wt-mode" role="group" aria-label="执行轮次">
          <button id="wt-first" type="button"></button><button id="wt-repair" type="button"></button>
          <button id="wt-review-first" type="button" hidden></button><button id="wt-review-repair" type="button" hidden></button>
        </div>
        <p id="wt-daily-budget" class="wt-warn" role="status" hidden></p>
        <p id="wt-role-budget" class="wt-warn" role="status" hidden></p>
        <p id="wt-review-help" hidden></p>
        <div id="wt-graph"></div>
        <details id="wt-details"><summary>核对模板产生的 Agent 配置</summary><pre id="wt-json"></pre></details>
      </div>`;
    const get=key=>root.querySelector("#wt-"+key);
    const phaseButton=key=>get(key.replace("_","-"));
    let catalog, loading=false, version=0, result, key, pending=false, requestedRepo="";
    let selected="first", expired=false, expiryTimer;
    function note(msg, warn=false) {
      const el=get("status");
      el.textContent=msg;
      el.hidden=!msg;
      el.classList.toggle("wt-warn",warn);
    }
    function reset(msg="") {
      version++;
      pending=false;
      result=key=undefined;
      selected="first";
      expired=false;
      clearTimeout(expiryTimer);
      get("snapshot").hidden=true;
      get("daily-budget").hidden=true;
      get("daily-budget").textContent="";
      get("result").hidden=get("apply").hidden=true;
      get("preview").disabled=!catalog || !get("repo").value;
      get("graph").replaceChildren();
      get("changes").replaceChildren();
      get("policy").textContent="";
      get("role-budget").textContent="";
      get("role-budget").hidden=true;
      get("json").textContent="";
      get("details").open=false;
      note(msg);
    }
    function describe() {
      const recipe=catalog?.templates.find(t=>t.id===get("template").value);
      get("info").textContent=recipe?.description || "仅验证当前设置及尚未保存的编辑，不增加角色。";
      get("scope").hidden=!recipe;
      for(const only of [get("repo-only"),get("source-only")]) {
        only.disabled=!recipe;
        if(!recipe) only.checked=false;
      }
      const input=selection();
      get("scope-note").textContent=!recipe ? "" : input.template_scope ? scopeNote(input) :
        "默认调整固定角色，并为所有仓库的所有任务来源新增或启用模板子角色。";
    }
    function selection() {
      const template=get("template").value;
      const repo=get("repo").value,source=get("source").value;
      const byRepo=get("repo-only").checked,bySource=get("source-only").checked;
      const scope=byRepo ? (bySource?"repo_source":"repo") : (bySource?"source":"");
      return {template,repo,source,...(template && scope?{template_scope:scope}:{})};
    }
    function scopeNote({template,template_scope:scope,repo,source}) {
      if(limitsRepo(scope) && !repo) return "请重新选择要应用模板的仓库。";
      const labels=window.ForgeAgents.routeSources;
      const label=limitsSource(scope) ? "「"+(Object.hasOwn(labels,source)?labels[source]:"所选来源")+"」任务" : "所有任务来源";
      const where=limitsRepo(scope) ? "仓库「"+repo+"」" : "所有仓库";
      const roles=template==="release" ? "复核" : "分析和复核";
      return "仅为"+where+"的"+label+"新增或启用"+roles+"子角色，不改动固定角色。";
    }
    function controls() {
      const {repos,disabled}=read();
      const options=repos.map(r=>[r.name,r.name+(disabled.includes(r.name)?"（已停用）":"")]);
      const select=get("repo"),current=requestedRepo || select.value,focus=!!requestedRepo;
      const signature=JSON.stringify(options);
      if(select.dataset.options!==signature || requestedRepo) {
        // Do not silently move a restricted template to the first
        // remaining repository after a rename or a deployment change.
        const lost=current ? !repos.some(r=>r.name===current) : select.selectedOptions[0]?.disabled;
        select.replaceChildren(...options.map(([v,label])=>new Option(label,v)));
        select.dataset.options=signature;
        if(lost) {
          const missing=new Option("原仓库不可用，请重新选择","");
          missing.disabled=true;
          select.prepend(missing);
          select.value="";
          reset("原仓库不可用，请重新选择。");
        } else if(current) select.value=current;
        if(requestedRepo) get("template").value="";
        requestedRepo="";
        describe();
      }
      select.disabled=!options.length;
      get("preview").disabled=pending || !select.value;
      if(focus) (select.value?get("preview"):select).focus();
      if (!options.length) note("请先在部署配置中接入一个仓库。",true);
    }
    async function open(entering=true) {
      if (entering && catalog) {
        // Returning may restore form controls without a change event.
        describe();
        refresh();
        if (result?.budget_at) expire("返回工作流后，请重新试算以核对最新额度。");
      }
      if (catalog || loading) return;
      loading=true;
      get("reload").hidden=true;
      note("正在读取模板…");
      try {
        const response=await window.pilotAPI("/api/workflows/templates");
        if (!root.isConnected) return;
        catalog=response;
        get("template").replaceChildren(new Option("当前草稿",""), ...catalog.templates.map(t=>new Option(t.name,t.id)));
        get("source").replaceChildren(...catalog.sources.map(s=>new Option(window.ForgeAgents.routeSources[s] || s,s)));
        get("source").value="manual";
        window.ForgeAgents.previewComplexity(get("complexity"),get("source").value);
        get("template").disabled=get("source").disabled=false;
        note("");
        describe();
        controls();
      } catch (err) {
        if (!root.isConnected) return;
        catalog=undefined;
        get("reload").hidden=false;
        note(err.message,true);
      } finally {loading=false;}
    }
    function request({revision,values}=read()) {
      return {revision,values,...selection(),complexity:get("complexity").value};
    }
    function currentRequest() {
      const draft=read(),input=request(draft);
      return !draft.error && draft.repos.some(r=>r.name===input.repo) && key===JSON.stringify(input);
    }
    function refresh() {
      if (!catalog) return;
      if (key && !currentRequest()) reset("草稿已更改，请重新试算。");
      controls();
    }
    function expire(message) {
      if (expired || !result || !root.isConnected) return;
      clearTimeout(expiryTimer);
      expired=true;
      get("freshness").textContent=message;
      get("freshness").classList.add("wt-warn");
      phase(selected);
    }
    function shiftedDay() {
      return /^\d{4}-\d{2}-\d{2}$/.test(result?.budget_day) &&
        typeof result.budget_at==="string" && result.budget_day>result.budget_at.slice(0,10);
    }
    function budgetTime() {
      const raw=result.budget_at;
      if (result.mode!=="live" || typeof raw!=="string" || raw.length>30 ||
        !/^\d{4}-\d{2}-\d{2}T\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(raw) || !Number.isFinite(Date.parse(raw))) return;
      const time=get("budget-at"), note=get("freshness");
      time.dateTime=raw;
      time.textContent=raw.slice(0,19).replace("T"," ")+" UTC";
      const shifted=shiftedDay();
      note.textContent=shifted ? "当前沿用 "+result.budget_day+" 的额度，请核对服务器时间。" :
        "用量和预留随任务变化，请按需重新试算。";
      note.classList.toggle("wt-warn",shifted);
      get("snapshot").hidden=false;
      const end=Date.parse(raw.slice(0,10)+"T00:00:00Z")+86400000;
      function check() {
        const left=end-Date.now();
        if (left<=0) expire("已跨过 UTC 零点，请重新试算今日额度。");
        else expiryTimer=setTimeout(check,Math.min(left,86400000));
      }
      check();
    }
    function current(item) {
      return !expired && result.mode==="live" && !item.blocked && !item.blocked_reason;
    }
    function dailyScope(item) {
      if (!current(item)) return "";
      return item.budget_gate==="repo_budget" ? "仓库" : item.budget_gate==="budget" ? "全局" : "";
    }
    function limitedRole(item) {
      if (!current(item) || typeof item.role_budget_slot!=="string") return "";
      const slot=item.role_budget_slot, label=window.ForgeAllowance.label(slot);
      if (!label || !slot.startsWith("specialist:")) return label;
      const name=result.agents?.specialists?.[Number(slot.slice(-1))-1]?.name;
      return name ? name+"（"+label+"）" : label;
    }
    function phase(key) {
      if (!result?.[key]) return;
      selected=key;
      const choice=result[key];
      get("match").textContent=window.ForgeAgents.describeRoute({route:result.route,...choice},money);
      const blocked=!!(choice.blocked || choice.blocked_reason);
      get("match").classList.toggle("wt-warn",blocked);
      get("cap").classList.toggle("wt-warn",blocked);
      get("cap").textContent=choice.blocked_reason || (choice.blocked?"以下为默认角色试算，当前不能执行":"预留金额含备用模型");
      const scope=dailyScope(choice), daily=get("daily-budget");
      daily.hidden=!scope;
      const period=shiftedDay() ? "本记账日" : "今日";
      daily.textContent=scope ? scope+period+"额度暂不足，扣除已结算费用和在途预留后，无法预留本轮费用。"+
        (scope==="仓库"?"仓库未单设每日上限时继承全局额度。":"") : "";
      const role=limitedRole(choice), budget=get("role-budget");
      budget.hidden=!role;
      budget.textContent=role ?
        `「${role}」${period}额度暂不足，无法预留本轮费用。试算已计入 UTC 记账日支出和在途预留，额度恢复后仍须满足其他派发条件。`+
        (choice.role_budget_slot.startsWith("specialist:")?"自定义角色按列表位置记账，调序不会重置用量。":"") : "";
      for (const [k,title] of Object.entries(phases)) {
        const button=phaseButton(k), item=result[k];
        button.hidden=!item || (k.startsWith("review_") && result.mode!=="live");
        button.setAttribute("aria-pressed",String(k===key));
        if (!button.hidden) {
          const over=item.blocked || item.blocked_reason;
          button.replaceChildren(title,element("span",money(item.reserved_usd),"wt-stage-price"));
          const scope=dailyScope(item), role=limitedRole(item);
          const warning=over?"超出上限":scope && role?scope+"及角色受限":
            scope?scope+"额度不足":role?"角色额度不足":"";
          if (warning) button.append(element("span",warning,"wt-warn"));
        }
      }
      // A one-off re-review always returns the patch for a human decision.
      // Leave the repository defaults intact when switching back to a full run.
      const review=key.startsWith("review_");
      const approval=review || result.require_approval || result.policy?.require_approval;
      const hint=get("review-help");
      hint.hidden=result.mode!=="live" || !(result.review_first || result.review_repair);
      hint.textContent=review ?
        "单次重审跳过规划和编码，不传入规划建议，按原轮次选择审查组。人工确认后才单独计费，通过后仍需人工批准发布。" :
        (approval ? "常规执行和单次重审均需人工批准发布。" :
          "常规执行默认自动发布草稿。若新 PR 额度用尽或补丁重叠，仍需人工审批。");
      const policy=get("policy");
      policy.hidden=!result.policy;
      policy.textContent=result.policy ? (review?"单次重审 · ":"仓库策略 · ")+
        window.ForgeRepoPolicies.describe({...result.policy,require_approval:approval}) : "";
      diagram(get("graph"),result,key,approval);
    }
    async function preview() {
      if (!catalog || pending || !get("repo").value) return;
      const requestedPhase=selected;
      reset();
      const {error}=read();
      if (error) return note("请先修正设置中的错误。"+error,true);
      const input=request(),id=version;
      key=JSON.stringify(input);
      get("preview").disabled=pending=true;
      note("正在核对配置和预算…");
      try {
        const res=await window.pilotAPI("/api/workflows/preview",input);
        if (!root.isConnected || version!==id) return;
        if (!currentRequest()) return reset("参数已更改，请重新试算。");
        const agents=previewTeam(input,res,read().agents);
        if(!agents) throw new Error("试算结果与草稿、模板或所选仓库和任务来源不符，请确认服务端版本后重新试算。");
        result={...res,agents};
        const changes=res.changes, warnings=res.warnings || [];
        const list=get("changes");
        list.replaceChildren();
        if(limitsRepo(input.template_scope)) list.append(element("li",scopeNote(input)));
        list.append(...changes.map(c=>element("li",c)), ...warnings.map(w=>element("li",w,"wt-warn")));
        list.hidden=!list.children.length;
        get("details").hidden=!input.template;
        if (input.template) get("json").textContent=JSON.stringify(result.agents,null,2);
        phase(res[requestedPhase]?requestedPhase:"first");
        budgetTime();
        get("result").hidden=false;
        get("apply").hidden=!input.template || !changes.length;
        note(input.template && !changes.length ? "当前草稿已包含此模板。" : "");
      } catch (err) {
        if (root.isConnected && version===id) {reset(); note(err.message,true);}
      } finally {
        if (root.isConnected && version===id) {pending=false;controls();}
      }
    }
    get("apply").onclick=()=>{
      if (!result?.changes?.length || !currentRequest()) return reset("请重新试算。");
      const id=version;
      const scope=result.template_scope;
      const previewOnly=scope==="source"?"测试仓库和":scope==="repo"?"任务来源和":"";
      // The shared settings confirmation accepts HTML. Escape all labels.
      const message=scope ? element("span",scopeNote(result)+previewOnly+
        "复杂度仅用于试算。保存后对新领取的任务生效，可能增加模型费用。").innerHTML : undefined;
      confirm(()=>{
        if (!root.isConnected || id!==version || !result || !currentRequest()) return;
        const agents=result.agents;
        reset();
        setTeam(agents);
        get("template").value="";
        describe();
        note("模板已应用到草稿。可在 Agent 控制台调整，保存设置后生效。");
      },message);
    };
    get("preview").onclick=get("recalculate").onclick=preview;
    get("reload").onclick=open;
    get("source-only").onchange=get("repo-only").onchange=()=>{reset();describe();};
    for (const k of Object.keys(phases)) phaseButton(k).onclick=()=>phase(k);
    for(const name of ["template","repo","source","complexity"]) get(name).onchange=()=>{
      window.ForgeAgents.previewComplexity(get("complexity"),get("source").value);
      reset();
      describe();
    };
    function forRepo(repo) {
      reset();
      requestedRepo=repo;
      if (catalog) controls();
      else open();
    }
    return {open,refresh,forRepo,dispose:()=>clearTimeout(expiryTimer)};
  }
  window.ForgeTemplates={mount};
})();
