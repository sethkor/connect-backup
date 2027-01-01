# Backing up
[← README](../README.md)

## What is included in the backup
- [X] **Call flows:** one file each in `flows/`, as `DescribeContactFlow` gives it, archived ones included (one
  archived moments before may be missed: Connect finds them by a search). Published ones only: the AWS API can't
  describe a flow that was never published.
- [X] **Raw call flows** (with `--flows-raw`): each flow's and module's content alone in `flows-raw/`, as readable JSON
  without Connect's own metadata ([What is the Raw Flow?](#what-is-the-raw-flow)).
- [X] **Flow modules:** one file each in `flows-module/`, as `DescribeContactFlowModule` gives it, archived ones included.
- [X] **Flow and flow module aliases and published versions:** one file in `flow-versions/` for each flow, and in
  `flow-module-versions/` for each module, that has any, holding its aliases under `Aliases`, as
  `ListContactFlowAliases` gives them, and the versions they point at under `Versions`, as `DescribeContactFlow` gives
  each. `--versions` saves every version, not only those an alias points at (a call and up to 256 KB each). In a
  full backup, finding them lists the flows and the modules a second time, with a call to list the aliases of each (and
  one for its versions with `--versions`). A flow with neither has no file, and the flows' and modules' own files hold
  their current content, as before. The summary counts flows and modules, not versions: one with versions deleted during
  the backup has a file without them, and counts once as written and once as skipped.
- [X] **Routing Profiles** including Routing Profile Queues, the profile's agent availability timer (in its file, as
  `DescribeRoutingProfile` gives it) and its manual assignment queues (proficiency routing's queues agents pick
  contacts from): one file per profile in `routing-profile-manual-assignment-queues/`, named for the profile's ID, as
  `ListRoutingProfileManualAssignmentQueues` gives them, `[]` when it has none
- [X] **User Data** (except Passwords), with the user's proficiencies (proficiency routing) under `Proficiencies` in its
  file, as `ListUserProficiencies` gives them (`[]` when it has none; left out when they couldn't be listed, the user
  then counted as failed)
