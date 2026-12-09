# yardr-tg

The yard's Telegram bridge: one static Go binary holding the Telegram long
poll, the yard's event stream, native cards and the loopback `/v1/*` HTTP API
(`internal/httpapi`) the `yardr` source packs and CLI call.

- Build: `CGO_ENABLED=0 go build ./...` — pure Go only (modernc.org/sqlite,
  BurntSushi/toml); no cgo, no new dependencies without a reason in the commit.
- Test: `go test -race ./...` must pass before every hand-off.
- Every Go source file stays under 1,000 lines; split by concern before that.
- Packages under `internal/` stay acyclic: `config` and `i18n` import no other
  internal package; `store` imports neither.
- Decode external JSON and TOML forward-compatibly: an additive unknown key
  never fails a read model; unknown settings keys are reported, not fatal.
- Input that fails to decode is refused with an error naming what was read
  (key, field, line), never the raw text.
- Never log, echo or put in an error a token, secret or settings value.
  Compare secrets with `config.EqualSecret`; check outbound file paths with
  `IsProtectedPath`.
- Talk to Telegram over HTTP and to the yard over its socket from Go; never
  spawn `yardr`, `curl` or a shell — except one fixed-argv
  `yardr session nudge --clear` exec tapped by the operator.
- User-facing text lives in `internal/i18n/{en,ru}.json`; both files carry
  the same keys and placeholders (the test enforces it).
- Commit subjects: `<type>(<scope>): <imperative summary>`, at most 72 chars.

## Testing discipline

The same clamp is injected into yard briefs from `.yardr/depot.md`.

- Keep `*_test.go` lines / non-test `.go` lines under `cmd/` and `internal/`
  at or below 0.50; report before/after test LOC and ratio at hand-off.
- Test contracts, security/auth boundaries, persistence/idempotency and
  `-race` concurrency only; prefer compact table-driven subtests.
- Reuse shared test helpers; never duplicate a fake Telegram or `yard.sock`
  server across packages.
- No giant fake harnesses, copy-pasted setup, coverage-padding or mutation
  loops, or trivial getter/setter/constant tests.
