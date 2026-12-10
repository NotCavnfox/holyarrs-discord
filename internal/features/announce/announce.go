// Package announce posts new library titles to the announce channel and
// tells people by DM when a title they asked for is in the library.
package announce

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
	"github.com/NotCavnfox/holyarrs-discord/internal/i18n"
)

const (
	storeDoc        = "announced"
	maxKeys         = 500
	defaultWindow   = 60 * time.Second
	defaultBatchMax = 5
	overviewLen     = 350
	maxPosterBytes  = 8 << 20
	// maxQueue caps the events waiting for the worker. A replay burst of a
	// thousand events fits; beyond the cap the newest are dropped and logged.
	maxQueue = 2000
	// maxTries is how many flushes in a row a post or a title's ready DMs
	// may fail for a reason that may pass (HolyArrs busy, Discord down)
	// before they are given up. Tries are one window apart.
	maxTries = 3
	// maxReadyRetries caps the titles whose ready DMs wait for another try.
	maxReadyRetries = 50
	colorNew        = 0x57F287
)

// announcedDoc is the saved state. Keys holds the ready-DM keys, the newest
// maxKeys. Added holds every title that was posted or was already in the
// library when the set was first filled; it is never trimmed, because a
// title that dropped out would be posted as new again on its next import
// (every episode of a show is an import). Seeded says the library was read
// into Added once: a file without it (a fresh install, or one written before
// Added existed) gets that read on the next start.
type announcedDoc struct {
	Keys   []string       `json:"keys"`
	Added  []core.TitleID `json:"added,omitempty"`
	Seeded bool           `json:"seeded,omitempty"`
}

// Feature is the announcer. The receive goroutine only moves events from the
// bus into the queue; everything else is owned by the Run goroutine (the
// worker), which is the only one that calls HolyArrs and Discord.
type Feature struct {
	d        core.Deps
	window   time.Duration // how long new titles are collected before posting
	batchMax int           // more titles than this in one window become one summary

	loaded     bool
	keys       []string
	seen       map[string]bool
	added      map[core.TitleID]bool // posted, or in the library before the first run
	seeded     bool                  // added holds the library as it was on the first run
	pending    []core.TitleID
	pendingSet map[core.TitleID]bool
	tries      map[core.TitleID]int // failed flushes of a pending title
	readyRetry []readyTry           // titles whose ready DMs failed, oldest first

	// events is subscribed in New so nothing published before Run is lost.
	events <-chan core.Event

	qmu     sync.Mutex
	inbox   []core.Event
	dropped int           // events lost since the queue was last below the cap
	wake    chan struct{} // tells the worker the queue is not empty
}

// New builds the announce feature.
func New(d core.Deps) *Feature {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	f := &Feature{
		d: d, window: defaultWindow, batchMax: defaultBatchMax,
		seen: map[string]bool{}, added: map[core.TitleID]bool{}, pendingSet: map[core.TitleID]bool{},
		tries: map[core.TitleID]int{},
		wake:  make(chan struct{}, 1),
	}
	if d.Cfg.EnableAnnounce && d.Events != nil {
		f.events = d.Events.Subscribe(f.Name())
	}
	return f
}

func (f *Feature) serverLang() i18n.Lang {
	return i18n.Resolve("", f.d.Cfg.Language)
}

func (f *Feature) Name() string { return "announce" }

func (f *Feature) Commands() []core.Command { return nil }

// Run collects events until ctx ends. Events are taken off the bus at once
// and queued; the worker loop below handles them one at a time, so a burst
// never backs up into the bus while HolyArrs is being asked about a title.
func (f *Feature) Run(ctx context.Context) error {
	if f.events == nil {
		<-ctx.Done()
		return nil
	}
	f.load()
	received := make(chan struct{})
	go func() {
		defer close(received)
		f.receive(ctx)
	}()
	defer func() { <-received }()
	// Note the library before the first event is handled, so a title that
	// joins from now on is still new. On failure flush tries again.
	if f.d.Cfg.AnnounceChannel != "" {
		f.seed(ctx)
	}
	f.signal() // events queued before a restart

	var timer *time.Timer
	var flushC <-chan time.Time
	arm := func() {
		if flushC == nil && f.owed() {
			timer = time.NewTimer(f.window)
			flushC = timer.C
		}
	}
	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			if len(f.pending) > 0 {
				// Do not lose what was already collected on shutdown.
				c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				f.flush(c)
				cancel()
			}
			return nil
		case <-f.wake:
			ev, ok := f.pop()
			if !ok {
				continue
			}
			f.handle(ctx, ev)
			arm()
		case <-flushC:
			flushC = nil
			f.flush(ctx)
			f.retryReady(ctx)
			arm() // what failed is tried again one window later
		}
	}
}

