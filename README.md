<h1 align="center">yardr-tg</h1>

<p align="center">
  <b>The yard's Telegram bridge — one static Go binary, no subprocess glue.</b><br>
  Relays a private Telegram chat to a <code>yardr</code> yard and draws its cards, hubs and mail back into the chat.
</p>

<p align="center">
  <img alt="Go 1.27" src="https://img.shields.io/badge/go-1.27-00ADD8?logo=go&logoColor=white">
  <img alt="CGO_ENABLED=0" src="https://img.shields.io/badge/CGO__ENABLED-0-2ea44f">
  <img alt="3 direct dependencies" src="https://img.shields.io/badge/direct%20deps-3-blue">
  <img alt="SQLite WAL" src="https://img.shields.io/badge/SQLite-WAL-003B57?logo=sqlite&logoColor=white">
  <img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-yellow">
</p>

<p align="center">
  <code>~20 MB static ELF</code> ·
  <code>pure-Go SQLite (WAL)</code> ·
  <code>yard.sock HTTP/1.1 + NDJSON stream</code> ·
  <code>loopback /v1 API</code> ·
  <code>EN + RU</code>
</p>

---

## Why `yardr-tg`?

- **One daemon, not a pipeline.** A single compiled process holds the Telegram long poll, the yard's event stream, the card renderer and the loopback API. It never spawns `yardr`, `curl` or a shell to do its job.
- **Talks to Telegram directly.** A native Bot API client on `net/http`, with `net/http/httptrace` telling a request that never left the process apart from one whose answer was lost.
- **Talks to the yard directly.** Typed calls (`POST /call/<Method>`) and one shared event stream (`GET /events?after=<seq>`, `application/x-ndjson`) over the yard's unix socket, `yard.sock`.
- **Durable by default.** Poll cursor, stream cursor, delivery ledger, topics and card buttons live in one SQLite database in WAL mode (`modernc.org/sqlite`, no cgo), with versioned migrations.
- **Small surface.** Three direct dependencies: `github.com/BurntSushi/toml`, `golang.org/x/sys`, `modernc.org/sqlite`.
- **Built for the yard.** Reads one owner-only `telegram-bridge.toml`, serves the loopback `/v1/*` HTTP API the `yardr` source packs and CLI call, and runs voice notes through the host-wide whisper FIFO queue.

## Architecture

```mermaid
flowchart LR
    TG["Telegram Bot API<br/>(api.telegram.org)"]

    subgraph D["yardr-tg serve"]
        direction TB
        relay["relay<br/>getUpdates poll, allowlist, topics"]
        hubs["hubs<br/>/yard /crew /nudge /quota"]
        cards["cards<br/>/decide + native cards"]
        commands["commands<br/>[[command]] handlers"]
        media["media<br/>files + transcription"]
        httpapi["httpapi<br/>loopback /v1/*"]
        store[("store<br/>SQLite WAL")]
        tgc["tg<br/>Bot API client"]
    end

    YS["yard.sock<br/>HTTP/1.1 + NDJSON events"]
    HOOK["yard hook<br/>http://127.0.0.1/hooks/..."]
    W["whisper-cli<br/>(optional, shared FIFO)"]
    CLI["yardr-tg send / pin / react<br/>and other local clients"]

    TG <--> tgc
    tgc <--> relay
    tgc <--> cards
    tgc <--> hubs
    relay --> HOOK
    relay --> commands
    relay --> media
    cards <--> YS
    hubs <--> YS
    relay <--> YS
    media --> W
    CLI -- "Bearer secret" --> httpapi
    httpapi --> tgc
    relay --- store
    cards --- store
    httpapi --- store
```

