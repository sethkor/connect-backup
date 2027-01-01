package connect_backup

// Restoring data tables (https://github.com/sethkor/connect-backup/issues/257). A table's definition, its metadata and
// attributes, goes back like any other object. Its values are live data that flows and people change, so they go back
// only when they're asked for (RestoreDataTableValues), and are never printed or logged: they may be personal data.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

// restoreDataTable restores a data table file (as backupDataTable writes it) in place, by the table's ID (in another
// instance, the table of its name there), or with --create as a new table of that name: its name, description, time zone
// and lock level, then its attributes, then its tags. What already matches the backup isn't written. An attribute added
// since the backup is kept. The values are restored last, with RestoreDataTableValues; without it they're left, which it
// says. A whole-backup restore does the values in a step of their own (dataTableValuesStep), onlyValues.
func (cr *ConnectRestore) restoreDataTable(ctx context.Context) error {
	var b dataTableBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	if b.Id == nil || b.Name == nil {
		return errors.New("no Id and Name in data table source " + cr.Source)
	}
	name := *b.Name
	if err := checkTableAttributes(b.Attributes); err != nil {
		return fmt.Errorf("data table %q: %w", name, err)
	}
	m := cr.mapper(b.Arn)
	svc := cr.connectAPI()

	// The values are mapped before anything is written, so one that can't be stops the restore whole
	var values []tableValue
	withValues := cr.RestoreDataTableValues && (cr.onlyValues || !cr.all)
	if withValues {
		var err error
		if values, err = m.tableValues(ctx, b); err != nil {
			return fmt.Errorf("data table %q: %w", name, err)
		}
	}

	var id *string
	var err error
	if cr.NewName != "" {
		name = cr.NewName
		if id, err = cr.createDataTable(ctx, svc, m, b); err != nil {
			return err
		}
	} else {
		if id, err = m.objectID(ctx, DataTables, b.Id, name); err != nil {
			return err
		}
		if !cr.onlyValues {
			if m.isMadeFrom(id, cr.Source) {
				return nil // made whole by this restore's create pass
			}
			if err := cr.updateDataTable(ctx, svc, m, id, b); err != nil {
				return err
			}
		}
	}
	if withValues {
		return cr.restoreTableValues(ctx, svc, m, id, name, b, values)
	}
	if n := len(b.Values); n > 0 && !cr.RestoreDataTableValues {
		m.say("data table %q: the backup's %d values aren't restored, and any in the instance are left as they are: "+
			"--data-table-values restores them, overwriting live values", name, n)
	}
	return nil
}

// checkTableAttributes refuses a backup whose attributes couldn't be told apart: Connect names them uniquely in a table,
// whatever their case
func checkTableAttributes(attributes []types.DataTableAttribute) error {
	seen := map[string]bool{}
	for _, a := range attributes {
		if a.Name == nil || a.ValueType == "" {
			return errors.New("the backup has an attribute with no Name and ValueType")
		}
		key := strings.ToLower(*a.Name)
		if seen[key] {
			return fmt.Errorf("the backup has more than one attribute %q", *a.Name)
		}
		seen[key] = true
	}
	return nil
}

// createDataTable makes the backed-up table b as cr.NewName, with its attributes and tags, and gives its ID
func (cr *ConnectRestore) createDataTable(ctx context.Context, svc ConnectAPI, m *mapper, b dataTableBackup) (*string, error) {
	status := b.Status
	if status == "" {
		status = types.DataTableStatusPublished
	}
	out, err := svc.CreateDataTable(ctx, &connect.CreateDataTableInput{
		InstanceId: cr.ConnectInstanceId, Name: aws.String(cr.NewName), Description: b.Description, Status: status,
		TimeZone: b.TimeZone, ValueLockLevel: b.ValueLockLevel, Tags: restoredTags(b.Tags),
	})
	if err != nil {
		return nil, fmt.Errorf("could not create data table %q: %w", cr.NewName, err)
	}
	if out.Id == nil {
		return nil, fmt.Errorf("could not create data table %q: Connect returned no ID", cr.NewName)
	}
	m.made(DataTables, objectRef{id: *b.Id, name: cr.NewName, own: cr.NewName}, out.Id)
	if b.Attributes == nil {
		m.warn("data table %q: the backup doesn't have its attributes (they couldn't be listed), so it's made without any",
			cr.NewName)
	}
	for _, a := range primaryFirst(b.Attributes) {
		if err := cr.createTableAttribute(ctx, svc, m, out.Id, cr.NewName, a); err != nil {
			return nil, fmt.Errorf("data table %q is made, but not all its attributes (%s): %w", cr.NewName, retryCreate, err)
		}
	}
	return out.Id, nil
}

