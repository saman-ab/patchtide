#!/bin/bash
# End-to-end test on a disposable Debian or Ubuntu machine with systemd.
#
# It installs a release archive, serves updates from a local repository, breaks a
# service on purpose and checks the rollback. It changes system permissions and
# installs test packages: never run it on a machine you care about.
#
#   sudo I_KNOW_THIS_MACHINE_IS_DISPOSABLE=1 test/e2e.sh dist/patchtide_linux_amd64.tar.gz
set -euo pipefail

[ "${I_KNOW_THIS_MACHINE_IS_DISPOSABLE:-}" = 1 ] || { echo "read the comment at the top first" >&2; exit 1; }
archive=$(realpath "$1")
work=$(mktemp -d)
repo=/var/lib/patchtide-test-repo

step() { printf '\n== %s\n' "$*"; }
fail() {
	echo "FAIL: $*" >&2
	systemctl status demo-php.service demo-node.service --no-pager >&2 || true
	exit 1
}
expect() { # expect STATUS command...
	local want=$1 got=0
	shift
	"$@" || got=$?
	[ "$got" = "$want" ] || fail "'$*' exited with $got, expected $want"
}
version() { dpkg-query -W -f '${Version}' "$1"; }
pid() { systemctl show -p MainPID --value "$1"; }

