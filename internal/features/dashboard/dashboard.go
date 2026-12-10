// Package dashboard keeps one pinned message per tile in the dashboard
// channel and edits it in place when its content changes. Recently added and
// Coming up carry a 3x3 poster grid drawn here as one attached picture.
package dashboard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
	"github.com/NotCavnfox/holyarrs-discord/internal/i18n"
	"github.com/NotCavnfox/holyarrs-discord/internal/postergrid"
)

const (
	storeDoc        = "tiles"
	tileRows        = 10
	upcomingDays    = 14
	defaultRefresh  = 5 * time.Minute
	defaultDebounce = 10 * time.Second
	colorTile       = 0x5865F2

	gridCells      = postergrid.Cells // titles on a poster-grid tile
	posterFetchers = 3                // poster reads at once
	posterTimeout  = 20 * time.Second // per poster: the read, a wait for its turn to decode, and the small copy if needed
	maxPosterBytes = 1 << 20          // a small copy over this is not drawn; a real one is under 100 KB
	// posterRetries is how many later refreshes try again when a poster read
	// failed for a reason that may pass. After that the tile stays as it is
	// until its content changes.
	posterRetries = 3
)

// Tile keys, in the order the messages are created.
const (
	tileAdded    = "added"
	tileWatched  = "watched"
	tileTop      = "top"
	tileUpcoming = "upcoming"
	tileLeaving  = "leaving"
)

// errNoTile means the tile is not shown at all: HolyArrs has nothing to fill
// it with (the Leaving soon list before HolyArrs 1.3.18). It is not an error.
var errNoTile = errors.New("tile not offered by this HolyArrs")

type tileState struct {
	MessageID string `json:"message_id"`
	// Hash covers everything the tile shows: its text and, for a poster
	// grid, the title ids and poster references in grid order.
	Hash string `json:"hash"`
	// Retries counts the refreshes that drew this content with a poster
	// missing because its read failed.
	Retries int `json:"retries,omitempty"`
}

// gridItem is one cell of a poster-grid tile.
type gridItem struct {
	ID      core.TitleID `json:"id"`
	Title   string       `json:"title"`
	Artwork string       `json:"artwork"` // core.Title.Artwork; empty: no poster to read
}

type tilesDoc struct {
	Channel string               `json:"channel"`
	Tiles   map[string]tileState `json:"tiles"`
}

// Feature is the dashboard.
type Feature struct {
	d        core.Deps
	debounce time.Duration

	mu     sync.Mutex // one refresh at a time; guards doc
	doc    tilesDoc
	loaded bool

	// events is subscribed in New so nothing published before Run is lost.
	events <-chan core.Event

	// noLeaving notes that the "Leaving soon needs a newer HolyArrs" line
	// was logged, so it is logged once per start; guarded by mu.
	noLeaving bool
}

// New builds the dashboard feature.
func New(d core.Deps) *Feature {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	f := &Feature{d: d, debounce: defaultDebounce}
	if f.enabled() && d.Events != nil {
		f.events = d.Events.Subscribe(f.Name())
	}
	return f
}

func (f *Feature) Name() string { return "dashboard" }

func (f *Feature) enabled() bool {
	return f.d.Cfg.EnableDashboard && f.d.Cfg.DashboardChannel != ""
}

func (f *Feature) langFor(in *core.Interaction) i18n.Lang {
	loc := ""
	if in != nil {
		loc = in.Locale
	}
	return i18n.Resolve(loc, f.d.Cfg.Language)
}

func (f *Feature) serverLang() i18n.Lang {
	return i18n.Resolve("", f.d.Cfg.Language)
}

