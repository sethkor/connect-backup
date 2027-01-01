# connect-backup

[![CI](https://github.com/sethkor/connect-backup/actions/workflows/ci.yml/badge.svg)](https://github.com/sethkor/connect-backup/actions/workflows/ci.yml)
[![CodeQL](https://github.com/sethkor/connect-backup/actions/workflows/codeql.yml/badge.svg)](https://github.com/sethkor/connect-backup/actions/workflows/codeql.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/sethkor/connect-backup/badge)](https://scorecard.dev/viewer/?uri=github.com/sethkor/connect-backup)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/18185/badge)](https://www.bestpractices.dev/projects/18185)
[![Go Reference](https://pkg.go.dev/badge/github.com/sethkor/connect-backup.svg)](https://pkg.go.dev/github.com/sethkor/connect-backup)
[![Release](https://img.shields.io/github/v/release/sethkor/connect-backup)](https://github.com/sethkor/connect-backup/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

A tool to back up and restore Amazon Connect instances. A backup goes to a folder, to S3 or to stdout.

**Upgrading?** A new version can need more IAM permissions, or change an option your scripts use: see
[what to change for each version](docs/upgrading.md).

| Guide | What's in it |
|---|---|
| [Backing up](docs/backing-up.md) | Everything a backup holds, its folders and file names, what happens when something fails |
| [Restoring](docs/restoring.md) | One object or a whole backup, into the same instance or another, and how each type is restored |
| [Lambda](docs/lambda.md) | Scheduled backups, deployed with AWS SAM |
| [IAM policy](docs/iam-policy.md) | The permissions a backup and each kind of restore need |
| [Upgrading](docs/upgrading.md) | What to change for each version |
| [FAQ](docs/faq.md) | The Connect console's exports, CloudFormation, saved flows, dynamic IDs |
| [Agent skill](skills/connect-backup/SKILL.md) | One page for AI coding tools: the commands, and what to check before a restore ([installing it](#using-connect-backup-with-ai-tools)) |

## Install
**Mac or Linux** (amd64 or arm64), with [Homebrew](https://brew.sh/):

```
brew update
brew trust --cask sethkor/tap/connect-backup
brew install --cask sethkor/tap/connect-backup
```

`brew trust` is needed because Homebrew loads a cask from outside its own taps only once you trust it (this trusts one
cask; `--tap sethkor/tap` trusts the whole tap). The macOS binary isn't notarised, so the cask clears its quarantine
flag. Installed it before as a formula? Trust the cask and the next `brew update` moves it over; if that has already run
without the trust, `brew uninstall connect-backup` and install the cask.

**Windows** (amd64, 386 or arm64), with [Scoop](https://scoop.sh/):

```
scoop bucket add sethkor https://github.com/sethkor/homebrew-tap
scoop install sethkor/connect-backup
```

Or, once Microsoft has accepted the package, with [winget](https://learn.microsoft.com/windows/package-manager/):
`winget install sethkor.connect-backup`. The Windows binary isn't code-signed: a zip downloaded in a browser may get a
SmartScreen prompt, which Scoop's install doesn't.

**Anything else:** the [releases](https://github.com/sethkor/connect-backup/releases) have binaries for macOS (amd64,
arm64), Linux (amd64, arm64, 386, arm v6 and v7) and Windows (amd64, 386, arm64). Ask if you'd like another.

**To upgrade**, read [what to change](docs/upgrading.md) first, then:

| Installed with | Command |
|---|---|
| Homebrew | `brew upgrade --cask connect-backup` |
| Scoop | `scoop update connect-backup` |
| winget | `winget upgrade sethkor.connect-backup` |

### Verifying a download

Each release made by the release workflow (the one after v0.2.5 on) has `checksums.txt` (SHA-256 of every archive)
and a signed build provenance attestation, made by the release workflow on `master`. To check an archive, with the
[GitHub CLI](https://cli.github.com/):

```
sha256sum --ignore-missing -c checksums.txt        # macOS: shasum -a 256 --ignore-missing -c checksums.txt
gh attestation verify connect-backup_1.2.3_Linux_amd64.tar.gz --repo sethkor/connect-backup \
  --signer-workflow sethkor/connect-backup/.github/workflows/release.yml --source-ref refs/heads/master
```

The same attestation is attached to the release as `connect-backup.sigstore.json`, for checking offline with
`gh attestation verify --bundle connect-backup.sigstore.json …`.

## Quick start
With AWS credentials set up as for the AWS CLI, and [a role that may read your instance](docs/iam-policy.md):

```
# Back up an instance to a folder that exists, or to S3
connect-backup --instance <instance-id> backup --file ./backups
connect-backup --instance <instance-id> backup --s3 s3://my-bucket/backups

# Or print it, one JSON object per line, for a script
connect-backup --instance <instance-id> backup --ndjson

# See what restoring one flow would change, then restore it
connect-backup --instance <instance-id> restore --type flows --dry-run ./backups/<instance-id>/flows/Sales.json
connect-backup --instance <instance-id> restore --type flows ./backups/<instance-id>/flows/Sales.json

# See what restoring a whole backup into another instance would change
connect-backup --instance <other-id> restore --all --dry-run s3://my-bucket/backups/<instance-id>
```

Without `--instance`, `backup` backs up every instance in the account and Region. `--profile` and `--region` choose the
AWS profile and Region. The other command, `rename-flows`, prefixes the names of Connect's
demo flows so they sort last ([more](docs/faq.md#renaming-all-the-contact-flows)). `--quiet` prints only
warnings and errors, and `--verbose` a line for each item ([Output](docs/backing-up.md#output)).

`connect-backup --help` lists the commands, and `connect-backup backup --help` (or `restore --help`, or
`rename-flows --help`) every option of one.

## What it backs up and restores
| | Backed up | Restored |
|---|---|---|
| Flows, flow modules, their versions and aliases | Yes (published flows only) | Yes |
| Queues, quick connects, routing profiles, hours of operation | Yes | Yes |
| Users (never passwords), user hierarchy, agent statuses, security profiles | Yes | Yes (Connect's own agent statuses are left alone) |
| Prompts, with their audio | Yes | Yes; new audio only from a backup in S3 |
| Task templates, views, predefined attributes | Yes | Yes; a view's newest content, not its versions |
| Rules, evaluation forms, custom and default vocabularies | Yes | Yes |
| Phone numbers | Yes | Description, flow and tags; never claims or releases a number |
| Email addresses | Yes | Yes, but not the flow for their mail; making one needs its email domain set up |
| Traffic distribution groups | Yes | Their distribution and agents, with `--type` only, not `--all`; never makes a group |
| Cross-region routing | Yes | No |
| Custom metrics, test cases, extraction definitions | Yes | Yes; never runs a test case, whose phone numbers must be the instance's |
| Workspaces, with their pages, images and assignments | Yes | Yes |
| Data tables | Yes | Their definitions; their values only with `--data-table-values` |
| Notifications | Yes | With `--type` only, not `--all`; never one that has expired |
| Lambda functions, Lex bots, instance attributes | Yes | Into the instance they came from |
| The Lex V2 bots' own definitions | With `--lex-bots` | As [a new bot](docs/restoring.md#how-do-i-restore-a-lex-v2-bots-definition), with `--type` only, not `--all` |
| Storage configs, approved origins, security keys, integrations, authentication profiles, attached files | Yes | Yes |

The detail for each is in [Backing up](docs/backing-up.md) and [Restoring](docs/restoring.md). A backup holds user
records (names, emails), so keep it somewhere private.

A restore overwrites the object it finds: try it with `--dry-run` first. Restoring into another instance than the one
the backup came from matches objects by name, and needs `--into-another-instance`
([how](docs/restoring.md#restoring-to-another-connect-instance)).

## Tested with
- **Every pull request:** the unit tests, against fakes, on Linux, macOS and Windows.
- **Each merge that changes the code, before it can be released:** backups of real Amazon Connect instances to S3, and
  restores of single objects in place, and of a flow and a whole backup into a second instance. Both use SAML for
  their users ([what the tests cover](CONTRIBUTING.md#integration-tests-against-connect)).
- **Not in those runs:** traffic distribution groups and the rest of Connect Global Resiliency, phone numbers most of the
  time, and instances whose users are managed in Connect or an existing directory. Those rest on the unit tests.

## Lambda
To back up on a schedule, deploy the Lambda in this repository with [AWS SAM](https://aws.amazon.com/serverless/sam/):
[Running backups as a Lambda](docs/lambda.md).

## IAM Policy
A backup only reads from Connect and Lex, but for `--lex-bots`, which has Lex make exports and deletes them. The
policy it needs, and what each kind of restore adds, are in [IAM policy](docs/iam-policy.md).

## Upgrading
What to change for each version, and how to upgrade a deployed Lambda: [Upgrading](docs/upgrading.md).

## FAQ
Common questions are in the [FAQ](docs/faq.md). Found a bug, or want a feature? [Open an
issue](https://github.com/sethkor/connect-backup/issues).

## Using connect-backup with AI tools

AI coding tools don't know connect-backup, so they guess at its options, or run a restore without looking at what it
would change. The skill in [skills/connect-backup](skills/connect-backup/SKILL.md) tells them when to use it, the
commands, and what to check before a restore: a dry run first, the instance it writes into, and the options that
remove or overwrite more. It's one page in the [Agent Skills](https://agentskills.io) format; connect-backup itself is
installed separately ([Install](#install)).

In Claude Code:

```
/plugin marketplace add sethkor/connect-backup
/plugin install connect-backup@connect-backup
```

To update it, run `/plugin marketplace update connect-backup`, then `claude plugin update connect-backup@connect-backup`
in a shell. For another tool that reads Agent Skills, copy the `skills/connect-backup` folder to where that tool looks
for them.

It's advice to a model, not a safeguard: what a tool can do to your instance is up to the credentials you give it, so
give it [only the permissions it needs](docs/iam-policy.md). A role that can only back up can't restore.

## Contributing and security

See [CONTRIBUTING.md](CONTRIBUTING.md). Report vulnerabilities privately, as [SECURITY.md](SECURITY.md) says, never
in a public issue.

## AI assistance

AI tools help with changes to this repository, its code and tests included. Every change is reviewed and tested before
it's merged.

## Sponsoring

If connect-backup is useful to you, you can [sponsor its development](https://github.com/sponsors/sethkor). It's a
thank-you: sponsorship buys no priority or support.
