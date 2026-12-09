package fun

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
	"github.com/NotCavnfox/holyarrs-discord/internal/i18n"
)

// The rig's clock starts on Wednesday 2026-11-25 12:00 UTC.
func recapCfg() core.Config {
	return core.Config{EnableAnnounce: true, AnnounceChannel: "ann", RecapOn: true, RecapDay: time.Sunday, RecapHour: 18}
}

func person(user core.UserID, name string, n int) core.PersonWatch {
	return core.PersonWatch{UserID: user, UserName: name, Plays: n}
}

// link ties Discord member d<n> to HolyArrs user u<n>.
func link(r *rig, n string, show bool) {
	_ = r.links.Put(core.Link{DiscordID: n, UserID: core.UserID("u" + n), ShowWatching: show})
}

func sample(t *testing.T, f *Feature) {
	t.Helper()
	if err := f.sample(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func board(t *testing.T, f *Feature, caller, period string) core.Embed {
	t.Helper()
	in := &core.Interaction{UserID: caller, Options: map[string]string{}}
	if period != "" {
		in.Options["period"] = period
	}
	if err := f.Commands()[1].Handle(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	return f.d.DC.(*fakeDC).lastReply().Msg.Embeds[0]
}

func TestNextRecap(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct{ start, want string }{
		{"2026-11-25 12:00", "2026-11-29 18:00"}, // Wednesday: the coming Sunday
		{"2026-11-29 18:00", "2026-12-06 18:00"}, // right at the recap: a week on
		{"2026-11-29 17:00", "2026-12-06 18:00"}, // an hour before: too short a week
		{"2026-11-28 18:00", "2026-11-29 18:00"}, // exactly a day before
		{"2026-11-29 19:30", "2026-12-06 18:00"},
	} {
		if got := nextRecap(at(tc.start), time.Sunday, 18); !got.Equal(at(tc.want)) {
			t.Errorf("after %s: %s, want %s", tc.start, got.Format("2006-01-02 15:04"), tc.want)
		}
	}
}

func TestLeaderboardAllTimeAndPrivacy(t *testing.T) {
	r := newRig(recapCfg())
	link(r, "1", true)
	link(r, "2", false) // linked, but did not opt in
	r.ha.people = []core.PersonWatch{
		person("u1", "one", 5), person("u1", "one on another server", 2),
		person("u2", "two", 30), person("", "guest", 9), person("u9", "idle", 0),
	}
	f := newFun(r)

	e := board(t, f, "1", "all")
	// The caller's line has no place: "number 3" under one named row would
	// tell them that both unnamed people watched at least as much as they did.
	want := "1\\. <@1> · 7 plays\nand 2 others\n\nYou have 7 plays."
	if e.Title != "Leaderboard · all time" || e.Description != want {
		t.Errorf("all time for an opted-in member:\n%q\n%q", e.Title, e.Description)
	}
	if rp := r.dc.lastReply(); rp.Kind != "followup" || !rp.Ephemeral {
		t.Errorf("reply = %+v", rp)
	}
	// The member who did not opt in sees their own place, and no name.
	if e := board(t, f, "2", "all"); !strings.HasSuffix(e.Description, "You have 30 plays.") || strings.Contains(e.Description, "<@2>") {
		t.Errorf("for the member who did not opt in: %q", e.Description)
	}
	// A member with no link gets no line about themself.
	if e := board(t, f, "77", "all"); strings.Contains(e.Description, "You ") {
		t.Errorf("for an unlinked member: %q", e.Description)
	}
	for _, s := range []string{"guest", "two", "one"} {
		if strings.Contains(e.Description, s) {
			t.Errorf("the board shows the name %q", s)
		}
	}
}

func TestLeaderboardThisWeek(t *testing.T) {
	r := newRig(recapCfg())
	link(r, "1", true)
	link(r, "2", true)
	r.ha.people = []core.PersonWatch{person("u1", "one", 100), person("u2", "two", 5)}
	f := newFun(r)

	// Before the first sample the week starts now, with nothing watched.
	if e := board(t, f, "1", ""); e.Title != "Leaderboard · this week" || !strings.HasPrefix(e.Description, textNoPlays) ||
		!strings.HasSuffix(e.Description, "You have no plays here yet.") {
		t.Errorf("before a sample: %q %q", e.Title, e.Description)
	}
	sample(t, f)
	start := r.clock.Now()
	r.clock.Add(24 * time.Hour)
	// u2 watches 4, u1 one; a new person appears with a long history.
	r.ha.people = []core.PersonWatch{person("u1", "one", 101), person("u2", "two", 9), person("u3", "three", 500)}
	e := board(t, f, "2", "week")
	want := "1\\. <@2> · 4 plays\n2\\. <@1> · 1 play\n\nYou have 4 plays."
	if e.Description != want || e.Footer != "Since" || !e.Time.Equal(start) {
		t.Errorf("this week: %q footer %q time %v", e.Description, e.Footer, e.Time)
	}
	// All time still counts everything.
	if e := board(t, f, "2", "all"); !strings.HasPrefix(e.Description, "1\\. <@1> · 101 plays\n2\\. <@2> · 9 plays\nand 1 other") {
		t.Errorf("all time: %q", e.Description)
	}
}

func TestLeaderboardWhenHolyArrsFails(t *testing.T) {
	r := newRig(recapCfg())
	r.ha.peopleErr = errors.New("down")
	f := newFun(r)
	in := &core.Interaction{UserID: "1", Options: map[string]string{}}
	if err := f.Commands()[1].Handle(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if rp := r.dc.lastReply(); rp.Msg.Content != textFailed || !rp.Ephemeral {
		t.Errorf("reply = %+v", rp)
	}
}

func TestWeeklyRecap(t *testing.T) {
	r := newRig(recapCfg())
	link(r, "1", true)
	link(r, "2", false)
	r.ha.people = []core.PersonWatch{person("u1", "one", 10), person("u2", "two", 10), person("", "guest", 3)}
	f := newFun(r)
	sample(t, f) // Wednesday noon: the week starts
	start := r.clock.Now()

	// Saturday: not due yet, nothing posted.
	r.clock.Add(3 * 24 * time.Hour)
	r.ha.people = []core.PersonWatch{person("u1", "one", 13), person("u2", "two", 12), person("", "guest", 3), person("u4", "late", 40)}
	sample(t, f)
	if sends, _, _, _, _ := r.dc.snap(); len(sends) != 0 {
		t.Fatalf("%d posts before the recap time", len(sends))
	}

	// Sunday 18:30: due. Two titles came this week, one before it.
	r.clock.Add(30*time.Hour + 30*time.Minute)
	now := r.clock.Now()
	r.ha.recent = []core.Title{
		{ID: 1, Name: "Old", Year: 1990, AddedAt: start.Add(-time.Hour)},
		{ID: 2, Name: "Heat *2*", Year: 1995, AddedAt: start.Add(time.Hour)},
		{ID: 3, Name: "Dark", AddedAt: now.Add(-time.Hour)},
	}
	r.ha.people = []core.PersonWatch{person("u1", "one", 14), person("u2", "two", 12), person("", "guest", 3), person("u4", "late", 41)}
	sample(t, f)
	sends, _, _, _, _ := r.dc.snap()
	if len(sends) != 1 || sends[0].Channel != "ann" || len(sends[0].Msg.Embeds) != 1 {
		t.Fatalf("sends = %+v", sends)
	}
	e := sends[0].Msg.Embeds[0]
	want := "**New in the library: 2**\n• **Dark**\n• **Heat \\*2\\*** (1995)\n\n**Top watchers**\n1\\. <@1> · 4 plays\nand 2 others\n\nSince <t:" +
		strconv.FormatInt(start.Unix(), 10) + ":D>"
	if e.Title != "This week in the library" || e.Description != want || !e.Time.Equal(now) {
		t.Errorf("recap:\n%s\nwant:\n%s", e.Description, want)
	}

	// The next week starts at the post: nothing more is posted, and the
	// weekly board starts from zero.
	sample(t, f)
	if sends, _, _, _, _ := r.dc.snap(); len(sends) != 1 {
		t.Fatalf("%d posts, want 1", len(sends))
	}
	if e := board(t, f, "1", "week"); !strings.HasPrefix(e.Description, textNoPlays) || !e.Time.Equal(now) {
		t.Errorf("new week: %q since %v", e.Description, e.Time)
	}
	var doc recapDoc
	_ = r.store.Load(storeDoc, &doc)
	if !doc.WeekStart.Equal(now) || doc.Base["u1"] != 14 || doc.Base["u4"] != 41 || len(doc.Base) != 4 {
		t.Errorf("saved state = %+v", doc)
	}
	for k := range doc.Base {
		if strings.Contains(k, "guest") {
			t.Errorf("a media-server account name is stored: %q", k)
		}
	}
}

func TestWeeklyRecapOffOrEmpty(t *testing.T) {
	for name, cfg := range map[string]core.Config{
		"recap off":         {EnableAnnounce: true, AnnounceChannel: "ann", RecapDay: time.Sunday, RecapHour: 18},
		"announcements off": {AnnounceChannel: "ann", RecapOn: true, RecapDay: time.Sunday, RecapHour: 18},
		"no channel":        {EnableAnnounce: true, RecapOn: true, RecapDay: time.Sunday, RecapHour: 18},
	} {
		r := newRig(cfg)
		r.ha.people = []core.PersonWatch{person("u1", "one", 1)}
		f := newFun(r)
		sample(t, f)
		r.clock.Add(5 * 24 * time.Hour) // Monday noon: due, and within postGrace
		r.ha.people = []core.PersonWatch{person("u1", "one", 9)}
		sample(t, f)
		if sends, _, _, _, _ := r.dc.snap(); len(sends) != 0 {
			t.Errorf("%s: %d posts", name, len(sends))
		}
		// The week still moved on.
		if e := board(t, f, "x", "week"); !strings.HasPrefix(e.Description, textNoPlays) {
			t.Errorf("%s: the week did not start again: %q", name, e.Description)
		}
	}

	// On, but nothing added and nobody watched: no post.
	r := newRig(recapCfg())
	r.ha.people = []core.PersonWatch{person("u1", "one", 1)}
	f := newFun(r)
	sample(t, f)
	r.clock.Add(5 * 24 * time.Hour)
	sample(t, f)
	if sends, _, _, _, _ := r.dc.snap(); len(sends) != 0 {
		t.Errorf("an empty recap was posted: %+v", sends)
	}
}

// A plugin that was off for weeks does not post a recap at whatever hour it
// comes back, covering all those weeks: a recap more than postGrace late is
// skipped and a new week starts.
func TestWeeklyRecapSkippedWhenLongOverdue(t *testing.T) {
	r := newRig(recapCfg())
	link(r, "1", true)
	r.ha.people = []core.PersonWatch{person("u1", "one", 1)}
	f := newFun(r)
	sample(t, f) // Wednesday noon: the week starts

	r.clock.Add(3 * 7 * 24 * time.Hour) // three weeks off
	now := r.clock.Now()
	r.ha.recent = []core.Title{{ID: 1, Name: "Dark", AddedAt: now.Add(-24 * time.Hour)}}
	r.ha.people = []core.PersonWatch{person("u1", "one", 30)}
	sample(t, f)
	if sends, _, _, _, _ := r.dc.snap(); len(sends) != 0 {
		t.Fatalf("an overdue recap was posted: %+v", sends)
	}
	var doc recapDoc
	_ = r.store.Load(storeDoc, &doc)
	if !doc.WeekStart.Equal(now) || doc.Base["u1"] != 30 {
		t.Errorf("the week did not start again: %+v", doc)
	}
	// The next recap is the normal one, a full week on.
	r.clock.Add(4*24*time.Hour + 7*time.Hour) // Sunday 19:00
	r.ha.people = []core.PersonWatch{person("u1", "one", 32)}
	sample(t, f)
	if sends, _, _, _, _ := r.dc.snap(); len(sends) != 1 || !strings.Contains(sends[0].Msg.Embeds[0].Description, "<@1> · 2 plays") {
		t.Errorf("next recap: %+v", sends)
	}
}

func TestWeeklyRecapRetriesThenGivesUp(t *testing.T) {
	r := newRig(recapCfg())
	r.ha.people = []core.PersonWatch{person("u1", "one", 1)}
	f := newFun(r)
	sample(t, f)
	r.clock.Add(4*24*time.Hour + 7*time.Hour) // Sunday 19:00
	r.ha.people = []core.PersonWatch{person("u1", "one", 6)}
	r.dc.sendErr = errors.New("discord is down")
	if err := f.sample(context.Background()); err == nil {
		t.Fatal("a failed post was not reported")
	}
	// Still the same week: the recap is tried again.
	r.dc.sendErr = nil
	sample(t, f)
	if sends, _, _, _, _ := r.dc.snap(); len(sends) != 1 {
		t.Fatalf("%d posts after Discord came back, want 1", len(sends))
	}

	// A week later Discord is down for over a day: the week moves on.
	r.clock.Add(7 * 24 * time.Hour)
	r.ha.people = []core.PersonWatch{person("u1", "one", 9)}
	r.dc.sendErr = errors.New("missing permission")
	if err := f.sample(context.Background()); err == nil {
		t.Fatal("a failed post was not reported")
	}
	r.clock.Add(postGrace)
	sample(t, f)
	r.dc.sendErr = nil
	if e := board(t, f, "x", "week"); !strings.HasPrefix(e.Description, textNoPlays) {
		t.Errorf("the week did not move on: %q", e.Description)
	}
}

func TestRecapListsAtMostEightTitles(t *testing.T) {
	var added []core.Title
	now := time.Date(2026, 11, 29, 18, 0, 0, 0, time.UTC)
	for i := 0; i < 20; i++ {
		added = append(added, core.Title{ID: core.TitleID(i + 1), Name: "T", AddedAt: now.Add(-time.Duration(i) * time.Hour)})
	}
	m := recapMessage(added, true, nil, nil, now.Add(-7*24*time.Hour), now, i18n.EN)
	d := m.Embeds[0].Description
	if !strings.HasPrefix(d, "**New in the library: 20 or more**\n") || strings.Count(d, "• ") != recapTitles || !strings.Contains(d, "\nand 12 more\n") ||
		strings.Contains(d, "Top watchers") {
		t.Errorf("recap = %q", d)
	}
}

func TestStateSurvivesARestart(t *testing.T) {
	r := newRig(recapCfg())
	link(r, "1", true)
	r.ha.people = []core.PersonWatch{person("u1", "one", 10)}
	sample(t, newFun(r))
	r.ha.people = []core.PersonWatch{person("u1", "one", 12)}
	f := newFun(r) // a restart: a new feature over the same store
	if e := board(t, f, "1", "week"); !strings.HasPrefix(e.Description, "1\\. <@1> · 2 plays") {
		t.Errorf("after a restart: %q", e.Description)
	}
	// A media server whose history was reset counts from the new total.
	r.ha.people = []core.PersonWatch{person("u1", "one", 3)}
	sample(t, f)
	r.ha.people = []core.PersonWatch{person("u1", "one", 4)}
	if e := board(t, f, "1", "week"); !strings.HasPrefix(e.Description, "1\\. <@1> · 1 play\n") {
		t.Errorf("after a reset: %q", e.Description)
	}
}
