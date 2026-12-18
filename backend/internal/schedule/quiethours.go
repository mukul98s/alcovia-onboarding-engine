// Package schedule contains pure scheduling rules, such as quiet hours.
// It has no database or clock dependency so it can be unit-tested exhaustively.
package schedule

import (
	"fmt"
	"time"
	_ "time/tzdata" // embed the tz database so IST works on any server, regardless of OS tzdata.
)

// QuietHours describes the daily window in which notifications may be sent.
// Times outside [Start, End) in Location are "quiet".
type QuietHours struct {
	StartMinute int // minutes after local midnight, e.g. 8:00 -> 480
	EndMinute   int // e.g. 20:00 -> 1200
	Location    *time.Location
}

// DefaultIST is 08:00-20:00 Asia/Kolkata.
func DefaultIST() QuietHours {
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		panic(err) // cannot happen: tzdata is embedded
	}
	return QuietHours{StartMinute: 8 * 60, EndMinute: 20 * 60, Location: loc}
}

// Parse builds QuietHours from "HH:MM" strings and an IANA timezone name.
func Parse(start, end, tz string) (QuietHours, error) {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return QuietHours{}, fmt.Errorf("load timezone %q: %w", tz, err)
	}
	s, err := parseHHMM(start)
	if err != nil {
		return QuietHours{}, err
	}
	e, err := parseHHMM(end)
	if err != nil {
		return QuietHours{}, err
	}
	if s >= e {
		return QuietHours{}, fmt.Errorf("quiet hours start %s must be before end %s", start, end)
	}
	return QuietHours{StartMinute: s, EndMinute: e, Location: loc}, nil
}

func parseHHMM(s string) (int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, fmt.Errorf("invalid time %q, want HH:MM", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// NextAllowed returns t if it falls inside the sending window, otherwise the
// start of the next window. A reminder due at 22:00 IST therefore moves to
// 08:00 IST the following day; it is never skipped. The result is in UTC.
func (q QuietHours) NextAllowed(t time.Time) time.Time {
	local := t.In(q.Location)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, q.Location)
	minute := local.Hour()*60 + local.Minute()

	switch {
	case minute < q.StartMinute:
		return midnight.Add(time.Duration(q.StartMinute) * time.Minute).UTC()
	case minute >= q.EndMinute:
		nextDay := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, q.Location)
		return nextDay.Add(time.Duration(q.StartMinute) * time.Minute).UTC()
	default:
		return t.UTC()
	}
}

// IsAllowed reports whether a notification may be sent at t.
func (q QuietHours) IsAllowed(t time.Time) bool {
	return q.NextAllowed(t).Equal(t.UTC())
}
