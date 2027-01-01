(() => {
  "use strict";
  const money = value => value > 0 && value < 1e-8 ? "< $0.00000001" : "$" +
    Number(value).toLocaleString("zh-CN",{minimumFractionDigits:2,maximumFractionDigits:8});
  const stageNames = {plan:"规划",code:"编写",review:"审查"};
  const phases = {first:"首次执行",repair:"返修",review_first:"首轮补丁重审",review_repair:"返修补丁重审"};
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
      <p id="wt-help">按仓库、来源和首轮复杂度试算执行顺序与费用。CI 和带反馈的返修始终按复杂任务计算。模板应用到全局 Agent 草稿，保存后才生效。</p>
      <div class="wt-grid">
        <label>工作流<select id="wt-template" disabled></select></label>
        <label>测试仓库<select id="wt-repo" disabled></select></label>
        <label>任务来源<select id="wt-source" disabled></select></label>
        <label>首轮复杂度<select id="wt-complexity" aria-describedby="wt-help" disabled></select></label>
      </div>
      <p id="wt-info"></p>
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
    }
    function controls() {
      const {repos,disabled}=read();
      const options=repos.map(r=>[r.name,r.name+(disabled.includes(r.name)?"（已停用）":"")]);
      const current=get("repo").value;
      const signature=JSON.stringify(options);
      if(get("repo").dataset.options!==signature) {
        get("repo").replaceChildren(...options.map(([v,label])=>new Option(label,v)));
        get("repo").dataset.options=signature;
        if (repos.some(r=>r.name===current)) get("repo").value=current;
      }
      get("repo").disabled=!options.length;
      get("preview").disabled=!options.length || pending;
      if (requestedRepo && repos.some(r=>r.name===requestedRepo)) {
        get("repo").value=requestedRepo;
        requestedRepo="";
        get("template").value="";
        describe();
        get("preview").focus();
      }
      if (!options.length) note("请先在部署配置中接入一个仓库。",true);
    }
    async function open(entering=true) {
      // A visit to the usage page may have shown a newer balance.
      if (entering && catalog && result?.budget_at) expire("返回工作流后，请重新试算以核对最新额度。");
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
    function request() {
      const {revision,values}=read();
      return {revision,values,template:get("template").value,repo:get("repo").value,source:get("source").value,
        complexity:get("complexity").value};
    }
    function refresh() {
      if (!catalog) return;
      if (key && key!==JSON.stringify(request())) reset("草稿已更改，请重新试算。");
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
      if (!catalog || pending) return;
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
        if (key!==JSON.stringify(request())) return reset("参数已更改，请重新试算。");
        result=res;
        const changes=res.changes || [], warnings=res.warnings || [];
        const list=get("changes");
        list.replaceChildren(...changes.map(c=>element("li",c)), ...warnings.map(w=>element("li",w,"wt-warn")));
        list.hidden=!list.children.length;
        get("details").hidden=!input.template;
        if (input.template) get("json").textContent=JSON.stringify(res.agents,null,2);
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
      if (!result?.changes?.length || key!==JSON.stringify(request())) return reset("请重新试算。");
      const id=version;
      confirm(()=>{
        if (!root.isConnected || id!==version || !result || key!==JSON.stringify(request())) return;
        const agents=result.agents;
        reset();
        setTeam(agents);
        get("template").value="";
        describe();
        note("模板已应用到草稿。可在 Agent 控制台调整，保存设置后生效。");
      });
    };
    get("preview").onclick=get("recalculate").onclick=preview;
    get("reload").onclick=open;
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
