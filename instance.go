package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

func (cb ConnectBackup) backupLambdas(ctx context.Context) error {
	cb.start(Lambdas, "Lambdas")

	var allOutputs lambdaStrings
	err := eachPage(ctx, connect.NewListLambdaFunctionsPaginator(cb.Svc, &connect.ListLambdaFunctionsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListLambdaFunctionsOutput) {

		allOutputs = append(allOutputs, output.LambdaFunctions...)
	})

	if err != nil {
		return cb.done(Lambdas, wrapf(err, "list lambda functions"))
	}
	return cb.done(Lambdas, wrapf(cb.TheWriter.write(allOutputs), "write lambda functions"))
}

func (cb ConnectBackup) backupLex(ctx context.Context) error {
	cb.start(LexBots, "Lex Bots")

	// ListLexBots returns Lex V1 bots only
	var allOutputs []types.LexBot
	errV1 := eachPage(ctx, connect.NewListLexBotsPaginator(cb.Svc, &connect.ListLexBotsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListLexBotsOutput) {

		allOutputs = append(allOutputs, output.LexBots...)
	})
	if errV1 == nil {
		errV1 = wrapf(cb.TheWriter.write(allOutputs), "write lex bots")
	} else {
		errV1 = wrapf(errV1, "list lex bots")
	}
	errV1 = cb.done(LexBots, errV1)

	// Lex V2 bots come only from ListBots with LexVersion V2. A failure here (an IAM role without connect:ListBots,
	// say) doesn't stop the V1 bots being written: both errors are returned. When Lex doesn't give a bot's names
	// (nameLexV2Bots), the file is counted as failed, and written without them only where there's no file yet
	// (writeItem).
	v2Outputs, errV2 := cb.listLexV2Bots(ctx)
	if errV2 == nil {
		named, namesErr := cb.nameLexV2Bots(ctx, v2Outputs)
		errV2 = errors.Join(namesErr, wrapf(cb.writeItem(named, namesErr == nil), "write lex v2 bots"))
	} else {
		errV2 = wrapf(errV2, "list lex v2 bots")
	}
	errV2 = cb.done(LexV2Bots, errV2)

	return errors.Join(errV1, errV2)
}

// listLexV2Bots lists the aliases of Lex V2 bots associated with the instance
func (cb ConnectBackup) listLexV2Bots(ctx context.Context) ([]types.LexV2Bot, error) {
	var bots []types.LexV2Bot
	err := eachPage(ctx, connect.NewListBotsPaginator(cb.Svc, &connect.ListBotsInput{
		InstanceId: cb.ConnectInstance.Id,
		LexVersion: types.LexVersionV2,
	}), func(output *connect.ListBotsOutput) {
		for _, v := range output.LexBots {
			if v.LexV2Bot != nil {
				bots = append(bots, *v.LexV2Bot)
			}
		}
	})
	return bots, err
}

func (cb ConnectBackup) backupInstance(ctx context.Context) error {
	cb.start(Instance, "Instance")

	result, err := cb.Svc.DescribeInstance(ctx, &connect.DescribeInstanceInput{
		InstanceId: cb.ConnectInstance.Id,
	})

	if err == nil && result.Instance == nil {
		err = errors.New("no instance in the answer")
	}
	if err != nil {
		return cb.done(Instance, wrapf(err, "describe instance"))
	}

	return cb.done(Instance, wrapf(cb.TheWriter.write(*result.Instance), "write instance"))
}

func (cb ConnectBackup) backupInstanceAttributes(ctx context.Context) error {
	cb.start(Attributes, "Instance Attributes")

	var allOutputs []types.Attribute
	err := eachPage(ctx, connect.NewListInstanceAttributesPaginator(cb.Svc, &connect.ListInstanceAttributesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListInstanceAttributesOutput) {
		//
		allOutputs = append(allOutputs, output.Attributes...)

	})

	if err != nil {
		return cb.done(Attributes, wrapf(err, "list instance attributes"))
	}

	return cb.done(Attributes, wrapf(cb.TheWriter.write(allOutputs), "write instance attributes"))
}

// associationRestoreRef is the Lambda function ARN, Lex V2 alias ARN or Lex V1 bot name a restore associates for a
// backed-up one. Functions and bots belong to the account and Region, not the instance, and restore works only in the
// instance the backup came from (readCommonList checks common/instance.json), so it's the one the backup holds: unlike
// the other types, which restore by name into another instance (remap.go), these replace the instance's own settings
// wholesale, so another instance's are refused. Every association restore asks here, so one place changes if they're
// mapped to another account or Region later.
func (cr *ConnectRestore) associationRestoreRef(backedUp *string) *string {
	return backedUp
}