// updateDataTable restores the backed-up table b's metadata, attributes and tags on the instance's table id, writing
// only what differs. Everything is read before anything is written.
func (cr *ConnectRestore) updateDataTable(ctx context.Context, svc ConnectAPI, m *mapper, id *string, b dataTableBackup) error {
	name := *b.Name
	out, err := svc.DescribeDataTable(ctx, &connect.DescribeDataTableInput{InstanceId: cr.ConnectInstanceId, DataTableId: id})
	if err != nil {
		return fmt.Errorf("could not describe data table %q: %w", name, err)
	}
	if out.DataTable == nil {
		return fmt.Errorf("could not describe data table %q: Connect returned no data table", name)
	}
	current := *out.DataTable
	var live []types.DataTableAttribute
	if b.Attributes == nil {
		m.warn("data table %q: the backup doesn't have its attributes (they couldn't be listed), so they're left as they are", name)
	} else if live, err = cr.tableAttributes(ctx, svc, id); err != nil {
		return fmt.Errorf("could not list the attributes of data table %q: %w", name, err)
	}
	matched := m.matchAttributes(b.Attributes, live)

	in := &connect.UpdateDataTableMetadataInput{InstanceId: cr.ConnectInstanceId, DataTableId: id, Name: b.Name,
		Description: b.Description, TimeZone: b.TimeZone, ValueLockLevel: b.ValueLockLevel}
	if in.TimeZone == nil {
		in.TimeZone = current.TimeZone
	}
	if in.ValueLockLevel == "" {
		in.ValueLockLevel = current.ValueLockLevel
	}
	if in.Description == nil && aws.ToString(current.Description) != "" {
		in.Description = aws.String("") // Connect takes an empty one; left out, it could keep the instance's
	}
	if *in.Name != aws.ToString(current.Name) || aws.ToString(in.Description) != aws.ToString(current.Description) ||
		aws.ToString(in.TimeZone) != aws.ToString(current.TimeZone) || in.ValueLockLevel != current.ValueLockLevel {
		if _, err := svc.UpdateDataTableMetadata(ctx, in); err != nil {
			return fmt.Errorf("could not update data table %q: %w", name, err)
		}
	}

	var missing []types.DataTableAttribute
	kept := map[int]bool{}
	for i := range live {
		kept[i] = true
	}
	for i, a := range b.Attributes {
		j, ok := matched[i]
		if !ok {
			missing = append(missing, a)
			continue
		}
		delete(kept, j)
		if sameTableAttribute(a, live[j]) {
			continue
		}
		warnZeroBounds(m, name, a)
		if _, err := svc.UpdateDataTableAttribute(ctx, &connect.UpdateDataTableAttributeInput{
			InstanceId: cr.ConnectInstanceId, DataTableId: id, AttributeName: live[j].Name, Name: a.Name,
			Description: a.Description, ValueType: a.ValueType, Primary: a.Primary, Validation: sentValidation(a.Validation),
		}); err != nil {
			return fmt.Errorf("could not update attribute %q of data table %q: %w", *a.Name, name, err)
		}
	}
	for _, a := range primaryFirst(missing) {
		if err := cr.createTableAttribute(ctx, svc, m, id, name, a); err != nil {
			return fmt.Errorf("data table %q: %w", name, err)
		}
	}
	for i, a := range live {
		if kept[i] {
			m.say("data table %q: attribute %q isn't in the backup, and is kept", name, aws.ToString(a.Name))
		}
	}

	for k, v := range restoredTags(b.Tags) {
		if now, ok := current.Tags[k]; !ok || now != v {
			if err := cr.restoreTags(ctx, svc, b.Arn, id, b.Tags); err != nil {
				return fmt.Errorf("data table %q: %w", name, err)
			}
			break
		}
	}
	return nil
}

