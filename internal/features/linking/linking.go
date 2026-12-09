// Package linking ties Discord members to HolyArrs users: /link, /unlink,
// /whoami, /link-admin, the reconcile loop that follows the links HolyArrs
// holds, the Linked role, the plugin page and the Home widget.
package linking

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
	"github.com/NotCavnfox/holyarrs-discord/internal/i18n"
)

const (
	pendingDoc      = "pending"
	defaultCodeLife = 10 * time.Minute
	// listMax keeps /link-admin list inside one Discord message (2000 characters).
	listMax = 1800
)

// pendingEntry is a member who was shown a link code and has not been seen
// linked yet. The code itself is never kept. An entry decides nothing about
// who gets linked: it only makes the reconcile loop look more often.
type pendingEntry struct {
	DiscordID string    `json:"discord_id"`
	Expires   time.Time `json:"expires"`
}

type pendingFile struct {
	Pending []pendingEntry `json:"pending"`
}

// support is what is known about the HolyArrs link routes.
type support int

const (
	supportUnknown support = iota
	supportYes
	supportNo
)

// Feature implements core.ComponentFeature.
type Feature struct {
	d core.Deps

	// FastEvery is how often the links in HolyArrs are read while a code is
	// waiting to be typed; SlowEvery is how often otherwise. PageRetry is the
	// first backoff after the page server stops. Set them before Run.
	FastEvery time.Duration
	SlowEvery time.Duration
	PageRetry time.Duration
	// WidgetRetry is the first wait after a failed Home widget publish; it
	// doubles up to widgetMaxRetry.
	WidgetRetry time.Duration

	page []byte

	// Home widget state, used by Run's goroutine only.
	widgetSent  int // link count on the published card; -1 = not published
	widgetWait  time.Duration
	widgetAfter time.Time

	warned bool          // the "HolyArrs is too old" warning was logged; Run's goroutine only
	wake   chan struct{} // a command changed something the loop should look at

	// opMu makes a reconcile pass and an unlink take turns, so a pass never
	// acts on a list that was read before the unlink.
	opMu sync.Mutex

	mu            sync.Mutex
	loaded        bool
	pending       map[string]time.Time // Discord id -> when the code expires
	pendingLocale map[string]string    // Discord id -> last seen Discord locale
	support       support
}

// New builds the linking feature.
func New(d core.Deps) *Feature {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Feature{
		d:             d,
		FastEvery:     5 * time.Second,
		SlowEvery:     5 * time.Minute,
		PageRetry:     time.Second,
		WidgetRetry:   5 * time.Second,
		widgetSent:    -1,
		page:          renderPage(d.Cfg.InviteURL, i18n.Resolve("", d.Cfg.Language)),
		wake:          make(chan struct{}, 1),
		pending:       map[string]time.Time{},
		pendingLocale: map[string]string{},
	}
}

func (f *Feature) Name() string { return "linking" }

func (f *Feature) langFor(in *core.Interaction) i18n.Lang {
	loc := ""
	if in != nil {
		loc = in.Locale
	}
	return i18n.Resolve(loc, f.d.Cfg.Language)
}

