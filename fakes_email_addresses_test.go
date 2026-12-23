package connect_backup

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// The fake instance's email addresses' IDs
const (
	testEmailID      = "00000000-0000-0000-0000-0000000000f0"
	testAliasEmailID = "00000000-0000-0000-0000-0000000000f1"
	testOtherEmailID = "00000000-0000-0000-0000-0000000000f2"
)

// testEmailAddresses are the fake instance's email addresses as they're backed up: one with every setting and an alias,
// the alias, and one with nothing but its address
func testEmailAddresses() []emailAddressBackup {
	address := func(id, address string) emailAddressBackup {
		return emailAddressBackup{EmailAddress: aws.String(address), EmailAddressId: aws.String(id),
			EmailAddressArn: aws.String(testInstanceArn + "/email-address/" + id)}
	}
	full := address(testEmailID, "support@example.com")
	full.AliasConfigurations = []types.AliasConfiguration{{EmailAddressId: aws.String(testAliasEmailID)}}
	full.CreateTimestamp = aws.String("2026-01-01T00:00:00Z")
	full.Description = aws.String("example email address description")
	full.DisplayName = aws.String("Example Support")
	full.ModifiedTimestamp = aws.String("2026-01-02T00:00:00Z")
	full.Tags = map[string]string{"team": "example"}
	return []emailAddressBackup{full, address(testAliasEmailID, "help@example.com"),
		address(testOtherEmailID, "sales@example.com")}
}

// checkEmailPage refuses a page size outside 1 to most, an unset one included, as Connect does: most is 100 for
// SearchEmailAddresses and 50 for ListQueueEmailAddresses
func checkEmailPage(n *int32, most int32) error {
	if v := aws.ToInt32(n); v < 1 || v > most {
		return &types.InvalidRequestException{Message: aws.String(fmt.Sprintf("fake: maxResults %d isn't 1 to %d", v, most))}
	}
	return nil
}

// SearchEmailAddresses lists the addresses one to a page, so the backup must follow NextToken to get them all
func (f *fakeConnect) SearchEmailAddresses(_ context.Context, in *connect.SearchEmailAddressesInput, _ ...func(*connect.Options)) (*connect.SearchEmailAddressesOutput, error) {
	if err := f.errs["SearchEmailAddresses"]; err != nil {
		return nil, err
	}
	if err := checkEmailPage(in.MaxResults, 100); err != nil {
		return nil, err
	}
	if f.noEmailAddresses {
		return &connect.SearchEmailAddressesOutput{}, nil
	}
	var pages [][]types.EmailAddressMetadata
	for _, a := range testEmailAddresses() {
		pages = append(pages, []types.EmailAddressMetadata{{AliasConfigurations: a.AliasConfigurations,
			Description: a.Description, DisplayName: a.DisplayName, EmailAddress: a.EmailAddress,
			EmailAddressArn: a.EmailAddressArn, EmailAddressId: a.EmailAddressId}})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.SearchEmailAddressesOutput{EmailAddresses: page, NextToken: next}, nil
}

func (f *fakeConnect) DescribeEmailAddress(_ context.Context, in *connect.DescribeEmailAddressInput, _ ...func(*connect.Options)) (*connect.DescribeEmailAddressOutput, error) {
	if err := f.errs["DescribeEmailAddress"]; err != nil {
		return nil, err
	}
	if f.noEmailAddressInAnswer {
		return &connect.DescribeEmailAddressOutput{}, nil
	}
	for _, a := range testEmailAddresses() {
		if aws.ToString(a.EmailAddressId) == aws.ToString(in.EmailAddressId) {
			return &connect.DescribeEmailAddressOutput{AliasConfigurations: a.AliasConfigurations,
				CreateTimestamp: a.CreateTimestamp, Description: a.Description, DisplayName: a.DisplayName,
				EmailAddress: a.EmailAddress, EmailAddressArn: a.EmailAddressArn, EmailAddressId: a.EmailAddressId,
				ModifiedTimestamp: a.ModifiedTimestamp, Tags: a.Tags}, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such email address")}
}

// testQueueEmailAddressPages are the queue's email addresses, its default outbound one and one more, in two pages
func testQueueEmailAddressPages() [][]types.EmailAddressSummary {
	all := testEmailAddresses()
	return [][]types.EmailAddressSummary{
		{{Arn: all[0].EmailAddressArn, Id: all[0].EmailAddressId, IsDefaultOutboundEmail: true}},
		{{Arn: all[2].EmailAddressArn, Id: all[2].EmailAddressId}},
	}
}

func (f *fakeConnect) ListQueueEmailAddresses(_ context.Context, in *connect.ListQueueEmailAddressesInput, _ ...func(*connect.Options)) (*connect.ListQueueEmailAddressesOutput, error) {
	if err := f.errs["ListQueueEmailAddresses"]; err != nil {
		return nil, err
	}
	if err := checkEmailPage(in.MaxResults, 50); err != nil {
		return nil, err
	}
	page, next, err := pageOf(testQueueEmailAddressPages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListQueueEmailAddressesOutput{EmailAddressMetadataList: page, NextToken: next}, nil
}
