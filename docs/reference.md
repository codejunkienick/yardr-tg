# CLI & HTTP API Reference

## CLI reference

```text
yardr-tg <command> [--settings <path>] [flags]
```

| Command | What it does |
| --- | --- |
| `init` | Interactive setup wizard: validate bot token, pair private chat, write `0600` secrets, minimal config and optional `systemd --user` unit or `launchd` LaunchAgent |
| `serve` | Run the bridge daemon |
| `check` | Validate settings, store, `yard.sock` and Telegram without polling |
| `skills` | Extract or inspect the bundled Telegram skills |
| `topics` | List configured and discovered topics (from the store, read only) |
| `send` | Send a message through the running daemon (text, or `-` for stdin) |
| `pin` | Keep a slot pinned with text through the running daemon |
| `unpin` | Unpin a slot through the running daemon |
| `react` | React to a message through the running daemon |

`send`, `pin`, `unpin` and `react` call the daemon's loopback API with the callback secret and write nothing themselves.

### `init` flags

All `init` flags are optional:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--yard` | `myyard` | Yard name |
| `--config-dir` | `~/.config/<yard>-telegram` | Config and secrets directory (`0700`) |
| `--state-dir` | `~/.local/state/<yard>-telegram` | State directory for SQLite and inbound files (`0700`) |
| `--listen` | `127.0.0.1:8765` | Loopback HTTP API listen address |
| `--yard-home` | `~/.yardr` | `yardr` home directory (`yard.sock` lives here) |
| `--operator` | `$USER` | Yard operator name |
| `--hook-name` | `tgbridge` | Yard hook and source name |
| `--user-id` | *(interactive `/start`)* | Paired Telegram user ID; skips interactive pairing |
| `--language` | `en` | UI language (`en` or `ru`) |
| `--timezone` | local system (`TZ` / `/etc/localtime` / `UTC`) | IANA timezone or `±HH:MM` offset |
| `--systemd` | `false` | Write `~/.config/systemd/user/<yard>-telegram.service` without prompting |
| `--launchd` | `false` | Write `~/Library/LaunchAgents/dev.yardr.<yard>-telegram.plist` without prompting |
| `--force` | `false` | Overwrite an existing `telegram-bridge.toml` |

### Runtime & client flags

| Flag | Commands | Meaning |
| --- | --- | --- |
| `--settings` | serve, check, topics, send, pin, unpin, react | Settings file (default `$TELEGRAM_BRIDGE_SETTINGS`) |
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
| `/v1/send` (a non-empty `rich_message` sends as `/v1/rich`), `/v1/tell` | `POST` |
| `/v1/widget` (a `message_id` updates as `/v1/widget/data`) | `POST` |
| `/v1/checklist`, `/v1/checklist-edit` | `POST` |
| `/v1/carousel` | `POST` |
| `/v1/topic` (`action`: create, edit, close, reopen, delete), `/v1/topic-*` aliases | `POST` |
| `/v1/posted`, `/v1/read` | `GET` or `POST` |
| `/v1/react`, `/v1/pin`, `/v1/unpin` | `POST` |
| `/v1/ask-close`, `/v1/card`, `/v1/run-ask`, `/v1/ask-card`, `/v1/siding-card` | `POST` |

Statuses: `200` answered, `400` refused before anything was sent, `403` bad credential, `503` with `Retry-After` for a tell safe to retry, `500` "delivery unconfirmed".

### Dynamic topics

`POST /v1/topic-create` takes a `name` of 1–128 characters, optional Telegram
`icon_color` and `icon_custom_emoji_id`, and an optional `crew` that defaults
to the bridge's crew. It returns
`{"created":true,"name":"Build","thread_id":77,"conversation":"1001:topic:77"}`.
The bridge routes the topic immediately, including when `[topics].auto` is
disabled. Use the returned `conversation` for replies when names repeat or
the bridge normalizes a name. Each successful create makes a new topic.

`POST /v1/topic-delete` takes exactly one selector, either the served
`topic` name, positive `thread_id`, or `conversation` returned by creation.
It deletes the served dynamic topic and its Telegram messages and returns
`{"deleted":true,"thread_id":77}`. Configured topics and the main
conversation are outside this route's scope.

The `yardr-tg init` connector template ships one `topic` call (`action`) under `calls:`
(see `renderSourceDeclaration` in `cmd/yardr-tg/init_assets.go`).

### In-place replacement on `/v1/send`

`POST /v1/send` accepts an optional `replace_message_id` (positive integer or digits-only string) to edit an existing message in place instead of posting a new one:

- With no attachments, the bridge calls Telegram `editMessageText` (updating text and `keyboard`).
- With one `photo`, `video`, or `document` attachment, the bridge calls Telegram `editMessageMedia` (updating media, caption, and `keyboard`).
- Combining `replace_message_id` with `reply_to`, multi-file `attachments` albums, or `voice`/`video_note` attachments is refused with `400`.
- Replacing a message retires the controls it carried (open asks, a carousel, a checklist), updates the outbound message log for `/v1/read`, and returns `{"delivered": true, "message_id": "<id>", "conversation": "...", "replaced": true}` (preserving idempotency key semantics). A checklist update still owed to the crew is delivered; `/v1/checklist-edit` then refuses the message.
- If the edit reached Telegram but could not be recorded, the answer is `ambiguous_delivery_requires_manual_reconciliation`. Retrying that key never edits again and the old controls stay inactive; send the wanted content under a new key to settle it.
- A `rich_message` edit (here or on `/v1/rich`) follows the same rules. Retrying its key replays the receipt, without `changed`, and never reverts a newer edit; the same key with other content is `idempotency_key_conflict`.

### Checklists

`/v1/checklist` accepts a `title` and an ordered `tasks` list of `{id, text, done?}` objects. Task IDs are unique strings or positive integers. Set `interactive: true` to let the paired operator toggle tasks. Use `topic` or `conversation` for a topic, `silent` to suppress notifications, and an optional `key` or `Idempotency-Key` header to retry a send. Use the returned `message_id` with `/v1/checklist-edit` to change the title, replace the task list or set `interactive`. Operator taps edit the message immediately. The bridge sends one webhook with the net changes after the configured quiet window.

### Carousels

`POST /v1/carousel` sends a 2–20 slide bridge-owned carousel and handles `◀️` / `▶️` page flips in-process with zero hook round-trips:

- `pages`: JSON array (or JSON-encoded string) of 2–20 items `{attachment?, kind?, text?}`. All pages must be either media (`attachment` set; `kind` is `photo`, `video`, or `document`, inferred from extension when omitted) or all text (`attachment` absent).
- `pick_label`: optional single-line button label for picking the currently displayed slide.
- `actions`: optional JSON array (or JSON-encoded string) of up to 4 extra buttons `[{text, value}]`.
- `topic` / `conversation`, `format` (`auto`, `plain`, `html`, `markdown`), `silent`, and `key` (or `Idempotency-Key` header) follow `/v1/send` routing and idempotency rules.
- Returns `{"delivered": true, "message_id": "<id>", "carousel_id": "<id>", "pages": N, "conversation": "..."}`.
- Page flips (`◀️` / `▶️`) wrap around `0 <-> N-1`, cache Telegram `file_id`s on first upload so revisits never re-upload, and do not wake the yard. Tapping `pick_label` or an action button closes the carousel, clears its keyboard (appending `✓ <label>` when it fits), and delivers one hook message `[carousel pick | page: <i+1>/<N> | value: <value> | message: <msg_id>] <slide text>`.

### Siding cards

`POST /v1/siding-card` shows a depot's sidings and their waiting beads, with a **Fold** button that folds exactly the beads shown (re-read first) and **Leave waiting**.

## Bundled skills

`skills/` bundles agent skills for working through this bridge:

- `skills/telegram-attachments` — outbound file and album attachments
- `skills/telegram-formatting` — message formatting and Telegram HTML
- `skills/telegram-run-asks` — native run-ask approvals
- `skills/telegram-voice-transcripts` — voice note transcripts
- `skills/telegram-miniapp` — optional bead deep links, extracted and checked
  only when `[mini]` has `enabled = true`

On startup, `serve` logs one notice if the local copies are missing, outdated
or unreadable. `check` prints the same notice and continues its health checks.
Both look in the `skills` directory beside the settings file.

After upgrading the binary, check and refresh the local copies with the
settings path used by the bridge:

```sh
yardr-tg skills status --settings "$S"
yardr-tg skills extract --settings "$S"
```

`status` reports each bundled `SKILL.md` as up-to-date, missing, outdated or
unreadable. It exits 0 when all bundled copies match and 1 when any need
attention. Both commands default to `$TELEGRAM_BRIDGE_SETTINGS` and use the
settings file to select the skills and locate their directory.

`extract` refreshes the bundled `SKILL.md` files with private permissions
(`0700` directories and `0600` files). To stage a clean set for review, use
`yardr-tg skills extract --dir /path/to/staging`. The directory passed to
`--dir` directly holds the extracted `telegram-*` directories. Used alone,
`--dir` stages the four core skills and ignores the environment. Pass
`--settings "$S"` alongside `--dir` to select skills for a specific bridge.

Review the staged directories, then run the `yardr skill add` loop printed by
`extract` in the intended yard. The loop lists only the selected skills.
Disabling the Mini App leaves previously extracted or installed copies in place.
`yardr skill add` replaces an installed skill
with the same name, so install individual reviewed skills if you maintain
custom versions in the yard.
