# FAQ
[← README](../README.md)

## Can I take a backup json and restore it manually via the AWS Connect Console?
No.  The export/import function on the console supports a completely different format to the AWS API leveraged by `connect-backup`

## How about restoring a call flow export taken manually from the AWS Connect Console?
No.  Like the question above, the formats are very different.

## Can I restore to a different connect instance as the source?
Yes, matching objects by name: see [Restoring to another connect instance](restoring.md#restoring-to-another-connect-instance).

## Why not use CloudFormation's IaC generator instead?
The [IaC generator](https://docs.aws.amazon.com/AWSCloudFormation/latest/UserGuide/generate-IaC.html) scans the
resources an account has now and writes a CloudFormation template for them, which you can then import into a stack.
It's the right tool if you want an instance managed as a stack from here on. It isn't a backup:

- **It only sees what exists now.** A flow changed or deleted yesterday, or an instance that's gone, can't be scanned.
  A connect-backup backup is a copy you can restore from after the change. Each run rewrites the files of the objects
  that still exist in the same folder or prefix, and leaves the files of deleted or renamed objects in place (so a
  `restore --all` can bring them back, but for some of a [hierarchy group's](restoring.md#how-is-the-user-hierarchy-restored):
  deleting one of several groups of one name can give its file to another, and a renamed group's old file, or a deleted
  one's whose path another has, is passed over); the [Lambda](lambda.md) template's bucket has versioning on, so earlier
  runs are kept as object versions: copy the versions you want to an empty prefix and restore from there.
- **It doesn't cover everything.** Its [supported types](https://docs.aws.amazon.com/AWSCloudFormation/latest/UserGuide/generate-IaC-supported-resources.html)
  (read December 2026) leave out, among others, the user hierarchy structure, Contact Lens rules, flow module versions
  and aliases, workspaces and notifications. connect-backup backs up all of these but workspaces, and
  restores all but workspaces and notifications. A template models at most 500 resources, so a large instance's users, queues and flows
  need several templates. Write-only properties, such as a user's password, have to be filled in by hand.
- **Restoring means deploying a stack.** connect-backup writes the [types it restores](restoring.md#restoration) back into an
  instance as it is, one type or the whole backup, with a `--dry-run` first. Most go into the same instance or another,
  matching objects by name and rewriting the ARNs in flow content to the target's (see
  [Restoring to another connect instance](restoring.md#restoring-to-another-connect-instance)); a phone number
  goes back only into the instance that has claimed it, and the instance's Lambda functions, Lex bots and attributes
  only into the one they came from.

The two work together: a connect-backup backup to recover from, and the IaC generator if you later want the instance
in CloudFormation.

## Can I back-up and restore saved flows?
No.  Only published flows can be operated on.  This is a limitation of the AWS API.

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

It prints each flow's name and new name, then asks before renaming anything, as a bulk rename can't easily be undone.
`--dry-run` stops after printing them. `--yes` (`-y`) renames without asking (or printing them first): give it in a
script, which without it waits for an answer or, with nothing to read one from, exits non-zero and renames nothing. If the flows can't all be listed, none is renamed.