// errAlreadyDone reports whether err is Connect saying an association is already there (for an associate) or already
// gone (for a disassociate, wantGone): the state the restore wants, so not a failure
func errAlreadyDone(err error, wantGone bool) bool {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.ErrorCode() {
	case (&types.ResourceConflictException{}).ErrorCode(), (&types.DuplicateResourceException{}).ErrorCode():
		return !wantGone
	case (&types.ResourceNotFoundException{}).ErrorCode():
		return wantGone
	}
	return false
}

// restoreAssociations gives the instance the backed-up associations of one kind (what, as "Lambda function"), matched
// by key: it associates each backed-up one Connect doesn't list. Each listed one the backup doesn't hold (an extra,
// added since the backup) is kept, and logged, unless cr.RemoveExtras (restore --remove-extras) is set: then it's
// disassociated, after the associations, so the instance ends exactly as backed up. One that fails is logged and the
// rest still go ahead; every failure is returned. An associate Connect answers with a conflict is there already only if
// list, which lists the instance's again, now has it: a conflict may as well be another change under way. No extra is
// disassociated after an errNotAdded, which would leave a traffic distribution group with fewer agents than either.
func restoreAssociations[T any](cr *ConnectRestore, what string, backedUp, current []T, list func() ([]T, error),
	key func(T) string, associate, disassociate func(T) error) error {
	have := map[string]bool{}
	for _, c := range current {
		have[key(c)] = true
	}
	want := map[string]bool{}
	var errs []error
	for _, b := range backedUp {
		k := key(b)
		want[k] = true
		if have[k] {
			continue
		}
		cr.progressf("Associating %s %s", what, k)
		err := associate(b)
		var conflict *types.ResourceConflictException
		if errors.As(err, &conflict) {
			now, listErr := list()
			if listErr != nil {
				err = errors.Join(err, fmt.Errorf("could not check whether it's there already: %w", listErr))
			} else if slices.ContainsFunc(now, func(c T) bool { return key(c) == k }) {
				err = nil
			}
		} else if errAlreadyDone(err, false) {
			err = nil
		}
		if err != nil {
			log.Printf("Warning: could not associate %s %s: %v", what, k, err)
			errs = append(errs, fmt.Errorf("could not associate %s %s: %w", what, k, err))
		}
	}
	if err := errors.Join(errs...); errors.Is(err, errNotAdded) {
		return err
	}
	for _, c := range current {
		k := key(c)
		if want[k] {
			continue
		}
		if !cr.RemoveExtras {
			log.Printf("Kept %s %s: the backup doesn't hold it (--remove-extras would disassociate it)", what, k)
			continue
		}
		cr.progressf("Disassociating %s %s: the backup doesn't hold it", what, k)
		if err := disassociate(c); err != nil && !errAlreadyDone(err, true) {
			log.Printf("Warning: could not disassociate %s %s: %v", what, k, err)
			errs = append(errs, fmt.Errorf("could not disassociate %s %s: %w", what, k, err))
		}
	}
	return errors.Join(errs...)
}

// refuseCreate refuses restore --create for an instance-wide type (lambdas, Lex bots, attributes, the integration
// config): there's nothing to make a copy of
func (cr *ConnectRestore) refuseCreate() error {
	if cr.NewName != "" {
		return fmt.Errorf("--create doesn't apply to %s: they're the instance's own settings, restored in place", cr.Element)
	}
	return nil
}

// readCommonList reads an instance-wide backup file, a list, into list. The source must be named as the backup names
// the type's file, common/<type>.json: an empty list is a valid backup, and restoring one from another type's file
// (lex-bots.json for lex-v2-bots, say) would associate the wrong things, or with --remove-extras disassociate
// everything. The backup must be the instance's own (checkBackupInstance), and a file that isn't a list, or is null,
// is refused too. All of this is checked before any call.
func readCommonList[T any](ctx context.Context, cr *ConnectRestore, list *[]T) error {
	return readCommonFile(ctx, cr, list, true)
}

// readCommonFile is readCommonList, checking the backup is the instance's own only with ownOnly: the integration
// config types (instance_integrations.go) restore into any instance
func readCommonFile[T any](ctx context.Context, cr *ConnectRestore, list *[]T, ownOnly bool) error {
	if err := cr.refuseCreate(); err != nil {
		return err
	}
	// The base name, whether the source is a file or an s3:// key (filepath.Base splits at "/" on every OS)
	if want := string(cr.Element) + jsonExtn; filepath.Base(cr.Source) != want {
		return fmt.Errorf("%s source %s isn't a %s file: give the backup's common/%s", cr.Element, cr.Source, want, want)
	}
	if ownOnly {
		if err := cr.checkBackupInstance(ctx); err != nil {
			return err
		}
	}
	if err := cr.readJSON(ctx, cr.Source, list); err != nil {
		return err
	}
	if *list == nil {
		return fmt.Errorf("%s source %s holds null, not a list: give the backup's common/%s.json", cr.Element, cr.Source,
			cr.Element)
	}
	return nil
}

