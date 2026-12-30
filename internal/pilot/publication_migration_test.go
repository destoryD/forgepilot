package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"forgepilot/internal/forge"
)

func TestPublicationProofUpgrade(t *testing.T) {
	for _, status := range []string{"awaiting_approval", "queued", "publishing", "failed"} {
		t.Run(status, func(t *testing.T) {
			e, f := liveHarness(t)
			applyPolicy(t, e, `{"require_approval":true}`)
			if !e.step(t.Context()) {
				t.Fatal("missing approval")
			}
			task := e.db.Tasks[0]
			id, approval, hash := task.ID, task.ApprovalID, task.JournalDigest
			if status != "awaiting_approval" {
				if err := e.Decide(id, approval, "approve", ""); err != nil {
					t.Fatal(err)
				}
				task.Status = status
				task.Paused = status == "queued"
			}
			e.db.Proofs = nil
			e.db.Schema = 5
			omitClaimSettings(&e.db)
			raw, err := json.MarshalIndent(e.db, "", " ")
			if err != nil || CheckState("live", bytes.NewReader(raw)) != nil {
				t.Fatal("invalid v5 input")
			}
			if err = os.WriteFile(e.path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			x := reopenPublication(t, e, f, f)
			backup, err := os.ReadFile(e.path + ".v5.bak")
			if err != nil || !bytes.Equal(raw, backup) || x.db.Schema != stateSchema || x.validateState() != nil || x.step(t.Context()) {
				t.Fatal("unsafe upgrade", err)
			}
			y := reopenPublication(t, x, f, f)
			cur := y.find(id)
			if cur.JournalDigest != hash || digest(y.db.Pending[id]) != hash {
				t.Fatal("lost reviewed publication")
			}
			if status == "awaiting_approval" {
				if cur.ApprovalID != approval || len(y.db.Proofs) != 0 || y.Decide(id, approval, "approve", "") != nil || y.db.Proofs[id].Stage != "ready" ||
					!y.step(t.Context()) || cur.Status != "pr_open" || len(f.publications) != 1 || len(f.requested) != 1 {
					t.Fatal("valid review lost")
				}
				return
			}
			if cur.Status != "failed" || cur.Paused || y.db.Proofs[id].Stage != "legacy" || !errors.Is(y.Action(id, "retry"), errLegacyPublication) ||
				y.Action(id, "cancel") == nil || y.Action(id, "archive") == nil || y.step(t.Context()) || len(f.publications) > 0 || len(f.requested) != 1 {
				t.Fatal("ambiguous legacy publication became replayable")
			}
			detail, err := y.TaskDetail(AdminEntry(), id, "")
			if err != nil || !bytes.Contains(detail.Body, []byte(`"publication_stage":"legacy"`)) {
				t.Fatal("missing migration warning")
			}
		})
	}
}

func TestPublicationProofOfflineGuard(t *testing.T) {
	e, f := liveHarness(t)
	e.forge = &scriptedPublisher{recorder: f, publish: func(p forge.Publication, _ forge.PublicationProof, save func(forge.PublicationProof) error) (forge.Pull, error) {
		ref, next := publicationStages(p)
		if save(ref) != nil || save(next) != nil {
			t.Fatal("cannot prepare recovery")
		}
		return forge.Pull{}, errors.New("no response")
	}}
	if !e.step(t.Context()) {
		t.Fatal("no publication")
	}
	id := e.db.Tasks[0].ID
	q := e.db.Proofs[id]
	raw := string(publicationSnapshot(t, e, id, q))
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	serialized, _ := json.Marshal(q)
	for _, pair := range [][2]string{
		{`"schema_version":` + strconv.Itoa(stateSchema), `"schema_version":5`},
		{`"publication_proofs":{`, `"publication_proofs":{"extra":` + string(serialized) + `,`},
		{`"publication_proofs":{`, `"publication_proofs":null,"other":{`},
		{`"publication_proofs":{`, `"publication_proofs":{},"other":{`},
		{`"publication_proofs":{`, `"publication_proofs":{},"publication_proofs":{`},
		{string(serialized), `null`},
		{`"repo_id":17`, `"repo_id":null`},
		{`"stage":"create"`, `"stage":"legacy"`},
		{`"stage":"create"`, `"stage":"ref"`},
		{`"stage":"create"`, `"Stage":"create"`},
		{`"stage":"create"`, `"stage":"create","extra":0`},
		{`"stage":"create"`, `"stage":"create","pr_id":null`},
		{`"publication_digest":"` + q.Digest + `"`, `"publication_digest":"` + strings.Repeat("5", 64) + `"`},
		{`"journal_digest":"` + q.Digest + `"`, `"journal_digest":""`},
		{q.Marker, ""},
	} {
		bad := strings.Replace(raw, pair[0], pair[1], 1)
		if bad == raw || CheckState("live", strings.NewReader(bad)) == nil {
			t.Fatalf("offline accepted or fixture mismatch: %s", pair[1])
		}
		if err := os.WriteFile(e.path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if x, err := Open(e.defaults, f, f, e.test); err == nil {
			x.Close()
			t.Fatal("opened corrupt proof")
		}
		if after, err := os.ReadFile(e.path); err != nil || string(after) != bad {
			t.Fatal("overwrote corrupt proof")
		}
	}
}
