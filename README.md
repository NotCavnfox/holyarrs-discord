<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/banner-light.svg">
    <img src="docs/assets/banner-dark.svg" alt="HolyArrs Discord plugin: your library, requests and ready pings in your Discord server" width="100%">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/NotCavnfox/holyarrs-discord/actions/workflows/ci.yml"><img src="https://github.com/NotCavnfox/holyarrs-discord/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/NotCavnfox/holyarrs-discord/actions/workflows/codeql.yml"><img src="https://github.com/NotCavnfox/holyarrs-discord/actions/workflows/codeql.yml/badge.svg?branch=main" alt="CodeQL"></a>
  <a href="https://github.com/NotCavnfox/holyarrs-discord/releases"><img src="docs/assets/badge-holyarrs.svg" alt="Needs HolyArrs 1.3.2 or newer"></a>
  <a href="LICENSE"><img src="docs/assets/badge-licence.svg" alt="Licence: MIT"></a>
</p>

<h3 align="center">Your HolyArrs library, in your Discord server.</h3>

<p align="center">A Discord bot that runs inside <a href="https://github.com/HolyArrs/HolyArrs">HolyArrs</a> as a sandboxed plugin.<br>Members link their account with a one-time code, request titles from Discord,<br>and get a message when their request is ready to watch.</p>

<p align="center">
  <a href="#what">What it does</a> ·
  <a href="#setup">Set up</a> ·
  <a href="#commands">Commands</a> ·
  <a href="#settings">Settings</a> ·
  <a href="#security">Security and privacy</a> ·
  <a href="#future">Future</a> ·
  <a href="#contributing">Contributing</a>
</p>

> [!NOTE]
> Needs HolyArrs 1.3.2 or newer. You bring your own Discord application and bot token.
> This plugin is not made by or affiliated with Discord or HolyArrs.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/flow-light.svg">
    <img src="docs/assets/flow-dark.svg" alt="How linking works: a member runs /link in Discord and gets a private code, types it in HolyArrs under My account, the bot confirms the link, and from then on they request titles and get ready pings as themselves" width="100%">
  </picture>
</p>

<a id="what"></a>

## ✨ What 1.2 does

| | |
|---|---|
| 🔗 **Linking** | `/link` gives a private one-time code, and a button that opens HolyArrs with the code filled in. Confirm it there and the two accounts are linked. |
| 🖼️&nbsp;**Poster&nbsp;tiles** | Pinned tiles that update themselves: Recently added and Coming up as 3x3 poster grids, plus Recently watched, Top watchers and Leaving soon. |
| 🙋 **Requests** | `/search` and `/request` ask for a movie or show as the linked person, under their own limits in HolyArrs. |
| 📋 **Status** | `/status` shows where your requests stand. |
| 🔔&nbsp;**Ready&nbsp;pings** | A DM when your request is approved, declined or available. `/privacy alerts:off` turns them off. |
| 📣&nbsp;**Announcements** | A post in a channel you choose when a new title has its first file. |
| 🏠&nbsp;**Home&nbsp;card** | A Discord card on the HolyArrs Home page with the invite link and how to link. |
| 🚨&nbsp;**Staff&nbsp;alerts** | Failed downloads, refused imports, health warnings and titles that need a decision, posted in a staff channel. |
| 🌍 **Languages** | English, French, Spanish, German, Italian and Portuguese. Commands, replies and DMs follow each member's Discord language; public channels use the Default language setting. |
| 🕶️&nbsp;**Privacy&nbsp;first** | Names show next to watch activity only for members who opt in. |

It deletes nothing, and it has no voice features.

<p align="center">
  <img src="docs/assets/sample-grid.jpg" width="340" alt="A 3x3 poster grid with numbered cells; one cell shows a title instead of a poster">
  <br>
  <sub>A grid tile as the plugin draws it. The posters here are made-up stand-ins, not real titles.<br>Cell 6 shows what a title without a stored poster looks like.</sub>
