"use strict";
(() => {
  const by = id => document.getElementById(id);
  const panel = document.createElement("dialog");
  panel.id = "schedules-dialog";
  panel.setAttribute("aria-labelledby", "schedule-title");
  panel.innerHTML = `
    <header class="dialog-title"><h2 id="schedule-title">定时扫描</h2>
      <span>UTC</span>
      <button class="plain square" type="button" id="schedule-refresh" aria-label="刷新扫描计划">${icon("refresh")}</button>
      <button class="plain square" type="button" id="schedule-close" aria-label="关闭定时扫描">${icon("close")}</button>
    </header>
    <p role="alert" id="schedule-error" class="error" hidden></p>
    <div class="body">
      <p id="schedule-note" class="banner" hidden></p>
      <form id="schedule-form">
        <label>仓库<select id="schedule-repo" required></select></label>
        <label>扫描来源<select id="schedule-source" required></select></label>
        <label>Cron 表达式<input id="schedule-cron" required maxlength="128" autocomplete="off" spellcheck="false" value="0 9 * * 1-5" aria-describedby="schedule-help"></label>
        <small id="schedule-help">分 · 时 · 日 · 月 · 星期（0 或 7 为周日）。例如 <code>0 9 * * 1-5</code> 表示周一到周五 09:00 UTC。支持列表、区间和步长。</small>
        <div class="schedule-controls">
          <label><input type="checkbox" id="schedule-enabled" checked> 创建后启用</label>
          <button type="submit" id="schedule-submit" class="btn primary" disabled>${icon("plus")}添加计划</button>
        </div>
      </form>
      <div class="schedule-controls"><h3>扫描计划 <small id="schedule-count"></small></h3>
        <small id="schedule-status" role="status"></small>
      </div>
      <div id="schedule-list"></div>
      <small id="schedule-info">按 UTC 整分执行，停机和暂停期间不补跑。计划与手动、间隔扫描共用一个扫描通道，忙时本次扫描失败。已入队任务不受删除计划影响。</small>
    </div>`;
  document.body.append(panel);
  const form = by("schedule-form"), list = by("schedule-list");
  const runStatus = {ok:"完成",running:"扫描中",failed:"扫描失败",unavailable:"来源不可用",cancelled:"已中止",
    interrupted:"服务中断",coalesced:"已合并同一时段的扫描"};
  const actionText = {create:"已保存扫描计划",enable:"计划已启用",disable:"计划已停用",remove:"计划已移除"};
  const utc = value => new Date(value).toISOString().slice(0,16).replace("T"," ") + " UTC";
  const sourceLabel = source => sources.get(source) || source;
  let data, busy = false, dirty = false, generation = 0, timer, rendered;
  const say = text => by("schedule-status").textContent = text;
  function failure(text) {
    by("schedule-error").hidden = !text;
    by("schedule-error").textContent = text;
  }
  function updateSelect(select, values, format) {
    const key = JSON.stringify(values);
    if (select.dataset.options === key) return;
    const old = select.value;
    select.dataset.options = key;
    select.replaceChildren(...values.map(x => new Option(format(x),x)));
    if (values.includes(old)) select.value = old;
    else if (old && dirty) select.value = "";
  }
  function controls() {
    const disabled = !data || data.storage_fault || busy || !window.pilotIsAdmin();
    by("schedule-refresh").disabled = busy;
    by("schedule-close").disabled = busy;
    by("schedule-submit").disabled = disabled || !data.repositories.length || !data.scanners.length ||
      data.schedules.length >= data.max_schedules;
    for (const btn of list.querySelectorAll("button")) {
      btn.disabled = disabled || btn.dataset.blocked === "true";
    }
  }
  function render() {
    const {repositories, scanners, schedules, mode, paused, storage_fault, max_schedules} = data;
    updateSelect(by("schedule-repo"), repositories, s=>s);
    updateSelect(by("schedule-source"), scanners, sourceLabel);
    by("schedule-count").textContent = schedules.length + " / " + max_schedules;
    const note = storage_fault ? "存储异常，暂时无法更改或运行计划。" :
      !repositories.length || !scanners.length ? "请先启用仓库和适用于当前环境的扫描来源。" :
      schedules.length>=max_schedules ? "计划数量已达上限，移除一项后方可继续添加。" :
      paused ? "调度已暂停，恢复后将在下一个匹配时段执行。" :
      mode==="live" ? "正式环境中的扫描可能触发模型计费并创建草稿 PR。" : "本地演示仅扫描内置样例，不访问第三方服务。";
    by("schedule-note").textContent = note;
    by("schedule-note").hidden = false;
    const key = JSON.stringify(schedules);
    if (rendered === key) return;
    rendered = key;
    if (!schedules.length) {
      list.innerHTML = '<div class="schedule-empty">尚无定时计划。选择仓库、扫描来源和触发时间后添加。</div>';
      return;
    }
    const focus = document.activeElement?.closest("[data-schedule-id]")?.dataset.scheduleId;
    list.innerHTML = schedules.map(s=>{
      const pending = s.last_status==="running";
      const label = !s.enabled ? "已停用" : !s.available ? "不可用" : paused ? "调度暂停" : "已启用";
      const next = s.next_run ? "下次 " + utc(s.next_run) : !s.available ?
        "仓库、分支或扫描来源不可用" : "";
      const previous = s.last_status ? "上次 " + utc(s.last_minute) + " · " + runStatus[s.last_status] +
        (pending ? "" : " · 新增 " + s.last_added + " 项") : "尚未执行";
      return `<article data-schedule-id="${esc(s.id)}">
        <div><h4>${esc(s.repo)} · ${esc(s.base)}</h4>
          <small>${esc(sourceLabel(s.source))} <code>${esc(s.cron)}</code></small>
          ${next?`<small>${esc(next)}</small>`:""}<small>${esc(previous)}</small>
          ${s.last_error?`<p class="schedule-warning">${esc(s.last_error)}</p>`:""}
        </div>
        <div class="schedule-ops">
          <span class="status ${s.enabled&&s.available&&!paused?"pr_open":"queued"}">${label}</span>
          <button type="button" class="btn" data-schedule-action="${s.enabled?"disable":"enable"}" data-blocked="${!s.enabled&&(!s.available||pending)}">${s.enabled?"停用":"启用"}</button>
          <button type="button" class="btn danger" data-schedule-action="remove" data-blocked="${pending}">移除</button>
        </div>
      </article>`;
    }).join("");
    if (focus) list.querySelector(`[data-schedule-id="${focus}"] button`)?.focus({preventScroll:true});
  }
  async function sync(command, automatic=false) {
    if (!panel.open || busy || !window.pilotIsAdmin()) return;
    const id = ++generation;
    busy = true;
    controls();
    if (command) {
      form.inert = true;
      say("正在保存…");
    }
    if (!automatic) failure("");
    try {
      if (command) {
        await window.pilotAPI("schedules",command);
        if (id!==generation) return;
        if (command.action==="create") dirty = false;
        say(actionText[command.action]);
      }
      const fresh = await window.pilotAPI("schedules");
      if (id!==generation || !panel.open) return;
      data = fresh;
      render();
      if (!command && !automatic) say("已同步");
    } catch (err) {
      if (id===generation) {
        failure(err.message);
        say("请刷新后核对计划");
      }
    } finally {
      if (id===generation) {
        form.inert = false;
        busy = false;
        controls();
      }
    }
  }
  function submit(command) {
    if (busy || !data || !window.pilotIsAdmin()) return;
    if (data.mode==="live" && ["create","enable"].includes(command.action)) {
      if (!window.confirm("定时扫描会自动添加任务，可能产生模型费用并创建草稿 PR。确认继续？")) return;
      command.confirm_live = true;
    }
    sync(command);
  }
  form.oninput = () => {dirty=true;};
  form.onsubmit = event => {
    event.preventDefault();
    submit({action:"create",repo:by("schedule-repo").value,source:by("schedule-source").value,
      cron:by("schedule-cron").value,enabled:by("schedule-enabled").checked});
  };
  list.onclick = event => {
    const button = event.target.closest("[data-schedule-action]");
    if (!button || button.disabled) return;
    const action = button.dataset.scheduleAction;
    if (action==="remove" && !window.confirm("移除此扫描计划？已入队任务会保留。")) return;
    submit({action,id:button.closest("[data-schedule-id]").dataset.scheduleId});
  };
  function close() {
    if (!busy && (!dirty || window.confirm("放弃尚未保存的计划？"))) panel.close();
  }
  function reset() {
    generation++;
    clearInterval(timer);
    data = rendered = undefined;
    busy = dirty = form.inert = false;
    form.reset();
    for (const select of form.querySelectorAll("select")) {
      delete select.dataset.options;
      select.replaceChildren();
    }
    list.replaceChildren();
    by("schedule-count").textContent = "";
    by("schedule-note").hidden = true;
    by("schedule-note").textContent = "";
    failure("");
    say("");
    controls();
  }
  by("schedule-refresh").onclick = () => sync();
  by("schedule-close").onclick = close;
  by("schedules-open").onclick = () => {
    if (!window.pilotIsAdmin()) return;
    panel.showModal();
    say("正在读取计划…");
    sync();
    timer = setInterval(()=>{if (!document.hidden) sync(undefined,true);},15000);
  };
  panel.oncancel = e => {e.preventDefault();close();};
  panel.onclose = reset;
  window.addEventListener("forgepilot:logout",()=>{panel.close();reset();});
  window.addEventListener("beforeunload",event=>{if (dirty){event.preventDefault();event.returnValue=true;}});
})();
