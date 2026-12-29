package pilot

import (
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"strings"
	"time"
)

// A UTC minute, hour, calendar day, month and weekday. Each field fits in
// a 64-bit set. Sunday 7 is normalized to 0 before comparing patterns.
type cronPattern struct {
	minute, hour, day, month, weekday uint64
	eitherDay                         bool
}

func cronNumber(raw string, min, max int) (int, bool) {
	if raw == "" || len(raw) > 2 || strings.Trim(raw, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil && n >= min && n <= max
}

func cronSet(s string, low, high int) (uint64, bool) {
	var set uint64
	for entry := range strings.SplitSeq(s, ",") {
		part, stride, hasStride := strings.Cut(entry, "/")
		step := 1
		var ok bool
		if hasStride {
			if step, ok = cronNumber(stride, 1, high-low+1); !ok {
				return 0, false
			}
		}
		lo, hi := low, high
		if part != "*" {
			left, right, interval := strings.Cut(part, "-")
			if lo, ok = cronNumber(left, low, high); !ok {
				return 0, false
			}
			if interval {
				if hi, ok = cronNumber(right, lo, high); !ok {
					return 0, false
				}
			} else if !hasStride {
				hi = lo
			}
		}
		for i := lo; i <= hi; i += step {
			set |= 1 << i
		}
	}
	return set, set != 0
}

func parseCron(raw string) (cronPattern, error) {
	fields := strings.Fields(raw)
	if len(raw) > 128 || len(fields) != 5 || strings.Trim(raw, "0123456789*/-, \t") != "" {
		return cronPattern{}, errors.New("请输入五段数字 Cron 表达式（分 时 日 月 星期），最多 128 字节")
	}
	var p cronPattern
	for i, v := range []struct {
		name     string
		min, max int
		target   *uint64
	}{
		{"分钟", 0, 59, &p.minute}, {"小时", 0, 23, &p.hour}, {"日期", 1, 31, &p.day}, {"月份", 1, 12, &p.month}, {"星期", 0, 7, &p.weekday},
	} {
		set, ok := cronSet(fields[i], v.min, v.max)
		if !ok {
			return cronPattern{}, fmt.Errorf("Cron 的%s字段无效，范围 %d–%d，请检查列表、区间和步长", v.name, v.min, v.max)
		}
		*v.target = set
	}
	if p.weekday&(1<<7) != 0 {
		p.weekday = p.weekday&^(1<<7) | 1
	}
	p.eitherDay = !strings.Contains(fields[2], "*") && !strings.Contains(fields[4], "*")
	return p, nil
}

func (p cronPattern) matchesDay(at time.Time) bool {
	day, weekday := p.day&(1<<at.Day()) != 0, p.weekday&(1<<at.Weekday()) != 0
	return p.month&(1<<at.Month()) != 0 && (day && weekday || p.eitherDay && (day || weekday))
}

func (p cronPattern) matches(at time.Time) bool {
	at = at.UTC()
	return p.matchesDay(at) && p.hour&(1<<at.Hour()) != 0 && p.minute&(1<<at.Minute()) != 0
}

// The longest gap for a possible date is eight years around a skipped
// century leap day. Skip whole days and use the next set hour/minute.
func (p cronPattern) next(after time.Time) time.Time {
	start := after.UTC().Truncate(time.Minute).Add(time.Minute)
	end := start.AddDate(9, 0, 0)
	for day := start.Truncate(24 * time.Hour); day.Before(end); day = day.AddDate(0, 0, 1) {
		if !p.matchesDay(day) {
			continue
		}
		hours := p.hour
		if day.Before(start) {
			hours &= ^uint64(0) << start.Hour()
		}
		for hours != 0 {
			h := bits.TrailingZeros64(hours)
			hours &= hours - 1
			at := day.Add(time.Duration(h) * time.Hour)
			minutes := p.minute
			if at.Before(start) {
				minutes &= ^uint64(0) << start.Minute()
			}
			if minutes != 0 {
				return at.Add(time.Duration(bits.TrailingZeros64(minutes)) * time.Minute)
			}
		}
	}
	return time.Time{}
}
