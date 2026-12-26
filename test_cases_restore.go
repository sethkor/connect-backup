package connect_backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// testCaseContent is one of a test case's contents as restore writes it: the published one or the saved one
type testCaseContent struct {
	types.TestCase
	status types.TestCaseStatus
}

// restoreTestCase restores a test case's file (as backupTestCase writes it) in place, by the test case's ID (in another
// instance, the test case of its name there), or with --create as a new test case of that name. It's never run. A file
// with Published (a test case published, then edited and saved) has its published content published first and its
// newest saved over it, so the test case gets both back. The flow it starts at, its phone numbers and what its content
// names are mapped (mapTestCase) before anything changes. Its tags are added last (tags.go).
func (cr *ConnectRestore) restoreTestCase(ctx context.Context) error {
	var b testCaseBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	if b.Id == nil || b.Name == nil || b.Content == nil {
		return errors.New("no Id, Name and Content in test case source " + cr.Source)
	}
	m := cr.mapper(b.Arn)
	svc := cr.connectAPI()

	var contents []testCaseContent
	if b.Status != types.TestCaseStatusPublished && b.Published != nil && b.Published.Content != nil {
		contents = append(contents, testCaseContent{*b.Published, types.TestCaseStatusPublished})
	}
	status := b.Status
	if status == "" {
		status = types.TestCaseStatusSaved
	}
	contents = append(contents, testCaseContent{b.TestCase, status})
	for i := range contents {
		c := &contents[i]
		if err := m.mapTestCase(ctx, &c.TestCase); err != nil {
			return fmt.Errorf("test case %q: %w", *b.Name, err)
		}
		// One name in another instance, as for a metric (restoreMetric)
		if cr.NewName != "" {
			c.Name = aws.String(cr.NewName)
		} else if c.Name == nil || !m.sameInstance() {
			c.Name = b.Name
		}
	}

	if cr.NewName != "" {
		first := contents[0]
		out, err := svc.CreateTestCase(ctx, &connect.CreateTestCaseInput{
			InstanceId: cr.ConnectInstanceId, Name: first.Name, Description: first.Description, Content: first.Content,
			EntryPoint: first.EntryPoint, InitializationData: first.InitializationData, Status: first.status,
			SyntheticCustomerConfiguration: first.SyntheticCustomerConfiguration, Tags: restoredTags(b.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create test case: %w", err)
		}
		if out.TestCaseId == nil {
			return errors.New("could not create test case: Connect returned no test case ID")
		}
		m.made(TestCases, objectRef{id: *b.Id, name: cr.NewName, own: cr.NewName}, out.TestCaseId)
		if len(contents) > 1 {
			if err := cr.updateTestCase(ctx, svc, out.TestCaseId, contents[1]); err != nil {
				return fmt.Errorf("test case %q made, but only its published content is restored, its newer saved content "+
					"isn't: %w", cr.NewName, err)
			}
		}
		return nil // made with its tags
	}

	id, err := m.objectID(ctx, TestCases, b.Id, *b.Name)
	if err != nil {
		return err
	}
	if m.isMadeFrom(id, cr.Source) {
		return nil // made by this restore's create pass (restore --all --create-missing), with everything
	}
	for i, c := range contents {
		if err := cr.updateTestCase(ctx, svc, id, c); err != nil {
			if i > 0 {
				return fmt.Errorf("test case %q: only its published content is restored, its newer saved content isn't: %w",
					*b.Name, err)
			}
			return fmt.Errorf("test case %q: %w", *b.Name, err)
		}
	}
	if err := cr.restoreTags(ctx, svc, b.Arn, id, b.Tags); err != nil {
		return fmt.Errorf("test case %q: %w", *b.Name, err)
	}
	return nil
}

// updateTestCase writes one of a test case's contents over the test case id
func (cr *ConnectRestore) updateTestCase(ctx context.Context, svc ConnectAPI, id *string, c testCaseContent) error {
	if _, err := svc.UpdateTestCase(ctx, &connect.UpdateTestCaseInput{
		InstanceId: cr.ConnectInstanceId, TestCaseId: id, Name: c.Name, Description: c.Description, Content: c.Content,
		EntryPoint: c.EntryPoint, InitializationData: c.InitializationData, Status: c.status,
		SyntheticCustomerConfiguration: c.SyntheticCustomerConfiguration,
	}); err != nil {
		return fmt.Errorf("could not update test case (%s): %w", c.status, err)
	}
	return nil
}

// mapTestCase maps what a test case names into the target: the flow it starts at, its phone numbers, which the target
// must have (checkNumber), and what its content names. Its initialization data is attributes the test makes up, so
// there an ID or number that isn't a backed-up object's is left.
func (m *mapper) mapTestCase(ctx context.Context, c *types.TestCase) error {
	var errs []error
	if c.EntryPoint != nil {
		p := *c.EntryPoint
		if p.ChatEntryPointParameters != nil {
			chat := *p.ChatEntryPointParameters
			errs = append(errs, m.mapTestFlow(ctx, &chat.FlowId))
			p.ChatEntryPointParameters = &chat
		}
		if p.VoiceCallEntryPointParameters != nil {
			voice := *p.VoiceCallEntryPointParameters
			errs = append(errs, m.mapTestFlow(ctx, &voice.FlowId),
				m.checkNumber(ctx, aws.ToString(voice.DestinationPhoneNumber), "destination phone number"),
				m.checkNumber(ctx, aws.ToString(voice.SourcePhoneNumber), "source phone number"))
			p.VoiceCallEntryPointParameters = &voice
		}
		c.EntryPoint = &p
	}
	var err1, err2 error
	c.Content, err1 = m.mapTestJSON(ctx, c.Content, "content", false)
	c.InitializationData, err2 = m.mapTestJSON(ctx, c.InitializationData, "initialization data", true)
	return errors.Join(append(errs, err1, err2)...)
}

// mapTestFlow maps the flow a test case starts at, given by its ID or its ARN
func (m *mapper) mapTestFlow(ctx context.Context, flow **string) error {
	mapped, err := m.mapContent(ctx, *flow)
	if err == nil && !strings.HasPrefix(aws.ToString(*flow), "arn:") {
		mapped, err = m.refID(ctx, Flows, *flow, "")
	}
	if err != nil {
		return fmt.Errorf("the flow it starts at: %w", err)
	}
	*flow = mapped
	return nil
}

// checkNumber refuses, in another instance, a phone number the target doesn't have: a number is the same everywhere, so
// it's never changed. The error says which number it is (what), not the number.
func (m *mapper) checkNumber(ctx context.Context, number, what string) error {
	if number == "" || m.sameInstance() {
		return nil
	}
	_, ok, err := m.targetByName(ctx, PhoneNumbers, number)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: its %s isn't one of instance %s's", ErrUnmapped, what, m.target.id)
	}
	return nil
}

var (
	// phoneNumberPattern is a phone number as Connect writes one (E.164), and wholePhoneNumber a string that's only one
	phoneNumberPattern = regexp.MustCompile(`\+[1-9][0-9]{6,14}`)
	wholePhoneNumber   = regexp.MustCompile(`^` + phoneNumberPattern.String() + `$`)
)

// mapTestJSON maps what a test case's content or initialization data (what), a JSON string, names into the target:
// each string in it as mapValue does, and a string that's a phone number must be one of the target's. The content's own
// Identifiers name its parts, not objects, so they're left, there and wherever else it names them; so is an unknown ID
// in its Metadata, which is only for the designer. Only the strings that change are rewritten: the rest is kept byte
// for byte.
func (m *mapper) mapTestJSON(ctx context.Context, content *string, what string, lenient bool) (*string, error) {
	if aws.ToString(content) == "" {
		return content, nil
	}
	s := *content
	values, err := jsonStrings(s)
	if err != nil {
		if m.sameInstance() {
			return content, nil // sent as it was backed up
		}
		return nil, fmt.Errorf("%w: its %s isn't JSON, so what it names can't be matched in instance %s", ErrUnmapped, what,
			m.target.id)
	}
	own := map[string]bool{}
	for _, v := range values {
		if v.key == "Identifier" {
			own[v.value] = true
		}
	}
	var out strings.Builder
	var errs []error
	last := 0
	for _, v := range values {
		if v.key == "Identifier" {
			continue
		}
		loose := lenient || v.metadata
		mapped, err := m.mapValue(ctx, v.value, own, loose)
		if err == nil && !loose && wholePhoneNumber.MatchString(v.value) {
			err = m.checkNumber(ctx, v.value, "content's phone number")
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if mapped == v.value {
			continue
		}
		quoted, err := quoteJSON(mapped)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out.WriteString(s[last:v.start] + quoted)
		last = v.end
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return aws.String(out.String() + s[last:]), nil
}

// jsonString is one string value in a JSON text, at text[start:end], quotes included. key is the member it's the value
// of, or is in an array of; metadata is set for one anywhere under a member named Metadata.
type jsonString struct {
	start, end int
	value, key string
	metadata   bool
}

// jsonStrings finds every string value in a JSON text, in order. Member names aren't values.
func jsonStrings(text string) ([]jsonString, error) {
	if !json.Valid([]byte(text)) {
		return nil, errors.New("not JSON")
	}
	// level is an object or array being read. In an object, key is the member being read, "" before its name.
	type level struct {
		object, named, metadata bool
		key                     string
	}
	var found []jsonString
	levels := []level{{}}
	dec := json.NewDecoder(strings.NewReader(text))
	for {
		before := int(dec.InputOffset())
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return found, nil
		}
		if err != nil {
			return nil, err
		}
		at := &levels[len(levels)-1]
		if name, ok := token.(string); ok && at.object && !at.named {
			at.key, at.named = name, true
			continue
		}
		metadata := at.metadata || at.key == "Metadata"
		switch t := token.(type) {
		case json.Delim:
			if t == '{' || t == '[' {
				next := level{object: t == '{', metadata: metadata}
				if t == '[' {
					next.key = at.key
				}
				levels = append(levels, next)
				continue
			}
			levels = levels[:len(levels)-1]
			at = &levels[len(levels)-1]
		case string:
			found = append(found, jsonString{start: before + strings.IndexByte(text[before:], '"'), end: int(dec.InputOffset()),
				value: t, key: at.key, metadata: metadata})
		}
		at.named = false // the member's value has been read
	}
}

// quoteJSON is s as a JSON string, with only what must be escaped escaped
func quoteJSON(s string) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

// redactNumbers is s with each phone number in it redacted, for a dry run's output
func redactNumbers(s *string) *string {
	if s == nil {
		return nil
	}
	return aws.String(phoneNumberPattern.ReplaceAllLiteralString(*s, redacted))
}

// redactEntryPoint is where a test case starts with its phone numbers redacted, for a dry run's output
func redactEntryPoint(p *types.TestCaseEntryPoint) *types.TestCaseEntryPoint {
	if p == nil || p.VoiceCallEntryPointParameters == nil {
		return p
	}
	shown, voice := *p, *p.VoiceCallEntryPointParameters
	voice.DestinationPhoneNumber = redactString(voice.DestinationPhoneNumber)
	voice.SourcePhoneNumber = redactString(voice.SourcePhoneNumber)
	shown.VoiceCallEntryPointParameters = &voice
	return &shown
}

// redactSynthetic is a synthetic customer with what it knows, says and wants left out, which can hold personal data,
// for a dry run's output
func redactSynthetic(c *types.SyntheticCustomerConfiguration) *types.SyntheticCustomerConfiguration {
	if c == nil {
		return nil
	}
	shown := &types.SyntheticCustomerConfiguration{Enabled: c.Enabled}
	if c.Persona != nil {
		shown.Persona = &types.SyntheticCustomerPersona{Name: c.Persona.Name}
	}
	if c.Scenario != nil {
		shown.Scenario = &types.SyntheticCustomerScenario{Name: c.Scenario.Name}
	}
	return shown
}
