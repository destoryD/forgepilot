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
      (selected.length ? "依赖完成后进入下一批次。改名或调整顺序时，请核对前置角色。" : "无需等待其他角色，与本阶段的第一批角色同时执行。") :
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

  function groups(agents, phase, when) {
    const roles = (agents.specialists || []).filter(s => s.enabled && s.stage === phase && (!s.when || s.when === when));
    if (phase === "review" || agents.planner?.enabled) roles.unshift({name:phases[phase]});
    const levels = new Map(), waves = [];
    for (const item of roles) {
      let rank = waves.length;
      if (item.parallel) {
        rank = 0;
        for (const name of item.depends_on || []) {
          if (!levels.has(name)) return null;
          rank = Math.max(rank, levels.get(name) + 1);
        }
      }
      (waves[rank] ??= []).push(item.name || "未命名");
      levels.set(item.name, rank);
    }
    return waves;
  }

  function refresh(root, team) {
    const cards = root.querySelectorAll('[data-role="specialist"]');
    const previous = [{name:phases.plan,stage:"plan",enabled:team.planner?.enabled},{name:phases.review,stage:"review",enabled:true}];
    const items = team.specialists || [];
    for (const [i, item] of items.entries()) {
      dependencyInputs(cards[i], item, previous);
      previous.push(item);
    }
    if (!items.some(item => item.enabled && (item.parallel || item.when))) return;
    const route = root.querySelector(".ag-route");
    route.replaceChildren();
    for (const when of ["first","repair"]) {
      const row = document.createElement("div"), title = document.createElement("span");
      row.className = "orch-route";
      title.textContent = when === "first" ? "首次" : "返修";
      row.append(title);
      const plans = groups(team,"plan",when), reviews = groups(team,"review",when);
      if (!plans || !reviews) {
        row.append("请检查执行条件与依赖");
      } else {
        const writer = when === "repair" && team.repair?.enabled ? "返修编码" : "主编码";
        const waves = [...plans,[writer],["测试"],...reviews];
        for (const [i,wave] of waves.entries()) {
          if (i) row.append(" → ");
          const group = document.createElement("bdi");
          group.textContent = wave.join(" + ");
          if (wave.length>1) group.className = "orch-parallel";
          row.append(group);
        }
      }
      route.append(row);
    }
  }
  window.ForgeOrchestration = {mount, read, selectedDependencies, validate, refresh};
})();
