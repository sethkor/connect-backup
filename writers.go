package connect_backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

type Writer interface {
	write(result interface{}) error
	writeList(name string, result interface{}) error
	writeFlowString(name string, flow string) error
	init(instance string) error
}

// newWriter is a Writer whose files outlast the backup, so a later one can find them there (stdout's don't). writeNew
// is write for a file that isn't there yet: one that is stays as it is, and errKept is returned.
type newWriter interface {
	writeNew(result interface{}) error
}

type FileWriter struct {
	BasePath string
	//	path      string
	BaseWriter
}

type S3Writer struct {
	Destination url.URL
	//	path        string
	Config aws.Config
	// BucketOwnerFullControl puts every object with the bucket-owner-full-control canned ACL, for a bucket in another
	// account that still uses ACLs. Off, objects are put with no ACL.
	BucketOwnerFullControl bool
	BaseWriter
	// S3Client, when set, replaces the client made from Config (a caller's own client, or a fake in tests)
	S3Client S3API
}

type StdoutWriter struct {
	BaseWriter
	stream
}

// stream is how the writers that put every item in one stream write: whole items, one at a time, until a write fails.
// That one may have cut an item short, which another would run into, so nothing more is written, and the backup is told
// to stop. The writer can't be used again after that. It's safe for concurrent use.
type stream struct {
	mu     sync.Mutex
	failed error  // the first failed write's error, a *streamError
	stop   func() // called when a write has failed
}

// streamError is a failed write to a stream. It has a type of its own so that it stays one error, known again wherever
// it's returned (ConnectBackup.result): withoutPath leaves it as it is, since a stream's path names no item.
type streamError struct{ err error }

func (e *streamError) Error() string { return e.err.Error() }
func (e *streamError) Unwrap() error { return e.err }

// errStreamStopped is what an item gets when an earlier one's write failed
var errStreamStopped = errors.New("not written, since an earlier write failed")

// put writes b, a whole item, to out in one Write, or gives errStreamStopped once a write has failed
func (s *stream) put(out io.Writer, b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed != nil {
		return errStreamStopped
	}
	if _, err := out.Write(b); err != nil {
		s.failed = &streamError{err}
		if s.stop != nil {
			s.stop()
		}
	}
	return s.failed
}

// onFailure has stop called when a write fails, or now if one has
func (s *stream) onFailure(stop func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop = stop
	if s.failed != nil {
		stop()
	}
}

// failure is the first failed write's error, nil while none has
func (s *stream) failure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failed
}

type BaseWriter struct {
	path      string
	separator string
	// reporter takes the writer's warnings: the backup's, set before init
	reporter Reporter
}

const (
	common = "common"
	//unknown       = "unknown"
	//pathSeparator = string(os.PathSeparator)
	jsonExtn = ".json"
)

func (w *BaseWriter) setReporter(r Reporter) { w.reporter = r }

