// Package staff posts what the people who run the server need to act on in
// a channel of its own: failed downloads, refused imports, health warnings
// and titles that need a decision. Nothing here reaches members.
package staff

import (
	"context"
	"crypto/sha256"
	"time"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
	"github.com/NotCavnfox/holyarrs-discord/internal/i18n"
)

const (
	// defaultWindow is how long alerts are collected before they are posted,
	// so a burst becomes one post.
	defaultWindow = 30 * time.Second
	// batchMax alerts in one window get a post each; more become one summary.
	batchMax = 5
	// summaryLines is how many alerts a summary lists.
	summaryLines = 15
	// maxPending caps the alerts waiting for a post. A replay after a long
	// stop can bring hundreds; the summary says how many were left out.
	maxPending = 200
	// repeatAfter is how long the same alert is not posted again: a download
	// that fails on every retry would otherwise fill the channel.
	repeatAfter = 6 * time.Hour
	maxSeen     = 500

	textLen = 1500

	colorBad  = 0xED4245
	colorGood = 0x57F287
	colorAsk  = 0xFEE75C

	kindHealthRecovered = "health_recovered"
)

// alert is one staff event waiting to be posted.
type alert struct {
	ev    core.Event
	title string
	color int
}

type Feature struct {
	d      core.Deps
	window time.Duration
	events <-chan core.Event

	// Only the Run goroutine touches these.
	pending []alert
	dropped int
	seen    map[[sha256.Size]byte]time.Time
}

func New(d core.Deps) *Feature {
	f := &Feature{d: d, window: defaultWindow, seen: map[[sha256.Size]byte]time.Time{}}
	if d.Cfg.StaffChannel != "" && d.Events != nil {
		f.events = d.Events.Subscribe(f.Name())
	}
	return f
}

func (f *Feature) serverLang() i18n.Lang {
	return i18n.Resolve("", f.d.Cfg.Language)
}

func (f *Feature) Name() string { return "staff" }

func (f *Feature) Commands() []core.Command { return nil }

// Run collects staff events and posts them a window later, until ctx ends.
// With no staff channel it only waits.
func (f *Feature) Run(ctx context.Context) error {
	if f.events == nil {
		<-ctx.Done()
		return nil
	}
	var timer *time.Timer
	var flushC <-chan time.Time
	events := f.events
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
		case ev, ok := <-events:
			if !ok {
				events = nil // the bus closed: post what is left, then wait
				continue
			}
			if f.take(ev) && flushC == nil {
				timer = time.NewTimer(f.window)
				flushC = timer.C
			}
		case <-flushC:
			flushC = nil
			f.flush(ctx)
		}
	}
}

// describe says how a staff event is shown; ok is false for any other event.
func describe(ev core.Event, lang i18n.Lang) (title string, color int, ok bool) {
	switch ev.Type {
	case core.EventDownloadFailed:
		return i18n.T(lang, "staff.download_failed"), colorBad, true
	case core.EventDownloadRejected:
		return i18n.T(lang, "staff.import_refused"), colorBad, true
	case core.EventNeedsDecision:
		return i18n.T(lang, "staff.needs_decision"), colorAsk, true
	case core.EventHealth:
		if ev.Kind == kindHealthRecovered {
			return i18n.T(lang, "staff.health_recovered"), colorGood, true
		}
		return i18n.T(lang, "staff.health_warning"), colorBad, true
	case core.EventFolderUnreachable:
		return i18n.T(lang, "staff.folder_unreachable"), colorBad, true
	case core.EventDiskLow:
		return i18n.T(lang, "staff.disk_low"), colorBad, true
	}
	return "", 0, false
}

// take queues a staff event for the next post. It reports whether one was
// queued. The same alert is taken once per repeatAfter.
func (f *Feature) take(ev core.Event) bool {
	title, color, ok := describe(ev, f.serverLang())
	if !ok {
		return false
	}
	now := f.d.Now()
	key := sha256.Sum256([]byte(string(ev.Type) + "\x00" + ev.Kind + "\x00" + ev.Subject + "\x00" + ev.Text))
	if at, dup := f.seen[key]; dup && now.Sub(at) < repeatAfter {
		return false
	}
	if len(f.seen) >= maxSeen {
		for k, at := range f.seen {
			if now.Sub(at) >= repeatAfter {
				delete(f.seen, k)
			}
		}
		if len(f.seen) >= maxSeen {
			f.seen = map[[sha256.Size]byte]time.Time{} // all recent: start over rather than grow
		}
	}
	f.seen[key] = now
	if len(f.pending) >= maxPending {
		f.dropped++
		return true
	}
	f.pending = append(f.pending, alert{ev: ev, title: title, color: color})
	return true
}

// flush posts what was collected: one post per alert, or one summary when
// there are more than batchMax.
func (f *Feature) flush(ctx context.Context) {
	alerts, dropped := f.pending, f.dropped
	f.pending, f.dropped = nil, 0
	if len(alerts) == 0 {
		return
	}
	ch := f.d.Cfg.StaffChannel
	lang := f.serverLang()
	if len(alerts) > batchMax || dropped > 0 {
		if _, err := f.d.DC.Send(ctx, ch, summaryMessage(alerts, dropped, f.d.Now(), lang)); err != nil {
			f.d.Log.Warn("staff: post summary", "alerts", len(alerts), "err", err)
			return
		}
		f.d.Log.Info("staff: posted a summary", "alerts", len(alerts)+dropped)
		return
	}
	posted := 0
	for _, a := range alerts {
		if _, err := f.d.DC.Send(ctx, ch, alertMessage(a, f.d.Now(), lang)); err != nil {
			f.d.Log.Warn("staff: post alert", "err", err)
			continue
		}
		posted++
	}
	if posted > 0 {
		f.d.Log.Info("staff: posted alerts", "alerts", posted)
	}
}

// words is what HolyArrs said about the event, safe to show: its text, or
// its subject when there is no text.
func words(ev core.Event, n int, lang i18n.Lang) string {
	s := ev.Text
	if s == "" {
		s = ev.Subject
	}
	if s == "" {
		return i18n.T(lang, "staff.no_details")
	}
	return escapeMD(truncate(s, n))
}

func alertMessage(a alert, now time.Time, lang i18n.Lang) core.Message {
	e := core.Embed{Title: a.title, Description: words(a.ev, textLen, lang), Color: a.color, Time: a.ev.At}
	if e.Time.IsZero() {
		e.Time = now
	}
	return clampMessage(core.Message{Embeds: []core.Embed{e}})
}

func summaryMessage(alerts []alert, dropped int, now time.Time, lang i18n.Lang) core.Message {
	lines := make([]string, 0, summaryLines+1)
	for i, a := range alerts {
		if i == summaryLines {
			break
		}
		lines = append(lines, "• **"+a.title+"** · "+words(a.ev, 200, lang))
	}
	if more := len(alerts) - len(lines) + dropped; more > 0 {
		lines = append(lines, i18n.T(lang, "staff.and_more", more))
	}
	color := colorAsk
	for _, a := range alerts {
		if a.color == colorBad {
			color = colorBad
			break
		}
	}
	return clampMessage(core.Message{Embeds: []core.Embed{{
		Title:       i18n.T(lang, "staff.summary_title", len(alerts)+dropped),
		Description: joinLines(lines, maxEmbedDesc),
		Color:       color,
		Time:        now,
	}}})
}
