package dashboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
	"github.com/NotCavnfox/holyarrs-discord/internal/i18n"
	"github.com/NotCavnfox/holyarrs-discord/internal/postergrid"
)

// tileCount is how many tile messages the dashboard keeps.
const tileCount = 5

func onCfg() core.Config {
	return core.Config{EnableDashboard: true, DashboardChannel: "chan", RefreshEvery: time.Hour}
}

func seed(r *rig) {
	now := r.clock.Now()
	r.ha.recent = []core.Title{
		{ID: 1, Name: "Old One", Year: 1999, Kind: core.KindMovie, AddedAt: now.Add(-48 * time.Hour), PosterURL: "https://img/old.jpg"},
		{ID: 2, Name: "New *One*", Year: 2024, Kind: core.KindShow, AddedAt: now.Add(-time.Hour), PosterURL: "https://img/new.jpg"},
	}
	r.ha.watched = []core.WatchedTitle{
		{Title: core.Title{ID: 2, Name: "New *One*", Year: 2024}, LastWatched: now.Add(-2 * time.Hour)},
		{Title: core.Title{ID: 1, Name: "Old One"}, LastWatched: now.Add(-time.Hour)},
		{Title: core.Title{ID: 3, Name: "Third"}},
	}
	r.ha.people = []core.PersonWatch{
		{UserID: "u2", UserName: "Bob", Plays: 9},
		{UserID: "u1", UserName: "Alice", Plays: 3},
		{UserID: "u1", UserName: "alice-on-jellyfin", Plays: 2}, // second account, same person
		{UserID: "", UserName: "Ghost", Plays: 20},
		{UserID: "u9", UserName: "Nolink", Plays: 2},
		{UserID: "u3", UserName: "Carol", Plays: 1},
		{UserID: "u4", UserName: "Idle", Plays: 0},
	}
	r.ha.upcoming = []core.CalendarItem{
		{Title: core.Title{ID: 5, Name: "Later"}, Label: "S01E02", Date: now.Add(72 * time.Hour)},
		{Title: core.Title{ID: 6, Name: "Soon"}, Date: now.Add(24 * time.Hour)},
		{Title: core.Title{ID: 7, Name: "Past"}, Date: now.Add(-72 * time.Hour)},
	}
	_ = r.links.Put(core.Link{DiscordID: "1001", UserID: "u1", UserName: "Alice", ShowWatching: true})
	_ = r.links.Put(core.Link{DiscordID: "1002", UserID: "u2", UserName: "Bob", ShowWatching: false})
	_ = r.links.Put(core.Link{DiscordID: "1003", UserID: "u3", UserName: "Carol", ShowWatching: true})
}

func byTitle(msgs []sentMsg) map[string]core.Embed {
	out := map[string]core.Embed{}
	for _, m := range msgs {
		out[m.Msg.Embeds[0].Title] = m.Msg.Embeds[0]
	}
	return out
}

func TestTilesContentAndPrivacy(t *testing.T) {
	r := newRig(onCfg())
	seed(r)
	f := New(r.deps)
	if err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	sends, edits, _, pins, _ := r.dc.snap()
	if len(sends) != tileCount || len(pins) != tileCount || len(edits) != 0 {
		t.Fatalf("sends=%d pins=%d edits=%d", len(sends), len(pins), len(edits))
	}
	tiles := byTitle(sends)

	added := tiles["Recently added"]
	if want := "1\\. **New \\*One\\*** (2024)\n2\\. **Old One** (1999)"; added.Description != want {
		t.Errorf("recently added = %q, want %q", added.Description, want)
	}
	if added.Thumbnail != "" || added.Image != "attachment://added.jpg" {
		t.Errorf("thumbnail %q image %q", added.Thumbnail, added.Image)
	}

	w := tiles["Recently watched"].Description
	wantW := fmt.Sprintf("**Old One** · <t:%d:R>\n**New \\*One\\*** (2024) · <t:%d:R>\n**Third**",
		r.clock.Now().Add(-time.Hour).Unix(), r.clock.Now().Add(-2*time.Hour).Unix())
	if w != wantW {
		t.Errorf("recently watched = %q, want %q", w, wantW)
	}

	// Alice (two accounts, 5 plays) and Carol opted in; Bob did not; Ghost has
	// no HolyArrs user; Nolink has no link; Idle has no plays.
	top := tiles["Top watchers"].Description
	if want := "1\\. <@1001> · 5 plays\n2\\. <@1003> · 1 play\nand 3 others, 31 plays"; top != want {
		t.Errorf("top watchers = %q, want %q", top, want)
	}
	for _, e := range []core.Embed{tiles["Recently watched"], tiles["Top watchers"]} {
		for _, name := range []string{"Alice", "alice", "Bob", "Ghost", "Nolink", "Carol", "Idle", "1002"} {
			if strings.Contains(e.Description, name) {
				t.Errorf("%s shows %q: %q", e.Title, name, e.Description)
			}
		}
	}

	up := tiles["Coming up"].Description
	wantUp := fmt.Sprintf("1\\. **Soon** · <t:%d:R>\n2\\. **Later** · S01E02 · <t:%d:R>",
		r.clock.Now().Add(24*time.Hour).Unix(), r.clock.Now().Add(72*time.Hour).Unix())
	if up != wantUp {
		t.Errorf("upcoming = %q, want %q", up, wantUp)
	}
	// Only the two poster tiles carry a picture.
	for _, m := range sends {
		e := m.Msg.Embeds[0]
		grid := e.Title == "Recently added" || e.Title == "Coming up"
		if (len(m.Msg.Files) == 1) != grid || (e.Image != "") != grid {
			t.Errorf("%s: files=%d image=%q", e.Title, len(m.Msg.Files), e.Image)
		}
	}
	for _, e := range tiles {
		if !e.Time.Equal(r.clock.Now()) || e.Footer != "Updated" {
			t.Errorf("tile %q: time %v footer %q", e.Title, e.Time, e.Footer)
		}
	}
}

