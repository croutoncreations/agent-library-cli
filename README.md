# Agent Library CLI

`al` brings simple remote file management to [Agent Library](https://github.com/croutoncreations/agent-library): browse, search, upload, download, inspect history, and review proposed edits.

A small native executable, with no runtime dependency. macOS and Linux releases support Apple Silicon/ARM64 and Intel/AMD64; Windows ZIPs support AMD64 and ARM64.

## Install

```sh
brew install croutoncreations/tap/agent-library-cli
```

Or download and run the installer:

```sh
curl -fsSLo /tmp/install-agent-library.sh \
  https://github.com/croutoncreations/agent-library-cli/releases/latest/download/install.sh
sh /tmp/install-agent-library.sh
```

The script verifies the archive’s SHA-256, installs in `~/.local/bin`, and never uses sudo or edits your shell configuration. Set `AL_INSTALL_DIR` to choose another directory or `AL_VERSION=0.1.0` to pin a version. Download Windows ZIPs and checksums from [Releases](https://github.com/croutoncreations/agent-library-cli/releases).

## Sign in

```sh
al auth login --email you@example.com
```

The CLI opens your browser and shows a short code. Confirm that the browser shows the same code, then choose a workspace, projects, and read or edit access. Nothing is selected by default. Your browser signs in through your library’s existing identity provider.

On a server, or to use your phone or another computer:

```sh
al auth login --no-browser --email you@example.com
```

Copy the displayed URL onto the other device and confirm the matching code there. The CLI waits for approval. Login requests expire after ten minutes. If interrupted, repeat the command to resume an unexpired request.

This uses a device-code flow for scoped API keys, not the service’s MCP OAuth grant. The CLI generates the API key locally; only its hash is sent during authorization. The browser never sees the key. Device approval explicitly shares your account email with this CLI; existing API keys keep their previous identity access. The connection is listed under **Connections → API keys**. Normal API-key lifetime, revocation and project permissions apply; when a key expires, sign in again.

You can also use an existing API key through stdin:

```sh
# Obtain the key using your own secret manager; do not put it in shell history.
my-secret-manager read agent-library | al auth login --token-stdin
```

For multiple accounts or self-hosted installations:

```sh
al --profile personal auth login --email you@example.com
al --profile other --host https://mcp.library.example.com auth login
al --profile personal auth status
```

Profiles and pending sign-ins are stored in a private `profiles.json` under your OS configuration directory (`~/Library/Application Support/agent-library` on macOS; `$XDG_CONFIG_HOME/agent-library` or `~/.config/agent-library` on Linux). The directory is mode 0700 and the file 0600. Set `AL_CONFIG_DIR` to override it. Credentials are not printed by commands. `auth logout` removes the local profile; revoke its key in the library to end access on other copies too.

## File management

```sh
al projects
al remote add work --project my-workspace/my-project
al ls work:
al folders work:
al mkdir work:Reports/2026
al put ./plan.md work:Reports/plan.md
al cat work:Reports/plan.md
al get work:Reports/plan.md ./downloaded-plan.md
al search rollout plan
```

A remote is a short project alias for the current profile. You can also use `workspace/project:path`, or `--project workspace/project` with a path or artifact ID. If exactly one project is shared, no project flag is needed.

Titles may be duplicated. A path that matches several artifacts fails and lists their IDs; use the desired `art_…` ID. Markdown/HTML/JSON/CSV extensions are supplied when listing titles without them. Artifact IDs are always the stable identity.

Downloads preserve the raw bytes and line endings, verify length and SHA-256, and publish the destination only after verification. An existing destination requires `--force`. `cat` verifies into a temporary file before emitting bytes to stdout.

Replacing a remote file requires the revision you previously read:

```sh
al ls work:Reports/ --json
al put ./plan.md work:Reports/plan.md --expected-revision 1 --note 'Update rollout'
al history work:Reports/plan.md
al diff work:Reports/plan.md --from 1 --to 2
al get work:Reports/plan.md ./old-plan.md --revision 1
al restore work:Reports/plan.md --from 1 --expected-revision 2
```

A stale revision fails without overwriting your local draft. The CLI does not automatically replace somebody else’s concurrent edits. Mutations retry with the same idempotency key within the command; uploads snapshot and hash the exact bytes before transfer.

Metadata has its own version, shown by `ls --json`:

```sh
al mv work:Reports/plan.md Reports/renamed.md --expected-meta-version 1
al trash work:Reports/renamed.md --expected-meta-version 2
```

Moves stay within a project. Restoring a trashed file and renaming/deleting folders require human administration and is not exposed by this CLI. There is no permanent-purge command.

## Review

```sh
al review list work:
al --project work review show prp_example
al --project work review approve prp_example --note 'Reviewed'
al --project work review reject prp_example --note 'Please update the numbers'
al --project work review withdraw prp_example
al --project work review approve-with-edits prp_example \
  --file ./reconciled.md --expected-revision 4
```

Review permission is separate from read/edit access and must be granted in Connections. A connection cannot approve its own proposals. A human using this CLI still acts through an API-key agent connection.

When review is required, `put`, `mv` and restore may produce **pending review**, rather than a published revision. The CLI shows the proposal ID explicitly. `put --require-published` exits 3 if review is pending; the upload remains intact for review. To revise your own new document while it waits for its first approval, use the returned artifact ID with `put --expected-revision 0`. Normal accepted operations exit 0; failures exit 1.

Use `--json` for automation. `cat` always emits bytes; progress and login instructions use stderr. History, search and review outputs include server pagination cursors; pass the next value with `--cursor` to continue. File listing automatically follows all pages; it is a best-effort listing, not a consistent snapshot for synchronization.

## Limits and compatibility

Text is limited to 10 MiB per version; binary files follow the workspace plan, up to the service ceiling of 90 MiB. Other file extensions can use `application/octet-stream`. JSON and CSV require App Connect to be enabled. Use `--mime` to override extension detection. Uploaded HTML remains subject to the service’s rendering rules.

Browser/device login, binary REST upload and metadata edits require the CLI-support service release. Older installations can still use `--token-stdin` for the REST operations they support. A missing endpoint produces an error rather than silently changing transports or access.

This release manages individual files and folders. The sync daemon is planned separately.

## Development

```sh
go test -race ./...
go vet ./...
go build -o al ./cmd/al
python3 scripts/release.py 0.1.0
```

Tests use local HTTP fixtures, including upload integrity, revision guards, retries, device login, identity matching, private credential storage and checksum-verified installation. With a compatible Agent Library core checkout, run the real Worker integration:

```sh
AL_CORE_DIR=/path/to/agent-library \
PATH="/path/to/agent-library/node_modules/.bin:$PATH" \
AGENT_LIBRARY_TEST_PORT_OFFSET=6000 node scripts/integration.mjs
```

The integration creates only synthetic local data and covers text/binary transfers, CRLF preservation, conflict refusal, rename/trash and refusal of agent untrash, reviews, device login and API-key stdin login. It starts and stops its own local Worker using core’s port allocator.

Tag `vX.Y.Z` to build release archives, checksums, installer and Homebrew formula through the release workflow. Copy the generated `agent-library-cli.rb` into `croutoncreations/homebrew-tap/Formula` after publishing. The tap’s checksum pins each platform archive.

MIT licensed.
