package web

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
)

func TestScanScopeHTTP(t *testing.T) {
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Endpoint, cfg.Model = "live", t.TempDir(), "https://example.invalid/v1", "mock"
	cfg.Scanners = []string{"issue", "todo"}
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	const repo = "demo/checkout"
	for _, name := range []string{repo, "demo/private"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "sample", Command: []string{"check"}})
	}
	var reads []string
	partial := false
	client := previewIssueReader{read: func(ctx context.Context, name, label string) ([]forge.Issue, error) {
		reads = append(reads, name)
		if partial {
			if name == repo {
				return []forge.Issue{{Number: 10, Title: "partial"}}, nil
			}
			return nil, errors.New("confidential")
		}
		return []forge.Issue{{Number: 9, Title: "candidate", Body: "private-body"}}, nil
	}}
	e, err := pilot.Open(cfg, client, client, func(context.Context, string, []string, map[string]string) (string, error) {
		t.Fatal("scan ran tests")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, "admin")
	op, _, err := e.MintForRepos("ops", "operator", 1, []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	const scope = `"expected_scope":{"repositories":["demo/checkout"],"sources":["issue"]}`
	const body = `{"repo":"demo/checkout","source":"issue",` + scope + `}`
	before := scanPreviewState(t, cfg)
	for _, role := range []string{"viewer", "approver"} {
		token, _, err := e.MintForRepos(role, role, 1, []string{repo})
		if err != nil {
			t.Fatal(err)
		}
		postScanPreview(t, h, token, "scan", body, 403)
	}
	for _, route := range []string{"scan", "v1/scan"} {
		postScanPreview(t, h, "", route, body, 401)
		postScanPreview(t, h, op, route, `{`+scope+`}`, 403)
		postScanPreview(t, h, op, route, strings.ReplaceAll(body, repo, "demo/private"), 403)
		postScanPreview(t, h, op, route+"/preview", body, 400)
		postScanPreview(t, h, op, route+"/selected", body, 400)
		for _, input := range []string{
			`{"source":"issue",` + scope + `}`,
			`{"repo":"demo/checkout",` + scope + `}`,
			strings.Replace(body, `"issue"`, `"ci"`, 1),
			strings.Replace(body, `["issue"]`, `["confidential"]`, 1),
			strings.Replace(body, `["demo/checkout"]`, `["demo/private"]`, 1),
		} {
			w := postScanPreview(t, h, "admin", route, input, 409)
			var out map[string]string
			if json.Unmarshal(w.Body.Bytes(), &out) != nil || out["error"] != "扫描范围已变化，请刷新后重新确认" {
				t.Fatal("unexpected scope conflict")
			}
			if out["code"] != "conflict" || w.Header().Get("X-Scan-Scope") != "changed" || out["request_id"] == "" {
				t.Fatal("scope conflict must be distinct from a partial scan failure")
			}
		}
		for _, input := range []string{
			`{"expected_scope":null}`, `{"expected_scope":{}}`, `{"expected_scope":[]}`,
			`{"expected_scope":{"repositories":["demo/checkout"]}}`,
			`{"expected_scope":{"sources":["issue"]}}`,
			`{"repo":null,` + scope + `}`, `{"source":null,` + scope + `}`, `{"extra":true,` + scope + `}`,
			strings.Replace(body, "expected_scope", "EXPECTED_SCOPE", 1),
			strings.Replace(body, "sources", "Sources", 1),
			strings.Replace(body, `"sources"`, `"extra":[],"sources"`, 1),
			strings.Replace(body, `"sources"`, `"sources":[],"sources"`, 1),
			strings.Replace(body, `["demo/checkout"]`, `["demo/checkout","demo/checkout"]`, 1),
			strings.Replace(body, `["issue"]`, `["issue","issue"]`, 1),
			strings.Replace(body, `["issue"]`, `[]`, 1),
			strings.Replace(body, `["issue"]`, `null`, 1),
			strings.Replace(body, `["issue"]`, `[null]`, 1),
			strings.Replace(body, `["issue"]`, `[1]`, 1),
		} {
			postScanPreview(t, h, op, route, input, 400)
		}
	}
	if len(reads) != 0 || !reflect.DeepEqual(before, scanPreviewState(t, cfg)) {
		t.Fatal("unconfirmed scope changed scan state or read a repository")
	}
	w := postScanPreview(t, h, op, "v1/scan", body, 200)
	if !slices.Equal(reads, []string{repo}) || !strings.Contains(w.Body.String(), "新增 1 个任务") {
		t.Fatal("scoped operator could not confirm a specific target")
	}
	// An old client without a precondition can still explicitly request
	// every enabled repository. The scoped operator cannot.
	postScanPreview(t, h, op, "scan", `{"source":"issue"}`, 403)
	w = postScanPreview(t, h, "admin", "scan", `{"source":"issue"}`, 200)
	if !slices.Equal(reads, []string{repo, repo, "demo/private"}) || !strings.Contains(w.Body.String(), "新增 1 个任务") {
		t.Fatal("changed legacy scan or duplicate handling")
	}
	// The same 409 status can also follow a successful admission and a
	// failed read of a second repository. The first write must be visible.
	partial = true
	const all = `{"source":"issue","expected_scope":{"repositories":["demo/private","demo/checkout"],"sources":["issue"]}}`
	w = postScanPreview(t, h, "admin", "scan", all, 409)
	var tasks []pilot.Task
	if w.Header().Get("X-Scan-Scope") != "" || len(reads) != 5 ||
		json.Unmarshal(scanPreviewState(t, cfg)["tasks"], &tasks) != nil || len(tasks) != 3 {
		t.Fatal("partial scan mistaken for a scope rejection")
	}
}

func TestScanScopeDemoFileSources(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	cfg.Scanners = []string{"issue", "ci", "todo", "duplicate"}
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, "admin")
	const body = `{"repo":"","source":"","expected_scope":{"repositories":["demo/checkout"],"sources":["duplicate","todo"]}}`
	postScanPreview(t, h, "admin", "scan", strings.Replace(body, `"todo"`, `"todo","issue"`, 1), 409)
	postScanPreview(t, h, "admin", "scan", strings.Replace(body, `"duplicate",`, "", 1), 409)
	w := postScanPreview(t, h, "admin", "scan", body, 200)
	if !strings.Contains(w.Body.String(), "新增 2 个任务") || !slices.Equal(cfg.Scanners, []string{"issue", "ci", "todo", "duplicate"}) {
		t.Fatal("demo selection did not match the local scanners")
	}
}
