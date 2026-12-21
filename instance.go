package connect_backup

import (
	"context"
	"errors"
	"log"

	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (cb ConnectBackup) backupLambdas(ctx context.Context) error {
	log.Println("Backing up Lambdas")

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
	log.Println("Backing up Lex Bots")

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
	// say) doesn't stop the V1 bots being written: both errors are returned.
	var v2Outputs []types.LexV2Bot
	errV2 := eachPage(ctx, connect.NewListBotsPaginator(cb.Svc, &connect.ListBotsInput{
		InstanceId: cb.ConnectInstance.Id,
		LexVersion: types.LexVersionV2,
	}), func(output *connect.ListBotsOutput) {
		for _, v := range output.LexBots {
			if v.LexV2Bot != nil {
				v2Outputs = append(v2Outputs, *v.LexV2Bot)
			}
		}
	})
	if errV2 == nil {
		errV2 = wrapf(cb.TheWriter.write(v2Outputs), "write lex v2 bots")
	} else {
		errV2 = wrapf(errV2, "list lex v2 bots")
	}
	errV2 = cb.done(LexV2Bots, errV2)

	return errors.Join(errV1, errV2)
}

func (cb ConnectBackup) backupInstance(ctx context.Context) error {
	log.Println("Backing up Instance")

	result, err := cb.Svc.DescribeInstance(ctx, &connect.DescribeInstanceInput{
		InstanceId: cb.ConnectInstance.Id,
	})

	if err != nil {
		return cb.done(Instance, wrapf(err, "describe instance"))
	}

	return cb.done(Instance, wrapf(cb.TheWriter.write(*result.Instance), "write instance"))
}

func (cb ConnectBackup) backupInstanceAttributes(ctx context.Context) error {
	log.Println("Backing up Instance Attributes")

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
