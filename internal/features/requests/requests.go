// Package requests owns /status, /search, /request and /privacy, the "Request"
// buttons under search results, and the record of requests made through the
// bot (HolyArrs gives a plugin no list of requests).
package requests

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
	"github.com/NotCavnfox/holyarrs-discord/internal/i18n"
)

const (
	featureName  = "requests"
	actionReq    = "req"
	maxResults   = 5
	maxRecent    = 3 // available requests /status shows when nothing is in progress
	storeDoc     = "myrequests"
	maxStored    = 50 // requests remembered per member
	defaultTTL   = 15 * time.Minute
	defaultCache = 500
	// maxQueue caps the events waiting for the worker. A replay burst of a
	// thousand events fits; beyond the cap the newest are dropped and logged.
	maxQueue  = 2000
	colorInfo = 0x5865F2
)

// myRequest is one request of a member: made through the bot, or made in the
// HolyArrs web app and found once it was approved (see adopt). User is the
// HolyArrs user it was made as: a member who links to another user never sees
// or hears of the old user's requests.
type myRequest struct {
	ID      string             `json:"id"`
	User    core.UserID        `json:"user,omitempty"`
	Name    string             `json:"name"`
	Year    int                `json:"year,omitempty"`
	Kind    core.Kind          `json:"kind,omitempty"`
	TitleID core.TitleID       `json:"title_id,omitempty"`
	Status  core.RequestStatus `json:"status"`
	At      time.Time          `json:"at"`
}

type cacheEntry struct {
	owner   string // Discord id of the member who searched
	result  core.SearchResult
	expires time.Time
}

// Feature is the requests feature.
type Feature struct {
	d        core.Deps
	ttl      time.Duration
	maxCache int
	newKey   func() string

	mu    sync.Mutex
	cache map[string]cacheEntry

	recMu  sync.Mutex
	loaded bool
	mine   map[string][]myRequest // Discord id -> newest first

	// events is subscribed in New so nothing published before Run is lost.
	events <-chan core.Event

	// The receive goroutine only moves events from the bus into inbox; the
	// Run goroutine (the worker) handles them, with the HolyArrs and Discord
	// calls that takes, so a slow HolyArrs never backs up the bus.
	qmu     sync.Mutex
	inbox   []core.Event
	dropped int           // events lost since the queue was last below the cap
	wake    chan struct{} // tells the worker the queue is not empty
}

// New builds the requests feature.
func New(d core.Deps) *Feature {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	f := &Feature{d: d, ttl: defaultTTL, maxCache: defaultCache, newKey: randomKey, cache: map[string]cacheEntry{},
		wake: make(chan struct{}, 1)}
	if d.Events != nil {
		f.events = d.Events.Subscribe(f.Name())
	}
	return f
}

