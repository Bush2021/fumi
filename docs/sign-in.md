# Signing in to Gmail and Outlook

Google and Microsoft let an app sign in only with an OAuth client registered with them. Fumi has none of its own yet, so register one and enter it in **Settings › Gmail and Microsoft sign-in**. Accounts that already signed in keep the client they signed in with.

## Gmail

1. In [Google Cloud](https://console.cloud.google.com/), create a project and enable the Gmail API, and the CalDAV API for the calendars.
2. Under **Google Auth Platform**, set up the consent screen for external users, then choose **Publish app** under **Audience**. While the app is in testing, Google signs you out every 7 days.
3. Create an OAuth client of type **Desktop app**, and enter its client ID and client secret in Fumi.

When you sign in, Google warns that it hasn't verified the app, which is the one you just registered. Choose **Advanced**, then go on to it.

Without a client, add Gmail as an IMAP account with an [app password](https://support.google.com/accounts/answer/185833).

## Outlook.com and Microsoft 365

1. In [Microsoft Entra](https://entra.microsoft.com/), register an application for accounts in any organizational directory and personal Microsoft accounts.
2. Add the platform **Mobile and desktop applications** with the redirect URI `http://localhost`.
3. Enter its **Application (client) ID** in Fumi.

A work or school account may need its administrator to allow the application.
