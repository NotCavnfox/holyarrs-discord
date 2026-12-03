package announce

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
)

func onCfg() core.Config {
	return core.Config{EnableAnnounce: true, AnnounceChannel: "news"}
}

func addTitles(r *rig, n int) {
	for i := 1; i <= n; i++ {
		r.ha.titles[core.TitleID(i)] = core.Title{
			ID: core.TitleID(i), Name: fmt.Sprintf("Title *%d*", i), Year: 2000 + i,
			Kind: core.KindMovie, Overview: strings.Repeat("word ", 200), PosterURL: "https://img/p.jpg", SizeBytes: 1,
		}
	}
}

func added(id int) core.Event {
	return core.Event{Type: core.EventTitleAdded, TitleID: core.TitleID(id)}
}

func TestBatching(t *testing.T) {
	cases := []struct {
		name      string
		n         int
		wantPosts int
		summary   bool
	}{
		{"one", 1, 1, false},
		{"five stay separate", 5, 5, false},
		{"six become a summary", 6, 1, true},
		{"many", 40, 1, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(onCfg())
			addTitles(r, c.n)
			f := New(r.deps)
			ctx := context.Background()
			for i := 1; i <= c.n; i++ {
				if !f.handle(ctx, added(i)) {
					t.Fatalf("title %d not queued", i)
				}
				if f.handle(ctx, added(i)) {
					t.Fatalf("title %d queued twice", i)
				}
			}
			f.flush(ctx)
			sends, _, _, _, _ := r.dc.snap()
			if len(sends) != c.wantPosts {
				t.Fatalf("posts = %d, want %d", len(sends), c.wantPosts)
			}
			e := sends[0].Msg.Embeds[0]
			if sends[0].Channel != "news" {
				t.Errorf("channel = %q", sends[0].Channel)
			}
			if c.summary {
				if !strings.HasPrefix(e.Title, fmt.Sprintf("%d new titles", c.n)) {
					t.Errorf("summary title = %q", e.Title)
				}
				if n := strings.Count(e.Description, "•"); n != c.n {
					t.Errorf("summary lists %d of %d", n, c.n)
				}
				if !strings.Contains(e.Description, `Title \*1\*`) {
					t.Errorf("not escaped: %q", e.Description)
				}
			} else {
				if e.Title != `Title \*1\* (2001)` || e.Thumbnail != "https://img/p.jpg" {
					t.Errorf("embed = %+v", e)
				}
				if n := utf8.RuneCountInString(e.Description); n > overviewLen || !strings.HasSuffix(e.Description, "…") {
					t.Errorf("overview not truncated: %d runes", n)
				}
				if len(e.Fields) != 2 || e.Fields[1].Value != "Movie" {
					t.Errorf("fields = %+v", e.Fields)
				}
			}
			// Nothing is announced twice, even by a new process.
			f2 := New(r.deps)
			for i := 1; i <= c.n; i++ {
				if f.handle(ctx, added(i)) || f2.handle(ctx, added(i)) {
					t.Fatalf("title %d announced again", i)
				}
			}
		})
	}
}

func TestPoster(t *testing.T) {
	cases := []struct {
		name      string
		url       string
		data      []byte
		ctype     string
		err       error
		wantThumb string
		wantFile  string
	}{
		{"public url", "https://img/a.jpg", []byte("x"), "image/jpeg", nil, "https://img/a.jpg", ""},
		{"jpeg upload", "", []byte("x"), "image/jpeg", nil, "attachment://poster.jpg", "poster.jpg"},
		{"png upload", "", []byte("x"), "image/png", nil, "attachment://poster.png", "poster.png"},
		{"poster error ignored", "", nil, "", errors.New("boom"), "", ""},
		{"no poster", "", nil, "", core.ErrNotFound, "", ""},
		{"non-https url falls back", "http://lan/a.jpg", []byte("x"), "image/jpeg", nil, "attachment://poster.jpg", "poster.jpg"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(onCfg())
			r.ha.titles[1] = core.Title{ID: 1, Name: "A", PosterURL: c.url, SizeBytes: 1}
			r.ha.poster, r.ha.posterType, r.ha.posterErr = c.data, c.ctype, c.err
			f := New(r.deps)
			f.handle(context.Background(), added(1))
			f.flush(context.Background())
			sends, _, _, _, _ := r.dc.snap()
			if len(sends) != 1 {
				t.Fatalf("posts = %d", len(sends))
			}
			m := sends[0].Msg
			if m.Embeds[0].Thumbnail != c.wantThumb {
				t.Errorf("thumbnail = %q want %q", m.Embeds[0].Thumbnail, c.wantThumb)
			}
			if c.wantFile == "" && len(m.Files) != 0 || c.wantFile != "" && (len(m.Files) != 1 || m.Files[0].Name != c.wantFile) {
				t.Errorf("files = %+v", m.Files)
			}
		})
	}
}

