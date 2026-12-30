# Shared by the image inits (/usr/lib/hcc/common.sh in every image).

# The kernel starts init with a minimal PATH.
export PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin

hcc_arg() { for kv in $(cat /proc/cmdline); do case "$kv" in "$1="*) echo "${kv#*=}" ;; esac; done; }

# The root filesystem is read-only; /tmp is memory, gone with the VM.
hcc_mounts() {
	mount -t proc proc /proc
	mount -t sysfs sys /sys
	mount -t devtmpfs dev /dev 2>/dev/null || true
	# What a full system's device manager would add.
	ln -sf /proc/self/fd /dev/fd
	ln -sf /proc/self/fd/0 /dev/stdin
	ln -sf /proc/self/fd/1 /dev/stdout
	ln -sf /proc/self/fd/2 /dev/stderr
	mount -t tmpfs -o mode=1777,size=64m tmpfs /tmp
}

# If the harness grants network access: eth0 with an address but no
# gateway and no DNS (the egress proxy is on-link and resolves names), the
# job CA (only for jobs with https credentials) and the proxy variables.
# In a vz sandbox (ADR-0016) there is no network device: the proxy address
# is on loopback, carried to the host over vsock (hcc.vsock) by
# hcc-guest, which runs as nobody.
hcc_network() {
	HCC_NET=$(hcc_arg hcc.ip)
	HCC_VSOCK=$(hcc_arg hcc.vsock)
	HCC_PROXY=$(hcc_arg hcc.proxy)
	if [ -n "$HCC_VSOCK" ]; then
		ip link set lo up
		su -s /bin/sh nobody -c 'exec /usr/local/bin/hcc-guest vsock-proxy "$0" "$1" </dev/null >/dev/null 2>&1' "$HCC_PROXY" "$HCC_VSOCK" &
		i=0
		until nc -z "${HCC_PROXY%:*}" "${HCC_PROXY##*:}" 2>/dev/null; do
			i=$((i + 1))
			[ "$i" -lt 50 ] || { echo "HCC-NET-ERROR the proxy forwarder did not start"; return 1; }
			sleep 0.1
		done
	elif [ -n "$HCC_NET" ]; then
		ip link set lo up
		ip addr add "$HCC_NET" dev eth0
		ip link set eth0 up
	else
		return 0
	fi
	if wget -q -T 5 -O /tmp/hcc-ca.pem "http://$HCC_PROXY/hcc/ca.pem" 2>/dev/null && grep -q "BEGIN CERTIFICATE" /tmp/hcc-ca.pem; then
		cat /etc/ssl/certs/ca-certificates.crt /tmp/hcc-ca.pem >/tmp/hcc-bundle.pem 2>/dev/null || cp /tmp/hcc-ca.pem /tmp/hcc-bundle.pem
		export SSL_CERT_FILE=/tmp/hcc-bundle.pem NODE_EXTRA_CA_CERTS=/tmp/hcc-ca.pem REQUESTS_CA_BUNDLE=/tmp/hcc-bundle.pem \
			CURL_CA_BUNDLE=/tmp/hcc-bundle.pem GIT_SSL_CAINFO=/tmp/hcc-bundle.pem
	else
		rm -f /tmp/hcc-ca.pem
	fi
	export HTTPS_PROXY="http://$HCC_PROXY" https_proxy="http://$HCC_PROXY" HTTP_PROXY="http://$HCC_PROXY" http_proxy="http://$HCC_PROXY"
}

