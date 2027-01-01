# Restoring
[← README](../README.md)

Detail on each type: [routing profile queues](#how-are-routing-profile-queues-restored) · [flow modules](#how-are-flow-modules-restored) · [flow versions and aliases](#how-are-flow-versions-and-aliases-restored) · [Lex V2 bots' definitions](#how-do-i-restore-a-lex-v2-bots-definition) · [phone numbers](#how-are-phone-numbers-restored) · [queues](#how-are-queues-restored) · [quick connects](#how-are-quick-connects-restored) · [hours of operation](#how-are-hours-of-operation-restored) · [security profiles](#how-are-security-profiles-restored) · [agent statuses](#how-are-agent-statuses-restored) · [rules and evaluation forms](#how-are-rules-and-evaluation-forms-restored) · [vocabularies](#how-are-vocabularies-restored) · [proficiency routing](#how-is-proficiency-routing-restored) · [task templates and views](#how-are-task-templates-and-views-restored) · [custom metrics, test cases and extraction definitions](#how-are-custom-metrics-test-cases-and-extraction-definitions-restored) · [instance's Lambda functions, Lex bots and attributes](#how-are-the-instances-lambda-functions-lex-bots-and-attributes-restored) · [instance's integration config](#how-is-the-instances-integration-config-restored) · [prompts](#how-are-prompts-restored) · [user hierarchy](#how-is-the-user-hierarchy-restored) · [traffic distribution groups](#how-are-traffic-distribution-groups-restored) · [workspaces](#how-are-workspaces-restored) · [data tables](#how-are-data-tables-restored) · [notifications](#how-are-notifications-restored)

## Restoration
You can restore AWS Connect elements you have previously backed up:

- [X] **Published Call Flows** (The AWS API restricts this to published flows only): `--type flows`
- [X] **Flow Modules:** `--type flows-module`
- [X] **Flow and flow module versions and aliases**, on a flow or module the instance has: `--type flow-versions` and
  `--type flow-module-versions` ([How are flow versions and aliases
  restored?](#how-are-flow-versions-and-aliases-restored))
- [X] **Queues** including their quick connects and email addresses: `--type queues`
- [X] **Quick Connects**, with their destination (a user, a queue, a phone number or a flow) and the flow they use:
  `--type quick-connects`
- [X] **Routing Profiles** including Routing Profile Queues, the agent availability timer and the manual assignment queues
  (associated where the profile lacks them; none removed): `--type routing-profiles`
- [X] **User Data** (except Passwords), with the user's settings for each channel (after contact work time, auto-accept,
  persistent connection, phone and voice enhancement), hierarchy group and proficiencies (missing ones associated, the
  rest given the backup's level; none removed): `--type users`
- [X] **Predefined Attributes**, their values, purposes and configuration, matched by name in any instance (read-only ones
  left alone): `--type predefined-attributes`
- [X] **Task Templates**, with their fields, defaults, constraints, status and the flows they name: `--type task-templates`
- [X] **Views** (customer-managed), their name, description and content, saved or published as backed up (not their
  versions): `--type views`
- [X] **Hours of Operation**, with their overrides and the hours they inherit from or pass on to: `--type hours-of-operation`
- [X] **User Hierarchy Structure** (its level names): `--type user-hierarchy-structures`
- [X] **User Hierarchy Groups:** `--type user-hierarchy-groups`
- [X] **Prompts**, with their audio: `--type prompts` (new audio only from a backup in S3: see
  [How are prompts restored?](#how-are-prompts-restored))
- [X] **Security Profiles**, with their permissions, applications, flow modules and AI agents: `--type security-profiles`
- [X] **Phone Numbers**, only into the instance that has claimed the number: their description, the flow they're routed to and their tags (restore never claims
  or releases a number): `--type phone-numbers`
- [X] **Email Addresses**, with their display name, description, alias and tags (the instance must have the address's email
  domain set up to make one): `--type email-addresses` ([How are email addresses
  restored?](#how-are-email-addresses-restored))
- [X] **Agent Statuses**, the custom ones (the instance's own Available and Offline are left alone): `--type agent-statuses`
- [X] **Evaluation forms**, as a new version, activated when the backed-up version was the active one: `--type
  evaluation-forms`
- [X] **Rules**, their conditions, actions and publish status (not their event source, which Connect can't change in
  place): `--type rules` ([How are rules and evaluation forms restored?](#how-are-rules-and-evaluation-forms-restored))
- [X] **Custom vocabularies** (Contact Lens): a missing one made with `--create`, one the instance has checked against the
  backup, as Connect can't change one: `--type vocabularies`; and each language's default: `--type default-vocabularies`
  (`common/default-vocabularies.json`) ([How are vocabularies restored?](#how-are-vocabularies-restored))
- [X] **Custom metrics**, their name, description, calculation, unit and trend, saved or published as backed up:
  `--type metrics`
- [X] **Test cases**, which restore never runs, saved or published as backed up: `--type test-cases`
- [X] **Extraction definitions:** `--type extraction-definitions` ([How are custom metrics, test cases and extraction
  definitions restored?](#how-are-custom-metrics-test-cases-and-extraction-definitions-restored))
- [X] **The instance's Lambda functions, Lex bots and attributes**, in place only, from their file in `common/`:
  `--type lambdas` (`common/lambdas.json`), `--type lex-bots` (`common/lex-bots.json`), `--type lex-v2-bots`
  (`common/lex-v2-bots.json`) and `--type attributes` (`common/attributes.json`)
- [X] **The instance's integration config**, into the instance it came from or another, each from its file in `common/`:
  `--type instance-storage-configs`, `--type approved-origins`, `--type security-keys`, `--type
  integration-associations` (with their use cases), `--type authentication-profiles` and `--type
  attached-files-configurations` ([How is the instance's integration config
  restored?](#how-is-the-instances-integration-config-restored))
- [X] **Traffic distribution groups** (Connect Global Resiliency), the distribution and agents of a group the instance
  has: `--type traffic-distribution-groups`, never with `--all` ([How are traffic distribution groups
  restored?](#how-are-traffic-distribution-groups-restored))
- [X] **Workspaces**, with their theme, images, pages, assignments (users and routing profiles) and visibility:
  `--type workspaces` ([How are workspaces restored?](#how-are-workspaces-restored))
- [X] **Data tables**, their definition: `--type data-tables`; and their values, only with `--data-table-values` ([How are
  data tables restored?](#how-are-data-tables-restored))
- [X] **Notifications**, one that hasn't expired, or the content of one the instance still has: `--type notifications`,
  never with `--all` ([How are notifications restored?](#how-are-notifications-restored))
- [X] **A Lex V2 bot's definition**, from a backup with `--lex-bots`, always as a new bot: `--type lex-v2-bot-definitions`,
  never with `--all` ([How do I restore a Lex V2 bot's definition?](#how-do-i-restore-a-lex-v2-bots-definition))

Associations the instance has and the backup doesn't (Lambda functions, Lex bots, approved origins, security keys,
integration associations and their use cases, a traffic distribution group's agents, a workspace's assignments: added since the backup) are kept, and logged; `--remove-extras` removes
them, so the instance ends exactly as backed up.

Flows, flow modules, queues, quick connects, routing profiles, users, hours of operation, user hierarchy groups,
agent statuses, phone numbers, email addresses, security profiles, prompts, task templates, views, evaluation forms, rules,
vocabularies, custom metrics, test cases, extraction definitions, workspaces and data tables get their tags back. In place, they're put on with `TagResource`, once the rest of the object is restored. With `--create`, the
new object is made with them (a task template is tagged once made, as Connect's create call for it takes no tags).
Restore adds tags and changes their values to the backup's, but never removes one. A tag added since the backup, by a
tag policy, a cost tool or by hand, is kept, and a backup that holds no tags (an untagged object) leaves the object's
tags alone. Tags AWS sets itself (`aws:` keys) are skipped.

`--type` takes only the types above that restore supports (`connect-backup restore --help` lists them); every other
backed-up folder is backup only for now.

The `--create` flg will allow you to create a new element, rather than overwriting the existing one.

If you choose to restore with a new call flow name via `--create` you can only do this once for the new name.  If you wish
to overwrite this new flow with another restore then omit `--create` like a normal overwrite restoration.

When restoring Users, in order for the restoration to be reflected in the AWS Connect Console, you must refresh the 
User Management screen.  This is due to the console using the listing on this screen as a cache to the underlying data.

You can use the restore function for a user to update the users first/last name by editing the json backup file.  You can't
do this via the AWS Connect Console at all.

If you use the `--create` flag when restoring a user a new user will be created with the user id passed with the `--create`
flag.  If the user already exists the user will not be recreated or updated.  What it signs in with depends on how the
instance manages identity, which restore reads first:

- **In Amazon Connect:** the password will be set to a very random long string (64chars, Caps and Upper case, Symbols and
  Numbers included) which won't be returned.  You will have to instruct the user to go through the password reset process
  to reset it.
- **SAML 2.0:** no password or email address is sent, as Connect refuses both (a restore of an existing user in another
  instance leaves the email address out too; the secondary one is sent). The user signs in through your identity
  provider, so the user name must be the one it sends.
- **An existing directory:** no password is sent, and Connect finds the user in the directory by its name and details. The
  backup's `DirectoryUserId` isn't sent either, so a directory Connect can't reach refuses the user. This hasn't been
  tested against a directory.

## Restoring to another connect instance
Restore writes into `--instance`, the instance the backup came from or any other, in this account or another, in this
Region or another (https://github.com/sethkor/connect-backup/issues/128). It tells which from the ARNs in the backup.

A restore into another instance needs `--into-another-instance`, with `--type` or `--all`: objects of the same name
there are overwritten, so without the flag a mistaken `--instance` is refused before anything changes. A `--dry-run`
goes ahead without it, and says the restore will need it. The instance's own Lambda functions, Lex bots and attributes
are refused in another instance even with the flag. A file that names no instance, in a backup with no
`common/instance.json`, is taken to be from `--instance`, and isn't refused. So is one where S3 denies reading
`common/instance.json`, with a warning, but storage configs, approved origins and security keys are then refused without
the flag. Any other failure to read it refuses the restore.

- **The same instance:** objects are named by their backed-up IDs, as they always were, but for a
  [Lex V2 bot that was made again](#how-are-lex-v2-bots-in-flows-mapped).
- **Another instance:** each object, and everything it refers to, is the object of the same name there. The backed-up
  object's name is read from the backup (so a single file is restored from its place in a whole backup, folder or S3
  prefix); the target's objects are listed. A hierarchy group is matched by its path of names from the top level, a
  phone number by the number and an email address by the address. In flow and module content, every ARN of the backed-up instance's objects is rewritten
  to the target object's ARN, a phone number's in the backup's account and Region to the target's number, and a Lambda
  function's in the backup's account and Region to the function of the same name in the target's account and Region,
  which must be associated with the target. Other ARNs in other accounts, but for
  [Lex V2 bots'](#how-are-lex-v2-bots-in-flows-mapped), and dynamic values are left as they are. An ARN of the
  backed-up instance's whose ID isn't one Connect gives (`.../queue/my-queue`) can't be matched, so it's refused, but not one
  worked out as the flow runs (with `$`, `*` or `{{...}}` in its ID). Rules, task templates, metrics, test cases and
  data tables have their ARNs mapped the same way.
  A flow or module named with a version number or an alias (`<flow>:2`, `<flow>:<alias ID>`) is mapped to the target
  flow's own number or alias, from the backup's `flow-versions/` or `flow-module-versions/`; `$LATEST` stays as it is.

Some things in flow and module content aren't mapped into another instance, and are left as backed up, with no warning:
- **Lex V1 bots.** A V1 bot is named by its name and Region: after the restore, point what names one at the target's own by
  hand. A Lex V2 bot is mapped ([how](#how-are-lex-v2-bots-in-flows-mapped)).
- **Any other service's ARN,** an S3 object's, say: only Connect's, Lambda's and Lex V2 bots' are mapped.
- **IDs on their own.** Only ARNs are mapped, so an ID that isn't part of one stays the backed-up instance's.

A name the target has no object for, or has more than one of (or that the backup has twice, but for a
[hierarchy group's](#how-is-the-user-hierarchy-restored) out-of-date files), is refused before
anything changes, and every one is named. Restore never claims a phone number, and a number can be claimed by only
one instance, so a phone number, a queue with an outbound caller ID number, or a flow naming a number, can't be
restored into another instance unless the number has moved there. Email addresses can be made there, but only once the
instance has their email domain set up.

`restore --all <backup folder>` restores every object of a whole backup (the folder or S3 prefix named for the instance
it came from) in dependency order: agent statuses (the custom ones), predefined attributes, views, data tables (without their values), hours of operation, prompts, the user hierarchy
(structure, then groups top level first), security profiles (made without their flow modules), the flows and then the task templates the target lacks (the
templates made naming those flows, without their wrap-up flow modules), email addresses with their aliases, the queues the
target lacks (made without their quick connects and email addresses), routing profiles, users, quick connects (but for those naming a flow the target has only saved), flow modules, flows, then
those quick connects, every queue with its quick connects and email addresses, module and flow versions and aliases, the task templates whole (once the flows they name
are published), evaluation forms, custom metrics, extraction definitions, test cases, rules (whose actions and
conditions name flows, users, forms, extraction definitions, queues and task templates), workspaces (whose pages
name views, and which are assigned to users and routing profiles), with `--data-table-values` the data tables' values, then the security profiles whole, and last phone numbers, each routed to its flow once the flows are
published (a number the target hasn't claimed is skipped, named by its ID), and the vocabularies and each language's
default. It first makes the email addresses the target lacks, then restores the instance's integration config in `common/` (a file the backup lacks is passed over), but
for the storage configs, approved origins, security keys and integration associations when the target is another
instance, or the backup doesn't say which it came from: storage configs would point it at the backed-up instance's
buckets and streams, origins and keys would let the backed-up instance's web sites embed it, and integration associations
would join it to the backed-up instance's Customer Profiles, Cases or Wisdom domain, so each is skipped, logged, and
restored there only with `--type instance-storage-configs`, `--type approved-origins`, `--type security-keys` or `--type
integration-associations`, and `--into-another-instance`. Not the instance's own Lambda functions, Lex
bots and attributes in `common/`: restore those with `--type`, into the instance they came from. Nor traffic
distribution groups, notifications or Lex V2 bots' definitions, which it logs that it leaves alone ([why](#how-are-traffic-distribution-groups-restored),
[for notifications](#how-are-notifications-restored) and [for bots](#how-do-i-restore-a-lex-v2-bots-definition)). Flows the target doesn't have are first made saved, not
published (Connect doesn't check saved content), so queues can name their outbound flows and flows can name each
other; every flow's content is then written, which publishes it, once everything it names exists. Connect
refuses a quick connect naming a flow that's only saved, so one naming a flow the restore makes, or an earlier
one that stopped left saved, is restored after the flows; if the target lacks that quick connect and a flow or flow module names it in turn, the restore is refused before
anything changes: make the quick connect in the target first, under its name, with any published flow. An object the target
has no match for is refused, naming them all, unless `--create-missing` is given, when it's made with its backed-up
name. A whole-backup restore checks everything first, as a dry run, and changes nothing if any object or reference
can't be matched; after that it stops at its first failure, like any restore. The check makes no change, so it can't
tell that the role lacks an action that makes one, such as `connect:TagResource`: that stops the restore at the first
object needing it, with what was restored before it left changed. Nor can it tell that the target has no email domain for
an address it would make, or that a name is taken: if an object was renamed since the backup to the name of one that's
since gone, `--create-missing` can't make the missing one, and the restore stops there. Rename the object back, then run
it again. Prompts, email addresses, vocabularies, custom metrics, test cases and flow versions are the exceptions to stopping at the first failure:
a prompt whose audio can't be written (from a local folder, or with no audio file
in the backup), and an email address the instance can't make, or its alias, are skipped with a warning, the rest is
restored, and the restore exits non-zero listing what it skipped ([How are prompts
restored?](#how-are-prompts-restored), [How are email addresses restored?](#how-are-email-addresses-restored)). A vocabulary that can't be restored is skipped the same way
([How are vocabularies restored?](#how-are-vocabularies-restored)), and so are a custom metric or test case, which
nothing else names, and a data table's values. Flow versions and aliases, restored once the flows
are published, are passed over the same way when they can't be; an object naming one that isn't there refuses the
restore ([How are flow versions and aliases restored?](#how-are-flow-versions-and-aliases-restored)).

### Which files does restore --all use?
A backup writes over the files of the objects that still exist and deletes none, so a folder or prefix backed up into
again keeps the files of objects renamed or deleted since. Each backup writes a manifest, `common/manifest.json`, of the
objects it saw, and `restore --all` uses only the files it lists:

- **An older file**, of an object renamed or deleted since, is passed over, and not matched against either. A dry run
  names each one (users', phone numbers' and email addresses' are only counted); a restore says how many there were, and
  when the last backup finished.
- **A file newer than the manifest** is passed over too, with a warning: a backup was stopped before it finished, one flow
  was backed up alone, a version before v0.16.0 backed up into the folder, or the files were copied. Back up again.
- **An object the backup saw but couldn't write** is restored from the newest older file that has it. If there's none,
  the restore names it by its ID and goes on.
- **A type the backup couldn't list whole** (a denied call, say) is refused, before anything changes, if the backup has
  files of it: which are current isn't known. A type kept in one file in `common/` counts as not listed whole if any part
  of it failed, one authentication profile say, as its file isn't written then. So is a listed file that's missing, or that has another object in it now.
  Back up again, or use `--include-older-files`. If every backup says Connect refuses to list the type, as it does where
  the instance no longer has the feature, delete the type's old files instead.
- **A flow made since the last whole backup** and backed up with `--flow-name` is passed over until the next one: restore
  it with `--type flows`. So is a renamed flow's new file, and `restore --all` puts back the flow as it was before. If it took the name, and so the file, of a flow the last backup saw, `restore --all` is refused
  until you back up again.

`--include-older-files` restores every file in the folder: the newest where several are of one object, by the time the
object says it was last changed, else the file's. With `--create-missing` it makes deleted objects again, users included,
so look at a `--dry-run` first.

A backup made before v0.16.0 has no manifest. `restore --all` then uses every file, the newest of each object, and says
so; with `--create-missing`, which could make deleted objects again, it's refused without `--include-older-files`.

`restore --type` restores the file you name, whether or not the manifest lists it. What that file refers to is matched by
the files the manifest lists, then by older ones for an object only they have. If the manifest can't be read, it says so
and matches by every file.

`--dry-run` (with `--type` or `--all`) reads the backup and the target and prints each match
(`queues "Sales": backup <id> → target <id>`) and each call that would change the target, without making it.
It can't tell that Connect would refuse a call, such as making an email address whose domain isn't set up there.

Restore's output names users by username, so you can tell who is affected: in errors, in the list of objects the target
lacks and in a dry run (an error restoring a user's tags, and a traffic distribution group's agents, have the user's ID instead). A backup's output names them by ID
only. Names, email addresses and phone numbers in a user's details, and an email address and its display name, are
shown as `(redacted)` in a dry run's calls. So are a test case's phone numbers. What its synthetic customer knows and
says is left out of them.
Treat the logs of a restore as holding personal data.

```
connect-backup --instance <target-id> restore --all --dry-run s3://my-bucket/backups/<source-id>
connect-backup --instance <target-id> restore --into-another-instance --all --create-missing s3://my-bucket/backups/<source-id>
connect-backup --instance <target-id> restore --into-another-instance --type flows s3://my-bucket/backups/<source-id>/flows/Sales.json
```

Prompts are restored with their audio from a backup in S3: `--type prompts --create` makes one the target lacks, and
`restore --all --create-missing` makes every missing prompt before the flows that play them. From a local folder
Connect can't be given new audio, so `restore --all` skips each prompt whose audio would have to be written (and one
it would make), with a warning naming it, restores the rest and exits non-zero; a flow that plays a skipped prompt
then needs it in the target first. Restore from the backup in S3 (`aws s3 sync` the folder up first) to restore them
too; see [How are prompts restored?](#how-are-prompts-restored).

## How are routing profile queues restored?
With their routing profile: restoring `routing-profiles/<name>.json` also reads the profile's queues from
`routing-profile-queues/<routing-profile-id>.json` in the same backup (folder or S3 prefix), so restore from a whole
backup, not a lone copy of the profile's file. Restore reads both before it changes anything. It lists the profile's
queues, associates those the backup holds that it doesn't have and updates the priority and delay of the rest; queues
added since the backup are left.

## How are flows restored?
In place, by the flow's ID (in another instance, by its name), restore puts back its content and tags, and publishes it. The flow keeps the name, description
and state (active or archived) it has now: change those in Connect, or use `--create` to make a new flow from the backup,
archived if the backup's is. Connect refuses any change to an archived flow, so restore makes it active first, and archives it
again once it's restored or if that fails: calls can reach it in between.

## How are flow modules restored?
From a module's file in `flows-module/`; a file that isn't a module's (a flow's, say) is refused before any change. In
place, by the module's ID, restore puts back its name, description and state (active or archived) with
`UpdateContactFlowModuleMetadata`, and its content and settings with `UpdateContactFlowModuleContent`. Connect refuses
any change to a module that's archived, so restore makes it active first, and archives it last if the backup's is, or if the
restore fails: flows can use it in between. A module
backed up with no description or settings keeps the ones it has. With `--create` it makes a new module with the
backup's content, description, settings and external invocation setting, archived if the backup is. The external
invocation setting isn't restored in place (Connect has no call to change it). Its versions and aliases are restored
separately ([below](#how-are-flow-versions-and-aliases-restored)).
What the content refers to by ARN (prompts, queues, Lambda functions) must exist in the instance; in another
instance it's matched by name ([Restoring to another connect instance](#restoring-to-another-connect-instance)).

## How are flow versions and aliases restored?
From a flow's file in `flow-versions/`, or a module's in `flow-module-versions/`, onto the flow or module, which must
exist (restore it first; `restore --all` does). What's said of flows here goes for modules too.

**Versions.** Connect numbers versions itself, never changes one, and makes one only from the content the flow has
published at that moment. So restore first looks for each backed-up version among the flow's own: by number in the flow
it came from, by content elsewhere (the editor's layout is ignored). One it finds isn't made again, so restoring twice
adds nothing. One it doesn't find gets the next number, not its old one.

**Republishing.** Making an old version again means publishing its old content on the flow, making the version, and
publishing the current content again. **Contacts that reach the flow in those seconds run the old content.** So:

- on a flow the instance already had, restore does that only with `--republish-versions`. Without it, a version is made
  only if its content is what the flow has now; any other is left out with its aliases, the rest is restored, and the
  restore exits non-zero naming them.
- on a flow this same `restore --all --create-missing` made, it always does: nothing used the flow before. If such a
  restore stops partway, run it again with `--republish-versions`: the flow is no longer new to it.
- the current content is read first and published over itself, so one Connect no longer accepts (it names something
  since deleted, say) is found before any old content is. It's put back, and read back, whatever fails after, Ctrl-C
  included, with several tries. If that still fails, the restore stops and says which flow is running old content: publish its current
  content at once (`restore --type flows` with its file, or the flow editor).

Limits: a restore that's killed outright (`kill -9`, a lost machine) in those seconds leaves the old content live;
an edit someone else publishes in them is overwritten. Edits saved on a flow and not published stay saved when a
restore publishes the flow's content (checked against Connect in December 2026), but making a version of a flow that has
some hasn't been tried. Use `--republish-versions` when the flow is quiet.

**Aliases.** Each backed-up alias is pointed at the flow's version matching the one it had, by its own number there. An
alias is matched by ID in the flow it came from, else by name, and made if the flow has none. **An alias is live
routing: moving one changes what its callers reach**, with or without `--republish-versions`, so run `--dry-run` first: it prints
each alias's change (`alias "live" changed: version 7 → 5`). The numbers a dry run gives versions it would make are
estimates.

A version whose content names another version or alias of its own flow is made after it, naming it by its new number or
ID where it was made again. Versions are then made in rounds, with the flow's current content put back after each: each
extra round publishes the current content twice more (over itself first, then after the old content).

Versions and aliases the flow has and the backup doesn't are left alone.

**In `restore --all`,** versions and aliases go after the flows are published. A queue, quick connect, flow or other
object that names one the instance doesn't have yet names the flow alone until then, and is restored again after. If
the version or alias can't be restored, the restore is refused before anything changes, saying why. Two cases are
passed over instead, and named at the end, with the object left naming the flow alone: versions that name each other,
in one flow (or one that names itself, or an alias pointing at it) or between two flows whose versions each name the
other's, where the instance doesn't have them; and one that Connect refuses to make once the restore is under way.

## How are phone numbers restored?
In place only, from a phone number file (`{PhoneNumber, FlowAssociation}`), to the number the instance has claimed, or one
of its traffic distribution groups has (as AWS documents it: this has never been run against a real group):
in the instance the backup came from, by its ID, or else by the number itself (released and claimed again since, it
has a new ID); in another, by the number. Restore puts back its
description and the flow it's routed to (that flow must exist in the instance: by ID, or by name in another), and adds
its tags. A number claimed to a traffic distribution group is named by its ARN, so it can be restored from either of the
group's Regions. It never claims or releases a number, so a number the instance hasn't claimed (released, or moved to another
instance, since the backup) is refused before any change (skipped, by `--all`), and so is `--create`. Messages name a
number by its backed-up ID, not the number, and leave the number out of its file's name. A backup with no description, or routed to no flow, leaves the number's description, or
flow, as it is.

## How are email addresses restored?
From an email address file, in place, to the address of the same ID in the instance the backup came from (or, if it was
deleted and made again, the same address), or the same address in another. Restore puts back its display name and description (one the backup has none of is left as it is),
its alias and its tags. With `--create ADDRESS` it makes a new address with them, whose email domain must be set up in
the instance first: Connect refuses it otherwise, and the error says so. Making one needs SES and IAM permissions too
([restore IAM table](iam-policy.md#for-a-restore-and-rename-flows)). An alias serves one address, so it goes with the
backed-up address only, not with one made under another. An address has one alias at most: when the instance's has a
different one, that one is kept, everything else is restored, and the restore fails, naming both by their IDs. The flow
that handles mail sent to an address isn't backed up, so set it on a new address yourself.

With `--all --create-missing`, an address the instance can't make is skipped with a warning, the rest is restored
without it, and the restore ends in an error naming it. If a flow, flow module or rule names that address, the restore
is refused instead, naming both, with nothing but email addresses changed: missing ones are made before anything else. Any other failure to make one (denied,
throttled, a limit) stops the restore there too, with nothing but email addresses changed. Messages name an address by its backed-up ID,
not the address, though an error from Connect may hold it.

## How are queues restored?
From a queue file of v0.6.0 or later (`{Queue, QuickConnects}`); an older one is refused. One without `QuickConnects`
(the backup couldn't list them) restores everything else and leaves the queue's quick connects as they are. In place, by the queue's ID,
restore puts back the name, description, hours of operation, maximum contacts, outbound caller ID and outbound flow,
and status, then makes the queue's quick connects the backed-up ones: those added since are removed and those removed
since are put back. With `--create` it makes a new queue with the backup's settings and quick connects. The hours, the
outbound flow, the caller ID number and the quick connects must exist in the instance: by ID in the instance the backup
came from, by name in another ([Restoring to another connect instance](#restoring-to-another-connect-instance)). So must the
queue's email addresses: its default outbound one is set to the backup's, and those it lacks are added, but none is
removed, nor a default the backup has none of. A queue can have 50, or 49 with no default outbound one: one that would end up with more is refused before it's
changed (by `--all`, restored with its email addresses left as they are, and named at the end). A backup without `EmailAddresses` (from before v0.10.0, or the backup
couldn't list them) leaves them as they are. If `--create` fails after the queue is made (setting a disabled queue's
status, or adding its quick connects or email addresses), the error names the new queue's ID: restoring the file again in place would write to
the backed-up queue, and with `--create` again would fail on the name, so finish the new queue by hand or delete it
first.
A routing profile's `--create` says the same when adding its queues fails.

## How are quick connects restored?
From a quick connect file (as `DescribeQuickConnect` gives it). In place, by the quick connect's ID, restore puts back
the name, description and configuration: its type, its destination (a user, a queue, a phone number or a flow) and the
flow it uses. With `--create` it makes a new quick connect with the backup's description and configuration. The user,
queue and flow must exist in the instance: by ID in the instance the backup came from, by name in another
([Restoring to another connect instance](#restoring-to-another-connect-instance)); a phone number is restored as it is.
Which queues offer the quick connect is restored with the queues (`--type queues`).

## How are hours of operation restored?
From their file alone, written by v0.6.0 or later (`{HoursOfOperation, Overrides, ChildHours}`; an older file is
refused: back up again). In place, the hours get the backup's name, description, time zone and weekly hours, and end
with exactly the backup's overrides: one the backup doesn't hold is deleted, one that differs is updated, one that's
gone is made again (with a new ID), and one that matches is left alone. An override that's already over has no effect
any more, so if Connect refuses to make or change one, it's left out, or left as it is, with a warning, and the restore
still succeeds (exit status 0). One moved since the backup to a date that hasn't passed isn't over, and one that
repeats never counts as over: refusing either stops the restore. The hours they inherit from (their parents)
and the hours that inherit from them (their children) are linked and unlinked to match the backup, so restoring one
hours file can change another's parents. With `--create`, new hours are made under the new name with the backup's
overrides and parents; the children stay with the hours they were backed up from. The parents and children are matched
by ID in the instance the backup came from and by name in another, the overrides by ID or else by name (so one made
again is updated, not made again, by the next restore). A description added since the backup is kept: Connect's update
leaves out what the backup doesn't hold.

## How are security profiles restored?
From a profile's file in `security-profiles/` (written by v0.6.0 or later, with every list; a file missing one is
refused). In place, restore reads the profile and its lists first and sends `UpdateSecurityProfile` only with what
differs from the backup: its description, permissions, applications, flow modules, AI agents, access control tags,
tag and hierarchy restricted resources, access control hierarchy group and granular access control. Lists are compared
in any order, and one that differs is replaced whole (emptied, if the backup's is empty); a profile that matches the
backup isn't written at all. The description, hierarchy group and granular access control are put back only when the
backup holds them. Connect can't rename a profile, so it keeps the instance's name, and a profile AWS manages (type
`AWS_MANAGED`) is left as it is, never restored or copied. With `--create`, a new profile is made with everything the backup holds. The flow
modules and the hierarchy group must exist in the instance: by ID in the instance the backup came from, by name in
another ([Restoring to another connect instance](#restoring-to-another-connect-instance)). AI agents are named by
their ARN, which isn't the instance's, so they're sent as backed up: into another account or Region, Connect refuses an
agent that isn't there, and the restore stops at that profile (`restore --all` by then has restored everything but
that profile, any security profiles after it, the phone numbers, the vocabularies and each language's default one).

## How are agent statuses restored?
From a status's file in `agent-statuses/`. Only a custom status (type `CUSTOM`) is restored: the instance's own
Available and Offline can't be made or changed this way, so their files are skipped, with a message. In place, the
status gets the backup's name, description, state (enabled or disabled) and display order with `UpdateAgentStatus`;
with `--create`, a new status is made with them. In another instance the status restored over is the one of its name
there ([Restoring to another connect instance](#restoring-to-another-connect-instance)). Connect can't delete an agent
status, so one made by mistake can only be disabled.

## How are rules and evaluation forms restored?
An evaluation form's active version is locked, so `--type evaluation-forms` restores the backed-up version as a new
version of the form, made from its latest (or the latest version itself, while that's an unlocked draft), and activates
it when the backed-up version was the active one. A backed-up draft leaves the form's active version, if it has one,
active. A form whose active version has the backed-up active version's content already gets no new version, and a newer
draft of it is left alone. Otherwise an unlocked latest draft is overwritten, with a warning (`--dry-run` prints it too)
unless it's the backed-up version itself, in the instance it came from: the backup doesn't hold that draft. With
`--create`, a new form is made under the new title (and activated likewise). In another instance the
form restored over is the one of the same title there, and the users its review notifications go to are mapped by name.
An answer option scored 0 in a scored form is sent with its score of 0, which the AWS SDK would otherwise leave out
(Connect then refuses the form: "Answer options must define a score"), and so is a section's or question's weight of 0
where those beside it have weights. Two forms may share a title. In the instance the backup came from, `restore --all`
matches each by its ID, and never takes one for the other when one is gone. In another instance, where only the title
could tell them apart, it refuses them, unless `--create-missing` is given: then a form there of that title is restored
over with the first of them, and the others are made. If the instance has several of that title, it's refused: so
a second such restore is too, once the first has made them.

`--type rules` restores a rule's conditions, actions, publish status and pre-evaluation filters with `UpdateRule`;
Connect can't change a rule's event source, so the rule keeps its own (`--create NAME` makes a new rule with the
backed-up event source). In another instance the rule restored over is the one of the same name there, and what it
names by ID is mapped by name: the flow a task action starts, the users a notification goes to (and those it
excludes), the form an automated evaluation submits, the definitions an information extraction uses, and each ID in
its conditions (Connect's rules language names queues, routing profiles, task templates and the like by ID), found by
looking it up among the backup's objects. An ID in the conditions that's no backed-up object's (a value that merely
looks like an ID, say), a Cases action (its template and fields aren't backed up) or an event source that's a
third-party integration (with `--create`) can't be mapped, and refuses the restore before
anything changes. In the instance the backup came from, everything is sent as it was backed up, but for the IDs of
objects the restore has just made again (`--all --create-missing`), which become the new ones. `restore --all`
restores evaluation forms and then rules after the flows, users and queues they name, and doesn't restore again a
prompt, form or rule it has just made with `--create-missing`.

## How are vocabularies restored?
Connect can make and delete a custom vocabulary, but not change one. So `--type vocabularies` looks for the
vocabulary by its ID, or by its name in another instance or when it was made again since, and:

- **The same language and content:** it's left as it is, but for its tags.
- **Another language or content:** the restore is refused. It never deletes a vocabulary, since the language would have
  neither until Connect had made the new one, or for good if it couldn't. Delete it yourself and restore again, or
  keep both with `--create` and another name.
- **Not there:** the restore is refused, saying to use `--create NAME`, or `--all --create-missing`. A name the
  instance has already is checked as above, not made twice, so the command can be run again.

Connect takes minutes to make one. The restore waits until it's `ACTIVE`, for up to 20 minutes, and fails with
Connect's reason if it couldn't be made (`CREATION_FAILED`: delete it before restoring again). After 20 minutes the
restore fails, but Connect goes on: run it again later to check it.

`--type default-vocabularies` sets each language's default to the backed-up vocabulary, by name in another instance. A
language the backup has no default for keeps its own, with `--remove-extras` too. If the instance lacks one of the
vocabularies, nothing is changed.

`restore --all` starts making the missing vocabularies early (with `--create-missing`) and waits for them at the end,
then sets the defaults. One that differs, or that Connect can't make, is skipped with a warning, the rest is restored,
and the restore exits non-zero listing it. A default is matched by name alone, so it's set even to a vocabulary whose
content differs from the backup's.

An instance can have up to 20 vocabularies, and each needs a name of its own.

## How is proficiency routing restored?
Predefined attributes are named, with no ID, so `--type predefined-attributes` restores over the attribute of the same
name, in this instance or another, and refuses one the instance hasn't (`--create NAME`, or `--all --create-missing`,
makes it). Its values are replaced by the backup's whole list. A read-only attribute is left alone, and so is one of
Connect's own (named `connect:…`, such as `connect:Language`), which every instance has and Connect won't let a
customer change.

A user's proficiencies name attributes and values by name, so they need no mapping, but the instance needs the
attributes (`restore --all` restores them first). The user's proficiencies are listed: those it lacks are associated
and the rest given the backup's level; one it has that the backup doesn't is left. A user file from an older version,
without `Proficiencies`, leaves them as they are.

A routing profile's agent availability timer is set from its file, when the file has one. Its manual assignment queues
(`routing-profile-manual-assignment-queues/`) are matched by name like its other queues; those it lacks are associated,
and none are removed. A backup without that file (one older than v0.9.0, or one whose list of them failed) leaves them
as they are, with a warning. From S3, a restore that may not list the bucket gets
403 for a missing file, so a file it can't read is taken as missing too; one the bucket's list shows is there is
refused instead, before any change.

## How are task templates and views restored?
A task template restores in place by its ID (in another instance, the template of its name there), or with `--create
NAME` as a new one: its description, fields, their defaults and constraints, status and the flows it names (its flow
and self-assign flow) and the flow module its wrap-up hook runs, each mapped to the flow or module of the same name in
the instance restored into, which must exist there. The backup's fields are sent as the whole list; a default quick
connect (the ID or ARN in a `QUICK_CONNECT` field's default value) is, in another instance, mapped to the one of the
same name, or left out with a warning when there's none. In the instance the backup came from it's sent as it is,
without checking that it still exists (one `--create-missing` has just made again gets its new ID). Any other default
is sent as it is in either. Constraint and default lists the backup lacks are sent empty, as Connect refuses them
missing. Connect's create takes no tags, so a new template is tagged once made. `restore --all --create-missing` makes
a missing template right after the flows it names are made (saved), naming them but not its wrap-up module (Connect
refuses a template naming no flow), so a flow can name the template, and restores it whole once those flows are
published and the modules made.

A view restores its name, description and content (its template and actions; Connect works out the input schema),
with its status, from the top of its file: a published view (`Status: PUBLISHED`, its newest content the published
one) is published, and a view only saved (`Status: SAVED`) is saved. A view published and then edited and saved has
its published content (`Published` in its file) published first and the edits saved over it, so it gets both back (if the
second call fails, the view holds the published content alone until the restore runs again). Its versions aren't
restored: Connect numbers each version as it's made. A view refers to nothing restore maps, but a flow can name a view
or a task template by ARN: in another instance those ARNs are mapped to the objects of the same name, a view's version
qualifier (`:$LATEST`, `:2`) kept as it is, so a flow naming a numbered version of a view that restore made, or that
the other instance numbers differently, can fail to publish: point it at `$LATEST`.

## How are custom metrics, test cases and extraction definitions restored?
Each restores in place by its ID (in another instance, over the one of its name there), or with `--create NAME` as a new
one. Its tags go back too. Restoring again writes the same again and makes nothing twice. Two of one name in the other
instance are refused, as which one is meant isn't known: Connect doesn't say that the names of custom metrics and test
cases are unique.

**Published, then edited.** Connect keeps a custom metric's or test case's published version apart from an edit that's
only saved. Where the backup holds both (`Published` in its file), the published one is written first, and the saved one
after it, so you get both back. If the second write fails, the restore fails and says that only the published part is
restored: run it again. Where the backup holds one version, only that one is written:

- An item only saved in the backup isn't unpublished if it has been published since.
- An edit saved since the backup of a published item may stay as the item's saved version.

In another instance both versions get the newest name, the one the item is matched by.

**Custom metrics.** An ID or ARN in a metric's filters (a queue's, say) is mapped to the object of the same name in the
other instance. One that's no backed-up object's can't be, and the metric is refused before anything changes. Connect's
own metrics, which a custom metric is worked out from, are the same in every instance.

**Test cases.** Restore never runs a test case. In another instance:

- The flow it starts at, and each object its content names by ID or ARN, becomes the one of the same name there. A Lambda
  function it names must be associated with that instance.
- Its phone numbers, the ones it calls from and to and any in its content, must be that instance's. A number belongs to
  one instance at a time, so a test case that calls one can't go into another until the number has moved there.
- An ID in its content that's no backed-up object's is refused, unless the content uses it to name one of its own steps
  or it's in the content's `Metadata`.
- In its initialization data, the attributes the test sets, an ID or number that's no backed-up object's is kept as it is.

A test case with anything that can't be mapped is refused whole, before anything of it changes. In the instance the
backup came from, it's sent as it was backed up. Connect checks a published test case's content, and refuses one that's
no longer valid. A synthetic customer added since the backup is kept if the backup has none, as Connect has no way to
take one off.

**Extraction definitions.** The name, label, prompt hint and what to do when nothing is found. A definition refers to
nothing else, but rules can name one, so `restore --all` restores them before the rules.

With `restore --all`, a custom metric or a test case that can't be restored is passed over with a warning, the rest is
restored, and the restore exits non-zero naming it. The exception is a name that two of them share, in the backup or in
the other instance: which one is meant can't be told, so the restore stops before it changes anything.

In another instance, content that names one of these three by its ARN is matched to the item of the same name. A flow,
flow module or task template that does so needs the item to be there already: `--all --create-missing` makes these
three after those, so it stops before it changes anything. Restore the item first, with `--type` and `--create`.

## How do I restore a Lex V2 bot's definition?
From its `.json` in `lex-v2-bot-definitions/`, which a backup with `--lex-bots` makes ([what's in it](backing-up.md)),
with the `.zip` files beside it:

```
connect-backup --instance <instance ID> restore --type lex-v2-bot-definitions <backup>/lex-v2-bot-definitions/<bot>.json
```

**It always makes a new bot,** and never changes one that's there, which other instances and applications may use. The bot
gets its old name, or the one you give with `--create`; if Lex has a bot of that name, the restore is refused. To go back
to an old definition of a bot you still have, restore it under another name, compare them, and move the flows over.

The restore reads and checks everything first, then:

1. imports each version the backed-up aliases point to, oldest first, builds its languages and publishes it. Its number is
   a new one. An alias on the draft has the new bot's draft.
2. makes each backed-up alias on the version made from its old one, with its Lambda functions, conversation logs and sentiment
   analysis setting. The test alias (`TestBotAlias`), which every bot has, is only given its settings.
3. associates those aliases with the instance, and prints each one's old and new ARN.

Builds can take minutes each; one thing not done in 20 minutes fails. A restore that fails or is stopped after the bot is
made leaves it unfinished, and names it: delete it in Lex before you try again. But if only
associating an alias fails, the bot is whole: keep it, and associate the alias the error names in Connect. An alias on the draft
needs the draft to build, so one that was backed up half-edited can fail the restore. `--dry-run` does all the checks and prints
the plan. Your credentials need [Lex's import permissions](iam-policy.md).

**What's left to you:**
- **Flows.** The new bot and aliases have new IDs, so new ARNs. Flows already in the instance still name the old ones: point
  them at the new ones, or restore them from the backup, which [does that](#how-are-lex-v2-bots-in-flows-mapped) for a bot of
  the same name.
- **Lambda functions' policies.** A function must let Lex (`lexv2.amazonaws.com`) invoke it for the new alias's ARN. The
  restore warns of each function an alias calls, and doesn't check that it exists or change its policy.
- **The IAM role** isn't made. Without `--lex-role <role ARN>` the bot gets the role it had, which must still exist.
- **Tags** aren't in the backup.
- **A network of bots** is refused: make it in Lex.

**Into another instance** (with `--into-another-instance`), the bot is made in that instance's account and Region. From
another account it needs `--lex-role` with a role of the new account. When the account or Region changes:
- a Lambda function in the bot's old account and Region becomes the one of the same name in the new
- conversation logs are left out, with a warning, as their log groups and buckets are the old account's or Region's
- anything else the bot's own content names there, such as a Kendra index or a Bedrock knowledge base, is restored as it is,
  with a warning: change it in Lex

**Which version.** The `.json` has each alias's `BotVersion`, and the restore uses the `.zip` files of those, not others that
earlier backups left. But if the last backup warned that one of the bot's aliases is gone from Lex, the `.json` is from
before that, and an alias may have moved to a newer version since: the backup's `common/lex-v2-bots.json` has each
remaining alias's current one.

## How are Lex V2 bots in flows mapped?
A flow names a Lex V2 bot by its alias's ARN. A bot that's made again has new IDs, and so has the same bot in another account
or Region. So for each alias a restored flow, flow module or anything else names, in the same instance or another:

- one the instance still has, and Lex too, is kept. If Lex can't be asked (the role isn't allowed to), it's kept with no
  warning.
- otherwise the restore looks up its bot's and alias's names in the backup's `common/lex-v2-bots.json`, and uses the alias of
  those names associated with the instance. It prints the old and new ARN.
- when there's none, or more than one, or the names can't be read, the ARN is left as backed up, with a warning. Connect may
  then refuse to publish the flow. For a data table's values, only how many were left is said.
- a flow version restored before its bot was made again is still matched, and keeps naming the old bot, with a warning: a
  version can't be changed.

So restore or associate the bots first, then the flows. A bot restored under another name (`--create`) isn't matched, nor is
anything from a backup made before v0.17.0, which has no names: point those at the bot by hand.

## How are the instance's Lambda functions, Lex bots and attributes restored?
In place only, from their own file in `common/`, named as the backup names it (`--create` is refused: there's nothing to
copy; a file named otherwise, such as `lex-bots.json` given for `--type lex-v2-bots`, is refused before any call). The
files don't name the instance, so the restore reads `common/instance.json` beside the file and refuses one backed up
from another instance than `--instance`, or one without it: nothing in them is matched by ID, so another instance's
backup would replace this one's functions, bots and attributes. Each Lambda function or Lex bot the backup holds that
Connect doesn't list is associated; one Connect lists that the backup doesn't hold is kept, unless you pass
`--remove-extras`. One already associated, or already gone, counts as done. With `--remove-extras`, missing ones are associated
before extras are disassociated, so flows keep working during a swap; an instance at Connect's limit on functions or
bots refuses the new ones, and a second run associates them once the first has disassociated the extras. A Lex V1 bot is matched by name and Region, a V2 bot by alias ARN. Only the attributes
whose value differs from the backup's are updated. One that fails, such as an attribute your role may not change (the
calling ones, say: `INBOUND_CALLS`, `OUTBOUND_CALLS`, `EARLY_MEDIA`, `MULTI_PARTY_CONFERENCE` and
`HIGH_VOLUME_OUTBOUND`) or one not available in the account or Region, is logged as a warning and skipped, as is an
association that fails; the rest still go ahead, and the restore then exits non-zero naming each one it couldn't
restore. The functions and bots belong to the account and Region, so restore puts back the ARNs and names the backup
holds, and only into the instance the backup came from: another instance's backup is refused, since these files
name the instance's own settings, with nothing matched by name (they aren't part of `restore --all` either).

Since v0.9.0 a function or bot the instance lists that the backup doesn't hold (an extra, added since the backup) is
kept, and logged as kept; `--remove-extras` disassociates it, so the instance ends exactly as the backup holds it.
Before v0.9.0 extras were always disassociated, so restoring an older file could disassociate a function or bot a flow
added since then uses.

## How is the instance's integration config restored?
Each type from its own file in `common/`, named as the backup names it (`--create` is refused, and a file named
otherwise, or that isn't a list, is refused before any call). Unlike the Lambda functions, Lex bots and attributes,
these restore into any instance (another one with `--into-another-instance`): nothing in them is matched by the backed-up instance's IDs, but for authentication
profiles. One that fails is logged as a warning and skipped, and the rest still go ahead; the restore then exits
non-zero naming each one it couldn't restore. In `restore --all` a type whose restore fails or is refused (Connect's
limit on security keys, a call the role may not make, a profile or bucket the target lacks) is passed over, the rest
of the backup is restored, and the restore exits non-zero naming it, as for prompts.

- **Approved origins** and **security keys** (matched by the key's PEM, not its association ID) are associated where the
  instance lacks them. Connect holds at most two security keys: an instance at the limit refuses a new one until an
  extra is removed (`--remove-extras` disassociates extras after the associations, so a second run then succeeds).
  `restore --all` restores them only into the instance the backup came from; `--type`, with
  `--into-another-instance`, restores them into any.
- **Integration associations** are matched by type and integration ARN; a missing one is created with the backed-up
  source application name, URL and type, and each gets its backed-up use cases, matched by type. With
  `--remove-extras` an extra use case is deleted, and an extra association has its use cases deleted, then itself.
  Connect may refuse to create some integration types through its API (ones the console sets up with other services):
  those are logged and skipped. An association backed up without its use cases (they couldn't be listed) keeps the
  instance's. The integration ARNs are the account's: restoring into another account or Region names the backup's.
- **Authentication profiles** can't be made or deleted (Connect has no call for it), so each backed-up one is matched
  to the instance's profile with its ID, or in another instance the one of its name; a profile with neither refuses
  the restore before any change, naming them all. Only a profile whose settings differ is updated (name, description,
  allowed and blocked IP ranges, session inactivity duration and handling; not the deprecated periodic session
  duration). Only the settings the backup holds are compared: one it leaves out, or an empty IP range list, stays as
  the instance has it, and an update sends it as it is there. A backed-up IP range list is added to the instance's, so a range allowed or blocked
  since the backup is kept; with `--remove-extras` it replaces the instance's list. Two exceptions keep access from
  changing by surprise: an instance with no allowed ranges (every address allowed) is left so, unless
  `--remove-extras` is given, when the backed-up list is put in place; and a backed-up allowed range the instance now
  blocks, by itself or within a wider one, isn't added back to its allowed list. (One it blocks only part of is: Connect
  gives blocked addresses precedence, so that part stays blocked.)
- **Attached files configurations** are updated, per attachment scope, where the allowed extensions or the size limit
  differ.
- **Storage configs** are restored per resource type the file holds; a resource type it doesn't hold is left alone. A
  backed-up config the instance has already (the same in all but its association ID) is left alone; one it hasn't
  replaces the instance's config of the same storage type (S3, Kinesis stream, Firehose), or is associated where there's
  none. Switching a resource type to another storage type (contact trace records from a Kinesis stream to Firehose,
  say) is left to the console: Connect may refuse the second config. A Kinesis video stream config that differs is
  left, with the rest restored, and the restore exits non-zero saying so: Connect lists its prefix with the instance's
  alias added and adds it again to a prefix it's given, so it can't be sent back unchanged. A config the backup doesn't hold is never disassociated, `--remove-extras` or not:
  that would stop recordings or records being kept. **The buckets and streams must exist first:** before any change,
  restore checks each bucket, Kinesis stream and Firehose stream a change names (`HeadBucket`, `DescribeStreamSummary`,
  `DescribeDeliveryStream`), and refuses the restore, naming every one that doesn't exist. A check that can't tell
  (access denied, a bucket in another Region) is logged and left to Connect. A KMS key a config names isn't checked: Connect refuses one that doesn't exist
  or that it may not use. `restore --all` restores storage configs only into the instance the backup came from.

## How are prompts restored?
A prompt's file in `prompts/` is restored with its audio, the file beside it of the same name (`<name>.wav`, or the
extension Connect stored it with). In place, restore reads the prompt and downloads its audio first, and `UpdatePrompt`
sends only what differs: the name, the description and the audio, compared byte for byte. A prompt that matches the
backup isn't written at all. With `--create` a new prompt is made, with the backup's audio. Into another instance the
prompt restored over is the one of its name there. If a prompt's audio has changed its extension between backups, both
files are there: restore uses the one the manifest gives. Where the manifest doesn't name it (the last backup couldn't
download the audio), where there's no manifest, or with `--include-older-files`, it uses the one written last, and of two of
the same time the `.wav`. That's a guess: copying a folder can lose the times, and a backup to S3 doesn't write audio again
that's already there, so restore says which file it used. Backing up again with v0.16.0 or later records which it is.

Connect takes a prompt's audio only from S3. The `CreatePrompt` API reference describes `S3Uri` as "The URI for the
S3 bucket where the prompt is stored. You can provide S3 pre-signed URLs returned by the GetPromptFile API instead of
providing S3 URIs." So new audio is given to Connect as the S3 URI of the backup's own audio object
(`s3://bucket/prefix/<instance-id>/prompts/<name>.wav`). Restoring new audio, or making a prompt with `--create` or
`--all --create-missing`, therefore needs the backup in S3.

The credentials running the restore need `s3:GetObject` on the backup's prompt audio objects. No bucket policy for
Connect is needed when the bucket is in the instance's own account: the integration test restores a prompt's audio
from a test bucket whose policy grants Connect nothing, so Connect reads the object with the caller's own S3 access.
For an SSE-KMS bucket the credentials presumably also need `kms:Decrypt` on the bucket's key; that's inferred, not
verified. A bucket in another account or another Region is untested.

From a local folder, `--type prompts` refuses a prompt whose audio differs from the instance's, before
any change, asking for the backup in S3 (`aws s3 sync` the folder up first); one whose audio matches restores from
anywhere. `restore --all` from a local folder skips such a prompt instead, and one `--create-missing` would make, with
a warning naming it, and restores everything else; it then exits non-zero, listing every prompt skipped. It skips a
prompt with no audio file in the backup the same way, from S3 too (its backup couldn't download the audio). Anything that
names a prompt it didn't make (a flow, in another instance) can't be matched, and the restore refuses it before any
change, as for any object missing from the target. A
backup to stdout, or one made before v0.6.0, holds no audio, so its prompts can't be restored. With `--all`, an old
`prompts/prompts.json` list left in the folder is skipped.

## How is the user hierarchy restored?
In two parts. `--type user-hierarchy-structures` restores `common/user-hierarchy-structures.json`, the level names, in
place: a level the backup doesn't hold is removed, which Connect refuses while the level has groups, and a backup with
no levels (of an instance that had no hierarchy) is refused rather than remove the hierarchy; `restore --all` passes over
one, leaving any hierarchy the instance has, and passes over groups left from an earlier backup as it does any [older
file](#which-files-does-restore---all-use). Where it can't tell they're older (a backup made before v0.16.0, or with
`--include-older-files`) it refuses the backup: delete those files first. `--create` doesn't apply to it. `--type user-hierarchy-groups`
restores one group file: in place, by the group's ID, it puts back the group's name (Connect can't move a group to
another parent); with `--create` it makes a new group of that name under the backup's parent group. Restore the
structure first, and a parent group before its children, or the whole backup with `restore --all`, which does (and
with `--create-missing` makes a group whose parent was deleted again, then the group under it). The parent is named by
ID in the instance the backup came from and by its path of names in another. A user's group is restored with the user.

Groups of one name under different parents have a file each, `Team.json` and `Team~<id>.json`: each file's
`HierarchyPath` says which group it holds. A folder backed up into again can also hold files that are out of date, and
a restore that reads the whole folder passes them over. With a manifest it goes by that
([above](#which-files-does-restore---all-use)). Without one, or with `--include-older-files`:
- **Two files of one group** (it was renamed, or shared its name once): the one with the later `LastModifiedTime` is
  used. Where the times don't settle it, `Team.json` is used before `Team~<id>.json`; two files with different names for
  the group are both restored, so delete the one that's out of date.
- **Two groups with one path** (one was deleted and another made there): in the instance the backup came from, the one
  still there is used. Otherwise, if they had different parents, their parents' own files are looked at first, since
  renaming a parent changes a group's path but not its `LastModifiedTime`. A group whose parent has another path now is
  passed over, and so is one whose parent has no file in the backup when the other's has the path. Of parents with one
  path, the current one is chosen the same way, up to the top level, then by the later `LastModifiedTime`. Where the
  parents don't settle it (the same parent, neither with a file, both with another path now, or no times or equal
  ones), the group with the later `LastModifiedTime` is used. With `--all`, what was in the other goes to the one used.
  Where nothing settles it (no time, or the same one), they're refused as ambiguous before anything changes.

## How are traffic distribution groups restored?
**This moves live calls and agents between Regions**, so try it with `--dry-run` first. For the same reason `restore
--all` leaves the groups alone, and says so: a whole restore often follows an outage, and would send calls back to the
Region they were moved away from. Restore each group's file from `traffic-distribution-groups/` with
`--type traffic-distribution-groups`.

- **The group must be there.** Making one is a decision for the account, so restore never does: `--create` is refused,
  and so is a group the instance doesn't have. It's matched by its ID, or, if it was made again or is another
  instance's, by its name; the default group is matched to the default group. A group whose status isn't `ACTIVE` is
  refused, `UPDATE_IN_PROGRESS` included, which is temporary: try again later. Its name, description and tags aren't restored.
- **Agents first.** Those the group lacks are associated, before any calls move. One added since the backup is kept, and
  logged; `--remove-extras` takes it out. In another instance they're matched by username, and one with no match
  refuses the restore. If Connect won't add one, the rest are still added, the distribution is left as it is, so no calls
  move to a group without its agents, and the restore exits non-zero: run it again. One deleted since the backup can't be
  added at all, so the distribution is still restored, and the restore exits non-zero.
- **Then the distribution**, if it differs: each Region's share of the calls and of the agents, and for the default group
  which Regions take sign-ins and queued callbacks (Connect lets no other group set those). The group must be between the
  same two Regions as the backup's, or the restore is refused.
- **Which Region to run in.** AWS says to change a distribution from the Region that should take the calls, so give that
  one as `--region`, with the same `--instance` (a replica has its source's ID); restore warns when the backup sends no
  calls to the Region it runs in. Connect changes a group's agents only in the Region the group was made in: from the
  other one, the distribution is restored, and the restore exits non-zero if any agent needed changing, naming the Region
  to run it in.

**Cross-region routing** (`common/cross-region-routing.json`) isn't restored: Connect can only turn it on or off for
every Region at once, which changes which agents live contacts reach. To change it yourself, use Connect's
`UpdateCrossRegionRouting`.

The restore follows AWS's documentation; it hasn't been tested against a real group, which needs an instance with a
replica in another Region.

## How are workspaces restored?
A workspace restores in place by its ID (in another instance, the workspace of its name there), or with `--create NAME`
as a new one. Only what differs is written, in this order: its name, description and title; its theme's colours and
fonts; its images; its pages; who it's assigned to; who can see it; then its tags.

- **Everything it names is matched first.** In another instance, each page's view and each assigned user and routing
  profile is the one of the same name there. In a page's `InputData`, the ARNs and the IDs on their own of backed-up
  objects are mapped too. One that can't be matched, an ID the backup doesn't know included, refuses the restore before
  anything changes. Another service's ARN (a Cases domain's, say) is left as backed up, with no warning. A page showing
  one of Connect's own views shows the same one there.
- **No one is shown a half-restored workspace.** A new one is hidden (`NONE`) as soon as it's made, and gets the backup's
  visibility last. If a part fails, the rest is still restored, but the workspace isn't shown to more people than before.
  The error says what was and wasn't restored, and the visibility it was left with, and the restore exits non-zero.
  Then run it again, first deleting a workspace that `--create` made: Connect keeps workspace names unique.
- **A workspace people already use stays visible while it's restored.** Hiding it would take it from the agents working
  in it, and leave them without it if the restore failed, so they may see it change part by part. To avoid that, set it
  to `NONE` yourself first: the restore shows it again at the end. When the backup's visibility is narrower than the
  workspace's now (`ASSIGNED` and it's `PUBLIC`, say), it's narrowed first, before anything is put in it, and if that
  fails nothing else is changed.
- **Images** are restored from the backup's copy. The links to them in the backed-up theme may be dead, so restore never
  writes them. Changing the theme's colours or fonts sends the workspace's own links back with them, unless one is signed
  or too long: Connect may then drop that image, so it's imported again, from the backup or else as the workspace has it.
  If it can't be read first, the theme is left as it is and the restore says so. An image the backup names but doesn't
  hold is left as it is, with a warning.
- **Pages** are matched by name. A new workspace may already have its system pages (`HOME`, `AGENT_EXPERIENCE`): one
  that's there is updated, and one that isn't is made. A page the backup doesn't hold is kept.
- **Assignments** the workspace lacks are added, and Connect's answer is checked for each. One the backup doesn't hold is
  kept, and logged; `--remove-extras` removes it.
- **What the backup couldn't read** (its pages, assignments or images, left out of the file) is left as the workspace has
  it, with a warning. The workspace is then not shown to more people: check it, and set its visibility yourself.

## How are data tables restored?
A table's definition and its values are restored apart, because flows and people change the values while you work.

**The definition** is the table's name, description, time zone and lock level, its attributes (its columns) and its tags.
`--type data-tables` restores one table's file, in place or with `--create NAME` as a new table, and `restore --all`
restores every table's, before the flows that can name them. Only what differs is written.
- An attribute is matched by its ID, so one renamed since the backup gets its name back; in another instance, or a table
  made again, by its name. One the table lacks is made. One added since the backup is kept, and the output names it.
- Connect refuses to add or remove a primary attribute while the table holds values, and the restore then fails, saying
  which. Changing an attribute's type back can hide values that don't fit it, as Connect gives the default instead.
- **A numeric bound of 0 can't be restored.** The AWS SDK gives a rule that isn't set as 0, so the backup can't tell a
  minimum or maximum of 0 from none. Restore takes 0 as not set, so it never makes a rule nobody set. Where a bound may
  have been 0, it warns when it writes the attribute, naming it: set the bound again in Connect if there was one. An
  attribute that matches the backup isn't written, so a bound of 0 there now stays. A maximum length or number of values
  of 0 is taken as not set too, without a warning.

**The values** are left as they are, and the output says so, unless you add `--data-table-values`, with `--type
data-tables` or `--all`. **It overwrites live values, with no undo**: back up first, and try it with `--dry-run`, which
gives how many values would be added and changed.
- A value is matched by its attribute and its record's primary values. One the table lacks is added, one that differs is
  changed, and one that's the same isn't written. One added since the backup is kept: restore deletes none. A table whose
  primary attributes aren't the backup's is refused.
- An attribute's default belongs to the record with no primary values, and is restored like any other value. A record
  that holds only its primary values has no value to make it with, so it isn't restored, and the output gives how many.
- The values are written 25 to a call (AWS documents no limit) and each one's answer is checked. Each change carries the
  lock version the value was read with, so if somebody has changed it since, Connect refuses it: it's reported as failed,
  not tried again or overwritten. A table whose lock level is `NONE` has no such check, and a change made in the moment
  between the read and the write is lost.
- If any value fails, the rest are still restored, and the restore exits non-zero naming each by its record's ID and its
  attribute. Restore again: it reads the values afresh and writes only what still differs. If it was a new table
  (`--create`), delete that table and run the same command. Without `--create`, the restore writes to the table that was
  backed up (in another instance, the one of its name), not to the new one.
- In a value, or a record's primary value, an ARN of one of the backed-up instance's objects is mapped as in a
  [flow's content](#restoring-to-another-connect-instance), and so is an ID in quotes that an expression gives `XLOOKUP`,
  `ALOOKUP` or `HOOP`. One with no match, or a lookup in another instance that doesn't name its table or hours in quotes,
  stops the restore before it changes anything. Any other ID on its own is left as it is, with a warning.
- Values are never printed or logged, as they may be personal data. Nor is Connect's message when it refuses one, which
  could quote it.

## How are notifications restored?
Making a notification shows it to people again, so `restore --all` leaves notifications alone, and says so. Restore one
from its file in `notifications/` with `--type notifications`.

- **The instance still has it:** its content is put back, if it differs. That's all Connect can change: its recipients,
  priority and expiry stay as they are, and restore leaves its tags.
- **It's gone, or you're restoring into another instance:** it's made again, with its content, recipients, priority,
  expiry and tags, **and shown to its recipients**. It's refused if it has expired. It's refused too if the backup has no
  expiry for it: Connect gives a notification made without one a week from then, so one that ended long ago would be
  shown for another week. So is one with a priority Connect doesn't let anyone set (`URGENT`).
- Its recipients, users or the whole instance, are mapped into another instance: users by username. One with no match stops
  the restore before anything is made.
- If the instance has one with the same content, recipients, priority and expiry already, no other is made, so restoring
  the same file twice shows it once.
- `--create` is refused, as a notification has no name.
