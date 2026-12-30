# Security policy

Please do not open a public issue for a vulnerability. Use
[private vulnerability reporting](https://github.com/saman-ab/patchtide/security/advisories/new)
instead and include the version, the distribution and the steps to reproduce it.

Fixes are released for the latest version only.

## Trust model

- patchtide trusts root, the package manager and the repositories configured in it.
  Package signatures are verified by apt, dnf or apk.
- Archives from go.dev and nodejs.org are verified with the SHA-256 checksums that
  the same sites publish over HTTPS. This protects against damaged downloads and
  outdated mirrors, not against a compromised site.
- The configuration file can contain commands. It is refused if anyone but root can
  change it.
- patchtide does not follow runtimes into home directories, because root must not run
  or replace files that a user controls.
