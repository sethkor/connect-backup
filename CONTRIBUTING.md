# Contributing

Thanks for your interest in connect-backup.

## Issues and questions

- **Bugs** and **feature requests**: through the
  [issue forms](https://github.com/sethkor/connect-backup/issues/new/choose) (blank issues are off). Redact AWS
  account IDs, Connect instance IDs and ARNs, bucket and profile names, and any data from a backup before you paste.
- **Vulnerabilities**: privately, never in an issue: [SECURITY.md](SECURITY.md).

## Pull requests

- **One change per pull request**, with its tests and docs in the same pull request.
- **New features come with tests.** Tests must run without AWS credentials or network access (the integration tests
  below aside, behind their build tag): stub the AWS API rather than calling it. `fakes_test.go` has in-memory fakes
  of the Connect and S3 clients (each resource's fake Connect methods are in its `fakes_<resource>_test.go`), and
  `fakes_lex_test.go` has one of the Lex client. Give them in place of the real clients: to `ConnectBackup`'s `Svc`
  (Connect) and `Lex`, to `S3Writer.S3Client`, and to `ConnectRestore`'s `ConnectSvc`, `S3Svc` and `LexSvc`. The command (`cmd/`)
  and the Lambda (`lambda/`) take their clients the same way (`run`'s `deps`, the Lambda's `handler`), with small fakes
  of their own in their test files, since Go tests can't import another package's.
  `roundtrip_test.go` backs the whole fake instance up and restores every file of each type `restore` handles: a
  new restore type adds its expected calls there.
- **A new resource type gets its own files.** Its backup and restore code go in `<resource>.go`, its tests in
  `<resource>_test.go` and its fake Connect methods in `fakes_<resource>_test.go`. Beyond that, a type adds a line
  each to `constants.go`, `backupItems` (`backup.go`), and `RestoreTypes` and `Restore`'s switch (`restore.go`), its
  Connect calls to `ConnectAPI` (`aws-config.go`), its object types to `buildPrefix`/`buildPrefixList`'s switch
  (`writers.go`; a type missing there fails with "unexpected type passed to writer"), its folder, if it writes one
  file per item, to `FileWriter.init`'s `dirs` (`writers.go`; nothing else creates it), its expected calls to
  `roundtrip_test.go`, and the IAM actions it calls to the policies in `lambda/template.yaml` and
  `docs/iam-policy.md`. What it backs up and how it restores go in `docs/backing-up.md` and `docs/restoring.md`, and
  anything a user must change in `docs/upgrading.md`; the README stays short.
- **The agent skill stays true:** a change that makes a line of
  [skills/connect-backup/SKILL.md](skills/connect-backup/SKILL.md) wrong fixes it in the same pull request.
  `cmd/skill_test.go` checks only that its command lines parse, that the options and restore types it names exist, and
  that its header and the marketplace file are well formed: whether a sentence is true is for review. Keep it to one
  page: `--help` and `docs/` have the rest.
- **A backup says what it's doing through its reporter** (`reporter.go`), never `log` or `fmt`. A new type calls
  `cb.start` first, then for each item one of `cb.wrote` (its write's result), `cb.describeFailed`, `cb.skipf` or
  `cb.item`, or `cb.done` for a type with one file: they count it for the summary too. For the backup's manifest, a type
  with a file per item also calls `cb.saw` as each item starts, and `cb.listed` with its list's error, nil or not, at the
  end: without that, `restore --all` refuses the type's files. `cb.warnf`
  is for what `--quiet` must still show. A restore's progress goes to `cr.progressf`, its warnings to `log` or the
  mapper's `warn`. All of it may end up in logs, so name users, phone numbers and email addresses by ID, and never print
  a prompt's URL.
- **The backup format is pinned** by the golden files in `testdata/golden`. A change that means to alter it rewrites
  them with `go test -run TestBackupGolden -update` and shows the diff in the pull request.
- **No real data:** no account IDs, instance IDs, ARNs, bucket or profile names, or backed-up user data in code,
  tests, fixtures or descriptions. Use placeholders such as `00000000-0000-0000-0000-000000000000`.

### The checks

Run these before you push; CI runs the same on every pull request:

```
go build ./...
go vet ./...
go test -race ./...
golangci-lint run
```

CI (`.github/workflows/ci.yml`) also runs the tests on macOS and Windows and
[govulncheck](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck) for known vulnerabilities in the code paths
connect-backup calls, and [zizmor](https://github.com/zizmorcore/zizmor) checks the workflows. CodeQL analyses the
Go code; its findings go to the Security tab. Test coverage (the total, each package's and the 15 least-covered
functions) is in the summary of the `test (ubuntu-latest)` job; locally, `go test -coverprofile=coverage.out ./... && go tool cover -func=coverage.out | tail -1` gives the total.

A pull request that changes only documentation (Markdown files outside `skills/`, `LICENSE`, the issue forms) skips
the Go steps: the CI jobs still run and pass, so the required checks report, but they build and test nothing (CodeQL
still runs, so Scorecard's SAST check counts every pull request). Mixing docs with any other file runs everything, and
so does a change under `skills/`, whose page `cmd/skill_test.go` checks.

The `lint` job also checks that each link within the docs leads to a file and heading that exist: on every pull request,
a documentation-only one included, on a push to `master`, weekly, and in a release's checks, so a broken link stops a
release too. After moving or renaming a heading, run `python3 .github/scripts/check-doc-links.py`.

### Integration tests against Connect

The fakes can't show what Connect itself does (request shapes, pagination, permissions, what each Describe really
returns), so `awsintegration_test.go` runs against two real Connect instances in a test account, behind the
`awsintegration` build tag: `go test ./...` never builds it. CI runs it in
[integration-aws.yml](.github/workflows/integration-aws.yml) on a push to `master` or an `itest/` branch (below) and
by hand, never on a pull request: it assumes a role, through GitHub's OIDC token for the `aws-integration`
environment, that may use only Connect in ap-southeast-2 in that account, the test bucket, the test function's
permission for Connect (add or remove it, for `connect.amazonaws.com` only), and, once it's given them, the Lex V2 actions
below, and can't create or delete instances,
claim numbers or start contacts. The environment's `CONNECT_BACKUP_INTEGRATION_ROLE_ARN` secret names the role (a
secret because it holds the account ID, which only secrets are masked for in the public logs). It has two jobs, side by
side: `connect`, every test but one, and `lex`, the Lex V2 bots' own (below). One run of each at a time, the rest waiting
their turn: every run changes the same instances, or Lex's test bots.

**On a pull request, run it once, last.** A push to the pull request's own branch doesn't start it. Once the review has
passed, its findings are fixed and the branch is up to date with `master`, push that commit to `itest/<branch>`:

```sh
git push origin HEAD:refs/heads/itest/my-branch
```

The run's result shows on the pull request, whose head is the same commit. It isn't a required check, so look for it
before merging. A later commit that changes more than `*.md` files needs a new run: push it to the same `itest/`
branch (with `--force` if the pull request's branch was rebased). To run the same commit again, re-run the job from
the Actions page, since pushing it again starts nothing. Delete the `itest/` branch once the pull request has merged.
A pull request that uses a Connect API these tests haven't called before can have one early run too, before its
review: what Connect really does is what a review can't see. Only someone with write access can push one: for a fork's
pull request, a maintainer reads the code first, since the run gives it the test role.

- **The instances** stay up between runs: `sethkor-connect-test-source` and `sethkor-connect-test-target`, with SAML
  identity and no identity provider (no user can sign in), calls off and no phone numbers (the source may have a claimed
  test number for a while: `CB_AWS_TEST_PHONE_NUMBER`, below). The bucket is `sethkor-connect-test-ACCOUNT_ID`; its
  objects expire after 7 days. They're made outside this repo.
- **The seeder** (`awsseed_test.go`) fills the source instance on every run (and the target, for the whole-backup
  restore), with every object named `cbit …`: hours of operation with an override and child hours (and no extra override
  a failed run left), two queues (one with `/`, `..` and non-ASCII letters in its name), a routing profile with both, a
  queue and a user quick connect and a queue one with a transfer flow of its own (all on the odd-named queue; a phone
  number one would put a number in the repo), a
  three-level user hierarchy with a group at each level, an agent, three flows (one that sets and transfers to a queue,
  one that refers to nothing, and that transfer flow), a flow module, a security profile with two permissions, a custom agent status (Connect
  can't delete one, only disable it, so it's made once and kept) and proficiency routing: a predefined attribute
  (`cbit-language`), the agent's proficiency in it, and the routing profile's agent availability timer and a manual
  assignment queue (the plain queue, for chat), an active task template naming the plain flow, with a text field, an
  inactive one, and three views: one published (with a version), one only saved, and one published and then edited
  and saved (the role may be denied the task templates or the views: those steps are then left out and their checks
  skipped, saying so), a flow published, made a version and published again with other content, and a version of the
  flow module, each with the alias `cbit-live` at that version (left out the same way for a role denied
  `connect:CreateContactFlowVersion`, `connect:CreateContactFlowAlias` or their `ContactFlowModule` equivalents, or
  the lists of either), and, where the role and the account allow (Contact Lens may be off), a rule (`cbit-rule`:
  real-time call analysis, the API reference's example conditions naming the plain queue, assigning its contact
  category) and an active evaluation form (a section with a yes-or-no question); one the role is denied, or one Connect
  refuses (Contact Lens off, say), is logged and its checks skipped, unless `CB_AWS_TEST_RULES=1` (below) says the
  account has them, which makes a refusal a failure. In the source alone (the target's is made later, below) it makes a
  custom vocabulary (`cbit-vocabulary`), optional in the same way, and its language's default: Connect takes minutes to
  make one, so it's made once and kept, and the run that makes it skips its checks rather than wait. The seeder finds
  what's already there by name and puts back anything the tests change. It also associates the test function
  `sethkor-connect-test-function`, made outside this repo in the instance's account and Region (its ARN comes from the
  instance's, so no account ID is in the repo),
  and leaves an association already listed alone. Connect adds the function's resource policy for
  `connect.amazonaws.com` with the caller's `lambda:AddPermission`. The role may add or remove that policy only for that
  principal, but Lambda has no condition key for the grant's source, so the role could let any account's Connect invoke
  the function; the function only logs a contact ID, and the test account owner accepts that. The test Lex V2 bot is
  made and associated with the source instance outside this repo: the role can't associate
  bots, so here the bots are only restored over themselves, with no change to make. The source also gets a prompt
  (`cbit prompt`) with half a second of tone the seeder generates, uploads to `RUN/seed/prompt.wav` and gives Connect by
  its S3 URI, only when the prompt is missing or differs (where the role is denied the upload or the prompt its
  checks are skipped, with the error's code alone, as its message can hold the account ID); a prompt copy a stopped run left is
  deleted. Not seeded: instance attributes, but for
  `AUTO_RESOLVE_BEST_VOICES`, which the seeder sets back to off, as the instances are made. Phone numbers are never
  claimed or released by the tests (claiming one costs money, and the test role isn't allowed to): a test number is
  claimed to the source instance outside this repo, for a while, when work needs one.
- **The tests** back the source up into `RUN/source/` in the bucket and check a file for each seeded object, for the
  instance's own Available and Offline agent statuses, with their type, for the predefined attribute's values, the
  agent's proficiency and the routing profile's timer and manual assignment queue, for the task templates' status,
  flow and field and each view's status, content, published content and versions (the role may be denied backing them
  up: their checks are then skipped), for the seeded flow's and module's alias and the version it points at (skipped,
  saying so, where the role is denied seeding or listing them), for the rule's event source, conditions and action and the evaluation form's
  active version with its question (each skipped, saying so, where it couldn't be seeded or the role is denied its list
  or describe call), for the vocabulary's language and content and its language's default (skipped the same way), for
  the seeded prompt's description and its audio, byte for byte, a file for each email address the source has, as
  Connect lists it, and the plain queue's addresses (skipped, saying so, where the role is denied the calls or the
  instance has no address), a file for each active traffic distribution group the source has, with its distribution and
  users (skipped, saying so, where the role is denied the calls or the instance has none), the same for each data table (with
  its columns, keys and values), custom metric, notification, workspace (with its pages, assignments and images), test case
  and extraction definition, that `common/lambdas.json`
  names the test function, that
  `common/lex-v2-bots.json` holds the bots Connect lists, at least one (by ARN: these
  backups have no Lex client, so they leave the names out), that
  `common/approved-origins.json` holds the origins Connect lists and that each other integration config file in
  `common/` (storage configs, security keys, integration associations, authentication profiles, attached files
  configurations) reads back (the role may be denied `connect:ListInstanceStorageConfigs`, `connect:ListSecurityKeys`
  and `connect:ListIntegrationAssociations`, so the public logs can't show what they name: the backup then goes on
  without those files and the test skips their checks, saying so; the test account has no authentication profiles
  feature, so that file isn't required); restore a routing profile (a queue, its agent availability timer and its
  manual assignment queue), the odd-named queue (its settings and a quick connect), the queue quick connect (its
  description and queue), the flow module, a user (its name, its proficiency's level, its settings for each channel
  and its hierarchy group; a copy is also made with `--create` and deleted), the predefined attribute (a value added),
  the seeded rule (published again after it's saved as a draft) and evaluation form (its description, put
  back as a newer active version; a scored draft with a weight of 0 is also made with `--create`, restored in place,
  activated and deleted, once with weights on its questions and once on its sections), each where it was seeded, the custom agent status (its description and state;
  Available and Offline are left alone), the seeded security profile (its description and permissions), the active
  task template (its description and status), the edited view (its published content changed: the restore publishes
  the backup's and saves the edits over it) and the seeded hours of operation (their description, an override
  changed and one added, the child hours unlinked), the test function (unlinked) and `AUTO_RESOLVE_BEST_VOICES`
  (flipped: the role is denied the attributes that take or place calls, which the test leaves alone) in place after
  changing them, and the Lex bots and each integration config file the backup holds over themselves; add a `cbit`
  approved origin and check a restore of `approved-origins` keeps it and one with `--remove-extras` removes it (the
  test skips, saying so, if the role may not associate origins); rename the third hierarchy level and its group, then restore the
  structure and the group in place; tag the plain queue, back it up, change its tag and add another, then restore it in
  place and check the tag is back and the added one kept (this needs `connect:TagResource` and `connect:UntagResource`
  in the role: without them the test skips, saying so); restore the plain flow into the target under its own name, back
  the target up into `RUN/target/` and compare the two flows' logic; restore one of the source's prompts over itself as
  a dry run (nothing to write) and as a copy (`--create`, its audio given to Connect by the S3 backup's URI, which
  Connect reads with the test role's own S3 access: the test bucket's policy grants Connect nothing), check the copy's
  audio is the backup's and delete it; put an item twice under `RUN/keep/` as an incomplete one is, and check S3 keeps
  the first; and restore the whole backup into the target
  (https://github.com/sethkor/connect-backup/issues/128). For that the seeder converges the target too, with the same
  names and its own IDs; the test points the target queue's hours, the routing profile's default outbound queue and the
  user's hierarchy group elsewhere, changes the agent status's description, takes a permission off the target's security
  profile, deletes the target's seeded prompt, `cbit prompt` (the restore makes it again from the backup's audio), and
  its transfer flow and the quick connect naming it (which Connect refuses while the flow is only saved, so the restore
  makes it once the flow is published: https://github.com/sethkor/connect-backup/issues/175), and its queue flow, module and versioned flow (the restore makes both of the last two's
  versions and aliases again, the flow's version from content that isn't its current one; `--republish-versions` is
  given for a second try) and its active task template (which the restore makes naming its
  flow while that's only saved, then restores whole once it's published; a role denied the delete leaves it, saying
  so), runs `restore --all --create-missing --into-another-instance` (which tags what it
  restores in the target, so it needs `connect:TagResource`: the tags test leaves its tag on the source queue; a role
  denied writing rules can't restore any, so unless `CB_AWS_TEST_RULES=1` the restore is given a copy of the backup
  without `rules/`, in `RUN/source-partial/`, saying so, and rules aren't restored or checked; vocabularies are left out
  the same way until the target's own is `ACTIVE`: the first run to back one up starts making it there with the
  restore's own create, without waiting, and later runs restore over it and set its language's default), backs
  the target up into `RUN/target-all/` and checks every reference names the target's object of the same name as the
  source's, and nothing restored names the source instance. The next run's seeder puts back anything a stopped run left
  changed or deleted, but for an email address, which its own check deletes. It also checks Connect takes an `AssociateRoutingProfileQueues` request naming a queue the profile
  has and one it hasn't, associating the missing one (https://github.com/sethkor/connect-backup/issues/137).

To run them yourself, with credentials for a role like CI's, in ap-southeast-2:

```
CB_AWS_TEST=1 CB_AWS_BUCKET=sethkor-connect-test-ACCOUNT_ID go test -tags awsintegration -count=1 -v -run '^TestAWS' .
```

`CB_AWS_RUN` names the run's prefix in the bucket (default `local-` and the time). `CB_AWS_TEST_PHONE_NUMBER=1`
says the source instance has a claimed test number: the tests then fail if it has none, check each number's file
in `phone-numbers/` holds the number and the flow it's routed to, and restore one number in place after changing its
description and routing it to another seeded flow. Unset, the phone number checks are skipped, except
that an instance with no numbers must back up with an empty `phone-numbers/`. CI sets it from the `aws-integration`
environment's `CB_AWS_TEST_PHONE_NUMBER` variable (Settings → Environments), empty until a test number is claimed.
`CB_AWS_TEST_RULES=1` says the test account has rules, evaluation forms and vocabularies (Contact Lens on): the seeder
then fails when Connect refuses to make the rule or the form (for the vocabulary, its own checks fail), where unset it
skips their checks, saying so (access denied is
skipped either way, but the whole-backup restore then keeps the backup's rules and fails on one the role can't
write); CI sets it from the `aws-integration` environment's `CB_AWS_TEST_RULES` variable, empty until
the account's support is confirmed. For the rule and evaluation form checks to run, the role needs
`connect:ListRules`, `connect:DescribeRule`, `connect:CreateRule`, `connect:UpdateRule`, `connect:ListEvaluationForms`,
`connect:DescribeEvaluationForm`, `connect:CreateEvaluationForm`, `connect:UpdateEvaluationForm` and
`connect:ActivateEvaluationForm`. It needs every one of them: the checks are skipped, saying so, where the seeder can't
make the rule or form or the backup couldn't read it, but once it can, a role without `connect:UpdateRule` or
`connect:UpdateEvaluationForm` fails the check that restores one in place.
Every run adds versions to the
seeded form and Connect allows a form 50, so the seeder deletes it and makes it again from version 40, which also needs
`connect:DeleteEvaluationForm`: without it, from version 40 the evaluation form checks are skipped, saying so. The
scored drafts the tests make are deleted with it too: without it their checks fail, and the next run, which can't delete
the ones left, skips every evaluation form check.
For the vocabulary checks it needs `connect:ListDefaultVocabularies` and `connect:AssociateDefaultVocabulary` on the
instances, and `connect:SearchVocabularies`, `connect:DescribeVocabulary` and `connect:CreateVocabulary` on
`instance/*/vocabulary/*`; without them those checks are skipped, saying so. They cover the restore too: the seeded
vocabulary has no tags, so it needs no `connect:TagResource`.
Email addresses aren't seeded: making one needs an email domain set up in the instance. For their checks to run, make
at least one in the source instance outside this repo, and give the role
`connect:SearchEmailAddresses` on the instances, `connect:DescribeEmailAddress` and
`connect:UpdateEmailAddressMetadata` on `instance/*/email-address/*`, and
`connect:ListQueueEmailAddresses` on `instance/*/queue/*` (with `connect:AssociateQueueEmailAddresses` and
`connect:UpdateQueueOutboundEmailConfig` if a seeded queue is given an address).
The restore check makes another address on the same domain, restores that one and deletes it, which needs
`connect:CreateEmailAddress` and `connect:DeleteEmailAddress` too. The address you made is only read. The next run's
check deletes one a stopped run left. Give no address a flow for its inbound mail: a flow can send email.
Making one also needs what Connect calls with the role's permissions, listed in the `email-addresses` row of the
[restore IAM table](docs/iam-policy.md#for-a-restore-and-rename-flows): without them the check is skipped, saying so.
The check that Connect makes no address on a domain that isn't set up needs the same (and, in
case it does make one, `connect:SearchEmailAddresses` and `connect:DeleteEmailAddress`).
Traffic distribution groups aren't seeded: they need an instance with a replica (Connect Global Resiliency), which the
test instances aren't, so restoring one is tested only with the fakes. The role needs `connect:ListTrafficDistributionGroups` on `traffic-distribution-group/*` even to
check there are none; without it that check is skipped, saying so.
A workspace is made by its own test (`awsintegration_workspaces_test.go`), not the seeder: named `cbit workspace RUN`, of
the seeded view, user and routing profile, it's backed up, changed, restored in place and as a copy, and both are
deleted, as are any a stopped run left. That needs the `restore --type workspaces` actions with `--create`,
`connect:DisassociateWorkspace` and `connect:DeleteWorkspace`: without them the check is skipped, saying so.
Custom metrics, test cases and extraction definitions aren't seeded, but the restore checks make one of each in the source
instance, change it, restore it and delete it. No test case is run. The metric and the test case are backed up once
made, and restored in place from that. Each needs its restore actions, `--create` ones included, and
`connect:DeleteMetric`, `connect:DeleteTestCase` or `connect:DeleteExtractionDefinition`: a role denied one skips that
check, saying so. The next run's check deletes one a stopped run left.
Data tables and notifications aren't seeded either. Any you make of these six types in the source instance outside this
repo have their backup checked (the role needs only `connect:Describe*`, `connect:List*` and `connect:Search*` for that);
with none, only that the backup has none.
A data table's restore is checked on a table the test makes in the source instance and deletes, which needs the
`data-tables` actions of the [restore IAM table](docs/iam-policy.md#for-a-restore-and-rename-flows), `--create` and
`--data-table-values` included, and `connect:ListDataTables`, `connect:ListDataTablePrimaryValues` and
`connect:DeleteDataTable`; without them it's skipped, saying so. The next run deletes one a stopped run left.
A notification is made by its own test (`awsintegration_notifications_test.go`): it's restored from a file, backed up,
changed, restored in place, deleted and made again. Connect shows one to its recipients as soon as it's made, so its only
recipient is the seeded user, whom no one signs in as, never the instance, which is everyone. That needs the
`notifications` actions of the restore IAM table and `connect:DeleteNotification`; without them it's skipped, saying so.
The next run deletes one a stopped run left.

**Lex V2 bots.** `TestAWSLexBots` (`awsintegration_lex_test.go`) calls Lex itself. It backs up the definition of the source
instance's bot (one alias, on a version in `en_AU` with an intent `Hello`, made outside this repo) and restores it as a new
bot, `cbit-lex-RUN`; gives that a second version, in another language, and an alias on it; backs it up, deletes it and
restores it under its own name; then checks each alias is on a version with its own language alone, and that what named the
deleted bot's aliases is pointed at the restored ones. It deletes the bots it makes, and any a stopped run left. Given the
deny below, the instance's own bot is only read and exported. No alias is really associated with the instance: that needs
Lex's resource policy actions, and a role with those could let any account use a bot, so `lexInstance` stands in for
Connect's list.

It needs, in the test account's Region:

- on `bot/*` and `bot-alias/*`, the `lex:` actions of `backup --lex-bots` and `restore --type lex-v2-bot-definitions`
  ([IAM policy](docs/iam-policy.md));
- on `*`, `lex:ListBots`, `lex:CreateUploadUrl` and `lex:ListExports`;
- `iam:PassRole` on the source bot's role, to `lexv2.amazonaws.com`.

Deny it every write but the exports on the source instance's own bot. Do that before you allow any write: the test
tries an import over that bot, of its own export, and fails if Lex takes it. The bot's draft is then that export's
version, not built, until you put it back; the version its alias uses doesn't change. Without `lex:DescribeBot` the
test is skipped, saying so; with it, any other action missing fails the test.

**The role's Connect actions.** The role is made outside this repo, so a new object in the seeder or a new restore
check may need an action added to it. It needs:

- the backup's actions, and those of each `restore` type the tests restore, with and without `--create`, and of
  `restore --all`: both are listed in the [IAM policy](docs/iam-policy.md);
- for seeding agents' proficiency routing, `connect:CreatePredefinedAttribute`, `connect:UpdatePredefinedAttribute`,
  `connect:AssociateUserProficiencies`, `connect:UpdateUserProficiencies`,
  `connect:UpdateRoutingProfileAgentAvailabilityTimer` and `connect:AssociateRoutingProfileQueues` (with
  `ManualAssignmentQueueConfigs`), and to read them back `connect:ListPredefinedAttributes`,
  `connect:DescribePredefinedAttribute`, `connect:ListUserProficiencies` and
  `connect:ListRoutingProfileManualAssignmentQueues`;
- what only the seeder and the tests call, not a backup or a restore: `connect:CreateViewVersion`,
  `connect:DeleteContactFlow`, `connect:DeleteContactFlowModule`, `connect:DeleteDataTable`, `connect:DeleteEmailAddress`,
  `connect:DeleteExtractionDefinition`, `connect:DeleteMetric`, `connect:DeleteNotification`,
  `connect:DeletePrompt`, `connect:DeleteQuickConnect`,
  `connect:DeleteTaskTemplate`, `connect:DeleteTestCase`, `connect:DeleteUser`, `connect:DeleteWorkspace`,
  `connect:DescribeInstanceAttribute`, `connect:DisassociateLambdaFunction`,
  `connect:DisassociateRoutingProfileQueues` and `connect:UntagResource`. The tests delete one user only, the copy they
  make, `cbit-agent-copy`, but `connect:DeleteUser` lets the role delete any user of the instances it may reach: give it
  the test instances alone.

Where the role is denied an optional one, the check is skipped, saying so, as above.

The role needs `connect:ListPhoneNumbersV2` on every run (on the instance and on `phone-number/*`), and with a test
number claimed also `connect:DescribePhoneNumber`, `connect:ListFlowAssociations`,
`connect:UpdatePhoneNumberMetadata` and `connect:AssociatePhoneNumberContactFlow`, and `connect:TagResource` on
`phone-number/*` if the number is tagged.

## Releases

Versions follow [semver](https://semver.org/): in 0.x a minor version may break something and a patch version never
does; from 1.0 only a major version does. The version number is the breaking-change signal, so nobody writes a separate
notice in the release notes, which only link to the upgrade notes. What a user has to do about a breaking change goes in
`docs/upgrading.md`.

Releases come only from `master`, and only the repository owner makes one: **Actions → Release → Run workflow** on
`master` with a version such as `v0.3.0`. A tag push on its own releases nothing, and the workflow refuses anyone
else, any other branch, or a version that isn't above the last `vX.Y.Z` tag (the 2020 tag `v.0.0.18` doesn't count).
It also refuses a commit whose zizmor, CodeQL and
Integration (AWS) runs on `master` haven't all finished successfully, or while CodeQL has an open alert there (for Integration (AWS), the newest finished
run of that commit or of a `master` commit it differs from only in `*.md` files, since docs can't change its result); one
still running fails it too, so release once it passes. An Integration (AWS) run still going for a docs-only commit doesn't
hold up a release if that code's last finished run passed. One that failed does, whatever passed before it: re-run it.
`.github/scripts/release-gate.sh sethkor/connect-backup <full SHA>` runs the
same check by hand (it only reads). It runs the CI checks again on that commit, then the workflow tags it and
GoReleaser builds the binaries, archives and `checksums.txt`, and writes the release notes from the merged pull
requests' titles (grouped by `.github/release.yml`). The linux amd64 binary is run with `--version`, which must name
the version and the commit, and `--help`, while the release is still a draft. A signed build provenance attestation is
attached as `connect-backup.sigstore.json` (README.md, "Verifying a download", says how to check it), the release is
published, and only then does a job of its own update the Homebrew cask (`Casks/connect-backup.rb` in
sethkor/homebrew-tap). While the tap still has the old `Formula/connect-backup.rb`, that step then adds `"connect-backup": "connect-backup"` to the
tap's `tap_migrations.json` (which moves formula installs to the cask on their next `brew update`, where the user
trusts the cask) and deletes the formula, once. Then the Scoop manifest goes to the same repository as
`bucket/connect-backup.json`.

Another job, which doesn't wait for that one, publishes to winget. It pushes the manifest GoReleaser wrote (three files) as one commit, on
the fork's own `master`, to a branch `connect-backup-<version>` of the fork of microsoft/winget-pkgs that the account
named in the `release` environment's variable `WINGET_FORK_OWNER` owns, and opens a pull request to
microsoft/winget-pkgs ("New package" the first time, then "New version"). `winget install sethkor.connect-backup` gets
the version once Microsoft merges it, hours to days later. Until Microsoft has accepted the package, a release opens no
second "New package" pull request beside another version's still-open one (a notice says so); the first release after
that brings winget up to date. Microsoft's CLA bot asks the account, once, to agree to its Contributor License
Agreement, and the pull request waits until it has. Until the variable and the secret `WINGET_GITHUB_TOKEN` are both
set, the job does nothing but say so in a notice. The fork doesn't need syncing for a release:
its `master` can be behind microsoft's, but must have no commits of its own, or the job stops. It doesn't build on
microsoft's `master`, because GitHub won't let a token without the `workflow` scope make a branch that brings in
workflow files the fork lacks.

A run that fails after tagging leaves the tag. If it has no release yet, not even a draft, and no higher version has
been tagged since, the owner's "Re-run failed jobs" goes on from there. If it has a draft, delete it and release again
with the next version. If only the tap job failed (the release is out), re-run that job alone ("Re-run failed jobs",
within GitHub's 30 days, while this is still the latest release). If it can't be made to work, copy the cask from its log
into `Casks/connect-backup.rb` in sethkor/homebrew-tap, and the Scoop manifest into
`bucket/connect-backup.json` there; if it failed because the manifest lacks the amd64, 386 or arm64 build, add that
build to it first. If GoReleaser wrote no manifest (the step says so), there's none in the log. Then the tap keeps the
previous version's manifest, if it has one, and the next release replaces it (or write it by hand, with this version,
its URLs and the hashes from `checksums.txt`). The winget job runs only once the release job has succeeded, every step
of it. If it failed, re-run that job alone ("Re-run failed jobs", within GitHub's 30 days): it still has this
release's manifests, and moves on from whatever it had done. If it can't be made to work, or the release job failed
before it, leave it: the next release's pull request brings winget up to date.

So give a pull request a title that reads well as a line of release notes. Fix a mistake with a new version, not by
editing the release: with immutable releases on, a published release can't be changed. The Homebrew token (it
writes the Scoop manifest too) is a secret of the `release` environment, which only `master` can deploy to. Only the
`tap` job gets it, on its own machine, so nothing the build ran can reach it. The Lambda
isn't part of a release: it's built and deployed with the Makefile's SAM targets (`docs/lambda.md`).

The version tag is pushed with `RELEASE_TAG_KEY`, a secret of the same environment: the private half of a deploy key
with write access to this repository alone. Without it the release stops before tagging. Two rulesets cover every tag:
`release tags` lets only administrators move or delete one, and `release tags: creation` lets only administrators and
deploy keys make one. They're apart because a bypass covers its whole ruleset: in one, the key could move and delete
tags too. It's a deploy key because GitHub Actions' own token can't be let past a ruleset in a personal account's
repository. Only the `tag` job gets it. Someone who had it could push branches (one can run its code in
`integration-aws.yml` with the AWS test role) and make tags here, but not merge to `master`. If it may have
leaked:

1. Delete the deploy key.
2. Look for branches, tags and releases that nobody meant to make, and remove them. Deleting a tag needs an
   administrator. For a bad version tag, also release a higher version whose go.mod has a `retract` for the bad one,
   since the Go module proxy can keep serving it.
3. Check the runs of `integration-aws.yml` for branches nobody knows.
4. Then make a new pair and replace the secret.

Never add another deploy key with write access: the creation ruleset lets them all make tags.

The winget token, `WINGET_GITHUB_TOKEN`, is a secret of the same environment: a classic token with only `public_repo`
and no expiry, of the maintainer's machine account, which owns the fork. It has to be classic: a fine-grained token
can't open a pull request on a repository its owner isn't a member of. That account has Write here and on other public
repositories, so a leaked token, until someone revokes it, could:

- push branches to any of them; one pushed here (an `itest/` one, or one built on an older commit) can run its
  code in `integration-aws.yml` with the AWS test role, which reaches the test instances, the test bucket and, once it's
  given Lex, the test account's Lex V2 bots;
- publish a release outside this workflow, on a tag that already exists. Such a release has no attestation from this
  workflow on `master`, so README.md's "Verifying a download" fails it.

It couldn't make a tag here (`release tags: creation`, above), or merge to `master`, whose ruleset wants the
maintainer's approval as code owner. Only the winget job gets the token: it runs on its own machine, uses no action
and checks nothing out, so nothing the release job ran can reach it.

If it may have leaked:

1. Delete it in that account's settings.
2. Look in every public repository where the account has Write for branches, tags and releases that nobody meant to
   make, and remove them.
3. Check the runs of `integration-aws.yml`, here and in [s3kor](https://github.com/sethkor/s3kor), for branches nobody
   knows, which had the AWS test role.
4. Then make a new token and replace the secret in every repository that holds it (s3kor's release uses the same
   account).

## Licence of contributions

connect-backup is under the [MIT License](LICENSE). By contributing, you agree your contribution is licensed under it.
