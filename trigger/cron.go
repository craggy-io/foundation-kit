package trigger

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron is a parsed 5-field cron expression (min hour dom mon dow).
type Cron struct {
	min, hour, dom, mon, dow map[int]bool
	domAny, dowAny           bool
}

// ParseCron parses "M H DoM Mon DoW" with *, lists, ranges and steps.
func ParseCron(expr string) (*Cron, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron %q: want 5 fields", expr)
	}

	c := &Cron{}
	var err error
	if c.min, _, err = parseCronField(fields[0], 0, 59); err != nil {
		return nil, err
	}
	if c.hour, _, err = parseCronField(fields[1], 0, 23); err != nil {
		return nil, err
	}
	if c.dom, c.domAny, err = parseCronField(fields[2], 1, 31); err != nil {
		return nil, err
	}
	if c.mon, _, err = parseCronField(fields[3], 1, 12); err != nil {
		return nil, err
	}
	if c.dow, c.dowAny, err = parseCronField(fields[4], 0, 7); err != nil {
		return nil, err
	}
	if c.dow[7] { // 7 == Sunday == 0
		c.dow[0] = true
		delete(c.dow, 7)
	}
	return c, nil
}

func inSet(set map[int]bool, v int) bool { return set == nil || set[v] }

// Next returns the first matching minute strictly after t (search ≤ 5 years),
// read in t's location, as UTC. A Source with a TZ passes t in its zone.
//
// Across a change of offset it follows the wall clock as cron does: a time
// that a spring-forward skips doesn't fire that day, and a time that a
// fall-back repeats fires once, at its first occurrence, when the hour is
// fixed. An hour of "*" fires through the repeated hour by elapsed time.
func (c *Cron) Next(t time.Time) time.Time {
	loc := t.Location()
	t = t.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if !inSet(c.mon, int(t.Month())) {
			t = forward(t, time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc))
			continue
		}
		domOK := c.domAny || c.dom[t.Day()]
		dowOK := c.dowAny || c.dow[int(t.Weekday())]
		// Standard cron: when both dom and dow are restricted, either matches.
		dayOK := domOK && dowOK
		if !c.domAny && !c.dowAny {
			dayOK = domOK || dowOK
		}
		if !dayOK {
			t = forward(t, time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc))
			continue
		}
		if !inSet(c.hour, t.Hour()) {
			t = forward(t, time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc))
			continue
		}
		if !inSet(c.min, t.Minute()) || (c.hour != nil && repeated(t)) {
			t = t.Add(time.Minute)
			continue
		}
		return t.UTC()
	}
	return time.Time{}
}

// forward returns next when it is later than t. A wall-clock jump that lands
// in a gap a change of offset skipped can be normalised back to t or before
// it; then it moves on to the next wall-clock hour by elapsed time instead,
// so the search never stands still or goes backwards.
func forward(t, next time.Time) time.Time {
	if next.After(t) {
		return next
	}
	return t.Add(time.Duration(60-t.Minute()) * time.Minute)
}

// repeated reports whether t's wall-clock minute already happened earlier,
// before a fall-back change of offset (by up to three hours).
func repeated(t time.Time) bool {
	y, mo, d := t.Date()
	h, mi := t.Hour(), t.Minute()
	for back := 15 * time.Minute; back <= 3*time.Hour; back += 15 * time.Minute {
		u := t.Add(-back)
		uy, umo, ud := u.Date()
		if uy == y && umo == mo && ud == d && u.Hour() == h && u.Minute() == mi {
			return true
		}
	}
	return false
}

// ParseDuration accepts Go durations plus d/w suffixes ("119d", "1w").
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "d") {
		n, err := strconv.ParseFloat(strings.TrimSuffix(s, "d"), 64)
		if err != nil {
			return 0, err
		}
		return time.Duration(n * float64(24*time.Hour)), nil
	}
	if strings.HasSuffix(s, "w") {
		n, err := strconv.ParseFloat(strings.TrimSuffix(s, "w"), 64)
		if err != nil {
			return 0, err
		}
		return time.Duration(n * float64(7*24*time.Hour)), nil
	}
	return time.ParseDuration(s)
}

func parseCronField(s string, lo, hi int) (map[int]bool, bool, error) {
	if s == "*" {
		return nil, true, nil
	}
	out := map[int]bool{}
	for _, part := range strings.Split(s, ",") {
		step := 1
		base := part
		if i := strings.Index(part, "/"); i >= 0 {
			n, err := strconv.Atoi(part[i+1:])
			if err != nil || n <= 0 {
				return nil, false, fmt.Errorf("cron: bad step in %q", part)
			}
			step, base = n, part[:i]
		}
		a, b := lo, hi
		if base != "*" {
			if i := strings.Index(base, "-"); i >= 0 {
				var err error
				if a, err = strconv.Atoi(base[:i]); err != nil {
					return nil, false, fmt.Errorf("cron: bad range %q", base)
				}
				if b, err = strconv.Atoi(base[i+1:]); err != nil {
					return nil, false, fmt.Errorf("cron: bad range %q", base)
				}
			} else {
				v, err := strconv.Atoi(base)
				if err != nil {
					return nil, false, fmt.Errorf("cron: bad value %q", base)
				}
				a, b = v, v
			}
		}
		if a < lo || b > hi || a > b {
			return nil, false, fmt.Errorf("cron: value %q out of range %d-%d", part, lo, hi)
		}
		for v := a; v <= b; v += step {
			out[v] = true
		}
	}
	return out, false, nil
}
