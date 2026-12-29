package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

type transport struct{ http.HandlerFunc }

func (tr transport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	w := httptest.NewRecorder()
	tr.ServeHTTP(w, r)
	return w.Result(), nil
}

func TestPartialUsageCarriesEstimate(t *testing.T) {
	for _, tc := range []struct {
		input, output int
		estimated     bool
	}{{0, 0, true}, {0, 8, true}, {12, 0, true}, {12, 8, false}} {
		mock := transport{func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"usage":{"prompt_tokens":%d,"completion_tokens":%d},"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, tc.input, tc.output, `{"advice":"Use a bounded queue"}`)
		}}
		c := Client{BaseURL: "http://127.0.0.1/v1", HTTPClient: &http.Client{Transport: mock}, Model: "test", APIKey: "fixture-key"}
		result, err := c.Plan(t.Context(), Task{Title: "review queue", Files: map[string]string{"api.go": "go"}})
		u := result.Usage
		if err != nil || u.Estimated != tc.estimated || u.Input <= 0 || u.Output <= 0 || tc.input > 0 && u.Input != tc.input || tc.output > 0 && u.Output != tc.output {
			t.Fatal(tc, u, err)
		}
	}
}

func TestProposeAndIndependentReview(t *testing.T) {
	var calls int
	mock := transport{func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer sample" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		var req struct {
			Model    string
			Messages []struct{ Role, Content string }
			Limit    int                   `json:"max_tokens"`
			Format   struct{ Type string } `json:"response_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 || req.Format.Type != "json_object" {
			t.Errorf("invalid request: %v", err)
			return
		}
		if req.Messages[0].Role != "system" || req.Messages[1].Role != "user" || strings.Contains(req.Messages[1].Content, "unrelated credential") {
			t.Error("bad message separation")
		}
		var data request
		if err := json.Unmarshal([]byte(req.Messages[1].Content), &data); err != nil {
			t.Error(err)
			return
		}
		var content string
		switch calls {
		case 1:
			if req.Model != "writer" || req.Limit != 8192 || req.Messages[0].Content != codingPrompt || data.Files["billing.go"] != "a=1\nb=2\n" || data.Feedback != "test failure" {
				t.Error("coding prompt missing context")
			}
			content = `{"summary":"Update both values","edits":[{"path":"billing.go","before":"b=2","after":"b=4"},{"path":"billing.go","before":"a=1","after":"a=3"},{"path":"billing_test.go","before":"","after":"new test"}]}`
		case 2:
			if req.Model != "reviewer" || req.Limit != 1536 || req.Messages[0].Content != reviewPrompt || len(data.Files) > 0 || len(data.Changes) != 2 || data.Changes[0].After != "a=3\nb=4\n" {
				t.Error("independent review missing diff")
			}
			content = `{"approved":false,"feedback":"add edge coverage"}`
		default:
			t.Error("unexpected retry")
		}
		fmt.Fprintf(w, `{"usage":{"prompt_tokens":12,"completion_tokens":8},"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, content)
	}}
	c := Client{BaseURL: "http://127.0.0.1/v1/", HTTPClient: &http.Client{Transport: mock}, Model: "writer", ReviewModel: "reviewer", APIKey: "sample"}
	task := Task{Title: "Update values", Feedback: "test failure", Files: map[string]string{"billing.go": "a=1\nb=2\n", ".env": "unrelated credential"}}
	p, err := c.Propose(context.Background(), task)
	if err != nil || p.Usage != (Usage{Input: 12, Output: 8}) || p.Changes["billing.go"] != "a=3\nb=4\n" || p.Changes["billing_test.go"] != "new test" || task.Files["billing.go"] != "a=1\nb=2\n" {
		t.Fatalf("proposal=%+v, err=%v", p, err)
	}
	r, err := c.Review(context.Background(), task, p)
	if err != nil || r.Approved || r.Feedback != "add edge coverage" || r.Usage != (Usage{Input: 12, Output: 8}) || calls != 2 {
		t.Fatalf("review=%+v, err=%v", r, err)
	}
}

func TestFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		status       int
	}{
		{"missing verdict", `{"feedback":"yes"}`, 200},
		{"trailing content", `{"approved":true} {}`, 200},
		{"unknown field", `{"approved":true,"other":1}`, 200},
		{"missing rejection reason", `{"approved":false}`, 200},
		{"error page", "sensitive server output", 401},
		{"huge response", strings.Repeat("x", maxResponse), 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := transport{func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, tc.answer)
			}}
			c := Client{BaseURL: "https://test.invalid", HTTPClient: &http.Client{Transport: mock}, Model: "m"}
			r, err := c.Review(context.Background(), Task{}, Proposal{Changes: map[string]string{"foo": "bar"}})
			if err == nil || r.Approved || strings.Contains(err.Error(), "sensitive server output") {
				t.Fatalf("review=%+v, err=%v", r, err)
			}
			if tc.status == 200 && len(tc.answer) < maxResponse && (r.Usage.Input <= 0 || r.Usage.Output <= 0) {
				t.Error("lost usage on malformed answer")
			}
		})
	}
}

func TestModelNetworkPolicy(t *testing.T) {
	for _, url := range []string{"http://example.org", "https://secret@example.com", "https://example.com/?key=abc", "//example.com", "http://localhost.example.com"} {
		if _, err := endpoint(url); err == nil {
			t.Errorf("accepted %q", url)
		}
	}
	mock := transport{func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			t.Error("followed redirect")
		}
		http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
	}}
	c := Client{BaseURL: "https://test.invalid", HTTPClient: &http.Client{Transport: mock}, Model: "m"}
	if _, err := c.Propose(context.Background(), Task{Files: map[string]string{"a": "x"}}); err == nil {
		t.Fatal("accepted redirect")
	}
}

func TestEditsAllOrNothing(t *testing.T) {
	files := map[string]string{"a": "hello world hello"}
	mk := func(p, b, a string) edit { return edit{p, &b, &a} }
	valid := mk("a", "world", "planet")
	for _, bad := range []edit{
		mk("a", "hello", "duplicate"), mk("a", "missing", "stale"), mk("a", "wor", "overlap"),
		mk("a", "", "overwrite"), mk("b", "not empty", "new"), mk("../secret", "", "oops"),
		mk("a", "hello world hello", ""), mk(".github/workflows/foo", "", "x"), mk(".env.prod", "", "x"), {},
	} {
		if got, err := apply(files, files, []edit{valid, bad}); err == nil || got != nil {
			t.Errorf("accepted bad edit %+v", bad)
		}
	}
	if _, err := apply(files, map[string]string{"a": "hello"}, []edit{valid}); err == nil {
		t.Error("accepted unseen match")
	}
}

func TestInputSelectionAndReviewBound(t *testing.T) {
	src := strings.Repeat("素材\n", 30000) + "needle=1\n" + strings.Repeat("素材\n", 30000)
	task := Task{Title: "fix needle", Paths: []string{"z.go"}, Files: map[string]string{"z.go": src, ".env.prod": "hidden", "assets/a.pem": "hidden", "binary": "hi\x00"}}
	for i := 0; i < 100; i++ {
		task.Files[fmt.Sprintf("a%d", i)] = strings.Repeat(">", 5000)
	}
	in, err := codingInput(task, proposalBytes-len(codingPrompt))
	b, _ := json.Marshal(in)
	if err != nil || !strings.Contains(in.Files["z.go"], "needle=1") || !utf8.ValidString(in.Files["z.go"]) || len(b)+len(codingPrompt) > proposalBytes || strings.Contains(string(b), "hidden") || in.Files["binary"] != "" {
		t.Fatalf("input selection failed, bytes=%d err=%v", len(b), err)
	}
	p := Proposal{Changes: map[string]string{"z.go": strings.Replace(src, "needle=1", "needle=2", 1)}}
	d, err := reviewInput(task, p, reviewBytes-len(reviewPrompt))
	if err != nil || len(d.Changes) != 1 || !utf8.ValidString(d.Changes[0].After) || !strings.Contains(d.Changes[0].After, "needle=2") {
		t.Fatalf("bad diff context: %v", err)
	}
	p.Changes["z.go"] = "x" + src + "x"
	if _, err := reviewInput(task, p, reviewBytes-len(reviewPrompt)); err == nil {
		t.Error("review silently elided distant changes")
	}
}
