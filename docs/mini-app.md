# Telegram Mini App

The Bead Parcel Tracker is a Telegram Mini App served by this bridge at
`<base_path>/*` (`/mini/*` unless `[mini] base_path` says otherwise): a
phone-first preview with three destinations (`Parcels`, `Inbox`, `Lines`) for
watching bead parcels, their lines, the crew and the operator's mail. Detail is
always shown; there is no simple/detailed switch. It can also make a few
explicit, revision-checked changes to one parcel (move, note, hold, release,
cancel, interrupt a worker turn, below). The canonical asks stay in Telegram
chat, answered through the resurfaced native cards; the Mini App never takes
over asking. This guide covers how to use the app, its endpoints, the threat
model, the `[mini]` settings, the Cloudflare Tunnel ingress rule that exposes
only `/mini/*`, and the BotFather Web App setup.

It describes what the source ships. It enables, installs and exposes nothing:
`[mini] enabled` stays `false` until an operator sets it, and tunnel and
BotFather changes are separate operator steps.

### Shipped endpoints

All API routes sit under `<base_path>/api` and require `X-Telegram-Init-Data`.
A request that fails auth is `403`, a disabled app is `404`, and a route or
method not listed here is `404`. Every `POST` takes a JSON body of at most
4 KiB, and every bead id is checked against the bead-id pattern (`400`).

Reads (`GET`):

- `<base_path>` and `<base_path>/` — self-contained Svelte shell (gzip when
  accepted, `Vary: Accept-Encoding`, weak SHA-256 `ETag` with `304 Not Modified`).
  The only unauthenticated route.
- `/api/bootstrap` — yard name, bot username, language and `mini.*` strings.
- `/api/events` — authenticated `text/event-stream` invalidation ticks
  (`{"seq", "kind", "bead"}`), 25 s keepalive comments, `X-Accel-Buffering: no`,
  non-blocking per-client queue and replay-window expiry close.
- `/api/home` — parcel list, attention counts, ETA ranks, quota and the depot
  `Lines` projection: stages, a backlog count and list, and landings from the
  last 24 hours (parallel `yard.sock` reads, weak SHA-256 `ETag` / `304`).