func TestNoChannelNoPosts(t *testing.T) {
	r := newRig(core.Config{EnableAnnounce: true})
	addTitles(r, 1)
	f := New(r.deps)
	if f.handle(context.Background(), added(1)) {
		t.Fatal("queued without a channel")
	}
}

func TestFailedPostIsNotMarked(t *testing.T) {
	r := newRig(onCfg())
	addTitles(r, 1)
	r.dc.sendErr = errors.New("down")
	f := New(r.deps)
	ctx := context.Background()
	f.handle(ctx, added(1))
	f.handle(ctx, added(99)) // unknown title: skipped
	f.flush(ctx)
	if f.added[1] {
		t.Fatal("a failed post was marked as posted")
	}
	if !f.pendingSet[1] || f.pendingSet[99] {
		t.Fatalf("pending after the flush = %v, want the failed post only", f.pending)
	}
}

func TestReadyDMs(t *testing.T) {
	cases := []struct {
		name    string
		ev      core.Event
		wantDMs []string
		text    string
		asked   int // AskedBy calls
	}{
		{"request available", core.Event{Type: core.EventRequestAvailable, TitleID: 7, RequestID: "r1"}, []string{"d1", "d2"}, `**Dune\_2** (2024) is now available.`, 1},
		// Added and imported never say "available": an approved request is
		// added with no file, and HolyArrs decides when a request is ready.
		{"title added", core.Event{Type: core.EventTitleAdded, TitleID: 7}, nil, "", 0},
		{"title imported", core.Event{Type: core.EventTitleImported, TitleID: 7}, nil, "", 0},
		{"title nobody asked for", core.Event{Type: core.EventRequestAvailable, TitleID: 8}, nil, "", 1},
		{"title that is not there", core.Event{Type: core.EventRequestAvailable, TitleID: 9}, nil, "", 1},
		{"available without a title id", core.Event{Type: core.EventRequestAvailable, RequestID: "r1"}, nil, "", 0},
		{"approved is ignored", core.Event{Type: core.EventRequestApproved, TitleID: 7, RequestID: "r1"}, nil, "", 0},
		{"declined is ignored", core.Event{Type: core.EventRequestDeclined, TitleID: 7, RequestID: "r1"}, nil, "", 0},
		{"created is ignored", core.Event{Type: core.EventRequestCreated, TitleID: 7, RequestID: "r1"}, nil, "", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(core.Config{EnableAnnounce: true}) // no channel: DMs still go out
			r.ha.titles[7] = core.Title{ID: 7, Name: "Dune_2", Year: 2024}
			r.ha.titles[8] = core.Title{ID: 8, Name: "Eight"}
			// u1 asked twice, u3 has no link, u4 has DMs closed.
			r.ha.askedBy = map[core.TitleID][]core.UserID{7: {"u1", "u2", "u3", "u4", "u1"}, 9: {"u1"}}
			_ = r.links.Put(core.Link{DiscordID: "d1", UserID: "u1"})
			_ = r.links.Put(core.Link{DiscordID: "d2", UserID: "u2"})
			_ = r.links.Put(core.Link{DiscordID: "d4", UserID: "u4"})
			r.dc.dmErr["d4"] = fmt.Errorf("closed: %w", core.ErrForbidden)
			f := New(r.deps)
			ctx := context.Background()
			f.handle(ctx, c.ev)
			_, _, dms, _, _ := r.dc.snap()
			var got []string
			for _, d := range dms {
				got = append(got, d.Channel)
				if d.Msg.Content != c.text {
					t.Errorf("dm text = %q, want %q", d.Msg.Content, c.text)
				}
			}
			if strings.Join(got, ",") != strings.Join(c.wantDMs, ",") {
				t.Fatalf("dms to %v, want %v", got, c.wantDMs)
			}
			if n := r.ha.count("askedby"); n != c.asked {
				t.Fatalf("AskedBy calls = %d, want %d", n, c.asked)
			}
			if c.asked == 1 && (len(r.ha.asked[0]) != 1 || r.ha.asked[0][0] != c.ev.TitleID) {
				t.Errorf("AskedBy ids = %v", r.ha.asked)
			}
			// The same event again, the other event for the same title, and
			// both after a restart: nobody is told twice, and the closed-DM
			// member is not retried.
			for _, ft := range []*Feature{f, New(r.deps)} {
				ft.handle(ctx, c.ev)
				ft.handle(ctx, core.Event{Type: core.EventTitleAdded, TitleID: c.ev.TitleID})
				ft.handle(ctx, core.Event{Type: core.EventRequestAvailable, TitleID: c.ev.TitleID})
			}
			if _, _, again, _, _ := r.dc.snap(); len(again) != len(dms) && c.ev.Type == core.EventRequestAvailable {
				t.Fatalf("duplicate DMs: %d then %d", len(dms), len(again))
			}
		})
	}
}

