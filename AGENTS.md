# Agent instructions

`al` is the native Go CLI for [Agent Library](https://github.com/croutoncreations/agent-library): remote file management, history and review over the service's REST API. See [README.md](README.md) for user-facing behavior. The service itself lives in the separate `agent-library` repository.

## Layout

- `cmd/al/main.go`: entry point. Maps `cli.ExitError` to its exit code; every other error exits 1.
- `internal/cli/`: Cobra commands (`cli.go`) and device-code login (`auth.go`). `cli.New(Options{...})` takes injectable stdin/stdout/stderr, config store, browser opener and wait function, so tests never touch real I/O or sleep.
- `internal/library/`: HTTP client for the service: JSON requests, retries with idempotency keys, upload/download with SHA-256 integrity checks.
- `internal/config/`: profile store (`profiles.json`, dir 0700, file 0600; `AL_CONFIG_DIR` overrides the location).
- `test/install_test.go`: runs `scripts/install.sh` against a local fixture server.
- `scripts/release.py`: cross-compiles release archives, checksums and the Homebrew formula. `scripts/integration.mjs`: end-to-end run against a real local Worker from an `agent-library` checkout.

## Rules for changes

- **No data loss.** Replacing a file requires an explicit `--expected-revision`; metadata changes require `--expected-meta-version`. `get` never overwrites an existing destination without `--force`. Downloads are verified (length and SHA-256) before the destination is published. Don't weaken any of these to make a command more convenient.
- **Human-only actions stay out.** There is no untrash, folder rename/delete or permanent-purge command, and `TestCLIProvidesNoAgentUntrashCommand` enforces the untrash case. Don't add them.
- **Credentials.** Never print, log or include tokens in errors. Credentials are bound to their host; don't add fallbacks that send a token to another host. Device login generates the key locally and sends only its hash.
- **No silent fallbacks.** A missing server endpoint is an error, not a cue to switch transports or access paths.
- **Exit codes:** 0 success, 1 failure, 3 when `put --require-published` ends in pending review. Treat them as a public contract.
- **Output:** `--json` writes clean JSON to stdout; progress and login instructions go to stderr. `cat` writes raw bytes only.
- **Retries:** mutations reuse one idempotency key across retries within a command.
- **Tests:** use `httptest` fixtures and `t.TempDir()` stores with synthetic data (`example.test` hosts and emails). Never real accounts, keys or user content. Every behavior change gets a test in the matching `_test.go`.
- **Dependencies:** standard library plus Cobra only. Ask before adding a module. The Go version is pinned in `.go-version`, which CI uses.
- **Docs:** when command flags or behavior change, update README.md in the same change.

## Checks before handing back

```sh
gofmt -l . && go vet ./... && go test -race ./... && go build -o al ./cmd/al
```

`gofmt -l` must print nothing. Run a single test with `go test -race -run TestName ./internal/cli/`.

For changes to transfers, login or review, also run the end-to-end integration against a local `agent-library` checkout (see README.md, "Development"). It needs `npm ci` in that checkout and uses only synthetic local data. If you can't run it, say so rather than reporting it as passed.

Releases are cut by pushing a `vX.Y.Z` tag. Don't tag or publish unless asked.
