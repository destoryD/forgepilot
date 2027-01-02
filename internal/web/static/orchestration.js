(() => {
  "use strict";
  // These controls are shared by the configuration wizard and settings editor.
  const field = (card, key) => card.querySelector(`[data-orch="${key}"]`);
  const checks = card => Array.from(card.querySelectorAll('[data-orch="depends"]'));
  const selectedDependencies = card => checks(card).filter(el => el.checked).map(el => el.value);
  const adviceChecks = card => Array.from(card.querySelectorAll('[data-orch="advice-source"]'));
  const selectedAdvice = card => adviceChecks(card).filter(el=>el.checked).map(el=>el.value);
  const validAdvice = list => Array.isArray(list) && list.length<=6 && new Set(list).size===list.length &&
    list.every(name=>typeof name==="string" && name && name.trim()===name);
  const sources = card => Array.from(card.querySelectorAll('[data-orch="source"]'));
  const coversSources = (parent,child) => !parent.sources ||
    !!child.sources && child.sources.every(id=>parent.sources.includes(id));
  const coversRepositories = (parent,child) => !parent.repositories ||
    !!child.repositories && child.repositories.every(name=>parent.repositories.includes(name));
  const repoScopes=new WeakMap();
  const validRepos=list=>Array.isArray(list) && list.length>0 && list.length<=256 &&
    list.every(name=>typeof name==="string" && /^[A-Za-z0-9][A-Za-z0-9-]*\/[A-Za-z0-9_.-]+$/.test(name) &&
      ![".",".."].includes(name.split("/")[1])) &&
    new Set(list.map(name=>name.toLowerCase())).size===list.length;
  const phases = {plan:"规划", review:"审查"};
  const conditions = ["", "first", "repair"];

  // The search results are a window onto the selection. Reading only
  // visible checks would lose earlier picks and widen imported scopes.
  function mountRepos(card,profile,source) {
    const mode=field(card,"repo-mode"), query=field(card,"repo-search");
    const list=field(card,"repo-list"), only=field(card,"repo-only");
    mode.value=profile.repositories===undefined ? "all":"selected";
    const initial=mode.value==="all" ? repoScopes.get(source)?.picked :
      validRepos(profile.repositories) ? profile.repositories : [];
    const state={picked:new Set(initial),limit:40};
    repoScopes.set(card,state);
    query.onkeydown=e=>{if(e.key==="Enter") e.preventDefault();};
    query.oninput=only.oninput=e=>{
      e.stopPropagation();
      state.limit=40;
      renderRepos(card,state);
    };
    field(card,"repo-more").onclick=()=>{
      const start=list.childElementCount;
      state.limit+=40;
      renderRepos(card,state);
      list.children[start]?.querySelector("input")?.focus();
    };
    list.oninput=e=>{
      const input=e.target;
      if(input.checked) state.picked.add(input.value);
      else state.picked.delete(input.value);
      if(!state.names.has(input.value) || only.checked) {
        state.dirty=true;
        if(document.activeElement===input) query.focus({preventScroll:true});
      }
    };
  }
  function renderRepos(card,state) {
    const {names,picked}=state;
    const query=field(card,"repo-search").value.trim().toLowerCase();
    const only=field(card,"repo-only").checked, list=field(card,"repo-list");
    const matches=name=>name.toLowerCase().includes(query);
    const visible=[...picked].filter(name=>!names.has(name) || matches(name));
    let more=false;
    if(!only) {
      let extra=0;
      for(const name of names) {
        if(picked.has(name) || !matches(name)) continue;
        // Keep an exact match visible even behind many similar names.
        if(query && name.toLowerCase()===query) visible.unshift(name);
        else if(++extra<=state.limit) visible.push(name);
        else {
          more=true;
          if(!query) break;
        }
      }
    }
    list.replaceChildren(...visible.map(name=>{
      const label=document.createElement("label"),input=document.createElement("input");
      label.className="orch-check";
      input.type="checkbox";
      input.dataset.orch="repo";
      input.value=name;
      input.checked=picked.has(name);
      input.disabled=!input.checked && picked.size>=256;
      const stale=!names.has(name);
      if(stale) label.classList.add("orch-warning");
      label.append(input,document.createTextNode(name+(stale?" · 已失效，取消勾选以移除":"")));
      return label;
    }));
    const note=field(card,"repo-note");
    note.textContent=!visible.length?"没有匹配的仓库。":"";
    note.hidden=!note.textContent;
    field(card,"repo-more").hidden=!more;
    state.dirty=false;
  }
  function refreshRepos(card,names,key) {
    const state=repoScopes.get(card), box=field(card,"repo-picker");
    const active=field(card,"repo-mode").value==="selected";
    const redraw=active && (box.hidden || state.key!==key || state.dirty);
    state.names=names;
    state.key=key;
    box.hidden=!active;
    if(!active) return;
    if(redraw) renderRepos(card,state);
    const count=state.picked.size;
    const summary=field(card,"repo-count"),text="已选 "+count+" 个，最多 256 个。仅在仓库和任务来源都匹配时运行。新增仓库不会自动加入。";
    if(summary.textContent!==text) summary.textContent=text;
    for(const input of box.querySelectorAll('[data-orch="repo"]')) {
      input.disabled=!input.checked && count>=256;
    }
  }

  function mount(card, profile, source) {
    const box = document.createElement("div");
    box.className = "orch-box";
    box.innerHTML = `
      <div class="ag-pair">
        <label>执行条件<select data-orch="when">
          <option value="">每次执行</option><option value="first">首次编码</option><option value="repair">收到反馈后返修</option>
        </select></label>
        <label class="orch-check"><input type="checkbox" data-orch="parallel">允许并行执行</label>
      </div>
      <details class="orch-sources">
        <summary>任务来源 · <span></span></summary>
        <p>可多选。未勾选时适用所有来源。任务来源和执行条件都匹配时才运行。</p>
        <div class="orch-source-list" role="group" aria-label="适用的任务来源"></div>
        <button type="button" class="ag-action" data-orch="all-sources">恢复所有来源</button>
      </details>
      <div class="orch-repos">
        <label>适用仓库<select data-orch="repo-mode">
          <option value="all">所有仓库（含新增仓库）</option>
          <option value="selected">指定仓库</option>
        </select></label>
        <div data-orch="repo-picker" hidden>
          <p data-orch="repo-count" role="status"></p>
          <div class="orch-repo-tools">
            <input type="search" data-orch="repo-search" aria-label="搜索适用仓库" placeholder="搜索仓库名称" autocomplete="off">
            <label class="orch-check"><input type="checkbox" data-orch="repo-only">仅看已选</label>
          </div>
          <div data-orch="repo-list" role="group" aria-label="指定仓库"></div>
          <button type="button" class="ag-action" data-orch="repo-more" hidden>显示更多仓库</button>
          <p data-orch="repo-note" role="status" hidden></p>
        </div>
      </div>
      <p class="orch-note"></p>
      <fieldset hidden><legend>等待以下角色完成</legend><div class="orch-options"></div></fieldset>
      <div class="orch-advice">
        <label>接收规划建议<select data-orch="advice-mode">
          <option value="all">全部已完成的规划批次</option>
          <option value="none">不接收</option>
          <option value="selected">指定角色</option>
        </select></label>
        <fieldset hidden>
          <legend>建议来源（可多选）</legend>
          <p class="orch-advice-rule"></p>
          <div class="orch-options"></div>
        </fieldset>
        <p>仅控制直接传入此角色的规划建议，不改变执行顺序。单独复测和重审时没有规划输入。</p>
      </div>`;
    card.querySelector(".ag-body .ag-pair").after(box);
    mountRepos(card,profile,source);
    const when = field(card,"when");
    if (profile.when && !conditions.includes(profile.when)) when.add(new Option("无效的执行条件", profile.when));
    when.value = profile.when || "";
    field(card,"parallel").checked = !!profile.parallel;
    const choices = box.querySelector(".orch-source-list");
    const labels = window.ForgeAgents.routeSources;
    const initial = profile.sources || [];
    // Preserve the order of imported lists, including explicit selections
    // of every known source. Only an omitted list means unrestricted.
    for (const id of new Set([...initial,...Object.keys(labels)])) {
      const label=document.createElement("label"), input=document.createElement("input");
      label.className="orch-check";
      input.type="checkbox";
      input.dataset.orch="source";
      input.value=id;
      input.checked=initial.includes(id);
      label.append(input,document.createTextNode(labels[id]));
      choices.append(label);
    }
    field(card,"all-sources").onclick=()=>{
      for (const el of sources(card)) el.checked=false;
      box.querySelector(".orch-sources summary").focus();
      choices.dispatchEvent(new Event("input",{bubbles:true}));
    };
    // Keep the original edges until every sibling card has been mounted.
    for (const dep of profile.depends_on || []) {
      const input = document.createElement("input");
      input.type = "checkbox";
      input.dataset.orch = "depends";
      input.value = dep;
      input.checked = true;
      box.querySelector(".orch-options").append(input);
    }
    const mode=field(card,"advice-mode"), list=profile.advice_from;
    if (list!==undefined && !validAdvice(list)) {
      mode.add(new Option("配置无效，请重新选择","invalid"));
      mode.value="invalid";
      return;
    }
    mode.value=list===undefined ? "all" : list.length ? "selected" : "none";
    // A copy or an appended recipe can carry paused choices in memory.
    // An ordinary import or reload always starts with the saved list alone.
    const held=source && mode.value===field(source,"advice-mode").value ? selectedAdvice(source) : [];
    for (const name of list?.length ? list : held) {
      const input=document.createElement("input");
      input.type="checkbox";
      input.dataset.orch="advice-source";
      input.value=name;
      input.checked=true;
      box.querySelector(".orch-advice .orch-options").append(input);
    }
  }

  function read(card, value) {
    const when = field(card,"when").value;
    if (when) value.when = when;
    const selected = sources(card).filter(el=>el.checked).map(el=>el.value);
    if (selected.length) value.sources=selected;
    // An unfinished selection stays invalid until resolved. Only an
    // explicit switch back to all repositories removes this field.
    if(field(card,"repo-mode").value!=="all") value.repositories=[...repoScopes.get(card).picked];
    if (field(card,"parallel").checked) {
      value.parallel = true;
      const deps = selectedDependencies(card);
      if (deps.length) value.depends_on = deps;
    }
    const mode=field(card,"advice-mode").value;
    if (mode==="none") value.advice_from=[];
    else if (mode==="selected") {
      // Keep an unfinished selection distinct from a deliberate opt-out.
      // Validation blocks this draft sentinel from being saved or exported.
      const names=selectedAdvice(card);
      value.advice_from=names.length ? names : null;
    }
    else if (mode!=="all") value.advice_from=null;
  }

  function validate(card, profile, problem) {
    const when = field(card,"when");
    when.removeAttribute("aria-invalid");
    if (!conditions.includes(when.value)) problem(when,"请选择有效的执行条件。");
    const scope=field(card,"repo-mode");
    scope.removeAttribute("aria-invalid");
    if(profile.repositories!==undefined) {
      if(!validRepos(profile.repositories)) problem(scope,"请指定 1–256 个不重复的有效仓库，或切换到所有仓库。");
      else if(profile.repositories.some(name=>!repoScopes.get(card).names.has(name)))
        problem(scope,"指定仓库已失效，请移除失效项或核对仓库名称和大小写。");
    }
    for (const el of checks(card)) {
      el.removeAttribute("aria-invalid");
      if (profile.parallel && el.dataset.problem) {
        // A stale edge remains removable. Once cleared, block re-selection
        // until a compatible parent is available again.
        el.disabled=!el.checked;
        if (el.checked) problem(el,el.dataset.problem);
      }
    }
    const mode=field(card,"advice-mode");
    mode.removeAttribute("aria-invalid");
    if (profile.advice_from===null) problem(mode,mode.value==="selected" ?
      "请至少选择一个建议来源，或将接收方式改为「不接收」。" : "请重新选择规划建议的接收方式。");
    for (const el of adviceChecks(card)) {
      el.removeAttribute("aria-invalid");
      if (mode.value==="selected" && el.dataset.problem) {
        el.disabled=!el.checked;
        if (el.checked) problem(el,el.dataset.problem);
      }
    }
  }

  function adviceInputs(card,item,plans,previous) {
    const box=card.querySelector(".orch-advice"), group=box.querySelector("fieldset");
    const area=group.querySelector(".orch-options");
    const selected=selectedAdvice(card);
    group.hidden=field(card,"advice-mode").value!=="selected";
    if (group.hidden) return;
    const review=item.stage==="review";
    box.querySelector(".orch-advice-rule").textContent=review ?
      "可选内置规划和任意分析角色，与审查阶段的等待条件相互独立。" :
      item.parallel ? "只能选择上方已勾选、需要等待的规划或分析角色。" :
      "可选内置规划和列表中排在当前角色之前的分析角色。";
    const candidates=new Map();
    for (const parent of plans) {
      const name=parent.name;
      if (!name || parent===item) continue;
      const reason=!review && !previous.includes(parent) ? "排在当前角色之后" :
        !review && item.parallel && !item.depends_on?.includes(name) ? "未设为等待角色" :
        item.enabled && !parent.enabled ? "角色未启用" :
        parent.when && parent.when!==item.when ? "执行条件不匹配" :
        !coversSources(parent,item) ? "任务来源不匹配" :
        !coversRepositories(parent,item) ? "仓库不匹配" : "";
      candidates.set(name,reason);
    }
    for (const name of selected) {
      if (!candidates.has(name)) candidates.set(name,"角色已改名、移除或阶段不符");
    }
    const signature=JSON.stringify([...candidates]);
    if (area.dataset.signature===signature) return;
    area.dataset.signature=signature;
    area.replaceChildren();
    // Preserve imported order even when the recipient precedes its sources.
    for (const name of new Set([...selected,...candidates.keys()])) {
      const reason=candidates.get(name);
      const label=document.createElement("label"), input=document.createElement("input");
      label.className="orch-check";
      input.type="checkbox";
      input.dataset.orch="advice-source";
      input.value=name;
      input.checked=selected.includes(name);
      if (reason) {
        input.dataset.problem="建议来源「"+name+"」不可用（"+reason+"），请取消勾选或调整角色配置。";
        label.classList.add("orch-warning");
        input.disabled=!input.checked;
      }
      label.append(input,document.createTextNode(name+(reason ? " · "+reason : "")));
      area.append(label);
    }
  }

  function dependencyInputs(card, item, previous) {
    const box = card.querySelector(".orch-box"), area = box.querySelector(".orch-options");
    const summary=box.querySelector(".orch-sources summary span");
    const labels=item.sources?.map(id=>window.ForgeAgents.routeSources[id]);
    summary.textContent=labels ? labels.join("、") : "所有来源";
    field(card,"all-sources").disabled=!labels;
    const selected = item.depends_on || [];
    const candidates = new Map(previous.filter(v => v.stage === item.stage && v.name).map(v => [v.name,v]));
    for (const name of selected) if (!candidates.has(name)) candidates.set(name,null);
    const signature = JSON.stringify([item.parallel,item.enabled,item.when,item.stage,item.sources,item.repositories,
      [...candidates].map(([name,v]) => [name,v?.enabled,v?.when,v?.sources,v?.repositories,!!v])]);
    box.querySelector("fieldset").hidden = !item.parallel || candidates.size === 0;
    const held = item.parallel ? 0 : checks(card).filter(el => el.checked).length;
    box.querySelector(".orch-note").textContent = item.parallel ?
      (selected.length ? "依赖完成后进入下一批次。改名或调整顺序时，请核对前置角色。" : "无需等待前置角色，进入本阶段首批。实际并发受服务商、模型和角色名额限制。") :
      "等待同阶段前面的所有适用角色完成，再按列表顺序执行。" +
      (held ? `草稿暂留 ${held} 项并行依赖，切回并行可恢复。以串行模式保存后不再保留。` : "");
    if (area.dataset.signature === signature) return;
    area.dataset.signature = signature;
    // Keep this card's checks until the draft is replaced. read() omits
    // them in serial mode. The next parallel render rechecks every edge.
    if (!item.parallel) return;
    area.replaceChildren();
    for (const [name, node] of candidates) {
      const incompatibleSource = node && !coversSources(node,item);
      const incompatibleRepo = node && !coversRepositories(node,item);
      const issue = !node ? "请取消已删除、改名、移到后面或跨阶段的依赖。" :
        item.enabled && !node.enabled ? "请先启用前置角色，或取消此依赖。" :
        node.when && node.when !== item.when ? "前置角色的条件须覆盖当前角色的执行条件。" :
        incompatibleSource ? "前置角色的任务来源须覆盖当前角色的所有来源。" :
        incompatibleRepo ? "前置角色须覆盖当前角色的所有适用仓库。" : "";
      const label = document.createElement("label"), input = document.createElement("input");
      input.type = "checkbox";
      input.dataset.orch = "depends";
      input.value = name;
      input.checked = selected.includes(name);
      label.className = "orch-check";
      if (issue) {
        input.dataset.problem = issue;
        label.title = issue;
        label.classList.add("orch-warning");
        // Stale edges can be removed but never applied without validation.
        input.disabled = !input.checked;
      }
      label.append(input, document.createTextNode(name + (issue ? " · 不可用" : "")));
      if (incompatibleSource) label.append("（来源不匹配）");
      if (incompatibleRepo) label.append("（仓库不匹配）");
      area.append(label);
    }
  }

  // Use the card index as the editing target. Names are still editable,
  // including transient duplicates and empty values in an unfinished draft.
  function groups(agents, stage, when, source, repo, recheck=false) {
    const roles = [];
    if (stage === "review" || agents.planner?.enabled) {
      roles.push({name:phases[stage],role:stage==="plan" ? "planner" : "reviewer"});
    }
    for (const [index,s] of (agents.specialists || []).entries()) {
      if (s.enabled && s.stage===stage && (!s.when || s.when===when) && (!s.sources || s.sources.includes(source)) &&
          (!s.repositories || s.repositories.includes(repo))) {
        roles.push({name:s.name,role:"specialist",index,parallel:s.parallel,depends_on:s.depends_on,
          advice:recheck ? undefined : s.advice_from});
      }
    }
    const levels = new Map(), waves = [];
    for (const item of roles) {
      let rank = waves.length;
      if (item.parallel) {
        rank = 0;
        for (const name of item.depends_on || []) {
          if (!levels.has(name)) return {invalid:item};
          rank = Math.max(rank, levels.get(name) + 1);
        }
      }
      (waves[rank] ??= []).push(item);
      levels.set(item.name,rank);
    }
    return {waves};
  }

  function node(item,label) {
    const button = document.createElement("button");
    const name = item.name || "未命名";
    button.type = "button";
    button.className = "orch-node";
    button.dataset.routeRole = item.role;
    const order = item.index===undefined ? "" : "第 "+(item.index+1)+" 个子 Agent ";
    if (item.index!==undefined) button.dataset.roleIndex = item.index;
    button.textContent = name;
    if (item.advice!==undefined) {
      const hint=document.createElement("small");
      hint.textContent=item.advice===null ? "待选建议来源" :
        item.advice.length ? item.advice.length+" 个建议来源" : "不接收规划建议";
      button.title=item.advice?.length ? "建议来源 · "+item.advice.join("、") : hint.textContent;
      button.append(hint);
    }
    button.setAttribute("aria-label",label+" · 编辑"+order+name+(button.title ? " · "+button.title : ""));
    return button;
  }

  function waveGroup(wave,label) {
    if (wave.length===1) return node(wave[0],label);
    const group = document.createElement("div");
    group.className = "orch-parallel";
    group.setAttribute("role","group");
    group.setAttribute("aria-label","同批执行");
    for (const [i,item] of wave.entries()) {
      if (i) group.append(" + ");
      group.append(node(item,label));
    }
    return group;
  }

  function drawRoute(root,team) {
    const route = root.querySelector(".ag-route");
    const source = root.querySelector("[data-route-source]").value;
    const repo=root.querySelector("[data-route-repo]").value;
    const recheck = root.querySelector('[data-route-view="review"]').getAttribute("aria-pressed")==="true";
    const items = team.specialists || [];
    // Avoid replacing focused controls when unrelated fields are refreshed.
    const signature = JSON.stringify([source,repo,recheck,team.planner?.enabled,team.repair?.enabled,
      items.map(s=>[s.enabled,s.name,s.stage,s.when,s.parallel,s.depends_on,s.sources,s.repositories,{advice:s.advice_from}])]);
    if (route.dataset.signature===signature) return;
    route.dataset.signature=signature;
    route.replaceChildren();
    let parallel=false;
    for (const when of ["first","repair"]) {
      const row = document.createElement("div"), title = document.createElement("span");
      const label = (when==="first" ? "首次" : "返修")+(recheck ? "补丁" : "");
      row.className = "orch-route";
      row.dataset.routePhase = when;
      title.textContent = label;
      row.append(title);
      const plans = recheck ? {waves:[]} : groups(team,"plan",when,source,repo);
      const reviews = groups(team,"review",when,source,repo,recheck);
      const problem = plans.invalid || reviews.invalid;
      if (problem) {
        const warning = document.createElement("div");
        warning.className = "orch-fix";
        warning.append("请检查执行条件与依赖 ",node(problem,label));
        row.append(warning);
      } else {
        const writer = when==="repair" && team.repair?.enabled ?
          {role:"repair",name:"返修编码"} : {role:"main",name:"主编码"};
        const test = document.createElement("span");
        test.className="orch-test";
        test.textContent=recheck ? "复测" : "测试";
        const parts = [...plans.waves,...(recheck ? [] : [[writer]]),test,...reviews.waves];
        for (const [i,part] of parts.entries()) {
          const step=document.createElement("div");
          step.className="orch-step";
          if (i) step.append(" → ");
          if (part!==test && part.length>1) parallel=true;
          step.append(part===test ? test : waveGroup(part,label));
          row.append(step);
        }
      }
      route.append(row);
    }
    root.querySelector(".orch-guide").textContent = "当前预览"+(repo?" "+repo+" · ":"")+"「"+window.ForgeAgents.routeSources[source]+"」。选择角色可编辑。"+
      (parallel ? "同组角色可并行，实际并发受服务商、模型和角色名额限制。" : "")+
      (recheck ? "先核对原补丁的基准，再复测并按原轮次审查。单次重审没有规划输入，发布前须人工批准。" : "");
  }

  function refresh(root, team, repositories, previewRepo) {
    const names=new Set((repositories || []).map(r=>r.name).filter(Boolean));
    const key=JSON.stringify([...names]),select=root.querySelector("[data-route-repo]");
    if(select.dataset.options!==key) {
      select.dataset.options=key;
      select.replaceChildren(...Array.from(names,name=>new Option(name,name)));
      if(names.has(previewRepo)) select.value=previewRepo;
      select.disabled=!names.size;
    }
    const cards = root.querySelectorAll('[data-role="specialist"]');
    const previous = [{name:phases.plan,stage:"plan",enabled:team.planner?.enabled},{name:phases.review,stage:"review",enabled:true}];
    const items = team.specialists || [];
    const plans=[previous[0],...items.filter(s=>s.stage==="plan")];
    for (const [i,item] of items.entries()) {
      refreshRepos(cards[i],names,key);
      dependencyInputs(cards[i],item,previous);
      adviceInputs(cards[i],item,plans,previous);
      previous.push(item);
    }
    drawRoute(root,team);
  }

  function chooseView(root,button,team) {
    for (const choice of root.querySelectorAll("[data-route-view]")) {
      choice.setAttribute("aria-pressed",String(choice===button));
    }
    drawRoute(root,team);
  }

  window.ForgeOrchestration = {mount, read, selectedDependencies, validate, refresh, chooseView, drawRoute,
    coversSources, coversRepositories, validAdvice, validRepos};
})();
