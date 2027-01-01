package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type ConnectRestore struct {
	ConnectInstanceId *string
	Config            aws.Config
	Source            string
	Element           ConnectElement
	NewName           string
	// ConnectSvc and S3Svc, when set, replace the clients made from Config (a caller's own clients, or fakes in tests)
	ConnectSvc ConnectAPI
	S3Svc      S3API
	// LexSvc is the same, for a restore of a Lex V2 bot's definition or of anything that names a bot, the only ones that
	// call Lex
	LexSvc LexRestoreAPI
	// LexRoleArn is the IAM role a restored Lex V2 bot gets, in place of the one it had. One from another account needs it.
	LexRoleArn string
	// DryRun reads the backup and the instance and prints the mapping and each call that would change the instance,
	// to Out (stdout when nil), instead of making it
	DryRun bool
	Out    io.Writer
	// CreateMissing has RestoreBackup make each backed-up object the instance has no object of the same name for
	CreateMissing bool
	// IncludeOlderFiles has RestoreBackup restore every file in the backup's folder, not only those the last backup
	// wrote, as its manifest lists them: the newest where several are of one object
	IncludeOlderFiles bool
	// RemoveExtras has an association restore (Lambda functions, Lex bots, approved origins, security keys,
	// integration associations and their use cases, traffic distribution groups' agents, workspaces' assignments) remove
	// what the instance has and the backup doesn't. Without it they're kept.
	RemoveExtras bool
	// IntoAnotherInstance allows a restore into another instance than the one the backup came from, where objects are
	// matched, and overwritten, by name. Without it that's refused with ErrOtherInstance (a dry run goes ahead).
	IntoAnotherInstance bool

	// RepublishVersions lets a restore of flow versions publish an old version's content on a flow the instance already
	// had, to make the version again, and then its current content again. Without it such a version is reported and
	// left out. Contacts reaching the flow meanwhile run the old content.
	RepublishVersions bool
	// RestoreDataTableValues has a restore of data tables put their values back too: it adds those the instance lacks and
	// overwrites those that differ, live and with no undo, and deletes none. Without it only a table's definition is
	// restored.
	RestoreDataTableValues bool
	// Reporter takes the restore's progress. Nil logs it as plain lines, through the log package, which warnings, what's
	// skipped and a dry run's output don't depend on: they're printed whatever Reporter is.
	Reporter Reporter

	// all is set for a whole-backup restore, whose Source is the backup's folder; stub has a create make the object
	// with only what it needs to exist (RestoreBackup restores the rest in place after)
	all, stub bool
	// onlyValues has a data table's restore leave its definition, which a whole-backup restore has restored already
	onlyValues bool
	// sleep, when set, replaces sleepContext as the wait between looks at what Connect or Lex is making (tests)
	sleep func(context.Context, time.Duration) error
	// checking is set for the silent dry run a whole-backup restore makes before it changes anything
	checking bool
	// m maps the backup's IDs to the instance's (remap.go); svc is the Connect client, made once
	m   *mapper
	svc ConnectAPI
}

// connectAPI returns the Connect client to restore with: ConnectSvc when set, otherwise one made from Config, and for
// a dry run one that prints each change instead of making it
func (cr *ConnectRestore) connectAPI() ConnectAPI {
	if cr.svc == nil {
		cr.svc = cr.ConnectSvc
		if cr.svc == nil {
			cr.svc = connect.NewFromConfig(cr.Config)
		}
		if cr.DryRun {
			cr.svc = &dryRunConnect{ConnectAPI: cr.svc, out: cr.output()}
		}
	}
	return cr.svc
}

// s3API returns the S3 client to read sources with: S3Svc when set, otherwise one made from Config
func (cr *ConnectRestore) s3API() S3API {
	if cr.S3Svc != nil {
		return cr.S3Svc
	}
	return s3.NewFromConfig(cr.Config)
}

// RestoreTypes are the elements Restore handles, in the order restore --type lists them. restore --type's values and
// help text are built from it, so they can't drift from Restore's switch (TestRestoreHandlesEveryType).
var RestoreTypes = []ConnectElement{Flows, FlowModules, Queues, QuickConnects, RoutingProfiles, Users, HoursOfOperation,
	UserHierarchyStructure, UserHierarchyGroups, PhoneNumbers, Lambdas, LexBots, LexV2Bots, Attributes, Prompts,
	SecurityProfiles, AgentStatuses, PredefinedAttributes, TaskTemplates, Views, StorageConfigs, ApprovedOrigins,
	SecurityKeys, IntegrationAssociations, AuthenticationProfiles, AttachedFilesConfigurations, EvaluationForms, Rules,
	Vocabularies, DefaultVocabularies, FlowVersions, FlowModuleVersions, EmailAddresses,
	TrafficDistributionGroups, Metrics, TestCases, ExtractionDefinitions, Workspaces, DataTables, Notifications,
	LexV2Definitions}

// RestoreTypeNames is RestoreTypes as strings, for restore --type
func RestoreTypeNames() []string {
	names := make([]string, len(RestoreTypes))
	for i, t := range RestoreTypes {
		names[i] = string(t)
	}
	return names
}

