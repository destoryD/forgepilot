(() => {
  "use strict";

  const by = id => document.getElementById(id), el = name => by("bulk-"+name);
  const dialog = el("dialog"), opener = el("open"), recover = el("recover");
  const limit = 128*1024, max = 100;
  const bytes = text => new TextEncoder().encode(text).length;
  const splitLabels = text => text.split(/[,，、\n]/).map(s=>s.trim()).filter(Boolean);
  const textOnly = value => typeof value==="string" && !/\p{Cs}/u.test(value);
  const allowed = ["repo","title","description","labels","priority"];
  const check = (ok,message) => { if (!ok) throw new Error(message); };
  const own = (obj,key) => Object.prototype.hasOwnProperty.call(obj,key);

  // A single strict CSV dialect supports quotes, embedded newlines and escaped
  // quotes. Never silently shift a row's description into a priority column.
  function csv(text) {
    const rows=[];
    let fields=[], value="", quoted=false, endQuote=false;
    function finishField() {
      fields.push(value);
      check(fields.length<=allowed.length,"CSV 列过多。含逗号的字段请用双引号包围。");
      value="";
      endQuote=false;
    }
    function finishRow() {
      finishField();
      rows.push(fields);
      check(rows.length<=max+1,"一次最多导入 100 条任务。");
      fields=[];
    }
    for (let i=0;i<text.length;i++) {
      const c=text[i];
      if (quoted) {
        if (c!=='"') value+=c;
        else if (text[i+1]==='"') {value+='"';i++;}
        else {quoted=false;endQuote=true;}
      } else if (c===",") finishField();
      else if (c==="\n" || c==="\r") {
        finishRow();
        if (c==="\r" && text[i+1]==="\n") i++;
      } else {
        check(!endQuote,"CSV 引号后只允许逗号或换行。");
        if (c==='"') {check(!value,"CSV 字段内的引号格式错误。");quoted=true;}
        else value+=c;
      }
    }
    check(!quoted,"CSV 引号未闭合。");
    if (fields.length || value || endQuote) finishRow();
    const keys=(rows.shift() || []).map(k=>k.trim());
    check(keys.includes("repo") && keys.includes("title") && new Set(keys).size===keys.length &&
      keys.every(k=>allowed.includes(k)),"CSV 表头须含 repo、title，可另含 description、labels、priority，不能重复。");
    return rows.map((row,index)=>{
      const location="第 "+(index+1)+" 条候选";
      check(row.length===keys.length,location+"列数不符，请检查引号或空行。");
      const item=Object.fromEntries(keys.map((key,i)=>[key,row[i]]));
      if (own(item,"labels")) item.labels=splitLabels(item.labels);
      if (own(item,"priority")) {
        const val=item.priority.trim().toLowerCase();
        check(["","true","false","0","1"].includes(val),location+"的 priority 只能填 true、false、1、0 或留空。");
        item.priority=val==="true" || val==="1";
      }
      return item;
    });
  }

  function json(text) {
    let value;
    try {value=JSON.parse(text);} catch {throw new Error("JSON 解析失败，请检查引号、逗号和括号。");}
    const stack=[];
    for (const token of text.matchAll(/"(?:[^"\\]|\\.)*"|[{}]/g)) {
      const raw=token[0];
      if (raw==="{") stack.push(new Set());
      else if (raw==="}") stack.pop();
      else if (/^\s*:/.test(text.slice(token.index+raw.length))) {
        const key=JSON.parse(raw);
        check(!stack.at(-1).has(key),"JSON 存在重复字段。");
        stack.at(-1).add(key);
      }
    }
    if (Array.isArray(value)) return value;
    check(Array.isArray(value?.items) && Object.keys(value).length===1,"JSON 请使用数组或仅含 items 数组的对象。");
    return value.items;
  }

  function parse(text) {
    check(bytes(text)<=limit,"文件或粘贴内容超过 128 KiB，请拆分。");
    text=text.replace(/^\uFEFF/,"");
    check(text.trim(),"请提供候选任务清单。");
    const items=/^\s*[[{]/.test(text) ? json(text) : csv(text);
    check(items.length && items.length<=max,"每批须包含 1–100 条任务。");
    for (const [i,item] of items.entries()) {
      const where="第 "+(i+1)+" 条候选";
      check(item && typeof item==="object" && !Array.isArray(item) && Object.keys(item).every(k=>allowed.includes(k)),
        where+"含有未知字段或格式不正确。");
      check(textOnly(item.repo) && repos.includes(item.repo.trim()),where+"的仓库未启用或不在当前授权范围内。");
      item.repo=item.repo.trim();
      check(textOnly(item.title) && window.ForgeTasks.trimTitle(item.title) && !/[\p{Cc}\u2028\u2029]/u.test(item.title),
        where+"的标题不能为空或含换行、控制字符。");
      check(!own(item,"description") || textOnly(item.description),where+"的描述须为文本。");
      check(!own(item,"priority") || typeof item.priority==="boolean",where+"的 priority 须为布尔值。");
      check(!own(item,"labels") || Array.isArray(item.labels) && item.labels.length<=12 &&
        item.labels.every(s=>textOnly(s) && s.trim() && !/[,，、\p{Cc}]/u.test(s)),where+"的标签须为最多 12 个非空字符串组成的数组。");
    }
    return items;
  }

  // Keep drafts and retry payloads solely in this authenticated page. Never
  // send the draft on a state notification or rotate a key on an unknown reply.
  let repos=[], blocked=true, phase="edit", generation=0, request=null, approvalMask="";
  let lookupOnly=false, identity="";
  const rowField=(node,key)=>node.querySelector('[data-bulk="'+key+'"]');
  const rows=()=>Array.from(el("rows").children);
  const mutable=()=>phase==="edit" || phase==="preview";
  const pending=()=>["submitting","uncertain"].includes(phase);
  const warnOnUnload=event=>{event.preventDefault();event.returnValue=true;};
  const money=value=>value>0 && value<1e-8 ? "＜$0.00000001" :
    "$"+Number(value).toLocaleString("zh-CN",{minimumFractionDigits:2,maximumFractionDigits:8});

  function mount() {
    dialog.innerHTML=`
      <header class="dialog-title"><h2 id="bulk-title">批量创建任务</h2>
        <span id="bulk-count"></span><button class="plain" id="bulk-reset" type="button">清空清单</button>
      </header>
      <section id="bulk-scroll">
        <p class="bu-guide" id="bulk-policy"></p>
        <fieldset id="bulk-tools" aria-label="准备候选任务">
          <div class="bu-actions">
            <button type="button" class="btn" id="bulk-add">添加一行</button>
            <details id="bulk-distribute"><summary>复制到其他仓库</summary></details>
            <details id="bulk-load"><summary>导入清单</summary></details>
          </div>
          <div id="bulk-distribution" class="bu-tool" hidden>
            <p>将第 1 行完整复制到选定仓库，追加到清单末尾。提交前仍可逐行修改。</p>
            <div id="bulk-repos"></div>
            <button type="button" class="btn" id="bulk-clone">添加到候选清单</button>
          </div>
          <div id="bulk-input" class="bu-tool" hidden>
            <p>可导入 UTF-8 CSV 或 JSON 数组，最多 100 条、128 KiB。导入会替换当前候选清单。请勿包含凭据。</p>
            <p>CSV 表头为 repo,title,description,labels,priority。前两列必填，标签用中文逗号分隔，优先填 true 或 false。</p>
            <label>粘贴清单<textarea id="bulk-paste" rows="3" spellcheck="false" autocomplete="off" placeholder="repo,title,description,labels,priority"></textarea></label>
            <div class="bu-actions">
              <button type="button" class="btn" id="bulk-apply">应用粘贴内容</button>
              <button type="button" class="btn" id="bulk-choose">选择文件</button>
              <button type="button" class="plain" id="bulk-clear-paste">清空粘贴</button>
              <input type="file" id="bulk-import" accept=".json,.csv,text/csv,application/json" aria-label="选择批量清单" hidden>
            </div>
          </div>
          <label class="bu-check"><input type="checkbox" id="bulk-skip">跳过同仓库的同名手动任务及清单内重复项</label>
          <p>标题忽略大小写。同批重复时以首条为准，不覆盖已有任务。优先项按输入顺序排到队首。</p>
        </fieldset>
        <div id="bulk-rows"></div>
      </section>
      <div id="bulk-error" role="alert" class="error" hidden></div>
      <footer>
        <div id="bulk-summary" role="status"></div>
        <div class="bu-actions">
          <button type="button" class="plain" id="bulk-back">返回单项</button>
          <button type="button" class="btn" id="bulk-preview">预览清单</button>
          <button type="button" class="btn primary" id="bulk-submit" disabled>确认创建</button>
          <button type="button" class="btn primary" id="bulk-done" hidden>回到看板</button>
        </div>
      </footer>`;
  }

  function options(select,repo) {
    select.replaceChildren(...repos.map(r=>new Option(r,r)));
    if (!repos.includes(repo)) select.prepend(new Option("请选择已启用的仓库",""));
    select.value=repos.includes(repo) ? repo : "";
  }

  function row(item) {
    const node=document.createElement("article");
    node.className="bu-row";
    node.innerHTML=`
      <fieldset>
        <div class="bu-row-title">
          <strong></strong>
          <label class="bu-check"><input type="checkbox" data-bulk="priority">优先</label>
          <button type="button" class="plain" data-bulk="remove">移除</button>
        </div>
        <div class="bu-line">
          <label>目标仓库<select data-bulk="repo" required></select></label>
          <label>任务标题<input type="text" data-bulk="title" autocomplete="off" placeholder="必填，最多 160 字" required></label>
          <label>标签<input type="text" data-bulk="labels" autocomplete="off" placeholder="选填，用逗号分隔"></label>
        </div>
        <label>描述<textarea data-bulk="description" autocomplete="off" rows="2" placeholder="选填，最多 4000 字。请勿包含密钥。"></textarea></label>
      </fieldset>
      <div data-bulk="result" hidden></div>`;
    options(rowField(node,"repo"),item.repo);
    rowField(node,"title").value=item.title || "";
    rowField(node,"description").value=item.description || "";
    rowField(node,"priority").checked=!!item.priority;
    rowField(node,"labels").value=(item.labels || []).join("，");
    return node;
  }

  function read(node) {
    const value=key=>rowField(node,key).value;
    const item={repo:value("repo"),title:window.ForgeTasks.trimTitle(value("title"))};
    if (value("description")) item.description=value("description");
    if (value("labels").trim()) item.labels=splitLabels(value("labels"));
    if (rowField(node,"priority").checked) item.priority=true;
    return item;
  }

  function destinations() {
    const first=el("rows").firstElementChild, original=first && rowField(first,"repo").value;
    const candidates=repos.includes(original) ? repos.filter(repo=>repo!==original) : [];
    el("distribute").hidden=!candidates.length;
    if (!candidates.length) el("distribute").open=false;
    el("repos").replaceChildren(...candidates.map(repo=>{
      const label=document.createElement("label"), input=document.createElement("input");
      input.type="checkbox";
      input.value=repo;
      label.className="bu-check";
      label.append(input,repo);
      return label;
    }));
  }

  function error(text="") {
    el("error").textContent=text;
    el("error").hidden=!text;
  }

  function controls() {
    const count=el("rows").children.length;
    const targets=rows().map(r=>rowField(r,"repo").value).filter(repo=>repos.includes(repo));
    if (state && el("policy")) {
      const approval=window.ForgeRepoPolicies.approvalMode(state,targets);
      const policy=!count || targets.length<count ? "请为每条候选选择已启用的仓库。" :
        approval==="mixed" ? "部分仓库需人工审批，其余仓库检查通过后自动发布草稿。" :
        approval==="manual" ? "任务检查通过后等待人工审批。" : "任务检查通过后自动创建草稿 PR。";
      el("policy").textContent=(state.mode==="demo"?"演示使用固定补丁，不会写入 GitHub。":"")+policy+
        (state.paused?" 调度已暂停，新任务会排队等待。":"")+" 预览不占用名额，费用以实际调用为准。";
    }
    const editing=mutable() && repos.length>0, done=phase==="done", busy=phase==="submitting";
    const enabled=!blocked && window.pilotCanOperate();
    const lookup=phase==="uncertain" && lookupOnly;
    el("title").textContent=done?"批量任务回执":lookupOnly?"核对批量结果":"批量创建任务";
    el("policy").hidden=done;
    if (lookupOnly) {
      el("policy").textContent="提交后的仓库范围有变化。核对原回执不会创建任务。";
      if (lookup) {
        el("summary").textContent="请保留当前页面。可核对最近 256 个成功批次的回执。";
      }
    }
    const unapplied=editing && !!el("paste").value.trim();
    if (unapplied) el("summary").textContent="粘贴内容尚未应用，请在「导入清单」中应用或清空。";
    el("count").textContent=count+" / 100";
    el("tools").disabled=!editing;
    el("tools").hidden=done || lookupOnly;
    el("add").disabled=count>=max;
    el("reset").disabled=!repos.length || !editing && !done;
    el("reset").hidden=lookupOnly || done && !repos.length;
    el("reset").textContent=done?"新建清单":"清空清单";
    el("back").disabled=busy;
    el("back").textContent=by("create").open?"返回单项":"关闭";
    el("preview").hidden=done || pending();
    el("preview").disabled=!editing || !enabled || !count || targets.length<count || unapplied;
    el("preview").textContent=phase==="previewing" ? "预览中…" : phase==="preview" ? "重新预览" : "预览清单";
    el("submit").hidden=done;
    el("submit").disabled=!enabled || !request || unapplied || !(phase==="preview" || phase==="uncertain") || !repos.length && !lookup;
    el("submit").textContent=busy ? (lookupOnly?"核对中…":"提交中…") : lookup ? "仅核对原批次" : phase==="uncertain" ? "用原请求重试" : "确认创建";
    el("done").hidden=!done;
    opener.textContent=phase==="uncertain" ? "核对批量结果" : "批量创建";
    opener.disabled=!enabled || !repos.length && !lookup;
    recover.hidden=!lookup || !!repos.length;
    recover.disabled=!enabled;
    if (pending()) window.addEventListener("beforeunload",warnOnUnload);
    else window.removeEventListener("beforeunload",warnOnUnload);
    dialog.setAttribute("aria-busy",String(["importing","previewing","submitting"].includes(phase)));
    if (el("rows").dataset.locked!==String(!editing)) {
      el("rows").dataset.locked=String(!editing);
      for (const fieldset of el("rows").querySelectorAll("fieldset")) fieldset.disabled=!editing;
    }
  }

  function invalidate(structure=false) {
    const clear=phase!=="edit";
    phase="edit";
    request=null;
    lookupOnly=false;
    error();
    el("summary").textContent="预览后再确认创建。任意一行无效时整批不创建。";
    if (clear || structure) {
      rows().forEach((node,i)=>{
        const title="候选 "+(i+1);
        node.querySelector("strong").textContent=title;
        rowField(node,"remove").setAttribute("aria-label","移除"+title);
        node.setAttribute("aria-label",title);
        delete node.dataset.status;
        const result=rowField(node,"result");
        result.hidden=true;
        result.replaceChildren();
      });
    }
    if (structure) destinations();
    controls();
  }

  // Options are intentionally frozen while a write is in flight. Rebuild
  // them from the latest snapshot before returning to an editable draft.
  function reselect(message) {
    for (const node of rows()) {
      const select=rowField(node,"repo");
      options(select,select.value);
    }
    invalidate(true);
    error(message);
  }

  function replace(items) {
    el("rows").replaceChildren(...items.map(row));
    delete el("rows").dataset.locked;
    el("load").open=el("distribute").open=false;
    el("skip").checked=false;
    el("paste").value="";
    el("scroll").scrollTop=0;
    invalidate(true);
  }

  function blank() {
    return {repo:by("repo").value};
  }

  function hasDraft() {
    if (el("rows").children.length!==1 || el("skip").checked) return true;
    const item=read(el("rows").firstElementChild);
    return !!(item.title || item.description || item.labels || item.priority);
  }

  async function load(file) {
    if (!mutable()) return;
    const id=++generation, previous=phase;
    phase="importing";
    error();
    controls();
    try {
      let text=el("paste").value;
      if (file) {
        check(file.size<=limit,"文件超过 128 KiB，请拆分。");
        try {text=new TextDecoder("utf-8",{fatal:true}).decode(await file.arrayBuffer());}
        catch {throw new Error("无法读取文件，请检查文件和 UTF-8 编码。");}
      }
      if (id!==generation || !dialog.open) return;
      const items=parse(text);
      if (hasDraft() && !confirm("将用 "+items.length+" 条候选替换当前清单。此操作不会提交任务。")) return;
      replace(items);
      el("summary").textContent="已载入 "+items.length+" 条候选，请核对后预览。";
    } catch(e) {
      if (id===generation) {invalidate();error(e.message);}
    } finally {
      if (id===generation && phase==="importing") {phase=previous;controls();}
    }
  }

  function present(data,done) {
    const nodes=rows();
    let total=0, blockedCount=0;
    for (const item of data.items) {
      const node=nodes[item.index-1], result=rowField(node,"result");
      node.dataset.status=item.status;
      result.toggleAttribute("data-route-blocked",!!item.blocked);
      result.hidden=false;
      let text="";
      if (item.status==="invalid") text=item.error || "无效任务，请核对内容。";
      else if (["existing","repeated"].includes(item.status)) {
        text=(el("skip").checked?"跳过 · ":"重复 · ")+(item.status==="existing"?"已存在同名任务":"与第 "+item.duplicate_of+" 行重复");
      } else {
        if (item.blocked) blockedCount++;
        else total+=item.attempt_usd || 0;
        text=(done?"已创建":"可创建")+" · "+window.ForgeAgents.describeRoute(item,money)+
          (item.blocked?" · 默认角色需 ":" · 首轮预估 ")+money(item.attempt_usd || 0)+
          (window.ForgeRepoPolicies.needsApproval(state,rowField(node,"repo").value)?" · 人工审批":" · 自动发布草稿");
      }
      result.textContent=text;
      if (item.task_id) {
        const link=document.createElement("button");
        link.className="plain";
        link.type="button";
        link.dataset.task=item.task_id;
        link.textContent="查看任务 "+item.task_id;
        result.append(link);
      }
    }
    el("summary").textContent=done ?
      (data.replayed?"已核对原批次 · ":"")+"已创建 "+data.created+" 条，跳过 "+data.skipped+" 条。批次 "+data.batch_id :
      "可创建 "+data.creatable+" 条 · 重复 "+data.skipped+" 条 · 今日剩余 "+data.remaining+" 个名额 · 首轮预留合计 "+money(total);
    if (blockedCount) el("summary").textContent+=" · "+blockedCount+" 条路由超限，仅排队"+(done?"":"，未计入合计");
    error(data.error);
    const target=el("rows").querySelector('[data-status="invalid"]') ||
      (!data.ready && el("rows").querySelector('[data-status="existing"],[data-status="repeated"]'));
    if (target) target.scrollIntoView({block:"center"});
    else el("scroll").scrollTop=0;
  }

  function validateReply(data,items,done) {
    const valid=done ? ["created","existing","repeated"] : ["ready","invalid","existing","repeated"];
    check(typeof data?.ready==="boolean" && Array.isArray(data.items) && data.items.length===items.length &&
      data.items.every((r,i)=>r.index===i+1 && valid.includes(r.status)) &&
      (done ? data.batch_id && data.created>0 && data.items.every(r=>r.task_id) && data.items.filter(r=>r.status==="created").length===data.created :
        !data.ready || typeof data.preview_id==="string" && data.preview_id),
      "服务返回的批量结果不完整。");
  }

  function finish(data) {
    phase="done";
    request=null;
    lookupOnly=false;
    present(data,true);
    window.refreshPilot();
  }

  async function preview() {
    if (blocked || !mutable() || !window.pilotCanOperate() || el("paste").value.trim()) return;
    const id=++generation;
    try {
      const items=rows().map(read);
      check(items.length && items.length<=max,"请添加 1–100 条候选任务。");
      const invalid=items.findIndex(item=>!repos.includes(item.repo));
      check(invalid<0,"第 "+(invalid+1)+" 行仓库已停用或无权访问，请重新选择。");
      const key=Array.from(crypto.getRandomValues(new Uint8Array(16)),n=>n.toString(16).padStart(2,"0")).join("");
      const body={items,skip_duplicates:el("skip").checked,idempotency_key:key};
      check(bytes(JSON.stringify(body))<=limit,"请求超过 128 KiB，请拆分清单。");
      phase="previewing";
      request=null;
      error();
      controls();
      el("summary").textContent="正在核对各行权限、重复记录和当日额度…";
      const data=await window.pilotAPI("/api/tasks/bulk/preview",body);
      if (id!==generation) return;
      validateReply(data,items,data.replayed);
      if (data.replayed) {finish(data);return;}
      if (data.ready) {
        body.preview_id=data.preview_id;
        check(bytes(JSON.stringify(body))<=limit,"附加预览标识后超过 128 KiB，请拆分清单。");
        request=body;
      }
      phase="preview";
      present(data,false);
    } catch(e) {
      if (id!==generation) return;
      invalidate();
      error(e.message);
    } finally {
      if (id===generation) controls();
    }
  }

  async function submit() {
    if (blocked || !request || !["preview","uncertain"].includes(phase) || !window.pilotCanOperate()) return;
    const retry=phase==="uncertain", lookup=retry && lookupOnly, id=++generation;
    if (!lookup && request.items.some(item=>!repos.includes(item.repo))) return;
    if (!retry && (el("paste").value.trim() || request.skip_duplicates!==el("skip").checked ||
        JSON.stringify(request.items)!==JSON.stringify(rows().map(read)))) {
      invalidate();
      return error("清单已变化，请重新预览。");
    }
    phase="submitting";
    for (const node of rows()) {
      const result=rowField(node,"result");
      result.hidden=true;
      result.replaceChildren();
    }
    error();
    controls();
    el("summary").textContent=retry?"正在用原请求核对批次…":"正在提交整批任务…";
    try {
      const data=await window.pilotAPI(lookup?"/api/tasks/bulk/preview":"/api/tasks/bulk",request);
      if (id!==generation) return;
      if (lookup && data?.replayed!==true) {
        validateReply(data,request.items,false);
        check(data.replayed===false && data.preview_id && !data.batch_id && data.created===0,"回执状态不明。");
        reselect("未查到原批次回执。本次核对未创建任务，请先在看板核实原提交结果。");
        return;
      }
      validateReply(data,request.items,true);
      finish(data);
    } catch(e) {
      if (id!==generation) return;
      // A transport failure, bad response or 5xx could follow a successful
      // write. Keep the exact body (including preview ID and key) for retry.
      if (e.status===403) {
        replace([]);
        error("当前权限无法核对原批次，已清除清单。请联系管理员确认原提交结果。");
        window.refreshPilot();
      } else if (e.status===409 || !retry && [400,413,422].includes(e.status)) {
        reselect(e.message+" 请核对后重新预览。");
        window.refreshPilot();
      } else {
        phase="uncertain";
        el("summary").textContent="结果待确认。原请求已保留在本页，重试前请勿刷新或退出。";
        error(lookupOnly ? (lookup?"本次核对未成功，请稍后再查询原回执。":"提交结果待确认，请核对原批次。") :
          "无法确认批次是否写入。请在服务恢复后及时用原请求重试。最近 256 个成功批次支持核对。");
      }
    } finally {
      if (id===generation) controls();
    }
  }

  function close() {
    if (phase==="submitting") return;
    if (phase==="importing" || phase==="previewing") {generation++;invalidate();}
    dialog.close();
  }

  function bind() {
    el("back").onclick=close;
    el("done").onclick=()=>{close();by("create").close();};
    dialog.oncancel=event=>{event.preventDefault();close();};
    for (const [toggle,panel] of [["load","input"],["distribute","distribution"]]) {
      const details=el(toggle);
      details.querySelector("summary").setAttribute("aria-controls",el(panel).id);
      details.ontoggle=()=>{
        if (!details.isConnected) return;
        el(panel).hidden=!details.open;
        if (details.open) el(toggle==="load"?"distribute":"load").open=false;
      };
    }
    el("choose").onclick=()=>el("import").click();
    el("apply").onclick=()=>load();
    el("paste").oninput=()=>invalidate();
    el("clear-paste").onclick=()=>{el("paste").value="";invalidate();};
    el("import").onchange=event=>{
      const file=event.target.files[0];
      event.target.value="";
      if (file) load(file);
    };
    el("reset").onclick=()=>{
      if (!mutable() && phase!=="done") return;
      if (phase!=="done" && (hasDraft() || el("paste").value) && !confirm("清空候选和粘贴内容？单项表单不会受影响。")) return;
      replace([blank()]);
      rowField(el("rows"),"title").focus();
    };
    el("add").onclick=()=>{
      if (!mutable() || rows().length>=max) return;
      const added=row(blank());
      el("rows").append(added);
      invalidate(true);
      rowField(added,"title").focus();
    };
    el("clone").onclick=()=>{
      if (!mutable()) return;
      const dest=Array.from(el("repos").querySelectorAll("input:checked"),input=>input.value);
      const first=el("rows").firstElementChild;
      if (!dest.length || !first) return error("请勾选至少一个目标仓库。");
      const item=read(first);
      if (!item.title) return error("请先填写第 1 行标题。");
      if (rows().length+dest.length>max) return error("添加后超过 100 条，请减少所选仓库。");
      el("rows").append(...dest.map(repo=>row({...item,repo})));
      el("distribute").open=false;
      invalidate(true);
      el("summary").textContent="已复制到 "+dest.length+" 个仓库，请核对后预览。";
    };
    el("rows").onclick=async event=>{
      const button=event.target.closest("button");
      if (!button) return;
      if (button.dataset.task && (phase==="preview" || phase==="done")) {
        const id=generation;
        await window.refreshPilot();
        if (id!==generation || !dialog.open || !button.isConnected) return;
        if (!state?.tasks.some(t=>t.id===button.dataset.task)) return error("此任务暂不可见，请刷新后重试。");
        close();
        by("create").close();
        window.openPilotTask(button.dataset.task);
      } else if (button.dataset.bulk==="remove" && mutable()) {
        const node=button.closest(".bu-row"), next=node.nextElementSibling || node.previousElementSibling;
        node.remove();
        invalidate(true);
        (next ? rowField(next,"title") : el("add")).focus();
      }
    };
    el("skip").onchange=()=>invalidate();
    el("rows").oninput=event=>{
      if (!mutable()) return;
      const node=event.target.closest(".bu-row");
      node.dataset.edited="true";
      invalidate(event.target.dataset.bulk==="repo" && node===el("rows").firstElementChild);
    };
    el("preview").onclick=preview;
    el("submit").onclick=submit;
  }

  function clear() {
    generation++;
    window.removeEventListener("beforeunload",warnOnUnload);
    phase="edit";
    request=null;
    lookupOnly=false;
    identity="";
    recover.hidden=true;
    repos=[];
    approvalMask="";
    blocked=true;
    if (dialog.open) dialog.close();
    dialog.replaceChildren();
    opener.hidden=true;
    opener.textContent="批量创建";
  }

  function update(snapshot,disabled) {
    const allowed=window.pilotCanOperate() && snapshot;
    if (!allowed) {clear();return;}
    // The dashboard retains limits for disabled repositories in the actor's
    // scope. If a target leaves that scope, discard even a completed receipt
    // and detach any response still in flight.
    const lostScope=snapshot.repo_limits && (pending() || phase==="done") && rows().some(node=>{
      const repo=rowField(node,"repo").value;
      return !snapshot.repositories.includes(repo) && !own(snapshot.repo_limits,repo);
    });
    if (lostScope || identity && identity!==accessIdentity) clear();
    identity=accessIdentity;
    blocked=disabled;
    opener.hidden=!by("copy-source").hidden;
    opener.disabled=blocked || !snapshot.repositories.length;
    const changed=JSON.stringify(repos)!==JSON.stringify(snapshot.repositories);
    repos=snapshot.repositories;
    const mask=repos.map(repo=>Number(window.ForgeRepoPolicies.needsApproval(snapshot,repo))).join("");
    const approvalChanged=mask!==approvalMask;
    approvalMask=mask;
    if (!el("rows")) return;
    // Never turn a receipt check into a write if a repo is enabled again
    // while the original submission or a retry is still unresolved.
    if (pending() && !lookupOnly && request.items.some(item=>!repos.includes(item.repo))) {
      lookupOnly=true;
      error();
    }
    if (changed && !pending() && phase!=="done") {
      generation++;
      reselect("可用仓库已变化，请核对候选清单并重新预览。");
    } else if (approvalChanged && ["preview","previewing"].includes(phase)) {
      generation++;
      invalidate();
      error("仓库审批要求已变化，请核对候选清单并重新预览。");
    }
    controls();
  }

  function reopen() {
    if (blocked || !window.pilotCanOperate() || !request || phase!=="uncertain" || identity!==accessIdentity) return;
    dialog.showModal();
    controls();
    el("submit").focus();
  }

  recover.onclick=()=>{if (lookupOnly && !repos.length) reopen();};
  opener.onclick=()=>{
    if (blocked || !window.pilotCanOperate() || !by("copy-source").hidden || !by("create").open) return;
    if (phase==="uncertain") return reopen();
    if (!repos.length) return;
    if (!el("rows")) {
      mount();
      bind();
      replace([blank()]);
    } else if (phase==="edit" && !hasDraft() && !el("rows").querySelector("[data-edited]") && !el("paste").value &&
               !el("load").open && !el("distribute").open) {
      // A pristine row may have been opened under another dashboard filter.
      replace([blank()]);
    }
    dialog.showModal();
    update(state,blocked);
    if (phase==="edit" && el("rows").firstElementChild) rowField(el("rows"),"title").focus({preventScroll:true});
  };

  window.addEventListener("forgepilot:logout",clear);
  window.ForgeBulk={update};
})();
