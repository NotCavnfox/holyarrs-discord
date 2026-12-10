// Package config reads the HOLYARRS_PLUGIN_* environment into core.Config and
// validates it. Error text names settings, never their values, so a token can
// not end up in a log through this package.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
)

// Environment names set by HolyArrs.
const (
	EnvData       = "HOLYARRS_PLUGIN_DATA"
	EnvTarget     = "HOLYARRS_PLUGIN_TARGET"
	EnvToken      = "HOLYARRS_PLUGIN_TOKEN"
	SettingPrefix = "HOLYARRS_PLUGIN_SETTING_"
)

const (
	defaultRefreshMinutes = 5
	minRefreshMinutes     = 1
	maxRefreshMinutes     = 1440
)

// Load reads and validates the configuration. getenv is os.Getenv in main.
// The returned error lists every problem, one per line, by setting name.
func Load(getenv func(string) string) (core.Config, error) {
	get := func(name string) string { return strings.TrimSpace(getenv(name)) }
	setting := func(key string) string { return get(SettingPrefix + key) }

	cfg := core.Config{
		DataDir:          get(EnvData),
		HolyArrsTarget:   get(EnvTarget),
		HolyArrsToken:    get(EnvToken),
		BotToken:         setting("BOT_TOKEN"),
		GuildID:          setting("GUILD_ID"),
		InviteURL:        setting("INVITE_URL"),
		HolyArrsURL:      setting("HOLYARRS_URL"),
		DashboardChannel: setting("DASHBOARD_CHANNEL_ID"),
		AnnounceChannel:  setting("ANNOUNCE_CHANNEL_ID"),
		StaffChannel:     setting("STAFF_CHANNEL_ID"),
		AdminRoleID:      setting("ADMIN_ROLE_ID"),
		LinkedRoleID:     setting("LINKED_ROLE_ID"),
	}

	var problems []string

	var missing []string
	for _, r := range []struct{ name, value string }{
		{EnvData, cfg.DataDir},
		{EnvTarget, cfg.HolyArrsTarget},
		{EnvToken, cfg.HolyArrsToken},
		{"BOT_TOKEN", cfg.BotToken},
		{"GUILD_ID", cfg.GuildID},
	} {
		if r.value == "" {
			missing = append(missing, r.name)
		}
	}
	if len(missing) > 0 {
		problems = append(problems, "missing required: "+strings.Join(missing, ", "))
	}

	for _, s := range []struct{ name, value string }{
		{"GUILD_ID", cfg.GuildID},
		{"DASHBOARD_CHANNEL_ID", cfg.DashboardChannel},
		{"ANNOUNCE_CHANNEL_ID", cfg.AnnounceChannel},
		{"STAFF_CHANNEL_ID", cfg.StaffChannel},
		{"ADMIN_ROLE_ID", cfg.AdminRoleID},
		{"LINKED_ROLE_ID", cfg.LinkedRoleID},
	} {
		if s.value != "" && !isSnowflake(s.value) {
			problems = append(problems, s.name+" must be a Discord id (digits only)")
		}
	}

	if cfg.InviteURL != "" {
		u, err := url.Parse(cfg.InviteURL)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			problems = append(problems, "INVITE_URL must be an https link")
		}
	}

	if cfg.HolyArrsURL != "" {
		origin, ok := siteOrigin(cfg.HolyArrsURL)
		if !ok {
			problems = append(problems, "HOLYARRS_URL must be an http or https address")
		}
		cfg.HolyArrsURL = origin
	}

	minutes := defaultRefreshMinutes
	if raw := setting("REFRESH_MINUTES"); raw != "" {
		n, err := strconv.Atoi(raw)
		switch {
		case err != nil && errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(raw, "-"):
			minutes = maxRefreshMinutes
		case err != nil && errors.Is(err, strconv.ErrRange):
			minutes = minRefreshMinutes
		case err != nil:
			problems = append(problems, "REFRESH_MINUTES must be a whole number")
		default:
			minutes = min(max(n, minRefreshMinutes), maxRefreshMinutes)
		}
	}
	cfg.RefreshEvery = time.Duration(minutes) * time.Minute

	for _, tg := range []struct {
		name string
		dst  *bool
	}{
		{"ENABLE_DASHBOARD", &cfg.EnableDashboard},
		{"ENABLE_ANNOUNCE", &cfg.EnableAnnounce},
		{"ENABLE_REQUESTS", &cfg.EnableRequests},
		{"ENABLE_HOME_WIDGET", &cfg.EnableHomeWidget},
	} {
		switch strings.ToLower(setting(tg.name)) {
		case "", "true":
			*tg.dst = true
		case "false":
			*tg.dst = false
		default:
			*tg.dst = true
			problems = append(problems, tg.name+` must be "true" or "false"`)
		}
	}

	// The week ends on Sunday when the recap is off or the day is unreadable.
	cfg.RecapOn, cfg.RecapDay, cfg.RecapHour = true, time.Sunday, defaultRecapHour
	switch raw := strings.ToLower(setting("RECAP_DAY")); raw {
	case "":
	case "off":
		cfg.RecapOn = false
	default:
		day, ok := weekdays[raw]
		if !ok {
			problems = append(problems, "RECAP_DAY must be Off or a day of the week")
		}
		cfg.RecapDay = day
	}
	if raw := setting("RECAP_HOUR"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			problems = append(problems, "RECAP_HOUR must be a whole number")
		}
		cfg.RecapHour = min(max(n, 0), 23)
	}

	cfg.Language = "en"
	if raw := strings.ToLower(setting("LANGUAGE")); raw != "" {
		if !supportedLanguages[raw] {
			slog.Warn("config: LANGUAGE is not one of en, fr, es, de, it, pt; using en", "language", raw)
		} else {
			cfg.Language = raw
		}
	}

	if len(problems) > 0 {
		return core.Config{}, fmt.Errorf("config: %s", strings.Join(problems, "; "))
	}
	return cfg, nil
}

