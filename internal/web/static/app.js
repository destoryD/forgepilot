"use strict";

const $ = id => document.getElementById(id);
const paths = {
  report: "M3 3v18h18M8 16v-5m5 5V5m5 11V9",
  settings: "M9 4 10 2h4l1 2 2 1 2-.2 2 3.4L19 11v2l2 2.8-2 3.4-2-.2-2 1-1 2h-4l-1-2-2-1-2 .2-2-3.4L5 13v-2L3 8.2l2-3.4L7 5ZM16 12a4 4 0 1 1-8 0 4 4 0 0 1 8 0",
  box: "M12 2 3 7v10l9 5 9-5V7L12 2Zm0 20V12L3 7m18 0-9 5m-4.5-7.5 9 5",
  down: "m6 9 6 6 6-6",
  left: "m15 6-6 6 6 6",
  right: "m9 6 6 6-6 6",
  refresh: "M20.5 10A8.6 8.6 0 0 0 5 6.8L3 10m0-6v6h6M3.5 14A8.6 8.6 0 0 0 19 17.2l2-3.2m0 6v-6h-6",
  pause: "M6 4h4v16H6zM14 4h4v16h-4z",
  play: "M6 4v16l14-8Z",
  close: "m6 6 12 12M6 18 18 6",
  link: "M9 15l6-6M8 10l-3 3a4.25 4.25 0 0 0 6 6l3-3M16 14l3-3a4.25 4.25 0 0 0-6-6l-3 3",
  repo: "M5 19V5a2 2 0 0 1 2-2h12v18h-5M5 19a2 2 0 0 1 2-2h12M7 21a2 2 0 0 1-2-2m5-16v8l2-2 2 2V3",
  scan: "M3 8V5a2 2 0 0 1 2-2h3m8 0h3a2 2 0 0 1 2 2v3M3 16v3a2 2 0 0 0 2 2h3m8 0h3a2 2 0 0 0 2-2v-3M3 12h18",
  plus: "M12 4v16M4 12h16",
  cpu: "M5 5h14v14H5zM9 9h6v6H9zM9 2v3m6-3v3m4 4h3m-3 6h3M9 19v3m6-3v3M2 9h3m-3 6h3",
  tasks: "M9 5H5a1 1 0 0 0-1 1v14a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1V6a1 1 0 0 0-1-1h-4M9 3h6v4H9zM8 12h8m-8 4h6",
  pr: "M6 8a2.5 2.5 0 1 0 0-5 2.5 2.5 0 1 0 0 5v8a2.5 2.5 0 1 0 0 5 2.5 2.5 0 1 0 0-5m12 0a2.5 2.5 0 1 0 0 5 2.5 2.5 0 1 0 0-5v-6a4 4 0 0 0-4-4h-2m3-3-3 3 3 3",
  wallet: "M3 8a2 2 0 0 1 2-2l12-3v5M3 8h16a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2ZM21 12h-5a2 2 0 1 0 0 4h5",
  search: "M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0Zm-2 5 6 6",
  filter: "M3 8h4m4 0h10M3 16h10m4 0h4M7 8a2 2 0 1 1 4 0 2 2 0 0 1-4 0Zm6 8a2 2 0 1 1 4 0 2 2 0 0 1-4 0Z",
  file: "M5 3h9l5 5v13H5zM14 3v5h5M8 12h7m-7 4h5",
  external: "M14 4h6v6m0-6-9 9m-1-8H5v14h14v-5"
};
function icon(key) {
  return `<svg class="icon" aria-hidden="true" viewBox="0 0 24 24" fill="none"
    stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
    <path d="${paths[key]}"/></svg>`;
}
document.querySelectorAll("[data-icon]").forEach(el => el.outerHTML = icon(el.dataset.icon));

