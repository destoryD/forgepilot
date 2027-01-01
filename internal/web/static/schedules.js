"use strict";
(() => {
  const by = id => document.getElementById(id);
  const panel = document.createElement("section");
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
      <div id="schedule-quota" role="status" hidden></div>
      <form id="schedule-form">
        <label>仓库<select id="schedule-repo" required></select></label>
        <label>扫描来源<select id="schedule-source" required></select></label>
        <label>Cron 表达式<input id="schedule-cron" required maxlength="128" autocomplete="off" spellcheck="false" value="0 9 * * 1-5" aria-describedby="schedule-help"></label>
        <small id="schedule-help">分 · 时 · 日 · 月 · 星期（0 或 7 为周日）。例如 <code>0 9 * * 1-5</code> 表示周一到周五 09:00 UTC。支持列表、区间和步长。</small>
        <label>每次最多新增任务数<input id="schedule-max-new" inputmode="numeric" required autocomplete="off" value="0" aria-describedby="schedule-max-help"></label>
        <small id="schedule-max-help" class="schedule-limit-hint" aria-live="polite"></small>
        <div class="schedule-controls">
          <label><input type="checkbox" id="schedule-enabled" checked> 创建后启用</label>
          <button type="submit" id="schedule-submit" class="btn primary" disabled>${icon("plus")}添加计划</button>
        </div>
      </form>
      <form id="schedule-limit-editor" hidden>
        <h3>调整单次限额</h3>
        <small id="schedule-limit-identity"></small>
        <label>每次最多新增任务数<input id="schedule-limit-input" inputmode="numeric" required autocomplete="off" aria-describedby="schedule-limit-help"></label>
        <small id="schedule-limit-help" class="schedule-limit-hint" aria-live="polite"></small>
        <div id="schedule-limit-conflict" role="alert" hidden>
          <span>计划有变更或保存结果待核对。已保留输入，请重新读取后再修改。</span>
          <button type="button" class="btn" id="schedule-limit-reload">重新读取</button>
        </div>
        <div class="schedule-controls">
          <button type="button" class="btn" id="schedule-limit-cancel">取消修改</button>
          <button type="submit" class="btn primary" id="schedule-limit-save" disabled>保存限额</button>
        </div>
      </form>
      <div class="schedule-controls"><h3>扫描计划 <small id="schedule-count"></small></h3>
        <small id="schedule-status" role="status"></small>
      </div>
      <div id="schedule-list"></div>
      <small id="schedule-info">同一 UTC 分钟内，同仓库、分支和来源的计划只扫描一次，采用最严格的适用上限。重复候选不占名额。每日名额用完或没有新候选时，都可能显示“完成 · 新增 0 项”。需要扫描时若通道正被手动或间隔扫描占用，本次扫描失败。停机和暂停期间不补跑。删除计划不影响已入队任务。</small>
    </div>`;
  window.ForgePages.register(panel);
  const form = by("schedule-form"), list = by("schedule-list");
  const editor = by("schedule-limit-editor"), input = by("schedule-limit-input"), createLimit = by("schedule-max-new");
  const runStatus = {ok:"完成",running:"扫描中",failed:"扫描失败",unavailable:"来源不可用",cancelled:"已中止",
    interrupted:"服务中断",coalesced:"已合并同一时段的扫描"};
  const actionText = {create:"已保存扫描计划",limit:"已保存计划限额",enable:"计划已启用",disable:"计划已停用",remove:"计划已移除"};
  const utc = value => new Date(value).toISOString().slice(0,16).replace("T"," ") + " UTC";
  const sourceLabel = source => sources.get(source) || source;
  let data, edit, busy = false, dirty = false, generation = 0, timer, rendered;
  const say = text => by("schedule-status").textContent = text;
  function showQuota(board) {
    const el = by("schedule-quota"), n = board?.remaining, day = board?.quota_day;
    const valid = !board?.storage_fault && Number.isSafeInteger(n) && n>=0 && /^\d{4}-\d\d-\d\d$/.test(day);
    const text = !valid ? "" : "全局任务名额 · " + day + " UTC · " +
      (n ? "剩余 " + n + " 项，按实际入队扣减。" : "名额已用完，定时计划会跳过扫描。");
    el.hidden = !valid;
    el.classList.toggle("exhausted",valid && n===0);
    if (el.textContent!==text) el.textContent = text;
  }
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
  const editDirty = () => edit && input.value !== edit.initial;
  const canEdit = s => s && s.last_status!=="running" && /^[0-9a-f]{64}$/.test(s.revision);
  const actual = n => n ? "每次最多新增 " + n + " 项" : "无单次上限";
  // A more frequent peer may run before this occurrence. Use the forecast
  // for this plan's minute, never infer a group by comparing next_run values.
  function nextGroup(s) {
    if (!s.next_run || !s.enabled || !s.available || data.paused || data.storage_fault || !s.next_group) return "";
    const {plans,effective_limit:limit}=s.next_group;
    if (!Number.isSafeInteger(plans) || plans<2 || plans>data.schedules.length ||
        !Number.isSafeInteger(limit) || limit<0 || limit>10000 ||
        s.effective_limit>0 && (!limit || limit>s.effective_limit)) return "";
    return ["下次预计合并 "+plans+" 条计划，",limit ? "合计最多新增 "+limit+" 项" : "无单次上限"];
  }
  function preview(field, help) {
    const valid = /^[0-9]{1,5}$/.test(field.value) && Number(field.value)<=10000;
    field.setAttribute("aria-invalid",String(!valid));
    const global = data?.scan_limit || 0, own = Number(field.value);
    const limit = global && own ? Math.min(global,own) : global || own;
    const rule = global ? "全局上限为 " + global + " 项，取较小值。" : "全局未设单次上限。";
    const text = valid ? "可填 0 至 10000，0 表示继承。" + rule + actual(limit) + "。" : "请输入 0 至 10000 的整数。";
    if (help.textContent!==text) help.textContent = text;
    return valid;
  }
  function showEditor(plan) {
    edit = plan ? {id:plan.id,revision:plan.revision,initial:String(plan.max_new_tasks||0)} : undefined;
    input.value = edit?.initial || "";
    by("schedule-limit-identity").textContent = plan ?
      [plan.repo,plan.base,sourceLabel(plan.source),plan.cron].join(" · ") : "";
    form.hidden = !!edit;
    editor.hidden = !edit;
    if (!edit) by("schedule-limit-help").textContent = "";
    if (edit) {
      input.focus({preventScroll:true});
      input.select();
      editor.scrollIntoView({block:"nearest"});
    }
  }
  function controls() {
    const disabled = !data || data.storage_fault || busy || !window.pilotIsAdmin();
    by("schedule-refresh").disabled = busy;
    by("schedule-close").disabled = busy;
    by("schedule-submit").disabled = !preview(createLimit,by("schedule-max-help")) || disabled || !!edit || !data.repositories.length || !data.scanners.length ||
      data.schedules.length >= data.max_schedules;
    by("schedule-limit-conflict").hidden = !edit?.conflict;
    by("schedule-limit-reload").disabled = by("schedule-limit-cancel").disabled = busy;
    by("schedule-limit-save").disabled = !edit || !preview(input,by("schedule-limit-help")) || disabled ||
      edit.conflict || Number(input.value)===Number(edit.initial);
    for (const btn of list.querySelectorAll("button")) {
      btn.disabled = disabled || !!edit || btn.dataset.blocked === "true";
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
    showQuota(data);
    if (edit) {
      const plan = schedules.find(s=>s.id===edit.id);
      if (!canEdit(plan) || plan.revision!==edit.revision) edit.conflict = true;
    }
    const key = JSON.stringify([schedules,paused,storage_fault]);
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
      const group = nextGroup(s);
      // Older scans stored a placeholder zero at claim time. A completed
      // run already had a final count, even before the flag was introduced.
      const unverified = !Number.isSafeInteger(s.last_added) || s.last_added<0 ||
        (pending || s.last_status==="interrupted") && s.last_added_known!==true;
      const previous = s.last_status ? "上次 " + utc(s.last_minute) + " · " + runStatus[s.last_status] +
        (unverified ? " · 新增数未核实" : " · 新增 " + s.last_added + " 项") : "尚未执行";
      return `<article data-schedule-id="${esc(s.id)}">
        <div><h4>${esc(s.repo)} · ${esc(s.base)}</h4>
          <small>${esc(sourceLabel(s.source))} <code>${esc(s.cron)}</code></small>
          <small class="schedule-limit-value">${esc(s.max_new_tasks ? "计划上限 " + s.max_new_tasks + " 项" : "继承全局上限")} · ${esc(actual(s.effective_limit))}</small>
          ${next?`<small>${esc(next)}</small>`:""}
          ${group?`<small class="schedule-next-group">${group.map(part=>`<span>${esc(part)}</span>`).join("")}</small>`:""}
          <small class="schedule-last-run">${esc(previous)}</small>
          ${s.last_error?`<p class="schedule-warning">${esc(s.last_error)}</p>`:""}
        </div>
        <div class="schedule-ops">
          <span class="status ${s.enabled&&s.available&&!paused?"pr_open":"queued"}">${label}</span>
          <button type="button" class="btn" data-schedule-action="limit" data-blocked="${!canEdit(s)}">调整限额</button>
          <button type="button" class="btn" data-schedule-action="${s.enabled?"disable":"enable"}" data-blocked="${!s.enabled&&(!s.available||pending)}">${s.enabled?"停用":"启用"}</button>
          <button type="button" class="btn danger" data-schedule-action="remove" data-blocked="${pending}">移除</button>
        </div>
      </article>`;
    }).join("");
    if (focus) list.querySelector(`[data-schedule-id="${focus}"] button`)?.focus({preventScroll:true});
  }
  async function sync(command, automatic=false, reloadEdit=false) {
    if (!panel.open || busy || !window.pilotIsAdmin()) return;
    const id = ++generation;
    busy = true;
    controls();
    if (reloadEdit) editor.inert = true;
    if (command) {
      form.inert = editor.inert = true;
      say("正在保存…");
    }
    if (!automatic) failure("");
    try {
      if (command) {
        await window.pilotAPI("schedules",command);
        if (id!==generation) return;
        if (command.action==="create") dirty = false;
        if (command.action==="limit") showEditor();
        say(actionText[command.action]);
      }
      const fresh = await window.pilotAPI("schedules");
      if (id!==generation || !panel.open) return;
      data = fresh;
      render();
      if (reloadEdit && edit) {
        const plan = data.schedules.find(s=>s.id===edit.id);
        if (!canEdit(plan)) {
          failure(plan ? "当前无法修改此计划，请稍后再试。" : "该计划已移除，请取消修改。");
          return;
        }
        editor.inert = false;
        showEditor(plan);
      }
      if (!command && !automatic) say("已同步");
    } catch (err) {
      if (id===generation) {
        // A rejected or interrupted write must never rebase the draft silently.
        showQuota();
        if (command?.action==="limit" && edit) edit.conflict = true;
        failure(err.message);
        say("请刷新后核对计划");
      }
    } finally {
      if (id===generation) {
        form.inert = editor.inert = false;
        busy = false;
        controls();
      }
    }
  }
  function submit(command) {
    if (busy || !data || !window.pilotIsAdmin()) return;
    if (data.mode==="live" && ["create","enable","limit"].includes(command.action)) {
      if (!window.confirm("定时扫描会自动添加任务，可能产生模型费用并创建草稿 PR。确认继续？")) return;
      command.confirm_live = true;
    }
    sync(command);
  }
  form.oninput = () => {dirty=true;controls();};
  form.onsubmit = event => {
    event.preventDefault();
    if (by("schedule-submit").disabled) return;
    submit({action:"create",repo:by("schedule-repo").value,source:by("schedule-source").value,
      cron:by("schedule-cron").value,enabled:by("schedule-enabled").checked,max_new_tasks:Number(createLimit.value)});
  };
  editor.oninput = controls;
  editor.onsubmit = event => {
    event.preventDefault();
    if (!edit || by("schedule-limit-save").disabled) return;
    submit({action:"limit",id:edit.id,revision:edit.revision,max_new_tasks:Number(input.value)});
  };
  const discardLimit = () => !editDirty() || window.confirm("放弃尚未保存的限额修改？");
  by("schedule-limit-reload").onclick = () => {
    if (discardLimit()) sync(undefined,false,true);
  };
  by("schedule-limit-cancel").onclick = () => {
    if (!discardLimit()) return;
    const id = edit.id;
    showEditor();
    controls();
    failure("");
    say("");
    list.querySelector(`[data-schedule-id="${id}"] [data-schedule-action="limit"]`)?.focus();
  };
  list.onclick = event => {
    const button = event.target.closest("[data-schedule-action]");
    if (!button || button.disabled) return;
    const action = button.dataset.scheduleAction;
    const id = button.closest("[data-schedule-id]").dataset.scheduleId;
    if (action==="limit") {
      const plan = data.schedules.find(s=>s.id===id);
      if (!canEdit(plan)) return;
      failure("");
      say("");
      showEditor(plan);
      controls();
      return;
    }
    if (action==="remove" && !window.confirm("移除此扫描计划？已入队任务会保留。")) return;
    submit({action,id});
  };
  function close() {
    if (!busy && (!(dirty || editDirty()) || window.confirm("放弃尚未保存的计划修改？"))) panel.close();
  }
  function reset() {
    generation++;
    clearInterval(timer);
    data = rendered = undefined;
    busy = dirty = form.inert = editor.inert = false;
    showEditor();
    form.reset();
    for (const select of form.querySelectorAll("select")) {
      delete select.dataset.options;
      select.replaceChildren();
    }
    list.replaceChildren();
    by("schedule-count").textContent = "";
    by("schedule-note").hidden = true;
    by("schedule-note").textContent = "";
    showQuota();
    failure("");
    say("");
    controls();
  }
  by("schedule-refresh").onclick = () => sync();
  by("schedule-close").onclick = close;
  by("schedules-open").onclick = () => {
    if (!window.pilotIsAdmin()) return;
    window.ForgePages.open(panel);
    say("正在读取计划…");
    sync();
    timer = setInterval(()=>{if (!document.hidden) sync(undefined,true);},15000);
  };
  panel.oncancel = e => {e.preventDefault();close();};
  panel.onclose = reset;
  window.addEventListener("forgepilot:logout",()=>{panel.close();reset();});
  window.addEventListener("beforeunload",event=>{if (dirty || editDirty()){event.preventDefault();event.returnValue=true;}});
})();