func TestHashSkipsEdits(t *testing.T) {
	r := newRig(onCfg())
	seed(r)
	f := New(r.deps)
	ctx := context.Background()
	if err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	r.clock.Add(10 * time.Minute) // only the clock moves
	if err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	sends, edits, _, _, _ := r.dc.snap()
	if len(sends) != tileCount || len(edits) != 0 {
		t.Fatalf("unchanged content must not edit: sends=%d edits=%d", len(sends), len(edits))
	}

	r.ha.mu.Lock()
	r.ha.recent = append(r.ha.recent, core.Title{ID: 8, Name: "Brand New", AddedAt: r.clock.Now()})
	r.ha.mu.Unlock()
	if err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	sends, edits, _, _, _ = r.dc.snap()
	if len(sends) != tileCount || len(edits) != 1 || edits[0].ID != sends[0].ID {
		t.Fatalf("want exactly one edit of the added tile: sends=%d edits=%+v", len(sends), edits)
	}
	if !edits[0].Msg.Embeds[0].Time.Equal(r.clock.Now()) {
		t.Errorf("edited tile should carry the new time")
	}

	// A new process with the same store must not re-send or edit.
	f2 := New(r.deps)
	if err := f2.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	sends, edits, _, _, _ = r.dc.snap()
	if len(sends) != tileCount || len(edits) != 1 {
		t.Fatalf("after restart: sends=%d edits=%d", len(sends), len(edits))
	}
}

// ---- poster-grid tiles ----

func posterJPEG(t testing.TB, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 60, 90))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func artRef(id int) string { return fmt.Sprintf("/api/v1/artwork/p%d.jpg", id) }

// gridRig has n recently added titles, newest first, each with a stored
// poster, and no other tile content.
func gridRig(t testing.TB, n int) *rig {
	r := newRig(onCfg())
	r.ha.art = map[string][]byte{}
	r.ha.artErr = map[string]error{}
	for i := 1; i <= n; i++ {
		r.ha.recent = append(r.ha.recent, core.Title{ID: core.TitleID(i), Name: fmt.Sprintf("Title %d", i), Year: 2000 + i,
			AddedAt: r.clock.Now().Add(-time.Duration(i) * time.Hour), Artwork: artRef(i)})
		r.ha.art[artRef(i)] = posterJPEG(t, color.RGBA{0xc0, 0x30, 0x30, 0xff})
	}
	return r
}

// addedTile is the newest version of the Recently added tile.
func addedTile(t testing.TB, r *rig) sentMsg {
	t.Helper()
	sends, edits, _, _, _ := r.dc.snap()
	var out *sentMsg
	for _, list := range [][]sentMsg{sends, edits} {
		for i := range list {
			if list[i].Msg.Embeds[0].Title == "Recently added" {
				out = &list[i]
			}
		}
	}
	if out == nil {
		t.Fatal("no Recently added tile")
	}
	return *out
}

func gridImage(t testing.TB, m sentMsg) image.Image {
	t.Helper()
	if len(m.Msg.Files) != 1 {
		t.Fatalf("files = %d, want 1", len(m.Msg.Files))
	}
	f := m.Msg.Files[0]
	if f.Name != "added.jpg" || f.ContentType != "image/jpeg" || m.Msg.Embeds[0].Image != "attachment://added.jpg" {
		t.Fatalf("file %q %q, embed image %q", f.Name, f.ContentType, m.Msg.Embeds[0].Image)
	}
	if len(f.Data) > 1<<20 {
		t.Errorf("upload is %d bytes", len(f.Data))
	}
	img, err := jpeg.Decode(bytes.NewReader(f.Data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != postergrid.Width || b.Dy() != postergrid.Height {
		t.Fatalf("picture is %v", b)
	}
	return img
}

// cellIsPoster reports whether grid cell i (0 based) shows the red test poster.
func cellIsPoster(img image.Image, i int) bool {
	x := postergrid.Width/6 + (i%3)*postergrid.Width/3
	y := postergrid.Height/6 + (i/3)*postergrid.Height/3
	r, g, b, _ := img.At(x, y).RGBA()
	return r>>8 > 0x90 && g>>8 < 0x60 && b>>8 < 0x60
}

func TestGridTile(t *testing.T) {
	for _, n := range []int{1, 9, 12} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			r := gridRig(t, n)
			if err := New(r.deps).Refresh(context.Background()); err != nil {
				t.Fatal(err)
			}
			m := addedTile(t, r)
			img := gridImage(t, m)
			shown := min(n, gridCells)
			for i := 0; i < gridCells; i++ {
				if cellIsPoster(img, i) != (i < shown) {
					t.Errorf("cell %d: poster = %v", i, cellIsPoster(img, i))
				}
			}
			// The numbered list matches the grid: newest first, at most nine.
			lines := strings.Split(m.Msg.Embeds[0].Description, "\n")
			if len(lines) != shown {
				t.Fatalf("list has %d lines, want %d: %q", len(lines), shown, lines)
			}
			for i, l := range lines {
				if want := fmt.Sprintf("%d\\. **Title %d** (%d)", i+1, i+1, 2001+i); l != want {
					t.Errorf("line %d = %q, want %q", i, l, want)
				}
			}
			if got := r.ha.count("artwork"); got != shown {
				t.Errorf("%d poster reads, want %d", got, shown)
			}
		})
	}
}

func TestGridTileWithNothing(t *testing.T) {
	r := gridRig(t, 0)
	if err := New(r.deps).Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	sends, _, _, _, _ := r.dc.snap()
	for _, m := range sends {
		e := m.Msg.Embeds[0]
		if e.Title != "Recently added" && e.Title != "Coming up" {
			continue
		}
		if len(m.Msg.Files) != 0 || e.Image != "" || e.Description != "Nothing here yet." {
			t.Errorf("%s: files=%d image=%q description=%q", e.Title, len(m.Msg.Files), e.Image, e.Description)
		}
	}
	if r.ha.count("artwork") != 0 {
		t.Error("posters were read for an empty tile")
	}
}

func TestGridMissingPosters(t *testing.T) {
	r := gridRig(t, 5)
	r.ha.recent[1].Artwork = ""                                   // no stored poster
	delete(r.ha.art, artRef(3))                                   // stored, but gone
	r.ha.art[artRef(4)] = []byte("not a picture")                 // unusable
	r.ha.art[artRef(5)] = make([]byte, maxPosterBytes+1)          // over the size cap
	r.ha.recent[4].PosterURL = "https://image.tmdb.org/t/p/x.jpg" // never fetched: not a host we may reach
	f := New(r.deps)
	if err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	img := gridImage(t, addedTile(t, r))
	for i := 0; i < gridCells; i++ {
		if cellIsPoster(img, i) != (i == 0) {
			t.Errorf("cell %d: poster = %v", i, cellIsPoster(img, i))
		}
	}
	if got := r.ha.count("artwork"); got != 4 {
		t.Errorf("%d poster reads, want 4 (none for the title without one)", got)
	}
	// None of these will get better by asking again.
	if err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, edits, _, _, _ := r.dc.snap(); len(edits) != 0 || r.ha.count("artwork") != 4 {
		t.Errorf("edits=%d reads=%d after a second refresh", len(edits), r.ha.count("artwork"))
	}
}

