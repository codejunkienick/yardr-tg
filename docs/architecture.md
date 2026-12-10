# Architecture & Security

## Design overview

- **One daemon, not a pipeline.** A single compiled process holds the Telegram long poll, the yard's event stream, the card renderer and the loopback API. It never spawns `yardr`, `curl` or a shell to do its job — except one fixed-argv `yardr session nudge <crew> --clear` exec, run only when the operator taps the held-nudge alert's button.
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
        mini["mini<br/>/mini/* shell + API"]
        store[("store<br/>SQLite WAL")]
        tgc["tg<br/>Bot API client"]
    end

    YS["yard.sock<br/>HTTP/1.1 + NDJSON events"]
    HOOK["yard hook<br/>http://127.0.0.1/hooks/..."]
    W["whisper-cli<br/>(optional, shared FIFO)"]
    CLI["yardr-tg send / pin / react<br/>and other local clients"]
    WA["Telegram WebApp client<br/>(initData in header)"]
    CF["cloudflared tunnel<br/>(/mini/* only, 404 rest)"]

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
    httpapi --> mini
    WA -- "HTTPS /mini/*" --> CF
    CF -- "loopback" --> mini
    relay --- store
    cards --- store
    httpapi --- store
```

## Package layout

| Package | Role |
| --- | --- |
| `cmd/yardr-tg` | CLI (`init`, `serve`, `check`, `topics`, `send`, `pin`, `unpin`, `react`) and daemon wiring |
| `internal/relay` | Inbound half: one `getUpdates` long poll, the private allowlist, forum-topic routing, read states and typing |
| `internal/hubs` | Operator commands over `yard.sock`: `/yard`, `/crew`, `/nudge`, `/quota` |
| `internal/cards` | Native cards drawn from the yard's `Cards` / `GetCard` JSON; every tap becomes one guarded `ActCard` |
| `internal/commands` | The user's own `[[command]]` handlers (executable or loopback URL) |
| `internal/media` | Inbound files, outbound path policy, voice transcription through the shared whisper queue |
| `internal/httpapi` | Loopback `/v1/*` HTTP API for the `yardr` source packs and CLI |
| `internal/mini` | Telegram Mini App: embedded `/mini` shell and `/mini/api/*` behind `X-Telegram-Init-Data` HMAC-SHA256 plus the operator allowlist |
| `internal/store` | One pure-Go SQLite database in WAL mode with migrations and TTL GC |
| `internal/tg` | Bot API client, delivery classifier, Telegram HTML formatting, splitting and Markdown rendering |
| `internal/yard` | `yard.sock` client, event stream, hook sender, per-bot and card-owner locks |
| `internal/config` | Settings loader, validation, protected-path policy, secret files |
| `internal/i18n` | Embedded English and Russian UI text |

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

House rules (see [`AGENTS.md`](../AGENTS.md)): pure Go only, every source file under 1,000 lines, acyclic `internal/` packages, user-facing text only in `internal/i18n/{en,ru}.json`, test-to-production LOC ratio <= 0.50, and commit subjects as `<type>(<scope>): <imperative summary>` within 72 characters.