</p>

<details>
<summary><b>Each feature in detail</b></summary>

- **Linking.** A member runs `/link` and gets a private one-time code, valid for 10 minutes. They
  type it in HolyArrs under My account → Linked plugins. With the HolyArrs address set (and
  HolyArrs 1.3.18 or newer), the reply also has a **Link in HolyArrs** button that opens My account
  with the code filled in, so they only check it and confirm. The bot notices within a few seconds and
  sends them a direct message (DM). The DM also says that they will get a message when a request
  of theirs is approved, declined or available, and that `/privacy alerts:off` turns those off.
- **Home card.** A "Discord" card on the HolyArrs Home page shows every signed-in user the invite
  link as text, how to link, and how many members have linked.
- **Owner page.** A "Discord" page under Plugins shows the owner the invite link and the steps to
  share with members.
- **Dashboard.** Five pinned messages ("tiles") in one channel, edited in place when their content
  changes:
  - Recently added: the 9 newest titles as a 3x3 grid of posters, with a numbered list under it in
    the same order.
  - Coming up: the next 9 releases in the coming 14 days, as the same kind of grid and list, with
    dates. Episodes of one show out on the same day share one cell (`S02E01–E08`). A release with
    no time (a movie, or an episode with no known air time) shows as a date.
  - Recently watched: up to 10 titles and when each was last finished. No names.
  - Top watchers: people ranked by plays. A name shows only for a member who opted in with
    `/privacy show_watching:on`. Everyone else is counted in one closing line without a name.
  - Leaving soon: up to 10 titles that HolyArrs's clean-up rules will remove, soonest first, with
    when each goes. It says "Nothing is leaving soon." when the list is empty. Needs HolyArrs
    1.3.18; on an older HolyArrs this tile is not made.

  A title with no stored poster gets a dark cell with its name in it.
- **Announcements.** A post in a channel you choose when a new title has its first file. A title
  that is only wanted (an approved request, for example) is not posted until then. More than 5 new titles
  within a minute become one summary post.
- **Requests.** `/search` and `/request` find a movie or show and request it as the linked person,
  under that person's own limits and approval rules in HolyArrs. `/status` shows where their
  requests stand.
- **Random pick.** `/random` replies in the channel with one random movie or show from the
  library that has files, with its poster. `kind:movie` or `kind:show` narrows it.
- **Leaderboard.** `/leaderboard` shows who watched the most this week or of all time, and your
  own plays. Only members who opted in with `/privacy show_watching:on` are named; everyone else
  is counted without a name.
- **Weekly recap.** Once a week, a post in the announcements channel with the titles that arrived
  and the week's top watchers, under the same naming rule. Nothing is posted in a week with no
  new titles and no plays.
- **Messages about requests.** A linked member gets a DM when a title they asked for is available.
  This covers requests made in the HolyArrs web app too. For a request made through the bot, the
  member also gets a DM when it is approved or declined. `/privacy alerts:off` turns all of these
  off.
- **Staff alerts.** In a staff channel you choose: a download that failed, a finished download
  that was refused at import, a health warning and its recovery, a library folder that cannot
  be reached, low disk space, and a title that needs a decision. Members get none of it.

</details>

<a id="setup"></a>

## 🚀 Set up

1. At discord.com/developers, create an application and add a bot. Copy the bot token. The bot
   needs no privileged intents.
2. Invite the bot to your server with the `bot` and `applications.commands` scopes and these
   permissions: View Channel, Send Messages, Embed Links, Attach Files, Manage Messages (to pin
   the tiles), and Manage Roles if you set a Linked role.
3. In HolyArrs, open the Plugins page, install Discord and approve its hosts and permissions.
4. Fill in the settings below. Bot token and Server id are required. The plugin waits until both
   are set, and restarts each time you save.
5. Share the invite link with your members. They join the server, run `/link`, and type the code
   in HolyArrs under My account → Linked plugins.

