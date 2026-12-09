# Libre Mail Tray

Libre Mail Tray puts an envelope in your system tray and shows on it how many new messages are
waiting in your mailboxes. It works with any mail account that offers IMAP, and it does not depend
on any particular mail program: it keeps its own connection to each account, so it counts your mail
whether your mail program is open or closed.

![The Libre Mail Tray envelope in a desktop panel, showing a red badge with the number 3](screenshots/tray-icon.png)

Clicking the icon opens your mail program. What a second click does while the program is open is
your choice: it can close the program the same way its own close button would, bring it to the
front, or minimize it so that the next click restores it.

This page is for people who want to install and use Libre Mail Tray on Linux. It runs on Linux
only for now; Windows and macOS are planned.

## What it does

- **Counts new mail across all your accounts.** The number on the icon is the total. Right-click the
  icon to see how many messages are waiting in each account. The number sits in the upper left
  corner, where many panels show their own badges, and it takes its color from your desktop: on
  Cinnamon the badge color of the Desktop theme, on GNOME and KDE the accent color, and blue
  everywhere else. Warnings appear in the lower right corner, so both can show at the same time.
- **Learns about new mail at once.** It uses IMAP IDLE, the same feature mail programs use, so the
  server tells it about a new message as soon as it arrives. Extra folders that you choose to watch
  are checked about once a minute.
- **Never changes your mail.** It opens every folder read-only. It never marks a message as read,
  and it never moves or deletes anything, so your mail program and your phone see everything exactly
  as before.
- **Counts the way you choose.** By default the number shows mail that arrived since you last clicked
  the icon, so messages you decide to leave unread do not keep a number in your tray. You can switch
  it to count all unread mail instead.
- **Shows a notification that waits for you.** When new mail arrives, a notification shows the sender
  and subject and stays on screen until you click it. Both of these can be turned off.
- **Finds your server settings for you.** To add an account, you enter your email address and
  password, and Libre Mail Tray looks up the server settings the way Thunderbird does. You can also
  enter them yourself.
- **Explains problems in plain words.** If a password is wrong, a server name is mistyped, a security
  certificate cannot be verified, or the server refuses because too many programs are connected to
  the mailbox, Settings says so and suggests what to do. A wrong password is not retried
  automatically, because repeated failed logins can lock an account. When the mail server itself is
  unavailable, Libre Mail Tray keeps trying, first after a few seconds and then less and less often,
  up to once an hour, and connects again once the server is back. If a whole day passes without
  success, it stops trying and the warning on the icon turns from amber to red. A red warning always
  means that Libre Mail Tray has stopped trying and needs you; Check for mail now in the tray menu tries again.
- **Keeps itself up to date.** Once a day it checks for a newer version and installs it, and a
  notification tells you when that has happened. You can turn this off in Settings.

## Before you begin

- **A Linux desktop with a system tray.** Cinnamon, KDE Plasma, Xfce, MATE and Ubuntu's desktop all
  have one. Plain GNOME (on Fedora, for example) shows tray icons only after you install the
  "AppIndicator and KStatusNotifierItem Support" extension.
- **A password store that follows the Secret Service standard.** GNOME Keyring and KWallet, which
  most desktops include, both do, and so does KeePassXC when its Secret Service option is turned on.
- **Go 1.24.4 or newer and Git**, to build the program. On Debian 13, the `golang-go` package is new
  enough. Some older systems, such as Ubuntu 24.04, ship an older Go; there, install Go from
  [go.dev/doc/install](https://go.dev/doc/install).

Libre Mail Tray is developed and used on Debian 13 with Cinnamon on X11. Bringing the mail program
to the front and minimizing it rely on X11 window handling and have not been tested on Wayland.

## Install it

On Debian 13, install Go and Git with this command (other systems use their own package manager):

```bash
sudo apt install golang-go git
```

Download Libre Mail Tray, then build it and install it into your home folder. Keep the
`LibreMailTray` folder afterwards: automatic updates are built from it.

```bash
git clone https://github.com/rjc3rd/LibreMailTray.git
cd LibreMailTray
packaging/build.sh
packaging/install-home.sh
```

The build runs the program's tests first, which takes less than a minute. The install puts the
program in `~/.local/bin` and adds it to your applications menu; it needs no administrator password.

Start **Libre Mail Tray** from your applications menu. The envelope appears in your tray, and the
first time, Settings opens in your web browser so you can add your mail accounts. To have it start
by itself, tick **Start Libre Mail Tray when I log in** in Settings.

## Settings

To open Settings, right-click the envelope and choose **Settings…**. The page opens in your web
browser. It is served only to your own computer, and its link changes every time Libre Mail Tray
starts, so no other computer or website can open or change it.

To add an account, choose **Add an account**, enter your email address and password, and choose
**Continue**. Libre Mail Tray looks up the server settings, logs in once to check them, and shows
what it found before you save. If it cannot find them, or you want to change them, the server name,
port, security setting and user name can be entered by hand; your mail provider's help pages list
them.

Your passwords are kept in your system's password store, never in a file. The other settings are in
`~/.config/libre-mail-tray/settings.json`.

## What it connects to

Libre Mail Tray connects only to your own mail servers and, while you add an account, to the places
where mail providers publish their server settings: the provider's own setup file over HTTPS, the
domain's DNS records, and common server names such as imap.example.com. It does not ask any outside
directory (such as Mozilla's list of providers), and it sends no usage data.

While automatic updates are on, Libre Mail Tray also asks the place you downloaded it from (the
`origin` of your `LibreMailTray` folder, normally github.com) once a day whether a newer version
exists. It uses Git for this, exactly as `git ls-remote` would, and sends nothing about you or your
accounts. When a newer version exists, it is downloaded with Git, and building it may download
libraries through Go's module proxy, as the first build did. With automatic updates off, nothing is
checked until you click **Check for updates** in Settings.

It uses one connection to each account, in addition to the connections your mail program and phone
use. Mail servers limit how many connections one mailbox may have open at once, usually to about
ten, so this is rarely a problem. If a server does refuse, Settings says so in plain words, and Libre
Mail Tray tries again a few minutes later.

## Update it

Libre Mail Tray updates itself. Once a day it checks for a newer version, and when it finds one, it
downloads it into your `LibreMailTray` folder, builds it, installs it and restarts. A notification
tells you when this has happened, and Settings lists what changed. If the Settings page is open, the
update waits until you have closed it, so nothing you are typing is lost. Your accounts and settings
are always kept.

You can turn automatic updates off under **Updates** in Settings. The **Check for updates** button
there checks at once, and when a newer version exists, **Install version …** installs it.

Automatic updates need the folder you installed from, so do not delete or move it. They also leave the
folder alone if you have changed its files yourself. In those cases, or to update by hand, run these
commands in the `LibreMailTray` folder:

```bash
git pull
packaging/build.sh
packaging/install-home.sh
```

If Libre Mail Tray is running, the install restarts it.

## Remove it

To remove Libre Mail Tray, run this from the `LibreMailTray` folder:

```bash
packaging/uninstall-home.sh
```

It keeps your settings and saved passwords, so a later install picks up where you left off. To remove
those as well, add `--purge` to the command.

## License

Libre Mail Tray is free software under the MIT License; see [LICENSE](LICENSE). The libraries it is
built with are listed in [THIRD-PARTY-NOTICES.md](THIRD-PARTY-NOTICES.md).
