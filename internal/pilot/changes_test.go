package pilot

import (
	"fmt"
	"strings"
	"testing"
)

func TestViewSinceRestart(t *testing.T) {
	cfg, _ := ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	old, signal := e.Changes()
	if err = e.Pause(true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-signal:
	default:
		t.Fatal("stale waiters")
	}
	fresh, body, err := e.ViewSince(old)
	if err != nil || len(body) == 0 || fresh == old {
		t.Fatal("view not invalidated")
	}
	e.Close()
	e, err = Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	tag, body, err := e.ViewSince(fresh)
	if err != nil || len(body) == 0 || tag == fresh {
		t.Fatal("restart reused generation")
	}
}

func BenchmarkDashboard(b *testing.B) {
	for _, size := range []int{100, 1000} {
		cfg, _ := ReadConfig("")
		cfg.Data = b.TempDir()
		e, err := Open(cfg, nil, nil, nil)
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { e.Close() })
		for i := 0; i < size; i++ {
			e.db.Tasks = append(e.db.Tasks, &Task{ID: fmt.Sprintf("%016x", i+1), Key: fmt.Sprint(i), Title: "offline benchmark", Repo: "demo/checkout", Status: "merged", Archived: true, Attempt: 1, Max: 2, Created: now(), Updated: now(), Diff: strings.Repeat("+ source line\n", 100)})
		}
		tag, _ := e.Changes()
		for _, mode := range []string{"full", "unchanged"} {
			prior := ""
			if mode == "unchanged" {
				prior = tag
			}
			b.Run(fmt.Sprintf("%s-%d", mode, size), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					_, body, err := e.ViewSince(prior)
					if err != nil || (body == nil) != (mode == "unchanged") {
						b.Fatal("snapshot mismatch")
					}
				}
			})
		}
	}
}
