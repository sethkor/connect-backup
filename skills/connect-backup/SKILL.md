---
name: connect-backup
description: Back up and restore Amazon Connect instances with the connect-backup CLI. Use when asked to back up, export, copy, migrate or restore an Amazon Connect instance or its flows, queues, users, routing profiles, prompts and other configuration, or when a command line or script calls connect-backup. Covers the commands, looking at a dry run before any restore, restoring into another instance, the options that remove or overwrite more, and the IAM permissions each needs.
---

# connect-backup

connect-backup backs up an Amazon Connect instance's configuration as JSON files, to a folder, to S3 or to stdout, and
restores it: one object or a whole backup, into the instance it came from or another. It has three commands: `backup`,
`restore` and `rename-flows`.

This page is a summary. The installed version wins over it: `connect-backup --help` lists the commands, and
`connect-backup backup --help`, `connect-backup restore --help` and `connect-backup rename-flows --help` every option
of one. `connect-backup --version` says which version is installed; if the command isn't found, it's installed as the
[README](https://github.com/sethkor/connect-backup/blob/master/README.md#install) says, never by this skill.

It uses AWS credentials as the AWS CLI does. `--profile` and `--region` choose the profile and Region, and
`--instance` the Connect instance, by its ID.

## Backing up

A backup only reads from Connect and Lex, but for `--lex-bots`, which has Lex make exports and deletes them.

```
connect-backup --instance <instance-id> backup --file ./backups
connect-backup --instance <instance-id> backup --s3 s3://<bucket>/<prefix>
connect-backup --instance <instance-id> backup --ndjson
```

- **Where it goes:** `--file` takes a folder that exists already, `--s3` an S3 URL. The files land in a folder named for
  the instance's ID under it (`./backups/<instance-id>/flows/Sales.json`): that folder is what `restore --all` takes.
  With neither, the JSON goes to stdout, and `--ndjson` makes that one object per line for a script. `--file` and `--s3`
  can't be used together, and `--ndjson` goes with neither.
- **Without `--instance`,** `backup` backs up every instance in the account and Region.
- **Check the exit status.** A failed item doesn't stop a backup: it's skipped, the rest is written, the failures are
  listed on stderr at the end and the exit status is non-zero. A backup that exited non-zero is incomplete, so say so,
  and what failed, before anyone relies on it. `--quiet` prints only warnings and errors, and `--verbose` a line for
  each item; neither changes the exit status.
- **Back up into the same folder or prefix again** rather than a new one each time: files are written over, none is
  deleted, and each backup's manifest (`common/manifest.json`) tells `restore --all` which files are current. Don't
  copy files into a backup's folder by hand: `restore --all` passes over a file newer than the manifest.
- **Only published flows** are backed up: the AWS API can't describe a flow that was never published.
- **Other options:** `--flow-name` backs up one flow alone (into a whole backup's folder, `restore --all` passes that
  file over until the next whole backup: restore it with `--type`), `--versions` every published version of each flow
  and module, `--flows-raw` also writes each flow's content as readable JSON (for reading and diffs: restore uses the
  files in `flows/`), `--lex-bots` also saves the definitions of the Lex V2 bots the instance uses (each is
  restored on its own, as a new bot), and `--bucket-owner-full-control`, with `--s3` only, is for another account's bucket that uses
  ACLs.
- **A backup holds user records** (names, email addresses). Keep it somewhere private, and don't paste its content, or
  a restore's output, which names users, into an issue, a commit or a chat.

## Restoring

A restore changes a live contact centre: it overwrites the object it finds, and the only way back is to restore an older
backup. Before any restore:

1. **Run it with `--dry-run` first,** with every other option and argument the same, or it previews another restore than
   the one you'll run. It reads the backup and the instance, prints how each object maps and each call that would change
   the instance, and changes nothing. Show the person what it would change, and run it without `--dry-run` only once
   they've asked for that. A dry run can't tell that Connect would refuse a call, or that the role lacks a permission
   the real restore needs.
2. **Check `--instance`.** Restore writes into the instance it names. It refuses to write into another instance than
   the one the backup came from unless `--into-another-instance` is given, which is what stops a mistyped ID. Add that
   option only when copying to another instance is what was asked for, never to get past the refusal. A dry run goes
   ahead without it, and says the restore will need it.
3. **Have a current backup of the instance you're restoring into,** so there's a way back.

```
connect-backup --instance <instance-id> restore --type flows --dry-run ./backups/<instance-id>/flows/Sales.json
connect-backup --instance <instance-id> restore --type flows ./backups/<instance-id>/flows/Sales.json
connect-backup --instance <target-id> restore --into-another-instance --all --create-missing --dry-run s3://<bucket>/<prefix>/<source-id>
connect-backup --instance <target-id> restore --into-another-instance --all --create-missing s3://<bucket>/<prefix>/<source-id>
```

- **One object or a whole backup, never both:** `--type` with one backup file (a path or an S3 URL), or `--all` with
  the backup's folder, the one named for the instance it came from. `connect-backup restore --help` lists the types.
