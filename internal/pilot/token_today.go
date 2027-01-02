package pilot

import (
	"encoding/json"
	"errors"
)

// Keep this projection independent of tokenBucket. The dashboard never
// receives repository names, prices, models or individual receipts here.
type tokenToday struct {
	View      string `json:"view"`
	Mode      string `json:"mode"`
	Day       string `json:"day"`
	Planning  bool   `json:"planning"`
	Partial   bool   `json:"partial"`
	Calls     int64  `json:"calls"`
	Missing   int64  `json:"missing"`
	Estimated int64  `json:"estimated"`
	Archived  int64  `json:"archived"`
	Input     int64  `json:"input"`
	Output    int64  `json:"output"`
}

type tokenMonth struct {
	tokenToday
	From string  `json:"from"`
	Cost float64 `json:"cost_usd"`
}

var errTokenToday = errors.New("cannot represent dashboard token usage")

func (e *Engine) TokenTodayView(actor AccessEntry, prior string) (TaskView, error) {
	return e.tokenView(actor, prior, "token_today")
}

func (e *Engine) TokenMonthView(actor AccessEntry, prior string) (TaskView, error) {
	return e.tokenView(actor, prior, "token_month")
}

func (h *tokenHistory) periodJSON() ([]byte, error) {
	out := tokenToday{View: h.View, Mode: h.Mode, Day: h.Day, Planning: h.Planning, Partial: h.Partial}
	var cost costSum
	for _, r := range h.Rows {
		// Each validated bucket fits in a JS safe integer. Check after
		// each addition so even a large collection cannot overflow int64.
		out.Calls += r.Calls
		out.Missing += r.Missing
		out.Estimated += r.Estimated
		out.Archived += r.Archived
		out.Input += r.Input
		out.Output += r.Output
		if h.View == "token_month" {
			cost.add(r.Cost)
		}
		if out.Calls > maxTokenCounter || out.Input+out.Output > maxTokenCounter {
			return nil, errTokenToday
		}
	}
	if h.View == "token_month" {
		return json.Marshal(tokenMonth{tokenToday: out, From: h.From, Cost: cost.value()})
	}
	return json.Marshal(out)
}
