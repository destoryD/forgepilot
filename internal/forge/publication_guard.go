package forge

import "context"

// PublicationWrite identifies an operation that is still preventable.
type PublicationWrite string

const (
	BeforeRefWrite       PublicationWrite = "before_ref_write"
	BeforePullCheckpoint PublicationWrite = "before_pull_checkpoint"
	BeforePullWrite      PublicationWrite = "before_pull_write"
)

type publicationGuardKey struct{}

// WithPublicationGuard installs a synchronous check for this publication.
// A nil guard preserves the existing context, including any parent guard.
// The final check runs after the durable PR checkpoint. A refusal there
// leaves that checkpoint sealed for read-only reconciliation.
func WithPublicationGuard(ctx context.Context, guard func(context.Context, PublicationWrite) error) context.Context {
	if ctx == nil {
		cancelled, cancel := context.WithCancel(context.Background())
		cancel()
		return cancelled
	}
	if guard == nil {
		return ctx
	}
	return context.WithValue(ctx, publicationGuardKey{}, guard)
}

func checkPublicationGuard(ctx context.Context, op PublicationWrite) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	guard, _ := ctx.Value(publicationGuardKey{}).(func(context.Context, PublicationWrite) error)
	if guard == nil {
		return nil
	}
	err := guard(ctx, op)
	if stopped := ctx.Err(); stopped != nil {
		return stopped
	}
	return err
}