func buildPrefix(separator string, result interface{}) (string, error) {

	var objectPrefix string

	switch r := result.(type) {
	case types.ContactFlow:
		objectPrefix = string(Flows) + separator + safeFileName(*r.Name)
	case types.ContactFlowModule:
		objectPrefix = string(FlowModules) + separator + safeFileName(*r.Name)
	case flowVersionsBackup:
		objectPrefix = string(FlowVersions) + separator + safeFileName(*r.Name)
	case flowModuleVersionsBackup:
		objectPrefix = string(FlowModuleVersions) + separator + safeFileName(*r.Name)
	case types.RoutingProfile:
		objectPrefix = string(RoutingProfiles) + separator + safeFileName(*r.Name)
	case backupRoutingProfileQueueSummary:
		objectPrefix = string(RoutingProfileQueues) + separator + safeFileName(r.routingProfile)
	case userBackup:
		objectPrefix = string(Users) + separator + safeFileName(*r.Username)
	case types.HierarchyGroup:
		objectPrefix = string(UserHierarchyGroups) + separator + safeFileName(*r.Name)
	case sameNamedGroup:
		objectPrefix = string(UserHierarchyGroups) + separator + safeFileName(r.file)
	case hoursBackup:
		objectPrefix = string(HoursOfOperation) + separator + safeFileName(*r.HoursOfOperation.Name)
	case types.QuickConnect:
		objectPrefix = string(QuickConnects) + separator + safeFileName(*r.Name)
	case types.HierarchyStructure:
		objectPrefix = common + separator + string(UserHierarchyStructure) + jsonExtn
	case queueBackup:
		objectPrefix = string(Queues) + separator + safeFileName(*r.Queue.Name)
	case types.Prompt:
		objectPrefix = string(Prompts) + separator + safeFileName(*r.Name)
	case securityProfileBackup:
		objectPrefix = string(SecurityProfiles) + separator + safeFileName(*r.SecurityProfile.SecurityProfileName)
	case types.AgentStatus:
		objectPrefix = string(AgentStatuses) + separator + safeFileName(*r.Name)
	case predefinedAttributeBackup:
		objectPrefix = string(PredefinedAttributes) + separator + safeFileName(*r.Name)
	case taskTemplateBackup:
		objectPrefix = string(TaskTemplates) + separator + safeFileName(*r.Name)
	case viewBackup:
		objectPrefix = string(Views) + separator + safeFileName(*r.Name)
	case types.Vocabulary:
		objectPrefix = string(Vocabularies) + separator + safeFileName(*r.Name)
	case types.Rule:
		objectPrefix = string(Rules) + separator + safeFileName(*r.Name)
	case types.EvaluationForm:
		objectPrefix = string(EvaluationForms) + separator + safeFileName(*r.EvaluationFormId)
	case phoneNumberBackup:
		objectPrefix = string(PhoneNumbers) + separator + safeFileName(*r.PhoneNumber.PhoneNumber)
	case emailAddressBackup:
		objectPrefix = string(EmailAddresses) + separator + safeFileName(*r.EmailAddress)
	case trafficDistributionGroupBackup:
		objectPrefix = string(TrafficDistributionGroups) + separator + safeFileName(*r.TrafficDistributionGroup.Id)
	case crossRegionRouting:
		objectPrefix = common + separator + string(CrossRegionRouting) + jsonExtn
	case dataTableBackup:
		objectPrefix = string(DataTables) + separator + safeFileName(*r.Name)
	case metricBackup:
		objectPrefix = string(Metrics) + separator + safeFileName(*r.Id)
	case types.Notification:
		objectPrefix = string(Notifications) + separator + safeFileName(*r.Id)
	case workspaceBackup:
		objectPrefix = string(Workspaces) + separator + safeFileName(*r.Name)
	case testCaseBackup:
		objectPrefix = string(TestCases) + separator + safeFileName(*r.Id)
	case types.ExtractionDefinition:
		objectPrefix = string(ExtractionDefinitions) + separator + safeFileName(*r.Name)
	case types.Instance:
		objectPrefix = common + separator + string(Instance) + jsonExtn
	case []types.Attribute:
		objectPrefix = common + separator + string(Attributes) + jsonExtn
	case lambdaStrings:
		objectPrefix = common + separator + string(Lambdas) + jsonExtn
	case types.LexBot, []types.LexBot:
		objectPrefix = common + separator + string(LexBots) + jsonExtn
	case []types.LexV2Bot:
		objectPrefix = common + separator + string(LexV2Bots) + jsonExtn
	case []storageConfigsBackup:
		objectPrefix = common + separator + string(StorageConfigs) + jsonExtn
	case approvedOrigins:
		objectPrefix = common + separator + string(ApprovedOrigins) + jsonExtn
	case []types.SecurityKey:
		objectPrefix = common + separator + string(SecurityKeys) + jsonExtn
	case []integrationAssociationBackup:
		objectPrefix = common + separator + string(IntegrationAssociations) + jsonExtn
	case []types.AuthenticationProfile:
		objectPrefix = common + separator + string(AuthenticationProfiles) + jsonExtn
	case []types.AttachedFilesConfigurationSummary:
		objectPrefix = common + separator + string(AttachedFilesConfigurations) + jsonExtn
	case []types.DefaultVocabulary:
		objectPrefix = common + separator + string(DefaultVocabularies) + jsonExtn
	default:
		return "", errors.New("unexpected type passed to writer")
	}
	return objectPrefix, nil
}

