package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"forgepilot/internal/forge"
)

func webhook(n int, kind string) WebhookSignal {
	return WebhookSignal{ID: fmt.Sprintf("cc63a728-21cc-401e-ba23-%012x", n), Digest: digest(n), Repo: "Demo/checkout", Kind: kind}
}

func sendSignal(t *testing.T, e *Engine, s WebhookSignal) {
	t.Helper()
	if err := e.AcceptWebhook(s); err != nil {
		t.Fatal(err)
	}
}

func TestWebhookAccessAndPersistence(t *testing.T) {
	demo := offline(t)
	demo.EnableWebhooks()
	sendSignal(t, demo, webhook(1, "issue"))
	if demo.WebhooksEnabled() || len(demo.db.Webhooks) != 0 {
		t.Fatal("demo accepted webhook")
	}

	e, f := liveHarness(t)
	s := webhook(1, "issue")
	sendSignal(t, e, s)
	if len(e.db.Webhooks) != 0 {
		t.Fatal("ingress enabled by default")
	}
	e.EnableWebhooks()
	invalid := s
	invalid.ID = "missing"
	if e.AcceptWebhook(invalid) != ErrWebhookInvalid {
		t.Fatal("accepted malformed delivery")
	}
	unknown := s
	unknown.Repo = "other/repo"
	sendSignal(t, e, unknown)
	sendSignal(t, e, webhook(2, "manual"))
	e.cfg.Disabled = []string{"demo/checkout"}
	sendSignal(t, e, s)
	e.cfg.Disabled = nil
	e.cfg.Scanners = []string{"todo"}
	sendSignal(t, e, s)
	e.cfg.Scanners = []string{"issue"}
	if len(e.db.Webhooks) != 0 {
		t.Fatal("accepted unauthorized webhook")
	}

	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	sendSignal(t, e, s)
	otherID, otherBody := s, s
	otherID.ID = webhook(2, "issue").ID
	otherBody.Digest = digest(3)
	sendSignal(t, e, otherID)
	sendSignal(t, e, otherBody)
	sendSignal(t, e, webhook(4, "issue"))
	e.webhookStep(t.Context())
	if len(e.db.Webhooks) != 2 || e.db.Webhooks[0].Status != "pending" || e.db.Webhooks[1].Status != "coalesced" {
		t.Fatal("invalid coalescing", e.db.Webhooks)
	}
	b, err := e.View()
	if err != nil || bytes.Contains(b, []byte(s.ID)) || bytes.Contains(b, []byte(s.Digest)) {
		t.Fatal("delivery exposed", err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	live, err := Open(e.cfg, f, f, e.test)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	if err = live.Pause(false); err != nil {
		t.Fatal(err)
	}
	live.webhookStep(t.Context())
	if live.db.Webhooks[0].Attempts != 0 {
		t.Fatal("restored state enabled worker")
	}
	live.EnableWebhooks()
	sendSignal(t, live, s)
	live.webhookStep(t.Context())
	if len(live.db.Webhooks) != 2 || live.db.Webhooks[0].Status != "ok" || len(live.db.Tasks) != 1 {
		t.Fatal("not idempotent after restart")
	}
	sendSignal(t, live, webhook(5, "issue"))
	live.cfg.Disabled = []string{"demo/checkout"}
	live.webhookStep(t.Context())
	if live.db.Webhooks[2].Status != "unavailable" {
		t.Fatal("did not recheck repository policy")
	}
}

func TestWebhookRequeriesManagedPR(t *testing.T) {
	e, f := liveHarness(t)
	e.EnableWebhooks()
	pr := webhook(1, "pr")
	pr.Number = 9
	sendSignal(t, e, pr)
	if len(e.db.Webhooks) != 0 {
		t.Fatal("accepted an unmanaged PR")
	}
	if !e.step(t.Context()) {
		t.Fatal("missing mock PR")
	}
	task := e.db.Tasks[0]
	pr.Number = 7
	sendSignal(t, e, pr)
	if len(e.db.Webhooks) != 0 {
		t.Fatal("accepted an unrelated PR")
	}
	pr.Number = 9
	sendSignal(t, e, pr)
	if e.db.Webhooks[0].TaskID != task.ID {
		t.Fatal("PR not scoped")
	}
	f.status = taskSignal(task, "open", "")
	e.webhookStep(t.Context())
	if task.Status != "pr_open" || e.db.Webhooks[0].Status != "ok" {
		t.Fatal("PR signal trusted without API state")
	}
	ci := webhook(2, "ci")
	ci.HeadSHA = task.Head
	sendSignal(t, e, ci)
	f.status = taskSignal(task, "failed", "API says lint failed")
	e.webhookStep(t.Context())
	if e.db.Webhooks[1].Kind != "pr" || task.Status != "queued" || task.Next.IsZero() || len(f.publications) != 1 || len(f.requested) != 1 {
		t.Fatal("CI skipped managed retry path", task)
	}
	sendSignal(t, e, webhook(3, "pr"))
	if len(e.db.Webhooks) != 2 {
		t.Fatal("empty PR matched")
	}
}

func TestWebhookBaseCIScanWithApproval(t *testing.T) {
	e, f := liveHarness(t)
	e.EnableWebhooks()
	ci := webhook(1, "ci")
	ci.Failed, ci.HeadSHA, ci.HeadBranch = true, "example", "main"
	sendSignal(t, e, ci)
	if len(e.db.Webhooks) != 0 {
		t.Fatal("scanner disabled")
	}
	e.cfg.Scanners = []string{"ci"}
	e.cfg.Approval = true
	ci.HeadBranch = "fork"
	sendSignal(t, e, ci)
	ci.HeadBranch, ci.Failed = "main", false
	sendSignal(t, e, ci)
	if len(e.db.Webhooks) != 0 {
		t.Fatal("spurious CI signal")
	}
	ci.Failed = true
	sendSignal(t, e, ci)
	e.webhookStep(t.Context())
	if len(e.db.Tasks) != 2 || e.db.Tasks[0].Source != "ci" || len(f.requested) != 0 || len(f.publications) != 0 {
		t.Fatal("skipped queue")
	}
	e.cfg.Workers = 1
	task := e.db.Tasks[0]
	if err := e.Action(task.ID, "prioritize"); err != nil {
		t.Fatal(err)
	}
	if !e.step(t.Context()) || task.Status != "awaiting_approval" || len(f.publications) != 0 {
		t.Fatal("skipped approval", task)
	}
}

type webhookForge struct {
	*recorder
	called int
	cancel context.CancelFunc
}

func (f *webhookForge) Issues(ctx context.Context, repo, label string) ([]forge.Issue, error) {
	f.called++
	if f.cancel != nil {
		f.cancel()
		return nil, ctx.Err()
	}
	return []forge.Issue{{Number: 42, Title: "fresh API data", Body: repo + " " + label}}, nil
}

func TestWebhookCancellationRetriesAndIdempotency(t *testing.T) {
	e, f := liveHarness(t)
	e.EnableWebhooks()
	mock := &webhookForge{recorder: f}
	e.forge = mock
	sendSignal(t, e, webhook(1, "issue"))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	mock.cancel = cancel
	e.runWebhooks(ctx)
	d := &e.db.Webhooks[0]
	if d.Status != "pending" || d.Attempts != 0 || mock.called != 1 {
		t.Fatal("cancelled delivery lost")
	}
	mock.cancel = nil
	e.scanning.Lock()
	e.webhookStep(t.Context())
	e.scanning.Unlock()
	if d.Status != "pending" || d.Attempts != 1 || !d.Next.After(now()) {
		t.Fatal("busy scanner missing backoff")
	}
	e.webhookStep(t.Context())
	if mock.called != 1 {
		t.Fatal("retry skipped backoff")
	}
	d.Next = time.Time{}
	e.webhookStep(t.Context())
	if mock.called != 2 || d.Attempts != 2 || d.Status != "ok" || e.db.Tasks[0].IssueNumber != 42 || e.db.Tasks[0].Description != "demo/checkout forgepilot" {
		t.Fatal("fresh issue scan failed", d)
	}
	sendSignal(t, e, webhook(2, "issue"))
	e.scanning.Lock()
	for i := 0; i < maxWebhookAttempts; i++ {
		e.db.Webhooks[1].Next = time.Time{}
		e.webhookStep(t.Context())
	}
	e.scanning.Unlock()
	if e.db.Webhooks[1].Status != "failed" {
		t.Fatal("unbounded webhook retries")
	}
}

func TestWebhookStorageAndBounds(t *testing.T) {
	e, _ := liveHarness(t)
	e.EnableWebhooks()
	for i := 1; i <= maxWebhookQueue+1; i++ {
		task := *e.db.Tasks[0]
		task.ID = fmt.Sprintf("%016x", i)
		task.Number = i
		task.Status = "pr_open"
		task.Branch = "forgepilot/" + task.ID
		task.PR = fmt.Sprintf("https://github.com/%s/pull/%d", task.Repo, i)
		task.Head = fmt.Sprintf("%040x", i)
		e.db.Bindings[task.ID] = PullIdentity{17, int64(i)}
		e.db.Tasks = append(e.db.Tasks, &task)
		s := webhook(i, "pr")
		s.Number = i
		err := e.AcceptWebhook(s)
		if i <= maxWebhookQueue && err != nil || i > maxWebhookQueue && !errors.Is(err, ErrWebhookBusy) {
			t.Fatal(i, err)
		}
	}
	if err := e.validateWebhooks(); err != nil {
		t.Fatal(err)
	}
	for len(e.db.Webhooks) < maxWebhookHistory {
		s := webhook(1000+len(e.db.Webhooks), "issue")
		e.db.Webhooks = append(e.db.Webhooks, WebhookDelivery{ID: s.ID, Digest: s.Digest, Repo: "demo/checkout", Base: "main", Kind: "issue", Status: "ok", Received: now()})
	}
	e.db.Webhooks[1].Status = "ok"
	sendSignal(t, e, webhook(500, "issue"))
	if len(e.db.Webhooks) != maxWebhookHistory || e.db.Webhooks[0].ID != webhook(1, "pr").ID || e.db.Webhooks[1].ID != webhook(3, "pr").ID {
		t.Fatal("evicted pending work")
	}
	b, err := json.Marshal(e.db)
	if err == nil {
		err = CheckState("live", bytes.NewReader(b))
	}
	if err != nil {
		t.Fatal("valid webhook state rejected", err)
	}
	e.db.Webhooks[0].Status = "running"
	e.db.Webhooks[0].Attempts = 1
	if err := e.validateWebhooks(); err != nil || e.db.Webhooks[0].Status != "pending" {
		t.Fatal("crash recovery failed", err)
	}
	e.db.Webhooks[0].TaskID = ""
	if e.validateWebhooks() == nil {
		t.Fatal("unscoped PR accepted")
	}
	e.db.Webhooks = e.db.Webhooks[:0]
	e.path = t.TempDir()
	if err := e.AcceptWebhook(webhook(1, "issue")); err != ErrWebhookStorage || len(e.db.Webhooks) != 0 || !e.db.Paused {
		t.Fatal("unpersisted delivery acknowledged", err)
	}
}

func TestWebhookConcurrentAdmission(t *testing.T) {
	e, _ := liveHarness(t)
	e.EnableWebhooks()
	done := make(chan error, 16)
	for i := 0; i < cap(done); i++ {
		go func() { done <- e.AcceptWebhook(webhook(1, "issue")) }()
	}
	for i := 0; i < cap(done); i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if len(e.db.Webhooks) != 1 || e.db.Webhooks[0].Status != "pending" {
		t.Fatal("duplicate accepted")
	}
}