const sources = new Map(Object.entries({
  goal:"长期目标", manual: "手动创建", issue: "GitHub Issue", duplicate: "重复代码",
  fixme:"修复标记", missing_doc:"缺失文档", missing_test: "缺失测试", todo: "代码待办", ci: "持续集成"
}));
const labels = new Map(Object.entries({
  queued: "排队中", running: "执行中", testing: "测试中", reviewing: "审查中",
  publishing: "发布中", pr_open: "已提 PR", merged: "已合并", failed: "失败",
  cancelled: "已取消", closed: "已关闭", awaiting_approval:"待审批"
}));
const processing = ["running","testing","reviewing","publishing"];
const groups = [
  ["全部", null], ["排队中", ["queued"]], ["执行中", processing],
  ["待审批",["awaiting_approval"]], ["已提 PR", ["pr_open"]], ["失败", ["failed"]], ["已结束", ["merged","cancelled","closed"]], ["归档",null]
];
const archivedTab = groups.length - 1;
const actionNames = {pause:"暂停排队",resume:"恢复排队",prioritize:"移至队首", retry:"重新执行", cancel:"取消任务", archive:"归档", restore:"恢复"};
const batchIDs = new Set();
const filterNames = {"repo-filter":"仓库","source-filter":"来源","label-filter":"标签"};
const missingFilters = new Map();
let batching = false;
const PAGE_SIZE = 10;
const tokenKey = "forgepilot-token";
const clock = new Intl.DateTimeFormat("zh-CN", {hour:"2-digit",minute:"2-digit",second:"2-digit",hourCycle:"h23"});
const date = new Intl.DateTimeFormat("zh-CN", {year:"numeric",month:"2-digit",day:"2-digit"});
const time = value => clock.format(new Date(value));
const timestamp = value => date.format(new Date(value)) + " " + time(value);
const escapeMap = {"&":"&amp;", "<":"&lt;", ">":"&gt;", '"':"&quot;", "'":"&#39;"};
const esc = s => String(s ?? "").replace(/[&<>"']/g, x => escapeMap[x]);
const knownUSD = n => Number.isFinite(n) && n >= 0;
const money = window.ForgeReportData.usd;
const preciseMoney = n => n>0 && n<1e-9 ? "< $0.000000001" :
  (n??0).toLocaleString("en-US",{style:"currency",currency:"USD",minimumFractionDigits:2,maximumFractionDigits:9});
const source = t => sources.get(t.source) || t.source || "其他";

let state, token = "", restoring, accessIdentity = "";
// Browsers that block sessionStorage can still use an in-memory session.
try { token = sessionStorage.getItem(tokenKey) || ""; } catch {}
let page = 1, group = 0, selected, mutating = false;
let requestID = 0, pendingRead, lastRows, lastDetail, toastTimer;
let sessionID = 0, lastSync, readiness, knownReadiness, lastProbe, probing;
let eventStream, streamTimer, stateTag = "";
let summaryTag = "";
const dashboardPath = "state?view=summary";

function relative(value) {
  const sec = Math.max(0, (Date.now() - new Date(value)) / 1000);
  if (sec < 60) return "刚刚";
  if (sec < 3600) return Math.floor(sec / 60) + " 分钟前";
  if (sec < 86400) return Math.floor(sec / 3600) + " 小时前";
  return Math.floor(sec / 86400) + " 天前";
}

// A transient dialog can be removed before its queued close event fires.
// Keep a stable reference so neither logout nor later messages depend on it.
const noticeToast = $("toast");
function releaseToast() {
  if (!this.open && noticeToast.parentNode===this) document.body.append(noticeToast);
}
function notify(message, isError = false) {
  const toast = noticeToast;
  clearTimeout(toastTimer);
  // A modal lives in the browser's top layer; keep its notifications visible.
  const open = Array.from(document.querySelectorAll("dialog[open]")).pop();
  (open?.querySelector(":scope > #attempts-dialog") || open || document.body).append(toast);
  if (open) open.addEventListener("close",releaseToast,{once:true});
  toast.textContent = message;
  toast.classList.toggle("bad", isError);
  toast.hidden = false;
  toastTimer = setTimeout(() => toast.hidden = true, 4200);
}

function lock(message="",bad=false,keepCredential=false) {
  clearTimeout(toastTimer);
  noticeToast.hidden = true;
  document.body.append(noticeToast);
  stopEvents();
  stateTag = "";
  summaryTag = "";
  clearDetail();
  requestID++;
  sessionID++;
  accessRole=accessName=accessIdentity="";
  scopedAccess=false;
  reselectScan=false;
  $("scope-notice").hidden=true;
  $("task-page-context").hidden=true;
  for (const id of ["title","count","guide","repos","prs","kind","extra"]) $("task-page-"+id).textContent="";
  window.dispatchEvent(new Event("forgepilot:logout"));
  batching = false;
  batchIDs.clear();
  missingFilters.clear();
  $("batch").hidden = $("review-notice").hidden = true;
  $("batch-actions").replaceChildren();
  delete $("batch-actions").dataset.render;
  $("feedback").value = "";
  $("settings-open").disabled = true;
  $("report-open").disabled = true;
  $("goals-open").disabled = true;
  $("knowledge-open").hidden = true;
  token = "";
  if (!keepCredential) {
    try { sessionStorage.removeItem(tokenKey); } catch {}
  }
  state = lastRows = lastDetail = selected = lastSync = readiness = knownReadiness = lastProbe = probing = undefined;
  page = 1;
  group = 0;
  mutating = false;
  for (const el of document.querySelectorAll("dialog[open]:not(#login)")) el.close();
  for (const id of ["rows","tabs","detail-body","detail-actions","repo","repo-filter","source-filter","label-filter","toast","create-error","scan-source","scan-repo"]) {
    $(id).replaceChildren();
    delete $(id).dataset.options;
  }
  $("create-form").reset();
  $("query").value = $("token").value = $("queue-filter").value = "";
  $("toast").hidden = true;
  $("network").hidden = true;
  $("runner-warning").hidden = true;
  $("login-error").hidden = true;
  $("confirm-copy").textContent = "";
  $("confirm-action").onclick = null;
  $("scope").textContent = "等待登录";
  renderBudget();
  accounts.reset(message,bad);
  renderSystem();
  if (!$("login").open) $("login").showModal();
  window.ForgeInbox?.refresh(state);
  window.ForgeNavigation?.refresh({state,role:accessRole});
}

// Keep representation validators separate from the SSE change token. A
// summary and a detail can describe the same revision with different bytes.
async function resource(path, body, signal, cache) {
  // Page modules may request a refresh from their pageshow listeners.
  // Hold those reads behind reauthentication and never defer a write.
  const session = sessionID;
  if (restoring && (body || path!=="access/me")) {
    if (body || !(await restoring.check) || restoring || session!==sessionID) throw new Error("请等待会话重新验证。");
  }
  // Recheck at submission in case a confirmation or estimate outlived the
  // summary it was opened from. The server enforces the same restrictions.
  if (state?.restore_required && body && (["scan","scan/preview","scan/selected","sync","decide","goals/plan"].includes(path) ||
    path==="pause" && !body.paused || path==="batch" && ["retry","resume"].includes(body.action) ||
    path==="goals/queue" && body.action==="resume" ||
    /^tasks\/[^/]+\/review-retry$/.test(path))) {
    throw Object.assign(new Error("请先由管理员在看板核对还原记录。"),{status:409});
  }
  const headers = {Accept: "application/json"};
  if(cache?.etag && cache.data) headers["If-None-Match"]=cache.etag;
  if (token) headers.Authorization = "Bearer " + token;
  const timeout=AbortSignal.timeout(path==="scan" || path.startsWith("scan/") ? 235000 : body?135000:12000);
  const res = await fetch("/api/" + path, {
    headers: body ? {...headers, "Content-Type":"application/json"} : headers,
    method: body ? "POST" : "GET", body: body && JSON.stringify(body),
    signal: signal ? AbortSignal.any([signal,timeout]) : timeout, cache: "no-store", redirect:"error"
  });
  if (res.status === 401) {
    const reason="会话或令牌已失效，请重新登录。";
    if (session === sessionID) lock(token?reason:"",!!token,!!restoring && !sameStoredCredential());
    throw Object.assign(new Error(reason),{status:401});
  }
  const etag=res.headers.get("ETag") || "";
  const tag=res.headers.get("X-State-Tag") || "";
  if(res.status===304 && cache?.data && session===sessionID && etag && etag===cache.etag) {
    return {data:cache.data,etag,tag};
  }
  let data;
  try {
    data = await res.json();
  } catch {
    throw new Error("服务返回了无法解析的响应，状态码 " + res.status);
  }
  if (session !== sessionID) throw new Error("会话已结束");
  if (!res.ok) throw Object.assign(new Error(data.error || "请求失败，状态码 " + res.status),{
    status:res.status,scanScopeChanged:path==="scan" && res.headers.get("X-Scan-Scope")==="changed",
    planRejection:path==="goals/plan" && res.status===409 && data.code==="conflict" &&
      ["binding","request","unavailable"].includes(data.rejection)?data.rejection:undefined
  });
  return {data,etag,tag};
}
async function api(path, body, signal) {
  return (await resource(path,body,signal)).data;
}
window.pilotAPI = (path,body,signal) => api(path.replace(/^\/api\//,""),body,signal);
window.refreshPilot = async () => {
  // A cooldown or worker slot can change without a new dashboard revision.
  // Revalidate only this still-open detail on an explicit refresh.
  const current=detailRefreshButton() && detailCache;
  requestID++;
  await refresh();
  if (current && current===detailCache && detailHost().open && detailReady() && !mutating) await loadDetail();
};
function scanOptions() {
  const demo = {fixme:"修复标记 · 零额退款条件",missing_doc:"缺失文档 · 补充 Paid 注释",todo:"代码待办 · 修正负库存",duplicate:"重复代码 · 合并计价分支",missing_test:"缺失测试 · 补齐支付状态用例"};
  return (state?.scanners || []).filter(k => state.mode === "live" || demo[k])
    .map(k => [k,state.mode === "live" ? sources.get(k) : demo[k]]);
}

let accessRole = "", accessName = "", scopedAccess=false, reselectScan=false;
window.pilotCanOperate = () => accessRole==="admin" || accessRole==="operator";
window.pilotIsAdmin = () => accessRole==="admin";

function updateButtons() {
  const offline = !state || state.storage_fault || !$("network").hidden;
  const review=!!state?.restore_required;
  window.ForgeRestoreReview.update(state,offline || mutating);
  window.ForgePRIdentity.update();
  window.ForgeReviewRetry.update();
  window.ForgePublicationOverlap.update();
  for (const id of ["new","scan","pause"]) $(id).disabled = offline || mutating;
  const noRepos = !state?.repositories.length;
  const operate=window.pilotCanOperate();
  for (const id of ["new","scan","pause","toggle-batch"]) $(id).hidden = !operate;
  $("pause").hidden ||= scopedAccess;
  $("scope-notice").hidden = !scopedAccess;
  $("settings-open").hidden = $("access-open").hidden = $("schedules-open").hidden = !window.pilotIsAdmin();
  $("settings-open").disabled = !state || mutating;
  $("report-open").disabled = !state;
  $("goals-open").disabled = !state;
  $("knowledge-open").hidden=!operate || !state;
  $("knowledge-open").disabled=noRepos;
  $("new").disabled ||= noRepos;
  $("scan").disabled ||= review || noRepos || !scanOptions().length;
  $("pause").disabled ||= review;
  $("pause").title=review?"请先由管理员核对还原记录":"";
  $("scan").title = review ? $("pause").title : noRepos || !scanOptions().length ? "请先在系统设置中启用仓库和扫描来源" : "";
  refreshScanDialog();
  for (const button of document.querySelectorAll("#detail-actions [data-mutate],#batch-actions button")) {
    const guarded=review && (!button.dataset.action || ["retry","resume"].includes(button.dataset.action));
    button.disabled = guarded || offline || mutating || Boolean(button.closest("#detail-actions") && !detailReady());
    button.title=guarded ? $("pause").title : "";
  }
  window.ForgeTasks.update(offline || mutating,mutating);
  window.ForgeBulk.update(state,offline || mutating);
  $("environment").disabled = !state && !token;
  $("environment").title = token ? "运行环境与退出登录" : "查看运行环境";
  $("refresh").disabled = mutating;
  window.ForgeInbox?.refresh(state);
  window.ForgeNavigation?.refresh({state,role:accessRole});
  window.ForgeDiscovery?.refresh();
}

// The runner check has a separate lifecycle. A slow probe must not hold up
// rendering, and a working state API does not imply a healthy execution host.
async function probe(force = false) {
  if (!state || probing !== undefined || (!force && Date.now() - lastProbe < 2500)) return;
  const session = sessionID;
  probing = session;
  let result = "unknown";
  try {
    const res = await fetch("/readyz", {
      signal: AbortSignal.timeout(5000), credentials:"omit", cache:"no-store", redirect:"error"
    });
    if (res.status === 503) result = "unavailable";
    else if (res.ok && (await res.json()).status === "ok") result = "ok";
  } catch {
    // An unavailable readiness endpoint does not establish a runner outage.
  }
  if (session !== sessionID) return;
  probing = undefined;
  const changed=result!=="unknown" && knownReadiness && knownReadiness!==result;
  if (result!=="unknown") knownReadiness=result;
  readiness = result;
  lastProbe = Date.now();
  updateHealth();
  // Runner health can change independently of the task and summary tags.
  // Only revalidate the visible diagnosis on a confirmed transition.
  if (changed && !mutating && detailHost().open && $("queue-gate-refresh") && detailReady()) await loadDetail();
}

function updateHealth() {
  const unavailable = readiness === "unavailable";
  const connected = state && $("network").hidden;
  $("runner-warning").hidden = !connected || !unavailable || Boolean(state.storage_fault);
  $("environment").classList.toggle("unhealthy", unavailable);
  $("heartbeat").classList.toggle("unhealthy", Boolean(connected && unavailable));
  if (state) {
    $("dispatch").textContent = !connected ? "等待同步" : state.restore_required ? "等待还原核对" : unavailable ? "环境未就绪" :
      state.paused ? "调度已暂停" : state.running ? "正在执行任务" : "空闲待命";
  }
  if (state && detailHost().open) showDetail();
  if ($("system").open) renderSystem();
}

async function refresh(login = false) {
  if (restoring) return;
  if (!login && ($("login").open || mutating || pendingRead === requestID)) return;
  const id = ++requestID;
  pendingRead = id;
  try {
    const {data,tag,etag} = await resource(dashboardPath,undefined,undefined,
      login ? undefined : {data:state,etag:summaryTag});
    if (requestID !== id) return;
    if(data?.view!=="summary" || !tag || !etag) throw new Error("任务摘要不完整，请检查服务版本和反向代理响应头。");
    if (!accessRole || login) {
      const who=await api("access/me");
      if(requestID!==id) return;
      accessIdentity=JSON.stringify(who);
      accessRole=who.role;
      accessName=who.name;
      scopedAccess=who.scope==="selected";
      accounts.identity(who);
    }
    if (requestID !== id) return;
    stateTag=tag;
    summaryTag=etag;
    if(data!==state){
      if (data.restore_required && !state?.restore_required && $("confirm").open) $("confirm").close();
      state = {...data, tasks:data.tasks || [], repositories:data.repositories || []};
    }
    render();
    if (login) {
      try { sessionStorage.setItem(tokenKey, token); } catch {}
      $("login").close();
    }
    lastSync = Date.now();
    $("connection").textContent = "已同步 " + time(lastSync);
    $("heartbeat").className = "heartbeat online";
    $("network").hidden = true;
    probe();
    startEvents();
  } catch (e) {
    if (login && id===requestID) {
      token = "";
      $("login-error").textContent = e.message;
      $("login-error").hidden = false;
    } else if (requestID === id) {
      $("heartbeat").className = "heartbeat offline";
      $("connection").textContent = "未连接";
      $("network").textContent = "同步失败，将自动重试。" + e.message;
      $("network").hidden = false;
    }
  } finally {
    if (id === pendingRead) pendingRead = undefined;
    updateHealth();
    updateButtons();
    if (id === requestID) window.ForgeToday?.sync();
  }
}

async function post(path, body, success, onDone = () => {}, onError) {
  if (mutating) return;
  const session = sessionID;
  mutating = true;
  requestID++;
  updateButtons();
  try {
    const result = await api(path, body);
    if (session !== sessionID) return;
    onDone();
    notify(result.message || success);
  } catch (e) {
    if (session !== sessionID) return;
    if (onError) return onError(e);
    if (!$("login").open) notify(e.message, true);
  } finally {
    if (session === sessionID) {
      mutating = false;
      await refresh();
    }
  }
}

function options(id, choices, placeholder) {
  const select = $(id);
  if (placeholder) choices.unshift(["",placeholder]);
  const key = JSON.stringify(choices);
  if (select.dataset.options === key && select.options.length) return;
  const saved = select.value;
  select.replaceChildren(...choices.map(([value,label]) => new Option(label, value)));
  if (choices.some(([value]) => value === saved)) select.value = saved;
  select.dataset.options = key;
}

// Keep a vanished choice in memory only. In particular, never expose a
// removed repository or interpret its absence as permission to scan all.
function taskFilter(id, values) {
  const select=$(id), previous=missingFilters.get(id) || select.value;
  options(id,values.map(v=>[v,v]),"全部"+filterNames[id]);
  if (!previous || select.value) return;
  // A label's displayed spelling can change even while it still matches.
  if (id==="label-filter") {
    const equivalent=values.find(v=>v.toLowerCase()===previous.toLowerCase());
    if (equivalent) {
      select.value=equivalent;
      missingFilters.delete(id);
      return;
    }
  }
  missingFilters.set(id,previous);
  const missing=new Option("原"+filterNames[id]+"不可用，请重新选择","?");
  missing.disabled=true;
  select.prepend(missing);
  missing.selected=true;
}

function validPRQuota() {
  return Number.isSafeInteger(state?.today_prs) && state.today_prs>=0 &&
    Number.isSafeInteger(state.pr_limit) && state.pr_limit>0;
}
function waitsForPRSlot(t) {
  return t.pr_number===0 && !t.pr_url && !t.pr_identity && t.reserved_pr===false &&
    validPRQuota() && state.today_prs>=state.pr_limit;
}

function renderBudget() {
  const used=state?.spent_usd, limit=state?.budget_usd, progress=$("cost-progress");
  $("spent_usd").textContent=money(used);
  $("budget_usd").textContent=state ? "/ "+money(limit) : "";
  progress.hidden=!knownUSD(used) || !knownUSD(limit) || !limit;
  if (progress.hidden) {
    progress.removeAttribute("max");
    progress.removeAttribute("value");
  } else {
    progress.max=limit;
    progress.value=used;
  }
}

function render() {
  const {repositories, paused, mode, running, tasks} = state;
  const demo = mode === "demo";
  $("mode").textContent = demo ? "本地演示" : "正式环境";
  $("scope").textContent = repositories.length === 1 ? repositories[0] : `已连接 ${repositories.length} 个仓库`;
  $("footnote").textContent = demo
    ? "演示模式使用本地样例，模拟提交草稿 PR，不会写入 GitHub。"
    : "仅创建草稿 PR，请在 GitHub 上审核和合并。";
  const approvalMode=window.ForgeRepoPolicies.approvalMode(state,repositories);
  if (approvalMode==="manual") $("footnote").textContent += " 已启用发布前人工审批。";
  if (approvalMode==="mixed") $("footnote").textContent += " 部分仓库启用了发布前人工审批。";
  const awaiting = tasks.filter(t => t.status === "awaiting_approval").length;
  $("review-notice").hidden = !awaiting;
  $("review-count").textContent = awaiting + (state.restore_required ? " 个补丁等待审批，请先核对还原记录。" : " 个补丁等待审批，通过后才能发布。");
  if (!repositories.length) $("scope").textContent = "没有启用的仓库，请打开系统设置";
  $("pause-label").textContent = paused ? "恢复调度" : "暂停调度";
  $("pause").firstElementChild.outerHTML = icon(paused ? "play" : "pause");
  $("pause").classList.toggle("active", paused);
  $("pause-info").hidden = (!paused || !!state.restore_required) && !state.storage_fault;
  $("pause-info").textContent = state.storage_fault
    ? "任务记录写入失败。请检查服务日志和磁盘状态，修复后重启服务。"
    : "已暂停调度。正在执行的任务会继续运行，新任务将在恢复后开始。";
  document.querySelector(".workers").classList.toggle("busy", running > 0);
  $("running").textContent = running;
  $("workers").textContent = "/ " + state.workers;
  renderBudget();
  for (const [used, limit, id] of [
    ["today_tasks","daily_limit","tasks-progress"],
    ["today_prs","pr_limit","pr-progress"]
  ]) {
    if (used==="today_prs") {
      $(id).hidden=!validPRQuota();
      if ($(id).hidden) {
        $(used).textContent="—";
        $(limit).textContent="";
        $(id).removeAttribute("max");
        $(id).removeAttribute("value");
        continue;
      }
    }
    $(used).textContent = String(state[used]);
    $(limit).textContent = "/ " + String(state[limit]);
    $(id).max = state[limit];
    $(id).value = state[used];
  }
  const targetBefore = $("repo").value;
  options("repo", repositories.map(repo => [repo, repo]));
  // A hidden single-task draft survives the bulk dialog. Losing access to
  // its repository must not retarget that draft to the first remaining one.
  if (($("create").open || hasSingleDraft()) && !repositories.includes(targetBefore)) {
    clearTaskRepo();
  }
  if ($("create").open) updateApprovalHelp();
  taskFilter("repo-filter",[...new Set([...repositories,...tasks.map(t=>t.repo)])].sort());
  taskFilter("source-filter",[...new Set(tasks.map(source))].sort());
  const tags = new Map();
  for (const t of tasks) for (const tag of t.labels || []) tags.set(tag.toLowerCase(),tag);
  taskFilter("label-filter",[...tags.values()].sort());
  list();
}

function statusBadge(t, pending) {
  if (t.status==="queued" && t.paused) return '<span class="status queued task-paused" title="单项排队已暂停">已暂停</span>';
  if (t.status==="queued" && state.task_estimates?.[t.id]?.blocked)
    return '<span class="status queued" data-route-blocked title="路由与默认模型均超出本轮上限，任务仍在排队">路由超限</span>';
  const cls = processing.includes(t.status) ? "processing" : t.status;
  if (t.review_source_attempt>0 && t.status==="running") return '<span class="status processing">核对补丁</span>';
  if (pending && t.status==="running") {
    const action=t.pending_calls[0].stage==="plan" ? "规划中" : "编码中";
    return `<span class="status processing">${action}</span>`;
  }
  return `<span class="status ${esc(cls)}">${esc(labels.get(t.status) || t.status)}</span>`;
}

function pull(t, long = false) {
  const link = window.ForgePulls?.url(t);
  if (link) return `<a class="tag" target="_blank" rel="noopener noreferrer" href="${esc(link)}">${icon(long ? "external" : "pr")}${long ? "查看 PR " : ""}#${t.pr_number}</a>`;
  if (state.mode === "demo" && (t.pr_number || t.status === "pr_open")) {
    return `<span class="tag" title="模拟草稿 PR">${icon("pr")}模拟${t.pr_number ? " #" + esc(t.pr_number) : ""}</span>`;
  }
  return "—";
}

function row(t) {
  const href=window.ForgeTaskPage.taskURL(t.id);
  const ref=esc(t.id.slice(0,12));
  const idLink=href ? `<a class="code task-id-link" href="${esc(href)}" title="打开完整页面 · ${esc(t.id)}" aria-label="打开任务详情页 · ${esc(t.title)}">${ref}</a>` :
    `<span class="code" title="${esc(t.id)}">${ref}</span>`;
  return `<tr data-id="${esc(t.id)}">
    <td class="c-title"><div class="row-title">
      ${batching ? `<input type="checkbox" class="pick" aria-label="选择 ${esc(t.title)}" ${batchIDs.has(t.id)?"checked":""} ${state.actions[t.id]?.length?"":"disabled"}>` : ""}
      <button class="task-link" title="${esc(t.title)}">${esc(t.title)}</button></div>
      <div class="ref">${t.prioritized ? '<b>优先</b>' : ""}${idLink}· ${esc(source(t))}</div>
      ${window.ForgeTasks.chips(t.labels,2)}</td>
    <td class="c-repo"><span class="clip" title="${esc(t.repo)}">${esc(t.repo)}</span></td>
    <td class="c-status">${statusBadge(t)}</td>
    <td class="c-tries">${esc(t.attempt)} / ${esc(t.max_attempts)}</td>
    <td class="c-pr">${pull(t)}</td>
    <td class="c-updated" title="${timestamp(t.updated_at)}">${relative(t.updated_at)}</td>
    <td class="c-go">${icon("right")}</td>
  </tr>`;
}

// Approval and failure pages use the same task selection and pagination as
// the dashboard. Derive the header from that selection, never from a page of
// rows, a task detail cache, or a second request.
function focusedTaskStatus() {
  return groups[group][1]?.find(s=>s==="awaiting_approval" || s==="failed");
}

function taskPageContext(filtered) {
  const status=focusedTaskStatus();
  $("task-page-context").hidden=!status;
  if (!status) return;
  const approval=status==="awaiting_approval";
  const total=state.tasks.filter(t=>!t.archived && t.status===status).length;
  const count=filtered.length;
  const prs=filtered.filter(t=>t.pr_number>0).length;
  const extra=filtered.filter(t=>approval ? t.source==="issue" : t.attempt>1).length;
  let guide;
  if (approval) {
    guide="打开任务，核对代码变更和执行记录。";
    if (state.restore_required || state.storage_fault) guide+="当前暂不可审批。";
    else if (["admin","approver"].includes(accessRole)) {
      if (extra && state.mode==="live") guide+="审批前请对照原 Issue。";
      guide+="确认后可批准发布，或填写原因退回修改。";
    } else guide+="审批人或管理员可批准发布或退回修改。";
  } else {
    guide="打开任务查看失败原因和执行记录。";
    if (state.restore_required || state.storage_fault) guide+="当前暂不可重新执行。";
    else if (!window.pilotCanOperate()) guide+="需要重新执行时，请联系操作员或管理员。";
    else if (state.mode==="live") {
      if (prs) guide+="已有 PR 时请先核对原 PR。";
      guide+="重新执行可能产生新的模型费用。";
    } else guide+="可在详情中查看可用操作，演示任务不会产生模型费用。";
  }
  const text=(id,value)=>{
    const el=$("task-page-"+id);
    if (el.textContent!==String(value)) el.textContent=value;
  };
  text("title",approval?"待审批":"失败任务");
  text("count",count===total?`${count} 项`:`筛选后 ${count} / ${total} 项`);
  text("guide",guide);
  text("repos",new Set(filtered.map(t=>t.repo)).size);
  text("prs",prs);
  text("kind",approval?"来自 Issue":"尝试多次");
  text("extra",extra);
  $("task-page-points").hidden=!count;
  return {approval,total};
}

function taskPageEmpty({approval,total}) {
  const title=total?"没有匹配的任务":approval?"暂无待审批补丁":"暂无失败任务";
  const hint=total?"请更换关键词或调整筛选条件。":approval?
    "需要人工审批的补丁会显示在这里。":"已归档的失败任务可在「归档」中查看。";
  return `<div class="empty"><span>${icon(total?"search":approval?"file":"tasks")}</span>
    <h3>${title}</h3><p class="muted">${hint}</p>
    ${total?'<button class="btn" type="button" id="empty-action">清除筛选</button>':""}</div>`;
}

function missingFilterEmpty() {
  const names=Array.from(missingFilters.keys(),id=>filterNames[id]).join("、");
  return `<div class="empty"><span>${icon("filter")}</span>
    <h3 id="task-filter-warning">原${names}不可用，请重新选择</h3>
    <p class="muted" role="status">已保留原筛选范围。请重新选择${names}或清除筛选。</p>
    <div class="tools">
      <button class="btn" type="button" id="task-filter-reselect" aria-describedby="task-filter-warning">重新选择</button>
      <button class="btn" type="button" id="empty-action">清除筛选</button>
    </div></div>`;
}

window.addEventListener("forgepilot:route",event=>{
  const route=event.detail?.id;
  const status=route==="approvals"?"awaiting_approval":route==="failed"?"failed":"";
  if (!state || !status || focusedTaskStatus()===status) return;
  group=groups.findIndex(([,items])=>items?.includes(status));
  restartList();
});

function list() {
  if (!state) return;
  const query = $("query").value.trim().toLowerCase();
  const repo = $("repo-filter").value, origin = $("source-filter").value, sort = $("sort").value;
  const tag = $("label-filter").value.toLowerCase(), queue = $("queue-filter").value;
  $("toggle-filters").classList.toggle("active", Boolean(repo || origin || tag || queue || sort !== "created_at"));
  const matches = missingFilters.size ? [] : state.tasks.filter(t =>
    (!repo || t.repo === repo) && (!origin || source(t) === origin) &&
    (!tag || t.labels?.some(value=>value.toLowerCase()===tag)) &&
    (!queue || t.status==="queued" && Boolean(t.paused)===(queue==="paused")) &&
    (!query || [t.title,t.repo,t.id,t.pr_number,source(t),...(t.labels||[])].join(" ").toLowerCase().includes(query)));
  groups.forEach(([name, statuses], i) => {
    let tab = $("tabs").children[i];
    if (!tab) {
      tab = document.createElement("button");
      tab.className = "tab";
      tab.append(name,document.createElement("span"));
      tab.onclick = () => {group = i; restartList();};
      $("tabs").append(tab);
    }
    tab.setAttribute("aria-pressed", i === group);
    tab.firstElementChild.textContent = matches.filter(t => Boolean(t.archived)===(i===archivedTab) && (!statuses || statuses.includes(t.status))).length;
  });
  const statuses = groups[group][1];
  const filtered = matches.filter(t => Boolean(t.archived)===(group===archivedTab) && (!statuses || statuses.includes(t.status)))
    .sort((a,b) => Date.parse(b[sort]) - Date.parse(a[sort]));
  const count = filtered.length, pages = Math.ceil(count / PAGE_SIZE);
  const context = taskPageContext(filtered);
  page = Math.max(1,Math.min(page,pages));
  const start = (page-1)*PAGE_SIZE;
  const shown = filtered.slice(start, start+PAGE_SIZE);
  updateBatch(shown);
  const hasTasks = !!state.tasks.length;
  const onlyArchive = hasTasks && state.tasks.every(t=>t.archived) && group!==archivedTab;
  const markup = count ? `<table aria-label="任务">
    <thead><tr><th class="c-title">任务</th><th class="c-repo">仓库</th><th class="c-status">状态</th>
    <th class="c-tries">尝试次数</th><th class="c-pr">PR</th><th>更新时间</th><th class="c-go"></th></tr></thead>
    <tbody>${shown.map(row).join("")}</tbody>
  </table>` : missingFilters.size ? missingFilterEmpty() : context ? taskPageEmpty(context) : `<div class="empty"><span>${icon(hasTasks ? "search" : "scan")}</span>
    <h3>${onlyArchive ? "全部任务已归档" : hasTasks ? "没有匹配的任务" : state.restore_required ? "暂无任务" : "从第一次扫描开始"}</h3>
    <p class="muted">${onlyArchive ? "你可以恢复已归档的任务，或添加新任务。" : hasTasks ? "尝试更换关键词或调整筛选条件。" :
      state.restore_required ? "管理员完成还原核对后，才可扫描仓库。" :
      state.mode === "demo" ? "扫描样例仓库，查看任务从排队、验证到生成模拟 PR 的过程。" :
      "扫描已连接的仓库，或手动添加一个具体的修复任务。"}</p>
    <button class="btn" id="empty-action" ${!hasTasks && (state.restore_required || !window.pilotCanOperate() || !window.pilotIsAdmin() && (!state.repositories.length || !scanOptions().length)) ? "hidden":""}>${onlyArchive ? "查看归档" : hasTasks ? "清除筛选" : !state.repositories.length || !scanOptions().length ? "打开系统设置" : "扫描仓库"}</button></div>`;
  if (lastRows !== markup) {
    lastRows = markup;
    const focusPick = document.activeElement.matches(".pick");
    const focusedID = document.activeElement.closest("#rows tr")?.dataset.id;
    $("rows").innerHTML = markup;
    if (focusedID) Array.from($("rows").querySelectorAll("tr")).find(r => r.dataset.id === focusedID)?.querySelector(focusPick?".pick":"button")?.focus({preventScroll:true});
  }
  document.querySelector(".pager").hidden = !count;
  $("range").textContent = `${start+1}–${start+shown.length}，共 ${count} 项`;
  $("page").textContent = `${page} / ${pages}`;
  $("prev").disabled = page <= 1;
  $("next").disabled = page >= pages;
}

function updateBatch(shown) {
  $("batch").hidden = !batching;
  $("toggle-batch").setAttribute("aria-pressed",batching);
  if (!batching) return;
  for (const id of batchIDs) if (!shown.some(t => t.id===id)) batchIDs.delete(id);
  const eligible = shown.filter(t=>state.actions[t.id]?.length);
  const all=$("batch-all");
  all.checked=eligible.length>0 && eligible.every(t=>batchIDs.has(t.id));
  all.indeterminate=!!batchIDs.size && !all.checked;
  all.disabled=!eligible.length;
  all.onchange=()=>{
    batchIDs.clear();
    if (all.checked) eligible.forEach(t=>batchIDs.add(t.id));
    list();
  };
  $("batch-count").textContent="已选 "+batchIDs.size+" 项";
  const ids=Array.from(batchIDs);
  const actions=$("batch-actions");
  const available=Object.keys(actionNames).filter(a => ids.length && ids.every(id=>state.actions[id]?.includes(a)));
  const signature=JSON.stringify([ids,available]);
  if (signature===actions.dataset.render) return;
  actions.dataset.render=signature;
  actions.replaceChildren();
  if(!available.length) actions.textContent=ids.length?"当前选择没有共同操作":"勾选本页任务";
  for(const a of available) {
    const b=document.createElement("button");
    b.textContent=actionNames[a];
    b.dataset.action=a;
    b.className="btn"+(a==="cancel"?" danger":"");
    if (state.restore_required && ["retry","resume"].includes(a)) {
      b.disabled=true;
      b.title="请先由管理员核对还原记录";
    }
    b.onclick=()=>actOn(ids,a);
    actions.append(b);
  }
}
// Only the current detail response can describe an unfinished publication.
// Keep action availability entirely under the server's control.
const publicationNotes=new Map([
  ["ref",{
    detail:"本次提交已固定，任务分支和 PR 的写入结果尚未确认。",
    retry:"重新执行会先核对 GitHub，仍可能推送任务分支、创建或更新 PR。"
  }],
  ["create",{
    detail:"创建 PR 的请求可能已经发出，结果尚未确认。",
    retry:"重新执行只会查询 GitHub 上的 PR 状态，不会重发创建请求。"
  }],
  ["patch",{
    detail:"更新 PR 的请求可能已经发出，结果尚未确认。",
    retry:"重新执行只会查询 GitHub 上的 PR 状态，不会重发更新请求。"
  }],
  ["legacy",{
    detail:"旧版记录无法确认发布到了哪一步。",
    retry:"自动重放已锁定，请人工核对 GitHub 上的实际状态。"
  }]
]);
function actOn(ids,action,publication) {
  const repair=state.mode==="live" && ids.some(id=>state.tasks.find(t=>t.id===id)?.pr_number>0);
  const retryNote=repair ? "已有 PR 的任务会先核对原分支和提交。没有待发布补丁时，本次手动返修即使当前没有失败信号也可能调用模型并产生费用。仍需通过测试、审查和适用的发布审批。" : "任务将重新排队，实仓可能产生新的模型费用。";
  const note={archive:"归档后仍保留历史、费用和去重记录。",restore:"仅恢复显示，不会重新执行。",
    retry:publication?.retry || retryNote,cancel:"将停止执行和自动返修，保留已有费用与 PR。如需继续，请在原任务中重新执行。",
    pause:"仅暂停所选任务的调度。保留队列顺序和重试间隔，其他任务照常处理。",
    resume:"重新允许调度所选任务。仍需满足全局调度、仓库、依赖、限额与重试条件。",
    prioritize:"将选中的任务移至队首，仍受限额和重试间隔约束。"};
  const subject=ids.length===1 ? "“"+state.tasks.find(t=>t.id===ids[0]).title+"”" : ids.length+" 个任务";
  if (state.mode==="live" && ["retry","archive"].includes(action) && ids.some(id=>state.tasks.some(t=>t.id===id && t.status==="failed" && !t.pr_number))) {
    note[action]+=" 如有待重审的补丁，此操作将清除重审机会。";
  }
  ask(actionNames[action],"确认"+actionNames[action],subject+"。"+note[action],()=>
    post("batch",{ids,action},"任务已更新",()=>{
      batchIDs.clear();
      if(["archive","restore"].includes(action) && ids.includes(selected) && $("detail").open) $("detail").close();
    }));
}
$("toggle-batch").onclick=()=>{
  batching=!batching;
  batchIDs.clear();
  list();
};
$("batch-exit").onclick=()=>$("toggle-batch").click();
$("review-filter").onclick=()=>{
  reset();
  group=groups.findIndex(([,statuses])=>statuses?.includes("awaiting_approval"));
  restartList();
  $("tabs").children[group].scrollIntoView({block:"nearest",inline:"center"});
};

function restartList() {
  for (const id of missingFilters.keys()) {
    if ($(id).value==="?") continue;
    $(id).querySelector('option[disabled][value="?"]')?.remove();
    missingFilters.delete(id);
  }
  batchIDs.clear();
  page = 1;
  list();
}
function reset(keepStatus=false) {
  $("repo-filter").value = $("source-filter").value = $("query").value = $("label-filter").value = $("queue-filter").value = "";
  $("sort").value = "created_at";
  if (!keepStatus) group = 0;
  restartList();
}

function diffHTML(diff) {
  return diff.split("\n").map(line => {
    const cls = line.startsWith("@@") ? "hunk" : line.startsWith("-") ? "minus" :
      line.startsWith("+") ? "plus" : "";
    return `<span class="${cls}">${esc(line) || " "}</span>`;
  }).join("");
}

function hasGoalParents(t) {
  return state.mode==="live" && !state.restore_required && state.repositories.includes(t.repo) &&
    t.base && t.branch && t.source==="goal" && t.goal_id && Array.isArray(t.depends_on) && t.depends_on.length>0;
}

function goalContextPanel(t) {
  if (!hasGoalParents(t) || !t.goal_context) return "";
  const {limit,dependencies,completed,candidates,paths}=t.goal_context;
  // Use only the authorized detail projection. The board's related tasks
  // and prior diffs cannot establish which files are eligible now.
  if (![limit,dependencies,completed,candidates].every(Number.isSafeInteger) ||
      limit<1 || limit>8 || dependencies!==t.depends_on.length || completed<0 || completed>dependencies ||
      candidates<0 || !completed && candidates>0 || !Array.isArray(paths) || paths.length!==Math.min(limit,candidates) ||
      new Set(paths).size!==paths.length || paths.some(p=>typeof p!=="string" || !p)) return "";
  const title=candidates ? `候选 ${candidates} 个 · 上限 ${limit} 个` : `暂无候选 · 上限 ${limit} 个`;
  const note=candidates ? "路径来自合并记录。规划和编码仅在相关性评分相同时优先选择，实际只读取当前快照。文件已删除或不可用时会从其余候选中补选。" :
    completed ? "已合并的任务暂无符合身份和路径授权要求的文件。" : "直接前置任务合并后，符合条件的文件会列在这里。";
  return `<section id="goal-context" aria-labelledby="goal-context-title">
    <div class="gc-heading"><h4 id="goal-context-title">${icon("file")}前置任务文件</h4>
      <span>直接前置任务已合并 ${completed} / ${dependencies}</span>
    </div>
    <strong id="goal-context-count">${title}</strong>
    ${paths.length ? `<ol aria-label="优先考虑的候选路径" tabindex="0">${paths.map(p=>
      `<li><bdi>${esc(p)}</bdi></li>`).join("")}</ol>` : ""}
    <p>${note}</p>
    <p>实际数量受上下文窗口限制，如有纳入可在 Agent 调用中查看。独立审查和重审不使用此设置。</p>
  </section>`;
}

function callDuration(ms) {
  if (!Number.isSafeInteger(ms) || ms<0) return "耗时未知";
  return ms<1000 ? ms+" 毫秒" : (ms/1000).toLocaleString("zh-CN",{maximumFractionDigits:3})+" 秒";
}
// Match the Token page in both the task log and the per-attempt detail.
// A reported zero is a valid cache split only alongside positive input.
function callUsage(item) {
  const u=item.usage||{}, input=u.prompt_tokens||0, output=u.completion_tokens||0;
  const read=u.cache_read_tokens??0, write=u.cache_write_tokens??0;
  const split=(u.cache_read_tokens!=null || u.cache_write_tokens!=null) &&
    Number.isSafeInteger(read) && read>=0 && Number.isSafeInteger(write) && write>=0 && read+write<=input;
  const cache=!input?"":split?
    `缓存读取 ${read}、写入 ${write}，合计 ${preciseMoney((item.cache_read_usd||0)+(item.cache_write_usd||0))}`:
    "缓存拆分未记录";
  return {input,output,recorded:input>0 || output>0,cache};
}
function callContextFiles(item) {
  const n=item.goal_context_files;
  return ["plan","code"].includes(item.stage) && Number.isInteger(n) && n>0 && n<=8 ? "请求含前置文件 "+n+" 个" : "";
}
function taskUsage(task) {
  if(!window.ForgeTokenData?.taskTotals) return "";
  const panel=body=>`<section id="task-usage" aria-labelledby="task-usage-title">
    <h4 id="task-usage-title">留存 Token</h4>${body}</section>`;
  let summary;
  try {
    summary=window.ForgeTokenData.taskTotals(task,state);
  } catch(error) {
    if(error!==window.ForgeReportData.malformed) throw error;
    return panel("<p>调用数据不完整，暂时无法汇总。请核对下方调用记录。</p>");
  }
  if(!summary) return "";
  const {retained:m,capped,omitted,mismatch}=summary;
  const booked=preciseMoney(task.cost_usd);
  const skipped=omitted?omitted+" 次调用的时间或状态无法核对，未计入汇总。":"";
  if(!m.calls) return panel(`<p>累计费用 ${esc(booked)}。${skipped || "无留存调用。"}无法还原 Token 用量。</p>`);
  const number=n=>n.toLocaleString("en-US");
  const value=field=>m.reported?number(m[field]):"—";
  const coverage=[`用量已记录 ${m.reported} / ${m.calls} 次`];
  if(m.reported) coverage.push(`缓存拆分 ${m.cacheReported} / ${m.reported} 次`);
  if(m.cacheReported) coverage.push("缓存已计入输入");
  const cost=["留存费用 "+preciseMoney(m.cost)];
  if(m.missing) cost.push(m.missing+" 次用量未记录");
  if(m.estimated) cost.push(m.estimated+" 次含估算");
  const note=(m.estimatedCallTokens?"合计含估算用量。":"")+
    (m.invalidCache?m.invalidCache+" 次缓存拆分无效。":"")+
    (capped?"已达留存上限，可能有更早的调用。":"")+skipped+
    (mismatch?`累计费用 ${booked}，比留存费用${task.cost_usd>m.cost?"多":"少"} ${preciseMoney(Math.abs(task.cost_usd-m.cost))}。`:"");
  return panel(`<dl>
    <div><dt>合计</dt><dd id="task-usage-total">${value("total")}</dd></div>
    <div><dt>输入</dt><dd id="task-usage-input">${value("input")}</dd></div>
    <div><dt>输出</dt><dd id="task-usage-output">${value("output")}</dd></div>
    <div><dt>缓存读 / 写</dt><dd id="task-usage-cache">${m.cacheReported?number(m.read)+" / "+number(m.write):"—"}</dd></div>
  </dl><p>${coverage.join(" · ")}</p><p>${esc(cost.join(" · "))}</p>
  ${note?`<p class="usage-note">${esc(note)}</p>`:""}`);
}
function agentHistory(task) {
  if(!task.agent_calls?.length) return "";
  const status={ok:"成功",failed:"失败",simulated:"模拟"};
  const stage={plan:"规划",code:"编码",review:"审查"};
  const items=task.agent_calls.slice().reverse().map(item=>{
    const demo=item.status==="simulated";
    const rejected=window.ForgeReportData.reviewRejected(item,state.mode);
    const retry=Number.isInteger(item.rate_limit_retries) && item.rate_limit_retries>0 ?
      ` · 限流重试 ${item.rate_limit_retries} 次` : "";
    const context=!demo && hasGoalParents(task) && callContextFiles(item);
    const files=context ? `<span class="gc-packed">${context}</span>` : "";
    const {input,output,recorded,cache}=callUsage(item);
    const tokens=recorded?`${input} 输入${cache?"（"+cache+"）":""} · ${output} 输出`:"用量未记录";
    const cost=demo?"离线演示":item.estimated && !recorded ?
      `用量未知 · 按预留额估算 ${preciseMoney(item.cost_usd)}，请核对账单` :
      `${item.estimated?"含估算 · ":""}${tokens} · ${preciseMoney(item.cost_usd)} · ${callDuration(item.duration_ms)}`;
    return `<li><div><b>${esc(item.name)}${item.fallback?" · 备用":""}</b><span>第 ${item.attempt} 次 · ${stage[item.stage]||"执行"}</span>
      <strong class="${rejected?"call-rejected":item.status==="failed"?"call-failed":""}">${rejected?"要求修改":status[item.status]||"—"}</strong></div>
      <code>${esc(item.provider)} / ${esc(item.model)}</code>
      <small>${esc(cost)}${retry}</small>${files}</li>`;
  });
  return `<section><h4>Agent 调用 · 最近 ${items.length} 次</h4><ol class="agent-log">${items.join("")}</ol></section>`;
}

let detailRequest, detailCache, detailFailure;
function detailRefreshButton() {
  return $("queue-gate-refresh") || $("pending-calls-refresh");
}
function clearDetail() {
  window.ForgeTaskPage.links();
  detailHost().dispatchEvent(new Event("forgepilot:clear-detail"));
  window.ForgePRIdentity.close();
  detailRequest?.abort();
  detailRequest=detailCache=detailFailure=lastDetail=undefined;
  $("detail-body").replaceChildren();
  $("detail-actions").replaceChildren();
  detailHost().removeAttribute("aria-busy");
}
function detailReady() {
  return Boolean(!detailRequest && detailCache && detailCache.data.id===selected && detailCache.tag===stateTag);
}
async function refreshAfterPRIdentity(id) {
  // An identity is a detail-only field. Discard the old representation even
  // when neither the task's visible status nor the table rows changed.
  if (selected===id && detailHost().open && detailCache?.data.pr_identity==="legacy") {
    clearDetail();
    detailMessage();
  }
  await window.refreshPilot();
}
function detailMessage(error) {
  window.ForgeTaskPage.links();
  // A failed revalidation must also discard any open execution history.
  const historyVisible=detailHost().classList.contains("show-attempts");
  if (historyVisible) detailHost().dispatchEvent(new Event("forgepilot:clear-detail"));
  const area=$("detail-body");
  $("detail-actions").replaceChildren();
  area.replaceChildren();
  const msg=document.createElement("p");
  msg.setAttribute("role",error?"alert":"status");
  if (error && $("task-detail-page").open) msg.id="task-page-error";
  msg.className=error?"error":"muted";
  msg.textContent=error || "正在读取任务详情…";
  area.append(msg);
  if(error) {
    const retry=document.createElement("button");
    retry.className="btn";
    retry.id="detail-retry";
    retry.textContent="重新读取";
    retry.onclick=async()=>{
      const id=selected;
      retry.disabled=true;
      if ($("task-detail-page").open) await window.refreshPilot();
      if (selected!==id || !retry.isConnected) return;
      detailFailure=undefined;
      showDetail();
    };
    area.append(retry);
    if (historyVisible) retry.focus({preventScroll:true});
    return;
  }
  const skeleton=document.createElement("div");
  skeleton.className="detail-skeleton";
  skeleton.setAttribute("aria-hidden","true");
  area.append(skeleton);
}
function showDetail() {
  if (!state?.tasks.some(t=>t.id===selected)) {
    if (!$("task-detail-page").open) return $("detail").close();
    if (detailFailure!==stateTag) {
      clearDetail();
      detailFailure=stateTag;
      detailMessage("任务不存在或当前账号没有访问权限。");
    }
    return;
  }
  if (detailReady()) return paintDetail(detailCache.data);
  if (detailRequest || detailFailure===stateTag) return;
  loadDetail();
}
async function loadDetail() {
  const id=selected, at=stateTag, controller=new AbortController();
  detailRequest=controller;
  window.ForgeReviewRetry.update();
  detailHost().setAttribute("aria-busy","true");
  if (!detailCache) detailMessage();
  const toolbar=$("detail-body").querySelector(".task-tools");
  if (toolbar) toolbar.inert=true;
  const reload=detailRefreshButton();
  reload?.setAttribute("aria-disabled","true");
  for(const button of document.querySelectorAll("#detail-actions [data-mutate]")) button.disabled=true;
  const stillOpen=()=>controller===detailRequest && detailHost().open && selected===id;
  try {
    const next=await resource("tasks/"+encodeURIComponent(id),undefined,controller.signal,detailCache);
    if (!stillOpen()) return;
    if (next.data?.id!==id || !next.tag || !next.etag || !next.data.status || !next.data.repo ||
        !Object.hasOwn(next.data,"base") || !Object.hasOwn(next.data,"branch")) {
      throw new Error("任务详情不完整，无法执行操作。");
    }
    detailCache=next;
    detailFailure=undefined;
    // The task may have changed during the summary fetch. Never attach
    // approval controls to a patch from a different revision.
    if (next.tag!==stateTag && at===stateTag) await refresh();
  } catch (err) {
    if (!stillOpen()) return;
    detailCache=lastDetail=undefined;
    detailFailure=at;
    detailMessage([403,404].includes(err.status) ? "任务不存在或当前账号没有访问权限。" : err.message);
  } finally {
    if (stillOpen()) {
      detailRequest=undefined;
      if (toolbar) toolbar.inert=false;
      reload?.removeAttribute("aria-disabled");
      detailHost().removeAttribute("aria-busy");
      if (detailReady()) paintDetail(detailCache.data);
      else if (at!==stateTag) showDetail();
      else if (!detailFailure) {
        detailFailure=at;
        detailCache=lastDetail=undefined;
        detailMessage("任务已变化，请刷新看板后重新读取。");
      }
      updateButtons();
    }
  }
}
// The scheduler reports its first gate. Never interpret these codes as
// authorization to offer actions or extrapolate a dispatch time.
const queueReasons=new Map([
  ["storage","任务记录写入失败。请检查磁盘和服务日志，修复后重启服务。"],
  ["runner","等待执行环境恢复。请检查执行器连接和服务日志。"],
  ["restore","等待管理员核对还原记录。核对后还需恢复调度。"],
  ["paused","调度已暂停。恢复调度后才会继续派发。"],
  ["workers","执行器已占满，等待其他任务释放名额。"],
  ["task_paused","此任务已单独暂停。请在任务操作中选择「恢复排队」。"],
  ["identity","等待部署管理员核对旧 PR 的数字身份。"],
  ["repo_disabled","仓库已停用或移除。请核对部署配置和仓库启用状态。"],
  ["finishing","上次执行正在收尾，等待资源释放。"],
  ["dependencies","等待前置任务完成。可在「长期目标」查看仍需合并的步骤。"],
  ["files","相关文件正被其他任务占用，等待文件释放。"],
  ["goal","目标中有内容超出当前可见范围。请核对长期目标与仓库路径范围。"],
  ["pr_limit","今日新 PR 名额已用完，等待 UTC 零点重置或名额恢复。"],
  ["review","重审补丁或授权已失效。调度时会复核，请重新核对重审授权。"],
  ["route","本轮所需费用超过路由上限。请核对模型路由和角色设置。"],
  ["repo_workers","仓库执行器已占满，等待同仓库任务释放名额。"],
  ["repo_budget","仓库可用预算不足。请核对每日预算和预留，未单独设置时继承全局额度。"],
  ["budget","今日全局可用预算不足，等待预留释放或 UTC 零点重置。"],
  ["policy","无法应用仓库工作流。请检查角色指令和提示词模板配置。"],
  ["role_budget","角色每日额度不足。请在「模型与预算」核对角色用量和预留。"],
  ["ready","当前满足派发条件，仍需等待调度。实际派发时会再次检查。"]
]);
function queueReason(task,roleNote) {
  if (task.status!=="queued" || state.mode!=="live" || !window.pilotIsAdmin() || scopedAccess) return "";
  const gate=task.queue_gate;
  if (gate==="role_budget" && roleNote) return roleNote;
  if (gate==="ready" && window.ForgeDispatchPlan.contextBlocked(task)) {
    return "队列当前满足派发条件，但上下文不足。建议先暂停排队，再调整设置。";
  }
  if (gate!=="github" && gate!=="backoff") return queueReasons.get(gate) || "";
  const github=gate==="github";
  const label=github ? "GitHub 限流" : "等待重试间隔结束";
  const raw=github ? task.github_retry_at : task.next_run;
  const stamp=typeof raw==="string" && raw.length<=30 &&
    /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.\d{1,9})?Z$/.exec(raw);
  const until=stamp && stamp[0]===raw ? Date.parse(raw) : NaN;
  if (!Number.isFinite(until) || new Date(until).toISOString().slice(0,19)!==stamp[1]) return label+"，请稍后刷新排队原因。";
  if (until<=Date.now()) return (github ? "上次记录的 GitHub 限流时间已到" : "上次记录的重试时间已到")+"，请刷新排队原因。";
  return label+(github ? "，预计等待至 " : "，下次尝试不早于 ")+stamp[1].replace("T"," ")+" UTC。";
}
function paintDetail(task) {
  window.ForgeTaskPage.links(task.id);
  const repoLimits=state.repo_limits?.[task.repo];
  const identity=window.ForgePRIdentity.summary(task);
  const reviewRetry=window.ForgeReviewRetry.panel(task);
  const overlap=window.ForgePublicationOverlap.summary(task);
  const quota=overlap.blocked ? "" : window.ForgePublicationOverlap.quotaNotice(task);
  let publication=publicationNotes.get(task.publication_stage);
  if (state.mode==="live" && task.source==="issue" && task.publication_stage==="ref") {
    publication={...publication,
      retry:"重新执行会先核对 GitHub。推送分支和准备创建或更新 PR 前会分别复核 Issue 授权。已写入的内容不会自动撤回。"};
  }
  const hasJournal=Boolean(publication || task.journal_digest);
  const estimate=state.task_estimates?.[task.id];
  const attemptUSD=estimate?.attempt_usd ?? state.attempt_usd;
  const role=task.status==="queued" && !hasJournal && state.mode==="live" && window.pilotIsAdmin() && !scopedAccess && typeof task.role_budget_slot==="string" ?
    window.ForgeAllowance.label(task.role_budget_slot) : "";
  const roleNote=role ? "按当前预估，「"+role+"」的今日额度不足。可在「模型与预算」核对预留和用量。" : "";
  const reason=queueReason(task,roleNote);
  const insufficient=window.ForgeAllowance.insufficient;
  const pendingParents=(task.depends_on||[]).map(id=>state.tasks.find(t=>t.id===id)).filter(t=>t && t.status!=="merged" && !(state.mode==="demo" && t.status==="pr_open"));
  const waiting = reason || (task.status === "queued" ? state.storage_fault ? "任务记录写入失败" :
    state.restore_required ? "等待管理员核对还原记录并恢复调度" :
    identity.legacy ? "等待部署管理员核对旧 PR 的数字身份" :
    task.paused ? "此任务已单独暂停。恢复排队后才会参与调度。" :
    !state.repositories.includes(task.repo) ? "仓库已停用或移除" :
    readiness === "unavailable" ? "等待执行环境恢复" :
    state.paused ? "调度已暂停" :
    pendingParents.length ? "等待前置任务完成 · "+pendingParents.map(t=>t.title).join("、") :
    estimate?.blocked ? "本轮所需费用超过路由上限，请管理员核对模型路由和角色设置。" :
    repoLimits && repoLimits.running>=repoLimits.workers ? "仓库执行器已占满" :
    repoLimits && !hasJournal && insufficient(repoLimits.spent_usd,repoLimits.reserved_usd,attemptUSD,repoLimits.daily_usd) ? "仓库可用预算不足" :
    new Date(task.next_run) > new Date() ? "下次尝试 " + timestamp(task.next_run) :
    waitsForPRSlot(task) ? "今日新 PR 名额已用完，等待 UTC 零点重置或名额恢复" :
    !hasJournal && insufficient(state.spent_usd,state.reserved_usd,attemptUSD,state.budget_usd) ? "今日可用预算不足，等待预留释放或 UTC 零点重置" :
    roleNote || "等待执行器或相关文件空闲" : "");
  const key = JSON.stringify([task,reason,waiting,roleNote,quota,state.actions[task.id],state.repositories,estimate,state.restore_required,state.mode,state.day]);
  if (key === lastDetail) return;
  lastDetail = key;
  const t = task;
  const canCheckFailed = t.status==="failed" && t.can_check_failed_pr===true && t.pr_identity==="verified" &&
    state.mode==="live" && !state.restore_required && window.pilotCanOperate() && state.repositories.includes(t.repo);
  const container = $("detail-body");
  const focused = detailHost().contains(document.activeElement) ? document.activeElement : null;
  const scroll = container.scrollTop;
  const expanded = $("task-diff")?.open ?? true;
  const plan = window.ForgeDispatchPlan.panel(t, $("dispatch-plan")?.open);
  const pending = window.ForgePendingCalls.panel(t);
  const logs = (t.logs || []).map(entry =>
    `<li><time title="${timestamp(entry.time)}">${time(entry.time)}</time><span>${esc(entry.message)}</span></li>`);
  const section = (heading, content) => content ?
    `<section><h4>${heading}</h4><div class="text">${esc(content)}</div></section>` : "";
  container.innerHTML = `
    <div>${statusBadge(t,pending)}<div class="ref code">${esc(t.id)}</div></div>
    <h3>${esc(t.title)}</h3>
    ${window.ForgeTasks.chips(t.labels)}
    ${state.restore_required && t.status!=="queued" ? '<p class="banner">等待管理员核对还原记录，暂不可审批、重新执行或同步 PR。</p>' : ""}
    ${identity.note || ""}
    ${publication ? `<section id="publication-note" class="banner" aria-labelledby="publication-title">
      <h4 id="publication-title">${icon("pr")}GitHub 发布待核对</h4>
      <p>${publication.detail}${publication.retry}</p>
      <p>请在 GitHub 按任务分支查找 PR（包括已关闭或已合并的 PR），核对目标分支、最新提交和代码变更。确认前请勿复制任务或手动重复提交。</p>
    </section>` : ""}
    ${t.error ? `<p class="error">${esc(t.error)}</p>` : ""}
    ${canCheckFailed ? '<p id="failed-pr-note" class="muted">核对原 PR 只读取 GitHub 状态。若已合并或关闭，将更新本地任务。仍开放则保留失败原因，不会启动返修。</p>' : ""}
    ${reviewRetry}
    <dl class="meta">
      <dt>目标仓库</dt><dd class="code">${esc(t.repo)}</dd>
      <dt>目标分支</dt><dd class="code">${esc(t.base)}</dd>
      <dt>任务分支</dt><dd class="code">${esc(t.branch || "—")}</dd>
      <dt>来源</dt><dd>${esc(source(t))}</dd>
      <dt>尝试次数</dt><dd>${esc(t.attempt)} / ${esc(t.max_attempts)}</dd>
      <dt>累计费用</dt><dd>${esc(preciseMoney(t.cost_usd))}${t.agent_calls?.some(c=>c.estimated)?" · 含估算":""}</dd>
      <dt>创建时间</dt><dd>${timestamp(t.created_at)}</dd>
      <dt>更新时间</dt><dd>${timestamp(t.updated_at)}</dd>
      <dt>合并请求</dt><dd>${pull(t,true)}${identity.badge || ""}</dd>
    </dl>
    ${window.ForgeIssueSource.render(t)}
    ${pending}
    ${overlap.note || ""}
    ${quota ? `<p id="approval-quota" class="banner" role="status">${esc(quota)}</p>` : ""}
    ${reason ? `<section id="queue-gate" aria-labelledby="queue-gate-title">
      <div><h4 id="queue-gate-title">排队原因</h4>
        <button type="button" class="plain" id="queue-gate-refresh" aria-label="刷新排队原因">${icon("refresh")}刷新</button></div>
      <div class="text" role="status">${esc(reason)}</div>
      ${roleNote && !estimate && roleNote!==reason ? `<p class="muted">${esc(roleNote)}</p>` : ""}
    </section>` : section("排队原因",waiting)}
    ${t.manual_repair ? section("手动返修","本次派发会先核对原 PR。即使失败信号已消失，仍可按人工要求返修。已关闭、合并或分支变更时停止。") : ""}
    ${plan ? plan+(roleNote && estimate && waiting!==roleNote ? `<p class="muted">${esc(roleNote)}</p>` : "") :
      estimate ? section("模型路由与预留",hasJournal ? "已有发布记录，无需重新调用模型" :
      window.ForgeAgents.describeRoute(estimate,preciseMoney)+(estimate.blocked?" · 默认角色需 ":" · 预计预留 ")+preciseMoney(attemptUSD)+
      (roleNote && waiting!==roleNote ? "\n"+roleNote : "")) : ""}
    ${window.pilotCanOperate() ? `<div class="task-tools">
      <button class="btn" id="attempts-open" type="button">执行历史</button>
      <button class="btn" id="task-open-logs" type="button">运行日志</button>
      <button class="btn" id="task-copy" type="button" aria-haspopup="dialog">复制为新任务</button>
      ${t.archived ? '<small class="muted">恢复归档后可编辑标签</small>' : '<button class="btn" id="task-labels-edit" type="button" aria-haspopup="dialog">编辑标签</button>'}
    </div>` : ""}
    ${goalContextPanel(t)}
    ${section("任务描述",t.description)}
    ${section("改动摘要",t.summary)}
    ${section("反馈",t.feedback)}
    ${t.files?.length ? `<section><h4>相关文件</h4>${t.files.map(f =>
      `<div class="file-link">${icon("file")}${esc(f)}</div>`).join("")}</section>` : ""}
    ${t.diff ? `<details id="task-diff" ${expanded ? "open" : ""}><summary id="task-diff-summary">代码变更</summary><pre>${diffHTML(t.diff)}</pre></details>` : ""}
    ${taskUsage(t)}
    ${agentHistory(t)}
    <section><h4>执行记录</h4>${logs.length ? `<ol class="steps">${logs.join("")}</ol>` : '<div class="text muted">暂无执行记录</div>'}</section>
  `;
  window.ForgeTaskPage.arrange();
  if (window.pilotCanOperate()) window.ForgeAttempts?.bind(t.id);
  const reload=detailRefreshButton();
  if (reload) reload.onclick=()=>{
    if (detailReady() && !mutating) loadDetail();
  };
  if ($("task-open-logs")) $("task-open-logs").onclick=()=>{
    if (!detailReady()) return;
    if ($("detail").open) $("detail").close();
    window.ForgeNavigation.open("logs",t.id);
  };
  window.ForgeTasks.bind(t);
  window.ForgeReviewRetry.update();
  container.scrollTop = scroll;
  const footer = $("detail-actions");
  footer.replaceChildren();
  function control(text,run,style="") {
    const b=document.createElement("button");
    b.textContent=text;
    b.className="btn "+style;
    b.dataset.mutate="";
    b.onclick=run;
    footer.append(b);
    return b;
  }
  for (const action of window.pilotCanOperate() ? state.actions[t.id] || [] : []) {
    if (identity.legacy && action==="retry") continue;
    control(actionNames[action],()=>actOn([t.id],action,publication),action==="cancel"?"danger":action==="retry" && !reviewRetry?"primary":"").dataset.action=action;
  }
  const canWatch=t.status==="cancelled" && t.pr_url && t.head && state.actions[t.id]?.includes("retry");
  if (canCheckFailed) {
    const check=control("核对原 PR",()=>post("sync",{id:t.id,check_failed:true},"已核对原 PR"));
    check.id="failed-pr-check";
    check.setAttribute("aria-describedby","failed-pr-note");
  }
  if (!identity.legacy && window.pilotCanOperate() && (t.status==="pr_open" || canWatch) && t.pr_number && state.repositories.includes(t.repo)) {
    control("同步 PR",()=>post("sync",{id:t.id},"已同步"));
  }
  if (t.status==="awaiting_approval" && ["admin","approver"].includes(accessRole)) {
    control("退回修改",()=>window.ForgePublicationOverlap.decide(t,false),"danger");
    if(!identity.legacy && !overlap.blocked && t.approval_id && t.diff && state.repositories.includes(t.repo)) {
      const approve=control("批准发布",()=>window.ForgePublicationOverlap.decide(t,true),"primary");
      if (quota) approve.setAttribute("aria-describedby","approval-quota");
    }
  }
  const close = document.createElement("button");
  close.className = "btn";
  const fullPage=$("task-detail-page").open;
  close.textContent = fullPage ? $("task-page-back").textContent : "关闭";
  close.onclick = fullPage ? window.ForgeTaskPage.board : () => $("detail").close();
  if (!fullPage || footer.children.length) footer.append(close);
  if (focused?.closest(".task-tools,#review-retry,#queue-gate,#pending-calls,#dispatch-plan,#task-diff") && focused.id) {
    ($(focused.id) || detailRefreshButton() || (fullPage ? $("task-page-back") : close)).focus({preventScroll:true});
  } else if (focused?.dataset.action) {
    const action = focused.dataset.action;
    const next = action==="pause" ? "resume" : action==="resume" ? "pause" : "";
    const target = [...footer.children].find(el=>el.dataset.action===action || el.dataset.action===next);
    (target || close).focus({preventScroll:true});
  }
}

$("confirm").addEventListener("close",()=>{
  // A close event may arrive after the next confirmation has opened.
  if (!$("confirm").open) {
    $("confirm-action").onclick=null;
    $("confirm-copy").textContent="";
  }
});
function ask(title, action, text, confirm, scan = false) {
  window.ForgePublicationOverlap.reset();
  $("confirm-title").textContent = title;
  $("confirm-copy").textContent = text;
  $("confirm-action").textContent = action;
  $("scan-choices").hidden = !scan;
  $("scan-preview-link").hidden = !scan;
  $("scan-warning").hidden = true;
  $("scan-repos").hidden = !scan || state.mode === "demo" && !scopedAccess;
  $("reject-reason").hidden = true;
  $("confirm-action").disabled = false;
  $("feedback").value = "";
  $("feedback").oninput = null;
  $("scan-source").value = "";
  $("confirm-action").onclick = () => {
    if (scan && !refreshScanDialog()) return;
    $("confirm").close();
    confirm();
  };
  $("confirm").showModal();
}

$("rows").onclick = event => {
  if (event.target.closest("a")) return;
  if (event.target.closest("#task-filter-reselect")) {
    if ($("filters").hidden) $("toggle-filters").click();
    $(missingFilters.keys().next().value).focus();
    return;
  }
  if (event.target.closest("#empty-action")) {
    if (missingFilters.size) {
      reset(true);
      $("toggle-filters").focus();
      return;
    }
    if (focusedTaskStatus()) return reset(true);
    if(!state.tasks.length) return $($("scan").disabled?"settings-open":"scan").click();
    const archive=group!==archivedTab && state.tasks.every(t=>t.archived);
    reset();
    if(archive) $("tabs").children[archivedTab].click();
    return;
  }
  const row = event.target.closest("tr[data-id]");
  if (!row) return;
  if (event.target.matches(".pick")) {
    const id=row.dataset.id;
    if (event.target.checked) batchIDs.add(id); else batchIDs.delete(id);
    list();
    return;
  }
  window.openPilotTask(row.dataset.id);
};
window.openPilotTask = id => {
  if (!state?.tasks.some(t=>t.id===id)) return;
  if ($("task-detail-page").open) return window.ForgeNavigation.open("tasks/"+id);
  clearDetail();
  selected = id;
  $("detail").showModal();
  showDetail();
  updateButtons();
  $("detail-body").scrollTop = 0;
};

function renderSystem() {
  const roleNames={admin:"管理员",operator:"操作员",approver:"审批人员",viewer:"只读"};
  $("sys-user").textContent = accessName ? (accessName===roleNames[accessRole]?accessName:accessName+" · "+roleNames[accessRole]) : "未登录";
  const connected = state && $("network").hidden;
  const runner = connected ? readiness : "unknown";
  $("sys-connection").className = connected ? "good" : "bad";
  $("sys-connection").textContent = (connected ? "已连接" : "未连接") +
    (lastSync ? " · 最近同步 " + time(lastSync) : "");
  $("sys-ready").className = runner === "ok" ? "good" : runner === "unavailable" ? "bad" : "";
  $("sys-ready").textContent = runner === "ok" ? "已就绪" : runner === "unavailable" ?
    "暂不可用，请检查服务日志和执行器连接" : runner === "unknown" ? "未能确认" : "检查中";
  $("logout").hidden = !token;
  $("sys-mode").textContent = state ? $("mode").textContent : "—";
  const dispatch = state?.paused ? "已暂停" : runner === "unavailable" ? "等待恢复" : "运行中";
  $("sys-dispatch").textContent = state ?
    dispatch + " · " + state.running + " / " + state.workers + " 个执行器占用中" : "—";
  $("sys-scan").textContent = state?.last_scan || "暂无记录";
  $("sys-usage").textContent = state ?
    `${state.today_tasks} / ${state.daily_limit} 个任务`+(validPRQuota()?` · ${state.today_prs} / ${state.pr_limit} 个 PR`:"") : "—";
  const reserved = state?.reserved_usd;
  const available = state && [state.budget_usd,state.spent_usd,reserved].every(knownUSD) ?
    Math.max(0, state.budget_usd - (state.spent_usd + reserved)) : undefined;
  const limited = available !== undefined && (available <= 0 || available < state.attempt_usd);
  $("sys-budget").textContent = state ? money(state.budget_usd) : "—";
  $("sys-cost").textContent = state ? money(state.spent_usd) + " / " + money(reserved) : "—";
  $("sys-available").textContent = state ? money(available) + (limited ? " · 可能不足以启动高费用任务" : "") : "—";
  $("sys-available").className = limited ? "bad" : "";
  const repos = $("sys-repos");
  const key = JSON.stringify([state?.repositories,state?.repo_limits]);
  if (repos.dataset.repos !== key) {
    repos.innerHTML = (state?.repositories || []).map(r => {
      const limits=state.repo_limits?.[r];
      return `<div class="file-link">${icon("repo")}${esc(r)}</div>` +
        (limits ? `<p class="muted">并发 ${limits.running} / ${limits.workers} · 已用 ${esc(money(limits.spent_usd))} · 预留 ${esc(money(limits.reserved_usd))} · 上限 ${esc(money(limits.daily_usd))}</p>` : "");
    }).join("");
    repos.dataset.repos = key;
  }
  $("sys-policy").textContent = state ? $("footnote").textContent : "";
}

$("report-open").onclick = () => window.openPilotReport();
$("environment").onclick = () => {
  renderSystem();
  window.ForgePages.open($("system"));
  probe(true);
};

$("toggle-filters").onclick = () => {
  $("filters").hidden = !$("filters").hidden;
  $("toggle-filters").setAttribute("aria-expanded", !$("filters").hidden);
};
for (const id of ["repo-filter","source-filter","label-filter","queue-filter","sort"]) $(id).onchange = restartList;
$("query").oninput = restartList;
$("reset").onclick = () => reset(!!focusedTaskStatus());
$("prev").onclick = () => { page--; list(); };
$("next").onclick = () => { page++; list(); };
$("refresh").onclick = () => { window.refreshPilot(); probe(true); };
$("pause").onclick = () => post("pause",{paused:!state.paused},state.paused ? "已恢复调度" : "已暂停调度");

// Both scan entry points send "" for all. Keep that distinct from an
// unavailable selection. On refresh retain a specific, still valid choice,
// but require renewed consent if the set covered by "all" has changed.
function scanPicker(select,choices,all,missing,initial) {
  const key=JSON.stringify([all,choices]);
  if (initial!==undefined || select.dataset.options!==key) {
    const value=initial===undefined ? select.value || null : initial;
    select.replaceChildren(...choices.map(([id,label])=>new Option(label,id)));
    if (all) select.prepend(new Option(all,""));
    if (choices.some(([id])=>id===value) || (all && value==="")) {
      select.value=value;
    } else {
      const pick=new Option(missing,all ? "?" : "");
      pick.disabled=true;
      select.prepend(pick);
      pick.selected=true;
    }
    select.dataset.options=key;
  }
  select.disabled=!choices.length;
}
function scanReady(select) {
  return !select.disabled && select.selectedOptions[0]?.disabled===false;
}
function scanRequest({repo,source}) {
  const body={repo,source};
  if (state.mode==="live") {
    body.expected_scope={
      repositories:repo ? [repo] : [...state.repositories],
      sources:source ? [source] : scanOptions().map(([id])=>id)
    };
  }
  return body;
}
// post() refreshes the dashboard even on failure. Other 409s can follow
// partial writes, so only promise that nothing ran on a scope rejection.
function reportScanError(error) {
  const changed=error.status===409 && error.scanScopeChanged;
  notify(changed ? "扫描范围已变化，本次未启动扫描。正在刷新，请重新选择仓库和来源。" : error.message,true);
  return changed;
}
function refreshScanDialog(initial=false) {
  if (!$("confirm").open || $("scan-choices").hidden || !state) return false;
  const repo=$("scan-repo"), source=$("scan-source"), demo=state.mode==="demo";
  const start=$("repo-filter").value || (scopedAccess ? state.repositories[0] : "");
  const onOpen=value=>!initial ? undefined : reselectScan && !demo ? null : value;
  scanPicker(repo,state.repositories.map(r=>[r,r]),scopedAccess?"":"所有已启用仓库",
    "请重新选择仓库范围",onOpen(start));
  scanPicker(source,scanOptions(),demo?"全部样例":"所有已启用来源",
    "请重新选择扫描来源",onOpen(""));
  if (!scanReady(repo)) $("scan-repos").hidden=false;
  const warning=$("scan-warning");
  const message=!state.repositories.length || !scanOptions().length ? "当前没有可用的仓库或扫描来源。" :
    !scanReady(repo) ? "原仓库不可用或范围已变化，请重新选择扫描范围。" :
    !scanReady(source) ? "扫描来源已变化，请重新选择来源。" : "";
  if (warning.textContent!==message) warning.textContent=message;
  warning.hidden=!message;
  const ready=!message && !$("scan").disabled && window.pilotCanOperate();
  $("scan-preview-link").disabled=$("confirm-action").disabled=!ready;
  return ready;
}
$("scan-repo").onchange=$("scan-source").onchange=()=>refreshScanDialog();
$("scan-preview-link").onclick = () => {
  if (!refreshScanDialog()) return;
  reselectScan=false;
  const scope={repo:$("scan-repo").value, source:$("scan-source").value};
  $("confirm").close();
  window.ForgeNavigation.open("discovery",scope);
};
$("scan").onclick = () => {
  const demo = state.mode === "demo";
  ask("扫描仓库", "开始扫描", demo
    ? "扫描本地样例，发现的任务会自动排队。已存在的任务将跳过。"
    : "扫描选定范围。新任务会自动排队，可能产生模型费用并创建 GitHub 草稿 PR。",
    () => {
      const body=scanRequest({source:$("scan-source").value,repo:$("scan-repo").value});
      reselectScan=false;
      notify("正在扫描仓库…");
      post("scan",body,"已完成扫描",reset,error=>{reselectScan=reportScanError(error);});
    }, true);
  refreshScanDialog(true);
};

function clearTaskRepo() {
  if (!$("repo").querySelector('option[value=""]')) {
    const placeholder=new Option("请重新选择已启用的仓库","");
    placeholder.disabled=true;
    $("repo").prepend(placeholder);
  }
  $("repo").value="";
}
function hasSingleDraft() {
  return !!($("title").value || $("description").value);
}
function updateApprovalHelp() {
  const repo=$("repo").value;
  const approval=window.ForgeRepoPolicies.needsApproval(state,repo);
  $("create-help").textContent=!state.repositories.includes(repo) ? "请选择已启用的仓库。" :
    state.mode==="demo" ? "演示模式下，手动任务使用修正收据拼写的固定补丁。"+(approval?"检查通过后等待人工审批。":"其他样例可在扫描仓库时选择。") :
    approval ? "检查完成后等待人工审批，通过后创建草稿 PR。" : "任务会进入执行队列。检查通过后，系统会在所选仓库创建草稿 PR。";
}
$("repo").addEventListener("change",updateApprovalHelp);
function openCreateForm(copy) {
  const demo = state.mode === "demo";
  $("create-error").hidden = true;
  if (!copy && !hasSingleDraft()) {
    if ($("repo-filter").value) $("repo").value = $("repo-filter").value;
    else if (!state.repositories.includes($("repo").value)) $("repo").value = state.repositories[0] || "";
  }
  if (copy) window.ForgeTasks.prefill(copy);
  if (!state.repositories.includes($("repo").value)) clearTaskRepo();
  $("title").placeholder = demo ? "例如，修正收据上的英文拼写" : "例如，统一导出文件的命名规则";
  updateApprovalHelp();
  $("create").showModal();
  updateButtons();
}
$("new").onclick = () => openCreateForm();
$("create-form").onsubmit = event => {
  event.preventDefault();
  const data=window.ForgeTasks.validateCreate();
  if (!data || !window.pilotCanOperate()) return;
  // The quick view is already closed when its copy form is submitted.
  const copying=!$("copy-source").hidden;
  $("create-error").hidden = true;
  post("tasks",data,"任务已加入队列",() => {
    $("create").close();
    $("create-form").reset();
    if (!copying && !$("task-detail-page").open) reset();
  },window.ForgeTasks.createError);
};

const accounts=window.ForgeAccounts.mount({api,lock,connect:async credential=>{
  if (restoring) return false;
  token=credential;
  await refresh(true);
  return token===credential && !!state && !$("login").open;
}});
for (const b of document.querySelectorAll("[data-close]")) b.onclick = () => b.closest("dialog,.workspace-page").close();
document.addEventListener("keydown", e => {
  if (e.key === "/" && !e.ctrlKey && !e.metaKey && !e.altKey &&
    !document.querySelector("dialog[open],.workspace-page[open]") && document.activeElement !== $("query")) {
    e.preventDefault();
    $("query").focus();
  }
});

// Fetch streams keep the bearer token out of URLs and proxy logs. The event
// payload is only a revision, so after disconnects a single GET resynchronizes.
function stopEvents() {
  clearTimeout(streamTimer);
  streamTimer=undefined;
  eventStream?.abort();
  eventStream=undefined;
}
async function startEvents() {
  if(restoring || eventStream || streamTimer || !state || document.hidden || $("login").open || !window.TextDecoderStream) return;
  const session=sessionID, controller=new AbortController();
  eventStream=controller;
  let connected=false;
  const deadline=setTimeout(()=>controller.abort(),105000);
  try {
    const headers={Accept:"text/event-stream"};
    if(token) headers.Authorization="Bearer "+token;
    const result=await fetch("/api/events",{headers,signal:controller.signal,redirect:"error",cache:"no-store"});
    if(session!==sessionID || eventStream!==controller) return;
    if(result.status===401){lock("会话或令牌已失效，请重新登录。",true);return;}
    if(!result.ok || !result.headers.get("Content-Type")?.startsWith("text/event-stream")) return;
    const reader=result.body.pipeThrough(new TextDecoderStream()).getReader();
    let buffer="";
    while(!controller.signal.aborted){
      const {value,done}=await reader.read();
      if(done || eventStream!==controller || session!==sessionID) break;
      buffer+=value;
      if(buffer.length>16384) break;
      const messages=buffer.split("\n\n");
      buffer=messages.pop();
      for(const msg of messages){
        if(msg.startsWith("event: expired\n")){lock("会话或令牌已失效，请重新登录。",true);return;}
        if(msg.startsWith("event: state\ndata: ")){
          connected=true;
          controller.active=true;
          if(msg.slice(msg.indexOf("data: ")+6)!==stateTag) refresh();
        }
      }
    }
  } catch {
    // Some reverse proxies buffer streams. Conditional polling stays available.
  } finally {
    clearTimeout(deadline);
    controller.abort();
    if(eventStream===controller){
      eventStream=undefined;
      streamTimer=setTimeout(()=>{streamTimer=undefined;startEvents();},connected?900:15000);
    }
  }
}
// In the back/forward cache the document retains its old bearer and its
// entire workspace, while sessionStorage can change in the same tab.
window.addEventListener("pagehide",event=>{
  if (!event.persisted) return;
  document.documentElement.hidden=true;
  restoring={};
  stopEvents();
  // A cached page retains its DOM and pending requests. Detach a request
  // from the old session before its rejection can mask the restored task.
  if (detailRequest) clearDetail();
  requestID++;
  sessionID++;
  mutating=false;
  probing=undefined;
});
function sameStoredCredential() {
  try { return (sessionStorage.getItem(tokenKey) || "")===token; }
  catch { return false; }
}
async function restoreSession(entry) {
  try {
    if (state && sameStoredCredential()) {
      const who=await api("access/me");
      if (entry!==restoring) return false;
      if (sameStoredCredential() && JSON.stringify(who)===accessIdentity) {
        restoring=undefined;
        document.documentElement.hidden=false;
        void refresh();
        return true;
      }
    }
    // Drop the old workspace, including dirty forms and native dialogs.
    // A newer login in this tab owns its stored credential.
    lock("",false,true);
    location.reload();
  } catch {
    if (entry!==restoring) return false;
    // A 401 already locked the session. Other failures must not reveal
    // cached content or erase credentials belonging to another document.
    if (state) lock("无法重新验证会话，请重新登录。",true,true);
    restoring=undefined;
    document.documentElement.hidden=false;
  }
  return false;
}
window.addEventListener("pageshow",event=>{
  if (event.persisted && restoring && !restoring.check) restoring.check=restoreSession(restoring);
});
refresh();
setInterval(() => {
  if (!document.hidden && !mutating && !$("login").open &&
      (!eventStream?.active || !lastSync || Date.now()-lastSync>=12000 || !$("network").hidden)) refresh();
}, 3000);
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) refresh();
  else stopEvents();
});
