package holyarrs

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
)

// The flex types decode defensively: a field that is missing, null or of an
// unexpected type becomes the zero value instead of failing the whole answer.

// flexInt is a whole number sent as a number or as text.
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	*f = 0
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		*f = flexInt(n)
	} else if x, err := strconv.ParseFloat(s, 64); err == nil && x > -1e18 && x < 1e18 {
		*f = flexInt(x)
	}
	return nil
}

// flexStr is text sent as text or as a number.
type flexStr string

func (f *flexStr) UnmarshalJSON(b []byte) error {
	*f = ""
	s := strings.TrimSpace(string(b))
	switch {
	case s == "null" || s == "":
	case s[0] == '"':
		if u, err := strconv.Unquote(s); err == nil {
			*f = flexStr(u)
		}
	case s[0] == '{' || s[0] == '[' || s == "true" || s == "false":
	default:
		if _, err := strconv.ParseInt(s, 10, 64); err == nil {
			// A whole number is kept digit for digit: ids are longer than a float holds.
		} else if x, err := strconv.ParseFloat(s, 64); err == nil && x == float64(int64(x)) {
			s = strconv.FormatInt(int64(x), 10)
		}
		*f = flexStr(s)
	}
	return nil
}

// optBool is a true or false that may be missing. Set is false when the
// field is absent, null or not a boolean (or the text "true"/"false").
type optBool struct{ Set, Val bool }

func (o *optBool) UnmarshalJSON(b []byte) error {
	switch strings.TrimSpace(string(b)) {
	case "true", `"true"`:
		*o = optBool{Set: true, Val: true}
	case "false", `"false"`:
		*o = optBool{Set: true}
	default:
		*o = optBool{}
	}
	return nil
}

// flexTime is a time in RFC 3339 (HolyArrs also uses nine fixed fraction
// digits, which parses the same) or a plain day.
type flexTime struct{ time.Time }

func (f *flexTime) UnmarshalJSON(b []byte) error {
	f.Time = parseTime(strings.Trim(strings.TrimSpace(string(b)), `"`))
	return nil
}

func parseTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// mapKind turns a HolyArrs title kind into a core kind. Music titles are
// artists in HolyArrs; the bot shows them as albums.
func mapKind(s string) core.Kind {
	switch s {
	case "movie":
		return core.KindMovie
	case "show":
		return core.KindShow
	case "artist", "album":
		return core.KindAlbum
	}
	return core.KindOther
}

// publicURL keeps s only when Discord could fetch it by itself: an https
// link with a host. HolyArrs' own /api/v1/artwork/... paths are not public.
func publicURL(s string) string {
	if !strings.HasPrefix(s, "https://") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	return s
}

func firstPublic(list []string) string {
	for _, s := range list {
		if u := publicURL(s); u != "" {
			return u
		}
	}
	return ""
}

// storedArtwork keeps s only when it is one of HolyArrs' own stored pictures:
// a plain /api/v1/artwork/<name> path.
func storedArtwork(s string) string {
	if !strings.HasPrefix(s, artworkPrefix) || len(s) == len(artworkPrefix) || len(s) > 300 ||
		strings.ContainsAny(s, "?#\\ ") || strings.Contains(s, "..") {
		return ""
	}
	return s
}

func firstStored(list []string) string {
	for _, s := range list {
		if a := storedArtwork(s); a != "" {
			return a
		}
	}
	return ""
}

const (
	tmdbImages   = "https://image.tmdb.org/t/p/"
	tmdbArtwork  = artworkPrefix + "tmdb/"
	tmdbPoster   = "w500" // the size read for a TMDB poster given at its original size
	tmdbSmallest = "w185" // the small copy of a TMDB poster (Thumbnail)
)

// tmdbSizes are the sizes HolyArrs's TMDB picture route serves.
var tmdbSizes = map[string]bool{"w92": true, "w154": true, "w185": true, "w300": true, "w342": true,
	"w500": true, "w780": true, "w1280": true, "h632": true, "original": true}

// tmdbRef turns a TMDB picture link (https://image.tmdb.org/t/p/<size>/<file>)
// into HolyArrs's own route for it, /api/v1/artwork/tmdb/<size>/<file>, which
// fetches the picture once and keeps it: the plugin never calls TMDB. It is ""
// for anything else, or for a size or file name that route refuses. An
// original-size picture is read at w500 instead, plenty for a grid cell.
func tmdbRef(s string) string {
	rest, ok := strings.CutPrefix(s, tmdbImages)
	if !ok {
		return ""
	}
	size, file, ok := strings.Cut(rest, "/")
	if !ok || !tmdbSizes[size] || !tmdbFile(file) {
		return ""
	}
	if size == "original" {
		size = tmdbPoster
	}
	return tmdbArtwork + size + "/" + file
}

// tmdbFile is HolyArrs's rule for the file name on its TMDB route: letters,
// digits, _ and - then .jpg, .png or .webp, 5 to 80 characters in all.
func tmdbFile(f string) bool {
	if len(f) < 5 || len(f) > 80 {
		return false
	}
	stem, ext, ok := strings.Cut(f, ".")
	if !ok || stem == "" || (ext != "jpg" && ext != "png" && ext != "webp") {
		return false
	}
	for _, r := range stem {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// isTMDBRef says ref is a picture on HolyArrs's TMDB route.
func isTMDBRef(ref string) bool { return strings.HasPrefix(ref, tmdbArtwork) }

// posterRef is the picture of a card or calendar date the poster grid can
// read: a stored picture, or a TMDB link read through HolyArrs. "" otherwise.
func posterRef(s string) string {
	if a := storedArtwork(s); a != "" {
		return a
	}
	return tmdbRef(s)
}

func userIDOf(n flexInt) core.UserID {
	if n <= 0 {
		return ""
	}
	return core.UserID(strconv.FormatInt(int64(n), 10))
}

// validUser says whether id can go in X-Holyarrs-For-User: a positive number.
func validUser(id core.UserID) bool {
	n, err := strconv.ParseInt(string(id), 10, 64)
	return err == nil && n > 0
}

func titlePath(id core.TitleID) string {
	return "/api/v1/titles/" + strconv.FormatInt(int64(id), 10)
}