func buildPrefixList(name string, separator string, result interface{}) (string, error) {

	var objectPrefix string

	switch result.(type) {
	case []types.RoutingProfileQueueConfigSummary:
		objectPrefix = string(RoutingProfileQueues) + separator + safeFileName(name)
	case []types.RoutingProfileManualAssignmentQueueConfigSummary:
		objectPrefix = string(RoutingProfileManualQueues) + separator + safeFileName(name)
	default:
		return "", errors.New("unexpected type passed to writer")
	}
	return objectPrefix, nil
}

func prettyJSON(flow string) (bytes.Buffer, error) {
	var prettyJSON bytes.Buffer
	err := json.Indent(&prettyJSON, []byte(flow), "", "  ")
	return prettyJSON, err
}

// Backups hold user records, so their folders and files are for their owner only
const (
	backupDirMode  os.FileMode = 0700
	backupFileMode os.FileMode = 0600
)

func (fw *FileWriter) init(instance string) error {
	//ensure the needed child dirs are present
	fw.separator = string(os.PathSeparator)
	fw.path = fw.BasePath + fw.separator + instance + fw.separator
	dirs := []string{
		"", string(Flows), string(FlowModules), string(FlowsRaw), string(RoutingProfiles), string(RoutingProfileQueues),
		string(Users), string(UserHierarchyGroups), string(Prompts), string(HoursOfOperation), string(QuickConnects),
		string(Queues), string(SecurityProfiles), string(PhoneNumbers), string(AgentStatuses),
		string(PredefinedAttributes), string(RoutingProfileManualQueues), string(TaskTemplates), string(Views),
		string(Rules), string(EvaluationForms), string(Vocabularies), string(FlowVersions),
		string(FlowModuleVersions), string(EmailAddresses), string(TrafficDistributionGroups),
		string(DataTables), string(Metrics), string(Notifications), string(Workspaces), string(TestCases),
		string(ExtractionDefinitions), common,
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(fw.path+dir, backupDirMode); err != nil {
			return err
		}
	}
	// MkdirAll leaves a folder that already exists as it is, so tighten one an older version made 0744
	for _, dir := range dirs {
		if err := tighten(fw.path+dir, backupDirMode); err != nil {
			reporterOr(fw.reporter).message(slog.LevelWarn,
				"Could not set mode "+backupDirMode.String()+" on "+fw.path+dir+": "+err.Error())
		}
	}
	return nil
}

// chmod is os.Chmod; tests replace it to see when it's called and to make it fail
var chmod = os.Chmod

// fileModeFailureLogged is set once a backup file's mode couldn't be set and that's been logged: a drive that takes no
// modes then gives one line per process (a CLI run), not one per file, and no file's name (users/<username>.json)
// reaches the logs
var fileModeFailureLogged atomic.Bool

// tighten sets a backup folder's or file's mode when it's looser. Best effort: the caller logs a failure (a FAT or
// exFAT drive, a folder someone else owns) and the backup goes on, as it did before modes were tightened.
func tighten(name string, mode os.FileMode) error {
	fi, err := os.Stat(name)
	if err != nil || fi.Mode().Perm()&^mode == 0 {
		return nil
	}
	return chmod(name, mode)
}

// writeTo is a backup file's write; tests replace it to make one fail part-way
var writeTo = (*os.File).Write

// writeFile writes a backup file, owner-only. WriteFile keeps an existing file's mode, so a file an older version
// wrote 0644 is tightened before its new content goes in. A failure is reported to r once per process with the folder,
// not the file: file names hold usernames.
func writeFile(fileName string, data []byte, r Reporter) error {
	if err := tighten(fileName, backupFileMode); err != nil && fileModeFailureLogged.CompareAndSwap(false, true) {
		reason := err
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			reason = pathErr.Err // its Path is the file's
		}
		reporterOr(r).message(slog.LevelWarn, "Could not set mode "+backupFileMode.String()+" on backup files in "+
			filepath.Dir(fileName)+" (logged once, the backup goes on): "+reason.Error())
	}
	f, err := os.OpenFile(fileName, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, backupFileMode)
	if err != nil {
		return err
	}
	_, err = writeTo(f, data)
	return errors.Join(err, f.Close())
}

