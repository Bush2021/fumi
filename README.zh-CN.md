<div align="center">
  <img src="resources/icon.png" width="88" alt="Fumi">
  <h1>Fumi</h1>
  <p>Windows 和 macOS 上的原生邮件客户端，支持 Gmail、Outlook 和 IMAP。</p>
  <p>
    <a href="https://github.com/Bush2021/fumi/releases/latest"><strong>下载</strong></a> ·
    <a href="README.md">English</a>
  </p>
</div>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/thread-zh-dark.png">
  <img src="assets/screenshots/thread-zh-light.png" alt="Fumi 的收件箱，阅读区打开了一个会话">
</picture>

## 亮点

- **搜索**：十万封邮件，查一次[不到 0.1 秒](internal/store/bench_test.go)。中文只搜两个字也找得准。
- **深色模式**：HTML 邮件的正文也会变深。配色在 OKLab 里换算，深红的字会变亮，但还是红的。
- **离线**：断网时照样归档、移动、删除，联网后补发给服务器。
- **同步**：只取有变化的邮件。同步记录过期了，就对照两边的列表补上缺的，不从头下载。
- **网页引擎**：只用来显示 HTML 正文。在 Windows 上关到托盘，引擎随之退出。
- **命令行**：`fumi search "is:unread from:github" -json`，脚本和 AI 助手可以查邮件和日历，但什么都改不了。

## 功能

- 所有账户合并显示，收件箱自动分成重要、通知、订阅和其他
- Gmail 快捷键和命令面板
- 稍后处理、回复提醒、规则、一键退订
- 撤销发送、定时发送、别名、签名和模板
- CalDAV 日历，在邮件里直接答复会议邀请

<table>
  <tr>
    <td width="50%">
        <picture>
          <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/calendar-zh-dark.png">
          <img src="assets/screenshots/calendar-zh-light.png" alt="周视图的日历" width="100%">
        </picture>
    </td>
    <td width="50%"><img src="assets/screenshots/palette-zh.png" alt="收件箱上方的命令面板" width="100%"></td>
  </tr>
</table>

## 安装

从 [GitHub Releases](https://github.com/Bush2021/fumi/releases/latest) 下载，之后会自动更新。

| 系统 | 文件 | 首次打开 |
| --- | --- | --- |
| Windows 10 及以上，x64 或 Arm | 安装程序 `.exe`，便携版 `.zip` | SmartScreen 提示时点「更多信息」，再点「仍要运行」 |
| macOS 13 及以上，Apple 芯片 | `.dmg` | 在 **系统设置 › 隐私与安全性** 里点「仍要打开」 |

首次打开会被拦下，是因为安装包还没有代码签名。

添加 Gmail 或 Outlook 前，要先[注册自己的 OAuth 客户端](docs/sign-in.zh-CN.md)。Gmail 也可以用[应用专用密码](https://support.google.com/accounts/answer/185833)按 IMAP 添加。

## 隐私

没有 Fumi 账户，也没有统计。密码存在 Windows 凭据管理器或 macOS 钥匙串里，便携版则加密存在 `data` 文件夹里。

检查更新会连接 GitHub。添加账户时，会拿邮箱域名去 Thunderbird 的配置库查服务器。邮件里的远程图片默认加载，可以在设置里关掉。

## 反馈

问题和建议请[提交 issue](https://github.com/Bush2021/fumi/issues/new/choose)，安全漏洞请按 [SECURITY.md](SECURITY.md) 私下报告。

## 许可证

[GPL-3.0-or-later](LICENSE)。界面基于 [MyGo](https://github.com/egoist/mygo)，邮件协议基于 Simon Ser 的 [go-imap](https://github.com/emersion/go-imap) 等库，本地数据库是 [go-sqlite3](https://github.com/ncruces/go-sqlite3)。
