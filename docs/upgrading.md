# Upgrading
[← README](../README.md)

Newest first.  Each entry covers what you must change when you move up from the version before it.

Entries up to v0.13.0 say an item is written without a list that failed. After v0.13.0 that's so only where the item has
no file yet: otherwise the last backup's file is kept ([When something fails](backing-up.md#when-something-fails)). So
if your backups report such a failure, or an upgrade adds actions your role lacks, grant them before you upgrade: until
then those items' files aren't updated, and one an old version wrote may be in a format restore no longer takes.

Where an entry says to deploy the new `lambda/template.yaml`, that's for a backup scheduled as a [Lambda](lambda.md). From
your clone, with the `env-local.mk` you first deployed it with, check out the version and deploy it again, which updates
the function's code and its permissions together:

```
git fetch --tags
git checkout vX.Y.Z
make lambda
make sam-deploy
```

A Lambda you don't upgrade goes on as before, without what the new version adds. If you only use the command line, or
your role is made some other way, add the entry's actions to that role instead.

## To v0.17.0 (from v0.16.0)
**Lex V2 bots are backed up with their names (new permissions).** `common/lex-v2-bots.json` now has each bot's name, its
alias's name and the version the alias pointed to, beside the alias ARN. Reading them takes two actions that earlier
versions didn't need:

- `lex:DescribeBot` on `arn:aws:lex:*:<account>:bot/*`
- `lex:DescribeBotAlias` on `arn:aws:lex:*:<account>:bot-alias/*`

Add them to the role before you upgrade ([IAM policy](iam-policy.md)), or deploy the new `lambda/template.yaml`. Without
them, a backup of an instance with a Lex V2 bot reports a failure and exits non-zero, and keeps the
`common/lex-v2-bots.json` already there, so a bot added since isn't in it. Everything else is still backed up, and an
instance with no Lex V2 bot needs neither.

**Lex V2 bots' definitions can be backed up too (new, off unless you ask).** `--lex-bots`, or `LexBots` for the
[Lambda](lambda.md), also saves each bot the instance uses, as Lex exports it
([what it keeps](backing-up.md)). It needs [more Lex permissions](iam-policy.md), which aren't read-only. The template gives the Lambda's role those only with its `lexBots` parameter `true`. In
Go, it's `ConnectBackup.LexDefinitions`.

