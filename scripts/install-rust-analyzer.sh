#!/usr/bin/env bash
# Installs the pinned rust-analyzer into bin-dir, plus the rust-src component
# and the standard library's own dependencies. install-lsp-servers.sh runs it
# with the other servers; the sandbox-macos job runs it alone, since crit
# offers Rust only under a sandbox (Language.NeedsSandbox).
#
# Requires rustup with a Rust 1.94+ toolchain.
#
# Usage: bash scripts/install-rust-analyzer.sh [bin-dir]   (default ~/.local/lsp/bin)
set -euo pipefail

RUST_ANALYZER_VERSION=2026-11-23

BIN="${1:-$HOME/.local/lsp/bin}"
mkdir -p "$BIN"

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "unsupported architecture: $(uname -m)" >&2; exit 2 ;;
esac
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

case "$os/$arch" in
  linux/amd64) ra_target=x86_64-unknown-linux-gnu ra_sha=99748126069cc1360e2729e45ae7b563a2b885def41c0d600de8e5977a7adf13 ;;
  linux/arm64) ra_target=aarch64-unknown-linux-gnu ra_sha=cf7e9c2cd34540da92473d47f0866c9515425da01116e7aaca988c9b19408285 ;;
  darwin/amd64) ra_target=x86_64-apple-darwin ra_sha=4673e51749f937567b77813ef12621b6e11e6ba9c1b591c58f8a98fbbc9f5bac ;;
  darwin/arm64) ra_target=aarch64-apple-darwin ra_sha=9d996784c9bc811642edd9d993c8c85e12c7111463a8e426d5e74c27da1bc0a5 ;;
esac
ragz="rust-analyzer-${ra_target}.gz"
curl -fsSL -o "$tmp/$ragz" \
  "https://github.com/rust-lang/rust-analyzer/releases/download/${RUST_ANALYZER_VERSION}/${ragz}"
echo "${ra_sha}  $tmp/$ragz" | shasum -a 256 -c -
gunzip -c "$tmp/$ragz" >"$BIN/rust-analyzer"
chmod +x "$BIN/rust-analyzer"

# rust-analyzer reads the standard library from the rust-src component, and
# crit runs cargo offline, so the library's own dependencies are fetched here
# (what an editor's rust-analyzer would have downloaded on first use).
rustup component add rust-src
rust_library="$(rustc --print sysroot)/lib/rustlib/src/rust/library"
RUSTC_BOOTSTRAP=1 cargo fetch --locked --manifest-path "$rust_library/Cargo.toml"

if [ -n "${GITHUB_PATH:-}" ]; then
  echo "$BIN" >>"$GITHUB_PATH"
fi
