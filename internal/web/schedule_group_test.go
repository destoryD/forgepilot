package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"forgepilot/internal/pilot"
)

func TestScheduleNextGroupHTTP(t *testing.T) {
	const hourly, frequent = "0 * * * *", "*/5 * * * *"
	for _, tc := range []struct {
		name                                            string
		workflow                                        pilot.Workflow
		hour, five, effectiveHour, effectiveFive, group int
	}{
		{"peer limits the scan", pilot.Workflow{ScanLimit: 3}, 9, 1, 3, 1, 1},
		{"global limits the scan", pilot.Workflow{ScanLimit: 2}, 9, 7, 2, 2, 2},
		{"no limit", pilot.Workflow{}, 0, 0, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := pilot.ReadConfig("")
			if err != nil {
				t.Fatal(err)
			}
			cfg.Data, cfg.Workflow = t.TempDir(), &tc.workflow
			e, err := pilot.Open(cfg, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			h := Handler(e, fixtureRoot)
			type plan struct {
				enabled          bool
				limit, effective int
			}
			plans := map[string]plan{
				hourly:         {true, tc.hour, tc.effectiveHour},
				frequent:       {true, tc.five, tc.effectiveFive},
				"1 * * * *":    {true, 1, 1},  // never overlaps
				"0,30 * * * *": {false, 1, 1}, // disabled even at the hour
			}
			for cron, p := range plans {
				body := fmt.Sprintf(`{"action":"create","repo":"demo/checkout","source":"todo","cron":%q,"enabled":%t,"max_new_tasks":%d}`, cron, p.enabled, p.limit)
				accountHTTP(t, h, fixtureRoot, "schedules", body, 200)
			}
			paths := []string{"schedules", "v1/schedules"}
			for _, role := range []string{"viewer", "operator", "approver"} {
				token, _, err := e.MintToken(role, role, 1)
				if err != nil {
					t.Fatal(err)
				}
				for _, path := range paths {
					if strings.Contains(accountHTTP(t, h, token, path, "", 403), `"next_group"`) {
						t.Fatal("schedule group returned to", role)
					}
				}
			}
			for _, path := range paths {
				accountHTTP(t, h, "", path, "", 401)
				body := accountHTTP(t, h, fixtureRoot, path, "", 200)
				var board struct {
					Schedules []struct {
						Cron      string
						Enabled   bool
						Limit     int             `json:"max_new_tasks"`
						Effective *int            `json:"effective_limit"`
						Next      time.Time       `json:"next_run"`
						Group     json.RawMessage `json:"next_group"`
					}
				}
				if err := json.Unmarshal([]byte(body), &board); err != nil || len(board.Schedules) != len(plans) {
					t.Fatal(path, body, err)
				}
				seen := map[string]bool{}
				for _, row := range board.Schedules {
					want, ok := plans[row.Cron]
					if !ok || seen[row.Cron] || row.Enabled != want.enabled || row.Next.IsZero() == want.enabled ||
						row.Limit != want.limit || row.Effective == nil || *row.Effective != want.effective {
						t.Fatal("unexpected individual plan", path, body)
					}
					seen[row.Cron] = true
					// The hourly plan always shares its next minute with the
					// five-minute plan, even if that peer runs earlier too.
					if row.Cron != hourly && !(row.Cron == frequent && row.Next.UTC().Minute() == 0) {
						if row.Group != nil {
							t.Fatal("unexpected next_group on a solo or disabled plan", path, body)
						}
						continue
					}
					var group struct {
						Plans     int  `json:"plans"`
						Effective *int `json:"effective_limit"`
					}
					if err := json.Unmarshal(row.Group, &group); err != nil || group.Plans != 2 || group.Effective == nil || *group.Effective != tc.group {
						t.Fatal("unexpected next_group", path, body, err)
					}
				}
			}
		})
	}
}