| Package | Role |
| --- | --- |
| `cmd/yardr-tg` | CLI and daemon wiring |
| `internal/relay` | Inbound half: one `getUpdates` long poll, the private allowlist, forum-topic routing, read states and typing |
| `internal/hubs` | Operator commands over `yard.sock`: `/yard`, `/crew`, `/nudge`, `/quota` |
| `internal/cards` | Native cards drawn from the yard's `Cards` / `GetCard` JSON; every tap becomes one guarded `ActCard` |
| `internal/commands` | The user's own `[[command]]` handlers (executable or loopback URL) |
| `internal/media` | Inbound files, outbound path policy, voice transcription through the shared whisper queue |
| `internal/httpapi` | Loopback `/v1/*` HTTP API for the `yardr` source packs and CLI |
| `internal/store` | One pure-Go SQLite database in WAL mode with migrations and TTL GC |
| `internal/tg` | Bot API client, delivery classifier, Telegram HTML formatting, splitting and Markdown rendering |
| `internal/yard` | `yard.sock` client, event stream, hook sender, per-bot and card-owner locks |
| `internal/config` | Settings loader, validation, protected-path policy, secret files |
| `internal/i18n` | Embedded English and Russian UI text |

## Features

- **Private allowlist relay.** Only the paired user in the paired private chat (`bot.chat_id` = `bot.user_id`) is read; the allowlist is applied before anything an update names is read. Messages go to the yard's hook.
- **Forum topics.** Configured `[[topic]]` tables are created once and routed to their crew; with `[topics] auto = true`, topics the user creates are picked up too.
- **Bridge notices apart from agents.** Plain bridge notices, including `/v1/tell`, nudge offers, handoff starts, reply usage and errors, and failed commands, lead with `[telegram] system_prefix` (`⚙️ Yard:` by default, `""` for none). The bridge sends handoff notices silently to the crew's topic or to General when it serves the crew. Agents' messages, mail mirrors, cards, hub panels and button toasts keep their own presentation. A card redraws itself when it accepts a text reply.
- **Reactions, pins, typing and read states.** `/v1/react` sets an agent's own reaction (`seen`/`done` alias the `[reactions]` emoji, `none` clears); nothing reacts on its own. With `read`, the bridge follows the yard's event stream (landed → read → done), and `nudge_after` offers a nudge for a message left unread. `[typing]` shows typing while the crew works on one. The status pin shows the topic crew's context usage when available. `/v1/pin` keeps named pin slots.
- **Operator hubs** (with `[yardr] home` + `operator`):
  - `/yard` — a tabbed yard status hub with bead controls, re-read from the yard on every open and tap.
  - `/crew` — switch a crew's model live from `[yardr.switch_model]` / `[[yardr.switch_crews]]` picks.
  - `/nudge` — pick a session and nudge it.
  - `/quota` — quota windows from the yard's native `Limits` call (`[yardr.quota]`).
- **Native cards and `/decide`** (with `[yardr] cards = true`). Cards are drawn from the yard's own card JSON, with no per-kind list: asks, stage asks, runs, setup and secret requests, depot pushes, identity and pairing cards, moves, previews and outcomes all go through one renderer. Weighty actions take a second **Confirm** tap (or a reply with the ask's number) within 60 s, and every write is an `ActCard` carrying the guard (turn, held count, revision) the card was drawn at. `cards_push` (true by default with `cards = true`, `false` for pull-only `/decide`) posts new cards unprompted, optionally into `cards_push_topic`.
- **Media and voice.** Inbound files and albums are saved owner-only under `state_dir`; outbound attachments (one file or an album) pass the protected-path policy. With `[transcribe] enabled = true`, voice notes are relayed first and their transcript second, through the host-wide whisper FIFO queue; `method = "auto"` tries the GPU and falls back to the CPU, and pending transcripts resume after a restart.
- **Mail mirrors.** `[yardr.mail]` mirrors a tell's whole mail into the chat; `[yardr.peer_mail]` mirrors linked-yard mail of the listed crew into a topic.
- **Siding cards.** `POST /v1/siding-card` shows a depot's sidings and their waiting beads, with a **Fold** button that folds exactly the beads shown (re-read first) and **Leave waiting**.
- **Custom commands.** `[[command]]` adds `/name` handlers — an executable or a `http://127.0.0.1:<port>/…` URL — answering `{"actions": [...]}` over JSON, with their own callback prefixes; `[[menu]]` adds plain menu entries. The `/` menu is set from all of these.
- **Loopback `/v1/*` API.** `send`, `tell`, `posted`, `read`, `react`, `pin`, `unpin`, `ask-close`, `card`, `run-ask`, `ask-card`, `siding-card` and an unauthenticated `health`.
- **i18n and time.** All UI text is embedded in English and Russian (`language = "en" | "ru"`); `timezone` takes an IANA zone or a `±HH:MM` offset, and the IANA database is compiled in.

