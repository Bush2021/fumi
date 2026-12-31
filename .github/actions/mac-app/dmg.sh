#!/bin/bash
# Makes the disk image that mygo build makes on a Mac: dmg.sh <app> <image> <title>
# DMG_TOOLS is the build folder of mozilla/libdmg-hfsplus.
set -euo pipefail
app="$1" image="$2" title="$3"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
quiet() { "$@" > "$work/log" 2>&1 || { cat "$work/log"; exit 1; }; }

mkdir "$work/files" "$work/layout"
cp -a "$app" "$work/files/"
# MyGo's own code lays out the window.
install -m 644 "$(go list -m -f '{{.Dir}}' github.com/egoist/mygo)/cmd/mygo/dsstore.go" "$work/layout/"
cat > "$work/layout/main.go" <<'GO'
package main

import "os"

func main() {
	if err := writeDSStore(os.Args[1], os.Args[2]); err != nil {
		panic(err)
	}
}
GO
(cd "$work/layout" && GOFLAGS= GO111MODULE=off go run . "$work/files/.DS_Store" "$(basename "$app")")
cp "$app"/Contents/Resources/*.icns "$work/files/.VolumeIcon.icns"

hfs="$work/image.hfs"
truncate -s "$(($(du -sm --apparent-size "$work/files" | cut -f1) + 20))M" "$hfs"
quiet mkfs.hfsplus -v "$title" "$hfs"
quiet "$DMG_TOOLS/hfs/hfsplus" "$hfs" addall "$work/files"
quiet "$DMG_TOOLS/hfs/hfsplus" "$hfs" symlink /Applications /Applications
quiet "$DMG_TOOLS/hfs/hfsplus" "$hfs" attr / C # the volume has an icon of its own
quiet "$DMG_TOOLS/dmg/dmg" -c lzma build "$hfs" "$image"
