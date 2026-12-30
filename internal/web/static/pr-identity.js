"use strict";
(() => {
  const el=key=>document.getElementById("pr-identity-"+key);
  const dialog=el("dialog"), check=el("checked"), notice=el("status");
  const states=new Map([["open","开放中"],["merged","已合并"],["closed","已关闭"]]);
  const same=(a,b)=>typeof a==="string" && typeof b==="string" && a.toLowerCase()===b.toLowerCase();
  const sha=s=>typeof s==="string" && /^[0-9a-f]{40}$/i.test(s);
  const decimal=s=>typeof s==="string" && /^[1-9][0-9]*$/.test(s);
  const keys=["repo","repo-id","pr-id","state","branch","base","head"];
  let target, revision="", reading, saving;

  function canCheck(t) {
    return state?.mode==="live" && t?.pr_identity==="legacy" && window.pilotIsAdmin() &&
      !state.restore_required && state.repositories.includes(t.repo) && !t.archived &&
      ["pr_open","queued","failed","cancelled","awaiting_approval"].includes(t.status) &&
      (!t.publication_stage || t.publication_stage==="ready") && t.branch && t.base && sha(t.head) &&
      Number.isSafeInteger(t.pr_number) && t.pr_number>0;
  }
  function summary(t) {
    if (state.mode!=="live" || !t.pr_number) return {};
    if (t.pr_identity==="verified") return {badge:'<span id="pr-identity-verified">身份已核对</span>'};
    if (t.pr_identity!=="legacy") return {};
    const help=state.restore_required ? "请先由部署管理员在看板核对还原记录。" :
      !window.pilotIsAdmin() ? "请联系部署管理员核对原始发布记录。" :
      canCheck(t) ? "预览只读取 GitHub 信息，不会修改仓库。" : "当前无法预览，请由部署管理员检查原始发布记录与仓库权限。";
    return {legacy:true,note:`<section id="pr-identity-note" class="banner" aria-labelledby="pr-identity-heading">
      <h4 id="pr-identity-heading">${icon("pr")}旧 PR 的数字身份待核对</h4>
      <p>原任务缺少仓库或 PR 的数字 ID。核对前暂停同步、重试、批准发布和派发。待审批补丁仍可退回。${help}</p>
      ${canCheck(t)?'<button type="button" class="btn" id="pr-identity-open" aria-haspopup="dialog">核对 PR 身份</button>':""}
    </section>`};
  }
  function matches(v,t) {
    return v && same(v.repo,t.repo) && v.pr_number===t.pr_number &&
      v.branch===t.branch && v.base===t.base && sha(v.head) && same(v.head,t.head);
  }
  function active() {
    return detailHost().open && detailReady() && detailCache.data;
  }
  function ready(t) {
    return canCheck(t) && !state.storage_fault && !mutating && $("network").hidden;
  }
  function update() {
    const t=active(), enabled=ready(t);
    if (el("open")) el("open").disabled=!enabled || !!saving;
    if (!dialog.open) return;
    if (!canCheck(target) || !detailHost().open || selected!==target.id ||
        t && (!canCheck(t) || t.status!==target.status || !matches(t,target))) {
      close();
      return;
    }
    el("reload").disabled=!enabled || !!saving || !!reading;
    check.disabled=!enabled || !!saving || !revision;
    el("confirm").disabled=check.disabled || !check.checked;
  }
  function reset() {
    revision="";
    check.checked=false;
    el("preview").hidden=true;
    for (const key of keys) el(key).textContent="";
  }
  function close() {
    reading?.abort();
    reading=target=undefined;
    reset();
    notice.textContent="";
    if (dialog.open) dialog.close();
  }
  function message(text,problem=false) {
    notice.textContent=text;
    notice.hidden=!text;
    notice.classList.toggle("error",problem);
    el("reload").hidden=!problem;
    el("confirm").hidden=problem;
  }
  function failure(error,submitted) {
    reset();
    if (error.status===409) message((error.message||"记录可能已变化")+" 请重新预览并核对最新身份。",true);
    else if (submitted) message("提交结果未确认。请先刷新任务核对状态，系统不会自动重发。",true);
    else message("无法读取 GitHub 身份。请检查仓库权限、PR 和任务记录后重新预览。",true);
  }
  const endpoint=t=>"tasks/"+encodeURIComponent(t.id)+"/identity";
  async function preview() {
    const t=active();
    if (!ready(t) || !dialog.open || t.id!==target.id || !matches(t,target) || saving || reading) return;
    reset();
    const request=reading=new AbortController();
    message("正在从 GitHub 读取仓库和 PR 身份…");
    update();
    try {
      const result=await window.pilotAPI(endpoint(t)+"/preview",{},request.signal);
      if (reading!==request || !dialog.open) return;
      // Keep GitHub database IDs as strings. A Number conversion can silently
      // round two distinct IDs to the same value.
      if (!matches(result,t) || !decimal(result.repo_id) || !decimal(result.pr_id) ||
          !states.has(result.state) || typeof result.revision!=="string" || !/^[0-9a-f]{64}$/i.test(result.revision)) {
        return message("返回的数字身份不完整或与当前任务不一致，无法确认。请核对原始记录。",true);
      }
      el("repo").textContent=result.repo+" #"+result.pr_number;
      el("state").textContent=states.get(result.state);
      el("help").textContent=result.state==="open"
        ? "仅保存身份，不会写入 GitHub。待审批补丁须重新审批，排队中的任务需单独恢复。"
        : result.state==="merged" ? "确认后同步已合并状态，满足条件的依赖任务可继续执行。不会写入 GitHub。"
        : "确认后同步已关闭状态，依赖任务仍会等待。不会写入 GitHub。";
      el("state").className="status "+(result.state==="open" ? "pr_open" : result.state);
      el("repo-id").textContent=result.repo_id;
      el("pr-id").textContent=result.pr_id;
      for (const key of ["branch","base","head"]) el(key).textContent=result[key];
      revision=result.revision;
      el("preview").hidden=false;
      message("");
    } catch (error) {
      if (reading===request && dialog.open) failure(error,false);
    } finally {
      if (reading===request) {
        reading=undefined;
        update();
      }
    }
  }
  document.getElementById("detail-body").addEventListener("click",event=>{
    if (!event.target.closest("#pr-identity-open") || dialog.open || saving) return;
    const t=active();
    if (!ready(t)) return;
    target=t;
    dialog.showModal();
    preview();
  });
  dialog.onclose=()=>{if (!dialog.open) close();};
  el("reload").onclick=preview;
  check.onchange=update;
  el("form").onsubmit=async event=>{
    event.preventDefault();
    const t=active();
    if (!dialog.open || !ready(t) || saving || reading || !revision || !check.checked ||
        t.id!==target.id || !matches(t,target)) return;
    const request=saving={revision,confirmed:true};
    revision="";
    update();
    message("正在保存已核对的身份…");
    try {
      await window.pilotAPI(endpoint(t),request);
      if (saving!==request) return;
      close();
      await refreshAfterPRIdentity(t.id);
    } catch (error) {
      if (saving===request && dialog.open) failure(error,true);
    } finally {
      if (saving===request) {
        saving=undefined;
        update();
      }
    }
  };
  window.addEventListener("forgepilot:logout",()=>{saving=undefined;close();});
  window.ForgePRIdentity={summary,update,close};
})();
