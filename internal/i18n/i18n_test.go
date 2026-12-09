package i18n

import (
	"regexp"
	"strings"
	"testing"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
)

var (
	discordNameRe = regexp.MustCompile(`^[-_\p{Ll}\p{N}]{1,32}$`)
	fmtVerbRe     = regexp.MustCompile(`%[a-zA-Z]`)
	namedRe       = regexp.MustCompile(`\{[A-Za-z_]+\}`)
)

func TestCatalogParityAndValidity(t *testing.T) {
	en := catalogs[EN]
	if len(en) == 0 {
		t.Fatal("empty en catalog")
	}
	for _, lang := range Supported {
		cat := catalogs[lang]
		for k, enVal := range en {
			val, ok := cat[k]
			if !ok {
				t.Errorf("%s: missing key %q", lang, k)
				continue
			}
			if strings.TrimSpace(val) == "" {
				t.Errorf("%s: empty value for key %q", lang, k)
			}
			enVerbs := fmtVerbRe.FindAllString(enVal, -1)
			gotVerbs := fmtVerbRe.FindAllString(val, -1)
			if len(enVerbs) != len(gotVerbs) {
				t.Errorf("%s: key %q format verbs %v != en %v", lang, k, gotVerbs, enVerbs)
			} else {
				for i := range enVerbs {
					if enVerbs[i] != gotVerbs[i] {
						t.Errorf("%s: key %q format verb[%d]=%q, want %q", lang, k, i, gotVerbs[i], enVerbs[i])
					}
				}
			}
			enNamed := strings.Join(namedRe.FindAllString(enVal, -1), ",")
			if gotNamed := strings.Join(namedRe.FindAllString(val, -1), ","); gotNamed != enNamed {
				t.Errorf("%s: key %q named placeholders [%s] != en [%s]", lang, k, gotNamed, enNamed)
			}
			if strings.HasPrefix(k, "cmd.") && strings.HasSuffix(k, ".name") {
				if !discordNameRe.MatchString(val) {
					t.Errorf("%s: command/option name %q (%q) violates Discord naming rules", lang, k, val)
				}
			}
		}
		for k := range cat {
			if _, ok := en[k]; !ok {
				t.Errorf("%s: extra key %q not in en", lang, k)
			}
		}
	}
}

func TestNormalizeAndResolve(t *testing.T) {
	cases := []struct {
		user, server string
		want         Lang
	}{
		{"fr", "en", FR},
		{"fr-FR", "en", FR},
		{"en-US", "fr", EN},
		{"en-GB", "fr", EN},
		{"es-ES", "en", ES},
		{"es-419", "en", ES},
		{"de", "en", DE},
		{"it", "en", IT},
		{"pt-BR", "en", PT},
		{"ja", "fr", FR},
		{"", "de", DE},
		{"", "", EN},
		{"xx", "yy", EN},
	}
	for _, tc := range cases {
		if got := Resolve(tc.user, tc.server); got != tc.want {
			t.Errorf("Resolve(%q, %q) = %q, want %q", tc.user, tc.server, got, tc.want)
		}
	}
}

func TestLocalizationsAndKindLabel(t *testing.T) {
	locs := Localizations("cmd.link.name")
	if locs["fr"] != "lier" || locs["en-US"] != "link" || locs["es-ES"] != "vincular" || locs["pt-BR"] != "vincular" {
		t.Fatalf("unexpected localizations: %v", locs)
	}
	choices := ChoiceLocalizations("cmd.random.opt.kind.choice", []string{"movie", "show"})
	if choices["movie"]["fr"] != "Film" || choices["show"]["fr"] != "Série" {
		t.Fatalf("unexpected choice localizations: %v", choices)
	}
	if got := KindLabel(FR, core.KindMovie); got != "Film" {
		t.Errorf("KindLabel(FR, Movie) = %q", got)
	}
	if got := KindLabel(EN, core.KindOther); got != "" {
		t.Errorf("KindLabel(EN, Other) = %q", got)
	}
}
