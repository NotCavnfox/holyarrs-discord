// Package i18n provides translations for the 6 supported languages (en, fr, es,
// de, it, pt) and maps Discord locales onto them.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
)

// Lang is a supported language code.
type Lang string

const (
	EN Lang = "en"
	FR Lang = "fr"
	ES Lang = "es"
	DE Lang = "de"
	IT Lang = "it"
	PT Lang = "pt"
)

// Supported lists every supported language in display order.
var Supported = []Lang{EN, FR, ES, DE, IT, PT}

// discordLocales maps each supported language to the Discord locale codes that
// receive its localized command metadata.
var discordLocales = map[Lang][]string{
	EN: {"en-US", "en-GB"},
	FR: {"fr"},
	ES: {"es-ES", "es-419"},
	DE: {"de"},
	IT: {"it"},
	PT: {"pt-BR"},
}

//go:embed locales/*.json
var localeFS embed.FS

var catalogs = loadCatalogs()

func loadCatalogs() map[Lang]map[string]string {
	out := make(map[Lang]map[string]string, len(Supported))
	for _, lang := range Supported {
		data, err := localeFS.ReadFile("locales/" + string(lang) + ".json")
		if err != nil {
			panic(fmt.Sprintf("i18n: read %s: %v", lang, err))
		}
		var m map[string]string
		if err := json.Unmarshal(data, &m); err != nil {
			panic(fmt.Sprintf("i18n: parse %s: %v", lang, err))
		}
		out[lang] = m
	}
	return out
}

// Normalize maps a Discord locale or config language string (e.g. "fr",
// "en-US", "es-419", "pt-BR") to a supported Lang.
func Normalize(locale string) (Lang, bool) {
	s := strings.ToLower(strings.TrimSpace(locale))
	if s == "" {
		return "", false
	}
	base, _, _ := strings.Cut(s, "-")
	switch base {
	case "en":
		return EN, true
	case "fr":
		return FR, true
	case "es":
		return ES, true
	case "de":
		return DE, true
	case "it":
		return IT, true
	case "pt":
		return PT, true
	default:
		return "", false
	}
}

// Resolve picks the effective language: userLocale if supported, else
// serverLang if supported, else EN.
func Resolve(userLocale, serverLang string) Lang {
	if l, ok := Normalize(userLocale); ok {
		return l
	}
	if l, ok := Normalize(serverLang); ok {
		return l
	}
	return EN
}

// T formats the translation for key in lang, falling back to EN, then key.
func T(lang Lang, key string, args ...any) string {
	tmpl := ""
	if m, ok := catalogs[lang]; ok {
		tmpl = m[key]
	}
	if tmpl == "" {
		if m, ok := catalogs[EN]; ok {
			tmpl = m[key]
		}
	}
	if tmpl == "" {
		return key
	}
	if len(args) > 0 {
		return fmt.Sprintf(tmpl, args...)
	}
	return tmpl
}

// Localizations returns a Discord-locale-keyed map for key across all
// supported languages, suitable for NameLocalizations / DescriptionLocalizations.
func Localizations(key string) map[string]string {
	out := make(map[string]string, 8)
	for _, lang := range Supported {
		val := T(lang, key)
		if val == "" || val == key {
			continue
		}
		for _, dl := range discordLocales[lang] {
			out[dl] = val
		}
	}
	return out
}

// ChoiceLocalizations builds a per-choice localization map for a slash command
// option, looking up "<prefix>.<choice>" for each choice.
func ChoiceLocalizations(prefix string, choices []string) map[string]map[string]string {
	out := make(map[string]map[string]string, len(choices))
	for _, c := range choices {
		out[c] = Localizations(prefix + "." + c)
	}
	return out
}

// KindLabel returns the localized label for a core.Kind, or "" for unknown/other.
func KindLabel(lang Lang, k core.Kind) string {
	switch k {
	case core.KindMovie:
		return T(lang, "kind.movie")
	case core.KindShow:
		return T(lang, "kind.show")
	case core.KindAlbum:
		return T(lang, "kind.album")
	default:
		return ""
	}
}
