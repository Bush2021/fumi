#!/bin/bash
# Checks on a Mac the disk image made on Linux: verify.sh <image> <name> <leaf hash> <bundle identifier> <pictures> [arguments of the app]
set -euo pipefail
image="$1" name="$2" leaf="$3" id="$4" shots="$5"
shift 5
mkdir -p "$shots"
hdiutil verify "$image"
hdiutil imageinfo "$image" | grep -E "^Format"
hdiutil attach -readonly "$image"
ls -la "/Volumes/$name"
open "/Volumes/$name"
sleep 5
screencapture -x "$shots/image.png"
ditto "/Volumes/$name/$name.app" "/Applications/$name.app"
hdiutil detach "/Volumes/$name"
app="/Applications/$name.app"
codesign --verify --deep --strict --verbose=2 "$app"
codesign -d -r- --entitlements - "$app"
# The access an earlier version was given is kept for what meets its requirement.
codesign --verify --verbose=2 -R="identifier \"$id\" and certificate leaf = H\"$leaf\"" "$app"
open -n "$app" --args "$@"
sleep 15
screencapture -x "$shots/app.png"
pid="$(pgrep -f "$app/Contents/MacOS" | head -1)"
echo "running as $pid"
lsof -p "$pid" | grep -E "libtranscribe|libtinyasr" || true
pkill -f "$app/Contents/MacOS"