To copy a server, channel or role id in Discord, turn on Developer Mode, then right-click the item
and choose Copy ID.

<a id="commands"></a>

## 💬 Commands

| Command | Who | What it does |
|---|---|---|
| `/link` | Everyone | Starts linking and shows a private one-time code. With the HolyArrs address set, also a button that opens HolyArrs with the code filled in |
| `/unlink` | Linked | Removes your link from the bot and from HolyArrs |
| `/whoami` | Everyone | Shows which HolyArrs account you are linked to, and your privacy and alert choices |
| `/privacy` | Linked | Shows your current choices |
| `/privacy show_watching:<on/off>` | Linked | Chooses whether your name shows on Top watchers. Off by default |
| `/privacy alerts:<on/off>` | Linked | Chooses whether you get DMs about your requests: approved, declined and available. On by default |
| `/search query:<text>` | Linked | Searches movies and shows. Shows up to 5 results, each with a Request button |
| `/request title:<text>` | Linked | The same search. One clear match gets a single Confirm request button |
| `/status` | Linked | Shows your requests that are in progress, each with its state. With none in progress, your last 3 available requests. A request made in the HolyArrs web app is listed once it is approved |
| `/random` | Everyone | Picks a random movie or show that is in the library, and shows it to the channel |
| `/random kind:<movie/show>` | Everyone | The same, only movies or only shows |
| `/leaderboard` | Everyone | Shows the top watchers of this week, and your own plays if you are linked |
| `/leaderboard period:<week/all>` | Everyone | The same for this week or for all time |
| `/dashboard refresh` | Admin | Redraws every tile now, and makes a new message for a tile that was deleted |
| `/link-admin list` | Admin | Shows who is linked |
| `/link-admin remove member:<member>` | Admin | Removes that member's link, as their `/unlink` would |

Every reply to a command is visible only to the person who ran it, except `/random`, whose pick
everyone in the channel sees. Request buttons work for 15 minutes, and only for the member who
searched.

An admin is a member with the Admin role from the settings, or with Manage Server or Administrator
in Discord.

`/search` and `/request` exist only while Requests from Discord is on. `/dashboard` exists only
while Dashboard tiles is on and a dashboard channel is set.

<a id="settings"></a>

## ⚙️ Settings

| Setting | Default | Notes |
|---|---|---|
| Bot token | none | Required. Secret. From the Bot tab of your application |
| Server id | none | Required |
| Invite link | none | An `https://` invite. Shown as text on the Home card and on the owner page |
| HolyArrs address | none | The address members open HolyArrs at, like `https://media.example.com`. Only the scheme and host are used. With it, `/link` also shows a button that opens My account with the code filled in. Needs HolyArrs 1.3.18; on an older HolyArrs, `/link` shows the code alone |
| Dashboard channel id | none | Channel for the tiles. Empty turns the tiles off |
| Announcements channel id | none | Channel for new-title posts. Empty turns the posts off. DMs about available requests are still sent |
| Staff channel id | none | Channel for staff alerts: failed downloads, refused imports, health warnings and recoveries, a folder that cannot be reached, low disk space, and titles that need a decision. Empty turns them off. Use a channel only staff can read |
| Admin role id | none | Members with this role can use the admin commands |
| Linked role id | none | Optional. Role given on link and removed on unlink |
| Tile refresh (minutes) | 5 | 1 to 1440. Tiles also refresh a few seconds after a library or request event, and after a link or `/privacy` change |
| Dashboard tiles | On | The tiles and `/dashboard refresh` |
| Announcements and ready pings | On | New-title posts and the DM when a request is available |
| Weekly recap day | Sunday | Day the weekly recap is posted in the announcements channel; needs Announcements on. Off posts none, and the `/leaderboard` week then ends on Sunday |
| Weekly recap hour (UTC) | 18 | 0 to 23, in UTC. The hour the week ends and the recap is posted |
| Requests from Discord | On | `/search` and `/request`. `/status` and `/privacy` stay on |
| Discord card on Home | On | The Home card |
| Default language | en | `en`, `fr`, `es`, `de`, `it` or `pt` for public channels (dashboard, announcements, staff alerts, Home card) and fallback. Slash commands and replies follow each member's Discord language. Order: the member's Discord language, then this setting, then English. Command names stay English for clients set to English |

