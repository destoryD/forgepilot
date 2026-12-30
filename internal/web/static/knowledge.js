"use strict";
(() => {
  const open = document.getElementById("knowledge-open");
  const categories = new Set(["测试失败","审查未通过"]);
  const failures = new Set([...categories,"执行超时","模型调用","仓库与发布","任务中断","执行失败"]);
  const positive = n => Number.isSafeInteger(n) && n > 0;
  function savedLesson(t) {
    const item=t?.lesson, at=item?.reviewed_at;
    // Attempt numbers can restart on a manual retry. Only the controller's
    // ordered, retained pair establishes which attempt happened later.
    return typeof t?.id==="string" && /^[a-f0-9]{16}$/.test(t.id) && typeof t.title==="string" &&
      labels.has(t.status) && typeof t.updated_at==="string" && Number.isFinite(Date.parse(t.updated_at)) &&
      categories.has(item?.category) && positive(item.failed_attempt) && positive(item.reviewed_attempt) &&
      typeof at==="string" && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(at) &&
      Number.isFinite(Date.parse(at)) && new Date(at).toISOString().slice(0,19)===at.slice(0,19);
  }
  function lessonDetails({lesson,files}) {
    const paths=Array.isArray(files) ? files.filter(p=>typeof p==="string" && p).slice(0,50) : [];
    return `<div class="kn-steps">
        <strong>第 ${lesson.failed_attempt} 轮 · ${esc(lesson.category)}</strong>
        <strong>随后第 ${lesson.reviewed_attempt} 轮 · 独立审查通过</strong>
        <span>该轮结束于 <time datetime="${esc(lesson.reviewed_at)}">${esc(timestamp(lesson.reviewed_at))}</time></span>
      </div>
      ${paths.length ? `<details class="kn-files" ${paths.length<=3 ? "open" : ""}>
        <summary>当前可见的关联文件 · ${paths.length} 个</summary>
        <div class="kn-symbols">${paths.map(path=>`<code>${esc(path)}</code>`).join("")}</div>
      </details>` : ""}`;
  }
  function show() {
    if (!state || !window.pilotCanOperate() || document.getElementById("knowledge")) return;
    const admin = window.pilotIsAdmin(), demo = state.mode === "demo";
    const dialog = document.createElement("section");
    dialog.id = "knowledge";
    dialog.setAttribute("aria-labelledby", "knowledge-title");
    dialog.innerHTML = `
      <header class="dialog-title">
        <h2 id="knowledge-title">项目知识库</h2>
        <span id="knowledge-scope"></span>
        <button type="button" class="plain square" id="knowledge-close" aria-label="关闭项目知识库">${icon("close")}</button>
      </header>
      <div class="kn-controls">
        <div class="kn-repo-row">
          <select id="knowledge-repo" aria-label="知识库仓库"></select>
          <button type="button" class="btn" id="knowledge-index" ${admin ? "" : "hidden"}>${icon("refresh")}更新索引</button>
        </div>
        <form id="knowledge-search" role="search">
          <label class="search">${icon("search")}<input autofocus type="search" maxlength="120" id="knowledge-query" aria-label="搜索项目知识" placeholder="路径、符号、任务或 PR 编号"></label>
          <select id="knowledge-filter" aria-label="搜索范围">
            <option value="all">全部内容</option><option value="files">文件与符号</option>
            <option value="tasks">历史任务</option><option value="prs">关联 PR</option>
            <option value="failures">失败记录</option>
            ${state.mode==="live" ? '<option value="lessons">返修记录</option>' : ""}
          </select>
          <button class="btn primary" id="knowledge-submit" type="submit">搜索</button>
        </form>
      </div>
      <p id="knowledge-message" role="status" hidden></p>
      <div class="kn-scroll" tabindex="0" aria-label="索引与检索结果">
        <section id="knowledge-meta"></section>
        <div id="knowledge-results"></div>
      </div>
      <footer>
        <span id="knowledge-count" aria-live="polite"></span>
        <button class="plain square" id="knowledge-prev" aria-label="上一页" disabled>${icon("left")}</button>
        <span id="knowledge-page"></span>
        <button class="plain square" id="knowledge-next" aria-label="下一页" disabled>${icon("right")}</button>
      </footer>`;
    window.ForgePages.register(dialog);
    const el = id => dialog.querySelector("#knowledge-" + id);
    const repo = el("repo"), filter = el("filter"), query = el("query"), index = el("index");
    const results = el("results"), meta = el("meta"), message = el("message");
    const lessons = () => filter.value==="lessons" && state?.mode==="live" && window.pilotCanOperate();
    for (const name of state.repositories) repo.add(new Option(name, name));
    const selected = document.getElementById("repo-filter")?.value;
    if (state.repositories.includes(selected)) repo.value = selected;
    let request = 0, page = 1, count = 1, busy = false;
    function status(text, error = false) {
      message.hidden = !text;
      message.textContent = text;
      message.classList.toggle("kn-error", error);
    }
    function controls() {
      const off = !repo.value || busy;
      for (const input of [repo, filter, query, el("submit")]) input.disabled = off;
      el("scope").textContent = demo ? "本地演示" : lessons() ? "任务历史" : "仓库快照";
      index.hidden = !admin || lessons();
      query.placeholder = lessons() ? "任务、失败类别、文件或 PR 编号" : "路径、符号、任务或 PR 编号";
      index.disabled = off || !!state?.storage_fault;
      el("prev").disabled = off || page <= 1;
      el("next").disabled = off || page >= count;
      results.setAttribute("aria-busy", String(busy));
      results.inert = busy;
    }
    function fileRow(file) {
      const names = (file.symbols || []).map(s =>
        `<code>${esc(s.name)}<span> · L${s.line}</span></code>`).join("");
      return `<li>
        <div>${icon("file")}<bdi>${esc(file.path)}</bdi><small>${esc(file.language)}</small></div>
        ${names ? `<div class="kn-symbols">${names}</div>` : ""}
      </li>`;
    }
    function historyRow(t) {
      const url = positive(t.pr_number) && t.pr_url==="https://github.com/"+repo.value+"/pull/"+t.pr_number ?
        `<a target="_blank" rel="noopener noreferrer" href="${esc(t.pr_url)}">PR #${t.pr_number} ${icon("external")}</a>` : "";
      const showLesson=lessons();
      const failure=!showLesson && t.status==="failed" && failures.has(t.failure) ? " · "+t.failure : "";
      return `<li>
        <div>${icon("tasks")}<button type="button" class="plain" data-task="${esc(t.id)}" aria-haspopup="dialog">${esc(t.title)}</button>${url}</div>
        <p>${showLesson ? "当前状态 · " : ""}${labels.get(t.status) || "未知状态"}${t.archived ? " · 已归档" : ""}${failure} · 更新于 ${esc(timestamp(t.updated_at))}</p>
        ${showLesson ? lessonDetails(t) : ""}
      </li>`;
    }
    function renderIndex(data) {
      const langs = Object.entries(data.languages).sort((a,b) => b[1]-a[1]);
      meta.innerHTML = data.indexed ? `
        <div class="kn-summary"><strong>${data.file_count} 个文件</strong><span>${data.symbol_count} 个符号</span>
          ${langs.map(([lang,n]) => `<span>${esc(lang)} ${n}</span>`).join("")}
        </div>
        <p>${esc(data.base)} · ${demo ? "样例 " : ""}<code title="${esc(data.sha)}">${esc(data.sha.slice(0,10))}</code> · 更新于 ${esc(timestamp(data.indexed_at))}</p>
        ${data.truncated ? "<p>索引受容量或解析限制，仅显示部分结果。</p>" : ""}` :
        `<p>尚未建立文件索引。${admin ? "点击更新索引，读取授权路径内的文件名和符号。" : "请联系管理员更新索引。"}历史任务可直接搜索。</p>`;
    }
    function render(data) {
      const section = (title, total, content) => content ?
        `<section><h3>${title} <span>${esc(total)}</span></h3><ul>${content}</ul></section>` : "";
      if (lessons()) {
        if (data.repo!==repo.value || !Array.isArray(data.history) || !Number.isSafeInteger(data.history_matches) ||
            data.history_matches<0 || !positive(data.page) || !positive(data.pages) || data.page>data.pages) {
          throw new Error("返修记录响应不完整，请重新搜索。");
        }
        const rows=data.history.filter(savedLesson);
        const omitted=data.history.length-rows.length;
        if (omitted) status("本页有 "+omitted+" 条记录信息不完整，已隐藏。",true);
        meta.innerHTML = `<p>每项任务展示最近一组已保存的返修记录。两轮按实际执行先后排列，手动重试可能复用轮次编号。</p>
          <p>独立审查仅针对当轮补丁。发布和合并进度请查看当前任务与 PR。</p>`;
        results.innerHTML = section("返修记录",data.history_matches,rows.map(historyRow).join("")) ||
          '<p class="kn-empty">未找到可核实的返修记录。需要有已保存的测试失败或审查未通过记录，且后续轮次通过独立审查。</p>';
        el("count").textContent = data.history_matches+" 条返修记录";
      } else {
        renderIndex(data);
        results.innerHTML = section("文件与符号", data.file_matches, data.files.map(fileRow).join("")) +
          section("历史任务", data.history_matches, data.history.map(historyRow).join("")) ||
          `<p class="kn-empty">${filter.value === "prs" && demo ? "演示模式不创建真实 PR。" : "没有匹配的记录，试试其他关键词或范围。"}</p>`;
        el("count").textContent = `${data.file_matches} 个文件 · ${data.history_matches} 条任务`;
      }
      page = data.page;
      count = data.pages;
      el("page").textContent = page + " / " + count;
    }
    async function search(number = 1, rebuild = false) {
      if (busy || !repo.value || !window.pilotCanOperate() || (filter.value==="lessons" && !lessons())) return;
      if (rebuild && (!admin || !demo && !window.confirm("将读取此仓库基准分支的最新快照，保存授权路径内的文件名和符号。继续更新索引？"))) return;
      const serial = ++request;
      const params = new URLSearchParams({repo: repo.value, q: query.value.trim(), kind: filter.value, page: number});
      busy = true;
      controls();
      status(rebuild ? "正在读取仓库快照并建立索引…" : "正在检索…");
      try {
        if (rebuild) await window.pilotAPI("knowledge", {repo: repo.value});
        if (serial !== request || !dialog.open) return;
        const data = await window.pilotAPI("knowledge?" + params);
        if (serial !== request || !dialog.open) return;
        status("");
        render(data);
      } catch (error) {
        if (serial !== request || !dialog.open) return;
        page = count = 1;
        for (const box of [results, meta, el("count"), el("page")]) box.replaceChildren();
        status(error.message || "读取失败，请重新搜索", true);
      } finally {
        if (serial === request) {
          busy = false;
          controls();
        }
      }
    }
    el("close").onclick = () => dialog.close();
    dialog.onclose = () => { request++; dialog.remove(); };
    el("search").onsubmit = event => { event.preventDefault(); search(); };
    repo.onchange = filter.onchange = () => { results.replaceChildren(); meta.replaceChildren(); search(); };
    index.onclick = () => search(1, true);
    function turn(number) {
      dialog.scrollIntoView({block:"start"});
      dialog.querySelector(".kn-scroll").focus({preventScroll:true});
      search(number);
    }
    el("prev").onclick = () => turn(page - 1);
    el("next").onclick = () => turn(page + 1);
    results.onclick = async event => {
      const task = event.target.closest("[data-task]");
      if (!task) return;
      const id = task.dataset.task;
      if (!state?.tasks.some(t => t.id === id)) await window.refreshPilot();
      if (!dialog.open) return;
      if (!state?.tasks.some(t => t.id === id)) return status("任务不可用，请刷新后重试", true);
      window.openPilotTask(id);
    };
    window.ForgePages.open(dialog);
    if (repo.value) search();
    else { controls(); status("请先在系统设置中启用仓库。"); }
  }
  open.addEventListener("click", show);
})();
