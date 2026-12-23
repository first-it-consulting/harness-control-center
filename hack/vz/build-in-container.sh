#!/bin/sh
# Runs inside the arm64 Alpine container started by build-images.sh, as
# root. Inputs (checked by the caller) are in /cache, sources in /src,
# results go to /out. No mounts and no privileges are needed: packages go
# into the image trees with "apk --root".
#
# With CC_VERSION empty, the claude-code image is built without Claude
# Code itself (release images: hcc adds it on the user's machine).
set -eu

apk add --no-cache -q bash e2fsprogs xz tar >/dev/null

stamp() { cat "$@" | sha256sum | cut -d' ' -f1; }
uptodate() { [ -f "/out/$1/.inputs" ] && [ "$(cat "/out/$1/.inputs")" = "$2" ]; }
finish() { echo "$2" >"/out/$1/.inputs"; chown -R "$HOST_UID:$HOST_GID" "/out/$1"; }

BASE=${BASE:-alpine}
MINIROOT=/cache/alpine-minirootfs-$ALPINE_VERSION-aarch64.tar.gz

# An update build (HCC_UPDATE_IMAGE set) skips the kernel and the base: the
# swap keeps only the image's own directory, and compiling a kernel is the
# memory hog that an 8 GB Docker VM kills while a job runs (ADR-0032).
if [ -z "${HCC_UPDATE_IMAGE:-}" ]; then
echo "== kernel $KERNEL_VERSION"
k_inputs=$(echo "$KERNEL_VERSION" | stamp - /src/images/kernel/vz-arm64.config)
if uptodate kernel "$k_inputs"; then
	echo "   up to date"
