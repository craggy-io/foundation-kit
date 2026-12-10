package trigger_test

import (
	"github.com/craggy-io/foundation-kit/trigger"
	"path/filepath"
	"testing"
	"time"
)

func TestClockCoalescesAndRemovesDeadline(t *testing.T) {
	j, err := trigger.Open(t.Context(), filepath.Join(t.TempDir(), "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	b := trigger.Binding{ID: "tick", Target: "work", Spec: trigger.Spec{Event: "clock.tick@1", Clock: &trigger.Source{Kind: "every", Interval: time.Minute}}}
	requireSuccess(t, j.Replace(t.Context(), []trigger.Binding{b}))
	now := time.Now().UTC().Add(24 * time.Hour)
	requireSuccess(t, j.Tick(t.Context(), now))
	requireSuccess(t, j.Tick(t.Context(), now))
	rows := j.List("")
	if len(rows) != 1 {
		t.Fatalf("missed ticks did not coalesce: %d", len(rows))
	}
	requireSuccess(t, j.Replace(t.Context(), nil))
	requireSuccess(t, j.Tick(t.Context(), now.Add(time.Hour)))
	if len(j.List("")) != 1 {
		t.Fatal("removed timer fired")
	}
	if err := j.Transition(t.Context(), "", rows[0].ID, "ready", "running", "", false); err == nil {
		t.Fatal("removed binding claimed")
	}
	if err := j.Transition(t.Context(), "", rows[0].ID, "ready", "done", "", false); err == nil {
		t.Fatal("invalid transition accepted")
	}
}

func requireSuccess(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// A cron source with a zone fires at its wall-clock time there, across a
// change of offset.
func TestCronInZone(t *testing.T) {
	s := trigger.Source{Kind: "cron", Expr: "0 2 * * *", TZ: "Europe/London"}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	winter := s.Next(time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC))
	summer := s.Next(time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC))
	if winter != time.Date(2026, 1, 11, 2, 0, 0, 0, time.UTC) || summer != time.Date(2026, 7, 11, 1, 0, 0, 0, time.UTC) {
		t.Fatalf("winter %v, summer %v", winter, summer)
	}
	if (trigger.Source{Kind: "cron", Expr: "0 2 * * *", TZ: "Nowhere/City"}).Validate() == nil {
		t.Fatal("an unknown zone was taken")
	}
}

// nextWithin runs s.Next with a deadline, so a search that stands still fails
// the test instead of hanging it.
func nextWithin(t *testing.T, s trigger.Source, from time.Time) time.Time {
	t.Helper()
	done := make(chan time.Time, 1)
	go func() { done <- s.Next(from) }()
	select {
	case at := <-done:
		return at
	case <-time.After(5 * time.Second):
		t.Fatalf("%s in %s from %v did not return", s.Expr, s.TZ, from)
		return time.Time{}
	}
}

// A spring-forward skips an hour; the search steps over it rather than being
// normalised back into the hour before it for ever, and a time inside the gap
// doesn't fire that day.
func TestCronAcrossSpringForward(t *testing.T) {
	from := time.Date(2026, 3, 7, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		expr, tz string
		from     time.Time
		want     []time.Time
	}{
		{"0 9 * * *", "America/New_York", from, []time.Time{
			time.Date(2026, 3, 7, 14, 0, 0, 0, time.UTC), // 09:00 EST
			time.Date(2026, 3, 8, 13, 0, 0, 0, time.UTC), // 09:00 EDT
			time.Date(2026, 3, 9, 13, 0, 0, 0, time.UTC),
		}},
		{"30 2 * * *", "America/New_York", from, []time.Time{
			time.Date(2026, 3, 9, 6, 30, 0, 0, time.UTC), // 2026-03-08 02:30 never happens
			time.Date(2026, 3, 10, 6, 30, 0, 0, time.UTC),
		}},
		{"0 9 * * *", "America/Chicago", from, []time.Time{
			time.Date(2026, 3, 7, 15, 0, 0, 0, time.UTC),
			time.Date(2026, 3, 8, 14, 0, 0, 0, time.UTC),
		}},
		{"15 2 * * *", "America/Chicago", from, []time.Time{
			time.Date(2026, 3, 9, 7, 15, 0, 0, time.UTC),
		}},
		{"0 * * * *", "America/New_York", time.Date(2026, 3, 8, 6, 30, 0, 0, time.UTC), []time.Time{
			time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC), // 03:00 EDT, straight after 01:00 EST
			time.Date(2026, 3, 8, 8, 0, 0, 0, time.UTC),
		}},
	}
	for _, c := range cases {
		s := trigger.Source{Kind: "cron", Expr: c.expr, TZ: c.tz}
		at := c.from
		for i, want := range c.want {
			at = nextWithin(t, s, at)
			if !at.Equal(want) {
				t.Fatalf("%s in %s, occurrence %d: got %v, want %v", c.expr, c.tz, i, at, want)
			}
		}
	}
}

// A fall-back repeats an hour; a fixed time in it fires once, at its first
// occurrence, while an hourly schedule still fires through both.
func TestCronAcrossFallBack(t *testing.T) {
	s := trigger.Source{Kind: "cron", Expr: "30 1 * * *", TZ: "America/New_York"}
	at := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	want := []time.Time{
		time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC), // 01:30 EDT
		time.Date(2026, 11, 2, 6, 30, 0, 0, time.UTC), // not 01:30 EST on the 1st
	}
	for i, w := range want {
		at = nextWithin(t, s, at)
		if !at.Equal(w) {
			t.Fatalf("occurrence %d: got %v, want %v", i, at, w)
		}
	}
	hourly := trigger.Source{Kind: "cron", Expr: "0 * * * *", TZ: "America/New_York"}
	at = time.Date(2026, 11, 1, 4, 30, 0, 0, time.UTC)
	for i, w := range []time.Time{
		time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC), // 01:00 EDT
		time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC), // 01:00 EST
		time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC),
	} {
		at = nextWithin(t, hourly, at)
		if !at.Equal(w) {
			t.Fatalf("hourly occurrence %d: got %v, want %v", i, at, w)
		}
	}
}

// A binding enabled again is due afresh from then: the time it fell due while
// it was off is not owed, so it doesn't start at once.
func TestReenabledBindingIsDueAfresh(t *testing.T) {
	j, err := trigger.Open(t.Context(), filepath.Join(t.TempDir(), "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	const every = 500 * time.Millisecond
	b := trigger.Binding{ID: "tick", Target: "work", Spec: trigger.Spec{Event: "clock.tick@1", Clock: &trigger.Source{Kind: "every", Interval: every}}}
	requireSuccess(t, j.Replace(t.Context(), []trigger.Binding{b}))
	b.Disabled = true
	requireSuccess(t, j.Replace(t.Context(), []trigger.Binding{b}))
	if _, ok := j.Due("tick"); ok {
		t.Fatal("a disabled binding reported a due time")
	}
	time.Sleep(every + 100*time.Millisecond)
	requireSuccess(t, j.Tick(t.Context(), time.Now().UTC()))
	b.Disabled = false
	before := time.Now().UTC()
	requireSuccess(t, j.Replace(t.Context(), []trigger.Binding{b}))
	due, ok := j.Due("tick")
	if !ok || due.Before(before.Add(every)) {
		t.Fatalf("re-enabled binding due at %v, want at least %v", due, before.Add(every))
	}
	requireSuccess(t, j.Tick(t.Context(), time.Now().UTC()))
	if n := len(j.List("")); n != 0 {
		t.Fatalf("re-enabled binding started at once: %d deliveries", n)
	}
}
