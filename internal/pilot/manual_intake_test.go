package pilot

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"forgepilot/internal/forge"
)

func TestManualIntakeRejectsBeforeAdmission(t *testing.T) {
	const titleError = "标题须为 1–160 个字符，不能含换行或控制字符"
	const descriptionError = "描述最多 4000 个字符，不能含异常控制字符"
	const pathError = "标题或描述引用了仓库排除的路径"
	const excluded = "checkout/private/"
	for _, tc := range []struct{ name, title, description, want string }{
		{"title path", "repair " + excluded + "main.go", "", pathError},
		{"description tail", "rewrite", strings.Repeat("验", 3000) + excluded + "main.go", pathError},
		{"empty", "　 ", "", titleError},
		{"title length", strings.Repeat("界", 161), "", titleError},
		{"description length", "title", strings.Repeat("字", 4001), descriptionError},
		{"title control", "a\x00b", "", titleError},
		{"trailing newline", "title\n", "", titleError},
		{"line separator", "first\u2028second", "", titleError},
		{"invalid title", "a\xffb", "", titleError},
		{"invalid description", "title", "\xff", descriptionError},
		{"description control", "title", "a\u0085b", descriptionError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := offline(t)
			e.cfg.Repos[0].ExcludePaths = []string{excluded}
			before := digest(e.db)
			disk, err := os.ReadFile(e.path)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.Create("demo/checkout", tc.title, tc.description); err == nil || err.Error() != tc.want {
				t.Errorf("single task: %v", err)
			}
			p := manualBatch("valid sibling", tc.title)
			p.Items[1].Description = tc.description
			p.SkipDuplicates = true
			preview, err := e.BulkTasks(AdminEntry(), p, true)
			if err != nil || preview.Ready || preview.Items[1].Status != "invalid" || preview.Items[1].Error != tc.want ||
				preview.Items[1].TaskID != "" || preview.Error != "第 2 行无效，"+tc.want {
				t.Fatalf("invalid preview: %v %v", preview, err)
			}
			if _, err := e.BulkTasks(AdminEntry(), p, false); err == nil || err.Error() != preview.Error {
				t.Fatal("invalid commit", err)
			}
			after, err := os.ReadFile(e.path)
			if err != nil || !bytes.Equal(disk, after) || digest(e.db) != before || e.db.Today != 0 || e.db.Spent != 0 || e.reserved != 0 {
				t.Fatal("rejection consumed quota, persisted input or changed the queue")
			}
		})
	}
}

func TestManualIntakeRoundTrip(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	if err := e.Action(e.db.Tasks[0].ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	const repo = "demo/checkout"
	const tail = "\r\n\t验收条件 A  "
	title := strings.Repeat("验", 160)
	body := strings.Repeat("件", 4000-utf8.RuneCountInString(tail)) + tail
	if err := e.Create(repo, "　"+title+" ", body); err != nil {
		t.Fatal(err)
	}
	first := e.db.Tasks[0]
	detail, err := e.TaskDetail(AdminEntry(), first.ID, "")
	var copyForm struct{ Repo, Title, Description string }
	if err != nil || json.Unmarshal(detail.Body, &copyForm) != nil || copyForm.Title != title || copyForm.Description != body {
		t.Fatal("single task lost its acceptance criteria in detail", len(copyForm.Description))
	}
	edited := strings.Replace(copyForm.Description, "条件 A", "条件 B", 1)
	if err := e.Create(copyForm.Repo, "编辑副本", edited); err != nil {
		t.Fatal(err)
	}
	copyID := e.db.Tasks[0].ID
	batch := manualBatch("批量任务")
	batch.Items[0].Description = strings.Repeat("🔵", 4000-utf8.RuneCountInString(tail)) + tail
	result, err := e.BulkTasks(AdminEntry(), batch, false)
	if err != nil || result.Created != 1 {
		t.Fatal(err)
	}
	x, f := bootCallSnapshot(t, e, callSnapshot(t, e))
	for i, tc := range []struct{ id, want string }{{first.ID, body}, {copyID, edited}, {result.Items[0].TaskID, batch.Items[0].Description}} {
		job := x.find(tc.id)
		if job == nil || job.Description != tc.want || x.hideTaskContent(job, nil) {
			t.Fatal("description lost on restart", tc.id)
		}
		if !x.step(t.Context()) || job.Status != "awaiting_approval" || len(f.requested) != i+1 || f.requested[i].Description != tc.want {
			t.Fatal("description lost during dispatch", tc.id, job.Status, job.Error)
		}
	}
}

func TestManualIntakePreservesIssueSnapshot(t *testing.T) {
	e, _ := liveHarness(t)
	body := strings.Repeat("界", 4000)
	if err := e.enqueue(issueCandidate("demo/checkout", forge.Issue{Number: 42, Title: "another", Body: body})); err != nil {
		t.Fatal(err)
	}
	if got := e.db.Tasks[0].Description; got != clip(body, 8000) || !utf8.ValidString(got) {
		t.Fatal("changed the existing Issue snapshot used by revalidation")
	}
}