// ErrUnsupportedRestoreType is returned, wrapped, by Restore for an element it can't restore
var ErrUnsupportedRestoreType = errors.New("restore type not supported")

func (cr *ConnectRestore) Restore(ctx context.Context) error {
	// A whole-backup restore shares its mapper with each object's, and has checked already
	if cr.m == nil {
		if err := cr.checkSourceFile(ctx); err != nil {
			return err
		}
	}

	switch cr.Element {
	case Flows:
		return cr.restoreFlow(ctx)
	case FlowModules:
		return cr.restoreFlowModule(ctx)
	case FlowVersions:
		return cr.restoreFlowVersions(ctx, Flows)
	case FlowModuleVersions:
		return cr.restoreFlowVersions(ctx, FlowModules)
	case Queues:
		return cr.restoreQueue(ctx)
	case QuickConnects:
		return cr.restoreQuickConnect(ctx)
	case RoutingProfiles:
		return cr.restoreRoutingProfile(ctx)
	case Users:
		return cr.restoreUser(ctx)
	case HoursOfOperation:
		return cr.restoreHours(ctx)
	case UserHierarchyStructure:
		return cr.restoreUserHierarchyStructure(ctx)
	case UserHierarchyGroups:
		return cr.restoreUserHierarchyGroup(ctx)
	case PhoneNumbers:
		return cr.restorePhoneNumber(ctx)
	case Lambdas:
		return cr.restoreLambdas(ctx)
	case LexBots:
		return cr.restoreLexBots(ctx)
	case LexV2Bots:
		return cr.restoreLexV2Bots(ctx)
	case Attributes:
		return cr.restoreAttributes(ctx)
	case Prompts:
		return cr.restorePrompt(ctx)
	case SecurityProfiles:
		return cr.restoreSecurityProfile(ctx)
	case AgentStatuses:
		return cr.restoreAgentStatus(ctx)
	case PredefinedAttributes:
		return cr.restorePredefinedAttribute(ctx)
	case TaskTemplates:
		return cr.restoreTaskTemplate(ctx)
	case Views:
		return cr.restoreView(ctx)
	case StorageConfigs:
		return cr.restoreStorageConfigs(ctx)
	case ApprovedOrigins:
		return cr.restoreApprovedOrigins(ctx)
	case SecurityKeys:
		return cr.restoreSecurityKeys(ctx)
	case IntegrationAssociations:
		return cr.restoreIntegrationAssociations(ctx)
	case AuthenticationProfiles:
		return cr.restoreAuthenticationProfiles(ctx)
	case AttachedFilesConfigurations:
		return cr.restoreAttachedFilesConfigurations(ctx)
	case EvaluationForms:
		return cr.restoreEvaluationForm(ctx)
	case Rules:
		return cr.restoreRule(ctx)
	case Vocabularies:
		return cr.restoreVocabulary(ctx)
	case DefaultVocabularies:
		return cr.restoreDefaultVocabularies(ctx)
	case EmailAddresses:
		return cr.restoreEmailAddress(ctx)
	case TrafficDistributionGroups:
		return cr.restoreTrafficDistributionGroup(ctx)
	case Metrics:
		return cr.restoreMetric(ctx)
	case TestCases:
		return cr.restoreTestCase(ctx)
	case ExtractionDefinitions:
		return cr.restoreExtractionDefinition(ctx)
	case Workspaces:
		return cr.restoreWorkspace(ctx)
	case DataTables:
		return cr.restoreDataTable(ctx)
	case Notifications:
		return cr.restoreNotification(ctx)
	case LexV2Definitions:
		return cr.restoreLexV2Definition(ctx)

	default:
		return fmt.Errorf("%w: %q, the supported types are %s", ErrUnsupportedRestoreType, cr.Element,
			strings.Join(RestoreTypeNames(), ", "))
	}
}

// s3Object splits an s3://bucket/key source. The key is taken as written, not URL-decoded, as the aws CLI does:
// backup keys hold percent-escapes for unsafe characters in object names (safeFileName), which decoding would turn
// back into "/" and the like, and a "%", "?" or "#" in a key is part of it.
func s3Object(source string) (bucket, key string, ok bool) {
	if len(source) < len("s3://") || !strings.EqualFold(source[:len("s3://")], "s3://") {
		return "", "", false
	}
	bucket, key, _ = strings.Cut(source[len("s3://"):], "/")
	return bucket, key, true
}

// siblingSource is another file of the backup cr.Source came from: fileName (a safeFileName) in element's folder,
// beside the folder holding cr.Source. An s3:// source gives an s3:// key, built with "/" whatever the OS.
func (cr *ConnectRestore) siblingSource(element ConnectElement, fileName string) string {
	if bucket, key, ok := s3Object(cr.Source); ok {
		return "s3://" + bucket + "/" + path.Join(path.Dir(path.Dir(key)), string(element), fileName)
	}
	return filepath.Join(filepath.Dir(cr.Source), "..", string(element), fileName)
}