- [X] **Predefined Attributes** (proficiency routing's attributes, which proficiencies name): one file each in
  `predefined-attributes/`, as `DescribePredefinedAttribute` gives it, its values under `Values.StringList`
- [X] **Task Templates**, active and inactive: one file each in `task-templates/`, as `GetTaskTemplate` gives it, with its
  fields, their defaults and constraints, the flows it names (`ContactFlowId`, `SelfAssignFlowId`), the flow module
  its wrap-up hook runs (`ContactHooks.WrapUpFlowId`) and its tags
- [X] **Views** (customer-managed ones, such as step-by-step guides; Connect's own are the same in every instance): one
  file each in `views/`, with the view's newest content: when that's the content last published, as `DescribeView`
  gives it for the view's ID (its `Status` is `PUBLISHED`); when it's only saved, as `DescribeView` gives it for
  `<view ID>:$SAVED` (its `Status` is `SAVED`), with the content last published under `Published` (left out for a
  view never published); and its versions under `Versions`, as
  `ListViewVersions` gives them (`[]` when it has none; left out when they couldn't be listed, the view then counted
  as failed)
- [X] **User hierarchy groups:** one file each in `user-hierarchy-groups/`, named for the group, as
  `DescribeUserHierarchyGroup` gives it. Where groups under different parents share a name, the one with the lowest ID
  has that file name and each other's has its ID too (`Team~<id>.json`), so a file can hold another of them once one is
  added or deleted.
- [X] **User hierarchy structure:** its level names, in `common/user-hierarchy-structures.json`.
- [X] **Prompts:** each prompt's description in `prompts/<name>.json` and its audio next to it as `prompts/<name>.wav`
  (the extension Connect stored it with), downloaded over HTTPS from the short-lived S3 link Connect's
  `GetPromptFile` gives, so a Lambda in a VPC needs a route to S3. A backup to stdout writes the prompts' JSON only, not their audio. Older
  versions wrote only the list of prompts, to `prompts/prompts.json`; a backup into the same folder leaves that file
  there. Upgrading with your own IAM policy? Add `connect:DescribePrompt` and `connect:GetPromptFile` ([IAM policy](iam-policy.md)): without
  them no prompt is backed up and the backup reports the failures. Restore puts a prompt back with its audio from
  a backup in S3; from a local folder it can't write new audio ([How are prompts restored?](restoring.md#how-are-prompts-restored)).
- [X] **Hours of Operation:** one file each in `hours-of-operation/`, the hours under `HoursOfOperation` (with the hours
  they inherit from, if any), their overrides (holidays and other changes to the usual hours) under `Overrides` and
  the hours that inherit from them under `ChildHours` (older versions wrote the hours alone, at the top of the file).
  Upgrading? Deploy the new `lambda/template.yaml`, or add `connect:ListHoursOfOperationOverrides` and
  `connect:ListChildHoursOfOperations` to your own policy ([IAM policy](iam-policy.md)): without them no hours of operation are backed up
  and the backup reports the failures. Restore them, overrides and parent and child hours included, with
  `restore --type hours-of-operation` ([Restoring](restoring.md)).
- [X] **Quick Connects:** one file each in `quick-connects/`, as `DescribeQuickConnect` gives it, with its destination
  (user, queue, phone number or flow) and the flow it uses. Older versions wrote only the list of quick connects, to
  `quick-connects/quick-connects.json`; a backup into the same folder leaves that file there. Restore them with
  `--type quick-connects` ([Restoring](restoring.md)).
- [X] **Queues** (except the default AGENT queue): one file each in `queues/`, the queue under `Queue` and the quick
  connects its agents can transfer to under `QuickConnects` (older versions wrote the queue alone, at the top of the
  file). Upgrading? Deploy the new `lambda/template.yaml`, or add `connect:DescribeQuickConnect` and
  `connect:ListQueueQuickConnects` to your own policy ([IAM policy](iam-policy.md)): without the first no quick connect is backed up, and
  without the second each queue is backed up without `QuickConnects` ([When something fails](#when-something-fails)) and counted as failed, and the backup reports the
  failures. A queue restores with its quick connects (`--type queues`); one written without them leaves the queue's
  quick connects as they are. The email addresses its agents can send from, its default outbound one included, are
  under `EmailAddresses`, each with its ID and the address; `[]` for none, and left out when they couldn't be listed.
- [X] **Email Addresses:** one file each in `email-addresses/`, named for the address (as `support@example.com.json`), as
  `DescribeEmailAddress` gives it: its display name, description, tags and alias (the ID of the address that forwards to
  it). The flow that handles mail sent to an address isn't backed up, nor the instance's email domains.
- [X] **Security Profiles:** one file each in `security-profiles/`, with the profile's permissions, applications, flow
  modules and AI agents. Restore them with `restore --type security-profiles` ([Restoring](restoring.md)).
- [X] **Phone Numbers:** one file each in `phone-numbers/`, named for the number (as `+10000000000.json`), with the
  claimed number as `DescribePhoneNumber` gives it and the flow it's routed to (`FlowAssociation`: the flow's ID, ARN
  and name, the ARN and name left out for a flow that isn't listed, or when the flows can't be; left out when the
  number isn't routed to a flow). Numbers claimed to one of the instance's traffic distribution groups are included. That
  follows AWS's documentation and has never been run against a real group, so check your backup has them.
  Restore puts back its description, the flow it's routed to and its tags, never claiming a number (`--type
  phone-numbers`, [Restoring](restoring.md)). Upgrading with your own IAM policy? Add
  `connect:ListPhoneNumbersV2` and `connect:DescribePhoneNumber` on `phone-number/*`, and `connect:ListFlowAssociations`
  on the instance ([IAM policy](iam-policy.md)): without them the backup reports the failures. An instance with no claimed numbers needs only
  `connect:ListPhoneNumbersV2`. Numbers claimed to a traffic distribution group need it on `traffic-distribution-group/*`
  too, with `connect:ListTrafficDistributionGroups`.
- [X] **Agent Statuses:** one file each in `agent-statuses/`, as `DescribeAgentStatus` gives it, the instance's own
  Available and Offline included: their `Type` (`ROUTABLE`, `OFFLINE`; custom ones are `CUSTOM`) tells a restore which
  it can't create. Restore the custom ones with `restore --type agent-statuses` ([Restoring](restoring.md)). Upgrading with
  your own IAM policy? Add `connect:ListAgentStatuses` and `connect:DescribeAgentStatus` on `instance/*/agent-state/*`
  ([IAM policy](iam-policy.md)): without them the backup reports the failures.
- [X] **Rules** (Contact Lens rules and the other event sources' rules, drafts included): one file each in `rules/`, as
  `DescribeRule` gives it: its event source, its conditions (`Function`, as Connect holds it), its actions (the flow
  a task action starts, the users a notification goes to, by ID) and tags. Restore them with `--type rules` ([Restoring](restoring.md)).
- [X] **Evaluation forms:** one file each in `evaluation-forms/`, named for the form's ID (titles needn't be unique), as
  `DescribeEvaluationForm` gives its active version (its latest, a draft, if it was never activated): its sections and
  questions under `Items`, each an object named for its kind (`{"Section":{…}}`, `{"Question":{…}}`, and a question's
  `QuestionTypeProperties` as `{"Numeric":{…}}` and the like, as Connect's API sends them). A draft version newer than
  the active one isn't backed up. An item of a kind this version doesn't know fails that form rather than writing it
  without the item. Restore them with `--type evaluation-forms` ([Restoring](restoring.md)).
- [X] **Custom vocabularies** (Contact Lens): one file each in `vocabularies/`, as `DescribeVocabulary` gives it, with its
  content (the table of phrases, as plain text), language and tags. Only `ACTIVE` ones: one that's still being made (the
  next backup has it), that Connect couldn't make from its content, or that's being deleted is logged with its state and
  counted as skipped.
- [X] **The default vocabulary of each language:** `common/default-vocabularies.json`, as `ListDefaultVocabularies` gives
  them, `[]` when none is set
- [X] **Traffic distribution groups** (Connect Global Resiliency, for an instance with a replica in another Region): one
  file each in `traffic-distribution-groups/`, named for the group's ID, the
  group under `TrafficDistributionGroup`, how it shares calls, queued callbacks, agents and sign-ins between the Regions under
  `TrafficDistribution`, and its agents under `Users`, each by ID or ARN as Connect gives it (`[]` for none;
  left out when they couldn't be listed, the group then counted as failed). Only `ACTIVE` groups: Connect doesn't give
  another's distribution, so one being made, updated or deleted, or that couldn't be made or deleted, is logged with its status and counted as
  skipped.
- [X] **Cross-region routing**, the Regions it's turned off for: `common/cross-region-routing.json`. Like the groups,
  only where the instance has it: any other instance backs up without them, even when the list of groups is denied. For
  one with a replica, or one that can't be described, a denied list is a failure.
- [X] **Data tables**, with everything in them: one file each in `data-tables/`, the table as `DescribeDataTable` gives it,
  its columns under `Attributes`, the key of each record under `PrimaryValues` and every value under `Values` (each `[]`
  for none; left out when it couldn't be listed, the table then counted as failed). The columns' defaults are a record
  with an ID and no `PrimaryValues`. Values are written as they're stored, so a table that holds personal data puts it
  in the backup.
- [X] **Custom metrics:** one file each in `metrics/`, named for the metric's ID, as `DescribeMetric` gives it: the
  published definition (its `Status` is `PUBLISHED`), or, when it's only saved or was edited since it was published, the
  saved one (`SAVED`), with the definition last published, if there is one, under `Published`. Connect's own metrics, the same in
  every instance, aren't backed up.
- [X] **Notifications:** one file each in `notifications/`, named for the notification's ID, as `DescribeNotification`
  gives it: its text in each language, priority, expiry, and recipients by ARN (not who has read it).
- [X] **Workspaces:** one file each in `workspaces/`, the workspace as `DescribeWorkspace` gives it, theme included, its
  pages (the view each shows, by ARN) under `Pages`, the users and routing profiles it's assigned to, by ARN, under
  `Associations`, and its logos and favicons under `Media`, each image's bytes as base64 (each list `[]` for none; left out
  when it couldn't be read, the workspace then counted as failed). Connect may give an image as a link, which is
  downloaded: that needs HTTPS out of wherever the backup runs. The link itself, which may be signed, is never written,
  and one in the theme is written without its query.
- [X] **Test cases:** one file each in `test-cases/`, named for the test case's ID, as `DescribeTestCase` gives it: the
  published content (its `Status` is `PUBLISHED`), or, when it's only saved or was edited since it was published, the
  saved one (`SAVED`), with the content last published, if there is one, under `Published`. The results of its runs aren't
  backed up.
- [X] **Extraction definitions**, what Connect is told to draw out of a contact: one file each in
  `extraction-definitions/`, as `DescribeExtractionDefinition` gives it.
- Restore puts back all of these six types, but data table values only with `--data-table-values`, and notifications only
  with `--type notifications` ([Restoring](restoring.md)).
- [X] **A manifest**, `common/manifest.json`: when the backup finished, and for each type the objects it saw, by ID, with
  each one's file name ([Which files does restore --all use?](restoring.md#which-files-does-restore---all-use)). It's
  written last. File names can hold usernames, phone numbers and email addresses, so treat it as you do the rest of the
  backup. A backup to stdout has none, and one with `--flow-name` leaves it as it was.
- [X] **Instance:** its ID, ARN, alias and settings, as `DescribeInstance` gives them: `common/instance.json`. A restore
  reads it to tell which instance the backup came from.
- [X] **Instance Attributes:** `common/attributes.json`
- [X] **Lambda Functions ARN:** `common/lambdas.json`
- [X] **Lex Bots** the instance uses, not the bots themselves: V1 bots (name and region) in `common/lex-bots.json`, V2
  bots in `common/lex-v2-bots.json`, each with its alias ARN, the bot's and the alias's names, and the bot version the
  alias pointed to. The names come from Lex, in the Region the ARN names. Where Lex has no such bot or alias in the
  backup's account (it was deleted, say), they're left out, with a warning; any other failure to read them counts
  the file as failed ([When something fails](#when-something-fails)).
- [X] **Lex V2 bots' definitions** (with `--lex-bots`), for each Lex V2 bot the instance uses, in
  `lex-v2-bot-definitions/`:
  - `<bot name>-<bot ID>-<Region>-<version>.zip`: Lex's own export (its JSON format) of each version an alias the instance
    uses points to, with its languages, intents, slots and slot types.
  - `<bot name>-<bot ID>-<Region>.json`: what the export leaves out: the bot's IAM role's ARN, and those aliases with
    their Lambda functions, conversation logs and sentiment analysis. It has the bot's other settings too. Tags aren't in
    it. When one of the aliases has been deleted from Lex, the last backup's file is kept, as it may have that alias.
  - The Lambda functions' code, the IAM role and anything else a bot refers to aren't backed up, nor are aliases and
    versions the instance doesn't use. A backup to stdout has the JSON alone.
  - Each backup asks Lex for new exports, waits for them and deletes them from Lex once they're downloaded. One it
    can't delete gives a warning, and Lex keeps it for seven days. They come last, after everything else (every
    instance's), as each can take minutes: one not done in five fails, as does one not
    done, or not begun, a minute before the Lambda's time limit. Ctrl-C deletes the one being made; a second ends the
    backup at once. `--lex-bots` can't be used with `--flow-name`. This needs [more permissions](iam-policy.md), which
    aren't read-only.
  - Restore makes a new bot from them, one at a time:
    [how to restore a bot](restoring.md#how-do-i-restore-a-lex-v2-bots-definition).
- [X] **Instance storage configs** (where call recordings, chat transcripts, scheduled reports, contact trace records,
  agent events, media streams and the rest go): `common/instance-storage-configs.json`, one entry per resource type
  that has any, with its configs as `ListInstanceStorageConfigs` gives them. A resource type Connect refuses to list
  for the instance (one it doesn't offer there) is left out, logged; any other failure writes nothing, so the last
  backup's file stays.
- [X] **Approved origins:** `common/approved-origins.json`
- [X] **Security keys** (their public key, PEM): `common/security-keys.json`
- [X] **Integration associations**, each with its use cases: `common/integration-associations.json`
- [X] **Authentication profiles**, as `DescribeAuthenticationProfile` gives them: `common/authentication-profiles.json`.
  Connect turns them on per account: where it refuses them ("not allowed to use this feature") they're skipped, and
  no file is written. A profile that can't be described writes nothing, so the last backup's file stays.
- [X] **Attached files configurations** (each attachment scope's allowed extensions and size limit, the defaults included):
  `common/attached-files-configurations.json`

Upgrading with your own IAM policy? The instance's integration config needs `connect:ListInstanceStorageConfigs`,
`connect:ListApprovedOrigins`, `connect:ListSecurityKeys`, `connect:ListIntegrationAssociations`,
`connect:ListUseCases`, `connect:ListAuthenticationProfiles` and `connect:ListAttachedFilesConfigurations` on the
instance, and `connect:DescribeAuthenticationProfile` on `instance/*/authentication-profile/*` ([IAM policy](iam-policy.md)): without them
the backup reports the failures.

Each file written from a Connect describe call (a flow, queue, user, security profile and so on) holds the object's
tags (`Tags`), so a backup needs no tagging permission. A security profile's access-control tags are in its file too, and its restore puts them back.

For contact flows, the actual flow is a json object encapsulated within the connect json flow object.  If you wish to export also just
the flow as a json object, pass the `--flows-raw` flag and it will write the contact flow itself as a separate json in 
the `flows-raw` directory of prefix.  This separate raw flow is for informational purposes only and is not involved in restoration:
restore reads the flow's own file in `flows/`, which a backup with `--flows-raw` writes too, and refuses a raw one, which doesn't
say which flow or instance it came from.

connect-backup use a directory/prefix (see what I did there?) structure so everything is neat and tidy.  If the structure
is not there it will create it on the fly:
```
your-connect-backup-workspace
   └──your-connect-instance-id
       ├──flows
       ├──flows-module
       ├──flows-raw
       ├──flow-versions
       ├──flow-module-versions
       ├──routing-profiles
       ├──routing-profile-queues
       ├──routing-profile-manual-assignment-queues
       ├──users
       ├──user-hierarchy-groups
       ├──prompts
       ├──hours-of-operation
       ├──quick-connects
       ├──queues
       ├──security-profiles
       ├──phone-numbers
       ├──email-addresses
       ├──agent-statuses
       ├──predefined-attributes
       ├──task-templates
       ├──views
       ├──rules
       ├──evaluation-forms
       ├──vocabularies
       ├──traffic-distribution-groups
       ├──data-tables
       ├──metrics
       ├──notifications
       ├──workspaces
       ├──test-cases
       ├──extraction-definitions
       ├──lex-v2-bot-definitions
       └──common
````

Backups hold user records (names, emails, hierarchy), so in a folder they're readable by their owner only: folders are
created `0700` and files written `0600`. A backup into a folder an older version made tightens its folders and the
files it rewrites; `chmod -R go-rwx` on the folder covers the rest. In S3 the keys are `<prefix>/<instance-id>/<folder>/<name>.json` (just `<instance-id>/…` without a prefix), and a prompt's audio is `<prefix>/<instance-id>/prompts/<name>.wav` beside its JSON.

`<name>` is the element's name with any character that's unsafe in a file name or S3 key (`/`, `\`, `<>:"|?*`,
control characters) percent-encoded, so a flow named `Sales/Support` is `flows/Sales%2FSupport.json`. A Windows device name
(`CON`, `NUL`, …), a `%` followed by two hex digits and bytes that aren't UTF-8 are encoded too, and a name over 255
bytes is cut and ends in a hash of the full name; any other name is used as it is. Restore takes an `s3://` source's key as written, escapes included (not URL-decoded), but tidies its path as the
aws-sdk-go v1 versions did: `s3://bucket//prefix/a.json` and `s3://bucket/prefix//a.json` both read `prefix/a.json`,
and a trailing `/` is kept, so `s3://bucket/prefix/a.json/` asks for `prefix/a.json/` (normally missing).

If you wish to only backup or export a single contact flow, pass `--flow-name` and `--instance` to the backup command.
The flow is written where a full backup of that instance puts it (`<instance-id>/flows/<name>.json` under `--file` or
`--s3`), and so are its aliases and versions (`flow-versions/<name>.json`), when it has any.
To stdout only the flow is printed, unless `--versions` or `--ndjson` ([below](#a-backup-to-stdout)) is given.

The default behaviour is to backup every connect instance found unless you specify an instance with `--instance`

## Output
stdout is only for what you asked for: the backup's JSON (without `--file` or `--s3`, [below](#a-backup-to-stdout)),
what `restore --dry-run` would do and the flows `rename-flows` would rename. Everything else goes to stderr:

- By default, a backup with `--file` or `--s3`, in a terminal, shows its progress in one line per resource type, rewritten
  in place, then a summary of what was written, failed and skipped per type. With stderr elsewhere (a pipe, a file, cron,
  CI), and for a backup to stdout, it prints a plain line for each type instead, then the same summary.
- `--quiet` prints only warnings and errors. It says nothing of items skipped in an expected state
  ([below](#when-something-fails)), so no output doesn't mean nothing was skipped: the other modes list them.
- `--verbose` logs a structured line (`key=value`) for each item written, skipped or failed, and the summary as one
  line.

`restore` and `rename-flows` print plain lines by default, in a terminal too. The two flags apply to their progress only:
a restore's warnings, what it skipped or kept, and a dry run's output are printed, as plain lines, whichever you give.
The exit status is the same in every mode.

Go callers choose with `ConnectBackup.Reporter` and `ConnectRestore.Reporter` (`QuietReporter`, `TerminalReporter`,
`SlogReporter`); unset, plain lines go through the `log` package.

## A backup to stdout
Without `--file` or `--s3`, `backup` prints each item's JSON one after another, with nothing to say which is which. For a
script, add `--ndjson`: it prints one JSON object on each line ([NDJSON](https://github.com/ndjson/ndjson-spec)), one for
each file `--file` would write except prompt audio and the manifest, with

- `instance`: the instance's ID (without `--instance`, one backup holds every instance)
- `type`: the item's folder (`flows`, `queues`, `flows-raw`), or for a file in `common/` its name without `.json`
  (`instance`, `lambdas`)
- `file`: the file, under the instance's folder: `flows/Sales.json`, with `/` on Windows too
- `item`: that file's JSON, on one line

For example, with [jq](https://jqlang.org/), list the flows, then take one out as the file `--file` would have made:

```
connect-backup --instance <instance-id> backup --ndjson > backup.ndjson
jq -r 'select(.type == "flows") | .file' backup.ndjson
jq 'select(.file == "flows/Sales.json") | .item' backup.ndjson > Sales.json
```

With `--flow-name`, the flow's versions and aliases get a line too, when it has any. `--ndjson` is refused with `--file`
and `--s3`.

With or without `--ndjson`, check the exit status before you use the output: after a failure an item may be missing, or
hold only the part that could be read ([below](#when-something-fails)). If stdout itself can't be written to (a full
disk), the backup stops there: the last item may be cut short, and the exit status is non-zero. The output holds user
records, as any backup does.

## When something fails
A failed Connect call or write doesn't stop a backup: that item is skipped and the backup goes on with everything else.
The exception is a backup to stdout, which stops when stdout can't be written to ([above](#a-backup-to-stdout)).
At the end it prints a summary on stderr (files written, failed and skipped per resource type; not with `--quiet`) and,
if anything failed, every failure with the item it was for (users, phone numbers and email addresses by ID, never by username, number or
address). Expected states aren't failures: a flow that was saved but never published (the API can't describe it), an
item deleted between being listed and described, a vocabulary or traffic distribution group that isn't `ACTIVE`, and
Connect refusing an instance the list of those groups or its cross-region routing (features it doesn't have; a denied
list only for an instance with no replica), or its data tables, custom metrics, notifications, workspaces, test cases
or extraction definitions (a denied list of these is a failure), are logged, skipped and counted as skipped. When Connect
refuses one of these last lists only as an invalid request, there's a warning too, `--quiet` or not: if the instance does
have some, please report it. Any failure, a partial one included, makes the CLI exit non-zero and the Lambda invocation fail, so a scheduler or alarm sees it (the template's scheduled Lambda isn't retried after a failure:
the next scheduled run is the retry). An `--instance` ID that isn't found, no instance at all in the account and Region, a `--flow-name` that matches no
flow or names one that can't be backed up (an unpublished one included) and a flow `rename-flows` couldn't rename
are failures too, and so is a `rename-flows` that wasn't confirmed. `restore` stops at its first failure and exits
non-zero.

**An item only part of which could be read** (a user without its proficiencies, a view without its versions or published
content, a queue without its quick connects or email addresses, a traffic distribution group without its agents, a data table
without its columns, keys or values, a custom metric without its published definition, a workspace
without its pages, assignments or images, a test case without its published content, a phone
number without its flow's name, the integration associations without one's use cases, the
Lex V2 bots without one's names, a Lex V2 bot's definition without
one of its aliases) doesn't replace the file the last
backup wrote for it: that file is kept, even though the rest of the item may have changed since, and the item is counted
as failed until a backup reads all of it. Where there's no file yet, what could be read is written, without the part
that's missing: a restore leaves a user's proficiencies, a queue's quick connects and email addresses and an integration
association's use cases as the instance has them, and a number without its flow's name is restored by the flow's ID, or
in another instance refused unless the backup has the flow's own file, to take the name from. A later backup that can't
read it either keeps that file. So act on these failures: until a missing permission is granted, the file stays as it
was when they began. For the Lex V2 bots, all in one file, that
means a bot added to the instance since isn't in the backup. In S3 this needs no more than `s3:PutObject`.

**Two names that differ only in case** (`Sales` and `sales`) are one file on macOS and Windows by default. The first is
written, or the last backup's file of it kept, and the second counts as failed: rename one of them, or back up to S3 or a
case-sensitive disk. If the first can't be read at all, the second is written over its file.

**A write that fails part-way** (a full disk, a run that's killed) leaves the last backup's file as it was: in a folder
its replacement is written to a temporary file beside it, then renamed over it, which needs write permission on the
folder, and S3 stores only whole objects. A run that's killed also leaves the last manifest, so `restore --all` goes on
using the files that one lists. A killed run can leave its temporary file (`.connect-backup-*.tmp`), which
restore never reads and you can delete.

**A file that's replaced** is a new one, which belongs to whoever runs the backup. It doesn't take on the old one's group,
access control lists (ACLs) or extended attributes. On Linux and macOS only its owner can read it. On Windows it gets the
permissions its folder passes on, so keep others out of the folder; and a read-only file isn't replaced there: it stays,
and the item counts as failed.

## Writing to another account's bucket
By default objects are written with no ACL, so they belong to the bucket's owner on any bucket with ACLs disabled
(Object Ownership "Bucket owner enforced", the S3 default since April 2023).  If you back up into a bucket in another
account that still uses ACLs, pass `--bucket-owner-full-control` with `--s3` (or set `BucketOwnerFullControl` for the
Lambda) so every object is written with the `bucket-owner-full-control` ACL and the bucket's owner can read it (with `--file`
or stdout output the flag is refused, since no ACL applies there).  Versions
before v0.4.0 always set that ACL: if you write cross-account into a bucket that uses ACLs, add the option when you
upgrade from one.

## What is the Raw Flow?
Contact flows are json objects stored within another json object.  This means they are escaped and can't be parsed or 
read easily.  The ecapsulating json object also has other attributes (name, description etc) that are needed for restoration.
A Raw flow takes this json object within the json object, unescapes it and pretty prints it so you can have a better visual
representation of your contact flow as a json object.
