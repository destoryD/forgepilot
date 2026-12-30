"use strict";
(() => {
  const phases = new Map([["plan","规划"],["code","编码"],["review","审查"]]);
  // A registration remains visible across rate-limit waits and settlement
  // barriers. It cannot tell us if the provider is processing a request.
  const label = s => typeof s==="string" && s.length<=256 && /[\p{L}\p{N}\p{P}\p{S}]/u.test(s)
    && s.trim()===s && !/[\p{Cc}\p{Bidi_Control}]/u.test(s) && !s.includes("://") && !s.startsWith("//")
    && s!=="内容已隐藏" && s!=="已隐藏";
  function validDate(value) {
    if (typeof value!=="string" || !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(value)) return false;
    const stamp=Date.parse(value);
    return Number.isFinite(stamp) && new Date(stamp).toISOString().slice(0,19)===value.slice(0,19);
  }
  function panel(t) {
    const calls=t.pending_calls;
    if (!Array.isArray(calls) || !calls.length || calls.length>7 || state?.mode!=="live" ||
        !window.pilotIsAdmin() || scopedAccess || state.restore_required || state.storage_fault ||
        !state.repositories.includes(t.repo) || t.archived || t.paused || t.approval_id || t.journal_digest || t.publication_stage ||
        !Number.isSafeInteger(t.attempt) || t.attempt<1) return "";
    const stage=calls[0]?.stage;
    if (!phases.has(stage) || t.status!==(stage==="review" ? "reviewing" : "running") ||
        (stage==="code" && calls.length!==1) || (t.review_source_attempt && stage!=="review")) return "";
    const seen=new Set();
    for (const c of calls) {
      if (!c || c.attempt!==t.attempt || c.stage!==stage || !label(c.name) || c.name.length>64 ||
          seen.has(c.name.toLowerCase()) || !label(c.model) || !label(c.provider) ||
          !/^[a-z][a-z0-9_]{0,31}$/.test(c.provider) || typeof c.fallback!=="boolean" ||
          !validDate(c.started_at) || !Number.isFinite(c.estimate_usd) || c.estimate_usd<=0 || c.estimate_usd>1e9) return "";
      seen.add(c.name.toLowerCase());
    }
    const rows=calls.map(c=>`<li class="pending-call">
      <div><b>${esc(c.name)}</b>${c.fallback ? '<span class="pending-backup">备用</span>' : ""}
      <span class="pending-estimate">预估 ${esc(preciseMoney(c.estimate_usd))}</span></div>
      <code>${esc(c.provider==="default" ? "默认" : c.provider)} / ${esc(c.model)}</code>
      <small>登记于 <time datetime="${esc(c.started_at)}">${timestamp(c.started_at)}</time></small>
    </li>`).join("");
    return `<section id="pending-calls" aria-labelledby="pending-calls-title">
      <div class="pending-head"><h4 id="pending-calls-title">已登记，待结算</h4>
        <button type="button" class="plain" id="pending-calls-refresh" aria-label="刷新待结算调用">${icon("refresh")}刷新</button></div>
      <p>第 ${t.attempt} 次 · ${phases.get(stage)} · ${calls.length} 个角色</p>
      <ul>${rows}</ul>
      <p>单次预估已包含在任务预留中。登记后可能仍在等待限流解除或同组任务结束。结算后可在调用记录中核对费用。</p>
    </section>`;
  }
  window.ForgePendingCalls={panel};
})();
