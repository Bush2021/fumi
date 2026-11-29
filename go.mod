module github.com/Bush2021/fumi

go 1.27.3

require (
	github.com/Bush2021/mygo-kit v0.2.1
	github.com/egoist/mygo v0.10.0
	github.com/emersion/go-ical v0.0.0-20261112170022-46c5b53a1723
	github.com/emersion/go-imap/v2 v2.0.0-beta.9
	github.com/emersion/go-message v0.18.2
	github.com/emersion/go-sasl v0.0.0-20241020182733-b788ff22d5a6
	github.com/emersion/go-smtp v0.26.0
	github.com/emersion/go-webdav v0.8.0
	github.com/ncruces/go-sqlite3 v0.37.0
	github.com/teambition/rrule-go v1.8.2
	golang.org/x/image v0.46.0
	golang.org/x/net v0.60.0
	golang.org/x/oauth2 v0.38.0
)

require (
	github.com/ProtonMail/go-crypto v1.4.1 // indirect
	github.com/cloudflare/circl v1.6.2 // indirect
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	github.com/klauspost/compress v1.18.6 // indirect
	github.com/ncruces/go-sqlite3-wasm/v6 v6.5.35401 // indirect
	github.com/ncruces/julianday v1.0.0 // indirect
	github.com/ulikunitz/xz v0.5.15 // indirect
	go.digitalxero.dev/rpm v0.3.4 // indirect
	golang.org/x/crypto v0.58.0 // indirect
	golang.org/x/sys v0.49.0 // indirect
	golang.org/x/text v0.43.0 // indirect
)

tool github.com/egoist/mygo/cmd/mygo

// TEMP(emersion/go-imap#757): QRESYNC in imapclient, from the qresync
// branch of github.com/Bush2021/go-imap. Remove the replace once a release
// has it.
replace github.com/emersion/go-imap/v2 => github.com/Bush2021/go-imap/v2 v2.0.0-beta.9.0.20261127080615-b3f0a5ad2cfb


// TEMP(egoist/mygo#2503): the count of unread mail on the taskbar button, from
// the feat/windows-taskbar-badge branch of github.com/Bush2021/mygo, which
// is MyGo's main with App.SetBadgeCount drawn on Windows. Remove the replace
// once a release has it.
replace github.com/egoist/mygo => github.com/Bush2021/mygo v0.5.6-0.20261128103550-f1bd1280e2a3
