# Telegram Mini App

The Bead Parcel Tracker is a Telegram Mini App served by this bridge at
`<base_path>/*` (`/mini/*` unless `[mini] base_path` says otherwise): a
read-heavy mobile shell with two tabs (`Parcels`, `Lines`) for
watching bead parcels and their lines. The canonical asks stay in Telegram
chat, answered through the resurfaced native cards; the Mini App never takes
over asking. This guide covers the threat model, the `[mini]` settings, the
Cloudflare Tunnel ingress rule that exposes only `/mini/*`, and the BotFather
Web App setup.

### Shipped endpoints

All API routes sit under `<base_path>/api` and require `X-Telegram-Init-Data`:

- `GET <base_path>` / `GET <base_path>/` — self-contained Svelte shell (gzip when
  accepted, `Vary: Accept-Encoding`, weak SHA-256 `ETag` with `304 Not Modified`).
- `GET /api/bootstrap` — yard name, bot username, language and `mini.*` strings.
- `GET /api/events` — authenticated `text/event-stream` invalidation ticks
  (`{"seq", "kind", "bead"}`), 25 s keepalive comments, `X-Accel-Buffering: no`,
  non-blocking per-client queue and replay-window expiry close.
- `GET /api/home` — parcel list, attention counts, ETA ranks and depot `Lines`
  projection (parallel `yard.sock` reads, weak SHA-256 `ETag` / `304`).
- `GET /api/inbox` — read-only operator inbox projection of addressed mail,
  notifications, open asks and matched external hook threads/receivers
  (weak SHA-256 `ETag` / `304`, `Vary: X-Telegram-Init-Data`).
- `GET /api/beads/{id}` — bead timeline, open/default asks, available moves,
  `diff --stat`, forge link and visual attachments (reads `local_read_url` with
  `yard.sock` fallback, weak SHA-256 `ETag` / `304`).
- `GET /api/beads/{id}/screen` — ANSI-stripped, secret-filtered tail of the
  most recently started running session.
- `GET /api/media/{id}/{hash}` — authenticated visual blob read (`ETag` / `304`).
- `POST /api/beads/{id}/open-ask` — resurfaces the canonical ask card in chat
  (debounced per card ID).
- `POST /api/beads/{id}/move` and `POST /api/beads/{id}/release` — revision-checked
  stage moves and session releases.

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

## Unified Inbox

The Mini App includes a read-only **Inbox** (`Входящие`) for the paired
operator's own internal mail, open asks, mentions/notifications, linked-yard
peer mail and inbound webhook traffic. It preserves the two-tab shell
(`Parcels`, `Lines`) and single hierarchy: there is no third tab, no crew
inbox browsing and no in-app reply, approve, mark-read or retry-delivery
controls.

### Entry, navigation & disclosure

- **Parcels entry.** Open Inbox from the `Inbox` button in the `Parcels` top
  bar. Entering Inbox hides the bottom tab bar and `Parcels` header so one
  hierarchy stays on screen.
- **Phone and desktop layout.** Below `821 px` width, Inbox switches between
  the feed and a single-pane detail view. At `821 px` and wider, it renders a
  split feed and detail pane.
- **Back precedence.** Both the Telegram `BackButton` and in-app Back button
  unwind in order: close the `Source delivery` modal dialog first (also
  dismissible via `Escape`, the Close buttons or backdrop), then on phone
  close item detail back to the feed (restoring scroll position and row
  focus), then exit Inbox back to `Parcels` (restoring focus to the `Inbox`
  button and refreshing `Home` if stale).
- **Scoped `Simple` / `Detailed` disclosure.** An in-memory toggle confined
  to Inbox switches between `Simple` and `Detailed` (`Кратко` / `Подробно`)
  — as a header chip on phone feed, a bottom segmented bar on phone detail
  and a header segmented control on desktop detail. `Detailed` adds per-row
  metadata (`time · kind · provenance · delivery count`), a detail metadata
  table (`Origin`, `Type`, `Time`, `Sender`, `Mapped user`, `Source`,
  `Deliveries`, `Last delivery`, `Parcel`, `Reply to`, `Delivery`), and full
  receipt timestamps on grouped hook deliveries.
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
  outgoing peer mail, mail to other users and yard-authored mail are omitted,
  and a failed read is `503`. In both scopes routine lifecycle notices (`crew_*`, `handoff`,
  `session_started|ended|idle|stalled`, `quota_wait`, `heartbeat`) are dropped;
  mentions, hooks and failures such as `install_failed` stay.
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
- **Operator-only inputs.** Reads only the paired `[yardr] operator`'s own
  `UserInbox`, `UserNotifications` and open `ask` `Cards` (filtered by the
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
  background polling or client persistence. Only an explicit tap on an
  eligible local ask (`kind == "ask"`, `origin == "internal"`, non-empty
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
  quote block while keeping `reply_to` in `Detailed` mode.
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
  An upstream source outcome (such as a GitHub `check_run` result) says
  nothing about receiver health, expert review or landing. Neither delivery
  to the yard nor viewing the Inbox means a human read the item.
- **Source delivery bar & sheet.** The bottom **Source delivery** button
  summarizes blocked/refused counts, partial/unknown state, empty window or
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
   reply without `answered_preview`, a Forgejo review thread, an unmatched
   hook, a refused receiver and an unavailable section).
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

## UX scope & guardrails

- **Two tabs only**: `Parcels` and `Lines`. Inbox is a read-only drill-in
  from `Parcels`; no third tab, no settings screen, no in-app asking.
- **Asks stay in chat.** Anything needing the operator's decision is
  answered in Telegram chat through the resurfaced native cards, not in the
  Mini App.
- **Bounded reads.** The App shows open parcels plus parcels landed in the
  last 24 hours; history beyond that stays in chat and the yard.
- **Inline `diff --stat` only.** Change previews are stat summaries, never
  full diffs or file contents.
- **Graphite default + Telegram theme.** Follows Telegram's Light/Dark
  `themeParams` with dark graphite (`#161718`) as the default fallback;
  `#4CC38A` marks running, `#D3602F` marks waiting-on-you, `#E5675A` marks
  fault/held — no other status colours.

## Frontend development

Edit the Svelte 5 and TypeScript sources under `web/`. From that directory,
use Node.js 22.12 or newer and run:

```sh
npm ci
npm run lint
npm run build
```

The build runs `svelte-check` and uses Vite to inline the app's JS and CSS
into `internal/mini/assets/index.html`. Commit that generated file with the
source changes. The shell still loads Telegram's official WebApp SDK.

Go embeds the checked-in bundle directly. `go build ./...` and
cross-compiled releases only need the Go toolchain.