// checkBackupInstance refuses to restore an instance-wide file into an instance other than the one backed up: the
// files hold no instance ID and nothing in them is matched by ID, so another instance's backup would replace this
// instance's functions, bots and attributes with that one's. The backed-up instance is the Id in common/instance.json,
// beside the source; a backup without one is refused too.
func (cr *ConnectRestore) checkBackupInstance(ctx context.Context) error {
	source := cr.siblingSource(common, string(Instance)+jsonExtn)
	var backedUp types.Instance
	if err := cr.readJSON(ctx, source, &backedUp); err != nil {
		return fmt.Errorf("%s: can't tell which instance %s was backed up from (%w): restore from a whole backup's "+
			"common/ folder", cr.Element, cr.Source, err)
	}
	if got, want := aws.ToString(backedUp.Id), aws.ToString(cr.ConnectInstanceId); got == "" || got != want {
		return fmt.Errorf("%s: %s was backed up from instance %q, not %s: restoring it here would replace this "+
			"instance's with that one's (the instance's own settings are restored only into the instance backed up)",
			cr.Element, cr.Source, got, want)
	}
	return nil
}

// restoreLambdas makes the instance's Lambda functions exactly common/lambdas.json's
func (cr *ConnectRestore) restoreLambdas(ctx context.Context) error {
	var backedUp []string
	if err := readCommonList(ctx, cr, &backedUp); err != nil {
		return err
	}
	for i, f := range backedUp {
		if f == "" {
			return fmt.Errorf("lambdas source %s: function %d has no ARN", cr.Source, i)
		}
		backedUp[i] = aws.ToString(cr.associationRestoreRef(aws.String(f)))
	}
	svc := cr.connectAPI()
	list := func() ([]string, error) {
		var all []string
		err := eachPage(ctx, connect.NewListLambdaFunctionsPaginator(svc, &connect.ListLambdaFunctionsInput{
			InstanceId: cr.ConnectInstanceId,
		}), func(o *connect.ListLambdaFunctionsOutput) {
			all = append(all, o.LambdaFunctions...)
		})
		return all, err
	}
	current, err := list()
	if err != nil {
		return fmt.Errorf("could not list Lambda functions: %w", err)
	}
	return restoreAssociations(cr, "Lambda function", backedUp, current, list, func(f string) string { return f },
		func(f string) error {
			_, err := svc.AssociateLambdaFunction(ctx, &connect.AssociateLambdaFunctionInput{
				InstanceId: cr.ConnectInstanceId, FunctionArn: aws.String(f),
			})
			return err
		},
		func(f string) error {
			_, err := svc.DisassociateLambdaFunction(ctx, &connect.DisassociateLambdaFunctionInput{
				InstanceId: cr.ConnectInstanceId, FunctionArn: aws.String(f),
			})
			return err
		})
}

// restoreLexBots makes the instance's Lex V1 bots exactly common/lex-bots.json's, matched by name and Region
func (cr *ConnectRestore) restoreLexBots(ctx context.Context) error {
	var backedUp []types.LexBot
	if err := readCommonList(ctx, cr, &backedUp); err != nil {
		return err
	}
	for i, b := range backedUp {
		if aws.ToString(b.Name) == "" || aws.ToString(b.LexRegion) == "" {
			return fmt.Errorf("lex-bots source %s: bot %d has no Name or LexRegion", cr.Source, i)
		}
		backedUp[i].Name = cr.associationRestoreRef(b.Name)
	}
	svc := cr.connectAPI()
	list := func() ([]types.LexBot, error) {
		var all []types.LexBot
		err := eachPage(ctx, connect.NewListLexBotsPaginator(svc, &connect.ListLexBotsInput{
			InstanceId: cr.ConnectInstanceId,
		}), func(o *connect.ListLexBotsOutput) {
			all = append(all, o.LexBots...)
		})
		return all, err
	}
	current, err := list()
	if err != nil {
		return fmt.Errorf("could not list Lex bots: %w", err)
	}
	return restoreAssociations(cr, "Lex V1 bot", backedUp, current, list,
		func(b types.LexBot) string { return aws.ToString(b.Name) + " in " + aws.ToString(b.LexRegion) },
		func(b types.LexBot) error {
			_, err := svc.AssociateLexBot(ctx, &connect.AssociateLexBotInput{
				InstanceId: cr.ConnectInstanceId, LexBot: &types.LexBot{Name: b.Name, LexRegion: b.LexRegion},
			})
			return err
		},
		func(b types.LexBot) error {
			_, err := svc.DisassociateLexBot(ctx, &connect.DisassociateLexBotInput{
				InstanceId: cr.ConnectInstanceId, BotName: b.Name, LexRegion: b.LexRegion,
			})
			return err
		})
}

