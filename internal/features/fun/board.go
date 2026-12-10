package fun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
	"github.com/NotCavnfox/holyarrs-discord/internal/i18n"
)

const (
	storeDoc = "recap"
	// sampleEvery is how often the watch totals are read: to notice the end
	// of the week, and to start counting a newly seen person from now.
	sampleEvery = 30 * time.Minute
	// minWeek keeps the first week from being a few hours long when the
	// plugin is installed just before the recap time.
	minWeek = 24 * time.Hour
	// postGrace is how long after the recap time a recap is still posted.
	// A failed post is tried again until then; past it, the week moves on
	// without one, also when the plugin was off at the recap time.
	postGrace = 24 * time.Hour

	boardRows   = 10 // named rows on /leaderboard
	recapRows   = 5  // named rows in the weekly recap
	recapTitles = 8  // new titles listed in the weekly recap
	// minFoldTotal is how many unnamed people the closing line must cover
	// before it shows their combined plays: a total over one or two people
	// is as good as naming them.
	minFoldTotal = 3
)

// recapDoc is recap.json: where the week began and each person's play count
// at that moment. A key is a HolyArrs user id, or a short hash of a
// media-server account name for an account with no HolyArrs user. Nothing
// else about a person is kept.
type recapDoc struct {
	WeekStart time.Time      `json:"week_start"`
	Base      map[string]int `json:"base"`
}

// row is one person on a board. user is empty for a media-server account
// with no HolyArrs user: such a person can never be named.
type row struct {
	key   string
	user  core.UserID
	plays int
}

// totals adds up the plays per person. One person can have several
// media-server accounts.
func totals(ps []core.PersonWatch) []row {
	idx := map[string]int{}
	var rows []row
	for _, p := range ps {
		key := string(p.UserID)
		if p.UserID == "" {
			sum := sha256.Sum256([]byte(p.UserName))
			key = "acct:" + hex.EncodeToString(sum[:6])
		}
		if i, ok := idx[key]; ok {
			rows[i].plays += p.Plays
			continue
		}
		idx[key] = len(rows)
		rows = append(rows, row{key: key, user: p.UserID, plays: p.Plays})
	}
	return rows
}

// since turns all-time rows into plays since the week began. A person who
// was not seen then counts from zero.
func since(rows []row, base map[string]int) []row {
	out := make([]row, 0, len(rows))
	for _, r := range rows {
		b, ok := base[r.key]
		if !ok {
			b = r.plays
		}
		r.plays = max(0, r.plays-b)
		out = append(out, r)
	}
	return out
}

// ranked drops people with no plays and sorts the rest, most plays first.
func ranked(rows []row) []row {
	out := make([]row, 0, len(rows))
	for _, r := range rows {
		if r.plays > 0 {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].plays > out[j].plays })
	return out
}

