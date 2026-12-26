package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// metricContent is one of a metric's definitions as restore writes it: the published one or the saved one
type metricContent struct {
	types.MetricDefinition
	status types.MetricStatus
}

// id is what an update of this definition names: the metric's ID alone for the published one, qualified for the saved
func (c metricContent) id(metricID *string) *string {
	if c.status == types.MetricStatusPublished {
		return metricID
	}
	return aws.String(aws.ToString(metricID) + metricSaved)
}

// restoreMetric restores a custom metric's file (as backupMetric writes it) in place, by the metric's ID (in another
// instance, the custom metric of its name there), or with --create as a new metric of that name. A file with Published
// (a metric published, then edited and saved) has its published definition written first and its newest over it as the
// saved one, so the metric gets both back. Each is its description, calculation, unit and trend. What the filters name
// by ID or ARN is mapped (mapMetric) before anything changes. Its tags are added last (tags.go).
func (cr *ConnectRestore) restoreMetric(ctx context.Context) error {
	var b metricBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	if b.Id == nil || b.Name == nil || b.MetricCalculation == nil {
		return errors.New("no Id, Name and MetricCalculation in metric source " + cr.Source)
	}
	if b.Type != "" && b.Type != types.MetricTypeCustomerManaged {
		log.Printf("metric %q is of type %q, not CUSTOMER_MANAGED: restore can't make or change it, so it's left as it is",
			*b.Name, b.Type)
		return nil
	}
	m := cr.mapper(b.Arn)
	svc := cr.connectAPI()

	var contents []metricContent
	if b.Status != types.MetricStatusPublished && b.Published != nil && b.Published.MetricCalculation != nil {
		contents = append(contents, metricContent{*b.Published, types.MetricStatusPublished})
	}
	status := b.Status
	if status == "" {
		status = types.MetricStatusSaved
	}
	contents = append(contents, metricContent{b.MetricDefinition, status})
	for i := range contents {
		c := &contents[i]
		var err error
		if c.MetricCalculation, err = m.mapMetric(ctx, c.MetricCalculation); err != nil {
			return fmt.Errorf("metric %q: %w", *b.Name, err)
		}
		// In another instance the metric is matched by its newest name, so that's the only one it's given: a restore run
		// again finds it, whichever of its names Connect lists
		if cr.NewName != "" {
			c.Name = aws.String(cr.NewName)
		} else if c.Name == nil || !m.sameInstance() {
			c.Name = b.Name
		}
	}

	if cr.NewName != "" {
		first := contents[0]
		out, err := svc.CreateMetric(ctx, &connect.CreateMetricInput{
			InstanceId: cr.ConnectInstanceId, Name: first.Name, Description: first.Description,
			MetricCalculation: first.MetricCalculation, Unit: first.Unit,
			PositiveTrendIndicator: first.PositiveTrendIndicator, Status: first.status, Tags: restoredTags(b.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create metric: %w", err)
		}
		if out.MetricId == nil {
			return errors.New("could not create metric: Connect returned no metric ID")
		}
		m.made(Metrics, objectRef{id: *b.Id, name: cr.NewName, own: cr.NewName}, out.MetricId)
		if len(contents) > 1 {
			if err := cr.updateMetric(ctx, svc, out.MetricId, contents[1]); err != nil {
				return fmt.Errorf("metric %q made, but only its published definition is restored, its newer saved definition "+
					"isn't: %w", cr.NewName, err)
			}
		}
		return nil // made with its tags
	}

	id, err := m.objectID(ctx, Metrics, b.Id, *b.Name)
	if err != nil {
		return err
	}
	if m.isMadeFrom(id, cr.Source) {
		return nil // made by this restore's create pass (restore --all --create-missing), with everything
	}
	for i, c := range contents {
		if err := cr.updateMetric(ctx, svc, id, c); err != nil {
			if i > 0 {
				return fmt.Errorf("metric %q: only its published definition is restored, its newer saved definition isn't: %w",
					*b.Name, err)
			}
			return fmt.Errorf("metric %q: %w", *b.Name, err)
		}
	}
	if err := cr.restoreTags(ctx, svc, b.Arn, id, b.Tags); err != nil {
		return fmt.Errorf("metric %q: %w", *b.Name, err)
	}
	return nil
}

// updateMetric writes one of a metric's definitions over the one the metric id has: its calculation, then its name and
// description
func (cr *ConnectRestore) updateMetric(ctx context.Context, svc ConnectAPI, id *string, c metricContent) error {
	if _, err := svc.UpdateMetricContent(ctx, &connect.UpdateMetricContentInput{
		InstanceId: cr.ConnectInstanceId, MetricId: c.id(id), MetricCalculation: c.MetricCalculation, Unit: c.Unit,
		PositiveTrendIndicator: c.PositiveTrendIndicator,
	}); err != nil {
		return fmt.Errorf("could not update metric content (%s): %w", c.status, err)
	}
	if _, err := svc.UpdateMetricMetadata(ctx, &connect.UpdateMetricMetadataInput{
		InstanceId: cr.ConnectInstanceId, MetricId: c.id(id), Name: c.Name, Description: c.Description,
	}); err != nil {
		return fmt.Errorf("could not update metric name and description (%s): %w", c.status, err)
	}
	return nil
}

// mapMetric is a metric's calculation with the IDs and ARNs its components and their filters name mapped into the
// target (mapValue). Connect takes only its own metrics in a component, the same in every instance, but one naming a
// custom metric would be mapped to the target's of its name, or refused.
func (m *mapper) mapMetric(ctx context.Context, calculation *types.MetricCalculation) (*types.MetricCalculation, error) {
	c := *calculation
	c.CalculationComponents = slices.Clone(c.CalculationComponents)
	var errs []error
	value := func(s string) string {
		mapped, err := m.mapValue(ctx, s, nil, false)
		errs = append(errs, err)
		return mapped
	}
	for i := range c.CalculationComponents {
		component := &c.CalculationComponents[i]
		if component.MetricId != nil {
			component.MetricId = aws.String(value(*component.MetricId))
		}
		component.MetricFilters = slices.Clone(component.MetricFilters)
		for j := range component.MetricFilters {
			f := &component.MetricFilters[j]
			if f.StringCondition == nil {
				continue
			}
			condition := *f.StringCondition
			condition.Values = slices.Clone(condition.Values)
			for k := range condition.Values {
				condition.Values[k] = value(condition.Values[k])
			}
			f.StringCondition = &condition
		}
	}
	return &c, errors.Join(errs...)
}

var (
	// qualifiedIDPattern is an object's ID, and any version or alias after it
	qualifiedIDPattern = regexp.MustCompile(uuidPart + `(:[0-9A-Za-z$_-]+)?`)
	// anyARNPattern is any service's ARN, to its end
	anyARNPattern = regexp.MustCompile(`arn:aws[a-z-]*:[^\s"'\\,;(){}<>]+`)
	// valueRefs are the types an ID in a metric's filters or a test case is looked for among
	valueRefs = slices.Concat(ruleFunctionRefs, []ConnectElement{Views, EmailAddresses, DataTables, Metrics,
		ExtractionDefinitions})
)

// mapValue maps what one string of a metric or a test case names into the target: its ARNs as a flow's content's are
// (mapContent), and each ID that stands alone, if it's a backed-up object's, to the target's object of the same name.
// Those in own aren't objects', and are left. Any other ID can't be matched in another instance, so it's refused, or
// left if lenient. In the instance the backup came from, only the IDs of objects this restore made again are changed.
func (m *mapper) mapValue(ctx context.Context, value string, own map[string]bool, lenient bool) (string, error) {
	mapped, err := m.mapContent(ctx, &value)
	if err != nil {
		return value, err
	}
	s := *mapped
	arns := anyARNPattern.FindAllStringIndex(s, -1) // mapped already, or another service's
	var out strings.Builder
	var errs []error
	last := 0
	for _, loc := range qualifiedIDPattern.FindAllStringSubmatchIndex(s, -1) {
		id := s[loc[2]:loc[3]]
		if own[id] || inSpan(loc[2:4], arns) || !standsAlone(s, loc[2:4]) {
			continue
		}
		to, known, err := m.mapKnownID(ctx, id, s[loc[3]:loc[1]])
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !known {
			if !lenient {
				errs = append(errs, fmt.Errorf("%w: it names %s, which is no object's in the backup, so it can't be matched in "+
					"instance %s", ErrUnmapped, id, m.target.id))
			}
			continue
		}
		out.WriteString(s[last:loc[0]] + to)
		last = loc[1]
	}
	if err := errors.Join(errs...); err != nil {
		return value, err
	}
	return out.String() + s[last:], nil
}

// mapKnownID is the target's ID for id, qualified as it was, and whether id is the instance's or an object's the backup
// holds. In the instance the backup came from every ID is known, and changed only for an object this restore made.
func (m *mapper) mapKnownID(ctx context.Context, id, qualifier string) (string, bool, error) {
	mapAs := func(element ConnectElement) (string, bool, error) {
		ref, suffix := id, qualifier
		if element == Flows || element == FlowModules {
			ref, suffix = id+qualifier, ""
		}
		mapped, err := m.refID(ctx, element, &ref, "")
		if err != nil {
			return "", true, err
		}
		return *mapped + suffix, true, nil
	}
	for _, element := range valueRefs {
		if _, ok := m.created[element][id]; ok {
			return mapAs(element)
		}
	}
	if m.sameInstance() {
		return id + qualifier, true, nil
	}
	if id == m.source.id {
		return m.target.id + qualifier, true, nil
	}
	for _, element := range valueRefs {
		x, err := m.sourceIndex(ctx, element)
		if err != nil {
			return "", false, err
		}
		if _, ok := x.byID[id]; ok {
			return mapAs(element)
		}
	}
	return "", false, nil
}
