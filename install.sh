#!/usr/bin/env sh
# Cross-platform installer for my-memory-engine (macOS, Linux, WSL2).
# Installs `mem` and `mem-install` from GitHub Releases (or --from-dir) and
# verifies SHA256 against checksums.txt.
set -eu

REPO="atomsbaza/my-memory-engine"
VERSION="${MEM_VERSION:-}"
INSTALL_DIR="${MEM_INSTALL_DIR:-$HOME/.local/bin}"
FROM_DIR="${MEM_FROM_DIR:-}"
WITH_INIT=0
INSTALL_HARNESSES=0
UNINSTALL=0

usage() {
	cat <<'EOF'
Usage: install.sh [options]

Options:
  --version <vX.Y.Z>    Install a specific release tag (default: latest)
  --dir <path>          Install directory (default: $HOME/.local/bin)
  --from-dir <path>     Install from a local dist/ directory (offline/testing)
  --with-init           Run `mem init` if $HOME/my-memory does not exist
  --install-harnesses   Run `mem-install` after installing binaries
  --uninstall           Remove `mem` and `mem-install` from --dir
  -h, --help            Show this help
EOF
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--version)
			[ "$#" -ge 2 ] || { echo "install.sh: --version requires an argument" >&2; exit 2; }
			VERSION="$2"
			shift 2
			;;
		--dir)
			[ "$#" -ge 2 ] || { echo "install.sh: --dir requires an argument" >&2; exit 2; }
			INSTALL_DIR="$2"
			shift 2
			;;
		--from-dir)
			[ "$#" -ge 2 ] || { echo "install.sh: --from-dir requires an argument" >&2; exit 2; }
			FROM_DIR="$2"
			shift 2
			;;
		--with-init)
			WITH_INIT=1
			shift
			;;
		--install-harnesses)
			INSTALL_HARNESSES=1
			shift
			;;
		--uninstall)
			UNINSTALL=1
			shift
			;;
		-h|--help)
			usage
			exit 0
			;;
		*)
			echo "install.sh: unknown option: $1" >&2
			usage >&2
			exit 2
			;;
	esac
done

if [ "$UNINSTALL" -eq 1 ]; then
	rm -f "$INSTALL_DIR/mem" "$INSTALL_DIR/mem-install"
	echo "Removed mem and mem-install from $INSTALL_DIR"
	exit 0
fi

UNAME_S="$(uname -s)"
case "$UNAME_S" in
	Darwin) OS="darwin" ;;
	Linux)  OS="linux" ;;
	*)
		echo "install.sh: unsupported OS: $UNAME_S (use install.ps1 on Windows)" >&2
		exit 1
		;;
esac

UNAME_M="$(uname -m)"
case "$UNAME_M" in
	x86_64|amd64)  ARCH="amd64" ;;
	arm64|aarch64) ARCH="arm64" ;;
	*)
		echo "install.sh: unsupported architecture: $UNAME_M" >&2
		exit 1
		;;
esac

IS_WSL=0
if [ "$OS" = "linux" ] && [ -r /proc/version ]; then
	if grep -qiE 'microsoft|wsl' /proc/version; then
		IS_WSL=1
	fi
fi

need_cmd() {
	command -v "$1" >/dev/null 2>&1 || {
		echo "install.sh: required command not found: $1" >&2
		exit 1
	}
}

need_cmd tar

http_get() {
	url="$1"
	dest="$2"
	token="${GITHUB_TOKEN:-${GH_TOKEN:-}}"
	case "$url" in
		https://api.github.com/*) ;;
		*) token="" ;;
	esac
	if command -v curl >/dev/null 2>&1; then
		if [ -n "$token" ]; then
			curl -fsSL -H "Authorization: Bearer $token" -o "$dest" "$url"
		else
			curl -fsSL -o "$dest" "$url"
		fi
	elif command -v wget >/dev/null 2>&1; then
		if [ -n "$token" ]; then
			wget -q --header="Authorization: Bearer $token" -O "$dest" "$url"
		else
			wget -q -O "$dest" "$url"
		fi
	else
		echo "install.sh: need curl or wget" >&2
		exit 1
	fi
}

sha256_file() {
	file="$1"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$file" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$file" | awk '{print $1}'
	else
		echo "install.sh: need sha256sum or shasum" >&2
		exit 1
	fi
}

TMP_DIR="$(mktemp -d)"
cleanup() { rm -rf "$TMP_DIR"; }
trap cleanup EXIT INT TERM

