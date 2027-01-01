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
	// claimed is the files of the items this backup of an instance has come to, by folder and name in lower case
	claimed map[string]string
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
	// manifest takes each file written, for the backup's manifest; nil records nothing
	manifest *manifestRecorder
}

const (
	common = "common"
	//unknown       = "unknown"
	//pathSeparator = string(os.PathSeparator)
	jsonExtn = ".json"
)

func (w *BaseWriter) setReporter(r Reporter) { w.reporter = r }

// setManifest has the writer record what it writes in r. A writer to a stream has none: no restore reads it from there.
func (fw *FileWriter) setManifest(r *manifestRecorder) { fw.manifest = r }
func (s3w *S3Writer) setManifest(r *manifestRecorder)  { s3w.manifest = r }

// errSameFile is a FileWriter's answer when a file's name is, but for its case, that of one the same backup has written
var errSameFile = errors.New("its file's name differs only in case from another's in this backup, and this file system takes " +
	"them as one: rename one of the two, or back up to S3")

// claim keeps a file's folder and name for the item being backed up, written or not. It refuses one that's the file of
// another name claimed in this backup, as a name that differs only in case is on macOS and Windows by default. Two items of
// one name aren't told apart here (a flow and a module, in flows-raw/).
func (fw *FileWriter) claim(name string) error {
	// Upper case first, for the letters with two lower-case forms
	key := strings.ToLower(strings.ToUpper(name))
	earlier, ok := fw.claimed[key]
	if ok && earlier != name && fw.sameFile(earlier, name) {
		return errSameFile
	}
	if fw.claimed == nil {
		fw.claimed = map[string]string{}
	}
	if !ok {
		fw.claimed[key] = name
	}
	return nil
}

// put writes a file of the backup, whole or not at all, by its folder and name, once it's claimed
func (fw *FileWriter) put(name string, data []byte) error {
	if err := fw.claim(name); err != nil {
		return err
	}
	return writeFile(fw.path+name, data)
}

// sameFile reports whether two names in the backup are one file
func (fw *FileWriter) sameFile(a, b string) bool {
	x, err := os.Stat(fw.path + a)
	if err != nil {
		return false
	}
	y, err := os.Stat(fw.path + b)
	return err == nil && os.SameFile(x, y)
}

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
	case manifest:
		objectPrefix = common + separator + string(Manifest) + jsonExtn
	case types.Instance:
		objectPrefix = common + separator + string(Instance) + jsonExtn
	case []types.Attribute:
		objectPrefix = common + separator + string(Attributes) + jsonExtn
	case lambdaStrings:
		objectPrefix = common + separator + string(Lambdas) + jsonExtn
	case types.LexBot, []types.LexBot:
		objectPrefix = common + separator + string(LexBots) + jsonExtn
	case lexV2BotDefinition:
		objectPrefix = string(LexV2Definitions) + separator + safeFileName(r.fileStem())
	case []lexV2BotBackup:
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
	fw.claimed = nil
	dirs := []string{
		"", string(Flows), string(FlowModules), string(FlowsRaw), string(RoutingProfiles), string(RoutingProfileQueues),
		string(Users), string(UserHierarchyGroups), string(Prompts), string(HoursOfOperation), string(QuickConnects),
		string(Queues), string(SecurityProfiles), string(PhoneNumbers), string(AgentStatuses),
		string(PredefinedAttributes), string(RoutingProfileManualQueues), string(TaskTemplates), string(Views),
		string(Rules), string(EvaluationForms), string(Vocabularies), string(FlowVersions),
		string(FlowModuleVersions), string(EmailAddresses), string(TrafficDistributionGroups),
		string(DataTables), string(Metrics), string(Notifications), string(Workspaces), string(TestCases),
		string(ExtractionDefinitions), string(LexV2Definitions), common,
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

// tighten sets a backup folder's mode when it's looser. Best effort: the caller logs a failure (a FAT or exFAT drive, a
// folder someone else owns) and the backup goes on, as it did before modes were tightened.
func tighten(name string, mode os.FileMode) error {
	fi, err := os.Stat(name)
	if err != nil || fi.Mode().Perm()&^mode == 0 {
		return nil
	}
	return os.Chmod(name, mode)
}

// writeTo is a backup file's write; tests replace it to make one fail part-way
var writeTo = (*os.File).Write

// writeFile writes a backup file, owner-only, to a temporary file beside it that's renamed over it once it's whole, so
// a write that fails or is killed part-way leaves the last backup's file as it was. A killed one can leave its temporary
// file, whose name isn't a backup file's, so restore never reads it. The file isn't synced first: this doesn't cover a
// power cut. CreateTemp makes it 0600, so a file an older version wrote 0644 is replaced by one that isn't.
func writeFile(fileName string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(fileName), ".connect-backup-*.tmp")
	if err != nil {
		return err
	}
	_, err = writeTo(f, data)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), fileName)
		var linkErr *os.LinkError
		if errors.As(err, &linkErr) {
			// withoutPath takes the file's name, which can hold a username, out of a PathError only
			err = &fs.PathError{Op: linkErr.Op, Path: fileName, Err: linkErr.Err}
		}
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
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

