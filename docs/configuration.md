# Configuration

`yardr-tg init` generates a minimal, validated `telegram-bridge.toml`, owner-only (`0600`) secret files, and an optional `systemd --user` unit (Linux) or `launchd` LaunchAgent (macOS) automatically. This guide covers manual configuration and every optional feature.

## Settings file (`telegram-bridge.toml`)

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
checklist_debounce_seconds = 20              # quiet window after the last checklist tap

[yardr]
hook_url         = "http://127.0.0.1:8790/hooks/tgbridge"     # the yard's inbound hook
hook_secret_file = "/home/operator/.config/myyard-telegram/hook-secret"
source   = "tgbridge"                        # yardr source name (default "tgbridge")
home     = "/home/operator/.yardr"           # yard home: yard.sock lives here
operator = "operator"                        # acts as this operator over yard.sock
cards    = true                              # enable this bridge's native cards
# cards_push = false                         # default true with cards: post new cards unprompted
# handoff_notices = false                    # default true: announce crew handoffs in the chat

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

[mini]                                      # optional Telegram Mini App (see docs/mini-app.md)
enabled         = false
# base_path    = "/example"                 # mount prefix, default "/mini"
local_read_url  = "http://127.0.0.1:8793"
max_age_seconds = 3600                        # 60..86400
# forge_base_url = "https://forge.example"
```

`~` is expanded in every path. Keys this binary does not know are reported (by `check`) and logged (by `serve`), never fatal.

## Card ownership filters

With `cards = true` and the same `lock_dir`, one unfiltered bridge can own all of a yard's cards, or filtered bridges can share ownership. For complementary ownership, add these settings to the first bridge's `[yardr]` table:

```toml
cards_depots = ["homelab", "render", "render-pack"]
cards_askers = ["secretary"]
```

Use the same lists with the exclude keys on the second bridge:

```toml
cards_exclude_depots = ["homelab", "render", "render-pack"]
cards_exclude_askers = ["secretary"]
```

A matching depot or asker is enough for either mode. Each configured list must contain one or more distinct names, and each bridge can use one mode. The filters apply to automatic card pushes, `/decide`, and the status pin's open asks.

## Quota alerts

`[yardr.quota]` optionally watches quota windows and sends the operator one Telegram message per provider window per reset cycle once its used percent reaches a threshold:

```toml
[yardr.quota]
alert_pct = 98          # 1..100 (0 disables): alert when a window reaches this percent
alert_interval = 300    # seconds between polls, at least 30 (default 300)
```

Each alert goes exactly once per provider, window and reset time (without a reset time, at most once a day); it re-arms when the window resets. The built-in `machine` source is skipped. Like `/quota`, alerts need `[yardr] home` + `operator`.

## Mini App (`[mini]`)

With `enabled = true`, the bridge serves the Telegram Mini App shell at `GET <base_path>` and `GET <base_path>/` and its operator-only API at `<base_path>/api/*` (including the read-only `Parcels` → **Inbox** drill-in at `GET <base_path>/api/inbox`, with no extra settings or public routes), gated by the `X-Telegram-Init-Data` HMAC check plus the `user.id == bot.user_id` allowlist; with `false` (the default), those paths answer `404`. Enabling it needs `[yardr] home` + `operator`. `base_path` (default `/mini`, e.g. `/example`) mounts the shell and API under another prefix so several yards can share one tunnel hostname; it must be a `/`-led path of `[A-Za-z0-9._-]` segments and must not be `/v1` or under it. `local_read_url` (default `http://127.0.0.1:8793`) must be a loopback `http://` URL with an explicit port and no userinfo, query, fragment or traversal; `max_age_seconds` (default `3600`, valid `60`–`86400`) bounds the `initData` replay window; `forge_base_url` (default unset) is an optional `http://`/`https://` link base without userinfo, query, fragment or control characters. The tunnel rule, BotFather setup, Inbox contract and threat model live in [`mini-app.md`](mini-app.md).

## Feature reference

- **Private allowlist relay.** Only the paired user in the paired private chat (`bot.chat_id == bot.user_id`) is read; the allowlist is applied before anything an update names is read. Messages go to the yard's hook.
- **Forum topics.** Configured `[[topic]]` tables are created once and routed to their crew; with `[topics] auto = true`, topics the user creates are picked up too.
- **Bridge notices apart from agents.** Plain bridge notices, including `/v1/tell`, nudge offers, handoff starts, reply usage and errors, and failed commands, lead with `[telegram] system_prefix` (`⚙️ Yard:` by default, `""` for none). The bridge sends handoff notices silently to the crew's topic or to General when it serves the crew, unless `[yardr] handoff_notices = false` opts out. Agents' messages, mail mirrors, cards, hub panels and button toasts keep their own presentation. A card redraws itself when it accepts a text reply.
- **Reactions, pins, typing and read states.** `/v1/react` sets an agent's own reaction (`seen`/`done` alias the `[reactions]` emoji, `none` clears); nothing reacts on its own. With `read`, the bridge follows the yard's event stream (landed → read → done), and `nudge_after` offers a nudge for a message left unread. `[typing]` shows typing while the crew works on one. The status pin shows the topic crew's context usage when available. `/v1/pin` keeps named pin slots.
- **Operator hubs** (with `[yardr] home` + `operator`):
  - `/yard` — a tabbed yard status hub with bead controls, re-read from the yard on every open and tap.
  - `/crew` — switch a crew's model from `[yardr.switch_model]` / `[[yardr.switch_crews]]` picks (saves crew config and mails a handoff notice).
  - `/nudge` — pick a session and nudge it.
  - `/quota` — quota windows from the yard's native `Limits` call (`[yardr.quota]`).
- **Native cards and `/decide`** (with `[yardr] cards = true`). Cards are drawn from the yard's own card JSON, with no per-kind list: asks, stage asks, runs, setup and secret requests, depot pushes, identity and pairing cards, moves, previews and outcomes all go through one renderer. Weighty actions take a second **Confirm** tap (or a reply with the ask's number) within 60 s, and every write is an `ActCard` carrying the guard (turn, held count, revision) the card was drawn at. `cards_push` (true by default with `cards = true`, `false` for pull-only `/decide`) posts new cards unprompted, optionally into `cards_push_topic`.
- **Media and voice.** Inbound files and albums are saved owner-only under `state_dir`; outbound attachments (one file or an album) pass the protected-path policy. With `[transcribe] enabled = true`, voice notes are relayed first and their transcript second, through the host-wide whisper FIFO queue; `method = "auto"` tries the GPU and falls back to the CPU, and pending transcripts resume after a restart.
- **Mail mirrors.** Whole mail is on whenever yard RPC is configured: a tell's whole mail is mirrored into the chat and the mail's own tell is then a delivered no-op; `[yardr.mail] enabled = false` opts out. `[yardr.peer_mail]` mirrors linked-yard mail of the listed crew into a topic.
- **Custom commands.** `[[command]]` adds `/name` handlers — an executable or a `http://127.0.0.1:<port>/…` URL — answering `{"actions": [...]}` over JSON, with their own callback prefixes; `[[menu]]` adds plain menu entries. The `/` menu is set from all of these.
- **i18n and time.** All UI text is embedded in English and Russian (`language = "en" | "ru"`); `timezone` takes an IANA zone or a `±HH:MM` offset, and the IANA database is compiled in.
- **Telegram Mini App** (with `[mini] enabled = true`). The two-tab shell (`Parcels`, `Lines`) with the read-only operator **Inbox** drill-in and API (under `[mini] base_path`, `/mini` by default) behind `X-Telegram-Init-Data` HMAC-SHA256 plus the operator allowlist, exposed through a base-path-only Cloudflare Tunnel ingress (see [`mini-app.md`](mini-app.md)).

## Check and serve

```sh
yardr-tg check --settings ~/.config/myyard-telegram/telegram-bridge.toml
yardr-tg serve --settings ~/.config/myyard-telegram/telegram-bridge.toml
```

`check` validates settings, secret files, the store (read only), `yard.sock` and `getMe` without polling, one `ok`/`FAIL` line each. Instead of `--settings`, you can set `TELEGRAM_BRIDGE_SETTINGS`.

## Manual `systemd --user` unit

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

## Manual `launchd` LaunchAgent (macOS)

`yardr-tg init` writes this plist automatically on macOS (or with `--launchd`). Because `launchd` cannot exclude exit code `2` (Telegram `409 Conflict`), `ThrottleInterval` bounds restarts.

```xml
<!-- ~/Library/LaunchAgents/dev.yardr.myyard-telegram.plist -->
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>dev.yardr.myyard-telegram</string>
  <key>ProgramArguments</key>
  <array>
    <string>/Users/operator/.local/bin/yardr-tg</string>
    <string>serve</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>TELEGRAM_BRIDGE_SETTINGS</key>
    <string>/Users/operator/.config/myyard-telegram/telegram-bridge.toml</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ThrottleInterval</key>
  <integer>10</integer>
  <key>Umask</key>
  <integer>63</integer>
  <key>StandardOutPath</key>
  <string>/Users/operator/.local/state/myyard-telegram/yardr-tg.log</string>
  <key>StandardErrorPath</key>
  <string>/Users/operator/.local/state/myyard-telegram/yardr-tg.err.log</string>
</dict>
</plist>
```

```sh
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/dev.yardr.myyard-telegram.plist
launchctl kickstart -k gui/$(id -u)/dev.yardr.myyard-telegram
tail -f ~/.local/state/myyard-telegram/yardr-tg.log ~/.local/state/myyard-telegram/yardr-tg.err.log
```