else
	apk add --no-cache -q build-base bc bison flex elfutils-dev openssl-dev perl linux-headers findutils diffutils >/dev/null
	cd /tmp
	tar -xJf "/cache/linux-$KERNEL_VERSION.tar.xz"
	cd "linux-$KERNEL_VERSION"
	make -s ARCH=arm64 defconfig
	scripts/kconfig/merge_config.sh -m -O . .config /src/images/kernel/vz-arm64.config >/dev/null
	make -s ARCH=arm64 olddefconfig
	# Every option of the fragment must have taken.
	bad=0
	while IFS= read -r line; do
		case "$line" in
		CONFIG_*=*) grep -qxF "$line" .config || { echo "kernel option did not take: $line"; bad=1; } ;;
		"# CONFIG_"*" is not set") opt=${line#\# }; opt=${opt%% *}; grep -q "^$opt=" .config && { echo "kernel option still set: $opt"; bad=1; } ;;
		esac
	done </src/images/kernel/vz-arm64.config
	[ "$bad" -eq 0 ] || exit 1
	make -s ARCH=arm64 -j"$(nproc)" Image
	mkdir -p /out/kernel
	cp arch/arm64/boot/Image /out/kernel/Image
	cp .config /out/kernel/config
	finish kernel "$k_inputs"
	cd / && rm -rf "/tmp/linux-$KERNEL_VERSION"
fi
fi

# tree DIR: a fresh tree of the base with the shared init library.
tree() {
	rm -rf "$1" && mkdir -p "$1"
	if [ "$BASE" = wolfi ]; then
		# Wolfi publishes no root filesystem: the tree is made of its signed
		# packages, checked against the one key the caller verified. The last
		# line is what the guest library calls and Wolfi's busybox leaves out.
		mkdir -p "$1/etc/apk/keys"
		cp /cache/wolfi-signing.rsa.pub "$1/etc/apk/keys/"
		echo https://packages.wolfi.dev/os >"$1/etc/apk/repositories"
		apk --root "$1" --keys-dir "$1/etc/apk/keys" --repositories-file "$1/etc/apk/repositories" --arch aarch64 \
			add --initdb --no-cache -q wolfi-baselayout busybox apk-tools glibc \
			iproute2 netcat-openbsd wget mount umount >/dev/null
	else
		tar -xzf "$MINIROOT" -C "$1"
	fi
	install -D -m 0644 /src/images/common.sh "$1/usr/lib/hcc/common.sh"
	install -D -m 0755 /cache/hcc-guest-linux-arm64 "$1/usr/local/bin/hcc-guest"
}

# ext4 TREE OUT SIZE LABEL
ext4() { mkfs.ext4 -q -F -d "$1" -E root_owner=0:0 -L "$4" "$2" "$3"; }

if [ -z "${HCC_UPDATE_IMAGE:-}" ]; then
echo "== image 'base'"
b_inputs=$(stamp /src/images/common.sh /src/images/base/init "$MINIROOT" /cache/hcc-guest-linux-arm64)
if uptodate base "$b_inputs"; then
	echo "   up to date"
else
	tree /tmp/base
	install -m 0755 /src/images/base/init /tmp/base/init
	mkdir -p /out/base
	ext4 /tmp/base /out/base/rootfs.ext4 64M hcc-base
	finish base "$b_inputs"
fi
fi

# The image is named after the agent program, with the base appended where that
# is not the default (internal/spec, ImageFor).
IMG=claude-code
CC_PACKAGE=claude-code-linux-arm64-musl
CA_PACKAGE=ca-certificates
if [ "$BASE" = wolfi ]; then
	IMG=claude-code-wolfi
	CC_PACKAGE=claude-code-linux-arm64
	CA_PACKAGE=ca-certificates-bundle
	MINIROOT=/cache/wolfi-signing.rsa.pub
fi
if [ -z "${HCC_UPDATE_IMAGE:-}" ] || [ "${HCC_UPDATE_IMAGE:-}" = "$IMG" ]; then
echo "== image '$IMG' (Claude Code ${CC_VERSION:-left out})"
CC_TGZ=/dev/null
[ -z "$CC_VERSION" ] || CC_TGZ=/cache/$CC_PACKAGE-$CC_VERSION.tgz
c_inputs=$(echo "$CC_VERSION tools: $TOOLS" | stamp - /src/images/common.sh /src/images/claude-code/init /src/images/claude-code/hcc-subagent "$MINIROOT" "$CC_TGZ" /cache/hcc-guest-linux-arm64 /src/build.sh)
# Wolfi has no releases: what its index offers now is an input of its own, or a
# rebuild for its fixes would find nothing changed.
[ "$BASE" != wolfi ] || c_inputs=$c_inputs-$(wget -q -O - https://packages.wolfi.dev/os/aarch64/APKINDEX.tar.gz | sha256sum | cut -c1-16)
if uptodate $IMG "$c_inputs"; then
	echo "   up to date"
else
	t=/tmp/cc
	tree $t
	install -m 0755 /src/images/claude-code/init $t/init
	install -m 0755 /src/images/claude-code/hcc-subagent $t/usr/local/bin/hcc-subagent
	if [ -n "$CC_VERSION" ]; then
		tar -xzf "$CC_TGZ" -C /tmp package/claude
		install -m 0755 /tmp/package/claude $t/usr/local/bin/claude
	fi
	# Signed packages, verified against the tree's own keys.
	apk_root() { apk --root $t --keys-dir $t/etc/apk/keys --repositories-file $t/etc/apk/repositories --arch aarch64 "$@"; }
	apk_root add --no-cache -q bash git jq ripgrep libgcc libstdc++ $CA_PACKAGE >/dev/null
	chroot $t /usr/sbin/adduser -D -u 1000 -s /bin/bash -h /home/agent agent
	[ -z "$CC_VERSION" ] || chroot $t /usr/local/bin/claude --version

	mkdir -p /out/$IMG
	rm -f /out/$IMG/tools.ext4 /out/$IMG/tools.txt
	# The harness manifest (catalogue phase 1): which harness and version
	# this image carries, read by the runner at start. finish chowns it.
	if [ -n "$CC_VERSION" ]; then
		printf '[{"name":"claude-code","version":"%s"}]\n' "$CC_VERSION" >/out/$IMG/harnesses.json
		chmod 0644 /out/$IMG/harnesses.json
	else
		rm -f /out/$IMG/harnesses.json
	fi
	if [ -n "$TOOLS" ]; then
		# The tool catalog (ADR-0010), as install-runner.sh builds it: each
		# package's signed file and those of the dependencies the image
		# lacks, then an offline test install from the files alone.
		#
		# The fetched files live in a host cache (/apkcache, one directory
		# per package) so a rebuild does not download them again. The cache
		# is a download shortcut, never a trust one: every file is still
		# verified by the offline install below against the image's own
		# keys. A package whose files are no longer current (the APKINDEX
		# moved) is fetched fresh, and a cached file that fails that check
		# drops its cache entry and stops the build.
		cat=/tmp/catalog
		mkdir -p $cat/files /apkcache
		# Where the files lie on the drive, and how they are proved there. An
		# Alpine package carries its own signature. A Wolfi package has none:
		# its publisher signs the index, which holds every package's checksum.
		# So the drive is a repository there - the signed index beside the
		# files - and apk checks both, here and again in the sandbox.
		filesdir=$cat/files
		if [ "$BASE" = wolfi ]; then
			filesdir=$cat/files/aarch64
			mkdir -p $filesdir
			wget -q -O $filesdir/APKINDEX.tar.gz https://packages.wolfi.dev/os/aarch64/APKINDEX.tar.gz
			echo "$cat/files" >/tmp/local-repo
		fi
		installed=$(apk_root info -v 2>/dev/null)
		# Download the index once, persisted, so the stamp below is what the
		# repositories offer now and the fetches reuse it instead of each
		# re-downloading it. A failed update leaves the stamp empty, which
		# simply misses the cache and fetches fresh.
		apk_root update -q >/dev/null 2>&1 || true
		# The index stamp: what the repositories offered at this build. A
		# cached tree is reused only while it still matches.
		echo "# name version file... (built by build-images.sh)" >$cat/tools.txt
		# The pool holds fetched files by name and a per-package set file names
		# what the last build used, so the next build seeds that whole set and
		# apk fetch adds only what is missing or new.
		pool=/apkcache/pool
		mkdir -p $pool
		cached=0
		total=0
		for p in $TOOLS; do
			total=$((total+1))
			# Fetch into the mounted cache, not the container's /tmp: a slow
			# download's bytes then grow a directory the host can see, which is
			# how the runner's stall detector tells a slow line from a stuck one
			# (it watches $CACHE/apk, never the container's filesystem). The
			# leading dot keeps it out of the prune glob below.
			d=/apkcache/.fetch-$p
			rm -rf $d && mkdir $d
			was=0
			for f in $(cat /apkcache/set-$p 2>/dev/null); do
				if [ -f "$pool/$f" ]; then cp -f "$pool/$f" "$d/$f"; was=1; fi
			done
			cached=$((cached+was))
			echo "== fetching $p"
			apk_root fetch --recursive --quiet -o $d "$p"
			# One file per package name, the newest by apk's own compare, read
			# from each file's .PKGINFO, so the own check below sees exactly
			# one file even when a seeded version sits beside a new one.
			for n in $(for f in $(cd $d && ls); do tar -xzOf "$d/$f" .PKGINFO 2>/dev/null | sed -n 's/^pkgname = //p'; done | sort -u); do
				keep=""
				for f in $(cd $d && ls); do
					[ "$(tar -xzOf "$d/$f" .PKGINFO 2>/dev/null | sed -n 's/^pkgname = //p')" = "$n" ] || continue
					if [ -z "$keep" ]; then keep=$f; continue; fi
					kv=$(tar -xzOf "$d/$keep" .PKGINFO 2>/dev/null | sed -n 's/^pkgver = //p')
					vv=$(tar -xzOf "$d/$f" .PKGINFO 2>/dev/null | sed -n 's/^pkgver = //p')
					[ "$(apk version -t "$kv" "$vv")" = ">" ] && keep=$f
				done
				for f in $(cd $d && ls); do
					[ "$(tar -xzOf "$d/$f" .PKGINFO 2>/dev/null | sed -n 's/^pkgname = //p')" = "$n" ] || continue
					[ "$f" = "$keep" ] || rm -f "$d/$f"
				done
			done
			own=$(cd $d && ls | grep -E "^$(echo "$p" | sed 's/+/\\+/g')-[0-9][^-]*-r[0-9]+\.apk\$" || true)
			# Wolfi names the package after its version and lets it provide the
			# plain name: the file that says so is the tool's own.
			[ -n "$own" ] || own=$(for f in $(cd $d && ls); do
				tar -xzOf "$d/$f" .PKGINFO 2>/dev/null | grep -qE "^provides = $(echo "$p" | sed 's/+/\\+/g')(=|\$)" && echo "$f"
			done || true)
			[ "$(echo "$own" | wc -w)" -eq 1 ] || { echo "tool $p: cannot tell its package file"; exit 1; }
			version=$(tar -xzOf "$d/$own" .PKGINFO 2>/dev/null | sed -n 's/^pkgver = //p')
			files=""
			for f in $(cd $d && ls); do
				echo "$installed" | grep -qxF "${f%.apk}" || files="$files $f"
			done
			echo "$p $version$files" >>$cat/tools.txt
			cp -f $d/*.apk $filesdir/
			# The set this build used, for the next build to seed.
			(cd $d && ls) >/apkcache/set-$p
			rm -rf $d
		done
		echo "== cache: $cached of $total packages already downloaded"
		ok=1
		while read -r p version files; do
			case "$p" in "" | "#"*) continue ;; esac
			rm -rf /tmp/scratch && cp -a $t /tmp/scratch
			args=""
			repo=/dev/null
			if [ "$BASE" = wolfi ]; then
				args=$p
				repo=/tmp/local-repo
			else
				for f in $files; do args="$args $filesdir/$f"; done
			fi
			# Every package is verified deeply, fresh or cached: a real
			# install (no scripts) reads each file's signature, which
			# --simulate does not. This closes the gap at build time, on top
			# of the guest's own apk check.
			# shellcheck disable=SC2086 # file names contain no spaces
			if ! log=$(apk --root /tmp/scratch --keys-dir /tmp/scratch/etc/apk/keys --arch aarch64 add --no-network --no-cache --no-scripts --repositories-file $repo $args 2>&1) || echo "$log" | grep -q ERROR; then
				echo "tool $p does not install offline:"
				echo "$log"
				ok=0
			else
				# The check passed: the set goes to the pool now, so a later
				# failure does not lose what this build already proved.
				for f in $(cat /apkcache/set-$p 2>/dev/null); do
					[ -f "$filesdir/$f" ] && cp -f "$filesdir/$f" "$pool/$f"
				done
			fi
		done <$cat/tools.txt
		rm -rf /tmp/scratch
		[ $ok -eq 1 ] || exit 1
		# Prune the pool to the sets this green build used: a file no set
		# names leaves no trace behind.
		used=$(cat /apkcache/set-* 2>/dev/null | sort -u)
		for f in $pool/*.apk; do
			[ -f "$f" ] || continue
			echo "$used" | grep -qxF "$(basename "$f")" || rm -f "$f"
		done
		mib=$(($(du -sm $cat/files | cut -f1) * 5 / 4 + 32))
		ext4 $cat/files /out/$IMG/tools.ext4 "${mib}M" hcc-tools
		cp $cat/tools.txt /out/$IMG/tools.txt
		echo "   tool catalog: $(grep -vc '^#' $cat/tools.txt) packages, $mib MiB"
	fi
	ext4 $t /out/$IMG/rootfs.ext4 1G hcc-claude
	finish $IMG "$c_inputs"
fi
fi