func (f *Feature) Commands() []core.Command {
	return []core.Command{
		{
			Name:                     "link",
			NameLocalizations:        i18n.Localizations("cmd.link.name"),
			Description:              i18n.T(i18n.EN, "cmd.link.desc"),
			DescriptionLocalizations: i18n.Localizations("cmd.link.desc"),
			Handle:                   f.handleLink,
		},
		{
			Name:                     "unlink",
			NameLocalizations:        i18n.Localizations("cmd.unlink.name"),
			Description:              i18n.T(i18n.EN, "cmd.unlink.desc"),
			DescriptionLocalizations: i18n.Localizations("cmd.unlink.desc"),
			Handle:                   f.handleUnlink,
		},
		{
			Name:                     "whoami",
			NameLocalizations:        i18n.Localizations("cmd.whoami.name"),
			Description:              i18n.T(i18n.EN, "cmd.whoami.desc"),
			DescriptionLocalizations: i18n.Localizations("cmd.whoami.desc"),
			Handle:                   f.handleWhoami,
		},
		{
			Name:                     "link-admin",
			NameLocalizations:        i18n.Localizations("cmd.link_admin.name"),
			Description:              i18n.T(i18n.EN, "cmd.link_admin.desc"),
			DescriptionLocalizations: i18n.Localizations("cmd.link_admin.desc"),
			AdminOnly:                true,
			Sub: []core.Command{
				{
					Name:                     "list",
					NameLocalizations:        i18n.Localizations("cmd.link_admin.list.name"),
					Description:              i18n.T(i18n.EN, "cmd.link_admin.list.desc"),
					DescriptionLocalizations: i18n.Localizations("cmd.link_admin.list.desc"),
					AdminOnly:                true,
					Handle:                   f.handleAdminList,
				},
				{
					Name:                     "remove",
					NameLocalizations:        i18n.Localizations("cmd.link_admin.remove.name"),
					Description:              i18n.T(i18n.EN, "cmd.link_admin.remove.desc"),
					DescriptionLocalizations: i18n.Localizations("cmd.link_admin.remove.desc"),
					AdminOnly:                true,
					Options: []core.Option{{
						Name:                     "member",
						NameLocalizations:        i18n.Localizations("cmd.link_admin.remove.opt.member.name"),
						Description:              i18n.T(i18n.EN, "cmd.link_admin.remove.opt.member.desc"),
						DescriptionLocalizations: i18n.Localizations("cmd.link_admin.remove.opt.member.desc"),
						Type:                     core.OptUser,
						Required:                 true,
					}},
					Handle: f.handleAdminRemove,
				},
			},
		},
	}
}

// HandleComponent: this feature owns no buttons yet.
func (f *Feature) HandleComponent(_ context.Context, in *core.Interaction) error {
	id := ""
	if in != nil {
		id = in.CustomID
	}
	return fmt.Errorf("linking: unknown component %q", id)
}

// Run serves the plugin page, keeps the Home widget current and follows the
// links HolyArrs holds until ctx ends: one pass at start, then every
// FastEvery while a code is waiting and every SlowEvery otherwise.
func (f *Feature) Run(ctx context.Context) error {
	if err := f.load(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		f.servePages(ctx)
	}()
	defer wg.Wait()

	f.widgetSent = -1 // HolyArrs forgot the card when the plugin last stopped
	f.warned = false
	next := time.Now()
	for {
		if now := time.Now(); !now.Before(next) {
			f.reconcile(ctx)
			next = time.Now().Add(f.cadence())
		} else if soon := now.Add(f.cadence()); soon.Before(next) {
			next = soon // a code was just issued: do not sit out the slow wait
		}
		f.syncWidget(ctx)

		wait := time.Until(next)
		if !f.widgetAfter.IsZero() {
			wait = min(wait, time.Until(f.widgetAfter))
		}
		t := time.NewTimer(max(wait, time.Millisecond))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-f.wake:
			t.Stop()
		case <-t.C:
		}
	}
}

// cadence is the wait before the next pass.
func (f *Feature) cadence() time.Duration {
	now := f.d.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.support == supportNo {
		return f.SlowEvery
	}
	for _, exp := range f.pending {
		if now.Before(exp) {
			return f.FastEvery
		}
	}
	return f.SlowEvery
}

