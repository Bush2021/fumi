#!/bin/bash
# Makes a disk image of an app on Linux: dmg.sh <app> <image> <title>
# DMG_TOOLS is the build folder of mozilla/libdmg-hfsplus.
set -euo pipefail
app="$1" out="$2" title="$3"
name="$(basename "$app")"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/src" "$work/ds"
cp -a "$app" "$work/src/"
mygo="$(go list -m -f '{{.Dir}}' github.com/egoist/mygo)"
install -m 644 "$mygo/cmd/mygo/dsstore.go" "$work/ds/"
printf 'package main\n\nimport "os"\n\nfunc main() {\n\tif err := writeDSStore(os.Args[1], os.Args[2]); err != nil {\n\t\tpanic(err)\n\t}\n}\n' > "$work/ds/main.go"
(cd "$work/ds" && GOFLAGS= GOWORK=off GO111MODULE=off go run . "$work/src/.DS_Store" "$name")
icon="$(find "$app/Contents/Resources" -maxdepth 1 -name '*.icns' | head -1)"
[ -z "$icon" ] || cp "$icon" "$work/src/.VolumeIcon.icns"
size=$(($(du -s --apparent-size -B1048576 "$work/src" | cut -f1) + 20))
truncate -s "${size}M" "$work/image.hfs"
mkfs.hfsplus -v "$title" "$work/image.hfs" > /dev/null
"$DMG_TOOLS/hfs/hfsplus" "$work/image.hfs" addall "$work/src" > "$work/log" || { cat "$work/log"; exit 1; }
"$DMG_TOOLS/hfs/hfsplus" "$work/image.hfs" symlink /Applications /Applications
[ -z "$icon" ] || "$DMG_TOOLS/hfs/hfsplus" "$work/image.hfs" attr / C
"$DMG_TOOLS/dmg/dmg" -c lzma build "$work/image.hfs" "$out" > "$work/log" || { cat "$work/log"; exit 1; }
