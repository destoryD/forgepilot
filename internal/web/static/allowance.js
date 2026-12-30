"use strict";
// A read-only snapshot. Do not derive live limits from unsaved settings.
window.ForgeAllowance = function(root) {
  const get=id=>root.querySelector("#allowance-"+id);
  root.innerHTML=`
    <div class="aq-head">
      <div><h4>今日用量与额度</h4><p id="allowance-time"></p></div>
      <button type="button" class="btn" id="allowance-refresh">${icon("refresh")}刷新额度</button>
    </div>
    <p id="allowance-status" role="status"></p>
    <p id="allowance-github" role="status" hidden></p>
    <div id="allowance-details" hidden>
      <dl class="aq-totals">
        <div><dt>已记账</dt><dd id="allowance-spent"></dd></div>
        <div><dt>在途预留</dt><dd id="allowance-reserved"></dd></div>
        <div><dt>可用额度</dt><dd id="allowance-available"></dd></div>
      </dl>
      <div id="allowance-meter" aria-hidden="true"><span></span><span></span></div>
      <p id="allowance-usage"></p>
      <p id="allowance-warning" hidden></p>
      <details id="allowance-breakdown" open>
        <summary>按 Agent 角色查看</summary>
        <table>
          <thead><tr><th scope="col">角色</th><th scope="col">已记账</th><th scope="col">预留</th><th scope="col">可用</th><th scope="col">调用并发</th><th scope="col">受限任务</th></tr></thead>
          <tbody id="allowance-roles"></tbody>
        </table>
      </details>
      <p>按角色位置归集，改名或替换角色不会重置已用额度。并发显示占用与生效上限，还受模型和执行器限制。</p>
      <p id="allowance-legacy" hidden></p>
    </div>`;
  const money=n=>n>0 && n<1e-8 ? "< $0.00000001" :
    "$"+n.toLocaleString("en-US",{minimumFractionDigits:2,maximumFractionDigits:8});
  const status={
    storage:"存储异常，调度已停止。",runner:"执行器未就绪，暂不检查排队任务。",
    paused:"调度已暂停。",workers:"执行器名额已满。",github:"GitHub 处于限流等待期。",
    checked:"已核对当前可派发的排队任务。",demo:"演示模式不调用模型，不产生费用。"
  };
  const limit=n=>n>0 ? String(n) : "不限";
  let expiryTimer;
  function clearGitHub() {
    clearTimeout(expiryTimer);
    get("github").hidden=true;
    get("github").replaceChildren();
  }
  function githubDeadline(data) {
    const raw=data.github_retry_at;
    if (data.mode!=="live" || typeof raw!=="string" || raw.length>30) return;
    // Match UTC RFC3339Nano, rejecting invalid dates normalized by Date.parse.
    const stamp=/^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?Z$/.exec(raw);
    if (!stamp || stamp[0]!==raw) return;
    const start=Date.parse(stamp[1]+"Z");
    if (!Number.isFinite(start) || new Date(start).toISOString().slice(0,19)!==stamp[1]) return;
    const until=start+Math.ceil(Number((stamp[2] || "").padEnd(9,"0"))/1e6);
    const box=get("github"),time=document.createElement("time");
    time.dateTime=raw;
    time.textContent=stamp[1].replace("T"," ")+" UTC";
    if (data.queue_status==="github") get("status").textContent="调度器正在等待 GitHub 恢复请求额度。";
    box.replaceChildren("GitHub 限流 · 预计等待至 ",time,"。届时仍需满足其他调度条件。");
    box.hidden=false;
    function expire() {
      if (!active()) return;
      const left=until-Date.now();
      if (left>0) {
        expiryTimer=setTimeout(expire,Math.min(left,60000));
        return;
      }
      // The local clock is not proof that the shared cooldown ended.
      if (data.queue_status==="github") get("status").textContent="GitHub 限流状态待核实。";
      box.textContent="已到上次记录的 GitHub 限流截止时间，请刷新额度重新核实。";
    }
    expire();
  }
  function role(row,checked) {
    const tr=document.createElement("tr"), th=document.createElement("th");
    tr.dataset.slot=row.slot;
    th.scope="row";
    th.textContent=window.ForgeAllowance.label(row.slot) || "未知角色";
    tr.append(th);
    function note(node,text) {
      const small=document.createElement("small");
      small.textContent=text;
      node.append(small);
    }
    if (!row.configured || !row.enabled) note(th,row.configured?"已停用":"历史位置");
    if (row.attempt_usd>0) note(th,"单轮 "+money(row.attempt_usd));
    function cell(name,text) {
      const td=document.createElement("td");
      td.dataset.label=name;
      td.textContent=text;
      tr.append(td);
      return td;
    }
    cell("已记账",money(row.spent_usd));
    cell("预留",money(row.reserved_usd));
    const remaining=cell("可用",row.daily_usd>0 ? money(row.available_usd) : row.configured ? "不限" : "—");
    if (row.daily_usd>0) note(remaining,"上限 "+money(row.daily_usd));
    const seats=cell("调用并发",row.active_calls+" / "+limit(row.effective_concurrency));
    if (row.effective_concurrency!==row.max_concurrency) note(seats,"配置 "+limit(row.max_concurrency));
    const blocked=cell("受限任务",checked ? String(row.blocked) : "—");
    if (checked && row.blocked) blocked.className="aq-blocked";
    return tr;
  }
  function clear() {
    clearGitHub();
    get("details").hidden=true;
    for (const id of ["time","spent","reserved","available","usage","roles","warning","legacy"]) get(id).replaceChildren();
    get("warning").hidden=get("legacy").hidden=true;
    for (const track of get("meter").children) track.style.width="0";
  }
  function render(data) {
    const checked=data.queue_status==="checked";
    get("time").textContent=data.day+" UTC 账本 · "+new Date().toISOString().slice(11,19)+" UTC 读取 · 以已保存的设置为准";
    get("status").textContent=status[data.queue_status] || "排队状态未知。";
    if (data.mode==="demo") return;
    githubDeadline(data);
    get("spent").textContent=money(data.spent_usd);
    get("reserved").textContent=money(data.reserved_usd);
    get("available").textContent=money(data.available_usd);
    const [used,held]=get("meter").children;
    const percent=n=>data.daily_usd ? Math.min(100,n*100/data.daily_usd) : 0;
    const paid=percent(data.spent_usd);
    used.style.width=paid+"%";
    held.style.width=Math.min(100-paid,percent(data.reserved_usd))+"%";
    get("usage").textContent="每日上限 "+money(data.daily_usd)+" · 执行名额 "+data.running+" / "+data.workers+
      " · 在途调用 "+data.active_calls+" · 单模型并发上限 "+limit(data.model_concurrency);
    const notices=[];
    if (data.available_usd===0) notices.push("全局可用额度已用尽。");
    if (checked && data.blocked>0) notices.push(data.blocked+" 项任务受角色每日预算限制，每项只计入首个额度不足的角色。");
    get("warning").textContent=notices.join(" ");
    get("warning").hidden=!notices.length;
    get("roles").replaceChildren(...data.roles.map(row=>role(row,checked)));
    if (data.unattributed_usd>0) {
      get("legacy").textContent="旧账本有 "+money(data.unattributed_usd)+" 未归属到具体角色，各限额角色的可用额度均已扣除这部分。";
      get("legacy").hidden=false;
    }
    get("details").hidden=false;
  }
  let pending;
  const active=()=>root.isConnected && !root.closest("[hidden]") && window.pilotIsAdmin();
  function stop() {
    pending?.abort();
    pending=undefined;
    root.removeAttribute("aria-busy");
    get("refresh").disabled=false;
    clear();
    get("status").textContent="";
  }
  async function read() {
    if (!active() || pending) return;
    clearGitHub();
    const controller=new AbortController();
    pending=controller;
    get("refresh").disabled=true;
    root.setAttribute("aria-busy","true");
    get("status").textContent="正在读取已生效的额度…";
    try {
      const value=await window.pilotAPI("allowance",undefined,controller.signal);
      if (pending!==controller || !active()) return;
      clear();
      render(value);
    } catch {
      if (pending!==controller || !active()) return;
      clear();
      get("status").textContent="无法读取生效额度，请稍后重试。";
    } finally {
      if (pending===controller) {
        pending=undefined;
        root.removeAttribute("aria-busy");
        get("refresh").disabled=false;
      }
    }
  }
  get("refresh").onclick=read;
  return {read,stop};
};

window.ForgeAllowance.label=slot=>{
  const names={main:"主 Agent",planner:"规划",reviewer:"审查",repair:"返修"};
  if (Object.hasOwn(names,slot)) return names[slot];
  return /^specialist:[1-6]$/.test(slot) ? "自定义 "+slot.slice(-1) : "";
};

// Match canReserveDaily in the scheduler, including the two representable
// increments allowed for rounding at a positive daily limit.
window.ForgeAllowance.insufficient=(spent,reserved,amount,limit)=>{
  const committed=spent+reserved;
  if (committed>=limit) return amount>0;
  if (!(committed+amount>limit)) return false;
  const bits=new DataView(new ArrayBuffer(8));
  bits.setFloat64(0,limit);
  bits.setBigUint64(0,bits.getBigUint64(0)+2n);
  return committed+amount>bits.getFloat64(0);
};