// Redacted returns cfg as a log value with the secrets, the Discord ids, the
// invite link and the HolyArrs address replaced by whether they are set. Log this instead of the
// Config itself: core.Config is a plain struct, so printing it directly would
// show the tokens.
const defaultRecapHour = 18

var weekdays = map[string]time.Weekday{
	"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday,
	"thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday,
}

var supportedLanguages = map[string]bool{
	"en": true, "fr": true, "es": true, "de": true, "it": true, "pt": true,
}

func Redacted(cfg core.Config) slog.Value {
	return slog.GroupValue(
		slog.String("bot_token", secret(cfg.BotToken)),
		slog.String("holyarrs_token", secret(cfg.HolyArrsToken)),
		slog.Bool("guild_set", cfg.GuildID != ""),
		slog.Bool("invite_set", cfg.InviteURL != ""),
		slog.Bool("holyarrs_url_set", cfg.HolyArrsURL != ""),
		slog.Bool("dashboard_channel_set", cfg.DashboardChannel != ""),
		slog.Bool("announce_channel_set", cfg.AnnounceChannel != ""),
		slog.Bool("staff_channel_set", cfg.StaffChannel != ""),
		slog.Bool("admin_role_set", cfg.AdminRoleID != ""),
		slog.Bool("linked_role_set", cfg.LinkedRoleID != ""),
		slog.Duration("refresh_every", cfg.RefreshEvery),
		slog.Bool("enable_dashboard", cfg.EnableDashboard),
		slog.Bool("enable_announce", cfg.EnableAnnounce),
		slog.Bool("enable_requests", cfg.EnableRequests),
		slog.Bool("enable_home_widget", cfg.EnableHomeWidget),
		slog.Bool("recap_on", cfg.RecapOn),
		slog.String("recap_at", fmt.Sprintf("%s %02d:00 UTC", cfg.RecapDay, cfg.RecapHour)),
		slog.String("language", cfg.Language),
		slog.String("data_dir", cfg.DataDir),
		slog.String("holyarrs_target", cfg.HolyArrsTarget),
	)
}

// siteOrigin is the scheme and host of an http or https address. Any path is
// dropped: the link path HolyArrs sends already starts with its URL base.
func siteOrigin(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Opaque != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	return scheme + "://" + u.Host, true
}

func secret(v string) string {
	if v == "" {
		return "[unset]"
	}
	return "[redacted]"
}

func isSnowflake(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
