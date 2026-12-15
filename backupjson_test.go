package connect_backup

import (
	"bytes"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/private/protocol/json/jsonutil"
	"github.com/aws/aws-sdk-go/service/connect"
)

// formatCase is a value as the backup format writes it. The want strings are what aws-sdk-go v1's jsonutil wrote for
// these values, and stay the same when the SDK changes: they pin the format.
type formatCase struct {
	name  string
	value interface{}
	want  string
}

func formatCases() []formatCase {
	return []formatCase{
		{
			name: "user",
			value: connect.User{
				Arn: aws.String(testInstanceArn + "/agent/" + testUserID),
				Id:  aws.String(testUserID),
				IdentityInfo: &connect.UserIdentityInfo{
					Email:     aws.String("a&b<c>@example.com"),
					FirstName: aws.String("Zoë"),
					LastName:  aws.String("O\"Brien\\\n\t\x01"),
				},
				LastModifiedTime: aws.Time(time.Unix(1700000000, 123000000).UTC()),
				PhoneConfig: &connect.UserPhoneConfig{
					AfterContactWorkTimeLimit: aws.Int64(0),
					AutoAccept:                aws.Bool(false),
					PhoneType:                 aws.String(connect.PhoneTypeSoftPhone),
				},
				RoutingProfileId:   aws.String(testProfileID),
				SecurityProfileIds: []*string{aws.String("b"), aws.String("a")},
				Tags:               map[string]*string{"z": aws.String("1"), "a": aws.String("<&>")},
				Username:           aws.String("example.user"),
			},
			want: `{"Arn":"` + testInstanceArn + `/agent/` + testUserID + `","Id":"` + testUserID + `",` +
				`"IdentityInfo":{"Email":"a&b<c>@example.com","FirstName":"Zoë","LastName":"O\"Brien\\\n\t\u0001"},` +
				`"LastModifiedTime":1700000000.123,` +
				`"PhoneConfig":{"AfterContactWorkTimeLimit":0,"AutoAccept":false,"PhoneType":"SOFT_PHONE"},` +
				`"RoutingProfileId":"` + testProfileID + `","SecurityProfileIds":["b","a"],"Tags":{"a":"<&>","z":"1"},` +
				`"Username":"example.user"}`,
		},
		{
			name: "hours of operation",
			value: connect.HoursOfOperation{
				Config: []*connect.HoursOfOperationConfig{{
					Day:       aws.String(connect.HoursOfOperationDaysMonday),
					EndTime:   &connect.HoursOfOperationTimeSlice{Hours: aws.Int64(17), Minutes: aws.Int64(0)},
					StartTime: &connect.HoursOfOperationTimeSlice{Hours: aws.Int64(9), Minutes: aws.Int64(30)},
				}},
				HoursOfOperationId: aws.String(testHoursID),
				LastModifiedTime:   aws.Time(time.Unix(1700000000, 0).UTC()),
				Name:               aws.String("example-hours"),
				TimeZone:           aws.String("America/New_York"),
			},
			want: `{"Config":[{"Day":"MONDAY","EndTime":{"Hours":17,"Minutes":0},"StartTime":{"Hours":9,"Minutes":30}}],` +
				`"HoursOfOperationId":"` + testHoursID + `","LastModifiedTime":1700000000,"Name":"example-hours",` +
				`"TimeZone":"America/New_York"}`,
		},
		{
			name: "queue",
			value: connect.Queue{
				LastModifiedTime:     aws.Time(time.Unix(1700000000, 500000000).UTC()),
				MaxContacts:          aws.Int64(10),
				Name:                 aws.String("Été"),
				OutboundCallerConfig: &connect.OutboundCallerConfig{OutboundCallerIdName: aws.String("Example")},
				QueueId:              aws.String(testQueueID),
				Status:               aws.String(connect.QueueStatusEnabled),
				Tags:                 map[string]*string{},
			},
			want: `{"LastModifiedTime":1700000000.5,"MaxContacts":10,"Name":"Été",` +
				`"OutboundCallerConfig":{"OutboundCallerIdName":"Example"},"QueueId":"` + testQueueID + `",` +
				`"Status":"ENABLED","Tags":{}}`,
		},
		{
			name: "routing profile",
			value: connect.RoutingProfile{
				AssociatedQueueIds:     []*string{},
				DefaultOutboundQueueId: aws.String(testQueueID),
				IsDefault:              aws.Bool(false),
				MediaConcurrencies: []*connect.MediaConcurrency{{
					Channel:     aws.String(connect.ChannelVoice),
					Concurrency: aws.Int64(1),
				}},
				Name:                     aws.String("example-routing-profile"),
				NumberOfAssociatedQueues: aws.Int64(0),
				RoutingProfileId:         aws.String(testProfileID),
			},
			want: `{"AssociatedQueueIds":[],"DefaultOutboundQueueId":"` + testQueueID + `","IsDefault":false,` +
				`"MediaConcurrencies":[{"Channel":"VOICE","Concurrency":1}],"Name":"example-routing-profile",` +
				`"NumberOfAssociatedQueues":0,"RoutingProfileId":"` + testProfileID + `"}`,
		},
		{
			name: "routing profile queues",
			value: []*connect.RoutingProfileQueueConfigSummary{{
				Channel:   aws.String(connect.ChannelChat),
				Delay:     aws.Int64(5),
				Priority:  aws.Int64(2),
				QueueId:   aws.String(testQueueID),
				QueueName: aws.String("example-queue"),
			}},
			want: `[{"Channel":"CHAT","Delay":5,"Priority":2,"QueueId":"` + testQueueID + `","QueueName":"example-queue"}]`,
		},
		{
			name:  "lambdas",
			value: lambdaStrings{aws.String("arn:aws:lambda:us-east-1:000000000000:function:a"), aws.String("b")},
			want:  `["arn:aws:lambda:us-east-1:000000000000:function:a","b"]`,
		},
		{
			name:  "empty list",
			value: []*connect.Attribute{},
			want:  `[]`,
		},
	}
}

