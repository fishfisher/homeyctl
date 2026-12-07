#!/bin/sh
# Install or upgrade homeyctl from GitHub Releases.
#
#   curl -fsSL https://raw.githubusercontent.com/fishfisher/homeyctl/main/install.sh | sh
#
# Options (environment variables):
#   HOMEYCTL_VERSION        Tag to install, e.g. v1.4.0. Defaults to the latest release.
#   HOMEYCTL_BIN_DIR        Install directory. Defaults to $HOME/.local/bin.
#   HOMEYCTL_SKIP_CHECKSUM  Set to 1 to install without checksum verification.
#                           Only for a release that genuinely lacks checksums.txt.
#
# The release assets are public, so no token or authentication is needed.
# Every download is verified against the release's checksums.txt, and the
# install stops if verification is impossible.
#
# Once installed, homeyctl v1.5.0 and later upgrade themselves with
# `homeyctl upgrade`.

set -eu

REPO="fishfisher/homeyctl"
BIN_NAME="homeyctl"

die() {
	echo "install.sh: $*" >&2
	exit 1
}

need() {
	command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

need uname
need mkdir
need install

if command -v curl >/dev/null 2>&1; then
	fetch() { curl -fsSL "$1" -o "$2"; }
	fetch_stdout() { curl -fsSL "$1"; }
elif command -v wget >/dev/null 2>&1; then
	fetch() { wget -qO "$2" "$1"; }
	fetch_stdout() { wget -qO- "$1"; }
else
	die "need curl or wget"
fi

case $(uname -s) in
Darwin) os="darwin" ;;
Linux) os="linux" ;;
*) die "homeyctl supports macOS and Linux (detected $(uname -s))" ;;
esac

case $(uname -m) in
arm64 | aarch64) arch="arm64" ;;
x86_64 | amd64) arch="amd64" ;;
*) die "unsupported architecture: $(uname -m); use a 64-bit amd64 or arm64 OS" ;;
esac

asset="${BIN_NAME}-${os}-${arch}"

version="${HOMEYCTL_VERSION:-}"
if [ -z "$version" ]; then
	# The GitHub API returns the latest published release for a public repo
	# without authentication.
	version=$(fetch_stdout "https://api.github.com/repos/${REPO}/releases/latest" |
		sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -1)
	[ -n "$version" ] || die "could not resolve the latest release tag; set HOMEYCTL_VERSION"
fi

# Default to a user-owned directory. /opt/homebrew/bin belongs to Homebrew, and
# dropping an unmanaged binary there makes `brew doctor` complain and risks being
# clobbered by Homebrew itself.
bin_dir="${HOMEYCTL_BIN_DIR:-$HOME/.local/bin}"
[ -d "$bin_dir" ] || mkdir -p "$bin_dir"
[ -w "$bin_dir" ] || die "$bin_dir is not writable; set HOMEYCTL_BIN_DIR to a directory you own"

base="https://github.com/${REPO}/releases/download/${version}"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

echo "Downloading ${BIN_NAME} ${version} (${os}/${arch})..."
fetch "${base}/${asset}" "${tmp}/${asset}" || die "download failed: ${base}/${asset}"

# Verify against the release checksums rather than trusting the transfer alone.
# This runs as `curl | sh`, so an unverifiable binary is refused, not installed
# with a warning nobody reads. HOMEYCTL_SKIP_CHECKSUM=1 is the deliberate way out.
skip_hint="set HOMEYCTL_SKIP_CHECKSUM=1 to install anyway"
if [ "${HOMEYCTL_SKIP_CHECKSUM:-}" = "1" ]; then
	echo "install.sh: warning: HOMEYCTL_SKIP_CHECKSUM=1; installing WITHOUT checksum verification" >&2
else
	fetch "${base}/checksums.txt" "${tmp}/checksums.txt" 2>/dev/null ||
		die "could not fetch checksums.txt for ${version}; refusing to install unverified (${skip_hint})"
	expected=$(grep " ${asset}\$" "${tmp}/checksums.txt" | awk '{print $1}' | head -1)
	[ -n "$expected" ] ||
		die "${asset} is not listed in checksums.txt; refusing to install unverified (${skip_hint})"
	if command -v shasum >/dev/null 2>&1; then
		actual=$(shasum -a 256 "${tmp}/${asset}" | awk '{print $1}')
	elif command -v sha256sum >/dev/null 2>&1; then
		actual=$(sha256sum "${tmp}/${asset}" | awk '{print $1}')
	else
		die "neither shasum nor sha256sum is available to verify the download (${skip_hint})"
	fi
	[ "$actual" = "$expected" ] ||
		die "checksum mismatch for ${asset}: expected ${expected}, got ${actual}"
	echo "Checksum verified."
fi

install -m 0755 "${tmp}/${asset}" "${bin_dir}/${BIN_NAME}"

# The binaries are ad-hoc signed by the Go toolchain, not notarized. Clearing the
# quarantine attribute avoids Gatekeeper blocking a binary fetched by a browser.
if [ "$os" = "darwin" ] && command -v xattr >/dev/null 2>&1; then
	xattr -d com.apple.quarantine "${bin_dir}/${BIN_NAME}" 2>/dev/null || true
fi

echo "Installed ${BIN_NAME} ${version} to ${bin_dir}/${BIN_NAME}"

case ":${PATH}:" in
*":${bin_dir}:"*) ;;
*) echo "Note: ${bin_dir} is not on your PATH. Add it to your shell profile." >&2 ;;
esac

# A copy left behind by an older install can shadow the one just written.
if command -v which >/dev/null 2>&1; then
	which -a "$BIN_NAME" 2>/dev/null | grep -v "^${bin_dir}/${BIN_NAME}$" | while read -r other; do
		[ -n "$other" ] && echo "Note: another ${BIN_NAME} exists at ${other}; remove it to avoid confusion." >&2
	done
fi

"${bin_dir}/${BIN_NAME}" --version || true

echo
echo "Next steps:"
echo "  homeyctl install-skill --force   # Install or refresh the bundled AI skill"
echo "  homeyctl completion zsh --help   # Shell completion setup (also bash, fish)"
