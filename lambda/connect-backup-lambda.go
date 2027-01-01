package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/sethkor/connect-backup"
)

type Response struct {
	Answer string `json:"Response" yaml:"Response"`
}

type Request struct {
	ConnectInstanceId string `json:"ConnectInstanceId" yaml:"ConnectInstanceId"`
	S3DestURL         string `json:"S3DestURL" yaml:"S3DestURL"`
	FlowsRaw          *bool  `json:"FlowsRaw" yaml:"FlowsRaw"`
	// Versions backs up every published version of each flow and flow module, not only those an alias points at
	// (VERSIONS when omitted, false when neither is set)
	Versions *bool `json:"Versions" yaml:"Versions"`
	// LexBots backs up the definitions of the Lex V2 bots the instance uses too (LEX_BOTS when omitted, false when neither
	// is set)
	LexBots *bool `json:"LexBots" yaml:"LexBots"`
	// BucketOwnerFullControl puts the objects with the bucket-owner-full-control ACL (BUCKET_OWNER_FULL_CONTROL when
	// omitted, false when neither is set)
	BucketOwnerFullControl *bool `json:"BucketOwnerFullControl" yaml:"BucketOwnerFullControl"`
}

// handler is what an invocation reaches AWS through: the configuration loader and the clients made from it.
// HandleRequest uses the real ones (awsHandler); tests use fakes, so nothing calls AWS.
type handler struct {
	loadConfig func(ctx context.Context, profile, region string) (aws.Config, error)
	connect    func(aws.Config) connect_backup.ConnectAPI
	lex        func(aws.Config) connect_backup.LexAPI
	s3         func(aws.Config) connect_backup.S3API
}

var awsHandler = handler{
	loadConfig: connect_backup.LoadAWSConfig,
	connect:    func(cfg aws.Config) connect_backup.ConnectAPI { return connect.NewFromConfig(cfg) },
	lex:        func(cfg aws.Config) connect_backup.LexAPI { return lexmodelsv2.NewFromConfig(cfg) },
	s3:         func(cfg aws.Config) connect_backup.S3API { return s3.NewFromConfig(cfg) },
}

// logger writes a JSON line for each record, to stderr, which CloudWatch Logs keeps. At info level it has each resource
// type, skipped item, warning, failure and the summary, but not each item written.
var logger = slog.New(slog.NewJSONHandler(os.Stderr, nil))

func HandleRequest(ctx context.Context, backupRequest Request) (Response, error) {
	return awsHandler.handle(ctx, backupRequest)
}

func (h handler) handle(ctx context.Context, backupRequest Request) (Response, error) {
	logger.Info("Request", "request", backupRequest)

	cfg, err := h.loadConfig(ctx, "", "")
	if err != nil {
		logger.Error("Could not load the AWS configuration", "error", err)
		return Response{Answer: "Could not load the AWS configuration"}, err
	}
	svc := h.connect(cfg)

	instanceId := backupRequest.ConnectInstanceId
	if instanceId == "" {
		instanceId = os.Getenv("CONNECT_INSTANCE_ID")
		if instanceId == "" {
			logger.Warn("No Connect instance ID passed in either the event or as an environment variable CONNECT_INSTANCE_ID: " +
				"backing up every instance")
		} else {
			logger.Info("The ConnectInstanceId in the event was blank, using the environment var CONNECT_INSTANCE_ID")
		}
	}
	if instanceId != "" {
		logger.Info("Connect Instance", "instance", instanceId)
	}
	s3destination := backupRequest.S3DestURL
	if s3destination == "" {
		s3destination = os.Getenv("S3_DEST_URL")
		if s3destination == "" {
			err := errors.New("no S3DestURL passed in either the event or as an environment variable S3_DEST_URL")
			logger.Error(err.Error())
			return Response{Answer: "No S3DestURL passed in either the event or as an environment variable S3_DEST_URL"}, err
		}
		logger.Info("The S3DestURL in the event was blank, using the environment var S3_DEST_URL")
	}

	s3Url, err := url.Parse(s3destination)
	if err == nil && (s3Url.Scheme != "s3" || s3Url.Host == "") {
		err = fmt.Errorf("the S3 URL %q is not s3://<bucket> or s3://<bucket>/<prefix>", s3destination)
	}
	if err != nil {
		logger.Error("There was an error parsing the S3 URL", "error", err)
		return Response{Answer: "The S3 URL passed in the event or the environment variable S3_DEST_URL was malformed"}, err
	}
	logger.Info("S3 URL", "url", s3Url.String())

	flowsRaw := boolSetting("FlowsRaw", backupRequest.FlowsRaw, "FLOWS_RAW")
	versions := boolSetting("Versions", backupRequest.Versions, "VERSIONS")
	lexBots := boolSetting("LexBots", backupRequest.LexBots, "LEX_BOTS")
	bucketOwnerFullControl := boolSetting("BucketOwnerFullControl", backupRequest.BucketOwnerFullControl,
		"BUCKET_OWNER_FULL_CONTROL")
	logger.Info("Settings", "FlowsRaw", flowsRaw, "Versions", versions, "LexBots", lexBots, "BucketOwnerFullControl", bucketOwnerFullControl)

	//connectSvc := connect.New(sess)
	//result, err := connectSvc.DescribeInstance(&connect.DescribeInstanceInput{
	//	InstanceId: &instanceId,
	//})
	//
	//if err != nil {
	//	log.Println("Could not fetch the instance specified")
	//	return Response{Answer: "Could not fetch the instance specified"}, err
	//}

	cb := connect_backup.ConnectBackup{ConnectInstance: types.Instance{
		Id: &instanceId,
	},
		Svc: svc,
		Lex: h.lex(cfg),
		TheWriter: &connect_backup.S3Writer{
			Destination:            *s3Url,
			Config:                 cfg,
			BucketOwnerFullControl: bucketOwnerFullControl,
			S3Client:               h.s3(cfg),
		},
		RawFlow:        flowsRaw,
		AllVersions:    versions,
		LexDefinitions: lexBots,
		Reporter:       connect_backup.SlogReporter(logger),
	}

	return runBackup(ctx, cb)
}

// boolSetting is a true/false setting: the event's value when it has one, otherwise the environment variable env, and
// false when neither is set or env isn't a bool
func boolSetting(name string, event *bool, env string) bool {
	if event != nil {
		return *event
	}
	logger.Info(fmt.Sprintf("The %s in the event was blank, using the environment var %s", name, env))

	envString := os.Getenv(env)
	if envString == "" {
		logger.Info(fmt.Sprintf("No %s passed in either the event or as an environment variable %s, I am setting this to false and continuing", name, env))
		return false
	}
	value, err := strconv.ParseBool(envString)
	if err != nil {
		logger.Warn(fmt.Sprintf("The %s env variable was not a bool that can be parsed, I am setting this to false and continuing", env))
		return false
	}
	return value
}

// runBackup backs up and answers. Any failure, a partial one included, is returned, so the invocation fails.
func runBackup(ctx context.Context, cb connect_backup.ConnectBackup) (Response, error) {
	if err := cb.Backup(ctx); err != nil {
		logger.Error("There was an error performing the backup", "error", err)
		if hint := connect_backup.PermissionHint(err, ""); hint != "" {
			logger.Warn(hint)
		}
		return Response{Answer: "There was an error performing the backup"}, err
	}

	return Response{Answer: "Processing Successful"}, nil
}

func main() {
	lambda.Start(HandleRequest)
}