// poke makes Run look again now instead of after its wait.
func (f *Feature) poke() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *Feature) servePages(ctx context.Context) {
	const maxBackoff = time.Minute
	backoff := f.PageRetry
	for ctx.Err() == nil {
		err := f.d.HA.ServePages(ctx, f.Pages(), f.ServePage)
		if ctx.Err() != nil {
			return
		}
		f.d.Log.Warn("linking: page server stopped, retrying", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

// ---- pending book ----

// load reads pending.json once. Entries made before it ran are kept.
func (f *Feature) load() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.loaded {
		return nil
	}
	var doc pendingFile
	if err := f.d.Store.Load(pendingDoc, &doc); err != nil {
		return fmt.Errorf("linking: load pending: %w", err)
	}
	for _, e := range doc.Pending {
		if e.DiscordID == "" {
			continue
		}
		if _, ok := f.pending[e.DiscordID]; !ok {
			f.pending[e.DiscordID] = e.Expires
		}
	}
	f.loaded = true
	return nil
}

// saveLocked writes the pending book; a failure is logged and the change
// stands in memory. Losing the file only costs the fast cadence after a
// restart. Callers hold f.mu.
func (f *Feature) saveLocked() {
	doc := pendingFile{Pending: make([]pendingEntry, 0, len(f.pending))}
	for id, exp := range f.pending {
		doc.Pending = append(doc.Pending, pendingEntry{DiscordID: id, Expires: exp})
	}
	sort.Slice(doc.Pending, func(i, j int) bool { return doc.Pending[i].DiscordID < doc.Pending[j].DiscordID })
	if err := f.d.Store.Save(pendingDoc, doc); err != nil {
		f.d.Log.Error("linking: pending book not saved", "err", err)
	}
}

func (f *Feature) setPending(discordID string, expires time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending[discordID] = expires
	f.saveLocked()
}

// dropPending forgets a member's waiting code and reports whether one was
// still waiting.
func (f *Feature) dropPending(discordID string) bool {
	now := f.d.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	exp, ok := f.pending[discordID]
	if !ok {
		return false
	}
	delete(f.pending, discordID)
	delete(f.pendingLocale, discordID)
	f.saveLocked()
	return now.Before(exp)
}

func (f *Feature) dropExpired() {
	now := f.d.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	changed := false
	for id, exp := range f.pending {
		if !now.Before(exp) {
			delete(f.pending, id)
			delete(f.pendingLocale, id)
			changed = true
		}
	}
	if changed {
		f.saveLocked()
	}
}

func (f *Feature) pendingFor(discordID string) (time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	exp, ok := f.pending[discordID]
	return exp, ok
}

func (f *Feature) setSupport(s support) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.support = s
}

// ---- reconcile ----

// reconcile reads the links HolyArrs holds and makes the bot match them.
// Nothing is changed unless the list was read: an error, or a HolyArrs
// without the route, never removes a link.
func (f *Feature) reconcile(ctx context.Context) {
	f.opMu.Lock()
	defer f.opMu.Unlock()
	f.dropExpired()
	remote, err := f.d.HA.Links(ctx)
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return
	case errors.Is(err, core.ErrUnsupported):
		f.setSupport(supportNo)
		if !f.warned {
			f.warned = true
			f.d.Log.Warn("linking: this HolyArrs cannot list links, so /link and /unlink are off until it is updated", "err", err)
		}
		return
	default:
		f.d.Log.Warn("linking: links not read from HolyArrs, nothing changed", "err", err)
		return
	}
	f.setSupport(supportYes)
	f.warned = false
	f.apply(ctx, remote)
}