// Commands returns /dashboard refresh (admins only) when the dashboard is on.
func (f *Feature) Commands() []core.Command {
	if !f.enabled() {
		return nil
	}
	return []core.Command{{
		Name:                     "dashboard",
		NameLocalizations:        i18n.Localizations("cmd.dashboard.name"),
		Description:              i18n.T(i18n.EN, "cmd.dashboard.desc"),
		DescriptionLocalizations: i18n.Localizations("cmd.dashboard.desc"),
		AdminOnly:                true,
		Sub: []core.Command{{
			Name:                     "refresh",
			NameLocalizations:        i18n.Localizations("cmd.dashboard.refresh.name"),
			Description:              i18n.T(i18n.EN, "cmd.dashboard.refresh.desc"),
			DescriptionLocalizations: i18n.Localizations("cmd.dashboard.refresh.desc"),
			AdminOnly:                true,
			Handle:                   f.handleRefresh,
		}},
	}}
}

func (f *Feature) handleRefresh(ctx context.Context, in *core.Interaction) error {
	lang := f.langFor(in)
	if !in.IsAdmin {
		return f.d.DC.Respond(ctx, in, core.Message{Content: i18n.T(lang, "dashboard.admin_only")}, true)
	}
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		return err
	}
	text := i18n.T(lang, "dashboard.refresh_done")
	// Forced: every tile is drawn and sent again, so a tile message that was
	// deleted in Discord comes back even when its content did not change.
	if err := f.refresh(ctx, true); err != nil {
		f.d.Log.Warn("dashboard: manual refresh", "err", err)
		text = i18n.T(lang, "dashboard.refresh_partial")
	}
	return f.d.DC.FollowUp(ctx, in, core.Message{Content: text}, true)
}

// Run refreshes on a timer and, debounced, on library, request and link
// events (a link change can add or remove a name on Top watchers).
func (f *Feature) Run(ctx context.Context) error {
	if !f.enabled() {
		<-ctx.Done()
		return nil
	}
	every := f.d.Cfg.RefreshEvery
	if every <= 0 {
		every = defaultRefresh
	}
	events := f.events
	refresh := func() {
		if err := f.Refresh(ctx); err != nil && ctx.Err() == nil {
			f.d.Log.Warn("dashboard: refresh", "err", err)
		}
	}
	refresh()
	tick := time.NewTicker(every)
	defer tick.Stop()
	var debounce *time.Timer
	var debounceC <-chan time.Time
	defer func() {
		if debounce != nil {
			debounce.Stop()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			refresh()
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if relevant(ev.Type) && debounceC == nil {
				debounce = time.NewTimer(f.debounce)
				debounceC = debounce.C
			}
		case <-debounceC:
			debounceC = nil
			refresh()
		}
	}
}

func relevant(t core.EventType) bool {
	switch t {
	case core.EventTitleAdded, core.EventTitleImported, core.EventRequestCreated, core.EventRequestApproved,
		core.EventRequestAvailable, core.EventRequestDeclined,
		core.EventLinkChanged, core.EventLinkRemoved:
		return true
	}
	return false
}

func (f *Feature) load() {
	if f.loaded {
		return
	}
	f.loaded = true
	var doc tilesDoc
	if err := f.d.Store.Load(storeDoc, &doc); err != nil {
		f.d.Log.Warn("dashboard: load tiles", "err", err)
		doc = tilesDoc{}
	}
	ch := f.d.Cfg.DashboardChannel
	if doc.Tiles == nil || doc.Channel != ch {
		// A new channel means the old message ids are useless.
		doc = tilesDoc{Channel: ch, Tiles: map[string]tileState{}}
	}
	f.doc = doc
}

// Refresh renders every tile and sends, edits or skips each one. A tile that
// fails is reported in the returned error; the others still update.
func (f *Feature) Refresh(ctx context.Context) error { return f.refresh(ctx, false) }

