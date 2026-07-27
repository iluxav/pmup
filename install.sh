#!/bin/sh
# pmup installer — POSIX sh, verified download.
#   curl -fsSL https://raw.githubusercontent.com/iluxav/pmup/main/install.sh | sh
# Honours PMUP_VERSION (e.g. PMUP_VERSION=v1.2.3) to pin a release.
set -eu

REPO="iluxav/pmup"

main() {
    os=$(uname -s | tr '[:upper:]' '[:lower:]')
    arch=$(uname -m)
    case "$os" in
        linux|darwin) ;;
        *) die "unsupported OS: $os (pmup is Unix-only: linux and darwin)" ;;
    esac
    case "$arch" in
        x86_64|amd64) arch=amd64 ;;
        aarch64|arm64) arch=arm64 ;;
        *) die "unsupported architecture: $arch (need amd64 or arm64)" ;;
    esac

    version="${PMUP_VERSION:-}"
    if [ -z "$version" ]; then
        version=$(latest_version) || true
        [ -n "$version" ] || die "cannot resolve the latest release from the GitHub API; set PMUP_VERSION=vX.Y.Z and retry"
    fi

    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT INT TERM

    base="https://github.com/$REPO/releases/download/$version"
    archive="pmup_${os}_${arch}.tar.gz"

    echo "downloading pmup $version ($os/$arch)..."
    fetch "$base/$archive" "$tmp/$archive"
    fetch "$base/checksums.txt" "$tmp/checksums.txt"

    # A piped-to-shell installer that skips verification is not acceptable.
    (
        cd "$tmp"
        want=$(grep " $archive\$" checksums.txt | awk '{print $1}')
        [ -n "$want" ] || die "checksums.txt has no entry for $archive"
        got=$(sha256 "$archive")
        [ "$want" = "$got" ] || die "checksum mismatch for $archive: want $want, got $got"
    )

    tar -xzf "$tmp/$archive" -C "$tmp" pmup

    if [ -w /usr/local/bin ]; then
        dest=/usr/local/bin
    else
        dest="$HOME/.local/bin"
        mkdir -p "$dest"
    fi
    install -m 0755 "$tmp/pmup" "$dest/pmup"

    # Short alias: pm. Never clobber an unrelated pm on PATH.
    existing=$(command -v pm 2>/dev/null || true)
    if [ -z "$existing" ] || [ "$existing" = "$dest/pm" ]; then
        ln -sf "$dest/pmup" "$dest/pm"
        echo "installed pm alias -> $dest/pmup"
    else
        echo "note: skipping pm alias — $existing already exists"
    fi

    echo "installed $("$dest/pmup" version) to $dest/pmup"
    case ":$PATH:" in
        *":$dest:"*) ;;
        *) echo "warning: $dest is not on your PATH — add it to your shell profile" ;;
    esac
    echo "next: pmup add myapp --port 3000 -- <your command>"
}

latest_version() {
    fetch_stdout "https://api.github.com/repos/$REPO/releases/latest" |
        grep '"tag_name"' | head -1 | sed 's/.*"tag_name": *"\([^"]*\)".*/\1/'
}

fetch() {
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL -o "$2" "$1"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO "$2" "$1"
    else
        die "need curl or wget"
    fi
}

fetch_stdout() {
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$1"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO- "$1"
    else
        die "need curl or wget"
    fi
}

sha256() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    else
        die "need sha256sum or shasum to verify the download"
    fi
}

die() {
    echo "error: $*" >&2
    exit 1
}

main "$@"
