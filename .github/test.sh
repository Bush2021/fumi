#!/bin/bash
# Compiles the tests, for GOOS and GOARCH, and runs them, here or on a
# computer without Go: test.sh compile|run <folder of the compiled tests>
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p "$2"
tests="$(cd "$2" && pwd)"

compile() {
	go test -c -ldflags="-s -w" -o "$tests/" ./...
	local module path
	module="$(go list -m)"
	go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./... | while read -r path; do
		path=".${path#"$module"}"
		[ "$path" != . ] && echo "$(basename "$path") $path" || echo "$(basename "$module") ."
	done > "$tests/packages"
}

logs="$(mktemp -d)"
trap 'rm -rf "$logs"' EXIT
pids=() names=() failed=0

# start runs the tests that match a pattern, in their package's folder.
start() { # <name> <package> <folder> <pattern>
	(
		cd "$3"
		began=$SECONDS
		"$tests/$2.test$exe" -test.timeout 10m -test.run "$4" > "$logs/$1" 2>&1
		echo "ok    $1  $((SECONDS - began)) s"
	) &
	pids+=($!) names+=("$1")
}

finish() {
	local i
	for i in "${!pids[@]}"; do
		wait "${pids[$i]}" || { echo "FAIL  ${names[$i]}"; cat "$logs/${names[$i]}"; failed=1; }
	done
	pids=() names=()
}

run() {
	exe=""
	[ ! -e "$tests/app.test.exe" ] || exe=.exe
	chmod +x "$tests"/*.test*
	local name folder i only parts=8
	while read -r name folder; do
		[ "$name" = app ] || start "$name" "$name" "$folder" .
	done < "$tests/packages"
	finish
	# The app's tests wait most of the time, so processes of their own
	# share them.
	(cd internal/app && "$tests/app.test$exe" -test.list .) | tr -d '\r' > "$logs/list"
	[ -s "$logs/list" ]
	for ((i = 0; i < parts; i++)); do
		only="$(awk -v i=$i -v n=$parts 'NR % n == i' "$logs/list" | paste -sd '|' -)"
		start "app-$i" app internal/app "^($only)\$"
	done
	finish
	exit $failed
}

"$1"