<a id="security"></a>

## 🔒 Security and privacy

- **Sandboxed.** HolyArrs builds the plugin from this source, signs it and runs it in a sandbox. It can reach only the two hosts and the permissions listed below, and write only in its own data folder.
- **Two hosts, both Discord.** No analytics, no tracking, no other website.
- **No red-warning permission.** It cannot delete or change your media.
- **Your token stays yours.** The bot token is a secret setting. It is never written to disk by the plugin or to the log.
- **Quiet logs.** The log holds counts only: no ids, no names, no titles, no invite link.
- **Found a problem?** Report it privately: [SECURITY.md](SECURITY.md).

### What it can reach

HolyArrs shows these lists before install. The plugin can reach nothing else.

| Host | Why |
|---|---|
| `discord.com` | The Discord API: commands, messages, DMs, pins and roles |
| `gateway.discord.gg` | The live connection that delivers slash commands and button presses. The bot reconnects to this same address |

| HolyArrs permission | Why |
|---|---|
| `library.read` | Title details, the list of titles behind `/random`, watch totals, the watched list, the Leaving soon list, the title search behind `/search`, and stored posters (it covers `library.artwork.read`) |
| `calendar.read` | The Coming up tile |
| `discover.home.read` | The Recently added tile, read from Home's "Just arrived" row |
| `requests.read` | Who asked for a title, to send the "available" DM |
| `requests.change` | Making a request as the linked person |
| `requests.users.read` | Link codes, the list of links, and the HolyArrs user name shown to a linked member |
| `pages.add` | The owner page under Plugins |
| `pages.home-widget` | The Discord card on Home |

| Event | Why |
|---|---|
| `library.add` | New-title posts for a title that already has files, and a tile refresh |
| `library.import` | New-title posts for a title whose first file has just arrived, and a tile refresh |
| `request.made` | A tile refresh |
| `request.approved`, `request.declined` | Keeping `/status` current, the approved and declined DMs, and a tile refresh |
| `request.available` | The "available" DM, keeping `/status` current, and a tile refresh |
| `download.failed`, `download.rejected` | Staff alerts about a download that failed or was refused at import |
| `system.health`, `system.folder_unreachable`, `system.disk_low` | Staff alerts about the server's health |
| `library.needs_decision` | A staff alert when a title needs a decision |

The plugin asks for no extra folders and no red-warning permission.

### What it stores

The plugin keeps small JSON files in its own data folder:

| File | Holds |
|---|---|
| `links.json` | Discord id, HolyArrs user id and name, the privacy and alert choices, and the member's Discord language (set when they link, updated when they run `/privacy`) |
| `pending.json` | Discord id and expiry of each link code that is waiting. Never the code |
| `tiles.json` | The message id and a content hash for each tile |
| `announced.json` | Which titles were posted and which "available" DMs were sent, so nothing is sent twice |
| `myrequests.json` | Each member's requests: made through the bot, or made in the web app and found once approved. Up to 50 per member |
| `recap.json` | When the week began and each person's play count at that moment, by HolyArrs user id, or by a short hash of the account name for a media-server account with no HolyArrs user. No names |

- The bot token and link codes are never written to disk or to the log. The log holds counts
  only: no Discord ids, no HolyArrs user ids, no channel, role or server ids and no invite link.
- Nothing is sent anywhere except Discord and your own HolyArrs.
- Posters in the grid tiles are read from HolyArrs, scaled down in the bot and uploaded to
  Discord as one picture. The bot
  fetches no picture from any other host. In a new-title post or a search result, a poster that
  HolyArrs holds only as an outside `https` link is passed to Discord as a link, and Discord loads
  it.
