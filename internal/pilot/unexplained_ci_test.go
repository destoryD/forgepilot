package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forgepilot/internal/forge"
)

const manualCIWorkflow = `{"workflow":{"manual_unexplained_ci":true}}`
const manualCIRepo = `{"repo_policies":[{"repo":"demo/checkout","manual_unexplained_ci":true}]}`

func TestManualUnexplainedCIConfig(t *testing.T) {
	cfg, _ := ReadConfig("")
	cfg.Workflow = &Workflow{ManualCI: true}
	cfg.RepoPolicies = RepoPolicies{{Repo: "demo/checkout", ManualReview: true}}
	if bytes.Contains(mustMarshalPolicy(t, cfg), []byte("manual_unexplained_ci")) {
		t.Fatal("default flag changed old configuration fingerprints")
	}
	file := filepath.Join(t.TempDir(), "config.json")
	e, _ := liveHarness(t)
	original := e.revision()
	for _, flag := range []string{"null", "0", "1", `"true"`, "{}", "[]", "false", "true"} {
		valid := flag == "true" || flag == "false"
		for _, input := range []string{manualCIWorkflow, manualCIRepo} {
			raw := strings.Replace(input, "true", flag, 1)
			if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			config, err := ReadConfig(file)
			if (err == nil) != valid || valid && config.effectivePolicy("demo/checkout").ManualUnexplainedCI != (flag == "true") {
				t.Fatalf("deployment check %s: %v", raw, err)
			}
			patch := policyPatch(t, e, raw)
			preview, err := e.PreviewWorkflow(WorkflowPreviewRequest{Revision: original, Repo: "demo/checkout", Source: "manual", Values: patch.Values})
			if (err == nil) != valid || valid && preview.Policy.ManualUnexplainedCI != (flag == "true") || !valid && e.UpdateSettings(patch) == nil || e.revision() != original {
				t.Fatalf("preview/edit check %s: %v", raw, err)
			}
			for _, settings := range []string{`{"values":` + raw + `}`, `{"history":[{"values":` + raw + `}]}`} {
				stored := fmt.Sprintf(`{"mode":"demo","schema_version":%d,"settings":%s}`, stateSchema, settings)
				if err := CheckState("demo", strings.NewReader(stored)); (err == nil) != valid {
					t.Fatalf("stored policy %s: %v", settings, err)
				}
			}
		}
	}
	// Workflow still uses the strict enclosing configuration contract.
	for _, bad := range []string{`{"workflow":{"unknown":true}}`, `{"workflow":{"Manual_Unexplained_CI":true}}`, `{"workflow":{"manual_unexplained_ci":true,"manual_unexplained_ci":false}}`} {
		if e.UpdateSettings(policyPatch(t, e, bad)) == nil || e.revision() != original {
			t.Fatal("invalid workflow accepted", bad)
		}
	}
	before := e.cfg.reservation()
	applyPolicy(t, e, manualCIRepo)
	applyPolicy(t, e, manualCIWorkflow)
	enabled := e.Settings(true)
	if e.cfg.reservation() != before || !enabled.Config.Workflow.ManualUnexplainedCI || !enabled.Config.RepoPolicies[0].ManualUnexplainedCI {
		t.Fatal("policy lost or model reservation changed")
	}
	exported, _ := json.Marshal(enabled.Config)
	if bytes.Count(exported, []byte(`"manual_unexplained_ci":true`)) != 2 {
		t.Fatal("settings missing from exported config")
	}
	applyPolicy(t, e, `{"workflow":{"manual_unexplained_ci":false},"repo_policies":[]}`)
	preview, err := e.PreviewVersion(enabled.Revision)
	if err != nil || !bytes.Contains(preview.Changes["workflow"], []byte("manual_unexplained_ci")) || !bytes.Contains(preview.Changes["repo_policies"], []byte("manual_unexplained_ci")) {
		t.Fatal("history lost CI policy", err)
	}
}

func TestManualUnexplainedCIAsAdditionalTrigger(t *testing.T) {
	policy := RepoPolicy{ManualUnexplainedCI: true}
	for _, tc := range []struct {
		status forge.Status
		want   bool
	}{
		{forge.Status{State: "failed", CIUnexplained: true}, true},
		{forge.Status{State: "failed", Feedback: ""}, false},
		{forge.Status{State: "conflict", Failed: true, CIUnexplained: true}, true},
		{forge.Status{State: "changes_requested", CIUnexplained: true}, false},
		{forge.Status{State: "changes_requested", Failed: true}, false},
	} {
		if policy.manualFeedback(tc.status) != tc.want || (RepoPolicy{}).manualFeedback(tc.status) {
			t.Fatal(tc)
		}
	}
	for _, p := range []RepoPolicy{{ManualCI: true}, {ManualConflict: true}, {ManualReview: true}} {
		p.ManualUnexplainedCI = true
		if !p.manualFeedback(forge.Status{State: "changes_requested", Failed: true, Conflict: true}) {
			t.Fatal("existing manual condition lost")
		}
	}
}

