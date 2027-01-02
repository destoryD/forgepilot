package pilot

import "strings"

// Neumaier summation preserves small charges without rounding individual
// receipts to a currency unit or increasing the admission tolerance.
type costSum struct {
	sum, correction float64
}

func (s *costSum) add(cost float64) {
	next := s.sum + cost
	if cost >= s.sum {
		s.correction += (cost - next) + s.sum
	} else {
		s.correction += (s.sum - next) + cost
	}
	s.sum = next
}

func (s costSum) value() float64 { return s.sum + s.correction }

// The published value is also what is persisted. On restart or after
// migration, resume from the authoritative counter, never a smaller tail
// reconstructed from the limited set of receipts.
func (s *costSum) book(current, cost float64) float64 {
	if current != s.value() {
		*s = costSum{sum: current}
	}
	s.add(cost)
	return s.value()
}

type dailyCostSums struct {
	global       costSum
	repos, roles map[string]costSum
}

func bookByKey(values *map[string]float64, sums *map[string]costSum, key string, cost float64) {
	if *values == nil {
		*values = make(map[string]float64)
	}
	if *sums == nil {
		*sums = make(map[string]costSum)
	}
	s := (*sums)[key]
	(*values)[key] = s.book((*values)[key], cost)
	(*sums)[key] = s
}

func (e *Engine) bookSpend(repo string, cost float64) {
	if cost > 0 {
		e.db.Spent = e.dailySums.global.book(e.db.Spent, cost)
		bookByKey(&e.db.RepoSpend, &e.dailySums.repos, strings.ToLower(repo), cost)
	}
}

func (e *Engine) bookRoleSpend(slot string, cost float64) {
	if cost > 0 {
		bookByKey(&e.db.RoleSpend, &e.dailySums.roles, slot, cost)
	}
}