// TestBackupFormatMatchesJsonutil checks encodeBackup writes what jsonutil wrote, byte for byte
func TestBackupFormatMatchesJsonutil(t *testing.T) {
	for _, tt := range formatCases() {
		t.Run(tt.name, func(t *testing.T) {
			got, err := encodeBackup(tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("encodeBackup:\ngot:  %s\nwant: %s", got, tt.want)
			}
			old, err := jsonutil.BuildJSON(tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, old) {
				t.Errorf("encodeBackup differs from jsonutil:\ngot:      %s\njsonutil: %s", got, old)
			}
		})
	}
}

// TestBackupFormatRoundTrip reads each pinned file back into the value it was written from, and checks jsonutil reads
// a struct the same way
func TestBackupFormatRoundTrip(t *testing.T) {
	for _, tt := range formatCases() {
		t.Run(tt.name, func(t *testing.T) {
			got := reflect.New(reflect.TypeOf(tt.value))
			if err := decodeBackup([]byte(tt.want), got.Interface()); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Elem().Interface(), tt.value) {
				t.Errorf("decodeBackup:\ngot:  %#v\nwant: %#v", got.Elem().Interface(), tt.value)
			}
			if reflect.TypeOf(tt.value).Kind() != reflect.Struct {
				return // jsonutil can't fill a top-level list
			}
			old := reflect.New(reflect.TypeOf(tt.value))
			if err := jsonutil.UnmarshalJSON(old.Interface(), strings.NewReader(tt.want)); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Interface(), old.Interface()) {
				t.Errorf("decodeBackup differs from jsonutil:\ngot:      %#v\njsonutil: %#v", got.Elem().Interface(), old.Elem().Interface())
			}
		})
	}
}