# Programs without proxy support (psql, ssh, database drivers; ADR-0021):
# each allowed host gets a loopback address of its own in /etc/hosts, and
# hcc-guest tcp-forward (as nobody) carries its allowed ports through the
# egress proxy, which decides as for every connection. Names and
# addresses from the task are checked again here.
hcc_forward() {
	[ -n "$HCC_PROXY" ] || return 0
	n=$(printf '%s' "$1" | jq '.forward // [] | length')
	[ "$n" -gt 0 ] || return 0
	cp /etc/hosts /tmp/hcc-hosts 2>/dev/null || : >/tmp/hcc-hosts
	printf '%s' "$1" | jq -r '.forward[]
		| select((.host | test("^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$")) and (.addr | test("^127\\.77\\.[0-9]{1,3}\\.[0-9]{1,3}$")))
		| "\(.addr) \(.host)"' >>/tmp/hcc-hosts
	mount --bind /tmp/hcc-hosts /etc/hosts || { echo "HCC-NET-ERROR cannot map the allowed hosts"; return 1; }
	printf '%s' "$1" | jq --arg proxy "$HCC_PROXY" '{proxy: $proxy, routes: [.forward[]
		| select((.host | test("^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$")) and (.addr | test("^127\\.77\\.[0-9]{1,3}\\.[0-9]{1,3}$")))
		| . as $f | .ports[]
		| select(type == "number" and . >= 1 and . <= 65535)
		| {listen: ($f.addr + ":" + tostring), target: ($f.host + ":" + tostring)}]}' >/tmp/hcc-forward.json
	chmod 0644 /tmp/hcc-forward.json
	# Ports such as 22 are below 1024: let nobody listen there (inside this
	# VM only), else the forwarder runs as root.
	if echo 0 >/proc/sys/net/ipv4/ip_unprivileged_port_start 2>/dev/null; then
		su -s /bin/sh nobody -c 'exec /usr/local/bin/hcc-guest tcp-forward /tmp/hcc-forward.json </dev/null >/dev/null 2>&1' &
	else
		/usr/local/bin/hcc-guest tcp-forward /tmp/hcc-forward.json </dev/null >/dev/null 2>&1 &
	fi
	first=$(jq -r '.routes[0].listen // empty' /tmp/hcc-forward.json)
	[ -n "$first" ] || return 0
	# Listening yet? Read from /proc: a test connection would already
	# open a tunnel to the real host.
	addr=${first%:*}
	want=$(printf '%02X%02X%02X%02X:%04X' $(echo "$addr" | awk -F. '{print $4, $3, $2, $1}') "${first##*:}")
	i=0
	until awk -v w="$want" '$2 == w && $4 == "0A" { found = 1 } END { exit !found }' /proc/net/tcp; do
		i=$((i + 1))
		[ "$i" -lt 50 ] || { echo "HCC-NET-ERROR the forwarder did not start"; return 1; }
		sleep 0.1
	done
}

# "name version" of every installed package, one per line, from apk's
# "name-version-rN" lines.
hcc_installed() { apk info -v 2>/dev/null | sed -n 's/^\(.*\)-\([^-]*-r[0-9]*\)$/\1 \2/p'; }

