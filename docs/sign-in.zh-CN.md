# 登录 Gmail 和 Outlook

Google 和 Microsoft 只允许在它们那里注册过 OAuth 客户端的应用登录。Fumi 暂时没有自己的客户端，需要你注册一个，填到 **设置 › Gmail 和 Microsoft 登录** 里。已经登录的账户继续用登录时的客户端。

## Gmail

1. 在 [Google Cloud](https://console.cloud.google.com/) 新建项目，启用 Gmail API；要用日历的话，再启用 CalDAV API。
2. 在 **Google Auth Platform** 里配置同意屏幕，用户类型选 External（外部），再到 **Audience** 页点 **Publish app**（发布应用）。应用处于测试状态时，Google 每 7 天就会让你重新登录一次。
3. 新建类型为「桌面应用」的 OAuth 客户端，把客户端 ID 和客户端密钥填进 Fumi。

登录时 Google 会提示应用未经验证，指的就是你刚注册的这个。点「高级」，再选择继续前往。

不想注册客户端的话，可以用[应用专用密码](https://support.google.com/accounts/answer/185833)把 Gmail 添加为 IMAP 账户。

## Outlook.com 和 Microsoft 365

1. 在 [Microsoft Entra](https://entra.microsoft.com/) 注册应用，账户类型选「任何组织目录中的账户和个人 Microsoft 帐户」。
2. 添加平台「移动和桌面应用程序」，重定向 URI 填 `http://localhost`。
3. 把「应用程序(客户端) ID」填进 Fumi。

工作或学校账户可能需要管理员批准这个应用。