func (cr *ConnectRestore) createTableAttribute(ctx context.Context, svc ConnectAPI, m *mapper, table *string, tableName string, a types.DataTableAttribute) error {
	warnZeroBounds(m, tableName, a)
	if _, err := svc.CreateDataTableAttribute(ctx, &connect.CreateDataTableAttributeInput{
		InstanceId: cr.ConnectInstanceId, DataTableId: table, Name: a.Name, Description: a.Description,
		ValueType: a.ValueType, Primary: a.Primary, Validation: sentValidation(a.Validation),
	}); err != nil {
		return fmt.Errorf("could not create attribute %q: %w", *a.Name, err)
	}
	return nil
}

func (cr *ConnectRestore) tableAttributes(ctx context.Context, svc ConnectAPI, table *string) ([]types.DataTableAttribute, error) {
	return wholeList(ctx, connect.NewListDataTableAttributesPaginator(svc, &connect.ListDataTableAttributesInput{
		InstanceId: cr.ConnectInstanceId, DataTableId: table, MaxResults: aws.Int32(contentPage),
	}), func(o *connect.ListDataTableAttributesOutput) []types.DataTableAttribute { return o.Attributes })
}

// primaryFirst is attributes with the primary ones before the rest: Connect adds one only while the table has no values
func primaryFirst(attributes []types.DataTableAttribute) []types.DataTableAttribute {
	out := slices.Clone(attributes)
	slices.SortStableFunc(out, func(a, b types.DataTableAttribute) int {
		switch {
		case a.Primary == b.Primary:
			return 0
		case a.Primary:
			return -1
		}
		return 1
	})
	return out
}

// matchAttributes gives, for each backed-up attribute the instance's table has, the index of the live one: by its ID in
// the instance the backup came from, so one renamed since is found, else by its name, whatever its case
func (m *mapper) matchAttributes(backedUp, live []types.DataTableAttribute) map[int]int {
	matched, taken := map[int]int{}, map[int]bool{}
	match := func(same func(a, l types.DataTableAttribute) bool) {
		for i, a := range backedUp {
			if _, ok := matched[i]; ok {
				continue
			}
			for j, l := range live {
				if !taken[j] && same(a, l) {
					matched[i], taken[j] = j, true
					break
				}
			}
		}
	}
	if m.sameInstance() {
		match(func(a, l types.DataTableAttribute) bool {
			return a.AttributeId != nil && aws.ToString(l.AttributeId) == *a.AttributeId
		})
	}
	match(func(a, l types.DataTableAttribute) bool {
		return strings.EqualFold(aws.ToString(a.Name), aws.ToString(l.Name))
	})
	return matched
}

func sameTableAttribute(a, b types.DataTableAttribute) bool {
	return aws.ToString(a.Name) == aws.ToString(b.Name) && aws.ToString(a.Description) == aws.ToString(b.Description) &&
		a.ValueType == b.ValueType && a.Primary == b.Primary && sameValidation(a.Validation, b.Validation)
}

func sameValidation(a, b *types.Validation) bool {
	a, b = sentValidation(a), sentValidation(b)
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	x.Enum, y.Enum = nil, nil
	if x != y || (a.Enum == nil) != (b.Enum == nil) {
		return false
	}
	return a.Enum == nil || a.Enum.Strict == b.Enum.Strict && slices.Equal(a.Enum.Values, b.Enum.Values)
}

