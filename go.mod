module github.com/Bush2021/fumi

go 1.27.3

require (
	github.com/Bush2021/mygo-kit v0.4.1-0.20261212015710-e4f7d4de8b1c
	github.com/egoist/mygo v1.0.0-beta.11.0.20261212014528-bf9c0d77cf49
	github.com/emersion/go-ical v0.0.0-20261112170022-46c5b53a1723
	github.com/emersion/go-imap/v2 v2.0.0-beta.9
	github.com/emersion/go-message v0.18.2
	github.com/emersion/go-sasl v0.0.0-20241020182733-b788ff22d5a6
	github.com/emersion/go-smtp v0.26.0
	github.com/emersion/go-webdav v0.8.0
	github.com/ncruces/go-sqlite3 v0.38.2
	github.com/teambition/rrule-go v1.8.2
	golang.org/x/image v0.48.0
	golang.org/x/net v0.63.0
	golang.org/x/oauth2 v0.38.0
	golang.org/x/sys v0.50.0
	golang.org/x/text v0.44.0
)

require (
	github.com/ProtonMail/go-crypto v1.5.2 // indirect
	github.com/cloudflare/circl v1.6.5 // indirect
	github.com/ebitengine/purego v0.11.3 // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	github.com/klauspost/compress v1.20.5 // indirect
	github.com/ncruces/go-sqlite3-wasm/v6 v6.7.35401 // indirect
	github.com/ncruces/julianday v1.0.0 // indirect
	github.com/ulikunitz/xz v0.5.18 // indirect
	go.digitalxero.dev/rpm v0.3.4 // indirect
	golang.org/x/crypto v0.60.0 // indirect
)

tool github.com/egoist/mygo/cmd/mygo

// TEMP(emersion/go-imap#757): QRESYNC in imapclient, from the qresync
// branch of github.com/Bush2021/go-imap. Remove the replace once a release
// has it.
replace github.com/emersion/go-imap/v2 => github.com/Bush2021/go-imap/v2 v2.0.0-beta.9.0.20261127080615-b3f0a5ad2cfb
