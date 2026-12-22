# connect-backup

[![CI](https://github.com/sethkor/connect-backup/actions/workflows/ci.yml/badge.svg)](https://github.com/sethkor/connect-backup/actions/workflows/ci.yml)
[![CodeQL](https://github.com/sethkor/connect-backup/actions/workflows/codeql.yml/badge.svg)](https://github.com/sethkor/connect-backup/actions/workflows/codeql.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/sethkor/connect-backup/badge)](https://scorecard.dev/viewer/?uri=github.com/sethkor/connect-backup)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/18185/badge)](https://www.bestpractices.dev/projects/18185)
[![Go Reference](https://pkg.go.dev/badge/github.com/sethkor/connect-backup.svg)](https://pkg.go.dev/github.com/sethkor/connect-backup)
[![Release](https://img.shields.io/github/v/release/sethkor/connect-backup)](https://github.com/sethkor/connect-backup/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

A tool to back-up and restore AWS Connect.  You can back-up to file, S3 or just to stdout.

```
usage: connect-backup [<flags>] <command> [<args> ...]

A tool to backup and restore your AWS Connect instance


Flags:
  -h, --[no-]help          Show context-sensitive help (also try --help-long and
                           --help-man).
      --profile=PROFILE    AWS credentials/config file profile to use
      --region=REGION      AWS region
      --instance=INSTANCE  The AWS Connect instance id to backup
  -v, --[no-]version       Show application version.

Commands:
help [<command>...]
    Show help.

backup [<flags>]
    Backup your instance

restore [<flags>] <json>
    Restore a connect component, or with --all a whole backup, into --instance
    (the instance it came from or another)

rename-flows [<flags>]
    Rename all demo call flows with a prefix. Defaults to just the AWS Demo
    flows
```

## Getting connect-backup
Easiest way to install if you're on a Mac or Linux (amd64 or arm64)  is to use [Homebrew](https://brew.sh/)

Type:

```
brew update
brew trust --cask sethkor/tap/connect-backup
brew install --cask sethkor/tap/connect-backup
```

It's a cask (GoReleaser deprecated formulas). Homebrew loads a cask from a tap outside Homebrew's own only once you
trust it, hence `brew trust` (for this cask only; `--tap sethkor/tap` trusts the whole tap). Installed it before as a
formula? Trust the cask as above and the next `brew update` moves it to the cask; if it has already run without the
trust, `brew uninstall connect-backup` and install the cask as above. The macOS binary isn't notarised, so the cask
clears its quarantine flag on install.

On Windows (amd64, 386 or arm64), from the first release after v0.8.0, use [Scoop](https://scoop.sh/). Its bucket is
in the same repository as the tap:

```
scoop bucket add sethkor https://github.com/sethkor/homebrew-tap
scoop install sethkor/connect-backup
```

`scoop update connect-backup` upgrades it. The Windows binary isn't code-signed: installed by Scoop it runs without a
SmartScreen prompt, while a zip downloaded in a browser may get one.

Or, once Microsoft has accepted the package into [winget](https://learn.microsoft.com/windows/package-manager/)'s
repository (releases' manifests go there as pull requests, and Microsoft's checks take hours to days), with nothing to
add first:

```
winget install sethkor.connect-backup
```

`winget upgrade sethkor.connect-backup` upgrades it.

For other platforms take a look at the releases in Github.  I build binaries for:

|OS            | Architecture                           |
|:------------ |:-------------------------------------- |
|Mac (Darwin)  | amd64 (aka x86_64), arm64              |
|Linux         | amd64, arm64, 386 (32 bit), arm (v6, v7) |
|Windows       | amd64, 386 (32 bit), arm64             |

Let me know if you would like a particular os/arch binary regularly built.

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

## Lambda
If you'd rather set up a lambda to periodically trigger a backup, clone the repo as it contains all the lambda bits and
a template to use with [AWS SAM](https://aws.amazon.com/serverless/sam/) to deploy it.  Copy `env.mk.example` to
`env-local.mk` and fill in the values for your environment (AWS profiles, region, SAM deployment bucket, backup bucket
and the Connect instance ID, or none to back up every instance).  An existing deployment keeps its stack name
(`STACK-NAME`).  `env-local.mk` is in `.gitignore`, so your values stay out of git; the SAM targets refuse to run
without it, or with any value but `CONNECT-INSTANCE-ID` left empty.

```
cp env.mk.example env-local.mk
```

Then just simply:
```
make lambda
make sam-deploy
```

`make lambda` builds the function for the `provided.al2023` runtime on arm64 (Graviton): a Linux arm64 binary named
`bootstrap`, zipped into `connect-backup-lambda.zip`, which the template deploys.

You can either set environment variables for the lambda or trigger the lambda with an event json that contains the connect instance id and S3 bucket URL like this:
```
{
  "ConnectInstanceId": "your-AWS-connect-instance-id",
  "S3DestURL": "s3://your-backup-bucket/whatever-prefix-you want-like-the-instance-id"
  "FlowsRaw": true
}
```

`FlowsRaw`, which is  boolean and doesn't need quotes, follows the same logic as `--flows-raw` on the command line (see below) where the contact flow is also written 
to it's own file in S3 with pretty print json.  If the value is omitted it is treated as false.

`Versions`, also a boolean, follows `--versions` on the command line: every published version of each flow and flow
module is saved, not only those an alias points at.  If it's omitted, the environment variable `VERSIONS` is used, and
if that isn't set either it's false.

`BucketOwnerFullControl`, also a boolean, follows `--bucket-owner-full-control` on the command line (see
[Writing to another account's bucket](#writing-to-another-accounts-bucket)).  If it's omitted, the environment variable
`BUCKET_OWNER_FULL_CONTROL` is used, and if that isn't set either it's false.

`ConnectInstanceId` is only required if you wish to backup a specific connect instance.  Omitting this will backup all 
instances (IAM policy permitting).

The sam template in `lambda/template.yaml` contains a single sample `AWS::Events::Rule` with an Input that constructs 
this JSON.  You can add additional `AWS::Events::Rule` to back up other connect instances (or the same one to different 
destinations).  The template's role can write only to the template's own bucket (`${s3Bucket.Arn}/*` in its S3
statement): for a rule or `S3DestURL` that points at another bucket, add that bucket's `arn:aws:s3:::<bucket>/*` to the
statement, or the backup fails with AccessDenied.  If you are using the same backup bucket to backup multiple connect instances, try adding the connect
instance id as a prefix in the `S3DestURL` value of the json.

You can also specify the connect instance is and s3 destination URL as environment vars and leave the event blank.  This
provides some backward compatibility to early generations of this lambda that relied solely on environment vars.

If you want to undeploy you can run:
```
make sam-remove
```
but remember to make sure your bucket is empty first (including all object versions) otherwise you won't be able to drop
the stack.

## When something fails
A failed Connect call or write doesn't stop a backup: that item is skipped and the backup goes on with everything else.
At the end it logs a summary on stderr (files written, failed and skipped per resource type) and, if anything failed,
every failure with the item it was for (users, phone numbers and email addresses by ID, never by username, number or
address). Expected states aren't failures: a flow that was saved but never published (the API can't describe it), an
item deleted between being listed and described and a vocabulary that isn't `ACTIVE` are logged, skipped and counted as
skipped. Any failure, a partial one included, makes the CLI exit non-zero and the Lambda invocation fail, so a scheduler or alarm sees it (the template's scheduled Lambda isn't retried after a failure:
the next scheduled run is the retry). An `--instance` ID that isn't found, a `--flow-name` that matches no
flow or names one that can't be backed up (an unpublished one included) and a flow `rename-flows` couldn't rename
are failures too. `restore` stops at its first failure and exits
non-zero.

## What is included in the backup
- [X] Published Call Flows (The AWS API restricts this to published flows only)
- [X] Raw Call flows as json objects without AWS Connect provisioning metadata
- [X] Flow Modules
- [X] Flow and flow module aliases and published versions: one file in `flow-versions/` for each flow, and in
  `flow-module-versions/` for each module, that has any, holding its aliases under `Aliases`, as
  `ListContactFlowAliases` gives them, and the versions they point at under `Versions`, as `DescribeContactFlow` gives
  each. `--versions` saves every version, not only those an alias points at (a call and up to 256 KB each). A flow
  with neither has no file, and the flows' and modules' own files hold their current content, as before.
- [X] Routing Profiles including Routing Profile Queues, the profile's agent availability timer (in its file, as
  `DescribeRoutingProfile` gives it) and its manual assignment queues (proficiency routing's queues agents pick
  contacts from): one file per profile in `routing-profile-manual-assignment-queues/`, named for the profile's ID, as
  `ListRoutingProfileManualAssignmentQueues` gives them, `[]` when it has none
- [X] User Data (except Passwords), with the user's proficiencies (proficiency routing) under `Proficiencies` in its
  file, as `ListUserProficiencies` gives them (`[]` when it has none; left out when they couldn't be listed, the user
  then counted as failed)
- [X] Predefined Attributes (proficiency routing's attributes, which proficiencies name): one file each in
  `predefined-attributes/`, as `DescribePredefinedAttribute` gives it, its values under `Values.StringList`
- [X] Task Templates, active and inactive: one file each in `task-templates/`, as `GetTaskTemplate` gives it, with its
  fields, their defaults and constraints, the flows it names (`ContactFlowId`, `SelfAssignFlowId`), the flow module
  its wrap-up hook runs (`ContactHooks.WrapUpFlowId`) and its tags
- [X] Views (customer-managed ones, such as step-by-step guides; Connect's own are the same in every instance): one
  file each in `views/`, with the view's newest content: when that's the content last published, as `DescribeView`
  gives it for the view's ID (its `Status` is `PUBLISHED`); when it's only saved, as `DescribeView` gives it for
  `<view ID>:$SAVED` (its `Status` is `SAVED`), with the content last published under `Published` (left out for a
  view never published); and its versions under `Versions`, as
  `ListViewVersions` gives them (`[]` when it has none; left out when they couldn't be listed, the view then counted
  as failed)
- [X] User Hierarchy Groups
- [X] User Hierarchy
- [X] Prompts: each prompt's description in `prompts/<name>.json` and its audio next to it as `prompts/<name>.wav`
  (the extension Connect stored it with), downloaded over HTTPS from the short-lived S3 link Connect's
  `GetPromptFile` gives, so a Lambda in a VPC needs a route to S3. A backup to stdout writes the prompts' JSON only, not their audio. Older
  versions wrote only the list of prompts, to `prompts/prompts.json`; a backup into the same folder leaves that file
  there. Upgrading with your own IAM policy? Add `connect:DescribePrompt` and `connect:GetPromptFile` (below): without
  them no prompt is backed up and the backup reports the failures. Restore puts a prompt back with its audio from
  a backup in S3; from a local folder it can't write new audio ([How are prompts restored?](#how-are-prompts-restored)).
- [X] Hours of Operation: one file each in `hours-of-operation/`, the hours under `HoursOfOperation` (with the hours
  they inherit from, if any), their overrides (holidays and other changes to the usual hours) under `Overrides` and
  the hours that inherit from them under `ChildHours` (older versions wrote the hours alone, at the top of the file).
  Upgrading? Deploy the new `lambda/template.yaml`, or add `connect:ListHoursOfOperationOverrides` and
  `connect:ListChildHoursOfOperations` to your own policy (below): without them no hours of operation are backed up
  and the backup reports the failures. Restore them, overrides and parent and child hours included, with
  `restore --type hours-of-operation` (below).
- [X] Quick Connects: one file each in `quick-connects/`, as `DescribeQuickConnect` gives it, with its destination
  (user, queue, phone number or flow) and the flow it uses. Older versions wrote only the list of quick connects, to
  `quick-connects/quick-connects.json`; a backup into the same folder leaves that file there. Restore them with
  `--type quick-connects` (below).
- [X] Queues (except the default AGENT queue): one file each in `queues/`, the queue under `Queue` and the quick
  connects its agents can transfer to under `QuickConnects` (older versions wrote the queue alone, at the top of the
  file). Upgrading? Deploy the new `lambda/template.yaml`, or add `connect:DescribeQuickConnect` and
  `connect:ListQueueQuickConnects` to your own policy (below): without the first no quick connect is backed up, and
  without the second each queue is written without `QuickConnects` and counted as failed, and the backup reports the
  failures. A queue restores with its quick connects (`--type queues`); one written without them leaves the queue's
  quick connects as they are. The email addresses its agents can send from, its default outbound one included, are
  under `EmailAddresses`, each with its ID and the address; `[]` for none, and left out when they couldn't be listed.
- [X] Email Addresses: one file each in `email-addresses/`, named for the address (as `support@example.com.json`), as
  `DescribeEmailAddress` gives it: its display name, description, tags and alias (the ID of the address that forwards to
  it). The flow that handles mail sent to an address isn't backed up, nor the instance's email domains.
- [X] Security Profiles: one file each in `security-profiles/`, with the profile's permissions, applications, flow
  modules and AI agents. Restore them with `restore --type security-profiles` (below).
- [X] Phone Numbers: one file each in `phone-numbers/`, named for the number (as `+10000000000.json`), with the
  claimed number as `DescribePhoneNumber` gives it and the flow it's routed to (`FlowAssociation`: the flow's ID, ARN
  and name, the ARN and name left out for a flow that isn't listed; left out when the number isn't routed to a flow).
  Restore puts back its description, the flow it's routed to and its tags, never claiming a number (`--type
  phone-numbers`, below). Upgrading with your own IAM policy? Add
  `connect:ListPhoneNumbersV2` and `connect:DescribePhoneNumber` on `phone-number/*`, and `connect:ListFlowAssociations`
  on the instance (below): without them the backup reports the failures. An instance with no claimed numbers needs only
  `connect:ListPhoneNumbersV2`.
- [X] Agent Statuses: one file each in `agent-statuses/`, as `DescribeAgentStatus` gives it, the instance's own
  Available and Offline included: their `Type` (`ROUTABLE`, `OFFLINE`; custom ones are `CUSTOM`) tells a restore which
  it can't create. Restore the custom ones with `restore --type agent-statuses` (below). Upgrading with
  your own IAM policy? Add `connect:ListAgentStatuses` and `connect:DescribeAgentStatus` on `instance/*/agent-state/*`
  (below): without them the backup reports the failures.
- [X] Rules (Contact Lens rules and the other event sources' rules, drafts included): one file each in `rules/`, as
  `DescribeRule` gives it: its event source, its conditions (`Function`, as Connect holds it), its actions (the flow
  a task action starts, the users a notification goes to, by ID) and tags. Restore them with `--type rules` (below).
- [X] Evaluation forms: one file each in `evaluation-forms/`, named for the form's ID (titles needn't be unique), as
  `DescribeEvaluationForm` gives its active version (its latest, a draft, if it was never activated): its sections and
  questions under `Items`, each an object named for its kind (`{"Section":{…}}`, `{"Question":{…}}`, and a question's
  `QuestionTypeProperties` as `{"Numeric":{…}}` and the like, as Connect's API sends them). A draft version newer than
  the active one isn't backed up. An item of a kind this version doesn't know fails that form rather than writing it
  without the item. Restore them with `--type evaluation-forms` (below).
- [X] Custom vocabularies (Contact Lens): one file each in `vocabularies/`, as `DescribeVocabulary` gives it, with its
  content (the table of phrases, as plain text), language and tags. Only `ACTIVE` ones: one that's still being made (the
  next backup has it), that Connect couldn't make from its content, or that's being deleted is logged with its state and
  counted as skipped.
- [X] The default vocabulary of each language: `common/default-vocabularies.json`, as `ListDefaultVocabularies` gives
  them, `[]` when none is set
- [X] Instance
- [X] Instance Attributes: `common/attributes.json`
- [X] Lambda Functions ARN: `common/lambdas.json`
- [X] Lex Bots: V1 bots (name and region) in `common/lex-bots.json`, V2 bots (alias ARN) in `common/lex-v2-bots.json`
- [X] Instance storage configs (where call recordings, chat transcripts, scheduled reports, contact trace records,
  agent events, media streams and the rest go): `common/instance-storage-configs.json`, one entry per resource type
  that has any, with its configs as `ListInstanceStorageConfigs` gives them. A resource type Connect refuses to list
  for the instance (one it doesn't offer there) is left out, logged; any other failure writes nothing, so the last
  backup's file stays.
- [X] Approved origins: `common/approved-origins.json`
- [X] Security keys (their public key, PEM): `common/security-keys.json`
- [X] Integration associations, each with its use cases: `common/integration-associations.json`
- [X] Authentication profiles, as `DescribeAuthenticationProfile` gives them: `common/authentication-profiles.json`.
  Connect turns them on per account: where it refuses them ("not allowed to use this feature") they're skipped, and
  no file is written. A profile that can't be described writes nothing, so the last backup's file stays.
- [X] Attached files configurations (each attachment scope's allowed extensions and size limit, the defaults included):
  `common/attached-files-configurations.json`

Upgrading with your own IAM policy? The instance's integration config needs `connect:ListInstanceStorageConfigs`,
`connect:ListApprovedOrigins`, `connect:ListSecurityKeys`, `connect:ListIntegrationAssociations`,
`connect:ListUseCases`, `connect:ListAuthenticationProfiles` and `connect:ListAttachedFilesConfigurations` on the
instance, and `connect:DescribeAuthenticationProfile` on `instance/*/authentication-profile/*` (below): without them
the backup reports the failures.

Each file written from a Connect describe call (a flow, queue, user, security profile and so on) holds the object's
tags (`Tags`), so a backup needs no tagging permission. A security profile's access-control tags are in its file too, and its restore puts them back.

For contact flows, the actual flow is a json object encapsulated within the connect json flow object.  If you wish to export also just
the flow as a json object, pass the `--flows-raw` flag and it will write the contact flow itself as a separate json in 
the `flows-raw` directory of prefix.  This separate raw flow is for informational purposes only and is not involved in restoration.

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
To stdout only the flow is printed, unless `--versions` is given.

The default behaviour is to backup every connect instance found unless you specify an instance with `--instance`

## Restoration
You can restore AWS Connect elements you have previously backed up:

- [X] Published Call Flows (The AWS API restricts this to published flows only): `--type flows`
- [X] Flow Modules: `--type flows-module`
- [X] Flow and flow module versions and aliases, on a flow or module the instance has: `--type flow-versions` and
  `--type flow-module-versions` ([How are flow versions and aliases
  restored?](#how-are-flow-versions-and-aliases-restored))
- [X] Queues including their quick connects and email addresses: `--type queues`
- [X] Quick Connects, with their destination (a user, a queue, a phone number or a flow) and the flow they use:
  `--type quick-connects`
- [X] Routing Profiles including Routing Profile Queues, the agent availability timer and the manual assignment queues
  (associated where the profile lacks them; none removed): `--type routing-profiles`
- [X] User Data (except Passwords), with the user's proficiencies (missing ones associated, the rest given the backup's
  level; none removed): `--type users`
- [X] Predefined Attributes, their values, purposes and configuration, matched by name in any instance (read-only ones
  left alone): `--type predefined-attributes`
- [X] Task Templates, with their fields, defaults, constraints, status and the flows they name: `--type task-templates`
- [X] Views (customer-managed), their name, description and content, saved or published as backed up (not their
  versions): `--type views`
- [X] Hours of Operation, with their overrides and the hours they inherit from or pass on to: `--type hours-of-operation`
- [X] User Hierarchy Structure (its level names): `--type user-hierarchy-structures`
- [X] User Hierarchy Groups: `--type user-hierarchy-groups`
- [X] Prompts, with their audio: `--type prompts` (new audio only from a backup in S3: see
  [How are prompts restored?](#how-are-prompts-restored))
- [X] Security Profiles, with their permissions, applications, flow modules and AI agents: `--type security-profiles`
- [X] Phone Numbers, only into the instance that has claimed the number: their description, the flow they're routed to and their tags (restore never claims
  or releases a number): `--type phone-numbers`
- [X] Email Addresses, with their display name, description, alias and tags (the instance must have the address's email
  domain set up to make one): `--type email-addresses` ([How are email addresses
  restored?](#how-are-email-addresses-restored))
- [X] Agent Statuses, the custom ones (the instance's own Available and Offline are left alone): `--type agent-statuses`
- [X] Evaluation forms, as a new version, activated when the backed-up version was the active one: `--type
  evaluation-forms`
- [X] Rules, their conditions, actions and publish status (not their event source, which Connect can't change in
  place): `--type rules` ([How are rules and evaluation forms restored?](#how-are-rules-and-evaluation-forms-restored))
- [X] Custom vocabularies (Contact Lens): a missing one made with `--create`, one the instance has checked against the
  backup, as Connect can't change one: `--type vocabularies`; and each language's default: `--type default-vocabularies`
  (`common/default-vocabularies.json`) ([How are vocabularies restored?](#how-are-vocabularies-restored))
- [X] The instance's Lambda functions, Lex bots and attributes, in place only, from their file in `common/`:
  `--type lambdas` (`common/lambdas.json`), `--type lex-bots` (`common/lex-bots.json`), `--type lex-v2-bots`
  (`common/lex-v2-bots.json`) and `--type attributes` (`common/attributes.json`)
- [X] The instance's integration config, into the instance it came from or another, each from its file in `common/`:
  `--type instance-storage-configs`, `--type approved-origins`, `--type security-keys`, `--type
  integration-associations` (with their use cases), `--type authentication-profiles` and `--type
  attached-files-configurations` ([How is the instance's integration config
  restored?](#how-is-the-instances-integration-config-restored))

Associations the instance has and the backup doesn't (Lambda functions, Lex bots, approved origins, security keys,
integration associations and their use cases: added since the backup) are kept, and logged; `--remove-extras` removes
them, so the instance ends exactly as backed up.

Flows, flow modules, queues, quick connects, routing profiles, users, hours of operation, user hierarchy groups,
agent statuses, phone numbers, email addresses, security profiles, task templates, views, evaluation forms and rules get
their tags back. With `--create` the tags are passed to the create call (task templates: tagged once made, as Connect's create
takes no tags); in place they're put on with `TagResource`, once the rest of the object is restored. Restore adds tags
and changes their values to the backup's, but never removes one. A tag added since the backup, by a tag policy, a cost
tool or by hand, is kept, and a backup that holds no tags (an untagged object) leaves the object's tags alone. Tags AWS
sets itself (`aws:` keys) are skipped. Prompts and vocabularies get their tags back the same way.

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
flag.  The password will be set to a very random long string (64chars, Caps and Upper case, Symbols and Numbers included)
Which won't be returned.  You will have to instruct the user to go through the password reset process to reset it.  If the
user already exists the user will not be recreated or updated.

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

- **The same instance:** objects are named by their backed-up IDs, as they always were.
- **Another instance:** each object, and everything it refers to, is the object of the same name there. The backed-up
  object's name is read from the backup (so a single file is restored from its place in a whole backup, folder or S3
  prefix); the target's objects are listed. A hierarchy group is matched by its path of names from the top level, a
  phone number by the number and an email address by the address. In flow and module content, every ARN of the backed-up instance's objects is rewritten
  to the target object's ARN, a phone number's in the backup's account and Region to the target's number, and a Lambda
  function's in the backup's account and Region to the function of the same name in the target's account and Region,
  which must be associated with the target. ARNs in other accounts, Lex bots' and dynamic values are left as they are.
  A flow or module named with a version number or an alias (`<flow>:2`, `<flow>:<alias ID>`) is mapped to the target
  flow's own number or alias, from the backup's `flow-versions/` or `flow-module-versions/`; `$LATEST` stays as it is.

A name the target has no object for, or has more than one of (or that the backup has twice), is refused before
anything changes, and every one is named. Restore never claims a phone number, and a number can be claimed by only
one instance, so a phone number, a queue with an outbound caller ID number, or a flow naming a number, can't be
restored into another instance unless the number has moved there. Email addresses can be made there, but only once the
instance has their email domain set up.

`restore --all <backup folder>` restores every object of a whole backup (the folder or S3 prefix named for the instance
it came from) in dependency order: agent statuses (the custom ones), predefined attributes, views, hours of operation, prompts, the user hierarchy
(structure, then groups top level first), security profiles (made without their flow modules), the flows and then the task templates the target lacks (the
templates made naming those flows, without their wrap-up flow modules), email addresses with their aliases, the queues the
target lacks (made without their quick connects and email addresses), routing profiles, users, quick connects, then
every queue with its quick connects and email addresses, flow modules, flows, module and flow versions and aliases, the task templates whole (once the flows they name
are published), evaluation forms, rules (whose actions and conditions name flows, users, forms, queues and task
templates), then the security profiles whole, and last phone numbers, each routed to its flow once the flows are
published (a number the target hasn't claimed is skipped, named by its ID), and the vocabularies and each language's
default. It first makes the email addresses the target lacks, then restores the instance's integration config in `common/` (a file the backup lacks is passed over), but
for the storage configs, approved origins and security keys when the target is another instance, or the backup doesn't
say which it came from: storage configs would point it at the backed-up instance's buckets and streams, and origins and
keys would let the backed-up instance's web sites embed it, so each is skipped, logged, and restored there only with
`--type instance-storage-configs`, `--type approved-origins` or `--type security-keys`, and `--into-another-instance`. Not the instance's own Lambda functions, Lex
bots and attributes in `common/`: restore those with `--type`, into the instance they came from. Flows the target doesn't have are first made saved, not
published (Connect doesn't check saved content), so queues can name their outbound flows and flows can name each
other; every flow's content is then written, which publishes it, once everything it names exists. An object the target
has no match for is refused, naming them all, unless `--create-missing` is given, when it's made with its backed-up
name. A whole-backup restore checks everything first, as a dry run, and changes nothing if any object or reference
can't be matched; after that it stops at its first failure, like any restore. Prompts, email addresses, vocabularies
and flow versions are the exceptions: a prompt whose audio can't be written (from a local folder, or with no audio file in the backup), and
an email address the instance can't make, or its alias, are skipped with a warning, the rest is restored, and the
restore exits non-zero listing what it skipped ([How are prompts restored?](#how-are-prompts-restored), [How are email
addresses restored?](#how-are-email-addresses-restored)). A vocabulary that can't be restored is skipped the same way
([How are vocabularies restored?](#how-are-vocabularies-restored)). Flow versions and aliases, restored once the flows
are published, are passed over the same way when they can't be; an object naming one that isn't there refuses the
restore ([How are flow versions and aliases restored?](#how-are-flow-versions-and-aliases-restored)).

`--dry-run` (with `--type` or `--all`) reads the backup and the target and prints each match
(`queues "Sales": backup <id> → target <id>`) and each call that would change the target, without making it.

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

## Dynamic IDs
Any dynamic id usage will require the logic you implement to generate the dynamic id to handle the account the id is in and
the id resource id.  This tool can not assist with this, you should implement your dynamic logic so that it is abstract
enough to handle this.

## Renaming all the contact flows
Every new instance you create comes with a bunch of example contact flows.  This leads to your contact flow workspace jumbling up the contact flows you
create and work with every day with the examples making things annoyingly hard to find.  Now you can use the `rename-flows` command,
which will add a prefix to the default set of AWS demo contact flows that are created when your AWS Connect Instance is first created
which can help you with sorting and put all the example flows at the bottom of  your contact flow list.  If you
wish to rename **all** contact flows pass the `--all-flows` flag. The default prefix is `~` (you can supply a different one 
to use) which will mean it will sort the renamed flows at the bottom.  You can run this when you first create a connect
instance or any time after.  As the Name is really only metadata, renaming flows won't impact any references or live call flows.

## Writing to another account's bucket
By default objects are written with no ACL, so they belong to the bucket's owner on any bucket with ACLs disabled
(Object Ownership "Bucket owner enforced", the S3 default since April 2023).  If you back up into a bucket in another
account that still uses ACLs, pass `--bucket-owner-full-control` with `--s3` (or set `BucketOwnerFullControl` for the
Lambda) so every object is written with the `bucket-owner-full-control` ACL and the bucket's owner can read it (with `--file`
or stdout output the flag is refused, since no ACL applies there).  Earlier
versions always set that ACL: if you write cross-account into a bucket that uses ACLs, add the option when you upgrade.

## Upgrading
Newest first.  Each entry covers what you must change when you move up from the version before it.

### To v0.11.0 (from v0.10.0)
Restore puts back the email channel's addresses and each queue's, which v0.10.0 only backs up
(https://github.com/sethkor/connect-backup/issues/122): `--type email-addresses`, with its queue, and in `--all`.

**Restoring queues.** A queue's email addresses, its default outbound one included, used to be left out without a word.
From a backup made by v0.10.0 or later they're restored, so an address the instance doesn't have refuses `--type queues`
before anything changes. `--all --create-missing` makes the address, or, where the instance can't (its email domain
isn't set up), restores the rest without it, names it by its ID and exits non-zero. From an older backup a queue's email
settings are left as they are, with a warning if it had a default outbound address.

**IAM.** Nothing changes for the backup. Restoring from a backup that holds email addresses needs the `email-addresses`
and `queues` actions in the [restore IAM table](#iam-policy).

### To v0.10.0 (from v0.9.0)
The backup now holds custom vocabularies (`vocabularies/`) and each language's default one
(`common/default-vocabularies.json`) (https://github.com/sethkor/connect-backup/issues/121).

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy (below) `connect:ListDefaultVocabularies` on
the instance, and `connect:SearchVocabularies` and `connect:DescribeVocabulary` on `instance/*/vocabulary/*`. Without
them the backup reports the failures and exits non-zero (the Lambda's run errors) until the policy is updated, and
writes no vocabulary or default.

Restore puts them back: `restore --type vocabularies` and `--type default-vocabularies`, and `restore --all`
([How are vocabularies restored?](#how-are-vocabularies-restored)). For the role that runs `restore`, the
[restore IAM table](#iam-policy) lists their actions, needed with `--all` only when the backup holds vocabularies.

The backup now holds the aliases of flows and flow modules and the versions they point at, in `flow-versions/` and
`flow-module-versions/` (https://github.com/sethkor/connect-backup/issues/123), and with `--versions` every published
version. The files in `flows/` and `flows-module/` haven't changed. `backup --flow-name` saves the flow's too, but
to stdout prints the flow alone, as before, unless `--versions` is given. A backup lists the flows and modules a second
time, and makes one more call for each, and one for each version saved: with hundreds of flows, check the Lambda still
finishes within its `Timeout` (300 seconds in the template). A backup deletes nothing, so in a folder or prefix used
again, the file of a flow whose last alias has since been deleted stays.

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy (below) `connect:ListContactFlowAliases` and
`connect:ListContactFlowVersions` on `instance/*/contact-flow/*`, and `connect:ListContactFlowModuleAliases` and
`connect:ListContactFlowModuleVersions` on `instance/*/flow-module/*` (the two version lists only for `--versions`).
Without them everything else is backed up, no versions or aliases are written, and the backup reports one failure for
flows and one for modules and exits non-zero (the Lambda's run errors) until the policy is updated.

Restore puts them back: `--type flow-versions` and `--type flow-module-versions`, and in `restore --all`
([How are flow versions and aliases restored?](#how-are-flow-versions-and-aliases-restored)). A restore into another
instance now maps a reference to a flow's version or alias to the target's; before, one in flow content was carried
over naming the backed-up instance's. A backup taken by an older version has no versions or aliases to map by, so where
a flow, queue, quick connect or other object in it names a flow's version or alias, restoring that into another
instance is refused, saying it isn't in the backup: take a fresh backup with this version, and restore from that. For
the role that runs `restore`, the [restore IAM table](#iam-policy) has their rows; `restore --all` needs them when the
backup has versions or aliases, and otherwise nothing new.

The backup now holds the email channel's addresses (`email-addresses/`), and each queue's file the addresses its agents
can send from (`EmailAddresses`) (https://github.com/sethkor/connect-backup/issues/122). They're backed up only:
restore, `--all` included, doesn't put them back yet.

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy (below) `connect:SearchEmailAddresses` on the
instance, `connect:DescribeEmailAddress` on `instance/*/email-address/*` and `connect:ListQueueEmailAddresses` on
`instance/*/queue/*`. Without them the backup reports the failures and exits non-zero (the Lambda's run errors) until the
policy is updated: no address is written (without either of the first two), and each queue is written without its
`EmailAddresses`, which without `connect:ListQueueEmailAddresses` alone counts it as failed. An instance with no email
addresses needs only `connect:SearchEmailAddresses`.

**Behaviour to know about (changed).**
- A restore into another instance than the one the backup came from is refused without the new
  `--into-another-instance` ([Restoring to another connect instance](#restoring-to-another-connect-instance)).  Add it
  to any script that restores one instance's backup into another.  Go callers set
  `ConnectRestore.IntoAnotherInstance`.  Restores into the backup's own instance don't change.
- `restore --all` no longer counts what restore never makes or changes as missing: the instance's own agent statuses
  (Available, Offline) and the security profiles AWS manages.
- `restore --all` now restores the security profiles whole after the rules rather than before the flows, so one Connect
  refuses no longer leaves flows it made unpublished.
- A routing profile whose manual assignment queues file is in the backup's bucket but can't be read is refused before
  any change, where before those queues were left alone with a warning.  A restore that may not list the bucket can't
  tell that from a missing file, and still warns.

### To v0.9.0 (from v0.8.0)
The backup gains the instance's integration config, each a file in `common/`: its storage configs, approved origins,
security keys, integration associations with their use cases, authentication profiles and attached files
configurations ([What is included in the backup](#what-is-included-in-the-backup)).  Restore gains them too, each
with its own `--type`, into the instance they came from or another, and `restore --all` restores them first
([How is the instance's integration config restored?](#how-is-the-instances-integration-config-restored)).

**IAM (required).**  Deploy the new `lambda/template.yaml`, or add these actions to your own policy (the
[IAM Policy](#iam-policy) section lists each with its resource): `connect:ListInstanceStorageConfigs`,
`ListApprovedOrigins`, `ListSecurityKeys`, `ListIntegrationAssociations`, `ListUseCases`, `ListAuthenticationProfiles`,
`ListAttachedFilesConfigurations` on the instance, and `DescribeAuthenticationProfile` on
`instance/*/authentication-profile/*`.  Without them the backup still runs, but it reports the failures and exits
non-zero.  To restore the new types, give the role that runs `restore` the actions in their rows of the
[restore IAM table](#iam-policy); `restore --all` now needs them too, for each file the backup holds.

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
  ([How is the instance's integration config restored?](#how-is-the-instances-integration-config-restored)).

The backup now holds proficiency routing (https://github.com/sethkor/connect-backup/issues/118): predefined attributes
(`predefined-attributes/`), each user's proficiencies (`Proficiencies` in the user's file) and each routing profile's
manual assignment queues (`routing-profile-manual-assignment-queues/`); a routing profile's file already held its
agent availability timer. Older versions read a user's file as before, ignoring `Proficiencies`. Restore puts them
back: `restore --type predefined-attributes` (and second in `restore --all`, after agent statuses and before the users
whose proficiencies name them), a user's proficiencies with `--type users`, and a routing profile's timer and manual
assignment queues with `--type routing-profiles`. A backup from an older version has no proficiencies or manual assignment queues files, so
those are left as they are; its routing profiles' files already held the agent availability timer, which is now
restored too.

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy (below) `connect:ListPredefinedAttributes`
and `connect:DescribePredefinedAttribute` on the instance, `connect:ListUserProficiencies` on the instance and
`instance/*/agent/*`, and `connect:ListRoutingProfileManualAssignmentQueues` on `instance/*/routing-profile/*`.
Without them the backup reports the failures and exits non-zero (the Lambda's run errors) until the policy is
updated: no predefined attribute or manual assignment queues are written, and each user is written without its
proficiencies and counted as failed. For the role that runs `restore`, the
[restore IAM table](#iam-policy) lists the new actions in its `predefined-attributes`, `users` and `routing-profiles`
rows: restoring a backup taken with this version needs them, and restoring any routing profile whose file has a timer
(older backups' included) needs `connect:UpdateRoutingProfileAgentAvailabilityTimer`.

The backup now holds rules and evaluation forms (https://github.com/sethkor/connect-backup/issues/120): one file each in
`rules/` and `evaluation-forms/`. Restore puts them back: `restore --type evaluation-forms` and `--type rules`, and
`restore --all` after the flows ([How are rules and evaluation forms
restored?](#how-are-rules-and-evaluation-forms-restored)). For the role that runs `restore`, the
[restore IAM table](#iam-policy) lists their actions; restoring into another instance or with `--all` also needs
`connect:ListEvaluationForms` and `connect:ListRules`.

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy (below) `connect:ListRules` and
`connect:ListEvaluationForms` on the instance, `connect:DescribeRule` on `instance/*/rule/*` and
`connect:DescribeEvaluationForm` on `instance/*/evaluation-form/*`. Without them the backup reports the failures and
exits non-zero (the Lambda's run errors) until the policy is updated, and writes no rule or evaluation form.

The backup now holds task templates (`task-templates/`) and customer-managed views (`views/`)
(https://github.com/sethkor/connect-backup/issues/119).

**IAM.** Deploy the new `lambda/template.yaml`, or add to your own policy (below) `connect:ListTaskTemplates` and
`connect:ListViews` on the instance, `connect:GetTaskTemplate` on `instance/*/task-template/*`, and
`connect:DescribeView` and `connect:ListViewVersions` on `instance/*/view/*`. Without them the backup reports the
failures and exits non-zero (the Lambda's run errors) until the policy is updated: no task template or view is
written, or, without `connect:ListViewVersions` alone, each view is written without its versions and counted as
failed. Restore puts them back: `restore --type task-templates` and `--type views`, and in `restore --all` (views
after predefined attributes; task templates made naming the flows once those are made, and restored whole once the
flows are published). For the role that runs `restore`, the [restore IAM table](#iam-policy) lists the new actions
in its `task-templates` and `views` rows; `restore --all` and a restore into another instance also need
`connect:ListTaskTemplates` and `connect:ListViews` to match them by name, when the backup has them.

**Dry run.** `--dry-run` now prints `(redacted)` in place of a user's names, email addresses and phone numbers.

### To v0.8.0 (from v0.7.0)
Restore can now restore into another instance, account or Region, matching objects and their references by name, and
`restore --all <backup folder>` restores a whole backup in dependency order, with `--create-missing` and `--dry-run`
([Restoring to another connect instance](#restoring-to-another-connect-instance)).  Restore also puts back each
object's tags, and gains quick connects (`--type quick-connects`, and in `--all`) and phone numbers (`--type
phone-numbers`, and last in `--all`: their description, flow and tags, never claiming one).  The backup is unchanged
(backups already held tags) but for one case: a queue whose quick connects can't be listed is now written without
them, and still counted as failed, where before it wasn't written at all.

**IAM.**  Nothing changes for the backup or `lambda/template.yaml`.  For the role that runs `restore` (the
[restore IAM table](#iam-policy) lists each row):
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
  [How are prompts restored?](#how-are-prompts-restored).
- Restoring into another instance, or with `--all`, needs every action in that row of the table (list and describe
  actions both), and from S3 `s3:ListBucket` on the backup's prefix.

**Command line.**
- `--type` is required unless `--all` is given; without either, `restore` says "required flag --type not provided:
  give --type, or --all for a whole backup".
- The commented-out `--dest-arn` flag is gone: `--instance` is the instance restored into, whether the backup came from
  it or not.

**Behaviour to know about.**
- `--instance` naming another instance than the backup's makes restore write by name into that instance.  Nothing
  else asks before it does: run with `--dry-run` first to see the mapping and every change.
- A name the target is missing, or holds twice, refuses the restore before any change, naming every one.
- Restore adds tags and puts back their values, but never removes a tag added since the backup.
- A routing profile's queues are listed first: missing ones are associated, the rest updated.
- A queue file without `QuickConnects` (above) restores everything else and leaves the queue's quick connects as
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

### To v0.7.0 (from v0.6.0)
Restore gains queues (with their quick connects), flow modules, hours of operation (with their overrides and parent
and child hours), the user hierarchy structure and groups, and the instance's Lambda functions, Lex bots and
attributes ([Restoration](#restoration) lists the `--type` values).  The backup is unchanged.

**IAM.**  Nothing changes for the backup or `lambda/template.yaml`.  To restore a new type, give the role that runs
`restore` the actions in its row of the [restore IAM table](#iam-policy).  Lambda functions, Lex bots and some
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

### To v0.6.0 (from v0.5.0)
**IAM (required).**  Deploy the new `lambda/template.yaml`, or add these actions to your own policy (the
[IAM Policy](#iam-policy) section lists each with its resource):
- Security profiles: `connect:ListSecurityProfiles`, `DescribeSecurityProfile`, `ListSecurityProfilePermissions`,
  `ListSecurityProfileApplications`, `ListSecurityProfileFlowModules`, `ListSecurityProfileAIAgents`.
- Prompts: `connect:DescribePrompt`, `GetPromptFile`.
- Quick connects: `connect:DescribeQuickConnect`, `ListQueueQuickConnects`.
- Hours of operation: `connect:ListHoursOfOperationOverrides`, `ListChildHoursOfOperations`.
- Phone numbers: `connect:ListPhoneNumbersV2`, `DescribePhoneNumber`, `ListFlowAssociations`.
- Agent statuses: `connect:ListAgentStatuses`, `DescribeAgentStatus`.

Without them the backup still runs, but it reports the failures and exits non-zero.  Queues fail entirely without
`ListQueueQuickConnects`, and hours of operation fail entirely if either of the two hours actions is missing; each new type
(security profiles, prompts, quick connects, phone numbers, agent statuses) fails on its own and the rest backs up.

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

## IAM Policy
A backup needs the following IAM access at a minimum: these are the statements `lambda/template.yaml` gives the Lambda,
which also gets CloudWatch Logs access (`AWSLambdaBasicExecutionRole`).  The resource scope is left as `*` to cover the
use case of backing up all connect instances, but the scope can be limited to a particular instance only (as per the
comments below).  Outside the template, replace `${s3Bucket.Arn}` with your bucket's ARN.

`s3:GetObject` lets a backup to S3 leave a prompt's audio alone when the object already holds the same bytes (checked
with `HeadObject` and the object's SHA-256), so a scheduled backup into a versioned bucket doesn't keep another copy
of every prompt's audio each run. Without it the audio is put every time, as the JSON files are.

`s3:PutObjectAcl` is needed as well only with `--bucket-owner-full-control` (or `BucketOwnerFullControl` for the
Lambda): the template leaves it out, since its own bucket is in the same account.

```
            - Effect: Allow
              Action:
                - s3:PutObject
                - s3:GetObject # prompt audio that hasn't changed isn't put again
                # Add s3:PutObjectAcl if you set BucketOwnerFullControl (BUCKET_OWNER_FULL_CONTROL)
              Resource: !Sub "${s3Bucket.Arn}/*"
            - Effect: Allow
              Action:
                - ds:DescribeDirectories # Connect's ListInstances and DescribeInstance need it
              Resource: "*"
            - Effect: Allow
              Action:
                - connect:ListInstances
              Resource: "*"
            - Effect: Allow
              Action:
                - connect:DescribeInstance
                - connect:ListInstanceAttributes
                - connect:ListContactFlows
                - connect:ListContactFlowModules
                - connect:ListQuickConnects
                - connect:ListRoutingProfiles
                - connect:ListUserHierarchyGroups
                - connect:DescribeUserHierarchyStructure
                - connect:ListUsers
                - connect:ListPrompts
                - connect:ListHoursOfOperations
                - connect:ListQueues
                - connect:DescribeQueue
                - connect:ListLambdaFunctions
                - connect:ListLexBots
                - connect:ListBots
                - connect:ListPredefinedAttributes
                - connect:DescribePredefinedAttribute
                - connect:ListUserProficiencies # needs the instance and the user
                - connect:ListTaskTemplates
                - connect:ListViews
                - connect:ListSecurityProfiles
                - connect:ListSecurityProfileFlowModules # needs the instance and the security profile
                - connect:ListHoursOfOperationOverrides # needs the instance and the hours of operation
                - connect:ListChildHoursOfOperations # needs the instance and the hours of operation
                - connect:ListFlowAssociations
                - connect:ListInstanceStorageConfigs
                - connect:ListApprovedOrigins
                - connect:ListSecurityKeys
                - connect:ListIntegrationAssociations
                - connect:ListUseCases # checked on the instance only (Service Authorization Reference)
                - connect:ListAuthenticationProfiles
                - connect:ListAttachedFilesConfigurations
                - connect:ListRules
                - connect:ListEvaluationForms
                - connect:ListDefaultVocabularies
                - connect:SearchEmailAddresses # needs the instance, and connect:DescribeEmailAddress below
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}"
            - Effect: Allow
              Action:
                - connect:DescribeAuthenticationProfile
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/authentication-profile/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/authentication-profile/*"
            - Effect: Allow
              Action:
                - connect:DescribeContactFlow # a flow's versions too, as <flow ID>:<version>
                - connect:ListContactFlowAliases
                - connect:ListContactFlowVersions # only for a backup of every version (--versions)
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/contact-flow/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/contact-flow/*"
            - Effect: Allow
              Action:
                - connect:DescribeContactFlowModule # a module's versions too
                - connect:ListContactFlowModuleAliases
                - connect:ListContactFlowModuleVersions # only for a backup of every version (--versions)
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/flow-module/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/flow-module/*"
            - Effect: Allow
              Action:
                - connect:DescribeUser
                - connect:ListUserProficiencies
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/agent/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/agent/*"
            - Effect: Allow
              Action:
                - connect:DescribeRoutingProfile
                - connect:ListRoutingProfileQueues
                - connect:ListRoutingProfileManualAssignmentQueues
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/routing-profile/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/routing-profile/*"
            - Effect: Allow
              Action:
                - connect:DescribeUserHierarchyGroup
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/agent-group/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/agent-group/*"
            - Effect: Allow
              Action:
                - connect:DescribeHoursOfOperation
                - connect:ListHoursOfOperationOverrides
                - connect:ListChildHoursOfOperations
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/operating-hours/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/operating-hours/*"
            - Effect: Allow
              Action:
                - connect:DescribePrompt
                - connect:GetPromptFile
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/prompt/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/prompt/*"
            - Effect: Allow
              Action:
                - connect:DescribeSecurityProfile
                - connect:ListSecurityProfilePermissions
                - connect:ListSecurityProfileApplications
                - connect:ListSecurityProfileFlowModules
                - connect:ListSecurityProfileAIAgents
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/security-profile/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/security-profile/*"
            - Effect: Allow
              Action:
                - connect:DescribeQuickConnect
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/transfer-destination/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/transfer-destination/*"
            - Effect: Allow
              Action:
                - connect:ListQueueQuickConnects
                - connect:ListQueueEmailAddresses
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/queue/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/queue/*"
            - Effect: Allow
              Action:
                - connect:ListAgentStatuses
                - connect:DescribeAgentStatus
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/agent-state/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/agent-state/*"
            - Effect: Allow
              Action:
                - connect:GetTaskTemplate
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/task-template/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/task-template/*"
            - Effect: Allow
              Action:
                - connect:DescribeView # a view's saved content too, as <view ID>:$SAVED
                - connect:ListViewVersions
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/view/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/view/*"
            - Effect: Allow
              Action:
                - connect:DescribeRule
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/rule/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/rule/*"
            - Effect: Allow
              Action:
                - connect:DescribeEvaluationForm
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/evaluation-form/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/evaluation-form/*"
            - Effect: Allow
              Action:
                - connect:SearchVocabularies # checked on the vocabularies, not the instance
                - connect:DescribeVocabulary
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/vocabulary/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/vocabulary/*"
            - Effect: Allow
              Action:
                - connect:DescribeEmailAddress
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/email-address/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/email-address/*"
            # Phone numbers are the account's, not an instance's: their ARNs have no instance in them
            - Effect: Allow
              Action:
                - connect:ListPhoneNumbersV2
                - connect:DescribePhoneNumber
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:phone-number/*"
```

Restore and rename-flows aren't in the Lambda's policy.  To run them, add the actions below; restoring a tagged object (a flow, flow
module, queue, quick connect, routing profile, user, hours of operation, user hierarchy group, agent status, phone
number, email address, security profile, prompt, task template, view or vocabulary; predefined attributes, the instance-wide files in `common/` and the hierarchy
structure have no tags) also needs `connect:TagResource` on that object, in place or with `--create` (Connect checks
it for tags passed to a create call too). Restore never calls `UntagResource`.

| Command | Actions |
|---|---|
| `restore` from S3 | `s3:GetObject` on the backup's objects; into another instance or with `--all`, `s3:ListBucket` on the backup's prefix too. In place without `s3:ListBucket`, a routing profile's manual assignment queues file that can't be read is taken as missing, with a warning |
| `restore` into another instance, or with `--all` | `connect:DescribeInstance`, and to match names the list of each type the restored objects refer to: `connect:ListHoursOfOperations`, `connect:ListQueues`, `connect:ListContactFlows`, `connect:ListContactFlowModules`, `connect:ListRoutingProfiles`, `connect:ListSecurityProfiles`, `connect:ListPrompts`, `connect:ListQuickConnects`, `connect:ListUsers`, `connect:ListAgentStatuses`, `connect:ListPredefinedAttributes`, `connect:ListTaskTemplates`, `connect:ListViews`, `connect:ListPhoneNumbersV2` (on `phone-number/*` too), `connect:SearchEmailAddresses` (with `connect:DescribeEmailAddress`), `connect:ListUserHierarchyGroups` with `connect:DescribeUserHierarchyGroup`, `connect:ListEvaluationForms`, `connect:ListRules`, `connect:SearchVocabularies` (on `instance/*/vocabulary/*`), and `connect:ListLambdaFunctions` for Lambda ARNs in flow content |
| `restore --all` | the actions of the types it restores (`instance-storage-configs` into the same instance only, `approved-origins`, `security-keys`, `integration-associations`, `authentication-profiles`, `attached-files-configurations`, `agent-statuses`, `predefined-attributes`, `views`, `hours-of-operation`, `prompts`, `user-hierarchy-structures`, `user-hierarchy-groups`, `security-profiles`, `email-addresses`, `queues`, `routing-profiles`, `users`, `quick-connects`, `flows-module`, `flows`, `flow-module-versions`, `flow-versions`, `task-templates`, `evaluation-forms`, `rules`, `phone-numbers`, `vocabularies`, `default-vocabularies`) below, with `--create-missing` their `--create` ones too; not the Lambda functions', Lex bots' and attributes' |
| `restore --type flows` | `connect:UpdateContactFlowContent`; with `--create`, `connect:CreateContactFlow` |
| `restore --type flows-module` | `connect:UpdateContactFlowModuleContent`, `connect:UpdateContactFlowModuleMetadata`; with `--create`, `connect:CreateContactFlowModule` and `connect:UpdateContactFlowModuleMetadata` (for an archived module) |
| `restore --type flow-versions` | `connect:ListContactFlowAliases`, `connect:ListContactFlowVersions`, `connect:DescribeContactFlow` (to compare versions), `connect:CreateContactFlowVersion`, `connect:CreateContactFlowAlias`, `connect:UpdateContactFlowAlias` (only for what the flow lacks or that differs), and with `--republish-versions` or for a flow `restore --all` made, `connect:UpdateContactFlowContent`; all on `instance/*/contact-flow/*` |
| `restore --type flow-module-versions` | `connect:ListContactFlowModuleAliases`, `connect:ListContactFlowModuleVersions`, `connect:DescribeContactFlowModule`, `connect:CreateContactFlowModuleVersion`, `connect:CreateContactFlowModuleAlias`, `connect:UpdateContactFlowModuleAlias`, and `connect:UpdateContactFlowModuleContent`, in the same cases; all on `instance/*/flow-module/*` |
| `restore --type queues` | `connect:UpdateQueueName`, `connect:UpdateQueueHoursOfOperation`, `connect:UpdateQueueMaxContacts`, `connect:UpdateQueueOutboundCallerConfig`, `connect:UpdateQueueStatus`, `connect:ListQueueQuickConnects`, `connect:AssociateQueueQuickConnects`, `connect:DisassociateQueueQuickConnects`; with `--create`, `connect:CreateQueue`, `connect:UpdateQueueStatus` (for a disabled queue) and `connect:AssociateQueueQuickConnects`. When the backup has email addresses for the queue, either way: `connect:SearchEmailAddresses` on the instance (with `connect:DescribeEmailAddress` on `instance/*/email-address/*`), and `connect:UpdateQueueOutboundEmailConfig`, `connect:ListQueueEmailAddresses` and `connect:AssociateQueueEmailAddresses` on `instance/*/queue/*` |
| `restore --type quick-connects` | `connect:UpdateQuickConnectName`, `connect:UpdateQuickConnectConfig`; with `--create`, `connect:CreateQuickConnect` |
| `restore --type routing-profiles` | `connect:UpdateRoutingProfileName`, `connect:UpdateRoutingProfileConcurrency`, `connect:UpdateRoutingProfileDefaultOutboundQueue`, `connect:ListRoutingProfileQueues`, `connect:AssociateRoutingProfileQueues` (for queues the profile doesn't have), `connect:UpdateRoutingProfileQueues` (for those it has), `connect:UpdateRoutingProfileAgentAvailabilityTimer` (when the backup has a timer), and when the backup has manual assignment queues `connect:ListRoutingProfileManualAssignmentQueues` and `connect:AssociateRoutingProfileQueues`; with `--create`, `connect:CreateRoutingProfile` and `connect:AssociateRoutingProfileQueues` |
| `restore --type users` | `connect:UpdateUserIdentityInfo`, `connect:UpdateUserSecurityProfiles`, `connect:UpdateUserPhoneConfig`, `connect:UpdateUserRoutingProfile`, `connect:UpdateUserHierarchy` (when the user has a hierarchy group), and when the backup has proficiencies `connect:ListUserProficiencies`, `connect:AssociateUserProficiencies` and `connect:UpdateUserProficiencies`; with `--create`, `connect:CreateUser` and `connect:AssociateUserProficiencies` |
| `restore --type hours-of-operation` | `connect:UpdateHoursOfOperation`, `connect:ListHoursOfOperationOverrides`, `connect:CreateHoursOfOperationOverride`, `connect:UpdateHoursOfOperationOverride`, `connect:DeleteHoursOfOperationOverride`, `connect:DescribeHoursOfOperation`, `connect:ListChildHoursOfOperations`, `connect:AssociateHoursOfOperations`, `connect:DisassociateHoursOfOperations` (the last two only when the parents or children differ); with `--create`, `connect:CreateHoursOfOperation` and `connect:CreateHoursOfOperationOverride` |
| `restore --type user-hierarchy-structures` | `connect:UpdateUserHierarchyStructure` |
| `restore --type user-hierarchy-groups` | `connect:UpdateUserHierarchyGroupName`; with `--create`, `connect:CreateUserHierarchyGroup` |
| `restore --type prompts` | `connect:DescribePrompt`, `connect:GetPromptFile`, `connect:UpdatePrompt` (only when something differs); with `--create`, `connect:CreatePrompt`. From S3, `s3:ListBucket` on the backup's prefix (to find the audio beside the prompt's file) and `s3:GetObject` on the backup's audio objects (to compare it, and for Connect to read new audio by its S3 URI with the restore's own access; for SSE-KMS presumably `kms:Decrypt` on the key, inferred, not verified; [How are prompts restored?](#how-are-prompts-restored)) |
| `restore --type security-profiles` | `connect:DescribeSecurityProfile`, `connect:ListSecurityProfilePermissions`, `connect:ListSecurityProfileApplications`, `connect:ListSecurityProfileFlowModules`, `connect:ListSecurityProfileAIAgents` (to compare the profile with the backup), `connect:UpdateSecurityProfile` (only when they differ); with `--create`, `connect:CreateSecurityProfile` |
| `restore --type phone-numbers` | `connect:ListPhoneNumbersV2` (on the instance and `phone-number/*`, to check the instance holds the number), `connect:UpdatePhoneNumberMetadata` (when the backup has a description) on `phone-number/*`, `connect:AssociatePhoneNumberContactFlow` (when it's routed to a flow) on the instance, the number and the flow, and `connect:TagResource` on `phone-number/*` for a tagged number; no `--create` |
| `restore --type email-addresses` | `connect:SearchEmailAddresses` on the instance, and on `instance/*/email-address/*` `connect:DescribeEmailAddress`, `connect:UpdateEmailAddressMetadata` (when the backup has a description or display name), `connect:AssociateEmailAddressAlias` (when it has an alias the address lacks) and `connect:TagResource` for a tagged address; with `--create`, `connect:CreateEmailAddress` on the instance |
| `restore --type predefined-attributes` | `connect:ListPredefinedAttributes` (to find the attribute by name), `connect:UpdatePredefinedAttribute`; with `--create`, `connect:CreatePredefinedAttribute` |
| `restore --type task-templates` | `connect:UpdateTaskTemplate` on `task-template/*` and `connect:TagResource` for a tagged template; with `--create`, `connect:CreateTaskTemplate` (and `connect:TagResource` on the new template: Connect's create takes no tags) |
| `restore --type views` | `connect:UpdateViewMetadata`, `connect:UpdateViewContent` on `view/*` and `connect:TagResource` for a tagged view; with `--create`, `connect:CreateView` (with `connect:TagResource` for a tagged view) and `connect:UpdateViewContent` for a view published and then edited |
| `restore --type agent-statuses` | `connect:UpdateAgentStatus` (for a custom status; the instance's own are left alone); with `--create`, `connect:CreateAgentStatus` |
| `restore --type evaluation-forms` | `connect:DescribeEvaluationForm` (for the version to make a new one from), `connect:UpdateEvaluationForm`, `connect:ActivateEvaluationForm` (when the backed-up version was active), on `instance/*/evaluation-form/*`; with `--create`, `connect:CreateEvaluationForm` and `connect:ActivateEvaluationForm` |
| `restore --type rules` | `connect:UpdateRule` on `instance/*/rule/*`; with `--create`, `connect:CreateRule` |
| `restore --type vocabularies` | `connect:SearchVocabularies`, `connect:DescribeVocabulary` on `instance/*/vocabulary/*`; with `--create`, `connect:CreateVocabulary` there too |
| `restore --type default-vocabularies` | `connect:ListDefaultVocabularies`, `connect:AssociateDefaultVocabulary` (only for a language whose default differs) on the instance, and `connect:SearchVocabularies` on `instance/*/vocabulary/*` |
| `restore --type lambdas` | `connect:ListLambdaFunctions`, `connect:AssociateLambdaFunction`, `connect:DisassociateLambdaFunction` (the associate only when the backup holds a function the instance lacks, the disassociate only with `--remove-extras`), with `lambda:AddPermission` and `lambda:RemovePermission` on the functions for `connect.amazonaws.com` (Connect changes each function's resource policy as the caller) |
| `restore --type lex-bots` | `connect:ListLexBots`, `connect:AssociateLexBot`, `connect:DisassociateLexBot` (the associate only when the backup holds a bot the instance lacks, the disassociate only with `--remove-extras`), with at least `lex:GetBot` and `iam:PutRolePolicy` on Connect's service-linked role (and `iam:CreateServiceLinkedRole` if the instance has none yet), as the Connect console needs |
| `restore --type lex-v2-bots` | `connect:ListBots`, `connect:AssociateBot`, `connect:DisassociateBot` (the associate only when the backup holds a bot the instance lacks, the disassociate only with `--remove-extras`), with `lex:DescribeBotAlias`, `lex:CreateResourcePolicy`, `lex:UpdateResourcePolicy`, `lex:DeleteResourcePolicy` and `iam:PutRolePolicy` on Connect's service-linked role, at least (and `iam:CreateServiceLinkedRole` if the instance has none yet), as the Connect console needs |
| `restore --type attributes` | `connect:ListInstanceAttributes`, `connect:UpdateInstanceAttribute` (only for an attribute that differs; `connect:AttributeType` can limit which); some attributes need more, as the Connect console does: `logs:CreateLogGroup` for `CONTACTFLOW_LOGS`, `iam:CreateServiceLinkedRole` and `iam:PutRolePolicy` for `CONTACT_LENS` and the like |
| `restore --type instance-storage-configs` | `connect:ListInstanceStorageConfigs`, `connect:AssociateInstanceStorageConfig` (for a resource type with no config of that storage type), `connect:UpdateInstanceStorageConfig` (for one with another); `connect:StorageResourceType` can limit which. To check the targets exist, `s3:ListBucket` on each bucket (for `HeadBucket`), `kinesis:DescribeStreamSummary`, `firehose:DescribeDeliveryStream` (without them the check is logged and skipped). Connect's console also needs, for the instance's service-linked role, `iam:PutRolePolicy`, and `s3:GetBucketLocation`, `s3:GetBucketAcl`, `kinesis:DescribeStream`, `firehose:DescribeDeliveryStream`, `kms:DescribeKey` and `kms:CreateGrant` for the KMS key: inferred from the console's permissions, not verified for the API |
| `restore --type approved-origins` | `connect:ListApprovedOrigins`, `connect:AssociateApprovedOrigin`, with `--remove-extras` `connect:DisassociateApprovedOrigin` |
| `restore --type security-keys` | `connect:ListSecurityKeys`, `connect:AssociateSecurityKey`, with `--remove-extras` `connect:DisassociateSecurityKey` |
| `restore --type integration-associations` | `connect:ListIntegrationAssociations`, `connect:ListUseCases`, `connect:CreateIntegrationAssociation` (on the instance and `integration-association/*`), `connect:CreateUseCase` (on the instance, `integration-association/*` and `use-case/*`), with `--remove-extras` `connect:DeleteUseCase` and `connect:DeleteIntegrationAssociation`; the integrated service's own permissions as Connect's console needs them for some types (inferred, not verified) |
| `restore --type authentication-profiles` | `connect:ListAuthenticationProfiles`, `connect:DescribeAuthenticationProfile` and `connect:UpdateAuthenticationProfile` (only when it differs) on `instance/*/authentication-profile/*` |
| `restore --type attached-files-configurations` | `connect:ListAttachedFilesConfigurations`, `connect:UpdateAttachedFilesConfiguration` (only for a scope that differs) |
| `rename-flows` | `connect:DescribeInstance` (with `ds:DescribeDirectories`), `connect:ListContactFlows`, `connect:UpdateContactFlowName` |

## FAQ
#### Can I take a backup json and restore it manually via the AWS Connect Console?
No.  The export/import function on the console supports a completely different format to the AWS API leveraged by `connect-backup`

#### How about restoring a call flow export taken manually from the AWS Connect Console?
No.  Like the question above, the formats are very different.

#### Can I restore to a different connect instance as the source?
Yes, matching objects by name: see [Restoring to another connect instance](#restoring-to-another-connect-instance).

#### Why not use CloudFormation's IaC generator instead?
The [IaC generator](https://docs.aws.amazon.com/AWSCloudFormation/latest/UserGuide/generate-IaC.html) scans the
resources an account has now and writes a CloudFormation template for them, which you can then import into a stack.
It's the right tool if you want an instance managed as a stack from here on. It isn't a backup:

- **It only sees what exists now.** A flow changed or deleted yesterday, or an instance that's gone, can't be scanned.
  A connect-backup backup is a copy you can restore from after the change. Each run rewrites the files of the objects
  that still exist in the same folder or prefix, and leaves the files of deleted or renamed objects in place (so a
  `restore --all` can bring them back); the [Lambda](#lambda) template's bucket has versioning on, so earlier runs are
  kept as object versions: copy the versions you want to an empty prefix and restore from there.
- **It doesn't cover everything.** Its [supported types](https://docs.aws.amazon.com/AWSCloudFormation/latest/UserGuide/generate-IaC-supported-resources.html)
  (read December 2026) leave out, among others, the user hierarchy structure, Contact Lens rules, flow module versions
  and aliases, workspaces and notifications. connect-backup backs up and restores all of these but workspaces and
  notifications. A template models at most 500 resources, so a large instance's users, queues and flows
  need several templates. Write-only properties, such as a user's password, have to be filled in by hand.
- **Restoring means deploying a stack.** connect-backup writes the [types it restores](#restoration) back into an
  instance as it is, one type or the whole backup, with a `--dry-run` first. Most go into the same instance or another,
  matching objects by name and rewriting the ARNs in flow content to the target's (see
  [Restoring to another connect instance](#restoring-to-another-connect-instance)); a phone number
  goes back only into the instance that has claimed it, and the instance's Lambda functions, Lex bots and attributes
  only into the one they came from.

The two work together: a connect-backup backup to recover from, and the IaC generator if you later want the instance
in CloudFormation.

#### Can I back-up and restore saved flows?
No.  Only published flows can be operated on.  This is a limitation of the AWS API.

#### How are routing profile queues restored?
With their routing profile: restoring `routing-profiles/<name>.json` also reads the profile's queues from
`routing-profile-queues/<routing-profile-id>.json` in the same backup (folder or S3 prefix), so restore from a whole
backup, not a lone copy of the profile's file. Restore reads both before it changes anything. It lists the profile's
queues, associates those the backup holds that it doesn't have and updates the priority and delay of the rest; queues
added since the backup are left.

#### How are flow modules restored?
From a module's file in `flows-module/`; a file that isn't a module's (a flow's, say) is refused before any change. In
place, by the module's ID, restore puts back its name, description and state (active or archived) with
`UpdateContactFlowModuleMetadata`, and its content and settings with `UpdateContactFlowModuleContent`. A module
backed up with no description or settings keeps the ones it has. With `--create` it makes a new module with the
backup's content, description, settings and external invocation setting, archived if the backup is. The external
invocation setting isn't restored in place (Connect has no call to change it). Its versions and aliases are restored
separately ([below](#how-are-flow-versions-and-aliases-restored)).
What the content refers to by ARN (prompts, queues, Lambda functions) must exist in the instance; in another
instance it's matched by name ([Restoring to another connect instance](#restoring-to-another-connect-instance)).

#### How are flow versions and aliases restored?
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
an edit someone else publishes in them is overwritten; and a draft saved on the flow and not published is likely lost,
as with any restore of a flow. Use `--republish-versions` when the flow is quiet.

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

#### How are phone numbers restored?
In place only, from a phone number file (`{PhoneNumber, FlowAssociation}`), to the number the instance has claimed:
in the instance the backup came from, by its ID, or else by the number itself (released and claimed again since, it
has a new ID); in another, by the number. Restore puts back its
description and the flow it's routed to (that flow must exist in the instance: by ID, or by name in another), and adds
its tags. It never claims or releases a number, so a number the instance hasn't claimed (released, or moved to another
instance, since the backup) is refused before any change (skipped, by `--all`), and so is `--create`. Messages name a
number by its backed-up ID, not the number, and leave the number out of its file's name. A backup with no description, or routed to no flow, leaves the number's description, or
flow, as it is.

#### How are email addresses restored?
From an email address file, in place, to the address of the same ID in the instance the backup came from, or the same
address in another. Restore puts back its display name and description (one the backup has none of is left as it is),
its alias and its tags. With `--create ADDRESS` it makes a new address with them, whose email domain must be set up in
the instance first: Connect refuses it otherwise, and the error says so. An alias serves one address, so it goes with the
backed-up address only, not with one made under another. An address has one alias at most: when the instance's has a
different one, that one is kept, everything else is restored, and the restore fails, naming both by their IDs. The flow
that handles mail sent to an address isn't backed up, so set it on a new address yourself.

With `--all --create-missing`, an address the instance can't make is skipped with a warning, the rest is restored
without it, and the restore ends in an error naming it. If a flow, flow module or rule names that address, the restore
is refused instead, naming both, with nothing but email addresses changed: missing ones are made before anything else. Messages name an address by its backed-up ID,
not the address, though an error from Connect, or about reading the backup's file, may hold it.

#### How are queues restored?
From a queue file of v0.6.0 or later (`{Queue, QuickConnects}`); an older one is refused. One without `QuickConnects`
(the backup couldn't list them) restores everything else and leaves the queue's quick connects as they are. In place, by the queue's ID,
restore puts back the name, description, hours of operation, maximum contacts, outbound caller ID and outbound flow,
and status, then makes the queue's quick connects the backed-up ones: those added since are removed and those removed
since are put back. With `--create` it makes a new queue with the backup's settings and quick connects. The hours, the
outbound flow, the caller ID number and the quick connects must exist in the instance: by ID in the instance the backup
came from, by name in another ([Restoring to another connect instance](#restoring-to-another-connect-instance)). So must the
queue's email addresses: its default outbound one is set to the backup's, and those it lacks are added, but none is
removed, nor a default the backup has none of. A queue can have 50: one that would end up with more is refused before it's
changed (by `--all`, restored with its email addresses left as they are, and named at the end). A backup without `EmailAddresses` (from before v0.10.0, or the backup
couldn't list them) leaves them as they are. If `--create` fails after the queue is made (setting a disabled queue's
status, or adding its quick connects or email addresses), the error names the new queue's ID: restoring the file again in place would write to
the backed-up queue, and with `--create` again would fail on the name, so finish the new queue by hand or delete it
first.
A routing profile's `--create` says the same when adding its queues fails.

#### How are quick connects restored?
From a quick connect file (as `DescribeQuickConnect` gives it). In place, by the quick connect's ID, restore puts back
the name, description and configuration: its type, its destination (a user, a queue, a phone number or a flow) and the
flow it uses. With `--create` it makes a new quick connect with the backup's description and configuration. The user,
queue and flow must exist in the instance: by ID in the instance the backup came from, by name in another
([Restoring to another connect instance](#restoring-to-another-connect-instance)); a phone number is restored as it is.
Which queues offer the quick connect is restored with the queues (`--type queues`).

#### How are hours of operation restored?
From their file alone, written by v0.6.0 or later (`{HoursOfOperation, Overrides, ChildHours}`; an older file is
refused: back up again). In place, the hours get the backup's name, description, time zone and weekly hours, and end
with exactly the backup's overrides: one the backup doesn't hold is deleted, one that differs is updated, one that's
gone is made again (with a new ID), and one that matches is left alone. The hours they inherit from (their parents)
and the hours that inherit from them (their children) are linked and unlinked to match the backup, so restoring one
hours file can change another's parents. With `--create`, new hours are made under the new name with the backup's
overrides and parents; the children stay with the hours they were backed up from. The parents and children are matched
by ID in the instance the backup came from and by name in another, the overrides by ID or else by name (so one made
again is updated, not made again, by the next restore). A description added since the backup is kept: Connect's update
leaves out what the backup doesn't hold.

#### How are security profiles restored?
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

#### How are agent statuses restored?
From a status's file in `agent-statuses/`. Only a custom status (type `CUSTOM`) is restored: the instance's own
Available and Offline can't be made or changed this way, so their files are skipped, with a message. In place, the
status gets the backup's name, description, state (enabled or disabled) and display order with `UpdateAgentStatus`;
with `--create`, a new status is made with them. In another instance the status restored over is the one of its name
there ([Restoring to another connect instance](#restoring-to-another-connect-instance)). Connect can't delete an agent
status, so one made by mistake can only be disabled.

#### How are rules and evaluation forms restored?
An evaluation form's active version is locked, so `--type evaluation-forms` restores the backed-up version as a new
version of the form, made from its latest (or the latest version itself, while that's an unlocked draft), and activates
it when the backed-up version was the active one. A backed-up draft leaves the form's active version, if it has one,
active. A restore over a form whose latest version is locked makes a new version; an unlocked latest draft is
overwritten. With `--create`, a new form is made under the new title (and activated likewise). In another instance the
form restored over is the one of the same title there, and the users its review notifications go to are mapped by name.
An answer option scored 0 in a scored form is sent with its score of 0, which the AWS SDK would otherwise leave out
(Connect then refuses the form: "Answer options must define a score").

`--type rules` restores a rule's conditions, actions, publish status and pre-evaluation filters with `UpdateRule`;
Connect can't change a rule's event source, so the rule keeps its own (`--create NAME` makes a new rule with the
backed-up event source). In another instance the rule restored over is the one of the same name there, and what it
names by ID is mapped by name: the flow a task action starts, the users a notification goes to (and those it
excludes), the form an automated evaluation submits, and each ID in its conditions (Connect's rules language names
queues, routing profiles, task templates and the like by ID), found by looking it up among the backup's objects. An ID
in the conditions that's no backed-up object's (a value that merely looks like an ID, say), a Cases action (its template and fields aren't backed up), an information extraction or an
event source that's a third-party integration (with `--create`) can't be mapped, and refuses the restore before
anything changes. In the instance the backup came from, everything is sent as it was backed up, but for the IDs of
objects the restore has just made again (`--all --create-missing`), which become the new ones. `restore --all`
restores evaluation forms and then rules after the flows, users and queues they name, and doesn't restore again a form
or rule it has just made with `--create-missing`.

#### How are vocabularies restored?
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

#### How is proficiency routing restored?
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

#### How are task templates and views restored?
A task template restores in place by its ID (in another instance, the template of its name there), or with
`--create NAME` as a new one: its description, fields, their defaults and constraints, status and the flows it names
(its flow and self-assign flow) and the flow module its wrap-up hook runs, each mapped to the flow or module of the same
name in the instance restored into, which must exist there. The backup's fields are sent as the whole list; a field's
default value is sent as it is, unmapped. Constraint and default lists the backup lacks are sent empty, as Connect
refuses them missing. Connect's create takes no tags, so a new template is tagged once made. `restore --all --create-missing` makes a missing template
right after the flows it names are made (saved), naming them but not its wrap-up module (Connect refuses a template
naming no flow), so a flow can name the template, and restores it whole once those flows are published and the
modules made.

A view restores its name, description and content (its template and actions; Connect works out the input schema),
with its status, from the top of its file: a published view (`Status: PUBLISHED`, its newest content the published
one) is published, and a view only saved (`Status: SAVED`) is saved. A view published and then edited and saved has
its published content (`Published` in its file) published first and the edits saved over it, so it gets both back (if the
second call fails, the view holds the published content alone until the restore runs again). Its versions aren't
restored: Connect numbers each version as it's made. A view refers to nothing restore maps, but a flow can name a view
or a task template by ARN: in another instance those ARNs are mapped to the objects of the same name, a view's version
qualifier (`:$LATEST`, `:2`) kept as it is, so a flow naming a numbered version of a view that restore made, or that
the other instance numbers differently, can fail to publish: point it at `$LATEST`.

#### How are the instance's Lambda functions, Lex bots and attributes restored?
In place only, from their own file in `common/`, named as the backup names it (`--create` is refused: there's nothing to
copy; a file named otherwise, such as `lex-bots.json` given for `--type lex-v2-bots`, is refused before any call). The
files don't name the instance, so the restore reads `common/instance.json` beside the file and refuses one backed up
from another instance than `--instance`, or one without it: nothing in them is matched by ID, so another instance's
backup would replace this one's functions, bots and attributes. Each Lambda function or Lex bot the backup holds that
Connect doesn't list is associated; one Connect lists that the backup doesn't hold is kept, unless `--remove-extras`
(below). One already associated, or already gone, counts as done. With `--remove-extras`, missing ones are associated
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

#### How is the instance's integration config restored?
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
  duration). Only the settings the backup holds are compared and sent: one it leaves out, or an empty IP range list,
  stays as the instance has it. A backed-up IP range list is added to the instance's, so a range allowed or blocked
  since the backup is kept; with `--remove-extras` it replaces the instance's list. Two exceptions keep access from
  changing by surprise: an instance with no allowed ranges (every address allowed) is left so, unless
  `--remove-extras` is given, when the backed-up list is put in place; and a backed-up allowed range the instance now
  blocks isn't added back to its allowed list.
- **Attached files configurations** are updated, per attachment scope, where the allowed extensions or the size limit
  differ.
- **Storage configs** are restored per resource type the file holds; a resource type it doesn't hold is left alone. A
  backed-up config the instance has already (the same in all but its association ID) is left alone; one it hasn't
  replaces the instance's config of the same storage type (S3, Kinesis stream, Firehose), or is associated where there's
  none. Switching a resource type to another storage type (contact trace records from a Kinesis stream to Firehose,
  say) is left to the console: Connect may refuse the second config. A Kinesis video stream config that differs is
  skipped, logged: Connect lists its prefix with the instance's alias added and adds it again to a prefix it's given,
  so it can't be sent back unchanged. A config the backup doesn't hold is never disassociated, `--remove-extras` or not:
  that would stop recordings or records being kept. **The buckets and streams must exist first:** before any change,
  restore checks each bucket, Kinesis stream and Firehose stream a change names (`HeadBucket`, `DescribeStreamSummary`,
  `DescribeDeliveryStream`), and refuses the restore, naming every one that doesn't exist. A check that can't tell
  (access denied, a bucket in another Region) is logged and left to Connect. A KMS key a config names isn't checked: Connect refuses one that doesn't exist
  or that it may not use. `restore --all` restores storage configs only into the instance the backup came from.

#### How are prompts restored?
A prompt's file in `prompts/` is restored with its audio, the file beside it of the same name (`<name>.wav`, or the
extension Connect stored it with). In place, restore reads the prompt and downloads its audio first, and `UpdatePrompt`
sends only what differs: the name, the description and the audio, compared byte for byte. A prompt that matches the
backup isn't written at all. With `--create` a new prompt is made, with the backup's audio. Into another instance the
prompt restored over is the one of its name there.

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

#### How is the user hierarchy restored?
In two parts. `--type user-hierarchy-structures` restores `common/user-hierarchy-structures.json`, the level names, in
place: a level the backup doesn't hold is removed, which Connect refuses while the level has groups, and a backup with
no levels is refused rather than remove the hierarchy. `--create` doesn't apply to it. `--type user-hierarchy-groups`
restores one group file: in place, by the group's ID, it puts back the group's name (Connect can't move a group to
another parent); with `--create` it makes a new group of that name under the backup's parent group. Restore the
structure first, and a parent group before its children, or the whole backup with `restore --all`, which does (and
with `--create-missing` makes a group whose parent was deleted again, then the group under it). The parent is named by
ID in the instance the backup came from and by its path of names in another. A user's group is restored with the user.

#### Why can't I restore a user's hierarchy group to none?
The AWS API doesn't accept an empty or nil value for this currently

### What is the Raw Flow?
Contact flows are json objects stored within another json object.  This means they are escaped and can't be parsed or 
read easily.  The ecapsulating json object also has other attributes (name, description etc) that are needed for restoration.
A Raw flow takes this json object within the json object, unescapes it and pretty prints it so you can have a better visual
representation of your contact flow as a json object.

#### I've found a bug, what do I do?
Report it and I'll take a look.

#### Do you accept feature requests?
Yes.  Let me know what you would like to see and I'll consider adding it to the backlog.

#### Will you provide any other handy tools for AWS Connect.
Yes, now that we finally have an AWS API I'll add useful things over time.  You may also want to take a look at my tools
for provisioning AWS Lex chat bots via yaml/json called [Lexbelt](https://github.com/sethkor/lexbelt)

## Contributing and security

See [CONTRIBUTING.md](CONTRIBUTING.md). Report vulnerabilities privately, as [SECURITY.md](SECURITY.md) says, never
in a public issue.

## AI assistance

AI tools help with changes to this repository, its code and tests included. Every change is reviewed and tested before
it's merged.

## Sponsoring

If connect-backup is useful to you, you can [sponsor its development](https://github.com/sponsors/sethkor). It's a
thank-you: sponsorship buys no priority or support.