// sentValidation is a backed-up attribute's validation as restore sends it: nil when it has no rule. The SDK gives a rule
// that isn't set as 0, and sends no rule that's 0, so a 0 is taken as not set: a rule nobody made (a maximum of 0, say)
// would refuse values. A bound really set to 0 is lost where the attribute is written, which warnZeroBounds warns of.
func sentValidation(v *types.Validation) *types.Validation {
	if v == nil {
		return nil
	}
	out := *v
	if out.Enum != nil && !out.Enum.Strict && len(out.Enum.Values) == 0 {
		out.Enum = nil
	}
	if out == (types.Validation{}) {
		return nil
	}
	return &out
}

// warnZeroBounds warns, before attribute a of table is written, of a numeric bound that's 0 in the backup and could have
// been set to 0: one with no other bound on that side, which the other side's bounds allow
func warnZeroBounds(m *mapper, table string, a types.DataTableAttribute) {
	v := a.Validation
	if v == nil || a.ValueType != types.DataTableAttributeValueTypeNumber && a.ValueType != types.DataTableAttributeValueTypeNumberList {
		return
	}
	var bounds []string
	if v.Minimum == 0 && v.ExclusiveMinimum == 0 && v.Maximum >= 0 && v.ExclusiveMaximum >= 0 {
		bounds = append(bounds, "lower")
	}
	if v.Maximum == 0 && v.ExclusiveMaximum == 0 && v.Minimum <= 0 && v.ExclusiveMinimum <= 0 {
		bounds = append(bounds, "upper")
	}
	if len(bounds) > 0 {
		m.warn("data table %q: attribute %q is restored with no %s bound: the backup can't tell a bound of 0 from none. If it "+
			"had one of 0, set it again in Connect", table, *a.Name, strings.Join(bounds, " or "))
	}
}

// tableValue is one backed-up value, mapped to the instance: the attribute it's of, the primary values naming its
// record (none for an attribute's default, which belongs to no record) and the value. record is the backup's ID of the
// record, for messages, which may hold only that and the attribute's name. lock is the version of the value it changes.
type tableValue struct {
	attribute, value, record string
	primary                  []types.PrimaryValue
	lock                     *types.DataTableLockVersion
}

// where is how messages name a value, which they never show
func (v tableValue) where() string {
	if len(v.primary) == 0 {
		return fmt.Sprintf("the default of %q", v.attribute)
	}
	return fmt.Sprintf("%q of record %s", v.attribute, v.record)
}

func (v tableValue) key() string { return valueKey(v.attribute, v.primary) }

// valueKey tells a table's values apart: the attribute, and the record's primary values in any order
func valueKey(attribute string, primary []types.PrimaryValue) string {
	return strconv.Quote(strings.ToLower(attribute)) + " " + recordKey(primary)
}