// restoreLexV2Bots makes the instance's Lex V2 bots exactly common/lex-v2-bots.json's, matched by alias ARN
func (cr *ConnectRestore) restoreLexV2Bots(ctx context.Context) error {
	var backedUp []types.LexV2Bot
	if err := readCommonList(ctx, cr, &backedUp); err != nil {
		return err
	}
	for i, b := range backedUp {
		if aws.ToString(b.AliasArn) == "" {
			return fmt.Errorf("lex-v2-bots source %s: bot %d has no AliasArn", cr.Source, i)
		}
		backedUp[i].AliasArn = cr.associationRestoreRef(b.AliasArn)
	}
	svc := cr.connectAPI()
	list := func() ([]types.LexV2Bot, error) {
		var all []types.LexV2Bot
		err := eachPage(ctx, connect.NewListBotsPaginator(svc, &connect.ListBotsInput{
			InstanceId: cr.ConnectInstanceId, LexVersion: types.LexVersionV2,
		}), func(o *connect.ListBotsOutput) {
			for _, v := range o.LexBots {
				if v.LexV2Bot != nil {
					all = append(all, *v.LexV2Bot)
				}
			}
		})
		return all, err
	}
	current, err := list()
	if err != nil {
		return fmt.Errorf("could not list Lex V2 bots: %w", err)
	}
	return restoreAssociations(cr, "Lex V2 bot", backedUp, current, list,
		func(b types.LexV2Bot) string { return aws.ToString(b.AliasArn) },
		func(b types.LexV2Bot) error {
			_, err := svc.AssociateBot(ctx, &connect.AssociateBotInput{
				InstanceId: cr.ConnectInstanceId, LexV2Bot: &types.LexV2Bot{AliasArn: b.AliasArn},
			})
			return err
		},
		func(b types.LexV2Bot) error {
			_, err := svc.DisassociateBot(ctx, &connect.DisassociateBotInput{
				InstanceId: cr.ConnectInstanceId, LexV2Bot: &types.LexV2Bot{AliasArn: b.AliasArn},
			})
			return err
		})
}

// restoreAttributes gives the instance common/attributes.json's attribute values. Only an attribute whose value
// differs is updated, so one the caller may not change (a role denied the calling attributes, say) is only a failure
// when it would change. One Connect refuses (AccessDenied, or not available in the account or Region) is logged and
// skipped, the rest still go ahead, and every refusal is returned.
func (cr *ConnectRestore) restoreAttributes(ctx context.Context) error {
	var backedUp []types.Attribute
	if err := readCommonList(ctx, cr, &backedUp); err != nil {
		return err
	}
	for i, a := range backedUp {
		if a.AttributeType == "" || a.Value == nil {
			return fmt.Errorf("attributes source %s: attribute %d has no AttributeType or Value", cr.Source, i)
		}
	}
	svc := cr.connectAPI()
	current := map[types.InstanceAttributeType]string{}
	err := eachPage(ctx, connect.NewListInstanceAttributesPaginator(svc, &connect.ListInstanceAttributesInput{
		InstanceId: cr.ConnectInstanceId,
	}), func(o *connect.ListInstanceAttributesOutput) {
		for _, a := range o.Attributes {
			current[a.AttributeType] = aws.ToString(a.Value)
		}
	})
	if err != nil {
		return fmt.Errorf("could not list instance attributes: %w", err)
	}
	var errs []error
	for _, a := range backedUp {
		if now, ok := current[a.AttributeType]; ok && now == aws.ToString(a.Value) {
			continue
		}
		cr.progressf("Setting instance attribute %s to %s", a.AttributeType, aws.ToString(a.Value))
		if _, err := svc.UpdateInstanceAttribute(ctx, &connect.UpdateInstanceAttributeInput{
			InstanceId: cr.ConnectInstanceId, AttributeType: a.AttributeType, Value: a.Value,
		}); err != nil {
			log.Printf("Warning: skipped instance attribute %s: %v", a.AttributeType, err)
			errs = append(errs, fmt.Errorf("could not set instance attribute %s: %w", a.AttributeType, err))
		}
	}
	return errors.Join(errs...)
}