# deb NAME VERSION [PROGRAM]: adds a package to the repository.
deb() {
	local dir=$work/$1-$2
	mkdir -p "$dir/DEBIAN" "$dir/usr/bin" "$dir/usr/share/doc/$1"
	# dpkg drops a package that has no file of its own.
	echo "$2" >"$dir/usr/share/doc/$1/version"
	if [ $# = 3 ]; then
		cp "$3" "$dir/usr/bin/demo-php"
		printf '%s' "$2" >>"$dir/usr/bin/demo-php"
	fi
	printf 'Package: %s\nVersion: %s\nArchitecture: amd64\nMaintainer: test <test@example.com>\nDescription: test\n' "$1" "$2" >"$dir/DEBIAN/control"
	dpkg-deb --root-owner-group -b "$dir" "$repo" >/dev/null
	(cd "$repo" && apt-ftparchive packages . >Packages)
}

step "prepare the machine"
# Hosted CI images open these directories for everyone. patchtide refuses to
# trust programs below them, and it is right.
chmod go-w / /opt /usr /usr/bin /usr/local /usr/local/bin /usr/share 2>/dev/null || true
command -v apt-ftparchive >/dev/null || apt-get install -y -q apt-utils
mkdir -p "$repo"
deb php8.9-demo 8.9.1 /usr/bin/sleep
deb golang-race 1.22.1
echo "deb [trusted=yes] file:$repo ./" >/etc/apt/sources.list.d/patchtide-test.list
apt-get update -q -o Dir::Etc::sourcelist=/etc/apt/sources.list.d/patchtide-test.list -o Dir::Etc::sourceparts=- -o APT::Get::List-Cleanup=0
apt-get install -y -q php8.9-demo golang-race
apt-mark auto php8.9-demo
cat >/etc/systemd/system/demo-php.service <<-EOF
	[Service]
	ExecStart=/usr/bin/demo-php infinity
EOF
systemctl daemon-reload
systemctl start demo-php.service

step "install the release archive"
mkdir "$work/release"
tar -xzf "$archive" -C "$work/release"
sh "$work/release/install.sh" --no-start
cat >/etc/patchtide/patchtide.conf <<-EOF
	[runtimes]
	only = php, go, nodejs
	upstream =
	[system]
	updates = none
	exclude = php8.[0-8]*, php-*, nodejs
	[health]
	settle = 2s
	timeout = 4s
EOF
patchtide test-config

step "refuse an unsafe configuration"
chmod o+w /etc/patchtide/patchtide.conf
expect 1 patchtide check
chmod o-w /etc/patchtide/patchtide.conf

step "install an update and restart the service"
deb php8.9-demo 8.9.2 /usr/bin/sleep
deb golang-race 1.23.0
old=$(pid demo-php.service)
expect 100 patchtide check
expect 0 patchtide run
[ "$(version php8.9-demo)" = 8.9.2 ] || fail "the update was not installed"
[ "$(pid demo-php.service)" != "$old" ] || fail "the service was not restarted"
systemctl is-active demo-php.service
apt-mark showauto php8.9-demo | grep php8.9-demo || fail "the package lost its automatic mark"
[ "$(version golang-race)" = 1.22.1 ] || fail "golang-race left its branch"
patchtide check | grep 'moves Go from 1.22 to 1.23' || fail "the branch change is not reported"

step "roll back an update that breaks the service"
deb php8.9-demo 8.9.3 /usr/bin/false
expect 1 patchtide run
[ "$(version php8.9-demo)" = 8.9.2 ] || fail "the update was not rolled back"
systemctl is-active demo-php.service || fail "the service did not come back"

step "do not try the broken version again"
expect 0 patchtide run
[ "$(version php8.9-demo)" = 8.9.2 ] || fail "the broken version was installed again"

step "install the fixed version"
deb php8.9-demo 8.9.4 /usr/bin/sleep
expect 0 patchtide run
[ "$(version php8.9-demo)" = 8.9.4 ] || fail "the fixed version was not installed"
systemctl is-active demo-php.service

step "update Node.js and Go from the official archives"
node_old=v22.11.0
go_old=$(curl -fsSL 'https://go.dev/dl/?mode=json' | grep -o '"version": "go1\.[0-9]*' | head -n 1 | grep -o '1\.[0-9]*').0
mkdir /opt/demo-node /opt/demo-go
curl -fsSL "https://nodejs.org/dist/$node_old/node-$node_old-linux-x64.tar.gz" | tar -xz -C /opt/demo-node --strip-components=1 --no-same-owner &
curl -fsSL "https://go.dev/dl/go$go_old.linux-amd64.tar.gz" | tar -xz -C /opt/demo-go --strip-components=1 --no-same-owner &
wait
cat >/etc/systemd/system/demo-node.service <<-EOF
	[Service]
	ExecStart=/opt/demo-node/bin/node -e 'setInterval(() => {}, 1000)'
EOF
systemctl daemon-reload
systemctl start demo-node.service
old=$(pid demo-node.service)
sed -i 's/^upstream =.*/upstream = go, nodejs/' /etc/patchtide/patchtide.conf
# Never run or replace a file that others can change, but say so.
chmod -R go-w /opt/demo-node /opt/demo-go
chown nobody /opt/demo-node/bin/node
expect 0 patchtide run
/opt/demo-node/bin/node --version | grep "^$node_old\$" || fail "an unsafe installation was updated"
patchtide check 2>/dev/null | grep 'Not safe: /opt/demo-node/bin/node' || fail "the unsafe installation is not reported"
chown root /opt/demo-node/bin/node
expect 0 patchtide run
/opt/demo-node/bin/node --version | grep '^v22\.' | grep -v "^$node_old\$" || fail "Node.js was not updated"
/opt/demo-go/bin/go version | grep -v "go$go_old " || fail "Go was not updated"
[ "$(pid demo-node.service)" != "$old" ] || fail "the Node.js service was not restarted"
systemctl is-active demo-node.service
[ -z "$(find /opt -maxdepth 3 -name '.patchtide-*')" ] || fail "temporary files were left behind"

step "run from the timer"
sh "$work/release/install.sh"
systemctl is-enabled patchtide.timer
systemctl start patchtide.service || fail "the service failed: $(journalctl -u patchtide.service -n 20 --no-pager)"

step "history"
patchtide history
patchtide history | grep 'rolled back' || fail "the rollback is not in the history"

step "uninstall"
sh "$work/release/install.sh" --uninstall
[ ! -e /usr/local/bin/patchtide ] || fail "the program is still there"
[ -e /etc/patchtide/patchtide.conf ] || fail "the configuration was deleted"
echo "PASS"
