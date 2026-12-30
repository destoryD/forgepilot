"use strict";
(() => {
  const by = id => document.getElementById(id);
  const modal = by("task-labels-dialog"), input = by("task-labels-input");
  const save = by("task-labels-save");
  const copyFields = ["repo","title","description"];
  let edit, draft, blocked = true;

  function chips(values,limit=12) {
    if (!values?.length) return "";
    const shown = values.slice(0,limit).map(text=>
      '<span class="task-label" title="'+esc(text)+'">'+esc(text)+'</span>');
    if (values.length>limit) shown.push('<span class="task-more" title="'+
      esc(values.slice(limit).join("、"))+'">+'+(values.length-limit)+'</span>');
    return '<div class="task-chips">'+shown.join("")+'</div>';
  }

  function validateLabels() {
    if (!edit || !modal.open) return [];
    const current = state?.tasks.find(t=>t.id===edit.id);
    const stale = current && JSON.stringify(current.labels || [])!==edit.original;
    const names = input.value.split(/[,，、\n]/).map(s=>s.trim()).filter(Boolean);
    const unique = new Set(names.map(s=>s.toLowerCase()));
    const message = !current || current.archived ? "任务不可用或已归档，请先恢复任务。" :
      stale ? "其他会话已更新标签。请载入最新标签后再编辑。" :
      names.length>12 ? "每个任务最多可设置 12 个标签。" :
      names.some(name=>[...name].length>24) ? "每个标签最多 24 个字符。" :
      names.some(name=>!/^[-\p{L}\p{M}\p{Nd} _+.\/:]+$/u.test(name)) ? "标签中含有不支持的字符，请检查输入。" :
      names.length!==unique.size ? "标签不能重复，比较时忽略大小写。" : "";
    const error = by("task-labels-error");
    error.hidden = !message;
    if (error.textContent!==message) error.textContent = message;
    input.setAttribute("aria-invalid",String(!!message));
    by("task-labels-reload").hidden = !stale || current.archived;
    by("task-labels-clear").disabled = blocked || !input.value;
    by("task-labels-count").textContent = names.length+" / 12 个标签";
    by("task-labels-preview").innerHTML = chips(names);
    save.disabled = blocked || !!message || JSON.stringify(names)===edit.original;
    return names;
  }

  function beginLabels(t) {
    if (!t || t.archived || blocked || !window.pilotCanOperate()) return;
    const values = t.labels || [];
    edit = {id:t.id, original:JSON.stringify(values)};
    by("task-labels-task").textContent = t.title;
    input.value = values.join("，");
    if (!modal.open) modal.showModal();
    validateLabels();
    input.focus();
  }

  function clearLabels() {
    edit = undefined;
    input.value = "";
    for (const id of ["task","preview","error","count"]) by("task-labels-"+id).replaceChildren();
  }
  input.oninput = validateLabels;
  by("task-labels-reload").onclick = () => beginLabels(state.tasks.find(t=>t.id===edit.id));
  by("task-labels-clear").onclick = () => {
    input.value = "";
    validateLabels();
    input.focus();
  };
  by("task-labels-form").onsubmit = e => {
    e.preventDefault();
    const labels = validateLabels();
    if (!edit || save.disabled || !window.pilotCanOperate()) return;
    post("tasks/"+encodeURIComponent(edit.id)+"/labels",{labels},"标签已保存",()=>modal.close());
  };
  modal.onclose = clearLabels;

  function bind(t) {
    const copy = by("task-copy"), labels = by("task-labels-edit");
    if (copy) {
      const uncertain = Boolean(by("publication-note"));
      copy.disabled = blocked || uncertain || !state.repositories.length;
      if (uncertain) copy.title = "请先核对原 PR 的发布结果";
      copy.onclick = () => {
        if (blocked || uncertain || !window.pilotCanOperate()) return;
        if (by("detail").open) by("detail").close();
        openCreateForm(t);
      };
    }
    if (labels) {
      labels.disabled = blocked;
      labels.onclick = () => beginLabels(t);
    }
  }

  function prefill(t) {
    draft = Object.fromEntries(copyFields.map(id=>[id,by(id).value]));
    draft.origin = {id:t.id,description:t.description || ""};
    by("new-title").textContent = "复制为新任务";
    by("title").setAttribute("aria-describedby","title-count title-error copy-origin copy-warning");
    by("copy-origin").textContent = "复制自 "+source(t)+" · "+t.repo+" · "+t.id;
    by("copy-source").hidden = false;
    by("repo").value = t.repo;
    by("title").value = t.title;
    by("description").value = t.description || "";
  }

  function finishCopy(restore) {
    if (draft && restore) {
      for (const id of copyFields) by(id).value = draft[id];
    }
    draft = undefined;
    by("new-title").textContent = "新建任务";
    by("title").setAttribute("aria-describedby","title-count title-error");
    by("copy-source").hidden = by("copy-warning").hidden = true;
    by("copy-origin").textContent = by("copy-warning").textContent = "";
  }
  by("create").addEventListener("close",()=>{
    submitting(false);
    finishCopy(true);
  });
  by("create").addEventListener("cancel",event=>{
    if (by("create-form").getAttribute("aria-busy")==="true") event.preventDefault();
  });
  by("create-form").addEventListener("input",()=>{
    by("create-error").hidden = true;
    validateCreate();
  });

  // Keep the submitted draft intact until the controller accepts or rejects it.
  function submitting(busy) {
    by("create-form").setAttribute("aria-busy",String(busy));
    by("repo").disabled = by("title").readOnly = by("description").readOnly = busy;
    for (const b of by("create-form").querySelectorAll("[data-close]")) b.disabled = busy;
    by("submit").textContent = busy ? "正在创建…" : "创建任务";
  }

  function createError(error) {
    submitting(false);
    const message = error.status>=400 && error.status<500 ? "未能创建任务。"+error.message :
      "暂时无法确认创建结果。已保留填写内容，请先在看板核对任务，避免重复提交。";
    if (!by("create").open) return notify(message,true);
    const box=by("create-error");
    box.textContent=message;
    box.hidden=false;
    box.focus();
  }

  function update(disabled,saving) {
    blocked = disabled || !window.pilotCanOperate();
    if (by("task-copy")) by("task-copy").disabled = blocked || !!by("publication-note") || !state?.repositories.length;
    if (by("task-labels-edit")) by("task-labels-edit").disabled = blocked;
    validateLabels();
    if (by("create").open) {
      submitting(saving);
      validateCreate();
    }
  }

  // Match the server's Unicode space separators. A control at either end
  // must still fail validation instead of being removed by String.trim().
  function trimTitle(s) {
    let a=0, b=s.length;
    while (a<b && /\p{Zs}/u.test(s[a])) a++;
    while (b>a && /\p{Zs}/u.test(s[b-1])) b--;
    return s.slice(a,b);
  }

  // HTML maxlength counts UTF-16 code units. Count code points instead
  // and keep the entire pasted text editable when it exceeds the limit.
  function checkField(id,text,limit,invalid,message) {
    let n=0;
    for (const ch of text) n++;
    const counter = by(id+"-count"), error = by(id+"-error");
    const count = n+" / "+limit;
    if (counter.textContent!==count) counter.textContent=count;
    const bad = invalid || n>limit;
    by(id).setAttribute("aria-invalid",String(bad));
    const issue=bad ? message : "";
    if (error.textContent!==issue) error.textContent=issue;
    error.hidden = !bad;
    return !bad;
  }

  function validateCreate() {
    if (!by("create").open || !state) return;
    const raw=by("title").value, title=trimTitle(raw);
    const description=by("description").value, repo=by("repo").value;
    const validTitle=checkField("title",title,160,(!title && raw!=="") || /[\p{Cc}\p{Cs}\u2028\u2029]/u.test(title),
      "标题须为 1–160 个字符，不能含换行或控制字符");
    const validDescription=checkField("description",description,4000,/(?![\r\n\t])[\p{Cc}\p{Cs}]/u.test(description),
      "描述最多 4000 个字符，不能含异常控制字符");
    const warning=draft && validTitle && validDescription ? copyWarning(repo,title) : "";
    by("copy-warning").hidden = !warning;
    if (by("copy-warning").textContent!==warning) by("copy-warning").textContent=warning;
    by("submit").disabled = blocked || !state.repositories.includes(repo) || !title || !validTitle || !validDescription || !!warning;
    if (!by("submit").disabled) return {repo,title,description};
  }

  function copyWarning(repo,title) {
    const plain=s=>s.trim().replace(/\r\n?/g,"\n");
    const retained = state.tasks.some(t=>t.status==="cancelled" && (t.pr_number>0 || t.cost_usd>0) &&
      t.repo===repo && trimTitle(t.title).toLowerCase()===title.toLowerCase() &&
      (t.source==="manual" || t.id===draft.origin.id && plain(draft.origin.description)===plain(by("description").value)));
    const duplicate = state.tasks.some(t=>t.repo===repo && t.source==="manual" &&
      !["cancelled","merged","closed"].includes(t.status) && trimTitle(t.title).toLowerCase()===title.toLowerCase());
    return !repo ? "原仓库不可用，请重新选择目标仓库。" :
      retained ? "已取消的原任务仍保留费用或 PR。请在原任务中重新执行，或修改标题以创建独立任务。" :
      duplicate ? "这个仓库已有同名手动任务，请修改标题或选择其他仓库。" : "";
  }

  window.addEventListener("forgepilot:logout",()=>{
    finishCopy(false);
    clearLabels();
    blocked = true;
  });
  window.ForgeTasks = {chips,bind,prefill,update,validateCreate,createError,trimTitle};
})();
