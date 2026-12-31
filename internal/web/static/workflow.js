(() => {
  "use strict";
  const limits = [
    ["retry_delay_seconds","初次重试等待",5,3600],
    ["retry_cap_seconds","最长重试等待",320,86400],
    ["scan_timeout_seconds","每轮扫描超时",180,220],
    ["poll_timeout_seconds","单个 PR 同步超时",45,120],
    ["test_timeout_seconds","单次沙箱测试超时",900,900],
    ["scan_limit","每轮新增任务上限",0,10000]
  ];
  const manual = [
    ...window.ForgeRepoPolicies.ciGates,
    ["manual_conflict","出现合并冲突"],
    ["manual_review","审查者要求修改"]
  ];
  const bytes=text=>new TextEncoder().encode(text).length;

  function mount(root, initial, onChange) {
    root.classList.add("fp-workflow");
    root.innerHTML=`
      <section><h4>运行与重试</h4>
        <p>留空采用下方默认值。退避时间逐次翻倍，达到上限后保持不变。执行时间仍受任务总超时限制。</p>
        <div class="wf-grid">${limits.map(([key,label,def,max])=>`
          <label>${label}<input type="number" min="${key==="scan_limit"?0:1}" step="1" max="${max}" data-work="${key}" placeholder="${def||"不限单次总数"}">
            <small>${def?"默认 "+def+" 秒，":"0 表示不设全局上限，"}最多 ${max} ${def?"秒":"项"}</small></label>`).join("")}
        </div>
        <p>定时扫描还受各计划的单次上限约束。全局和计划均有上限时取较小值，重复任务不占新增名额。</p>
        <label>相同补丁连续失败上限<input type="number" min="0" step="1" max="9" data-work="repeat_failure_limit" placeholder="2">
          <small>默认 2 次，可填 2–9，填 0 关闭。相同基准与补丁连续测试失败或被同一组角色退回时停止自动重试。首次失败计入次数，不增加任务重试额度。</small></label>
        <div class="wf-delay" aria-live="polite"></div>
        <div class="wf-checks">
          <label><input type="checkbox" data-work="pause_review_failure" aria-describedby="${root.id}-review-help ${root.id}-review-wait ${root.id}-review-patch">独立审查暂不可用时，暂停整单重试</label>
        </div>
        <p id="${root.id}-review-help">此开关仅适用于实仓中尚未发布 PR 且已通过沙箱测试的补丁。审查服务临时故障（HTTP 429、408、5xx 或可确认请求未送达的连接失败）时，默认重试整单，次数耗尽后才尝试保留补丁。开启后立即暂停整单重试。</p>
        <p id="${root.id}-review-wait">无论开关是否开启，独立审查等待角色或模型并发名额超时（约 30 秒）都会停止自动重试，保留符合条件的未发布补丁。若同组有明确拒绝，则按审查意见和返修策略处理。</p>
        <p id="${root.id}-review-patch">审查拒绝、结果未知或格式错误时不保留补丁。单次重审需确认费用，系统会重新测试并运行全部适用的审查角色，通过后仍须人工审批。</p>
      </section>
      <section class="wf-goal-context">
        <h4>长期目标的前置任务文件</h4>
        <label>优先选用的文件数上限
          <input type="number" min="0" max="8" step="1" inputmode="numeric" data-work="goal_context_files" placeholder="0">
          <small>仅实仓生效。留空或填 0 关闭，最多 8 个。</small>
        </label>
        <p>规划和编码时，文件相关性评分相同才优先选择已合并的直接前置任务改动过的文件。只读当前快照中仍获授权的内容，不传递历史补丁或摘要。</p>
        <p>上下文窗口保持不变，实际纳入的文件可能更少。独立审查和重审均不使用这项设置。</p>
      </section>
      <section><h4>分支与草稿 PR</h4>
        <p>分支分组只影响新任务，原有分支保持不变。不要填写密钥。</p>
        <div class="wf-grid">
          <label>分支分组<input data-work="branch_group" maxlength="48" placeholder="例如 maintenance"></label>
          <label>PR 标题前缀<input data-work="pr_title_prefix" maxlength="80" placeholder="例如 [AI]"></label>
        </div>
        <label>PR 正文附言<textarea rows="3" maxlength="4000" data-work="pr_body_suffix" placeholder="选填，可使用 Markdown"></textarea></label>
        <div class="wf-preview"></div>
      </section>
      <section><h4>需要人工跟进的情况</h4>
        <p>勾选后，遇到对应状态会停止自动返修，并将任务标为失败。你可以核对原因后手动重新执行。</p>
        <div class="wf-checks">${manual.map(([key,title])=>`<label><input type="checkbox" data-work="${key}">${title}</label>`).join("")}</div>
        <p id="${root.id}-ci-help">${window.ForgeRepoPolicies.ciHelp}</p>
        <p class="wf-ci-state" role="status"></p>
      </section>
      <p class="wf-error" role="alert" hidden></p>`;
    const fields=Array.from(root.querySelectorAll("[data-work]"));
    const get=k=>fields.find(f=>f.dataset.work===k);
    get("manual_unexplained_ci").setAttribute("aria-describedby",root.id+"-ci-help");
    let invalid;
    const getValue=()=>{
      const value={};
      for (const el of fields) {
        const key=el.dataset.work;
        if(el.type==="checkbox"){ if(el.checked) value[key]=true; }
        else if(el.value!=="") value[key]=el.type==="number"?Number(el.value):el.value;
      }
      return value;
    };
    function validate(){
      let msg="";
      invalid=null;
      for(const el of fields) el.removeAttribute("aria-invalid");
      function fail(key,message){
        if(!invalid){invalid=get(key); msg=message;}
        get(key).setAttribute("aria-invalid","true");
      }
      const v=getValue();
      const ci=root.querySelector(".wf-ci-state");
      ci.hidden=!v.manual_ci;
      ci.textContent=v.manual_ci?"任一 CI 检查失败都需人工跟进，包括有诊断的普通失败。":"";
      for(const [key,label,,max] of limits) {
        const min=key==="scan_limit"?0:1;
        if(get(key).validity.badInput || key in v && (!Number.isInteger(v[key]) || v[key]<min || v[key]>max ||
           key==="scan_limit" && !/^\d+$/.test(get(key).value))) fail(key,label+"必须是 "+min+"–"+max+" 之间的整数");
      }
      const repeat=v.repeat_failure_limit;
      if(get("repeat_failure_limit").validity.badInput || repeat!==undefined && (!Number.isInteger(repeat) || repeat<0 || repeat===1 || repeat>9)) fail("repeat_failure_limit","相同补丁连续失败上限须为 2–9 次或 0（关闭）");
      const files=get("goal_context_files");
      if(files.validity.badInput || files.value!=="" && (!/^\d+$/.test(files.value) || v.goal_context_files>8)) {
        fail("goal_context_files","前置任务文件数上限须为 0–8 的整数。");
      }
      const delay=v.retry_delay_seconds||5, cap=v.retry_cap_seconds||320;
      if(cap<delay)fail("retry_cap_seconds","最长重试等待不能小于初次重试等待");
      if(v.branch_group&&!/^[A-Za-z0-9_][A-Za-z0-9_-]{0,47}$/.test(v.branch_group))fail("branch_group","分组可用字母、数字、下划线和短横线，不能以短横线开头");
      if(bytes(v.pr_title_prefix||"")>80||/[\x00-\x1f\x7f]/.test(v.pr_title_prefix||"")) fail("pr_title_prefix","标题前缀不超过 80 字节，不能包含控制字符");
      if(bytes(v.pr_body_suffix||"")>4000)fail("pr_body_suffix","PR 正文附言不超过 4000 字节");
      const error=root.querySelector(".wf-error");
      error.textContent=msg;
      error.hidden=!msg;
      root.querySelector(".wf-delay").textContent="重试间隔示例 · "+[1,2,4,8].map(n=>Math.min(cap,n*delay)+" 秒").join(" → ");
      root.querySelector(".wf-preview").textContent="forgepilot/"+(v.branch_group?v.branch_group+"/":"")+"<任务 ID>  ·  "+((v.pr_title_prefix||"").trim()+" 示例任务").trim();
      return msg;
    }
    const setValue=value=>{
      for(const el of fields){
        const item=value?.[el.dataset.work];
        if(el.type==="checkbox")el.checked=Boolean(item);
        else el.value=el.dataset.work==="repeat_failure_limit" ? (item??"") : (item||"");
      }
      validate();
    };
    root.oninput=()=>{validate();onChange();};
    setValue(initial);
    return {getValue,validate,setValue,refresh:validate,focusError:()=>invalid?.focus()};
  }
  window.ForgeWorkflow={mount};
})();