func TestManualUnexplainedCIOnlyOnce(t *testing.T) {
	e, f := liveHarness(t)
	applyPolicy(t, e, `{"workflow":{"manual_unexplained_ci":true},"repo_policies":[{"repo":"demo/checkout","manual_unexplained_ci":false}]}`)
	if !e.step(t.Context()) {
		t.Fatal("publish")
	}
	job := e.db.Tasks[0]
	before, link := job.Cost, job.PR
	f.status = taskSignal(job, "changes_requested", "review feedback")
	f.status.Failed, f.status.CIUnexplained = true, true
	stop := func() {
		t.Helper()
		if err := e.SyncPRs(t.Context(), job.ID); err != nil || job.Status != "failed" || !strings.Contains(job.Error, unexplainedCIReason) || !strings.Contains(job.Error, "review feedback") || job.PR != link || e.step(t.Context()) {
			t.Fatal("unexplained concurrent CI did not stop automatic repair", err, job.Error)
		}
	}
	stop()
	if len(f.requested) != 1 || job.Cost != before || e.Action(job.ID, "retry") != nil || !job.ManualRepair || !e.step(t.Context()) || job.Status != "pr_open" || job.ManualRepair {
		t.Fatal("manual retry lost", job.Error)
	}
	stop()
	if len(f.requested) != 2 || len(f.publications) != 2 || f.publications[1].ExpectedPR != job.Number || e.db.PRs != 1 {
		t.Fatal("manual authorization escaped its attempt")
	}
}

func TestManualUnexplainedCIAtDispatch(t *testing.T) {
	for _, mode := range []string{"initial", "late", "released", "explained", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			e, f, job := queuedCorrection(t)
			if mode != "late" && mode != "disabled" {
				applyPolicy(t, e, manualCIRepo)
			}
			f.status.CIUnexplained = mode != "explained"
			before := job.Cost
			ctx, claimed := callJob(t, e)
			if mode == "late" {
				applyPolicy(t, e, manualCIWorkflow)
			}
			if mode == "released" {
				applyPolicy(t, e, `{"repo_policies":[]}`)
			}
			e.work(t.Context(), ctx, claimed)
			if mode == "explained" || mode == "disabled" {
				if job.Status != "pr_open" || len(f.requested) != 2 || len(f.publications) != 2 {
					t.Fatal("ordinary repair blocked", job.Error)
				}
				return
			}
			if job.Status != "failed" || !strings.Contains(job.Error, unexplainedCIReason) || job.Cost != before || len(f.requested) != 1 || len(e.db.Inflight) != 0 || len(e.db.Pending) != 0 || len(f.publications) != 1 {
				t.Fatal("paid or requeued manual-only repair", job.Status, job.Error)
			}
		})
	}
}

func TestManualUnexplainedCILatePolicy(t *testing.T) {
	e, f, job := queuedCorrection(t)
	f.status.CIUnexplained = true
	ctx, claimed := callJob(t, e)
	r, _ := e.cfg.repo(job.Repo)
	if err := e.recheckRepair(ctx, &claimed, r, "base", &result{}); err != nil {
		t.Fatal(err)
	}
	writer := claimed.dispatch.route(true).writer
	release, err := e.acquireModel(ctx, claimed, writer)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	applyPolicy(t, e, manualCIRepo)
	rec := CallRecord{Attempt: claimed.Attempt, Name: writer.name, Stage: writer.stage, Provider: "default", Model: writer.profile.Model}
	if _, err = e.beginCall(ctx, claimed, "running", "blocked", rec, writer); !errors.Is(err, errUnexplainedCI) || len(e.db.Inflight) != 0 {
		t.Fatal("new guard ignored before call", err)
	}
	if err = e.preparePublication(ctx, claimed, "approved", forge.Publication{}, 1, &result{}); !errors.Is(err, errUnexplainedCI) || len(e.db.Pending) != 0 {
		t.Fatal("new guard ignored before publication", err)
	}
}