## Quickstart

### 1. Build

```sh
CGO_ENABLED=0 go build -trimpath -o ~/.local/bin/yardr-tg ./cmd/yardr-tg
```

Requires Go 1.27+. The result is a statically linked binary with no runtime dependencies.

### 2. Configure

Create the settings file owner-only (`chmod 600`): the loader refuses anything else. The token file and the hook secret file must be owner-only too; the callback secret is generated on first `serve` if missing.

```toml
# /home/operator/.config/myyard-telegram/telegram-bridge.toml
yard        = "myyard"                       # this yard's name
state_dir   = "/home/operator/.local/state/myyard-telegram"   # SQLite db, inbound files
token_file  = "/home/operator/.config/myyard-telegram/token"  # bot token, one line, mode 0600
callback_secret_file = "/home/operator/.config/myyard-telegram/callback-secret"  # /v1 bearer
language    = "en"                           # "en" or "ru"
timezone    = "Europe/Berlin"                # IANA zone or "+02:00"

[bot]
bot_id     = 1234567890                      # the token's bot (checked against getMe)
user_id    = 111111111                       # the one Telegram user allowed in
chat_id    = 111111111                       # must equal user_id: a private chat
account_id = "myyard_bot"

[http]
listen = "127.0.0.1:8765"                    # loopback only

[telegram]
system_prefix = "⚙️ Yard:"                   # leads the bridge's own notices; "" for none
checklist_debounce_seconds = 20             # quiet window after the last checklist tap

[yardr]
hook_url         = "http://127.0.0.1:8700/hooks/telegram"   # the yard's inbound hook
hook_secret_file = "/home/operator/.config/myyard-telegram/hook-secret"
home     = "/home/operator/.yardr"           # yard home: yard.sock lives here
operator = "operator"                        # acts as this operator over yard.sock
cards    = true                              # enable this bridge's native cards
# cards_push = false                     # default true with cards: post new cards unprompted

[topics]
auto = true                                  # serve topics the user creates

[[topic]]
name = "builds"
crew = "yardmaster"

[reactions]
seen = "👀"
done = "👌"                                   # /v1/react aliases; nothing reacts on its own

[transcribe]                                 # optional voice notes
enabled     = false
whisper_cli = "/home/operator/whisper.cpp/build/bin/whisper-cli"
models_dir  = "/home/operator/whisper.cpp/models"
method      = "auto"                         # "auto" (GPU, CPU fallback), "cpu" or "gpu"
```

`~` is expanded in every path. Keys this binary does not know are reported (by `check`) and logged (by `serve`), never fatal.

With `cards = true` and the same `lock_dir`, one unfiltered bridge can own all of a yard's cards, or filtered bridges can share ownership. For complementary ownership, add these settings to the first bridge's `[yardr]` table.

```toml
cards_depots = ["homelab", "render", "render-pack"]
cards_askers = ["secretary"]
```

Use the same lists with the exclude keys on the second bridge.

```toml
cards_exclude_depots = ["homelab", "render", "render-pack"]
cards_exclude_askers = ["secretary"]
```

