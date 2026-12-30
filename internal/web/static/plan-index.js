"use strict";
// This picker reads the local index. Never rebuild it, read code, or submit
// the current search query, symbols or repository metadata to the planner.
window.ForgePlanIndex = function({repo,active,changed,refresh}) {
  const get = name => document.getElementById("goal-index-"+name);
  const root = get("picker");
  root.innerHTML = `
    <label class="gix-check" id="goal-index-choose"><input type="checkbox" id="goal-index-enable" aria-controls="goal-index-panel">
      <span>从项目知识库选择文件路径 <small>可选 · 最多 8 条</small></span></label>
    <div id="goal-index-panel" hidden>
      <p id="goal-index-note">这里查询的是本地索引，可能与当前代码有差异。只发送你确认的路径，不发送代码或符号。模型生成的草稿可能包含文件名。</p>
      <div class="gix-columns">
        <div>
          <div class="gix-search">
            <input id="goal-index-q" type="search" maxlength="120" aria-label="搜索已索引的文件" placeholder="搜索路径或符号" autocomplete="off" spellcheck="false">
            <button class="btn" type="button" id="goal-index-search">搜索</button>
          </div>
          <small role="status" id="goal-index-status"></small>
          <div id="goal-index-results" role="group" aria-label="可选文件"></div>
          <div id="goal-index-paging" hidden>
            <button id="goal-index-prev" class="plain" type="button">上一页</button>
            <small id="goal-index-page"></small>
            <button id="goal-index-next" class="plain" type="button">下一页</button>
          </div>
        </div>
        <div>
          <strong id="goal-index-count" role="status"></strong>
          <div id="goal-index-picked" role="group" aria-label="已选文件"></div>
        </div>
      </div>
    </div>
    <label class="gix-check" id="goal-index-recover"><input type="checkbox" id="goal-original-enable" aria-controls="goal-index-original">
      <span>索引已变化，按原路径找回草稿</span></label>
    <div id="goal-index-original" hidden>
      <label>原来选中的文件路径
        <textarea id="goal-original-paths" rows="3" placeholder="每行一条，最多 8 条" spellcheck="false" autocomplete="off" aria-describedby="goal-index-original-note"></textarea>
      </label>
      <small id="goal-index-original-note" role="status"></small>
    </div>`;
  get("approval").innerHTML = `
    <div id="goal-index-quote"></div>
    <label class="gix-check"><input type="checkbox" id="goal-index-confirm">
      <span>我已核对以上路径，同意在本次规划中发给所示模型。</span></label>`;
  const enable=get("enable"), consent=get("confirm"), picked=get("picked"), results=get("results"), query=get("q");
  const manual=document.getElementById("goal-original-enable"), original=document.getElementById("goal-original-paths");
  const selected=new Set(), limit=8;
  // Use the old paths only to match receipts, never for a quote or a model call.
  const originals=()=>original.value.split("\n").map(p=>p.trim()).filter(Boolean);
  function originalIssue() {
    const list=originals();
    if (state?.restore_required) return "请先核对还原记录，再找回含路径的草稿。";
    if (!list.length) return "输入原来的相对路径。这里只查找已保存的草稿，不读取文件或调用模型。";
    if (list.length>limit) return "最多填写 8 条原路径。";
    if (new Set(list).size!==list.length) return "路径有重复，请每条只填一次。";
    return "";
  }
  let reader, busy=false, page=1, pages=1, term="", snapshot="";
  const paths=()=>[...selected].sort();
  function clearQuote() {
    consent.checked=false;
    get("approval").hidden=true;
    get("quote").replaceChildren();
  }
  function update() {
    const locked=busy || !!state?.restore_required;
    get("choose").hidden=manual.checked;
    get("recover").hidden=enable.checked;
    get("original").hidden=!manual.checked;
    get("original-note").textContent=manual.checked ?
      originalIssue() || "仅匹配已保存的草稿，仍需当前仓库权限。" : "";
    manual.disabled=busy || enable.checked || (!manual.checked && locked);
    original.disabled=locked;
    enable.disabled=busy || manual.checked || (!enable.checked && locked);
    consent.disabled=locked;
    query.disabled=get("search").disabled=locked;
    get("prev").disabled=locked || !!reader || page<=1;
    get("next").disabled=locked || !!reader || page>=pages;
    for (const box of results.querySelectorAll("input")) {
      box.checked=selected.has(box.value);
      box.disabled=locked || (!box.checked && selected.size>=limit);
    }
    for (const remove of picked.querySelectorAll("button")) remove.disabled=busy;
  }
  function drawPicked() {
    get("count").textContent="已选路径 · "+selected.size+" / "+limit;
    picked.replaceChildren(...paths().map(path=>{
      const row=document.createElement("div"), code=document.createElement("code"), remove=document.createElement("button");
      code.textContent=path;
      remove.type="button";
      remove.className="plain";
      remove.dataset.removePath=path;
      remove.setAttribute("aria-label","移除 "+path);
      remove.innerHTML=icon("close");
      remove.onclick=()=>{
        const position=[...picked.children].indexOf(row);
        selected.delete(path);
        drawPicked();
        changed();
        const next=picked.children[position] || picked.lastElementChild;
        (next?.querySelector("button") || query).focus({preventScroll:true});
      };
      row.append(code,remove);
      return row;
    }));
    if (!selected.size) {
      const help=document.createElement("small");
      help.textContent="选择文件后可以先核对清单和报价。";
      picked.append(help);
    }
    update();
  }
  function drawFiles(files) {
    results.replaceChildren(...files.map(({path})=>{
      const label=document.createElement("label"), box=document.createElement("input"), code=document.createElement("code");
      label.className="gix-check";
      box.type="checkbox";
      box.value=path;
      code.textContent=path;
      box.onchange=()=>{
        if (busy || !active() || !enable.checked || state?.restore_required) return update();
        if (!box.checked) selected.delete(path);
        else if (selected.size<limit) selected.add(path);
        drawPicked();
        changed();
      };
      label.append(box,code);
      return label;
    }));
    results.scrollTop=0;
  }
  async function search(number=1,q=query.value.trim()) {
    if (!active() || !enable.checked || busy || state?.restore_required) return;
    const target=repo(), params=new URLSearchParams({repo:target,kind:"files",q,page:number});
    reader?.abort();
    const controller=new AbortController();
    reader=controller;
    const valid=()=>reader===controller && active() && target===repo() && enable.checked;
    const status=get("status");
    status.textContent="正在读取本地索引…";
    results.replaceChildren();
    get("paging").hidden=true;
    update();
    try {
      const data=await window.pilotAPI("knowledge?"+params,undefined,controller.signal);
      if (!valid()) return;
      if (data.repo!==target || !Array.isArray(data.files??[])) throw new Error();
      const stamp=data.indexed ? data.sha+"/"+data.indexed_at : "";
      const reset=snapshot && stamp!==snapshot;
      if (reset) {
        selected.clear();
        drawPicked();
        changed();
      }
      snapshot=stamp;
      if (!data.indexed) {
        status.textContent="尚无可用索引。请在项目知识库建立索引，或取消选择以使用纯文本规划。";
        return;
      }
      page=data.page;
      pages=data.pages;
      term=q;
      status.textContent=(reset?"索引已更新，请重新选择。":"")+(data.file_matches?"匹配 "+data.file_matches+" 个文件":"没有匹配的文件")+
        (data.truncated?" · 索引不完整":"");
      drawFiles(data.files??[]);
      get("page").textContent=page+" / "+pages;
      get("paging").hidden=pages<=1;
    } catch {
      if (valid()) status.textContent="读取失败，请核对权限后重新搜索。";
    } finally {
      if (reader===controller) {reader=undefined;update();refresh();}
    }
  }
  function reset() {
    reader?.abort();
    reader=undefined;
    snapshot=term=query.value="";
    page=pages=1;
    manual.checked=enable.checked=false;
    original.value="";
    selected.clear();
    picked.replaceChildren();
    results.replaceChildren();
    get("status").textContent="";
    get("paging").hidden=get("panel").hidden=true;
    clearQuote();
    update();
  }
  manual.onchange=()=>{
    original.value="";
    changed();
    if (manual.checked) original.focus();
  };
  original.oninput=changed;
  enable.onchange=()=>{
    if (!enable.checked) reset();
    else {
      get("panel").hidden=false;
      drawPicked();
      void search();
    }
    changed();
  };
  query.onkeydown=event=>{
    if (event.key==="Enter" && !event.isComposing) {event.preventDefault(); void search();}
  };
  get("search").onclick=()=>search();
  get("prev").onclick=()=>search(page-1,term);
  get("next").onclick=()=>search(page+1,term);
  consent.onchange=refresh;
  function showQuote(data) {
    clearQuote();
    if (!enable.checked && data.context_paths===undefined) return;
    const names=data.context_paths, date=new Date(data.indexed_at);
    if (!enable.checked || !Array.isArray(names) || !names.length ||
        JSON.stringify([...names].sort())!==JSON.stringify(paths()) ||
        !data.indexed_at || !Number.isFinite(date.getTime()) || typeof data.truncated!=="boolean" ||
        !Number.isInteger(data.prompt_bytes) || data.prompt_bytes<1 || data.prompt_bytes>8192) {
      throw new Error("报价中的路径或索引信息不匹配，请重新选择并估价。");
    }
    const title=document.createElement("strong"), meta=document.createElement("small"), list=document.createElement("ol");
    title.textContent="将发送 "+names.length+" 条文件路径";
    meta.textContent="索引时间 "+date.toLocaleString("zh-CN")+(data.truncated?" · 索引不完整":"")+
      " · 提示共 "+data.prompt_bytes.toLocaleString("zh-CN")+" / 8,192 字节";
    for (const name of names) {
      const item=document.createElement("li"), code=document.createElement("code");
      code.textContent=name;
      item.append(code);
      list.append(item);
    }
    get("quote").append(title,meta,list);
    get("approval").hidden=false;
  }
  return {
    reset, clearQuote, showQuote,
    setBusy(value) {busy=value;update();},
    recovering:()=>manual.checked,
    ready:()=>manual.checked ? !originalIssue() : !enable.checked || (!state?.restore_required && !reader && selected.size>0),
    confirmed:()=>!enable.checked || (!get("approval").hidden && consent.checked),
    fields:()=>manual.checked ? {context_paths:originals()} : enable.checked ? {context_paths:paths()} : {},
    approval:()=>enable.checked ? {context_confirmed:true} : {}
  };
};
