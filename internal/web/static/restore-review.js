"use strict";
(() => {
  const el = key => document.getElementById("restore-"+key);
  const dialog = el("review"), form = el("form"), list = el("checks");
  const counts = ["queued","approvals","publications","webhooks","interrupted_calls"];
  const checked = () => ["github","billing","queue"].every(key=>el(key).checked);
  let required = false, blocked = false, recordID = "", reading, saving;

  function usable(v) {
    return v?.required===true && typeof v.id==="string" && /^[a-f0-9]{32}$/.test(v.id) &&
      typeof v.source_sha256==="string" && /^[a-f0-9]{64}$/.test(v.source_sha256) &&
      typeof v.restored_at==="string" && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|\+00:00)$/.test(v.restored_at) &&
      Number.isFinite(Date.parse(v.restored_at)) && Number.isFinite(v.spent_usd) && v.spent_usd>=0 &&
      counts.every(key=>Number.isSafeInteger(v[key]) && v[key]>=0);
  }
  function message(text,error=false) {
    el("status").hidden=!text;
    el("status").textContent=text;
    el("status").classList.toggle("error",error);
    el("reload").hidden=!error;
    el("confirm").hidden=error;
  }
  function controls() {
    el("open").disabled=!!saving;
    list.disabled=!recordID || !!saving;
    el("confirm").disabled=blocked || list.disabled || !checked();
    if (recordID && !saving) message(blocked?"看板同步或存储暂不可用，请等待恢复后再提交。":"");
  }
  function clear() {
    reading?.abort();
    reading=undefined;
    recordID="";
    form.reset();
    el("record").hidden=true;
    el("time").removeAttribute("datetime");
    for (const key of [...counts,"time","source","spent"]) el(key).textContent="";
    message("");
    controls();
  }
  function update(snapshot,offline) {
    const next=snapshot?.restore_required===true;
    const admin=next && window.pilotIsAdmin();
    el("notice").hidden=!next;
    el("open").hidden=!admin;
    blocked=offline || !admin;
    if (next!==required) {
      required=next;
      window.dispatchEvent(new Event("forgepilot:restore"));
    }
    if (!admin && dialog.open) dialog.close();
    controls();
  }
  async function reload() {
    if (!required || !window.pilotIsAdmin() || saving || !dialog.open) return;
    clear();
    const request=reading=new AbortController();
    message("正在读取还原记录…");
    try {
      const v=await window.pilotAPI("restore-review",undefined,request.signal);
      if (reading!==request || !dialog.open) return;
      if (v?.required===false) {
        message("当前无需核对，正在刷新看板…");
        await window.refreshPilot();
        if (reading===request && dialog.open) message("看板状态尚未同步，请重新读取。",true);
        return;
      }
      if (!usable(v)) return message("还原记录不完整，无法确认。请重新读取。",true);
      recordID=v.id;
      el("source").textContent=v.source_sha256;
      el("time").dateTime=v.restored_at;
      el("time").textContent=new Date(v.restored_at).toISOString().slice(0,19).replace("T"," ")+" UTC";
      for (const key of counts) el(key).textContent=v[key].toLocaleString("zh-CN");
      el("spent").textContent=preciseMoney(v.spent_usd);
      el("record").hidden=false;
      controls();
    } catch (error) {
      if (reading===request && dialog.open) message("读取还原记录失败。"+error.message,true);
    } finally {
      if (reading===request) reading=undefined;
    }
  }
  el("open").onclick=()=>{
    if (!required || !window.pilotIsAdmin() || saving || dialog.open) return;
    dialog.showModal();
    reload();
  };
  el("reload").onclick=reload;
  dialog.onclose=()=>{ if (!dialog.open) clear(); };
  form.oninput=controls;
  form.onsubmit=async event=>{
    event.preventDefault();
    if (!dialog.open || !required || !window.pilotIsAdmin() || blocked || saving || !recordID || !checked()) return;
    const body={id:recordID,github_checked:true,billing_checked:true,queue_checked:true};
    // A response can arrive after dismissal. Keep a single in-flight submit
    // per login and never carry checkmarks forward to another record.
    saving=body;
    controls();
    message("正在提交核对结果…");
    try {
      await window.pilotAPI("restore-review",body);
      if (saving!==body) return;
      await window.refreshPilot();
      if (saving!==body) return;
      if (required) {
        if (dialog.open) {
          clear();
          message("已提交，但看板仍需核对。请重新读取当前记录。",true);
        }
      } else if (state?.paused) notify("核对完成，调度保持暂停。准备好后请手动恢复调度。");
    } catch (error) {
      if (saving!==body || !dialog.open) return;
      clear();
      message(error.status===409 ? "还原记录可能已变更，请重新读取并核对。" : "提交结果未确认，请重新读取当前记录后再决定是否重试。",true);
    } finally {
      if (saving===body) {
        saving=undefined;
        controls();
      }
    }
  };
  window.addEventListener("forgepilot:logout",()=>{
    saving=undefined;
    update(undefined,true);
    clear();
  });
  window.ForgeRestoreReview={update};
})();