// apply makes the link book match remote, the full list from HolyArrs.
func (f *Feature) apply(ctx context.Context, remote []core.RemoteLink) {
	// Group by Discord id. HolyArrs keeps one link per user, so two users can
	// hold the same Discord id; the bot keeps one user per Discord id.
	groups := map[string][]core.RemoteLink{}
	for _, r := range remote {
		if snowflake(r.External) {
			groups[r.External] = append(groups[r.External], r)
		}
	}
	ids := make([]string, 0, len(groups))
	for id := range groups {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	winners := make(map[string]core.RemoteLink, len(groups))
	for _, id := range ids {
		g := groups[id]
		win := 0
		local, linked := f.d.Links.ByDiscord(id)
		kept := false
		for i, r := range g {
			if linked && r.UserID == local.UserID {
				win, kept = i, true
				break
			}
		}
		if !kept {
			for i := range g {
				if older(g[i], g[win]) {
					win = i
				}
			}
		}
		winners[id] = g[win]
		for i, r := range g {
			if i == win || ctx.Err() != nil {
				continue
			}
			if err := f.d.HA.RemoveLink(ctx, r.UserID); err != nil {
				f.d.Log.Warn("linking: duplicate link not removed in HolyArrs", "err", err)
				continue
			}
			f.d.Log.Info("linking: removed a second HolyArrs user linked to one Discord member", "linked", len(f.d.Links.All()))
		}
	}

	// Local links HolyArrs no longer holds.
	for _, l := range f.d.Links.All() {
		if w, ok := winners[l.DiscordID]; ok && w.UserID == l.UserID {
			continue
		}
		if err := f.d.Links.Remove(l.DiscordID); err != nil {
			f.d.Log.Error("linking: remove stale link", "err", err)
			continue
		}
		f.removeRole(ctx, l.DiscordID)
		f.d.Log.Info("linking: link removed, gone in HolyArrs", "linked", len(f.d.Links.All()))
	}

	// Links HolyArrs holds that the bot does not know yet. The external id can
	// only have come from a code this plugin asked for, for that Discord id.
	var names map[core.UserID]string
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if _, linked := f.d.Links.ByDiscord(id); linked {
			continue
		}
		w := winners[id]
		if names == nil {
			users, err := f.d.HA.Users(ctx)
			if err != nil {
				f.d.Log.Warn("linking: names not read from HolyArrs, new links wait for the next pass", "err", err)
				return
			}
			names = make(map[core.UserID]string, len(users))
			for _, u := range users {
				names[u.ID] = u.Name
			}
		}
		f.adopt(ctx, id, w, names[w.UserID])
	}
}

// adopt stores a link HolyArrs holds and tells the member.
func (f *Feature) adopt(ctx context.Context, discordID string, r core.RemoteLink, name string) {
	if strings.TrimSpace(name) == "" {
		name = string(r.UserID)
	}
	f.mu.Lock()
	loc := f.pendingLocale[discordID]
	delete(f.pendingLocale, discordID)
	f.mu.Unlock()
	l := core.Link{
		DiscordID:    discordID,
		UserID:       r.UserID,
		UserName:     name,
		ShowWatching: false,
		Locale:       loc,
		LinkedAt:     f.d.Now(),
	}
	if err := f.d.Links.Put(l); err != nil {
		f.d.Log.Error("linking: save link", "err", err)
		return
	}
	f.dropPending(discordID)
	if role := f.d.Cfg.LinkedRoleID; role != "" {
		if err := f.d.DC.AddRole(ctx, discordID, role); err != nil {
			f.d.Log.Warn("linking: add role", "err", err)
		}
	}
	f.d.Log.Info("linking: linked", "linked", len(f.d.Links.All()))
	lang := i18n.Resolve(loc, f.d.Cfg.Language)
	f.dm(ctx, discordID, i18n.T(lang, "linking.dm_welcome", escapeMarkdown(name)))
}

// older reports whether a should be kept over b: the earlier link, and the
// lower user id when the times are the same.
func older(a, b core.RemoteLink) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	x, errX := strconv.ParseInt(string(a.UserID), 10, 64)
	y, errY := strconv.ParseInt(string(b.UserID), 10, 64)
	if errX != nil || errY != nil {
		return a.UserID < b.UserID
	}
	return x < y
}

// snowflake reports whether s could be a Discord id: 15 to 21 digits.
func snowflake(s string) bool {
	if len(s) < 15 || len(s) > 21 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (f *Feature) removeRole(ctx context.Context, discordID string) {
	role := f.d.Cfg.LinkedRoleID
	if role == "" {
		return
	}
	if err := f.d.DC.RemoveRole(ctx, discordID, role); err != nil {
		f.d.Log.Warn("linking: remove role", "err", err)
	}
}

func (f *Feature) dm(ctx context.Context, discordID, text string) {
	err := f.d.DC.DM(ctx, discordID, core.Message{Content: text})
	if err != nil && !errors.Is(err, core.ErrForbidden) {
		f.d.Log.Warn("linking: dm", "err", err)
	}
}

// ---- commands ----

func (f *Feature) handleLink(ctx context.Context, in *core.Interaction) error {
	// HolyArrs calls can take longer than Discord's 3 seconds.
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		return err
	}
	lang := f.langFor(in)
	msg, err := f.link(ctx, in, lang)
	if err != nil {
		f.d.Log.Error("linking: /link", "err", err)
		msg = core.Message{Content: i18n.T(lang, "linking.error_retry")}
	}
	return f.d.DC.FollowUp(ctx, in, msg, true)
}

