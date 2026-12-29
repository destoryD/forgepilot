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
    if (r.queued===true) return t.status==="queued" && t.review_source_attempt===r.source_attempt;
    return r.queued===false && t.status==="failed" && typeof r.revision==="string" && /^[0-9a-f]{64}$/.test(r.revision);
  }
  function panel(t) {
    if (!eligible(t)) return "";
    const r=t.review_retry;
    return `<section id="review-retry" aria-labelledby="review-retry-title">
      <div class="rr-heading">
        <h4 id="review-retry-title">${icon("refresh")}${r.queued?"单次重审已排队":"复用补丁，重新审查"}</h4>
        <span>第 ${r.source_attempt} 次执行</span>
      </div>
      <p>跳过规划和编码，重新运行完整测试及全部独立审查。基准提交变化时停止。通过后仍须重新人工审批。</p>
      <dl>
        <dt>基准提交</dt><dd><code id="review-retry-base">${esc(r.base_sha)}</code></dd>
        <dt>预估费用</dt><dd><strong id="review-retry-cost">${esc(preciseMoney(r.estimate_usd))}</strong> · 含主备模型，受预算和并发限制</dd>
      </dl>
      ${r.queued ? '<p class="muted">本次排队仅重审一次。调度暂停或额度不足时会继续等待。</p>' :
        `<p class="muted">选择“重新执行”将重做整单。重新执行或归档都会清除这次重审机会。</p>
         ${state.restore_required ? "" : `<div class="rr-actions">
           <label><input type="checkbox" id="review-retry-checked" autocomplete="off" disabled>已核对补丁，同意承担本次审查费用</label>
           <button class="btn primary" type="button" id="review-retry-submit" aria-describedby="review-retry-cost" disabled>提交单次重审</button>
         </div>`}`}
    </section>`;
  }
  function active() {
    if (!$("detail").open || !detailReady() || mutating || state.restore_required ||
        state.storage_fault || !$("network").hidden) return;
    const task=detailCache.data;
    if (eligible(task) && !task.review_retry.queued) return task;
  }
  function update() {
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
      if (!$("detail").open || selected!==t.id || detailCache?.data.review_retry?.revision!==revision) return;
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
