package pilot

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func TestPartialCachePriceGoal(t *testing.T) {
	const reserve = agent.GoalContextKiB*1024 + 2656
	// An estimated total includes the reported writes. At $100 per million
	// writes and $1 otherwise, only 2,848 of the first 10,848 inputs cost $1/M.
	for _, tc := range []struct {
		name, counters string
		want           agent.Usage
		estimated      bool
		cost           float64
	}{
		{"missing input", `"prompt_tokens_details":{"cache_write_tokens":8000}`,
			agent.Usage{Input: reserve, CacheWrite: 8000, Output: 7}, true, .802855},
		{"writes exceed reserve", `"prompt_tokens_details":{"cache_write_tokens":12000}`,
			agent.Usage{Input: 12000, CacheWrite: 12000, Output: 7}, true, 1.200007},
		{"reported input", `"prompt_tokens":9000,"prompt_tokens_details":{"cache_write_tokens":8000}`,
			agent.Usage{Input: 9000, CacheWrite: 8000, Output: 7}, false, .801007},
		{"writes exceed reported input", `"prompt_tokens":7000,"prompt_tokens_details":{"cache_write_tokens":8000}`,
			agent.Usage{Input: 7000, Output: 7}, false, .007007},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := openPlanning(t, t.TempDir(), &planFixture{recorder: &recorder{}})
			applyPolicy(t, e, `{"agents":{"planner":{"enabled":true,"model":"planner","context_kib":16,
				"max_tokens":700,"output_per_million_usd":1,"cache_write_per_million_usd":100}}}`)
			calls := 0
			client := &agent.Client{APIKey: "fixture-plan-key", HTTPClient: &http.Client{Transport: settingsTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				calls++
				if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" {
					t.Fatal("unexpected planning request")
				}
				body := `{"usage":{"completion_tokens":7,` + tc.counters + `}}`
				return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}}
			e.models = client
			input := PlanInput{Repo: e.cfg.Repos[0].Name, GoalBrief: agent.GoalBrief{Title: "inspect"}}
			quote, err := e.PreviewPlan(input)
			if err != nil {
				t.Fatal(err)
			}
			checkCallSpend(t, (reserve*100+700)/1e6, quote.Estimate)
			req := PlanRequest{PlanInput: input, Revision: quote.Revision, Key: "partial-cache-plan", Confirm: true}
			if result, err := e.DecomposeGoal(t.Context(), req); err == nil || len(result.Steps) != 0 || calls != 1 {
				t.Fatal("expected one failed planning request", calls, err)
			}
			next, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
			next.models = client
			if _, err := next.DecomposeGoal(t.Context(), req); err == nil || calls != 1 {
				t.Fatal("resent a billed planning request", calls, err)
			}
			for _, engine := range []*Engine{e, next} {
				if len(engine.db.Plans) != 1 || len(engine.db.Tasks)+len(engine.db.Goals) != 0 || engine.reserved != 0 {
					t.Fatal("unexpected admission or unsettled reservation")
				}
				p := engine.db.Plans[0]
				if p.Call.Status != "failed" || p.Estimated != tc.estimated || p.Call.Usage != tc.want {
					t.Errorf("estimated=%v usage=%+v, want estimated=%v usage=%+v", p.Estimated, p.Call.Usage, tc.estimated, tc.want)
				}
				checkCallSpend(t, tc.cost, p.Call.Cost, engine.db.Spent, engine.db.RepoSpend[req.Repo], engine.db.RoleSpend["planner"])
				checkCallSpend(t, float64(tc.want.CacheWrite)*100/1e6, p.Call.CacheWriteUSD)
			}
		})
	}
}
