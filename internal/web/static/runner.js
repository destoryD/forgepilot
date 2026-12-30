"use strict";
(() => {
  const allowed=()=>!!state && window.pilotIsAdmin();
  const kinds=new Map([["demo","本地模拟"],["local","本机 Docker"],["sidecar","独立执行器"]]);
  const statuses=new Map([
    ["demo","离线演示"],["ready","已就绪"],["unavailable","不可用"],
    ["pending","等待检查"],["unconfigured","未配置检查"]
  ]);
  // Display only local diagnostics. A daemon or transport error can contain
  // sensitive paths, addresses and registry details.
  const faults=new Map([
    ["daemon","无法读取 Docker 服务信息。请确认守护进程已启动，检查 Docker 套接字路径和执行器用户的组权限。"],
    ["cpu","测试容器的 CPU 配额超过 Docker 可用核数。请核对部署配置中的 sandbox.cpu 和 Docker 可用核数。"],
    ["image","无法检查测试镜像。请核对仓库的 test_image 配置，确认执行器所在主机已拉取所需镜像并有权读取。"],
    ["timeout","执行环境检查超时。请检查主机负载和 Docker 响应时间，留意下一次检查结果。"],
    ["unreachable","无法连接执行器。请确认服务正在运行，检查共享套接字的挂载路径和访问权限。"],
    ["unknown","最近一次检查未通过。请核对控制服务和执行器日志，确认 Docker 服务与测试镜像可用。"]
  ]);
  function guide(data) {
    switch (data.status) {
      case "demo": return "演示任务使用本地样例。此模式不启动测试容器，也不探测 Docker。";
      case "pending": return "控制服务正在等待首次检查结果。若长时间未更新，请检查控制服务日志。";
      case "unconfigured": return "控制服务尚未配置执行环境检查。请核对部署方式、执行器连接及启动参数。";
      case "unavailable": return faults.get(data.reason) || faults.get("unknown");
      case "ready": return "最近一次执行环境检查通过。任务调度还取决于暂停状态、并发限制和可用预算。";
    }
  }
  const count=n=>Number.isSafeInteger(n) && n>=0;
  const instant=t=>typeof t==="string" && Number.isFinite(Date.parse(t));
  function valid(d) {
    if (!d || d.mode!==state.mode || !kinds.has(d.kind) || !statuses.has(d.status) ||
        ![d.ready,d.paused,d.storage_fault].every(v=>typeof v==="boolean") ||
        ![d.workers,d.active,d.queued,d.held,d.testing].every(count) || !instant(d.started_at)) return false;
    if (d.mode==="demo") return d.kind==="demo" && d.status==="demo";
    return d.mode==="live" && d.kind!=="demo" && d.status!=="demo" &&
      [d.slots,d.memory_mib,d.pids,d.required_images,d.checks,d.failed_checks,d.consecutive_failures].every(count) &&
      Number.isFinite(d.cpu) && d.cpu>=0 &&
      (d.checked_at===undefined || instant(d.checked_at)) &&
      (d.changed_at===undefined || instant(d.changed_at)) &&
      (d.latency_ms===undefined || count(d.latency_ms));
  }
  function moment(t) {
    return t ? `<time datetime="${new Date(t).toISOString()}">${timestamp(t)}</time>` : "—";
  }
  function fact(label,id,value,kind="") {
    return `<div><dt>${label}</dt><dd id="runner-${id}" class="${kind}">${value}</dd></div>`;
  }
  function details(d) {
    if (d.mode==="demo") return "";
    return `<section id="runner-probes" class="rn-card" aria-labelledby="runner-probe-heading">
        <h2 id="runner-probe-heading">${icon("refresh")}健康检查</h2>
        <p>检查次数从本次服务启动时算起。</p>
        <dl class="rn-facts">
          ${fact("最近检查","checked",moment(d.checked_at))}
          ${fact("检查耗时","latency",d.checked_at && d.latency_ms!==undefined?d.latency_ms+" ms":"—")}
          ${fact("最近状态变化","changed",moment(d.changed_at))}
          ${fact("检查总数","checks",d.checks)}
          ${fact("检查失败","failed",d.failed_checks)}
          ${fact("连续失败","consecutive",d.consecutive_failures,d.consecutive_failures?"rn-bad":"")}
        </dl>
      </section>
      <section id="runner-resources" class="rn-card" aria-labelledby="runner-resource-heading">
        <h2 id="runner-resource-heading">${icon("box")}测试沙箱</h2>
        <p>槽位限制并行测试数量，资源上限按单个测试容器计算。</p>
        <dl class="rn-facts">
          ${fact("测试槽位","slots",d.slots || "—")}
          ${fact("所需镜像数","images",d.required_images)}
          ${fact("CPU 上限","cpu",d.cpu?d.cpu+" 核":"—")}
          ${fact("内存上限","memory",d.memory_mib?d.memory_mib+" MiB":"—")}
          ${fact("进程数上限","pids",d.pids || "—")}
        </dl>
      </section>`;
  }
  function snapshot(d) {
    const bar=d.workers>0 && d.active<=d.workers?
      `<progress aria-label="任务并发占用" value="${d.active}" max="${d.workers}"></progress>`:"";
    return `<section id="runner-overview" class="rn-card" aria-label="运行状态">
        <div class="rn-summary">
          <div class="rn-head">
            <span class="rn-symbol">${icon("cpu")}</span>
            <h2 id="runner-kind">${kinds.get(d.kind)}</h2>
            <span id="runner-health">${statuses.get(d.status)}</span>
          </div>
          <p id="runner-guide">${guide(d)}</p>
        </div>
        <dl class="rn-facts">
          ${fact("服务就绪状态","ready",d.ready?"已就绪":"未就绪",d.ready?"rn-good":"rn-wait")}
          ${fact("全局调度","paused",d.paused?"已暂停":"未暂停",d.paused?"rn-wait":"")}
          ${fact("任务存储","storage",d.storage_fault?"写入故障":"未报告故障",d.storage_fault?"rn-bad":"")}
          ${fact("服务启动","started",moment(d.started_at))}
        </dl>
        ${d.storage_fault?'<p class="rn-alert" role="alert">任务记录写入失败。请检查控制服务日志和磁盘状态，修复后重启服务。</p>':""}
      </section>
      <section id="runner-capacity" class="rn-card" aria-labelledby="runner-capacity-heading">
        <h2 id="runner-capacity-heading">${icon("tasks")}任务与并发</h2>
        <dl class="rn-load">
          <div><dt>执行中 / 并发上限</dt>
            <dd><span id="runner-active">${d.active}</span> <span class="rn-limit">/ <span id="runner-workers">${d.workers}</span></span></dd>${bar}</div>
          ${fact("测试中","testing",d.testing)}
          ${fact("排队中","queued",d.queued)}
          ${fact("单项暂停","held",d.held)}
        </dl>
        <p>排队数已排除单项暂停的任务。${d.mode==="live"?"测试中按任务阶段统计，可能包含等待测试槽位的任务。":""}</p>
      </section>
      ${details(d)}`;
  }
  function open() {
    if (!allowed() || window.ForgePages.current) return;
    const page=document.createElement("section");
    page.id="runner-page";
    page.setAttribute("aria-labelledby","runner-title");
    page.innerHTML=`
      <header class="rn-toolbar">
        <h1 id="runner-title">执行器</h1>
        <label><input id="runner-auto" type="checkbox" checked>每 12 秒自动刷新</label>
        <button id="runner-refresh" type="button" class="btn">${icon("refresh")}刷新</button>
      </header>
      <div class="rn-info"><span>只读取控制服务的状态记录，刷新不会触发额外检查。</span>
        <span id="runner-message" role="status"></span></div>
      <div id="runner-content"></div>`;
    const el=id=>page.querySelector("#runner-"+id);
    const content=el("content"),refresh=el("refresh"),message=el("message"),auto=el("auto");
    let timer,request,disposed=false;
    const current=()=>!disposed && page.open && allowed();
    function schedule() {
      clearTimeout(timer);
      if (current() && auto.checked && !document.hidden && !request)
        timer=setTimeout(()=>load(true),12000);
    }
    async function load(automatic=false) {
      if (!current() || request) return;
      clearTimeout(timer);
      const controller=new AbortController();
      request=controller;
      page.dataset.phase="loading";
      content.setAttribute("aria-busy","true");
      refresh.disabled=true;
      message.setAttribute("aria-live",automatic?"off":"polite");
      message.textContent="正在读取状态…";
      try {
        const data=await window.pilotAPI("v1/runner",undefined,controller.signal);
        if (!current()) return;
        if (!valid(data)) throw new Error("invalid runner snapshot");
        const html=snapshot(data);
        page.dataset.status=data.status;
        page.dataset.kind=data.kind;
        content.innerHTML=html;
        page.dataset.phase="ready";
        message.textContent="读取于 "+clock.format(new Date())+" · 本地时间";
        auto.disabled=false;
      } catch (error) {
        if (!current()) return;
        delete page.dataset.status;
        delete page.dataset.kind;
        content.replaceChildren();
        page.dataset.phase="error";
        if (error.status===403) {
          auto.checked=false;
          auto.disabled=true;
        }
        message.setAttribute("aria-live","polite");
        message.textContent=error.status===403?"当前账号无权读取执行器状态。":error.status===429?
          "请求过于频繁，请稍后刷新。":"暂时无法读取执行器状态，请刷新重试。";
      } finally {
        request=undefined;
        if (current()) {
          content.setAttribute("aria-busy","false");
          refresh.disabled=false;
          schedule();
        }
      }
    }
    function visibility() {
      clearTimeout(timer);
      if (!document.hidden && auto.checked) load(true);
    }
    function dispose() {
      if (disposed) return;
      disposed=true;
      clearTimeout(timer);
      request?.abort();
      document.removeEventListener("visibilitychange",visibility);
      window.removeEventListener("forgepilot:logout",dispose);
      page.remove();
    }
    refresh.onclick=()=>load();
    auto.onchange=schedule;
    page.addEventListener("close",dispose,{once:true});
    window.addEventListener("forgepilot:logout",dispose);
    document.addEventListener("visibilitychange",visibility);
    window.ForgePages.open(page);
    load();
  }
  window.ForgeRunner={open};
})();
