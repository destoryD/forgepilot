"use strict";
(() => {
  const byId = id => document.getElementById(id);
  const escape = s => String(s ?? "").replace(/[&<>"']/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c]));
  const dialog = document.createElement("dialog");
  dialog.id = "goals-dialog";
  dialog.setAttribute("aria-labelledby","goal-heading");
  dialog.innerHTML = `
    <header class="dialog-title">
      <h2 id="goal-heading">长期目标</h2>
      <span id="goal-count"></span>
      <button type="button" class="plain square" id="goal-close" aria-label="关闭长期目标">${icon("close")}</button>
    </header>
    <p id="goal-error" role="alert" hidden></p>
    <div id="goal-browser">
      <div class="goal-controls">
        <span id="goal-summary"></span>
        <button type="button" id="goal-refresh" class="plain square" aria-label="刷新目标">${icon("refresh")}</button>
        <button type="button" id="goal-new" class="btn primary" hidden>${icon("plus")}新建目标</button>
      </div>
      <p id="goal-status" role="status" hidden></p>
      <div id="goal-content"></div>
    </div>
    <form id="goal-form" hidden>
      <div class="body">
        <div class="goal-fields">
          <label>目标名称<input required id="goal-title" maxlength="120" placeholder="例如，完善结算流程"></label>
          <label>仓库<select required id="goal-repo"></select></label>
        </div>
        <label>目标说明（可选）<textarea rows="2" maxlength="800" id="goal-description" placeholder="所有任务共享的背景、约束和验收标准"></textarea></label>
        <div class="goal-caption"><h3>拆分任务</h3><span id="goal-count-steps"></span></div>
        <details id="goal-import">
          <summary>从 Markdown 清单拆分</summary>
          <p class="goal-help">每个列表项生成一项任务，标题作为里程碑，缩进文本作为说明。自动忽略已完成的复选框。只生成预览，不调用模型。</p>
          <label>需求清单<textarea id="goal-outline" rows="5" maxlength="22000" spellcheck="false" placeholder="## 实现&#10;- [ ] 核对金额边界&#10;  保留旧接口&#10;## 验收&#10;- 补充回归测试"></textarea></label>
          <div class="goal-import-actions">
            <label>依赖方式<select id="goal-order">
              <option value="phase">同阶段并行，阶段间串行</option>
              <option value="serial">按清单顺序逐项执行</option>
              <option value="independent">所有任务互相独立</option>
            </select></label>
            <button type="button" class="btn" id="goal-preview">预览拆分</button>
          </div>
          <div id="goal-preview-box" hidden>
            <p id="goal-preview-count" role="status"></p>
            <ol id="goal-preview-list"></ol>
            <button id="goal-apply" type="button" class="btn primary">填入任务列表</button>
          </div>
        </details>
        <div id="goal-steps"></div>
        <button id="goal-add" type="button" class="btn">${icon("plus")}添加任务</button>
        <p id="goal-guidance"></p>
      </div>
      <footer>
        <button type="button" class="btn" id="goal-back">取消</button>
        <button type="submit" class="btn primary" id="goal-submit">创建目标并排队</button>
      </footer>
    </form>`;
  document.body.append(dialog);
  const form = byId("goal-form"), steps = byId("goal-steps"), content = byId("goal-content");
  const operate = () => window.pilotCanOperate();
  const stateText = {
    queued:"排队中",running:"编码中",testing:"测试中",reviewing:"审查中",publishing:"发布中",
    awaiting_approval:"待审批",merged:"已合并",closed:"已关闭",cancelled:"已取消",failed:"失败",pr_open:"等待合并"
  };
  let board, selected, timer, serial = 0, counter = 0, loading = false, saving = false, dirty = false;
  let lastRender;
  let preview, previewGeneration=0;
  function clearPreview(){
    previewGeneration++;
    preview=undefined;
    byId("goal-preview-list").replaceChildren();
    byId("goal-preview-box").hidden=true;
    byId("goal-preview").disabled=false;
    byId("goal-preview").textContent="预览拆分";
  }
  for(const id of ["goal-outline","goal-order","goal-repo"]) byId(id).addEventListener("input",clearPreview);
  byId("goal-preview").onclick=async()=>{
    const outline=byId("goal-outline").value.trim();
    clearPreview();
    if(!outline)return explain("请先粘贴任务清单。");
    explain("");
    const ticket=previewGeneration;
    byId("goal-preview").disabled=true;
    byId("goal-preview").textContent="正在拆分…";
    try{
      const result=await window.pilotAPI("goals/preview",{outline,repo:byId("goal-repo").value,order:byId("goal-order").value});
      if(ticket!==previewGeneration || saving || form.hidden || !dialog.open) return;
      preview=result;
      const available=Math.min(board.max_tasks,board.remaining,result.remaining);
      byId("goal-preview-count").textContent="共 "+result.steps.length+" 项，已略过 "+result.skipped+" 项已完成任务。"+
        (available<result.steps.length?"今日剩余 "+available+" 个名额，请减少任务或重新加载。":"可在填入后继续编辑。");
      byId("goal-apply").disabled=result.steps.length>available;
      byId("goal-preview-list").replaceChildren(...result.steps.map(item=>{
        const line=document.createElement("li"),caption=document.createElement("small");
        line.textContent=item.title;
        caption.textContent=[item.milestone,item.depends_on?.length?"等待 "+item.depends_on.map(n=>"#"+n).join("、"):"无依赖"].filter(Boolean).join(" · ");
        line.append(caption);
        return line;
      }));
      byId("goal-preview-box").hidden=false;
      byId("goal-preview-box").scrollIntoView({block:"nearest"});
    }catch(err){if(ticket===previewGeneration) explain(err.message);}
    finally{if(ticket===previewGeneration){byId("goal-preview").disabled=false;byId("goal-preview").textContent="预览拆分";}}
  };
  byId("goal-apply").onclick=()=>{
    if(!preview || saving || !operate() || byId("goal-apply").disabled)return;
    const edited=steps.children.length>1 || [...steps.querySelectorAll("input,textarea")].some(el=>el.type==="checkbox"?el.checked:el.value.trim());
    if(edited && !window.confirm("用预览内容替换当前尚未提交的任务列表？"))return;
    steps.replaceChildren();
    for(const item of preview.steps){
      const row=addStep(false),f=fields(row);
      f.title.value=item.title;
      f.description.value=item.description||"";
      f.milestone.value=item.milestone||"";
    }
    dependencies();
    preview.steps.forEach((item,i)=>{
      const inputs=steps.children[i].querySelectorAll("[data-goal-dependency]");
      for(const parent of item.depends_on||[]) inputs[parent-1].checked=true;
    });
    clearPreview();
    byId("goal-outline").value="";
    byId("goal-import").open=false;
    dirty=true;
    explain("");
    fields(steps.firstElementChild).title.focus();
  };
  const explain = message => {
    byId("goal-error").textContent = message;
    byId("goal-error").hidden = !message;
  };
  function status(message) {
    byId("goal-status").textContent = message;
    byId("goal-status").hidden = !message;
  }
  function close() {
    if (saving || dirty && !window.confirm("放弃尚未保存的目标和任务？")) return;
    dirty = false;
    dialog.close();
  }
  function reset() {
    clearPreview();
    clearInterval(timer);
    serial++;
    board = lastRender = undefined;
    loading = saving = dirty = false;
    form.reset();
    form.hidden = true;
    form.querySelector(".body").inert = false;
    byId("goal-submit").disabled = false;
    steps.replaceChildren();
    byId("goal-repo").replaceChildren();
    content.replaceChildren();
    byId("goal-browser").hidden = false;
    byId("goal-heading").textContent = "长期目标";
    byId("goal-new").hidden = true;
    byId("goal-close").disabled = byId("goal-back").disabled = byId("goal-refresh").disabled = false;
    byId("goal-count").textContent = byId("goal-summary").textContent = "";
    explain("");
    status("");
  }

  function detail(g) {
    const count = g.steps.length, done = g.completed === count;
    const milestoneCounts = new Map();
    const demo = board.mode === "demo";
    const rows = g.steps.map((task, i) => {
      const finished = task.status === "merged" || demo && task.status === "pr_open";
      if (task.milestone) {
        const m = milestoneCounts.get(task.milestone) || {done:0, count:0};
        m.count++;
        if (finished) m.done++;
        milestoneCounts.set(task.milestone,m);
      }
      const label = task.paused ? "已暂停" : finished && demo ? "演示完成" : task.waiting ? "等待前置任务" :
        task.blocked && task.status === "queued" ? "前置任务受阻" : stateText[task.status] || task.status;
      const meta = [
        task.milestone, task.prioritized ? "优先" : "", task.archived ? "已归档" : "",
        task.depends_on?.length ? "依赖 " + task.depends_on.map(n=>"#"+n).join("、") : "无依赖"
      ].filter(Boolean);
      return `<button class="goal-task" type="button" data-goal-task="${escape(task.id)}">
        <span class="goal-number">${String(i+1).padStart(2,"0")}</span>
        <span><strong>${escape(task.title)}</strong><small>${escape(meta.join(" · "))}</small></span>
        <span class="goal-state ${finished?"complete":task.blocked?"blocked":task.waiting?"waiting":""}">${escape(label)}</span>
        ${icon("right")}</button>`;
    });
    const milestones = Array.from(milestoneCounts, ([name, items]) =>
      `<span>${escape(name)} <b>${items.done}/${items.count}</b></span>`).join("");
    return `<section id="goal-selected">
      <div class="goal-caption"><h3>${escape(g.title)}</h3><strong>${Math.floor(g.completed*100/count)}%</strong></div>
      <small>${escape(g.repo)} · ${escape(g.base)} · ${new Date(g.created_at).toLocaleDateString("zh-CN")}</small>
      ${g.description ? `<p class="goal-description">${escape(g.description)}</p>` : ""}
      <progress max="${count}" value="${g.completed}" aria-label="目标进度"></progress>
      <div class="goal-caption"><small>${g.completed}/${count} 完成 · ${g.blocked} 受阻 · ${g.waiting} 等待依赖</small><small>费用 $${g.cost_usd.toFixed(2)}</small></div>
      ${milestones ? `<div class="goal-milestones">${milestones}</div>` : ""}
      ${g.disabled && !done ? '<p class="goal-warning">仓库已停用、已移除或目标分支已变更，请检查设置。</p>' : ""}
      ${g.blocked ? '<p class="goal-warning">打开失败或取消的任务可查看原因并重试。已关闭且未合并的 PR 不会解锁后续任务。</p>' : ""}
      <div class="goal-task-list">${rows.join("")}</div>
      <p class="goal-help">${demo ? "本地演示使用固定补丁，演示草稿就绪即解锁后续任务。" : "仅在前置 PR 均合并后解锁。打开任务可查看执行记录、处理审批和同步 PR。"}</p>
    </section>`;
  }
  function render() {
    if (!board || !form.hidden) return;
    const {goals,storage_fault,remaining,repositories,paused} = board;
    byId("goal-count").textContent = goals.length + " 个目标";
    byId("goal-new").hidden = !operate();
    byId("goal-new").disabled = storage_fault || !remaining || !repositories.length;
    byId("goal-summary").textContent = (board.mode === "demo" ? "本地演示" : "正式环境") + " · 今日还可创建 " + remaining + " 个任务";
    status(storage_fault ? "存储异常，暂时无法创建任务。" : !repositories.length ? "没有启用的仓库，请先检查系统设置。" :
      !remaining ? "今日任务额度已用完，UTC 零点重置。" : paused ? "调度已暂停，新建的任务会保留在队列中。" : "");
    const active = goals.find(g => g.id === selected) || goals[0];
    selected = active?.id;
    const key = JSON.stringify([selected,goals]);
    if (key === lastRender) return;
    lastRender = key;
    if (!active) {
      content.innerHTML = `<section class="goal-empty">${icon("tasks")}<h3>尚无长期目标</h3>
        <p>把一项需求分成多个任务，为任务指定里程碑和依赖关系。<br>独立任务可以并行，依赖任务将按顺序执行。</p></section>`;
      return;
    }
    const scroll = byId("goal-selected")?.scrollTop || 0;
    const focus = document.activeElement?.dataset;
    const list = goals.map(g=>`<button data-goal-id="${escape(g.id)}" aria-pressed="${selected===g.id}" type="button">
      <strong>${escape(g.title)}</strong><small>${escape(g.repo)}</small>
      <progress max="${g.steps.length}" value="${g.completed}" aria-label="完成任务数"></progress>
      <small>${g.completed} / ${g.steps.length} 完成${g.blocked?" · "+g.blocked+" 受阻":""}</small></button>`).join("");
    content.innerHTML = `<nav aria-label="选择目标">${list}</nav>${detail(active)}`;
    byId("goal-selected").scrollTop = scroll;
    if (focus?.goalTask || focus?.goalId) {
      for (const b of content.querySelectorAll("button")) {
        if (focus.goalTask && focus.goalTask===b.dataset.goalTask || focus.goalId && focus.goalId===b.dataset.goalId) b.focus({preventScroll:true});
      }
    }
  }
  async function load() {
    if (!dialog.open || loading || saving || !form.hidden) return;
    const request = ++serial;
    loading = true;
    byId("goal-refresh").disabled = true;
    try {
      const data = await window.pilotAPI("goals");
      if (request !== serial || !dialog.open || !form.hidden) return;
      board = data;
      explain("");
      render();
    } catch (error) {
      if (request === serial && dialog.open && form.hidden) {
        status("");
        explain("目标同步失败，请刷新重试。" + error.message);
        byId("goal-new").disabled = true;
      }
    } finally {
      if (request === serial) loading = byId("goal-refresh").disabled = false;
    }
  }

  function fields(node) {
    const find = key => node.querySelector("[data-goal-"+key+"]");
    return {title:find("title"),description:find("description"),milestone:find("milestone"),priority:find("priority")};
  }
  function dependencies() {
    const nodes = [...steps.children];
    for (const [idx, node] of nodes.entries()) {
      const zone = node.querySelector(".goal-deps");
      const chosen = new Set([...zone.querySelectorAll("input:checked")].map(c=>c.value));
      node.querySelector("legend").textContent = "任务 " + (idx+1);
      node.querySelector("[data-goal-remove]").hidden = nodes.length === 1;
      zone.hidden = !idx;
      zone.innerHTML = idx ? "<span>等待以下任务完成</span>" + nodes.slice(0,idx).map((parent,i) =>
        `<label><input type="checkbox" data-goal-dependency value="${parent.dataset.step}" ${chosen.has(parent.dataset.step)?"checked":""}>
          <span>#${i+1} ${escape(fields(parent).title.value.trim() || "未命名任务")}</span></label>`).join("") : "";
    }
    const limit = Math.min(board.remaining,board.max_tasks);
    byId("goal-count-steps").textContent = nodes.length + " / " + limit;
    byId("goal-add").disabled = nodes.length >= limit;
  }
  function addStep(update=true) {
    if (steps.children.length >= Math.min(board.remaining,board.max_tasks)) return;
    const node = document.createElement("fieldset");
    node.dataset.step = String(++counter);
    node.innerHTML = `<legend></legend>
      <button type="button" data-goal-remove class="plain" aria-label="移除任务">移除</button>
      <div class="goal-fields">
        <label>任务名称<input required data-goal-title maxlength="140" placeholder="明确一个可独立验收的改动"></label>
        <label>里程碑（可选）<input data-goal-milestone maxlength="40" placeholder="例如，第一阶段"></label>
      </div>
      <label>任务描述（可选）<textarea data-goal-description maxlength="700" rows="2" placeholder="本次范围、测试用例或验收要求"></textarea></label>
      <label class="goal-priority"><input type="checkbox" data-goal-priority> 优先调度</label>
      <div class="goal-deps"></div>`;
    steps.append(node);
    if(update) dependencies();
    return node;
  }
  function start() {
    if (!board || !operate() || saving) return;
    serial++;
    loading = false;
    form.reset();
    clearPreview();
    byId("goal-import").open=false;
    byId("goal-repo").replaceChildren(...board.repositories.map(r => new Option(r,r)));
    byId("goal-browser").hidden = true;
    byId("goal-heading").textContent = "新建长期目标";
    byId("goal-count").textContent = "";
    explain("");
    form.hidden = false;
    steps.replaceChildren();
    addStep();
    dirty = false;
    byId("goal-guidance").textContent = board.mode === "demo" ?
      "本地演示使用固定补丁，不会写入 GitHub。目标和任务将一起保存。" :
      "每项任务各占用一个今日任务名额，可能产生模型费用并创建草稿 PR。所有依赖 PR 合并后，后续任务才会执行。";
    form.querySelector(".body").scrollTop = 0;
    byId("goal-title").focus();
  }
  function back(nextID) {
    clearPreview();
    dirty = false;
    form.hidden = true;
    form.reset();
    steps.replaceChildren();
    byId("goal-heading").textContent = "长期目标";
    byId("goal-browser").hidden = false;
    byId("goal-refresh").disabled = false;
    explain("");
    if (nextID) {
      selected = nextID;
      byId("goal-new").disabled = true;
      status("目标已保存，正在同步进度…");
    } else render();
    load();
  }
  form.oninput = event => {
    dirty = true;
    if (event.target.hasAttribute("data-goal-title")) dependencies();
  };
  steps.onclick = event => {
    const remove = event.target.closest("[data-goal-remove]");
    if (!remove || steps.children.length<=1 || saving) return;
    const row = remove.closest("fieldset");
    const referenced = [...steps.querySelectorAll("[data-goal-dependency]:checked")].some(c=>c.value===row.dataset.step);
    if (referenced && !window.confirm("移除此任务也会解除其他任务对它的依赖。继续移除？")) return;
    row.remove();
    dependencies();
    dirty = true;
  };
  form.onsubmit = async event => {
    event.preventDefault();
    if (saving || !board || !operate()) return;
    if(byId("goal-outline").value.trim() && !window.confirm("清单尚未填入任务列表。忽略清单，仅提交下方已编辑的任务？"))return;
    const nodes = [...steps.children];
    const payload = {
      title:byId("goal-title").value.trim(), repo:byId("goal-repo").value,description:byId("goal-description").value.trim(),
      steps:nodes.map(node=>{
        const f = fields(node);
        return {title:f.title.value.trim(),description:f.description.value.trim(),milestone:f.milestone.value.trim(),priority:f.priority.checked,
          depends_on:[...node.querySelectorAll("[data-goal-dependency]:checked")].map(c=>nodes.findIndex(n=>n.dataset.step===c.value)+1)};
      })
    };
    if (!payload.title || payload.steps.some(s=>!s.title)) return explain("请填写目标和每项任务的名称。");
    if (new TextEncoder().encode(JSON.stringify(payload)).length>128*1024) return explain("计划总长度超过 128 KiB，请缩短说明或减少任务。");
    if (board.mode === "live" && !window.confirm("在 "+payload.repo+" 创建 "+nodes.length+" 个任务？执行可能产生费用并写入草稿 PR。")) return;
    const request = ++serial;
    saving = true;
    byId("goal-close").disabled = byId("goal-submit").disabled = byId("goal-back").disabled = true;
    form.querySelector(".body").inert = true;
    explain("");
    try {
      const result = await window.pilotAPI("goals",payload);
      if (request!==serial || !dialog.open) return;
      await window.refreshPilot();
      if (request!==serial || !dialog.open) return;
      saving = false;
      back(result.id);
    } catch (error) {
      if (dialog.open && !form.hidden && request===serial) explain(error.message);
    } finally {
      saving = false;
      byId("goal-close").disabled = byId("goal-submit").disabled = byId("goal-back").disabled = false;
      form.querySelector(".body").inert = false;
    }
  };
  content.onclick = async event => {
    const target = event.target.closest("button");
    if (!target) return;
    if (target.dataset.goalId) {
      selected = target.dataset.goalId;
      render();
      byId("goal-selected").scrollTop = 0;
    } else if (target.dataset.goalTask) {
      await window.refreshPilot();
      if (!dialog.open || !form.hidden) return;
      dialog.close();
      window.openPilotTask(target.dataset.goalTask);
    }
  };
  byId("goal-new").onclick = start;
  byId("goal-refresh").onclick = load;
  byId("goal-add").onclick = () => {
    const node = addStep();
    if (node) {dirty = true; fields(node).title.focus();}
  };
  byId("goal-back").onclick = () => {
    if (!dirty || window.confirm("放弃尚未保存的目标和任务？")) back();
  };
  byId("goal-close").onclick = close;
  byId("goals-open").onclick = () => {
    dialog.showModal();
    status("正在加载目标…");
    load();
    timer = setInterval(() => { if (!document.hidden) load(); },3000);
  };
  dialog.oncancel = event => {event.preventDefault();close();};
  dialog.onclose = reset;
  window.addEventListener("forgepilot:logout",()=>{selected=undefined; dialog.close();reset();});
  window.addEventListener("beforeunload",e=>{if(dirty){e.preventDefault();e.returnValue=true;}});
})();