- The member's Discord language is stored with their link, to choose the language of DMs. It is
  removed with the link.
- A member's name appears next to watch activity only if they turn it on with
  `/privacy show_watching:on`.
- A linked member gets a DM when a request of theirs is approved, declined or available unless
  they turn these off with `/privacy alerts:off`. `/privacy` with no option shows both choices.
- Turning `show_watching` off, or unlinking, takes the name off Top watchers within seconds.
- `/unlink` removes a member's link from the bot and from HolyArrs. A link removed in HolyArrs
  (My account → Linked plugins) is removed from the bot within 5 minutes. When a link goes, by
  `/unlink`, `/link-admin remove` or in HolyArrs, the member's entries in `myrequests.json` go
  with it.
- Removing the plugin in HolyArrs deletes its data folder.

<a id="limits"></a>

## 🧭 Known limits

<details>
<summary><b>The full list</b></summary>

- `/status` lists a request made in the HolyArrs web app only once it is approved. HolyArrs gives
  a plugin no way to read a person's requests and names nobody on a request event; but it does
  say who asked for a title that is in the library, and an approved title is. So a web-app
  request that is still waiting for approval, or was declined, is not shown. The "available" DM
  covers web-app requests either way.
- `/status` knows four states: waiting for approval, approved, available and declined. HolyArrs
  does not tell a plugin whether an approved request is being searched for or downloaded.
- `/privacy alerts` is one switch for every request DM: approved, declined and available. They
  cannot be chosen one by one.
- A tile message deleted in Discord comes back when its content next changes, or at once with
  `/dashboard refresh`.
- Staff alerts are collected for 30 seconds: up to 5 get a post each, more become one summary.
  The same alert is not posted again within 6 hours. A health recovery is its own post; the
  warning it ends is not edited.
- A staff alert shows HolyArrs's own text for the event. HolyArrs takes links, full paths and
  people's names out of it before a plugin sees it. Anyone who can read the staff channel can
  read release names and health messages, so keep that channel to staff.
- A stored poster over 5 MB or over 8 megapixels is drawn from HolyArrs's 250 px copy instead, so
  that one cell looks soft.
- If Discord cannot be reached at start (or the bot token is wrong), the plugin stays running and
  tries again, waiting up to 2 minutes between tries. The log has one line per failed try.
- A poster HolyArrs lists but no longer holds also gets a cell with the title's name. HolyArrs
  keeps posters in a store with a size cap and drops the least used when it is full, so this
  shows up on large libraries. The log then has a line `posters not drawn` with `not found`.
- Poster tiles use posters HolyArrs has stored, and TMDB posters that HolyArrs fetches and keeps
  for the bot (the bot itself never calls TMDB). A poster from anywhere else (`static.tvmaze.com`,
  for example) gets a cell with the title's name, because those hosts are not in the plugin's host
  list. When HolyArrs has fetched many new pictures in the last minute it asks the bot to wait;
  that cell shows the name and the poster is tried again on the next refreshes.
- Leaving soon shows HolyArrs's own list, so it is empty unless clean-up rules are set up there.
  It is only read: the bot never runs or previews the rules, and it cannot keep a title.
- Recently added follows Home's "Just arrived" row: titles from about the last two weeks.
- Recently watched shows finished titles only. A show counts once every episode with a file was
  watched. There is no "now playing", and HolyArrs never tells a plugin who watched which title.
- One Discord member links to one HolyArrs user. If two HolyArrs users type codes from the same
  member, the bot keeps the older link and removes the other.
- Linking needs HolyArrs 1.3.2. On an older HolyArrs `/link` and `/unlink` say that an update is
  needed.
- The week on `/leaderboard` and in the recap is counted by the bot, from play totals it reads
  every 30 minutes. A person HolyArrs first lists mid-week counts from that moment. The first
  week starts when the plugin is first run, and the recap time is in UTC.
