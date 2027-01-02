package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
)

// lexV2BotBackup is one entry of common/lex-v2-bots.json: the bot alias as Connect's ListBots gives it, its ARN alone,
// and what Lex calls it. The IDs in the ARN differ in each account and Region; the names say which bot it was. A
// restore of the bots reads only the ARN, and one of what names a bot reads the names (lex_v2_flows.go). A name Lex
// didn't give is left out.
type lexV2BotBackup struct {
	types.LexV2Bot
	// BotName and AliasName are the bot's and the alias's names in Lex
	BotName   *string
	AliasName *string
	// BotVersion is the version of the bot the alias pointed to: a number, or DRAFT
	BotVersion *string
}

// parseLexV2AliasArn gives the Region, bot ID and alias ID in a Lex V2 bot alias's ARN,
// arn:<partition>:lex:<Region>:<account>:bot-alias/<bot ID>/<alias ID>. ok is false for anything else.
func parseLexV2AliasArn(aliasArn string) (region, botID, aliasID string, ok bool) {
	a, err := arn.Parse(aliasArn)
	if err != nil || a.Service != "lex" || a.Region == "" {
		return "", "", "", false
	}
	parts := strings.Split(a.Resource, "/")
	if len(parts) != 3 || parts[0] != "bot-alias" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return a.Region, parts[1], parts[2], true
}

// nameLexV2Bots gives each bot alias its names and version from Lex, in the Region its ARN names. Without a Lex client
// (cb.Lex nil) they're left out, and that isn't a failure. Nor is a bot or alias Lex doesn't have there in the backup's
// account (one deleted while Connect still lists it, or another account's), or an ARN that isn't a bot alias's: a warning
// says so, and the entry keeps its ARN. Any other failure is returned, every one of them joined, with the entries still
// whole but for the names Lex didn't give. Messages name a bot by its ID.
func (cb ConnectBackup) nameLexV2Bots(ctx context.Context, bots []types.LexV2Bot) ([]lexV2BotBackup, error) {
	named := make([]lexV2BotBackup, 0, len(bots))
	// A bot's name by Region and ID, asked for once however many of its aliases the instance has: nil for one Lex didn't
	// give
	names := map[string]*string{}
	var errs []error
	failed := func(err error, what string) {
		if notFound(err) {
			cb.warnf("Lex has no %s in this account, though the instance lists it: backed up without what Lex says of it", what)
			return
		}
		errs = append(errs, fmt.Errorf("describe %s: %w", what, err))
	}
	for _, b := range bots {
		entry := lexV2BotBackup{LexV2Bot: b}
		if cb.Lex != nil {
			region, botID, aliasID, ok := parseLexV2AliasArn(aws.ToString(b.AliasArn))
			if !ok {
				cb.warnf("A Lex V2 bot the instance lists has an ARN that isn't a bot alias's: backed up without its names")
				named = append(named, entry)
				continue
			}
			inRegion := func(o *lexmodelsv2.Options) { o.Region = region }
			alias, err := cb.Lex.DescribeBotAlias(ctx, &lexmodelsv2.DescribeBotAliasInput{
				BotId: aws.String(botID), BotAliasId: aws.String(aliasID),
			}, inRegion)
			if err != nil {
				failed(err, fmt.Sprintf("alias %s of Lex V2 bot %s in %s", aliasID, botID, region))
			} else {
				entry.AliasName, entry.BotVersion = alias.BotAliasName, alias.BotVersion
			}
			key := region + "/" + botID
			name, asked := names[key]
			if !asked {
				bot, err := cb.Lex.DescribeBot(ctx, &lexmodelsv2.DescribeBotInput{BotId: aws.String(botID)}, inRegion)
				if err != nil {
					failed(err, "Lex V2 bot "+botID+" in "+region)
				} else {
					name = bot.BotName
				}
				names[key] = name
			}
			entry.BotName = name
		}
		named = append(named, entry)
	}
	return named, errors.Join(errs...)
}
