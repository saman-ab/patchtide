#!/bin/sh
# Updates a container that was made from an outdated image and checks that
# nothing is left to do. Runs as root inside the container; the program is
# mounted at /patchtide.
set -eu

fail() { echo "FAIL: $*" >&2; exit 1; }
status() { set +e; "$@"; code=$?; set -e; }

# Fedora images are always current. The release repository has old versions.
if grep -q '^ID=fedora' /etc/os-release; then
	dnf -y -q install --disablerepo=updates nodejs python3-libs perl-interpreter

	echo "== rollback"
	old=$(rpm -q nodejs)
	mkdir -p /etc/patchtide
	cat >/etc/patchtide/patchtide.conf <<-EOF
		[runtimes]
		only = nodejs
		[system]
		updates = none
		[health]
		command = test "\$(rpm -q nodejs)" = "$old"
		settle = 0s
		timeout = 0s
	EOF
	status /patchtide run
	[ "$code" = 1 ] || fail "run exited with $code, expected a rollback (1)"
	/patchtide history | grep 'rolled back' >/dev/null || fail "nothing was rolled back"
	[ "$(rpm -q nodejs)" = "$old" ] || fail "nodejs is now $(rpm -q nodejs)"
	rm -r /etc/patchtide /var/lib/patchtide
fi

echo "== scan"
/patchtide scan

echo "== check"
status /patchtide check
[ "$code" = 100 ] || fail "check exited with $code, expected pending updates (100)"

echo "== run"
status /patchtide run
[ "$code" = 0 ] || fail "run exited with $code"

echo "== check again"
status /patchtide check
[ "$code" = 0 ] || fail "updates are still pending (status $code)"

echo "== history"
/patchtide history | head -n 20
/patchtide history | grep ' -> ' >/dev/null || fail "the history is empty"
echo "PASS"