// TestBackupFormatTimestamps covers timestamps: written to the millisecond, read from epoch seconds or ISO 8601
func TestBackupFormatTimestamps(t *testing.T) {
	q := connect.Queue{LastModifiedTime: aws.Time(time.Unix(1700000000, 999999999).In(time.FixedZone("AEST", 10*3600)))}
	got, err := encodeBackup(q)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"LastModifiedTime":1700000000.999}`; string(got) != want {
		t.Errorf("encodeBackup = %s, want %s", got, want)
	}

	for _, in := range []string{`{"LastModifiedTime":1700000000.999}`, `{"LastModifiedTime":"2023-11-14T22:13:20.999Z"}`} {
		var back connect.Queue
		if err := decodeBackup([]byte(in), &back); err != nil {
			t.Fatal(err)
		}
		if want := time.Unix(1700000000, 999000000); back.LastModifiedTime == nil || !back.LastModifiedTime.Equal(want) {
			t.Errorf("decodeBackup(%s).LastModifiedTime = %v, want %v", in, back.LastModifiedTime, want)
		}
	}
}

// TestBackupFormatDecodeLeniency: members a file has that the type doesn't are ignored, a null is unset, and an empty
// or mistyped file is an error
func TestBackupFormatDecodeLeniency(t *testing.T) {
	var q connect.Queue
	if err := decodeBackup([]byte(`{"Name":"q","NotAMember":{"x":[1]},"Description":null}`), &q); err != nil {
		t.Fatal(err)
	}
	if aws.StringValue(q.Name) != "q" || q.Description != nil {
		t.Errorf("decodeBackup = %#v", q)
	}

	for _, in := range []string{``, `{"Name":1}`, `{"MaxContacts":"1"}`, `[]`, `{`} {
		var q connect.Queue
		if err := decodeBackup([]byte(in), &q); err == nil {
			t.Errorf("decodeBackup(%q) = nil, want an error", in)
		}
	}
}

// TestRestoreGoldenFiles restores the backup in testdata/golden as it's checked in, so files written by the versions
// before the format was pinned keep restoring
func TestRestoreGoldenFiles(t *testing.T) {
	instance := filepath.Join(goldenDir, testInstanceID)

	t.Run("flow", func(t *testing.T) {
		fake := &fakeConnect{}
		cr := ConnectRestore{
			ConnectInstanceId: aws.String(testInstanceID),
			Source:            filepath.Join(instance, string(Flows), "example-flow.json"),
			Element:           Flows,
			connectSvc:        fake,
		}
		if err := cr.Restore(); err != nil {
			t.Fatal(err)
		}
		if len(fake.calls) != 1 {
			t.Fatalf("calls = %#v, want one UpdateContactFlowContent", fake.calls)
		}
		in, ok := fake.calls[0].(*connect.UpdateContactFlowContentInput)
		if !ok {
			t.Fatalf("call = %#v, want UpdateContactFlowContent", fake.calls[0])
		}
		if aws.StringValue(in.ContactFlowId) != testFlowID || aws.StringValue(in.Content) != testFlowContent {
			t.Errorf("UpdateContactFlowContent = %#v", in)
		}
	})

	t.Run("user", func(t *testing.T) {
		fake := &fakeConnect{}
		cr := ConnectRestore{
			ConnectInstanceId: aws.String(testInstanceID),
			Source:            filepath.Join(instance, string(Users), "example.user.json"),
			Element:           Users,
			connectSvc:        fake,
		}
		if err := cr.Restore(); err != nil {
			t.Fatal(err)
		}
		if len(fake.calls) != 4 {
			t.Fatalf("calls = %d, want 4: %#v", len(fake.calls), fake.calls)
		}
		identity, ok := fake.calls[0].(*connect.UpdateUserIdentityInfoInput)
		if !ok || aws.StringValue(identity.UserId) != testUserID || aws.StringValue(identity.IdentityInfo.LastName) != "User" {
			t.Errorf("call 0 = %#v, want UpdateUserIdentityInfo for the user", fake.calls[0])
		}
		security, ok := fake.calls[1].(*connect.UpdateUserSecurityProfilesInput)
		if !ok {
			t.Fatalf("call 1 = %#v, want UpdateUserSecurityProfiles", fake.calls[1])
		}
		if got := aws.StringValueSlice(security.SecurityProfileIds); len(got) != 1 || got[0] != testSecProfileID {
			t.Errorf("SecurityProfileIds = %q, want [%q]", got, testSecProfileID)
		}
		routing, ok := fake.calls[3].(*connect.UpdateUserRoutingProfileInput)
		if !ok || aws.StringValue(routing.RoutingProfileId) != testProfileID {
			t.Errorf("call 3 = %#v, want the routing profile", fake.calls[3])
		}
	})

	t.Run("routing profile", func(t *testing.T) {
		fake := &fakeConnect{}
		cr := ConnectRestore{
			ConnectInstanceId: aws.String(testInstanceID),
			Source:            filepath.Join(instance, string(RoutingProfiles), "example-routing-profile.json"),
			Element:           RoutingProfiles,
			connectSvc:        fake,
		}
		if err := cr.Restore(); err != nil {
			t.Fatal(err)
		}
		// Name, concurrency, default outbound queue, then the queues from routing-profile-queues/: associate, update
		if len(fake.calls) != 5 {
			t.Fatalf("calls = %d, want 5: %#v", len(fake.calls), fake.calls)
		}
		name, ok := fake.calls[0].(*connect.UpdateRoutingProfileNameInput)
		if !ok || aws.StringValue(name.Name) != "example-routing-profile" {
			t.Errorf("call 0 = %#v, want UpdateRoutingProfileName", fake.calls[0])
		}
		queues, ok := fake.calls[4].(*connect.UpdateRoutingProfileQueuesInput)
		if !ok || len(queues.QueueConfigs) != 1 {
			t.Fatalf("call 4 = %#v, want UpdateRoutingProfileQueues with one queue", fake.calls[4])
		}
		qc := queues.QueueConfigs[0]
		if aws.StringValue(qc.QueueReference.QueueId) != testQueueID || aws.StringValue(qc.QueueReference.Channel) != connect.ChannelVoice ||
			aws.Int64Value(qc.Delay) != 0 || aws.Int64Value(qc.Priority) != 1 {
			t.Errorf("queue config = %#v", qc)
		}
	})
}
