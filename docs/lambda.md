# Running backups as a Lambda
[← README](../README.md)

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

### Settings
The template's parameters. `make sam-deploy` gives the first two from `CONNECT-INSTANCE-ID` and `BACKUP-BUCKET`; put any
others in `EXTRA-PARAMETERS` in `env-local.mk`, as `env.mk.example` shows, with both kinds of quotes round each value.
A setting you take out again keeps the value the stack has: to undo one, set it to its default (`'""'` for an empty one).

| Parameter | Default | What it does |
|---|---|---|
| `connectInstanceId` | empty | The instance to back up, and the only one whose objects the role can read (phone numbers and traffic distribution groups are the account's). Empty: every instance |
| `bucketName` | none | The bucket the stack makes for the backups |
| `scheduleExpression` | `rate(1 day)` | When to back up. Keep it longer than a backup takes: runs that overlap write the same objects |
| `oldVersionDays` | `0` | Whole days to keep an object's version once a later backup has replaced it. `0` keeps them all |
| `alarmTopicArn` | empty | An SNS topic to tell when a backup fails. Empty: no alarm |
| `lexBots` | `false` | `true` also backs up the definitions of the Lex V2 bots the instance uses ([what it keeps](backing-up.md)), and lets the role make and delete exports of the account's Lex V2 bots |
| `functionName` | `ConnectBackup` | The function's name. A second stack in one account and Region needs another |

- **Old versions.** The bucket is versioned, and each backup puts every JSON file (and Lex bot export) again, changed or not, so versions add up
  with each run. They're what you restore an earlier state from, so set `oldVersionDays` to how far back you may need to
  go. S3 then deletes older ones for good.
- **Alarm.** It's a CloudWatch alarm on the function's errors, which CloudWatch bills for. A backup fails when any item
  does, so it covers those too. It can't tell when no backup starts at all, so check now and then that new files arrive.

`make lambda` builds the function for the `provided.al2023` runtime on arm64 (Graviton): a Linux arm64 binary named
`bootstrap`, zipped into `connect-backup-lambda.zip`, which the template deploys.

You can either set environment variables for the lambda or trigger the lambda with an event json that contains the connect instance id and S3 bucket URL like this:
```
{
  "ConnectInstanceId": "your-AWS-connect-instance-id",
  "S3DestURL": "s3://your-backup-bucket/whatever-prefix-you want-like-the-instance-id",
  "FlowsRaw": true
}
```

`FlowsRaw`, which is  boolean and doesn't need quotes, follows the same logic as `--flows-raw` on the command line (see [Backing up](backing-up.md)) where the contact flow is also written 
to it's own file in S3 with pretty print json.  If it's omitted, the environment variable `FLOWS_RAW` is used, and if that
isn't set either it's false.

`Versions`, also a boolean, follows `--versions` on the command line: every published version of each flow and flow
module is saved, not only those an alias points at.  If it's omitted, the environment variable `VERSIONS` is used, and
if that isn't set either it's false.

`LexBots`, also a boolean, follows `--lex-bots` on the command line: the definitions of the Lex V2 bots the instance uses
are saved too.  If it's omitted, the environment variable `LEX_BOTS` is used, which the template sets from its `lexBots`
parameter, and if that isn't set either it's false.  The role needs the parameter's permissions, so set that rather than
`LexBots` alone.

`BucketOwnerFullControl`, also a boolean, follows `--bucket-owner-full-control` on the command line (see
[Writing to another account's bucket](backing-up.md#writing-to-another-accounts-bucket)).  If it's omitted, the environment variable
`BUCKET_OWNER_FULL_CONTROL` is used, and if that isn't set either it's false.

`ConnectInstanceId` is only required if you wish to backup a specific connect instance.  Omitting this will backup all 
instances (IAM policy permitting).

The sam template in `lambda/template.yaml` contains a single sample `AWS::Events::Rule` with an Input that constructs 
this JSON.  You can add additional `AWS::Events::Rule` to back up other connect instances (or the same one to different 
destinations).  The template's role can write only to the template's own bucket (`${s3Bucket.Arn}/*` in its S3
statement), and only in its own account: for a rule or `S3DestURL` that points at another bucket, add a statement for that
bucket's `arn:aws:s3:::<bucket>/*`, or the backup fails with AccessDenied.  With `connectInstanceId` set, the role can read
only that instance: to add rules for others, leave it empty and give each rule its own `ConnectInstanceId`.  If you are using the same backup bucket to backup multiple connect instances, try adding the connect
instance id as a prefix in the `S3DestURL` value of the json.

You can also specify the connect instance is and s3 destination URL as environment vars and leave the event blank.  This
provides some backward compatibility to early generations of this lambda that relied solely on environment vars.

If you want to undeploy you can run:
```
make sam-remove
```
The bucket stays, with the backups in it: once you don't want them, empty it (all object versions too) and delete it. Until
then a new stack can't use its name.

## Logs
The Lambda logs a JSON line for each thing it says, so CloudWatch Logs Insights can query them: `level` is `ERROR` for
each item that failed, `WARN` for a warning and `INFO` for the rest, and an item's line has its `type` and `outcome`
(`failed` or `skipped`; items written are only counted). The line whose `msg` is `Summary` has the backup's `written`,
`failed` and `skipped` totals and, under `types`, each resource type's. When the backup fails, the Lambda runtime adds
the error it returned as a line of its own, which isn't in this format.

To count failed items in an alarm or query, match `outcome` = `failed`, not `level` = `ERROR`: a failed backup also logs
one `ERROR` line holding all its failures, and a bad setting or destination is an `ERROR` too. A backup that failed before
its first item (the instance wasn't found, say) has a `Summary` of zeros, and one that couldn't list what other items
refer to (the flows of phone numbers) fails with no `failed` item, so to catch every failed run, alarm on the
function's `Errors` metric.
