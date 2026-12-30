package web

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"forgepilot/internal/pilot"
)

func TestManualIntakeHTTP(t *testing.T) {
	const repo, other = "demo/checkout", "demo/other"
	cfg, err := pilot.ReadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Data = t.TempDir()
	cfg.Repos[0].ExcludePaths = []string{"checkout/private/"}
	cfg.Repos = append(cfg.Repos, pilot.Repo{Name: other, Base: "main", Paths: []string{"src/"}})
	open := func() *pilot.Engine {
		t.Helper()
		e, err := pilot.Open(cfg, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	defer func() { e.Close() }()
	h := Handler(e, fixtureRoot)
	mint := func(name, role, scope string) string {
		t.Helper()
		token, _, err := e.MintForRepos(name, role, 1, []string{scope})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	op := mint("ops", "operator", repo)
	otherOp := mint("other", "operator", other)
	viewer := mint("reader", "viewer", repo)
	post := func(token, path string, input any, want int) string {
		t.Helper()
		req, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		// Exercise escaped surrogate pairs alongside raw UTF-8 in one request.
		body := strings.ReplaceAll(string(req), "🚀", `\ud83d\ude80`)
		raw := accountHTTP(t, h, token, path, body, want)
		if strings.Contains(raw, "checkout/private") || strings.Contains(raw, "验收尾注") {
			t.Fatal(path, "echoed private input")
		}
		return raw
	}
	full := func(fill, tail string) string {
		return strings.Repeat(fill, 4000-utf8.RuneCountInString(tail)) + tail
	}
	single := pilot.BulkTaskItem{Repo: repo, Title: "单项任务", Description: full("界", "\r\n验收尾注🚀  ")}
	batch := pilot.BulkTaskRequest{
		IdempotencyKey: "manual-intake-0001",
		Items:          []pilot.BulkTaskItem{{Repo: repo, Title: "批量任务", Description: full("🔵", "\n\t验收尾注🚀")}},
	}
	const preview, commit = "v1/tasks/bulk/preview", "tasks/bulk"
	bulk := func(path string, input pilot.BulkTaskRequest) pilot.BulkTaskResult {
		t.Helper()
		var out pilot.BulkTaskResult
		if err := json.Unmarshal([]byte(post(op, path, input, 200)), &out); err != nil || len(out.Items) != len(input.Items) {
			t.Fatal("invalid bulk response", path, err)
		}
		return out
	}
	bad := pilot.BulkTaskItem{Repo: repo, Title: "受限任务", Description: full("界", "\ncheckout/private/main.go")}
	mixed := batch
	mixed.Items = []pilot.BulkTaskItem{single, bad}
	for _, denied := range []string{viewer, otherOp} {
		post(denied, "tasks", bad, 403)
		post(denied, preview, mixed, 403)
		post(denied, commit, mixed, 403)
	}
	const excluded = "标题或描述引用了仓库排除的路径"
	if !strings.Contains(post(op, "v1/tasks", bad, 409), excluded) {
		t.Fatal("single task did not reject the excluded path at the end")
	}
	if p := bulk(preview, mixed); p.Ready || p.Items[1].Status != "invalid" || p.Items[1].Error != excluded {
		t.Fatal("bulk preview missed the excluded path")
	}
	if !strings.Contains(post(op, commit, mixed, 409), excluded) {
		t.Fatal("bulk commit did not reject the excluded path")
	}

	// Reuse the valid sibling and key. A rejected batch must admit neither.
	post(op, "tasks", single, 200)
	p := bulk(preview, batch)
	if !p.Ready || p.PreviewID == "" {
		t.Fatal("valid bulk preview not ready")
	}
	batch.PreviewID = p.PreviewID
	created := bulk(commit, batch)
	if created.Created != 1 || created.Replayed || created.Items[0].TaskID == "" {
		t.Fatal("missing bulk task")
	}
	verify := func() {
		t.Helper()
		var list struct{ Tasks []pilot.Task }
		raw := accountHTTP(t, h, viewer, "v1/tasks", "", 200)
		if json.Unmarshal([]byte(raw), &list) != nil || len(list.Tasks) != 2 || strings.Contains(raw, "验收尾注") {
			t.Fatal("unexpected task summary")
		}
		ids := make(map[string]string)
		for _, task := range list.Tasks {
			ids[task.Title] = task.ID
		}
		if ids[batch.Items[0].Title] != created.Items[0].TaskID {
			t.Fatal("batch receipt does not match task list")
		}
		for _, want := range []pilot.BulkTaskItem{single, batch.Items[0]} {
			path := "v1/tasks/" + ids[want.Title]
			accountHTTP(t, h, otherOp, path, "", 404)
			var got pilot.Task
			raw := accountHTTP(t, h, viewer, path, "", 200)
			if json.Unmarshal([]byte(raw), &got) != nil || got.Repo != repo || got.Title != want.Title || got.Description != want.Description {
				t.Fatal("detail lost or changed manual input", want.Title)
			}
		}
	}
	verify()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	h = Handler(e, fixtureRoot)
	if replay := bulk("v1/"+commit, batch); !replay.Replayed || replay.Items[0].TaskID != created.Items[0].TaskID {
		t.Fatal("bulk replay after restart lost its receipt")
	}
	// The final code point also participates in the persisted request identity.
	changed := batch.Items[0]
	changed.Description = strings.TrimSuffix(changed.Description, "🚀") + "🟢"
	conflict := pilot.BulkTaskRequest{Items: []pilot.BulkTaskItem{changed}, IdempotencyKey: batch.IdempotencyKey}
	if !strings.Contains(post(op, commit, conflict, 409), "幂等键") {
		t.Fatal("changed tail matched the original receipt")
	}
	verify()
}
