# patchtide

[![CI](https://github.com/saman-ab/patchtide/actions/workflows/ci.yml/badge.svg)](https://github.com/saman-ab/patchtide/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Hourly, unattended security updates for Linux servers and the language runtimes
on them: PHP, Python, Node.js, Ruby, Java, Go, Perl, .NET, Erlang and Rust.

patchtide finds the runtimes on a server, installs new releases of the branch you
use (PHP 8.3.1 to 8.3.9, not to 8.4), restarts the services that still run the old
code, and checks that they came back. If one did not, it returns to the previous
version and tells you.

```console
# patchtide check
Would install:
  libssl3 3.0.11-1~deb12u2 -> 3.0.15-1~deb12u1 [security]
  php8.3-cli 8.3.1-1 -> 8.3.9-1
  php8.3-fpm 8.3.1-1 -> 8.3.9-1
Held back:
  nodejs 20.11.0-1 -> 22.4.0-1: moves Node.js from 20 to 22
End of life: PHP 8.1 is no longer supported upstream since 2025-12-31
```

It is one static program without dependencies. It does not stay in memory: a
systemd timer (or cron) starts it every hour.

## Install

```sh
curl -fsSLO https://github.com/saman-ab/patchtide/releases/latest/download/install.sh
less install.sh
sudo sh install.sh
```

The script downloads the release for your architecture, verifies its SHA-256
checksum and starts the timer. **patchtide installs updates from the first run
on.** To look before you leap, install with `--no-start`, run
`sudo patchtide check`, and then start the timer:

```sh
sudo systemctl enable --now patchtide.timer
```

`sudo sh install.sh --uninstall` removes it again.

## What is supported

| System | Package manager | How security updates are recognised |
| --- | --- | --- |
| Debian, Ubuntu | apt | origin of the package (`*-security`) |
| Fedora, RHEL, AlmaLinux, Rocky Linux | dnf 4 and 5 | advisories in the repository |
| Alpine Linux | apk | not marked, so every update of a stable branch counts |

| Runtime comes from | Updated |
| --- | --- |
| Distribution packages | yes |
| Third-party repositories that are set up on the server (packages.sury.org, Remi, NodeSource, Adoptium, ...) | yes |
| Official archives of Go (go.dev) and Node.js (nodejs.org) below `/usr/local` or `/opt` | yes, after a SHA-256 check |
| nvm, pyenv, rbenv, asdf and other tools in home directories | no |
| Built from source | no, only listed by `patchtide scan` |
| Inside containers | no, rebuild the image instead |

Good to know:

- **Branches are never changed by default.** Going from PHP 8.1 to 8.3 or from
  Node.js 20 to 22 can break an application, so that step is yours. patchtide
  warns when a branch reaches its end of life, using
  [endoflife.date](https://endoflife.date).
- **Updating Go does not fix programs that were built with the old version.** Build
  and deploy them again.
- **Application dependencies** (Composer, npm, pip, ...) are out of scope. Use
  Dependabot, Renovate or a similar tool in your repositories.
- **Archives of Go and Node.js have to belong to root**, otherwise they are reported
  but not updated. Plain `sudo tar -x` keeps the owner from the archive; correct it
  with `chown -R root:root` or unpack with `--no-same-owner`.
- CentOS Stream publishes no advisories. Set `updates = all` in `[system]` there.

## What happens in a run

1. Refresh the package lists. A broken third-party repository is reported but does
   not block the others.
2. Select updates: every release within the branch for runtimes, security updates
   for everything else. Holds and pins of the package manager are respected.
3. Record which services are running and save the current package versions.
4. Install the updates in one transaction that may not remove packages. Changed
   configuration files are kept.
5. Find services that still run replaced files and restart them.
6. Watch the services and run your own checks.
7. If something broke, restore the old versions. The bad version is not tried
   again; the next one is.
8. Send a report. Open issues are repeated once a day, not every hour.

### Limits of the rollback

A rollback needs the old packages. On Debian and Ubuntu patchtide saves them
before the update, as long as a repository or apt's cache still has them. On the
Fedora and RHEL family it depends on the repositories, which usually keep old
versions. **Alpine has no rollback**, because its mirrors drop old versions. Data
that a new version already changed, such as a database format, is not restored.
Keep your backups.

A rollback also brings back the vulnerability that the update fixed. The update is
listed as held back in the reports until a newer version is out.

## Commands

```text
patchtide scan          list installed language runtimes and their support status
patchtide check         show what a run would install, without changing anything
patchtide run           install updates, restart services, verify, roll back on failure
patchtide history       show past updates
patchtide test-config   validate the configuration file
patchtide test-notify   send a test message to every configured destination
```

`scan`, `check` and `history` accept `-json`. `check` exits with 100 when updates
are waiting, which makes it usable in monitoring. Logs are in the journal:
`journalctl -u patchtide`.

## Configuration

The defaults work without any changes. The file `/etc/patchtide/patchtide.conf`
explains [every setting](packaging/patchtide.conf). Some common ones:

```ini
[general]
# Only at night
window = 02:00-05:00

[system]
exclude = mysql-server*

[services]
never_restart = postgresql*.service

[health]
url = http://127.0.0.1/health

[notify]
telegram_token = 123456:ABC...
telegram_chat = 987654321
```

Reports can go to Telegram, Slack, Discord or any webhook. `HTTPS_PROXY` is
honoured; set it with `systemctl edit patchtide.service`.

Change the interval with `systemctl edit patchtide.timer`:

```ini
[Timer]
OnCalendar=
OnCalendar=*:0/15
```

## Compared to other tools

[unattended-upgrades](https://github.com/mvo5/unattended-upgrades) and dnf-automatic
are mature and a good choice if security updates of your distribution are all you
need. [needrestart](https://github.com/liske/needrestart) finds outdated services.
patchtide borrows ideas from all of them and adds:

- updates from third-party runtime repositories, which carry no security marks,
  while staying on the branch in use
- Go and Node.js from the official archives
- a health check with rollback after each update
- one tool and one configuration for Debian, Fedora, RHEL and Alpine families

You can run it next to them. They share the package manager's lock. An update that
the other tool installs first gets no health check from patchtide, though.

## Security

patchtide runs as root, so it is kept small: Go standard library only, no shell
except for commands from your configuration, no telemetry and no self-update. It
refuses a configuration file or runtime that others than root can change. The
only hosts it contacts are your package repositories, endoflife.date, go.dev and
nodejs.org (if such an installation exists) and your notification services.

Release archives carry a signed build provenance:

```sh
gh attestation verify patchtide_linux_amd64.tar.gz --repo saman-ab/patchtide
```

Please report vulnerabilities as described in [SECURITY.md](SECURITY.md).

## Contributing

Bug reports and pull requests are welcome, see [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE)
