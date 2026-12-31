// Package alerts evaluates alert rules on the server, from stored
// summaries, whether or not anyone has the dashboard open (#122, #155,
// discussion #176). One scheduler among the processes sharing a store
// holds a lease and evaluates each rule's latest closed window; the
// outcome and any event it raises commit in one transaction, so a breach
// fires once however many processes, restarts or manual runs see it.
package alerts

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Parameters a rule can watch, in the order of the v3 type
// (dashboard/server/alerts/types.ts).
var Parameters = []string{
	"top_ips", "top_locations", "top_routes", "top_status_codes", "top_user_agents", "top_routers",
	"top_services", "top_hosts", "error_rate", "response_time", "request_count", "request_rate",
	"parser_unknown_ratio", "parser_error_ratio", "top_request_addresses", "top_client_ips",
}

// ThresholdParameters are the parameters a threshold compares; the others
// are lists a report shows.
var ThresholdParameters = []string{
	"error_rate", "response_time", "request_count", "request_rate", "parser_unknown_ratio", "parser_error_ratio",
}

// Intervals are the report intervals of interval rules.
var Intervals = map[string]time.Duration{
	"5m": 5 * time.Minute, "15m": 15 * time.Minute, "30m": 30 * time.Minute, "1h": time.Hour,
	"6h": 6 * time.Hour, "12h": 12 * time.Hour, "24h": 24 * time.Hour,
}

// Bounds of a rule.
const (
	MaxNameLength        = 256
	MaxDescriptionLength = 2048
	MaxWindowMinutes     = 24 * 60
	MinLimit, MaxLimit   = 1, 50
	DefaultLimit         = 5
	MaxDestinations      = 20
	// DefaultScheduleTime is a daily summary's time when none is given.
	DefaultScheduleTime = "09:00"
)

var scheduleTime = regexp.MustCompile(`^([01]\d|2[0-3]):([0-5]\d)$`)

// FieldError is a rule field the server refuses.
type FieldError struct {
	Field, Reason string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Reason }

func fieldErr(field, format string, args ...any) error {
	return &FieldError{Field: field, Reason: fmt.Sprintf(format, args...)}
}

// Normalize checks a rule as v3's validateRulePayload did and fills the
// same defaults, with the bounds v4 adds (recorded in the T13.1 parity
// table): a name and description length, at most one entry per parameter,
// limits within 1–50 instead of clamped, windows up to one day, no
// threshold on a list parameter, and the interval or schedule dropped from
// a trigger that does not use it.
func Normalize(in store.RuleInput) (store.RuleInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.AgentID = strings.TrimSpace(in.AgentID)
	switch {
	case in.Name == "":
		return in, fieldErr("name", "is required")
	case len(in.Name) > MaxNameLength:
		return in, fieldErr("name", "is longer than %d characters", MaxNameLength)
	case len(in.Description) > MaxDescriptionLength:
		return in, fieldErr("description", "is longer than %d characters", MaxDescriptionLength)
	}
	switch in.TriggerType {
	case store.TriggerInterval, store.TriggerThreshold, store.TriggerDailySummary:
	default:
		return in, fieldErr("triggerType", "must be interval, threshold or daily_summary")
	}
	if len(in.DestinationIDs) == 0 {
		return in, fieldErr("destinationIds", "at least one destination must be selected")
	}
	if len(in.DestinationIDs) > MaxDestinations {
		return in, fieldErr("destinationIds", "at most %d destinations", MaxDestinations)
	}
	for i, id := range in.DestinationIDs {
		if slices.Contains(in.DestinationIDs[:i], id) {
			return in, fieldErr("destinationIds", "destination %s is listed twice", id)
		}
	}
	if len(in.Parameters) == 0 {
		return in, fieldErr("parameters", "at least one parameter must be enabled")
	}
	enabled, withThreshold := 0, 0
	for i, p := range in.Parameters {
		f := fmt.Sprintf("parameters[%d]", i)
		if !slices.Contains(Parameters, p.Parameter) {
			return in, fieldErr(f+".parameter", "unsupported alert parameter: %s", p.Parameter)
		}
		if slices.ContainsFunc(in.Parameters[:i], func(o store.RuleParameter) bool { return o.Parameter == p.Parameter }) {
			return in, fieldErr(f+".parameter", "%s is listed twice", p.Parameter)
		}
		if p.Limit != nil && (*p.Limit < MinLimit || *p.Limit > MaxLimit) {
			return in, fieldErr(f+".limit", "must be from %d to %d", MinLimit, MaxLimit)
		}
		if p.Threshold != nil && !slices.Contains(ThresholdParameters, p.Parameter) {
			return in, fieldErr(f+".threshold", "%s is a list and takes no threshold", p.Parameter)
		}
		if p.Enabled {
			enabled++
			if p.Threshold != nil {
				withThreshold++
			}
		}
	}
	if enabled == 0 {
		return in, fieldErr("parameters", "at least one parameter must be enabled")
	}
	if in.TriggerType == store.TriggerThreshold && withThreshold == 0 {
		return in, fieldErr("parameters", "threshold alerts require at least one threshold parameter")
	}
	if in.ConditionOperator == "" {
		in.ConditionOperator = store.ConditionAny
	}
	if in.ConditionOperator != store.ConditionAny && in.ConditionOperator != store.ConditionAll {
		return in, fieldErr("match", "must be any or all")
	}
	switch {
	case in.SnapshotWindowMinutes < 0:
		return in, fieldErr("windowMinutes", "must be positive")
	case in.SnapshotWindowMinutes == 0 && in.TriggerType == store.TriggerDailySummary:
		in.SnapshotWindowMinutes = MaxWindowMinutes
	case in.SnapshotWindowMinutes == 0:
		in.SnapshotWindowMinutes = 5
	case in.SnapshotWindowMinutes < 60 && in.TriggerType == store.TriggerDailySummary:
		// v3 widened a daily summary under an hour to the whole day.
		in.SnapshotWindowMinutes = MaxWindowMinutes
	case in.SnapshotWindowMinutes > MaxWindowMinutes:
		return in, fieldErr("windowMinutes", "must be at most %d", MaxWindowMinutes)
	}
	switch in.TriggerType {
	case store.TriggerInterval:
		if _, ok := Intervals[in.Interval]; !ok {
			return in, fieldErr("interval", "must be one of 5m, 15m, 30m, 1h, 6h, 12h, or 24h")
		}
		in.ScheduleTimeUTC = ""
	case store.TriggerDailySummary:
		if in.ScheduleTimeUTC == "" {
			in.ScheduleTimeUTC = DefaultScheduleTime
		}
		if !scheduleTime.MatchString(in.ScheduleTimeUTC) {
			return in, fieldErr("scheduleTimeUtc", "must be HH:mm in UTC")
		}
		in.Interval = ""
	default:
		// A threshold rule runs every closed minute; a stray interval or
		// schedule would only mislead, so it is dropped as v3 ignored it.
		in.Interval, in.ScheduleTimeUTC = "", ""
	}
	return in, nil
}

// ruleLimit is a parameter's list length, v3's default 5.
func ruleLimit(p store.RuleParameter) int {
	if p.Limit == nil {
		return DefaultLimit
	}
	return int(min(max(*p.Limit, MinLimit), MaxLimit))
}
