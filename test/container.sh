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