func (f *Feature) link(ctx context.Context, in *core.Interaction, lang i18n.Lang) (core.Message, error) {
	say := func(text string) (core.Message, error) { return core.Message{Content: text}, nil }
	if err := f.load(); err != nil {
		return core.Message{}, err
	}
	if l, ok := f.d.Links.ByDiscord(in.UserID); ok {
		return say(i18n.T(lang, "linking.already_linked", escapeMarkdown(l.UserName)))
	}
	if !snowflake(in.UserID) {
		return core.Message{}, errors.New("linking: the caller has no usable Discord user id")
	}
	if text := f.checkSupport(ctx, lang); text != "" {
		return say(text)
	}
	lc, err := f.newCode(ctx, in.UserID)
	if err != nil {
		if errors.Is(err, core.ErrRateLimited) || errors.Is(err, core.ErrForbidden) {
			return say(haDown(err, lang))
		}
		return core.Message{}, err
	}
	f.setPending(in.UserID, lc.Expires)
	f.mu.Lock()
	if in.Locale != "" {
		f.pendingLocale[in.UserID] = in.Locale
	} else {
		delete(f.pendingLocale, in.UserID)
	}
	f.mu.Unlock()
	f.poke()
	head := i18n.T(lang, "linking.code_head", lc.Code) + "\n" +
		i18n.T(lang, "linking.code_expires", relTime(lc.Expires)) + "\n\n"
	tail := i18n.T(lang, "linking.code_tail")
	where := i18n.T(lang, "linking.where_to_enter")
	open := linkURL(f.d.Cfg.HolyArrsURL, lc.Path)
	if open == "" {
		return say(head + i18n.T(lang, "linking.code_steps_manual", where) + "\n\n" + tail)
	}
	btnLabel := i18n.T(lang, "linking.button_open")
	return core.Message{
		Content: head + i18n.T(lang, "linking.code_steps_button", btnLabel, where) + "\n\n" + tail,
		Rows:    [][]core.Button{{{Label: btnLabel, URL: open, Style: core.ButtonLink}}},
	}, nil
}

// maxButtonURL is the longest address Discord takes on a link button.
const maxButtonURL = 512

// linkURL is the address of the /link button: the HolyArrs address the owner
// set (scheme and host) followed by the path HolyArrs gave with the code. It
// is "" when either is missing, so /link falls back to the code alone.
func linkURL(site, path string) string {
	if site == "" || path == "" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return ""
	}
	u := site + path
	if len(u) > maxButtonURL {
		return ""
	}
	return u
}

// checkSupport returns the reply to give when a link could not be seen
// afterwards: HolyArrs has no route to list links, or it cannot be asked.
// It is "" when linking can go ahead.
func (f *Feature) checkSupport(ctx context.Context, lang i18n.Lang) string {
	f.mu.Lock()
	s := f.support
	f.mu.Unlock()
	if s == supportYes {
		return ""
	}
	// Not known yet, or too old at the last look (it may have been updated).
	if _, err := f.d.HA.Links(ctx); err != nil {
		if errors.Is(err, core.ErrUnsupported) {
			f.setSupport(supportNo)
			return i18n.T(lang, "linking.unsupported")
		}
		return haDown(err, lang)
	}
	f.setSupport(supportYes)
	return ""
}