A matching depot or asker is enough for either mode. Each configured list must contain one or more distinct names, and each bridge can use one mode. The filters apply to automatic card pushes, `/decide`, and the status pin's open asks.

### 3. Check, then serve

```sh
yardr-tg check --settings ~/.config/myyard-telegram/telegram-bridge.toml
yardr-tg serve --settings ~/.config/myyard-telegram/telegram-bridge.toml
```

`check` validates settings, secret files, the store (read only), `yard.sock` and `getMe` without polling, one `ok`/`FAIL` line each. Instead of `--settings`, you can set `TELEGRAM_BRIDGE_SETTINGS`.

### 4. Run under `systemd --user`

```ini
# ~/.config/systemd/user/myyard-telegram.service
[Unit]
Description=yardr-tg Telegram bridge (myyard)
After=network-online.target
Wants=network-online.target

[Service]
Type=exec
Environment=TELEGRAM_BRIDGE_SETTINGS=%h/.config/myyard-telegram/telegram-bridge.toml
ExecStart=%h/.local/bin/yardr-tg serve
Restart=on-failure
RestartSec=5
# Exit 2 is Telegram's 409 Conflict (another poller has this bot): do not loop.
RestartPreventExitStatus=2
UMask=0077
NoNewPrivileges=yes
LockPersonality=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
SystemCallArchitectures=native

[Install]
WantedBy=default.target
```

```sh
systemctl --user daemon-reload
systemctl --user enable --now myyard-telegram.service
journalctl --user -u myyard-telegram.service -f
```

## CLI reference

```text
yardr-tg <command> --settings <path> [flags]
```

| Command | What it does |
| --- | --- |
| `serve` | Run the bridge daemon |
| `check` | Validate settings, store, `yard.sock` and Telegram without polling |
| `topics` | List configured and discovered topics (from the store, read only) |
| `send` | Send a message through the running daemon (text, or `-` for stdin) |
| `pin` | Keep a slot pinned with text through the running daemon |
| `unpin` | Unpin a slot through the running daemon |
| `react` | React to a message through the running daemon |

`send`, `pin`, `unpin` and `react` call the daemon's loopback API with the callback secret and write nothing themselves.

| Flag | Commands | Meaning |
| --- | --- | --- |
| `--settings` | all | Settings file (default `$TELEGRAM_BRIDGE_SETTINGS`) |
| `--topic` | send, pin, unpin, react | Topic name |
| `--conversation` | send, pin, unpin, react | Conversation id |
| `--key` | send, react | Idempotency key (default: a fresh one) |
| `--format` | send, pin | `auto`, `plain`, `html` or `markdown` (default `auto`) |
| `--silent` | send | Send without a notification |
| `--text-options` | send | Allow lettered options without buttons |
| `--reply-to` | send | Message id to reply to |
| `--attachment` | send | Absolute path of a file to send; repeat for an album |
| `--kind` | send | Attachment kind: `photo`, `video`, `document`, `voice`, `video_note` |
| `--slot` | pin, unpin | Pin slot |
| `--reaction` | react | `seen`, `done`, `none` or one emoji |
| `--message-id` | react | Message id (default: the last accepted) |

```sh
yardr-tg send --settings "$S" --topic builds "Build **green** on main"
echo "from stdin" | yardr-tg send --settings "$S" -
yardr-tg send --settings "$S" --attachment /srv/out/a.png --attachment /srv/out/b.png
yardr-tg pin  --settings "$S" --slot status "Deploying…"
yardr-tg react --settings "$S" --reaction done
```

**Exit codes:** `0` ok · `1` failure (or an answer with `"delivered": false`) · `2` Telegram `409 Conflict` · `64` usage.

## Loopback HTTP API

`serve` listens on `[http] listen` (loopback addresses only). Every route except `GET /v1/health` requires `Authorization: Bearer <callback secret>`; every answer is one JSON object.

