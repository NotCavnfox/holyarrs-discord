// Package fun holds the small community features. /random picks a random
// movie or show from the library; /leaderboard and the weekly recap rank
// people by plays (board.go).
package fun

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
	"github.com/NotCavnfox/holyarrs-discord/internal/i18n"
)

const (
	// listTTL is how long the list of library title ids is kept. Only ids and
	// kinds are held (16 bytes a title), never names or details.
	listTTL = 10 * time.Minute
	// maxTries is how many picks are looked up to find a title with files:
	// the library also lists titles that are still wanted.
	maxTries = 5

	overviewLen    = 300
	maxPosterBytes = 8 << 20
	colorPick      = 0x5865F2
)

var (
	errEmpty     = errors.New("fun: no title to pick from")
	errNoneReady = errors.New("fun: no picked title has files")
)

type Feature struct {
	d core.Deps
	// pick returns a random index in [0, n). Tests replace it.
	pick func(n int) int

	mu     sync.Mutex
	refs   []core.TitleRef
	readAt time.Time
	doc    recapDoc // the week's starting play counts (recap.json)
}

func New(d core.Deps) *Feature {
	f := &Feature{d: d, pick: rand.IntN}
	if err := d.Store.Load(storeDoc, &f.doc); err != nil {
		d.Log.Warn("fun: load recap state", "err", err)
		f.doc = recapDoc{}
	}
	return f
}

func (f *Feature) Name() string { return "fun" }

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

func (f *Feature) Commands() []core.Command {
	return []core.Command{{
		Name:                     "random",
		NameLocalizations:        i18n.Localizations("cmd.random.name"),
		Description:              i18n.T(i18n.EN, "cmd.random.desc"),
		DescriptionLocalizations: i18n.Localizations("cmd.random.desc"),
		Options: []core.Option{{
			Name:                     "kind",
			NameLocalizations:        i18n.Localizations("cmd.random.opt.kind.name"),
			Description:              i18n.T(i18n.EN, "cmd.random.opt.kind.desc"),
			DescriptionLocalizations: i18n.Localizations("cmd.random.opt.kind.desc"),
			Type:                     core.OptString,
			Choices:                  []string{"movie", "show"},
			ChoiceLocalizations:      i18n.ChoiceLocalizations("cmd.random.opt.kind.choice", []string{"movie", "show"}),
		}},
		Handle: f.handleRandom,
	}, {
		Name:                     "leaderboard",
		NameLocalizations:        i18n.Localizations("cmd.leaderboard.name"),
		Description:              i18n.T(i18n.EN, "cmd.leaderboard.desc"),
		DescriptionLocalizations: i18n.Localizations("cmd.leaderboard.desc"),
		Options: []core.Option{{
			Name:                     "period",
			NameLocalizations:        i18n.Localizations("cmd.leaderboard.opt.period.name"),
			Description:              i18n.T(i18n.EN, "cmd.leaderboard.opt.period.desc"),
			DescriptionLocalizations: i18n.Localizations("cmd.leaderboard.opt.period.desc"),
			Type:                     core.OptString,
			Choices:                  []string{"week", "all"},
			ChoiceLocalizations:      i18n.ChoiceLocalizations("cmd.leaderboard.opt.period.choice", []string{"week", "all"}),
		}},
		Handle: f.handleLeaderboard,
	}}
}

// Run keeps the week's play counts and posts the weekly recap.
func (f *Feature) Run(ctx context.Context) error {
	f.runBoard(ctx)
	return nil
}

func text(s string) core.Message { return core.Message{Content: s} }

