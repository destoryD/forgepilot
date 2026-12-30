"use strict";
(() => {
  function render(t) {
    if (state?.mode!=="live" || t?.source!=="issue" || t.issue_guard!=="preflight" ||
        !Number.isSafeInteger(t.issue_number) || t.issue_number<=0 ||
        t.pr_number || t.pr_url || t.publication_stage || t.journal_digest) return "";
    if (typeof t.repo!=="string" || !/^[A-Za-z0-9][A-Za-z0-9-]*\/[A-Za-z0-9_.-]+$/.test(t.repo) ||
        [".",".."].includes(t.repo.split("/")[1])) return "";
    const href="https://github.com/"+t.repo+"/issues/"+t.issue_number;
    return `<section id="issue-source" aria-labelledby="issue-source-heading">
      <div>
        <h4 id="issue-source-heading">任务来源 · Issue #${t.issue_number}</h4>
        <a class="btn" href="${esc(href)}" target="_blank" rel="noopener noreferrer" referrerpolicy="no-referrer"
          aria-label="在新标签页查看 GitHub Issue #${t.issue_number}">查看 Issue ${icon("external")}</a>
      </div>
      <p>调用付费模型前，系统会核对原任务标题、当时截取的正文和当前要求的标签。若 Issue 已关闭、所需标签被移除或内容有变，系统将停止自动执行。</p>
      <small>发布时，系统会在推送分支和准备创建或更新 PR 前分别复核来源。打开任务详情不会访问 GitHub。</small>
    </section>`;
  }
  window.ForgeIssueSource={render};
})();