func recordKey(primary []types.PrimaryValue) string {
	parts := make([]string, 0, len(primary))
	for _, p := range primary {
		parts = append(parts, strconv.Quote(strings.ToLower(aws.ToString(p.AttributeName)))+"="+strconv.Quote(aws.ToString(p.Value)))
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

// primaryAttributes is the names of attributes' primary ones, in lower case
func primaryAttributes(attributes []types.DataTableAttribute) map[string]bool {
	names := map[string]bool{}
	for _, a := range attributes {
		if a.Primary {
			names[strings.ToLower(aws.ToString(a.Name))] = true
		}
	}
	return names
}

// tableValues is the backed-up table's values, mapped to the instance: every ARN in one, a record's primary values
// included, as in a flow's content, and the table or hours an expression looks up by ID. A primary attribute's own value
// is its record's primary value, not one to write.
func (m *mapper) tableValues(ctx context.Context, b dataTableBackup) ([]tableValue, error) {
	if b.Values == nil || b.Attributes == nil {
		return nil, errors.New("the backup doesn't have its values or its attributes (they couldn't be listed when it was taken), " +
			"so its values can't be restored")
	}
	primary := primaryAttributes(b.Attributes)
	var out []tableValue
	var errs []error
	seen := map[string]bool{}
	bareIDs := 0
	m.lexAliases.met = map[string]bool{}
	defer func() { m.lexAliases.met = nil }()
	// Mapping prints the names of what it maps, which here would be part of a value
	shown := m.out
	m.out = io.Discard
	defer func() { m.out = shown }()
	for _, s := range b.Values {
		if s.AttributeName == nil || s.Value == nil {
			return nil, fmt.Errorf("the backup has a value with no AttributeName and Value, in record %s", aws.ToString(s.RecordId))
		}
		if primary[strings.ToLower(*s.AttributeName)] {
			continue
		}
		v := tableValue{attribute: *s.AttributeName, record: aws.ToString(s.RecordId)}
		for _, p := range s.PrimaryValues {
			v.primary = append(v.primary, types.PrimaryValue{AttributeName: p.AttributeName, Value: p.Value})
		}
		for i, p := range v.primary {
			mapped, err := m.mapContent(ctx, p.Value)
			if err != nil {
				errs = append(errs, hideValue(v, m.target.id, err))
				continue
			}
			v.primary[i].Value = mapped
		}
		mapped, err := m.mapTableValue(ctx, *s.Value)
		if err != nil {
			errs = append(errs, hideValue(v, m.target.id, err))
			continue
		}
		v.value = mapped
		if bareID.MatchString(mapped) && !m.sameInstance() {
			bareIDs++
		}
		if seen[v.key()] {
			return nil, fmt.Errorf("the backup has %s more than once", v.where())
		}
		seen[v.key()] = true
		out = append(out, v)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	m.out = shown
	if n := len(m.lexAliases.met); n > 0 {
		m.warn("data table %q: its values name %d Lex V2 bot aliases that couldn't be matched: they're restored as backed up",
			aws.ToString(b.Name), n)
	}
	if bareIDs > 0 {
		m.warn("data table %q: %d values are an ID on its own, which restore can't map: they're restored as backed up",
			aws.ToString(b.Name), bareIDs)
	}
	return out, nil
}

// hideValue is err, from mapping value v, without what v holds: Connect's object names and ARNs are part of it, and any
// error can quote them
func hideValue(v tableValue, instance string, err error) error {
	if !errors.Is(err, ErrUnmapped) {
		cause := "couldn't be looked up"
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			cause = "couldn't be looked up: " + codeOnlyError{apiErr}.Error()
		}
		return hiddenNumberError{err, fmt.Sprintf("%s refers to an object that %s (what it holds isn't shown)", v.where(), cause)}
	}
	return hiddenNumberError{err, fmt.Sprintf("%s refers to an object with %v, %s (what it holds isn't shown)", v.where(),
		ErrUnmapped, instance)}
}

var (
	bareID = regexp.MustCompile(`^` + uuidPart + `$`)
	// lookupCall is the start of a call in an expression whose first argument names a table (XLOOKUP, ALOOKUP) or hours of
	// operation (HOOP), and lookupID that argument when it's an ID in quotes, with any version after it
	lookupCall = regexp.MustCompile(`(?i)\b(XLOOKUP|ALOOKUP|HOOP)\s*\(\s*`)
	lookupID   = regexp.MustCompile(`^(["'])` + uuidPart + `(:[^"']*)?["']`)
)

// mapTableValue maps what a value refers to: its ARNs, and in an expression (a value starting with "=") the tables and
// hours named by ID alone. In another instance, a call whose first argument isn't in quotes is refused, as what it names
// can't be told.
func (m *mapper) mapTableValue(ctx context.Context, value string) (string, error) {
	mapped, err := m.mapContent(ctx, &value)
	if err != nil {
		return "", err
	}
	value = *mapped
	if !strings.HasPrefix(value, "=") {
		return value, nil
	}
	var out strings.Builder
	last := 0
	for _, call := range lookupCall.FindAllStringSubmatchIndex(value, -1) {
		if call[0] < last {
			continue
		}
		element := DataTables
		if strings.EqualFold(value[call[2]:call[3]], "HOOP") {
			element = HoursOfOperation
		}
		rest := value[call[1]:]
		g := lookupID.FindStringSubmatch(rest)
		if g == nil {
			if !m.sameInstance() && rest != "" && !strings.ContainsRune(`"')`, rune(rest[0])) {
				return "", fmt.Errorf("%w: a lookup that doesn't name its %s in quotes", ErrUnmapped, elementLabel(element))
			}
			continue
		}
		id, err := m.refID(ctx, element, &g[2], "")
		if err != nil {
			return "", err
		}
		out.WriteString(value[last:call[1]] + g[1] + *id + g[3] + g[1])
		last = call[1] + len(g[0])
	}
	out.WriteString(value[last:])
	return out.String(), nil
}

// dataTableValuesStep restores every backed-up table's values in a whole-backup restore that was asked to, once all they
// can name is there. A table whose values can't all be restored is passed over (skip): nothing after it needs them. One
// with a value that can't be mapped refuses the restore, before anything changes.
func (cr *ConnectRestore) dataTableValuesStep(ctx context.Context, m *mapper) error {
	if !cr.RestoreDataTableValues {
		return nil
	}
	x, err := m.sourceIndex(ctx, DataTables)
	if err != nil {
		return err
	}
	c := *cr
	c.onlyValues = true
	for _, r := range x.list {
		if err := c.restoreOne(ctx, m, DataTables, r.source, "", false); err != nil {
			if ctx.Err() != nil || errors.Is(err, ErrUnmapped) {
				return err
			}
			m.skip(err)
		}
	}
	return nil
}

// tableValueBatch is how many values one call writes. Connect's documentation gives no most, only that there must be one.
const tableValueBatch = 25

// restoreTableValues writes values, the backed-up table b's, to the instance's table id: those it lacks are added, those
// that differ changed, and those the backup doesn't have kept. Each change carries the lock version the value was read
// with, so a value changed meanwhile is a failure, and isn't overwritten. Nothing is tried again: a second restore reads
// everything afresh, and writes only what still differs.
func (cr *ConnectRestore) restoreTableValues(ctx context.Context, svc ConnectAPI, m *mapper, id *string, name string, b dataTableBackup, values []tableValue) error {
	attributes, err := cr.tableAttributes(ctx, svc, id)
	if err != nil {
		return fmt.Errorf("could not list the attributes of data table %q: %w", name, err)
	}
	live, err := wholeList(ctx, connect.NewListDataTableValuesPaginator(svc, &connect.ListDataTableValuesInput{
		InstanceId: cr.ConnectInstanceId, DataTableId: id, MaxResults: aws.Int32(contentPage),
	}), func(o *connect.ListDataTableValuesOutput) []types.DataTableValueSummary { return o.Values })
	if err != nil {
		return fmt.Errorf("could not list the values of data table %q: %w", name, withoutPath(err))
	}

	// An attribute renamed since the backup still has its new name in a dry run, which renamed nothing back
	names := map[string]string{}
	primary := map[string]bool{}
	for i, j := range m.matchAttributes(b.Attributes, attributes) {
		names[strings.ToLower(aws.ToString(attributes[j].Name))] = *b.Attributes[i].Name
	}
	backedUpName := func(n *string) string {
		if s, ok := names[strings.ToLower(aws.ToString(n))]; ok {
			return s
		}
		return aws.ToString(n)
	}
	for _, a := range attributes {
		if a.Primary {
			primary[strings.ToLower(backedUpName(a.Name))] = true
		}
	}
	// A dry run hasn't made the primary attributes an empty table lacks
	if want := primaryAttributes(b.Attributes); (len(live) > 0 || !cr.DryRun) && !sameNames(primary, want) {
		return fmt.Errorf("data table %q: its primary attributes in the instance aren't the backup's, so its records can't be "+
			"matched: its values aren't restored", name)
	}

	current := map[string]types.DataTableValueSummary{}
	for _, s := range live {
		attribute := backedUpName(s.AttributeName)
		if primary[strings.ToLower(attribute)] {
			continue
		}
		var record []types.PrimaryValue
		for _, p := range s.PrimaryValues {
			record = append(record, types.PrimaryValue{AttributeName: aws.String(backedUpName(p.AttributeName)), Value: p.Value})
		}
		current[valueKey(attribute, record)] = s
	}
	var add, change []tableValue
	same := 0
	for _, v := range values {
		now, ok := current[v.key()]
		delete(current, v.key())
		switch {
		case !ok:
			add = append(add, v)
		case aws.ToString(now.Value) == v.value:
			same++
		default:
			v.lock = now.LockVersion
			change = append(change, v)
		}
	}
	m.say("data table %q: values: %d to add, %d to change and %d the same; %d that aren't in the backup are kept", name,
		len(add), len(change), same, len(current))
	if n := bareRecords(b, values); n > 0 {
		m.say("data table %q: %d backed-up records have no value but their primary ones, so there's nothing to restore them with",
			name, n)
	}

	w := valueWriter{instance: cr.ConnectInstanceId, table: id, svc: svc, locked: b.ValueLockLevel != "" &&
		b.ValueLockLevel != types.DataTableLockLevelNone}
	// Changes first: their lock versions are as read, before this restore's own writes
	w.write(ctx, change, true)
	w.write(ctx, add, false)
	if len(w.failed) == 0 {
		return nil
	}
	const most = 10
	shown := w.failed
	more := ""
	if len(shown) > most {
		more = fmt.Sprintf(" and %d more", len(shown)-most)
		shown = shown[:most]
	}
	retry := "restore again to retry them"
	if cr.NewName != "" {
		retry = retryCreate
	}
	text := fmt.Sprintf("data table %q: %d of %d values weren't restored (%s): %s%s", name, len(w.failed),
		len(add)+len(change), retry, strings.Join(shown, "; "), more)
	return hiddenNumberError{errors.Join(append(w.errs, errValues)...), text}
}

// retryCreate is what to do about a table --create only partly made. Without --create, a restore would write to the table
// the backup was taken of, not the new one; with it again, Connect refuses the name while the new one has it.
const retryCreate = "to try again, delete it, then run the same restore; without --create it would overwrite the table " +
	"that was backed up, not this one"

// errValues is the error of a table some of whose values weren't restored
var errValues = errors.New("values weren't restored")

func sameNames(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for n := range a {
		if !b[n] {
			return false
		}
	}
	return true
}

// bareRecords counts the backed-up records none of values is in: a record is made by writing a value in it. The default
// one, which Connect lists too, with no primary values, isn't counted: it's there without being made.
func bareRecords(b dataTableBackup, values []tableValue) int {
	with := map[string]bool{}
	for _, v := range values {
		with[v.record] = true
	}
	n := 0
	for _, r := range b.PrimaryValues {
		if len(r.PrimaryValues) > 0 && !with[aws.ToString(r.RecordId)] {
			n++
		}
	}
	return n
}

// valueWriter writes a table's values in batches, and keeps what wasn't written
type valueWriter struct {
	instance, table *string
	svc             ConnectAPI
	// locked is set where the table checks lock versions
	locked  bool
	stopped bool
	failed  []string // each value not written, named by where, and why
	errs    []error  // the calls that failed whole
}

// writtenValue is one value of a batch's answer, whichever call gave it: Connect's message when it wasn't written
type writtenValue struct {
	key, attribute string
	record         []types.PrimaryValue
	lock           *types.DataTableLockVersion
	message        *string
}

func (w *valueWriter) fail(v tableValue, why string) { w.failed = append(w.failed, v.where()+": "+why) }

// write sends values, changing those in the table (update) or adding new ones. A value counts as written only when the
// answer says so. A call that fails counts its batch as not written, and the next goes on, unless it was denied or the
// restore was stopped: no later one is made then.
func (w *valueWriter) write(ctx context.Context, values []tableValue, update bool) {
	for start := 0; start < len(values); start += tableValueBatch {
		var batch []tableValue
		for _, v := range values[start:min(start+tableValueBatch, len(values))] {
			switch {
			case w.stopped:
				w.fail(v, "not tried")
			case update && w.locked && v.lock == nil:
				w.fail(v, "Connect gave no lock version for it, so a change to it meanwhile couldn't be told")
			default:
				batch = append(batch, v)
			}
		}
		if len(batch) == 0 {
			continue
		}
		done, refused, err := w.send(ctx, batch, update)
		if err != nil {
			err = withoutPath(err) // Connect's message can quote a value
			w.errs = append(w.errs, err)
			for _, v := range batch {
				w.fail(v, err.Error())
			}
			var denied *types.AccessDeniedException
			w.stopped = ctx.Err() != nil || errors.As(err, &denied)
			continue
		}
		wrote := map[string]bool{}
		for _, r := range done {
			wrote[r.key] = true
		}
		why := map[string]string{}
		for _, r := range refused {
			why[r.key] = refusal(aws.ToString(r.message))
		}
		for _, v := range batch {
			if reason, ok := why[v.key()]; ok {
				w.fail(v, reason)
			} else if !wrote[v.key()] {
				w.fail(v, "Connect didn't say it was written")
			}
		}
		if update {
			carryLocks(values[min(start+tableValueBatch, len(values)):], done)
		}
	}
}

// refusal is why Connect refused a value, told from its message, which isn't shown: it can quote the value
func refusal(message string) string {
	message = strings.ToLower(message)
	for _, word := range []string{"lock", "conflict", "version", "duplicate", "exist"} {
		if strings.Contains(message, word) {
			return "refused, as it looks to have been changed or added since it was read"
		}
	}
	return "refused by Connect (its message isn't shown, as it can hold the value)"
}

// carryLocks gives values still to be changed the versions this restore's own changes, done, moved what they share to:
// the table's, their record's and their attribute's. A version somebody else moved isn't in done, so it still conflicts.
func carryLocks(values []tableValue, done []writtenValue) {
	for i, v := range values {
		if v.lock == nil {
			continue
		}
		lock := *v.lock
		for _, r := range done {
			if r.lock == nil {
				continue
			}
			if lock.DataTable != nil && r.lock.DataTable != nil {
				lock.DataTable = r.lock.DataTable
			}
			if lock.PrimaryValues != nil && r.lock.PrimaryValues != nil && recordKey(r.record) == recordKey(v.primary) {
				lock.PrimaryValues = r.lock.PrimaryValues
			}
			if lock.Attribute != nil && r.lock.Attribute != nil && strings.EqualFold(r.attribute, v.attribute) {
				lock.Attribute = r.lock.Attribute
			}
		}
		values[i].lock = &lock
	}
}

// send makes one call for batch, and gives what it wrote and what it didn't
func (w *valueWriter) send(ctx context.Context, batch []tableValue, update bool) (done, refused []writtenValue, err error) {
	in := make([]types.DataTableValue, len(batch))
	for i, v := range batch {
		in[i] = types.DataTableValue{AttributeName: aws.String(v.attribute), Value: aws.String(v.value),
			PrimaryValues: v.primary, LockVersion: v.lock}
	}
	result := func(attribute *string, primary []types.PrimaryValue, lock *types.DataTableLockVersion, message *string) writtenValue {
		return writtenValue{key: valueKey(aws.ToString(attribute), primary), attribute: aws.ToString(attribute),
			record: primary, lock: lock, message: message}
	}
	if update {
		out, err := w.svc.BatchUpdateDataTableValue(ctx, &connect.BatchUpdateDataTableValueInput{
			InstanceId: w.instance, DataTableId: w.table, Values: in})
		if err != nil {
			return nil, nil, err
		}
		for _, r := range out.Successful {
			done = append(done, result(r.AttributeName, r.PrimaryValues, r.LockVersion, nil))
		}
		for _, r := range out.Failed {
			refused = append(refused, result(r.AttributeName, r.PrimaryValues, nil, r.Message))
		}
		return done, refused, nil
	}
	out, err := w.svc.BatchCreateDataTableValue(ctx, &connect.BatchCreateDataTableValueInput{
		InstanceId: w.instance, DataTableId: w.table, Values: in})
	if err != nil {
		return nil, nil, err
	}
	for _, r := range out.Successful {
		done = append(done, result(r.AttributeName, r.PrimaryValues, r.LockVersion, nil))
	}
	for _, r := range out.Failed {
		refused = append(refused, result(r.AttributeName, r.PrimaryValues, nil, r.Message))
	}
	return done, refused, nil
}
