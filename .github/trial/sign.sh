#!/bin/bash
# Signs an app on Linux: sign.sh <app>
# SIGNING_PEM holds the certificate and its key.
set -euo pipefail
args=()
[ ! -f entitlements.plist ] || args+=(--entitlements-xml-file entitlements.plist)
"$RCODESIGN" sign --pem-file "$SIGNING_PEM" --timestamp-url none \
	--code-signature-flags runtime "${args[@]}" "$1"