// receive moves events from the bus into the queue until ctx ends or the bus
// closes. It never calls HolyArrs or Discord.
func (f *Feature) receive(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-f.events:
			if !ok {
				return
			}
			f.enqueue(ev)
		}
	}
}

// enqueue adds an event the worker cares about. Over maxQueue the event is
// dropped; that is logged once per overflow.
func (f *Feature) enqueue(ev core.Event) {
	if ev.Type != core.EventTitleAdded && ev.Type != core.EventTitleImported && ev.Type != core.EventRequestAvailable {
		return
	}
	f.qmu.Lock()
	if len(f.inbox) >= maxQueue {
		f.dropped++
		first := f.dropped == 1
		f.qmu.Unlock()
		if first {
			f.d.Log.Warn("announce: event queue is full, dropping events", "cap", maxQueue)
		}
		return
	}
	f.inbox = append(f.inbox, ev)
	f.qmu.Unlock()
	f.signal()
}

// pop takes the oldest queued event and wakes the worker again when more wait.
func (f *Feature) pop() (core.Event, bool) {
	f.qmu.Lock()
	if len(f.inbox) == 0 {
		f.qmu.Unlock()
		return core.Event{}, false
	}
	ev := f.inbox[0]
	f.inbox[0] = core.Event{}
	f.inbox = f.inbox[1:]
	more := len(f.inbox) > 0
	if !more {
		f.inbox = nil // let the burst's backing array go
	}
	dropped := f.dropped
	f.dropped = 0
	f.qmu.Unlock()
	if dropped > 0 {
		f.d.Log.Warn("announce: event queue has room again", "dropped", dropped)
	}
	if more {
		f.signal()
	}
	return ev, true
}

func (f *Feature) queued() int {
	f.qmu.Lock()
	defer f.qmu.Unlock()
	return len(f.inbox)
}

func (f *Feature) signal() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// owed reports whether a flush has work: titles to post, or ready DMs to
// try again.
func (f *Feature) owed() bool { return len(f.pending) > 0 || len(f.readyRetry) > 0 }

// mayPass reports whether a failed call is worth trying again: not when the
// thing is gone or the plugin is not allowed to do it.
func mayPass(err error) bool {
	return !errors.Is(err, core.ErrNotFound) && !errors.Is(err, core.ErrForbidden) && !errors.Is(err, core.ErrUnsupported)
}

// handle reacts to one event. It reports whether a title was queued, which
// means a flush is now owed.
func (f *Feature) handle(ctx context.Context, ev core.Event) bool {
	f.load()
	switch ev.Type {
	case core.EventTitleAdded, core.EventTitleImported:
		// Added only says the title joined the library: an approved request
		// is added with no file. The post waits in flush until the title has
		// files, which the import event then brings. Nobody is told
		// "available" here: that is HolyArrs's call (request.available).
		return f.queue(ev.TitleID)
	case core.EventRequestAvailable:
		if f.notifyReady(ctx, ev.TitleID) {
			f.readyLater(ev.TitleID)
		} else {
			f.readyDone(ev.TitleID)
		}
	}
	return false
}

