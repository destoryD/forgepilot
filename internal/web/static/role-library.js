(() => {
  "use strict";

  // A preset changes only supplemental guidance and the existing stage. It
  // never invents an executor, tool permission or extra publication authority.
  const presets = [
    ["main","主 Agent",["main"],"先核对原始需求、允许修改的文件和已有测试。用最小可验证的改动解决问题，在摘要中说明行为变化和仍待验证的风险。"],
    ["plan","任务规划",["planner","new"],"按先后依赖拆分可独立验收的步骤，指出每步需要读取的文件、完成标准和可能阻塞后续工作的条件。"],
    ["requirements","需求分析",["new","planner"],"从原始需求提取可验证的验收条件。区分明确行为、隐含假设和待澄清问题，列出正常、失败和边界情形。"],
    ["architecture","架构设计",["new","planner"],"根据可见源码梳理模块依赖、数据流和接口契约。比较局部改动的兼容性、迁移与回滚成本，说明推荐方案和证据缺口。"],
    ["code","代码编写",["main","repair"],"结合已有接口和错误处理风格编写补丁，保留兼容性。覆盖异常输入和资源释放，尽量增加能够复现问题的回归测试。"],
    ["review","代码审查",["reviewer","new"],"逐项核对补丁与需求，重点检查边界、并发、异常路径和行为回归。拒绝缺少证据的结论，并指出具体修改位置和复现条件。"],
    ["test-write","测试生成",["main","repair"],"优先补充可重复、独立的自动化测试。覆盖正常路径、边界和失败路径，使用项目已有测试框架。保留原有断言和测试范围。"],
    ["test-analyze","测试分析",["new","reviewer"],"根据实际可见的测试改动和反馈检查断言、测试隔离性及漏测的回归路径。标记未提供的测试结果，给出可执行的补测建议。"],
    ["bugfix","Bug 修复",["repair","main"],"使用已有错误反馈和源码定位根因。实施针对性修复并添加回归用例，避免使用吞掉异常、放宽校验或跳过测试等做法。"],
    ["refactor","代码重构",["main","repair"],"在指定范围内消除重复逻辑并改善命名。保持行为、公开接口及数据格式兼容，通过测试约束重构前后的一致性。"],
    ["docs","文档生成",["main","repair"],"使用源码中可验证的参数、默认值和运行方式更新文档。清楚列出前提、操作顺序、预期结果和失败排查，使用不含真实凭据的示例。"],
    ["pr-review","PR 审查",["new","reviewer"],"独立核对本轮补丁与需求、已有评审反馈及兼容性要求。标明可复现的阻塞问题，指出无法从现有上下文验证的 PR 或 CI 信息。"],
    ["ci","CI 失败分析",["new","planner"],"利用提供的失败信息区分编译、断言、配置与临时环境故障。引用首个可定位错误和对应源码，列出修复优先级及最小复验步骤。"],
    ["conflict","合并冲突处理",["repair","main"],"结合当前基准源码和已给出的冲突反馈重新生成兼容补丁，保留双方行为与回归测试。缺少另一侧变更时说明证据缺口，避免猜测或覆盖。"],
    ["security","安全合规审查",["new","reviewer"],"审查补丁中的权限校验、敏感数据、输入验证、日志和依赖变更。标记可能越权、泄露或削弱隔离的改动，给出修复和回归验证建议。"]
  ];
  const targets = {main:"主 Agent",repair:"返修 Agent",reviewer:"审查 Agent",planner:"规划 Agent",new:"新增自定义子 Agent"};
  // workflowRecipe.apply identifies a specialist by this exact marker, even
  // when disabled. Keep unknown tags and fixed-role references as user text.
  const workflowMarker=/(?:\[ForgePilot\/(?:(?:bugfix|issue|tests|refactor|docs|ci|quality|feature|dependencies)\/(?:plan|review)|release\/review)\] ?)+/g;
  const schema = "forgepilot.roles.v1";
  const limit = 128*1024;
  const size = s => new TextEncoder().encode(s).length;
  const fieldNames = ["model","provider","fallback","prompt","prompt_template","max_tokens","context_kib","timeout_seconds","rate_limit_retries","retry_delay_seconds","temperature","top_p",
    "reasoning_effort","token_field","response_format","max_concurrency","daily_usd","attempt_usd","input_per_million_usd","output_per_million_usd",
    "cache_read_per_million_usd","cache_write_per_million_usd"];
  const check = (ok,text) => {if(!ok) throw new Error(text)};
  const record = (value,keys) => {
    check(value && typeof value==="object" && !Array.isArray(value) && Object.keys(value).every(k=>keys.includes(k)),
      "文件含未知字段、凭据字段或错误的数据类型，请检查角色文件格式。");
  };

  // JSON.parse keeps only the final occurrence of a duplicate property.
  // Track the original key tokens independently, including escaped spellings.
  function uniqueKeys(source) {
    const stack = [];
    for(const match of source.matchAll(/"(?:[^"\\]|\\.)*"|[{}]/g)) {
      const text = match[0];
      if(text==="{") stack.push(new Set());
      else if(text==="}") stack.pop();
      else if(/^\s*:/.test(source.slice(match.index+text.length))) {
        const key = JSON.parse(text), keys = stack.at(-1);
        check(keys && !keys.has(key),"文件包含重复属性，无法安全导入。");
        // Reject non-integer wire values even if JSON.parse rounded them.
        if(key==="rate_limit_retries" || key==="retry_delay_seconds") {
          check(/^\s*:\s*-?\d+\s*[,}]/.test(source.slice(match.index+text.length)),"限流重试次数和首次等待须为整数。");
        } else if(key==="daily_usd" || key==="attempt_usd" || window.ForgeAgents.isPrice(key)) {
          // JSON.parse has already checked the syntax, but could have
          // converted a nonzero amount to zero before profile validation.
          const token=/^\s*:\s*(-?[\d.eE+-]+)\s*[,}]/.exec(source.slice(match.index+text.length));
          const price=window.ForgeAgents.isPrice(key);
          check(token,price ? "角色单价须为数字，继承请填 0 或省略字段。" : "角色预算须为数字，不设限制请填 0 或省略字段。");
          check(!window.ForgeAgents.losesAmount(token[1]),price ? "角色单价过小，会被读作 0。请核对主备模型的单价。" :
            "角色预算过小，会被读作 0。请核对每日预算和单次预算。");
        }
        keys.add(key);
      }
    }
  }

  function cleanText(s) {
    check(typeof s==="string" && !/[\0\p{Cs}]/u.test(s),"请检查文本编码和字段类型。");
    // Free text may contain secrets pasted by hand. Refuse recognizable
    // formats as well as every credential or endpoint field in the schema.
    check(!/(?:-----BEGIN [\w ]*PRIVATE KEY-----|github_pat_|gh[opsur]_[a-z0-9_]{20,}|sk-[a-z0-9_-]{16,}|AIza[a-z0-9_-]{30,}|AKIA[A-Z0-9]{16}|fp1_[a-f0-9]{24}_|bearer\s+\S{8,}|(?:api[_ -]?key|password|secret|token)\s*[:=]\s*\S+|https?:\/\/[^\s/]+@)/i.test(s),
      "字段疑似包含凭据，请清除后再导入或导出。");
  }
  function profile(p,role,cfg) {
    const optional = ["planner","repair","specialist"].includes(role);
    const custom = role==="specialist";
    record(p,[...fieldNames,...(optional ? ["enabled"] : []),...(custom ? ["stage","name","when","parallel","depends_on","sources","repositories","advice_from"] : [])]);
    if(optional) check(typeof p.enabled==="boolean","可选角色必须指定布尔值 enabled。");
    if(custom) check(typeof p.name==="string" && p.name.trim() && ["plan","review"].includes(p.stage),"请检查子 Agent 名称与执行阶段。");
    check(!p.retry_delay_seconds || p.rate_limit_retries>0,"请先启用限流重试，再设置首次等待。");
    if(p.fallback!==undefined) {
      record(p.fallback,["model","provider","input_per_million_usd","output_per_million_usd","cache_read_per_million_usd","cache_write_per_million_usd"]);
      check(typeof p.fallback.model==="string" && p.fallback.model && typeof p.fallback.provider==="string","请明确指定备用模型与服务商。");
    }
    const primary = window.ForgeAgents.validationModel(cfg,role,p);
    const routes = [p,...(p.fallback?[p.fallback]:[])];
    for(const route of routes) {
      for(const [key,value] of Object.entries(route)) {
        if(["fallback","enabled","parallel","depends_on","sources","repositories","advice_from"].includes(key)) continue;
        if(key==="rate_limit_retries" || key==="retry_delay_seconds") {
          const max=key==="rate_limit_retries" ? 2 : 60;
          check(Number.isInteger(value) && value>=0 && value<=max,"限流重试次数应为 0–2 的整数，首次等待应为 0–60 秒的整数。");
          continue;
        }
        if(["temperature","top_p","max_tokens","context_kib","timeout_seconds","max_concurrency","daily_usd","attempt_usd","input_per_million_usd","output_per_million_usd","cache_read_per_million_usd","cache_write_per_million_usd"].includes(key)) {
          check(Number.isFinite(value),"数值字段必须填写有效数字。");
          continue;
        }
        cleanText(value);
        if(key!=="prompt") check(!/[\p{Cc}]/u.test(value) && value.trim()===value,"名称、服务商和模型不得包含控制字符或首尾空格。");
      }
      const provider = route.provider ? cfg.model_providers?.find(x=>x.id===route.provider) : null;
      check(!route.provider || provider,"角色引用了未配置的服务商。请先在部署中配置同名服务商。");
      const protocol = provider ? provider.protocol : cfg.model_protocol;
      if(protocol==="agent_sdk") {
        const model = route===p ? primary : route.model;
        const {validAlias,aliasHint}=window.ForgeAgents.agentSDK;
        check(!model || validAlias(model),aliasHint);
      }
      if(protocol==="gemini") {
        check(!route.cache_write_per_million_usd,"Gemini 不提供缓存写入数量，请清空写入单价。");
        const model = route===p ? primary : route.model;
        check(!model || /^(?:models\/)?[a-zA-Z0-9][a-zA-Z0-9._-]*$/.test(model),"Gemini 模型 ID 格式错误。");
      }
      if(route.model) check(size(route.model)<=256,"模型 ID 过长。");
    }
    if(p.fallback && (p.provider||"")===p.fallback.provider) {
      const same = p.provider ? cfg.model_providers?.find(x=>x.id===p.provider)?.protocol : cfg.model_protocol;
      const normalize = id => same==="gemini" ? id.replace(/^models\//,"") : id;
      check(normalize(primary)!==normalize(p.fallback.model),"主模型和备用模型不能重复。");
    }
  }

  function allowed(team,cfg) {
    const fixed = ["main","reviewer","planner","repair"];
    record(team,[...fixed,"specialists"]);
    const config = {...cfg,agents:team};
    for(const role of fixed) profile(team[role],role,config);
    if(team.specialists!==undefined) {
      check(Array.isArray(team.specialists) && team.specialists.length<=6,"最多可配置 6 个自定义子 Agent。");
      const repos=new Set((cfg.repositories || []).map(r=>r.name));
      const previous = new Map([["规划",{stage:"plan",enabled:team.planner.enabled}],["审查",{stage:"review",enabled:true}]]);
      for(const s of team.specialists) {
        profile(s,"specialist",config);
        if(s.repositories!==undefined) {
          check(window.ForgeOrchestration.validRepos(s.repositories) && s.repositories.every(name=>repos.has(name)),
            "请指定 1–256 个不重复、已配置的仓库，名称区分大小写。不限仓库时请省略 repositories。");
          for(const name of s.repositories) cleanText(name);
        }
        if (s.advice_from!==undefined) {
          check(window.ForgeOrchestration.validAdvice(s.advice_from),
            "规划建议来源必须是无重复的角色名称数组。不接收请填 []，接收全部已完成批次请省略 advice_from。");
          for (const name of s.advice_from) cleanText(name);
          // The full editor checks each source after all roles are mounted.
          // A reviewer may precede its analysis roles in this file.
        }
        if (s.sources!==undefined) {
          check(Array.isArray(s.sources) && s.sources.length>0 && new Set(s.sources).size===s.sources.length &&
            s.sources.every(id=>typeof id==="string" && Object.hasOwn(window.ForgeAgents.routeSources,id)),
            "任务来源必须是非空且不重复的有效来源列表。不限来源时请省略 sources。");
        }
        check(s.when===undefined || ["first","repair"].includes(s.when),"执行条件仅支持首次或返修，不限条件请省略 when。");
        check(s.parallel===undefined || typeof s.parallel==="boolean","并行选项必须为布尔值。");
        if(s.depends_on!==undefined) {
          check(s.parallel && Array.isArray(s.depends_on) && s.depends_on.length<=6 && new Set(s.depends_on).size===s.depends_on.length,
            "依赖项必须属于并行角色，且应为不重复的前置角色名称列表。");
          for(const name of s.depends_on) {
            cleanText(name);
            const parent = previous.get(name);
            check(parent && parent.stage===s.stage && (!s.enabled || parent.enabled) && (!parent.when || s.when===parent.when),
              "请检查前置角色的名称、顺序、阶段、启用状态和执行条件。");
            check(window.ForgeOrchestration.coversSources(parent,s),"前置角色的任务来源须覆盖当前角色的所有来源。");
            check(window.ForgeOrchestration.coversRepositories(parent,s),"前置角色须覆盖当前角色的所有适用仓库。");
          }
        }
        previous.set(s.name,s);
      }
    }
  }
  function same(a,b) {
    if(a===b) return true;
    return !!a && !!b && typeof a==="object" && typeof b==="object" && Array.isArray(a)===Array.isArray(b)
      && Object.keys(a).length===Object.keys(b).length && Object.keys(a).every(k=>Object.hasOwn(b,k) && same(a[k],b[k]));
  }
  function uniqueName(base,team) {
    const used = new Set((team.specialists||[]).map(item=>item.name.toLowerCase()));
    const chars = Array.from(base);
    for(let i=1;;i++) {
      const suffix = i===1 ? "" : " "+i;
      while(size(chars.join("")+suffix)>64) chars.pop();
      const name = chars.join("").trimEnd()+suffix;
      if(!used.has(name.toLowerCase())) return name;
    }
  }

  function mount({root,getValue,setValue,appendSpecialist,applyPrompt,changed,config,validate}) {
    const box = document.createElement("details");
    box.className = "role-library";
    box.innerHTML = `
      <summary>角色模板与导入导出 <span>15 个模板</span></summary>
      <div class="rl-body">
        <div class="rl-select">
          <label>角色模板<select data-rl="preset"></select></label>
          <label>应用位置<select data-rl="target"></select></label>
          <button type="button" class="ag-action" data-rl="apply">应用模板</button>
        </div>
        <p data-rl="prompt"></p>
        <p data-rl="scope"></p>
        <div class="rl-files">
          <button type="button" class="ag-action" data-rl="export">导出全部角色</button>
          <button type="button" class="ag-action" data-rl="choose">导入角色文件</button>
          <input type="file" hidden accept=".json,application/json" data-rl="import">
          <small>JSON · 128 KiB 以内</small>
        </div>
        <p>角色文件包含适用仓库、模型参数、建议来源、附加指令和模板 ID。模板正文请单独导出，迁移时先导入提示词库。请勿填写敏感信息。</p>
        <p data-rl="notice" aria-live="polite" hidden></p>
      </div>`;
    root.querySelector(".ag-preview").after(box);
    const control = key => box.querySelector('[data-rl="'+key+'"]');
    const preset = control("preset"), target = control("target");
    const selected = () => presets.find(p=>p[0]===preset.value);
    const show = (text,bad=false) => {
      const panel = root.querySelector(".role-library");
      if(!panel) return;
      panel.open = true;
      const el = panel.querySelector('[data-rl="notice"]');
      el.hidden = false;
      el.textContent = text;
      el.classList.toggle("rl-error",bad);
      if(bad) el.scrollIntoView({block:"nearest"});
    };
    const explain = () => {
      const [, ,choices,prompt] = selected();
      control("prompt").textContent = prompt;
      control("scope").textContent = target.value==="new"
        ? (choices.includes("reviewer") ? "测试后复审补丁，只有全部审查通过才能继续。" : "编码前只读分析，建议传递给后续角色。")+"将新增并启用一个子 Agent。"
        : "保留模型、参数和模板引用，替换角色附加指令。"+(target.value==="repair"?"自动启用返修，仅收到反馈时替换主 Agent。":target.value==="planner"?"自动启用规划。":"");
    };
    for(const [id,label] of presets) preset.add(new Option(label,id));
    preset.onchange = () => {
      target.replaceChildren(...selected()[2].map(k=>new Option(targets[k],k)));
      explain();
    };
    target.onchange = explain;
    preset.onchange();

    function checked() {
      const error = validate();
      check(!error,error);
      return getValue();
    }
    function update(text,card) {
      changed();
      show(text+" 请保存设置或完成部署向导。");
      if(card) {
        card.querySelector(".ag-advanced").open = true;
        card.querySelector(card.dataset.role==="specialist" ? '[data-key="name"]' : '[data-key="prompt"]').focus();
      }
    }
    function add(team,profile,source) {
      check((team.specialists?.length || 0)<6,"已达到 6 个自定义角色上限。请先移除不需要的角色。");
      const name=uniqueName(profile.name,team);
      const next={...profile,name};
      if(source && next.prompt) {
        // Adjacent markers share a separator. Look at the text before
        // the entire run so a removed marker never counts as a word.
        next.prompt=next.prompt.replace(workflowMarker,(tag,offset,text)=>
          tag.includes(" ") && offset>0 && !/\s/.test(text[offset-1]) ? " " : "");
      }
      const card=appendSpecialist(next,source);
      const detached=next.prompt!==profile.prompt ? "副本已独立，保留指令正文，重新应用工作流模板不会启用副本。" : "";
      update("已添加 "+name+"。"+detached,card);
    }
    control("apply").onclick = () => {
      try {
        const team = checked();
        const [,label,choices,prompt] = selected();
        const slot = target.value;
        if(slot==="new") {
          add(team,{name:label,enabled:true,stage:choices.includes("reviewer")?"review":"plan",prompt});
          return;
        }
        const current = team[slot];
        if(current.prompt && current.prompt!==prompt && !window.confirm("替换"+targets[slot]+"现有的附加指令？模型及价格会保留。")) return;
        update("已将「"+label+"」应用到"+targets[slot]+"。",applyPrompt(slot,prompt));
      } catch(err) {show(err.message,true)}
    };

    function decorate() {
      for(const card of root.querySelectorAll(".ag-custom .ag-card")) {
        const order = card.querySelector(".ag-order");
        if(order.querySelector('[data-rl="duplicate"]')) continue;
        const remove = order.querySelector('[data-action="remove"]');
        remove.addEventListener("click",event=>{
          if(!window.confirm("从当前草稿移除此子 Agent 及其配置？")) event.stopPropagation();
        });
        const clone = document.createElement("button");
        clone.type="button";
        clone.dataset.rl="duplicate";
        clone.className="ag-action";
        clone.textContent="复制";
        clone.onclick = () => {
          try {
            const team = checked();
            const index = [...root.querySelectorAll(".ag-custom .ag-card")].indexOf(card);
            const source = team.specialists[index];
            const chars = Array.from(source.name);
            while(size(chars.join("")+" 副本")>64) chars.pop();
            add(team,{...source,name:chars.join("").trimEnd()+" 副本",enabled:false},card);
          } catch(err) {show(err.message,true)}
        };
        remove.before(clone);
      }
    }
    decorate();
    new MutationObserver(decorate).observe(root.querySelector(".ag-custom"),{childList:true});

    control("export").onclick = () => {
      try {
        const agents = checked();
        allowed(agents,config());
        const file = new Blob([JSON.stringify({schema,agents},null,2)+"\n"],{type:"application/json"});
        check(file.size<=limit,"角色文件超过 128 KiB，请精简附加指令。");
        if(!window.confirm("导出全部角色、适用仓库、模型 ID、单价和附加指令？请先确认其中没有敏感信息。")) return;
        const link = document.createElement("a");
        link.href = URL.createObjectURL(file);
        link.download = "forgepilot-roles.v1.json";
        link.click();
        setTimeout(()=>URL.revokeObjectURL(link.href),30000);
        show("已请求下载角色文件。");
      } catch(err) {show(err.message,true)}
    };
    control("choose").onclick = () => control("import").click();
    control("import").onchange = async event => {
      const file = event.target.files[0];
      event.target.value="";
      if(!file) return;
      try {
        check(file.size<=limit,"文件超过 128 KiB。");
        const bytes = await file.arrayBuffer();
        if(!root.contains(box) || !box.isConnected) return;
        const text = new TextDecoder("utf-8",{fatal:true}).decode(bytes);
        const parsed = JSON.parse(text);
        uniqueKeys(text);
        record(parsed,["schema","agents"]);
        check(parsed.schema===schema,"不支持该版本。请使用 ForgePilot 导出的角色文件。");
        const team = parsed.agents;
        allowed(team,config());
        // Check the actual current editor, including number bounds, enums,
        // protocol rules and the exact read-back shape before replacing a draft.
        const scratch = document.createElement("div");
        const preview = window.ForgeAgents.mount(scratch,team,()=>{},{config});
        const error = preview.validate();
        check(!error,error);
        check(same(team,preview.getValue()),"编辑器不能无损保留文件中的参数，请检查枚举值、空字段和默认值。");
        if(!window.confirm("用文件中的 4 个固定角色及 "+(team.specialists?.length||0)+" 个子 Agent 替换全部角色草稿？请先核对来源、附加指令及服务商。")) return;
        setValue(team);
        update("已导入全部角色，尚未保存。");
      } catch(err) {
        show(err instanceof SyntaxError || err instanceof TypeError ? "无法读取角色文件，请检查 UTF-8 编码与 JSON 格式。" : err.message,true);
      }
    };
  }
  window.ForgeRoleLibrary = {mount};
})();
