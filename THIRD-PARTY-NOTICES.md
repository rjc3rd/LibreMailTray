# Third-party notices

Libre Mail Tray is built with the Go standard library and the libraries below. Each one is used under
its own license, and the full license text is included in each library's source code at the address
given.

| Library | Used for | License |
| --- | --- | --- |
| [fyne.io/systray](https://github.com/fyne-io/systray) | The tray icon and its menu | Apache License 2.0 |
| [github.com/emersion/go-imap](https://github.com/emersion/go-imap) | Talking to IMAP mail servers | MIT |
| [github.com/emersion/go-sasl](https://github.com/emersion/go-sasl) | Logging in to mail servers | MIT |
| [github.com/godbus/dbus](https://github.com/godbus/dbus) | Notifications and the tray on Linux | BSD 2-Clause |
| [github.com/jezek/xgb](https://github.com/jezek/xgb) | Closing, raising and minimizing the mail program's windows | BSD 3-Clause |
| [github.com/zalando/go-keyring](https://github.com/zalando/go-keyring) | Keeping passwords in the system's password store | MIT |
| [golang.org/x/image](https://pkg.go.dev/golang.org/x/image) | Drawing the icon's number | BSD 3-Clause |
| [golang.org/x/text](https://pkg.go.dev/golang.org/x/text) | Reading message headers in other character sets | BSD 3-Clause |
| [Go](https://go.dev) standard library | Everything else | BSD 3-Clause |

The exact versions are listed in `go.mod`.
