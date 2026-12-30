#!/usr/bin/env bash
# Builds the vz provider's guest kernel and images (ADR-0016) on a Mac,
# in a Linux container (Docker), until the release pipeline publishes
# them. Every input is pinned and checked against its publisher's
# checksum before use.
#
#   hack/vz/build-images.sh [OUT]
#
# OUT (default: ~/Library/Application Support/hcc/local/images) gets
# kernel/Image, base/rootfs.ext4 and claude-code/{rootfs.ext4,tools.ext4,
# tools.txt}. Parts whose inputs did not change are kept.
#
# The Wolfi image (ADR-0035) is built only when it is asked for by name:
# HCC_UPDATE_IMAGE=claude-code-wolfi. It is a gigabyte most people never need.
#
# HCC_TOOLS lists the Alpine packages the claude-code image offers as
# tools (ADR-0010); set it to "" for none.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
OUT=${1:-"$HOME/Library/Application Support/hcc/local/images"}
CACHE=${HCC_BUILD_CACHE:-"$HOME/Library/Caches/hcc-build"}

GIVEN_INTEGRITY=${CC_INTEGRITY:-}
# shellcheck source=hack/vz/inputs.sh
. "$HERE/inputs.sh"
# HCC_UPDATE_IMAGE=<image> builds that one image's rootfs only (ADR-0032):
# an update never touches the kernel or the base, and the swap keeps only
# the image's own directory, so building the rest would be thrown away.
UPDATE_IMAGE=${HCC_UPDATE_IMAGE:-}
case $UPDATE_IMAGE in
"" | claude-code)
	BASE=alpine
	TOOLS=${HCC_TOOLS-$DEFAULT_TOOLS}
	;;
claude-code-wolfi)
	BASE=wolfi
	TOOLS=${HCC_TOOLS-$DEFAULT_WOLFI_TOOLS}
	# An update hands over the integrity of the package this base takes.
	CC_GLIBC_INTEGRITY=${GIVEN_INTEGRITY:-$CC_GLIBC_INTEGRITY}
	;;
*) echo "no image is called $UPDATE_IMAGE" >&2; exit 1 ;;
esac
# The fetched packages are kept per base: the two publishers use the same
# file names for different files.
APK_CACHE=$CACHE/apk
[ "$BASE" = alpine ] || APK_CACHE=$CACHE/apk-$BASE

[[ $(uname -s) == Darwin && $(uname -m) == arm64 ]] || { echo "this builds arm64 images on an Apple Silicon Mac" >&2; exit 1; }
command -v docker >/dev/null || { echo "needs Docker (a Linux container builds the images)" >&2; exit 1; }
check_tools "$TOOLS"
mkdir -p "$CACHE" "$APK_CACHE" "$OUT"

if [ -z "$UPDATE_IMAGE" ]; then
	fetch "$KERNEL_URL" "sha256:$KERNEL_SHA256" "$CACHE/linux-$KERNEL_VERSION.tar.xz"
fi
if [ "$BASE" = wolfi ]; then
	fetch "$WOLFI_KEY_URL" "sha256:$WOLFI_KEY_SHA256" "$CACHE/wolfi-signing.rsa.pub"
	fetch "$CC_GLIBC_URL" "$CC_GLIBC_INTEGRITY" "$CACHE/claude-code-linux-arm64-$CC_VERSION.tgz"
else
	fetch "$ALPINE_URL" "sha256:$ALPINE_SHA256" "$CACHE/alpine-minirootfs-$ALPINE_VERSION-aarch64.tar.gz"
	fetch "$CC_URL" "$CC_INTEGRITY" "$CACHE/claude-code-linux-arm64-musl-$CC_VERSION.tgz"
fi

echo "== hcc-guest (linux/arm64)"
(cd "$REPO" && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w" -o "$CACHE/hcc-guest-linux-arm64" ./cmd/hcc-guest)

echo "== building in ${BUILDER%@*}"
docker run --rm --platform linux/arm64 \
	--label "hcc.build=$OUT" \
	-v "$REPO/deploy/images:/src/images:ro" \
	-v "$HERE/build-in-container.sh:/src/build.sh:ro" \
	-v "$CACHE:/cache:ro" \
	-v "$APK_CACHE:/apkcache" \
	-v "$OUT:/out" \
	-e KERNEL_VERSION="$KERNEL_VERSION" -e ALPINE_VERSION="$ALPINE_VERSION" -e CC_VERSION="$CC_VERSION" -e TOOLS="$TOOLS" \
	-e HCC_UPDATE_IMAGE="$UPDATE_IMAGE" -e BASE="$BASE" \
	-e HOST_UID="$(id -u)" -e HOST_GID="$(id -g)" \
	"$BUILDER" sh /src/build.sh
echo "== images in $OUT"