func (f *Feature) load() {
	if f.loaded {
		return
	}
	f.loaded = true
	var doc announcedDoc
	if err := f.d.Store.Load(storeDoc, &doc); err != nil {
		f.d.Log.Warn("announce: load", "err", err)
		return
	}
	for _, k := range doc.Keys {
		// Files from before Added existed kept posted titles here, as
		// "added:<id>" next to the ready keys; they move to the set.
		if rest, ok := strings.CutPrefix(k, "added:"); ok {
			if id, err := strconv.ParseInt(rest, 10, 64); err == nil && id > 0 {
				f.added[core.TitleID(id)] = true
			}
			continue
		}
		f.mark(k)
	}
	for _, id := range doc.Added {
		f.added[id] = true
	}
	f.seeded = doc.Seeded
}

func (f *Feature) save() {
	added := make([]core.TitleID, 0, len(f.added))
	for id := range f.added {
		added = append(added, id)
	}
	slices.Sort(added)
	doc := announcedDoc{Keys: f.keys, Added: added, Seeded: f.seeded}
	if err := f.d.Store.Save(storeDoc, doc); err != nil {
		f.d.Log.Warn("announce: save", "err", err)
	}
}

// mark remembers a key, forgetting the oldest beyond maxKeys.
func (f *Feature) mark(key string) {
	if f.seen[key] {
		return
	}
	f.seen[key] = true
	f.keys = append(f.keys, key)
	if over := len(f.keys) - maxKeys; over > 0 {
		for _, k := range f.keys[:over] {
			delete(f.seen, k)
		}
		f.keys = append([]string(nil), f.keys[over:]...)
	}
}

// seed puts every title that is in the library now into the added set, once
// per install. Without it the next import of a title that was there before
// the bot (a new episode of an ongoing show) would be posted as new. It
// reports whether the set is seeded.
func (f *Feature) seed(ctx context.Context) bool {
	f.load()
	if f.seeded {
		return true
	}
	refs, err := f.d.HA.LibraryTitles(ctx)
	if err != nil {
		f.d.Log.Warn("announce: library list", "err", err)
		return false
	}
	for _, r := range refs {
		f.added[r.ID] = true
	}
	f.seeded = true
	f.save()
	f.d.Log.Info("announce: noted the titles already in the library", "titles", len(refs))
	return true
}

func (f *Feature) queue(id core.TitleID) bool {
	if f.d.Cfg.AnnounceChannel == "" || id == 0 || f.added[id] || f.pendingSet[id] {
		return false
	}
	f.pendingSet[id] = true
	f.pending = append(f.pending, id)
	return true
}

// flush posts everything collected in the window: one embed per title, or
// one summary when there are more than batchMax.
func (f *Feature) flush(ctx context.Context) {
	ids := f.pending
	f.pending = nil
	f.pendingSet = map[core.TitleID]bool{}
	if len(ids) == 0 {
		return
	}
	if !f.seed(ctx) {
		// Without the library's list a new episode of an old show looks
		// like a new title, so nothing is posted.
		f.d.Log.Warn("announce: not posting until the library can be read", "titles", len(ids))
		f.retry(ids)
		return
	}
	// Only a lookup or a post that failed goes in again: a title whose post
	// went out is never retried, so nothing is posted twice.
	var again []core.TitleID
	defer func() { f.retry(again) }()
	titles := make([]core.Title, 0, len(ids))
	for _, id := range ids {
		if f.added[id] {
			delete(f.tries, id) // already in the library when it was first read
			continue
		}
		t, err := f.d.HA.Title(ctx, id)
		if err != nil {
			f.d.Log.Warn("announce: title lookup", "title", int64(id), "err", err)
			f.failed(&again, id, err)
			continue
		}
		if t.ID == 0 {
			t.ID = id
		}
		if t.SizeBytes <= 0 {
			delete(f.tries, id)
			continue // no file yet: posted when one is imported
		}
		titles = append(titles, t)
	}
	if len(titles) == 0 {
		return
	}
	ch := f.d.Cfg.AnnounceChannel
	if len(titles) > f.batchMax {
		if _, err := f.d.DC.Send(ctx, ch, summaryMessage(titles, f.d.Now(), f.serverLang())); err != nil {
			f.d.Log.Warn("announce: post summary", "err", err)
			for _, t := range titles {
				f.failed(&again, t.ID, err)
			}
			return
		}
		for _, t := range titles {
			f.posted(t.ID)
		}
		f.save()
		return
	}
	posted := false
	for _, t := range titles {
		if _, err := f.d.DC.Send(ctx, ch, f.titleMessage(ctx, t)); err != nil {
			f.d.Log.Warn("announce: post title", "title", int64(t.ID), "err", err)
			f.failed(&again, t.ID, err)
			continue
		}
		f.posted(t.ID)
		posted = true
	}
	if posted {
		f.save()
	}
}