// newCode asks HolyArrs for a code and tidies the answer.
func (f *Feature) newCode(ctx context.Context, discordID string) (core.LinkCode, error) {
	lc, err := f.d.HA.NewLinkCode(ctx, discordID)
	if err != nil {
		return core.LinkCode{}, err
	}
	lc.Code = strings.TrimSpace(strings.ReplaceAll(lc.Code, "`", ""))
	if lc.Code == "" {
		return core.LinkCode{}, errors.New("linking: HolyArrs returned an empty link code")
	}
	if lc.Expires.IsZero() {
		lc.Expires = f.d.Now().Add(defaultCodeLife)
	}
	return lc, nil
}

// unlinkResult is how an unlink went.
type unlinkResult int

const (
	unlinkDone unlinkResult = iota
	unlinkNotLinked
	unlinkHadPending // not linked, but a code was waiting
	unlinkUnsupported
	unlinkFailed
)

// unlink removes a member's link in HolyArrs first and only then in the bot,
// so a failure leaves both sides as they were. The caller removes the role
// after answering.
func (f *Feature) unlink(ctx context.Context, discordID, by string) (core.Link, unlinkResult) {
	if err := f.load(); err != nil {
		f.d.Log.Error("linking: unlink", "err", err)
	}
	f.opMu.Lock()
	defer f.opMu.Unlock()
	hadPending := f.dropPending(discordID)
	l, ok := f.d.Links.ByDiscord(discordID)
	if !ok {
		if hadPending {
			return l, unlinkHadPending
		}
		return l, unlinkNotLinked
	}
	if err := f.d.HA.RemoveLink(ctx, l.UserID); err != nil {
		if errors.Is(err, core.ErrUnsupported) {
			f.setSupport(supportNo)
			return l, unlinkUnsupported
		}
		f.d.Log.Error("linking: unlink: not removed in HolyArrs", "err", err)
		return l, unlinkFailed
	}
	if err := f.d.Links.Remove(discordID); err != nil {
		// Gone in HolyArrs, still here: the next reconcile pass removes it.
		f.d.Log.Error("linking: unlink: not removed here", "err", err)
		return l, unlinkFailed
	}
	f.d.Log.Info("linking: unlinked", "by_admin", by != discordID, "linked", len(f.d.Links.All()))
	f.poke()
	return l, unlinkDone
}

func (f *Feature) handleUnlink(ctx context.Context, in *core.Interaction) error {
	// The HolyArrs call can take longer than Discord's 3 seconds.
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		return err
	}
	lang := f.langFor(in)
	l, res := f.unlink(ctx, in.UserID, in.UserID)
	var text string
	switch res {
	case unlinkDone:
		text = i18n.T(lang, "linking.unlink_done_name", escapeMarkdown(l.UserName))
	case unlinkHadPending:
		text = i18n.T(lang, "linking.unlink_had_pending")
	case unlinkNotLinked:
		text = i18n.T(lang, "linking.unlink_not_linked")
	case unlinkUnsupported:
		text = i18n.T(lang, "linking.unsupported")
	default:
		text = i18n.T(lang, "linking.unlink_failed")
	}
	// Answer first: the role call can be slow.
	err := f.d.DC.FollowUp(ctx, in, core.Message{Content: text}, true)
	if res == unlinkDone {
		f.removeRole(ctx, in.UserID)
	}
	return err
}

// ---- admin commands ----

func (f *Feature) handleAdminList(ctx context.Context, in *core.Interaction) error {
	lang := f.langFor(in)
	reply := func(text string) error {
		return f.d.DC.Respond(ctx, in, core.Message{Content: text}, true)
	}
	if !in.IsAdmin {
		return reply(i18n.T(lang, "linking.admin_only"))
	}
	all := f.d.Links.All()
	if len(all) == 0 {
		return reply(i18n.T(lang, "linking.admin_list_empty"))
	}
	var b strings.Builder
	if len(all) == 1 {
		b.WriteString(i18n.T(lang, "linking.admin_list_one"))
	} else {
		b.WriteString(i18n.T(lang, "linking.admin_list_many", len(all)))
	}
	for i, l := range all {
		line := "\n<@" + l.DiscordID + "> → " + escapeMarkdown(l.UserName)
		if b.Len()+len(line) > listMax {
			b.WriteString("\n" + i18n.T(lang, "linking.admin_list_more", len(all)-i))
			break
		}
		b.WriteString(line)
	}
	return reply(b.String())
}

