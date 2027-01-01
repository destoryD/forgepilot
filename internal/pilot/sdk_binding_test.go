package pilot

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

// A route edit while a task is claimed cannot retarget the paid request.
// Provider checks must compare complete names, including after rollback.
func TestAgentSDKBindingSnapshotAndCatalog(t *testing.T) {
	old, repo := liveHarness(t)
	cfg := sdkGatewayConfig(old.defaults)
	cfg.Data, cfg.Approval = t.TempDir(), true
	prefix := strings.Repeat("a", 64) + "@"
	first, next := prefix+strings.Repeat("1", 64), prefix+strings.Repeat("2", 64)
	selected := first
	var posted []string
	tr := settingsTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == "GET" && r.URL.Path == "/gateway/v1/models" {
			if r.Body != nil || r.URL.Host != "partner.invalid" || r.Header.Get("Authorization") != "Bearer private-partner" {
				t.Fatal("incorrect directory request")
			}
			return catalogResponse(200, fmt.Sprintf(`{"data":[{"id":%q}]}`, selected)), nil
		}
		if r.Method != "POST" || r.URL.Path != "/gateway/v1/runs" {
			t.Fatal(r.Method, r.URL)
		}
		defer r.Body.Close()
		var job struct{ Model string }
		if json.NewDecoder(r.Body).Decode(&job) != nil {
			t.Fatal("job missing")
		}
		posted = append(posted, job.Model)
		reply := `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
		if job.Model == "reviewer" {
			reply = `{"approved":true,"feedback":"ok"}`
			if r.URL.Host != "main.invalid" {
				t.Fatal("wrong review provider")
			}
		} else if job.Model != first || r.URL.Host != "partner.invalid" {
			t.Fatal("changed active binding", job.Model)
		}
		return catalogResponse(200, fmt.Sprintf(`{"status":"completed","output":%q,"usage":{"input_tokens":10,"output_tokens":5}}`, reply)), nil
	})
	client := &agent.Client{APIKey: "private-primary", HTTPClient: &http.Client{Transport: tr}}
	open := func() *Engine {
		e, err := OpenWithProviderKeys(cfg, repo, client, old.test, map[string]string{"partner": "private-partner"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		return e
	}
	e := open()
	configure := func(id string) {
		applyPolicy(t, e, fmt.Sprintf(`{"model_routes":[{"source":"issue","main":{"model":%q,"provider":"partner"}}]}`, id))
	}
	configure(first)
	original := e.Settings(false).Revision
	if n, err := e.Scan(t.Context(), "issue"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	sub, task, ok := e.claim(t.Context())
	if !ok {
		t.Fatal("could not claim")
	}
	configure(next)
	e.work(t.Context(), sub, task)
	got := e.find(task.ID)
	if original == e.Settings(false).Revision || got.Status != "awaiting_approval" || !slices.Equal(posted, []string{first, "reviewer"}) || len(got.Calls) != 2 || got.Calls[0].Model != first {
		t.Fatal(got.Status, got.Error, posted)
	}
	check := func(expected string, match bool) {
		t.Helper()
		provider, err := e.CheckProvider(t.Context(), "partner")
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range provider.Bindings {
			if row.Model == expected && row.Route == 1 && row.Matched != nil && *row.Matched == match {
				return
			}
		}
		t.Fatal("incorrect bound catalog check", provider.Bindings)
	}
	check(next, false)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	if len(e.cfg.ModelRoutes) != 1 || e.cfg.ModelRoutes[0].Main.Model != next || e.find(task.ID).Calls[0].Model != first {
		t.Fatal("restart lost deployment identifiers")
	}
	if err := e.UpdateSettings(SettingsPatch{Revision: e.Settings(false).Revision, Rollback: original}); err != nil {
		t.Fatal(err)
	}
	check(first, true)
	if len(posted) != 2 || len(repo.publications) != 0 {
		t.Fatal("catalog or rollback dispatched work")
	}
	callSnapshot(t, e)
}

func TestAgentSDKMixedAliasOutputLimits(t *testing.T) {
	writer := "writer@" + strings.Repeat("a", 64)
	reviewer := "reviewer@" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name, writer, reviewer, reviewProvider, limited, blocked string
		gets                                                     int
	}{
		{"plain reviewer", writer, "reviewer", "", "reviewer", "审查", 1},
		{"plain writer first", "writer", reviewer, "", "writer", "主 Agent", 1},
		{"plain only", "writer", "reviewer", "", "", "", 0},
		{"different provider", writer, "reviewer", "partner", "reviewer", "", 1},
		{"unknown limit", writer, "reviewer", "", "", "", 1},
		{"partial missing", writer, "reviewer", "", "", "", 1},
		{"partial listed", writer, "reviewer", "", "reviewer", "审查", 1},
		{"unused fallback", writer, "reviewer", "", "backup", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, repo := liveHarness(t)
			cfg := sdkGatewayConfig(old.defaults)
			cfg.Data, cfg.Approval, cfg.Retries = t.TempDir(), true, 2
			cfg.Model, cfg.Reviewer = tc.writer, tc.reviewer
			cfg.Team.Reviewer.Provider = tc.reviewProvider
			cfg.Team.Main.Fallback = &agent.Fallback{Model: "backup"}
			entry := func(id string) string {
				if id == tc.limited {
					return fmt.Sprintf(`{"id":%q,"max_output_tokens":1024}`, id)
				}
				return fmt.Sprintf(`{"id":%q}`, id)
			}
			gets := 0
			var calls []string
			rt := settingsTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method == "GET" && r.URL.String() == cfg.Endpoint+"/models" && r.Body == nil {
					gets++
					// An invalid SDK alias marks an otherwise usable page
					// incomplete. Only the limits actually seen can stop work.
					switch tc.name {
					case "partial missing":
						return catalogResponse(200, fmt.Sprintf(`{"data":[%s,{"id":"invalid/alias"}]}`, entry(tc.writer))), nil
					case "partial listed":
						return catalogResponse(200, fmt.Sprintf(`{"data":[%s,%s,{"id":"invalid/alias"}]}`, entry(tc.writer), entry(tc.reviewer))), nil
					}
					return catalogResponse(200, fmt.Sprintf(`{"data":[%s,%s,%s]}`, entry(tc.writer), entry(tc.reviewer), entry("backup"))), nil
				}
				if r.Method != "POST" || r.URL.Path != "/gateway/v1/runs" {
					t.Fatal("unexpected SDK operation", r.Method, r.URL)
				}
				defer r.Body.Close()
				var job struct {
					Model string
					Limit int `json:"max_output_tokens"`
				}
				if json.NewDecoder(r.Body).Decode(&job) != nil || job.Limit <= 0 {
					t.Fatal("invalid SDK request")
				}
				calls = append(calls, job.Model)
				host := "main.invalid"
				reply := `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
				if job.Model == tc.reviewer {
					reply = `{"approved":true,"feedback":"ok"}`
					if tc.reviewProvider == "partner" {
						host = "partner.invalid"
					}
				}
				if r.URL.Host != host {
					t.Fatal("wrong provider", r.URL.Host)
				}
				// A late 422 saves only this role's charge. The writer may
				// already have been billed by the time a reviewer is rejected.
				if host == "main.invalid" && job.Model == tc.limited && job.Limit > 1024 {
					return catalogResponse(422, `{"status":"rejected"}`), nil
				}
				return catalogResponse(200, fmt.Sprintf(`{"status":"completed","output":%q,"usage":{"input_tokens":20,"output_tokens":8}}`, reply)), nil
			})
			client := &agent.Client{APIKey: "primary-secret", HTTPClient: &http.Client{Transport: rt}}
			e, err := OpenWithProviderKeys(cfg, repo, client, old.test, map[string]string{"partner": "partner-secret"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if n, err := e.Scan(t.Context(), "issue"); err != nil || n != 1 || !e.step(t.Context()) {
				t.Fatal(n, err)
			}
			task := e.db.Tasks[0]
			want, status, cost := []string{tc.writer, tc.reviewer}, "awaiting_approval", .000092
			if tc.blocked != "" {
				want, status, cost = nil, "failed", 0
				request := "1536"
				if tc.blocked == "主 Agent" {
					request = "8192"
				}
				if !strings.Contains(task.Error, tc.blocked) || !strings.Contains(task.Error, "网关上限") ||
					!strings.Contains(task.Error, request) || !strings.Contains(task.Error, "1024") {
					t.Error("missing role or limit reason", task.Error)
				}
			}
			if gets != tc.gets || !slices.Equal(calls, want) || len(task.Calls) != len(want) || task.Status != status ||
				len(repo.publications) != 0 || len(e.db.Inflight) != 0 || e.step(t.Context()) {
				t.Fatalf("GET=%d POST=%v status=%s spent=$%.6f error=%s", gets, calls, task.Status, e.db.Spent, task.Error)
			}
			checkCallSpend(t, cost, task.Cost, e.db.Spent)
			checkCallSpend(t, 0, e.reserved)
		})
	}
}

