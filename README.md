<h1 align="center">yardr-tg</h1>

<p align="center">
  <b>The yard's Telegram bridge — one static Go binary, no subprocess glue.</b><br>
  Connect your private Telegram chat to a <code>yardr</code> yard for live messages, native decision cards, operator hubs, media and voice notes.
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
  <code>yard.sock HTTP/1.1 + NDJSON</code> ·
  <code>loopback /v1 API</code> ·
  <code>EN + RU</code>
</p>

---

## Why `yardr-tg`?

- **One binary, zero glue.** A single static Go daemon talks directly to Telegram and `yard.sock` — no Python, no `curl`, no shell wrappers, and durable SQLite WAL state out of the box.
- **Private by default.** Strict single-operator allowlist (`bot.chat_id == bot.user_id`), owner-only `0600` secrets, protected-path denylist on outbound files, and safe `NotSent` vs `Unconfirmed` delivery tracking.
- **Native yard control in Telegram.** Answer decision, run and siding cards right in chat, route forum topics to crews, manage beads and models with `/yard`, `/crew` and `/quota`, and transcribe voice notes through Whisper.
- **Ready in two minutes.** `yardr-tg init` verifies your bot token, auto-pairs your chat, writes locked-down secrets and config, creates the `systemd --user` service (Linux) or `launchd` LaunchAgent (macOS), and prints the exact `yardr` wiring commands.

## Quickstart

### 1. Install `yardr-tg`

Download the latest static binary for Linux or macOS (`darwin/arm64`, `darwin/amd64`) from Releases and place it on your `PATH` (for example `~/.local/bin/yardr-tg`), or build from source (Go 1.27+):

```sh
CGO_ENABLED=0 go build -trimpath -o ~/.local/bin/yardr-tg ./cmd/yardr-tg
```

### 2. Run `yardr-tg init`

Create a bot with `@BotFather` in Telegram, then run the setup wizard:

```sh
yardr-tg init
```

Paste your BotFather token (hidden input, never echoed or logged) and send the printed `/start <code>` pairing message to your bot in Telegram. The wizard verifies the bot, pairs your private chat, generates owner-only (`0600`) secrets, `telegram-bridge.toml`, the `yardr` source declaration and bundled skills, and optionally writes a `systemd --user` unit (Linux) or `launchd` LaunchAgent (macOS).

`init` extracts four core skills. The Telegram Mini App is optional. Set `enabled = true` under `[mini]` and run `yardr-tg skills extract --settings "$S"` with your settings path to include `telegram-miniapp`. Deep-link buttons also need an HTTPS `public_url`.

### 3. Start the service and wire `yardr`

Run the copy-paste commands printed at the end of `yardr-tg init`:

```sh
# Linux (systemd --user)
yardr-tg check --settings ~/.config/myyard-telegram/telegram-bridge.toml
systemctl --user daemon-reload
systemctl --user enable --now myyard-telegram.service

# macOS (launchd)
yardr-tg check --settings ~/.config/myyard-telegram/telegram-bridge.toml
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/dev.yardr.myyard-telegram.plist
launchctl kickstart -k gui/$(id -u)/dev.yardr.myyard-telegram
```

Then run the printed `yardr` commands (`yardr source add`, `yardr source set … env_file=…`, `yardr source grant`, `yardr settings set hook_addr …`, `yardr hook add`, `yardr user identity`, and `yardr skill add`) — every secret stays in its `0600` file.

## Docs

- **[Configuration](docs/configuration.md)** — manual `telegram-bridge.toml`, card ownership filters, topics, reactions, operator hubs, Whisper voice transcription, and `systemd --user` / `launchd` services.
- **[CLI & HTTP API Reference](docs/reference.md)** — `yardr-tg` subcommands (including `init`), flags, exit codes, loopback `/v1/*` routes, checklists, siding cards, and bundled `skills/`.
- **[Architecture & Security](docs/architecture.md)** — system diagram, package layout, security & reliability invariants, and development rules.

## License

[MIT](LICENSE)
