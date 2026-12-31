(() => {
  "use strict";
  // These controls are shared by the configuration wizard and settings editor.
  const field = (card, key) => card.querySelector(`[data-orch="${key}"]`);
  const checks = card => Array.from(card.querySelectorAll('[data-orch="depends"]'));
  const selectedDependencies = card => checks(card).filter(el => el.checked).map(el => el.value);
  const phases = {plan:"规划", review:"审查"};
  const conditions = ["", "first", "repair"];

  function mount(card, profile) {
    const box = document.createElement("div");
    box.className = "orch-box";
    box.innerHTML = `
      <div class="ag-pair">
        <label>执行条件<select data-orch="when">
          <option value="">每次执行</option><option value="first">首次编码</option><option value="repair">收到反馈后返修</option>
        </select></label>
        <label class="orch-check"><input type="checkbox" data-orch="parallel">允许并行执行</label>
      </div>
      <p class="orch-note"></p>
      <fieldset hidden><legend>等待以下角色完成</legend><div class="orch-options"></div></fieldset>`;
    card.querySelector(".ag-body .ag-pair").after(box);
    const when = field(card,"when");
    if (profile.when && !conditions.includes(profile.when)) when.add(new Option("无效的执行条件", profile.when));
    when.value = profile.when || "";
    field(card,"parallel").checked = !!profile.parallel;
    // Keep the original edges until every sibling card has been mounted.
    for (const dep of profile.depends_on || []) {
      const input = document.createElement("input");
      input.type = "checkbox";
      input.dataset.orch = "depends";
      input.value = dep;
      input.checked = true;
      box.querySelector(".orch-options").append(input);
    }
  }

  function read(card, value) {
    const when = field(card,"when").value;
    if (when) value.when = when;
    if (field(card,"parallel").checked) {
      value.parallel = true;
      const deps = selectedDependencies(card);
      if (deps.length) value.depends_on = deps;
    }
  }

  function validate(card, profile, problem) {
    const when = field(card,"when");
    when.removeAttribute("aria-invalid");
    if (!conditions.includes(when.value)) problem(when,"请选择有效的执行条件。");
    for (const el of checks(card)) {
      el.removeAttribute("aria-invalid");
      if (profile.parallel && el.checked && el.dataset.problem) problem(el,el.dataset.problem);
    }
  }

  function dependencyInputs(card, item, previous) {
    const box = card.querySelector(".orch-box"), area = box.querySelector(".orch-options");
    const selected = item.depends_on || [];
    const candidates = new Map(previous.filter(v => v.stage === item.stage && v.name).map(v => [v.name,v]));
    for (const name of selected) if (!candidates.has(name)) candidates.set(name,null);
    const signature = JSON.stringify([item.parallel,item.enabled,item.when,item.stage,
      [...candidates].map(([name,v]) => [name,v?.enabled,v?.when,!!v])]);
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
      const issue = !node ? "请取消已删除、改名、移到后面或跨阶段的依赖。" :
        item.enabled && !node.enabled ? "请先启用前置角色，或取消此依赖。" :
        node.when && node.when !== item.when ? "前置角色的条件须覆盖当前角色的执行条件。" : "";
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
      area.append(label);
    }
  }

  // Use the card index as the editing target. Names are still editable,
  // including transient duplicates and empty values in an unfinished draft.
  function groups(agents, stage, when) {
    const roles = [];
    if (stage === "review" || agents.planner?.enabled) {
      roles.push({name:phases[stage],role:stage==="plan" ? "planner" : "reviewer"});
    }
    for (const [index,s] of (agents.specialists || []).entries()) {
      if (s.enabled && s.stage===stage && (!s.when || s.when===when)) {
        roles.push({name:s.name,role:"specialist",index,parallel:s.parallel,depends_on:s.depends_on});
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
    button.setAttribute("aria-label",label+" · 编辑"+order+name);
    button.textContent = name;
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
    const recheck = root.querySelector('[data-route-view="review"]').getAttribute("aria-pressed")==="true";
    const items = team.specialists || [];
    // Avoid replacing focused controls when unrelated fields are refreshed.
    const signature = JSON.stringify([recheck,team.planner?.enabled,team.repair?.enabled,
      items.map(s=>[s.enabled,s.name,s.stage,s.when,s.parallel,s.depends_on])]);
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
      const plans = recheck ? {waves:[]} : groups(team,"plan",when);
      const reviews = groups(team,"review",when);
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
    root.querySelector(".orch-guide").textContent = "选择角色可编辑。"+
      (parallel ? "同组角色可并行，实际并发受服务商、模型和角色名额限制。" : "")+
      (recheck ? "先核对原补丁的基准，再复测并按原轮次审查。发布前须人工批准。" : "");
  }

  function refresh(root, team) {
    const cards = root.querySelectorAll('[data-role="specialist"]');
    const previous = [{name:phases.plan,stage:"plan",enabled:team.planner?.enabled},{name:phases.review,stage:"review",enabled:true}];
    const items = team.specialists || [];
    for (const [i,item] of items.entries()) {
      dependencyInputs(cards[i],item,previous);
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

  window.ForgeOrchestration = {mount, read, selectedDependencies, validate, refresh, chooseView};
})();