// mentionFor is the Discord mention of a HolyArrs user who chose to show
// their name next to what they watch, and "" for everyone else.
func mentionFor(user core.UserID, links core.Links) string {
	if user == "" || links == nil {
		return ""
	}
	l, ok := links.ByUser(user)
	if !ok || !l.ShowWatching || l.DiscordID == "" {
		return ""
	}
	for _, r := range l.DiscordID {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return "<@" + l.DiscordID + ">"
}

func plays(n int, lang i18n.Lang) string {
	if n == 1 {
		return i18n.T(lang, "fun.leaderboard.one_play")
	}
	return i18n.T(lang, "fun.leaderboard.plays", n)
}

// boardLines lists ranked rows. Only the top limit are candidates for a
// line, and only those who opted in get one, as a mention. Everyone else is
// counted in a single closing line without a name.
func boardLines(rows []row, limit int, links core.Links, lang i18n.Lang) []string {
	var lines []string
	others, otherPlays := 0, 0
	for i, r := range rows {
		m := ""
		if i < limit {
			m = mentionFor(r.user, links)
		}
		if m == "" {
			others++
			otherPlays += r.plays
			continue
		}
		lines = append(lines, fmt.Sprintf("%d\\. %s · %s", len(lines)+1, m, plays(r.plays, lang)))
	}
	if others > 0 {
		var l string
		switch {
		case len(lines) == 0 && others == 1:
			l = i18n.T(lang, "fun.board.one_person")
		case len(lines) == 0:
			l = i18n.T(lang, "fun.board.n_people", others)
		case others == 1:
			l = i18n.T(lang, "fun.board.one_other")
		default:
			l = i18n.T(lang, "fun.board.n_others", others)
		}
		if others >= minFoldTotal {
			l += ", " + plays(otherPlays, lang)
		}
		if len(lines) > 0 {
			l = i18n.T(lang, "fun.board.and_prefix", l)
		}
		lines = append(lines, l)
	}
	return lines
}

// nextRecap is the first recap time after the week began: the given day and
// hour in UTC, at least minWeek later.
func nextRecap(weekStart time.Time, day time.Weekday, hour int) time.Time {
	a := weekStart.UTC()
	t := time.Date(a.Year(), a.Month(), a.Day(), hour, 0, 0, 0, time.UTC)
	t = t.AddDate(0, 0, (int(day)-int(t.Weekday())+7)%7)
	for t.Sub(a) < minWeek {
		t = t.AddDate(0, 0, 7)
	}
	return t
}

// sample reads the watch totals once. It starts the first week, starts
// counting people it has not seen before, and at the end of the week posts
// the recap and begins the next week.
func (f *Feature) sample(ctx context.Context) error {
	ps, err := f.d.HA.WatchPeople(ctx)
	if err != nil {
		return err
	}
	rows := totals(ps)
	now := f.d.Now()

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.doc.WeekStart.IsZero() || f.doc.Base == nil {
		f.startWeek(rows, now)
		return f.d.Store.Save(storeDoc, f.doc)
	}
	changed := false
	for _, r := range rows {
		// New here, or the media server's history was reset: count from now.
		if b, ok := f.doc.Base[r.key]; !ok || r.plays < b {
			f.doc.Base[r.key] = r.plays
			changed = true
		}
	}
	switch due := nextRecap(f.doc.WeekStart, f.d.Cfg.RecapDay, f.d.Cfg.RecapHour); {
	case now.Before(due):
	case now.Sub(due) >= postGrace:
		// Discord refused the post all along, or the plugin was off past the
		// recap time. A recap now would come at an odd hour and could cover
		// several weeks, so the week starts over without one.
		f.d.Log.Warn("fun: weekly recap skipped, overdue", "late", now.Sub(due).Round(time.Hour))
		f.startWeek(rows, now)
		changed = true
	default:
		if err := f.postRecap(ctx, ranked(since(rows, f.doc.Base)), now); err != nil {
			if changed {
				_ = f.d.Store.Save(storeDoc, f.doc)
			}
			return fmt.Errorf("fun: weekly recap: %w", err) // tried again on the next sample
		}
		f.startWeek(rows, now)
		changed = true
	}
	if !changed {
		return nil
	}
	return f.d.Store.Save(storeDoc, f.doc)
}

// startWeek begins a week at now with everyone's plays as they are.
func (f *Feature) startWeek(rows []row, now time.Time) {
	base := make(map[string]int, len(rows))
	for _, r := range rows {
		base[r.key] = r.plays
	}
	f.doc = recapDoc{WeekStart: now, Base: base}
}

// postRecap posts the week's recap in the announcements channel. Nothing is
// posted when the recap is off, or when nothing was added and nobody
// watched. Callers hold f.mu.
func (f *Feature) postRecap(ctx context.Context, week []row, now time.Time) error {
	cfg := f.d.Cfg
	if !cfg.RecapOn || !cfg.EnableAnnounce || cfg.AnnounceChannel == "" {
		return nil
	}
	added, more, err := f.addedSince(ctx, f.doc.WeekStart)
	if err != nil {
		// The watchers still make a recap.
		f.d.Log.Warn("fun: weekly recap: new titles", "err", err)
	}
	if len(added) == 0 && len(week) == 0 {
		f.d.Log.Info("fun: weekly recap skipped, nothing to say")
		return nil
	}
	_, err = f.d.DC.Send(ctx, cfg.AnnounceChannel, recapMessage(added, more, week, f.d.Links, f.doc.WeekStart, now, f.serverLang()))
	if err == nil {
		f.d.Log.Info("fun: weekly recap posted", "titles", len(added), "watchers", len(week))
	}
	return err
}

// addedSince lists the titles that got new files since t, newest first.
// more says the list may go on: HolyArrs lists at most its newest 20.
func (f *Feature) addedSince(ctx context.Context, t time.Time) (titles []core.Title, more bool, err error) {
	all, err := f.d.HA.RecentlyAdded(ctx, recentCap)
	if err != nil {
		return nil, false, err
	}
	for _, a := range all {
		if a.AddedAt.After(t) {
			titles = append(titles, a)
		}
	}
	sort.SliceStable(titles, func(i, j int) bool { return titles[i].AddedAt.After(titles[j].AddedAt) })
	return titles, len(all) >= recentCap && len(titles) == len(all), nil
}

// recentCap is how many titles HolyArrs lists as recently added at most.
const recentCap = 20

func recapMessage(added []core.Title, more bool, week []row, links core.Links, weekStart, now time.Time, lang i18n.Lang) core.Message {
	var lines []string
	if len(added) > 0 {
		head := i18n.T(lang, "fun.recap.new_count", len(added))
		if more {
			head = i18n.T(lang, "fun.recap.new_count_more", len(added))
		}
		lines = append(lines, head)
		for i, t := range added {
			if i == recapTitles {
				lines = append(lines, i18n.T(lang, "fun.recap.and_more", len(added)-recapTitles))
				break
			}
			lines = append(lines, "• "+titleLabel(t.Name, t.Year))
		}
	}
	if len(week) > 0 {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, i18n.T(lang, "fun.recap.top_watchers"))
		lines = append(lines, boardLines(week, recapRows, links, lang)...)
	}
	lines = append(lines, "", i18n.T(lang, "fun.recap.since", fmt.Sprintf("<t:%d:D>", weekStart.Unix())))
	return clampMessage(core.Message{Embeds: []core.Embed{{
		Title:       i18n.T(lang, "fun.recap.title"),
		Description: joinLines(lines, maxEmbedDesc),
		Color:       colorPick,
		Time:        now,
	}}})
}

