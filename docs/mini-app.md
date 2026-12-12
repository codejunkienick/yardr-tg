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

## UX scope & guardrails

- **Two tabs only**: `Parcels` and `Lines`. No third surface, no settings
  screen, no in-app asking.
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
