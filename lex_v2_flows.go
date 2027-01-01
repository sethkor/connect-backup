package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
)

// A flow names a Lex V2 bot by its alias's ARN, whose IDs are new for a bot that's made again, and differ in each account
// and Region. A restore points it at the alias of the same name, of the bot of the same name, that the instance has. The
// backup's common/lex-v2-bots.json says what each ARN was called. An ARN that can't be matched is left as it is, with a
// warning: a restore went ahead with it before there was anything to match it by.

// lexAliasPattern is a Lex V2 bot alias's ARN
var lexAliasPattern = regexp.MustCompile(arnPart + `lex:` + arnAccount + `bot-alias/[A-Za-z0-9]+/[A-Za-z0-9]+`)

// lexAliasName is what an alias is called: its bot's name and its own
type lexAliasName struct{ bot, alias string }

// lexAliases is what a restore has read of the bot aliases of the backup and the target, each once, when first needed
type lexAliases struct {
	client LexRestoreAPI // made when first needed
	// listed are the aliases associated with the target
	listed []string
	// named are those of them each name is, and backedUp the name of each alias in the backup
	named     map[lexAliasName][]string
	namesRead bool
	backedUp  map[string]lexAliasName
	// listErr, backedUpErr and namesErr are why one of those couldn't be read: it isn't asked for again
	listErr, backedUpErr, namesErr error
	// mapped is what each ARN met so far becomes: itself when it stays. unmatched are those that stay as they can't be
	// matched, and met, when it isn't nil, gathers those of them in the content being mapped.
	mapped         map[string]string
	unmatched, met map[string]bool
	// keep has every ARN stay, to compare content with what was restored before its bot was made again (matchVersion)
	keep bool
}

// mapLexAliases maps each Lex V2 bot alias's ARN in content to the target's. It fails only when ctx ends.
func (m *mapper) mapLexAliases(ctx context.Context, content string) (string, error) {
	if m.lexAliases.keep {
		return content, nil
	}
	var stopped error
	mapped := lexAliasPattern.ReplaceAllStringFunc(content, func(old string) string {
		if stopped != nil {
			return old
		}
		defer func() {
			if m.lexAliases.met != nil && m.lexAliases.unmatched[old] {
				m.lexAliases.met[old] = true
			}
		}()
		if now, ok := m.lexAliases.mapped[old]; ok {
			return now
		}
		now, err := m.lexAlias(ctx, old)
		if stopped = ctx.Err(); stopped != nil {
			return old
		}
		if err != nil {
			m.warn("Lex V2 bot alias %s is left as it is in what names it: %v", old, err)
			now = old
			if m.lexAliases.unmatched == nil {
				m.lexAliases.unmatched = map[string]bool{}
			}
			m.lexAliases.unmatched[old] = true
		} else if now != old {
			name := m.lexAliases.backedUp[old]
			m.say("Lex V2 bot %q, alias %q: backup %s → %s in what names it", name.bot, name.alias, old, now)
		}
		if m.lexAliases.mapped == nil {
			m.lexAliases.mapped = map[string]string{}
		}
		m.lexAliases.mapped[old] = now
		return now
	})
	return mapped, stopped
}

// movesLexAlias reports whether backed-up content, once mapContent has mapped it, names an alias that another has taken the place of
func (m *mapper) movesLexAlias(content string) bool {
	for _, old := range lexAliasPattern.FindAllString(content, -1) {
		if now, ok := m.lexAliases.mapped[old]; ok && now != old {
			return true
		}
	}
	return false
}