# Installs the package files after the first two arguments: the repositories
# file (/dev/null for bare files) and the task's pinned packages
# ("name@version" words). The image is older than the mirror, and a newer
# file of a package it carries may not fit beside the parts of that package
# it also carries (busybox and busybox-binsh want the same version). apk
# then refuses the whole set and changes nothing, so the set is tried once
# more without the files of packages the image has: apk itself checks that
# what is left still fits. A version the harness pinned is never replaced
# by another one in silence. Whatever fails, /tmp/hcc-apk.log says why.
hcc_apk() {
	repo=$1
	pinned=$2
	shift 2
	apk add --no-network --no-cache --quiet --repositories-file "$repo" "$@" >/tmp/hcc-apk.log 2>&1 && return 0
	{ [ "$repo" = /dev/null ] && grep -q 'breaks:' /tmp/hcc-apk.log; } || return 1
	hcc_installed >/tmp/hcc-have
	for p in $pinned; do
		has=$(awk -v n="${p%%@*}" '$1 == n { print $2 }' /tmp/hcc-have)
		if [ -n "$has" ] && [ "$has" != "${p#*@}" ]; then
			echo "${p%%@*} is part of the image in version $has and cannot be replaced by ${p#*@}; ask for it without a version to use the image's" >/tmp/hcc-apk.log
			return 1
		fi
	done
	for f in "$@"; do
		shift
		n=${f##*/}
		n=${n%-*}
		n=${n%-*}
		awk -v n="$n" '$1 == n { found = 1 } END { exit !found }' /tmp/hcc-have || set -- "$@" "$f"
	done
	[ "$#" -gt 0 ] || return 0
	apk add --no-network --no-cache --quiet --repositories-file "$repo" "$@" >/tmp/hcc-apk2.log 2>&1
}

# Installs the task's tools (ADR-0010) before the agent starts, as root,
# from the read-only tool catalog drive (hcc.tools) onto memory overlays
# over the read-only system directories (nosuid: no package can hand the
# agent root through a setuid binary). apk verifies every package's
# signature against the image's keys, and there is no repository to
# fetch anything else from. The drive is unmounted afterwards; its device
# is root's, so the agent cannot read the catalog. Needs jq. Returns
# non-zero if anything failed: then nothing may run.
hcc_tools() {
	task=$1
	files=$(echo "$task" | jq -r '.tools.files[]? // empty') || return 1
	packages=$(echo "$task" | jq -r '.tools.packages[]? // empty') || return 1
	# A task that grants tools must name both halves: the packages checked
	# after the install and the files installed from. Either missing would
	# run the agent without a tool the harness asked for, and the check
	# below reads the package list, so files without packages would verify
	# nothing and report an empty install. The runner guarantees both; this
	# is the guest's backstop.
	if [ -n "$files" ] || [ -n "$packages" ]; then
		if [ -z "$files" ] || [ -z "$packages" ]; then
			echo "HCC-TOOLS-ERROR the task grants tools but names not both package names and package files"
			return 1
		fi
	fi
	[ -n "$files" ] || return 0
	dev=$(hcc_arg hcc.tools)
	case "$dev" in
	vd[a-z]) ;;
	*) echo "HCC-TOOLS-ERROR no tool catalog attached"; return 1 ;;
	esac
	set --
	for f in $files; do
		case "$f" in
		*[!A-Za-z0-9._+-]*) echo "HCC-TOOLS-ERROR invalid file name"; return 1 ;;
		[A-Za-z0-9]*.apk) set -- "$@" "/tmp/hcc-tools/$f" ;;
		*) echo "HCC-TOOLS-ERROR invalid file name"; return 1 ;;
		esac
	done
	mkdir -m 0700 /tmp/hcc-ov /tmp/hcc-tools || return 1
	mount -t tmpfs -o mode=0700,size=50% tmpfs /tmp/hcc-ov || return 1
	for d in bin sbin lib usr etc var; do
		mkdir -p "/tmp/hcc-ov/$d/upper" "/tmp/hcc-ov/$d/work" &&
			mount -t overlay overlay -o "nosuid,nodev,lowerdir=/$d,upperdir=/tmp/hcc-ov/$d/upper,workdir=/tmp/hcc-ov/$d/work" "/$d" ||
			{ echo "HCC-TOOLS-ERROR cannot make /$d writable"; return 1; }
	done
	mount -t ext4 -o ro,nodev,nosuid,noexec "/dev/$dev" /tmp/hcc-tools || { echo "HCC-TOOLS-ERROR cannot mount the catalog"; return 1; }
	repo=/dev/null
	if [ -f "/tmp/hcc-tools/$(uname -m)/APKINDEX.tar.gz" ]; then
		# The drive is a repository (Wolfi, ADR-0035): its packages carry no
		# signature of their own, the index beside them does and names their
		# checksums. apk is asked for the packages and checks both; a bare
		# file it would have to trust.
		echo /tmp/hcc-tools >/tmp/hcc-repo
		repo=/tmp/hcc-repo
		set --
		for p in $(printf '%s\n' "$packages" | sed 's/@.*//'); do
			case "$p" in
			[a-z0-9]*) case "$p" in *[!a-z0-9._+-]*) echo "HCC-TOOLS-ERROR invalid package name"; return 1 ;; esac ;;
			*) echo "HCC-TOOLS-ERROR invalid package name"; return 1 ;;
			esac
			set -- "$@" "$p"
		done
	fi
	hcc_installed >/tmp/hcc-before
	hcc_apk "$repo" "$(echo "$task" | jq -r '.tools.pinned[]? // empty')" "$@"
	rc=$?
	umount /tmp/hcc-tools && rmdir /tmp/hcc-tools || { echo "HCC-TOOLS-ERROR cannot unmount the catalog"; return 1; }
	if [ "$rc" -ne 0 ]; then
		echo "HCC-TOOLS-ERROR apk failed: $(tail -n 3 /tmp/hcc-apk.log | tr -d '\000-\037')"
		return 1
	fi
	# apk said yes; ask the database whether each granted package is
	# really there: a skipped package, a missing file or a wrong device
	# must fail the job, naming what is missing.
	# One the image carried already, unchanged, is told apart: the run then
	# shows the version it really has.
	hcc_installed >/tmp/hcc-after
	missing=
	kept=
	added=
	for p in $(echo "$task" | jq -r '.tools.packages[]? // empty' | sed 's/@.*//'); do
		if ! apk info -e "$p" >/dev/null 2>&1; then
			missing="$missing $p"
			continue
		fi
		now=$(awk -v n="$p" '$1 == n { print $1 "@" $2 }' /tmp/hcc-after)
		if [ -n "$now" ] && [ "$now" = "$(awk -v n="$p" '$1 == n { print $1 "@" $2 }' /tmp/hcc-before)" ]; then
			kept="$kept $now"
		else
			added="$added $p"
		fi
	done
	if [ -n "$missing" ]; then
		echo "HCC-TOOLS-ERROR not installed:$missing"
		return 1
	fi
	[ -z "$added" ] || echo "HCC-TOOLS installed:$added"
	[ -z "$kept" ] || echo "HCC-TOOLS-KEPT$kept"
}

