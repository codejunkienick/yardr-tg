package skills

import "embed"

// FS holds the bundled Telegram agent skills so binary-only installs can
// materialize them during `yardr-tg init`.
//
//go:embed telegram-*/SKILL.md
var FS embed.FS
