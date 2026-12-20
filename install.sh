#!/bin/sh
# install.sh: installs the wavego release binary on Linux (amd64 or arm64).
#
#   curl -fsSL https://raw.githubusercontent.com/Shmeeshmee/wavego/main/install.sh | sh
#
# WAVEGO_VERSION       a release tag such as v1.0.0; default the latest release
# WAVEGO_INSTALL_DIR   the folder wavego goes into; default $HOME/.local/bin
# WAVEGO_INSTALL_BASE  where the release files are downloaded from; default the release's download URL
set -eu

repo=https://github.com/Shmeeshmee/wavego

fail() {
	echo "wavego install: $*" >&2
	exit 1
}

os=$(uname -s)
[ "$os" = Linux ] || fail "unsupported system: $os (release binaries are for Linux; build from source: go install github.com/Shmeeshmee/wavego/cmd/wavego@latest)"
machine=$(uname -m)
case $machine in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) fail "unsupported architecture: $machine (release binaries are for amd64 and arm64)" ;;
esac

version=${WAVEGO_VERSION:-}
if [ -n "$version" ]; then
	default_base=$repo/releases/download/$version
else
	default_base=$repo/releases/latest/download
fi
base=${WAVEGO_INSTALL_BASE:-$default_base}
base=${base%/}
dir=${WAVEGO_INSTALL_DIR:-${HOME:?HOME is not set}/.local/bin}

if command -v curl >/dev/null 2>&1; then
	fetch() { curl -fsSL "$1" -o "$2"; }
elif command -v wget >/dev/null 2>&1; then
	fetch() { wget -qO- "$1" >"$2"; }
else
	fail "neither curl nor wget is installed"
fi

if command -v sha256sum >/dev/null 2>&1; then
	sum() { sha256sum "$1" | cut -d ' ' -f 1; }
elif command -v shasum >/dev/null 2>&1; then
	sum() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
else
	fail "neither sha256sum nor shasum is installed"
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' INT TERM

name=wavego_linux_$arch.tar.gz
echo "downloading $base/$name"
fetch "$base/$name" "$tmp/$name" || fail "download failed: $base/$name"
fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" || fail "download failed: $base/SHA256SUMS"

want=$(awk -v n="$name" '$2 == n || $2 == "*" n { print $1; exit }' "$tmp/SHA256SUMS")
[ -n "$want" ] || fail "SHA256SUMS has no line for $name"
got=$(sum "$tmp/$name")
[ "$got" = "$want" ] || fail "checksum mismatch for $name: got $got, SHA256SUMS says $want; nothing installed"

mkdir "$tmp/x"
tar -xzf "$tmp/$name" -C "$tmp/x" wavego || fail "$name holds no wavego binary"

mkdir -p "$dir"
cp "$tmp/x/wavego" "$dir/.wavego.new.$$"
chmod 0755 "$dir/.wavego.new.$$"
mv -f "$dir/.wavego.new.$$" "$dir/wavego"

echo "installed $("$dir/wavego" version) as $dir/wavego"
case ":${PATH:-}:" in
*":$dir:"*) ;;
*) echo "warning: $dir is not on PATH; add it, for example: export PATH=\"$dir:\$PATH\"" ;;
esac
echo "next: wavego setup"
