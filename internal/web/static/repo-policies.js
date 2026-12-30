"use strict";
(() => {
  const schema="forgepilot.repo_policies.v1", maxFile=256*1024;
  const caps=[
    ["max_files","涉及文件数",50,"个"],
    ["max_lines","变更行数",5000,"行"],
    ["test_timeout_seconds","测试超时",900,"秒"]
  ];
  const ciGates=[
    ["manual_ci","任一 CI 检查失败"],
    ["manual_unexplained_ci","CI 失败均无诊断或明确启动失败（超时除外）"]
  ];
  const ciHelp="无诊断或启动失败规则仅用于 PR 返修。每项失败都只有检查名称（无输出标题、摘要或状态描述）"+
    "或明确标为 startup_failure 时，才由人工决定是否花费模型额度重试。"+
    "只要有一项检查超时（timed_out）或普通失败提供了诊断，就沿用原有返修策略。缺少诊断无法确定故障原因。";
  const gates=[
    ["require_approval","发布前人工审批"],
    ...ciGates,
    ["manual_review","审查要求修改"],
    ["manual_conflict","合并冲突"]
  ];
  const templates=[
    ["code_prompt_template","编码与返修",["main","repair"]],
    ["review_prompt_template","审查",["reviewer"]]
  ];
  const keys=[...caps,...gates,...templates].map(([k])=>k);
  const record=(v,names)=>v && typeof v==="object" && !Array.isArray(v) && Object.keys(v).every(k=>names.includes(k));
  const needsApproval=(view,repo)=>!!(view.require_approval || view.repo_limits?.[repo]?.require_approval ||
    view.repo_policies?.some(p=>p.repo===repo && p.require_approval));
  function approvalMode(cfg,repos) {
    const names=[...new Set(repos.filter(Boolean))];
    const n=names.filter(name=>needsApproval(cfg,name)).length;
    return !n?"auto":n===names.length?"manual":"mixed";
  }
  function effective(cfg,p={}) {
    const workflow=cfg.workflow || {};
    const policy={repo:p.repo};
    for (const [k] of gates) policy[k]=!!(p[k] || (k==="require_approval"?cfg[k]:workflow[k]));
    for (const [k] of caps) {
      const global=k==="test_timeout_seconds" ? workflow[k] || 900:cfg[k];
      policy[k]=p[k]?Math.min(global,p[k]):global;
    }
    for (const [k] of templates) if (p[k]) policy[k]=p[k];
    return policy;
  }
  function describe(policy) {
    const manual=gates.slice(1).filter(([k])=>policy[k] &&
      !(k==="manual_unexplained_ci" && policy.manual_ci)).map(([,label])=>label);
    const limits=caps.map(([k,label,,unit])=>label+" "+(Number.isInteger(policy[k]) && policy[k]>0 ? policy[k]+" "+unit:"待核对"));
    const refs=templates.filter(([k])=>policy[k]).map(([k,title])=>title+"模板 "+policy[k]);
    return [policy.require_approval?"发布前需人工审批":"通过检查后自动发布草稿",...limits,
      manual.length?"人工跟进 "+manual.join("、"):"PR 异常允许自动返修",...refs].join(" · ");
  }
  function inspect(items,cfg) {
    if (!Array.isArray(items) || items.length>256) return {message:"每份配置最多 256 项仓库策略。"};
    const repos=new Set((cfg.repositories || []).map(r=>r.name)),seen=new Set(),checked=new Set();
    for (const [i,p] of items.entries()) {
      const error=(message,key)=>({message:"策略 "+(i+1)+" · "+message,repo:p?.repo,key});
      if (!record(p,["repo",...keys])) return error("存在未知字段或格式错误。");
      if (typeof p.repo!=="string" || !p.repo || !repos.has(p.repo))
        return error("仓库未部署或名称已更改，请移除该项或核对名称。");
      if (seen.has(p.repo)) return error("同一仓库只能设置一条策略。");
      seen.add(p.repo);
      for (const [k,label,max] of caps) if (k in p && (!Number.isSafeInteger(p[k]) || p[k]<0 || p[k]>max))
        return error(label+"须为 0 至 "+max+" 的整数。",k);
      for (const [k,label] of gates) if (k in p && typeof p[k]!=="boolean") return error(label+"须为布尔值。",k);
      for (const [k,label,roles] of templates) {
        if (!(k in p)) continue;
        if (typeof p[k]!=="string" || p[k] && !/^[a-z][a-z0-9_-]{0,39}$/.test(p[k]))
          return error(label+"模板 ID 无效。",k);
        if (p[k]) for (const role of roles) {
          const key=role+"/"+p[k];
          if (checked.has(key)) continue;
          const profile=cfg.agents?.[role] || {};
          const resolved=window.ForgePrompts.resolve(profile,cfg.prompt_templates,p[k]);
          if (resolved.message) return error((role==="repair"?"返修":label)+" · "+resolved.message,k);
          checked.add(key);
        }
      }
    }
  }
  function parse(raw,cfg) {
    let data;
    try {data=JSON.parse(raw);} catch {throw new Error("无法解析仓库策略 JSON。");}
    // Reject duplicate properties, including equivalent escaped keys.
    const stack=[];
    for (const token of raw.matchAll(/"(?:[^"\\]|\\.)*"|[{}]/g)) {
      if (token[0]==="{") stack.push(new Set());
      else if (token[0]==="}") stack.pop();
      else if (/^\s*:/.test(raw.slice(token.index+token[0].length))) {
        const key=JSON.parse(token[0]), row=stack.at(-1);
        if (!row || row.has(key)) throw new Error("文件包含重复属性。");
        row.add(key);
      }
    }
    if (!record(data,["schema","repo_policies"]) || data.schema!==schema)
      throw new Error("请使用 ForgePilot 导出的仓库策略文件。");
    const issue=inspect(data.repo_policies,cfg);
    if (issue) throw new Error(issue.message);
    return data.repo_policies;
  }
  function references(items) {
    return items.flatMap(p=>templates.filter(([k])=>p[k]).map(([k,title])=>({
      repo:p.repo,name:p.repo+" · "+title,profile:{prompt_template:p[k]}
    })));
  }

  function mount(root,initial,changed,{config,setup=false,preview,workflow}) {
    const prefix=setup?"setup-rp-":"rp-";
    const get=k=>root.querySelector("#"+prefix+k);
    const gate=([k,label])=>`<label class="rpol-check">
      <input type="checkbox" id="${prefix+k}" data-rpol="${k}">
      <span>${label}<small id="${prefix+k}-hint"></small></span></label>`;
    root.classList.add("rpol");
    root.innerHTML=`
      <div class="rpol-tools">
        <span id="${prefix}count"></span>
        <button type="button" class="btn" id="${prefix}choose">导入 JSON</button>
        <input type="file" id="${prefix}import" accept=".json,application/json" hidden aria-label="导入仓库策略">
        <button type="button" class="btn" id="${prefix}export">导出 JSON</button>
      </div>
      <p id="${prefix}status" role="status" hidden></p>
      <div class="rpol-select">
        <label>适用仓库<select id="${prefix}repo"></select></label>
        <button type="button" class="plain" id="${prefix}reset">恢复继承</button>
      </div>
      <p class="rpol-error" id="${prefix}error" role="alert" hidden></p>
      <section class="rpol-summary">
        <h4>当前草稿的生效策略</h4>
        <p id="${prefix}effective" role="status"></p>
      </section>
      <fieldset id="${prefix}fields">
        <section>
          <h4>补丁和测试</h4>
          <p>留空或填 0 继承全局上限。填写正数时取两者中较小的值。测试仍受任务总超时限制。</p>
          <div class="rpol-limits">${caps.map(([k,label,max,unit])=>`
            <label>${label}（${unit}）<input type="number" min="0" max="${max}" step="1" inputmode="numeric"
              id="${prefix+k}" data-rpol="${k}"><small id="${prefix+k}-hint"></small></label>`).join("")}
          </div>
        </section>
        <section>
          <h4>发布审批与人工跟进</h4>
          <p>勾选可单独启用，取消勾选仍服从全局要求。指定人工跟进后，对应的 PR 异常会停止自动返修。</p>
          <div class="rpol-flags">${gates.map(gate).join("")}</div>
          <p id="${prefix}ci-help">${ciHelp}</p>
        </section>
        <section>
          <h4>仓库附加指令</h4>
          <p>在角色模板和手写指令后追加仓库模板，以两个换行分隔。同一 ID 只应用一次。每个角色合计最多 6,000 字节，含未启用的返修角色。</p>
          <div class="rpol-templates">${templates.map(([k,label])=>`
            <label>${label}模板<select id="${prefix+k}" data-rpol="${k}"></select>
            <small id="${prefix+k}-hint"></small></label>`).join("")}</div>
          <p>只影响主 Agent、独立返修角色和主审查角色。模型选择仍由 Agent 设置与模型路由决定。</p>
        </section>
      </fieldset>
      ${setup?"":`<div class="rpol-tools">
        <button type="button" class="btn" id="rp-prompts">预览角色指令</button>
        <button type="button" class="btn" id="rp-workflow">去试算工作流</button>
      </div>`}`;
    get("manual_unexplained_ci").setAttribute("aria-describedby",prefix+"ci-help");
    let items=[],selected="",issue,version=0;
    const current=()=>items.find(p=>p.repo===selected);
    const getValue=()=>structuredClone(items);
    const status=(text="",bad=false)=>{
      const box=get("status");
      box.textContent=text;
      box.hidden=!text;
      box.classList.toggle("rpol-error",bad);
    };
    function bindFields(cfg) {
      const p=current() || {};
      for (const [k] of caps) get(k).value=Number.isInteger(p[k]) ? p[k]:"";
      for (const [k] of gates) get(k).checked=!!p[k];
      for (const [k] of templates) {
        const input=get(k);
        input.replaceChildren(new Option("",p[k] || ""));
        delete input.dataset.templates;
        window.ForgePrompts.populate(input,cfg.prompt_templates);
      }
    }
    function validate() {
      const cfg=config(),global=effective(cfg),repos=(cfg.repositories || []).map(r=>r.name).filter(Boolean);
      const names=new Set(repos),disabled=new Set(cfg.disabled_repos),configured=new Set(items.map(p=>p.repo));
      const options=[...new Set([...repos,...configured])].map(name=>[name,
        name+(!names.has(name)?"（未部署）":disabled.has(name)?"（已停用）":"")+(configured.has(name)?" · 已配置":"")]);
      const signature=JSON.stringify(options),select=get("repo");
      if (signature!==select.dataset.options) {
        select.replaceChildren(...options.map(([v,title])=>new Option(title,v)));
        select.dataset.options=signature;
      }
      if (!options.some(([repo])=>repo===selected)) {
        selected=options[0]?.[0] || "";
        bindFields(cfg);
      }
      select.value=selected;
      const p=current();
      select.disabled=!selected;
      get("count").textContent="已配置 "+items.length+" / 256";
      get("reset").disabled=!p;
      get("fields").disabled=!names.has(selected);
      issue=inspect(items,cfg);
      get("error").textContent=issue?.message || "";
      get("error").hidden=!issue;
      for (const k of keys) get(k).setAttribute("aria-invalid",String(issue?.repo===selected && issue.key===k));
      for (const [k,,max] of caps) {
        const value=global[k] || "待核对";
        get(k).placeholder="继承 "+value;
        get(k+"-hint").textContent="全局 "+value+" · 可填 0–"+max;
      }
      for (const [k] of gates) {
        const hint=global[k]?"全局已启用，仓库不能关闭":p?.[k]?"仓库启用":"全局未启用";
        get(k+"-hint").textContent=k==="manual_unexplained_ci" && (global.manual_ci || p?.manual_ci)
          ? (global.manual_ci?"全局":"仓库")+"已要求任一 CI 失败都人工跟进" : hint;
      }
      for (const [k,,roles] of templates) {
        const input=get(k);
        window.ForgePrompts.populate(input,cfg.prompt_templates);
        input.options[0].textContent="不追加";
        const hints=roles.map(role=>{
          const profile=cfg.agents?.[role] || {};
          const match=p?.[k] && p[k]===profile.prompt_template;
          const size=window.ForgePrompts.resolve(profile,cfg.prompt_templates,p?.[k]).length;
          return (role==="main"?"主":role==="repair"?"返修":"审查")+" "+size+" 字节"+(match?"（已引用）":"");
        });
        get(k+"-hint").textContent=hints.join(" · ");
      }
      get("effective").textContent=!names.has(selected)?"请选择已部署的仓库。":
        (disabled.has(selected)?"此仓库已停用。":"")+(cfg.mode==="demo"?"演示模拟 · ":"")+describe(effective(cfg,p));
      if (!setup) get("prompts").disabled=get("workflow").disabled=!names.has(selected);
      return issue?.message || "";
    }
    function show(repo) {
      selected=repo;
      bindFields(config());
      validate();
      status();
    }
    function setValue(value) {
      version++;
      items=structuredClone(value || []);
      // API snapshots include false and zero. A toggle changed back to its
      // inherited value must compare equal to the original editor draft.
      for (const item of items) for (const k of keys) {
        if (item[k]===false || item[k]===0 || item[k]==="") delete item[k];
      }
      show(items[0]?.repo || "");
    }
    function focusError() {
      if (issue?.repo) show(issue.repo);
      get(issue?.key || "repo").focus();
    }
    get("repo").onchange=()=>show(get("repo").value);
    get("fields").oninput=event=>{
      const input=event.target,k=input.dataset.rpol;
      if (!keys.includes(k) || !selected) return;
      let p=current();
      if (!p) {
        if (items.length>=256) {
          bindFields(config());
          return status("最多 256 条策略，请先移除其他仓库的策略。",true);
        }
        items.push(p={repo:selected});
      }
      const value=input.type==="checkbox"?input.checked:input.type==="number"?
        (input.validity.badInput?NaN:Number(input.value)):input.value;
      if (value==="" || value===false || value===0) delete p[k];
      else p[k]=value;
      version++;
      status();
      changed();
    };
    get("reset").onclick=()=>{
      if (!current() || !confirm("移除当前仓库的策略？该仓库将继承全局设置。")) return;
      version++;
      items=items.filter(p=>p.repo!==selected);
      show(selected);
      changed();
    };
    if (!setup) {
      get("prompts").onclick=()=>preview(selected);
      get("workflow").onclick=()=>workflow(selected);
    }
    get("choose").onclick=()=>get("import").click();
    get("import").onchange=async event=>{
      const file=event.target.files[0];
      event.target.value="";
      if (!file) return;
      const id=++version;
      try {
        if (file.size>maxFile) throw new Error("策略文件最多 256 KiB。");
        const raw=await file.arrayBuffer();
        if (id!==version || !root.isConnected || get("import").matches(":disabled")) return;
        let text;
        try {text=new TextDecoder("utf-8",{fatal:true}).decode(raw);}
        catch {throw new Error("请使用 UTF-8 编码的 JSON 文件。");}
        const parsed=parse(text,config());
        if (!confirm("用文件中的 "+parsed.length+" 条策略替换全部仓库策略草稿？请核对仓库范围、模板和审批要求。")) return;
        setValue(parsed);
        changed();
        status("策略已导入草稿，请核对各仓库的生效值。");
      } catch (err) {
        if (id===version && root.isConnected) status(err.message,true);
      }
    };
    get("export").onclick=()=>{
      if (validate()) return focusError();
      if (!confirm("导出包含仓库名、限制和模板 ID 的策略草稿？文件不含模板正文。")) return;
      const file=new Blob([JSON.stringify({schema,repo_policies:items},null,2)+"\n"],{type:"application/json"});
      if (file.size>maxFile) return status("导出超过 256 KiB，请减少策略数量。",true);
      const link=document.createElement("a");
      link.href=URL.createObjectURL(file);
      link.download="forgepilot-repo-policies.v1.json";
      link.click();
      setTimeout(()=>URL.revokeObjectURL(link.href),30000);
      status("已请求下载策略草稿。");
    };
    setValue(initial);
    return {getValue,setValue,validate,focusError,show,checkLibrary:templates=>
      inspect(items,{...config(),prompt_templates:templates})?.message};
  }
  window.ForgeRepoPolicies={mount,references,describe,needsApproval,approvalMode,ciGates,ciHelp};
})();