func (f *Feature) posted(id core.TitleID) {
	f.added[id] = true
	delete(f.tries, id)
}

// failed adds a title whose lookup or post failed to again when the error
// may pass, and forgets its tries when it does not.
func (f *Feature) failed(again *[]core.TitleID, id core.TitleID, err error) {
	if mayPass(err) {
		*again = append(*again, id)
	} else {
		delete(f.tries, id)
	}
}

// retry puts titles back for the next flush, one window later. A title that
// failed maxTries flushes in a row is given up.
func (f *Feature) retry(ids []core.TitleID) {
	lost := 0
	for _, id := range ids {
		f.tries[id]++
		if f.tries[id] >= maxTries {
			delete(f.tries, id)
			lost++
			continue
		}
		if !f.pendingSet[id] {
			f.pendingSet[id] = true
			f.pending = append(f.pending, id)
		}
	}
	if lost > 0 {
		f.d.Log.Warn("announce: gave up posting titles", "titles", lost, "tries", maxTries)
	}
}

func plainTitle(name string, year int) string {
	s := safeName(name)
	if year > 0 {
		s += fmt.Sprintf(" (%d)", year)
	}
	return s
}

func (f *Feature) titleMessage(ctx context.Context, t core.Title) core.Message {
	lang := f.serverLang()
	e := core.Embed{
		Title:       plainTitle(t.Name, t.Year),
		Description: escapeMD(truncate(strings.Join(strings.Fields(t.Overview), " "), overviewLen)),
		Color:       colorNew,
		Footer:      i18n.T(lang, "announce.footer_new"),
		Time:        t.AddedAt,
	}
	if e.Time.IsZero() {
		e.Time = f.d.Now()
	}
	if t.Year > 0 {
		e.Fields = append(e.Fields, core.Field{Name: i18n.T(lang, "announce.field_year"), Value: fmt.Sprint(t.Year), Inline: true})
	}
	if k := i18n.KindLabel(lang, t.Kind); k != "" {
		e.Fields = append(e.Fields, core.Field{Name: i18n.T(lang, "announce.field_kind"), Value: k, Inline: true})
	}
	m := core.Message{}
	if strings.HasPrefix(t.PosterURL, "https://") {
		e.Thumbnail = t.PosterURL
	} else if data, ct, err := f.d.HA.Poster(ctx, t.ID); err != nil {
		if !errors.Is(err, core.ErrNotFound) {
			f.d.Log.Debug("announce: poster", "title", int64(t.ID), "err", err)
		}
	} else if len(data) > 0 && len(data) <= maxPosterBytes {
		name := "poster.jpg"
		switch {
		case strings.HasPrefix(ct, "image/png"):
			name = "poster.png"
		case strings.HasPrefix(ct, "image/webp"):
			name = "poster.webp"
		}
		m.Files = []core.File{{Name: name, ContentType: ct, Data: data}}
		e.Thumbnail = "attachment://" + name
	}
	m.Embeds = []core.Embed{e}
	return clampMessage(m)
}

func summaryMessage(titles []core.Title, now time.Time, lang i18n.Lang) core.Message {
	lines := make([]string, 0, len(titles))
	for _, t := range titles {
		l := "• " + titleLabel(t.Name, t.Year)
		if k := i18n.KindLabel(lang, t.Kind); k != "" {
			l += " · " + k
		}
		lines = append(lines, l)
	}
	e := core.Embed{
		Title:       i18n.T(lang, "announce.summary_title", len(titles)),
		Description: joinLines(lines, maxEmbedDesc),
		Color:       colorNew,
		Time:        now,
	}
	return clampMessage(core.Message{Embeds: []core.Embed{e}})
}

