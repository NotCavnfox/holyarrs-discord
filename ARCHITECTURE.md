# Architecture

One pure-Go binary (`CGO_ENABLED=0`) run by HolyArrs in its plugin sandbox. It never listens on
a port: it dials out to the Discord gateway and long-polls HolyArrs.

## Shape: ports and adapters

```text
                 +--------------------- features ----------------------+
                 | linking  dashboard  announce  requests  (fun, vote) |
                 +---------------------------+-------------------------+
                                             | depends only on
                                   +---------v---------+
                                   |   internal/core   |  domain types + ports
                                   +---^-----^-----^---+
                      implements      |     |     |      implements
        +-----------------------------+     |     +---------------------------+
        | internal/holyarrs                 |                internal/discordgw |
        | HTTP client, hooks, events        |      discordgo gateway + REST    |
        +-----------------------------------+----------------------------------+
                    internal/postergrid (pure: posters in, one JPEG out)
                    internal/store (JSON files)   internal/links (link book)
                    internal/config (env)         internal/app (bus, router, runner)
                                      main.go wires it all
```

Rules:
- `internal/core` imports only the standard library. Everything else imports `core`.
- Features import `core` only: never `discordgo`, never the HolyArrs wire format, never each other.
  The one exception is `internal/postergrid`, a pure helper (bytes in, JPEG out) the dashboard uses.
- Adapters translate wire shapes to `core` types and wire errors to `core.Err*`.
- Only `main.go` names concrete types. Only `internal/discordgw` imports `discordgo` or `gorilla/websocket`.
  Only `internal/postergrid` imports `golang.org/x/image`.
- A new feature is a new package under `internal/features/` plus one line in `main.go`.

## Packages

| Package | Owns |
|---|---|
| `internal/core` | Domain types, ports (`HolyArrs`, `Discord`, `Store`, `Links`, `Events`), `Feature`, `Deps` |
| `internal/config` | Reads `HOLYARRS_PLUGIN_*` into `core.Config`, validates, never logs secrets |
| `internal/store` | `core.Store`: `<data>/<name>.json`, write to temp file then rename |
| `internal/links` | `core.Links` over the store (`links.json`), mutex-guarded, indexed both ways |
| `internal/holyarrs` | `core.HolyArrs`: Bearer client, 429 backoff (and, where HolyArrs sends `Retry-After`, a hold on that call path for as long as it asked), 6-call concurrency cap, stdin events, pages hook, Home widget |
| `internal/discordgw` | `core.Discord`: gateway session, command registration, interaction mapping |
| `internal/selfcheck` | Read-only startup pass over the `HolyArrs` reads and the Discord probe; one log line per check, counts only |
| `internal/app` | Event bus (fan-out, drop when slow), interaction router, feature runner, shutdown |
| `internal/features/linking` | `/link`, `/unlink`, `/whoami`, `/link-admin`, the link reconcile loop, Linked role, the plugin page, the Home widget |
| `internal/postergrid` | Draws up to 9 posters as one 3x3 JPEG (900x1338); `Fit` decodes one JPEG, PNG or WebP and scales it to a cell (pictures over 8 megapixels are refused before decoding); draws the title in a cell with no poster |
| `internal/features/dashboard` | Self-updating tiles: one pinned message per tile, edited in place; the poster grids of Recently added and Coming up; Leaving soon, not made on a HolyArrs without that list |
| `internal/features/announce` | New-title posts, held until the title has a file (`library.add` or the first `library.import`); ready DMs, on `request.available` only, to whoever asked for the title and has alerts on |
| `internal/features/requests` | `/status`, `/request`, `/search`, `/privacy`; approved/declined DMs for bot-made requests to members with alerts on; forgets a member's requests when their link goes |
| `internal/features/fun` | `/random`: keeps the ids and kinds of the library's movies and shows for 10 minutes, and looks up at most 5 picks to find one with files. `/leaderboard` and the weekly recap: reads the watch totals every 30 minutes, keeps each person's plays at the start of the week, posts the recap when the week ends |
| `internal/features/staff` | Staff alerts: collects the download, health and needs-a-decision events for 30 s, posts up to 5 one by one or more as one summary in the staff channel, and skips an alert it posted in the last 6 hours (kept in memory only) |
| `internal/features/fun` (1.2) | movie night, trivia, automatic roles |
| `internal/features/vote` (1.3) | `/purge-vote`, ballots, admin confirm, audit log |

## Runtime

`main` -> config -> store -> links -> adapters -> features -> `app.Run`:
1. One goroutine pumps `HolyArrs.Events` (stdin lines) into the bus; each feature gets its own
   channel. It starts first, because reading stdin is also how a stop is noticed.
2. `app` collects every feature's commands and opens Discord with them. A failed open (network
   or DNS blip, bad token) is logged and tried again with backoff (1 s doubling to 2 min) until
   it works or the plugin is stopped; the process never exits over it.
3. Once Discord is open each feature's `Run` gets its own goroutine. A feature that fails is logged and restarted
   with backoff; it never takes the others down.