- A recap that cannot go out within a day of its time, because the plugin was off or Discord
  refused it, is skipped. The next week starts then.
- The weekly recap lists titles from HolyArrs's "Just arrived" row, which holds at most 20.
- One Discord server per install.

</details>

<a id="future"></a>

## 🗺️ Future development

Planned, and possible with today's HolyArrs API. No dates. Each goal has an issue here; comment or
react there to say you want it.

The goals are grouped into versions, built in this order. Each version is a
[milestone](https://github.com/NotCavnfox/holyarrs-discord/milestones) that lists its issues:

| Version | Goals |
|---|---|
| [1.0.1](https://github.com/NotCavnfox/holyarrs-discord/milestone/5) | Fix: the "available" DM and the new-title post no longer go out before a file exists. Adds the `library.import` event, so owners approve the update |
| [1.1.0](https://github.com/NotCavnfox/holyarrs-discord/milestone/1) | Sharper posters, `/random`, weekly recap and `/leaderboard`, `/status` listing web-app requests once they are approved, staff alerts channel, the Link in HolyArrs button, a Leaving soon tile and TMDB posters on Coming up. Adds six events, so owners approve the update |
| [1.2.0](https://github.com/NotCavnfox/holyarrs-discord/milestone/6) | Six languages: English, French, Spanish, German, Italian and Portuguese |
| [1.3.0](https://github.com/NotCavnfox/holyarrs-discord/milestone/2) | Movie night, poster trivia and automatic roles |
| [1.4.0](https://github.com/NotCavnfox/holyarrs-discord/milestone/3) | Delete vote, alone in its version because it adds the red-warning `library.delete` permission |

| Goal | Notes | Tracking |
|---|---|---|
| Movie night poll and Discord scheduled event | Library search plus Discord polls | [#3](https://github.com/NotCavnfox/holyarrs-discord/issues/3) |
| Delete vote (`/purge-vote`) | An admin starts a vote from the clean-up list and confirms the result. Needs the red-warning `library.delete` permission, so it ships as its own version for owners to approve. HolyArrs 1.3.18 also allows a gentler "keep vote" on the Leaving soon list, which needs `library.change` instead | [#4](https://github.com/NotCavnfox/holyarrs-discord/issues/4) |
| Poster trivia and automatic roles | Small fun features; roles need Manage Roles in Discord | [#5](https://github.com/NotCavnfox/holyarrs-discord/issues/5) |

<a id="nice"></a>

## 🤝 Nice to haves (need HolyArrs changes)

These cannot be built until HolyArrs offers more to plugins. They sit in the
[Needs HolyArrs](https://github.com/NotCavnfox/holyarrs-discord/milestone/4) milestone with no
version; each moves to a version once HolyArrs makes it possible.

| Goal | What is missing in HolyArrs | HolyArrs issue | Tracking |
|---|---|---|---|
| "Connect" from My account with Discord sign-in, and joining the server in the same step. The other way round is done: `/link` has a button that opens HolyArrs with the code filled in (HolyArrs 1.3.18) | Plugins cannot receive an OAuth callback | [HolyArrs/HolyArrs#828](https://github.com/HolyArrs/HolyArrs/issues/828) | [#6](https://github.com/NotCavnfox/holyarrs-discord/issues/6) |
| `/status` showing web-app requests that are still waiting for approval or were declined, and download progress | A plugin cannot list a person's requests: `GET /asks` answers a plugin with an empty list and refuses `X-Holyarrs-For-User` on reads | Not filed yet | [#8](https://github.com/NotCavnfox/holyarrs-discord/issues/8) |
| Posters for upcoming titles whose poster is not on TMDB (TVmaze, for example). TMDB posters are done: HolyArrs fetches and keeps them for the bot | HolyArrs serves only TMDB pictures this way. The rest would need outside image hosts in the plugin's host list, or HolyArrs serving them for plugins | Not filed yet | [#11](https://github.com/NotCavnfox/holyarrs-discord/issues/11) |
| Back off for exactly as long as HolyArrs asks, for every call. Done where HolyArrs says: the weekly request limit and new TMDB posters | Plugin 429 replies for "calling too often" still carry no `Retry-After` | Not filed yet | [#7](https://github.com/NotCavnfox/holyarrs-discord/issues/7) |
| A DM when a request is approved, for requests made in the web app | Request events name no person, and `/asked-by` only takes a library title id, not a request id | Not filed yet | [#9](https://github.com/NotCavnfox/holyarrs-discord/issues/9) |
| A clickable invite on the Home card | Home card links can only point inside HolyArrs | Not filed yet | [#12](https://github.com/NotCavnfox/holyarrs-discord/issues/12) |
| A member-facing page in HolyArrs | Plugin pages open for the owner only | Not filed yet | [#13](https://github.com/NotCavnfox/holyarrs-discord/issues/13) |
| `/wrapped`, personal recently-watched | Watch data for plugins is totals per person and last-watched per title, never who watched which title | Not filed yet | [#14](https://github.com/NotCavnfox/holyarrs-discord/issues/14) |

Not planned: "now playing" and live playback activity. HolyArrs has no now-playing route and no
playback events for plugins.

<a id="contributing"></a>

## 🧑‍💻 Contributing

Open an issue before anything bigger than a small fix. Keep pull requests small: one fix or one
feature each. CI must pass before a merge. The details are in [CONTRIBUTING.md](CONTRIBUTING.md).
Report security problems as described in [SECURITY.md](SECURITY.md), not in a public issue.
Everyone taking part follows the [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).

<details>
<summary><b>Develop and build</b></summary>

You need Go, the version in `go.mod`. The tests never touch the network.

```sh
go vet ./...
go test -race ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -mod=readonly -o build/amd64/plugin .
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -mod=readonly -o build/arm64/plugin .
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -mod=readonly -o build/armv7/plugin .
```

To try a build on your own server, use HolyArrs developer mode: copy `holyarrs-plugin.json` and the
built `plugin` file into `<config folder>/plugins/_dev/discord/`, then choose Install from folder on
the Plugins page.

Design: [ARCHITECTURE.md](ARCHITECTURE.md). HolyArrs wire shapes:
[docs/holyarrs-api.md](docs/holyarrs-api.md).

</details>

<details>
<summary><b>Self-check</b></summary>

On every start, also while the plugin is still waiting for its settings, it tries each thing it
depends on once, read-only, and logs one line per check: `selfcheck check=<name> ok=true|false
n=<count> ms=<duration>`, with `err=<reason>` when it failed, then `selfcheck done passed=X
failed=Y`. The checks are `users`, `recently_added`, `watch_people`, `recently_watched`,
`upcoming`, `search`, `links`, `leaving_soon` (HolyArrs) and `discord` (Discord reachable through the proxy; no
bot token needed). Only counts are logged, never names, titles or ids. `links` failing with
"needs a newer HolyArrs" is expected on HolyArrs 1.3.1, and `leaving_soon` failing with it on
HolyArrs before 1.3.18. A failed check never stops the plugin.

</details>

<a id="releases"></a>

## 📦 Releases

Versions are plain tags like `1.0.0`, with no `v`. HolyArrs builds the plugin from this source at
the tagged commit, signs it and hosts it. So a release here carries no binaries, only notes.

A version with new features raises the middle number (`1.1.0`), a version with only fixes the
last (`1.0.1`). A new red-warning permission or a new host never rides along with other features:
it gets a version of its own, so owners see exactly what they approve. A version that adds an
event says so in its notes, because HolyArrs holds the plugin until the owner approves it.

- What changed in each version: [CHANGELOG.md](CHANGELOG.md).
- Release notes: [GitHub Releases](https://github.com/NotCavnfox/holyarrs-discord/releases).
- Install and update from the Plugins page in HolyArrs. Installing again takes the newest listed
  version.

## Licence

MIT. See [LICENSE](LICENSE).