func readyKey(id core.TitleID, discordID string) string {
	return fmt.Sprintf("ready:%d:%s", id, discordID)
}

// readyTry is a title whose ready DMs failed, and how many tries that was.
type readyTry struct {
	id    core.TitleID
	tries int
}

// readyLater keeps a title whose ready DMs failed for another try on the
// next flush. A title already waiting keeps its count.
func (f *Feature) readyLater(id core.TitleID) {
	for _, r := range f.readyRetry {
		if r.id == id {
			return
		}
	}
	if len(f.readyRetry) >= maxReadyRetries {
		f.d.Log.Warn("announce: too many ready messages waiting, dropping one", "cap", maxReadyRetries)
		return
	}
	f.readyRetry = append(f.readyRetry, readyTry{id: id, tries: 1})
}

// readyDone forgets a waiting title whose ready DMs have all gone out.
func (f *Feature) readyDone(id core.TitleID) {
	f.readyRetry = slices.DeleteFunc(f.readyRetry, func(r readyTry) bool { return r.id == id })
}

// retryReady tries the waiting ready DMs again. A member who was told has a
// ready key and is skipped, so only the failed DMs are sent again.
func (f *Feature) retryReady(ctx context.Context) {
	list := f.readyRetry
	f.readyRetry = nil
	lost := 0
	for _, r := range list {
		if !f.notifyReady(ctx, r.id) {
			continue
		}
		if r.tries++; r.tries >= maxTries {
			lost++
			continue
		}
		f.readyRetry = append(f.readyRetry, r)
	}
	if lost > 0 {
		f.d.Log.Warn("announce: gave up ready messages", "titles", lost, "tries", maxTries)
	}
}

// notifyReady DMs every linked person who asked for a title that is now in
// the library and has alerts on, once per title and member. HolyArrs gives a plugin no list of
// requests, so this works from the title: an event without a title id is
// ignored. It reports whether something failed that may pass (the lookup of
// who asked, or a DM), so the title is worth another try.
func (f *Feature) notifyReady(ctx context.Context, id core.TitleID) (retry bool) {
	if id == 0 {
		return false
	}
	asked, err := f.d.HA.AskedBy(ctx, []core.TitleID{id})
	if err != nil {
		f.d.Log.Warn("announce: asked-by lookup", "title", int64(id), "err", err)
		return mayPass(err)
	}
	type recipient struct {
		discordID string
		locale    string
	}
	var to []recipient
	told := map[string]bool{}
	for _, uid := range asked[id] {
		link, ok := f.d.Links.ByUser(uid)
		// AlertsOff is the member's own choice (/privacy alerts:off).
		if !ok || link.AlertsOff || link.DiscordID == "" || told[link.DiscordID] || f.seen[readyKey(id, link.DiscordID)] {
			continue
		}
		told[link.DiscordID] = true
		to = append(to, recipient{discordID: link.DiscordID, locale: link.Locale})
	}
	if len(to) == 0 {
		return false
	}
	titleText := ""
	t, err := f.d.HA.Title(ctx, id)
	switch {
	case errors.Is(err, core.ErrNotFound):
		return false // not in the library after all: a later event will carry it
	case err != nil:
		f.d.Log.Warn("announce: title lookup", "title", int64(id), "err", err)
	case t.Name != "":
		titleText = titleLabel(t.Name, t.Year)
	}
	changed := false
	for _, rec := range to {
		lang := i18n.Resolve(rec.locale, f.d.Cfg.Language)
		label := titleText
		if label == "" {
			label = i18n.T(lang, "announce.ready_fallback")
		}
		msg := core.Message{Content: truncate(i18n.T(lang, "announce.ready_dm", label), 2000)}
		err := f.d.DC.DM(ctx, rec.discordID, msg)
		if err != nil && !errors.Is(err, core.ErrForbidden) {
			f.d.Log.Warn("announce: dm", "title", int64(id), "err", err)
			retry = retry || mayPass(err)
			continue
		}
		// Sent, or DMs are closed: either way do not try again.
		f.mark(readyKey(id, rec.discordID))
		changed = true
	}
	if changed {
		f.save()
	}
	return retry
}
