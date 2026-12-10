# yardr-tg depot rules

Standing rules for every builder and reviewer on this depot. `AGENTS.md`
carries the same invariants for any agent working in the repo.

## Build and verify

Run the depot gate on your last commit, from the worktree:

- `sh .yardr/test` — `gofmt -l` check, `CGO_ENABLED=0 go build ./...`,
  `go vet ./...`, then `go test -race ./...`. Record the exact line in the
  handoff note:
  `test: go test -race ./... @ <short-sha>: pass, <n> ok, 0 failed`.

## Test-bloat clamp (mandatory)

- Keep the repo-wide test-to-production ratio at or below **0.50**:
  `*_test.go` lines divided by non-test `.go` lines under `cmd/` and
  `internal/`. Measure it on the base and on your head:

  ```sh
  t=$(find cmd internal -name '*_test.go' -print0 | xargs -0 cat | wc -l)
  p=$(find cmd internal -name '*.go' ! -name '*_test.go' -print0 | xargs -0 cat | wc -l)
  awk -v t="$t" -v p="$p" 'BEGIN { printf "test=%d prod=%d ratio=%.3f\n", t, p, t/p }'
  ```

- Report before/after test LOC, the delta and both ratios in the handoff note.
- Write lean, high-signal tests only: contracts, security/auth boundaries,
  persistence and idempotency, and `-race` concurrency. Prefer compact
  table-driven subtests over one function per case.
- Reuse the shared test helpers. Never duplicate a fake Telegram or fake
  `yard.sock` HTTP server across packages; when a second package needs one,
  extract it to a shared helper instead of copying it.
- No giant bespoke fake harnesses, no copy-pasted setup boilerplate, no
  coverage-padding or mutation loops, no trivial getter/setter/constant tests.
- Reviewers: gratuitous test bloat, a duplicated harness, or pushing the
  ratio over 0.50 without strong, stated justification is a **P1** finding.

## Core invariants

- Pure Go: `CGO_ENABLED=0`; no new dependency without a reason in the commit.
- Every Go source file stays under 1,000 lines; split by concern before that.
- `internal/` imports stay acyclic (`config` and `i18n` import no internal
  package; `store` imports neither).
- Decode JSON and TOML forward-compatibly: additive unknown keys never fail a
  read; bad input is refused with an error naming what was read, never the
  raw text.
- Never log, echo or put in an error a token, secret or settings value.
  Compare secrets with `config.EqualSecret`; check outbound paths with
  `IsProtectedPath`.
- `internal/i18n/en.json` and `ru.json` carry the same keys and placeholders.
- Commit subjects: `<type>(<scope>): <imperative summary>`, at most 72 chars.