func (s3w *S3Writer) init(instance string) error {
	s3w.separator = "/"
	// Keys have no leading slash and no empty folders: prefix/instance, or just instance without a prefix
	s3w.path = strings.TrimPrefix(path.Join(s3w.Destination.Path, instance), "/")

	return nil
}

func (fw *StdoutWriter) init(instance string) error {
	fw.path = string(os.PathSeparator)
	return nil
}

//As some AWS connect elements are listed and don't have unique ids, we need to sometimes pass a name around

func (fw *FileWriter) writeRawFile(fileName string, result interface{}) error {

	json, err := encodeBackup(result)

	if err != nil {
		return err
	}

	return writeFile(fileName, json, fw.reporter)
}

func (fw *FileWriter) writeList(name string, result interface{}) error {
	//for each contact flow, write to a file with the name contact flow.

	filePrefix, err := buildPrefixList(name, fw.separator, result)

	if err != nil {
		return err
	}

	return fw.writeRawFile(fw.path+filePrefix, result)
}

func (fw *FileWriter) write(result interface{}) error {
	//for each contact flow, write to a file with the name contact flow.

	filePrefix, err := buildPrefix(fw.separator, result)

	if err != nil {
		return err
	}

	return fw.writeRawFile(fw.path+filePrefix, result)
}

func (fw *FileWriter) writeNew(result interface{}) error {
	filePrefix, err := buildPrefix(fw.separator, result)
	if err != nil {
		return err
	}
	json, err := encodeBackup(result)
	if err != nil {
		return err
	}
	fileName := fw.path + filePrefix
	f, err := os.OpenFile(fileName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, backupFileMode)
	if errors.Is(err, fs.ErrExist) {
		return errKept
	}
	if err != nil {
		return err
	}
	_, err = f.Write(json)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(fileName) // cut short: the next backup mustn't keep it
	}
	return err
}

// writePromptAudio writes a prompt's audio next to its JSON: prompts/<name><extn>
func (fw *FileWriter) writePromptAudio(name string, audio promptAudio) error {
	return writeFile(fw.path+string(Prompts)+fw.separator+safeName(name, audio.extn), audio.data, fw.reporter)
}

func (fw *FileWriter) writeFlowString(fileName string, flow string) error {
	//for each contact flow, write to a file with the name contact flow.

	filePrefix := string(FlowsRaw) + fw.separator + safeFileName(fileName)

	prettyString, err := prettyJSON(flow)
	if err != nil {
		return err
	}

	return writeFile(fw.path+fw.separator+filePrefix, prettyString.Bytes(), fw.reporter)
}

// s3API returns the S3 client to write with: S3Client when set, otherwise one made from Config
func (s3w *S3Writer) s3API() S3API {
	if s3w.S3Client != nil {
		return s3w.S3Client
	}
	return s3.NewFromConfig(s3w.Config)
}

// acl is the canned ACL to put objects with: bucket-owner-full-control when asked, otherwise none
func (s3w *S3Writer) acl() s3types.ObjectCannedACL {
	if s3w.BucketOwnerFullControl {
		return s3types.ObjectCannedACLBucketOwnerFullControl
	}
	return ""
}

// writeRawObj and writeFlowString put objects with context.Background(): the Writer interface takes no context, and a
// backup that's stopped (a Lambda timeout) ends the process anyway.
func (s3w *S3Writer) writeRawObj(objectPrefix string, result interface{}) error {
	return s3w.putJSON(objectPrefix, result, nil)
}

// putJSON puts result as JSON. ifNoneMatch is PutObject's: "*" puts it only where the key has no object, else nil.
func (s3w *S3Writer) putJSON(objectPrefix string, result interface{}, ifNoneMatch *string) error {
	if s3w.Destination.Scheme != "s3" {
		return errors.New("the destination URL isn't an s3:// URL")
	}

	svc := s3w.s3API()

	json, err := encodeBackup(result)

	if err != nil {
		return err
	}

	_, err = svc.PutObject(context.Background(), &s3.PutObjectInput{
		ACL:    s3w.acl(),
		Bucket: aws.String(s3w.Destination.Host),
		Body:   bytes.NewReader(json),
		Key:    aws.String(path.Join(s3w.path, objectPrefix)),

		IfNoneMatch: ifNoneMatch,
	})

	return err
}