func TestReadyDMRespectsAlerts(t *testing.T) {
	r := newRig(core.Config{EnableAnnounce: true})
	r.ha.titles[7] = core.Title{ID: 7, Name: "Dune", Year: 2024}
	r.ha.askedBy = map[core.TitleID][]core.UserID{7: {"u1", "u2"}}
	_ = r.links.Put(core.Link{DiscordID: "d1", UserID: "u1", AlertsOff: true})
	_ = r.links.Put(core.Link{DiscordID: "d2", UserID: "u2"}) // the default: alerts on
	f := New(r.deps)
	ctx := context.Background()
	f.handle(ctx, core.Event{Type: core.EventRequestAvailable, TitleID: 7})
	_, _, dms, _, _ := r.dc.snap()
	if len(dms) != 1 || dms[0].Channel != "d2" {
		t.Fatalf("dms = %+v, want one to d2", dms)
	}
	if f.seen[readyKey(7, "d1")] {
		t.Error("a suppressed DM was marked as sent")
	}

	// Only members with alerts off: no title lookup and no DM at all.
	r2 := newRig(core.Config{EnableAnnounce: true})
	r2.ha.titles[7] = core.Title{ID: 7, Name: "Dune"}
	r2.ha.askedBy = map[core.TitleID][]core.UserID{7: {"u1"}}
	_ = r2.links.Put(core.Link{DiscordID: "d1", UserID: "u1", AlertsOff: true})
	f2 := New(r2.deps)
	f2.handle(ctx, core.Event{Type: core.EventTitleAdded, TitleID: 7})
	if _, _, dms, _, _ := r2.dc.snap(); len(dms) != 0 || r2.ha.count("title") != 0 {
		t.Fatalf("dms = %+v, title lookups = %d", dms, r2.ha.count("title"))
	}

	// Turning alerts back on lets the next event through.
	_ = r2.links.Put(core.Link{DiscordID: "d1", UserID: "u1"})
	f2.handle(ctx, core.Event{Type: core.EventRequestAvailable, TitleID: 7})
	if _, _, dms, _, _ := r2.dc.snap(); len(dms) != 1 || dms[0].Channel != "d1" {
		t.Fatalf("dms after turning alerts on = %+v", dms)
	}
}

func TestReadyDMKeysAndRetries(t *testing.T) {
	r := newRig(onCfg())
	r.ha.titles[7] = core.Title{ID: 7, Name: "X"}
	r.ha.askedBy = map[core.TitleID][]core.UserID{7: {"u1", "u2"}}
	_ = r.links.Put(core.Link{DiscordID: "d1", UserID: "u1"})
	_ = r.links.Put(core.Link{DiscordID: "d2", UserID: "u2"})
	r.dc.dmErr["d2"] = errors.New("discord down")
	f := New(r.deps)
	ctx := context.Background()
	ev := core.Event{Type: core.EventRequestAvailable, TitleID: 7}

	r.ha.askedErr = errors.New("boom")
	f.handle(ctx, ev)
	if _, _, dms, _, _ := r.dc.snap(); len(dms) != 0 {
		t.Fatalf("dms = %d after a failed lookup", len(dms))
	}
	r.ha.mu.Lock()
	r.ha.askedErr = nil
	r.ha.mu.Unlock()

	f.handle(ctx, ev)
	var doc announcedDoc
	_ = r.store.Load(storeDoc, &doc)
	if strings.Join(doc.Keys, " ") != "ready:7:d1" {
		t.Fatalf("keys = %v", doc.Keys)
	}
	// A failed DM (not a closed one) is tried again on the next event.
	r.dc.mu.Lock()
	delete(r.dc.dmErr, "d2")
	r.dc.mu.Unlock()
	if !f.handle(ctx, core.Event{Type: core.EventTitleAdded, TitleID: 7}) {
		t.Fatal("title added must still be queued for the channel")
	}
	if _, _, dms, _, _ := r.dc.snap(); len(dms) != 1 {
		t.Fatalf("a title-added event sent a DM: %+v", dms)
	}
	f.handle(ctx, ev)
	_, _, dms, _, _ := r.dc.snap()
	if len(dms) != 2 || dms[0].Channel != "d1" || dms[1].Channel != "d2" {
		t.Fatalf("dms = %+v", dms)
	}
}

