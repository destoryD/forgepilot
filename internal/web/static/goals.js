"use strict";
(() => {
  const byId = id => document.getElementById(id);
  const escape = s => String(s ?? "").replace(/[&<>"']/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c]));
  const dialog = document.createElement("section");
  const goalLimits = {title:120,description:800}, taskLimits = {title:140,milestone:40,description:700};
  function textField(key,label,placeholder,step) {
    const limit=(step ? taskLimits : goalLimits)[key];
    const id=step ? "goal-task-"+step+"-"+key : "goal-"+key;
    const attrs=`id="${id}" ${step ? "data-goal-"+key : ""} data-goal-limit="${limit}"
      aria-label="${label}" aria-describedby="${id}-count" placeholder="${placeholder}"`;
    return `<label><span class="goal-field-head">${label}<span id="${id}-count">0 / ${limit}</span></span>
      ${key==="description" ? `<textarea rows="2" ${attrs}></textarea>` : `<input ${key==="title"?"required":""} ${attrs}>`}</label>`;
  }
  dialog.id = "goals-dialog";
  dialog.setAttribute("aria-labelledby","goal-heading");
  dialog.innerHTML = `
    <header class="dialog-title">
      <h2 id="goal-heading">长期目标</h2>
      <span id="goal-count"></span>
      <button type="button" id="goal-plan-history-toggle" class="plain" aria-expanded="false" aria-controls="goal-plan-history" hidden>规划调用记录</button>
      <button type="button" class="plain square" id="goal-close" aria-label="关闭长期目标">${icon("close")}</button>
    </header>
    <section id="goal-plan-history" aria-label="规划调用记录" hidden>
      <div class="goal-caption">
        <span id="goal-plan-history-note" role="status"></span>
        <button type="button" id="goal-plan-history-refresh" class="plain">刷新记录</button>
      </div>
      <ol id="goal-plan-history-list"></ol>
    </section>
    <p id="goal-error" role="alert" hidden></p>
    <div id="goal-browser">
      <div class="goal-controls">
        <span id="goal-summary"></span>
        <button type="button" id="goal-refresh" class="plain square" aria-label="刷新目标">${icon("refresh")}</button>
        <button type="button" id="goal-recover" class="btn" hidden>找回规划草稿</button>
        <button type="button" id="goal-new" class="btn primary" hidden>${icon("plus")}新建目标</button>
      </div>
      <p id="goal-status" role="status" hidden></p>
      <div id="goal-filters" role="search" aria-label="筛选长期目标" hidden>
        <div class="goal-query">${icon("search")}<input id="goal-filter-query" type="search" autocomplete="off" aria-label="搜索目标、任务、里程碑或仓库" placeholder="搜索目标、任务、里程碑或仓库"></div>
        <select id="goal-filter-repo" aria-label="按仓库筛选目标"></select>
        <select id="goal-filter-state" aria-label="按进度筛选目标">
          <option value="">全部进度</option>
          <option value="active">未完成</option>
          <option value="blocked">有受阻任务</option>
          <option value="done">已完成</option>
        </select>
        <button id="goal-filter-reset" type="button" class="plain">清空筛选</button>
        <div class="goal-results">
          <span id="goal-filter-count" role="status"></span>
          <button type="button" class="plain" id="goal-page-prev">上一页</button>
          <button type="button" class="plain" id="goal-page-next">下一页</button>
        </div>
      </div>
      <div id="goal-content"></div>
    </div>
    <form id="goal-form" hidden>
      <div class="body">
        <div class="goal-fields">
          ${textField("title","目标名称","例如，完善结算流程")}
          <div>
            <label>仓库<select required id="goal-repo" aria-describedby="goal-base"></select></label>
            <div id="goal-base-row">
              <small id="goal-base" role="status"></small>
              <button type="button" class="plain" id="goal-base-refresh">核对分支</button>
            </div>
          </div>
        </div>
        ${textField("description","目标说明（可选）","所有任务共享的背景、约束和验收标准")}
        <div id="goal-split" class="goal-caption"><h3>拆分任务</h3><span id="goal-count-steps"></span></div>
        <details id="goal-plan" hidden>
          <summary>用 AI 拆分目标 <span id="goal-plan-mode">先估价，再确认</span></summary>
          <div class="goal-plan-body">
            <p id="goal-recover-note" hidden>今日名额已用完。查看草稿不扣费。名额恢复后，可在“新建目标”中找回并填入建议。</p>
            <p id="goal-plan-intro">在 Agent 控制台启用规划角色后即可使用。默认只发送目标名称和说明，不读取下方任务。请勿填写密钥或敏感信息。</p>
            <div id="goal-index-picker"></div>
            <div id="goal-plan-tools">
              <button type="button" class="btn" id="goal-plan-preview">查看模型与费用</button>
              <button type="button" class="plain" id="goal-plan-original" aria-describedby="goal-plan-lookup-note" hidden>按原请求找回</button>
              <button type="button" class="plain" id="goal-plan-lookup" aria-describedby="goal-plan-lookup-note">找回最近草稿</button>
              <small id="goal-plan-lookup-note"><span id="goal-plan-original-note" hidden>按原请求找回只查本页保留的请求编号。</span>刷新后请找回最近草稿，查看相同仓库、目标名称、说明和已选路径的最新成功结果。查找不调用模型或扣费。</small>
            </div>
            <div id="goal-plan-offer" hidden>
              <dl>
                <div><dt>服务商 / 模型</dt><dd id="goal-plan-model"></dd></div>
                <div><dt>本次估算</dt><dd id="goal-plan-price"></dd></div>
                <div><dt>今日可入队</dt><dd id="goal-plan-slots"></dd></div>
              </dl>
              <div id="goal-index-approval" hidden></div>
              <div class="goal-warning" id="goal-plan-new-note" hidden>原请求未执行、未计费。确认后将使用新的请求编号调用模型，可能产生费用。</div>
              <p id="goal-plan-consent">确认后将调用模型生成任务草稿，不会自动排队。实际费用可能不同，超时仍可能计费，无法保证退款。系统不会自动重试。</p>
              <div class="goal-warning" id="goal-plan-window" hidden>
                <strong>无法保证原请求仍在最近 64 次规划记录中</strong>
                <span>请先按原请求找回并核对账单。再次确认会复用原请求编号，若记录已失效，将按新报价调用模型。</span>
                <label class="gix-check"><input type="checkbox" id="goal-plan-again" autocomplete="off">
                  <span>我已核对规划记录和费用，了解原请求可能已计费，允许再次调用模型并计费。</span></label>
              </div>
              <p class="goal-warning" id="goal-plan-restore" hidden>请先由管理员核对还原记录，再调用模型。估价和找回草稿仍可使用。</p>
              <button type="button" class="btn primary" id="goal-plan-confirm" aria-describedby="goal-plan-consent">确认调用模型</button>
            </div>
            <p id="goal-plan-status" role="status" hidden></p>
            <div id="goal-plan-rejected" hidden>
              <span id="goal-plan-requote-note">原请求未执行、未计费。重新估价只查询报价。确认新请求后，调用模型可能产生费用。</span>
              <button type="button" class="btn" id="goal-plan-requote" aria-describedby="goal-plan-requote-note">按新请求重新估价</button>
            </div>
            <div id="goal-plan-results" hidden>
              <p id="goal-plan-selection">勾选要填入的任务。系统会一并选择前置任务，取消前置任务也会取消依赖它的任务。填入后可编辑，再手动创建目标。</p>
              <ol id="goal-plan-list"></ol>
              <div class="goal-plan-actions">
                <span id="goal-plan-count" role="status"></span>
                <button type="button" class="btn" id="goal-plan-apply">填入任务</button>
              </div>
            </div>
          </div>
        </details>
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
        <section id="goal-estimate-box" aria-label="目标首轮预留">
          <div class="ge-tools">
            <button type="button" class="btn" id="goal-estimate" aria-controls="goal-estimate-result" aria-describedby="goal-estimate-help">试算首轮预留</button>
            <button type="button" class="plain" id="goal-estimate-exit" aria-describedby="goal-estimate-help" hidden>退出试算</button>
          </div>
          <p id="goal-estimate-help" class="goal-help">仅试算已填入的任务，不调用模型，不占用额度。也可直接创建。</p>
          <p id="goal-estimate-note" role="status" hidden></p>
          <div id="goal-estimate-result" hidden>
            <dl>
              <div><dt>首轮预留合计</dt><dd id="goal-estimate-total"></dd></div>
              <div><dt>今日剩余任务名额</dt><dd id="goal-estimate-remaining"></dd></div>
              <div><dt>路由超限步骤</dt><dd id="goal-estimate-blocked"></dd></div>
            </dl>
            <ol id="goal-estimate-rows"></ol>
            <p class="goal-help" id="goal-estimate-scope"></p>
          </div>
        </section>
        <p id="goal-guidance"></p>
      </div>
      <footer>
        <button type="button" class="btn" id="goal-back">取消</button>
        <button type="submit" class="btn primary" id="goal-submit">创建目标并排队</button>
      </footer>
    </form>`;
  window.ForgePages.register(dialog);
  const form = byId("goal-form"), steps = byId("goal-steps"), content = byId("goal-content");
  const operate = () => window.pilotCanOperate();
  const stateText = {
    queued:"排队中",running:"执行中",testing:"测试中",reviewing:"审查中",publishing:"发布中",
    awaiting_approval:"待审批",merged:"已合并",closed:"已关闭",cancelled:"已取消",failed:"失败",pr_open:"等待合并"
  };
  let board, selected, timer, serial = 0, counter = 0, loading = false, saving = false, dirty = false;
  let taskChoice = 0, layered = false;
  let lastRender, boardCache, boardRequest, focusTimer, baseRequest;
  const estimateEl = id => byId(id ? "goal-estimate-"+id : "goal-estimate");
  // An opted-in draft needs a matching quote until the user explicitly
  // exits. A failed refresh must never turn it into an ordinary submission.
  let estimate;
  let usageOrigin, usageReturn;
  const filters=byId("goal-filters"), query=byId("goal-filter-query"), repoFilter=byId("goal-filter-repo");
  const stateFilter=byId("goal-filter-state"), clearFilter=byId("goal-filter-reset");
  const goalCount=byId("goal-filter-count"), prevPage=byId("goal-page-prev"), nextPage=byId("goal-page-next");
  const pageSize=20;
  let pageStart=0;
  const ai = id => byId("goal-plan"+(id?"-"+id:""));
  const canPlan = () => state?.mode==="live" && board?.mode==="live" && window.pilotIsAdmin() && operate();
  // Keep lookup independent of the daily creation limit. This mode has
  // no task editor, submit action, model quote or paid request.
  const canRecover = () => canPlan() && board.remaining===0 && !board.storage_fault && board.repositories.length>0;
  let lookupOnly=false;
  function setLookupOnly(on) {
    lookupOnly=on;
    for (const id of ["goal-split","goal-import","goal-steps","goal-add","goal-estimate-box","goal-guidance","goal-submit","goal-base-row",
      "goal-plan-selection","goal-plan-apply"]) byId(id).hidden=on;
    byId("goal-recover-note").hidden=!on;
    ai("apply").disabled=on;
    byId("goal-back").textContent=on?"返回目标列表":"取消";
  }
  const planningKeys = new Map();
  let quote, suggestion, planning, rejectedPlan;
  const index = window.ForgePlanIndex({
    repo:()=>byId("goal-repo").value,
    active:()=>dialog.open && !form.hidden && !saving && canPlan(),
    changed:clearPlan,
    refresh:()=>planBusy(!!planning)
  });
  const planInput = () => ({
    repo:byId("goal-repo").value, title:byId("goal-title").value.trim(),
    description:byId("goal-description").value.trim(), ...index.fields()
  });
  // A manual recovery can list the original paths in a different order.
  const planSignature = input => JSON.stringify({...input,context_paths:input.context_paths?.slice().sort()});
  const canReplace = refusal => refusal && refusal.session===sessionID && refusal.identity===accessIdentity &&
    dialog.open && !form.hidden && canPlan() && !state?.restore_required && !lookupOnly && !index.recovering() &&
    refusal.signature===planSignature(planInput()) && planningKeys.get(refusal.signature)===refusal.record;
  const canConfirm = () => quote && index.ready() && index.confirmed() && !state?.restore_required &&
    (!quote.replacement || canReplace(quote.replacement)) &&
    (!quote.again || ai("again").checked);
  function newRequestNotice(on) {
    ai("new-note").hidden=!on;
    ai("confirm").textContent=on?"确认新请求并调用模型":"确认调用模型";
    ai("confirm").setAttribute("aria-describedby",on?"goal-plan-new-note goal-plan-consent":"goal-plan-consent");
  }
  function clearPlanQuote() {
    quote=undefined;
    newRequestNotice(false);
    index.clearQuote();
    ai("window").hidden=true;
    ai("again").checked=false;
  }
  // HTML maxlength can silently truncate pasted text and counts UTF-16 units.
  // Count Unicode code points in the trimmed payload, as normalizePlan does.
  function textLength(value) {
    let length=0;
    for (const point of value) length++;
    return length;
  }
  function showLength(input) {
    const length=textLength(input.value.trim()), limit=Number(input.dataset.goalLimit);
    const over=length-limit, hint=byId(input.id+"-count");
    hint.textContent=over>0 ? `超出 ${over} 个字符，最多 ${limit}` : length+" / "+limit;
    if (over>0) input.setAttribute("aria-invalid","true");
    else input.removeAttribute("aria-invalid");
  }
  function refreshLengths(root) {
    root.querySelectorAll("[data-goal-limit]").forEach(showLength);
  }
  function briefError({title,description}) {
    if (textLength(title)>goalLimits.title) return `目标名称不能超过 ${goalLimits.title} 个字符。`;
    if (textLength(description)>goalLimits.description) return `目标说明不能超过 ${goalLimits.description} 个字符。`;
    return "";
  }
  const planMoney = n => n>0 && n<1e-8 ? "< $0.00000001" :
    "$"+n.toLocaleString("en-US",{minimumFractionDigits:2,maximumFractionDigits:8});
  const rejectionReasons=new Map([
    ["binding","云端 Agent 绑定已失效，请重新读取目录并核对别名、参数与单价。"],
    ["request","网关拒绝了请求，请核对网关凭据、别名和请求参数。"],
    ["unavailable","网关暂不可用，请检查网关状态，恢复后再发起新请求。"]
  ]);
  const planTokenFields=new Set(["prompt_tokens","completion_tokens","cache_read_tokens","cache_write_tokens"]);
  function planMetrics({call,estimated}) {
    const {prompt_tokens:input,completion_tokens:output}=call.usage||{};
    const recorded=Number.isSafeInteger(input) && input>=0 && Number.isSafeInteger(output) && output>=0 &&
      (input>0 || output>0);
    // A recovered reservation has neither a token count nor a measured duration.
    const ms=call.duration_ms, timed=call.status!=="interrupted" && !((estimated || call.estimated) && !recorded) &&
      Number.isSafeInteger(ms) && ms>=0;
    return (recorded ? input+" 输入 / "+output+" 输出" : "用量未记录")+" · "+(timed ? (ms/1000).toFixed(2)+" 秒" : "耗时未知");
  }
  function planRejection({rejection,estimated,call}) {
    // A zero price alone does not prove the model never ran.
    const reason=rejectionReasons.get(rejection), usage=call.usage;
    if (!reason || call.status!=="failed" || estimated!==false || call.cost_usd!==0 ||
        (call.estimated!==undefined && call.estimated!==false) ||
        (call.cache_read_usd!==undefined && call.cache_read_usd!==0) ||
        (call.cache_write_usd!==undefined && call.cache_write_usd!==0) ||
        usage?.prompt_tokens!==0 || usage.completion_tokens!==0 ||
        Object.entries(usage).some(([key,value])=>!planTokenFields.has(key) || value!==0)) return "";
    return reason;
  }
  let historyRead;
  function closeHistory() {
    historyRead?.abort();
    historyRead=undefined;
    ai("history-toggle").setAttribute("aria-expanded","false");
    ai("history").hidden=true;
    ai("history-list").replaceChildren();
    ai("history-note").textContent="";
  }
  async function readHistory() {
    if (!canPlan() || historyRead || !dialog.open) return;
    const controller=new AbortController(),note=ai("history-note"),list=ai("history-list");
    historyRead=controller;
    ai("history-toggle").setAttribute("aria-expanded","true");
    ai("history").hidden=false;
    ai("history-refresh").disabled=true;
    note.textContent="正在读取规划调用记录…";
    list.replaceChildren();
    try {
      const data=await window.pilotAPI("goals/plan/history",undefined,controller.signal);
      if (historyRead!==controller || !canPlan() || !dialog.open) return;
      const labels={running:"进行中",ok:"成功",failed:"失败",interrupted:"已中断"};
      const entries=data.plans.slice(0,64).map(record=>{
        const {repo,call,estimate_usd,estimated}=record, reason=planRejection(record);
        const li=document.createElement("li"),name=document.createElement("strong"),
          cost=document.createElement("span"),meta=document.createElement("small");
        const running=call.status==="running", amount=running ? estimate_usd : call.cost_usd;
        name.textContent=repo+" · "+call.provider+" / "+call.model;
        cost.textContent=reason ? "未执行 · 未计费" : (labels[call.status] || "未知状态")+" · "+(Number.isFinite(amount) ?
          (running?"预估 ":estimated?"按估算记账 ":"")+planMoney(amount) : "待核对");
        meta.textContent=new Date(call.time).toLocaleString("zh-CN")+
          (running || reason ? "" : " · "+planMetrics(record));
        li.append(name,cost);
        if (reason) {
          const hint=document.createElement("span");
          hint.className="goal-plan-rejection";
          hint.textContent=reason;
          li.append(hint);
        }
        li.append(meta);
        return li;
      });
      note.textContent=entries.length?"最近 "+entries.length+" 次规划调用，费用以服务商账单为准。":"暂无规划调用记录。";
      list.replaceChildren(...entries);
    } catch {
      if (historyRead===controller) note.textContent="暂时无法读取调用记录，请刷新重试。";
    } finally {
      if (historyRead===controller) {historyRead=undefined;ai("history-refresh").disabled=false;}
    }
  }
  ai("history-toggle").onclick=()=>ai("history").hidden ? readHistory() : closeHistory();
  ai("history-refresh").onclick=readHistory;
  function planStatus(text="", error=false) {
    ai("status").textContent=text;
    ai("status").hidden=!text;
    ai("status").classList.toggle("problem",error);
    if (error && ai().open) ai("status").scrollIntoView({block:"nearest"});
  }
  function planBusy(active) {
    ai().setAttribute("aria-busy",String(active));
    byId("goal-base-refresh").disabled=active || !!baseRequest;
    index.setBusy(active);
    ai("lookup").disabled=active || !index.ready();
    ai("original").hidden=ai("original-note").hidden=!planningKeys.has(planSignature(planInput()));
    ai("original").disabled=ai("lookup").disabled;
    const readOnly=lookupOnly || index.recovering();
    ai("rejected").hidden=!canReplace(rejectedPlan);
    ai("requote").disabled=ai("rejected").hidden || ai("lookup").disabled;
    ai().querySelector("summary").firstChild.textContent=readOnly?"找回规划草稿 ":"用 AI 拆分目标 ";
    ai("mode").textContent=readOnly?"不调用模型":"先估价，再确认";
    ai("intro").hidden=readOnly;
    ai("preview").hidden=readOnly || !ai("rejected").hidden;
    ai("preview").disabled=readOnly || ai("lookup").disabled;
    ai("again").disabled=readOnly || active || !!state?.restore_required;
    ai("confirm").disabled=readOnly || active || !canConfirm();
    ai("restore").hidden=!state?.restore_required;
    updateCreation(active);
  }
  function dropReplacement() {
    if (rejectedPlan || quote?.replacement || planning?.replacement) clearPlan();
  }
  window.addEventListener("pagehide",dropReplacement);
  window.addEventListener("forgepilot:restore",()=>{
    if (state?.restore_required) dropReplacement();
    planBusy(!!planning);
  });
  ai("again").onchange=()=>planBusy(!!planning);
  function clearPlan() {
    planning?.controller.abort();
    planning=suggestion=rejectedPlan=undefined;
    clearPlanQuote();
    byId("goal-index-picker").hidden=false;
    ai("offer").hidden=ai("results").hidden=true;
    ai("model").textContent=ai("price").textContent=ai("slots").textContent=ai("count").textContent="";
    ai("list").replaceChildren();
    ai("tools").hidden=false;
    planBusy(false);
    planStatus();
  }
  for (const id of ["goal-title","goal-description","goal-repo"]) {
    byId(id).addEventListener("input",()=>{
      const charged=planning?.paid;
      if (id==="goal-repo") index.reset();
      clearPlan();
      if (charged) planStatus("输入已更改，先前请求可能仍会计费。恢复原输入后，请先按原请求找回。",true);
    });
  }
  function validCost(data,field) {
    return Number.isFinite(data?.[field]) && data[field]>=0 &&
      Number.isInteger(data.remaining) && data.remaining>=0 &&
      ["provider","model"].every(k=>typeof data[k]==="string" && data[k].trim());
  }
  // The editor links each step to earlier rows. Reorder forward references
  // before rendering and reject missing, duplicate or cyclic prerequisites.
  function planRows(items) {
    const invalid = new Error("生成的任务或依赖关系无效，原草稿已保留。");
    if (!Array.isArray(items) || !items.length || items.length>board.max_tasks) throw invalid;
    const text=(s,n)=>typeof s==="string" && textLength(s)<=n;
    const names=new Set();
    const pending=items.map((s,i)=>{
      const deps=s?.depends_on ?? [];
      if (!text(s?.title,taskLimits.title) || !s.title.trim() || names.has(s.title.trim().toLowerCase()) ||
          !text(s.description ?? "",taskLimits.description) || !text(s.milestone ?? "",taskLimits.milestone) ||
          (s.priority!=null && typeof s.priority!=="boolean") || !Array.isArray(deps) ||
          deps.length>=items.length || new Set(deps).size!==deps.length ||
          !deps.every(n=>Number.isInteger(n) && n>0 && n<=items.length && n!==i+1)) throw invalid;
      names.add(s.title.trim().toLowerCase());
      return {number:i+1,item:s,deps};
    });
    const rows=[], index=new Map();
    while (pending.length) {
      const i=pending.findIndex(row=>row.deps.every(n=>index.has(n)));
      if (i<0) throw invalid;
      const {number,item,deps}=pending.splice(i,1)[0];
      index.set(number,rows.length);
      rows.push({item,parents:deps.map(n=>index.get(n))});
    }
    return rows;
  }
  function draftSize() {
    if (steps.children.length!==1) return steps.children.length;
    const f=fields(steps.firstElementChild);
    return f.title.value || f.description.value || f.milestone.value || f.priority.checked ? 1 : 0;
  }
  function planSelection() {
    if (!suggestion) return;
    if (lookupOnly) {
      ai("count").textContent="共 "+suggestion.rows.length+" 项建议 · 仅供查看";
      return;
    }
    const count=suggestion.rows.filter(row=>row.box.checked).length;
    const existing=draftSize(), room=Math.max(0,suggestion.limit-existing);
    ai("count").textContent="已选 "+count+" 项 · "+
      (existing?"保留已有 "+existing+" 项，可追加 "+room+" 项":"最多可填入 "+room+" 项");
    ai("apply").disabled=!count || count>room;
    ai("apply").textContent=existing?"追加到任务列表":"填入任务列表";
  }
  function showSuggestions(data,signature) {
    if (!validCost(data,"cost_usd")) throw new Error("拆分结果缺少有效的计费信息。");
    const rows=planRows(data.steps);
    suggestion={signature,rows,limit:Math.min(board.max_tasks,board.remaining,data.remaining)};
    ai("list").replaceChildren(...rows.map(({item,parents},i)=>{
      const li=document.createElement("li"), label=document.createElement("label");
      const box=document.createElement("input"), text=document.createElement("span"), meta=document.createElement("small");
      box.type="checkbox";
      box.checked=true;
      rows[i].box=box;
      box.onchange=()=>{
        if (box.checked) {
          for (let k=i;k>=0;k--) if (rows[k].box.checked) {
            for (const j of rows[k].parents) rows[j].box.checked=true;
          }
        } else {
          for (const row of rows) if (row.parents.some(j=>!rows[j].box.checked)) row.box.checked=false;
        }
        planSelection();
      };
      text.textContent="#"+(i+1)+" "+item.title;
      meta.textContent=[item.milestone,item.priority?"优先":"",
        parents.length?"等待 "+parents.map(n=>"#"+(n+1)).join("、"):"无依赖"].filter(Boolean).join(" · ");
      text.append(meta);
      if (item.description) {
        const desc=document.createElement("span");
        desc.textContent=item.description;
        text.append(desc);
      }
      if (lookupOnly) li.append(text);
      else {
        label.append(box,text);
        li.append(label);
      }
      return li;
    }));
    planStatus((data.replayed?"已取回原结果，未重复调用":"已生成 "+rows.length+" 项建议")+" · "+
      data.provider+" / "+data.model+" · "+(data.estimated?"按估算记账 ":"记账 ")+planMoney(data.cost_usd));
    ai("results").hidden=false;
    byId("goal-index-picker").hidden=true;
    ai("tools").hidden=true;
    planSelection();
    ai("status").scrollIntoView({block:"nearest"});
  }
  async function plan(action) {
    if (saving || planning || suggestion || form.hidden || !dialog.open || !canPlan()) return;
    if (lookupOnly && !canRecover()) return;
    const paid=action==="confirm", original=action==="original", lookup=original || action==="lookup";
    if ((lookupOnly || index.recovering()) && !lookup) return;
    const input=planInput(),signature=planSignature(input);
    const previous=planningKeys.get(signature);
    if (original && !previous) return;
    // Refreshing a replacement quote must not revert to the rejected key.
    const replacement=action==="requote"?rejectedPlan:action==="preview"?quote?.replacement:undefined;
    if ((action==="requote" || replacement) && !canReplace(replacement)) return;
    if (!input.title || !input.repo) return planStatus("请先填写目标名称并选择仓库。",true);
    const error=briefError(input);
    if (error) return planStatus(error,true);
    if (!index.ready() || (paid && (!canConfirm() || quote.signature!==signature))) return;
    const session=sessionID,identity=accessIdentity;
    const request={controller:new AbortController(),paid,replacement:replacement || (paid && quote.replacement)};
    rejectedPlan=undefined;
    planning=request;
    planBusy(true);
    const confirmed=quote;
    // Looking up an uncertain request must not invalidate the only
    // authorized retry if a fresh estimate is no longer available.
    const keepRetry=original && confirmed?.retry;
    if (paid || keepRetry) {
      quote=undefined;
      newRequestNotice(false);
    } else clearPlanQuote();
    ai("offer").hidden=true;
    const current=()=>planning===request && session===sessionID && identity===accessIdentity &&
      dialog.open && !form.hidden && !saving && canPlan() && planSignature(planInput())===signature;
    let received=false,record;
    try {
      if (paid) {
        // Only confirmation of the explicit replacement quote can retire a
        // key. Save its successor before dispatch, including on a lost reply.
        record=previous && !confirmed.replacement?previous:{key:crypto.randomUUID(),window:confirmed.window};
        planningKeys.set(signature,record);
        Object.assign(input,{revision:confirmed.revision,idempotency_key:record.key,confirm:true,...index.approval()});
      } else if (original) input.idempotency_key=previous.key;
      planStatus(paid?"正在生成任务草稿，尚未入队…":lookup?"正在查找已保存的草稿，不调用模型…":"正在读取规划模型与报价，不调用模型…");
      const path=paid?"goals/plan":original?"goals/plan/replay":lookup?"goals/plan/lookup":"goals/plan/preview";
      const result=await window.pilotAPI(path,input,request.controller.signal);
      if (!current()) return;
      received=true;
      if (paid || lookup) {
        if (lookup && result?.replayed!==true) throw new Error("无法核实草稿来源，请检查服务版本。");
        showSuggestions(result,signature);
        if (paid) void window.refreshPilot();
      } else {
        const windowID=result?.receipt_window;
        if (!validCost(result,"estimate_usd") || typeof result.revision!=="string" || !result.revision ||
            replacement && (!canReplace(replacement) || !windowID) ||
            windowID!==undefined && (typeof windowID!=="string" || !/^[a-f0-9]{64}$/.test(windowID))) {
          throw new Error("报价信息不完整，请重试。");
        }
        ai("model").textContent=result.provider+" / "+result.model;
        ai("price").textContent=planMoney(result.estimate_usd);
        ai("slots").textContent=result.remaining+" 项";
        if (!globalThis.crypto?.randomUUID) throw new Error("请使用 HTTPS 或本机地址访问控制台，确保能够安全地识别重复请求。");
        index.showQuote(result);
        // Legacy servers cannot establish whether an old receipt survived.
        const again=!replacement && !!previous && (!windowID || previous.window!==windowID);
        quote={signature,revision:result.revision,window:windowID,again,replacement};
        newRequestNotice(!!replacement);
        ai("window").hidden=!again;
        ai("offer").hidden=false;
        planStatus(previous && !replacement && !again?"相同输入已请求过。建议先按原请求找回。再次确认会复用原请求编号。":"");
        ai(again?"window":"confirm").scrollIntoView({block:"nearest"});
      }
    } catch(err) {
      if (!current()) return;
      const message=err.name==="TimeoutError"?"请求超时。":err.message;
      // A status, message or history row cannot identify an unbilled
      // request. Only the matching submission can supply this marker.
      const rejected=paid && !received && record && planningKeys.get(signature)===record &&
        !state?.restore_required && rejectionReasons.has(err.planRejection);
      const lost=paid && record && !received && !rejected && !err.status;
      if (lost || keepRetry) {
        quote={...confirmed,retry:true,replacement:undefined};
        if (lost && !quote.window) {
          quote.again=true;
          ai("again").checked=false;
          ai("window").hidden=false;
        }
        ai("offer").hidden=false;
        ai("confirm").textContent="确认重试原请求";
      } else clearPlanQuote();
      if (rejected) {
        rejectedPlan={signature,record,session,identity};
        planStatus(rejectionReasons.get(err.planRejection),true);
      } else if (replacement && canReplace(replacement)) {
        rejectedPlan=replacement;
        planStatus(message+" 本次估价未调用模型，请重新估价。",true);
      } else if (original && err.status===404) {
        planStatus("未找到原请求的成功草稿。原请求可能已计费，请核对规划调用记录和账单。本次查找未调用模型。",true);
      } else if (lookup && err.status===404) {
        planStatus("最近 64 次记录中没有匹配的成功草稿。请核对仓库、目标名称、说明和已选路径，或查看规划调用记录。本次查找未调用模型。",true);
      } else if (lost) {
        planStatus(message+" 原请求可能已计费，请先按原请求找回。系统不会自动重试。若服务器先前未受理，确认重试可能触发一次计费调用。",true);
      } else {
        planStatus(message+(paid?" 请先按原请求找回并核对规划调用记录和费用。":""),true);
      }
    } finally {
      if (planning===request) {
        planning=undefined;
        planBusy(false);
        if (!ai("rejected").hidden) ai("requote").scrollIntoView({block:"nearest"});
      }
    }
  }
  ai("preview").onclick=()=>plan("preview");
  ai("requote").onclick=()=>plan("requote");
  ai("original").onclick=()=>plan("original");
  ai("lookup").onclick=()=>plan("lookup");
  ai("confirm").onclick=()=>plan("confirm");
  ai("apply").onclick=()=>{
    if (lookupOnly || saving || !canPlan() || !suggestion || suggestion.signature!==planSignature(planInput())) return;
    planSelection();
    if (ai("apply").disabled) return;
    const indexes=new Map(), append=draftSize();
    if (!append) steps.replaceChildren();
    const added=[];
    suggestion.rows.forEach(({box,item,parents},i)=>{
      if (!box.checked) return;
      const node=addStep(false),f=fields(node);
      indexes.set(i,steps.children.length-1);
      f.title.value=item.title;
      f.description.value=item.description||"";
      f.milestone.value=item.milestone||"";
      f.priority.checked=!!item.priority;
      refreshLengths(node);
      added.push({node,parents});
    });
    dependencies();
    for (const {node,parents} of added) {
      const inputs=node.querySelectorAll("[data-goal-dependency]");
      for (const parent of parents) inputs[indexes.get(parent)].checked=true;
    }
    index.reset();
    clearPlan();
    ai().open=false;
    dirty=true;
    explain("");
    fields(added[0].node).title.focus();
  };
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
    if (lookupOnly) return;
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
    if(lookupOnly || !preview || saving || !operate() || byId("goal-apply").disabled)return;
    const edited=steps.children.length>1 || [...steps.querySelectorAll("input,textarea")].some(el=>el.type==="checkbox"?el.checked:el.value.trim());
    if(edited && !window.confirm("用预览内容替换当前尚未提交的任务列表？"))return;
    steps.replaceChildren();
    for(const item of preview.steps){
      const row=addStep(false),f=fields(row);
      f.title.value=item.title;
      f.description.value=item.description||"";
      f.milestone.value=item.milestone||"";
      refreshLengths(row);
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
  function leaveDraft() {
    return !dirty && !planning?.paid || window.confirm(planning?.paid ?
      "模型请求已发出，关闭后仍可能计费。放弃尚未保存的目标和任务？" : "放弃尚未保存的目标和任务？");
  }
  function close() {
    if (saving || !leaveDraft()) return;
    dirty = false;
    dialog.close();
  }
  function reset() {
    usageReturn=undefined;
    queueEdit=queueResult=queuePending=undefined;
    layered = false;
    setLookupOnly(false);
    index.reset();
    clearPlan();
    ai().hidden=true;
    clearPreview();
    clearInterval(timer);
    clearBoard();
    resetFilters();
    loading = saving = dirty = false;
    form.reset();
    form.hidden = true;
    form.querySelector(".body").inert = false;
    clearEstimate();
    steps.replaceChildren();
    byId("goal-repo").replaceChildren();
    byId("goal-base").textContent="";
    baseRequest?.abort();
    baseRequest=undefined;
    byId("goal-browser").hidden = false;
    byId("goal-heading").textContent = "长期目标";
    byId("goal-new").hidden = byId("goal-recover").hidden = true;
    byId("goal-close").disabled = byId("goal-back").disabled = byId("goal-refresh").disabled = false;
    explain("");
    status("");
  }

  function dependencyPlan(steps) {
    // Step numbers are one-based and may refer to later entries. Only use
    // this goal's projected data, never cached task titles or descriptions.
    const valid = refs => refs===undefined || Array.isArray(refs) &&
      refs.every(n=>Number.isInteger(n) && n>0 && n<=steps.length) && new Set(refs).size===refs.length;
    if (steps.some(t=>typeof t.completed!=="boolean" || !valid(t.depends_on) ||
        !valid(t.waiting_on) || !valid(t.blocked_by))) return;
    const nodes = steps.map((task,i)=>({task,n:i+1,parents:task.depends_on || [],
      waiting:task.waiting_on || [],roots:task.blocked_by || [],impact:0}));
    const pending = new Set(nodes), layers = [];
    while (pending.size) {
      const layer = [...pending].filter(node=>node.parents.every(n=>!pending.has(nodes[n-1])));
      if (!layer.length) return;
      for (const node of layer) pending.delete(node);
      layers.push(layer);
    }
    for (const node of nodes) {
      if (node.waiting.some(n=>!node.parents.includes(n))) return;
      for (const n of node.roots) {
        const source = nodes[n-1];
        if (!source.roots.includes(n) || !["failed","closed","cancelled"].includes(source.task.status)) return;
        if (node!==source) source.impact++;
      }
    }
    const roots = nodes.filter(node=>node.roots.includes(node.n)).sort((a,b)=>b.impact-a.impact || a.n-b.n);
    const open = layers.flat().filter(({task,waiting})=>!task.completed && !task.blocked &&
      !task.waiting && !waiting.length && !task.archived);
    const next = roots[0] || open.find(({task})=>task.status==="awaiting_approval") ||
      open.find(({task})=>task.status==="pr_open") || open.find(({task})=>!task.paused) || open[0];
    return {nodes,layers,roots,next};
  }

  function references(plan,from,kind,label,numbers) {
    if (!numbers.length) return "";
    return `<div class="goal-refs ${kind}"><span>${label}</span>${numbers.map(n=>{
      const task = plan.nodes[n-1].task;
      const hint = escape("定位 #"+n+" "+task.title+" · "+(task.paused?"已暂停":stateText[task.status] || task.status));
      return `<button type="button" id="goal-${kind}-${from}-${n}" data-goal-jump="${n}"
        aria-label="${hint}" title="${hint}">#${n}</button>`;
    }).join("")}</div>`;
  }

  function guide(plan) {
    if (!plan?.next) return "";
    const {next,roots} = plan, {n,task,impact} = next;
    const status = task.paused ? "已暂停" : stateText[task.status] || task.status;
    const caption = roots.length ? "受阻源 · "+roots.length+" 项" : "下一步关注";
    const info = roots.length ? " · 影响 "+impact+" 个后续步骤" :
      task.status==="queued" ? " · 无待完成的前置步骤" : "";
    return `<div id="goal-guide" class="${roots.length?"blocked":""}">
      <div><small>${caption}</small><strong>#${n} ${escape(task.title)}</strong>
        <small>${escape(status)}${task.archived?" · 已归档":""}${info}</small></div>
      <button class="btn" type="button" id="goal-next" data-goal-jump="${n}">定位 #${n}${icon("down")}</button>
      ${references(plan,0,"roots","其他受阻源",roots.slice(1).map(r=>r.n))}
    </div>`;
  }

  // Queue changes apply to an exact snapshot of a single expanded goal.
  // Never derive actionable IDs from the separate dashboard task cache.
  const queueActions = {pause:"暂停",resume:"恢复",prioritize:"设为优先"};
  const queueGoal = () => board?.goals.find(g=>g.id===selected);
  const queueStep = (task,action) => task.status==="queued" && !task.archived && !task.completed &&
    Array.isArray(task.queue_actions) && task.queue_actions.includes(action) &&
    (action==="resume" ? task.paused : !task.paused && (action!=="prioritize" || !task.prioritized));
  const queueStamp = g => JSON.stringify([g.queue_revision,board.mode,g.repo,g.base,
    g.steps.map(t=>[t.id,t.title,t.milestone,t.status,t.paused,t.prioritized,t.archived,t.completed,t.queue_actions,t.queue_publication])]);
  const queueNumbers = rows => rows.map(({n})=>"#"+n).join("、");
  let queueEdit, queuePending, queueResult;

  function queueAvailable(g) {
    return boardCache && operate() && g && !g.summary && !g.disabled &&
      typeof g.id==="string" && /^[0-9a-f]{16}$/.test(g.id) &&
      typeof g.queue_revision==="string" && /^[0-9a-f]{64}$/.test(g.queue_revision) &&
      g.steps.every(t=>typeof t.id==="string" && /^[0-9a-f]{16}$/.test(t.id)) &&
      new Set(g.steps.map(t=>t.id)).size===g.steps.length &&
      g.steps.some(t=>Object.keys(queueActions).some(action=>queueStep(t,action)));
  }
  function queueBlock(action) {
    if (board.storage_fault || state?.storage_fault) return "存储异常，暂时不能调整队列。";
    if (action==="resume" && state?.restore_required) return "请先由管理员核对还原记录，再恢复排队步骤。";
    return "";
  }
  function newQueue(g) {
    return {goal:g.id,stamp:queueStamp(g),action:Object.keys(queueActions).find(a=>g.steps.some(t=>queueStep(t,a))),
      milestone:"",chosen:new Set(),review:false,collapsed:false,top:0};
  }
  function queueRows(g,q) {
    return g.steps.map((task,i)=>({task,n:i+1,selected:q.chosen.has(task.id),eligible:queueStep(task,q.action)}));
  }
  function queuePanel(g,q) {
    const rows=queueRows(g,q), label=queueActions[q.action];
    const available=rows.filter(r=>r.eligible);
    const included=available.filter(r=>r.selected);
    const excluded=rows.filter(r=>r.selected && !r.eligible);
    const group=available.filter(r=>!q.milestone || r.task.milestone===q.milestone);
    const blocked=queueBlock(q.action);
    const summary=`将${label} ${included.length} 项${included.length?" · "+queueNumbers(included):""}`;
    const scope="仅调整本次选中的排队步骤。运行中的任务和后续重试不受影响，依赖关系与等待时间仍然生效。";
    const note=q.action==="prioritize"?"按原计划编号顺序设为优先。":q.action==="resume" && board.paused?
      "调度已暂停，恢复步骤后仍需等待调度开启。":"";
    const rowLabel=({n,task:t})=>`<span><strong>#${n} ${escape(t.title)}</strong><small>${escape([
      t.milestone,t.paused?"已暂停":stateText[t.status] || t.status,t.prioritized?"优先":"",
      t.queue_publication?"已保留发布补丁":"",t.waiting?"等待依赖":t.blocked?"受阻":""
    ].filter(Boolean).join(" · "))}</small></span>`;
    if (q.review) {
      const publish=included.filter(r=>r.task.queue_publication);
      const risk=board.mode==="demo" ? "本地演示不产生费用，也不会写入 GitHub。" :
        q.action==="pause" ? "已经启动的任务仍可能产生费用或写入 GitHub。" :
        "调度后可能立即调用模型、产生费用，并创建或更新 GitHub 草稿 PR。";
      return `<h4 id="goal-queue-review" tabindex="-1">${escape(g.title)} · 核对${label} ${included.length} 项</h4>
        <small>${escape(g.repo)} · ${escape(g.base)}</small>
        <ol class="gq-list" id="goal-queue-list" tabindex="0" aria-label="本次提交的步骤">${included.map(r=>`<li>${rowLabel(r)}</li>`).join("")}</ol>
        <p>${scope}${note}</p>
        <div class="goal-warning" id="goal-queue-risk">${risk}${publish.length && q.action!=="pause" ?
          `<strong>${queueNumbers(publish)} 已保留经批准的补丁，正式环境调度后可能直接发布或继续写入 PR。</strong>` : ""}</div>
        ${blocked?`<p class="gq-error">${blocked}</p>`:""}
        <div class="gq-footer"><button id="goal-queue-back" class="btn" type="button">返回修改</button>
          <button id="goal-queue-confirm" type="button" class="btn primary" aria-describedby="goal-queue-risk" ${blocked || !included.length?"disabled":""}>确认${label} ${included.length} 项</button></div>`;
    }
    const milestones=new Set(rows.map(r=>r.task.milestone).filter(Boolean));
    return `<div class="gq-fields">
        <label>队列操作<select id="goal-queue-action">${Object.entries(queueActions).map(([a,name])=>
          `<option value="${a}" ${q.action===a?"selected":""}>${name} · ${rows.filter(r=>queueStep(r.task,a)).length} 项</option>`).join("")}</select></label>
        <label>里程碑<select id="goal-queue-milestone"><option value="">全部步骤</option>${[...milestones].map(name=>
          `<option value="${escape(name)}" ${name===q.milestone?"selected":""}>${escape(name)}</option>`).join("")}</select></label>
      </div>
      <div class="gq-buttons">
        <button id="goal-queue-select" type="button" class="btn" ${group.every(r=>r.selected)?"disabled":""}>加选${q.milestone?"本组":"全部"}可用项（${group.length}）</button>
        <button id="goal-queue-clear" type="button" class="plain" ${q.chosen.size?"":"disabled"}>清空选择</button>
      </div>
      <div class="gq-list" id="goal-queue-list" tabindex="0" role="group" aria-label="按原计划编号选择排队步骤">${rows.map(r=>
        `<label class="${r.eligible?"":"gq-muted"}"><input type="checkbox" id="goal-queue-step-${r.n}" data-goal-queue-step="${r.n}" value="${escape(r.task.id)}"
          ${r.selected?"checked":""} ${r.eligible || r.selected?"":"disabled"}>${rowLabel(r)}${r.eligible?"":"<small>不适用</small>"}</label>`).join("")}</div>
      <p>${scope}${note}</p>
      ${blocked?`<p class="gq-error">${blocked}</p>`:""}
      <div class="gq-footer"><span role="status" id="goal-queue-count">${summary}${excluded.length ?
        `<strong>已排除不适用的 ${queueNumbers(excluded)}，保留原勾选。</strong>`:""}</span>
        <button id="goal-queue-preview" type="button" class="btn primary" ${blocked || !included.length?"disabled":""}>核对步骤</button></div>`;
  }

  function drawQueue(focus, scroll) {
    const box=byId("goal-queue-box"), g=queueGoal();
    if (queueEdit?.goal!==selected) queueEdit=undefined;
    if (queueResult?.goal!==selected) queueResult=undefined;
    if (!operate()) queueEdit=queueResult=undefined;
    if (!box || !g || g.summary) return;
    const previous=box.contains(document.activeElement) ? document.activeElement : null;
    const top=scroll ?? byId("goal-queue-list")?.scrollTop ?? 0;
    const available=queueAvailable(g);
    const q=queueEdit;
    if (q && (!available || q.stamp!==queueStamp(g))) q.stale=true;
    const pending=queuePending && q===queuePending;
    const message=pending ? "正在提交，请勿重复操作。" :
      q?.stale ? "排队状态已变化。原选择未提交，请重新读取后再勾选。" : queueResult?.message;
    const canOpen=available && !queueResult?.blocked && !queuePending && !q?.stale;
    const expanded=!!q && !q.collapsed;
    const reload=(q?.stale || queueResult?.blocked) && !queuePending && available;
    box.innerHTML=`${canOpen?`<button type="button" id="goal-queue-open" class="btn" aria-expanded="${expanded}" aria-controls="goal-queue">
        ${expanded?"收起排队管理":"管理排队步骤"}</button>`:""}
      ${message?`<p tabindex="-1" role="status" id="goal-queue-status" class="${q?.stale || queueResult?.blocked?"gq-error":""}">${escape(message)}</p>`:""}
      ${reload?'<button id="goal-queue-reload" class="btn" type="button">重新读取并重选</button>':""}
      ${canOpen?`<section id="goal-queue" aria-label="管理排队步骤" ${expanded?"":"hidden"}>${expanded?queuePanel(g,q):""}</section>`:""}`;
    if (byId("goal-queue-list")) byId("goal-queue-list").scrollTop=top;
    const target=byId(focus || previous?.id);
    if (focus || previous) {
      const next=target && !target.disabled ? target :
        byId("goal-queue-status") || byId("goal-queue-open") || byId("goal-selected");
      next?.focus({preventScroll:true});
      if (focus) next?.scrollIntoView({block:"nearest"});
    }
  }

  function currentQueue() {
    const q=queueEdit, g=queueGoal();
    return !queuePending && dialog.open && form.hidden && q && !q.stale && !q.collapsed && q.goal===selected &&
      queueAvailable(g) && q.stamp===queueStamp(g) ? q : undefined;
  }
  content.onchange=event=>{
    const target=event.target;
    if (!target.closest("#goal-queue")) return;
    const q=currentQueue(), g=queueGoal();
    if (!q || q.review) return drawQueue();
    if (target.id==="goal-queue-action" && Object.hasOwn(queueActions,target.value)) q.action=target.value;
    else if (target.id==="goal-queue-milestone") q.milestone=target.value;
    else if (target.hasAttribute("data-goal-queue-step")) {
      const task=g.steps[Number(target.dataset.goalQueueStep)-1];
      if (task?.id===target.value) {
        if (!target.checked) q.chosen.delete(task.id);
        else if (queueStep(task,q.action)) q.chosen.add(task.id);
      }
    }
    drawQueue();
  };

  async function submitQueue(q,ids) {
    const goal=q.goal, revision=queueGoal().queue_revision;
    queuePending=q;
    drawQueue("goal-queue-status");
    let outcome;
    try {
      const response=await window.pilotAPI("goals/queue",{goal_id:goal,revision,action:q.action,ids});
      if (response?.updated!==ids.length || typeof response.message!=="string" || !response.message.trim()) {
        throw new Error("未收到完整的更新结果");
      }
      outcome={goal,message:response.message};
    } catch (error) {
      const reason=error.status===409 ? "排队状态已变化，请重新读取并核对。" :
        error.status===403 ? "当前权限不足，请刷新并核对操作权限。" :
        "操作结果未确认。请先刷新并核对任务状态，避免重复提交。";
      outcome={goal,message:reason,blocked:true};
    }
    // A page or session change invalidates the completion, not the write.
    if (queuePending!==q) return;
    queuePending=undefined;
    const same=dialog.open && form.hidden && queueEdit===q && goal===selected && operate();
    if (same) {
      queueEdit=undefined;
      queueResult=outcome;
      cancelBoardRequest();
      boardCache=undefined;
      drawQueue();
      void load(true);
    } else drawQueue();
    // A failed dashboard read must never be reported as a failed POST.
    try { await window.refreshPilot(); } catch { /* The goal refresh is independent. */ }
  }

  async function queueClick(id) {
    taskChoice++;
    const g=queueGoal();
    if (!dialog.open || !form.hidden || queuePending || !queueAvailable(g)) return drawQueue();
    if (id==="goal-queue-reload") {
      const marker=queueResult={goal:g.id,message:"正在重新读取排队步骤…",blocked:true};
      queueEdit=undefined;
      cancelBoardRequest();
      boardCache=undefined;
      drawQueue("goal-queue-status");
      await load(true);
      if (queueResult!==marker || selected!==g.id || !dialog.open || !form.hidden) return;
      queueResult=undefined;
      if (queueAvailable(queueGoal())) queueEdit=newQueue(queueGoal());
      return drawQueue(queueEdit?"goal-queue-action":"goal-selected",0);
    }
    if (id==="goal-queue-open" && !queueResult?.blocked && !queueEdit?.stale) {
      queueResult=undefined;
      if (queueEdit && !queueEdit.collapsed) {
        if (!queueEdit.review) queueEdit.top=byId("goal-queue-list").scrollTop;
        queueEdit.review=false;
        queueEdit.collapsed=true;
        return drawQueue("goal-queue-open");
      }
      queueEdit ??= newQueue(g);
      queueEdit.collapsed=false;
      return drawQueue("goal-queue-action",queueEdit.top);
    }
    const q=currentQueue();
    if (!q) return drawQueue();
    const eligible=queueRows(g,q).filter(r=>r.eligible);
    if (q.review) {
      if (id==="goal-queue-back") {
        q.review=false;
        return drawQueue("goal-queue-preview",q.top);
      }
      const ids=eligible.filter(r=>r.selected).map(r=>r.task.id);
      if (id==="goal-queue-confirm" && !queueBlock(q.action) && ids.length) return submitQueue(q,ids);
      return;
    }
    if (id==="goal-queue-clear") q.chosen.clear();
    else if (id==="goal-queue-select") {
      for (const {task} of eligible) if (!q.milestone || q.milestone===task.milestone) q.chosen.add(task.id);
    } else if (id==="goal-queue-preview" && !queueBlock(q.action) && eligible.some(r=>r.selected)) {
      q.top=byId("goal-queue-list").scrollTop;
      q.review=true;
      return drawQueue("goal-queue-review",0);
    }
    drawQueue("goal-queue-list");
  }

  window.addEventListener("forgepilot:restore",()=>{if (dialog.open && form.hidden) drawQueue();});

  function detail(g) {
    const count = g.steps.length, done = g.completed === count;
    const milestoneCounts = new Map();
    const demo = board.mode === "demo";
    const plan = dependencyPlan(g.steps);
    const canLayer = plan && plan.layers.length>1;
    const rows = g.steps.map((task, i) => {
      const node = plan?.nodes[i], n = i+1;
      const finished = task.completed ?? (task.status === "merged" || demo && task.status === "pr_open");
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
        node?.roots.includes(n) ? "受阻源" : "",
        Array.isArray(task.depends_on) && task.depends_on.length ? "依赖 " + task.depends_on.map(n=>"#"+n).join("、") : "无依赖"
      ].filter(Boolean);
      return `<div class="goal-node"><button class="goal-task" type="button" id="goal-step-${n}" data-goal-task="${escape(task.id)}">
        <span class="goal-number">${String(n).padStart(2,"0")}</span>
        <span><strong>${escape(task.title)}</strong><small>${escape(meta.join(" · "))}</small></span>
        <span class="goal-state ${finished?"complete":task.blocked?"blocked":task.waiting?"waiting":""}">${escape(label)}</span>
        ${icon("right")}</button>
        ${node ? references(plan,n,"waiting","仍在等待",node.waiting) +
          references(plan,n,"roots","受阻源",node.roots.filter(source=>source!==n)) : ""}
      </div>`;
    });
    const view = canLayer && layered ? plan.layers.map((layer,i)=>`<section class="goal-layer" data-goal-layer="${i+1}">
      <h4>第 ${i+1} 层 <small>${layer.length} 个步骤</small></h4>
      <div class="goal-task-list">${layer.map(node=>rows[node.n-1]).join("")}</div></section>`).join("") :
      `<div class="goal-task-list">${rows.join("")}</div>`;
    const milestones = Array.from(milestoneCounts, ([name, items]) =>
      `<span>${escape(name)} <b>${items.done}/${items.count}</b></span>`).join("");
    return `<section id="goal-selected" tabindex="-1" aria-labelledby="goal-selected-title">
      <div class="goal-caption"><h3 id="goal-selected-title">${escape(g.title)}</h3><strong>${Math.floor(g.completed*100/count)}%</strong></div>
      <small>${escape(g.repo)} · ${escape(g.base)} · ${new Date(g.created_at).toLocaleDateString("zh-CN")}</small>
      ${g.description ? `<p class="goal-description">${escape(g.description)}</p>` : ""}
      <progress max="${count}" value="${g.completed}" aria-label="目标进度"></progress>
      <div class="goal-caption"><small>${g.completed}/${count} 完成 · ${g.blocked} 受阻 · ${g.waiting} 等待依赖</small>
        <small>费用 ${escape(money(g.cost_usd))}</small>
        <button type="button" class="plain" id="goal-usage">查看 Token 用量</button></div>
      ${milestones ? `<div class="goal-milestones">${milestones}</div>` : ""}
      ${g.disabled && !done ? '<p class="goal-warning">仓库已停用、已移除或目标分支已变更，请检查设置。</p>' : ""}
      ${guide(plan)}
      <div id="goal-queue-box"></div>
      ${canLayer ? `<div id="goal-layout" role="group" aria-label="任务排列方式">
        <button type="button" id="goal-by-list" aria-controls="goal-tasks" aria-pressed="${!layered}">编号列表</button>
        <button type="button" id="goal-by-layer" aria-controls="goal-tasks" aria-pressed="${layered}">依赖分层</button>
      </div>` : ""}
      ${canLayer && layered ? '<p class="goal-help">按前置依赖分层，保留原编号。同层步骤没有相互依赖，实际执行时间由调度决定。</p>' : ""}
      <div id="goal-tasks">${view}</div>
      ${g.blocked ? '<p class="goal-help">查看受阻源的任务详情，核对失败或取消原因。已关闭且未合并的 PR 不会解锁后续任务。</p>' : ""}
      <p class="goal-help">${demo ? "本地演示使用固定补丁，演示草稿就绪即解锁后续任务。" : "仅在前置 PR 均合并后解锁。打开任务可查看执行记录、处理审批和同步 PR。"}</p>
    </section>`;
  }
  function resetFilters() {
    query.value=stateFilter.value=repoFilter.value="";
    pageStart=0;
  }
  function cancelBoardRequest() {
    clearTimeout(focusTimer);
    boardRequest?.abort();
    boardRequest=undefined;
    serial++;
    loading=byId("goal-refresh").disabled=false;
  }
  function clearBoard() {
    queueEdit=queueResult=undefined;
    cancelBoardRequest();
    board=lastRender=boardCache=undefined;
    taskChoice++;
    filters.hidden=true;
    repoFilter.replaceChildren();
    goalCount.textContent="";
    content.replaceChildren();
    byId("goal-count").textContent=byId("goal-summary").textContent="";
    byId("goal-new").disabled=true;
    byId("goal-recover").hidden=ai("history-toggle").hidden=true;
    closeHistory();
  }
  function syncRepos(goals,original=repoFilter.value) {
    // Visible historical goals can belong to a disabled repository. Never
    // expose this list in the repository selector used for creation.
    const repos=[...new Set(goals.map(g=>g.repo))].sort();
    const missing=original && !repos.includes(original);
    if (missing) repos.push("unavailable");
    if (repoFilter.length!==repos.length+1 || repos.some((r,i)=>repoFilter.options[i+1].value!==r)) {
      repoFilter.replaceChildren(new Option("全部仓库",""),...repos.map(r=>
        new Option(r==="unavailable"?"原仓库已不可用":r,r)));
    }
    repoFilter.value=missing?"unavailable":original;
  }
  const normalizeSearch=s=>s.normalize("NFC").toLowerCase();
  function matchesGoal(g,term) {
    const matches=s=>s && normalizeSearch(s).includes(term);
    return !term || matches(g.title) || matches(g.repo) || g.steps.some(s=>matches(s.title) || matches(s.milestone));
  }
  function filteredPage(goals, move) {
    const repo=repoFilter.value, phase=stateFilter.value;
    const term=normalizeSearch(query.value.trim());
    const rows=goals.filter(g=>{
      if (repo && g.repo!==repo) return false;
      const done=g.completed===g.steps.length;
      if (phase==="active" && done || phase==="done" && !done || phase==="blocked" && !g.blocked) return false;
      return matchesGoal(g,term);
    });
    // Keep the selected goal visible when a refresh inserts a newer goal.
    const index=rows.findIndex(g=>g.id===selected);
    if (move) pageStart+=move*pageSize;
    else if (index>=0) pageStart=Math.floor(index/pageSize)*pageSize;
    const last=Math.max(0,Math.ceil(rows.length/pageSize)-1)*pageSize;
    pageStart=Math.max(0,Math.min(last,pageStart));
    const page=rows.slice(pageStart,pageStart+pageSize);
    filters.hidden=!goals.length && !term && !repo && !phase;
    clearFilter.disabled=!query.value && !repo && !phase;
    const count=last ? `${pageStart+1}–${pageStart+page.length} / ${rows.length} 个目标` :
      term || repo || phase ? `匹配 ${rows.length} 个目标` : `共 ${rows.length} 个目标`;
    if (goalCount.textContent!==count) goalCount.textContent=count;
    prevPage.hidden=nextPage.hidden=!last;
    prevPage.disabled=!pageStart;
    nextPage.disabled=pageStart===last;
    return page;
  }
  function updateFilter() {
    usageReturn=undefined;
    taskChoice++;
    pageStart=0;
    selected=undefined;
    render();
  }
  query.oninput=repoFilter.onchange=stateFilter.onchange=updateFilter;
  clearFilter.onclick=()=>{
    resetFilters();
    updateFilter();
    query.focus({preventScroll:true});
  };
  for (const [button,move] of [[prevPage,-1],[nextPage,1]]) button.onclick=()=>{
    usageReturn=undefined;
    taskChoice++;
    render(move);
    const first=content.querySelector("[data-goal-id]");
    first?.focus({preventScroll:true});
    first?.scrollIntoView({block:"nearest"});
  };
  function render(move=0) {
    if (!board || !form.hidden) return;
    ai("history-toggle").hidden=!canPlan();
    if (ai("history-toggle").hidden) closeHistory();
    const {goals,storage_fault,remaining,repositories,paused} = board;
    byId("goal-count").textContent = goals.length + " 个目标";
    byId("goal-new").hidden = !operate();
    byId("goal-recover").hidden = !boardCache || !canRecover();
    byId("goal-new").disabled = !boardCache || storage_fault || !remaining || !repositories.length;
    byId("goal-summary").textContent = (board.mode === "demo" ? "本地演示" : "正式环境") + " · 今日还可创建 " + remaining + " 个任务";
    status(storage_fault ? "存储异常，暂时无法创建任务。" : !repositories.length ? "没有启用的仓库，请先检查系统设置。" :
      !remaining ? "今日任务额度已用完，UTC 零点重置。" : paused ? "调度已暂停，新建的任务会保留在队列中。" : "");
    const page=filteredPage(goals,move);
    const active = page.find(g => g.id === selected) || (!usageReturn && page[0]);
    // Never silently open a different plan on return, including after a
    // poll changes which goals match the previous progress filter.
    if (usageReturn && !active) {
      if (lastRender!=="unavailable") {
        lastRender="unavailable";
        content.innerHTML=`<section class="goal-empty">${icon("tasks")}<h3>原目标已不可见或不符合当前筛选</h3>
          <button type="button" class="btn" id="goal-reselect">清空筛选并重新选择</button></section>`;
      }
      return;
    }
    selected = active?.id;
    // Large boards include one complete plan. Cancel earlier reads even
    // when the user switches back to the already expanded goal.
    if (boardRequest && boardRequest.goal!==selected) cancelBoardRequest();
    clearTimeout(focusTimer);
    if (active?.summary && !loading) {
      focusTimer=setTimeout(()=>load(),120);
    }
    if (queueEdit?.goal!==selected) queueEdit=undefined;
    if (queueResult?.goal!==selected) queueResult=undefined;
    const key = JSON.stringify([active,board.mode,layered,filters.hidden,operate(),!!boardCache,storage_fault,paused,page.map(g=>
      [g.id,g.repo,g.title,g.steps.length,g.completed,g.blocked])]);
    if (key === lastRender) {
      if (queueResult) drawQueue();
      return;
    }
    lastRender = key;
    if (!active) {
      content.innerHTML = !filters.hidden ? `<section class="goal-empty">${icon("tasks")}<h3>没有符合条件的目标</h3>
        <p>请更换关键词、选择其他仓库或清空筛选。</p></section>` :
        `<section class="goal-empty">${icon("tasks")}<h3>尚无长期目标</h3>
        <p>把一项需求分成多个任务，为任务指定里程碑和依赖关系。<br>独立任务可以并行，依赖任务将按顺序执行。</p></section>`;
      return;
    }
    const focus = content.contains(document.activeElement) ? document.activeElement : null;
    const row = focus?.closest(".goal-node")?.querySelector("[data-goal-task]");
    const queueTop=byId("goal-queue-list")?.scrollTop;
    const list = page.map(g=>`<button data-goal-id="${escape(g.id)}" aria-pressed="${selected===g.id}" type="button">
      <strong>${escape(g.title)}</strong><small>${escape(g.repo)}</small>
      <progress max="${g.steps.length}" value="${g.completed}" aria-label="完成任务数"></progress>
      <small>${g.completed} / ${g.steps.length} 完成${g.blocked?" · "+g.blocked+" 受阻":""}</small></button>`).join("");
    const panel=active.summary ?
      `<section id="goal-selected" tabindex="-1" aria-busy="true" aria-labelledby="goal-selected-title">
        <h3 id="goal-selected-title">${escape(active.title)}</h3>
        <p class="goal-help" role="status">正在读取目标步骤…</p></section>` : detail(active);
    content.innerHTML = `<nav aria-label="选择目标">${list}</nav>${panel}`;
    drawQueue(undefined,queueTop);
    if (focus) {
      const replacement = focus.dataset.goalId ?
        [...content.querySelectorAll("[data-goal-id]")].find(b=>b.dataset.goalId===focus.dataset.goalId) :
        byId(focus.id) || (row && byId(row.id));
      (replacement || byId("goal-selected")).focus({preventScroll:true});
    }
  }
  async function load(force=false) {
    if (!dialog.open || loading || saving || !form.hidden) return;
    clearTimeout(focusTimer);
    const request = ++serial;
    const controller=new AbortController();
    boardRequest={goal:selected,abort:()=>controller.abort()};
    loading = true;
    byId("goal-refresh").disabled = true;
    try {
      const focus=selected && (!board || board.goals.length>pageSize) ? selected : "";
      const path="goals?view=summary"+(focus?"&focus="+encodeURIComponent(focus):"");
      const cache=!force && boardCache?.path===path ? boardCache : undefined;
      const next=await resource(path,undefined,controller.signal,cache);
      if (request !== serial || !dialog.open || !form.hidden) return;
      if (next.data===board && boardCache) {
        if (!operate() && byId("goal-queue-box")?.childElementCount) drawQueue();
        return;
      }
      const rows=next.data.goals;
      const chosen=rows.find(g=>g.id===focus) || rows[0];
      if (chosen?.summary) throw new Error("未收到所选目标的完整步骤。");
      boardCache={...next,path};
      board=next.data;
      const origin=usageReturn?.origin;
      if (origin && origin.session===sessionID && chosen?.id===origin.id && chosen.repo===origin.repo) {
        // Path restrictions can hide the original title or milestone
        // without changing the goal ID or the repository grant.
        query.value=chosen.base && matchesGoal(chosen,normalizeSearch(origin.query.trim())) ? origin.query : "";
        stateFilter.value=origin.phase;
        layered=origin.layered;
        syncRepos(board.goals,origin.filter);
      } else syncRepos(board.goals);
      if (usageReturn) usageReturn.origin=undefined;
      explain("");
      boardRequest=undefined;
      loading=false;
      render();
    } catch (error) {
      if (request === serial && dialog.open && form.hidden) {
        const prior=queueResult?.message || (queuePending ? "排队操作可能已经提交，请先核对结果。" :
          queueEdit ? "目标同步中断，请重新核对排队步骤。" : "");
        clearBoard();
        if (!prior) resetFilters();
        status("");
        explain(prior+"目标同步失败，请刷新重试。" + error.message);
      }
    } finally {
      if (request === serial) {
        boardRequest=undefined;
        loading=byId("goal-refresh").disabled=false;
      }
    }
  }

  function fields(node) {
    const find = key => node.querySelector("[data-goal-"+key+"]");
    return {title:find("title"),description:find("description"),milestone:find("milestone"),priority:find("priority")};
  }
  function dependencies() {
    invalidateEstimate();
    const nodes = [...steps.children];
    const titles = nodes.map(node=>{
      const title=fields(node).title;
      return title.hasAttribute("aria-invalid") ? "任务名称过长" : escape(title.value.trim() || "未命名任务");
    });
    for (const [idx, node] of nodes.entries()) {
      const zone = node.querySelector(".goal-deps");
      const chosen = new Set([...zone.querySelectorAll("input:checked")].map(c=>c.value));
      node.querySelector("legend").textContent = "任务 " + (idx+1);
      node.querySelector("[data-goal-remove]").hidden = nodes.length === 1;
      zone.hidden = !idx;
      zone.innerHTML = idx ? "<span>等待以下任务完成</span>" + nodes.slice(0,idx).map((parent,i) =>
        `<label><input type="checkbox" data-goal-dependency value="${parent.dataset.step}" ${chosen.has(parent.dataset.step)?"checked":""}>
          <span>#${i+1} ${titles[i]}</span></label>`).join("") : "";
    }
    const limit = Math.min(board.remaining,board.max_tasks);
    byId("goal-count-steps").textContent = nodes.length + " / " + limit;
    byId("goal-add").disabled = nodes.length >= limit;
    planSelection();
  }
  function addStep(update=true) {
    if (steps.children.length >= Math.min(board.remaining,board.max_tasks)) return;
    const node = document.createElement("fieldset");
    node.dataset.step = String(++counter);
    node.innerHTML = `<legend></legend>
      <button type="button" data-goal-remove class="plain" aria-label="移除任务">移除</button>
      <div class="goal-fields">
        ${textField("title","任务名称","明确一个可独立验收的改动",node.dataset.step)}
        ${textField("milestone","里程碑（可选）","例如，第一阶段",node.dataset.step)}
      </div>
      ${textField("description","任务描述（可选）","本次范围、测试用例或验收要求",node.dataset.step)}
      <label class="goal-priority"><input type="checkbox" data-goal-priority> 优先调度</label>
      <div class="goal-deps"></div>`;
    steps.append(node);
    if(update) dependencies();
    return node;
  }
  // Keep each base with the option the user opened. A refresh of the
  // dashboard or a retry must never silently retarget the draft.
  const repoSelect=byId("goal-repo"), checkBase=byId("goal-base-refresh");
  const draftBase=()=>repoSelect.selectedOptions[0]?.dataset.base;
  function showBase(checked=false) {
    const base=draftBase();
    byId("goal-base").textContent=base ? "基准分支 "+base+(checked?" · 已核对":"") : "未获取基准分支";
  }
  repoSelect.addEventListener("input",()=>showBase());
  checkBase.onclick=async()=>{
    if (!dialog.open || lookupOnly || saving || planning || form.hidden || !operate() || checkBase.disabled) return;
    const option=repoSelect.selectedOptions[0], ticket=serial;
    const current=()=>ticket===serial && dialog.open && !form.hidden && !saving && !planning &&
      operate() && option===repoSelect.selectedOptions[0];
    const request=new AbortController();
    baseRequest=request;
    checkBase.disabled=true;
    try {
      const {data}=await resource("goals?view=summary",undefined,request.signal);
      if (!current()) return;
      const fresh=data.repository_bases?.[option.value];
      if (typeof fresh!=="string" || !fresh || !data.repositories.includes(option.value) || data.mode!==board.mode) {
        return explain("暂时无法核对基准分支，请检查仓库权限、部署版本和运行模式。");
      }
      if (fresh!==draftBase()) {
        if (!window.confirm("将 "+option.value+" 的基准分支从 "+(draftBase() || "未知")+" 改为 "+fresh+"？\n请先确认原分支没有重复任务。将保留已编辑的任务，清除未填入的建议与预览。此操作不会提交。")) return;
        option.dataset.base=fresh;
        invalidateEstimate();
        index.reset();
        clearPlan();
        clearPreview();
      }
      showBase(true);
      explain("");
    } catch(error) {
      if (current()) explain(error.message);
    } finally {
      if(baseRequest===request) {
        baseRequest=undefined;
        checkBase.disabled=!!planning;
      }
    }
  };
  function start(recover=false) {
    if (!board || !operate() || saving || !form.hidden) return;
    if (recover ? !canRecover() || byId("goal-recover").hidden : byId("goal-new").disabled) return;
    queueEdit=queueResult=undefined;
    setLookupOnly(recover);
    clearEstimate();
    taskChoice++;
    closeHistory();
    cancelBoardRequest();
    form.reset();
    index.reset();
    clearPlan();
    ai().open=recover;
    ai().hidden=!canPlan();
    clearPreview();
    byId("goal-import").open=false;
    repoSelect.replaceChildren(...board.repositories.map(r=>{
      const option=new Option(r,r), base=board.repository_bases?.[r];
      if (typeof base==="string") option.dataset.base=base;
      return option;
    }));
    showBase();
    byId("goal-browser").hidden = true;
    byId("goal-heading").textContent = recover?"找回规划草稿":"新建长期目标";
    byId("goal-count").textContent = "";
    explain("");
    form.hidden = false;
    steps.replaceChildren();
    if (!recover) addStep();
    refreshLengths(form);
    dirty = false;
    byId("goal-guidance").textContent = board.mode === "demo" ?
      "本地演示使用固定补丁，不会写入 GitHub。目标和任务将一起保存。" :
      "每项任务各占用一个今日任务名额，可能产生模型费用并创建草稿 PR。所有依赖 PR 合并后，后续任务才会执行。";
    form.querySelector(".body").scrollTop = 0;
    byId("goal-title").focus();
  }
  function back(nextID) {
    baseRequest?.abort();
    baseRequest=undefined;
    setLookupOnly(false);
    clearEstimate();
    index.reset();
    clearPlan();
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
      usageReturn=undefined;
      clearBoard();
      resetFilters();
      selected = nextID;
      byId("goal-new").disabled = true;
      status("目标已保存，正在同步进度…");
    } else {
      // Polling stopped while the draft was open. Keep the visible filters
      // but recheck the full quota before offering creation or recovery.
      boardCache=undefined;
      render();
    }
    load(true);
  }
  form.oninput = event => {
    if (event.target.hasAttribute("data-goal-limit")) showLength(event.target);
    if (lookupOnly || event.target.id==="goal-index-q") return;
    dirty = true;
    if (steps.contains(event.target) || event.target.matches("[data-goal-limit],#goal-repo")) invalidateEstimate();
    if (event.target.hasAttribute("data-goal-title")) dependencies();
    else if (steps.contains(event.target)) planSelection();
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
  function updateCreation(active=!!planning) {
    const busy=lookupOnly || saving || active || !!estimate?.controller;
    byId("goal-submit").disabled=busy || !!estimate && !estimate.previewID;
    byId("goal-submit").textContent=estimate?.existing?"查看已有目标":"创建目标并排队";
    estimateEl().disabled=busy;
    estimateEl().textContent=estimate?.controller?"正在试算…":estimate?"重新试算":"试算首轮预留";
    estimateEl("exit").hidden=!estimate;
    estimateEl("exit").disabled=saving;
    estimateEl("help").textContent=estimate?
      "只核对已填入的任务，不调用模型，不占用额度。退出试算后可直接创建，不再核对本次报价。":
      "仅试算已填入的任务，不调用模型，不占用额度。也可直接创建。";
  }
  function estimateNote(message,problem=false) {
    const note=estimateEl("note");
    note.textContent=message;
    note.hidden=!message;
    note.classList.toggle("ge-warning",problem);
  }
  function clearEstimate(message="") {
    estimate?.controller?.abort();
    estimate=message?{}:undefined;
    estimateEl("result").hidden=true;
    for (const key of ["total","remaining","blocked","rows","scope"]) estimateEl(key).replaceChildren();
    estimateNote(message,!!message);
    updateCreation();
  }
  function invalidateEstimate() {
    if (estimate?.signature) clearEstimate("目标或任务已修改，请重新试算。");
  }
  estimateEl("exit").onclick=()=>{
    if (saving || !estimate) return;
    clearEstimate();
    explain("");
    estimateEl().focus();
  };
  const canCreate=()=>dialog.open && !lookupOnly && !form.hidden && !saving && !planning && board && operate();
  const fitsGoal=payload=>new TextEncoder().encode(JSON.stringify(payload)).length<=128*1024;
  const sizeError="计划总长度超过 128 KiB，请缩短说明或减少任务。";
  function draftPayload() {
    const nodes = [...steps.children];
    return {
      expected_base:draftBase(),
      title:byId("goal-title").value.trim(), repo:repoSelect.value,description:byId("goal-description").value.trim(),
      steps:nodes.map(node=>{
        const f = fields(node);
        return {title:f.title.value.trim(),description:f.description.value.trim(),milestone:f.milestone.value.trim(),priority:f.priority.checked,
          depends_on:[...node.querySelectorAll("[data-goal-dependency]:checked")].map(c=>nodes.findIndex(n=>n.dataset.step===c.value)+1)};
      })
    };
  }
  function checkedDraft() {
    explain("");
    refreshLengths(form);
    const invalid=form.querySelector("[data-goal-limit][aria-invalid=true]");
    if (invalid) {
      invalid.focus({preventScroll:true});
      invalid.scrollIntoView({block:"center",inline:"nearest"});
      return;
    }
    const payload=draftPayload();
    const issue=!payload.expected_base?"无法确定基准分支，请先核对分支或更新控制面后重新加载。":
      !payload.title || !payload.steps.length || payload.steps.some(s=>!s.title)?"请填写目标和每项任务的名称。":
      !fitsGoal(payload)?sizeError:"";
    if (!issue) return payload;
    explain(issue);
    byId("goal-error").scrollIntoView({block:"nearest"});
  }
  const matchesDraft=(q,payload)=>q.session===sessionID && q.identity===accessIdentity &&
    q.signature===JSON.stringify(payload);
  function validEstimate(data,payload) {
    const count=n=>Number.isSafeInteger(n) && n>=0;
    const amount=n=>Number.isFinite(n) && n>=0;
    if (!["live","demo"].includes(data?.mode) || data.mode!==board.mode || data.base!==payload.expected_base ||
        typeof data.day!=="string" || !/^\d{4}-\d\d-\d\d$/.test(data.day) || data.day.startsWith("0000") ||
        !Number.isFinite(Date.parse(data.day)) || new Date(data.day).toISOString().slice(0,10)!==data.day ||
        !count(data.remaining) || !count(data.blocked) || !amount(data.attempt_usd) ||
        typeof data.preview_id!=="string" || !/^[a-f0-9]{64}$/.test(data.preview_id) ||
        typeof data.existing!=="boolean" || !Array.isArray(data.steps) ||
        data.steps.length!==(data.existing?0:payload.steps.length)) return false;
    let total=0,blocked=0;
    for (const [i,row] of data.steps.entries()) {
      if (row?.step!==i+1 || !amount(row.attempt_usd) || !count(row.route) ||
          (row.complexity!==undefined && (typeof row.complexity!=="string" || !Object.hasOwn(window.ForgeAgents.complexities,row.complexity))) ||
          (row.max_attempt_usd!==undefined && !amount(row.max_attempt_usd)) ||
          (row.matched_route!==undefined && !count(row.matched_route)) ||
          (row.max_attempt_usd>0 && !!row.blocked!==(row.attempt_usd>row.max_attempt_usd)) ||
          (row.blocked!==undefined && typeof row.blocked!=="boolean")) return false;
      if (row.blocked) blocked++;
      total+=row.attempt_usd;
    }
    // The engine adds the nonnegative quotes with compensation.
    return blocked===data.blocked && Number.isFinite(total) &&
      Math.abs(total-data.attempt_usd)<=total*Number.EPSILON*data.steps.length;
  }
  function showEstimate(data,payload) {
    const short=data.steps.length>data.remaining;
    const problems=[];
    if (data.blocked) problems.push(data.blocked+" 个步骤路由超限");
    if (short) problems.push("今日任务名额不足");
    if (!fitsGoal({...payload,preview_id:data.preview_id})) problems.push(sizeError);
    const message=problems.length?problems.join("，")+" 请调整后重新试算。":
      data.existing?"目标已存在，提交将返回原目标，不新增任务。":"试算完成，可按本次结果提交。";
    estimateNote(message,!!problems.length);
    estimateEl("total").textContent=planMoney(data.attempt_usd);
    estimateEl("remaining").textContent=data.remaining;
    estimateEl("blocked").textContent=data.blocked;
    estimateEl("scope").textContent=data.day+" UTC · 基准分支 "+data.base+"。"+
      (data.existing?"":data.mode==="demo"?"演示环境不产生模型费用。":
        (data.blocked?"合计包含超限步骤。":"")+"只估算首轮，重试和返修另计。不冻结额度，实际预留以派发时为准。");
    estimateEl("rows").replaceChildren(...data.steps.map(row=>{
      const li=document.createElement("li"),title=document.createElement("strong");
      const cost=document.createElement("span"),details=document.createElement("small");
      li.dataset.goalStep=row.step;
      title.textContent="#"+row.step+" "+payload.steps[row.step-1].title;
      cost.textContent=planMoney(row.attempt_usd);
      details.textContent=(row.blocked?"路由超限 · ":"")+window.ForgeAgents.describeRoute(row,planMoney);
      if (row.blocked) details.className="ge-warning";
      li.append(title,cost,details);
      return li;
    }));
    estimateEl("result").hidden=false;
    if (!problems.length) {
      estimate.previewID=data.preview_id;
      estimate.existing=data.existing;
    }
  }
  estimateEl().onclick=async()=>{
    if (!canCreate() || estimate?.controller) return;
    const payload=checkedDraft();
    if (!payload) return invalidateEstimate();
    clearEstimate();
    const q=estimate={signature:JSON.stringify(payload),session:sessionID,identity:accessIdentity,controller:new AbortController()};
    estimateNote("正在核对首轮预留和任务名额…");
    updateCreation();
    try {
      const data=await window.pilotAPI("goals/estimate",payload,q.controller.signal);
      if (estimate!==q || !dialog.open || form.hidden) return;
      if (!operate() || !matchesDraft(q,draftPayload())) return invalidateEstimate();
      if (!validEstimate(data,payload)) throw new Error("试算结果与当前草稿不符。");
      showEstimate(data,payload);
    } catch (error) {
      if (estimate!==q) return;
      clearEstimate(error.message+" 请重新试算。");
    } finally {
      if (estimate===q) {
        q.controller=undefined;
        updateCreation();
      }
    }
    if (document.activeElement===document.body) estimateEl().focus({preventScroll:true});
    if (document.activeElement===estimateEl()) estimateEl("note").scrollIntoView({block:"nearest"});
  };
  form.onsubmit = async event => {
    event.preventDefault();
    if (!canCreate() || estimate && !estimate.previewID) return;
    const payload=checkedDraft();
    if (!payload) return invalidateEstimate();
    if (estimate) {
      if (!matchesDraft(estimate,payload)) return invalidateEstimate();
      payload.preview_id=estimate.previewID;
      if (!fitsGoal(payload)) return clearEstimate(sizeError);
    }
    if (suggestion && !window.confirm("AI 建议尚未填入。仅提交下方已编辑的任务？")) return;
    if(byId("goal-outline").value.trim() && !window.confirm("清单尚未填入任务列表。忽略清单，仅提交下方已编辑的任务？"))return;
    const target=payload.repo+" 的 "+payload.expected_base+" 分支";
    if (board.mode === "live" && !window.confirm(estimate?.existing?
      "查看 "+target+" 的已有目标？不会重复创建任务。":
      "在 "+target+"创建 "+payload.steps.length+" 个任务？执行可能产生费用并写入草稿 PR。")) return;
    const request = ++serial;
    function setSaving(on) {
      saving=on;
      byId("goal-close").disabled=byId("goal-back").disabled=on;
      updateCreation();
      form.querySelector(".body").inert=on;
    }
    setSaving(true);
    explain("");
    try {
      const result = await window.pilotAPI("goals",payload);
      if (request!==serial || !dialog.open) return;
      // The POST already committed. A failed summary refresh cannot turn
      // this draft into a second submission. back() starts a new request.
      setSaving(false);
      back(result.id);
      await window.refreshPilot();
    } catch (error) {
      if (dialog.open && !form.hidden && request===serial) {
        if (estimate) clearEstimate("提交未确认，草稿已保留。请重新试算。");
        explain(error.message);
        byId("goal-error").scrollIntoView({block:"nearest"});
      }
    } finally {
      if (request===serial) setSaving(false);
    }
  };
  content.onclick = async event => {
    const target = event.target.closest("button");
    if (!target) return;
    if (target.closest("#goal-queue-box")) return queueClick(target.id);
    if (target.id==="goal-reselect") {
      resetFilters();
      return updateFilter();
    }
    if (target.id==="goal-usage") {
      const goal=board?.goals.find(g=>g.id===selected && !g.summary);
      if (dialog.open && form.hidden && goal) {
        usageOrigin={id:selected,repo:goal.repo,session:sessionID,query:query.value,
          filter:repoFilter.value,phase:stateFilter.value,layered};
        window.ForgeNavigation.open("goals/"+selected+"/usage");
      }
      return;
    }
    if (target.id==="goal-by-layer" || target.id==="goal-by-list") {
      taskChoice++;
      layered = target.id==="goal-by-layer";
      render();
    } else if (target.dataset.goalJump) {
      taskChoice++;
      const step = byId("goal-step-"+target.dataset.goalJump);
      step?.focus({preventScroll:true});
      step?.scrollIntoView({block:"center",inline:"nearest"});
    } else if (target.dataset.goalId) {
      usageReturn=undefined;
      taskChoice++;
      selected = target.dataset.goalId;
      render();
      const panel = byId("goal-selected");
      panel.scrollIntoView({block:"start"});
      panel.focus({preventScroll:true});
    } else if (target.dataset.goalTask) {
      const id = target.dataset.goalTask, goal = selected, choice = ++taskChoice;
      // A goal poll can show a new step before the dashboard knows its ID.
      // Only wait in that case. A later click or modal supersedes this choice,
      // even if the user closes the modal before the summary arrives.
      if (!state?.tasks.some(t=>t.id===id)) {
        const supersede = event => {
          if (choice===taskChoice && event.target.closest("dialog[open]")) taskChoice++;
        };
        document.addEventListener("focusin",supersede);
        try { await window.refreshPilot(); }
        finally { document.removeEventListener("focusin",supersede); }
      }
      if (choice!==taskChoice || !dialog.open || !form.hidden || selected!==goal ||
          document.querySelector("dialog[open]") ||
          !board?.goals.find(g=>g.id===goal)?.steps.some(t=>t.id===id)) return;
      window.openPilotTask(id);
      // A poll may replace the row to which the dialog would return focus.
      const modal = byId("detail");
      if (modal.open) modal.addEventListener("close",()=>{
        // When the original opener is gone, Edge can still report the
        // dialog's close button as active during the close event.
        const focused = document.activeElement;
        if (!dialog.open || choice!==taskChoice || selected!==goal || document.querySelector("dialog[open]") ||
            (focused && focused!==document.body && !modal.contains(focused))) return;
        const button = byId(target.id);
        if (button?.dataset.goalTask===id) {
          button.focus({preventScroll:true});
          button.scrollIntoView({block:"nearest",inline:"nearest"});
        }
      },{once:true});
    }
  };
  byId("goal-new").onclick = () => start();
  byId("goal-recover").onclick = () => start(true);
  byId("goal-refresh").onclick = () => load(true);
  byId("goal-add").onclick = () => {
    const node = addStep();
    if (node) {dirty = true; fields(node).title.focus();}
  };
  byId("goal-back").onclick = () => {
    if (!saving && leaveDraft()) back();
  };
  byId("goal-close").onclick = close;
  byId("goals-open").onclick = () => {
    const id=window.ForgeNavigation?.pendingGoal?.();
    if (id) {
      selected=id;
      usageReturn={origin:usageOrigin?.id===id ? usageOrigin : undefined};
    }
    usageOrigin=undefined;
    window.ForgePages.open(dialog);
    status("正在加载目标…");
    load();
    timer = setInterval(() => { if (!document.hidden) load(); },3000);
  };
  dialog.oncancel = event => {event.preventDefault();close();};
  dialog.onclose = reset;
  // Only a direct trip to this goal's usage may carry filter text back.
  window.addEventListener("forgepilot:route",event=>{
    if (usageOrigin && event.detail.id!=="goals/"+usageOrigin.id+"/usage") usageOrigin=undefined;
  });
  window.addEventListener("pagehide",()=>{
    usageOrigin=undefined;
    if (!saving && estimate?.signature) clearEstimate("已离开目标页面，请重新试算。");
  });
  window.addEventListener("forgepilot:logout",()=>{usageOrigin=undefined;planningKeys.clear();selected=undefined; dialog.close();reset();});
  window.addEventListener("beforeunload",e=>{if(dirty){e.preventDefault();e.returnValue=true;}});
})();
