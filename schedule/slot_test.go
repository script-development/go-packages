package schedule

import (
	"testing"
	"time"
)

func TestSlots(t *testing.T) {
	t.Run("should run a gap's wall time at the gap's end, and a fold's at its first occurrence", func(t *testing.T) {
		for _, c := range []struct {
			name, zone        string
			year              int
			month             time.Month
			day, hour, minute int
			want              string
		}{
			{"no transition", "Europe/Amsterdam", 2026, time.January, 4, 0, 0, "2026-01-03T23:00:00Z"},
			{"spring-forward gap", "Europe/Amsterdam", 2026, time.March, 29, 2, 30, "2026-03-29T01:00:00Z"},
			{"fall-back fold", "Europe/Amsterdam", 2026, time.October, 25, 2, 30, "2026-10-25T00:30:00Z"},
			{"spring-forward gap", "America/New_York", 2026, time.March, 8, 2, 30, "2026-03-08T07:00:00Z"},
			{"fall-back fold", "America/New_York", 2026, time.November, 1, 1, 30, "2026-11-01T05:30:00Z"},
			{"half-hour gap", "Australia/Lord_Howe", 2026, time.October, 4, 2, 15, "2026-10-03T15:30:00Z"},
			{"half-hour fold", "Australia/Lord_Howe", 2026, time.April, 5, 1, 45, "2026-04-04T14:45:00Z"},
			{"gap at midnight", "America/Santiago", 2026, time.September, 6, 0, 0, "2026-09-06T04:00:00Z"},
			{"fold before midnight", "America/Santiago", 2026, time.April, 4, 23, 30, "2026-04-05T02:30:00Z"},
			{"a whole day skipped", "Pacific/Apia", 2011, time.December, 30, 9, 0, "2011-12-30T10:00:00Z"},
		} {
			got := resolve(c.year, c.month, c.day, c.hour, c.minute, zone(t, c.zone))
			if s := got.UTC().Format(time.RFC3339); s != c.want {
				t.Errorf("%s, %s %d-%02d-%02d %02d:%02d: got %s, want %s", c.name, c.zone, c.year, c.month, c.day, c.hour, c.minute, s, c.want)
			}
			if got.Location().String() != c.zone {
				t.Errorf("%s, %s: got a time in %s", c.name, c.zone, got.Location())
			}
		}
	})

	t.Run("should find the latest slot at or before an instant, and the first after it", func(t *testing.T) {
		ams := zone(t, "Europe/Amsterdam")
		weekly := Weekly(time.Sunday, 0, 0, ams)
		jan4 := time.Date(2026, time.January, 4, 0, 0, 0, 0, ams)
		jan11 := time.Date(2026, time.January, 11, 0, 0, 0, 0, ams)
		for _, c := range []struct {
			spec         Spec
			at           time.Time
			latest, next time.Time
		}{
			{weekly, jan11.Add(time.Minute), jan11, jan11.AddDate(0, 0, 7)},
			{weekly, jan11, jan11, jan11.AddDate(0, 0, 7)},
			{weekly, jan11.Add(-time.Minute), jan4, jan11},
			{Weekly(time.Sunday, 6, 15, ams), time.Date(2026, time.March, 29, 6, 14, 0, 0, ams), time.Date(2026, time.March, 22, 6, 15, 0, 0, ams), time.Date(2026, time.March, 29, 6, 15, 0, 0, ams)},
			{Weekly(time.Sunday, 2, 30, ams), time.Date(2026, time.March, 29, 2, 59, 0, 0, time.UTC), time.Date(2026, time.March, 29, 1, 0, 0, 0, time.UTC), time.Date(2026, time.April, 5, 0, 30, 0, 0, time.UTC)},
			{Weekly(time.Sunday, 2, 30, ams), time.Date(2026, time.October, 25, 1, 30, 0, 0, time.UTC), time.Date(2026, time.October, 25, 0, 30, 0, 0, time.UTC), time.Date(2026, time.November, 1, 1, 30, 0, 0, time.UTC)},
		} {
			if got := c.spec.latest(c.at); !got.Equal(c.latest) {
				t.Errorf("latest at %s: got %s, want %s", c.at, got, c.latest)
			}
			if got := c.spec.next(c.at); !got.Equal(c.next) {
				t.Errorf("next after %s: got %s, want %s", c.at, got, c.next)
			}
		}
	})

	t.Run("should refuse a spec it can't place", func(t *testing.T) {
		ams := zone(t, "Europe/Amsterdam")
		for _, s := range []Spec{{}, Weekly(time.Sunday, 0, 0, nil), Weekly(time.Sunday, 24, 0, ams), Weekly(time.Sunday, -1, 0, ams), Weekly(time.Sunday, 0, 60, ams), Weekly(time.Sunday, 0, -1, ams), Weekly(7, 0, 0, ams), Weekly(-1, 0, 0, ams)} {
			if s.check() == nil {
				t.Errorf("%+v passed", s)
			}
		}
		for _, s := range []Spec{Weekly(time.Sunday, 23, 59, ams), Weekly(time.Saturday, 0, 0, time.UTC)} {
			if err := s.check(); err != nil {
				t.Errorf("%+v: %v", s, err)
			}
		}
	})
}