// lexAlias is the target's ARN for the backed-up alias old: itself when the target has it, and Lex too
func (m *mapper) lexAlias(ctx context.Context, old string) (string, error) {
	x := &m.lexAliases
	if x.listErr != nil {
		return "", x.listErr
	}
	if x.listed == nil {
		listed := []string{}
		if err := eachPage(ctx, connect.NewListBotsPaginator(m.svc, &connect.ListBotsInput{
			InstanceId: aws.String(m.target.id), LexVersion: types.LexVersionV2,
		}), func(o *connect.ListBotsOutput) {
			for _, b := range o.LexBots {
				if b.LexV2Bot != nil {
					listed = append(listed, aws.ToString(b.LexV2Bot.AliasArn))
				}
			}
		}); err != nil {
			x.listErr = fmt.Errorf("could not list the bots of instance %s: %w", m.target.id, err)
			return "", x.listErr
		}
		x.listed = listed
	}
	for _, l := range x.listed {
		if l != old {
			continue
		}
		// Connect still lists an alias that's been deleted from Lex. One that can't be looked up is taken to be there.
		if _, err := m.describeLexAlias(ctx, old); !notFound(err) {
			return old, nil
		}
		break
	}
	name, err := m.backedUpLexAlias(ctx, old)
	if err != nil {
		return "", err
	}
	if err := m.nameLexAliases(ctx); err != nil {
		return "", err
	}
	switch found := x.named[name]; len(found) {
	case 0:
		return "", fmt.Errorf("instance %s has no alias %q of a Lex V2 bot %q: associate one, or point what names it at "+
			"another", m.target.id, name.alias, name.bot)
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("instance %s has %d aliases %q of Lex V2 bots named %q", m.target.id, len(found), name.alias, name.bot)
	}
}

// backedUpLexAlias is what the backup says the alias old was called
func (m *mapper) backedUpLexAlias(ctx context.Context, old string) (lexAliasName, error) {
	x := &m.lexAliases
	if x.backedUpErr != nil {
		return lexAliasName{}, x.backedUpErr
	}
	if x.backedUp == nil {
		source := joinSource(m.root, common, string(LexV2Bots)+jsonExtn)
		data, err := m.read(ctx, source)
		var bots []lexV2BotBackup
		if err == nil {
			err = decodeBackup(data, &bots)
		}
		if err != nil {
			x.backedUpErr = fmt.Errorf("its name isn't known: %w", err)
			return lexAliasName{}, x.backedUpErr
		}
		x.backedUp = map[string]lexAliasName{}
		for _, b := range bots {
			if b.BotName != nil && b.AliasName != nil {
				x.backedUp[aws.ToString(b.AliasArn)] = lexAliasName{*b.BotName, *b.AliasName}
			}
		}
	}
	name, ok := x.backedUp[old]
	if !ok {
		return name, errors.New("the backup doesn't have its name")
	}
	return name, nil
}

// nameLexAliases reads what Lex calls each alias associated with the target. One deleted from Lex has no name.
func (m *mapper) nameLexAliases(ctx context.Context) error {
	x := &m.lexAliases
	if x.namesRead {
		return x.namesErr
	}
	named := map[lexAliasName][]string{}
	for _, l := range x.listed {
		name, err := m.describeLexAlias(ctx, l)
		if notFound(err) {
			continue
		}
		if err != nil {
			x.namesErr = fmt.Errorf("could not read the name of instance %s's alias %s: %w", m.target.id, l, err)
			x.namesRead = true
			return x.namesErr
		}
		named[name] = append(named[name], l)
	}
	x.named, x.namesRead = named, true
	return nil
}

// describeLexAlias is what Lex calls an alias, in the Region its ARN names
func (m *mapper) describeLexAlias(ctx context.Context, aliasARN string) (lexAliasName, error) {
	region, botID, aliasID, ok := parseLexV2AliasArn(aliasARN)
	if !ok {
		return lexAliasName{}, errors.New("it isn't a bot alias's ARN")
	}
	inRegion := func(o *lexmodelsv2.Options) { o.Region = region }
	if m.lexAliases.client == nil {
		m.lexAliases.client = m.lex()
	}
	lex := m.lexAliases.client
	alias, err := lex.DescribeBotAlias(ctx, &lexmodelsv2.DescribeBotAliasInput{BotId: aws.String(botID), BotAliasId: aws.String(aliasID)}, inRegion)
	if err != nil {
		return lexAliasName{}, err
	}
	bot, err := lex.DescribeBot(ctx, &lexmodelsv2.DescribeBotInput{BotId: aws.String(botID)}, inRegion)
	if err != nil {
		return lexAliasName{}, err
	}
	return lexAliasName{aws.ToString(bot.BotName), aws.ToString(alias.BotAliasName)}, nil
}
