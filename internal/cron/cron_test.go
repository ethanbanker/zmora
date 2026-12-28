package cron

import (
	"testing"
	"time"
	_ "time/tzdata"
)

func TestNext(t *testing.T) {
	for _, c := range []struct{ expr, zone, from, want string }{
		{"0 9,15,21 * * *", "America/Chicago", "2027-01-05T20:59:00Z", "2027-01-05T21:00:00Z"},
		{"0 9,15,21 * * *", "America/Chicago", "2027-01-05T21:00:00Z", "2027-01-06T03:00:00Z"},
		{"*/15 * * * *", "UTC", "2027-01-05T20:59:30Z", "2027-01-05T21:00:00Z"},
		{"0 0 29 2 *", "UTC", "2027-01-01T00:00:00Z", "2028-02-29T00:00:00Z"},
		{"30 8 * * mon-fri", "UTC", "2027-01-08T09:00:00Z", "2027-01-11T08:30:00Z"},
		{"0 0 13 * 5", "UTC", "2027-01-01T00:00:00Z", "2027-01-08T00:00:00Z"}, // day or weekday
		{"0 0 * * 7", "UTC", "2027-01-01T00:00:00Z", "2027-01-03T00:00:00Z"},
		// Clocks go forward: 02:30 does not exist on March 14.
		{"30 2 * * *", "America/Chicago", "2027-03-13T12:00:00Z", "2027-03-15T07:30:00Z"},
		// Clocks go back: 01:30 comes twice on November 7 and counts once.
		{"30 1 * * *", "America/Chicago", "2027-11-07T06:30:00Z", "2027-11-08T07:30:00Z"},
	} {
		x, err := Parse(c.expr, c.zone)
		if err != nil {
			t.Fatal(c.expr, err)
		}
		from, _ := time.Parse(time.RFC3339, c.from)
		if got := x.Next(from).UTC().Format(time.RFC3339); got != c.want {
			t.Errorf("%s after %s: got %s, want %s", c.expr, c.from, got, c.want)
		}
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "0 5-2 * * *", "*/0 * * * *", "0 0 31 2 *", "x * * * *"} {
		if _, err := Parse(bad, "UTC"); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if _, err := Parse("* * * * *", "Mars/Base"); err == nil {
		t.Error("a zone that does not exist was accepted")
	}
}
