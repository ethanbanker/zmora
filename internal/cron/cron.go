// Package cron works out when a five-field cron expression is due next.
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Expr struct {
	minute, hour, day, month, weekday uint64
	anyDay, anyWeekday                bool
	loc                               *time.Location
}

var months = strings.Fields("jan feb mar apr may jun jul aug sep oct nov dec")
var weekdays = strings.Fields("sun mon tue wed thu fri sat")

// Parse reads "minute hour day month weekday" in the given time zone ("" is the
// machine's own).
func Parse(expr, zone string) (Expr, error) {
	x := Expr{loc: time.Local}
	if zone != "" {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			return x, fmt.Errorf("%q is not a time zone; use one like Europe/Paris", zone)
		}
		x.loc = loc
	}
	f := strings.Fields(strings.ToLower(expr))
	if len(f) != 5 {
		return x, fmt.Errorf("a schedule has five parts: minute hour day month weekday")
	}
	x.anyDay, x.anyWeekday = strings.HasPrefix(f[2], "*"), strings.HasPrefix(f[4], "*")
	for i, p := range []struct {
		to       *uint64
		what     string
		min, max int
		names    []string
	}{
		{&x.minute, "minute", 0, 59, nil}, {&x.hour, "hour", 0, 23, nil}, {&x.day, "day", 1, 31, nil},
		{&x.month, "month", 1, 12, months}, {&x.weekday, "weekday", 0, 7, weekdays},
	} {
		bits, err := field(f[i], p.min, p.max, p.names)
		if err != nil {
			return x, fmt.Errorf("%s: %w", p.what, err)
		}
		*p.to = bits
	}
	if x.weekday&(1<<7) != 0 {
		x.weekday |= 1 // both 0 and 7 are Sunday
	}
	if x.Next(time.Now()).IsZero() {
		return x, fmt.Errorf("%q never comes", expr)
	}
	return x, nil
}

func field(s string, min, max int, names []string) (bits uint64, err error) {
	number := func(s string) (int, error) {
		for i, n := range names {
			if s == n {
				return i + min, nil
			}
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < min || n > max {
			return 0, fmt.Errorf("%q is not between %d and %d", s, min, max)
		}
		return n, nil
	}
	for part := range strings.SplitSeq(s, ",") {
		span, every, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			if step, err = strconv.Atoi(every); err != nil || step < 1 {
				return 0, fmt.Errorf("%q is not a step", every)
			}
		}
		from, to := min, max
		if span != "*" {
			a, b, isRange := strings.Cut(span, "-")
			if from, err = number(a); err != nil {
				return 0, err
			}
			if isRange {
				if to, err = number(b); err != nil {
					return 0, err
				}
			} else if !stepped {
				to = from
			}
			if to < from {
				return 0, fmt.Errorf("%q runs backwards", span)
			}
		}
		for n := from; n <= to; n += step {
			bits |= 1 << n
		}
	}
	return bits, nil
}

func (x Expr) onDay(t time.Time) bool {
	day, weekday := x.day&(1<<t.Day()) != 0, x.weekday&(1<<int(t.Weekday())) != 0
	if x.anyDay || x.anyWeekday {
		return day && weekday
	}
	return day || weekday // cron's own rule when both are given
}

// Next is the first due time after t, or zero if there is none in five years. A
// time that a clock change skips is not made up for; one it repeats runs once.
func (x Expr) Next(t time.Time) time.Time {
	t = t.In(x.loc)
	y, m, d := t.Date()
	for i := range 5 * 366 {
		date := time.Date(y, m, d+i, 12, 0, 0, 0, x.loc)
		if x.month&(1<<int(date.Month())) == 0 || !x.onDay(date) {
			continue
		}
		for h := range 24 {
			if x.hour&(1<<h) == 0 {
				continue
			}
			for min := range 60 {
				if x.minute&(1<<min) == 0 {
					continue
				}
				due := time.Date(date.Year(), date.Month(), date.Day(), h, min, 0, 0, x.loc)
				if due.After(t) && due.Hour() == h {
					return due
				}
			}
		}
	}
	return time.Time{}
}

// Prev is the most recent due time at or before t, or zero if there is none
// in five years. It names the window a schedule is in: a run that happens
// late, or again after a restart, keys itself by Prev(now) and so finds the
// run that window already had instead of starting a second one. A repeated
// clock-change time counts once, at its first occurrence, as in Next.
func (x Expr) Prev(t time.Time) time.Time {
	t = t.In(x.loc)
	y, m, d := t.Date()
	for i := range 5 * 366 {
		date := time.Date(y, m, d-i, 12, 0, 0, 0, x.loc)
		if x.month&(1<<int(date.Month())) == 0 || !x.onDay(date) {
			continue
		}
		for h := 23; h >= 0; h-- {
			if x.hour&(1<<h) == 0 {
				continue
			}
			for min := 59; min >= 0; min-- {
				if x.minute&(1<<min) == 0 {
					continue
				}
				due := time.Date(date.Year(), date.Month(), date.Day(), h, min, 0, 0, x.loc)
				if !due.After(t) && due.Hour() == h {
					return due
				}
			}
		}
	}
	return time.Time{}
}
