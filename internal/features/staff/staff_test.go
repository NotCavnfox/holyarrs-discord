package staff

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
	"github.com/NotCavnfox/holyarrs-discord/internal/i18n"
)

func onCfg() core.Config { return core.Config{StaffChannel: "staff"} }

func failed(text string) core.Event {
	return core.Event{Type: core.EventDownloadFailed, Kind: "download_failed", Subject: "Download failed", Text: text}
}

func TestDescribe(t *testing.T) {
	for _, tc := range []struct {
		ev    core.Event
		title string
		color int
	}{
		{core.Event{Type: core.EventDownloadFailed}, "Download failed", colorBad},
		{core.Event{Type: core.EventDownloadRejected}, "Import refused", colorBad},
		{core.Event{Type: core.EventNeedsDecision}, "Needs a decision", colorAsk},
		{core.Event{Type: core.EventHealth, Kind: "health_broken"}, "Health warning", colorBad},
		{core.Event{Type: core.EventHealth, Kind: kindHealthRecovered}, "Health check recovered", colorGood},
		{core.Event{Type: core.EventFolderUnreachable}, "Folder cannot be reached", colorBad},
		{core.Event{Type: core.EventDiskLow}, "Disk space is low", colorBad},
	} {
		title, color, ok := describe(tc.ev, i18n.EN)
		if !ok || title != tc.title || color != tc.color {
			t.Errorf("%s %s: %q %x %v", tc.ev.Type, tc.ev.Kind, title, color, ok)
		}
	}
	for _, typ := range []core.EventType{core.EventTitleAdded, core.EventRequestCreated, core.EventRequestApproved,
		core.EventRequestAvailable, core.EventRequestDeclined, core.EventLinkChanged, core.EventOther} {
		if _, _, ok := describe(core.Event{Type: typ}, i18n.EN); ok {
			t.Errorf("%s is treated as a staff alert", typ)
		}
	}
}

func TestOneAlertOnePost(t *testing.T) {
	r := newRig(onCfg())
	f := New(r.deps)
	ctx := context.Background()
	at := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	ev := core.Event{Type: core.EventHealth, Kind: "health_broken", Subject: "Health", Text: "qBittorrent *cannot* be reached\n@everyone", At: at}
	if !f.take(ev) {
		t.Fatal("a health warning was not taken")
	}
	if f.take(core.Event{Type: core.EventTitleAdded, TitleID: 1}) {
		t.Fatal("a library event was taken")
	}
	f.flush(ctx)
	sends, _, dms, _, _ := r.dc.snap()
	if len(sends) != 1 || sends[0].Channel != "staff" || len(dms) != 0 {
		t.Fatalf("sends = %+v, dms = %d", sends, len(dms))
	}
	e := sends[0].Msg.Embeds[0]
	// HolyArrs's words are data: no markdown, no mention, no line break.
	if e.Title != "Health warning" || e.Description != `qBittorrent \*cannot\* be reached @`+"​"+`everyone` || e.Color != colorBad || !e.Time.Equal(at) {
		t.Errorf("embed = %+v", e)
	}
	// Nothing waits after a flush.
	f.flush(ctx)
	if sends, _, _, _, _ := r.dc.snap(); len(sends) != 1 {
		t.Fatalf("%d posts after an empty flush", len(sends))
	}
}

func TestWordsFallBack(t *testing.T) {
	if got := words(core.Event{Subject: "Only a subject"}, 100, i18n.EN); got != "Only a subject" {
		t.Errorf("subject only: %q", got)
	}
	if got := words(core.Event{}, 100, i18n.EN); got != "HolyArrs gave no details." {
		t.Errorf("nothing: %q", got)
	}
	if got := words(core.Event{Text: strings.Repeat("x", 300)}, 200, i18n.EN); len([]rune(got)) != 200 {
		t.Errorf("long text is %d runes", len([]rune(got)))
	}
}

func TestSameAlertIsNotRepeated(t *testing.T) {
	r := newRig(onCfg())
	f := New(r.deps)
	if !f.take(failed("Dune 2160p: no seeders")) || f.take(failed("Dune 2160p: no seeders")) {
		t.Fatal("the same alert was taken twice, or not at all")
	}
	if !f.take(failed("Heat 1080p: no seeders")) {
		t.Fatal("a different alert was not taken")
	}
	// A recovery is not the warning it follows.
	broken := core.Event{Type: core.EventHealth, Kind: "health_broken", Text: "Downloader"}
	back := core.Event{Type: core.EventHealth, Kind: kindHealthRecovered, Text: "Downloader"}
	if !f.take(broken) || !f.take(back) {
		t.Fatal("a warning and its recovery were folded together")
	}
	r.clock.Add(repeatAfter)
	if !f.take(failed("Dune 2160p: no seeders")) {
		t.Fatal("the alert was not taken again after the quiet time")
	}
}

