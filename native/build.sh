#!/bin/sh
set -eu

package_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
output=${1:-"$PWD/acorn-room-build"}
mkdir -p "$output"
output=$(CDPATH= cd -- "$output" && pwd)
if [ -e "$output/acorn" ] || [ -e "$output/acorn-room" ]; then
    echo "Choose a build directory without existing acorn and acorn-room binaries." >&2
    exit 1
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/acorn-room-build.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT HUP INT TERM
upstream=${ACORN_ROOM_UPSTREAM:-https://github.com/AC40/acorn-app.git}
revision=5c8bc70d64dcbb8f9da17d7c35a1b0f24a3dbcaa
git clone --quiet --no-checkout "$upstream" "$work/upstream"
git -C "$work/upstream" checkout --quiet --detach "$revision"
git -C "$work/upstream" apply "$package_dir/native/acorn-0.4.4-room.patch"
(
    cd "$work/upstream/server"
    GOTOOLCHAIN=auto go build -o "$work/acorn" ./cmd/acorn
)
(
    cd "$package_dir"
    GOTOOLCHAIN=auto go build -o "$work/acorn-room" .
)
install -m 0755 "$work/acorn" "$output/acorn"
install -m 0755 "$work/acorn-room" "$output/acorn-room"
printf 'Acorn server: %s/acorn\nAcorn Room hub and connector: %s/acorn-room\n' "$output" "$output"
