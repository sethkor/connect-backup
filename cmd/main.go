package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"

	"github.com/alecthomas/kingpin/v2"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/sethkor/connect-backup"
)

var (
	app       = kingpin.New("connect-backup", "A tool to backup and restore your AWS Connect instance")
	pProfile  = app.Flag("profile", "AWS credentials/config file profile to use").String()
	pRegion   = app.Flag("region", "AWS region").String()
	pInstance = app.Flag("instance", "The AWS Connect instance id to backup").String()

	pBackupCommand = app.Command("backup", "Backup your instance")
	pFile          = pBackupCommand.Flag("file", "Write output to file with the provided path").ExistingDir()
	pS3            = pBackupCommand.Flag("s3", "Write file to S3 destination with path as a url").URL()
	pBucketOwner   = pBackupCommand.Flag("bucket-owner-full-control", "With --s3, put objects with the bucket-owner-full-control ACL, for another account's bucket that uses ACLs").Default("false").Bool()
	pRawFlow       = pBackupCommand.Flag("flows-raw", "writes the raw flow as an unescaped json object without the encapsulating connect ContactFlow object data").Default("false").Bool()
	pFlowName      = pBackupCommand.Flag("flow-name", "name of a specific flow to backup/export").String()

	pRestoreCommand = app.Command("restore", "Restore a connect component")
	// The values and the help come from the types Restore handles, so they can't drift from it
	pType = pRestoreCommand.Flag("type", "Type to restore: one of "+strings.Join(connect_backup.RestoreTypeNames(), ", ")).Required().Enum(
		connect_backup.RestoreTypeNames()...)
	pCreate = pRestoreCommand.Flag("create", "Restore contact flow as a new created flow with new name instead of overwriting").String()
	pSource = pRestoreCommand.Arg("json", "Location of restoration json (s3 URL or file)").Required().String()
	//pDestInstanceArn = pRestoreCommand.Flag("dest-arn", "Arn of the connect instance to restore to if different to the source").String()

	pRenameFlowsCommand = app.Command("rename-flows", "Rename all demo call flows with a prefix.  Defaults to just the AWS Demo flows")
	pPrefix             = pRenameFlowsCommand.Flag("prefix", "Prefix to use").Default("~").String()
	pAllFlows           = pRenameFlowsCommand.Flag("all-flows", "Rename all flows").Default("false").Bool()
)

var (
	version = "dev-local-version"
	commit  = "none"
	date    = "unknown"
)

func main() {

	app.Version(version + " " + date + " " + commit)
	app.HelpFlag.Short('h')
	app.VersionFlag.Short('v')

	command := kingpin.MustParse(app.Parse(os.Args[1:]))
	if command == pBackupCommand.FullCommand() {
		if err := checkBackupFlags(*pFile, *pS3, *pBucketOwner); err != nil {
			app.Fatalf("%s", err)
		}
	}
	ctx := context.Background()
	cfg, err := connect_backup.LoadAWSConfig(ctx, *pProfile, *pRegion)
	if err != nil {
		log.Fatal(err)
	}

	switch command {
	case pBackupCommand.FullCommand():
		var theWriter connect_backup.Writer = &connect_backup.StdoutWriter{}
		if *pFile != "" {
			theWriter = &connect_backup.FileWriter{
				BasePath: *pFile + string(os.PathSeparator),
			}
		} else if *pS3 != nil {
			theWriter = &connect_backup.S3Writer{
				Destination:            *(*pS3),
				Config:                 cfg,
				BucketOwnerFullControl: *pBucketOwner,
			}
		}

		cb := connect_backup.ConnectBackup{
			ConnectInstance: types.Instance{
				Id: pInstance,
			},
			TheWriter: theWriter,
			Svc:       connect.NewFromConfig(cfg),
			RawFlow:   *pRawFlow,
		}

		if *pFlowName == "" {
			err = cb.Backup(ctx)
		} else {
			err = cb.BackupFlowByName(ctx, *pFlowName)
		}

	case pRestoreCommand.FullCommand():

		cr := connect_backup.ConnectRestore{
			ConnectInstanceId: pInstance,
			Config:            cfg,
			Source:            *pSource,
			Element:           connect_backup.ConnectElement(*pType),
			NewName:           *pCreate,
		}
		err = cr.Restore(ctx)

	case pRenameFlowsCommand.FullCommand():
		err = renameFlows(ctx, connect.NewFromConfig(cfg), pInstance, *pPrefix, *pAllFlows)
	default:
		app.FatalUsage("")
	}

	// Any failure, a partial one included, exits non-zero
	if err != nil {
		log.Fatal(err)
	}

}

// renameFlows checks the instance exists, then renames its flows. Every failure is returned, so main exits non-zero.
func renameFlows(ctx context.Context, svc connect_backup.ConnectAPI, instanceID *string, prefix string, allFlows bool) error {
	result, err := svc.DescribeInstance(ctx, &connect.DescribeInstanceInput{
		InstanceId: instanceID,
	})
	if err != nil {
		return fmt.Errorf("connect instance not found in this account (or an IAM permissions issue): %w", err)
	}
	cb := connect_backup.ConnectBackup{
		ConnectInstance: *result.Instance,
		Svc:             svc,
	}
	return cb.RenameFlows(ctx, prefix, allFlows)
}

// checkBackupFlags refuses --bucket-owner-full-control unless the backup goes to S3 (--s3, and no --file, which takes
// precedence): no ACL applies to a file or to stdout, so the flag would be silently ignored
func checkBackupFlags(file string, s3 *url.URL, bucketOwnerFullControl bool) error {
	if bucketOwnerFullControl && (s3 == nil || file != "") {
		return errors.New("--bucket-owner-full-control applies only to a backup to S3: use it with --s3 and without --file")
	}
	return nil
}
