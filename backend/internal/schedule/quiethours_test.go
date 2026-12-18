package schedule

import (
	"testing"
	"time"
)

func TestNextAllowed(t *testing.T) {
	q := DefaultIST()
	ist := q.Location

	cases := []struct {
		name string
		in   time.Time
		want time.Time
	}{
		{"inside window is unchanged",
			time.Date(2026, 12, 16, 14, 30, 0, 0, ist),
			time.Date(2026, 12, 16, 14, 30, 0, 0, ist)},
		{"exactly 08:00 is allowed",
			time.Date(2026, 12, 16, 8, 0, 0, 0, ist),
			time.Date(2026, 12, 16, 8, 0, 0, 0, ist)},
		{"exactly 20:00 is quiet, moves to next morning",
			time.Date(2026, 12, 16, 20, 0, 0, 0, ist),
			time.Date(2026, 12, 17, 8, 0, 0, 0, ist)},
		{"22:00 moves to 08:00 next day",
			time.Date(2026, 12, 16, 22, 0, 0, 0, ist),
			time.Date(2026, 12, 17, 8, 0, 0, 0, ist)},
		{"03:00 moves to 08:00 same day",
			time.Date(2026, 12, 16, 3, 0, 0, 0, ist),
			time.Date(2026, 12, 16, 8, 0, 0, 0, ist)},
		{"year boundary",
			time.Date(2026, 12, 31, 23, 0, 0, 0, ist),
			time.Date(2027, 1, 1, 8, 0, 0, 0, ist)},
		{"input given in UTC is interpreted in IST (16:30 UTC = 22:00 IST)",
			time.Date(2026, 12, 16, 16, 30, 0, 0, time.UTC),
			time.Date(2026, 12, 17, 8, 0, 0, 0, ist)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := q.NextAllowed(tc.in)
			if !got.Equal(tc.want) {
				t.Fatalf("NextAllowed(%s) = %s, want %s",
					tc.in.In(ist), got.In(ist), tc.want.In(ist))
			}
		})
	}
}

func TestParse(t *testing.T) {
	if _, err := Parse("08:00", "20:00", "Asia/Kolkata"); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse("20:00", "08:00", "Asia/Kolkata"); err == nil {
		t.Fatal("expected error when start >= end")
	}
	if _, err := Parse("8am", "20:00", "Asia/Kolkata"); err == nil {
		t.Fatal("expected error for bad format")
	}
}
