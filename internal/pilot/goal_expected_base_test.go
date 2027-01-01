package pilot

import (
	"strings"
	"testing"
)

func TestCreateGoalAtBaseRestartAndRetarget(t *testing.T) {
	e := offline(t)
	plan := goalPlan()
	base := e.cfg.Repos[0].Base
	id, created, err := e.CreateGoalAtBase(plan, base)
	if err != nil || !created || id == "" {
		t.Fatal(id, created, err)
	}
	if oldID, fresh, err := e.CreateGoal(plan); err != nil || fresh || oldID != id {
		t.Fatal("legacy submission did not find the same goal", oldID, fresh, err)
	}

	reopen := func(branch string) {
		t.Helper()
		cfg := e.cfg
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		cfg.Repos[0].Base = branch
		next, err := Open(cfg, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { next.Close() })
		e = next
	}
	reopen(base)
	if again, fresh, err := e.CreateGoalAtBase(plan, base); err != nil || fresh || again != id || len(e.db.Tasks) != len(plan.Steps) {
		t.Fatal("lost original result across restart", again, fresh, err)
	}

	const current = "release/v2"
	reopen(current)
	reject := func(expected string) {
		t.Helper()
		before := digest(e.db)
		tag, _ := e.Changes()
		got, fresh, err := e.CreateGoalAtBase(plan, expected)
		if err == nil || fresh || got != "" || !strings.Contains(err.Error(), "基准分支") || !strings.Contains(err.Error(), "重新核对") {
			t.Fatalf("expected branch %q was not rejected clearly: %q %v %v", expected, got, fresh, err)
		}
		if after, _ := e.Changes(); after != tag || digest(e.db) != before {
			t.Fatal("stale request changed the queue, quota or revision")
		}
	}
	reject(base)
	reject("Release/v2")
	reject(current + " ")

	// Only a new confirmation for the current branch may enqueue a second plan.
	second, fresh, err := e.CreateGoalAtBase(plan, current)
	if err != nil || !fresh || second == id || len(e.db.Goals) != 2 || len(e.db.Tasks) != 2*len(plan.Steps) {
		t.Fatal("new branch confirmation failed", second, fresh, err)
	}
	reject(base) // Never replay the new branch's result to the old caller.
	if again, fresh, err := e.CreateGoal(plan); err != nil || fresh || again != second {
		t.Fatal("legacy submission lost current-branch semantics", again, fresh, err)
	}
	reopen(base)
	if again, fresh, err := e.CreateGoalAtBase(plan, base); err != nil || fresh || again != id {
		t.Fatal("switching back did not restore the original result", again, fresh, err)
	}
}
