package fun

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
)

var (
	textEmpty     = "There is nothing in the library to pick from yet."
	textEmptyKind = "There is nothing of that kind in the library yet."
	textNoneReady = "I did not land on a title that is ready to watch. Try again."
	textFailed    = "HolyArrs did not answer. Try again in a moment."
	textNoPlays   = "Nothing watched yet."
)

// first always takes the first title left in the pool.
func first(int) int { return 0 }

func newFun(r *rig) *Feature {
	f := New(r.deps)
	f.pick = first
	return f
}

func random(t *testing.T, f *Feature, kind string) {
	t.Helper()
	in := &core.Interaction{UserID: "d1", Options: map[string]string{}}
	if kind != "" {
		in.Options["kind"] = kind
	}
	if err := f.Commands()[0].Handle(context.Background(), in); err != nil {
		t.Fatal(err)
	}
}

func seed(r *rig) {
	r.ha.library = []core.TitleRef{
		{ID: 1, Kind: core.KindMovie}, // still wanted: no files
		{ID: 2, Kind: core.KindAlbum}, // never picked
		{ID: 3, Kind: core.KindMovie}, // gone since the list was read
		{ID: 4, Kind: core.KindMovie},
		{ID: 5, Kind: core.KindShow},
	}
	r.ha.titles[1] = core.Title{ID: 1, Name: "Wanted", Kind: core.KindMovie}
	r.ha.titles[2] = core.Title{ID: 2, Name: "Album", Kind: core.KindAlbum, SizeBytes: 9}
	r.ha.titles[4] = core.Title{ID: 4, Name: "Heat *2*", Year: 1995, Kind: core.KindMovie, SizeBytes: 9,
		Overview: "A  crew\nof thieves. " + strings.Repeat("x", 400), PosterURL: "https://img.example/heat.jpg"}
	r.ha.titles[5] = core.Title{ID: 5, Name: "Dark", Year: 2017, Kind: core.KindShow, SizeBytes: 9}
}

func TestCommand(t *testing.T) {
	cmds := New(newRig(core.Config{}).deps).Commands()
	if len(cmds) != 2 || cmds[0].Name != "random" || cmds[0].AdminOnly || len(cmds[0].Options) != 1 {
		t.Fatalf("commands = %+v", cmds)
	}
	if l := cmds[1]; l.Name != "leaderboard" || l.AdminOnly || len(l.Options) != 1 || l.Options[0].Required ||
		strings.Join(l.Options[0].Choices, ",") != "week,all" {
		t.Fatalf("leaderboard = %+v", l)
	}
	o := cmds[0].Options[0]
	if o.Name != "kind" || o.Required || strings.Join(o.Choices, ",") != "movie,show" {
		t.Fatalf("option = %+v", o)
	}
}

func TestRandomPicksATitleWithFiles(t *testing.T) {
	r := newRig(core.Config{})
	seed(r)
	random(t, newFun(r), "")

	_, _, _, _, replies := r.dc.snap()
	if len(replies) != 2 || replies[0].Kind != "defer" || replies[0].Ephemeral || replies[1].Kind != "followup" || replies[1].Ephemeral {
		t.Fatalf("replies = %+v", replies)
	}
	m := replies[1].Msg
	if len(m.Embeds) != 1 || len(m.Files) != 0 {
		t.Fatalf("message = %+v", m)
	}
	e := m.Embeds[0]
	if e.Title != `Heat \*2\* (1995)` || e.Thumbnail != "https://img.example/heat.jpg" || e.Footer != "Random pick from the library" {
		t.Errorf("embed = %+v", e)
	}
	if !strings.HasPrefix(e.Description, "A crew of thieves. xxx") || !strings.HasSuffix(e.Description, "…") || len([]rune(e.Description)) != overviewLen {
		t.Errorf("description = %q", e.Description)
	}
	if len(e.Fields) != 1 || e.Fields[0].Name != "Kind" || e.Fields[0].Value != "Movie" {
		t.Errorf("fields = %+v", e.Fields)
	}
	// Wanted (no files), gone, then the hit: three lookups, the album never.
	if got := r.ha.count("title"); got != 3 {
		t.Errorf("%d title lookups, want 3", got)
	}
}

func TestRandomByKind(t *testing.T) {
	r := newRig(core.Config{})
	seed(r)
	f := newFun(r)
	random(t, f, "show")
	if e := r.dc.lastReply().Msg.Embeds; len(e) != 1 || e[0].Title != "Dark (2017)" || e[0].Fields[0].Value != "Show" {
		t.Fatalf("show pick = %+v", r.dc.lastReply())
	}
	if got := r.ha.count("title"); got != 1 {
		t.Errorf("%d title lookups, want 1", got)
	}
}

func TestRandomWithNothingToPick(t *testing.T) {
	r := newRig(core.Config{})
	f := newFun(r)
	random(t, f, "")
	if got := r.dc.lastReply(); got.Msg.Content != textEmpty || got.Ephemeral {
		t.Errorf("empty library: %+v", got)
	}

	// Only albums and a movie: nothing for "show".
	r.ha.library = []core.TitleRef{{ID: 2, Kind: core.KindAlbum}, {ID: 1, Kind: core.KindMovie}}
	r.ha.titles[1] = core.Title{ID: 1, Name: "Wanted", Kind: core.KindMovie}
	r.clock.Add(listTTL)
	random(t, f, "show")
	if got := r.dc.lastReply().Msg.Content; got != textEmptyKind {
		t.Errorf("no shows: %q", got)
	}
	// The one movie has no files.
	random(t, f, "movie")
	if got := r.dc.lastReply().Msg.Content; got != textNoneReady {
		t.Errorf("no files: %q", got)
	}
}