4. Slash commands go to the owning `Command.Handle`. Button presses go to the feature named by
   the `CustomID` prefix (`"<feature>:<action>[:<arg>]"`).
5. On SIGTERM or stdin close: cancel the context, wait up to 2 s for features, give running
   interactions up to 2 s to reply, save state, close Discord, exit 0. HolyArrs kills the plugin
   5 s after SIGTERM.

## State (plugin data folder)

| File | Owner | Holds |
|---|---|---|
| `links.json` | links | Discord id, HolyArrs user id and name, privacy flag, `alerts_off` (written only when alerts are off, so older files read as on) |
| `pending.json` | linking | Discord id and expiry of each code that is waiting to be typed (never the code) |
| `tiles.json` | dashboard | message id per tile, last content hash, poster retry count |
| `announced.json` | announce | ids of every title already in the library or posted (never trimmed; seeded from the library on first start), plus the last 500 ready-DM keys |
| `myrequests.json` | requests | requests made through the bot, and web-app requests found once approved, per member, each with the HolyArrs user it was made as; a member's entries go when their link goes |
| `recap.json` | fun | when the week began and each person's plays at that moment, keyed by HolyArrs user id or a hash of a media-server account name |
| `votes.json` | vote | open and closed ballots |

Everything is rebuildable. Links are rebuilt from HolyArrs on the next reconcile pass, but the
privacy choice is then back to hidden and alerts back to on; a lost tile file just makes new
messages. `store.New` removes `*.tmp` files a killed save left behind.

The link book publishes `link.changed` and `link.removed` on the bus after every saved change
(`main` wires `Book.OnChange` to `Bus.Publish`). The dashboard redraws on both, so a name leaves
Top watchers within seconds of `/privacy show_watching:off` or an unlink; the requests feature
drops the member's stored requests on `link.removed`.

## Linking

HolyArrs holds the links and is the source of truth. A plugin can list its own links
(`Links`) and remove one (`RemoveLink`); `links.json` is a copy that also keeps the name and the
privacy choice.

1. `/link` takes no options. It refuses a member who is already linked (they run `/unlink`
   first). Otherwise it asks for a code with the member's Discord id as the external id
   (`NewLinkCode(discordID)`), notes the member and the expiry in `pending.json`, and shows the
   code to that member only. It is valid 10 minutes. Running `/link` again gives a fresh code;
   HolyArrs replaces the old one. Any number of members can be waiting at once. HolyArrs 1.3.18
   also returns a link path (its URL base plus `/settings/account?link=<code>`); when the owner set
   the HolyArrs address, the reply gets a link button to that address plus the path. The code text
   stays as the fallback.
2. The member types the code in HolyArrs under My account, Linked plugins. HolyArrs then holds a
   link from that user to the Discord id.
3. A reconcile loop reads `Links` once at start, every 5 seconds while a code is waiting, and
   every 5 minutes otherwise. `/link` and `/unlink` wake it. Each pass:
   - A link in HolyArrs whose external id is not linked in the bot is adopted: the name comes
     from `Users` (the id as text if the user is not listed), the link is saved with the name
     hidden from watch activity and alerts on, the pending entry is dropped, the Linked role is
     given and the member gets a DM. The DM says they will get a message when a request of theirs
     is approved, declined or available and that `/privacy alerts:off` turns these off. No pending entry is needed, because the external id can only come from a
     code this plugin asked for. External ids that are not 15 to 21 digits are ignored.
   - HolyArrs keeps one link per user, so two users can hold the same Discord id. The bot keeps
     the one it already has, else the oldest (lowest user id on a tie), and calls `RemoveLink`
     for the others. This also covers a linked member typing a code from a second account.
   - A link in the bot that HolyArrs no longer holds is removed, with the Linked role.
   - Pending entries past their expiry are dropped.
4. Nothing is removed unless `Links` answered with a list. On an error the pass changes nothing.
5. `/unlink` calls `RemoveLink` first and removes the local link only when that worked.
   `/link-admin remove` does the same for another member; `/link-admin list` shows who is linked.

A HolyArrs without these routes answers 404 or 405, which the adapter reports as
`core.ErrUnsupported`. Then `/link` and `/unlink` say that a newer HolyArrs is needed, existing
links are left alone, and the loop logs one warning and stays on the 5-minute wait.

Link codes appear only in the private reply to `/link` (in its text and its button). They are not
stored or logged.

The plugin page is an owner-only setup note: HolyArrs opens plugin pages for the owner only and
its sandbox blocks external links, so the invite is shown as text to share.

Members are reached through the Home widget instead (`ENABLE_HOME_WIDGET`, on by default): a
"Discord" card with the invite as text, a "Link your account" row that opens `/settings/account`,
and the number of linked members. `Run` publishes it on start and again when the link count
changes (checked after each reconcile pass and each `/unlink`); a failed publish is logged and retried with backoff (5 s
doubling to 5 min) and never stops the feature. HolyArrs keeps the card until the plugin stops, so
there is no keep-alive.