func TestBurstBecomesOneSummary(t *testing.T) {
	r := newRig(onCfg())
	f := New(r.deps)
	for i := 0; i < summaryLines+4; i++ {
		f.take(failed(fmt.Sprintf("Release %d", i)))
	}
	f.take(core.Event{Type: core.EventNeedsDecision, Text: "Dark needs a decision"})
	f.flush(context.Background())
	sends, _, _, _, _ := r.dc.snap()
	if len(sends) != 1 {
		t.Fatalf("%d posts, want one summary", len(sends))
	}
	e := sends[0].Msg.Embeds[0]
	if e.Title != "20 staff alerts" || e.Color != colorBad || strings.Count(e.Description, "• ") != summaryLines ||
		!strings.HasPrefix(e.Description, "• **Download failed** · Release 0\n") || !strings.HasSuffix(e.Description, "\nand 5 more") {
		t.Errorf("summary = %q\n%s", e.Title, e.Description)
	}

	// Up to batchMax alerts get a post each.
	r2 := newRig(onCfg())
	f2 := New(r2.deps)
	for i := 0; i < batchMax; i++ {
		f2.take(failed(fmt.Sprintf("Release %d", i)))
	}
	f2.flush(context.Background())
	if sends, _, _, _, _ := r2.dc.snap(); len(sends) != batchMax {
		t.Fatalf("%d posts, want %d", len(sends), batchMax)
	}
}

func TestPendingIsCapped(t *testing.T) {
	r := newRig(onCfg())
	f := New(r.deps)
	for i := 0; i < maxPending+30; i++ {
		f.take(failed(fmt.Sprintf("Release %d", i)))
	}
	if len(f.pending) != maxPending || f.dropped != 30 {
		t.Fatalf("pending %d dropped %d", len(f.pending), f.dropped)
	}
	f.flush(context.Background())
	sends, _, _, _, _ := r.dc.snap()
	if len(sends) != 1 || sends[0].Msg.Embeds[0].Title != "230 staff alerts" || !strings.HasSuffix(sends[0].Msg.Embeds[0].Description, "\nand 215 more") {
		t.Fatalf("sends = %+v", sends)
	}
	if len(f.seen) > maxSeen {
		t.Errorf("%d remembered alerts, cap %d", len(f.seen), maxSeen)
	}
}

func TestFailedPostDoesNotStopTheNext(t *testing.T) {
	r := newRig(onCfg())
	f := New(r.deps)
	r.dc.sendErr = errors.New("missing access")
	f.take(failed("A"))
	f.flush(context.Background())
	r.dc.sendErr = nil
	f.take(failed("B"))
	f.flush(context.Background())
	if sends, _, _, _, _ := r.dc.snap(); len(sends) != 1 || sends[0].Msg.Embeds[0].Description != "B" {
		t.Fatalf("sends = %+v", sends)
	}
}

func TestRunPostsAfterTheWindowAndOnShutdown(t *testing.T) {
	r := newRig(onCfg())
	f := New(r.deps)
	if f.Name() != "staff" || f.Commands() != nil {
		t.Fatal("name or commands")
	}
	f.window = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	r.ev.ch <- failed("A")
	r.ev.ch <- core.Event{Type: core.EventTitleAdded, TitleID: 3}
	if !waitFor(func() bool { s, _, _, _, _ := r.dc.snap(); return len(s) == 1 }) {
		t.Fatal("the alert was not posted after the window")
	}
	// One still waiting at shutdown is posted on the way out.
	f.window = time.Hour
	r.ev.ch <- failed("B")
	if !waitFor(func() bool { return len(r.ev.ch) == 0 }) {
		t.Fatal("event not consumed")
	}
	time.Sleep(2 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if sends, _, _, _, _ := r.dc.snap(); len(sends) != 2 {
		t.Fatalf("%d posts, want 2", len(sends))
	}
}

func TestOffWithoutAChannel(t *testing.T) {
	r := newRig(core.Config{})
	f := New(r.deps)
	if f.events != nil {
		t.Fatal("subscribed with no staff channel")
	}
	r.ev.ch <- failed("A")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	time.Sleep(3 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if sends, _, _, _, _ := r.dc.snap(); len(sends) != 0 {
		t.Fatal("posted with no staff channel")
	}
}