func TestRandomStopsAfterMaxTries(t *testing.T) {
	r := newRig(core.Config{})
	for i := 1; i <= maxTries+3; i++ {
		id := core.TitleID(i)
		r.ha.library = append(r.ha.library, core.TitleRef{ID: id, Kind: core.KindMovie})
		r.ha.titles[id] = core.Title{ID: id, Name: "Wanted", Kind: core.KindMovie}
	}
	random(t, newFun(r), "")
	if got := r.dc.lastReply().Msg.Content; got != textNoneReady {
		t.Errorf("reply %q", got)
	}
	if got := r.ha.count("title"); got != maxTries {
		t.Errorf("%d title lookups, want %d", got, maxTries)
	}
}

func TestLibraryListIsKept(t *testing.T) {
	r := newRig(core.Config{})
	seed(r)
	f := newFun(r)
	random(t, f, "show")
	random(t, f, "show")
	if got := r.ha.count("library"); got != 1 {
		t.Fatalf("%d list reads for two picks, want 1", got)
	}
	r.clock.Add(listTTL)
	random(t, f, "show")
	if got := r.ha.count("library"); got != 2 {
		t.Fatalf("%d list reads after the list aged out, want 2", got)
	}
}

func TestRandomWhenHolyArrsFails(t *testing.T) {
	r := newRig(core.Config{})
	r.ha.libraryErr = errors.New("connection refused")
	f := newFun(r)
	random(t, f, "")
	if got := r.dc.lastReply(); got.Kind != "followup" || got.Msg.Content != textFailed {
		t.Errorf("list failed: %+v", got)
	}
	// A failed read is not kept: the next call reads again.
	r.ha.libraryErr = nil
	seed(r)
	random(t, f, "show")
	if e := r.dc.lastReply().Msg.Embeds; len(e) != 1 || e[0].Title != "Dark (2017)" {
		t.Errorf("after recovery: %+v", r.dc.lastReply())
	}
}

// storedArt answers Artwork with one picture.
type storedArt struct {
	*fakeHA
	ref, contentType string
	data             []byte
	err              error
}

func (s *storedArt) Artwork(_ context.Context, ref string) ([]byte, string, error) {
	if s.err != nil {
		return nil, "", s.err
	}
	if ref != s.ref {
		return nil, "", core.ErrNotFound
	}
	return s.data, s.contentType, nil
}

func TestRandomAttachesAStoredPoster(t *testing.T) {
	r := newRig(core.Config{})
	r.ha.library = []core.TitleRef{{ID: 5, Kind: core.KindShow}}
	r.ha.titles[5] = core.Title{ID: 5, Name: "Dark", Kind: core.KindShow, SizeBytes: 9, Artwork: "/api/v1/artwork/p5.png"}
	art := &storedArt{fakeHA: r.ha, ref: "/api/v1/artwork/p5.png", contentType: "image/png", data: []byte("PNG")}
	r.deps.HA = art
	f := newFun(r)
	random(t, f, "")
	m := r.dc.lastReply().Msg
	if len(m.Files) != 1 || m.Files[0].Name != "poster.png" || string(m.Files[0].Data) != "PNG" || m.Embeds[0].Thumbnail != "attachment://poster.png" {
		t.Fatalf("message = %+v", m)
	}
	if m.Embeds[0].Title != "Dark" {
		t.Errorf("title %q, want no year", m.Embeds[0].Title)
	}

	// A poster that cannot be read leaves the pick without a picture.
	art.err = errors.New("timeout")
	random(t, f, "")
	if m := r.dc.lastReply().Msg; len(m.Files) != 0 || len(m.Embeds) != 1 || m.Embeds[0].Thumbnail != "" {
		t.Fatalf("message without poster = %+v", m)
	}
}

func TestLocalizationEndToEnd(t *testing.T) {
	r := newRig(core.Config{Language: "en"})
	r.ha.library = []core.TitleRef{{ID: 1, Kind: core.KindMovie}}
	r.ha.titles[1] = core.Title{ID: 1, Name: "Inception", Year: 2010, Kind: core.KindMovie, SizeBytes: 100}
	f := newFun(r)

	cmds := f.Commands()
	if cmds[0].NameLocalizations["fr"] != "aleatoire" || cmds[0].NameLocalizations["es-ES"] != "aleatorio" {
		t.Fatalf("unexpected NameLocalizations: %v", cmds[0].NameLocalizations)
	}

	in := &core.Interaction{UserID: "d1", Locale: "fr", Options: map[string]string{}}
	if err := cmds[0].Handle(context.Background(), in); err != nil {
		t.Fatalf("handleRandom fr: %v", err)
	}
	e := r.dc.lastReply().Msg.Embeds[0]
	if e.Footer != "Choix aléatoire depuis la bibliothèque" {
		t.Errorf("Footer = %q", e.Footer)
	}
	if len(e.Fields) != 1 || e.Fields[0].Name != "Type" || e.Fields[0].Value != "Film" {
		t.Errorf("Fields = %+v", e.Fields)
	}
}