func (fw *FileWriter) writeRawFile(filePrefix string, result interface{}) error {

	json, err := encodeBackup(result)

	if err != nil {
		return err
	}

	if err := fw.put(filePrefix, json); err != nil {
		return err
	}
	fw.manifest.wrote(filePrefix, fw.separator, json)
	return nil
}

func (fw *FileWriter) writeList(name string, result interface{}) error {
	//for each contact flow, write to a file with the name contact flow.

	filePrefix, err := buildPrefixList(name, fw.separator, result)

	if err != nil {
		return err
	}

	return fw.writeRawFile(filePrefix, result)
}

func (fw *FileWriter) write(result interface{}) error {
	//for each contact flow, write to a file with the name contact flow.

	filePrefix, err := buildPrefix(fw.separator, result)

	if err != nil {
		return err
	}

	return fw.writeRawFile(filePrefix, result)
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
	if err := fw.claim(filePrefix); err != nil {
		return err
	}
	switch _, err := os.Lstat(fw.path + filePrefix); {
	case err == nil:
		fw.manifest.kept(filePrefix, fw.separator)
		return errKept
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := fw.put(filePrefix, json); err != nil {
		return err
	}
	fw.manifest.wrote(filePrefix, fw.separator, json)
	return nil
}

// writePromptAudio writes a prompt's audio next to its JSON: prompts/<name><extn>
func (fw *FileWriter) writePromptAudio(name string, audio promptAudio) error {
	file := safeName(name, audio.extn)
	if err := fw.put(string(Prompts)+fw.separator+file, audio.data); err != nil {
		return err
	}
	fw.manifest.audio(file)
	return nil
}

func (fw *FileWriter) writeArchive(kind ConnectElement, file, _ string, data []byte) error {
	return fw.put(string(kind)+fw.separator+file, data)
}

func (fw *FileWriter) writeFlowString(fileName string, flow string) error {
	//for each contact flow, write to a file with the name contact flow.

	filePrefix := string(FlowsRaw) + fw.separator + safeFileName(fileName)

	prettyString, err := prettyJSON(flow)
	if err != nil {
		return err
	}

	return fw.put(filePrefix, prettyString.Bytes())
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
	if err != nil {
		return err
	}
	s3w.manifest.wrote(objectPrefix, s3w.separator, json)
	return nil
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
		s3w.manifest.kept(objectPrefix, s3w.separator)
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
	file := safeName(name, audio.extn)
	key := aws.String(path.Join(s3w.path, string(Prompts), file))
	sum := sha256.Sum256(audio.data)
	checksum := base64.StdEncoding.EncodeToString(sum[:])

	head, err := svc.HeadObject(context.Background(), &s3.HeadObjectInput{
		Bucket: bucket, Key: key, ChecksumMode: s3types.ChecksumModeEnabled,
	})
	if err == nil && aws.ToString(head.ChecksumSHA256) == checksum {
		s3w.manifest.audio(file)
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
	if err == nil {
		s3w.manifest.audio(file)
	}
	return err
}

func (s3w *S3Writer) writeArchive(kind ConnectElement, file, contentType string, data []byte) error {
	if s3w.Destination.Scheme != "s3" {
		return errors.New("the destination URL isn't an s3:// URL")
	}
	_, err := s3w.s3API().PutObject(context.Background(), &s3.PutObjectInput{
		ACL:         s3w.acl(),
		Bucket:      aws.String(s3w.Destination.Host),
		Body:        bytes.NewReader(data),
		ContentType: aws.String(contentType),
		Key:         aws.String(path.Join(s3w.path, string(kind), file)),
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