// handleAdminRemove does for another member what /unlink does for the caller.
func (f *Feature) handleAdminRemove(ctx context.Context, in *core.Interaction) error {
	lang := f.langFor(in)
	if !in.IsAdmin {
		return f.d.DC.Respond(ctx, in, core.Message{Content: i18n.T(lang, "linking.admin_only")}, true)
	}
	member := strings.TrimSpace(in.Options["member"])
	if !snowflake(member) {
		return f.d.DC.Respond(ctx, in, core.Message{Content: i18n.T(lang, "linking.admin_remove_usage")}, true)
	}
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		return err
	}
	l, res := f.unlink(ctx, member, in.UserID)
	who := "<@" + member + ">"
	var text string
	switch res {
	case unlinkDone:
		text = i18n.T(lang, "linking.admin_remove_done_name", who, escapeMarkdown(l.UserName))
	case unlinkHadPending:
		text = i18n.T(lang, "linking.admin_remove_had_pending", who)
	case unlinkNotLinked:
		text = i18n.T(lang, "linking.admin_remove_not_linked", who)
	case unlinkUnsupported:
		text = i18n.T(lang, "linking.unsupported")
	default:
		text = i18n.T(lang, "linking.admin_remove_failed")
	}
	err := f.d.DC.FollowUp(ctx, in, core.Message{Content: text}, true)
	if res == unlinkDone {
		f.removeRole(ctx, member)
	}
	return err
}

func (f *Feature) handleWhoami(ctx context.Context, in *core.Interaction) error {
	lang := f.langFor(in)
	reply := func(text string) error {
		return f.d.DC.Respond(ctx, in, core.Message{Content: text}, true)
	}
	if l, ok := f.d.Links.ByDiscord(in.UserID); ok {
		var text string
		if !l.LinkedAt.IsZero() {
			text = i18n.T(lang, "linking.whoami_linked_since", escapeMarkdown(l.UserName), l.LinkedAt.Unix())
		} else {
			text = i18n.T(lang, "linking.whoami_linked", escapeMarkdown(l.UserName))
		}
		text += "\n"
		if l.ShowWatching {
			text += i18n.T(lang, "linking.whoami_privacy_on")
		} else {
			text += i18n.T(lang, "linking.whoami_privacy_off")
		}
		if l.AlertsOff {
			text += "\n" + i18n.T(lang, "linking.whoami_alerts_off")
		} else {
			text += "\n" + i18n.T(lang, "linking.whoami_alerts_on")
		}
		return reply(text + "\n" + i18n.T(lang, "linking.whoami_privacy_hint"))
	}
	if err := f.load(); err != nil {
		f.d.Log.Error("linking: /whoami", "err", err)
	}
	where := i18n.T(lang, "linking.where_to_enter")
	if exp, ok := f.pendingFor(in.UserID); ok && f.d.Now().Before(exp) {
		return reply(i18n.T(lang, "linking.whoami_pending", relTime(exp), where))
	}
	return reply(i18n.T(lang, "linking.whoami_not_linked", where))
}

// ---- helpers ----

func haDown(err error, lang i18n.Lang) string {
	if errors.Is(err, core.ErrRateLimited) {
		return i18n.T(lang, "linking.ha_busy")
	}
	if errors.Is(err, core.ErrForbidden) {
		return i18n.T(lang, "linking.ha_forbidden")
	}
	return i18n.T(lang, "linking.ha_unreachable")
}

func relTime(t time.Time) string { return fmt.Sprintf("<t:%d:R>", t.Unix()) }

// escapeMarkdown makes HolyArrs-supplied text safe to show in a Discord
// message: no formatting, no mentions, no line breaks.
func escapeMarkdown(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		switch r {
		case '\\', '*', '_', '~', '`', '|', '>', '<', '#', '[', ']', '(', ')', ':', '-':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '@':
			b.WriteString("@​")
		case '\n', '\r', '\t':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
