package pilot

import (
	"bytes"
	"context"
	"errors"
	"forgepilot/internal/forge"
	"os"
	"testing"
)

type auditObsoletePublication struct {
	*recorder
	rejection error
}

func (a auditObsoletePublication) PublishTracked(context.Context, forge.Publication, forge.PublicationProof, func(forge.PublicationProof) error) (forge.Pull, error) {
	return forge.Pull{}, a.rejection
}

// execute returns before work reacquires e.mu. A concurrent writer in that
// interval must never persist a publication without its recovery journal.
func TestAuditPublicationInterleavedSave(t *testing.T) {
	for _, reject := range []error{forge.ErrBaseChanged, forge.ErrNoProgress} {
		t.Run(reject.Error(), func(t *testing.T) {
			e, f := liveHarness(t)
			e.forge = auditObsoletePublication{f, reject}
			ctx, job, ok := e.claim(t.Context())
			if !ok {
				t.Fatal("missing claim")
			}
			defer e.active[job.ID]()
			if err := e.execute(ctx, job, &result{}); !errors.Is(err, reject) {
				t.Fatalf("expected %v, got %v", reject, err)
			}
			if err := e.Pause(true); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(e.path)
			if err != nil {
				t.Fatal(err)
			}
			if err = CheckState("live", bytes.NewReader(raw)); err != nil {
				t.Fatalf("persisted invalid state before worker completion: %v", err)
			}
			// A normal worker completion discards the obsolete journal at
			// exactly the same time as it decides whether to retry.
			next, recorder := liveHarness(t)
			next.forge = auditObsoletePublication{recorder, reject}
			if !next.step(t.Context()) {
				t.Fatal("job not dispatched")
			}
			task := next.db.Tasks[0]
			want := "queued"
			if errors.Is(reject, forge.ErrNoProgress) {
				want = "failed"
			}
			if task.Status != want || len(next.db.Pending) != 0 || task.JournalDigest != "" {
				t.Fatalf("unexpected final publication state %s", task.Status)
			}
			after, err := os.ReadFile(next.path)
			if err != nil {
				t.Fatal(err)
			}
			if err = CheckState("live", bytes.NewReader(after)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
