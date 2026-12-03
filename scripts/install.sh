#!/bin/sh
# Agent Library CLI installer. No sudo, no shell profile edits; verify before publishing.
set -eu
repo=croutoncreations/agent-library-cli
fail() { printf 'al installer: %s\n' "$*" >&2; exit 1; }
command -v curl >/dev/null 2>&1 || fail 'curl is required'
command -v tar >/dev/null 2>&1 || fail 'tar is required'
case "$(uname -s)" in Darwin) platform=darwin ;; Linux) platform=linux ;; *) fail 'use a release ZIP on Windows; this script supports macOS and Linux' ;; esac
case "$(uname -m)" in arm64|aarch64) arch=arm64 ;; x86_64|amd64) arch=amd64 ;; *) fail 'unsupported CPU architecture' ;; esac
version=${AL_VERSION:-}
if [ -z "$version" ]; then
  version=$(curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' "https://github.com/$repo/releases/latest/download/VERSION") || fail 'could not find the latest release'
fi
version=${version#v}
printf '%s\n' "$version" | awk '/^[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.-]+)?$/ {ok=1} END {exit !ok}' || fail 'invalid release version'
base=${AL_DOWNLOAD_BASE:-https://github.com/$repo/releases/download/v$version}
case "$base" in https://*) protocols='=https' ;; http://127.0.0.1:*|http://localhost:*) protocols='=http' ;; *) fail 'downloads require HTTPS (loopback is allowed for installer tests)' ;; esac
asset=agent-library-cli_${version}_${platform}_${arch}.tar.gz
tmp=$(mktemp -d) || fail 'could not create a temporary directory'
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
for file in "$asset" checksums.txt; do
  curl --fail --silent --show-error --location --proto "$protocols" --proto-redir "$protocols" "$base/$file" -o "$tmp/$file" || fail "download failed: $file"
done
expected=$(awk -v name="$asset" '$2 == name {print $1}' "$tmp/checksums.txt")
[ "${#expected}" -eq 64 ] || fail 'release checksum is missing or ambiguous'
case "$expected" in *[!0-9a-f]*) fail 'invalid release checksum' ;; esac
if command -v sha256sum >/dev/null 2>&1; then actual=$(sha256sum "$tmp/$asset" | awk '{print $1}');
elif command -v shasum >/dev/null 2>&1; then actual=$(shasum -a 256 "$tmp/$asset" | awk '{print $1}');
else fail 'sha256sum or shasum is required'; fi
[ "$actual" = "$expected" ] || fail 'checksum verification failed; nothing installed'
tar -xzf "$tmp/$asset" -C "$tmp" al || fail 'invalid release archive'
[ -f "$tmp/al" ] && [ ! -L "$tmp/al" ] || fail 'release does not contain a regular executable'
dest=${AL_INSTALL_DIR:-$HOME/.local/bin}
mkdir -p "$dest" || fail 'could not create install directory'
install -m 755 "$tmp/al" "$dest/.al-install-$$" || fail 'could not stage executable'
mv -f "$dest/.al-install-$$" "$dest/al" || fail 'could not install executable'
printf 'Installed Agent Library CLI %s at %s/al\n' "$version" "$dest"
printf 'Run: al auth login\n'
case ":$PATH:" in *":$dest:"*) ;; *) printf 'Add this directory to PATH: %s\n' "$dest" ;; esac