# Ends the VM. Firecracker stops on a reboot; Apple's Virtualization
# framework restarts the guest instead, so there the provider asks for a
# power-off (hcc.shutdown=poweroff).
hcc_shutdown() {
	sync
	how=reboot
	[ "$(hcc_arg hcc.shutdown)" != poweroff ] || how=poweroff
	# Not every distribution brings the two commands (Wolfi, ADR-0035).
	if command -v "$how" >/dev/null 2>&1; then "$how" -f; else hcc-guest halt "$how"; fi
}

# The task (JSON, read-only drive vdb), zero padding removed.
hcc_task() { [ -b /dev/vdb ] && tr -d '\000' </dev/vdb; }

# An image with no agent runtime (the base one) asked to run a task that
# names a runtime: end the job failed with the reason instead of booting
# to a shell no agent will ever use (hcc-g6l8). The runner turns the exit
# status and the HCC-STDERR line into the job's error. $1 is the task
# JSON ("" when the job has none); the runtime is the first field of the
# compact task JSON, and head keeps the first match even if the prompt
# repeats the pattern. Succeeds (prints nothing) when no runtime is asked
# for, so a taskless boot - the test modes, the local setup - goes on.
hcc_no_agent() {
	runtime=$(printf '%s' "$1" | grep -o '"runtime":"[^"]*"' | head -n 1 | cut -d'"' -f4)
	[ -n "$runtime" ] || return 0
	echo "HCC-STDERR this image carries no agent runtime; the job asked for $runtime"
	echo "HCC-RESULT-END exit=1"
	return 1
}

# Applies a thinking budget to Claude Code (the cap, and for a model outside
# Anthropic's API the capability that makes it send the budget). Anthropic's
# own API rejects a fixed budget with a 400, so there - and with no endpoint,
# where Claude Code falls back to its own - only the cap is set. $1 is the
# endpoint URL, $2 the budget in tokens ("" for no cap). The host is normalised
# as spec.NormalizeHost does - lowercased, without userinfo or a trailing dot -
# so a variant of Anthropic's name is still caught; the task carries the
# endpoint as the harness wrote it, and tr is already the image's (hcc_task).
hcc_thinking_env() {
	[ -n "$2" ] || return 0
	export MAX_THINKING_TOKENS="$2"
	host=${1#*://}
	host=${host%%/*}
	host=${host##*@}
	host=${host%%:*}
	host=$(printf '%s' "$host" | tr 'A-Z' 'a-z')
	host=${host%.}
	if [ -n "$host" ] && [ "$host" != "api.anthropic.com" ]; then
		export CLAUDE_CODE_MODEL_CAPABILITIES=-adaptive_thinking
	fi
}

# The agent flag for a turn limit (spec.budget.maxTurns), as Claude Code
# takes it. Nothing, or 0, means no limit and adds no flag. A value that is
# not a limit is refused rather than dropped: an agent that quietly runs
# unbounded is worse than one that fails, and the runner only ever sends a
# number between 1 and spec.MaxTurns, so anything else is a task this guest
# was not meant to run. $1 is the task's value ("" when it carries none);
# the flag alone goes to stdout, and a refusal writes nothing.
hcc_max_turns() {
	case "$1" in
		"" | 0) return 0 ;;
		-*) return 1 ;;
		*[!0-9]*) return 1 ;;
		*) printf '%s %s' '--max-turns' "$1" ;;
	esac
}

# The effort level for the agent (spec.model.effort), as Claude Code takes
# it. Nothing means the model decides and exports nothing. A level outside
# the set Claude Code names is refused rather than dropped: an agent that
# quietly works at another effort than the harness asked for is worse than
# one that fails, and the runner only ever sends one of the five. $1 is the
# task's value ("" when it carries none).
hcc_effort_env() {
	case "$1" in
		"") return 0 ;;
		low | medium | high | xhigh | max) export CLAUDE_CODE_EFFORT_LEVEL="$1" ;;
		*) return 1 ;;
	esac
}

# The writable disk (spec.sandbox.diskMiB), if the runner attached one:
# the only virtio disk that is not read-only.
hcc_disk() {
	for d in /sys/block/vd*; do
		[ -e "$d/ro" ] && [ "$(cat "$d/ro")" = 0 ] && { echo "/dev/${d##*/}"; return 0; }
	done
	return 1
}

# Hands a directory back as the job's results: a tar archive on the disk,
# which the runner reads and sanitizes after shutdown (it keeps only
# regular files and directories). Must run before hcc_shutdown.
hcc_save_results() {
	dev=$(hcc_disk) || { echo "HCC-RESULTS none (no disk)"; return 0; }
	if (cd "$1" && tar -cf "$dev" .) 2>/tmp/hcc-tar.err; then
		echo "HCC-RESULTS saved"
	else
		echo "HCC-RESULTS failed: $(head -c 200 /tmp/hcc-tar.err | tr -d '\000-\037')"
	fi
	sync
}
