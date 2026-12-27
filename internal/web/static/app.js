"use strict";

const $ = id => document.getElementById(id);
const paths = {
  box: "M12 2 3 7v10l9 5 9-5V7L12 2Zm0 20V12L3 7m18 0-9 5m-4.5-7.5 9 5",
  down: "m6 9 6 6 6-6",
  left: "m15 6-6 6 6 6",
  right: "m9 6 6 6-6 6",
  refresh: "M20.5 10A8.6 8.6 0 0 0 5 6.8L3 10m0-6v6h6M3.5 14A8.6 8.6 0 0 0 19 17.2l2-3.2m0 6v-6h-6",
  pause: "M6 4h4v16H6zM14 4h4v16h-4z",
  play: "M6 4v16l14-8Z",
  close: "m6 6 12 12M6 18 18 6",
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
  manual: "手动创建", issue: "GitHub Issue", duplicate: "重复代码",
  missing_test: "缺失测试", todo: "代码待办", ci: "持续集成"
}));
const labels = new Map(Object.entries({
  queued: "排队中", running: "编码中", testing: "测试中", reviewing: "审查中",
  publishing: "发布中", pr_open: "已提 PR", merged: "已合并", failed: "失败",
  cancelled: "已取消", closed: "已关闭"
}));
const processing = ["running","testing","reviewing","publishing"];
const groups = [
  ["全部", null], ["排队中", ["queued"]], ["执行中", processing],
  ["已提 PR", ["pr_open"]], ["失败", ["failed"]], ["已结束", ["merged","cancelled","closed"]]
];
const PAGE_SIZE = 10;
const tokenKey = "forgepilot-token";
const clock = new Intl.DateTimeFormat("zh-CN", {hour:"2-digit",minute:"2-digit",second:"2-digit",hourCycle:"h23"});
const date = new Intl.DateTimeFormat("zh-CN", {year:"numeric",month:"2-digit",day:"2-digit"});
const time = value => clock.format(new Date(value));
const timestamp = value => date.format(new Date(value)) + " " + time(value);
const escapeMap = {"&":"&amp;", "<":"&lt;", ">":"&gt;", '"':"&quot;", "'":"&#39;"};
const esc = s => String(s ?? "").replace(/[&<>"']/g, x => escapeMap[x]);
const money = n => "$" + (n ?? 0).toFixed(2);
const source = t => sources.get(t.source) || t.source || "其他";

let state, token = "";
// Browsers that block sessionStorage can still use an in-memory session.
try { token = sessionStorage.getItem(tokenKey) || ""; } catch {}
let page = 1, group = 0, selected, mutating = false;
let requestID = 0, pendingRead, lastRows, lastDetail, toastTimer;
let sessionID = 0, lastSync, readiness, lastProbe, probing;

function relative(value) {
  const sec = Math.max(0, (Date.now() - new Date(value)) / 1000);
  if (sec < 60) return "刚刚";
  if (sec < 3600) return Math.floor(sec / 60) + " 分钟前";
  if (sec < 86400) return Math.floor(sec / 3600) + " 小时前";
  return Math.floor(sec / 86400) + " 天前";
}

function notify(message, isError = false) {
  const toast = $("toast");
  clearTimeout(toastTimer);
  // A modal lives in the browser's top layer; keep its notifications visible.
  const open = Array.from(document.querySelectorAll("dialog[open]")).pop();
  (open || document.body).append(toast);
  toast.textContent = message;
  toast.classList.toggle("bad", isError);
  toast.hidden = false;
  toastTimer = setTimeout(() => toast.hidden = true, 4200);
}

function lock() {
  requestID++;
  sessionID++;
  token = "";
  try { sessionStorage.removeItem(tokenKey); } catch {}
  state = lastRows = lastDetail = selected = lastSync = readiness = lastProbe = probing = undefined;
  page = 1;
  group = 0;
  mutating = false;
  for (const el of document.querySelectorAll("dialog[open]:not(#login)")) el.close();
  for (const id of ["rows","tabs","detail-body","detail-actions","repo","repo-filter","source-filter","toast","create-error"]) {
    $(id).replaceChildren();
    delete $(id).dataset.options;
  }
  $("create-form").reset();
  $("query").value = $("token").value = "";
  $("toast").hidden = true;
  $("network").hidden = true;
  $("runner-warning").hidden = true;
  $("login-error").hidden = true;
  $("confirm-copy").textContent = "";
  $("confirm-action").onclick = null;
  $("scope").textContent = "等待登录";
  renderSystem();
  if (!$("login").open) $("login").showModal();
}

async function api(path, body) {
  const session = sessionID;
  const headers = {Accept: "application/json"};
  if (token) headers.Authorization = "Bearer " + token;
  const res = await fetch("/api/" + path, {
    headers: body ? {...headers, "Content-Type":"application/json"} : headers,
    method: body ? "POST" : "GET", body: body && JSON.stringify(body),
    signal: AbortSignal.timeout(body ? 120000 : 12000), cache: "no-store", redirect:"error"
  });
  if (res.status === 401) {
    if (session === sessionID) lock();
    throw new Error("令牌无效，请重新输入。");
  }
  let data;
  try {
    data = await res.json();
  } catch {
    throw new Error("服务返回了无法解析的响应，状态码 " + res.status);
  }
  if (!res.ok) throw new Error(data.error || "请求失败，状态码 " + res.status);
  return data;
}

function updateButtons() {
  const offline = !state || state.storage_fault || !$("network").hidden;
  for (const id of ["new","scan","pause","submit"]) $(id).disabled = offline || mutating;
  for (const button of $("detail-actions").querySelectorAll(".primary,.danger")) button.disabled = offline || mutating;
  $("environment").disabled = !state && !token;
  $("environment").title = token ? "运行环境与退出登录" : "查看运行环境";
  $("refresh").disabled = mutating;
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
  readiness = result;
  lastProbe = Date.now();
  updateHealth();
}

function updateHealth() {
  const unavailable = readiness === "unavailable";
  const connected = state && $("network").hidden;
  $("runner-warning").hidden = !connected || !unavailable || Boolean(state.storage_fault);
  $("environment").classList.toggle("unhealthy", unavailable);
  $("heartbeat").classList.toggle("unhealthy", Boolean(connected && unavailable));
  if (state) {
    $("dispatch").textContent = !connected ? "等待同步" : unavailable ? "环境未就绪" :
      state.paused ? "调度已暂停" : state.running ? "正在执行任务" : "空闲待命";
  }
  if (state && $("detail").open) showDetail();
  if ($("system").open) renderSystem();
}

async function refresh(login = false) {
  if (!login && ($("login").open || mutating || pendingRead === requestID)) return;
  const id = ++requestID;
  pendingRead = id;
  try {
    const data = await api("state");
    if (requestID !== id) return;
    state = {...data, tasks:data.tasks || [], repositories:data.repositories || []};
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
  } catch (e) {
    if (login) {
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
  }
}

async function post(path, body, success, onDone = () => {}) {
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
    if ($("create").open) {
      $("create-error").hidden = false;
      $("create-error").textContent = e.message;
    } else if (!$("login").open) notify(e.message, true);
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

function render() {
  const {repositories, paused, mode, running, tasks} = state;
  const demo = mode === "demo";
  $("mode").textContent = demo ? "本地演示" : "正式环境";
  $("scope").textContent = repositories.length === 1 ? repositories[0] : `已连接 ${repositories.length} 个仓库`;
  $("footnote").textContent = demo
    ? "演示模式使用本地样例，模拟提交草稿 PR，不会写入 GitHub。"
    : "仅创建草稿 PR，请在 GitHub 上审核和合并。";
  $("pause-label").textContent = paused ? "恢复调度" : "暂停调度";
  $("pause").firstElementChild.outerHTML = icon(paused ? "play" : "pause");
  $("pause").classList.toggle("active", paused);
  $("pause-info").hidden = !paused && !state.storage_fault;
  $("pause-info").textContent = state.storage_fault
    ? "任务记录写入失败。请检查服务日志和磁盘状态，修复后重启服务。"
    : "已暂停调度。正在执行的任务会继续运行，新任务将在恢复后开始。";
  document.querySelector(".workers").classList.toggle("busy", running > 0);
  $("running").textContent = running;
  $("workers").textContent = "/ " + state.workers;
  for (const [used, limit, id, format] of [
    ["today_tasks","daily_limit","tasks-progress",String],
    ["today_prs","pr_limit","pr-progress",String],
    ["spent_usd","budget_usd","cost-progress",money]
  ]) {
    $(used).textContent = format(state[used]);
    $(limit).textContent = "/ " + format(state[limit]);
    $(id).max = state[limit];
    $(id).value = state[used];
  }
  options("repo", repositories.map(repo => [repo, repo]));
  options("repo-filter", [...new Set([...repositories, ...tasks.map(t => t.repo)])].sort().map(r => [r,r]), "全部仓库");
  options("source-filter", [...new Set(tasks.map(source))].sort().map(s => [s,s]), "全部来源");
  list();
}

function statusBadge(t) {
  const cls = processing.includes(t.status) ? "processing" : t.status;
  return `<span class="status ${esc(cls)}">${esc(labels.get(t.status) || t.status)}</span>`;
}

function pull(t, long = false) {
  const link = /^https:\/\/github\.com\/[\w.-]+\/[\w.-]+\/pull\/\d+$/i.test(t.pr_url) && state.mode === "live";
  if (link) return `<a class="tag" target="_blank" rel="noopener noreferrer" href="${esc(t.pr_url)}">${icon(long ? "external" : "pr")}${long ? "查看 PR " : ""}#${esc(t.pr_number || t.pr_url.split("/").pop())}</a>`;
  if (state.mode === "demo" && (t.pr_number || t.status === "pr_open")) {
    return `<span class="tag" title="模拟草稿 PR">${icon("pr")}模拟${t.pr_number ? " #" + esc(t.pr_number) : ""}</span>`;
  }
  return "—";
}

function row(t) {
  return `<tr data-id="${esc(t.id)}">
    <td class="c-title"><button class="task-link" title="${esc(t.title)}">${esc(t.title)}</button>
      <div class="ref"><span class="code" title="${esc(t.id)}">${esc(t.id.slice(0,12))}</span>· ${esc(source(t))}</div></td>
    <td class="c-repo"><span class="clip" title="${esc(t.repo)}">${esc(t.repo)}</span></td>
    <td class="c-status">${statusBadge(t)}</td>
    <td class="c-tries">${esc(t.attempt)} / ${esc(t.max_attempts)}</td>
    <td class="c-pr">${pull(t)}</td>
    <td class="c-updated" title="${timestamp(t.updated_at)}">${relative(t.updated_at)}</td>
    <td class="c-go">${icon("right")}</td>
  </tr>`;
}

function list() {
  if (!state) return;
  const query = $("query").value.trim().toLowerCase();
  const repo = $("repo-filter").value, origin = $("source-filter").value, sort = $("sort").value;
  $("toggle-filters").classList.toggle("active", Boolean(repo || origin || sort !== "created_at"));
  const matches = state.tasks.filter(t =>
    (!repo || t.repo === repo) && (!origin || source(t) === origin) &&
    (!query || [t.title,t.repo,t.id,t.pr_number,source(t)].join(" ").toLowerCase().includes(query)));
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
    tab.firstElementChild.textContent = statuses ? matches.filter(t => statuses.includes(t.status)).length : matches.length;
  });
  const statuses = groups[group][1];
  const filtered = matches.filter(t => !statuses || statuses.includes(t.status))
    .sort((a,b) => Date.parse(b[sort]) - Date.parse(a[sort]));
  const count = filtered.length, pages = Math.ceil(count / PAGE_SIZE);
  page = Math.max(1,Math.min(page,pages));
  const start = (page-1)*PAGE_SIZE;
  const shown = filtered.slice(start, start+PAGE_SIZE);
  const hasTasks = !!state.tasks.length;
  const markup = count ? `<table aria-label="任务">
    <thead><tr><th class="c-title">任务</th><th class="c-repo">仓库</th><th class="c-status">状态</th>
    <th class="c-tries">尝试次数</th><th class="c-pr">PR</th><th>更新时间</th><th class="c-go"></th></tr></thead>
    <tbody>${shown.map(row).join("")}</tbody>
  </table>` : `<div class="empty"><span>${icon(hasTasks ? "search" : "scan")}</span>
    <h3>${hasTasks ? "没有匹配的任务" : "从第一次扫描开始"}</h3>
    <p class="muted">${hasTasks ? "尝试更换关键词或调整筛选条件。" :
      state.mode === "demo" ? "扫描样例仓库，查看任务从排队、验证到生成模拟 PR 的过程。" :
      "扫描已连接的仓库，或手动添加一个具体的修复任务。"}</p>
    <button class="btn" id="empty-action">${hasTasks ? "清除筛选" : "扫描仓库"}</button></div>`;
  if (lastRows !== markup) {
    lastRows = markup;
    const focusedID = document.activeElement.closest("#rows tr")?.dataset.id;
    $("rows").innerHTML = markup;
    if (focusedID) Array.from($("rows").querySelectorAll("tr")).find(r => r.dataset.id === focusedID)?.querySelector("button").focus({preventScroll:true});
  }
  document.querySelector(".pager").hidden = !count;
  $("range").textContent = `${start+1}–${start+shown.length}，共 ${count} 项`;
  $("page").textContent = `${page} / ${pages}`;
  $("prev").disabled = page <= 1;
  $("next").disabled = page >= pages;
}

function restartList() {
  page = 1;
  list();
}
function reset() {
  $("repo-filter").value = $("source-filter").value = $("query").value = "";
  $("sort").value = "created_at";
  group = 0;
  restartList();
}

function diffHTML(diff) {
  return diff.split("\n").map(line => {
    const cls = line.startsWith("@@") ? "hunk" : line.startsWith("-") ? "minus" :
      line.startsWith("+") ? "plus" : "";
    return `<span class="${cls}">${esc(line) || " "}</span>`;
  }).join("");
}

function showDetail() {
  const task = state.tasks.find(t => t.id === selected);
  if (!task) return $("detail").close();
  const waiting = task.status === "queued" ? state.storage_fault ? "任务记录写入失败" :
    readiness === "unavailable" ? "等待执行环境恢复" :
    state.paused ? "调度已暂停" :
    new Date(task.next_run) > new Date() ? "下次尝试 " + timestamp(task.next_run) :
    !task.pr_number && !task.reserved_pr && state.today_prs >= state.pr_limit ? "今日新 PR 名额已用完，等待 UTC 零点重置" :
    state.spent_usd + state.reserved_usd + state.attempt_usd > state.budget_usd ? "今日可用预算不足，等待预留释放或 UTC 零点重置" :
    "等待执行器或相关文件空闲" : "";
  const key = JSON.stringify([task,waiting]);
  if (key === lastDetail) return;
  lastDetail = key;
  const t = task;
  const container = $("detail-body");
  const scroll = container.scrollTop;
  const expanded = container.querySelector("details")?.open ?? true;
  const logs = (t.logs || []).map(entry =>
    `<li><time title="${timestamp(entry.time)}">${time(entry.time)}</time><span>${esc(entry.message)}</span></li>`);
  const section = (heading, content) => content ?
    `<section><h4>${heading}</h4><div class="text">${esc(content)}</div></section>` : "";
  container.innerHTML = `
    <div>${statusBadge(t)}<div class="ref code">${esc(t.id)}</div></div>
    <h3>${esc(t.title)}</h3>
    ${t.error ? `<p class="error">${esc(t.error)}</p>` : ""}
    <dl class="meta">
      <dt>目标仓库</dt><dd class="code">${esc(t.repo)}</dd>
      <dt>任务分支</dt><dd class="code">${esc(t.branch || "—")}</dd>
      <dt>来源</dt><dd>${esc(source(t))}</dd>
      <dt>尝试次数</dt><dd>${esc(t.attempt)} / ${esc(t.max_attempts)}</dd>
      <dt>累计费用</dt><dd>${money(t.cost_usd)}</dd>
      <dt>创建时间</dt><dd>${timestamp(t.created_at)}</dd>
      <dt>更新时间</dt><dd>${timestamp(t.updated_at)}</dd>
      <dt>合并请求</dt><dd>${pull(t,true)}</dd>
    </dl>
    ${section("排队原因",waiting)}
    ${section("任务描述",t.description)}
    ${section("改动摘要",t.summary)}
    ${section("反馈",t.feedback)}
    ${t.files?.length ? `<section><h4>相关文件</h4>${t.files.map(f =>
      `<div class="file-link">${icon("file")}${esc(f)}</div>`).join("")}</section>` : ""}
    ${t.diff ? `<details ${expanded ? "open" : ""}><summary>代码变更</summary><pre>${diffHTML(t.diff)}</pre></details>` : ""}
    <section><h4>执行记录</h4><ol class="steps">${logs.join("")}</ol></section>
  `;
  container.scrollTop = scroll;
  const footer = $("detail-actions");
  footer.replaceChildren();
  if (["queued","running","testing","reviewing"].includes(t.status)) {
    const cancel = document.createElement("button");
    cancel.className = "btn danger";
    cancel.textContent = "取消任务";
    cancel.onclick = () => ask("取消任务", "确认取消", "停止执行“" + t.title + "”？", () =>
      post("tasks/" + encodeURIComponent(t.id) + "/cancel", {}, "已取消任务"));
    footer.append(cancel);
  }
  if (t.status === "failed") {
    const retry = document.createElement("button");
    retry.className = "btn primary";
    retry.textContent = "重新执行";
    retry.onclick = () => post("tasks/" + encodeURIComponent(t.id) + "/retry", {}, "已重新排队");
    footer.append(retry);
  }
  const close = document.createElement("button");
  close.className = "btn";
  close.textContent = "关闭";
  close.onclick = () => $("detail").close();
  footer.append(close);
}

function ask(title, action, text, confirm, scan = false) {
  $("confirm-title").textContent = title;
  $("confirm-copy").textContent = text;
  $("confirm-action").textContent = action;
  $("scan-choices").hidden = !scan;
  $("scan-source").value = "";
  $("confirm-action").onclick = () => {
    $("confirm").close();
    confirm();
  };
  $("confirm").showModal();
}

$("rows").onclick = event => {
  if (event.target.closest("a")) return;
  if (event.target.closest("#empty-action")) return state.tasks.length ? reset() : $("scan").click();
  const row = event.target.closest("tr[data-id]");
  if (!row) return;
  selected = row.dataset.id;
  lastDetail = undefined;
  $("detail-body").replaceChildren();
  showDetail();
  updateButtons();
  $("detail").showModal();
  $("detail-body").scrollTop = 0;
};

function renderSystem() {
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
    `${state.today_tasks} / ${state.daily_limit} 个任务 · ${state.today_prs} / ${state.pr_limit} 个 PR` : "—";
  const reserved = state?.reserved_usd ?? 0;
  const available = state ? Math.max(0, state.budget_usd - state.spent_usd - reserved) : 0;
  const limited = state && (available <= 0 || available < state.attempt_usd);
  $("sys-budget").textContent = state ? money(state.budget_usd) : "—";
  $("sys-cost").textContent = state ? money(state.spent_usd) + " / " + money(reserved) : "—";
  $("sys-available").textContent = state ? money(available) + (limited ? " · 不足以启动新任务" : "") : "—";
  $("sys-available").className = limited ? "bad" : "";
  const repos = $("sys-repos");
  const key = JSON.stringify(state?.repositories || []);
  if (repos.dataset.repos !== key) {
    repos.innerHTML = (state?.repositories || []).map(r =>
      `<div class="file-link">${icon("repo")}${esc(r)}</div>`).join("");
    repos.dataset.repos = key;
  }
  $("sys-policy").textContent = state ? $("footnote").textContent : "";
}

$("environment").onclick = () => {
  renderSystem();
  $("system").showModal();
  probe(true);
};

$("toggle-filters").onclick = () => {
  $("filters").hidden = !$("filters").hidden;
  $("toggle-filters").setAttribute("aria-expanded", !$("filters").hidden);
};
for (const id of ["repo-filter","source-filter","sort"]) $(id).onchange = restartList;
$("query").oninput = restartList;
$("reset").onclick = reset;
$("prev").onclick = () => { page--; list(); };
$("next").onclick = () => { page++; list(); };
$("refresh").onclick = () => { refresh(); probe(true); };
$("pause").onclick = () => post("pause",{paused:!state.paused},state.paused ? "已恢复调度" : "已暂停调度");
$("scan").onclick = () => {
  const demo = state.mode === "demo";
  ask("扫描仓库", "开始扫描", demo
    ? "扫描本地样例，发现的任务会自动排队。已存在的任务将跳过。"
    : `扫描 ${state.repositories.length} 个已连接的仓库。新任务会自动排队，可能产生模型费用并创建 GitHub 草稿 PR。`,
    () => {
      const source = $("scan-source").value;
      notify("正在扫描仓库…");
      post("scan",source ? {source} : {},"已完成扫描",reset);
    }, demo);
};

$("new").onclick = () => {
  const demo = state.mode === "demo";
  $("create-error").hidden = true;
  if (state.repositories.includes($("repo-filter").value)) $("repo").value = $("repo-filter").value;
  $("title").placeholder = demo ? "例如，修正收据上的英文拼写" : "例如，统一导出文件的命名规则";
  $("create-help").textContent = demo
    ? "演示模式下，手动任务统一使用修正收据拼写的固定补丁。其他样例可在扫描仓库时选择。"
    : "任务会进入执行队列。检查通过后，系统会在所选仓库创建草稿 PR。";
  $("create").showModal();
};
$("create-form").onsubmit = event => {
  event.preventDefault();
  const data = {repo:$("repo").value, title:$("title").value.trim(), description:$("description").value.trim()};
  if (!data.title) {
    $("create-error").textContent = "请填写任务标题。";
    $("create-error").hidden = false;
    return;
  }
  post("tasks",data,"任务已加入队列",() => {
    $("create").close();
    $("create-form").reset();
    reset();
  });
};

$("login-form").onsubmit = async event => {
  event.preventDefault();
  token = $("token").value.trim();
  $("token").value = "";
  $("login-error").hidden = true;
  if (event.submitter) event.submitter.disabled = true;
  await refresh(true);
  if (event.submitter) event.submitter.disabled = false;
};
$("login").oncancel = e => e.preventDefault();
$("logout").onclick = lock;
for (const b of document.querySelectorAll("[data-close]")) b.onclick = () => b.closest("dialog").close();
document.addEventListener("keydown", e => {
  if (e.key === "/" && !e.ctrlKey && !e.metaKey && !e.altKey &&
    !document.querySelector("dialog[open]") && document.activeElement !== $("query")) {
    e.preventDefault();
    $("query").focus();
  }
});

refresh();
setInterval(() => {
  if (!document.hidden && !mutating && !$("login").open) refresh();
}, 3000);
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) refresh();
});
