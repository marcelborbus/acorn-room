#!/bin/sh
set -eu

package_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
install_dir=${XDG_DATA_HOME:-"$HOME/.local/share"}/acorn-room
manager="$install_dir/native-manager"
case "${1:-}" in
    undo|status)
        if [ ! -x "$manager" ]; then
            echo "No Acorn Room updater was installed on this host." >&2
            exit 1
        fi
        exec "$manager" native "$@"
        ;;
    apply) shift ;;
esac
mkdir -p "$install_dir"
build=$(mktemp -d "$install_dir/release.XXXXXXXX")
"$package_dir/native/build.sh" "$build"
"$build/acorn-room" native apply --replacement "$build/acorn" "$@"
install -m 0755 "$build/acorn-room" "$manager"
printf 'Use %s bridge to join the room.\n' "$manager"
printf 'Use %s native undo to restore the previous server.\n' "$manager"
