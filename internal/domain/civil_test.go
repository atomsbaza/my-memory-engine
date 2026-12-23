package domain

import (
	"math"
	"testing"
	"time"

	"github.com/atomsbaza/my-memory-engine/internal/codec"
	"github.com/atomsbaza/my-memory-engine/internal/schema"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

func pinZone(t *testing.T, now time.Time) {
	t.Helper()
	prevNow, prevLocal := timeNow, time.Local
	t.Cleanup(func() { timeNow, time.Local = prevNow, prevLocal })
	timeNow = func() time.Time { return now }
	time.Local = now.Location()
}

// Day counts follow the calendar of the machine, at any hour and in any zone.
func TestDayCountsInEveryZone(t *testing.T) {
	for _, offset := range []int{-11, -5, 0, 7, 14} {
		for _, hour := range []int{0, 3, 12, 23} {
			now := time.Date(2026, 6, 15, hour, 30, 0, 0, time.FixedZone("", offset*3600))
			pinZone(t, now)
			for expires, want := range map[string]bool{
				"2026-06-14": true, "2026-06-15": false, "2026-06-16": false, "none": false, "+3d": false,
			} {
				if got := Expired(store.Record{Expires: expires}); got != want {
					t.Errorf("UTC%+d %02d:30: Expired(%s) = %v, want %v", offset, hour, expires, got, want)
				}
			}
			for date, want := range map[string]int{"2026-06-05": 10, "2026-06-15": 0, "2026-06-16": -1} {
				if got, ok := daysBetween(date, now); !ok || got != want {
					t.Errorf("UTC%+d %02d:30: daysBetween(%s) = %d, %v, want %d", offset, hour, date, got, ok, want)
				}
			}
		}
	}
}

func TestStaleAgeEastOfUTC(t *testing.T) {
	root := copyHome(t)
	writeRecFile(t, root, "lesson", "lesson.0000c1f1", "civil day", "body", func(fm codec.Frontmatter) {
		fm["last_used"] = "2026-06-05"
	})
	pinZone(t, time.Date(2026, 6, 15, 12, 0, 0, 0, time.FixedZone("", 7*3600)))
	entries, err := StaleReport(root, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.ID == "lesson.0000c1f1" {
			if e.Days != 10 {
				t.Errorf("days = %d, want 10", e.Days)
			}
			return
		}
	}
	t.Error("a record last used 10 days ago is missing from the 10-day report")
}

// A day of 23 hours is still a day.
func TestRecencyAcrossClockChange(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("no timezone data: %v", err)
	}
	// Clocks went forward on 2026-03-08.
	pinZone(t, time.Date(2026, 3, 9, 12, 0, 0, 0, ny))
	rec := store.Record{Layer: "handoff", Status: "active", Front: codec.Frontmatter{"last_used": "2026-03-08"}}
	for _, p := range ScoreParts(rec, "", "", schema.Scoring{WRecency: 1}) {
		if p.Name == scorePartNames[partRecency] {
			// One day of a 3-day half-life.
			if want := math.Pow(0.5, 1.0/3); math.Abs(p.Value-want) > 1e-9 {
				t.Errorf("recency = %v, want %v", p.Value, want)
			}
			return
		}
	}
	t.Error("no recency part")
}
