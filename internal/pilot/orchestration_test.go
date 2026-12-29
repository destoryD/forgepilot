package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

func TestOrchestrationValidation(t *testing.T) {
	e := offline(t)
	original := e.Settings(false)
	invalid := []string{
		`{"name":"A","stage":"plan","when":"other"}`,
		`{"name":"A","stage":"plan","parallel":true,"depends_on":["A"]}`,
		`{"name":"A","stage":"plan","parallel":true,"depends_on":["B"]},{"name":"B","stage":"plan"}`,
		`{"name":"A","stage":"plan","parallel":true,"depends_on":["审查"]}`,
		`{"name":"A","stage":"review","depends_on":["审查"]}`,
		`{"name":"A","stage":"review","parallel":true,"depends_on":["审查","审查"]}`,
		`{"name":"A","stage":"plan","parallel":true,"enabled":true,"depends_on":["规划"]}`,
		`{"name":"A","stage":"plan","when":"first","enabled":true},{"name":"B","stage":"plan","parallel":true,"enabled":true,"when":"repair","depends_on":["A"]}`,
		`{"name":"A","stage":"plan","when":"repair","enabled":true},{"name":"B","stage":"plan","parallel":true,"enabled":true,"depends_on":["A"]}`,
	}
	for _, spec := range invalid {
		raw := `{"agents":{"specialists":[` + spec + `]}}`
		if err := e.UpdateSettings(policyPatch(t, e, raw)); err == nil || !reflect.DeepEqual(original, e.Settings(false)) {
			t.Errorf("invalid graph changed configuration: %s", spec)
		}
	}
	applyPolicy(t, e, `{"agents":{"planner":{"enabled":true},"specialists":[
		{"name":"A","stage":"plan","parallel":true,"enabled":true,"depends_on":["规划"]},
		{"name":"B","stage":"plan","parallel":true,"enabled":true,"when":"first","depends_on":["规划"]},
		{"name":"C","stage":"plan","parallel":true,"enabled":true,"when":"first","depends_on":["A","B"]},
		{"name":"D","stage":"plan","enabled":true},
		{"name":"E","stage":"review","parallel":true,"enabled":true,"depends_on":["审查"]}]}}`)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := Open(e.defaults, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if !reflect.DeepEqual(e.cfg.Team, next.cfg.Team) {
		t.Fatal("workflow configuration lost on restart")
	}
	task := Task{dispatch: &next.cfg}
	path := next.cfg.route(false)
	for _, tc := range []struct {
		feedback string
		roles    []role
		want     string
	}{
		{"", path.before, "规划/A+B/C/D"},
		{"修正", path.before, "规划/A/D"},
		{"", path.after, "审查/E"},
	} {
		task.Feedback = tc.feedback
		waves, err := roleWaves(task, tc.roles)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, wave := range waves {
			var names []string
			for _, r := range wave {
				names = append(names, r.name)
			}
			got = append(got, strings.Join(names, "+"))
		}
		if strings.Join(got, "/") != tc.want {
			t.Fatalf("got %v, want %s", got, tc.want)
		}
	}
	if _, err := e.runReviewers(t.Context(), task, nil, agent.Task{}, agent.Proposal{}); err == nil {
		t.Fatal("empty review accepted")
	}
}

// A pair of channel rendezvous proves concurrent planning and review without
// assuming a particular clock speed. Later requests must only see complete,
// deterministically merged advice; no veto may lead to publication.
func TestOrchestrationParallelCallsAndVeto(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"agents":{
		"main":{"model":"writer"},"planner":{"enabled":true,"model":"planner"},"reviewer":{"model":"critic"},
		"specialists":[
			{"name":"Research","model":"research","stage":"plan","enabled":true,"parallel":true},
			{"name":"Combine","model":"combine","stage":"plan","enabled":true,"parallel":true,"depends_on":["规划","Research"]},
			{"name":"Initial","model":"initial","stage":"plan","enabled":true,"when":"first"},
			{"name":"Repair","model":"repair","stage":"plan","enabled":true,"when":"repair"},
			{"name":"Veto","model":"veto","stage":"review","enabled":true,"parallel":true},
			{"name":"Audit","model":"audit","stage":"review","enabled":true,"parallel":true,"depends_on":["Veto"]}]}}`)
	var tests atomic.Int32
	test := e.test
	e.test = func(ctx context.Context, image string, command []string, files map[string]string) (string, error) {
		tests.Add(1)
		return test(ctx, image, command, files)
	}
	type barrier struct{ plan, review chan struct{} }
	rounds := [2]barrier{{make(chan struct{}), make(chan struct{})}, {make(chan struct{}), make(chan struct{})}}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	transport := settingsTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var msg struct {
			Model    string
			Messages []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil || len(msg.Messages) != 2 {
			return nil, errors.New("invalid chat envelope")
		}
		var req struct{ Advice, Feedback string }
		if err := json.Unmarshal([]byte(msg.Messages[1].Content), &req); err != nil {
			return nil, err
		}
		attempt := 0
		if req.Feedback != "" {
			attempt = 1
		}
		wave := rounds[attempt]
		seek := func(ch chan struct{}) error {
			select {
			case <-ch:
				return nil
			case <-ctx.Done():
				return errors.New("expected parallel calls")
			}
		}
		answer := fmt.Sprintf(`{"advice":"%s"}`, msg.Model)
		want := ""
		const plans = "[规划] planner\n[Research] research\n"
		const combined = plans + "[Combine] combine\n"
		all := combined + "[Initial] initial\n"
		if attempt == 1 {
			all = combined + "[Repair] repair\n"
		}
		switch msg.Model {
		case "planner":
			if err := seek(wave.plan); err != nil {
				return nil, err
			}
		case "research":
			close(wave.plan)
		case "combine":
			want = plans
		case "initial", "repair":
			want = combined
			if (msg.Model == "repair") != (attempt == 1) {
				t.Error("conditional advisor ran in wrong attempt")
			}
		case "writer":
			want = all
			answer = `{"summary":"changed","edits":[{"path":"src/y","before":"old","after":"new"}]}`
		case "critic", "veto", "audit":
			want = all
			if tests.Load() != int32(attempt+1) {
				t.Error("review started before verification")
			}
			answer = `{"approved":true,"feedback":"ok"}`
			switch msg.Model {
			case "critic":
				if err := seek(wave.review); err != nil {
					return nil, err
				}
			case "veto":
				close(wave.review)
				if attempt == 0 {
					answer = `{"approved":false,"feedback":"must change"}`
				}
			case "audit":
				if attempt == 0 {
					t.Error("ran dependent after veto")
				}
			}
		default:
			return nil, errors.New("unexpected role")
		}
		if req.Advice != want {
			t.Errorf("model %s got advice %q, want %q", msg.Model, req.Advice, want)
		}
		body := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`, answer)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	e.models = &agent.Client{BaseURL: e.cfg.Endpoint, APIKey: "unused", HTTPClient: &http.Client{Transport: transport}}
	job := e.db.Tasks[0]
	if !e.step(ctx) || job.Status != "queued" || len(job.Calls) != 7 || !strings.Contains(job.Feedback, "Veto") || len(f.publications) != 0 || e.reserved != 0 {
		t.Fatalf("parallel rejection lost: status=%s feedback=%s calls=%d", job.Status, job.Feedback, len(job.Calls))
	}
	job.Next = time.Time{}
	if !e.step(ctx) || job.Status != "pr_open" || len(job.Calls) != 15 || len(f.publications) != 1 || tests.Load() != 2 {
		t.Fatalf("repair routing failed: status=%s feedback=%s calls=%d", job.Status, job.Feedback, len(job.Calls))
	}
	if e.reserved != 0 || math.Abs(job.Cost-15*110.0/1e6) > 1e-10 || e.db.Spent != job.Cost {
		t.Fatal("incorrect parallel settlement")
	}
}

func TestOrchestrationWaveCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	var settled atomic.Bool
	_, err := runWave(ctx, []role{{name: "reject"}, {name: "slow"}}, func(r role) (string, error) {
		if r.name == "reject" {
			select {
			case <-started:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			cancel()
			return "", errors.New("veto")
		}
		close(started)
		<-ctx.Done()
		settled.Store(true)
		return "", ctx.Err()
	})
	if err == nil || !strings.Contains(err.Error(), "veto") || !errors.Is(err, context.Canceled) || !settled.Load() {
		t.Fatal("in-flight node was not joined", err)
	}
	if _, err := runWave(ctx, []role{{name: "later"}}, func(role) (string, error) { t.Error("started after cancellation"); return "", nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
