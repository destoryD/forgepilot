package pilot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// Save precisely the team returned by the preview. Inherited model names
// alone cannot distinguish a template specialist from a fixed role, so check
// the actual system prompts and the advice handed to each subsequent call.
func TestWorkflowSourceTemplateRuntime(t *testing.T) {
	const analysis, review = "依赖维护 · 分析", "依赖维护 · 复核"
	for _, source := range []string{"issue", "manual"} {
		t.Run(source, func(t *testing.T) {
			e, _ := liveHarness(t)
			applyPolicy(t, e, `{"require_approval":true,"agents":{
				"main":{"model":"writer","prompt":"initial implementation"},
				"reviewer":{"model":"critic","prompt":"independent review"},
				"repair":{"model":"repair","enabled":true,"prompt":"keep the API"}
			}}`)
			req := workflowInput(t, e, "dependencies", `{}`)
			req.TemplateScope = "source"
			preview, err := e.PreviewWorkflow(req)
			if err != nil {
				t.Fatal(err)
			}
			team := preview.Agents
			fixed := team
			fixed.Specialists = nil
			if preview.TemplateScope != "source" || !reflect.DeepEqual(fixed, e.cfg.team()) || len(team.Specialists) != 2 {
				t.Fatal("scoped template changed fixed roles or mutated current settings")
			}
			for i, name := range []string{analysis, review} {
				s := team.Specialists[i]
				if !s.Enabled || s.Name != name || !slices.Equal(s.Sources, []string{"issue"}) || s.Prompt == "" {
					t.Fatal("missing source-bound role", name)
				}
			}
			if _, err := e.ApplySettings(SettingsPatch{Revision: preview.Revision, Values: fields{"agents": teamJSON(t, team)}}); err != nil {
				t.Fatal(err)
			}
			if source == "manual" {
				if err := e.Action(e.db.Tasks[0].ID, "pause"); err != nil {
					t.Fatal(err)
				}
				if err := e.Create(req.Repo, "Update library", "Keep interfaces stable."); err != nil {
					t.Fatal(err)
				}
			}
			x, repo := bootCallSnapshot(t, e, callSnapshot(t, e))
			if !reflect.DeepEqual(x.cfg.team(), team) {
				t.Fatal("saved team changed across restart")
			}
			if source == "manual" {
				manual := workflowInput(t, x, "", `{}`)
				manual.Source = source
				if preview, err = x.PreviewWorkflow(manual); err != nil {
					t.Fatal(err)
				}
			}
			var calls []string
			repair := false
			transport := settingsTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				var envelope struct {
					Model    string
					Messages []struct{ Content string }
				}
				var input struct{ Advice, Feedback string }
				if json.NewDecoder(r.Body).Decode(&envelope) != nil || len(envelope.Messages) != 2 ||
					json.Unmarshal([]byte(envelope.Messages[1].Content), &input) != nil {
					t.Fatal("malformed model request")
				}
				system := envelope.Messages[0].Content
				var name string
				reply := `{"approved":true,"feedback":"ok"}`
				switch {
				case strings.Contains(system, team.Specialists[0].Prompt):
					name, reply = analysis, `{"advice":"check the lockfile"}`
				case strings.Contains(system, team.Specialists[1].Prompt):
					name = review
					if !repair {
						reply = `{"approved":false,"feedback":"recheck compatibility"}`
					}
				case envelope.Model == "critic":
					name = "审查"
				case envelope.Model == "writer" || envelope.Model == "repair":
					name = "主 Agent"
					if envelope.Model == "repair" {
						name = "返修"
					}
					reply = `{"summary":"updated","edits":[{"path":"src/y","before":"old","after":"new"}]}`
				default:
					t.Fatal("unexpected model", envelope.Model)
				}
				wantAdvice := ""
				if source == "issue" && name != analysis {
					wantAdvice = "[" + analysis + "] check the lockfile\n"
				}
				if input.Advice != wantAdvice || strings.Contains(input.Feedback, "recheck compatibility") != repair ||
					source == "manual" && strings.Contains(system, "[ForgePilot/dependencies/") {
					t.Fatal("incorrect source or phase handoff", name, input)
				}
				calls = append(calls, name)
				return catalogResponse(200, fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":80,"completion_tokens":20}}`, reply)), nil
			})
			client := &agent.Client{HTTPClient: &http.Client{Transport: transport}}
			job := x.db.Tasks[0]
			run := func(attempt workflowAttempt, want ...string) {
				t.Helper()
				x.models = client
				calls = nil
				var projected []string
				for _, wave := range attempt.Waves {
					for _, role := range wave.Roles {
						projected = append(projected, role.Name)
					}
				}
				quote := routeSnapshot(t, x, job.ID)
				sub, task := callJob(t, x)
				if task.ID != job.ID || task.Source != source || !slices.Equal(projected, want) || attempt.Reserved <= 0 {
					t.Fatal("incorrect preview or claim", task.Source, projected)
				}
				checkCallSpend(t, attempt.Reserved, quote.AttemptUSD, x.reserved)
				x.work(t.Context(), sub, task)
				if !slices.Equal(calls, want) || len(repo.publications) != 0 || len(x.db.Inflight) != 0 {
					t.Fatal("dispatch disagrees with preview", calls, job.Status, job.Error)
				}
				checkCallSpend(t, 0, x.reserved)
				checkCallSpend(t, float64(len(job.Calls))*.0001, job.Cost, x.db.Spent, x.db.RepoSpend[job.Repo])
			}
			if source == "issue" {
				run(preview.First, analysis, "主 Agent", "审查", review)
				if job.Status != "queued" || len(x.db.Pending) != 0 || len(job.Calls) != 4 ||
					!bool(job.Calls[3].ReviewRejected) || job.Calls[3].Name != review || !strings.Contains(job.Feedback, "recheck compatibility") {
					t.Fatal("specialist refusal did not veto the approved patch", job.Status, job.Feedback)
				}
				x, repo = bootCallSnapshot(t, x, callSnapshot(t, x))
				job = x.find(job.ID)
				job.Next, repair = time.Time{}, true
				run(preview.Repair, analysis, "返修", "审查", review)
				checkCallSpend(t, .0008, job.Cost)
				checkCallSpend(t, .0002, x.db.RoleSpend["specialist:1"], x.db.RoleSpend["specialist:2"], x.db.RoleSpend["reviewer"])
			} else {
				run(preview.First, "主 Agent", "审查")
				checkCallSpend(t, .0002, job.Cost)
				checkCallSpend(t, 0, x.db.RoleSpend["specialist:1"], x.db.RoleSpend["specialist:2"])
			}
			if job.Status != "awaiting_approval" || len(x.db.Pending) != 1 || job.ApprovalID == "" {
				t.Fatal("expected manual approval", job.Status, job.Error)
			}
			callSnapshot(t, x)
		})
	}
}
