---
name: telegram-miniapp
description: Add a button that opens a bead in the optional Telegram Mini App. Use with telegram-formatting for send or rich messages.
---

# Open a bead in the Telegram Mini App

On `send` or `rich`, add this keyboard and replace the example bead ID with the target bead:

```sh
keyboard='[[{"text":"Open","mini_bead":"yardr-6q6v"}]]'
```

Each button has one action. Use only `text` and `mini_bead` on this button. Put any other action on a separate button.

The bridge needs `enabled = true` and an HTTPS `public_url` under `[mini]`. If it refuses the request with `mini_public_url_not_configured`, omit the button and include the bead ID in the message.
