#!/bin/sh
# Builds the release archives into dist/.
#
#   scripts/build-release.sh v1.2.3 [arch...]
set -eu
cd "$(dirname "$0")/.."

version=${1:?usage: build-release.sh VERSION [ARCH...]}
shift
[ $# -gt 0 ] || set -- amd64 arm64 arm ppc64le s390x

rm -rf dist
mkdir dist
for arch in "$@"; do
	dir=dist/$arch
	mkdir "$dir"
	CGO_ENABLED=0 GOOS=linux GOARCH=$arch GOARM=6 go build -trimpath \
		-ldflags "-s -w -X main.version=${version#v}" -o "$dir/patchtide" ./cmd/patchtide
	cp install.sh LICENSE README.md packaging/patchtide.* "$dir/"
	chmod 755 "$dir/patchtide" "$dir/install.sh"
	# Fixed order, owner and time make the archives reproducible.
	tar -C "$dir" --sort=name --owner=0 --group=0 --numeric-owner --mtime="@${SOURCE_DATE_EPOCH:-0}" \
		-cf - . | gzip -n9 >"dist/patchtide_linux_$arch.tar.gz"
	rm -r "$dir"
done
cd dist
sha256sum ./*.tar.gz | sed 's|\./||' >checksums.txt
cat checksums.txt
