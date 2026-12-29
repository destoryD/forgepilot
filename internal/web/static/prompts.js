(() => {
  "use strict";

  const schema="forgepilot.prompt_templates.v1", maxFile=128*1024, maxEntries=24;
  const bytes=value=>new TextEncoder().encode(value).length;
  const idPattern=/^[a-z][a-z0-9_-]{0,39}$/;
  // Keep the credential guard aligned with the server's prompt validator.
  const secret=/-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----|(?:^|[^a-z0-9])(?:gh[opsur]_|github_pat_|sk-|fp1_|xox[baprs]-|AIza)[A-Za-z0-9_-]{12,}|(?:AKIA|ASIA)[A-Z0-9]{16}|(?:bearer\s+|(?:token|password|api[_-]?key|secret)["']?\s*[:=]\s*)\S+|https?:\/\/[^\s/]+@/i;
  const invalid=text=>typeof text!=="string" || /[\p{Cc}\p{Cs}]/u.test(text.replace(/[\n\r\t]/g,""));
  const record=(item,keys)=>item && typeof item==="object" && !Array.isArray(item) &&
    Object.keys(item).every(k=>keys.includes(k));
  const fields=["name","id","description","body"];
  const total=items=>items.reduce((sum,item)=>sum+bytes(item.body),0);
  const error=(index,key,text)=>({index,key,message:"模板 "+(index+1)+" · "+text});

  function inspect(items) {
    if (!Array.isArray(items) || items.length>maxEntries) return {message:"请提供最多 24 条提示词模板组成的数组。"};
    const ids=new Set();
    for (const [index,item] of items.entries()) {
      if (!record(item,fields)) return error(index,"id","含未知字段或格式不正确。");
      const {id,name,description="",body}=item;
      if (typeof id!=="string" || !idPattern.test(id))
        return error(index,"id","ID 须以小写字母开头，限 1 至 40 位小写字母、数字、下划线或连字符。");
      if (ids.has(id)) return error(index,"id","ID 不能重复。");
      ids.add(id);
      if (invalid(name) || /[\p{Cc}]/u.test(name) || !name || name.trim()!==name || bytes(name)>80)
        return error(index,"name","名称须为 1 至 80 字节的单行文本，请去除首尾空格。");
      if (invalid(description) || bytes(description)>320) return error(index,"description","说明最多 320 字节。");
      if (invalid(body) || !body.trim() || bytes(body)>4000) return error(index,"body","正文不能为空，最多 4,000 字节。");
      for (const key of fields) if (secret.test(item[key] || "")) return error(index,key,"内容疑似含凭据，请先移除。");
    }
    if (total(items)>36864) return {message:"正文总量超过 36 KiB，请缩短或移除部分模板。"};
  }

  function resolve(profile,items=[],repoID="") {
    const id=profile.prompt_template;
    const ref=id && items.find(t=>t.id===id);
    const extra=repoID && repoID!==id ? items.find(t=>t.id===repoID) : null;
    const missing=!!(id && !ref || repoID && repoID!==id && !extra);
    const text=[ref?.body,profile.prompt,extra?.body].filter(Boolean).join("\n\n");
    const length=bytes(text);
    const message=missing ? "引用的提示词模板不存在，请选择其他模板或解除引用。" :
      invalid(text) || length>6000 ? "模板与附加指令合计不得超过 6,000 字节，请检查文本及长度。" :
      secret.test(text) ? "附加内容疑似含凭据，请先移除。" : "";
    return {length,message,missing};
  }

  function populate(select,items=[]) {
    const previous=select.value;
    const choices=new Map();
    for (const t of items) if (idPattern.test(t.id) && !secret.test(t.id)) {
      const title=t.name && !secret.test(t.name) ? t.name+" · "+t.id : t.id;
      choices.set(t.id,title);
    }
    if (previous && !choices.has(previous)) choices.set(previous,"未找到 · "+previous);
    const signature=JSON.stringify([...choices]);
    if (select.dataset.templates===signature) return;
    select.replaceChildren(new Option("不使用模板",""),...[...choices].map(([id,title])=>new Option(title,id)));
    select.value=previous;
    select.dataset.templates=signature;
  }

  function parse(raw) {
    if (typeof raw!=="string" || bytes(raw)>maxFile) throw new Error("提示词库文件最大 128 KiB。");
    let data;
    try {data=JSON.parse(raw);} catch {throw new Error("无法解析提示词库 JSON。");}
    // JSON.parse alone would allow a later field to replace an earlier body.
    const stack=[];
    for (const token of raw.matchAll(/"(?:[^"\\]|\\.)*"|[{}]/g)) {
      if (token[0]==="{") stack.push(new Set());
      else if (token[0]==="}") stack.pop();
      else if (/^\s*:/.test(raw.slice(token.index+token[0].length))) {
        const key=JSON.parse(token[0]), keys=stack.at(-1);
        if (!keys || keys.has(key)) throw new Error("提示词库文件包含重复属性。");
        keys.add(key);
      }
    }
    if (!record(data,["schema","prompt_templates"]) || data.schema!==schema)
      throw new Error("请使用 ForgePilot 导出的提示词库文件。");
    const issue=inspect(data.prompt_templates);
    if (issue) throw new Error(issue.message);
    return data.prompt_templates;
  }

  function roles(team) {
    return [["主 Agent",team.main],["审查",team.reviewer],["规划",team.planner],["返修",team.repair],
      ...(team.specialists||[]).map((s,i)=>[s.name || "子 Agent "+(i+1),s])]
      .map(([name,profile={}],index)=>({index,profile,name:name+(profile.enabled===false?"（未启用）":"")}));
  }

  function mount(root,initial,changed,{team,assign,read,policies,repositories=[],editPolicy}) {
    root.innerHTML=`
      <div class="pl-tools">
        <button class="btn primary" type="button" id="prompt-add">新建模板</button>
        <button class="btn" type="button" id="prompt-choose">导入 JSON</button>
        <input type="file" accept=".json,application/json" id="prompt-import" aria-label="导入提示词库" hidden>
        <button class="btn" type="button" id="prompt-export">导出 JSON</button>
        <button class="btn" type="button" id="prompt-preview">预览生效内容</button>
      </div>
      <label>预览范围<select id="prompt-preview-repo"></select></label>
      <div id="prompt-status" role="status"></div>
      <section id="prompt-preview-panel" hidden>
        <div class="pl-head"><h4>角色附加内容</h4><button class="plain" type="button" id="prompt-preview-close">收起预览</button></div>
        <label>查看角色<select id="prompt-preview-role"></select></label>
        <div id="prompt-preview-meta"></div>
        <pre id="prompt-preview-text" tabindex="0"></pre>
        <p>只显示附加指令，含未启用的角色。预览不调用模型，不扣费。</p>
      </section>
      <div class="pl-stats"><span id="prompt-count"></span><span id="prompt-total"></span></div>
      <div id="prompt-empty">
        <h4>给多个角色复用同一份指令</h4>
        <p>先创建模板，再把它分配给一个或多个角色。也可以从这份审查示例开始。</p>
        <blockquote>列出结论对应的文件与具体行为。缺少回归测试时，给出最小输入、预期结果和实际结果。</blockquote>
        <button class="btn" type="button" id="prompt-example">使用审查示例</button>
      </div>
      <div id="prompt-workspace" hidden>
        <div id="prompt-list" role="group" aria-label="提示词模板"></div>
        <label class="pl-mobile">当前模板<select id="prompt-picker"></select></label>
        <section id="prompt-editor">
          <div class="pl-head">
            <h4>编辑模板</h4>
            <button type="button" class="plain" id="prompt-copy">复制</button>
            <button type="button" class="plain" id="prompt-remove">删除</button>
          </div>
          <div class="pl-pair">
            <label>名称<input id="prompt-name" autocomplete="off" placeholder="如 回归检查"></label>
            <label>模板 ID<input id="prompt-id" autocomplete="off" spellcheck="false" aria-describedby="prompt-id-hint"></label>
          </div>
          <p id="prompt-id-hint"></p>
          <label>说明（可选）<textarea id="prompt-description" rows="2" placeholder="记录适用场景，仅供管理员查看"></textarea></label>
          <label>正文<textarea id="prompt-body" rows="6" spellcheck="false" aria-describedby="prompt-bytes" placeholder="填写可复用的附加指令，请勿写入任何凭据。"></textarea></label>
          <div id="prompt-bytes"></div>
          <div id="prompt-error" role="alert"></div>
          <div class="pl-links">
            <h4>角色和仓库引用</h4>
            <div id="prompt-references"></div>
            <div class="pl-assign">
              <label>分配给角色<select id="prompt-assign-role"></select></label>
              <button class="btn" type="button" id="prompt-assign">分配模板</button>
            </div>
            <p>每个角色可引用一份模板。原有附加指令保留在正文后，中间加两个换行，合计最多 6,000 字节。</p>
          </div>
        </section>
      </div>`;
    const el=id=>root.querySelector("#prompt-"+id);
    const selected=()=>items[index];
    const roster=()=>roles(team());
    const scope=el("preview-repo");
    scope.replaceChildren(new Option("全局角色",""),...repositories.map(r=>new Option(r.name,r.name)));
    let items=[],index=0,issue,fileVersion=0,preview,request,key;
    const owners=new Map();
    const getValue=()=>structuredClone(items);
    function note(text="",bad=false) {
      el("status").textContent=text;
      el("status").classList.toggle("pl-error",bad);
      if (bad) el("status").scrollIntoView({block:"nearest"});
    }
    function choose(i,focus=false) {
      index=Math.max(0,i);
      for (const field of fields) el(field).value=selected()?.[field] || "";
      validate();
      if (focus) el(items.length?"name":"add").focus();
    }
    function setValue(data) {
      fileVersion++;
      items=structuredClone(data || []);
      owners.clear();
      choose(0);
      note();
    }
    function focusError() {
      if (issue?.index!=null) choose(issue.index);
      el(issue?.key || "body").focus();
    }
    function show(id) {
      choose(items.findIndex(item=>item.id===id),true);
    }

    function validate() {
      issue=inspect(items);
      const item=selected(), active=!!item;
      el("count").textContent=items.length+" / 24 个模板";
      el("total").textContent="正文 "+total(items).toLocaleString("en-US")+" / 36,864 字节";
      el("total").classList.toggle("pl-error",total(items)>36864);
      el("empty").hidden=active;
      el("workspace").hidden=!active;
      el("add").disabled=el("copy").disabled=items.length>=maxEntries;
      if (!active) return "";
      const members=roster();
      // A mistyped duplicate ID must not unlock a referenced template or
      // transfer its role links to a different draft.
      for (const [id,owner] of owners) if (!items.includes(owner) || owner.id!==id) owners.delete(id);
      for (const t of items) if (t.id && !owners.has(t.id)) owners.set(t.id,t);
      const usedBy=[...members,...window.ForgeRepoPolicies.references(policies?.()?.getValue() || [])];
      const links=t=>usedBy.filter(r=>owners.get(t.id)===t && r.profile.prompt_template===t.id);
      const refs=links(item);
      const locked=!!refs.length;
      const entries=items.map((t,i)=>{
        const title=t.name.trim() && !secret.test(t.name) ? t.name : "未命名模板 "+(i+1);
        const button=document.createElement("button"),name=document.createElement("b"),info=document.createElement("small");
        button.type="button";
        button.dataset.promptSelect=i;
        button.setAttribute("aria-pressed",String(i===index));
        name.textContent=title;
        info.textContent=(i===issue?.index?"需检查 · ":"")+links(t).length+" 个引用";
        button.append(name,info);
        return {button,option:new Option(title+" · "+info.textContent,i)};
      });
      el("list").replaceChildren(...entries.map(v=>v.button));
      el("picker").replaceChildren(...entries.map(v=>v.option));
      el("picker").value=index;
      el("id").readOnly=el("remove").disabled=locked;
      el("id-hint").textContent=locked ? "已被引用。解除全部引用后才可修改 ID 或删除。" :
        "ID 以小写字母开头，限 40 位小写字母、数字、下划线或连字符。";
      el("bytes").textContent=bytes(item.body).toLocaleString("en-US")+" / 4,000 字节";
      el("bytes").classList.toggle("pl-error",bytes(item.body)>4000);
      for (const field of fields) {
        const invalid=issue?.index===index && issue.key===field;
        el(field).setAttribute("aria-invalid",String(invalid));
        if (invalid) el(field).setAttribute("aria-errormessage","prompt-error");
        else el(field).removeAttribute("aria-errormessage");
      }
      const problem=refs.map(r=>({name:r.name,...resolve(r.profile,items)})).find(v=>v.message);
      const warning=issue?.message || (problem ? problem.name+" · "+problem.message : "");
      if (el("error").textContent!==warning) el("error").textContent=warning;
      const chips=refs.map(r=>{
        const b=document.createElement("button");
        b.type="button";
        if (r.repo) {
          b.dataset.promptPolicy=r.repo;
          b.textContent=r.name+" · 查看策略";
          b.onclick=()=>editPolicy(r.repo);
          return b;
        }
        b.dataset.promptUnbind=r.index;
        b.textContent=r.name+" · 解除";
        b.setAttribute("aria-label","解除 "+r.name+" 的模板引用");
        return b;
      });
      el("references").replaceChildren(...(chips.length?chips:["暂无角色引用"]));
      const picker=el("assign-role"), prior=picker.value;
      picker.replaceChildren(...members.map(r=>new Option(r.name+(r.profile.prompt_template?" · "+r.profile.prompt_template:""),r.index)));
      if (members[prior]) picker.value=prior;
      el("assign").disabled=!!issue || members[picker.value]?.profile.prompt_template===item.id;
      return issue?.message || "";
    }

    const notify=()=>{fileVersion++;note();changed();};
    for (const field of fields) el(field).oninput=()=>{
      const item=selected();
      if (!item) return;
      if (field==="description" && !el(field).value) delete item.description;
      else item[field]=el(field).value;
      notify();
    };
    el("picker").onchange=()=>choose(Number(el("picker").value));
    el("list").onclick=event=>{
      const b=event.target.closest("[data-prompt-select]");
      if (!b) return;
      choose(Number(b.dataset.promptSelect));
      el("list").children[index].focus();
    };
    function add(source) {
      if (items.length>=maxEntries) return;
      let n=1;
      while (items.some(t=>t.id==="prompt-"+n)) n++;
      items.push({...source,id:"prompt-"+n});
      choose(items.length-1,true);
      notify();
    }
    el("add").onclick=()=>add({name:"",body:""});
    el("example").onclick=()=>add({name:"审查证据",body:el("empty").querySelector("blockquote").textContent});
    el("copy").onclick=()=>{
      const chars=Array.from(selected().name);
      while (bytes(chars.join("")+" 副本")>80) chars.pop();
      add({...selected(),name:(chars.join("").trim() || "模板")+" 副本"});
    };
    el("remove").onclick=()=>{
      if (el("remove").disabled || !confirm("从草稿删除当前模板？保存设置后生效。")) return;
      items.splice(index,1);
      choose(Math.min(items.length-1,index),true);
      notify();
    };
    el("assign-role").onchange=validate;
    el("assign").onclick=()=>{
      const r=roster()[el("assign-role").value];
      if (!r || issue) return;
      const proposed=resolve({...r.profile,prompt_template:selected().id},items);
      if (proposed.message) return note(proposed.message,true);
      if (r.profile.prompt_template && !confirm("替换该角色当前的模板引用？角色原有的附加指令会保留。")) return;
      assign(r.index,selected().id);
      note("已分配给 "+r.name+"。保存设置后生效。");
      el("assign-role").focus();
    };
    el("references").onclick=event=>{
      const b=event.target.closest("[data-prompt-unbind]");
      if (!b) return;
      const role=roster()[b.dataset.promptUnbind];
      if (role?.profile.prompt_template!==selected().id) return;
      assign(role.index,"");
      note("已解除 "+role.name+" 的引用。保存设置后生效。");
      el("assign-role").focus();
    };

    el("export").onclick=()=>{
      if (validate()) return focusError();
      const file=new Blob([JSON.stringify({schema,prompt_templates:items},null,2)+"\n"],{type:"application/json"});
      if (file.size>maxFile) return note("文件超过 128 KiB，请精简内容。",true);
      if (!confirm("导出库中所有模板的 ID、名称、说明和正文？请先确认内容适合分享。")) return;
      const a=document.createElement("a");
      a.href=URL.createObjectURL(file);
      a.download="forgepilot-prompts.v1.json";
      a.click();
      setTimeout(()=>URL.revokeObjectURL(a.href),30000);
      note("已请求下载当前提示词库草稿。");
    };
    el("choose").onclick=()=>el("import").click();
    el("import").onchange=async event=>{
      const file=event.target.files[0];
      event.target.value="";
      if (!file) return;
      const version=++fileVersion;
      try {
        if (file.size>maxFile) throw new Error("文件超过 128 KiB。");
        const data=await file.arrayBuffer();
        if (version!==fileVersion || !root.isConnected || el("import").matches(":disabled")) return;
        let raw;
        try {raw=new TextDecoder("utf-8",{fatal:true}).decode(data);}
        catch {throw new Error("请使用 UTF-8 编码的 JSON 文件。");}
        const library=parse(raw);
        const conflict=policies?.()?.checkLibrary(library);
        if (conflict) throw new Error(conflict);
        for (const role of roster()) {
          const error=resolve(role.profile,library).message;
          if (error) throw new Error(role.name+" · "+error);
        }
        if (!confirm("用文件中的 "+library.length+" 个模板替换整个库草稿？对应 ID 的角色会使用新正文，请核对来源与内容。")) return;
        setValue(library);
        notify();
        note("已导入 "+items.length+" 个模板，请预览并保存设置。");
      } catch (err) {
        if (version===fileVersion) note(err.message,true);
      }
    };

    function resetPreview() {
      request?.abort();
      request=preview=key=undefined;
      el("preview").disabled=false;
      el("preview-panel").hidden=true;
      el("preview-role").replaceChildren();
      el("preview-meta").textContent=el("preview-text").textContent="";
    }
    function showRole() {
      const role=preview[el("preview-role").value];
      const extra=role.repo_prompt_template;
      el("preview-meta").textContent=(role.prompt_template?"角色模板 "+role.prompt_template:"无角色模板")+
        (extra?" · 仓库模板 "+extra+(extra===role.prompt_template?"（已去重）":""):"")+" · "+role.bytes+" / 6,000 字节";
      el("preview-text").textContent=role.prompt || "暂无附加指令";
    }
    function refreshPreview() {
      if (!key) return;
      const {revision,values,error}=read();
      if (error || key!==JSON.stringify({revision,values,repo:scope.value || undefined})) {
        resetPreview();
        note("草稿已变化，请重新预览。");
      }
    }
    el("preview-role").onchange=showRole;
    scope.onchange=()=>{resetPreview();note();};
    el("preview-close").onclick=()=>{resetPreview();note();el("preview").focus();};
    el("preview").onclick=async()=>{
      if (request) return;
      resetPreview();
      const {revision,values,error}=read();
      if (error) return note("请先修正设置中的错误。"+error,true);
      const input={revision,values,repo:scope.value || undefined}, controller=new AbortController();
      request=controller;
      key=JSON.stringify(input);
      el("preview").disabled=true;
      note("正在核对草稿…");
      try {
        const data=await window.pilotAPI("/api/agents/prompts/preview",input,controller.signal);
        if (request!==controller || !root.isConnected) return;
        if (data.revision!==revision || (data.repo || "")!==scope.value || !Array.isArray(data.roles) || data.roles.length<4 ||
            data.roles.some(r=>typeof r?.name!=="string" || typeof r.prompt!=="string" || r.bytes!==bytes(r.prompt)))
          throw new Error("预览数据不完整，请重新加载。");
        preview=data.roles;
        el("preview-role").replaceChildren(...preview.map((r,i)=>new Option(r.name+(r.enabled?"":"（未启用）"),i)));
        const id=selected()?.id;
        let first=scope.value?preview.findIndex(r=>id && r.repo_prompt_template===id):-1;
        if (first<0 && scope.value) first=preview.findIndex(r=>r.repo_prompt_template);
        if (first<0) first=preview.findIndex(r=>id && r.prompt_template===id);
        el("preview-role").value=Math.max(0,first);
        showRole();
        el("preview-panel").hidden=false;
        note("已按当前草稿生成预览。");
        el("preview-role").focus();
      } catch (err) {
        if (request===controller && root.isConnected) {
          resetPreview();
          note(err.message,true);
        }
      } finally {
        if (request===controller && root.isConnected) {
          request=undefined;
          el("preview").disabled=false;
        }
      }
    };
    setValue(initial);
    function previewRepo(repo) {
      resetPreview();
      scope.value=repo;
      scope.focus();
      el("preview").click();
    }
    return {getValue,setValue,validate,focusError,show,refreshPreview,previewRepo,dispose:resetPreview};
  }
  window.ForgePrompts={mount,parse,resolve,populate,schema};
})();
