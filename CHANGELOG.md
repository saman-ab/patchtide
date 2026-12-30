# Changelog

This project follows [semantic versioning](https://semver.org).

## 0.1.0 - 2026-12-30

First release.

- Updates PHP, Python, Node.js, Ruby, Java, Go, Perl, .NET, Erlang and Rust packages
  within the installed release branch, and all other packages for security updates
- Supports apt, dnf 4 and 5, and apk
- Updates Go and Node.js installations from the official archives
- Restarts services that still run replaced code
- Checks services, commands and URLs after an update and rolls back on failure
- Warns about branches that reached their end of life
- Reports to Telegram, Slack, Discord and webhooks
