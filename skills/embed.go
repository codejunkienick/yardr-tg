package skills

import "embed"

// FS holds the bundled Telegram agent skills so binary-only installs can
// materialize them through `yardr-tg init` and `yardr-tg skills extract`.
//
//go:embed telegram-*/SKILL.md
var FS embed.FS