func TestGridSharedPosterIsReadOnce(t *testing.T) {
	r := gridRig(t, 0)
	r.ha.art["/api/v1/artwork/show.jpg"] = posterJPEG(t, color.RGBA{0xc0, 0x30, 0x30, 0xff})
	for i := 1; i <= 12; i++ { // twelve episodes of one show
		r.ha.upcoming = append(r.ha.upcoming, core.CalendarItem{Label: fmt.Sprintf("S01E%02d", i), Date: r.clock.Now().Add(time.Duration(i) * 24 * time.Hour),
			Title: core.Title{ID: 4, Name: "The Show", Year: 2025, Artwork: "/api/v1/artwork/show.jpg"}})
	}
	if err := New(r.deps).Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.ha.count("artwork"); got != 1 {
		t.Errorf("%d poster reads, want 1", got)
	}
	sends, _, _, _, _ := r.dc.snap()
	up := byTitle(sends)["Coming up"]
	lines := strings.Split(up.Description, "\n")
	if len(lines) != gridCells || up.Image != "attachment://upcoming.jpg" ||
		lines[8] != fmt.Sprintf("9\\. **The Show** (2025) · S01E09 · <t:%d:R>", r.clock.Now().Add(9*24*time.Hour).Unix()) {
		t.Errorf("coming up: image %q, lines %q", up.Image, lines)
	}
}

