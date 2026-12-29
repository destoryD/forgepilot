package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"forgepilot/internal/testhttp"
)

// Exercise the same HTTP fixture over net.Pipe and in the loopback CI pass.
func TestCheckIssueMatchesScan(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(fmt.Sprintf("null-body=%t", empty), func(t *testing.T) {
			key := "ghp_" + strings.Repeat("z", 36)
			row := map[string]any{
				"number": 42, "state": "open", "closed_at": nil,
				"title":          "  Test\r\n  " + key + " " + strings.Repeat("界", 300),
				"body":           "  " + key + " description\n" + strings.Repeat("行", 6200),
				"labels":         []any{map[string]any{"name": "other"}, map[string]any{"id": 123, "name": "Bot team"}},
				"url":            "https://api.github.com/repos/Org/Project/issues/42",
				"html_url":       "https://github.com/Org/Project/issues/42",
				"repository_url": "https://api.github.com/repos/Org/Project",
				"repository":     map[string]any{"full_name": "Org/Project", "url": "https://api.github.com/repos/org/project", "html_url": "https://github.com/Org/Project"},
				"new_metadata":   map[string]any{"name": "unrelated", "title": true},
			}
			if empty {
				row["body"] = nil
			}
			var list, detail atomic.Int32
			s := testhttp.New(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("Accept") != "application/vnd.github+json" {
					t.Error("unexpected GitHub request")
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.URL.RequestURI() == "/repos/org/project/issues/42":
					detail.Add(1)
					json.NewEncoder(w).Encode(row)
				case r.URL.Path == "/repos/org/project/issues" && r.URL.Query().Get("labels") == "bot TEAM":
					list.Add(1)
					json.NewEncoder(w).Encode([]any{row})
				default:
					t.Errorf("unexpected endpoint %q", r.URL.Path)
					http.Error(w, "unexpected", 500)
				}
			})
			c := Client{Token: "fixture", BaseURL: s.URL, transport: s.Client.Transport}
			items, err := c.Issues(t.Context(), "org/project", "bot TEAM")
			if err != nil || len(items) != 1 {
				t.Fatal("scan failed", err)
			}
			got, err := c.CheckIssue(t.Context(), "org/project", "bot TEAM", 42)
			if err != nil || list.Load() != 1 || detail.Load() != 1 || got != items[0] || got.Number != 42 ||
				!strings.HasPrefix(got.Title, "Test [redacted]") || utf8.RuneCountInString(got.Title) > 257 ||
				empty != (got.Body == "") || !empty && (!strings.HasPrefix(got.Body, "[redacted] description\n") || utf8.RuneCountInString(got.Body) != 6001) {
				t.Fatal("scan and one-shot issue check diverged", err)
			}
		})
	}
}

const openIssueJSON = `{"number":42,"state":"open","title":"fix","body":null,"labels":[{"name":"bot"}]}`

func TestCheckIssueEvidence(t *testing.T) {
	replace := func(old, value string) string { return strings.Replace(openIssueJSON, old, value, 1) }
	extra := func(field string) string { return replace("{", "{"+field+",") }
	changed := map[string]string{
		"closed":           replace(`"open"`, `"closed"`),
		"removed label":    replace(`"bot"`, `"other"`),
		"empty labels":     replace(`[{"name":"bot"}]`, `[]`),
		"wrong number":     replace("42", "43"),
		"pull":             extra(`"pull_request":{}`),
		"other issue":      extra(`"url":"https://api.github.com/repos/a/b/issues/43"`),
		"other repository": extra(`"repository_url":"https://api.github.com/repos/a/c"`),
		"other host":       extra(`"html_url":"https://other.example/a/b/issues/42"`),
		"fragment":         extra(`"html_url":"https://github.com/a/b/issues/42#other"`),
		"nested name":      extra(`"repository":{"full_name":"org/elsewhere"}`),
		"nested URL":       extra(`"repository":{"full_name":"a/b","url":"https://api.github.com/repos/a/c"}`),
	}
	protocol := map[string]string{
		"missing number":      replace(`"number":42,`, ""),
		"null number":         replace("42", "null"),
		"fraction":            replace("42", "42.1"),
		"alias":               replace(`"state"`, `"State"`),
		"unknown state":       replace(`"open"`, `"unknown"`),
		"contradictory":       extra(`"closed_at":"2026-01-01T09:00:00Z"`),
		"missing title":       replace(`"title":"fix",`, ""),
		"blank title":         replace(`"fix"`, `"   "`),
		"invalid UTF16":       replace(`"fix"`, `"\ud800"`),
		"invalid UTF8":        replace("fix", "\xff"),
		"missing body":        replace(`"body":null,`, ""),
		"invalid body":        replace("null", `{}`),
		"missing labels":      replace(`,"labels":[{"name":"bot"}]`, ""),
		"null labels":         replace(`[{"name":"bot"}]`, "null"),
		"invalid label":       replace(`{"name":"bot"}`, `{"name":"bot"},null`),
		"alias label":         replace(`"name"`, `"Name"`),
		"duplicate label key": replace(`"name"`, `"name":"other","name"`),
		"duplicate number":    extra(`"num\u0062er":43`),
		"duplicate unknown":   extra(`"metadata":{"id":1,"id":1}`),
		"alias PR":            extra(`"PULL_REQUEST":{}`),
		"ambiguous PR":        extra(`"pull_request":null`),
		"empty URL":           extra(`"url":null`),
		"wrong URL type":      extra(`"html_url":false`),
		"mixed error":         extra(`"errors":[{"private":"secret"}]`),
		"mixed message":       extra(`"message":"private"`),
		"list":                "[" + openIssueJSON + "]",
		"trailing object":     openIssueJSON + "{}",
	}
	for want, cases := range map[error]map[string]string{ErrIssueChanged: changed, errObservation: protocol} {
		for name, raw := range cases {
			t.Run(name, func(t *testing.T) {
				n := 0
				c := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) { n++; fmt.Fprint(w, raw) })
				issue, err := c.CheckIssue(t.Context(), "a/b", "bot", 42)
				if !errors.Is(err, want) || issue != (Issue{}) || n != 1 {
					t.Fatalf("got %v, reads=%d, want %v", err, n, want)
				}
			})
		}
	}
}