if [ -z "$VERSION" ]; then
	if [ -n "$FROM_DIR" ]; then
		echo "install.sh: --version is required when using --from-dir" >&2
		exit 2
	fi
	REL_JSON="$TMP_DIR/release.json"
	http_get "https://api.github.com/repos/$REPO/releases/latest" "$REL_JSON"
	VERSION="$(sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$REL_JSON" | head -n 1)"
	if [ -z "$VERSION" ]; then
		echo "install.sh: failed to resolve latest release tag from GitHub" >&2
		exit 1
	fi
fi

VER_NO_V="${VERSION#v}"
VERSION="v${VER_NO_V}"
ARCHIVE="mem_${VER_NO_V}_${OS}_${ARCH}.tar.gz"
ARCHIVE_PATH="$TMP_DIR/$ARCHIVE"
SUMS_PATH="$TMP_DIR/checksums.txt"

if [ -n "$FROM_DIR" ]; then
	[ -f "$FROM_DIR/$ARCHIVE" ] || { echo "install.sh: missing archive $FROM_DIR/$ARCHIVE" >&2; exit 1; }
	[ -f "$FROM_DIR/checksums.txt" ] || { echo "install.sh: missing checksums.txt in $FROM_DIR" >&2; exit 1; }
	cp "$FROM_DIR/$ARCHIVE" "$ARCHIVE_PATH"
	cp "$FROM_DIR/checksums.txt" "$SUMS_PATH"
else
	BASE_URL="https://github.com/$REPO/releases/download/$VERSION"
	echo "Downloading $ARCHIVE ($VERSION)..."
	http_get "$BASE_URL/$ARCHIVE" "$ARCHIVE_PATH"
	http_get "$BASE_URL/checksums.txt" "$SUMS_PATH"
fi

EXPECTED_SUM="$(awk -v f="$ARCHIVE" '$2 == f || $2 == ("./" f) {print $1; exit}' "$SUMS_PATH")"
if [ -z "$EXPECTED_SUM" ]; then
	echo "install.sh: checksum entry for $ARCHIVE not found in checksums.txt" >&2
	exit 1
fi
ACTUAL_SUM="$(sha256_file "$ARCHIVE_PATH")"
if [ "$ACTUAL_SUM" != "$EXPECTED_SUM" ]; then
	echo "install.sh: checksum mismatch for $ARCHIVE (expected $EXPECTED_SUM, got $ACTUAL_SUM)" >&2
	exit 1
fi

EXTRACT_DIR="$TMP_DIR/extract"
mkdir -p "$EXTRACT_DIR"
tar -xzf "$ARCHIVE_PATH" -C "$EXTRACT_DIR"

MEM_BIN="$(find "$EXTRACT_DIR" -type f -name mem | head -n 1)"
INST_BIN="$(find "$EXTRACT_DIR" -type f -name mem-install | head -n 1)"
[ -n "$MEM_BIN" ] || { echo "install.sh: mem binary not found in archive" >&2; exit 1; }
[ -n "$INST_BIN" ] || { echo "install.sh: mem-install binary not found in archive" >&2; exit 1; }

mkdir -p "$INSTALL_DIR"
install_bin() {
	src="$1"
	name="$2"
	tmp_bin="$INSTALL_DIR/.${name}.tmp.$$"
	cp "$src" "$tmp_bin"
	chmod 0755 "$tmp_bin"
	mv -f "$tmp_bin" "$INSTALL_DIR/$name"
}
install_bin "$MEM_BIN" "mem"
install_bin "$INST_BIN" "mem-install"

echo "Installed to $INSTALL_DIR:"
"$INSTALL_DIR/mem" --version

if [ "$WITH_INIT" -eq 1 ] && [ ! -d "$HOME/my-memory" ]; then
	"$INSTALL_DIR/mem" init
fi
if [ "$INSTALL_HARNESSES" -eq 1 ]; then
	"$INSTALL_DIR/mem-install"
fi

if [ "$IS_WSL" -eq 1 ]; then
	echo "WSL2 detected: keep your memory store under \$HOME/my-memory (Linux filesystem), not /mnt/c, for SQLite/flock/git performance."
fi

case ":$PATH:" in
	*":$INSTALL_DIR:"*) ;;
	*)
		echo "Add $INSTALL_DIR to your PATH (e.g. ~/.zshrc or ~/.bashrc):"
		echo "  export PATH=\"$INSTALL_DIR:\$PATH\""
		;;
esac