func (f *Feature) handleRandom(ctx context.Context, in *core.Interaction) error {
	lang := f.langFor(in)
	var kind core.Kind
	switch in.Options["kind"] {
	case "movie":
		kind = core.KindMovie
	case "show":
		kind = core.KindShow
	}
	// Up to six HolyArrs reads: more than the three seconds Discord allows.
	if err := f.d.DC.Defer(ctx, in, false); err != nil {
		return err
	}
	t, err := f.random(ctx, kind)
	switch {
	case errors.Is(err, errEmpty) && kind != "":
		return f.d.DC.FollowUp(ctx, in, text(i18n.T(lang, "fun.empty_kind")), false)
	case errors.Is(err, errEmpty):
		return f.d.DC.FollowUp(ctx, in, text(i18n.T(lang, "fun.empty")), false)
	case errors.Is(err, errNoneReady):
		return f.d.DC.FollowUp(ctx, in, text(i18n.T(lang, "fun.none_ready")), false)
	case err != nil:
		f.d.Log.Warn("fun: random", "err", err)
		return f.d.DC.FollowUp(ctx, in, text(i18n.T(lang, "fun.failed")), false)
	}
	return f.d.DC.FollowUp(ctx, in, f.pickMessage(ctx, t, lang), false)
}

// library returns the movies and shows in the library, read from HolyArrs at
// most once per listTTL.
func (f *Feature) library(ctx context.Context) ([]core.TitleRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refs != nil && f.d.Now().Sub(f.readAt) < listTTL {
		return f.refs, nil
	}
	all, err := f.d.HA.LibraryTitles(ctx)
	if err != nil {
		return nil, err
	}
	refs := make([]core.TitleRef, 0, len(all))
	for _, r := range all {
		if r.Kind == core.KindMovie || r.Kind == core.KindShow {
			refs = append(refs, r)
		}
	}
	f.refs, f.readAt = refs, f.d.Now()
	return refs, nil
}

// random picks a title of kind (any kind when empty) that has files. It
// looks up at most maxTries different picks.
func (f *Feature) random(ctx context.Context, kind core.Kind) (core.Title, error) {
	refs, err := f.library(ctx)
	if err != nil {
		return core.Title{}, err
	}
	pool := make([]core.TitleID, 0, len(refs))
	for _, r := range refs {
		if kind == "" || r.Kind == kind {
			pool = append(pool, r.ID)
		}
	}
	if len(pool) == 0 {
		return core.Title{}, errEmpty
	}
	for try := 0; try < maxTries && len(pool) > 0; try++ {
		i := f.pick(len(pool))
		id := pool[i]
		pool = slices.Delete(pool, i, i+1)
		t, err := f.d.HA.Title(ctx, id)
		if errors.Is(err, core.ErrNotFound) {
			continue // removed since the list was read
		}
		if err != nil {
			return core.Title{}, err
		}
		if t.SizeBytes > 0 {
			return t, nil
		}
	}
	return core.Title{}, errNoneReady
}

func (f *Feature) pickMessage(ctx context.Context, t core.Title, lang i18n.Lang) core.Message {
	title := safeName(t.Name)
	if t.Year > 0 {
		title += fmt.Sprintf(" (%d)", t.Year)
	}
	e := core.Embed{
		Title:       title,
		Description: escapeMD(truncate(strings.Join(strings.Fields(t.Overview), " "), overviewLen)),
		Color:       colorPick,
		Footer:      i18n.T(lang, "fun.random.footer"),
	}
	if k := i18n.KindLabel(lang, t.Kind); k != "" {
		e.Fields = append(e.Fields, core.Field{Name: i18n.T(lang, "fun.random.field_kind"), Value: k, Inline: true})
	}
	m := core.Message{}
	if strings.HasPrefix(t.PosterURL, "https://") {
		e.Thumbnail = t.PosterURL
	} else if t.Artwork != "" {
		if data, ct, err := f.d.HA.Artwork(ctx, t.Artwork); err != nil {
			if !errors.Is(err, core.ErrNotFound) {
				f.d.Log.Debug("fun: poster", "err", err)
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
	}
	m.Embeds = []core.Embed{e}
	return clampMessage(m)
}