// cleanS3Key cleans an s3:// source's key as aws-sdk-go v1 did when it cleaned the request path (path.Clean of the key
// under "/", then no leading "/", and a trailing "/" kept), so a "//", "." or leading "/" in the source still names the
// object, and a ".." stops at the bucket. v2 sends a key as given. A trailing "/" is kept because v1 put it back after
// cleaning: "prefix/flows/a.json/" asks for that key, normally missing, not for "prefix/flows/a.json". It reports false
// when no object key is left, such as for "", "/" or ".", rather than ask S3 for one.
func cleanS3Key(key string) (string, bool) {
	cleaned := strings.TrimPrefix(path.Clean("/"+key), "/")
	if cleaned == "" {
		return "", false
	}
	if strings.HasSuffix(key, "/") {
		cleaned += "/"
	}
	return cleaned, true
}

// hiddenNumberError is an error with a phone number, or an email address, taken out of its text
type hiddenNumberError struct {
	error
	text string
}

func (e hiddenNumberError) Error() string { return e.text }
func (e hiddenNumberError) Unwrap() error { return e.error }

// phoneDigits is a run of digits long enough to be a phone number's
var phoneDigits = regexp.MustCompile(`[0-9]{5,}`)

// hideNumber is err, from reading a phone number's backup file, source, without the number in its text: the file is
// named for it, so the path and S3's own messages hold it
func hideNumber(source string, err error) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	// Either separator: a Windows path has both, and an s3:// source only "/"
	for _, number := range phoneDigits.FindAllString(source[strings.LastIndexAny(source, `/\`)+1:], -1) {
		text = strings.ReplaceAll(text, number, "(number)")
	}
	return hiddenNumberError{err, text}
}

// hideAddress is err, from reading an email address's backup file, source, without the address in its text, as hideNumber.
// A file renamed to something with no "@" doesn't hold it, and keeps its name.
func hideAddress(source string, err error) error {
	name := strings.TrimSuffix(source[strings.LastIndexAny(source, `/\`)+1:], jsonExtn)
	if err == nil || !strings.Contains(name, "@") {
		return err
	}
	return hiddenNumberError{err, strings.NewReplacer(name, "(address)", url.QueryEscape(name), "(address)").Replace(err.Error())}
}

// sourceError is err, from reading source, with the number or address hidden (hideNumber, hideAddress) when source is a
// phone number's or email address's file: one in the type's folder, or the one being restored, wherever it was copied to
func (cr *ConnectRestore) sourceError(source string, err error) error {
	i := max(strings.LastIndexAny(source, `/\`), 0)
	is := func(element ConnectElement) bool {
		return strings.HasSuffix(source[:i], string(element)) || cr.Element == element && source == cr.Source
	}
	switch {
	case is(PhoneNumbers):
		return hideNumber(source, err)
	case is(EmailAddresses):
		return hideAddress(source, err)
	}
	return err
}

// readSource reads a backup file: an s3:// object, its key cleaned (cleanS3Key), or otherwise a file
func (cr *ConnectRestore) readSource(ctx context.Context, source string) ([]byte, error) {
	data, err := cr.readFile(ctx, source)
	return data, cr.sourceError(source, err)
}

// maxBackupFile is the most of a backup file restore reads: far more than any backup writes, so that a file that isn't
// one's can't fill the memory. Tests make it smaller.
var maxBackupFile int64 = 256 << 20

// readCapped is all of r, which mustn't hold more than maxBackupFile
func readCapped(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBackupFile+1))
	if err == nil && int64(len(data)) > maxBackupFile {
		return nil, fmt.Errorf("it's over %d bytes, more than a backup's file holds", maxBackupFile)
	}
	return data, err
}

func (cr *ConnectRestore) readFile(ctx context.Context, source string) ([]byte, error) {
	if bucket, key, ok := s3Object(source); ok {
		key, ok = cleanS3Key(key)
		if !ok {
			return nil, fmt.Errorf("could not read source %s from S3: no object key", source)
		}
		result, err := cr.s3API().GetObject(ctx, &s3.GetObjectInput{
			Bucket: aws.String(bucket),
			Key:    aws.String(key),
		})
		if err != nil {
			return nil, fmt.Errorf("could not read source %s from S3: %w", source, err)
		}
		data, err := readCapped(result.Body)
		_ = result.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("could not read source %s from S3: %w", source, err)
		}
		return data, nil
	}

	f, err := os.Open(source)
	if err != nil {
		return nil, fmt.Errorf("could not read source from file: %w", err)
	}
	data, err := readCapped(f)
	_ = f.Close()
	if err != nil {
		return nil, fmt.Errorf("could not read source %s from file: %w", source, err)
	}
	return data, nil
}

// readJSON reads a backup file into destination, a pointer to a Connect struct, in the backup format (backupjson.go):
// encoding/json refuses its timestamps, epoch seconds.
func (cr *ConnectRestore) readJSON(ctx context.Context, source string, destination interface{}) error {
	data, err := cr.readSource(ctx, source)
	if err != nil {
		return err
	}
	if err := decodeBackup(data, destination); err != nil {
		return cr.sourceError(source, fmt.Errorf("could not unmarshal json source %s: %w", source, err))
	}
	return nil
}
