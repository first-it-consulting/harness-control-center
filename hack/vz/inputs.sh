# shellcheck shell=bash disable=SC2034 # the variables are for the scripts that source this
# The vz images' pinned inputs (ADR-0016), shared by build-images.sh (on a
# Mac) and release-images.sh (in the release pipeline). Every input is
# checked against its publisher's checksum before use.

BUILDER="alpine:3.24@sha256:be2656061b536c1883c4034790e21d0a09c5aaaf51968b89368a3c0371ea2c9a"
KERNEL_VERSION=6.18.59
KERNEL_SHA256=53a55ac9863a5547e292b8e381d4e4c2240dd1127d5428a7c44dbc550be23963 # kernel.org sha256sums.asc
ALPINE_VERSION=3.24.3
ALPINE_SHA256=4d3f80afaebd447c5591a63a73bde380a149fe8b2d85488cafabb2ff97551f50
# Claude Code is not ours to redistribute: release images leave it out, and
# hcc fetches it on the user's machine (internal/local keeps its own pin).
# An update may override the pin: the runner validates the version and the
# integrity as strictly as they can be (internal/runner) before it sets
# these, so only those two validated values ever reach the shell.
CC_VERSION=${CC_VERSION:-2.1.353}
CC_INTEGRITY=${CC_INTEGRITY:-"sha512-gH7/b33kKrQCGihAxnkPD2aOs92IFNjfes2FxlLnaDekl/tUDpAw2utVbNWe8v49Pp5fE4jF7GwPmVV103c1Ng=="}
# The tool catalog's Alpine packages (ADR-0010).
DEFAULT_TOOLS="python3 py3-pip nodejs npm make gcc musl-dev curl go"

# The Wolfi base (ADR-0035): glibc, the same package manager, another
# publisher. Wolfi has no root filesystem to download; its tree is made from
# signed packages, and this key - pinned here and in internal/local - is what
# they are checked against. Its packages carry the major version in their name
# ("python-3.13") and provide the plain one ("python3"), so the catalog asks
# for the same tools as on Alpine; glibc's headers come with gcc.
WOLFI_KEY_URL="https://packages.wolfi.dev/os/wolfi-signing.rsa.pub"
WOLFI_KEY_SHA256=f0031424cf46f7db780ce63a45f0fd6aa6f85f601e6bb3b7a91fe3d4d5b7d2cc
DEFAULT_WOLFI_TOOLS="python3 py3-pip nodejs npm make gcc curl go"
# The glibc build is a package of its own with a checksum of its own.
CC_GLIBC_INTEGRITY=${CC_GLIBC_INTEGRITY:-"sha512-iMeS4NTdjNypoqMUR+m/trI72QFVaFtNxKO6WsOHksDU3K+YLNBc759A3dxiz5qfIAxsplElfzlqMQc+GU7qnQ=="}

KERNEL_URL="https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-$KERNEL_VERSION.tar.xz"
ALPINE_URL="https://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VERSION%.*}/releases/aarch64/alpine-minirootfs-$ALPINE_VERSION-aarch64.tar.gz"
CC_URL="https://registry.npmjs.org/@anthropic-ai/claude-code-linux-arm64-musl/-/claude-code-linux-arm64-musl-$CC_VERSION.tgz"
CC_GLIBC_URL="https://registry.npmjs.org/@anthropic-ai/claude-code-linux-arm64/-/claude-code-linux-arm64-$CC_VERSION.tgz"

sha256_of() {
	if command -v sha256sum >/dev/null; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

# fetch URL CHECK DEST: CHECK is "sha256:HEX" or an npm "sha512-BASE64".
fetch() {
	local url=$1 check=$2 dest=$3
	ok() {
		case $check in
		sha256:*) [[ $(sha256_of "$1") == "${check#sha256:}" ]] ;;
		sha512-*) [[ "sha512-$(openssl dgst -sha512 -binary "$1" | base64 | tr -d '\n')" == "$check" ]] ;;
		*) return 1 ;;
		esac
	}
	if [[ -f $dest ]] && ok "$dest"; then return 0; fi
	# A partial download resumes while it is fresh (within seven days) and
	# the server still offers the same bytes; an old or changed one is
	# discarded and the download starts over.
	local part="$dest.part" resume=() etag cur mtime now
	if [[ -f $part ]]; then
		now=$(date +%s)
		# The GNU form first. On BSD, -f is the format flag and %m is the
		# mtime; on GNU, -f means "file system" and an unknown directive still
		# prints the file system's own report to stdout before failing, so the
		# BSD form first would put that report in $mtime and the age check
		# below would then fail on every Linux resume.
		mtime=$(stat -c %Y "$part" 2>/dev/null || stat -f %m "$part" 2>/dev/null || echo 0)
		etag=$(cat "$part.etag" 2>/dev/null || true)
		cur=$(curl -fsSI --proto '=https' --tlsv1.2 "$url" 2>/dev/null | tr -d '\r' | sed -n 's/^[Ee][Tt]ag: *//p' | head -1)
		if (( now - mtime <= 604800 )) && [[ -n $etag && $etag == "$cur" ]]; then
			resume=(-C -)
		else
			rm -f "$part" "$part.etag"
		fi
	fi
	echo "== fetching $url"
	dl=0
	# The runner's bash is the Mac's own 3.2, which calls an empty array
	# unbound under "set -u"; the + form gives curl nothing instead.
	if ! curl -fsSL ${resume[@]+"${resume[@]}"} --proto '=https' --tlsv1.2 -D "$part.headers" -o "$part" "$url"; then
		dl=1
	fi
	# The ETag behind these bytes, kept whether the download finished or died
	# mid-way: without it a truncated download could never be resumed.
	if [[ -s $part.headers ]]; then
		tr -d '\r' <"$part.headers" 2>/dev/null | sed -n 's/^[Ee][Tt]ag: *//p' | head -1 >"$part.etag" || true
	fi
	rm -f "$part.headers"
	if (( dl )); then
		# The download died mid-way: the partial stays so the next fetch
		# resumes it. Only a complete download is checked and renamed.
		return 1
	fi
	ok "$part" || { echo "CHECKSUM MISMATCH for $url" >&2; rm -f "$part" "$part.etag"; exit 1; }
	mv "$part" "$dest"
	rm -f "$part.etag"
}

check_tools() {
	local p
	for p in $1; do
		[[ $p =~ ^[a-z0-9][a-z0-9._+-]{0,127}$ ]] || { echo "invalid tool package name: $p" >&2; exit 1; }
	done
}
