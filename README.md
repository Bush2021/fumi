<div align="center">
  <img src="resources/icon.png" width="88" alt="Fumi">
  <h1>Fumi</h1>
  <p>A native email client for Windows and macOS. Gmail, Outlook and IMAP.</p>
  <p>
    <a href="https://github.com/Bush2021/fumi/releases/latest"><strong>Download</strong></a> ·
    <a href="README.zh-CN.md">简体中文</a>
  </p>
</div>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/thread-en-dark.png">
  <img src="assets/screenshots/thread-en-light.png" alt="Fumi's inbox with a conversation open in the reader">
</picture>

## Highlights

- **Search.** 100,000 messages in [under 0.1 seconds](internal/store/bench_test.go). Two Chinese characters are enough to find a message.
- **Dark mode.** HTML mail goes dark too. Colors are converted in OKLab, so dark red text gets lighter and stays red.
- **Offline.** Archive, move and delete without a connection. The server hears about it when you're back.
- **Sync.** Only changes are fetched. When a sync point expires, Fumi compares lists and fills the gap instead of downloading everything again.
- **Web engine.** Only HTML bodies use it. Close Fumi to the tray on Windows, and it exits.
- **Command line.** `fumi search "is:unread from:github" -json` lets scripts and AI assistants read your mail and calendars, and change nothing.

## Features

- All accounts in one view, with an inbox split into Primary, Updates, Newsletters and Other
- Gmail's keyboard shortcuts and a command palette
- Snooze, reply reminders, rules and one-click unsubscribe
- Undo send, send later, aliases, signatures and templates
- CalDAV calendars, and invitations you answer from the message

<table>
  <tr>
    <td width="50%">
        <picture>
          <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/calendar-en-dark.png">
          <img src="assets/screenshots/calendar-en-light.png" alt="The calendar in week view" width="100%">
        </picture>
    </td>
    <td width="50%"><img src="assets/screenshots/palette-en.png" alt="The command palette over the inbox" width="100%"></td>
  </tr>
</table>

## Install

Download it from [GitHub Releases](https://github.com/Bush2021/fumi/releases/latest). It updates itself from then on.

| System | File | First launch |
| --- | --- | --- |
| Windows 10 or later, x64 or Arm | Setup `.exe`, portable `.zip` | If SmartScreen warns, choose **More info**, then **Run anyway** |
| macOS 13 or later, Apple silicon | `.dmg` | In **System Settings › Privacy & Security**, choose **Open Anyway** |

The warnings appear because the builds aren't code-signed yet.

Gmail and Outlook need [an OAuth client you register](docs/sign-in.md). Gmail also works over IMAP with an [app password](https://support.google.com/accounts/answer/185833).

## Privacy

No Fumi account, no tracking. Passwords stay in Windows Credential Manager or the macOS Keychain. A portable copy keeps them encrypted in its `data` folder.

Update checks go to GitHub. Adding an account looks up your email domain in Thunderbird's server database. Remote images in messages load by default, and you can turn them off in Settings.

## Feedback

[Open an issue](https://github.com/Bush2021/fumi/issues/new/choose) for problems and ideas. Report vulnerabilities privately, as [SECURITY.md](SECURITY.md) describes.

## License

[GPL-3.0-or-later](LICENSE). Built with [MyGo](https://github.com/egoist/mygo), [go-imap](https://github.com/emersion/go-imap) and its sibling libraries by Simon Ser, and [go-sqlite3](https://github.com/ncruces/go-sqlite3).
