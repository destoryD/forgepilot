package pilot

import (
	"fmt"
	"testing"
)

// All 64 combinations recur across four groups of repositories. An issue
// reaches every matching specialist, while a legacy source skips half.
func scopedPriceConfig() Config {
	cfg := Config{Mode: "live", Model: "writer", InputPrice: 2, OutputPrice: 10, Team: &AgentTeam{}}
	for n := range 256 {
		cfg.Repos = append(cfg.Repos, Repo{Name: fmt.Sprintf("team/repo-%d", n)})
	}
	for slot := range 6 {
		s := Specialist{Name: fmt.Sprintf("audit-%d", slot), Stage: "review", OptionalAgent: OptionalAgent{Enabled: true}}
		s.InputPrice = float64(3 + slot)
		if slot%2 == 1 {
			s.Sources = SpecialistSources{"issue", "ci"}
		}
		if slot%3 == 1 {
			s.When = "first"
		}
		if slot%3 == 2 {
			s.When = "repair"
		}
		for i, r := range cfg.Repos {
			if i&(1<<slot) != 0 {
				s.Repositories = append(s.Repositories, r.Name)
			}
		}
		cfg.Team.Specialists = append(cfg.Team.Specialists, s)
	}
	return cfg
}

func TestSpecialistRepositoriesRateGroups(t *testing.T) {
	cfg := scopedPriceConfig()
	p := cfg.routeEstimates()
	if p.scoped == nil || len(p.scoped.teams) != 63 {
		t.Fatal("expected 63 restricted teams plus one base price")
	}
	var global float64
	for n, repo := range cfg.Repos {
		var maximum float64
		for _, source := range []string{"issue", "ci", "legacy", ""} {
			for _, repair := range []bool{false, true} {
				path := cfg.route(repair)
				full, review := path.writer.estimate(), 0.0
				for i, r := range path.after {
					if i > 0 {
						slot := i - 1
						if n&(1<<slot) == 0 || slot%2 == 1 && source != "issue" && source != "ci" ||
							slot%3 == 1 && repair || slot%3 == 2 && !repair {
							continue
						}
					}
					review += r.estimate()
					full += r.estimate()
				}
				maximum = max(maximum, full)
				for _, only := range []bool{false, true} {
					want := full
					if only {
						want = review
					}
					if got := p.selectStage(repo.Name, source, "standard", repair, only); got.Blocked || got.AttemptUSD != want {
						t.Fatal(repo.Name, source, repair, only, got, want)
					}
				}
			}
		}
		if p.forRepo(repo.Name) != maximum {
			t.Fatal(repo.Name, maximum, p.forRepo(repo.Name))
		}
		global = max(global, maximum)
	}
	if p.maximum(cfg.Repos) != global || p.displayMaximum(cfg.Repos[:1]) != p.forRepo(cfg.Repos[0].Name) {
		t.Fatal("global or restricted summary included the wrong repositories")
	}
}

func BenchmarkSpecialistRepositoriesRates(b *testing.B) {
	cfg := scopedPriceConfig()
	for i := range maxModelRoutes {
		cfg.ModelRoutes = append(cfg.ModelRoutes, ModelRoute{
			Repo: cfg.Repos[i].Name, MaxAttemptUSD: 2, Reviewer: &ModelTarget{Model: "extra", InputPrice: 4},
		})
	}
	b.ReportAllocs()
	for b.Loop() {
		prices := cfg.routeEstimates()
		if prices.maximum(cfg.Repos) <= 0 {
			b.Fatal("missing estimate")
		}
	}
}
