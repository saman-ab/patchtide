#!/bin/sh
# Installs or updates patchtide.
#
#   sh install.sh              install the latest release and start the timer
#   sh install.sh --no-start   install without starting the timer
#   sh install.sh --uninstall  remove patchtide, keep configuration and history
#
# Set PATCHTIDE_VERSION=v0.1.0 to install a certain release. Inside an unpacked
# release archive the script installs the files next to it.
set -eu

repo=https://github.com/saman-ab/patchtide

say() { printf '%s\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }
have() { command -v "$1" >/dev/null 2>&1; }

cron_file() {
	if [ -d /etc/periodic/hourly ]; then
		echo /etc/periodic/hourly/patchtide
	else
		echo /etc/cron.hourly/patchtide
	fi
}

uninstall() {
	if [ -d /run/systemd/system ]; then
		systemctl disable --now patchtide.timer 2>/dev/null || true
	fi
	rm -f /etc/systemd/system/patchtide.service /etc/systemd/system/patchtide.timer
	rm -f /usr/local/bin/patchtide "$(cron_file)"
	rm -rf /var/cache/patchtide
	if [ -d /run/systemd/system ]; then
		systemctl daemon-reload
	fi
	say "patchtide is removed. /etc/patchtide and /var/lib/patchtide are still there."
}

fetch() {
	if have curl; then
		curl -fsSL --proto '=https' --retry 3 -o "$2" "$1"
	elif have wget; then
		wget -q -O "$2" "$1"
	else
		die "curl or wget is needed"
	fi
}

download() {
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	armv6l | armv7l) arch=arm ;;
	ppc64le) arch=ppc64le ;;
	s390x) arch=s390x ;;
	*) die "no release for $(uname -m), build it with: go install github.com/saman-ab/patchtide/cmd/patchtide@latest" ;;
	esac
	file=patchtide_linux_$arch.tar.gz
	if [ -n "${PATCHTIDE_VERSION:-}" ]; then
		base=$repo/releases/download/$PATCHTIDE_VERSION
	else
		base=$repo/releases/latest/download
	fi
	say "Downloading $base/$file"
	fetch "$base/$file" "$tmp/$file"
	fetch "$base/checksums.txt" "$tmp/checksums.txt"
	grep " $file\$" "$tmp/checksums.txt" >"$tmp/checksum" || die "no checksum for $file"
	(cd "$tmp" && sha256sum -c checksum >/dev/null) || die "checksum mismatch, nothing was installed"
	mkdir "$tmp/files"
	tar -xzof "$tmp/$file" -C "$tmp/files"
	src=$tmp/files
}

install_files() {
	"$src/patchtide" version >/dev/null || die "the program does not run on this system"

	mkdir -p /usr/local/bin
	# Replace the program in one step, it may be running.
	cp "$src/patchtide" /usr/local/bin/.patchtide.new
	chmod 755 /usr/local/bin/.patchtide.new
	mv -f /usr/local/bin/.patchtide.new /usr/local/bin/patchtide

	mkdir -p /etc/patchtide
	chmod 755 /etc/patchtide
	if [ -e /etc/patchtide/patchtide.conf ]; then
		say "Keeping /etc/patchtide/patchtide.conf"
	else
		(umask 077 && cp "$src/patchtide.conf" /etc/patchtide/patchtide.conf)
		chmod 600 /etc/patchtide/patchtide.conf
	fi

	if [ -d /run/systemd/system ]; then
		for unit in patchtide.service patchtide.timer; do
			cp "$src/$unit" "/etc/systemd/system/$unit"
			chmod 644 "/etc/systemd/system/$unit"
		done
		if have restorecon; then
			restorecon /usr/local/bin/patchtide /etc/systemd/system/patchtide.* || true
		fi
		systemctl daemon-reload
	fi
	/usr/local/bin/patchtide test-config >/dev/null || die "fix /etc/patchtide/patchtide.conf and run install.sh again"
}

start() {
	if [ -d /run/systemd/system ]; then
		systemctl enable --now patchtide.timer
		say "patchtide is installed and checks for updates every hour."
	else
		cron=$(cron_file)
		[ -d "$(dirname "$cron")" ] || die "found neither systemd nor hourly cron jobs, schedule 'patchtide run' yourself"
		cp "$src/patchtide.cron" "$cron"
		chmod 755 "$cron"
		say "patchtide is installed as an hourly cron job. Make sure that cron is running."
	fi
}

main() {
	action=install
	run=yes
	for arg in "$@"; do
		case "$arg" in
		--no-start) run=no ;;
		--uninstall) action=uninstall ;;
		*) die "unknown option $arg" ;;
		esac
	done
	[ "$(uname -s)" = Linux ] || die "patchtide runs on Linux only"
	[ "$(id -u)" = 0 ] || die "run this script as root"

	if [ "$action" = uninstall ]; then
		uninstall
		return
	fi
	if ! have apt-get && ! have dnf && ! have apk; then
		die "patchtide needs apt, dnf or apk"
	fi

	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	here=$(dirname "$0")
	if [ "$(basename "$0")" = install.sh ] && [ -f "$here/patchtide" ] && [ -f "$here/patchtide.conf" ]; then
		src=$here
	else
		download
	fi
	install_files
	if [ "$run" = yes ]; then
		start
	fi
	say "See what it would do now:  patchtide check"
	say "Settings:                  /etc/patchtide/patchtide.conf"
}

# Everything is in functions, so that a download that breaks off runs nothing.
main "$@"
