#!/usr/bin/env bash
# install-lsp-servers.sh — install the language servers crit integrates with,
# at pinned versions, for the real-server tests and benchmarks.
#
# Versions are pinned so a server release can't change CI results on its
# own; bump them deliberately. typescript stays on 6.x: 7 is the native
# port and ships no tsserver, which typescript-language-server needs.
#
# Requires go, npm, python3 (jdt.ls's launcher), a JDK 21+ on PATH for
# jdt.ls, and rustup with a Rust 1.94+ toolchain for rust-analyzer. terraform-ls must be a release build (it embeds the provider
# schemas the tests rely on), so it comes from releases.hashicorp.com rather
# than `go install`.
#
# Usage: bash scripts/install-lsp-servers.sh [bin-dir]   (default ~/.local/lsp/bin)
# Outside CI, put both bin-dir and bin-dir/npm/bin on PATH and export
# NPM_CONFIG_PREFIX=bin-dir/npm; the script prints the lines to use.
set -euo pipefail

GOPLS_VERSION=v0.23.0
TSLS_VERSION=6.0.2
TYPESCRIPT_VERSION=6.0.3
PYRIGHT_VERSION=1.1.414
TERRAFORM_LS_VERSION=0.39.0
INTELEPHENSE_VERSION=1.18.5
DART_VERSION=3.13.5
JDTLS_VERSION=1.61.0
JDTLS_TIMESTAMP=202609031315
JDTLS_SHA256=338e7e73d61836651ba2453919a0d34fa763eb4e7c03342092309bffb8934c64
RUST_ANALYZER_VERSION=2026-11-23

BIN="${1:-$HOME/.local/lsp/bin}"
mkdir -p "$BIN"

GOBIN="$BIN" go install "golang.org/x/tools/gopls@${GOPLS_VERSION}"

# npm's global prefix is often root-owned; keep its packages under BIN too.
# The prefix is exported, not passed as --prefix, so `npm root -g` (crit's
# peek root for global TypeScript libs) points at the same place.
export NPM_CONFIG_PREFIX="$BIN/npm"
npm install -g --no-audit --no-fund \
  "typescript-language-server@${TSLS_VERSION}" \
  "typescript@${TYPESCRIPT_VERSION}" \
  "pyright@${PYRIGHT_VERSION}" \
  "intelephense@${INTELEPHENSE_VERSION}"

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "unsupported architecture: $(uname -m)" >&2; exit 2 ;;
esac
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
zip="terraform-ls_${TERRAFORM_LS_VERSION}_${os}_${arch}.zip"
base="https://releases.hashicorp.com/terraform-ls/${TERRAFORM_LS_VERSION}"
curl -fsSL -o "$tmp/$zip" "$base/$zip"
curl -fsSL -o "$tmp/SHA256SUMS" "$base/terraform-ls_${TERRAFORM_LS_VERSION}_SHA256SUMS"
(cd "$tmp" && grep " ${zip}\$" SHA256SUMS | shasum -a 256 -c -)
unzip -o -q "$tmp/$zip" terraform-ls -d "$BIN"

case "$os" in darwin) dart_os=macos ;; *) dart_os=$os ;; esac
case "$arch" in amd64) dart_arch=x64 ;; *) dart_arch=$arch ;; esac
dartzip="dartsdk-${dart_os}-${dart_arch}-release.zip"
dartbase="https://storage.googleapis.com/dart-archive/channels/stable/release/${DART_VERSION}/sdk"
curl -fsSL -o "$tmp/$dartzip" "$dartbase/$dartzip"
curl -fsSL -o "$tmp/$dartzip.sha256sum" "$dartbase/$dartzip.sha256sum"
(cd "$tmp" && shasum -a 256 -c "$dartzip.sha256sum")
rm -rf "$BIN/dart-sdk"
unzip -o -q "$tmp/$dartzip" -d "$BIN"
ln -sf "$BIN/dart-sdk/bin/dart" "$BIN/dart"

# The jdt.ls tarball unpacks flat, so it gets a dir of its own; bin/jdtls is
# the Python launcher crit runs, and it finds the install from its own real
# path.
jdtls_tgz="jdt-language-server-${JDTLS_VERSION}-${JDTLS_TIMESTAMP}.tar.gz"
curl -fsSL -o "$tmp/$jdtls_tgz" \
  "https://www.eclipse.org/downloads/download.php?file=/jdtls/milestones/${JDTLS_VERSION}/${jdtls_tgz}&r=1"
echo "${JDTLS_SHA256}  $tmp/$jdtls_tgz" | shasum -a 256 -c -
rm -rf "$BIN/jdt-language-server"
mkdir -p "$BIN/jdt-language-server"
tar -xzf "$tmp/$jdtls_tgz" -C "$BIN/jdt-language-server"
ln -sf "$BIN/jdt-language-server/bin/jdtls" "$BIN/jdtls"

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
  echo "$NPM_CONFIG_PREFIX/bin" >>"$GITHUB_PATH"
  echo "NPM_CONFIG_PREFIX=$NPM_CONFIG_PREFIX" >>"$GITHUB_ENV"
fi

export PATH="$BIN:$NPM_CONFIG_PREFIX/bin:$PATH"
gopls version
typescript-language-server --version
command -v pyright-langserver
terraform-ls version
command -v intelephense
dart --version
command -v jdtls
java -version
rust-analyzer --version
rustc --version

if [ -z "${GITHUB_PATH:-}" ]; then
  echo
  echo "export PATH=\"$BIN:$NPM_CONFIG_PREFIX/bin:\$PATH\""
  echo "export NPM_CONFIG_PREFIX=\"$NPM_CONFIG_PREFIX\""
fi