| Route | Method |
| --- | --- |
| `/v1/health` | `GET` — `{"ok", "bot", "last_poll_ok"}`, no auth |
| `/v1/send`, `/v1/tell` | `POST` |
| `/v1/checklist`, `/v1/checklist-edit` | `POST` |
| `/v1/posted`, `/v1/read` | `GET` or `POST` |
| `/v1/react`, `/v1/pin`, `/v1/unpin` | `POST` |
| `/v1/ask-close`, `/v1/card`, `/v1/run-ask`, `/v1/ask-card`, `/v1/siding-card` | `POST` |

Statuses: `200` answered, `400` refused before anything was sent, `403` bad credential, `503` with `Retry-After` for a tell safe to retry, `500` "delivery unconfirmed".

`/v1/checklist` accepts a `title` and an ordered `tasks` list of `{id, text, done?}` objects. Task IDs are unique strings or positive integers. Set `interactive: true` to let the paired operator toggle tasks. Use `topic` or `conversation` for a topic, `silent` to suppress notifications, and an optional `key` or `Idempotency-Key` header to retry a send. Use the returned `message_id` with `/v1/checklist-edit` to change the title, replace the task list or set `interactive`. Operator taps edit the message immediately. The bridge sends one webhook with the net changes after the configured quiet window.

## Skills

`skills/` bundles agent skills for working through this bridge: message formatting, attachments, voice transcripts, and native run-ask approvals. Install them into a yard with `yardr skill add skills/telegram-*`.

## Security & reliability invariants

- **`NotSent` vs `Unconfirmed`.** An `httptrace` `WroteRequest` hook splits Bot API failures: a request that never fully left the process is safe to retry; one that was written but got no usable answer is reported as unconfirmed, never blindly re-sent.
- **No redirects.** The Bot API client, the yard hook sender and `[[command]]` URL handlers all refuse HTTP redirects, so a token-bearing request cannot be bounced elsewhere.
- **`O_NOFOLLOW` writes.** Inbound files, pending transcripts and the whisper queue are opened relative to a directory fd with `O_NOFOLLOW`, so a planted symlink cannot redirect a write.
- **Protected-path denylist.** Outbound attachments are refused if they resolve to credentials, SSH/GPG keys, `.env` files, bridge settings, the yard's secret files or SQLite databases — checked by written and symlink-resolved path, hard links included, failing closed on anything unresolvable.
- **Constant-time secrets.** The `/v1` bearer is compared in constant time; the yard hook secret is only ever sent to a loopback `http://…/hooks/<name>` URL. Secret files must be owner-only, and no log, error or answer carries a token, secret, settings value or the raw text of a refused request.
- **Secret-free handlers.** `[[command]]` executables run by argv (never a shell) in their own process group with a fixed environment (`PATH`, `HOME`, `LANG`, `TZ`, `TELEGRAM_BRIDGE_COMMAND`) — none of the bridge's token, secrets or settings path — under a timeout and an output cap.
- **Telegram limits enforced locally.** Text and captions are measured in UTF-16 code units as Telegram counts them (4096 / 1024), and every inline button's `callback_data` is checked against the 64-byte cap before sending.
- **One poller per bot.** A per-bot lock keeps one bridge per token on the host; if Telegram still answers `409 Conflict`, the process exits `2` so `RestartPreventExitStatus=2` stops the restart loop.
- **Forward-compatible decoding.** Unknown TOML keys and additive JSON fields never break a read; input that does fail is refused with an error naming the key or line, never its value.

## Development

```sh
CGO_ENABLED=0 go build ./...
go vet ./...
go test -race ./...
```

House rules (see `AGENTS.md`): pure Go only, every source file under 1,000 lines, acyclic `internal/` packages, user-facing text only in `internal/i18n/{en,ru}.json`, and commit subjects as `<type>(<scope>): <imperative summary>` within 72 characters.

## License

[MIT](LICENSE)
