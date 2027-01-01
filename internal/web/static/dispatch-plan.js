"use strict";
(() => {
  const stages = ["plan","code","review"];
  const labels = {plan:"任务规划",code:"编写代码",review:"独立审查"};
  const contextStages = new Map([["plan","规划"],["code","编码"],["review","审查"]]);
  const count = n => Number.isSafeInteger(n) && n >= 0;
  const amount = n => Number.isFinite(n) && n >= 0;
  const label = s => typeof s === "string" && /[\p{L}\p{N}\p{P}\p{S}]/u.test(s) && !s.includes("://");
  function modelOK(r) {
    return r && label(r.provider) && label(r.model) && amount(r.reserved_usd) &&
      count(r.timeout_seconds) && r.timeout_seconds > 0 && count(r.rate_limit_retries) &&
      r.rate_limit_retries <= 2 && count(r.retry_delay_seconds) && r.retry_delay_seconds <= 60 &&
      (!r.rate_limit_retries || r.retry_delay_seconds > 0);
  }

  // A preview is optional. Keep the ordinary quote when a newer server
  // supplies an unsupported stage or the response is incomplete.
  function valid(p,t,quote=false) {
    if (!p || p.blocked || !count(p.route) || !amount(p.attempt_usd) || p.attempt_usd !== p.reserved_usd ||
        !["simple","standard","complex"].includes(p.complexity) ||
        typeof p.review_only !== "boolean" || typeof p.repair !== "boolean" ||
        !["conditional","required"].includes(p.approval) || !count(p.test_timeout_seconds) || !p.test_timeout_seconds ||
        !Array.isArray(p.waves) || !p.waves.length || p.waves.length > 9 ||
        (p.max_attempt_usd !== undefined && !amount(p.max_attempt_usd)) ||
        (p.matched_route !== undefined && !count(p.matched_route))) return false;
    if (quote) {
      if (!p.review_only || p.approval!=="required" || t.review_source_attempt ||
          p.reserved_usd!==t.review_retry?.estimate_usd || t.review_retry.queued!==false) return false;
    } else if (p.review_only !== Boolean(t.review_source_attempt) ||
        (p.review_only && (p.approval !== "required" || t.review_retry?.queued !== true))) return false;
    let previous = -1, total = 0, size = 0;
    const seen = [0,0,0];
    const plans = new Set();
    for (const w of p.waves) {
      const index = stages.indexOf(w?.stage);
      if (index < 0 || index < previous || w.wave !== ++seen[index] ||
          !Array.isArray(w.roles) || !w.roles.length || (p.review_only && w.stage !== "review") ||
          (w.stage === "code" && (w.wave !== 1 || w.roles.length !== 1))) return false;
      previous = index;
      size += w.roles.length;
      if (size > 9) return false;
      for (const r of w.roles) {
        if (!modelOK(r) || !label(r.name)) return false;
        const names = r.advice_from;
        if (names !== undefined && (!Array.isArray(names) || names.length > plans.size ||
            new Set(names).size !== names.length || names.some(name=>!plans.has(name)))) return false;
        const b = r.fallback;
        if (b !== undefined && (!modelOK(b) || b.fallback || b.reserved_usd > r.reserved_usd)) return false;
        total += r.reserved_usd;
      }
      if (w.stage === "plan") for (const r of w.roles) plans.add(r.name);
    }
    return seen[2] > 0 && seen[1] === Number(!p.review_only) &&
      Math.abs(total-p.reserved_usd) <= 1e-10*Math.max(1,p.reserved_usd);
  }

  const model = r => `<code>${esc(r.provider === "default" ? "默认" : r.provider)} / ${esc(r.model)}</code>`;
  function role(r,hasPlans) {
    const b = r.fallback;
    const names = hasPlans && r.advice_from;
    return `<div class="dp-role">
      <div class="dp-line"><strong>${esc(r.name)}</strong><span class="dp-cost">${esc(preciseMoney(r.reserved_usd))}</span></div>
      <div class="dp-model">${model(r)}<span>${r.timeout_seconds} 秒 · ${esc(window.ForgeAgents.retrySchedule(r))}</span></div>
      ${names ? `<div class="dp-advice">${names.length ? "规划建议来自 "+esc(names.join("、")) : "不接收规划建议"}</div>` : ""}
      ${b ? `<div class="dp-fallback">备用 ${model(b)} · ${b.timeout_seconds} 秒 · 已含 ${esc(preciseMoney(b.reserved_usd))}</div>` : ""}
    </div>`;
  }

  // This is a preflight warning for a planned stage, not a queue gate.
  function limitedStage(p) {
    const name = contextStages.get(p.context_limit_stage);
    return name && p.waves.some(w=>w.stage===p.context_limit_stage) ? name : "";
  }
  function contextWarning(p) {
    const name = limitedStage(p);
    if (!name) return "";
    return `<span class="dp-context-warning">
      <b>${name}阶段的上下文不足</b>
      仅任务内容就已超限。按当前设置，派发后将在首次调用模型前停止，本轮不产生模型费用。请调大角色的上下文上限，或精简内容后新建任务。
    </span>`;
  }

  function visible(t) {
    return t.status === "queued" && !t.archived && !t.journal_digest && !t.publication_stage &&
      state?.mode === "live" && window.pilotIsAdmin() && !scopedAccess &&
      state.repositories.includes(t.repo) && valid(t.dispatch_plan,t);
  }
  function panel(t,open) {
    if (!visible(t)) return "";
    return render(t.dispatch_plan,open,false);
  }
  function reviewQuote(t,open) {
    const p=t.review_retry?.plan;
    if (t.status!=="failed" || state?.mode!=="live" || !window.pilotIsAdmin() || scopedAccess ||
        state.restore_required || state.storage_fault || t.review_retry?.blocked_reason || !valid(p,t,true)) return "";
    return render(p,open,true);
  }
  function render(p,open,quote) {
    const steps = [];
    let roles = 0, hasPlans = false;
    function step(stage,title,note,content="") {
      steps.push(`<li data-stage="${stage}"><div class="dp-step"><strong>${title}</strong>${note ? `<span>${note}</span>` : ""}</div>${content}</li>`);
    }
    const test = () => step("test",p.review_only ? "核对基准并复测" : "补丁校验与测试","最长 "+p.test_timeout_seconds+" 秒");
    if (p.review_only) test();
    for (const w of p.waves) {
      roles += w.roles.length;
      const name = w.stage === "code" && p.repair ? "返修代码" : labels[w.stage];
      const sequence = w.stage !== "code" && p.waves.some(other=>other.stage===w.stage && other.wave>1);
      step(w.stage,name+(sequence ? " · 第 "+w.wave+" 组" : ""),w.roles.length>1 ? w.roles.length+" 个角色可并行，受可用名额限制" : "",w.roles.map(r=>role(r,hasPlans)).join(""));
      if (w.stage === "plan") hasPlans=true;
      if (w.stage === "code") test();
    }
    const required = p.approval === "required";
    step("approval",required ? "人工审批" : "按条件审批",required ? "批准后才能发布" : "策略、额度或文件重叠可能要求人工审批");
    const kind = p.review_only ? "单次重审 · "+(p.repair ? "返修补丁" : "首次补丁") : p.repair ? "返修" : "完整流程";
    const id=quote ? "review-quote-plan" : "dispatch-plan";
    return `<details class="dp-plan" id="${id}" ${open ? "open" : ""}>
      <summary id="${id}-summary">
        <span class="dp-line"><strong>${icon("right")}${quote ? "核对审查角色与费用" : "本轮执行计划"}</strong>${quote ? "" : `<span class="dp-cost">预计预留 ${esc(preciseMoney(p.reserved_usd))}</span>`}</span>
        <span class="dp-lead">${kind} · ${roles} 个角色 · ${esc(window.ForgeAgents.describeRoute(p,preciseMoney))}</span>
        ${contextWarning(p)}
      </summary>
      <div class="dp-body">
        <p>按当前配置预估，派发前会再次核对。角色金额已含备用模型，实际费用按调用结算。</p>
        <ol>${steps.join("")}</ol>
      </div>
    </details>`;
  }
  window.ForgeDispatchPlan = {panel,reviewQuote,contextBlocked:t=>visible(t) && Boolean(limitedStage(t.dispatch_plan))};
})();
