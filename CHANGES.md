# Changes

## 0.4.1 (December 9, 2026)

- The number of new messages now sits in the upper left corner of the icon, where Cinnamon and
  other panels show their own badges, and it takes its color from your desktop. On Cinnamon it uses
  the badge color of the theme chosen under Themes → Desktop, on GNOME and KDE the accent color you
  chose, and blue everywhere else. When you switch themes, the icon changes with them.
- Warnings moved to the lower right corner, so the number of new messages and a warning can now show
  at the same time. Before, the number hid the warning.
- When a mail server cannot be reached, Libre Mail Tray now waits longer and longer between tries:
  a few seconds, then two minutes, five minutes and half an hour, and then once an hour. Before, it
  kept trying every five minutes for as long as the problem lasted.
- After a whole day without success, Libre Mail Tray stops trying for that account, and the warning
  on the icon turns red. Check for mail now in the tray menu tries once more, and restarting Libre
  Mail Tray starts a new day of tries. A wrong password, which is never retried automatically, also
  shows a red warning now, so red always means that Libre Mail Tray has stopped trying and needs
  you, while amber means it is still trying.
- A short outage now has to last more than three minutes, instead of two, before a warning appears.

## 0.4.0 (December 9, 2026)

- When a mail server answers that an account is temporarily unavailable, as mail servers do during
  maintenance, Libre Mail Tray no longer treats this like a wrong password. It keeps trying and
  connects again as soon as the server is back, and a warning appears only if the problem lasts more
  than two minutes. Before, it stopped trying and showed "login not accepted" until it was restarted.
- A login refusal whose reason the server does not explain is now retried every half hour instead of
  never. A plainly wrong password is still not retried, because repeated failed logins can lock an
  account.
- While an account cannot be reached, its earlier count no longer stays on the icon, because that
  count may no longer be true.
- Libre Mail Tray can now keep itself up to date. Once a day it asks the place it was downloaded from
  whether a newer version exists, then downloads, builds and installs it, and a notification tells
  you. This is on by default and can be turned off under Updates in Settings, which also has a Check
  for updates button and lists what changed after an update.
- With automatic updates turned off, account warnings suggest checking for updates, because a newer
  version may fix the problem.
- The log file now stays small during long runs, and the menu entry works even when the path to your
  home folder contains a space.

## 0.3.1 (December 8, 2026)

The first version published on GitHub.

- After you change what a second click does, the tray menu shows the new wording at once instead of
  keeping the old one until the mail program is closed.
- Choosing Undo at the very moment the two-minute undo period ends no longer loses the restored
  account's saved password.
- Removing or updating Libre Mail Tray now waits until the running copy has stopped, so it cannot
  write its state file again after the removal.
- The README now covers installing, updating and removing Libre Mail Tray, and a license (MIT) and a
  list of the libraries it uses were added.

## 0.3.0 (December 8, 2026)

- A third choice for what clicking the icon does while your mail program is open: it can minimize
  the program, and the next click restores it. The program keeps running, and its button stays in
  your panel. Find it in Settings under Mail program, next to Closes it and Brings it to the front.

## 0.2.0 (December 8, 2026)

- Adding an account now starts with only your email address and password. Libre Mail Tray looks up
  the server settings the way Thunderbird does: first your mail provider's own setup file
  (autoconfig), then the setup file of the server that receives your mail, then your domain's DNS
  records, and finally common server names such as imap.example.com. It then logs in once to check
  the settings before you save them.
- If the settings cannot be found, or you want to change them, Set up manually (or Change settings)
  shows the server fields as before.
- The lookup uses only encrypted HTTPS connections, never sends your password anywhere except to your
  own mail server, and does not ask any outside service such as Mozilla's provider list.

## 0.1.0 (December 7, 2026)

The first version.

- An envelope in the system tray shows the number of new messages across all your IMAP accounts.
- Each account has its own read-only connection. The inbox is watched with IMAP IDLE, and other
  folders you choose are checked about once a minute.
- The number counts mail that arrived since you last clicked the icon, or all unread mail.
- A notification shows the sender and subject and can stay on screen until you click it.
- Clicking the icon opens your mail program, and clicking it again closes it (or brings it to the
  front, if you prefer).
- Settings opens in your web browser: accounts with Test connection, folders to watch, the count,
  notifications, the mail program and start at login. Removing an account can be undone.
- Passwords are kept in the system's password store.
- Problems are explained in plain words, with the server's own words underneath.
