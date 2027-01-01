"use strict";
(() => {
  const dialog=document.getElementById("confirm"), check=document.getElementById("overlap-checked");
  const kinds=new Map([
    ["approval","待审批"], ["publishing","待发布或待核对"], ["pull","已发布 · 未确认结束"]
  ]);
  const positive=n=>Number.isSafeInteger(n) && n>0;
  const validItem=item=>item && typeof item.task_id==="string" && /^[0-9a-f]{16}$/.test(item.task_id) &&
    kinds.has(item.kind) && (item.pr_number===undefined || positive(item.pr_number)) &&
    (item.same_patch===undefined || typeof item.same_patch==="boolean") &&
    (item.tree_conflict===undefined || typeof item.tree_conflict==="boolean") &&
    positive(item.shared) && Array.isArray(item.paths) && item.paths.length===Math.min(5,item.shared) &&
    new Set(item.paths).size===item.paths.length && item.paths.every(path=>typeof path==="string" && path);
  function valid(value,id) {
    if (!value || typeof value.blocked!=="boolean" ||
        (value.hidden!==undefined && typeof value.hidden!=="boolean") ||
        !Number.isSafeInteger(value.total) || value.total<0 || !value.total && !value.hidden ||
        !Array.isArray(value.items) || value.items.length!==Math.min(8,value.total) ||
        !value.items.every(item=>validItem(item) && item.task_id!==id) ||
        new Set(value.items.map(item=>item.task_id)).size!==value.items.length) return false;
    if (value.blocked) return value.revision===undefined;
    return !value.hidden && value.total<=8 && !value.items.some(item=>item.kind==="publishing" || item.same_patch || item.tree_conflict) &&
      (value.revision===undefined && !["admin","approver"].includes(accessRole) ||
        typeof value.revision==="string" && /^[0-9a-f]{64}$/.test(value.revision));
  }
  function rows(items) {
    if (!items.length) return "";
    return `<ol class="po-list" aria-label="文件重叠的任务和路径" tabindex="0">${items.map(item=>`
      <li>
        <div class="po-row">
          <b>${kinds.get(item.kind)}</b>
          <code>${item.task_id}</code>
          ${item.pr_number ? `<span>PR #${item.pr_number}</span>` : ""}
          <span>${item.shared} 个${item.tree_conflict?"受影响路径":"共同文件"}</span>
          ${item.tree_conflict ? "<strong>文件与目录冲突</strong>" : ""}
          ${item.same_patch ? "<strong>补丁相同</strong>" : ""}
        </div>
        ${item.paths.map(path=>`<code><bdi>${esc(path)}</bdi></code>`).join("")}
        ${item.shared>item.paths.length ? `<small>另有 ${item.shared-item.paths.length} 个文件未列出</small>` : ""}
      </li>`).join("")}</ol>`;
  }
  function summary(t) {
    const value=t.publication_overlap;
    if (state.mode!=="live" || t.status!=="awaiting_approval" || value===undefined) return {};
    // Only use the server's visible rows. Don't infer hidden tasks, URL or
    // file names from the board, logs or the patch shown in another panel.
    if (t.archived || !t.base || !t.branch || !t.diff || state.restore_required || !state.repositories.includes(t.repo)) return {blocked:true};
    if (!valid(value,t.id)) return {blocked:true,note:
      '<p id="publication-overlap" class="banner" role="alert">文件重叠信息不完整，暂不可批准。请重新打开任务核对。</p>'};
    const {total,hidden,items,blocked,revision}=value;
    const reasons=[];
    if (hidden) reasons.push("有相关任务的详情不可见");
    if (total>items.length) reasons.push("仅列出前 8 项");
    if (items.some(item=>item.same_patch)) reasons.push("已有相同补丁");
    if (items.some(item=>item.tree_conflict)) reasons.push("有路径被同时用作文件与目录，列表显示当前补丁的受影响路径");
    if (items.some(item=>item.kind==="publishing")) reasons.push("有已批准待发布或发布结果待核对的任务");
    const message=blocked ? (reasons.length ? reasons.join("，")+"。" : "")+
      "请先处理相关任务或等待状态更新。审批人目前只能退回修改。" :
      "批准前请逐项核对代码变更，避免重复提交或覆盖其他改动。";
    const list=rows(items);
    return {blocked,revision,list,note:`<section id="publication-overlap" aria-labelledby="overlap-heading">
      <div class="po-heading"><h4 id="overlap-heading">${icon("file")}发布文件重叠</h4>
        <strong>${blocked?"暂不可批准":"需额外确认"}</strong></div>
      <p>同仓库、同目标分支的本地记录${total?`中有 ${total} 项可见任务涉及重叠路径`:"存在文件重叠"}。路径重叠不代表改动内容相同。</p>
      ${list}
      <p class="po-message">${message}</p>
    </section>`};
  }

  // Approval can retain a reviewed patch while the separate publication
  // queue waits. Do not infer usage from the number of visible tasks.
  function quotaNotice(t) {
    if (state.mode!=="live" || t.status!=="awaiting_approval" || !["admin","approver"].includes(accessRole) ||
        state.restore_required || state.storage_fault || t.archived || !state.repositories.includes(t.repo) ||
        !t.base || !t.branch || !t.diff || !t.approval_id || t.publication_stage || !waitsForPRSlot(t)) return "";
    return "今日新 PR 名额已用完。核对后仍可批准，等待期间保留补丁，不会重新生成。UTC 零点重置或名额恢复后会重新核验。若基准提交已变，可能按剩余次数重新生成并计费。";
  }
  function approvalCopy(t) {
    if (state.mode==="demo") return "将生成模拟草稿，不会联系 GitHub。";
    const note=quotaNotice(t);
    return note ? t.repo+" · "+note : "将把当前审阅的补丁提交到 "+t.repo+" 的任务分支，创建或更新草稿 PR。";
  }

  // Bind one explicit confirmation to the detail that opened the dialog.
  // A newer summary can arrive over SSE while the user reads this list.
  let pending;
  // Match strings.TrimSpace and the Go rune limit. HTML maxlength counts
  // UTF-16 units and would discard the end of a pasted decision.
  function rejectionNote() {
    const field=$("feedback"), hint=$("feedback-hint"), raw=field.value;
    let start=0, end=raw.length;
    while (start<end && /\p{White_Space}/u.test(raw[start])) start++;
    while (end>start && /\p{White_Space}/u.test(raw[end-1])) end--;
    const value=raw.slice(start,end);
    let count=0;
    for (const point of value) count++;
    const invalid=/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f\ud800-\udfff]/u.test(value);
    const error=invalid?"请移除无效字符，可保留换行和制表符":
      count>1000?"超出 "+(count-1000)+" 个字符，最多 1000 个":"";
    const status=error || count+" / 1000";
    if (hint.textContent!==status) hint.textContent=status;
    if (error) field.setAttribute("aria-invalid","true");
    else field.removeAttribute("aria-invalid");
    return error?"":value;
  }
  function reset() {
    pending=undefined;
    $("feedback").value="";
    $("feedback").removeAttribute("aria-invalid");
    $("feedback-hint").textContent="";
    check.checked=false;
    check.disabled=true;
    $("overlap-ack").hidden=true;
    $("overlap-check-list").replaceChildren();
  }
  function matches(t) {
    const next=detailCache?.data;
    return detailHost().open && selected===t.id && next?.id===t.id && next.status==="awaiting_approval" &&
      ["admin","approver"].includes(accessRole) && !state.restore_required &&
      t.approval_id===next.approval_id && t.diff===next.diff && t.pr_identity===next.pr_identity &&
      JSON.stringify(t.publication_overlap)===JSON.stringify(next.publication_overlap);
  }
  function ready() {
    return detailReady() && !mutating && !state.storage_fault && $("network").hidden;
  }
  function update() {
    if (!pending || !dialog.open) return;
    if (!matches(pending.task)) {
      dialog.close();
      reset();
      notify("审批信息已变化，请重新核对任务与文件。",true);
      return;
    }
    if (pending.approve && detailReady()) {
      const text=approvalCopy(detailCache.data);
      if ($("confirm-copy").textContent!==text) $("confirm-copy").textContent=text;
    }
    check.disabled=!pending.revision || !ready();
    const incomplete=pending.approve ? Boolean(pending.revision && !check.checked) : !rejectionNote();
    $("confirm-action").disabled=!ready() || incomplete;
  }
  function decide(t,approve) {
    if (!matches(t) || !ready()) return;
    const offer=approve ? summary(t) : {};
    if (approve && (offer.blocked || t.pr_identity==="legacy" || !t.approval_id || !t.diff || !state.repositories.includes(t.repo))) return;
    const title=approve?"批准发布":"退回修改";
    const text=approve?approvalCopy(t)
      :"退回后任务标记为失败。重新执行时会附上以下意见。";
    ask(title,"确认"+title,text,submit);
    pending={task:t,approve,revision:offer.revision};
    if (offer.revision) {
      $("overlap-check-list").innerHTML=offer.list;
      $("overlap-ack").hidden=false;
    }
    if (!approve) {
      $("reject-reason").hidden=false;
      $("feedback").oninput=update;
      $("feedback").focus();
    }
    update();
  }
  function submit() {
    if (!pending) return;
    const {task:t,approve,revision}=pending;
    const feedback=approve?"":rejectionNote();
    const allowed=matches(t) && ready() && (approve ? !revision || check.checked : feedback);
    reset();
    if (!allowed) return notify("审批信息已变化，请重新核对任务与文件。",true);
    const body={id:t.id,approval_id:t.approval_id,decision:approve?"approve":"reject",feedback};
    if (approve && revision) Object.assign(body,{overlap_revision:revision,overlap_confirmed:true});
    // A peer's decision can invalidate this detail without changing the
    // approval ID or the visible dashboard fields. Force an uncached GET.
    const invalidate=()=>{
      if (!detailHost().open || selected!==t.id || detailCache?.data.approval_id!==t.approval_id) return;
      clearDetail();
      detailMessage();
    };
    post("decide",body,"审批已记录",()=>{ if (state.mode==="live") invalidate(); },error=>{
      invalidate();
      notify(error.status===409 ? error.message+" 正在刷新，请重新核对任务与文件。" : error.message,true);
    });
  }
  check.addEventListener("change",update);
  dialog.addEventListener("close",()=>{ if (!dialog.open) reset(); });
  window.addEventListener("forgepilot:logout",reset);
  window.ForgePublicationOverlap={summary,quotaNotice,decide,update,reset};
})();
