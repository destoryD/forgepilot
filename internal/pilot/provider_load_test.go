package pilot

import (
	"sync"
	"testing"
)

func providerLoad(n int) *Engine {
	e := &Engine{cfg: Config{Mode: "live", Endpoint: "https://example.invalid/v1", Model: "writer", Providers: []Provider{{ID: "other", Endpoint: "https://extra.invalid/v1", Anonymous: true}}}}
	for i := range n {
		t := &Task{Calls: make([]CallRecord, 100), Archived: i%2 == 0}
		for j := range t.Calls {
			provider := "default"
			if j%2 == 0 {
				provider = "other"
			}
			t.Calls[j] = CallRecord{Provider: provider, Status: "ok", Duration: int64((i*19 + j*7) % 1250), Cost: 0.0005}
		}
		e.db.Tasks = append(e.db.Tasks, t)
	}
	return e
}

func TestProviderSnapshotConcurrentAccounting(t *testing.T) {
	e := providerLoad(8)
	e.db.Plans = []planReceipt{{PlanRecord: PlanRecord{Call: CallRecord{Provider: "default", Status: "running"}}}}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 200 {
			e.mu.Lock()
			t := e.db.Tasks[0]
			t.Calls = append(t.Calls, CallRecord{Provider: "default", Status: "ok", Duration: int64(i)})[1:]
			e.db.Plans[0].Call.Status = []string{"ok", "running"}[i%2]
			e.db.Plans[0].Call.Duration = int64(i)
			e.mu.Unlock()
		}
	}()
	for range 100 {
		v := e.ProviderOverview()
		a, b := v.Providers[0].Usage, v.Providers[1].Usage
		if a.Calls+b.Calls-a.PlanningCalls != 800 || a.DurationSamples != a.Calls || b.DurationSamples != b.Calls {
			t.Fatal("inconsistent snapshot")
		}
	}
	wg.Wait()
}

func BenchmarkProviderOverview(b *testing.B) {
	e := providerLoad(1000)
	b.ReportAllocs()
	for b.Loop() {
		view := e.ProviderOverview()
		if view.Providers[0].Usage.Calls != 50000 || view.Providers[1].Usage.Calls != 50000 {
			b.Fatal("lost accounting")
		}
	}
}