func randomKey() string {
	var b [9]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (f *Feature) Name() string { return featureName }

// Run keeps the stored requests up to date from request events and drops a
// member's requests when their link goes. Events are taken off the bus at
// once and queued; the loop below handles them one at a time, in order.
func (f *Feature) Run(ctx context.Context) error {
	if f.events == nil {
		<-ctx.Done()
		return nil
	}
	received := make(chan struct{})
	go func() {
		defer close(received)
		f.receive(ctx)
	}()
	defer func() { <-received }()
	f.signal() // events queued before a restart
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-f.wake:
			if ev, ok := f.pop(); ok {
				f.handleEvent(ctx, ev)
			}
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

// enqueue adds an event handleEvent acts on. Over maxQueue the event is
// dropped; that is logged once per overflow.
func (f *Feature) enqueue(ev core.Event) {
	switch ev.Type {
	case core.EventLinkRemoved, core.EventRequestApproved, core.EventRequestDeclined, core.EventRequestAvailable:
	default:
		return
	}
	f.qmu.Lock()
	if len(f.inbox) >= maxQueue {
		f.dropped++
		first := f.dropped == 1
		f.qmu.Unlock()
		if first {
			f.d.Log.Warn("requests: event queue is full, dropping events", "cap", maxQueue)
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
		f.d.Log.Warn("requests: event queue has room again", "dropped", dropped)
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

// ---- the members' own requests ----

// loadLocked reads the document once. Callers hold f.recMu.
func (f *Feature) loadLocked() {
	if f.loaded {
		return
	}
	f.loaded = true
	f.mine = map[string][]myRequest{}
	if f.d.Store == nil {
		return
	}
	var doc map[string][]myRequest
	if err := f.d.Store.Load(storeDoc, &doc); err != nil {
		f.d.Log.Warn("requests: load "+storeDoc, "err", err)
		return
	}
	for id, list := range doc {
		if id != "" && len(list) > 0 {
			f.mine[id] = list
		}
	}
}

// saveLocked writes the document. Callers hold f.recMu.
func (f *Feature) saveLocked() {
	if f.d.Store == nil {
		return
	}
	if err := f.d.Store.Save(storeDoc, f.mine); err != nil {
		f.d.Log.Warn("requests: save "+storeDoc, "err", err)
	}
}

// remember records a request the member just made, newest first. Asking
// again for something already recorded updates that entry.
func (f *Feature) remember(discordID string, r myRequest) {
	f.recMu.Lock()
	defer f.recMu.Unlock()
	f.loadLocked()
	list := f.mine[discordID]
	for i, old := range list {
		if (r.ID != "" && old.ID == r.ID) || (r.ID == "" && old.ID == "" && r.TitleID != 0 && old.TitleID == r.TitleID) {
			if r.TitleID == 0 {
				r.TitleID = old.TitleID
			}
			r.At = old.At
			list[i] = r
			f.saveLocked()
			return
		}
	}
	list = append([]myRequest{r}, list...)
	if len(list) > maxStored {
		list = list[:maxStored]
	}
	f.mine[discordID] = list
	f.saveLocked()
}

// requestsOf returns a copy of the stored requests the member made as user,
// newest first.
func (f *Feature) requestsOf(discordID string, user core.UserID) []myRequest {
	f.recMu.Lock()
	defer f.recMu.Unlock()
	f.loadLocked()
	var out []myRequest
	for _, r := range f.mine[discordID] {
		if madeAs(r, user) {
			out = append(out, r)
		}
	}
	return out
}

// madeAs reports whether a stored request belongs to user. One stored before
// the user was recorded counts for whoever the member is linked to.
func madeAs(r myRequest, user core.UserID) bool {
	return r.User == "" || r.User == user
}

// forget drops the stored requests of a member whose link was removed. When
// the member is linked again by the time this runs, the requests made as
// that user stay.
func (f *Feature) forget(discordID string) {
	if discordID == "" {
		return
	}
	link, linked := f.d.Links.ByDiscord(discordID)
	f.recMu.Lock()
	defer f.recMu.Unlock()
	f.loadLocked()
	list := f.mine[discordID]
	var keep []myRequest
	for _, r := range list {
		if linked && r.User != "" && r.User == link.UserID {
			keep = append(keep, r)
		}
	}
	if len(keep) == len(list) {
		return
	}
	if len(keep) == 0 {
		delete(f.mine, discordID)
	} else {
		f.mine[discordID] = keep
	}
	f.saveLocked()
}

// matches reports whether an event is about a stored request: by request id
// when both carry one, else by title id.
func matches(r myRequest, ev core.Event) bool {
	if ev.RequestID != "" && r.ID != "" {
		return r.ID == ev.RequestID
	}
	return ev.TitleID != 0 && r.TitleID == ev.TitleID
}

type statusChange struct {
	discordID string
	req       myRequest
}

// handleEvent updates stored requests from an approved, declined or
// available event and DMs the member on approved and declined, unless they
// turned alerts off. The "ready" DM belongs to the announce feature. A
// removed link drops that member's stored requests.
func (f *Feature) handleEvent(ctx context.Context, ev core.Event) {
	var to core.RequestStatus
	switch ev.Type {
	case core.EventLinkRemoved:
		f.forget(ev.Member)
		return
	case core.EventRequestApproved:
		to = core.RequestApproved
	case core.EventRequestDeclined:
		to = core.RequestDeclined
	case core.EventRequestAvailable:
		to = core.RequestAvailable
	default:
		return
	}
	if ev.RequestID == "" && ev.TitleID == 0 {
		return
	}
	var changed []statusChange
	f.recMu.Lock()
	f.loadLocked()
	dirty := false
	for discordID, list := range f.mine {
		for i, r := range list {
			if !matches(r, ev) {
				continue
			}
			if r.TitleID == 0 && ev.TitleID != 0 {
				list[i].TitleID = ev.TitleID
				dirty = true
			}
			// An event replayed after a restart must not undo a later state.
			if r.Status == to || (to == core.RequestApproved && r.Status == core.RequestAvailable) {
				continue
			}
			list[i].Status = to
			dirty = true
			changed = append(changed, statusChange{discordID, list[i]})
		}
	}
	if dirty {
		f.saveLocked()
	}
	f.recMu.Unlock()

	if to != core.RequestDeclined {
		f.adopt(ctx, ev, to)
	}
	if to == core.RequestAvailable {
		return
	}
	sort.Slice(changed, func(i, j int) bool { return changed[i].discordID < changed[j].discordID })
	for _, c := range changed {
		// Alerts off means no request DM at all; and nobody is told about a
		// request made as a HolyArrs user they are no longer linked to.
		link, ok := f.d.Links.ByDiscord(c.discordID)
		if !ok || link.AlertsOff || !madeAs(c.req, link.UserID) {
			continue
		}
		lang := i18n.Resolve(link.Locale, f.d.Cfg.Language)
		label := i18n.T(lang, "requests.dm.fallback_title")
		if c.req.Name != "" {
			label = titleLabel(c.req.Name, c.req.Year)
		}
		key := "requests.dm.approved"
		if to == core.RequestDeclined {
			key = "requests.dm.declined"
		}
		err := f.d.DC.DM(ctx, c.discordID, text(truncate(i18n.T(lang, key, label), 2000)))
		if err != nil && !errors.Is(err, core.ErrForbidden) {
			f.d.Log.Warn("requests: dm", "request", c.req.ID, "err", err)
		}
	}
}

// adopt records a request that was made in the HolyArrs web app, so /status
// lists it too. HolyArrs gives a plugin no list of requests and no name on a
// request event; but once a request is approved its title is in the library,
// and HolyArrs does say who asked for a library title. Each linked member who
// asked and has no entry for the title gets one. Nobody is sent a DM for it.
func (f *Feature) adopt(ctx context.Context, ev core.Event, to core.RequestStatus) {
	if ev.TitleID == 0 {
		return // approved before the title exists: nobody can be found yet
	}
	asked, err := f.d.HA.AskedBy(ctx, []core.TitleID{ev.TitleID})
	if err != nil {
		f.d.Log.Warn("requests: asked-by lookup", "err", err)
		return
	}
	type asker struct {
		discordID string
		user      core.UserID
	}
	var missing []asker
	f.recMu.Lock()
	f.loadLocked()
	for _, uid := range asked[ev.TitleID] {
		link, ok := f.d.Links.ByUser(uid)
		if !ok || link.DiscordID == "" {
			continue
		}
		known := false
		for _, r := range f.mine[link.DiscordID] {
			if madeAs(r, uid) && (matches(r, ev) || r.TitleID == ev.TitleID) {
				known = true
				break
			}
		}
		if !known {
			missing = append(missing, asker{link.DiscordID, uid})
		}
	}
	f.recMu.Unlock()
	if len(missing) == 0 {
		return
	}
	// Without the title's details the entry still shows, as "a title".
	t, err := f.d.HA.Title(ctx, ev.TitleID)
	if err != nil {
		f.d.Log.Warn("requests: title lookup", "err", err)
	}
	at := ev.At
	if at.IsZero() {
		at = f.d.Now()
	}
	for _, a := range missing {
		f.remember(a.discordID, myRequest{ID: ev.RequestID, User: a.user, Name: t.Name, Year: t.Year, Kind: t.Kind,
			TitleID: ev.TitleID, Status: to, At: at})
	}
	f.d.Log.Info("requests: listed requests made in the web app", "members", len(missing))
}

func (f *Feature) langFor(in *core.Interaction) i18n.Lang {
	loc := ""
	if in != nil {
		loc = in.Locale
	}
	return i18n.Resolve(loc, f.d.Cfg.Language)
}

// Commands returns /status and /privacy always, /search and /request when
// requests are enabled.
func (f *Feature) Commands() []core.Command {
	cmds := []core.Command{
		{
			Name:                     "status",
			NameLocalizations:        i18n.Localizations("cmd.status.name"),
			Description:              i18n.T(i18n.EN, "cmd.status.desc"),
			DescriptionLocalizations: i18n.Localizations("cmd.status.desc"),
			Handle:                   f.handleStatus,
		},
		{
			Name:                     "privacy",
			NameLocalizations:        i18n.Localizations("cmd.privacy.name"),
			Description:              i18n.T(i18n.EN, "cmd.privacy.desc"),
			DescriptionLocalizations: i18n.Localizations("cmd.privacy.desc"),
			Options: []core.Option{
				{
					Name:                     "show_watching",
					NameLocalizations:        i18n.Localizations("cmd.privacy.opt.show_watching.name"),
					Description:              i18n.T(i18n.EN, "cmd.privacy.opt.show_watching.desc"),
					DescriptionLocalizations: i18n.Localizations("cmd.privacy.opt.show_watching.desc"),
					Type:                     core.OptString,
					Choices:                  []string{"on", "off"},
				},
				{
					Name:                     "alerts",
					NameLocalizations:        i18n.Localizations("cmd.privacy.opt.alerts.name"),
					Description:              i18n.T(i18n.EN, "cmd.privacy.opt.alerts.desc"),
					DescriptionLocalizations: i18n.Localizations("cmd.privacy.opt.alerts.desc"),
					Type:                     core.OptString,
					Choices:                  []string{"on", "off"},
				},
			},
			Handle: f.handlePrivacy,
		},
	}
	if !f.d.Cfg.EnableRequests {
		return cmds
	}
	return append(cmds,
		core.Command{
			Name:                     "search",
			NameLocalizations:        i18n.Localizations("cmd.search.name"),
			Description:              i18n.T(i18n.EN, "cmd.search.desc"),
			DescriptionLocalizations: i18n.Localizations("cmd.search.desc"),
			Options: []core.Option{{
				Name:                     "query",
				NameLocalizations:        i18n.Localizations("cmd.search.opt.query.name"),
				Description:              i18n.T(i18n.EN, "cmd.search.opt.query.desc"),
				DescriptionLocalizations: i18n.Localizations("cmd.search.opt.query.desc"),
				Type:                     core.OptString,
				Required:                 true,
			}},
			Handle: func(ctx context.Context, in *core.Interaction) error { return f.handleSearch(ctx, in, "query", false) },
		},
		core.Command{
			Name:                     "request",
			NameLocalizations:        i18n.Localizations("cmd.request.name"),
			Description:              i18n.T(i18n.EN, "cmd.request.desc"),
			DescriptionLocalizations: i18n.Localizations("cmd.request.desc"),
			Options: []core.Option{{
				Name:                     "title",
				NameLocalizations:        i18n.Localizations("cmd.request.opt.title.name"),
				Description:              i18n.T(i18n.EN, "cmd.request.opt.title.desc"),
				DescriptionLocalizations: i18n.Localizations("cmd.request.opt.title.desc"),
				Type:                     core.OptString,
				Required:                 true,
			}},
			Handle: func(ctx context.Context, in *core.Interaction) error { return f.handleSearch(ctx, in, "title", true) },
		},
	)
}

func text(s string) core.Message { return core.Message{Content: s} }

// errText turns an error from HolyArrs into something to show a member. Over
// the weekly limit it says when they can ask again, when HolyArrs said.
func (f *Feature) errText(err error, lang i18n.Lang) string {
	switch {
	case errors.Is(err, core.ErrAlreadyAvailable):
		return i18n.T(lang, "requests.in_library")
	case errors.Is(err, core.ErrLimit):
		if wait := core.RetryAfter(err); wait > 0 {
			return i18n.T(lang, "requests.limit_wait", fmt.Sprintf("<t:%d:R>", f.d.Now().Add(wait).Unix()))
		}
		return i18n.T(lang, "requests.limit")
	case errors.Is(err, core.ErrNotLinked):
		return i18n.T(lang, "requests.not_linked")
	case errors.Is(err, core.ErrForbidden):
		return i18n.T(lang, "requests.forbidden")
	case errors.Is(err, core.ErrRateLimited):
		return i18n.T(lang, "requests.busy")
	}
	return i18n.T(lang, "requests.trouble")
}

// ---- /privacy ----

// onOff reads an optional on/off option. set is false when the member left
// it out. Discord only offers "on" and "off"; true and false are read too.
func onOff(in *core.Interaction, name string) (on, set bool, err error) {
	raw, ok := in.Options[name]
	if !ok || raw == "" {
		return false, false, nil
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "true":
		return true, true, nil
	case "off", "false":
		return false, true, nil
	}
	return false, false, fmt.Errorf("%s: %q is not on or off", name, raw)
}

// privacyText is the member's current choices, one per line.
func privacyText(l core.Link, lang i18n.Lang) string {
	s := i18n.T(lang, "requests.privacy_watching_off")
	if l.ShowWatching {
		s = i18n.T(lang, "requests.privacy_watching_on")
	}
	if l.AlertsOff {
		return s + "\n" + i18n.T(lang, "requests.privacy_alerts_off")
	}
	return s + "\n" + i18n.T(lang, "requests.privacy_alerts_on")
}

func (f *Feature) handlePrivacy(ctx context.Context, in *core.Interaction) error {
	lang := f.langFor(in)
	link, ok := f.d.Links.ByDiscord(in.UserID)
	if !ok {
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.not_linked")), true)
	}
	show, setShow, err := onOff(in, "show_watching")
	if err != nil {
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.privacy_bad_show")), true)
	}
	alerts, setAlerts, err := onOff(in, "alerts")
	if err != nil {
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.privacy_bad_alerts")), true)
	}
	if !setShow && !setAlerts {
		return f.d.DC.Respond(ctx, in, text(privacyText(link, lang)+
			"\n"+i18n.T(lang, "requests.privacy_hint")), true)
	}
	if setShow {
		link.ShowWatching = show
	}
	if setAlerts {
		link.AlertsOff = !alerts
	}
	if in.Locale != "" {
		link.Locale = in.Locale
	}
	if err := f.d.Links.Put(link); err != nil {
		f.d.Log.Error("requests: save privacy", "err", err)
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.privacy_save_err")), true)
	}
	return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.privacy_done", privacyText(link, lang))), true)
}

// ---- /status ----

// stateWords says a request's state in plain words.
func stateWords(s core.RequestStatus, lang i18n.Lang) string {
	switch s {
	case core.RequestPending:
		return i18n.T(lang, "requests.state.pending")
	case core.RequestApproved:
		return i18n.T(lang, "requests.state.approved")
	case core.RequestAvailable:
		return i18n.T(lang, "requests.state.available")
	case core.RequestDeclined:
		return i18n.T(lang, "requests.state.declined")
	}
	return i18n.T(lang, "requests.state.other")
}

// inProgress reports whether a request is still open: anything that is not
// available and not declined.
func inProgress(s core.RequestStatus) bool {
	return s != core.RequestAvailable && s != core.RequestDeclined
}

func (f *Feature) handleStatus(ctx context.Context, in *core.Interaction) error {
	lang := f.langFor(in)
	link, ok := f.d.Links.ByDiscord(in.UserID)
	if !ok {
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.not_linked")), true)
	}
	e := statusEmbed(link, f.requestsOf(in.UserID, link.UserID), f.d.Cfg.EnableRequests, lang)
	return f.d.DC.Respond(ctx, in, clampMessage(core.Message{Embeds: []core.Embed{e}}), true)
}

// statusEmbed lists the member's requests that are not finished, newest
// first. With none it lists their last maxRecent available requests instead.
// canRequest is whether /request exists on this server.
func statusEmbed(link core.Link, mine []myRequest, canRequest bool, lang i18n.Lang) core.Embed {
	e := core.Embed{Title: i18n.T(lang, "requests.status.title"), Color: colorInfo, Footer: i18n.T(lang, "requests.not_listed")}
	if link.UserName != "" {
		e.Title = truncate(i18n.T(lang, "requests.status.title_user", escapeMD(link.UserName)), maxEmbedTitle)
	}
	line := func(r myRequest) string {
		l := i18n.T(lang, "requests.status.unnamed")
		if r.Name != "" {
			l = titleLabel(r.Name, r.Year)
		}
		return l + " · " + stateWords(r.Status, lang)
	}
	var open, done []string
	for _, r := range mine {
		switch {
		case inProgress(r.Status):
			open = append(open, line(r))
		case r.Status == core.RequestAvailable && len(done) < maxRecent:
			done = append(done, line(r))
		}
	}
	switch {
	case len(open) > 0:
		e.Description = joinLines(open, maxEmbedDesc)
	case len(done) > 0:
		e.Description = joinLines(append([]string{i18n.T(lang, "requests.status.none_recent")}, done...), maxEmbedDesc)
	case canRequest:
		e.Description = i18n.T(lang, "requests.status.none_use_request")
	default:
		e.Description = i18n.T(lang, "requests.status.none")
	}
	return e
}

// ---- /search and /request ----

func (f *Feature) handleSearch(ctx context.Context, in *core.Interaction, opt string, confirmSingle bool) error {
	lang := f.langFor(in)
	if !f.d.Cfg.EnableRequests {
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.disabled")), true)
	}
	query := strings.TrimSpace(in.Options[opt])
	if query == "" {
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.search.empty_query")), true)
	}
	if _, ok := f.d.Links.ByDiscord(in.UserID); !ok {
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.not_linked")), true)
	}
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		return err
	}
	results, err := f.d.HA.Search(ctx, query)
	if err != nil {
		f.d.Log.Warn("requests: search", "err", err)
		return f.d.DC.FollowUp(ctx, in, text(f.errText(err, lang)), true)
	}
	if len(results) == 0 {
		return f.d.DC.FollowUp(ctx, in, text(i18n.T(lang, "requests.search.no_results", truncate(escapeMD(query), 200))), true)
	}
	if len(results) > maxResults {
		results = results[:maxResults]
	}
	return f.d.DC.FollowUp(ctx, in, f.resultsMessage(in.UserID, query, results, confirmSingle, lang), true)
}

func (f *Feature) resultsMessage(owner, query string, results []core.SearchResult, confirmSingle bool, lang i18n.Lang) core.Message {
	if confirmSingle && len(results) == 1 && !results[0].InLibrary {
		r := results[0]
		e := core.Embed{
			Title:       truncate(i18n.T(lang, "requests.search.confirm_title", plainResult(r)), maxEmbedTitle),
			Description: escapeMD(truncate(strings.Join(strings.Fields(r.Overview), " "), 300)),
			Color:       colorInfo,
		}
		if strings.HasPrefix(r.PosterURL, "https://") {
			e.Thumbnail = r.PosterURL
		}
		return clampMessage(core.Message{
			Embeds: []core.Embed{e},
			Rows: [][]core.Button{{{
				Label: i18n.T(lang, "requests.search.confirm_btn"), Style: core.ButtonSuccess,
				CustomID: f.customID(f.put(owner, r)),
			}}},
		})
	}
	var lines []string
	var row []core.Button
	for i, r := range results {
		l := fmt.Sprintf("**%d.** %s", i+1, titleLabel(r.Name, r.Year))
		if k := i18n.KindLabel(lang, r.Kind); k != "" {
			l += " · " + k
		}
		if r.InLibrary {
			l += i18n.T(lang, "requests.search.already_in_lib")
		} else {
			row = append(row, core.Button{
				Label:    truncate(i18n.T(lang, "requests.search.req_btn", i+1, strings.Join(strings.Fields(r.Name), " ")), 80),
				Style:    core.ButtonPrimary,
				CustomID: f.customID(f.put(owner, r)),
			})
		}
		if ov := strings.Join(strings.Fields(r.Overview), " "); ov != "" {
			l += "\n" + escapeMD(truncate(ov, 140))
		}
		lines = append(lines, l)
	}
	m := core.Message{Embeds: []core.Embed{{
		Title:       truncate(i18n.T(lang, "requests.search.results_title", escapeMD(truncate(query, 100))), maxEmbedTitle),
		Description: joinLines(lines, maxEmbedDesc),
		Color:       colorInfo,
		Footer:      i18n.T(lang, "requests.search.footer"),
	}}}
	if len(row) > 0 {
		m.Rows = [][]core.Button{row}
	} else {
		m.Embeds[0].Footer = ""
	}
	return clampMessage(m)
}

func plainResult(r core.SearchResult) string {
	s := safeName(r.Name)
	if r.Year > 0 {
		s += fmt.Sprintf(" (%d)", r.Year)
	}
	return s
}

func (f *Feature) customID(key string) string {
	return featureName + ":" + actionReq + ":" + key
}

// ---- result cache ----

// put stores a result for owner and returns its key.
func (f *Feature) put(owner string, r core.SearchResult) string {
	now := f.d.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, e := range f.cache {
		if !e.expires.After(now) {
			delete(f.cache, k)
		}
	}
	for len(f.cache) >= f.maxCache && len(f.cache) > 0 {
		oldest, first := "", true
		var at time.Time
		for k, e := range f.cache {
			if first || e.expires.Before(at) {
				oldest, at, first = k, e.expires, false
			}
		}
		delete(f.cache, oldest)
	}
	key := f.newKey()
	f.cache[key] = cacheEntry{owner: owner, result: r, expires: now.Add(f.ttl)}
	return key
}

type takeResult int

const (
	takeOK takeResult = iota
	takeExpired
	takeNotOwner
)

// take removes and returns the entry when it is live and belongs to caller.
// Removing it makes a double press harmless.
func (f *Feature) take(key, caller string) (cacheEntry, takeResult) {
	now := f.d.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.cache[key]
	if !ok {
		return cacheEntry{}, takeExpired
	}
	if !e.expires.After(now) {
		delete(f.cache, key)
		return cacheEntry{}, takeExpired
	}
	if e.owner != caller {
		return cacheEntry{}, takeNotOwner
	}
	delete(f.cache, key)
	return e, takeOK
}

// restore puts an entry back after a failure the member can retry.
func (f *Feature) restore(key string, e cacheEntry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.cache) < f.maxCache {
		f.cache[key] = e
	}
}

// ---- buttons ----

// HandleComponent handles a press on a "Request" button.
func (f *Feature) HandleComponent(ctx context.Context, in *core.Interaction) error {
	lang := f.langFor(in)
	parts := strings.SplitN(in.CustomID, ":", 3)
	if len(parts) != 3 || parts[0] != featureName || parts[1] != actionReq || parts[2] == "" {
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.btn.invalid")), true)
	}
	if !f.d.Cfg.EnableRequests {
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.disabled")), true)
	}
	key := parts[2]
	entry, res := f.take(key, in.UserID)
	switch res {
	case takeExpired:
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.expired")), true)
	case takeNotOwner:
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.not_yours")), true)
	}
	link, ok := f.d.Links.ByDiscord(in.UserID)
	if !ok {
		f.restore(key, entry)
		return f.d.DC.Respond(ctx, in, text(i18n.T(lang, "requests.not_linked")), true)
	}
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		f.restore(key, entry)
		return err
	}
	req, err := f.d.HA.CreateRequest(ctx, link.UserID, entry.result)
	if err != nil {
		if errors.Is(err, core.ErrAlreadyAvailable) {
			// Nothing to retry and nothing to record: it is there to watch.
			return f.d.DC.FollowUp(ctx, in, text(i18n.T(lang, "requests.in_library")), true)
		}
		if !errors.Is(err, core.ErrLimit) && !errors.Is(err, core.ErrNotLinked) {
			f.d.Log.Warn("requests: create request", "err", err)
		}
		f.restore(key, entry)
		return f.d.DC.FollowUp(ctx, in, text(f.errText(err, lang)), true)
	}
	rec := myRequest{
		User: link.UserID,
		ID:   req.ID, Name: req.Title.Name, Year: req.Title.Year, Kind: req.Title.Kind,
		TitleID: req.Title.ID, Status: req.Status, At: req.CreatedAt,
	}
	if rec.Name == "" {
		rec.Name, rec.Year = entry.result.Name, entry.result.Year
	}
	if rec.Kind == "" {
		rec.Kind = entry.result.Kind
	}
	if rec.Status == "" {
		rec.Status = core.RequestPending
	}
	if rec.At.IsZero() {
		rec.At = f.d.Now()
	}
	f.remember(in.UserID, rec)
	label := titleLabel(entry.result.Name, entry.result.Year)
	var msg string
	switch req.Status {
	case core.RequestAvailable:
		msg = i18n.T(lang, "requests.outcome.available", label)
	case core.RequestApproved:
		msg = i18n.T(lang, "requests.outcome.approved", label)
	case core.RequestDeclined:
		msg = i18n.T(lang, "requests.outcome.declined", label)
	default:
		msg = i18n.T(lang, "requests.outcome.pending", label)
	}
	return f.d.DC.FollowUp(ctx, in, text(msg), true)
}

var _ core.ComponentFeature = (*Feature)(nil)