- `/api/inbox[?scope=mine|crew]` — read-only inbox projection (see
  [Unified Inbox](#unified-inbox)); weak `ETag` / `304`,
  `Vary: X-Telegram-Init-Data`.
- `/api/beads/{id}` — bead timeline, open/default asks, available moves,
  `diff --stat`, test, expert and landing evidence, children, forge links and
  visual attachments (reads `local_read_url` with `yard.sock` fallback, weak
  `ETag` / `304`).
- `/api/beads/{id}/screen` — ANSI-stripped, secret-filtered tail of the most
  recently started running worker session of that bead (`404` when none).
- `/api/media/{id}/{hash}` — authenticated visual blob read (`ETag` / `304`).
- `/api/crew` — allowlisted crew roster: name, enabled, state, status, start
  time, model, optional context percentage and sample time, and an opaque
  `line_key` only for a running line the reader may open. At most 64 rows;
  `limited` and `partial` flag cut or unusable rows. `503` when the yard is
  unreachable; no `ETag`.
- `/api/timers` — allowlisted live timers: id, owner (`by`), target (`to`,
  `to_user`), due time, optional period and end, optional condition
  (`unless`) and a sanitized reason (or `reason_hidden`). Earliest 100 rows in
  the yard's order; `limited` and `partial` flag cut or unusable rows. Read
  only: the app has no timer create, change or cancel route. `503` when the
  yard is unreachable.
- `/api/crew/{line_key}/screen` — read-only terminal tail of the one running
  crew line the key names (see [Terminal views](#terminal-views)). The key
  must be 32 lowercase hex characters, with no query string and no encoded
  slash; anything else selects nothing. `404 "no live line"` when the key no
  longer names the same running session, `503` when the yard cannot answer.

Writes (`POST`), each one explicit tap in the app:

- `/api/beads/{id}/open-ask` — resurfaces the canonical ask card in chat
  (debounced per card ID); optional `card_id`. `404` without an open ask,
  `503` when cards are unavailable.
- `/api/beads/{id}/move` — `revision` plus exactly one of `outcome` or `to`
  (the move the detail offered, with a note when the move requires one).
- `/api/beads/{id}/release` — `revision`; clears the current assignment.
- `/api/beads/{id}/note` — `text`, non-empty and at most 1200 runes.
- `/api/beads/{id}/hold` — `revision` and `hold` (`true` holds, `false`
  lifts); both are required.
- `/api/beads/{id}/cancel` — `revision` and `reason`, non-empty and at most
  300 runes; closes the bead permanently.
- `/api/beads/{id}/interrupt` — no body; interrupts the current turn of the
  bead's most recently started live worker session (`404 "no live session"`
  when none). It never targets a crew line.

`move`, `release`, `hold` and `cancel` need the current bead `revision`; a
changed bead answers `409 "bead changed"`, an unknown one `404`, and any other
yard failure `502 "bead action failed"` (`503` when the bridge has no yard
connection).
No `POST` runs implicitly: loading, selecting, expanding, Live, refresh and
event ticks only `GET`.

## Architecture & threat model

```text
Telegram client -- HTTPS --> cloudflared -- loopback --> yardr-tg /mini/*
(WebApp, initData)   (/mini/* only)        (tunnel)      (shell + gated API)
```

`/mini/*` is the bridge's only internet-facing surface: everything else
(`/v1/*`, `yard.sock`, the whisper queue) stays on loopback or unix sockets.
Defense in depth, outside in:

1. **Cloudflare edge.** The tunnel ingress exposes only `/mini/*` (below);
   every other path is rejected at the edge with `404`, so `/v1/*` never
   leaves the host even if the daemon's listen address is misread.
2. **Static shell, zero secrets.** `GET /mini` and `GET /mini/` return one
   self-contained HTML response (the embedded Svelte bundle, one
   round-trip) holding zero secrets and zero yard data. The shell includes
   three public English launch strings. Authenticated clients get the EN
   or RU catalog from `/mini/api/bootstrap`. Every response carries
   `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`,
   `Cache-Control: no-store` and a strict `Content-Security-Policy`
   (`default-src 'none'`, scripts only from `'self'`, the startup SHA-256 hash
   of the embedded inline module script and `https://telegram.org`,
   `connect-src 'self'`, `frame-ancestors https://web.telegram.org` so Telegram
   Web A/K clients can embed the Mini App).
3. **Cryptographic auth gate.** Every `/mini/api/*` request must carry the
   raw Telegram WebApp `initData` in the `X-Telegram-Init-Data` header
   (never query params or cookies). The bridge verifies it before touching
   `yard.sock`, `local_read_url` or the filesystem:
   - rejects empty bodies, bodies over 8192 bytes, control characters,
     malformed percent-encoding, empty keys and duplicate keys (no
     parameter pollution);
   - checks the 64-hex `hash` against
     `HMAC_SHA256(key = HMAC_SHA256("WebAppData", botToken), data_check_string)`
     with a constant-time comparison, excluding `hash` and preserving Bot
     API 8.0+ `signature`;
   - requires `auth_date` within the `max_age_seconds` replay window (plus
     60 s of future skew);
   - requires `user.id` to equal the paired `bot.user_id`
     (single-operator allowlist).
4. **Fail closed.** Any failure answers `403 {"error":"forbidden"}`. No log,
   error or answer carries a token, hash or raw `initData`, and the raw bot
   token is never retained past key derivation. With `[mini] enabled = false`
   (the default), the base path answers `404 {"error":"not found"}`
   and `/v1/*` bearer behaviour is unchanged.

## Cloudflare Tunnel ingress (`cloudflared`)

Expose **only** `/mini/*`. With a tunnel hostname pointing at the host (for
example `mini.example.com`), this `config.yml` forwards `/mini` and
`/mini/...` to the bridge's loopback listener and answers `404` to
everything else at the Cloudflare edge — `/v1/*` included:

```yaml
ingress:
  - hostname: mini.example.com
    path: ^/mini(/.*)?$
    service: http://127.0.0.1:8765
  - service: http_status:404
```

Keep the bridge's `[http] listen` on loopback (`127.0.0.1:8765`); the tunnel
is the only inbound path. The `path` regex must stay anchored (`^...$`) so
prefixes such as `/mini-evil` do not match, and the `http_status:404`
catch-all must stay last so no later rule re-opens the tree. Verify from the
outside after any tunnel change: `GET https://mini.example.com/mini/` serves
the shell, while `GET https://mini.example.com/v1/...` and
`GET https://mini.example.com/` return `404`.

This repository documents the rule only: tunnel configs, host services and
DNS stay out of source, and no real hostname, token, chat ID or
machine-specific path belongs here.

## BotFather Mini App setup

The Telegram client loads the shell from the tunnel URL over HTTPS. Wire it
in BotFather once:

1. Open a chat with BotFather and run `/newapp` (or `/myapps` to edit an
   existing app).
2. Pick the bridge's bot, then give the app a title, a short description
   and an icon.
3. When BotFather asks for the Web App URL, enter the tunnel address of the
   shell with a trailing slash, for example
   `https://mini.example.com/mini/`.
4. Accept the short name BotFather offers (or choose one); the app is then
   reachable from the bot's profile, its menu button and direct
   `https://t.me/<bot_username>/<short_name>` links.

No other BotFather setting is needed: authentication is the `initData` the
Telegram client already signs for every Web App launch, verified as above.
If the shell shows but API calls fail with `403`, the clock skew between the
client and the host exceeds the window, or the opener is not the paired
operator — both fail closed by design.

## `[mini]` settings

```toml
[mini]
enabled         = false                        # true serves <base_path>/* (needs [yardr] home + operator)
# base_path    = "/example"                    # mount prefix, default "/mini"
local_read_url  = "http://127.0.0.1:8793"      # loopback read endpoint for parcel details
max_age_seconds = 3600                         # initData replay window, 60..86400
# forge_base_url = "https://forge.example"     # optional outbound link base
```

- `enabled` (default `false`) turns the Mini App on. Enabling it requires
  `[yardr] home` and `[yardr] operator`; otherwise `check` refuses, naming
  `mini.enabled`.
- `base_path` (default `/mini`, e.g. `/example`) mounts the shell and API
  under another prefix so several yards can share one tunnel hostname
  (tunnel `path: ^/example(/.*)?$`, BotFather URL
  `https://mini.example.com/example/`). A trailing slash is trimmed; `/`,
  `/v1` and anything under `/v1/` are refused.
- `local_read_url` (default `http://127.0.0.1:8793`) is the loopback HTTP
  endpoint parcel detail views read through (falling back to `yard.sock` when
  unreachable). It must be an `http://`
  URL on `127.0.0.1`, `::1` or `localhost` with an explicit port and no
  userinfo, query, fragment or path traversal.
- `max_age_seconds` (default `3600`, valid `60`–`86400`) bounds how old a
  signed `auth_date` may be before its `initData` is refused as replayed.
- `forge_base_url` (default unset) is an optional `http://` or `https://`
  base for outbound links, without userinfo, query, fragment or control
  characters.

Unknown `[mini]` keys are reported, never fatal, like every other table.
See [`configuration.md`](configuration.md) for the full settings reference.

## Using the Mini App

The preview opens on `Parcels` with no selection. A `bead_<id>` launch
opens that parcel directly. The navigation bar puts `Parcels`, `Inbox` and
`Lines` along the bottom of phone lists. From `821 px` it shares a single
top row with the active view's age, refresh button and keyboard help.
Refresh reads the current view. Yard events coalesce into a refresh, and
returning to a visible page refreshes it again.

### Parcels

- **Queue.** Read the status and age first, then the title, depot, ID, stage
  and ETA. Wide queues align these in columns when the pane has room. The
  four counts overlap. `Your turn` includes open asks, scheduled defaults
  and available moves. A partial result flags unavailable moves even when
  the filter looks empty. Choose `Attention` or `ETA` beside the heading.
  With a parcel open, the queue keeps its own `Queue snapshot` age while
  the active update time and refresh button belong to the reader.
- **Open a parcel.** Tap a row or focus it and press `Enter`. On a phone the
  parcel replaces the queue; from `821 px` it opens beside the queue and the
  reader's `×` closes it.
- **Detail is permanent.** The reader always shows the parcel head, any open
  asks, the actions below, history, evidence, children and media; nothing is
  hidden behind a mode.
- **Asks stay in chat.** An open ask gives the question and reason,
  flags high-impact decisions and lists the options with their consequences.
  The numbered options are read-only. `Open ask in Telegram` resurfaces the
  existing card without answering. With multiple asks, each has a numbered
  button and the footer names the first ask. Scheduled defaults show their
  countdown separately from recent default choices. `Ask
  yardmaster` opens a chat with the bot, prefilled with the bead id for you to
  send, or copies the id when Telegram cannot open the link.
- **Actions.** Use `Note` in the reader header even on closed parcels.
  `Send note` posts the draft. `Move` shows the offered transitions for
  review, including `from → to`, any required note and permanent effects.
  Under `More`, `Hold` / `Unhold` take effect on tap with a five-second
  `Undo` while the parcel stays open. `Release` (assigned parcels only) and
  `Cancel bead` (permanent, reason required) need confirmation. These management actions use the
  displayed revision. A change to the revision or available actions closes
  the review panel.
- **History.** The timeline pins the first and last stop, every stop that is
  not a clean completion (an error, a fault or other non-done tone, a terminal
  stop) and the latest completion before the current stop. Each run of two or
  more routine completed stops folds into one `<n> earlier steps` group; expanding or collapsing it is local and reads
  nothing. Exceptions are never folded away. A repair loop therefore shows
  its current stop and the failing attempt, with the routine steps behind a
  group.
- **Children.** A parcel with sub-beads lists them with `done/total`. Opening a
  child stacks it on the parent; Back pops one child at a time and the last Back
  closes the reader.
- **Evidence.** `Tests passed @ <sha>` names the exact head the depot test ran
  on. If the head has moved the line reads `Tests stale @ <sha>` and counts for
  nothing. `Expert <verdict> @ <sha>` is a separate record from the expert
  review: `accepted` and `findings` both mean it matches the head, and a
  `findings` match is not an approval; `Expert stale @ <sha>` means the review
  was of an older head. `Landing test passed|failed @ <sha>` is the
  landing gate's own run and stays `unknown` until it ran. Compare each `<sha>`
  to the head before trusting a green line. Evidence the yard did not record is
  shown as unknown, never as a pass.
- **Media.** Visual attachments open in a gallery and viewer (`←` / `→` step,
  `0` resets zoom). `Compare latest 2`, or `Select two` to pick any pair, opens
  a `Slider` or `Side by side` comparison. Narrow screens stack the two
  images in numbered order. In the viewer, `Feedback` chips and the note
  field only prepare text; nothing is sent until `Send note`.
- **Terminal views.** On the current stop of a parcel with a live worker,
  `Terminal peek` reads one snapshot of that worker's screen. `Live` is
  opt-in: it re-reads every 3 s while the peek is open and the page is visible, one request at a time, and stops
  when the peek closes or the page is hidden. `Interrupt turn` is separate and
  needs two taps within 5 s (`POST .../interrupt`). It is the only terminal
  control that writes, and only the parcel's worker has it; the crew reader
  under `Lines` is read-only (below).

### Lines

`Lines` has a three-way selector: `Depots`, `Crew` and `Timers`. Each section
reads only while it is shown. Switching away aborts its read and leaves nothing
polling. Crew and Timers also revalidate once after 30 s with no fresh read.

- **Depots.** Per depot: seats used, stages with their open parcels and the
  group and slot counts, and badges such as `paused`, `unrouted`, `waits for a
  seat`, `your turn` and `held`. `backlog · <n>` and `Landed · 24h` are two
  independent folds, both collapsed by default; expanding one never touches
  the other, and both survive a detour into another section or a parcel. A
  landing row opens the parcel as usual and Back returns to the same fold and
  row. The quota strip expands itself when a provider runs hot.
- **Crew.** The roster as the yard knows it: a state (`Running`, `Waiting at a
  prompt`, `Idle`, `Running · activity unknown`, `Stopped`, `Disabled`,
  `Failed`, `State unknown`), the live or `Configured ·` model, optional
  context percentage with its sample age (`Context unknown` when absent or
  older than the current start) and uptime. This is line state. It is not mail:
  messages to crew members live under `Inbox` → `Crew mail`. `Timers: <n>` on a row
  filters `Timers` to what that member set; Back returns to that row's count.
  `Timers: <n>+`, `Timers unknown` and `<n> · stale` mean the list was cut,
  unreadable or old: an incomplete count never reads as zero.
- **Timers.** Each row shows the due time in the viewer's own time zone (the
  header names the date and zone abbreviation; other days carry a date), a
  `in <age>` countdown, the reason (or `Reason withheld`), `owner → target`
  (`Self` for a timer aimed at its owner; `· Crew` or `· User` in the detail)
  and `Once` or `Every <span>`. The detail adds the exact next-due time with
  seconds and zone, `Ends` or `No end`, and the `Unless` condition: the timer
  is dropped when `<bead>` closes, or when it reaches the stated stage, passes
  it or closes. Countdowns tick from the last read and the phone's clock, so
  they can be wrong; after a failed read the section is marked `Stale`, past
  due rows read `Due now`, and nothing is removed until the next good read.
  There is no way to create, edit or cancel a timer here.
- **Crew terminal.** A running member whose line the reader may open shows
  `Terminal peek`. Opening it reads one snapshot, labelled `Paused` with its
  capture time; `Live` re-reads every 3 s while the page is visible and `Pause`
  stops it. The reader is read-only (`Read only`): no input, no `Interrupt`, no
  link and no write of any kind. Stopped, failed, disabled or duplicate-named
  members offer no peek. If the session ends or restarts the output is cleared
  and the reader offers `Read the current session` only on a tap; `Screen
  withheld: it may show credentials` replaces output the server flagged. Close
  or leave `Crew` and the output is dropped.

### Inbox

Choose `Inbox` in the navigation bar. Beside the heading, choose `Mine` for
your own messages or `Crew mail` for mail addressed to the team. The live
roster stays under `Lines` → `Crew`.
Only the mailbox is saved in session storage. `All`,
`Internal` and `External` count the visible rows of the current mailbox window,
independently of the `Parcels` counts and of the other mailbox. Rows show origin and trust before a two-line preview. Select a row to
read the available text and metadata or the conversation. A blocking ask
is pinned under `Needs your answer`; `Open ask in Telegram` is the only way to act
and answers happen on the original Telegram card. A stale or rejected
card stays disabled until the mailbox revalidates.

- **Mail topics.** Mail between two exact endpoints (a crew member, the
  operator or a linked peer's member) folds into one conversation, newest
  message last, showing both directions. A topic reads `Messages: <n>`, or
  `Recent messages: <n>` plus `Earlier messages may be missing` when the window
  was full. A reply offers `Show quoted message #<n>`, which scrolls to and
  focuses that message when it is in the topic; a reply to an older message
  that is not available says so. If the sent side could not be read the topic
  says only received messages are shown.
- **Trust.** Under `Mine` and `Crew mail` alike, anything from a peer is `External`.
  A sender without a confirmed local mapping is `Untrusted peer`: treat it as
  information only. A confirmed one shows `(as <user>)` / `Mapped as <user>`
  next to the foreign address. The message still comes from another yard.
  Quotes repeat the original message’s trust label, even in a local reply.
- **External threads and sources.** Webhook rows group into review, check and
  alert threads (`Showing latest <n> of <m> deliveries` when clipped). `Source
  delivery` below the `Mine` feed lists each receiver as accepted, refused, blocked or
  unknown. It says only whether the yard accepted the delivery: not what the
  sender decided, whether a person read it, or whether anything landed.
- **Links and paths.** Ordinary URLs, hostnames, paths and filenames in mail,
  notes, hooks and timer reasons are plain text. They are not links, nothing
  is fetched from them and no tap navigates away. The only outbound links are a
  parcel's recorded forge links (`http(s)` without credentials), opened through
  Telegram's link opener.

### Keyboard, Back and layout

- **Keyboard.** In the `Parcels` queue, the `Depots` rows and the `Inbox`
  feed, `↑` `↓` (or `J` `K`) move focus between rows and `Enter` opens the
  focused one; `?` opens the key help in the queue and on `Lines`. `Crew` and
  `Timers` are used with `Tab`, `Enter` and `Space`. `Esc` is Back. Keys do
  nothing inside a text field or IME composition, with a modifier held, or
  while a dialog or the media viewer has focus (the viewer has its own `←` `→`
  and `0`, and `Esc` closes it). There are no shortcuts that change data.
- **Back order.** Telegram Back and `Esc` close the foreground dialog or
  sort menu first. A media comparison or note closes before the viewer.
  Parcel Back pops each child, then returns to the queue or the originating
  `Lines` view. In `Inbox`, Back dismisses Source delivery, closes a phone
  detail, then returns to `Parcels` with focus on the Inbox button, even
  when opened from `Lines`. A direct tab change goes to that destination.
  In `Lines`, Back closes a crew terminal first. `Timers` returns to `Crew`
  when opened from a member, otherwise to `Depots`. `Crew` returns to
  `Depots`, then Back goes to `Parcels`.
- **Phone and desktop.** Below `821 px` a parcel, an inbox item and a crew
  terminal each replace their list and Back returns to it with scroll and
  focus restored. From `821 px` the parcel reader, the inbox detail and the
  crew terminal sit beside their list, and the reader's `×` closes without
  leaving the queue. Resizing across `821 px` keeps the open item.
- **Theme and motion.** The app follows Telegram's light or dark scheme and
  theme colours, checking text on the page, panels and selected rows.
  Weak hints and button pairs fall back to legible scheme colours. Without
  Telegram, the browser's colour preference selects the scheme, with a
  graphite (`#161718`) fallback. With
  `prefers-reduced-motion` view fades and smooth scrolling are off. Layouts respect the device and Telegram safe-area
  insets.
- **Stale and expired states.** A failed refresh keeps the last data under a
  `Couldn't refresh` banner with `Retry`; the `Parcels` header, `Crew` and
  `Timers` mark their own data stale. `Tests stale` and `Expert stale` mean the
  head moved. `403` anywhere (an expired `initData` or another account) clears
  `Inbox`, `Crew`, `Timers` and the open crew terminal, stops the event stream
  and every read, disables chat handoff and shows `Session expired`: reopen
  the Mini App from Telegram. An already-loaded `Parcels` list or parcel
  reader stays on screen behind the banner.

### Credential safeguards

What the app protects against is enforced by the bridge before bytes reach the
browser, not by the page.

- Terminal output is stripped of ANSI and control characters and tailed to 40
  lines and 16 KiB. A worker screen whose plain text matches a configured
  secret comes back blank (empty `lines`, no notice). A crew screen is checked
  harder — raw, plain and rejoined rows against credential shapes, private-key
  headers, `user:pass@` URLs and netrc-style credentials — and withheld whole
  (`Screen withheld`) on a match.
- Mail, notifications and hook text that looks like a credential is withheld
  before clipping and shown as `Content withheld for safety`; a timer reason
  is shown as `Reason withheld`. Sensitive asks show a placeholder and point to
  the chat card. A crew name that is credential-like, would be rewritten or is
  clipped is not listed (`Some crew rows could not be shown`) and selects
  nothing; a credential-like model is left blank.
- `line_key` is a per-start HMAC keyed with a server-derived secret: it names a
  running line only for one session and cannot be guessed, replayed outside an
  authorized request or turned into a name. The initData is only ever sent in a
  header.
- The app never shows configuration, receiver secrets, settings values, crew
  identities or conversation sessions.

### Known limits

- Countdowns, `Updated … ago` labels and uptimes are computed in the browser
  from the last read.
- Crew and Timers show the first 64 members and the earliest 100 timers; rows
  with an unusable field are left out and the view says so.
- A withheld screen cannot be revealed in the app; open the session on the
  host.
- Inbox shows a bounded recent window (see below), not the full mail history.
- Nothing here activates the redesign: it ships in source and is available
  only where `[mini] enabled = true` is set by the operator.

## Unified Inbox

The Mini App includes a read-only **Inbox** (`Входящие`) with two mailboxes:
`Mine` for the paired operator's own internal mail, open asks,
mentions/notifications, linked-yard peer mail and inbound webhook traffic, and
`Crew mail` for recent mail addressed to local crew members. The app has no
in-app reply, approve, mark-read or retry-delivery controls.

### Entry, navigation & disclosure

- **Entry.** Choose `Inbox` between `Parcels` and `Lines`. Entering it reads
  the selected mailbox. Leaving it cancels pending Inbox refreshes. The
  navigation bar has no background mailbox counts.
- **Phone and desktop layout.** Below `821 px` width, Inbox switches between
  the feed and a single-pane detail view. At `821 px` and wider, it renders a
  split feed and detail pane. The × closes the reader selection. Resizing
  preserves the selected item. A refresh that removes it clears the reader.
- **Back precedence.** Telegram Back and `Esc` close the `Source delivery`
  dialog first. On phones the next Back closes item detail and restores
  feed scroll and row focus. Back from the root returns to `Parcels`,
  focuses the `Inbox` button and refreshes `Home` if stale.
- **Message details.** Each row carries its metadata (`time · kind · provenance ·
  delivery count`) and each standalone item has a metadata table (`Origin`, `Type`,
  `Time`, `Sender`, `Recipient`, `Mapped user`, `Source`, `Deliveries`,
  `Latest receiver result`, `Parcel`, `Reply to`, `Delivery`) and full receipt
  timestamps on grouped hook deliveries. A `Mine` / `Crew mail` segmented control
  at the top selects the mailbox; that is the only preference kept (in
  session storage, so it lasts for the Telegram session and nowhere else).
  Filter, selection and scroll are in memory, and switching mailbox clears
  the selection.
- **EN / RU localization.** All Inbox headings, filters, disclosure labels,
  peer trust notices, hook event/check/alert states, receiver statuses and
  banners are served in English or Russian through `/api/bootstrap`
  (`mini.inbox_*` keys in `internal/i18n/{en,ru}.json`).

### `GET <base_path>/api/inbox` contract

- **Auth, disabled & caching.** Uses the same `X-Telegram-Init-Data`
  HMAC-SHA256, `max_age_seconds` replay window and `user.id == bot.user_id`
  gate as every other Mini App API route: auth failures return
  `403 {"error":"forbidden"}`, `[mini] enabled = false` returns
  `404 {"error":"not found"}`, and an unavailable yard/operator or total core
  read failure returns `503 {"error":"yard unavailable"}`. Successful
  responses return `200` with a weak SHA-256 `ETag`, `Vary: X-Telegram-Init-Data`
  and `304 Not Modified` on `If-None-Match`.
- **Scope and noise.** Optional `?scope=mine|crew` (default `mine`; any other
  value is `400`). `crew` returns recent `mail` events (`EventsOfKind`) addressed
  to local crew members (`Crew`), keyed `crewmail:<seq>`, each with the
  recipient in `to`, through the same redaction and origin rules; unbound
  outgoing peer mail, mail to other users and yard-authored mail without a
  peer-failure marker are omitted (refused/undelivered peer mail stays, as
  standalone rows), and a failed read is `503`. In both scopes routine
  lifecycle notices (`crew_*` except `crew_gave_up`, `handoff`,
  `session_started|ended|idle|stalled`, `quota_wait`, `heartbeat`) are dropped;
  mentions, hooks and failures such as `install_failed` and `crew_gave_up`
  stay.
- **Two-way mail topics.** Mail whose two ends are exact — a local crew
  member or user, or a linked peer's stable member (`sender`/`from_member`
  with `from_peer` inbound, `to_member` with `to_peer` outbound) — folds into
  one `kind: "topic"` item per unordered pair, keyed `topic:<opaque hash>` and
  ordered by its latest message. `topic` carries `a`, `b`, `count`, optional
  `clipped` (the window was full, earlier mail may be missing) and
  `sent_unavailable`, and `messages` oldest first, each with decimal-string
  `seq`, `at`, `from`, `to` (the mail's own spelling), `from_a`, `origin`,
  `as`, `excerpt`/`hidden` and `reply_to` (only a message of the same topic)
  or `reply_unavailable`; no answered preview is exposed. A topic with a peer
  end is `external`. Timers, yard-authored mail, unbound or ambiguous ends
  (empty `to_member`, legacy peer mail without a stable sender, a mapped `as`)
  stay standalone. A peer end is the link, not its name: one `Peers` read
  per scope resolves each event's peer name at its `seq` (`since`, `was`),
  so a renamed link stays one topic and mail of a removed or replaced link
  stays standalone; if `Peers` fails no peer end joins and `unavailable`
  lists `sent`. `mine` adds one `EventsOfKind("mail", 40)` read whose
  operator-sent or operator-received events only join topics (the unread
  letter wins a duplicate `seq`); if it fails the unread inbox is kept,
  `unavailable` lists `sent` and topics carry `sent_unavailable`. `crew`
  groups events with a current crew member on either end; mail to a user
  joins only when that user is the operator.
- **Inputs.** `crew` reads only the recent crew mail events above. `mine` reads
  only the paired `[yardr] operator`'s own `UserInbox`, `UserNotifications` and open `ask` `Cards` (filtered by the
  bridge's `CardFilter`, excluding `move`, `preview` and `local_only` cards).
  When hook notifications are present, it reads `Hooks` and `EventsOfHook`
  only for eligible external sources (excluding `yardr`, `peer`, `peer:*`,
  `telegram` and the bridge's own `[yardr] source`) and joins an event only
  when `seq`, `hook`, `source`, `notified[operator]` and `reason` match the
  operator's delivered notification.
- **Bounded, sanitized output.** Reads share a 3 s timeout and fixed window
  caps: up to 40 letters, 40 notifications and 40 open asks (fetched as 41 to
  detect overflow), at most 4 hook receivers × 32 events, and at most 8
  latest deliveries per grouped thread (ordered oldest-first inside detail).
  ANSI escapes, control characters and Unicode format/bidi characters are
  stripped; fields are clipped (`120` runes title/sender, `300` runes excerpt,
  `60` runes reply quote). Suspect text — secrets, private key blocks,
  netrc credentials, URL userinfo credentials and hostnames embedded in
  homelab alert names — is withheld (`hidden: true`) before clipping.
  Sensitive asks (secret, run,
  setup, depot-push, identity, concealed, weighty or required-field/approval
  asks) replace their title with a localized placeholder. URLs, paths and
  filenames render as inert plain text (no HTML, auto-links or remote
  avatars).
- **Read-only & chat handoff.** Viewing Inbox or selecting items never marks
  mail, notifications or asks read, never advances stream cursors and never
  writes to SQLite. Revalidation reuses `/api/events` SSE ticks (`hook`,
  `hook_rejected`, `hook_blocked`, `mail`, `notifications`, `ask`/`card`,
  etc.) with coalesced active-view refreshes and visibility resume — no
  background polling or client persistence beyond the mailbox choice. Only
  an explicit tap on an eligible local ask (`kind == "ask"`, `origin == "internal"`, non-empty
  `bead` and `card_id`, local asker without `@`, while not stale or expired)
  calls `POST <base_path>/api/beads/{id}/open-ask` (in-flight coalesced and
  debounced) to resurface the existing canonical card in Telegram chat.

### Counts, states & fallbacks

- **Independent window counts & ordering.** `All`, `Internal` and `External`
  count only the visible rows in the current bounded window after
  deduplication (`ask` > `mail`/`peer` > `notification`) and hook thread
  grouping; they are independent of `Parcels` attention counts or yard-wide
  unread totals. Blocking local asks (open asks without `default_at`) are
  pinned under **Needs your answer**; default-timer asks stay quiet under
  **Recent** alongside all other items, sorted newest-first.
- **Partial, limited & expired states.**
  - *Partial (`unavailable`):* `mail`, `notifications`, `asks` and `hooks`
    degrade independently. If one or two core sections fail, or `hooks`
    fails, `GET /api/inbox` still returns `200` with available items and
    lists failed sections in `unavailable`; the UI shows a partial banner
    with `Retry` while keeping working sections readable.
  - *Limited (`limited`):* Any section hitting its window cap (or whose
    unread count exceeds the window) is listed in `limited` and surfaced in a
    window banner. Grouped hook threads with more than 8 deliveries label
    the clipped range (`Showing latest {shown} of {total} deliveries`).
  - *Expired (`403`):* On `403`, the client clears cached inbox items,
    selection and sources, closes the source sheet, stops SSE and refreshes,
    disables chat handoff and displays **Session expired** prompting the
    operator to reopen the Mini App in Telegram.
- **Peer trust & external origin.** Any mail carrying `sender`, `as`, `@` in
  `from`, or a non-local `from` is always classified `origin: "external"`,
  `kind: "peer"` and keeps the **External** badge in both feed and detail.
  Unless the native letter supplies both an intact `name@peer` address and a
  valid local `as` mapping, it displays **Untrusted peer**; when validly
  mapped, it displays `(as <user>)` alongside the foreign address.
- **Older mail without previews.** Replies (`answered > 0`) include
  `reply_to` and render an **In reply to** quote when `answered_preview` is
  present. Older mail lacking `answered_preview` renders normally without a
  quote block while keeping its `Reply to` row.
- **Unmatched & generic hooks.** Recognized hook projections cover `forgejo`
  (`pull_request_review`, `issue_comment`), `gh-webhook` (`check_run`) and
  `homelab-alerts` (`alert`). If hook enrichment fails, a receiver exceeds
  the 4-receiver cap, an event falls outside the 32-event window, or a source
  or event type is unrecognized, the notification still renders as a generic
  external `hook` row (`External notification delivered` / `External event`)
  without inventing thread or provider details.

### Source delivery status & prerequisites

- **Receiver status definitions.** The response's `sources` array includes
  only receivers backing matched hook notifications in the current window,
  identified by opaque keys (`hook-rx:<hash>`). Receiver config, secrets,
  `blocked` reason text, `refused_for` and mappings are discarded on decode.
  Status is derived from the yard's `Hooks()` summary:
  - `blocked` — receiver carries a non-empty `blocked` flag (shows
    `refused_at` when present);
  - `refused` — not blocked, and `refused_at` is set and newer than
    `accepted_at` (or `accepted_at` is absent);
  - `accepted` — not blocked, and `accepted_at` is set and not superseded by
    a newer `refused_at`;
  - `unknown` — neither `accepted_at` nor `refused_at` is recorded.
- **Receipt vs source outcome vs human read.** Receiver status reports only
  whether the yard webhook receiver accepted, refused or blocked a delivery.
  The **Sender report** groups events above the **Latest receiver result**
  and its timestamp. An upstream outcome such as a GitHub check says
  nothing about receiver health, expert review or landing. Neither delivery
  to the yard nor viewing the Inbox means a human read the item.
- **Source delivery bar & sheet.** The **Source delivery** button below the
  scrolling Mine feed summarizes blocked/refused counts, partial/unknown state, empty window or
  last recorded accepted; it never displays an all-clear when `hooks` or
  `notifications` is unavailable, limited, offline or unknown. Opening it
  displays an accessible modal `<dialog>` listing per-receiver status and
  timestamps (including `Last accepted` when refused/blocked) with the
  receipt-vs-read disclaimer.
- **Yard prerequisites.** Inbox adds no new `[mini]` settings, public routes
  or ingress rules; it relies on the existing `[mini]` auth gate, loopback
  listener and base-path-only tunnel rule. Items appear from existing yard
  state for the paired `[yardr] operator`: mail addressed to that operator,
  open asks matching the bridge's `CardFilter`, the operator's notification
  subscriptions, declared webhook sources/receivers and accepted deliveries
  (plus any refused/blocked timestamps recorded on those receivers).

### Synthetic verification

Verify the shipped Inbox locally without touching a live service, token or
host config:

1. Start an isolated fake `yard.sock` unix listener returning synthetic
   `UserInbox`, `UserNotifications`, `Cards`, `Hooks` and `EventsOfHook`
   payloads (covering an untrusted peer, a mapped peer with `as`, an older
   reply without `answered_preview`, a two-way mail topic with a reply, a
   Forgejo review thread, an unmatched hook, a refused receiver and an
   unavailable section), plus synthetic `Crew`, `Timers` and screen answers
   for `Lines` (a running member, a stopped member and a withheld screen).
2. Construct `mini.New` against that socket with a synthetic bot token and
   operator user ID; serve it on `127.0.0.1:0`.
3. Fetch `GET /mini/` to confirm the embedded `internal/mini/assets/index.html`
   shell is served, then request `GET /mini/api/inbox` with synthetic signed
   `X-Telegram-Init-Data` (and verify `403` without it and `304` on matching
   `ETag`).
4. Inspect the JSON response and rendered UI (or run
   `go test -race ./internal/mini ./internal/i18n` and `(cd web && npm test)`)
   to confirm untrusted vs mapped peer labeling, refused receiver status in
   `sources` and the `Source delivery` dialog, partial-section degradation
   with working sections still readable, and zero writes or `POST` requests
   during reads.
5. To drive the embedded page itself, load the served shell in a headless
   browser with a stubbed `window.Telegram.WebApp` and answer
   `<base_path>/api/*` from synthetic fixtures, counting each request. Walk
   launch → queue → parcel → Back → `Lines` and `Inbox` → `Crew mail` → `Mine` →
   an external thread → `Source delivery` → Back at 320 and 390 px (phone) and
   821 and 1440 px (desktop), in both themes and both languages. Expect no
   `POST`, no navigation away from the page, no request for collapsed
   history, an inactive section or a hidden `Live`, and `Session expired`
   when the API answers `403`.

## UX scope & guardrails

- **Three destinations on preview.** `Parcels` is home, `Inbox` is read-only
  and `Lines` has three sections (`Depots`, `Crew`, `Timers`). There is no
  settings screen or in-app asking.
- **Few writes, all explicit.** Parcel move, release, note, hold, cancel and
  worker interrupt, and resurfacing an ask card; nothing writes from a read,
  refresh, expansion or `Live`. The crew terminal and timers are read-only.
- **Asks stay in chat.** Anything needing the operator's decision is
  answered in Telegram chat through the resurfaced native cards, not in the
  Mini App.
- **Bounded reads.** The App shows open parcels plus parcels landed in the
  last 24 hours; history beyond that stays in chat and the yard.
- **Inline `diff --stat` only.** Change previews are stat summaries, never
  full diffs or file contents.
- **Telegram theme.** Recheck validated colours on `themeChanged`. Text
  needs at least 4.5:1 contrast and focus at least 3:1. Words and marks
  distinguish waiting, running and held parcels alongside colour.

## Frontend development

Edit the Svelte 5 and TypeScript sources under `web/`. From that directory,
use Node.js 22.12 or newer and run:

```sh
npm ci
npm run lint
npm test
npm run check
npm run build
```

The build runs `svelte-check` and uses Vite to inline the app's JS and CSS
into `internal/mini/assets/index.html`. Commit that generated file with the
source changes. The shell still loads Telegram's official WebApp SDK.

Go embeds the checked-in bundle directly. `go build ./...` and
cross-compiled releases only need the Go toolchain.

### Offline preview gallery

After building, run from the depot root. Keep the original main commit as
the comparison base for all four slices.

```sh
node web/demo/capture.mjs --base ba29705166ed2512433e0e5fddfa74d577c169b1 --suite parcels
```

Use `--suite all` for every registered suite. The runner reads the original
embed and catalogs with `git show` and the current files from the worktree.
It starts isolated headless Chromium on a DevTools pipe with synthetic
Telegram and API responses. Only a deliberate test tap can resurface a
simulated card. Unexpected requests fail the run. No server or live
account is needed. PNGs and the absolute path index go under
`~/.cache/yardr-tg-miniapp-demo/<HEAD>/`. English pairs cover phone and
desktop in Light and Dark. Russian checks include synthetic safe insets,
125% type at 320 px and the 820/821 px transition.