// handleLeaderboard answers /leaderboard, privately: the top watchers of the
// week or of all time, and the caller's own plays.
func (f *Feature) handleLeaderboard(ctx context.Context, in *core.Interaction) error {
	lang := f.langFor(in)
	allTime := in.Options["period"] == "all"
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		return err
	}
	ps, err := f.d.HA.WatchPeople(ctx)
	if err != nil {
		f.d.Log.Warn("fun: leaderboard", "err", err)
		return f.d.DC.FollowUp(ctx, in, text(i18n.T(lang, "fun.failed")), true)
	}
	rows := totals(ps)
	e := core.Embed{Title: i18n.T(lang, "fun.leaderboard.all_title"), Color: colorPick}
	if !allTime {
		f.mu.Lock()
		base, weekStart := f.doc.Base, f.doc.WeekStart
		if base == nil {
			// Not sampled yet: the week starts now, with nothing watched.
			base, weekStart = map[string]int{}, f.d.Now()
			for _, r := range rows {
				base[r.key] = r.plays
			}
		}
		rows = since(rows, base)
		f.mu.Unlock()
		e.Title = i18n.T(lang, "fun.leaderboard.week_title")
		e.Footer = i18n.T(lang, "fun.leaderboard.since_footer")
		e.Time = weekStart
	}
	rows = ranked(rows)
	lines := boardLines(rows, boardRows, f.d.Links, lang)
	if len(lines) == 0 {
		lines = []string{i18n.T(lang, "fun.leaderboard.no_plays")}
	}
	if l, ok := f.d.Links.ByDiscord(in.UserID); ok {
		lines = append(lines, "", standing(rows, l.UserID, lang))
	}
	e.Description = joinLines(lines, maxEmbedDesc)
	return f.d.DC.FollowUp(ctx, in, clampMessage(core.Message{Embeds: []core.Embed{e}}), true)
}

// standing is the caller's own plays, shown only to them. It gives no place:
// the named rows are numbered among themselves, and a true rank would tell
// the caller how many unnamed people watched more than they did, which the
// closing line keeps to itself.
func standing(rows []row, user core.UserID, lang i18n.Lang) string {
	for _, r := range rows {
		if r.user == user && user != "" {
			return i18n.T(lang, "fun.leaderboard.you_have", plays(r.plays, lang))
		}
	}
	return i18n.T(lang, "fun.leaderboard.you_none")
}

// runBoard samples the watch totals at start and then every sampleEvery
// until ctx ends.
func (f *Feature) runBoard(ctx context.Context) {
	t := time.NewTicker(sampleEvery)
	defer t.Stop()
	for {
		if err := f.sample(ctx); err != nil && !errors.Is(err, context.Canceled) {
			f.d.Log.Warn("fun: watch totals", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