func TestReadyDMWithoutTitleDetails(t *testing.T) {
	r := newRig(onCfg())
	r.ha.titles[7] = core.Title{ID: 7}
	r.ha.askedBy = map[core.TitleID][]core.UserID{7: {"u1"}}
	_ = r.links.Put(core.Link{DiscordID: "d1", UserID: "u1"})
	New(r.deps).handle(context.Background(), core.Event{Type: core.EventRequestAvailable, TitleID: 7})
	if _, _, dms, _, _ := r.dc.snap(); len(dms) != 1 || dms[0].Msg.Content != "A title you asked for is now available." {
		t.Fatalf("dms = %+v", dms)
	}
}

func TestDedupeListIsBounded(t *testing.T) {
	r := newRig(onCfg())
	f := New(r.deps)
	for i := 0; i < maxKeys+50; i++ {
		f.mark(readyKey(core.TitleID(i), "d1"))
	}
	if len(f.keys) != maxKeys || len(f.seen) != maxKeys {
		t.Fatalf("keys=%d seen=%d", len(f.keys), len(f.seen))
	}
	if f.seen[readyKey(0, "d1")] || !f.seen[readyKey(maxKeys+49, "d1")] {
		t.Fatal("oldest keys should be dropped first")
	}
}

func TestRun(t *testing.T) {
	r := newRig(onCfg())
	addTitles(r, 8)
	f := New(r.deps)
	f.window = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	for i := 1; i <= 7; i++ {
		r.ev.ch <- added(i)
	}
	if !waitFor(func() bool { s, _, _, _, _ := r.dc.snap(); return len(s) == 1 }) {
		t.Fatal("no summary posted")
	}
	// A title still waiting at shutdown is posted on the way out.
	r.ev.ch <- added(8)
	if !waitFor(func() bool { return r.ha.count("title") >= 7 && len(r.ev.ch) == 0 }) {
		t.Fatal("event not consumed")
	}
	time.Sleep(2 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	sends, _, _, _, _ := r.dc.snap()
	if len(sends) != 2 || !strings.HasPrefix(sends[0].Msg.Embeds[0].Title, "7 new titles") {
		t.Fatalf("sends = %d", len(sends))
	}
}

func TestRunDisabledWaits(t *testing.T) {
	r := newRig(core.Config{AnnounceChannel: "news"})
	addTitles(r, 1)
	f := New(r.deps)
	if f.Name() != "announce" || f.Commands() != nil {
		t.Fatal("name or commands")
	}
	r.ev.ch <- added(1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	time.Sleep(3 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s, _, _, _, _ := r.dc.snap(); len(s) != 0 {
		t.Fatal("disabled feature posted")
	}
}

// gatedHA holds every Title call until the gate opens, like a HolyArrs
// that is slow to answer.
type gatedHA struct {
	*fakeHA
	gate    chan struct{}
	waiting atomic.Int32
}

func (h *gatedHA) Title(ctx context.Context, id core.TitleID) (core.Title, error) {
	h.waiting.Add(1)
	select {
	case <-h.gate:
	case <-ctx.Done():
		return core.Title{}, ctx.Err()
	}
	return h.fakeHA.Title(ctx, id)
}

// A replay burst of 1000 events is taken off the bus at once, while the
// worker is stuck in a HolyArrs call, and every title is still announced.
func TestBurstIsAbsorbedWhileHolyArrsIsSlow(t *testing.T) {
	const n = 1000
	r := newRig(onCfg())
	addTitles(r, n)
	ha := &gatedHA{fakeHA: r.ha, gate: make(chan struct{})}
	r.deps.HA = ha
	ev := &countingEvents{ch: make(chan core.Event)} // unbuffered: a send needs the receiver
	r.deps.Events = ev
	f := New(r.deps)
	if got := ev.names(); len(got) != 1 || got[0] != "announce" {
		t.Fatalf("subscriptions after New = %v", got)
	}
	f.window = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()

	// The first title gets the worker stuck in a HolyArrs call.
	ev.ch <- added(1)
	if !waitFor(func() bool { return ha.waiting.Load() > 0 }) {
		t.Fatal("the worker never asked HolyArrs about the first title")
	}
	for i := 2; i <= n; i++ {
		select {
		case ev.ch <- added(i):
		case <-time.After(2 * time.Second):
			t.Fatalf("event %d was not taken: the receive loop is blocked on HolyArrs", i)
		}
	}
	if !waitFor(func() bool { return f.queued() >= n-1 }) {
		t.Fatalf("queued = %d", f.queued())
	}
	if s, _, _, _, _ := r.dc.snap(); len(s) != 0 {
		t.Fatal("posted while HolyArrs was held")
	}
	close(ha.gate)
	deadline := time.Now().Add(20 * time.Second)
	total := 0
	for time.Now().Before(deadline) {
		total = 0
		sends, _, _, _, _ := r.dc.snap()
		for _, m := range sends {
			total += strings.Count(m.Msg.Embeds[0].Description, "•")
			if !strings.Contains(m.Msg.Embeds[0].Title, "new titles") {
				total++
			}
		}
		if f.queued() == 0 && r.ha.count("title") >= n {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := r.ha.count("title"); got < n {
		t.Fatalf("looked up %d of %d titles", got, n)
	}
	f.load()
	missing := 0
	for i := 1; i <= n; i++ {
		if !f.added[core.TitleID(i)] {
			missing++
		}
	}
	if missing != 0 {
		t.Fatalf("%d of %d titles were never announced (lines seen: %d)", missing, n, total)
	}
	if got := ev.names(); len(got) != 1 {
		t.Fatalf("Run subscribed again: %v", got)
	}
}

func TestQueueIsCappedAndFiltered(t *testing.T) {
	r := newRig(onCfg())
	f := New(r.deps)
	f.enqueue(core.Event{Type: core.EventOther})
	f.enqueue(core.Event{Type: core.EventRequestCreated, TitleID: 1})
	if f.queued() != 0 {
		t.Fatalf("queued an event the worker ignores: %d", f.queued())
	}
	for i := 1; i <= maxQueue+500; i++ {
		f.enqueue(added(i))
	}
	if maxQueue != 2000 || f.queued() != maxQueue {
		t.Fatalf("queued = %d, cap = %d", f.queued(), maxQueue)
	}
	for i := 1; i <= maxQueue; i++ { // oldest first, the overflow is what was lost
		ev, ok := f.pop()
		if !ok || ev.TitleID != core.TitleID(i) {
			t.Fatalf("pop %d = %v %v", i, ev.TitleID, ok)
		}
	}
	if _, ok := f.pop(); ok || f.queued() != 0 {
		t.Fatal("queue not empty")
	}
	f.enqueue(core.Event{Type: core.EventRequestAvailable, TitleID: 9})
	if f.queued() != 1 {
		t.Fatal("no room after draining")
	}
	// A disabled announcer must not hold a channel nobody reads.
	ev := &countingEvents{ch: make(chan core.Event, 1)}
	off := newRig(core.Config{AnnounceChannel: "news"})
	off.deps.Events = ev
	New(off.deps)
	if got := ev.names(); len(got) != 0 {
		t.Fatalf("disabled announcer subscribed: %v", got)
	}
}

type countingEvents struct {
	mu   sync.Mutex
	subs []string
	ch   chan core.Event
}

func (e *countingEvents) Subscribe(name string) <-chan core.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.subs = append(e.subs, name)
	return e.ch
}

func (e *countingEvents) names() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.subs...)
}

// An approved request is added to the library with no file. Nothing is
// posted and nobody is told until a file is imported; then the post goes out
// once, and the "available" DM waits for HolyArrs's own event.
func TestNothingIsSaidBeforeAFileExists(t *testing.T) {
	r := newRig(onCfg())
	r.ha.titles[7] = core.Title{ID: 7, Name: "Dune", Year: 2024}
	r.ha.askedBy = map[core.TitleID][]core.UserID{7: {"u1"}}
	_ = r.links.Put(core.Link{DiscordID: "d1", UserID: "u1"})
	f := New(r.deps)
	ctx := context.Background()

	// Approved: the title joins the library as wanted.
	f.handle(ctx, core.Event{Type: core.EventTitleAdded, TitleID: 7})
	f.flush(ctx)
	sends, _, dms, _, _ := r.dc.snap()
	if len(sends) != 0 || len(dms) != 0 {
		t.Fatalf("before a file exists: %d posts, %d DMs", len(sends), len(dms))
	}
	if f.added[7] || f.seen[readyKey(7, "d1")] {
		t.Fatal("the title was marked as announced or told before it had a file")
	}

	// The file arrives: the import event brings the post, HolyArrs's
	// available event the DM.
	t7 := r.ha.titles[7]
	t7.SizeBytes = 4 << 30
	r.ha.mu.Lock()
	r.ha.titles[7] = t7
	r.ha.mu.Unlock()
	if !f.handle(ctx, core.Event{Type: core.EventTitleImported, TitleID: 7}) {
		t.Fatal("the import was not queued for a post")
	}
	f.flush(ctx)
	f.handle(ctx, core.Event{Type: core.EventRequestAvailable, TitleID: 7})
	sends, _, dms, _, _ = r.dc.snap()
	if len(sends) != 1 || sends[0].Msg.Embeds[0].Title != "Dune (2024)" {
		t.Fatalf("posts after the import = %+v", sends)
	}
	if len(dms) != 1 || dms[0].Channel != "d1" || dms[0].Msg.Content != "**Dune** (2024) is now available." {
		t.Fatalf("DMs after available = %+v", dms)
	}

	// More episodes of the same title: no second post, no second DM.
	f.handle(ctx, core.Event{Type: core.EventTitleImported, TitleID: 7})
	f.flush(ctx)
	f.handle(ctx, core.Event{Type: core.EventRequestAvailable, TitleID: 7})
	if sends, _, dms, _, _ := r.dc.snap(); len(sends) != 1 || len(dms) != 1 {
		t.Fatalf("after a second import: %d posts, %d DMs", len(sends), len(dms))
	}
}

func imported(id int) core.Event {
	return core.Event{Type: core.EventTitleImported, TitleID: core.TitleID(id)}
}

// On a fresh install every title already in the library is noted before
// anything is posted, so the next episode of an ongoing show is not posted
// as a new title. A title that joins later is still posted, and the library
// is read only once, not on every start.
func TestTitlesAlreadyInTheLibraryAreNotNew(t *testing.T) {
	r := newRig(onCfg())
	addTitles(r, 3)
	r.ha.library = []core.TitleRef{{ID: 1, Kind: core.KindShow}, {ID: 2, Kind: core.KindMovie}}
	f := New(r.deps)
	f.window = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	r.ev.ch <- imported(1) // a new episode of a show that was already there
	r.ev.ch <- imported(3) // a title that joined after the install
	if !waitFor(func() bool { s, _, _, _, _ := r.dc.snap(); return len(s) >= 1 && len(r.ev.ch) == 0 }) {
		t.Fatal("nothing posted")
	}
	time.Sleep(5 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	sends, _, _, _, _ := r.dc.snap()
	if len(sends) != 1 || sends[0].Msg.Embeds[0].Title != `Title \*3\* (2003)` {
		t.Fatalf("posts = %+v", sends)
	}

	// After a restart the saved set is used: no second library read, and
	// neither the old show nor the posted title goes out again.
	g := New(r.deps)
	g.load()
	for _, id := range []int{1, 2, 3} {
		if g.handle(context.Background(), imported(id)) {
			t.Errorf("title %d queued again after a restart", id)
		}
	}
	g.flush(context.Background())
	if n := r.ha.count("library"); n != 1 {
		t.Fatalf("library read %d times, want 1", n)
	}
}

// Many ready DMs must not push a posted title out of what the announcer
// remembers: the posted set is never trimmed.
func TestPostedTitlesAreNeverForgotten(t *testing.T) {
	r := newRig(onCfg())
	addTitles(r, 1)
	f := New(r.deps)
	ctx := context.Background()
	f.handle(ctx, added(1))
	f.flush(ctx)
	for i := 0; i < maxKeys*2; i++ {
		f.mark(readyKey(core.TitleID(1000+i), "d1"))
	}
	f.save()
	g := New(r.deps)
	if g.handle(ctx, imported(1)) {
		t.Fatal("a posted title was forgotten after many ready DMs")
	}
	if s, _, _, _, _ := r.dc.snap(); len(s) != 1 {
		t.Fatalf("posts = %d", len(s))
	}
}

// A dedupe file from before the posted set existed keeps its ready keys, its
// added keys move into the set, and the library is read once to fill it.
func TestOldDedupeFileIsMigrated(t *testing.T) {
	r := newRig(onCfg())
	addTitles(r, 5)
	r.ha.library = []core.TitleRef{{ID: 3}, {ID: 4}}
	_ = r.store.Save(storeDoc, map[string]any{"keys": []string{"added:2", "ready:3:d1", "added:5"}})
	f := New(r.deps)
	ctx := context.Background()
	for _, id := range []int{1, 2, 3, 4, 5} {
		f.handle(ctx, imported(id))
	}
	f.flush(ctx)
	sends, _, _, _, _ := r.dc.snap()
	if len(sends) != 1 || sends[0].Msg.Embeds[0].Title != `Title \*1\* (2001)` {
		t.Fatalf("posts = %+v", sends)
	}
	var doc announcedDoc
	_ = r.store.Load(storeDoc, &doc)
	if strings.Join(doc.Keys, " ") != "ready:3:d1" || !doc.Seeded || fmt.Sprint(doc.Added) != "[1 2 3 4 5]" {
		t.Fatalf("saved = %+v", doc)
	}
	if !f.seen[readyKey(3, "d1")] {
		t.Fatal("ready key lost in the migration")
	}
}

// While the library cannot be read, nothing is posted: an old show's new
// episode cannot be told apart from a new title.
func TestNoPostsUntilTheLibraryIsRead(t *testing.T) {
	r := newRig(onCfg())
	addTitles(r, 2)
	r.ha.library = []core.TitleRef{{ID: 1}}
	r.ha.libraryErr = fmt.Errorf("busy: %w", core.ErrRateLimited)
	f := New(r.deps)
	ctx := context.Background()
	f.handle(ctx, imported(1))
	f.flush(ctx)
	if s, _, _, _, _ := r.dc.snap(); len(s) != 0 {
		t.Fatalf("posted before the library was read: %+v", s)
	}
	r.ha.mu.Lock()
	r.ha.libraryErr = nil
	r.ha.mu.Unlock()
	f.handle(ctx, imported(2))
	f.flush(ctx)
	sends, _, _, _, _ := r.dc.snap()
	if len(sends) != 1 || sends[0].Msg.Embeds[0].Title != `Title \*2\* (2002)` {
		t.Fatalf("posts = %+v", sends)
	}
}

// flakyHA fails the first Title and AskedBy calls, the way a busy HolyArrs
// answers 429.
type flakyHA struct {
	*fakeHA
	titleFails, askedFails atomic.Int32
}

func (h *flakyHA) Title(ctx context.Context, id core.TitleID) (core.Title, error) {
	if h.titleFails.Add(-1) >= 0 {
		return core.Title{}, fmt.Errorf("busy: %w", core.ErrRateLimited)
	}
	return h.fakeHA.Title(ctx, id)
}

func (h *flakyHA) AskedBy(ctx context.Context, ids []core.TitleID) (map[core.TitleID][]core.UserID, error) {
	if h.askedFails.Add(-1) >= 0 {
		return nil, fmt.Errorf("busy: %w", core.ErrRateLimited)
	}
	return h.fakeHA.AskedBy(ctx, ids)
}

// flakyDC fails the Send calls numbered in failSends (1-based) and the first
// dmFails[user] DMs to each user, like Discord answering 5xx. Every attempt
// is counted.
type flakyDC struct {
	*fakeDC
	mu        sync.Mutex
	sendCalls int
	failSends map[int]bool
	failAll   bool
	dmCalls   map[string]int
	dmFails   map[string]int
}

func newFlakyDC(dc *fakeDC) *flakyDC {
	return &flakyDC{fakeDC: dc, failSends: map[int]bool{}, dmCalls: map[string]int{}, dmFails: map[string]int{}}
}

func (d *flakyDC) Send(ctx context.Context, ch string, m core.Message) (string, error) {
	d.mu.Lock()
	d.sendCalls++
	fail := d.failAll || d.failSends[d.sendCalls]
	d.mu.Unlock()
	if fail {
		return "", errors.New("discord: 502")
	}
	return d.fakeDC.Send(ctx, ch, m)
}

func (d *flakyDC) DM(ctx context.Context, user string, m core.Message) error {
	d.mu.Lock()
	d.dmCalls[user]++
	fail := d.dmFails[user] > 0
	if fail {
		d.dmFails[user]--
	}
	d.mu.Unlock()
	if fail {
		return errors.New("discord: 503")
	}
	return d.fakeDC.DM(ctx, user, m)
}

func (d *flakyDC) calls() (sends int, dms map[string]int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]int{}
	for k, v := range d.dmCalls {
		out[k] = v
	}
	return d.sendCalls, out
}

// A post that failed is tried again on the next flush; the posts that went
// out are not sent again.
func TestFailedPostsAreRetried(t *testing.T) {
	r := newRig(onCfg())
	addTitles(r, 3)
	dc := newFlakyDC(r.dc)
	dc.failSends[2] = true // the second post: title 3, since title 1 is not posted yet
	r.deps.DC = dc
	ha := &flakyHA{fakeHA: r.ha}
	ha.titleFails.Store(1) // the first title's lookup
	r.deps.HA = ha
	f := New(r.deps)
	ctx := context.Background()
	for i := 1; i <= 3; i++ {
		f.handle(ctx, added(i))
	}
	f.flush(ctx)
	if sends, _, _, _, _ := r.dc.snap(); len(sends) != 1 || sends[0].Msg.Embeds[0].Title != `Title \*2\* (2002)` {
		t.Fatalf("first flush posts = %+v", sends)
	}
	f.flush(ctx)
	sends, _, _, _, _ := r.dc.snap()
	var got []string
	for _, m := range sends {
		got = append(got, m.Msg.Embeds[0].Title)
	}
	if strings.Join(got, "|") != `Title \*2\* (2002)|Title \*1\* (2001)|Title \*3\* (2003)` {
		t.Fatalf("posts = %v", got)
	}
	f.flush(ctx)
	if n, _ := dc.calls(); n != 4 || len(f.pending) != 0 || len(f.tries) != 0 {
		t.Fatalf("send attempts = %d, pending = %v, tries = %v", n, f.pending, f.tries)
	}
}

// A post that keeps failing is given up after maxTries flushes; so is a
// summary. A title HolyArrs no longer has is not retried at all.
func TestRetriesAreCapped(t *testing.T) {
	for _, n := range []int{1, defaultBatchMax + 1} {
		r := newRig(onCfg())
		addTitles(r, n)
		dc := newFlakyDC(r.dc)
		dc.failAll = true
		r.deps.DC = dc
		f := New(r.deps)
		ctx := context.Background()
		for i := 1; i <= n; i++ {
			f.handle(ctx, added(i))
		}
		f.handle(ctx, added(99)) // not in the library: no retry
		for i := 0; i < maxTries+2; i++ {
			f.flush(ctx)
		}
		// One post, or one summary, per flush.
		if sends, _ := dc.calls(); sends != maxTries {
			t.Fatalf("n=%d: send attempts = %d, want %d", n, sends, maxTries)
		}
		if len(f.pending) != 0 || len(f.tries) != 0 {
			t.Fatalf("n=%d: pending = %v, tries = %v", n, f.pending, f.tries)
		}
		if got := r.ha.count("title"); got != maxTries*n+1 {
			t.Fatalf("n=%d: title lookups = %d, want %d", n, got, maxTries*n+1)
		}
	}
}

// Run tries a failed post again one window later without a new event.
func TestRunRetriesAFailedPost(t *testing.T) {
	r := newRig(onCfg())
	addTitles(r, 1)
	dc := newFlakyDC(r.dc)
	dc.failSends[1] = true
	r.deps.DC = dc
	f := New(r.deps)
	f.window = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	r.ev.ch <- added(1)
	if !waitFor(func() bool { s, _, _, _, _ := r.dc.snap(); return len(s) == 1 }) {
		t.Fatal("the failed post was never retried")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n, _ := dc.calls(); n != 2 {
		t.Fatalf("send attempts = %d, want 2", n)
	}
}

// A ready DM that failed (HolyArrs busy, Discord down) is tried again on
// the next flush, for the members not told yet only, at most maxTries times.
func TestFailedReadyDMsAreRetried(t *testing.T) {
	r := newRig(core.Config{EnableAnnounce: true})
	r.ha.titles[7] = core.Title{ID: 7, Name: "Dune", Year: 2024}
	r.ha.askedBy = map[core.TitleID][]core.UserID{7: {"u1", "u2", "u3"}}
	_ = r.links.Put(core.Link{DiscordID: "d1", UserID: "u1"})
	_ = r.links.Put(core.Link{DiscordID: "d2", UserID: "u2"})
	_ = r.links.Put(core.Link{DiscordID: "d3", UserID: "u3"})
	ha := &flakyHA{fakeHA: r.ha}
	ha.askedFails.Store(1)
	r.deps.HA = ha
	dc := newFlakyDC(r.dc)
	dc.dmFails["d2"] = 1   // fails once, then works
	dc.dmFails["d3"] = 100 // never works
	r.deps.DC = dc
	f := New(r.deps)
	ctx := context.Background()

	f.handle(ctx, core.Event{Type: core.EventRequestAvailable, TitleID: 7})
	if _, _, dms, _, _ := r.dc.snap(); len(dms) != 0 || len(f.readyRetry) != 1 {
		t.Fatalf("after a failed lookup: dms = %+v, waiting = %+v", dms, f.readyRetry)
	}
	for i := 0; i < maxTries+2; i++ {
		f.retryReady(ctx)
	}
	_, _, dms, _, _ := r.dc.snap()
	var got []string
	for _, d := range dms {
		got = append(got, d.Channel)
	}
	if strings.Join(got, ",") != "d1,d2" {
		t.Fatalf("dms to %v, want d1 then d2 once each", got)
	}
	if _, calls := dc.calls(); calls["d1"] != 1 || calls["d2"] != 2 || calls["d3"] != maxTries-1 {
		// The first try failed at the lookup, before any DM.
		t.Fatalf("dm attempts = %v", calls)
	}
	if len(f.readyRetry) != 0 {
		t.Fatalf("still waiting: %+v", f.readyRetry)
	}
}

// Run tries a failed ready DM again one window later without a new event.
func TestRunRetriesAFailedReadyDM(t *testing.T) {
	r := newRig(core.Config{EnableAnnounce: true})
	r.ha.titles[7] = core.Title{ID: 7, Name: "Dune"}
	r.ha.askedBy = map[core.TitleID][]core.UserID{7: {"u1"}}
	_ = r.links.Put(core.Link{DiscordID: "d1", UserID: "u1"})
	dc := newFlakyDC(r.dc)
	dc.dmFails["d1"] = 1
	r.deps.DC = dc
	f := New(r.deps)
	f.window = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	r.ev.ch <- core.Event{Type: core.EventRequestAvailable, TitleID: 7}
	if !waitFor(func() bool { _, _, d, _, _ := r.dc.snap(); return len(d) == 1 }) {
		t.Fatal("the failed DM was never retried")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
