#!/bin/bash
# Signs an app on Linux, for macos.signCommand in mygo.json: sign.sh <app>
# SIGNING_PEM is a file with the certificate and its key.
set -euo pipefail
args=()
[ ! -f entitlements.plist ] || args+=(--entitlements-xml-file entitlements.plist)
"$RCODESIGN" sign --pem-file "$SIGNING_PEM" --timestamp-url none \
	--code-signature-flags runtime "${args[@]}" "$1"
