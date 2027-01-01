"use strict";
(() => {
  function eligible(t) {
    const r=t?.review_retry;
    if (!r || state?.mode!=="live" || !window.pilotCanOperate() || t.archived ||
        t.pr_url || t.pr_number || t.head || t.reserved_pr || t.journal_digest || t.approval_id || t.publication_stage ||
        !t.base || !t.branch || !t.diff || !state.repositories.includes(t.repo) ||
        !Number.isSafeInteger(r.source_attempt) || r.source_attempt<=0 || r.source_attempt!==t.attempt ||
        typeof r.base_sha!=="string" || !/^[0-9a-f]{40}$/.test(r.base_sha) || /^0+$/.test(r.base_sha) ||
        !Number.isFinite(r.estimate_usd) || r.estimate_usd<0) return false;
    if (r.blocked_reason!==undefined && (typeof r.blocked_reason!=="string" || !r.blocked_reason.trim())) return false;
    // A context stop is informational only. A malformed or contradictory
    // reply must never turn the previous quote into an actionable grant.
    if (r.context_blocked!==undefined && (r.context_blocked!==true || !r.blocked_reason ||
        r.queued || r.revision!==undefined || r.plan!==undefined)) return false;
    if (r.queued===true) return t.status==="queued" && t.review_source_attempt===r.source_attempt;
    return r.queued===false && t.status==="failed" &&
      (!!r.blocked_reason || typeof r.revision==="string" && /^[0-9a-f]{64}$/.test(r.revision));
  }
  // The quote may carry a separate GitHub deadline even when the queue's
  // first gate is pause or runner health. It does not grant or block consent.
  function waitNotice(r) {
    const raw=r.wait_until;
    if (!window.pilotIsAdmin() || scopedAccess || typeof raw!=="string" || raw.length>30) return "";
    const match=/^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.\d{1,9})?Z$/.exec(raw);
    if (!match || match[0]!==raw) return "";
    const until=Date.parse(raw);
    if (!(until>Date.now()) || new Date(until).toISOString().slice(0,19)!==match[1]) return "";
    return `<p id="review-retry-wait" role="status">GitHub 限流预计持续至 <time datetime="${esc(raw)}">${match[1].replace("T"," ")} UTC</time>。${r.queued?"已排队":"提交后先排队"}，到期后仍需重新检查派发条件。</p>`;
  }
  // Expire the hint without re-rendering the form, losing a checkmark,
  // making a request or assuming the task can now be dispatched.
  let expiry;
  function updateWait() {
    clearTimeout(expiry);
    const note=$("review-retry-wait");
    if (!note) return;
    const left=Date.parse(note.querySelector("time").dateTime)-Date.now();
    if (!(left>0) || !window.pilotIsAdmin() || scopedAccess) return note.remove();
    expiry=setTimeout(updateWait,Math.min(left,2147483647));
  }
  for (const id of ["detail","task-detail-page"]) {
    document.getElementById(id).addEventListener("forgepilot:clear-detail",()=>clearTimeout(expiry));
  }
  function panel(t) {
    if (!eligible(t)) return "";
    const r=t.review_retry, blocked=r.blocked_reason;
    const title=r.context_blocked?"单次重审超出上下文":blocked?"单次重审超出预算":r.queued?"单次重审已排队":"复用补丁，重新审查";
    const advice=r.context_blocked?"本次不会发起复测或模型调用。原补丁仍保留，未获得发布授权。":
      "当前设置下，即使当日尚未消费也无法派发。";
    return `<section id="review-retry" aria-labelledby="review-retry-title">
      <div class="rr-heading">
        <h4 id="review-retry-title">${icon("refresh")}${title}</h4>
        <span>第 ${r.source_attempt} 次执行</span>
      </div>
      <p id="review-retry-scope">每次确认仅授权一轮完整复测和全部独立审查，跳过规划和编码。按原补丁的首次或返修条件，重新运行当前配置下所有适用的审查角色。基准提交变化时停止。通过后仍须重新人工审批。</p>
      <dl>
        <dt>基准提交</dt><dd><code id="review-retry-base">${esc(r.base_sha)}</code></dd>
        <dt>预估费用</dt><dd><strong id="review-retry-cost">${esc(preciseMoney(r.estimate_usd))}</strong> · 含主备模型，受预算和并发限制</dd>
      </dl>
      ${window.ForgeDispatchPlan.reviewQuote(t,$("review-quote-plan")?.open)}
      ${blocked ? `<p id="review-retry-limit" role="status">${esc(blocked)}。${advice}</p>` :
        waitNotice(r)+`<p class="muted" id="review-retry-terms">若复测前读取仓库快照时遇到 GitHub 限流，且补丁仍符合重审条件，系统会保留补丁，但需重新确认。</p>
        <p class="muted" id="review-retry-wait-cost">独立审查等待并发名额超时（约 30 秒）会停止本轮。未取得名额的请求不计费，已完成的调用照常结算。若补丁仍符合重审条件，有该仓库权限的管理员或操作员须重新确认费用才能再次重审。</p>`}
      ${r.queued ? (blocked ? "" : '<p class="muted">调度暂停或额度不足时会继续等待。</p>') :
        `<p class="muted">选择“重新执行”将重做整单。重新执行或归档都会清除这次重审机会。</p>
         ${blocked || state.restore_required ? "" : `<div class="rr-actions">
           <label><input type="checkbox" id="review-retry-checked" aria-describedby="review-retry-scope review-retry-cost review-retry-wait-cost" autocomplete="off" disabled>已核对补丁，同意承担本次审查费用</label>
           <button class="btn primary" type="button" id="review-retry-submit" aria-describedby="review-retry-cost review-retry-terms review-retry-wait-cost" disabled>提交单次重审</button>
         </div>`}`}
    </section>`;
  }
  function active() {
    if (!detailHost().open || !detailReady() || mutating || state.restore_required ||
        state.storage_fault || !$("network").hidden) return;
    const task=detailCache.data;
    if (eligible(task) && !task.review_retry.queued && !task.review_retry.blocked_reason) return task;
  }
  function update() {
    updateWait();
    const check=$("review-retry-checked");
    if (!check) return;
    check.disabled=!active();
    $("review-retry-submit").disabled=check.disabled || !check.checked;
  }
  const area=document.getElementById("detail-body");
  area.addEventListener("change",event=>{
    if (event.target.id==="review-retry-checked") update();
  });
  area.addEventListener("click",event=>{
    if (!event.target.closest("#review-retry-submit")) return;
    const t=active();
    if (!t || !$("review-retry-checked")?.checked) return;
    const {revision}=t.review_retry;
    $("review-retry-checked").checked=false;
    // Even a conflict with an unchanged dashboard requires a fresh detail.
    // Leave another task or a newer candidate open if the POST arrived late.
    const invalidate=()=>{
      if (!detailHost().open || selected!==t.id || detailCache?.data.review_retry?.revision!==revision) return;
      clearDetail();
      detailMessage();
    };
    post("tasks/"+encodeURIComponent(t.id)+"/review-retry",{revision,confirmed:true},"已提交单次重审",invalidate,error=>{
      invalidate();
      const message=error.status===409 ? error.message+" 正在刷新，请核对后再提交。" :
        error.status===403 ? "当前账户无权重审此任务。" : "提交结果未确认。请先检查任务状态，系统不会自动重发。";
      notify(message,true);
    });
  });
  window.ForgeReviewRetry={panel,update};
})();