// The reviewer is billed later than the writer. A stale reviewer known
// before dispatch must not consume the earlier role's allowance.
func TestAgentSDKBindingDispatch(t *testing.T) {
	for _, initial := range []string{"missing", "offline", "race", "primary", "limit", "custom", "ok"} {
		t.Run(initial, func(t *testing.T) {
			old, base := liveHarness(t)
			repo := &reviewRepo{base, reviewBase, "old"}
			cfg := sdkGatewayConfig(old.defaults)
			cfg.Data, cfg.Retries, cfg.Approval = t.TempDir(), 2, true
			writer := "writer@" + strings.Repeat("a", 64)
			reviewer := "reviewer@" + strings.Repeat("b", 64)
			cfg.Model, cfg.Reviewer = writer, reviewer
			if initial == "custom" {
				cfg.Team.Reviewer.MaxTokens = 1537
			}
			// An inactive condition does not depend on the presence of that model.
			cfg.Team.Specialists = []Specialist{{Name: "repair-only", Stage: "review", When: "repair", OptionalAgent: OptionalAgent{Enabled: true, Profile: agent.Profile{Model: "fix@" + strings.Repeat("c", 64)}}}}
			mode := initial
			var calls []string
			var lookups int
			rt := settingsTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "Bearer primary-secret" || r.URL.Host != "main.invalid" {
					return nil, fmt.Errorf("unexpected SDK target")
				}
				response := func(status int, body string) (*http.Response, error) {
					return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
				}
				if r.Method == "GET" && r.URL.Path == "/gateway/v1/models" && r.Body == nil && r.URL.RawQuery == "" {
					lookups++
					if mode == "offline" {
						return response(503, "private-service-error")
					}
					id := reviewer
					if mode == "missing" {
						id = "reviewer"
					}
					if mode == "limit" || mode == "custom" || initial == "ok" {
						limit := 1536
						if mode == "limit" {
							limit--
						}
						return response(200, fmt.Sprintf(`{"data":[{"id":%q,"max_output_tokens":8192},{"id":%q,"max_output_tokens":%d}]}`, writer, id, limit))
					}
					return response(200, fmt.Sprintf(`{"data":[{"id":%q},{"id":%q}]}`, writer, id))
				}
				if r.Method != "POST" || r.URL.Path != "/gateway/v1/runs" {
					return nil, fmt.Errorf("unexpected operation")
				}
				defer r.Body.Close()
				var job struct{ Model string }
				if json.NewDecoder(r.Body).Decode(&job) != nil {
					return nil, fmt.Errorf("invalid run")
				}
				calls = append(calls, job.Model)
				if (mode == "race" && job.Model == reviewer) || mode == "primary" {
					return response(412, `{"status":"rejected"}`)
				}
				var output string
				switch job.Model {
				case writer:
					output = `{"summary":"fix","edits":[{"path":"src/y","before":"old","after":"new"}]}`
				case reviewer:
					output = `{"approved":true,"feedback":"ok"}`
				default:
					return nil, fmt.Errorf("unexpected alias")
				}
				return response(200, fmt.Sprintf(`{"status":"completed","output":%q,"usage":{"input_tokens":20,"output_tokens":8}}`, output))
			})
			client := &agent.Client{APIKey: "primary-secret", HTTPClient: &http.Client{Transport: rt}}
			open := func() *Engine {
				e, err := OpenWithProviderKeys(cfg, repo, client, old.test, map[string]string{"partner": "standby-secret"}, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { e.Close() })
				return e
			}
			e := open()
			if n, err := e.Scan(t.Context(), "issue"); err != nil || n != 1 || !e.step(t.Context()) {
				t.Fatal(n, err)
			}
			task := e.db.Tasks[0]
			want := []string{writer, reviewer}
			cost := .000064
			switch mode {
			case "missing", "offline", "limit", "custom":
				want, cost = nil, 0
			case "primary":
				want, cost = []string{writer}, 0
			case "ok":
				cost += .000028
			}
			if lookups != 1 || !slices.Equal(want, calls) || len(task.Calls) != len(want) || len(repo.publications) != 0 ||
				len(e.db.Inflight) != 0 || e.step(t.Context()) || strings.Contains(task.Error, "private-service-error") {
				t.Fatalf("lookups=%d calls=%v status=%s error=%s", lookups, calls, task.Status, task.Error)
			}
			if mode == "ok" {
				if task.Status != "awaiting_approval" {
					t.Fatal(task.Status, task.Error)
				}
			} else if task.Status != "failed" || task.Attempt != 1 || task.Max < 2 || task.ReviewStop != reviewService || task.Feedback != "" {
				t.Fatal("should stop the original phase", task.Status, task.Error, task.ReviewStop)
			} else if mode == "limit" || mode == "custom" {
				if !strings.Contains(task.Error, "审查") || !strings.Contains(task.Error, "网关上限") {
					t.Fatal("missing reviewer limit reason", task.Error)
				}
			} else if !strings.Contains(task.Error, "绑定") {
				t.Fatal("missing binding reason", task.Error)
			}
			checkCallSpend(t, cost, task.Cost, e.db.Spent)
			checkCallSpend(t, 0, e.reserved)
			callSnapshot(t, e)
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = open()
			task = e.find(task.ID)
			if e.step(t.Context()) || lookups != 1 || !slices.Equal(calls, want) {
				t.Fatal("unexpected automatic retry")
			}
			switch mode {
			case "missing", "offline", "primary", "limit", "custom":
				mode = "ok"
				if err := e.Action(task.ID, "retry"); err != nil {
					t.Fatal(err)
				}
				if task.Feedback != "" || !e.step(t.Context()) || task.Status != "awaiting_approval" || lookups != 2 || !slices.Equal(calls, append(want, writer, reviewer)) {
					t.Fatal("operator retry did not use the original phase", task.Error, calls, lookups)
				}
			case "race":
				grant := reviewQuote(t, e).Revision
				enqueueReview(t, e)
				mode = "missing"
				if !e.step(t.Context()) || task.Status != "failed" || task.Attempt != 1 || lookups != 2 || len(calls) != 2 || !strings.Contains(task.Error, "已保留") {
					t.Fatal("lost candidate", task.Status, task.Error, lookups, calls)
				}
				if e.RetryReview(AdminEntry(), task.ID, ReviewRetryInput{grant, true}) == nil {
					t.Fatal("old quote was reused")
				}
				callSnapshot(t, e)
				mode = "ok"
				enqueueReview(t, e)
				if !e.step(t.Context()) || task.Status != "awaiting_approval" || lookups != 3 || !slices.Equal(calls, []string{writer, reviewer, reviewer}) {
					t.Fatal("re-review ran wrong roles", task.Error, calls)
				}
				checkCallSpend(t, .000092, task.Cost, e.db.Spent)
			}
			callSnapshot(t, e)
		})
	}
}