// refresh is Refresh; with force no tile is skipped for being unchanged.
func (f *Feature) refresh(ctx context.Context, force bool) error {
	if !f.enabled() {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.load()
	now := f.d.Now()

	lang := f.serverLang()
	tiles := []struct {
		key    string
		render func() (core.Embed, []gridItem, error)
	}{
		{tileAdded, func() (core.Embed, []gridItem, error) {
			ts, err := f.d.HA.RecentlyAdded(ctx, gridCells)
			if err != nil {
				return core.Embed{}, nil, err
			}
			e, grid := renderAdded(ts, lang)
			return e, grid, nil
		}},
		{tileWatched, func() (core.Embed, []gridItem, error) {
			ws, err := f.d.HA.RecentlyWatched(ctx, tileRows)
			if err != nil {
				return core.Embed{}, nil, err
			}
			return renderWatched(ws, lang), nil, nil
		}},
		{tileTop, func() (core.Embed, []gridItem, error) {
			ps, err := f.d.HA.WatchPeople(ctx)
			if err != nil {
				return core.Embed{}, nil, err
			}
			return renderTop(ps, f.d.Links, lang), nil, nil
		}},
		{tileUpcoming, func() (core.Embed, []gridItem, error) {
			cs, err := f.d.HA.Upcoming(ctx, upcomingDays)
			if err != nil {
				return core.Embed{}, nil, err
			}
			e, grid := renderUpcoming(cs, now, lang)
			return e, grid, nil
		}},
		{tileLeaving, func() (core.Embed, []gridItem, error) {
			ls, err := f.d.HA.LeavingSoon(ctx)
			if errors.Is(err, core.ErrUnsupported) {
				if !f.noLeaving {
					f.noLeaving = true
					f.d.Log.Info("dashboard: Leaving soon needs HolyArrs 1.3.18 or newer; tile not shown")
				}
				return core.Embed{}, nil, errNoTile
			}
			if err != nil {
				return core.Embed{}, nil, err
			}
			return renderLeaving(ls, lang), nil, nil
		}},
	}

	var errs []error
	changed := false
	for _, t := range tiles {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		e, grid, err := t.render()
		if errors.Is(err, errNoTile) {
			continue
		}
		if err != nil {
			f.d.Log.Warn("dashboard: render tile", "tile", t.key, "err", err)
			errs = append(errs, fmt.Errorf("tile %s: %w", t.key, err))
			continue
		}
		e.Color = colorTile
		e.Footer = i18n.T(lang, "dashboard.updated")
		e.Time = time.Time{}
		file := t.key + ".jpg"
		if len(grid) > 0 {
			e.Image = "attachment://" + file
		}
		msg := core.Message{Embeds: []core.Embed{clampEmbed(e)}}
		h := hashTile(msg, grid) // before Time is set: the clock must not force an edit
		st := f.doc.Tiles[t.key]
		if !force && st.MessageID != "" && st.Hash == h && (st.Retries == 0 || st.Retries >= posterRetries) {
			continue // nothing changed: no poster reads, no upload
		}
		retries := 0
		if len(grid) > 0 {
			jpg, failed, err := f.composeGrid(ctx, t.key, grid)
			switch {
			case ctx.Err() != nil:
				errs = append(errs, ctx.Err())
				continue
			case err != nil:
				// The list still says everything; post it without the picture.
				f.d.Log.Warn("dashboard: draw tile", "tile", t.key, "err", err)
				msg.Embeds[0].Image = ""
			default:
				msg.Files = []core.File{{Name: file, ContentType: "image/jpeg", Data: jpg}}
			}
			if failed > 0 || err != nil {
				retries = 1
				if st.Hash == h {
					retries = st.Retries + 1
				}
			}
		}
		msg.Embeds[0].Time = now
		if err := f.sync(ctx, t.key, msg, h, retries); err != nil {
			f.d.Log.Warn("dashboard: update tile", "tile", t.key, "err", err)
			errs = append(errs, fmt.Errorf("tile %s: %w", t.key, err))
			continue
		}
		changed = true
	}
	if changed {
		if err := f.d.Store.Save(storeDoc, f.doc); err != nil {
			f.d.Log.Warn("dashboard: save tiles", "err", err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// errPosterTooBig is a poster that is too large to draw even as HolyArrs's
// small copy. It wraps core.ErrNotFound so it is not read again: trying again
// will not help.
var errPosterTooBig = fmt.Errorf("poster over the size cap: %w", core.ErrNotFound)

// readPoster returns one stored poster ready for a grid cell. It reads the
// full-size picture and scales it down here, so the grid is sharp. When that
// picture is too large to read or decode, or is not a picture the grid can
// use, HolyArrs's small copy (250 px a side) is drawn instead; small says
// so. Posters are decoded one at a time (decode), so only one large picture
// is in memory at any moment.
func (f *Feature) readPoster(ctx context.Context, ref string, decode *sync.Mutex) (pic image.Image, small bool, err error) {
	fit := func(data []byte) (image.Image, error) {
		decode.Lock()
		defer decode.Unlock()
		return postergrid.Fit(data)
	}
	data, _, err := f.d.HA.Artwork(ctx, ref)
	if err == nil {
		if pic, err = fit(data); err == nil {
			return pic, false, nil
		}
	} else if !errors.Is(err, core.ErrTooLarge) {
		return nil, false, err // missing, not permitted or a failed read: the small copy would answer the same
	}
	// Too large to read or to decode, or not usable at full size: the small copy.
	data, _, err = f.d.HA.Thumbnail(ctx, ref)
	switch {
	case errors.Is(err, core.ErrTooLarge), err == nil && len(data) > maxPosterBytes:
		return nil, true, errPosterTooBig
	case err != nil:
		return nil, true, err
	}
	if pic, err = fit(data); err != nil {
		return nil, true, fmt.Errorf("%w: %s", errPosterUnusable, strings.TrimPrefix(err.Error(), "postergrid: "))
	}
	return pic, true, nil
}

// errPosterUnusable is a stored poster the grid cannot draw at either size.
// Like errPosterTooBig it is final for this picture.
var errPosterUnusable = fmt.Errorf("poster not usable: %w", core.ErrNotFound)

// composeGrid reads the posters of a grid tile, at most posterFetchers at
// once, and draws them as one JPEG. Each poster is scaled to its cell as soon
// as it is read, so only the cell-sized pictures are held together. A title
// with no stored poster, or whose poster cannot be read or used, gets a cell
// with its name. failed counts the reads that failed for a reason that may
// pass (not "no such picture" and not "no permission"), so the caller can try
// again later.
func (f *Feature) composeGrid(ctx context.Context, key string, grid []gridItem) (jpg []byte, failed int, err error) {
	if len(grid) > gridCells {
		grid = grid[:gridCells]
	}
	// One read per picture, even when several episodes share a poster.
	type result struct {
		pic   image.Image
		small bool
		err   error
	}
	got := map[string]*result{}
	var refs []string
	for _, g := range grid {
		if g.Artwork != "" && got[g.Artwork] == nil {
			got[g.Artwork] = &result{}
			refs = append(refs, g.Artwork)
		}
	}
	var wg sync.WaitGroup
	var decode sync.Mutex
	slots := make(chan struct{}, posterFetchers)
	for _, ref := range refs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				got[ref].err = ctx.Err()
				return
			}
			defer func() { <-slots }()
			c, cancel := context.WithTimeout(ctx, posterTimeout)
			defer cancel()
			r := got[ref]
			r.pic, r.small, r.err = f.readPoster(c, ref, &decode)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	cells := make([]postergrid.Cell, len(grid))
	want, denied, small := 0, 0, 0
	why := map[string]int{} // why a stored poster was not drawn; reasons only, no names
	for i, g := range grid {
		cells[i].Title = g.Title
		r := got[g.Artwork]
		if r == nil {
			continue
		}
		want++
		switch {
		case r.err == nil:
			cells[i].Picture = r.pic
			if r.small {
				small++
			}
		case errors.Is(r.err, core.ErrForbidden):
			denied++
			why["not permitted"]++
		case errors.Is(r.err, errPosterTooBig):
			why["over the size cap"]++
		case errors.Is(r.err, errPosterUnusable):
			why[strings.TrimPrefix(r.err.Error(), errPosterUnusable.Error()+": ")]++
		case errors.Is(r.err, core.ErrNotFound):
			why["not found"]++
		default:
			failed++
			why["read failed"]++
		}
	}
	jpg, drawn, unusable, err := postergrid.ComposeDetail(cells)
	if err != nil {
		return nil, failed, err
	}
	for _, u := range unusable {
		why[u]++
	}
	if denied > 0 {
		f.d.Log.Warn("dashboard: posters need the library.artwork.read permission", "tile", key, "posters", denied)
	}
	f.d.Log.Info("dashboard: drew tile", "tile", key, "titles", len(grid), "listed", want, "drawn", drawn, "small", small, "failed", failed, "bytes", len(jpg))
	if len(why) > 0 {
		reasons := make([]string, 0, len(why))
		for r, n := range why {
			reasons = append(reasons, fmt.Sprintf("%dx %s", n, r))
		}
		sort.Strings(reasons)
		f.d.Log.Warn("dashboard: posters not drawn", "tile", key, "why", strings.Join(reasons, "; "))
	}
	return jpg, failed, nil
}

// sync makes the channel show msg for one tile and notes its hash. An edit
// replaces the message's old attachment with the one in msg.
func (f *Feature) sync(ctx context.Context, key string, msg core.Message, hash string, retries int) error {
	ch := f.d.Cfg.DashboardChannel
	st := f.doc.Tiles[key]
	if st.MessageID != "" {
		err := f.d.DC.Edit(ctx, ch, st.MessageID, msg)
		if err == nil {
			st.Hash, st.Retries = hash, retries
			f.doc.Tiles[key] = st
			return nil
		}
		if !errors.Is(err, core.ErrNotFound) {
			return err
		}
		// The message was deleted: fall through and make a new one.
	}
	id, err := f.d.DC.Send(ctx, ch, msg)
	if err != nil {
		return err
	}
	f.doc.Tiles[key] = tileState{MessageID: id, Hash: hash, Retries: retries}
	if err := f.d.DC.Pin(ctx, ch, id); err != nil {
		f.d.Log.Warn("dashboard: pin tile", "tile", key, "err", err)
	}
	return nil
}

// gridDrawing is raised when grids are drawn differently, so every grid tile
// is drawn once more after an update. 2: full-size posters scaled down.
const gridDrawing = 2

// gridDraw is gridDrawing for a tile with a grid and 0 for a text tile, so
// text tiles keep their hash.
func gridDraw(grid []gridItem) int {
	if len(grid) == 0 {
		return 0
	}
	return gridDrawing
}

// hashTile is the identity of what a tile shows. The picture itself is left
// out: it follows from the grid, and drawing it is what the hash avoids.
func hashTile(m core.Message, grid []gridItem) string {
	b, _ := json.Marshal(struct {
		Msg  core.Message
		Grid []gridItem
		Draw int `json:",omitempty"`
	}{m, grid, gridDraw(grid)})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func body(lines []string, lang i18n.Lang) string {
	if len(lines) == 0 {
		return i18n.T(lang, "dashboard.nothing_here")
	}
	return joinLines(lines, maxEmbedDesc)
}

// renderAdded is the Recently added tile: the gridCells newest titles as a
// numbered list, and the same titles in the same order for the poster grid.
func renderAdded(ts []core.Title, lang i18n.Lang) (core.Embed, []gridItem) {
	ts = append([]core.Title(nil), ts...)
	sort.SliceStable(ts, func(i, j int) bool { return ts[i].AddedAt.After(ts[j].AddedAt) })
	if len(ts) > gridCells {
		ts = ts[:gridCells]
	}
	lines := make([]string, 0, len(ts))
	grid := make([]gridItem, 0, len(ts))
	for i, t := range ts {
		lines = append(lines, fmt.Sprintf("%d\\. %s", i+1, titleLabel(t.Name, t.Year)))
		grid = append(grid, gridItem{ID: t.ID, Title: t.Name, Artwork: t.Artwork})
	}
	return core.Embed{Title: i18n.T(lang, "dashboard.tile.added"), Description: body(lines, lang)}, grid
}

// renderWatched lists titles and when they were last watched. HolyArrs does
// not say who watched what, and neither does this tile.
func renderWatched(ws []core.WatchedTitle, lang i18n.Lang) core.Embed {
	ws = append([]core.WatchedTitle(nil), ws...)
	sort.SliceStable(ws, func(i, j int) bool { return ws[i].LastWatched.After(ws[j].LastWatched) })
	if len(ws) > tileRows {
		ws = ws[:tileRows]
	}
	lines := make([]string, 0, len(ws))
	for _, w := range ws {
		l := titleLabel(w.Title.Name, w.Title.Year)
		if !w.LastWatched.IsZero() {
			l += " · " + relTime(w.LastWatched)
		}
		lines = append(lines, l)
	}
	e := core.Embed{Title: i18n.T(lang, "dashboard.tile.watched"), Description: i18n.T(lang, "dashboard.nothing_yet")}
	if len(lines) > 0 {
		e.Description = joinLines(lines, maxEmbedDesc)
	}
	return e
}

// mentionFor returns the Discord mention to show for a watcher, or "" when
// the person has not opted in. No user id, no link, or a link without
// ShowWatching all mean no name.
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
		return i18n.T(lang, "dashboard.one_play")
	}
	return i18n.T(lang, "dashboard.plays", n)
}

// minFoldTotal is how many unnamed people the closing line must cover
// before it shows their combined plays.
const minFoldTotal = 3

// renderTop ranks people by plays. Only the top tileRows are candidates for a
// row, and only those who opted in get one, as a Discord mention. Everyone
// else is counted in a single closing line without a name.
func renderTop(ps []core.PersonWatch, links core.Links, lang i18n.Lang) core.Embed {
	type row struct {
		user  core.UserID
		plays int
	}
	idx := map[core.UserID]int{}
	var rows []row
	for _, p := range ps {
		if p.Plays <= 0 {
			continue
		}
		if p.UserID != "" { // one person can have several media-server accounts
			if i, ok := idx[p.UserID]; ok {
				rows[i].plays += p.Plays
				continue
			}
			idx[p.UserID] = len(rows)
		}
		rows = append(rows, row{p.UserID, p.Plays})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].plays > rows[j].plays })

	var lines []string
	others, otherPlays := 0, 0
	for i, r := range rows {
		m := ""
		if i < tileRows {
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
		// A total over one or two people is as good as naming them: with
		// the named rows next to it, it gives away what each one watched.
		if others >= minFoldTotal {
			l += ", " + plays(otherPlays, lang)
		}
		if len(lines) > 0 {
			l = i18n.T(lang, "fun.board.and_prefix", l)
		}
		lines = append(lines, l)
	}
	e := core.Embed{Title: i18n.T(lang, "dashboard.tile.top"), Description: i18n.T(lang, "dashboard.nothing_yet")}
	if len(lines) > 0 {
		e.Description = joinLines(lines, maxEmbedDesc)
	}
	return e
}

// renderLeaving is the Leaving soon tile: the tileRows titles clean-up rules
// remove first, each with when it goes, and how many more follow.
func renderLeaving(ls []core.LeavingTitle, lang i18n.Lang) core.Embed {
	ls = append([]core.LeavingTitle(nil), ls...)
	sort.SliceStable(ls, func(i, j int) bool { return ls[i].LeavesAt.Before(ls[j].LeavesAt) })
	more := 0
	if len(ls) > tileRows {
		more = len(ls) - tileRows
		ls = ls[:tileRows]
	}
	lines := make([]string, 0, len(ls)+1)
	for _, l := range ls {
		line := titleLabel(l.Title.Name, l.Title.Year)
		if !l.LeavesAt.IsZero() {
			line += " · " + relTime(l.LeavesAt)
		}
		lines = append(lines, line)
	}
	if more > 0 {
		lines = append(lines, i18n.T(lang, "dashboard.and_more", more))
	}
	e := core.Embed{Title: i18n.T(lang, "dashboard.tile.leaving"), Description: i18n.T(lang, "dashboard.nothing_leaving")}
	if len(lines) > 0 {
		e.Description = joinLines(lines, maxEmbedDesc)
	}
	return e
}

// renderUpcoming is the Coming up tile: the next gridCells releases as a
// numbered list with their dates, and the same order for the poster grid.
// Episodes of one show on the same day (UTC) share a line and a cell, so a
// season dropped at once does not fill the grid.
func renderUpcoming(cs []core.CalendarItem, now time.Time, lang i18n.Lang) (core.Embed, []gridItem) {
	cs = append([]core.CalendarItem(nil), cs...)
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].Date.Before(cs[j].Date) })
	type entry struct {
		c      core.CalendarItem // the first release of the line
		labels []string          // every episode label on the line
	}
	var entries []entry
	same := map[string]int{} // show and day -> index in entries
	for _, c := range cs {
		// Keep things releasing today even if the hour has passed, and a
		// day until it is over everywhere.
		if day := dayOnly(c); (day && !now.Before(c.Date.Add(36*time.Hour))) || (!day && c.Date.Before(now.Add(-12*time.Hour))) {
			continue
		}
		key := ""
		if c.Title.Kind == core.KindShow && c.Title.ID != 0 {
			key = fmt.Sprintf("%d %s", c.Title.ID, c.Date.UTC().Format(time.DateOnly))
			if i, ok := same[key]; ok {
				entries[i].labels = append(entries[i].labels, c.Label)
				continue
			}
		}
		if len(entries) == gridCells {
			continue // full, but a later episode may still join a line
		}
		if key != "" {
			same[key] = len(entries)
		}
		entries = append(entries, entry{c: c, labels: []string{c.Label}})
	}
	lines := make([]string, 0, len(entries))
	grid := make([]gridItem, 0, len(entries))
	for i, e := range entries {
		c := e.c
		l := fmt.Sprintf("%d\\. %s", i+1, titleLabel(c.Title.Name, c.Title.Year))
		if label := episodesLabel(e.labels, lang); label != "" {
			l += " · " + safeName(label)
		}
		if dayOnly(c) {
			l += " · " + dayTime(c.Date)
		} else {
			l += " · " + relTime(c.Date)
		}
		lines = append(lines, l)
		grid = append(grid, gridItem{ID: c.Title.ID, Title: c.Title.Name, Artwork: c.Title.Artwork})
	}
	return core.Embed{Title: i18n.T(lang, "dashboard.tile.upcoming"), Description: body(lines, lang)}, grid
}