func TestGridSkipsWhenUnchanged(t *testing.T) {
	r := gridRig(t, 9)
	f := New(r.deps)
	ctx := context.Background()
	if err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	reads := r.ha.count("artwork")
	r.clock.Add(10 * time.Minute)
	for _, ft := range []*Feature{f, New(r.deps)} { // the same process, then a restart
		if err := ft.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sends, edits, _, _, _ := r.dc.snap()
	if len(sends) != tileCount || len(edits) != 0 || r.ha.count("artwork") != reads {
		t.Fatalf("unchanged: sends=%d edits=%d poster reads %d -> %d", len(sends), len(edits), reads, r.ha.count("artwork"))
	}

	// A new poster for the same title is a change, with the text the same.
	r.ha.mu.Lock()
	r.ha.recent[2].Artwork = "/api/v1/artwork/fresh.jpg"
	r.ha.art["/api/v1/artwork/fresh.jpg"] = posterJPEG(t, color.RGBA{0xc0, 0x30, 0x30, 0xff})
	r.ha.mu.Unlock()
	if err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	sends, edits, _, _, _ = r.dc.snap()
	if len(sends) != tileCount || len(edits) != 1 || edits[0].ID != sends[0].ID {
		t.Fatalf("want one edit of the added tile: sends=%d edits=%d", len(sends), len(edits))
	}
	// The edit carries exactly one picture; the adapter drops the old one.
	if len(edits[0].Msg.Files) != 1 || edits[0].Msg.Files[0].Name != "added.jpg" {
		t.Errorf("edit files = %+v", len(edits[0].Msg.Files))
	}
}

func TestGridRetriesFailedPosterReads(t *testing.T) {
	r := gridRig(t, 3)
	r.ha.artErr[artRef(2)] = errors.New("holyarrs is busy")
	f := New(r.deps)
	ctx := context.Background()
	if err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	img := gridImage(t, addedTile(t, r))
	if !cellIsPoster(img, 0) || cellIsPoster(img, 1) || !cellIsPoster(img, 2) {
		t.Fatal("want the failed poster as a title cell and the others drawn")
	}
	// It is tried again on later refreshes, a few times and no more.
	for i := 0; i < posterRetries+3; i++ {
		if err := f.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	_, edits, _, _, _ := r.dc.snap()
	if len(edits) != posterRetries-1 {
		t.Fatalf("%d edits while the read keeps failing, want %d", len(edits), posterRetries-1)
	}

	// When the read works on a retry, the tile is redrawn once and left alone.
	r2 := gridRig(t, 3)
	r2.ha.artErr[artRef(2)] = errors.New("holyarrs is busy")
	f2 := New(r2.deps)
	if err := f2.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	r2.ha.mu.Lock()
	delete(r2.ha.artErr, artRef(2))
	r2.ha.mu.Unlock()
	for i := 0; i < 3; i++ {
		if err := f2.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, edits, _, _, _ := r2.dc.snap(); len(edits) != 1 || !cellIsPoster(gridImage(t, edits[0]), 1) {
		t.Fatalf("%d edits after the read recovered, want 1 with the poster", len(edits))
	}
}

func TestGridWithoutArtworkPermission(t *testing.T) {
	r := gridRig(t, 2)
	for i := 1; i <= 2; i++ {
		r.ha.artErr[artRef(i)] = fmt.Errorf("no permission: %w", core.ErrForbidden)
	}
	f := New(r.deps)
	for i := 0; i < 3; i++ {
		if err := f.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	// Title cells, and no retry: only the owner can change this.
	img := gridImage(t, addedTile(t, r))
	if cellIsPoster(img, 0) || cellIsPoster(img, 1) {
		t.Error("posters drawn without the permission")
	}
	if _, edits, _, _, _ := r.dc.snap(); len(edits) != 0 || r.ha.count("artwork") != 2 {
		t.Errorf("edits=%d reads=%d", len(edits), r.ha.count("artwork"))
	}
}

func TestGridReadsAreBounded(t *testing.T) {
	r := gridRig(t, 9)
	var mu sync.Mutex
	now, peak := 0, 0
	r.deps.HA = &slowArt{fakeHA: r.ha, enter: func() {
		mu.Lock()
		now++
		peak = max(peak, now)
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		now--
		mu.Unlock()
	}}
	if err := New(r.deps).Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if peak < 1 || peak > posterFetchers {
		t.Errorf("%d poster reads at once, want at most %d", peak, posterFetchers)
	}
}

type slowArt struct {
	*fakeHA
	enter func()
}

func (s *slowArt) Artwork(ctx context.Context, ref string) ([]byte, string, error) {
	s.enter()
	return s.fakeHA.Artwork(ctx, ref)
}

func TestRecreateWhenMessageDeleted(t *testing.T) {
	r := newRig(onCfg())
	seed(r)
	f := New(r.deps)
	ctx := context.Background()
	if err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	sends, _, _, _, _ := r.dc.snap()
	gone := sends[3].ID // the Coming up tile
	r.dc.mu.Lock()
	r.dc.editErr[gone] = fmt.Errorf("wrapped: %w", core.ErrNotFound)
	r.dc.mu.Unlock()
	r.ha.mu.Lock()
	r.ha.upcoming = r.ha.upcoming[:1]
	r.ha.mu.Unlock()

	if err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	sends, edits, _, pins, _ := r.dc.snap()
	if len(sends) != tileCount+1 || len(pins) != tileCount+1 || len(edits) != 0 {
		t.Fatalf("sends=%d pins=%d edits=%d", len(sends), len(pins), len(edits))
	}
	if pins[tileCount] != sends[tileCount].ID || sends[tileCount].Msg.Embeds[0].Title != "Coming up" {
		t.Fatalf("new tile not pinned: %+v", sends[tileCount])
	}
	var doc tilesDoc
	_ = r.store.Load(storeDoc, &doc)
	if doc.Tiles[tileUpcoming].MessageID != sends[tileCount].ID {
		t.Fatalf("state not updated: %+v", doc.Tiles)
	}
}

func TestOneTileFailingDoesNotStopOthers(t *testing.T) {
	cases := []struct {
		name    string
		breakIt func(r *rig)
		want    []string
	}{
		{"upcoming", func(r *rig) { r.ha.upcomingErr = errors.New("boom") }, []string{"Recently added", "Recently watched", "Top watchers", "Leaving soon"}},
		{"added", func(r *rig) { r.ha.recentErr = errors.New("boom") }, []string{"Recently watched", "Top watchers", "Coming up", "Leaving soon"}},
		{"watched", func(r *rig) { r.ha.watchedErr = errors.New("boom") }, []string{"Recently added", "Top watchers", "Coming up", "Leaving soon"}},
		{"people", func(r *rig) { r.ha.peopleErr = errors.New("boom") }, []string{"Recently added", "Recently watched", "Coming up", "Leaving soon"}},
		{"leaving", func(r *rig) { r.ha.leavingErr = errors.New("boom") }, []string{"Recently added", "Recently watched", "Top watchers", "Coming up"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(onCfg())
			seed(r)
			c.breakIt(r)
			f := New(r.deps)
			if err := f.Refresh(context.Background()); err == nil {
				t.Fatal("want an error reported")
			}
			sends, _, _, _, _ := r.dc.snap()
			got := byTitle(sends)
			if len(got) != len(c.want) {
				t.Fatalf("got %d tiles, want %v", len(got), c.want)
			}
			for _, w := range c.want {
				if _, ok := got[w]; !ok {
					t.Errorf("missing tile %q", w)
				}
			}
			if r.ha.count("watched") != 1 || r.ha.count("people") != 1 {
				t.Errorf("fetches: watched %d, people %d, want 1 each", r.ha.count("watched"), r.ha.count("people"))
			}
		})
	}
}

func TestLimits(t *testing.T) {
	r := newRig(onCfg())
	long := strings.Repeat("*_x", 400)
	for i := 0; i < 30; i++ {
		r.ha.recent = append(r.ha.recent, core.Title{ID: core.TitleID(i + 1), Name: long, Year: 2000 + i})
		r.ha.watched = append(r.ha.watched, core.WatchedTitle{
			Title: core.Title{ID: core.TitleID(i + 1), Name: long}, LastWatched: r.clock.Now().Add(-time.Duration(i) * time.Minute),
		})
		u := core.UserID(fmt.Sprintf("u%d", i))
		r.ha.people = append(r.ha.people, core.PersonWatch{UserID: u, UserName: long, Plays: i + 1})
		_ = r.links.Put(core.Link{DiscordID: fmt.Sprintf("%d", 5000+i), UserID: u, ShowWatching: true})
	}
	if err := New(r.deps).Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	sends, _, _, _, _ := r.dc.snap()
	for _, s := range sends {
		e := s.Msg.Embeds[0]
		if n := utf8.RuneCountInString(e.Description); n > maxEmbedDesc {
			t.Errorf("%s: description %d runes", e.Title, n)
		}
		rows := tileRows
		if e.Title == "Top watchers" {
			rows++ // the closing "and N others" line
		}
		if n := strings.Count(e.Description, "\n") + 1; n > rows {
			t.Errorf("%s: %d rows", e.Title, n)
		}
		if !strings.Contains(e.Description, "…") && strings.HasPrefix(e.Title, "Recently") {
			t.Errorf("%s: long names should be cut with an ellipsis", e.Title)
		}
		if e.Title == "Top watchers" {
			// Ranked by plays: the ten busiest are named, the other twenty folded.
			if !strings.HasPrefix(e.Description, "1\\. <@5029> · 30 plays\n2\\. <@5028> · 29 plays\n") ||
				!strings.HasSuffix(e.Description, "\n10\\. <@5020> · 21 plays\nand 20 others, 210 plays") {
				t.Errorf("top watchers = %q", e.Description)
			}
		}
	}
}

func TestWatchTilesWhenEmptyOrPrivate(t *testing.T) {
	links := &fakeLinks{}
	_ = links.Put(core.Link{DiscordID: "1001", UserID: "u1", ShowWatching: true})
	_ = links.Put(core.Link{DiscordID: "not-an-id", UserID: "u5", ShowWatching: true})
	cases := []struct {
		name   string
		people []core.PersonWatch
		want   string
	}{
		{"nobody", nil, "Nothing yet"},
		{"no plays", []core.PersonWatch{{UserID: "u1"}}, "Nothing yet"},
		{"one hidden", []core.PersonWatch{{UserID: "u2", UserName: "Bob", Plays: 1}}, "1 person"},
		{"all hidden", []core.PersonWatch{{UserName: "Ghost", Plays: 4}, {UserID: "u2", UserName: "Bob", Plays: 1}}, "2 people"},
		{"one shown, one hidden", []core.PersonWatch{{UserID: "u2", UserName: "Bob", Plays: 7}, {UserID: "u1", UserName: "Alice", Plays: 2}},
			"1\\. <@1001> · 2 plays\nand 1 other"},
		{"one shown, two hidden", []core.PersonWatch{{UserID: "u2", UserName: "Bob", Plays: 7}, {UserName: "Ghost", Plays: 4},
			{UserID: "u1", UserName: "Alice", Plays: 2}}, "1\\. <@1001> · 2 plays\nand 2 others"},
		{"one shown, three hidden", []core.PersonWatch{{UserID: "u2", UserName: "Bob", Plays: 7}, {UserName: "Ghost", Plays: 4},
			{UserName: "Ghost2", Plays: 1}, {UserID: "u1", UserName: "Alice", Plays: 2}}, "1\\. <@1001> · 2 plays\nand 3 others, 12 plays"},
		{"three hidden, nobody shown", []core.PersonWatch{{UserID: "u2", Plays: 7}, {UserName: "Ghost", Plays: 4}, {UserName: "Ghost2", Plays: 1}},
			"3 people, 12 plays"},
		{"only shown", []core.PersonWatch{{UserID: "u1", UserName: "Alice", Plays: 2}}, "1\\. <@1001> · 2 plays"},
		{"odd discord id is never a mention", []core.PersonWatch{{UserID: "u5", UserName: "Eve", Plays: 2}}, "1 person"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := renderTop(c.people, links, i18n.EN).Description; got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
	if got := renderTop([]core.PersonWatch{{UserID: "u1", Plays: 2}}, nil, i18n.EN).Description; got != "1 person" {
		t.Errorf("nil links: %q", got)
	}
	if got := renderWatched(nil, i18n.EN); got.Title != "Recently watched" || got.Description != "Nothing yet" {
		t.Errorf("empty recently watched = %+v", got)
	}
}

func TestTextHelpers(t *testing.T) {
	trunc := []struct {
		in   string
		n    int
		want string
	}{
		{"hello", 10, "hello"}, {"hello", 5, "hello"}, {"hello", 4, "hel…"},
		{"héllo wörld", 6, "héllo…"}, {"x", 0, ""}, {`ab\cd`, 4, "ab…"},
	}
	for _, c := range trunc {
		if got := truncate(c.in, c.n); got != c.want {
			t.Errorf("truncate(%q,%d)=%q want %q", c.in, c.n, got, c.want)
		}
	}
	esc := []struct{ in, want string }{
		{"a*b_c", `a\*b\_c`}, {"@everyone", "@​everyone"}, {"<@123>", `\<@` + "​" + `123\>`},
		{"line\none", "line one"}, {"[x](http://y)", `\[x\]\(http://y\)`},
	}
	for _, c := range esc {
		if got := escapeMD(c.in); got != c.want {
			t.Errorf("escapeMD(%q)=%q want %q", c.in, got, c.want)
		}
	}
	e := core.Embed{Title: strings.Repeat("t", 300), Description: strings.Repeat("d", 5000), Footer: "f"}
	for i := 0; i < 30; i++ {
		e.Fields = append(e.Fields, core.Field{Name: strings.Repeat("n", 300), Value: strings.Repeat("v", 2000)})
	}
	c := clampEmbed(e)
	total := utf8.RuneCountInString(c.Title) + utf8.RuneCountInString(c.Description) + utf8.RuneCountInString(c.Footer)
	for _, f := range c.Fields {
		total += utf8.RuneCountInString(f.Name) + utf8.RuneCountInString(f.Value)
		if utf8.RuneCountInString(f.Value) > maxFieldValue || utf8.RuneCountInString(f.Name) > maxFieldName {
			t.Errorf("field over limit")
		}
	}
	if utf8.RuneCountInString(c.Title) != maxEmbedTitle || utf8.RuneCountInString(c.Description) > maxEmbedDesc ||
		len(c.Fields) > maxFields || total > maxEmbedTotal {
		t.Errorf("clamp: title=%d desc=%d fields=%d total=%d", utf8.RuneCountInString(c.Title),
			utf8.RuneCountInString(c.Description), len(c.Fields), total)
	}
	lines := []string{strings.Repeat("a", 10), strings.Repeat("b", 10), strings.Repeat("c", 10)}
	if got := joinLines(lines, 25); got != lines[0]+"\n"+lines[1]+"\n…" {
		t.Errorf("joinLines = %q", got)
	}
	if got := joinLines(lines, 32); got != strings.Join(lines, "\n") {
		t.Errorf("joinLines full = %q", got)
	}
}

func TestRunDisabledWaits(t *testing.T) {
	for _, cfg := range []core.Config{
		{EnableDashboard: false, DashboardChannel: "chan"},
		{EnableDashboard: true, DashboardChannel: ""},
	} {
		r := newRig(cfg)
		seed(r)
		f := New(r.deps)
		if len(f.Commands()) != 0 {
			t.Errorf("no commands when off")
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- f.Run(ctx) }()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if sends, _, _, _, _ := r.dc.snap(); len(sends) != 0 {
			t.Errorf("disabled dashboard sent %d messages", len(sends))
		}
	}
}

func TestRunDebouncedEventRefresh(t *testing.T) {
	r := newRig(onCfg())
	seed(r)
	f := New(r.deps)
	f.debounce = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	if !waitFor(func() bool { s, _, _, _, _ := r.dc.snap(); return len(s) == tileCount }) {
		t.Fatal("initial tiles not sent")
	}
	r.ha.mu.Lock()
	r.ha.recent = append(r.ha.recent, core.Title{ID: 9, Name: "Event Title", AddedAt: r.clock.Now()})
	r.ha.mu.Unlock()
	r.ev.ch <- core.Event{Type: core.EventOther} // ignored
	for i := 0; i < 5; i++ {
		r.ev.ch <- core.Event{Type: core.EventTitleAdded, TitleID: 9}
	}
	if !waitFor(func() bool { _, e, _, _, _ := r.dc.snap(); return len(e) == 1 }) {
		t.Fatal("event did not cause a refresh")
	}
	time.Sleep(15 * time.Millisecond)
	if _, e, _, _, _ := r.dc.snap(); len(e) != 1 {
		t.Fatalf("burst of events caused %d edits, want 1", len(e))
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRefreshCommand(t *testing.T) {
	r := newRig(onCfg())
	seed(r)
	f := New(r.deps)
	cmds := f.Commands()
	if len(cmds) != 1 || cmds[0].Name != "dashboard" || !cmds[0].AdminOnly || len(cmds[0].Sub) != 1 ||
		cmds[0].Sub[0].Name != "refresh" || !cmds[0].Sub[0].AdminOnly {
		t.Fatalf("commands = %+v", cmds)
	}
	h := cmds[0].Sub[0].Handle
	if err := h(context.Background(), &core.Interaction{UserID: "x", IsAdmin: false}); err != nil {
		t.Fatal(err)
	}
	if s, _, _, _, _ := r.dc.snap(); len(s) != 0 {
		t.Fatal("non-admin must not refresh")
	}
	if rp := r.dc.lastReply(); rp.Kind != "respond" || !rp.Ephemeral {
		t.Fatalf("reply = %+v", rp)
	}
	if err := h(context.Background(), &core.Interaction{UserID: "x", IsAdmin: true}); err != nil {
		t.Fatal(err)
	}
	if s, _, _, _, _ := r.dc.snap(); len(s) != tileCount {
		t.Fatalf("admin refresh sent %d", len(s))
	}
	if rp := r.dc.lastReply(); rp.Kind != "followup" || !rp.Ephemeral {
		t.Fatalf("reply = %+v", rp)
	}
}

// The dashboard subscribes when it is built, so events published before Run
// starts are waiting for it.
func TestSubscribesInNew(t *testing.T) {
	r := newRig(onCfg())
	seed(r)
	ev := &countingEvents{ch: make(chan core.Event, 8)}
	r.deps.Events = ev
	f := New(r.deps)
	if got := ev.names(); len(got) != 1 || got[0] != "dashboard" {
		t.Fatalf("subscriptions after New = %v", got)
	}
	f.debounce = 5 * time.Millisecond
	r.ha.mu.Lock()
	r.ha.recent = append(r.ha.recent, core.Title{ID: 9, Name: "Early Title", AddedAt: r.clock.Now()})
	r.ha.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	if !waitFor(func() bool { s, _, _, _, _ := r.dc.snap(); return len(s) == tileCount }) {
		t.Fatal("initial tiles not sent")
	}
	if got := ev.names(); len(got) != 1 {
		t.Fatalf("Run subscribed again: %v", got)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// A disabled dashboard must not hold a channel nobody reads.
	ev2 := &countingEvents{ch: make(chan core.Event, 1)}
	off := newRig(core.Config{DashboardChannel: "chan"})
	off.deps.Events = ev2
	New(off.deps)
	if got := ev2.names(); len(got) != 0 {
		t.Fatalf("disabled dashboard subscribed: %v", got)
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

// A tile deleted in Discord whose content did not change is not looked at by
// the timed refresh (it makes no Discord call for an unchanged tile), but
// /dashboard refresh draws every tile again and so puts it back.
func TestManualRefreshRecreatesDeletedTile(t *testing.T) {
	r := gridRig(t, 2)
	f := New(r.deps)
	ctx := context.Background()
	if err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	sends, _, _, _, _ := r.dc.snap()
	if len(sends) != tileCount {
		t.Fatalf("sends = %d", len(sends))
	}
	gone := sends[0].ID // the Recently added tile, with its poster grid
	r.dc.mu.Lock()
	r.dc.editErr[gone] = fmt.Errorf("wrapped: %w", core.ErrNotFound)
	r.dc.mu.Unlock()

	if err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if sends, edits, _, _, _ := r.dc.snap(); len(sends) != tileCount || len(edits) != 0 {
		t.Fatalf("unchanged timed refresh: sends=%d edits=%d", len(sends), len(edits))
	}

	h := f.Commands()[0].Sub[0].Handle
	if err := h(ctx, &core.Interaction{UserID: "x", IsAdmin: true}); err != nil {
		t.Fatal(err)
	}
	sends, edits, _, pins, _ := r.dc.snap()
	if len(sends) != tileCount+1 || len(edits) != tileCount-1 || len(pins) != tileCount+1 {
		t.Fatalf("manual refresh: sends=%d edits=%d pins=%d, want %d, %d, %d", len(sends), len(edits), len(pins), tileCount+1, tileCount-1, tileCount+1)
	}
	if sends[tileCount].Msg.Embeds[0].Title != "Recently added" || pins[tileCount] != sends[tileCount].ID {
		t.Fatalf("new tile: %+v", sends[tileCount].Msg.Embeds[0])
	}
	if img := gridImage(t, sends[tileCount]); !cellIsPoster(img, 0) || !cellIsPoster(img, 1) {
		t.Error("the new tile has no posters")
	}
	// The grid is drawn from the full-size posters; the small copies are
	// only for a poster too large to use.
	if r.ha.count("artwork") != 4 || r.ha.count("artwork-small") != 0 {
		t.Errorf("full-size poster reads = %d, small reads = %d", r.ha.count("artwork"), r.ha.count("artwork-small"))
	}
	if rp := r.dc.lastReply(); rp.Kind != "followup" || rp.Msg.Content != "Dashboard refreshed." {
		t.Fatalf("reply = %+v", rp)
	}
	var doc tilesDoc
	_ = r.store.Load(storeDoc, &doc)
	if doc.Tiles[tileAdded].MessageID != sends[tileCount].ID {
		t.Fatalf("state not updated: %+v", doc.Tiles[tileAdded])
	}
}

// Turning show_watching off, or unlinking, reaches the dashboard as a link
// event: the name leaves Top watchers without waiting for the timer.
func TestRunRefreshesOnLinkEvents(t *testing.T) {
	for _, typ := range []core.EventType{core.EventLinkChanged, core.EventLinkRemoved} {
		t.Run(string(typ), func(t *testing.T) {
			r := newRig(onCfg())
			seed(r)
			f := New(r.deps)
			f.debounce = 5 * time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- f.Run(ctx) }()
			if !waitFor(func() bool { s, _, _, _, _ := r.dc.snap(); return len(s) == tileCount }) {
				t.Fatal("initial tiles not sent")
			}
			sends, _, _, _, _ := r.dc.snap()
			if top := byTitle(sends)["Top watchers"].Description; !strings.Contains(top, "<@1001>") {
				t.Fatalf("seed: %q", top)
			}
			if typ == core.EventLinkRemoved {
				_ = r.links.Remove("1001")
			} else {
				_ = r.links.Put(core.Link{DiscordID: "1001", UserID: "u1", UserName: "Alice", ShowWatching: false})
			}
			r.ev.ch <- core.Event{Type: typ, Member: "1001"}
			if !waitFor(func() bool { _, e, _, _, _ := r.dc.snap(); return len(e) == 1 }) {
				t.Fatal("link event did not cause a refresh")
			}
			_, edits, _, _, _ := r.dc.snap()
			if e := edits[0].Msg.Embeds[0]; e.Title != "Top watchers" || strings.Contains(e.Description, "1001") {
				t.Fatalf("edit = %q %q", e.Title, e.Description)
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// bigPNG is a picture with more pixels than the grid decodes, small in
// bytes: 4000x2500 is 10 million pixels.
func bigPNG(t testing.TB) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 4000, 2500))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestGridFallsBackToSmallPosters(t *testing.T) {
	r := gridRig(t, 5)
	small := posterJPEG(t, color.RGBA{0xc0, 0x30, 0x30, 0xff})
	r.ha.small = map[string][]byte{}
	r.ha.smallErr = map[string]error{}
	// 1: too many bytes at full size. 2: too many pixels. Both have a small copy.
	r.ha.artErr[artRef(1)] = fmt.Errorf("read: %w", core.ErrTooLarge)
	r.ha.art[artRef(2)] = bigPNG(t)
	r.ha.small[artRef(1)], r.ha.small[artRef(2)] = small, small
	// 3: too large at both sizes. 4: not a picture at either size.
	r.ha.artErr[artRef(3)] = fmt.Errorf("read: %w", core.ErrTooLarge)
	r.ha.smallErr[artRef(3)] = fmt.Errorf("read: %w", core.ErrTooLarge)
	r.ha.art[artRef(4)] = []byte("not a picture")
	r.ha.small[artRef(4)] = []byte("not a picture")
	// 5 is fine at full size.
	f := New(r.deps)
	for i := 0; i < 3; i++ {
		if err := f.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	img := gridImage(t, addedTile(t, r))
	for i, want := range []bool{true, true, false, false, true} {
		if got := cellIsPoster(img, i); got != want {
			t.Errorf("cell %d shows a poster: %v, want %v", i+1, got, want)
		}
	}
	// One pass: none of these is tried again, and the tile is not edited.
	if full, sm := r.ha.count("artwork"), r.ha.count("artwork-small"); full != 5 || sm != 4 {
		t.Errorf("full-size reads = %d, small reads = %d, want 5 and 4", full, sm)
	}
	if _, edits, _, _, _ := r.dc.snap(); len(edits) != 0 {
		t.Errorf("%d edits, want none", len(edits))
	}
}

// A missing or forbidden full-size poster is not asked for again at the
// small size: the answer would be the same.
func TestGridNoSmallReadForMissingPoster(t *testing.T) {
	r := gridRig(t, 3)
	delete(r.ha.art, artRef(1))
	r.ha.artErr[artRef(2)] = fmt.Errorf("no permission: %w", core.ErrForbidden)
	r.ha.artErr[artRef(3)] = errors.New("connection reset")
	if err := New(r.deps).Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.ha.count("artwork-small"); got != 0 {
		t.Errorf("%d small reads, want none", got)
	}
}

// A tile drawn by an older version is drawn once more after the update, even
// though what it shows did not change.
func TestGridRedrawnAfterDrawingChange(t *testing.T) {
	// What 1.0 hashed: the message and the grid, no drawing number.
	if hashTile(core.Message{}, nil) != hashOld(core.Message{}, nil) {
		t.Error("a text tile's hash changed: every text tile would be edited after the update")
	}
	if g := []gridItem{{ID: 1, Title: "T"}}; hashTile(core.Message{}, g) == hashOld(core.Message{}, g) {
		t.Error("a grid tile's hash did not change: old soft grids would stay")
	}
}

func hashOld(m core.Message, grid []gridItem) string {
	b, _ := json.Marshal(struct {
		Msg  core.Message
		Grid []gridItem
	}{m, grid})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// HolyArrs sends a release with no time (movies, albums) as midnight UTC of
// its day. Such a day stays on the tile until it is over everywhere and
// shows as a date, not as "in 5 hours" or "9 hours ago".
func TestUpcomingDayOnlyReleases(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC) // 10:00 in New York
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	cs := []core.CalendarItem{
		{Title: core.Title{ID: 1, Name: "Today", Kind: core.KindMovie}, Date: day(3)},
		{Title: core.Title{ID: 2, Name: "Yesterday", Kind: core.KindMovie}, Date: day(2)},
		{Title: core.Title{ID: 3, Name: "Album", Kind: core.KindAlbum}, Label: "Hey What", Date: day(5)},
		// An episode with an air time: still shown as a time, and gone 12 hours on.
		{Title: core.Title{ID: 4, Name: "Aired", Kind: core.KindShow}, Label: "S01E01", Date: now.Add(-13 * time.Hour)},
		{Title: core.Title{ID: 5, Name: "Tonight", Kind: core.KindShow}, Label: "S01E02", Date: day(4)},
	}
	e, grid := renderUpcoming(cs, now, i18n.EN)
	// A date is drawn from noon UTC, so it reads as the same day from UTC-11 to UTC+11.
	want := fmt.Sprintf("1\\. **Today** · <t:%d:D>\n2\\. **Tonight** · S01E02 · <t:%d:R>\n3\\. **Album** · Hey What · <t:%d:D>",
		day(3).Add(12*time.Hour).Unix(), day(4).Unix(), day(5).Add(12*time.Hour).Unix())
	if e.Description != want || len(grid) != 3 {
		t.Errorf("coming up:\n%s\nwant:\n%s", e.Description, want)
	}
	// At 01:00 in New York on the 3rd it is still the 2nd there.
	if e, _ := renderUpcoming(cs[1:2], day(3).Add(6*time.Hour), i18n.EN); !strings.Contains(e.Description, "Yesterday") {
		t.Errorf("a day dropped before it was over in America: %q", e.Description)
	}
}

// HolyArrs says whether a date has a time ("timed"). An episode with no air
// time is a day like a movie's, and a release that has its time keeps it even
// at midnight UTC. The kind-based guess is only for a HolyArrs that does not
// say.
func TestUpcomingTimedFlag(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	cs := []core.CalendarItem{
		// Aired "yesterday" by its day: still listed, as a date, until the day is over everywhere.
		{Title: core.Title{ID: 1, Name: "No Time", Kind: core.KindShow}, Label: "S01E01", Date: day(3), Timing: core.TimingDay},
		// A movie premiere with a real time at midnight UTC: a time.
		{Title: core.Title{ID: 2, Name: "Premiere", Kind: core.KindMovie}, Date: day(4), Timing: core.TimingExact},
		// An episode with a real air time at midnight UTC: a time, as before.
		{Title: core.Title{ID: 3, Name: "Late Show", Kind: core.KindShow}, Label: "S01E02", Date: day(5), Timing: core.TimingExact},
	}
	e, _ := renderUpcoming(cs, now, i18n.EN)
	want := fmt.Sprintf("1\\. **No Time** · S01E01 · <t:%d:D>\n2\\. **Premiere** · <t:%d:R>\n3\\. **Late Show** · S01E02 · <t:%d:R>",
		day(3).Add(12*time.Hour).Unix(), day(4).Unix(), day(5).Unix())
	if e.Description != want {
		t.Errorf("coming up:\n%s\nwant:\n%s", e.Description, want)
	}
	// The day-only episode stays until its day is over in America (36 hours on).
	if e, _ := renderUpcoming(cs[:1], day(3).Add(35*time.Hour), i18n.EN); !strings.Contains(e.Description, "No Time") {
		t.Errorf("a day-only episode dropped before its day was over: %q", e.Description)
	}
	if e, _ := renderUpcoming(cs[:1], day(3).Add(36*time.Hour), i18n.EN); strings.Contains(e.Description, "No Time") {
		t.Errorf("a day-only episode kept after its day: %q", e.Description)
	}
}

// A season dropped in one day takes one cell, not all nine.
func TestUpcomingCollapsesASeasonDrop(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	drop := now.Add(16 * time.Hour) // the 4th, 07:00 UTC
	show := core.Title{ID: 4, Name: "The Show", Kind: core.KindShow, Artwork: "/api/v1/artwork/show.jpg"}
	var cs []core.CalendarItem
	for i := 8; i >= 1; i-- { // out of order on purpose
		cs = append(cs, core.CalendarItem{Title: show, Label: fmt.Sprintf("S02E%02d · Part %d", i, i), Date: drop})
	}
	other := core.Title{ID: 5, Name: "Other", Kind: core.KindShow}
	cs = append(cs,
		core.CalendarItem{Title: other, Label: "S01E01", Date: drop.Add(time.Hour)},
		core.CalendarItem{Title: other, Label: "S01E03", Date: drop.Add(2 * time.Hour)},
		core.CalendarItem{Title: other, Label: "S01E04", Date: drop.Add(24 * time.Hour)}, // the next day: its own cell
		core.CalendarItem{Title: core.Title{ID: 6, Name: "Film", Kind: core.KindMovie}, Date: drop},
	)
	e, grid := renderUpcoming(cs, now, i18n.EN)
	want := fmt.Sprintf("1\\. **The Show** · S02E01–E08 · <t:%[1]d:R>\n2\\. **Film** · <t:%[1]d:R>\n"+
		"3\\. **Other** · 2 episodes · <t:%[2]d:R>\n4\\. **Other** · S01E04 · <t:%[3]d:R>",
		drop.Unix(), drop.Add(time.Hour).Unix(), drop.Add(24*time.Hour).Unix())
	if e.Description != want {
		t.Errorf("coming up:\n%s\nwant:\n%s", e.Description, want)
	}
	if len(grid) != 4 || grid[0].ID != 4 || grid[1].ID != 6 || grid[2].ID != 5 || grid[3].ID != 5 {
		t.Errorf("grid = %+v", grid)
	}
}

// ---- Leaving soon ----

// Leaving soon lists what clean-up rules will remove, soonest first, with
// when each title goes, and says how many more there are past ten.
func TestLeavingSoonTile(t *testing.T) {
	r := newRig(onCfg())
	now := r.clock.Now()
	for i := 12; i >= 1; i-- { // latest first on purpose
		r.ha.leaving = append(r.ha.leaving, core.LeavingTitle{
			Title:    core.Title{ID: core.TitleID(i), Name: fmt.Sprintf("Title %d", i), Kind: core.KindMovie},
			LeavesAt: now.Add(time.Duration(i) * 24 * time.Hour)})
	}
	r.ha.leaving[11].Title.Name, r.ha.leaving[11].Title.Year = "*Bold* _one_", 1999
	if err := New(r.deps).Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	sends, _, _, _, _ := r.dc.snap()
	if len(sends) != tileCount || sends[tileCount-1].Msg.Embeds[0].Title != "Leaving soon" {
		t.Fatalf("want the Leaving soon tile last of %d, got %d", tileCount, len(sends))
	}
	m := sends[tileCount-1].Msg
	lines := strings.Split(m.Embeds[0].Description, "\n")
	if len(lines) != 11 || lines[10] != "and 2 more" {
		t.Fatalf("lines:\n%s", m.Embeds[0].Description)
	}
	if want := fmt.Sprintf("**\\*Bold\\* \\_one\\_** (1999) · <t:%d:R>", now.Add(24*time.Hour).Unix()); lines[0] != want {
		t.Errorf("first line %q, want %q", lines[0], want)
	}
	if want := fmt.Sprintf("**Title 10** · <t:%d:R>", now.Add(240*time.Hour).Unix()); lines[9] != want {
		t.Errorf("tenth line %q, want %q", lines[9], want)
	}
	if len(m.Files) != 0 || m.Embeds[0].Image != "" {
		t.Errorf("Leaving soon carries a picture: %+v", m.Embeds[0])
	}
}

// With nothing picked, the tile says so, like the other tiles do.
func TestLeavingSoonEmpty(t *testing.T) {
	r := newRig(onCfg())
	if err := New(r.deps).Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	tiles := byTitle(func() []sentMsg { s, _, _, _, _ := r.dc.snap(); return s }())
	if got := tiles["Leaving soon"].Description; got != "Nothing is leaving soon." {
		t.Errorf("empty tile = %q", got)
	}
}

// A HolyArrs older than 1.3.18 has no Leaving soon list: the tile is not made
// and the refresh is not an error, so /dashboard refresh does not complain.
func TestLeavingSoonUnsupported(t *testing.T) {
	r := newRig(onCfg())
	seed(r)
	r.ha.leavingErr = fmt.Errorf("holyarrs: GET /api/v1/library/leaving-soon: status 404: %w", core.ErrUnsupported)
	f := New(r.deps)
	for range 2 {
		if err := f.Refresh(context.Background()); err != nil {
			t.Fatalf("refresh: %v", err)
		}
	}
	sends, edits, _, _, _ := r.dc.snap()
	if len(sends) != tileCount-1 || len(edits) != 0 {
		t.Fatalf("sends=%d edits=%d", len(sends), len(edits))
	}
	if _, ok := byTitle(sends)["Leaving soon"]; ok {
		t.Fatal("Leaving soon tile made on a HolyArrs without the list")
	}
	// Any other failure is reported like any other tile's.
	r.ha.mu.Lock()
	r.ha.leavingErr = errors.New("boom")
	r.ha.mu.Unlock()
	if err := f.Refresh(context.Background()); err == nil || !strings.Contains(err.Error(), "tile leaving") {
		t.Fatalf("refresh error = %v", err)
	}
}
