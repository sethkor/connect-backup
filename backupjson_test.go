package connect_backup

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// formatCase is a value as the backup format writes it. The want strings are what aws-sdk-go v1's jsonutil wrote for
// the same values (https://github.com/sethkor/connect-backup/pull/96 checked them against it): they pin the format.
type formatCase struct {
	name  string
	value interface{}
	want  string
}

func formatCases() []formatCase {
	return []formatCase{
		{
			name: "user",
			value: types.User{
				Arn: aws.String(testInstanceArn + "/agent/" + testUserID),
				Id:  aws.String(testUserID),
				IdentityInfo: &types.UserIdentityInfo{
					Email:     aws.String("a&b<c>@example.com"),
					FirstName: aws.String("Zoë"),
					LastName:  aws.String("O\"Brien\\\n\t\x01"),
				},
				LastModifiedTime: aws.Time(time.Unix(1700000000, 123000000).UTC()),
				PhoneConfig: &types.UserPhoneConfig{
					AfterContactWorkTimeLimit: 0,
					AutoAccept:                false,
					PhoneType:                 types.PhoneTypeSoftPhone,
				},
				RoutingProfileId:   aws.String(testProfileID),
				SecurityProfileIds: []string{"b", "a"},
				Tags:               map[string]string{"z": "1", "a": "<&>"},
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
			value: types.HoursOfOperation{
				Config: []types.HoursOfOperationConfig{{
					Day:       types.HoursOfOperationDaysMonday,
					EndTime:   &types.HoursOfOperationTimeSlice{Hours: aws.Int32(17), Minutes: aws.Int32(0)},
					StartTime: &types.HoursOfOperationTimeSlice{Hours: aws.Int32(9), Minutes: aws.Int32(30)},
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
			value: types.Queue{
				LastModifiedTime:     aws.Time(time.Unix(1700000000, 500000000).UTC()),
				MaxContacts:          aws.Int32(10),
				Name:                 aws.String("Été"),
				OutboundCallerConfig: &types.OutboundCallerConfig{OutboundCallerIdName: aws.String("Example")},
				QueueId:              aws.String(testQueueID),
				Status:               types.QueueStatusEnabled,
				Tags:                 map[string]string{},
			},
			want: `{"LastModifiedTime":1700000000.5,"MaxContacts":10,"Name":"Été",` +
				`"OutboundCallerConfig":{"OutboundCallerIdName":"Example"},"QueueId":"` + testQueueID + `",` +
				`"Status":"ENABLED","Tags":{}}`,
		},
		{
			name: "routing profile",
			value: types.RoutingProfile{
				AssociatedQueueIds:     []string{},
				DefaultOutboundQueueId: aws.String(testQueueID),
				IsDefault:              false,
				MediaConcurrencies: []types.MediaConcurrency{{
					Channel:     types.ChannelVoice,
					Concurrency: aws.Int32(1),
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
			value: []types.RoutingProfileQueueConfigSummary{{
				Channel:   types.ChannelChat,
				Delay:     5,
				Priority:  aws.Int32(2),
				QueueId:   aws.String(testQueueID),
				QueueName: aws.String("example-queue"),
			}},
			want: `[{"Channel":"CHAT","Delay":5,"Priority":2,"QueueId":"` + testQueueID + `","QueueName":"example-queue"}]`,
		},
		{
			name:  "lambdas",
			value: lambdaStrings{"arn:aws:lambda:us-east-1:000000000000:function:a", "b"},
			want:  `["arn:aws:lambda:us-east-1:000000000000:function:a","b"]`,
		},
		{
			name:  "empty list",
			value: []types.Attribute{},
			want:  `[]`,
		},
	}
}

// TestBackupFormatPinned checks encodeBackup writes each value as pinned, byte for byte
func TestBackupFormatPinned(t *testing.T) {
	for _, tt := range formatCases() {
		t.Run(tt.name, func(t *testing.T) {
			got, err := encodeBackup(tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("encodeBackup:\ngot:  %s\nwant: %s", got, tt.want)
			}
		})
	}
}

// TestBackupFormatRoundTrip reads each pinned file back into the value it was written from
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
		})
	}
}

// TestBackupFormatTimestamps covers timestamps: written to the millisecond, read from epoch seconds or ISO 8601
func TestBackupFormatTimestamps(t *testing.T) {
	q := types.Queue{LastModifiedTime: aws.Time(time.Unix(1700000000, 999999999).In(time.FixedZone("AEST", 10*3600)))}
	got, err := encodeBackup(q)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"LastModifiedTime":1700000000.999}`; string(got) != want {
		t.Errorf("encodeBackup = %s, want %s", got, want)
	}

	for _, in := range []string{`{"LastModifiedTime":1700000000.999}`, `{"LastModifiedTime":"2023-11-14T22:13:20.999Z"}`} {
		var back types.Queue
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
	var q types.Queue
	if err := decodeBackup([]byte(`{"Name":"q","NotAMember":{"x":[1]},"Description":null}`), &q); err != nil {
		t.Fatal(err)
	}
	if aws.ToString(q.Name) != "q" || q.Description != nil {
		t.Errorf("decodeBackup = %#v", q)
	}

	for _, in := range []string{``, `{"Name":1}`, `{"MaxContacts":"1"}`, `{"MaxContacts":1.5}`, `{"MaxContacts":4294967296}`, `[]`, `{`} {
		var q types.Queue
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
			ConnectSvc:        fake,
		}
		if err := cr.Restore(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(fake.calls) != 2 {
			t.Fatalf("calls = %s, want UpdateContactFlowContent and TagResource", describeCalls(fake.calls))
		}
		in, ok := fake.calls[0].(*connect.UpdateContactFlowContentInput)
		if !ok {
			t.Fatalf("call = %#v, want UpdateContactFlowContent", fake.calls[0])
		}
		if aws.ToString(in.ContactFlowId) != testFlowID || aws.ToString(in.Content) != testFlowContent {
			t.Errorf("UpdateContactFlowContent = %#v", in)
		}
		tags := &connect.TagResourceInput{ResourceArn: aws.String(testInstanceArn + "/contact-flow/" + testFlowID),
			Tags: testRestoredTags()}
		if !reflect.DeepEqual(fake.calls[1], tags) {
			t.Errorf("call 1 = %s, want %s", describeCalls(fake.calls[1:]), describeCalls([]interface{}{tags}))
		}
	})

	t.Run("user", func(t *testing.T) {
		fake := &fakeConnect{}
		cr := ConnectRestore{
			ConnectInstanceId: aws.String(testInstanceID),
			Source:            filepath.Join(instance, string(Users), "example.user.json"),
			Element:           Users,
			ConnectSvc:        fake,
		}
		if err := cr.Restore(context.Background()); err != nil {
			t.Fatal(err)
		}
		// The five updates, then the proficiencies, which the fake's user has, so their levels are updated
		if len(fake.calls) != 6 {
			t.Fatalf("calls = %d, want 6: %#v", len(fake.calls), fake.calls)
		}
		if _, ok := fake.calls[4].(*connect.UpdateUserHierarchyInput); !ok {
			t.Errorf("call 4 = %#v, want UpdateUserHierarchy", fake.calls[4])
		}
		if _, ok := fake.calls[5].(*connect.UpdateUserProficienciesInput); !ok {
			t.Errorf("call 5 = %#v, want UpdateUserProficiencies", fake.calls[5])
		}
		identity, ok := fake.calls[0].(*connect.UpdateUserIdentityInfoInput)
		if !ok || aws.ToString(identity.UserId) != testUserID || aws.ToString(identity.IdentityInfo.LastName) != "User" {
			t.Errorf("call 0 = %#v, want UpdateUserIdentityInfo for the user", fake.calls[0])
		}
		security, ok := fake.calls[1].(*connect.UpdateUserSecurityProfilesInput)
		if !ok {
			t.Fatalf("call 1 = %#v, want UpdateUserSecurityProfiles", fake.calls[1])
		}
		if got := security.SecurityProfileIds; len(got) != 1 || got[0] != testSecProfileID {
			t.Errorf("SecurityProfileIds = %q, want [%q]", got, testSecProfileID)
		}
		routing, ok := fake.calls[3].(*connect.UpdateUserRoutingProfileInput)
		if !ok || aws.ToString(routing.RoutingProfileId) != testProfileID {
			t.Errorf("call 3 = %#v, want the routing profile", fake.calls[3])
		}
	})

	t.Run("routing profile", func(t *testing.T) {
		fake := &fakeConnect{}
		cr := ConnectRestore{
			ConnectInstanceId: aws.String(testInstanceID),
			Source:            filepath.Join(instance, string(RoutingProfiles), "example-routing-profile.json"),
			Element:           RoutingProfiles,
			ConnectSvc:        fake,
		}
		if err := cr.Restore(context.Background()); err != nil {
			t.Fatal(err)
		}
		// Name, concurrency, default outbound queue, the queue from routing-profile-queues/, which the fake's profile
		// has, so it's updated, then the agent availability timer. Its manual assignment queue is one the fake's profile
		// has too, so it isn't associated.
		if len(fake.calls) != 5 {
			t.Fatalf("calls = %d, want 5: %#v", len(fake.calls), fake.calls)
		}
		if _, ok := fake.calls[4].(*connect.UpdateRoutingProfileAgentAvailabilityTimerInput); !ok {
			t.Errorf("call 4 = %#v, want UpdateRoutingProfileAgentAvailabilityTimer", fake.calls[4])
		}
		name, ok := fake.calls[0].(*connect.UpdateRoutingProfileNameInput)
		if !ok || aws.ToString(name.Name) != "example-routing-profile" {
			t.Errorf("call 0 = %#v, want UpdateRoutingProfileName", fake.calls[0])
		}
		queues, ok := fake.calls[3].(*connect.UpdateRoutingProfileQueuesInput)
		if !ok || len(queues.QueueConfigs) != 1 {
			t.Fatalf("call 3 = %#v, want UpdateRoutingProfileQueues with one queue", fake.calls[3])
		}
		qc := queues.QueueConfigs[0]
		if aws.ToString(qc.QueueReference.QueueId) != testQueueID || qc.QueueReference.Channel != types.ChannelVoice ||
			aws.ToInt32(qc.Delay) != 0 || aws.ToInt32(qc.Priority) != 1 {
			t.Errorf("queue config = %#v", qc)
		}
	})
}
