# Zeitspur

Zeitspur is a privacy-friendly local Linux application for automatically tracking working activity and managing whether individual workdays have already been booked in a company time-tracking system.

It is distributed as a single Go binary containing the complete web UI.
## Features

- Runs automatically in the background as a systemd user service.
- Detects user activity and inactivity using GNOME/Mutter or freedesktop D-Bus.
- Calculates likely working periods and pauses for each day.
- Provides local day, week, and month views.
- Allows each day to be marked as booked or not booked.
- Supports a manually maintained Booking Day.
- Allows manual booking-period closure with immutable snapshots.
- Stores all data locally in SQLite.

## Privacy model

Zeitspur is intentionally not a keylogger or activity monitor.

It **never** stores:

- pressed keys
- key codes
- typed text
- clipboard content
- active window titles
- application names
- document names
- browser URLs
- screenshots

Only high-level state transitions and timestamps are stored:
`active`, `idle`, `locked`, `unlocked`, `suspend`, `resume`, and `provider_error`.

The activity collector only knows whether the user is active, idle, locked, suspended, or unavailable.

## Architecture

```text
zeitspur/
├── cmd/zeitspur/          CLI entry point
├── internal/
│   ├── activity/          activity detection engine and providers
│   ├── booking/           day booking state and Booking Day
│   ├── closure/           booking-period closure and snapshots
│   ├── config/            TOML configuration
│   ├── copilot/           GitHub Copilot credit tracking and alerts
│   ├── database/          SQLite connection and embedded migrations
│   ├── systemd/           user service installation
│   ├── timeline/          working-time calculations
│   ├── i18n/              German/English translation catalog
│   ├── clock/             testable clock abstraction
│   └── timeutil/          small time-formatting helpers
├── web/                   embedded HTML templates, CSS, and HTMX
├── scripts/               architectural import-boundary check
├── go.mod
├── Makefile
├── config.example.toml
└── README.md
```

- Go 1.26+
- `net/http` with the `chi` router
- Server-rendered HTML with `html/template`
- HTMX for interactive UI actions
- SQLite via `modernc.org/sqlite` (pure Go, no CGO)
- D-Bus GNOME/Mutter and freedesktop providers

## Build

```bash
make build
```

This produces `zeitspur` with version injection:

```bash
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=<version>" -o zeitspur ./cmd/zeitspur
```

## Install from release

Pre-built Linux binaries are available on the [releases page](https://github.com/smeir/Zeitspur/releases).

For `amd64`:

```bash
cd /tmp
curl -LO https://github.com/smeir/Zeitspur/releases/latest/download/zeitspur-linux-amd64.tar.gz
tar -xzf zeitspur-linux-amd64.tar.gz
chmod +x zeitspur
./zeitspur install
```

Replace `amd64` with `arm64` for ARM systems.

## Install or upgrade

Once you have the `zeitspur` binary, run:

```bash
./zeitspur install
```

This will:

1. Stop any already running `zeitspur` instance (for upgrades).
2. Copy the binary to `~/.local/bin/zeitspur`.
3. Write a systemd user unit to `~/.config/systemd/user/zeitspur.service`.
4. Run `systemctl --user daemon-reload`.
5. Enable and start the service.

No root privileges are required. The same command upgrades an existing installation to a new binary.

```bash
systemctl --user status zeitspur
journalctl --user -u zeitspur -f
```

To remove the service without deleting user data:

```bash
zeitspur uninstall
```

## Usage

```bash
zeitspur serve     # start activity collection and the local web server
zeitspur status    # print current state and today's tracked time
zeitspur open      # open the local web UI in the default browser
zeitspur install   # install and enable the systemd user service
zeitspur uninstall # disable and remove the systemd user service
zeitspur version   # print the binary version
```

The web UI listens on `127.0.0.1:8787` by default.

## Configuration

Copy `config.example.toml` to `~/.config/zeitspur/config.toml`:

```bash
mkdir -p ~/.config/zeitspur
cp config.example.toml ~/.config/zeitspur/config.toml
```

Available settings:

```toml
[activity]
mode = "idle_and_lock" # "idle_and_lock" or "lock_only"; suspend always counts as a pause
poll_interval = "5s"
idle_threshold = "5m"

[server]
listen_address = "127.0.0.1:8787"

[app]
timezone = "local" # or an IANA timezone such as "Europe/Berlin"
language = "de"    # "de" or "en"
today_weekdays = ["mon", "tue", "wed", "thu", "fri"] # Today view week chart days
```

`idle_and_lock` tracks pauses from idle time, screen lock, and suspend. `lock_only` ignores idle time and tracks pauses only from screen lock and suspend.

Durations need a unit (`30s`, `5m`, `1h`). The service refuses to start with an invalid value and logs the reason.

Changes to `listen_address`, `timezone`, and all `activity` and `copilot` settings require a service restart to take full effect. Only `copilot.display_unit` applies to the web UI immediately.

While the UI listens on a loopback address, it only answers requests for `localhost`, `*.localhost`, or a loopback IP. A reverse proxy in front of it must send one of these as the `Host` header.

## Data location

```text
~/.config/zeitspur/config.toml
~/.local/share/zeitspur/zeitspur.db
```

To back up your data, copy those two paths. The database uses SQLite WAL mode, so you may also see:

```text
zeitspur.db-wal
zeitspur.db-shm
```

## Troubleshooting

### D-Bus / GNOME

If the status shows `unknown`, Zeitspur could not connect to the session D-Bus or no supported desktop provider was available. Check that:

- You are running inside a graphical session that exposes `org.gnome.Mutter.IdleMonitor`, `org.freedesktop.ScreenSaver`, or `org.kde.screensaver`.
- The `DBUS_SESSION_BUS_ADDRESS` environment variable is set.
- `d-feet` or `busctl --user` can see the relevant D-Bus service.

If no supported provider is available, the collector records a `provider_error` event and tries again on every poll. Screen locks are read from logind (`loginctl show-session <id> -p LockedHint`).

### Service fails to start

```bash
systemctl --user status zeitspur
journalctl --user -u zeitspur -f
```

Common causes:

- The binary was moved or deleted after installation.
- The graphical session target was not reached yet.
- Another `zeitspur serve` process is already running (a lock on `zeitspur.db.pid` protects the database; the file itself may stay behind and is harmless).

## Development

```bash
make deps    # download dependencies
make build   # build the binary
make test    # run tests
make lint    # run go vet and go fmt
make run     # build and run serve
```

## Attribution

- **Init Prompt:** designed with GPT 5.5
- **Implementation:** Kimi 2.7 Code
- **Code review:** Opus 4.8 + GPT 5.5

## License

MIT License. See [LICENSE](LICENSE).
