package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// backupRules describes every rule (Contact Lens and the other event sources' rules: the event that triggers it, its
// conditions and its actions) and writes each to its own file, named for the rule. ListRules is called without an
// event source or publish status, so it lists every rule, drafts included, whatever its event source.
func (cb ConnectBackup) backupRules(ctx context.Context) error {
	log.Println("Backing up Rules")
	var errs []error
	err := eachPage(ctx, connect.NewListRulesPaginator(cb.Svc, &connect.ListRulesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListRulesOutput) {
		for _, v := range output.RuleSummaryList {
			errs = append(errs, cb.backupRule(ctx, v))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(Rules, wrapf(err, "list rules")))
	}
	return errors.Join(errs...)
}

// backupRule describes one listed rule and writes it
func (cb ConnectBackup) backupRule(ctx context.Context, v types.RuleSummary) error {
	name := aws.ToString(v.Name)
	result, err := cb.Svc.DescribeRule(ctx, &connect.DescribeRuleInput{
		InstanceId: cb.ConnectInstance.Id,
		RuleId:     v.RuleId,
	})
	if err != nil {
		return cb.describeFailed(Rules, err, "describe rule %q", name)
	}
	if result.Rule == nil || result.Rule.Name == nil {
		return cb.done(Rules, fmt.Errorf("describe rule %q: Connect returned no rule", name))
	}
	return cb.done(Rules, wrapf(cb.TheWriter.write(*result.Rule), "write rule %q", name))
}
