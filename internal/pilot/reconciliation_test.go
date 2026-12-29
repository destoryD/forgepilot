package pilot

import (
	"context"
	"forgepilot/internal/forge"
	"testing"
	"time"
)

type publicationError struct {
	*recorder
	err error
}

func (x publicationError) PublishTracked(context.Context, forge.Publication, forge.PublicationProof, func(forge.PublicationProof) error) (forge.Pull, error) {
	return forge.Pull{}, x.err
}

func TestPublicationReconciliation(t *testing.T) {
	for _, err := range []error{forge.ErrNoProgress, forge.ErrPublicationConflict} {
		e, f := liveHarness(t)
		e.forge = publicationError{f, err}
		if !e.step(t.Context()) || e.db.Tasks[0].Status != "failed" || (len(e.db.Pending) > 0) != (err == forge.ErrPublicationConflict) {
			t.Fatal("repeated unsafe publication", err)
		}
	}
	e, f := liveHarness(t)
	f.loseResponse = true
	e.step(t.Context())
	job := e.db.Tasks[0]
	p := e.db.Pending[job.ID]
	if p.PreparedAt.IsZero() {
		t.Fatal("missing frozen timestamp")
	}
	p.Changes["src/y"] = "unexpected"
	job.Next = time.Time{}
	f.loseResponse = false
	if !e.step(t.Context()) || job.Status != "failed" || len(f.publications) != 1 {
		t.Fatal("changed journal replayed")
	}
}