## Poster-grid tiles

Recently added and Coming up show the 9 newest titles and the next 9 releases as one picture,
attached to the tile message and shown through the embed image (`attachment://added.jpg`,
`attachment://upcoming.jpg`). The embed description is a numbered list in grid order (left to
right, top to bottom), so the tile reads without the picture. An empty tile stays text only.

1. The tile hash covers the text plus each cell's title id and poster reference. When it equals
   the saved hash, nothing is read, drawn or uploaded, and no Discord call is made: a tile message
   deleted in Discord is noticed only when the content next changes. `/dashboard refresh` skips
   this check and draws every tile, so it also puts a deleted tile back.
2. Otherwise each distinct stored poster is read once through `HolyArrs.Artwork`, at full size
   (at most 5 MB), and `postergrid.Fit` scales it down to its cell at once, so only cell-sized
   pictures are kept. A poster over 5 MB or over 8 megapixels, or one that does not decode at
   full size, is drawn from HolyArrs's own 250 px JPEG (`?size=250`, at most 1 MB) instead. A
   poster HolyArrs holds only as a TMDB link is read the same way through HolyArrs's TMDB route
   (`original` read as w500, the small copy is w185); a 429 there is not retried, so the cell is
   text this round and the read counts as one that may pass (step 4). A title with no poster to
   read, a missing picture, or one that is unusable at both sizes gets a dark cell with its name.
   Cells past the last title stay empty.
3. `postergrid.Compose` draws the JPEG (quality 85, well under 1 MB) and the message is edited in
   place. The Discord adapter drops the old attachment on every edit, so there is always one.
4. A read that failed for a reason that may pass (not "no such picture", not "no permission") is
   tried again on the next refreshes, 3 draws in all, then left until the content changes.

## What HolyArrs does and does not give a plugin

- Events arrive as JSON lines on stdin (`access.events`); stdin closing means stop.
- Watch data: totals per person, and last-watched per title. Never who watched which title, and
  no now-playing. Hence the tiles: Recently added, Recently watched (titles only), Top watchers
  (opt-in names), Coming up.
- Requests cannot be listed: `GET /asks` answers a plugin with an empty list and refuses
  `X-Holyarrs-For-User` on reads. The bot knows requests it made itself (`myrequests.json`, kept
  current from request events), and can ask who requested a library title (`AskedBy`). That
  drives ready pings, and on an approved or available event it also finds the linked members
  who asked in the web app, so `/status` lists their request from approval on.
- Stored posters can be read (`Artwork`, under `library.read`). A poster that is still a TMDB link
  is read through HolyArrs's TMDB route (`/api/v1/artwork/tmdb/<size>/<file>`), which fetches it
  once and keeps it; a 429 there (with `Retry-After`) leaves that cell as text for the round. Any
  other outside link cannot be read: its host is not in `access.hosts`.
- Pages are for the owner only. A Home widget (one card of plain text rows, links to HolyArrs
  pages only) is shown to every signed-in user; it is the only on-site way to reach members.
- Exact wire shapes: `docs/holyarrs-api.md`.

## Limits designed for

- HolyArrs: about 600 calls a minute, 8 at once. The client queues behind a semaphore and backs
  off on 429. A 429 with `Retry-After` (the weekly request limit, the TMDB picture budget) is not
  retried: the error carries the wait (`core.RetryAfter`) and later calls on that path are
  answered at once until then (TMDB reads: at most 10 minutes; one person's requests of one kind:
  at most an hour, since the owner can change the limit). Dashboard reads are cached per refresh so tiles share one fetch.
- Discord: edits to tiles only when the rendered content hash changes.
- 512 MiB, 1 CPU: no in-memory library copy. Posters are read only when a grid tile changed, 3 at
  a time, at full size (at most 5 MB each, 20 s limit), and decoded and scaled to a cell one at
  a time (8 megapixels at most, checked before decoding). One picture of that largest size
  allocates about 45 MiB (JPEG) to 65 MiB (PNG) while it is scaled; a real 500x750 poster about
  9 MiB. A scaled cell is 0.5 MiB.
- No UDP: no voice features.

## Privacy and safety

- A person's name appears next to watch activity only when their link has `ShowWatching`.
- The approved, declined and "available" DMs go to a linked person unless their link has
  `AlertsOff` (`/privacy alerts:off`).
- The bot token lives only in the secret setting; it is never written to disk or logs.
- Logs are counts only: no Discord ids, HolyArrs user ids, guild, channel or role ids, and no
  invite link. The start-up line shows set/unset for each of them.
- Text from HolyArrs and Discord is data. Titles are escaped before they go into messages, and so
  is the subject and text of a staff event (HolyArrs has already taken links, full paths and
  people out of it). Staff alerts go to the staff channel only, never to members or the log.

## Testing

Features are tested against in-memory fakes of the ports; adapters are tested with
`httptest` (HolyArrs) and mapping tests (Discord). Nothing in `go test` touches the network.
