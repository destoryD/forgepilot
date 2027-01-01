(() => {
  "use strict";
  const status = {
    running:"执行中", testing:"验证中", reviewing:"审查中", publishing:"发布中",
    retry:"已安排重试", failed:"失败", interrupted:"执行中断", cancelled:"已取消",
    awaiting_approval:"等待审批", pr_open:"草稿已就绪", closed:"已关闭", merged:"已合并"
  };
  const stamp = new Intl.DateTimeFormat("zh-CN", {
    year:"numeric", month:"2-digit", day:"2-digit", hour:"2-digit", minute:"2-digit", second:"2-digit", hourCycle:"h23"
  });
  const node = (tag, text, cls) => {
    const el = document.createElement(tag);
    if (text) el.textContent = text;
    if (cls) el.className = cls;
    return el;
  };
  const date = value => stamp.format(new Date(value));
  const settingStates = {current:"当前仍生效", retained:"历史版本已留存", unavailable:"原设置已不可查"};
  const canViewSettings = () => state?.mode === "live" && window.pilotIsAdmin?.() && scopedAccess === false;
  // Match editable and liveEditable in settings.go. Only display local labels.
  const settingLabels = {
    agents:"Agent 角色与模型", daily_prs:"每日新 PR 限额", daily_tasks:"每日任务限额", daily_usd:"每日预算",
    disabled_repos:"仓库开关", input_per_million_usd:"默认输入单价", issue_label:"Issue 标签",
    max_files:"涉及文件上限", max_lines:"变更行数上限", max_retries:"自动重试", model:"默认编码模型",
    model_concurrency:"单模型并发", model_routes:"模型路由", output_per_million_usd:"默认输出单价",
    poll_minutes:"PR 轮询间隔", prompt_templates:"提示词模板", repo_policies:"仓库策略",
    require_approval:"发布前人工审批", review_model:"默认审查模型", scan_minutes:"扫描间隔",
    scanners:"扫描来源", timeout_minutes:"任务超时", workers:"并行执行器", workflow:"工作流细节"
  };

  function compareSettings(row, version, data) {
    if (!data || typeof data !== "object" || Array.isArray(data) || Object.keys(data).length !== 2 ||
        !Object.hasOwn(data,"current_version") || !Object.hasOwn(data,"changed_fields")) return;
    const {current_version:current, changed_fields:fields} = data;
    if (!Number.isSafeInteger(current) || current <= version || !Array.isArray(fields) ||
        fields.length > Object.keys(settingLabels).length) return;
    for (const [i,key] of fields.entries()) {
      if (typeof key !== "string" || !Object.hasOwn(settingLabels,key) || (i && key <= fields[i-1])) return;
    }
    if (!fields.length) {
      row.append(node("p","与当前在线设置一致（版本 " + current + "）","attempt-comparison"));
      return;
    }
    const details = node("details","","attempt-comparison");
    const items = node("ul");
    for (const key of fields) items.append(node("li",settingLabels[key]));
    details.append(node("summary",`与当前版本 ${current} 相比，${fields.length} 项设置不同`),items,
      node("p","仅比较全局在线设置，这些差异可能不影响本任务。"));
    row.append(details);
  }

  function claimSettings(box, a) {
    const snapshot = a.settings_snapshot;
    if (!canViewSettings() || !snapshot || typeof snapshot !== "object" || Array.isArray(snapshot) ||
        Object.keys(snapshot).length !== 2 || !Number.isSafeInteger(snapshot.version) || snapshot.version < 0 ||
        typeof snapshot.state !== "string" || !Object.hasOwn(settingStates,snapshot.state) ||
        !Number.isSafeInteger(a.attempt) || a.attempt < 1 || !Object.hasOwn(status,a.status) ||
        ["simulated","replay","hidden"].some(key => Object.hasOwn(a,key) && a[key] !== false)) return;
    const row = node("div","","attempt-settings");
    row.dataset.state = snapshot.state;
    row.append(node("strong","领取时设置 · 版本 " + snapshot.version),node("span",settingStates[snapshot.state]));
    // A version number alone cannot identify a restorable revision. Navigate
    // to the history list, never open a comparison or initiate a rollback.
    if (snapshot.state !== "unavailable" && window.ForgeNavigation?.open) {
      const history = node("button","变更历史","plain");
      history.type = "button";
      history.setAttribute("aria-label","前往系统设置的变更历史");
      history.onclick = () => {
        const host = detailHost();
        if (!history.isConnected || !canViewSettings() || !host.open || !host.contains(history)) return;
        if (host.id === "detail") host.close();
        window.ForgeNavigation.open("history");
      };
      row.append(history);
    }
    if (snapshot.state === "retained") compareSettings(row,snapshot.version,a.settings_comparison);
    box.append(row);
  }

  function changes(item) {
    const details = node("details", "", "attempt-diff");
    details.append(node("summary", item.truncated ? "查看本轮变更（节选）" : "查看本轮变更"));
    details.ontoggle = () => {
      if (!details.open || details.querySelector("pre")) return;
      const pre = node("pre");
      pre.tabIndex = 0;
      for (const line of item.diff.split("\n")) {
        const cls = /^(?:@@|--- |\+\+\+ )/.test(line) ? "hunk" :
          line.startsWith("+") ? "plus" : line.startsWith("-") ? "minus" : "";
        pre.append(node("span", line || " ", cls));
      }
      details.append(pre);
    };
    return details;
  }

  function callList(a) {
    const details = node("details", "", "attempt-calls");
    details.append(node("summary", (a.simulated ? "模拟调用" : "调用明细") + " · " + a.agent_calls.length + " 次"));
    const list=node("ol");
    const stages={plan:"规划",code:"编码",review:"审查"};
    for (const call of a.agent_calls) {
      const row=node("li","","attempt-call");
      const head=node("div","","attempt-call-head");
      head.append(node("b",call.name || stages[call.stage] || "Agent"));
      if (call.fallback) head.append(node("span","备用","attempt-backup"));
      const rejected=!a.simulated && window.ForgeReportData.reviewRejected(call,state.mode);
      const status=node("span",rejected?"要求修改":({ok:"成功",failed:"失败",simulated:"模拟"})[call.status] || "未知","attempt-status");
      status.dataset.outcome=rejected?"rejected":call.status;
      head.append(status);
      if (!a.simulated) head.append(node("strong",(call.estimated?"估算 ":"")+preciseMoney(call.cost_usd)));
      row.append(head);
      if (!a.simulated) {
        row.append(node("code",[call.provider,call.model].filter(Boolean).join(" / ") || "模型未记录"));
        const usage=call.usage||{};
        const unknown=call.estimated && !usage.prompt_tokens && !usage.completion_tokens;
        const duration=callDuration(call.duration_ms);
        const facts=unknown ? ["用量未知","耗时未知","请核对账单"] :
          [(usage.prompt_tokens||0).toLocaleString("zh-CN")+" 输入",(usage.completion_tokens||0).toLocaleString("zh-CN")+" 输出",duration];
        if (call.rate_limit_retries) facts.push("限流重试 "+call.rate_limit_retries+" 次");
        const files=detailCache?.data && hasGoalParents(detailCache.data) && callContextFiles(call);
        if (files) facts.push(files);
        row.append(node("p",facts.join(" · "),"muted"));
        if (usage.cache_read_tokens!=null || usage.cache_write_tokens!=null) {
          row.append(node("p","其中缓存读取 "+(usage.cache_read_tokens||0)+"、写入 "+(usage.cache_write_tokens||0)+
            " · "+preciseMoney((call.cache_read_usd||0)+(call.cache_write_usd||0)),"muted"));
        }
      }
      const stamp=node("time",date(call.time),"muted");
      stamp.dateTime=call.time;
      const foot=node("div","","attempt-call-foot");
      foot.append(node("span",stages[call.stage] || "执行"),stamp);
      row.append(foot);
      list.append(row);
    }
    details.append(list,node("p",a.simulated ? "模拟执行未调用外部模型。" :
      "按记录顺序显示。中断估算采用登记时间，并行调用的耗时可能重叠。","muted"));
    return details;
  }

  function card(a) {
    const box = node("article", "", "attempt-card");
    box.dataset.attemptNumber=a.attempt;
    const top = node("div", "", "attempt-top");
    const outcome = a.pr_rechecked && a.status==="pr_open" ? "继续跟踪" :
      a.decision === "approve" ? "人工已批准" : a.decision === "reject" ? "人工已退回" : status[a.status];
    const badge = node("span", outcome, "attempt-status");
    badge.dataset.outcome = a.decision || a.status;
    top.append(node("h3", "第 " + a.attempt + " 次执行"), badge);
    const resolved=a.status==="closed" || a.status==="merged";
    if (a.pr_rechecked) top.append(node("small","返修前核对"));
    if (Number.isSafeInteger(a.review_source_attempt) && a.review_source_attempt>0) {
      top.append(node("small","从第 "+a.review_source_attempt+" 次重审","attempt-review-source"));
    }
    if (a.replay) top.append(node("small", resolved ? "核对发布" : "重放发布"));
    if (a.pr_number) top.append(node("small", "PR #" + a.pr_number));
    const metrics = node("p", "", "attempt-metrics");
    metrics.append(node("span", (a.simulated ? "模拟调用 " : "模型调用 ") + a.calls + " 次"), node("span", (a.estimated?"含估算 ":"")+preciseMoney(a.cost_usd)));
    if (a.finished_at) {
      const sec = Math.max(0, Date.parse(a.finished_at) - Date.parse(a.started_at))/1000;
      metrics.append(node("span", sec < 0.1 ? "不足 0.1 秒" : sec.toLocaleString("zh-CN",{maximumFractionDigits:1}) + " 秒"));
    }
    const timing = node("p", date(a.started_at) + " — " + (a.finished_at ? date(a.finished_at) : "进行中"), "muted");
    box.append(top, metrics, timing);
    claimSettings(box,a);
    const info = node("dl");
    function line(label,value) {
      if (!value) return;
      info.append(node("dt", label),node("dd",value));
    }
    line("变更", a.summary);
    line("审查", a.review);
    line("原因", a.failure);
    if (a.files?.length) {
      const files = node("dd", "", "attempt-paths");
      for (const path of a.files) files.append(node("code", path));
      info.append(node("dt", "文件"), files);
    }
    if (info.children.length) box.append(info);
    if (a.hidden) box.append(node("p","部分内容可能含敏感信息或超出保存上限，未保存变更预览。","muted"));
    if (a.pr_rechecked) box.append(node("p",(resolved ? "原 PR "+status[a.status] : "当前提交已无返修信号")+"，本轮未调用模型，也未写入仓库。","muted"));
    if (a.replay) box.append(node("p",(resolved ? "本轮核对时发现 PR "+status[a.status]+"。" : "本轮仅恢复发布。")+"变更记录保留在生成补丁的轮次。","muted"));
    if (a.calls_incomplete) {
      box.append(node("p","本轮调用记录不完整或不适合展示，仅保留汇总。","muted attempt-incomplete"));
    } else if (a.agent_calls?.length) {
      box.append(callList(a));
    }
    if (a.diff) box.append(changes(a));
    return box;
  }

  function open(id) {
    if (document.getElementById("attempts-dialog")) return;
    const detail=detailHost();
    if (!detail.open) return;
    const page=detail.id==="task-detail-page";
    const label=detail.getAttribute("aria-labelledby");
    const body=document.getElementById("detail-body");
    const scroll=page ? window.scrollY : body.scrollTop;
    const dlg = node("section");
    dlg.id = "attempts-dialog";
    dlg.setAttribute("aria-labelledby","attempts-title");
    dlg.innerHTML =
      '<div class="dialog-title"><button class="plain" id="attempts-close" type="button" aria-label="返回任务详情">‹ 任务详情</button>' +
      '<h2 id="attempts-title">执行历史</h2>' +
      '<button class="plain" id="attempts-refresh" type="button">刷新</button></div>' +
      '<div class="body"><p class="muted">每个任务最多保留最近 8 次执行，时间按本地时区显示。历史补丁仅供回顾，请在任务详情审阅当前变更。</p>' +
      '<div id="attempts-result" role="status"></div><div id="attempts-list"></div></div>';
    const refresh = dlg.querySelector("#attempts-refresh");
    const notice = dlg.querySelector("#attempts-result");
    const list = dlg.querySelector("#attempts-list");
    const lifecycle=new AbortController();
    const {signal}=lifecycle;
    async function load() {
      if (refresh.disabled) return;
      refresh.disabled = true;
      list.replaceChildren();
      notice.hidden = false;
      notice.textContent = "正在读取历史…";
      try {
        const {attempts} = await window.pilotAPI("/api/attempts?id=" + encodeURIComponent(id),undefined,signal);
        if (signal.aborted) return;
        notice.hidden = attempts.length > 0;
        notice.textContent = notice.hidden ? "" : "暂无可查看的执行历史。";
        list.replaceChildren(...attempts.map(card));
      } catch (e) {
        if (signal.aborted) return;
        notice.hidden = false;
        notice.textContent = e.status === 403 || e.status === 404 ? "当前任务或仓库没有可用的历史访问权限。" : "历史读取失败，请刷新后重试。";
      } finally {
        refresh.disabled = false;
      }
    }
    refresh.onclick = load;
    function close(restore) {
      lifecycle.abort();
      const toast=dlg.querySelector("#toast");
      if (toast) document.body.append(toast);
      detail.classList.remove("show-attempts");
      detail.setAttribute("aria-labelledby",label);
      dlg.remove();
      if (restore && detail.open) {
        if (page) window.scrollTo(0,scroll);
        else body.scrollTop=scroll;
        const btn=document.getElementById("attempts-open");
        const fallback=detail.querySelector(page ? "#task-page-back" : "[data-close]");
        (btn && !btn.closest("[inert]") ? btn : fallback).focus({preventScroll:true});
      }
    }
    const back=dlg.querySelector("#attempts-close");
    back.onclick=()=>close(true);
    // ForgePages uses cancel to request navigation. Only a native dialog's
    // cancel means Escape should return from history to this same task.
    if (page) {
      const title=dlg.querySelector("#attempts-title");
      title.setAttribute("role","heading");
      title.setAttribute("aria-level","1");
      dlg.addEventListener("keydown",event=>{
        if (event.key!=="Escape" || event.defaultPrevented || event.isComposing || event.repeat) return;
        event.preventDefault();
        close(true);
      },{signal});
    } else {
      detail.addEventListener("cancel",event=>{
        event.preventDefault();
        close(true);
      },{signal});
    }
    detail.addEventListener("forgepilot:clear-detail",()=>close(false),{signal});
    // A request that was still loading belongs to the pre-cache session.
    // Keep completed histories intact while the workspace revalidates.
    window.addEventListener("pagehide",event=>{
      if (event.persisted && refresh.disabled) close(false);
    },{signal});
    window.addEventListener("forgepilot:logout",()=>close(false),{signal});
    detail.setAttribute("aria-labelledby","attempts-title");
    detail.classList.add("show-attempts");
    detail.append(dlg);
    if (page) window.scrollTo(0,0);
    back.focus({preventScroll:true});
    load();
  }

  window.ForgeAttempts = {bind(id) {
    const btn = document.getElementById("attempts-open");
    if (btn) btn.onclick = () => open(id);
  }};
})();
