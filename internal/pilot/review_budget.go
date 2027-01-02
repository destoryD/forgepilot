package pilot

// A review-only route can fit its attempt cap even when normal execution
// uses the cheaper default team. Check that exact selection against an
// empty day. Existing commitments may delay a valid confirmation until UTC
// rollover and are handled separately by spendGate and roleReservation.
func (c Config) reviewBudgetBlock(repo, source string, repair bool, choice TaskEstimate) string {
	if c.Mode != "live" || choice.Blocked || choice.AttemptUSD <= 0 {
		return ""
	}
	const advice = "，请调整预算或审查模型配置后重新确认"
	if !canReserveDaily(0, choice.AttemptUSD, c.Budget) {
		return "重审预留超过全局每日预算" + advice
	}
	if r, ok := c.repo(repo); ok && r.DailyUSD > 0 && !canReserveDaily(0, choice.AttemptUSD, r.DailyUSD) {
		return "重审预留超过仓库每日预算" + advice
	}
	// Current configuration validation also checks every role on every
	// route. Match the runtime gates here, including the fallback reserve.
	for _, role := range c.withModelRoute(choice.Route).attemptRoles(repo, source, repair) {
		if role.stage != "review" {
			continue
		}
		amount := role.estimate()
		if limit := role.profile.DailyUSD; limit > 0 && !canReserveDaily(0, amount, limit) {
			return "重审预留超过角色每日预算" + advice
		}
		if limit := role.profile.AttemptUSD; limit > 0 && exceedsCostCeiling(amount, limit) {
			return "重审预留超过角色单次预算" + advice
		}
	}
	return ""
}