func (s3w *S3Writer) write(result interface{}) error {
	objectPrefix, err := buildPrefix(s3w.separator, result)

	if err != nil {
		return err
	}

	return s3w.writeRawObj(objectPrefix, result)
}

// writeNew has S3 check for the object as it puts it (If-None-Match), which needs no more than s3:PutObject
func (s3w *S3Writer) writeNew(result interface{}) error {
	objectPrefix, err := buildPrefix(s3w.separator, result)
	if err != nil {
		return err
	}
	err = s3w.putJSON(objectPrefix, result, aws.String("*"))
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode() == "PreconditionFailed" {
		return errKept
	}
	return err
}

func (s3w *S3Writer) writeList(name string, result interface{}) error {
	objectPrefix, err := buildPrefixList(name, s3w.separator, result)

	if err != nil {
		return err
	}

	return s3w.writeRawObj(objectPrefix, result)
}

// writePromptAudio puts a prompt's audio next to its JSON, prompts/<name><extn>, with the content type S3 gave it and
// its SHA-256. Audio that's already there, the same bytes, isn't put again: a scheduled backup into a versioned bucket
// would otherwise keep another copy of every prompt's audio each run. The check is HeadObject (s3:GetObject); when
// it fails (no permission, no object) the audio is put, so a policy without s3:GetObject only loses the saving.
func (s3w *S3Writer) writePromptAudio(name string, audio promptAudio) error {
	if s3w.Destination.Scheme != "s3" {
		return errors.New("the destination URL isn't an s3:// URL")
	}
	svc := s3w.s3API()
	bucket := aws.String(s3w.Destination.Host)
	key := aws.String(path.Join(s3w.path, string(Prompts), safeName(name, audio.extn)))
	sum := sha256.Sum256(audio.data)
	checksum := base64.StdEncoding.EncodeToString(sum[:])

	head, err := svc.HeadObject(context.Background(), &s3.HeadObjectInput{
		Bucket: bucket, Key: key, ChecksumMode: s3types.ChecksumModeEnabled,
	})
	if err == nil && aws.ToString(head.ChecksumSHA256) == checksum {
		return nil
	}

	_, err = svc.PutObject(context.Background(), &s3.PutObjectInput{
		ACL:            s3w.acl(),
		Bucket:         bucket,
		Body:           bytes.NewReader(audio.data),
		ChecksumSHA256: aws.String(checksum),
		ContentType:    aws.String(audio.contentType),
		Key:            key,
	})
	return err
}

func (s3w *S3Writer) writeFlowString(fileName string, flow string) error {
	//for each contact flow, write to a file with the name contact flow.

	objectPrefix := string(FlowsRaw) + s3w.separator + safeFileName(fileName)

	if s3w.Destination.Scheme != "s3" {
		return errors.New("the destination URL isn't an s3:// URL")
	}

	prettyString, err := prettyJSON(flow)
	if err != nil {
		return err
	}

	svc := s3w.s3API()

	_, err = svc.PutObject(context.Background(), &s3.PutObjectInput{
		ACL:    s3w.acl(),
		Bucket: aws.String(s3w.Destination.Host),
		Body:   bytes.NewReader(prettyString.Bytes()),
		Key:    aws.String(path.Join(s3w.path, objectPrefix)),
	})

	return err
}

// print writes one item's JSON and a newline to stdout
func (w *StdoutWriter) print(json []byte) error {
	return w.put(os.Stdout, append(json, '\n'))
}

func (w *StdoutWriter) write(result interface{}) error {

	json, err := encodeBackup(result)

	if err != nil {
		return err
	}
	return w.print(json)
}

func (w *StdoutWriter) writeList(_ string, result interface{}) error {
	return w.write(result)
}

func (w *StdoutWriter) writeFlowString(_ string, flow string) error {

	prettyString, err := prettyJSON(flow)
	if err != nil {
		return err
	}
	return w.print(prettyString.Bytes())
}