func TestCheckIssueHTTPFailures(t *testing.T) {
	for _, tc := range []struct {
		name          string
		code          int
		header, value string
		want          error
	}{
		{"unauthorized", 401, "", "", ErrIssueChanged},
		{"forbidden", 403, "", "", ErrIssueChanged},
		{"missing", 404, "", "", ErrIssueChanged},
		{"gone", 410, "", "", ErrIssueChanged},
		{"rate", 429, "Retry-After", "20", ErrRateLimited},
		{"secondary rate", 403, "Retry-After", "20", ErrRateLimited},
		{"primary rate", 403, "X-RateLimit-Remaining", "0", ErrRateLimited},
		{"server failure", 503, "", "", errObservation},
		{"redirect", 301, "Location", "https://github.com/other/repo/issues/23", errObservation},
		{"pagination", 200, "Link", `<https://github.com/other/repo>; rel="next"`, errObservation},
		{"range", 200, "Content-Range", "0-30", errObservation},
		{"partial", 206, "", "", errObservation},
		{"unexpected status", 201, "", "", errObservation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			c := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
				n++
				if tc.header != "" {
					w.Header().Set(tc.header, tc.value)
				}
				w.WriteHeader(tc.code)
				if tc.code >= 300 {
					fmt.Fprint(w, `{"message":"private message https://example.invalid"}`)
					return
				}
				fmt.Fprint(w, openIssueJSON)
			})
			issue, err := c.CheckIssue(t.Context(), "org/private-repo", "private-label", 42)
			if !errors.Is(err, tc.want) || issue != (Issue{}) || n != 1 || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "/") {
				t.Fatal("wrong status classification or unsafe message", err)
			}
			if errors.Is(err, ErrIssueDenied) != (tc.name == "unauthorized" || tc.name == "forbidden") {
				t.Fatal("wrong credential rejection classification")
			}
			if tc.want == ErrRateLimited {
				var until *RateLimitError
				if !errors.As(err, &until) || !until.RetryAt.After(time.Now()) {
					t.Fatal("lost cooldown", err)
				}
				if _, err := c.CheckIssue(t.Context(), "a/b", "bot", 1); !errors.Is(err, ErrRateLimited) || n != 1 {
					t.Fatal("cooldown caused a second read", err)
				}
			}
		})
	}
}

func TestCheckIssueNoRetryOrUnexpectedRequests(t *testing.T) {
	n := 0
	c := &Client{AppID: "1", InstallationID: "2", cached: "stale", expires: time.Now().Add(time.Hour)}
	c.transport = localTransport(func(w http.ResponseWriter, r *http.Request) {
		n++
		if r.Method != "GET" || r.URL.RequestURI() != "/repos/a/b/issues/42" || r.Header.Get("Authorization") != "Bearer stale" {
			t.Fatal("unexpected token refresh or Issue replay")
		}
		w.WriteHeader(401)
	})
	for _, v := range []struct {
		repo, label string
		number      int
	}{
		{"bad/../repo", "bot", 42}, {"a/b", "bot", 0}, {"a/b", "bot", -1}, {"a/b", "", 42}, {"a/b", "bot,other", 42}, {"a/b", " bot ", 42},
	} {
		if _, err := c.CheckIssue(t.Context(), v.repo, v.label, v.number); err == nil || n != 0 {
			t.Fatal("invalid source reached remote", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.CheckIssue(ctx, "a/b", "bot", 42); !errors.Is(err, context.Canceled) || n != 0 {
		t.Fatal("ignored cancellation", err)
	}
	if _, err := c.CheckIssue(t.Context(), "a/b", "bot", 42); !errors.Is(err, ErrIssueChanged) || n != 1 || c.cached != "" {
		t.Fatal("replayed GET or retained rejected installation token", err, n)
	}
}

type issueOffline struct{}

func (issueOffline) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("private network failure: https://example.invalid")
}

func TestCheckIssueTransport(t *testing.T) {
	c := Client{Token: "fixture", transport: issueOffline{}}
	issue, err := c.CheckIssue(t.Context(), "a/b", "bot", 42)
	if !errors.Is(err, errObservation) || issue != (Issue{}) || strings.Contains(err.Error(), "private") {
		t.Fatal("network failure misclassified or disclosed diagnostics", err)
	}
}
