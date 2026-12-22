# Security policy

connect-backup reads your Amazon Connect configuration with your AWS credentials and writes it to files or S3, and
it can restore that configuration, users included. A backup holds Connect user data (names, emails, routing and
hierarchy assignments), so security reports are welcome and taken seriously.

## Reporting a vulnerability

**Report privately**, through GitHub's private vulnerability reporting:
[Report a vulnerability](https://github.com/sethkor/connect-backup/security/advisories/new) (the repo's **Security**
tab, **Report a vulnerability**). Please don't open a public issue or pull request for one.

Include what you can: the version (`connect-backup --version`, or the release the Lambda was built from), whether it
was the command line or the Lambda, the steps to reproduce, and what an attacker gains (for example: backup data
written somewhere it shouldn't be, or readable by someone it shouldn't be, a restore that changes something other
than what was asked, or more AWS permissions used than the README's IAM policy needs). Leave out real credentials,
account IDs, instance IDs, bucket names and any data from a backup.

## What to expect

- **Supported:** the latest release only. Fixes go into a new release; older ones aren't patched.
- **Best effort, no SLA.** connect-backup is maintained in spare time. You'll get an acknowledgement when the report is
  read, and the advisory is published with the fixed release, crediting you unless you'd rather not be named.
- **Sponsoring buys no priority.** Every report is handled the same way.

## Scope

In scope: the connect-backup code, the Lambda and its SAM template, the release binaries, the Homebrew cask, the
Scoop and winget manifests, and this repository's workflows.

Out of scope: Amazon Connect, S3 and the AWS SDKs (report those to AWS), and the permissions of the credentials or
role you run it with.