// episodesLabel is the label of one line: the release's own label, or for
// several episodes their range ("S02E01–E08") when they run on in one
// season, else how many there are.
func episodesLabel(labels []string, lang i18n.Lang) string {
	if len(labels) == 1 {
		return labels[0]
	}
	nums := make([]int, 0, len(labels))
	season := -1
	for _, l := range labels {
		var s, e int
		// The client writes "S02E05", maybe followed by " · <name>".
		if n, _ := fmt.Sscanf(l, "S%dE%d", &s, &e); n != 2 || (season >= 0 && s != season) {
			return i18n.T(lang, "dashboard.n_episodes", len(labels))
		}
		season = s
		nums = append(nums, e)
	}
	sort.Ints(nums)
	for i := 1; i < len(nums); i++ {
		if nums[i] != nums[i-1]+1 {
			return fmt.Sprintf("%d episodes", len(labels))
		}
	}
	return fmt.Sprintf("S%02dE%02d–E%02d", season, nums[0], nums[len(nums)-1])
}

// dayOnly says a release has a day but no time. HolyArrs sends such a date
// as midnight UTC with "timed": false, which the client passes on as
// TimingDay. A HolyArrs that does not say gets the old guess: movie and album
// dates are days, and episodes keep their time, since an episode at midnight
// UTC may be a real air time (8 pm in New York in summer).
func dayOnly(c core.CalendarItem) bool {
	switch c.Timing {
	case core.TimingDay:
		return true
	case core.TimingExact:
		return false
	}
	if c.Title.Kind == core.KindShow {
		return false
	}
	d := c.Date.UTC()
	return d.Hour() == 0 && d.Minute() == 0 && d.Second() == 0 && d.Nanosecond() == 0
}
