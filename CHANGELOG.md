# Changelog

All notable changes to this plugin are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html). Tags are plain `x.y.z`, with no `v`.

## [Unreleased]

## [1.2.0] - 2026-12-09

### Added

- Six languages (`en`, `fr`, `es`, `de`, `it`, `pt`): slash commands, replies and DMs follow each
  member's Discord language, and a new Default language setting covers public channels (dashboard,
  announcements, weekly recap, staff alerts, Home card and plugin page). English replies are
  unchanged; the `/search`, `/request` and `/privacy` descriptions are clearer. The member's Discord
  language is stored with their link. An unsupported language setting falls back to English.
  ([#41](https://github.com/NotCavnfox/holyarrs-discord/issues/41), thanks @D4rk56)

## [1.1.0] - 2026-12-03

### Added

- `/random`: a random movie or show from the library, shown to the channel with its poster.
  `kind:movie` or `kind:show` narrows it. Only titles that have files are picked.
  ([#2](https://github.com/NotCavnfox/holyarrs-discord/issues/2))
- `/leaderboard`: the top watchers of this week or of all time (`period:all`), shown only to you,
  with your own plays. Names appear only for members who opted in with
  `/privacy show_watching:on`. ([#1](https://github.com/NotCavnfox/holyarrs-discord/issues/1))
- Weekly recap: a post in the announcements channel with the week's new titles and top watchers.
  Two new settings choose the day (Sunday, or Off) and the hour in UTC (18). A recap that cannot
  go out within a day of its time, for example because the plugin was off, is skipped.
  ([#1](https://github.com/NotCavnfox/holyarrs-discord/issues/1))
- `/status` also lists requests made in the HolyArrs web app, from the moment they are approved.
  A web-app request that is still waiting for approval, or was declined, cannot be seen by a
  plugin. ([#8](https://github.com/NotCavnfox/holyarrs-discord/issues/8))
- Staff alerts: with a staff channel set, the bot posts failed downloads, refused imports, health
  warnings and recoveries, a folder that cannot be reached, low disk space and titles that need a
  decision. A burst becomes one summary, and the same alert is not repeated within 6 hours. This
  adds six events, so after the update HolyArrs holds the plugin until the owner approves it on
  the Plugins page. ([#32](https://github.com/NotCavnfox/holyarrs-discord/issues/32))
- `/link` button: with the new HolyArrs address setting filled in, the `/link` reply has a
  **Link in HolyArrs** button that opens My account with the code filled in. The code is still
  shown for typing. Needs HolyArrs 1.3.18; an older HolyArrs gets the code alone. Linking from
  My account with Discord sign-in still needs HolyArrs changes.
  ([#6](https://github.com/NotCavnfox/holyarrs-discord/issues/6))
- Leaving soon tile: a fifth dashboard tile with up to 10 titles that HolyArrs's clean-up rules
  will remove, soonest first, with when each goes. It says "Nothing is leaving soon." when the
  list is empty. Needs HolyArrs 1.3.18; on an older HolyArrs the tile is not made. The self-check
  has a new `leaving_soon` line.
- Posters for Coming up (and Recently added) titles that HolyArrs has not stored but knows from
  TMDB: the bot reads them through HolyArrs, which fetches and keeps them. The bot still calls no
  other host. When HolyArrs asks it to wait, that cell shows the title's name and the poster is
  tried again on the next refreshes. Posters from other sites (TVmaze) still show the name.
  ([#11](https://github.com/NotCavnfox/holyarrs-discord/issues/11))

### Changed

- Sharper poster grids: Recently added and Coming up are drawn from the full-size posters, scaled
  down in the bot, instead of HolyArrs's 250 px copies. Every grid is drawn once more after the
  update. A poster over 5 MB or 8 megapixels still uses the small copy.
  ([#10](https://github.com/NotCavnfox/holyarrs-discord/issues/10))
- The `drew tile` log line says `small` for posters drawn from the small copy.
- Over the weekly request limit, the reply says when the member can ask again, as HolyArrs tells
  it. The bot then answers that member's requests of the same kind itself for up to an hour
  instead of asking HolyArrs each time. ([#7](https://github.com/NotCavnfox/holyarrs-discord/issues/7))
- Coming up: episodes of one show out on the same day share one cell and one line
  (`S02E01–E08`), so a season released at once no longer fills the whole grid.
- Coming up: an episode with no air time now shows as a date and stays until its day is over,
  like a movie, and a release with a real time at midnight UTC shows that time. The bot reads
  HolyArrs's own "has a time" flag; a HolyArrs that does not send it gets the old guess (movies and
  albums are days, episodes keep their time).

### Fixed

- After the Home card failed to update and the number of linked members went back to what the
  card showed, the bot woke about a thousand times a second until the number changed again or
  the plugin was restarted.
- Coming up dropped a movie or album on the morning of its release day in America, and showed its
  date as a time ("in 5 hours"). A release with no time now shows as a date and stays until the
  day is over.
- Events that HolyArrs replays after a restart (up to 1000) are no longer dropped while Discord
  is still connecting. Each feature now holds 2048 instead of 256.
- A command that is running when the plugin stops still gets its reply, and a stop during a slow
  Discord connect no longer hangs until HolyArrs kills the plugin.
- Bots on Discord applications made before 2019, whose application id differs from the bot's user
  id, can register their commands.
- A `links.json` that cannot be read no longer stops the plugin for good. It is set aside as
  `links.json.bad` and the links come back from HolyArrs.
- Recently watched reads at most 3 accounts at a time, so `/search` and `/link` are not held up.
- The log warns when HolyArrs had to drop events while the plugin was stopped.
- Button presses from another Discord server the bot was invited to are ignored.
- A new episode of a show that was already in the library is no longer posted as a new title.
  On its first start after the update the bot notes every title in the library once, and it no
  longer forgets which titles it posted when many "available" messages go out.
- A burst of request events (for example the ones HolyArrs replays after a restart) could fill
  the bot's event queue while it waited on HolyArrs, and other events were then dropped. The
  requests feature now takes events at once and works through them in order.
- A new-title post or an "available" message that failed because HolyArrs or Discord was busy
  was lost. It is now tried again a minute later, up to 3 times. Only what failed is sent again.

## [1.0.1] - 2026-11-29

### Changed

- A grid tile that leaves out a stored poster now logs why (a reason and size, never a name).
- The `drew tile` log line says `listed` for posters HolyArrs lists, since a listed poster can be
  missing from its store.

### Docs

- README: a sample grid picture, and a known limit for posters HolyArrs lists but no longer holds.

### Fixed

- A member was told a request "is now available" as soon as it was approved, before any file
  existed, and the real message was then skipped. HolyArrs adds an approved title to the library
  right away, and the bot read that as available. The DM now goes out only on HolyArrs's own
  "request available" event.
- For the same reason a new-title post could go out for a title with no file. The post now waits
  for the first import. This needs one more event, `library.import`: after the update HolyArrs
  holds the plugin until the owner approves it on the Plugins page.

## [1.0.0] - 2026-11-26

First release. Needs HolyArrs 1.3.2 or newer.

### Added

- Linking: `/link` gives a private one-time code to type in HolyArrs under My account, Linked
  plugins. The bot notices within a few seconds and messages the member. `/unlink` and `/whoami`.
- Home card: a "Discord" card on the HolyArrs Home page with the invite link, how to link, and
  how many members have linked.
- Dashboard: four self-updating pinned tiles: Recently added, Recently watched, Top watchers and
  Coming up. Recently added and Coming up show a 3x3 grid of posters with a numbered list under
  it.
- Announcements: a post when a title is added, and a DM when a title you asked for is available.
  A request made through the bot also gets a DM when it is approved or declined.
- Requests: `/search`, `/request` and `/status`. Requests are made as the linked person, under
  their own limits.
- Privacy: names on Top watchers are opt-in with `/privacy show_watching:on`.
  `/privacy alerts:off` turns every request DM off: approved, declined and available.
- Admin commands: `/dashboard refresh`, `/link-admin list` and `/link-admin remove`.
- Optional Linked role, given to members once they link.
- A read-only self-check on every start that logs one line per dependency, with counts only.

- Security: two hosts only (`discord.com` and `gateway.discord.gg`), no red-warning permission,
  and logs that hold counts only: no ids, names, titles or invite link.

[1.2.0]: https://github.com/NotCavnfox/holyarrs-discord/releases/tag/1.2.0
[1.1.0]: https://github.com/NotCavnfox/holyarrs-discord/releases/tag/1.1.0
[1.0.1]: https://github.com/NotCavnfox/holyarrs-discord/releases/tag/1.0.1
[1.0.0]: https://github.com/NotCavnfox/holyarrs-discord/releases/tag/1.0.0
