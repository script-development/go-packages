package schedule

import (
	"errors"
	"time"
)

type Spec struct {
	weekly bool
	day    time.Weekday
	hour   int
	minute int
	loc    *time.Location
}

func Daily(hour, minute int, loc *time.Location) Spec {
	return Spec{hour: hour, minute: minute, loc: loc}
}

func Weekly(day time.Weekday, hour, minute int, loc *time.Location) Spec {
	return Spec{weekly: true, day: day, hour: hour, minute: minute, loc: loc}
}

func (s Spec) check() error {
	switch {
	case s.loc == nil:
		return errors.New("no location")
	case s.hour < 0 || s.hour > 23:
		return errors.New("hour outside 0 to 23")
	case s.minute < 0 || s.minute > 59:
		return errors.New("minute outside 0 to 59")
	case s.weekly && (s.day < time.Sunday || s.day > time.Saturday):
		return errors.New("weekday outside Sunday to Saturday")
	}

	return nil
}

// latest is the last slot at or before now.
func (s Spec) latest(now time.Time) time.Time {
	var best time.Time
	for _, occ := range s.around(now) {
		if !occ.After(now) && occ.After(best) {
			best = occ
		}
	}

	return best
}

// next is the first slot after t.
func (s Spec) next(t time.Time) time.Time {
	var best time.Time
	for _, occ := range s.around(t) {
		if occ.After(t) && (best.IsZero() || occ.Before(best)) {
			best = occ
		}
	}

	return best
}

// around resolves the slots of the local dates from eight days before t to the day after it, which
// holds both a weekly job's previous slot and its next, wherever a transition moves them.
func (s Spec) around(t time.Time) []time.Time {
	local := t.In(s.loc)
	date := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	var occs []time.Time
	for i := -8; i <= 8; i++ {
		d := date.AddDate(0, 0, i)
		if s.weekly && d.Weekday() != s.day {
			continue
		}
		occs = append(occs, resolve(d.Year(), d.Month(), d.Day(), s.hour, s.minute, s.loc))
	}

	return occs
}

// resolve gives the instant a wall time runs at in loc: in a daylight-saving gap the gap's end, and
// in a fold its first occurrence. time.Date picks either side of a transition, varying by zone.
func resolve(year int, month time.Month, day, hour, minute int, loc *time.Location) time.Time {
	want := time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
	t0 := time.Date(year, month, day, hour, minute, 0, 0, loc)
	start, end := t0.ZoneBounds()

	offsets := []time.Time{t0}
	if !start.IsZero() {
		offsets = append(offsets, start.Add(-time.Nanosecond))
	}
	if !end.IsZero() {
		offsets = append(offsets, end)
	}

	var first time.Time
	for _, o := range offsets {
		_, offset := o.Zone()
		u := want.Add(-time.Duration(offset) * time.Second).In(loc)
		if wall(u).Equal(want) && (first.IsZero() || u.Before(first)) {
			first = u
		}
	}
	if !first.IsZero() {
		return first
	}
	if wall(t0).After(want) {
		return start
	}

	return end
}

func wall(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}