**A Lex V2 bot can be restored from those (new).** `restore --type lex-v2-bot-definitions` makes a new bot from its backed-up
definition, with its versions and aliases, and associates it with the instance
([how](restoring.md#how-do-i-restore-a-lex-v2-bots-definition)). It needs [Lex permissions](iam-policy.md) no other restore
does. `restore --all` leaves these files alone, and says so. In Go, `ConnectRestore` has `LexSvc` and `LexRoleArn` for it.

**Flows are pointed at the instance's own Lex V2 bots (changed).** A restored flow, or anything else, that names a bot alias the
instance doesn't have now gets the instance's alias of the same bot and alias names
([how](restoring.md#how-are-lex-v2-bots-in-flows-mapped)). Before, it was left as backed up, with no warning. Restoring one that
names a bot calls `connect:ListBots`, `lex:DescribeBotAlias` and `lex:DescribeBot`. Without those permissions it's left as before, with a warning
if the bots can't be listed or named. In Go, set `ConnectRestore.LexSvc` if you set `ConnectSvc`: without it, a Lex client is made
from `Config`.

Other restores are unchanged, and this version and older ones restore each other's files. In Go, set `ConnectBackup.Lex` to a
`lexmodelsv2` client; without one, the names are left out.

## To v0.16.0 (from v0.15.0)
**`restore --all` uses only the last backup's files (changed).** Each backup now writes a manifest of what it saw,
`common/manifest.json`, and `restore --all` passes over any file it doesn't list: one left from before an object was
renamed or deleted. Before, an object with an old file and a new one was restored from both, so the old one could win, and
`--create-missing` made deleted objects again
(https://github.com/sethkor/connect-backup/issues/264, https://github.com/sethkor/connect-backup/issues/269).

- To restore every file as before, add `--include-older-files`. It uses the newest file of each object.
- A backup made before v0.16.0 has no manifest: `restore --all` uses every file and says so, but `--create-missing` is
  refused without `--include-older-files`. Back up again with v0.16.0 and it isn't needed.
- If a backup reports that it couldn't list a type, and the folder has files of it, `restore --all` is refused, before
  anything changes, until a backup can: act on the failure, or use the flag. If the
  instance no longer has the feature, delete that type's old files.
- Upgrade everything that backs up into one folder or prefix, the Lambda included: a version before v0.16.0 writes files but
  leaves the manifest as it was, so `restore --all` passes over what's new in them, with a warning.
- If you copy a backup's files elsewhere, copy `common/manifest.json` too. If you delete some of the files, restore the
  rest with `--include-older-files`.

In Go, that's `ConnectRestore.IncludeOlderFiles`, and `RestoreBackup` returns `ErrOlderFiles`, wrapped, where it's needed.

The rest of the rules: [Which files does restore --all use?](restoring.md#which-files-does-restore---all-use). The
manifest needs no new permission.

**Backups that now fail (changed).** Each of these used to exit 0, having left something out:
- One of every instance, in an account and Region with none, a scheduled Lambda's included.
- One to a folder on macOS or Windows with two items whose names differ only in case: they're one file there, so the
  second had replaced the first. The first is now kept and the second counts as failed.
- `--file` with `--s3`, where `--s3` was ignored. An `--s3` that isn't an S3 URL is now refused at once too.

**Restores that now stop or say so (changed).**
- `restore --all` into another instance leaves out the integration associations, as it does storage configs, approved
  origins and security keys: they'd join it to the backed-up instance's Customer Profiles, Cases or Wisdom domain. Restore
  them there with `--type integration-associations --into-another-instance`.
- A Kinesis video stream config that differs and can't be restored makes the restore exit non-zero, with the rest restored.
- A traffic distribution group's calls aren't moved if an agent couldn't be added to it, and with `--remove-extras`
  no agent is taken out of it then. They still are if the agent was deleted, or the restore runs in the group's other
  Region, where Connect can't add one.
- Into another instance, a flow (or a module, rule or other object with ARNs in it) naming an object of the backed-up one
  by an ID restore can't match is refused. It used to be sent with an ARN that names nothing.
- A workspace's theme isn't changed where that could lose an image neither the backup nor the restore can read.
- A Lambda function, Lex bot, approved origin, security key, use case or traffic distribution group's agent that Connect
  answers with a conflict counts as there only if the instance then lists it.
- A backup file over 256 MiB is refused.

**Archived flows and flow modules (fixed).** A backup left them out, and said nothing: Connect's lists give only the active
ones. They're now backed up, with their versions and aliases, so the next backup may write more files. Finding archived
flows needs `connect:SearchContactFlows`: deploy the new `lambda/template.yaml`, or add it to your own policy
([IAM policy](iam-policy.md)). Without it a backup fails for the archived flows and still writes the rest.
A restore over an archived flow or module failed; it's now made active and restored, and archived again (a module, if the
backup's is archived). For a flow that needs `connect:DescribeContactFlow` and `connect:UpdateContactFlowMetadata`, for a
module `connect:DescribeContactFlowModule` too, and `--create` or `--create-missing` of an archived flow needs the second.
Ctrl-C now stops any restore once such a flow or module is archived again. In Go, `ConnectAPI` has `SearchContactFlows` and `UpdateContactFlowMetadata` too.

**Prompt audio (changed).** With more than one audio file beside a prompt's, a restore uses the one the manifest names, which
a backup with v0.16.0 records. Until then, or with `--include-older-files`, it uses the one written last, which in S3 can be
the wrong one. Before, it used the `.wav`, or refused if none was.

**Phone numbers of traffic distribution groups (fixed).** With Connect Global Resiliency, a number claimed to a traffic
distribution group wasn't backed up, and nothing said so. It is now, and `restore` finds it
(https://github.com/sethkor/connect-backup/issues/268). This follows AWS's documentation and has never been run against a
real group: if you have one, check your backup has its numbers, and please report it if not. Deploy the new
`lambda/template.yaml`, or add `connect:ListPhoneNumbersV2` on `traffic-distribution-group/*` to your own policy, and to a
restore's role too ([restore IAM table](iam-policy.md#for-a-restore-and-rename-flows)). Without it, a backup of an instance that has a group fails for those numbers and still writes the rest. An instance without one
needs nothing new.

**Restoring users (changed).** A user's settings for each channel, which the backup already held, are now restored
(https://github.com/sethkor/connect-backup/issues/265). Before, a restore in place set every channel's after contact work
time to the voice one, so restore again any user it changed, from a backup made before that restore. A user the backup
has in no hierarchy group is now taken out of the one it's in; before, it was left there. A new user is given a password
only where Amazon Connect manages the instance's identity, and an email address only where users don't sign in with SAML:
Connect refused either before (https://github.com/sethkor/connect-backup/issues/266). The backup doesn't change.

**IAM.** The role that restores users needs `connect:UpdateUserConfig` and, whether or not the backup's users have a
hierarchy group, `connect:UpdateUserHierarchy`. With `--create` it also needs `connect:DescribeInstance`
(with `ds:DescribeDirectories`), which `restore --all` and a restore into another instance already did.

**Lambda.** The template has new [settings](lambda.md#settings), and some defaults changed. When you deploy it:

- It backs up once a day in place of every 20 minutes. To keep that, or a schedule you set by editing the template, set
  `scheduleExpression`.
- With `connectInstanceId` set, the role can read only that instance. If you added rules for others, leave it empty and
  name the instance in each rule. Emptying `CONNECT-INSTANCE-ID` in `env-local.mk` did nothing to a stack that had one: now
  it does.
- The role can write only to a bucket in the stack's own account. If you added another account's bucket to its S3
  statement, move that to a statement of its own.
- The bucket is kept when the stack is deleted.
- The schedule's rule gets a name CloudFormation makes, in place of `Aws-Connect-Backup`.

New, and off until you set them: `oldVersionDays` deletes old versions of the backup's objects, and `alarmTopicArn` tells
an SNS topic when a backup fails.

## To v0.15.0 (from v0.14.0)
The backup now holds data tables, with their columns and values (`data-tables/`), custom metrics (`metrics/`),
notifications (`notifications/`), workspaces, with their pages, assignments and images (`workspaces/`), test cases
(`test-cases/`) and extraction definitions (`extraction-definitions/`)
(https://github.com/sethkor/connect-backup/issues/127). Restoring them is new too, below. Workspaces are restored with
`--type workspaces` or `--all` ([How are workspaces restored?](restoring.md#how-are-workspaces-restored),
https://github.com/sethkor/connect-backup/issues/257): the role that restores them needs the type's actions in the
[restore IAM table](iam-policy.md#for-a-restore-and-rename-flows), and `restore --all` of a backup that holds any now
needs them too. A data table's values are read page by page, so with large tables check the
Lambda still finishes within its `Timeout` (900 seconds in the template, below).

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy ([IAM policy](iam-policy.md))
`connect:ListDataTables`, `connect:ListMetrics`, `connect:ListNotifications`, `connect:ListWorkspaces`,
`connect:SearchWorkspaceAssociations`, `connect:ListTestCases` and `connect:ListExtractionDefinitions` on the instance, and
`connect:DescribeDataTable`, `connect:ListDataTableAttributes`, `connect:ListDataTablePrimaryValues` and
`connect:ListDataTableValues` on `instance/*/data-table/*`, `connect:DescribeMetric` on `instance/*/metric/*`,
`connect:DescribeNotification` on `instance/*/notification/*`, `connect:DescribeWorkspace`, `connect:ListWorkspacePages`
and `connect:ListWorkspaceMedia` on `instance/*/workspace/*`, `connect:DescribeTestCase` on `instance/*`, and
`connect:DescribeExtractionDefinition` on `instance/*/extraction-definition/*`. The six lists are needed even if you use none
of these: without them everything else is backed up as before, but the backup reports a failure for each and exits non-zero (the
Lambda's run errors) until the policy is updated. In an instance or Region that doesn't offer one of these, the backup
logs that and counts it as skipped.

**Restoring custom metrics, test cases and extraction definitions (added).** `restore --type metrics`, `--type test-cases`
and `--type extraction-definitions` put them back, and `restore --all` now includes them
(https://github.com/sethkor/connect-backup/issues/257). Restore never runs a test case. A test case that names a phone
number can't go into another instance that hasn't the number: `restore --all` passes over it, restores the rest and exits
non-zero ([how](restoring.md#how-are-custom-metrics-test-cases-and-extraction-definitions-restored)). A rule that names
extraction definitions can now go into another instance. So can anything else whose content names a custom metric, test
case or extraction definition by ARN (a flow, module or task template, say): it's matched by name there, where it
was refused before, but only if the instance has the item already
([why](restoring.md#how-are-custom-metrics-test-cases-and-extraction-definitions-restored)). The role that restores needs these types' actions in the
[restore IAM table](iam-policy.md#for-a-restore-and-rename-flows). Without them, `restore --all` of a backup that holds
any stops, or passes over the metrics and test cases it can't write. The backup's policy doesn't change.

**Restoring data tables (added).** `restore --all` now restores each data table's definition, and `--type data-tables`
one table's. Their values are left, and the output says so, unless you give `--data-table-values`, which overwrites live
values with no undo ([How are data tables restored?](restoring.md#how-are-data-tables-restored)). A role that restores a
backup holding data tables needs the actions in the `data-tables` row of the
[restore IAM table](iam-policy.md#for-a-restore-and-rename-flows), `connect:ListDataTables` for `--all` or another
instance: without them `restore --all` stops, before it changes anything if it's a read that's denied. A flow, or
other content, that names a data table by ARN is now mapped to the table of the same name in another instance, where it
was refused before.

**Restoring notifications (added).** `--type notifications` restores one notification. `restore --all` leaves them alone,
and says so, as making one again shows it to people again ([How are notifications
restored?](restoring.md#how-are-notifications-restored)).

**Backups to stdout (fixed).** A backup to stdout that can't write its output (a full disk) now stops, reports it and
exits non-zero. Before, it lost what it couldn't write and still exited 0, so a script may now see a failure it was
never told of. What a backup that works prints is unchanged.

**Output (added).** `backup --ndjson` prints a backup to stdout as one JSON object per line, each saying
which item it holds, for a script to read ([A backup to stdout](backing-up.md#a-backup-to-stdout),
https://github.com/sethkor/connect-backup/issues/64).

**Traffic distribution groups (Connect Global Resiliency).** `restore --type traffic-distribution-groups` puts back a
group's distribution and agents, from any backup that holds them (v0.13.0 or later)
(https://github.com/sethkor/connect-backup/issues/126). It moves live calls and agents, so `restore --all` still leaves
the groups alone, and now says so. The role that runs it needs the type's actions in the
[restore IAM table](iam-policy.md#for-a-restore-and-rename-flows); the backup's policy doesn't change.

**Lambda.** The template's `Timeout` is now 900 seconds, the most Lambda allows, in place of 300: a backup
makes many more calls than when that was set. Deploy the new `lambda/template.yaml` to have it. Only the time a run takes
is billed. So that runs can't overlap, the template's schedule is now every 20 minutes in place of every 3: if you
count on a backup more often, or have your own schedule, set `ScheduleExpression` again, to longer than your backup
takes.

**Behaviour to know about (changed).**
- With a policy that allows the version and alias calls for some flows or modules only, a denied one no longer ends the
  backup of the later ones' versions, unless none before it succeeded. Each denied one is now a failure of its own.
- A flow or module whose versions are deleted during the backup counts once as skipped, not once a version.
- A failed search for email addresses is reported once, not a second time for the queues.
- A routing profile is no longer left out of a backup that succeeds because the list of its manual assignment queues
  says "not found": unless the profile itself is gone, it's written and the list counts as failed.
- A view whose published content Connect refuses with `InvalidRequestException` is no longer taken as never published: it
  counts as failed, and isn't written.
- Restoring authentication profiles leaves out a backed-up allowed IP range within a wider one the instance now blocks,
  not only the same one.

## To v0.14.0 (from v0.13.0)
No new permissions, and backup files are unchanged.

**Items only partly read (changed).** When part of an item can't be read (a user's proficiencies, say), a backup now keeps
the file the last one wrote for it and counts the item as failed. Before, it wrote the item without that part over the
good file. So if your backups report such a failure, usually a permission your role lacks, grant it: until then those
files aren't updated ([When something fails](backing-up.md#when-something-fails)).

**Restoring a whole backup (fixed).**
- A quick connect naming a flow the restore has just made is restored after the flow is published. Before,
  `restore --all --create-missing` stopped there (https://github.com/sethkor/connect-backup/issues/175). If the target
  lacks that quick connect and a flow names it in turn, the restore is refused before anything changes.
- Of two user hierarchy groups with one path, left by a parent that was renamed or deleted, the current one is chosen by
  their parents first ([How is the user hierarchy restored?](restoring.md#how-is-the-user-hierarchy-restored)).

## To v0.13.0 (from v0.12.0)
The backup now holds Connect Global Resiliency's traffic distribution groups (`traffic-distribution-groups/`), each with
its distribution and agents, and the instance's cross-region routing (`common/cross-region-routing.json`)
(https://github.com/sethkor/connect-backup/issues/126). They're backed up only: restore, `--all` included, doesn't put
them back.

Restore puts back the email channel's addresses and each queue's, which v0.10.0 only backs up
(https://github.com/sethkor/connect-backup/issues/122): `--type email-addresses`, `--type queues` for a queue's own, and `--all`.

**Restoring queues.** A queue's email addresses, its default outbound one included, used to be left out without a word.
From a backup made by v0.12.0 or later they're restored, so an address the instance doesn't have refuses `--type queues`
before anything changes, and so does `--all` without `--create-missing`. `--all --create-missing` makes the address, or, where the instance can't (its email domain
isn't set up), restores the rest without it, names it by its ID and exits non-zero; if a flow, flow module or rule
names that address, `--all` stops there, with nothing but email addresses made. Backups from
v0.10.0 to v0.11.1 hold the addresses but not which queues have them (see v0.12.0 below). From those, and older ones, a
queue's email settings are left as they are, with a warning if it had a default outbound address.

**IAM.** Restoring from a backup that holds email addresses needs the `email-addresses` and `queues` actions in the
[restore IAM table](iam-policy.md#for-a-restore-and-rename-flows). Making an address also needs three SES actions,
`connect:ListIntegrationAssociations` and `iam:PassRole`, as Connect calls them with your permissions.

For the backup, deploy the new `lambda/template.yaml`, or add to your own policy ([IAM policy](iam-policy.md))
`connect:ListTrafficDistributionGroups`, `connect:DescribeTrafficDistributionGroup`, `connect:GetTrafficDistribution` and
`connect:ListTrafficDistributionGroupUsers` on `traffic-distribution-group/*` (the account's, with no instance in the
ARN, and in any Region if you back up a replica), and `connect:GetCrossRegionRouting` on the instance. Without them the
backup reports the failures and exits non-zero (the Lambda's run errors) until the policy is updated. An instance with
no replica in another Region needs none of them: denied the list, its backup logs that and counts it as skipped.

**Output** ([Output](backing-up.md#output), https://github.com/sethkor/connect-backup/issues/64).
- A backup to a file or S3 in a terminal shows a progress line in place of a line per type. To stdout, or with stderr
  going to a file or a pipe, its lines are as before. `--quiet` leaves only warnings and errors.
- The Lambda's log lines are JSON, and its summary is one line: change any metric filter, alarm or query that matches the
  old text. Each failed item now has a line of its own, at level `ERROR`.

## To v0.12.0 (from v0.11.1)
**Behaviour to know about (changed).** `rename-flows` now prints the renames and asks before making them. Add `--yes`
to a script that runs it ([Renaming all the contact flows](faq.md#renaming-all-the-contact-flows)).

**Queues (fixed).** If your instance has email addresses: from v0.10.0 to v0.11.1, Connect refused the call that lists a
queue's, so a backup wrote every standard queue without them, counted each as failed and exited non-zero (the Lambda's
run errored). Take a new backup with this version to have them. An instance with no email addresses wasn't affected.

## To v0.11.1 (from v0.11.0)
Nothing to change. When a user, phone number or email address couldn't be written to S3, the backup's error, and so its
log, could hold the object's name: the username, number or address. It now gives the item's ID and what went wrong, or
S3's error code alone when S3 refused it. Logs that earlier versions wrote may still hold them.

## To v0.11.0 (from v0.10.1)
**Evaluation forms, task templates and views.** An in-place restore of an evaluation form that already is as backed up
makes no new version of it. A task template restored into another instance names that instance's quick connects in its
fields' defaults, and leaves out, with a warning, one it can't match. A backup counts a view as failed when the view
has versions but Connect won't describe its published content: it's written without that content, as before, but the
backup now exits non-zero.

**Backup files.** User hierarchy groups of one name under different parents (Sales / Team and Support / Team) each get
a file: the one with the lowest ID keeps `Team.json`, the others are `Team~<id>.json`. Before, each overwrote the last,
so the backup held only one of them. Every other file name is unchanged, and older backups restore as before. If the
groups can't all be listed, none is backed up and the backup exits non-zero: before, those listed were written.

**IAM.** An in-place restore of an evaluation form whose latest version isn't active also needs
`connect:ListEvaluationForms` on the instance, to find the active one.

## To v0.10.1 (from v0.10.0)
Nothing to change. Homebrew and winget now point here when they install or upgrade, as do the release notes, and when
Connect denies a call during a backup, restore or rename, the tool says where to find the IAM actions this version
needs. Coming from v0.9.0
or older? Read the entries below too: v0.10.0 needs new IAM actions, and `--into-another-instance` for some restores.

## To v0.10.0 (from v0.9.0)
The backup now holds custom vocabularies (`vocabularies/`) and each language's default one
(`common/default-vocabularies.json`) (https://github.com/sethkor/connect-backup/issues/121).

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy ([IAM policy](iam-policy.md)) `connect:ListDefaultVocabularies` on
the instance, and `connect:SearchVocabularies` and `connect:DescribeVocabulary` on `instance/*/vocabulary/*`. Without
them the backup reports the failures and exits non-zero (the Lambda's run errors) until the policy is updated, and
writes no vocabulary or default.

Restore puts them back: `restore --type vocabularies` and `--type default-vocabularies`, and `restore --all`
([How are vocabularies restored?](restoring.md#how-are-vocabularies-restored)). For the role that runs `restore`, the
[restore IAM table](iam-policy.md) lists their actions, needed with `--all` only when the backup holds vocabularies.

The backup now holds the aliases of flows and flow modules and the versions they point at, in `flow-versions/` and
`flow-module-versions/` (https://github.com/sethkor/connect-backup/issues/123), and with `--versions` every published
version. The files in `flows/` and `flows-module/` haven't changed. `backup --flow-name` saves the flow's too, but
to stdout prints the flow alone, as before, unless `--versions` is given. A backup lists the flows and modules a second
time, and makes one more call for each, and one for each version saved: with hundreds of flows, check the Lambda still
finishes within its `Timeout` (300 seconds in the template). A backup deletes nothing, so in a folder or prefix used
again, the file of a flow whose last alias has since been deleted stays.

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy ([IAM policy](iam-policy.md)) `connect:ListContactFlowAliases` and
`connect:ListContactFlowVersions` on `instance/*/contact-flow/*`, and `connect:ListContactFlowModuleAliases` and
`connect:ListContactFlowModuleVersions` on `instance/*/flow-module/*` (the two version lists only for `--versions`).
Without them everything else is backed up, no versions or aliases are written, and the backup reports one failure for
flows and one for modules and exits non-zero (the Lambda's run errors) until the policy is updated.

Restore puts them back: `--type flow-versions` and `--type flow-module-versions`, and in `restore --all`
([How are flow versions and aliases restored?](restoring.md#how-are-flow-versions-and-aliases-restored)). A restore into another
instance now maps a reference to a flow's version or alias to the target's; before, one in flow content was carried
over naming the backed-up instance's. A backup taken by an older version has no versions or aliases to map by, so where
a flow, queue, quick connect or other object in it names a flow's version or alias, restoring that into another
instance is refused, saying it isn't in the backup: take a fresh backup with this version, and restore from that. For
the role that runs `restore`, the [restore IAM table](iam-policy.md) has their rows; `restore --all` needs them when the
backup has versions or aliases, and otherwise nothing new.

The backup now holds the email channel's addresses (`email-addresses/`), and each queue's file the addresses its agents
can send from (`EmailAddresses`) (https://github.com/sethkor/connect-backup/issues/122). They're backed up only:
restore, `--all` included, doesn't put them back yet.

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy ([IAM policy](iam-policy.md)) `connect:SearchEmailAddresses` on the
instance, `connect:DescribeEmailAddress` on `instance/*/email-address/*` and `connect:ListQueueEmailAddresses` on
`instance/*/queue/*`. Without them the backup reports the failures and exits non-zero (the Lambda's run errors) until the
policy is updated: no address is written (without either of the first two), and each queue is written without its
`EmailAddresses`, which without `connect:ListQueueEmailAddresses` alone counts it as failed. An instance with no email
addresses needs only `connect:SearchEmailAddresses`.

**Behaviour to know about (changed).**
- A restore into another instance than the one the backup came from is refused without the new
  `--into-another-instance` ([Restoring to another connect instance](restoring.md#restoring-to-another-connect-instance)).  Add it
  to any script that restores one instance's backup into another.  Go callers set
  `ConnectRestore.IntoAnotherInstance`.  Restores into the backup's own instance don't change.
- `restore --all` no longer counts what restore never makes or changes as missing: the instance's own agent statuses
  (Available, Offline) and the security profiles AWS manages.
- `restore --all` now restores the security profiles whole after the rules rather than before the flows, so one Connect
  refuses no longer leaves flows it made unpublished.
- A routing profile whose manual assignment queues file is in the backup's bucket but can't be read is refused before
  any change, where before those queues were left alone with a warning.  A restore that may not list the bucket can't
  tell that from a missing file, and still warns.

## To v0.9.0 (from v0.8.0)
The backup gains the instance's integration config, each a file in `common/`: its storage configs, approved origins,
security keys, integration associations with their use cases, authentication profiles and attached files
configurations ([What is included in the backup](backing-up.md#what-is-included-in-the-backup)).  Restore gains them too, each
with its own `--type`, into the instance they came from or another, and `restore --all` restores them first
([How is the instance's integration config restored?](restoring.md#how-is-the-instances-integration-config-restored)).

**IAM (required).**  Deploy the new `lambda/template.yaml`, or add these actions to your own policy (the
[IAM Policy](iam-policy.md) section lists each with its resource): `connect:ListInstanceStorageConfigs`,
`ListApprovedOrigins`, `ListSecurityKeys`, `ListIntegrationAssociations`, `ListUseCases`, `ListAuthenticationProfiles`,
`ListAttachedFilesConfigurations` on the instance, and `DescribeAuthenticationProfile` on
`instance/*/authentication-profile/*`.  Without them the backup still runs, but it reports the failures and exits
non-zero.  To restore the new types, give the role that runs `restore` the actions in their rows of the
[restore IAM table](iam-policy.md); `restore --all` now needs them too, for each file the backup holds.

**Behaviour to know about (changed).**
- Restore now keeps the Lambda functions and Lex bots the instance has and the backup doesn't, where v0.7.0 and v0.8.0
  disassociated them: restoring an older `lambdas.json` no longer breaks a flow added since that calls a newer
  function.  Give `--remove-extras` for the old behaviour.  The new association types (approved origins, security
  keys, integration associations and their use cases) work the same way.
- Storage configs are never disassociated, `--remove-extras` or not.
- `restore --all` restores storage configs, approved origins and security keys only into the instance the backup came
  from, and logs each it skips; into another instance, restore them with `--type`.
- An authentication profile with no allowed IP ranges (every address allowed) keeps none unless `--remove-extras` is
  given, and a backed-up allowed range the instance now blocks isn't allowed again
  ([How is the instance's integration config restored?](restoring.md#how-is-the-instances-integration-config-restored)).

The backup now holds proficiency routing (https://github.com/sethkor/connect-backup/issues/118): predefined attributes
(`predefined-attributes/`), each user's proficiencies (`Proficiencies` in the user's file) and each routing profile's
manual assignment queues (`routing-profile-manual-assignment-queues/`); a routing profile's file already held its
agent availability timer. Older versions read a user's file as before, ignoring `Proficiencies`. Restore puts them
back: `restore --type predefined-attributes` (and second in `restore --all`, after agent statuses and before the users
whose proficiencies name them), a user's proficiencies with `--type users`, and a routing profile's timer and manual
assignment queues with `--type routing-profiles`. A backup from an older version has no proficiencies or manual assignment queues files, so
those are left as they are; its routing profiles' files already held the agent availability timer, which is now
restored too.

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy ([IAM policy](iam-policy.md)) `connect:ListPredefinedAttributes`
and `connect:DescribePredefinedAttribute` on the instance, `connect:ListUserProficiencies` on the instance and
`instance/*/agent/*`, and `connect:ListRoutingProfileManualAssignmentQueues` on `instance/*/routing-profile/*`.
Without them the backup reports the failures and exits non-zero (the Lambda's run errors) until the policy is
updated: no predefined attribute or manual assignment queues are written, and each user is written without its
proficiencies and counted as failed. For the role that runs `restore`, the
[restore IAM table](iam-policy.md) lists the new actions in its `predefined-attributes`, `users` and `routing-profiles`
rows: restoring a backup taken with this version needs them, and restoring any routing profile whose file has a timer
(older backups' included) needs `connect:UpdateRoutingProfileAgentAvailabilityTimer`.

The backup now holds rules and evaluation forms (https://github.com/sethkor/connect-backup/issues/120): one file each in
`rules/` and `evaluation-forms/`. Restore puts them back: `restore --type evaluation-forms` and `--type rules`, and
`restore --all` after the flows ([How are rules and evaluation forms
restored?](restoring.md#how-are-rules-and-evaluation-forms-restored)). For the role that runs `restore`, the
[restore IAM table](iam-policy.md) lists their actions; restoring into another instance or with `--all` also needs
`connect:ListEvaluationForms` and `connect:ListRules`.

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy ([IAM policy](iam-policy.md)) `connect:ListRules` and
`connect:ListEvaluationForms` on the instance, `connect:DescribeRule` on `instance/*/rule/*` and
`connect:DescribeEvaluationForm` on `instance/*/evaluation-form/*`. Without them the backup reports the failures and
exits non-zero (the Lambda's run errors) until the policy is updated, and writes no rule or evaluation form.

The backup now holds task templates (`task-templates/`) and customer-managed views (`views/`)
(https://github.com/sethkor/connect-backup/issues/119).

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy ([IAM policy](iam-policy.md)) `connect:ListTaskTemplates` and
`connect:ListViews` on the instance, `connect:GetTaskTemplate` on `instance/*/task-template/*`, and
`connect:DescribeView` and `connect:ListViewVersions` on `instance/*/view/*`. Without them the backup reports the
failures and exits non-zero (the Lambda's run errors) until the policy is updated: no task template or view is
written, or, without `connect:ListViewVersions` alone, each view is written without its versions and counted as
failed. Restore puts them back: `restore --type task-templates` and `--type views`, and in `restore --all` (views
after predefined attributes; task templates made naming the flows once those are made, and restored whole once the
flows are published). For the role that runs `restore`, the [restore IAM table](iam-policy.md) lists the new actions
in its `task-templates` and `views` rows; `restore --all` and a restore into another instance also need
`connect:ListTaskTemplates` and `connect:ListViews` to match them by name, when the backup has them.

**Dry run.** `--dry-run` now prints `(redacted)` in place of a user's names, email addresses and phone numbers.

## To v0.8.0 (from v0.7.0)
Restore can now restore into another instance, account or Region, matching objects and their references by name, and
`restore --all <backup folder>` restores a whole backup in dependency order, with `--create-missing` and `--dry-run`
([Restoring to another connect instance](restoring.md#restoring-to-another-connect-instance)).  Restore also puts back each
object's tags, and gains quick connects (`--type quick-connects`, and in `--all`) and phone numbers (`--type
phone-numbers`, and last in `--all`: their description, flow and tags, never claiming one).  The backup is unchanged
(backups already held tags) but for one case: a queue whose quick connects can't be listed is now written without
them, and still counted as failed, where before it wasn't written at all.

**IAM.**  Nothing changes for the backup or `lambda/template.yaml`.  For the role that runs `restore` (the
[restore IAM table](iam-policy.md) lists each row):
- Restoring a tagged object needs `connect:TagResource`, in place or with `--create`.  Before, its tags were
  silently dropped.  Now a role without it gets AccessDenied: in place, after the rest of the object is restored;
  with `--create` (or `--all --create-missing`), on the create call itself, so nothing is made.
- `restore --type routing-profiles` needs `connect:ListRoutingProfileQueues`.
- `restore --type phone-numbers`, and `restore --all` of a backup holding phone numbers, need
  `connect:ListPhoneNumbersV2` (even when every number is skipped), and for each number the instance has claimed
  `connect:UpdatePhoneNumberMetadata` and `connect:AssociatePhoneNumberContactFlow`.
- `restore --type quick-connects`, and `restore --all` (which now restores quick connects), need
  `connect:UpdateQuickConnectName` and `connect:UpdateQuickConnectConfig`, and with `--create` (or `--create-missing`)
  `connect:CreateQuickConnect`.
- Agent statuses can be restored (`--type agent-statuses`), and `restore --all` restores the custom ones too: it needs
  `connect:UpdateAgentStatus`, and with `--create-missing` `connect:CreateAgentStatus`.
- Security profiles can be restored (`--type security-profiles`), and `restore --all` restores them too: it needs
  `connect:DescribeSecurityProfile`, `connect:ListSecurityProfilePermissions`,
  `connect:ListSecurityProfileApplications`, `connect:ListSecurityProfileFlowModules`,
  `connect:ListSecurityProfileAIAgents` and `connect:UpdateSecurityProfile`, and with `--create-missing`
  `connect:CreateSecurityProfile`.
- Prompts can be restored (`--type prompts`), with their audio, and `restore --all` restores them too: it needs
  `connect:DescribePrompt`, `connect:GetPromptFile` and `connect:UpdatePrompt`, and with `--create` or
  `--create-missing` `connect:CreatePrompt`, with `s3:ListBucket` on the backup's prefix (to find the audio, even for
  `restore --type prompts`) and `s3:GetObject` on its audio objects: Connect is given the audio's S3 URI and reads it
  with the restore's own S3 access (and, for an SSE-KMS bucket, presumably `kms:Decrypt` on its key: inferred, not
  verified).  No bucket policy for Connect is needed in the same account; see
  [How are prompts restored?](restoring.md#how-are-prompts-restored).
- Restoring into another instance, or with `--all`, needs every action in that row of the table (list and describe
  actions both), and from S3 `s3:ListBucket` on the backup's prefix.

**Command line.**
- `--type` is required unless `--all` is given; without either, `restore` says "required flag --type not provided:
  give --type, or --all for a whole backup".
- The commented-out `--dest-arn` flag is gone: `--instance` is the instance restored into, whether the backup came from
  it or not.

**Behaviour to know about.**
- `restore --all` without `--create-missing` refuses a backup holding a custom agent status the target lacks, before
  any change.
- `--instance` naming another instance than the backup's makes restore write by name into that instance.  Nothing
  else asks before it does: run with `--dry-run` first to see the mapping and every change.
- A name the target is missing, or holds twice, refuses the restore before any change, naming every one.
- Restore adds tags and puts back their values, but never removes a tag added since the backup.
- A routing profile's queues are listed first: missing ones are associated, the rest updated.
- A queue file without `QuickConnects` (its quick connects couldn't be listed when it was backed up) restores everything else and leaves the queue's quick connects as
  they are.
- `restore --all` now gives every backed-up security profile the backup's permissions, applications, flow modules
  and access control: a permission granted since the backup is taken away, and one removed since is given back.
  Run with `--dry-run` first to see each `UpdateSecurityProfile`.
- `restore --all` from a local folder skips a prompt whose audio differs from the target's, and with
  `--create-missing` one the target lacks (Connect reads prompt audio only from S3), with a warning naming it, and
  restores the rest; it then exits non-zero, listing every prompt skipped.  Restore from the backup in S3, or copy the
  folder there first, to restore them too.
- Restore never claims a phone number: one a restore refers to, or
  restores, must be claimed to the target (matched by its number), and since a number belongs to one instance only, it
  must have been moved there first.  `--all` skips, naming it by ID, a number the target lacks.

## To v0.7.0 (from v0.6.0)
Restore gains queues (with their quick connects), flow modules, hours of operation (with their overrides and parent
and child hours), the user hierarchy structure and groups, and the instance's Lambda functions, Lex bots and
attributes ([Restoration](restoring.md#restoration) lists the `--type` values).  The backup is unchanged.

**IAM.**  Nothing changes for the backup or `lambda/template.yaml`.  To restore a new type, give the role that runs
`restore` the actions in its row of the [restore IAM table](iam-policy.md).  Lambda functions, Lex bots and some
attributes need `lambda:`, `lex:`, `iam:` or `logs:` actions as well as `connect:` ones.

**Backup files.**  Restore reads only the files v0.6.0 writes: a queue's `{Queue, QuickConnects}` and an hours of
operation file's `{HoursOfOperation, Overrides, ChildHours}`.  Older ones are refused before any call: take a new
backup with v0.6.0 or later first.

**Behaviour to know about.**
- Queue quick connects, hours overrides and links, and an instance's Lambda functions and Lex bots are made to match
  the backup: ones added since are removed.  Restoring an older backup can remove a function or bot a newer flow uses.
- `lambdas`, `lex-bots`, `lex-v2-bots` and `attributes` restore in place only, from their own `common/<type>.json`,
  and refuse a backup whose `common/instance.json` names another instance than `--instance`, or that has none: restore
  them from a whole backup's `common/` folder.
- The new types write by ID into the instance the backup came from.  Restoring them into another instance waits for
  https://github.com/sethkor/connect-backup/issues/128.

## To v0.6.0 (from v0.5.0)
**IAM (required).**  Deploy the new `lambda/template.yaml`, or add these actions to your own policy (the
[IAM Policy](iam-policy.md) section lists each with its resource):
- Security profiles: `connect:ListSecurityProfiles`, `DescribeSecurityProfile`, `ListSecurityProfilePermissions`,
  `ListSecurityProfileApplications`, `ListSecurityProfileFlowModules`, `ListSecurityProfileAIAgents`.
- Prompts: `connect:DescribePrompt`, `GetPromptFile` (a file or S3 backup now holds each prompt's audio; one to stdout
  doesn't).
- Quick connects: `connect:DescribeQuickConnect`, `ListQueueQuickConnects`.
- Hours of operation: `connect:ListHoursOfOperationOverrides`, `ListChildHoursOfOperations`.
- Phone numbers: `connect:ListPhoneNumbersV2`, `DescribePhoneNumber`, `ListFlowAssociations`.
- Agent statuses: `connect:ListAgentStatuses`, `DescribeAgentStatus`.

Without them the backup still runs, but it reports the failures and exits non-zero.  Queues fail entirely without
`ListQueueQuickConnects`, and hours of operation fail entirely unless both `ListHoursOfOperationOverrides` and
`ListChildHoursOfOperations` are allowed; each other type with new actions (security profiles, prompts, quick connects, phone
numbers, agent statuses) fails on its own and the rest backs up.

**IAM (optional).**  `s3:GetObject` on the backup bucket's objects (`bucket/*`) lets the S3 writer skip re-putting
prompt audio that hasn't changed.  Without it the audio is put on every run (a new object version each time on a
versioned bucket).

**Backup files.**  Anything that reads your backups, your own scripts included, must follow:
- `prompts/prompts.json` is replaced by one `prompts/<name>.json` per prompt, plus its audio next to it (`.wav` or the
  audio's own extension; file and S3 backups only, stdout gets the JSON alone).
- `quick-connects/quick-connects.json` is replaced by one `quick-connects/<name>.json` per quick connect.
- A queue's file now holds `{Queue, QuickConnects}`; the queue's fields moved under `Queue`.
- An hours of operation file now holds `{HoursOfOperation, Overrides, ChildHours}`; the hours moved under
  `HoursOfOperation`.
- New folders: `security-profiles/`, `phone-numbers/` and `agent-statuses/`.
- An existing backup folder keeps the old `prompts.json` and `quick-connects.json`; delete them if you don't want them.
- Restore doesn't read queue, hours or quick connect files yet, so `restore` is unaffected.

**Lambda.**  Prompt audio is downloaded during the run, so it counts against the function's timeout (300 seconds in
the template); raise `Timeout` if you have many or large prompts.

## To v0.4.0 (from v0.3.0)
**Backing up into another account's bucket.**  Objects used to be written with the `bucket-owner-full-control` ACL; now
they're written with none.  If the bucket is in another account and still uses ACLs, pass `--bucket-owner-full-control`
with `--s3` (for the Lambda, `BucketOwnerFullControl` in its event or `BUCKET_OWNER_FULL_CONTROL` in its environment).
Without it the bucket's owner can't read the new objects, and nothing fails to say so
([Writing to another account's bucket](backing-up.md#writing-to-another-accounts-bucket)).  A bucket with ACLs disabled,
the S3 default since April 2023, needs nothing.
