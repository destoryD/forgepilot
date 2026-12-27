(() => {
  "use strict";

  const DAY = 86400000;
  const day = t => Math.floor(Date.parse(t) / DAY);
  const date = n => new Date(n * DAY).toISOString().slice(0,10);
  const usd = n => "$" + n.toLocaleString("en-US",{minimumFractionDigits:2,maximumFractionDigits:6});
  const pct = (n,total) => total ? (100*n/total).toFixed(1)+"%" : "—";
  const sourceNames = new Map(Object.entries({
    manual:"手动创建", issue:"GitHub Issue", todo:"代码待办", ci:"持续集成",
    duplicate:"重复代码", missing_test:"缺失测试"
  }));
  const statusNames = new Map(Object.entries({
    queued:"排队中", running:"编码中", testing:"测试中", reviewing:"审查中", publishing:"发布中",
    awaiting_approval:"待审批", pr_open:"已提 PR", merged:"已合并", closed:"已关闭", failed:"失败", cancelled:"已取消"
  }));

  // Whitelist at the boundary. Neither the report nor downloads need to retain
  // patch contents, messages, issue text, branch names, tokens or file paths.
  function summary(t) {
    return {
      id:t.id, repo:t.repo, source:t.source, status:t.status, archived:!!t.archived,
      created_at:t.created_at, updated_at:t.updated_at, attempt:t.attempt,
      cost_usd:t.cost_usd || 0, pr_number:t.pr_number || null
    };
  }

  function counts(tasks, key, names) {
    const grouped = new Map();
    for (const t of tasks) {
      const name = names.get(t[key]) || "其他";
      grouped.set(name, (grouped.get(name) || 0) + 1);
    }
    return [...grouped].sort((a,b) => b[1]-a[1]);
  }

  function prs(tasks, demo) {
    if (demo) return [["模拟草稿",tasks.filter(t => t.status==="pr_open").length]];
    const latest = new Map();
    for (const t of tasks) {
      if (!t.pr_number) continue;
      const key = t.repo.toLowerCase()+"#"+t.pr_number;
      if (!latest.has(key) || Date.parse(latest.get(key).updated_at) < Date.parse(t.updated_at)) latest.set(key,t);
    }
    const names = new Map([["merged","已合并"],["closed","关闭未合并"],["pr_open","待合并"]]);
    const totals = new Map(counts([...latest.values()],"status",names));
    return [...names.values(),"其他"].map(name => [name === "其他" ? "状态待确认" : name,totals.get(name)||0]);
  }

  function distribution(title, rows, description) {
    const total = rows.reduce((n,row)=>n+row[1],0);
    const bars = rows.map(([name,n]) => `<li><span>${name}</span><progress aria-label="${name}"
      max="${total||1}" value="${n}"></progress><b>${n}</b><small>${pct(n,total)}</small></li>`).join("");
    return `<section><h3>${title}</h3><ul class="rp-bars">${bars}</ul><p>${description}</p></section>`;
  }

  function buckets(tasks, start, end) {
    const days = end-start+1;
    const width = Math.max(1,Math.ceil(days/30));
    const groups = Array.from({length:Math.ceil(days/width)},(_,i) => {
      const a = start + i*width, b = Math.min(end,a+width-1);
      return {label:date(a)+(a===b ? "" : " 至 "+date(b)), total:0, failed:0};
    });
    for (const t of tasks) {
      const group = groups[Math.floor((day(t.created_at)-start)/width)];
      group.total++;
      if (t.status==="failed") group.failed++;
    }
    return groups;
  }

  function trend(tasks,start,end) {
    const groups = buckets(tasks,start,end);
    const max = Math.max(1,...groups.map(g=>g.total));
    const bars = groups.map(({label,total,failed}) => {
      const detail = `${label} · 创建 ${total} 项，当前失败 ${failed} 项`;
      return `<button type="button" aria-label="${detail}" class="rp-column">
        <span style="height:${total/max*100}%;min-height:${total?3:0}px">
          <i style="height:${total?failed/total*100:0}%"></i></span></button>`;
    }).join("");
    return `<section class="rp-trend"><div class="rp-caption"><h3>任务创建趋势</h3>
      <span>全部任务</span><span>其中当前失败</span></div>
      <div class="rp-plot"><span>${max}</span>${bars}</div>
      <div class="rp-axis"><span>${date(start)}</span><span>${start===end?"":date(end)}</span></div>
      <p id="report-point" aria-live="polite"></p></section>`;
  }

  function overview(tasks,start,end,demo) {
    if (!tasks.length) return `<section class="rp-empty"><h3>没有符合条件的任务</h3><p>请选择其他日期范围或仓库。</p></section>`;
    const failed = tasks.filter(t=>t.status==="failed");
    const pulls = prs(tasks,demo);
    const total = pulls.reduce((n,row)=>n+row[1],0);
    const stats = [
      ["任务总数",tasks.length,"含归档 "+tasks.filter(t=>t.archived).length+" 项"],
      [demo?"模拟 PR":"关联 PR",total,demo?"未写入 GitHub":"已合并 "+pulls[0][1]+" 个"],
      ["当前失败",failed.length,"占任务 "+pct(failed.length,tasks.length)],
      ["累计费用",usd(tasks.reduce((sum,t)=>sum+t.cost_usd,0)),"所选任务全部尝试"]
    ];
    return `<div class="rp-stats">${stats.map(([name,value,sub]) =>
      `<div><span>${name}</span><strong>${value}</strong><small>${sub}</small></div>`).join("")}</div>
      ${trend(tasks,start,end)}
      <div class="rp-panels">
        ${distribution("任务来源",counts(tasks,"source",sourceNames),"同一任务的多次执行只计一次。")}
        ${distribution("任务状态",counts(tasks,"status",statusNames),"归档保留原有状态，比例以全部所选任务为分母。")}
        ${distribution("PR 合并状态",pulls,demo ? "本地演示按模拟草稿任务计数，不产生真实合并。" :
          "按仓库与编号去重，采用最新任务记录。返修等中间状态列为待确认。")}
        ${distribution("失败任务来源",counts(failed,"source",sourceNames),failed.length ?
          "按当前失败任务数计算占比，不含重试后成功的任务。" : "所选任务中没有当前失败的任务。")}
      </div>`;
  }

  window.openPilotReport = state => {
    if (!state || document.getElementById("pilot-report")) return;
    const snapshot = new Date().toISOString();
    const end = day(state.day || snapshot), demo = state.mode==="demo";
    const history = (state.tasks || []).map(summary);
    const repos = new Set([...(state.repositories || []),...history.map(t=>t.repo)]);
    const modal = document.createElement("dialog");
    modal.id = "pilot-report";
    modal.setAttribute("aria-labelledby","report-title");
    modal.innerHTML = `
      <header class="dialog-title"><h2 id="report-title">运行报告</h2>
        <small>${demo ? "本地演示 · 模拟 PR" : "正式环境"}</small>
        <button class="plain square" id="report-close" aria-label="关闭运行报告" autofocus>×</button>
      </header>
      <div class="rp-controls">
        <select id="report-range" aria-label="创建时间范围">
          <option value="7">近 7 天</option><option value="30">近 30 天</option><option value="all">全部时间</option>
        </select>
        <select id="report-repo" aria-label="选择仓库"><option value="">全部仓库</option></select>
        <span>按创建日筛选 · UTC · 含归档</span>
      </div>
      <div id="report-body" tabindex="0" aria-label="运行统计"></div>
      <footer><span>打开时的快照 · ${snapshot.slice(0,16).replace("T"," ")} UTC</span>
        <button class="btn" id="report-export" title="导出所选任务的摘要，不含代码、标题、描述或日志">导出 JSON</button>
      </footer>`;
    const el = id => modal.querySelector("#report-"+id);
    const range = el("range"), repo = el("repo"), body = el("body");
    for (const name of [...repos].sort()) repo.add(new Option(name,name));

    function refresh() {
      const days = range.value === "all" ? null : Number(range.value);
      const eligible = history.filter(t => (!repo.value || t.repo===repo.value) && day(t.created_at)<=end);
      const start = days ? end-days+1 : eligible.reduce((min,t)=>Math.min(min,day(t.created_at)),end);
      const tasks = eligible.filter(t=>day(t.created_at)>=start);
      body.innerHTML = overview(tasks,start,end,demo);
      body.scrollTop = 0;
      const bars = body.querySelectorAll(".rp-column");
      for (const bar of bars) {
        bar.onfocus = bar.onmouseenter = bar.onclick = () => {
          for (const b of bars) b.classList.toggle("active",bar===b);
          el("point").textContent = bar.getAttribute("aria-label");
        };
      }
      if (bars.length) bars[bars.length-1].onclick();
      el("export").disabled = !tasks.length;
      el("export").onclick = () => {
        const data = {snapshot,mode:demo?"demo":"live",filter:{
          repo:repo.value||null,days,from_utc:date(start),through_utc:date(end),include_archived:true
        },tasks};
        const file = new Blob([JSON.stringify(data,null,2)+"\n"],{type:"application/json"});
        const a = document.createElement("a");
        a.href = URL.createObjectURL(file);
        a.download = "forgepilot-report-"+date(end)+".json";
        a.click();
        setTimeout(()=>URL.revokeObjectURL(a.href),1000);
      };
    }
    const close = () => modal.close();
    el("close").onclick = close;
    repo.onchange = range.onchange = refresh;
    window.addEventListener("forgepilot:logout",close);
    modal.addEventListener("close",() => {
      window.removeEventListener("forgepilot:logout",close);
      modal.remove();
    },{once:true});
    document.body.append(modal);
    refresh();
    modal.showModal();
  };
})();