- **Restore doesn't make an object the instance lacks unless told to.** `--create`, with `--type`, restores the file as
  a new object with the name you give; `--create-missing`, with `--all`, makes each object the instance has none of the
  same name for, and without it `--all` refuses, naming them all.
- **`--all` checks everything first,** and changes nothing if an object or a reference can't be matched. After that it
  stops at its first failure, with what it restored before that left changed. Some things are exceptions: prompts,
  email addresses, vocabularies and their defaults, custom metrics, test cases, flow versions and aliases, data table
  values and the instance's integration config. One of those that can't be restored is skipped, the rest is restored,
  and the restore exits non-zero listing what it skipped. So on a non-zero exit read the output, which says which of
  the two happened, and say what was and wasn't restored. Never run it again blind.
- **Into another instance, objects are matched by name,** and those of the same name there are overwritten. Some
  things don't come across: restore never claims or releases a phone number; a Lex V2 bot named in a flow
  becomes the target's bot and alias of the same names, which must be associated with it first (one that can't be matched is
  left as it was, with a warning), and Lex V1 bots aren't mapped; a Lambda function a flow calls must exist under the same
  name in the target's account and Region, associated with the target; and the types `lambdas`, `lex-bots`,
  `lex-v2-bots` and `attributes` restore only into the instance they came from. There `--all` also skips the storage
  configs, approved origins, security keys and integration associations, which would tie the target to the source's
  buckets, web sites and domains: each is restored only on purpose, with its own `--type`.
- **`--type` only, never with `--all`:** `traffic-distribution-groups`, `notifications` and `lex-v2-bot-definitions`. The last
  always makes a new bot, with new ARNs, in the instance's account: afterwards restore the flows that name it, or point them at it by hand, and let Lex
  invoke its Lambda functions. From another account it needs `--lex-role`. If it says the bot is left
  unfinished, that bot is to be deleted before another try; if it says the bot is restored but an alias couldn't be
  associated, keep the bot and associate the alias in Connect.
- **Prompts** get new audio only from a backup in S3. From a local folder `--all` skips each prompt whose audio would
  have to be written, with a warning, and exits non-zero.
- **Options that remove or overwrite more.** Use one only when its effect is what was asked for, and say what it will
  do first:
  - `--remove-extras` removes the Lambda functions, Lex bots, approved origins, security keys, integration
    associations, traffic distribution groups' agents and workspaces' assignments the instance has and the backup
    doesn't. Without it they're kept.
  - `--include-older-files`, with `--all`, restores the files of objects renamed or deleted since the last backup too.
    With `--create-missing` it makes deleted objects again, users included.
  - `--data-table-values` overwrites live data table values that differ from the backup, with no undo. Without it only
    the tables' definitions are restored.
  - `--republish-versions` publishes a flow's old content for a moment to make a version the instance lacks. Contacts
    reaching the flow meanwhile run the old content.

## rename-flows

`rename-flows` puts a prefix (`~` unless `--prefix` gives another) on the names of Connect's demo flows so they sort
last, or on every flow with `--all-flows`. It prints each rename and asks before making any; with nothing to read an
answer from, it renames nothing and exits non-zero. So list them with `--dry-run`, show the list, and rename with
`--yes` once the person agrees:

```
connect-backup --instance <instance-id> rename-flows --dry-run
connect-backup --instance <instance-id> rename-flows --yes
```

## IAM

A backup needs read access to Connect, with `ds:DescribeDirectories`, `lex:DescribeBot` and `lex:DescribeBotAlias` where
the instance has Lex V2 bots (more with `--lex-bots`: `docs/iam-policy.md`), and for a backup to S3 `s3:PutObject` (and
`s3:GetObject`, so prompt audio that hasn't changed isn't put again). A restore and
`rename-flows` need more, by type and option: [IAM policy](https://github.com/sethkor/connect-backup/blob/master/docs/iam-policy.md)
has both lists. A new version can need actions the last one didn't
([Upgrading](https://github.com/sethkor/connect-backup/blob/master/docs/upgrading.md)). When a call is denied, say
which action is missing and where it's listed. Don't work around it with wider credentials: a role that can only back
up is a safeguard against a restore nobody meant.

## Where the rest is

| Document | What's in it |
|---|---|
| [Backing up](https://github.com/sethkor/connect-backup/blob/master/docs/backing-up.md) | Everything a backup holds, its folders and file names, its output, what happens when something fails |
| [Restoring](https://github.com/sethkor/connect-backup/blob/master/docs/restoring.md) | How each type is restored, restoring into another instance, which files `restore --all` uses |
| [IAM policy](https://github.com/sethkor/connect-backup/blob/master/docs/iam-policy.md) | The permissions a backup and each kind of restore need |
| [Lambda](https://github.com/sethkor/connect-backup/blob/master/docs/lambda.md) | Scheduled backups, deployed with AWS SAM |
| [Upgrading](https://github.com/sethkor/connect-backup/blob/master/docs/upgrading.md) | What to change for each version |
| [FAQ](https://github.com/sethkor/connect-backup/blob/master/docs/faq.md) | The Connect console's exports, CloudFormation, saved flows, dynamic IDs |
