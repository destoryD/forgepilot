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
  const money = new Intl.NumberFormat("en-US", {
    style:"currency", currency:"USD", minimumFractionDigits:2, maximumFractionDigits:9
  });
  const node = (tag, text, cls) => {
    const el = document.createElement(tag);
    if (text) el.textContent = text;
    if (cls) el.className = cls;
    return el;
  };
  const date = value => stamp.format(new Date(value));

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

  function card(a) {
    const box = node("article", "", "attempt-card");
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
    metrics.append(node("span", (a.simulated ? "模拟调用 " : "模型调用 ") + a.calls + " 次"), node("span", (a.estimated?"含估算 ":"")+money.format(a.cost_usd)));
    if (a.finished_at) {
      const sec = Math.max(0, Date.parse(a.finished_at) - Date.parse(a.started_at))/1000;
      metrics.append(node("span", sec < 0.1 ? "不足 0.1 秒" : sec.toLocaleString("zh-CN",{maximumFractionDigits:1}) + " 秒"));
    }
    const timing = node("p", date(a.started_at) + " — " + (a.finished_at ? date(a.finished_at) : "进行中"), "muted");
    box.append(top, metrics, timing);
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
    if (a.diff) box.append(changes(a));
    return box;
  }

  function open(id) {
    if (document.getElementById("attempts-dialog")) return;
    const dlg = node("dialog");
    dlg.id = "attempts-dialog";
    dlg.setAttribute("aria-labelledby","attempts-title");
    dlg.innerHTML =
      '<div class="dialog-title"><h2 id="attempts-title">执行历史</h2>' +
      '<button class="plain" id="attempts-refresh" type="button">刷新</button>' +
      '<button class="plain square" id="attempts-close" type="button" aria-label="关闭执行历史">×</button></div>' +
      '<div class="body"><p class="muted">每个任务最多保留最近 8 次执行，时间按本地时区显示。历史补丁仅供回顾，请在任务详情审阅当前变更。</p>' +
      '<div id="attempts-result" role="status"></div><div id="attempts-list"></div></div>';
    const refresh = dlg.querySelector("#attempts-refresh");
    const notice = dlg.querySelector("#attempts-result");
    const list = dlg.querySelector("#attempts-list");
    async function load() {
      if (refresh.disabled) return;
      refresh.disabled = true;
      list.replaceChildren();
      notice.hidden = false;
      notice.textContent = "正在读取历史…";
      try {
        const {attempts} = await window.pilotAPI("/api/attempts?id=" + encodeURIComponent(id));
        if (!dlg.open) return;
        notice.hidden = attempts.length > 0;
        notice.textContent = notice.hidden ? "" : "暂无可查看的执行历史。";
        list.replaceChildren(...attempts.map(card));
      } catch (e) {
        if (!dlg.open) return;
        notice.hidden = false;
        notice.textContent = e.status === 403 || e.status === 404 ? "当前任务或仓库没有可用的历史访问权限。" : "历史读取失败，请刷新后重试。";
      } finally {
        refresh.disabled = false;
      }
    }
    refresh.onclick = load;
    const close = () => dlg.close();
    dlg.querySelector("#attempts-close").onclick = close;
    window.addEventListener("forgepilot:logout", close);
    dlg.onclose = () => {
      window.removeEventListener("forgepilot:logout", close);
      dlg.remove();
    };
    document.body.append(dlg);
    dlg.showModal();
    load();
  }

  window.ForgeAttempts = {bind(id) {
    const btn = document.getElementById("attempts-open");
    if (btn) btn.onclick = () => open(id);
  }};
})();
