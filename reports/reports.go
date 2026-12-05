package reports

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"

	"app/tenancy"
)

type Spec struct {
	Object     string `json:"object" jsonschema:"enum=deals,enum=contacts,enum=companies,enum=activities,enum=messages"`
	Measure    string `json:"measure" jsonschema:"enum=count,enum=value,enum=average_value,enum=weighted_value,enum=win_rate,description=value and the ones after it are for deals only"`
	GroupBy    string `json:"group_by" jsonschema:"enum=none,enum=stage,enum=pipeline,enum=owner,enum=status,enum=reason,enum=month,enum=week,enum=company,enum=forecast,enum=kind,enum=channel,enum=direction,enum=city,enum=country"`
	DateField  string `json:"date_field" jsonschema:"enum=created,enum=closed,enum=expected_close,enum=due,enum=completed,enum=sent,description=Which date the period and month or week grouping use"`
	Period     string `json:"period" jsonschema:"enum=all,enum=this_month,enum=last_month,enum=this_quarter,enum=last_quarter,enum=this_year,enum=last_year,enum=last_30_days,enum=last_90_days,enum=last_12_months"`
	Status     string `json:"status" jsonschema:"enum=any,enum=open,enum=won,enum=lost,description=Deals only"`
	Chart      string `json:"chart" jsonschema:"enum=bar,enum=column,enum=number,enum=table"`
	OwnerID    string `json:"owner_id" jsonschema:"description=A member's id to narrow to\\, or empty"`
	PipelineID string `json:"pipeline_id" jsonschema:"description=A pipeline's id to narrow deals to\\, or empty"`
}

type Row struct {
	Key   string  `json:"key"`
	Label string  `json:"label"`
	Value float64 `json:"value"`
}

type Result struct {
	Spec      Spec    `json:"spec"`
	Rows      []Row   `json:"rows"`
	Total     float64 `json:"total"`
	Truncated bool    `json:"truncated"`
	Unit      string  `json:"unit"`
	Currency  string  `json:"currency"`
	Title     string  `json:"title"`
}

type shape struct {
	table, owner, label string
	dates               map[string]string
	groups              map[string]group
	measures            []string
	defaultDate         string
}

type group struct {
	key, label, join, order string
	timeline                bool
}

var shapes = map[string]shape{
	"deals": {
		table: "deals", owner: "t.owner_id", label: "deals",
		dates:       map[string]string{"created": "t.created_at", "closed": "t.closed_at", "expected_close": "t.expected_close_on::timestamp"},
		defaultDate: "created",
		measures:    []string{"count", "value", "average_value", "weighted_value", "win_rate"},
		groups: map[string]group{
			"stage":    {key: "s.id::text", label: "s.name", order: "min(p.position), min(s.position)"},
			"pipeline": {key: "p.id::text", label: "p.name", order: "min(p.position)"},
			"owner":    {key: "coalesce(u.id::text, '')", label: "coalesce(u.name, 'No owner')", join: "LEFT JOIN users u ON u.id = t.owner_id"},
			"status":   {key: "t.status", label: "initcap(t.status)"},
			"company":  {key: "coalesce(o.id::text, '')", label: "coalesce(o.name, 'No company')", join: "LEFT JOIN companies o ON o.workspace_id = t.workspace_id AND o.id = t.company_id"},
			"reason":   {key: "coalesce(t.won_reason, t.lost_reason, '')", label: "coalesce(t.won_reason, t.lost_reason, 'No reason given')"},
			"forecast": {key: "coalesce(t.forecast_category, '')", label: "coalesce(initcap(replace(t.forecast_category, '_', ' ')), 'From the stage')"},
		},
	},
	"contacts": {
		table: "contacts", owner: "t.owner_id", label: "contacts",
		dates:       map[string]string{"created": "t.created_at"},
		defaultDate: "created",
		measures:    []string{"count"},
		groups: map[string]group{
			"owner":   {key: "coalesce(u.id::text, '')", label: "coalesce(u.name, 'No owner')", join: "LEFT JOIN users u ON u.id = t.owner_id"},
			"company": {key: "coalesce(o.id::text, '')", label: "coalesce(o.name, 'No company')", join: "LEFT JOIN companies o ON o.workspace_id = t.workspace_id AND o.id = t.company_id"},
		},
	},
	"companies": {
		table: "companies", owner: "t.owner_id", label: "companies",
		dates:       map[string]string{"created": "t.created_at"},
		defaultDate: "created",
		measures:    []string{"count"},
		groups: map[string]group{
			"owner":          {key: "coalesce(u.id::text, '')", label: "coalesce(u.name, 'No owner')", join: "LEFT JOIN users u ON u.id = t.owner_id"},
			"city":           {key: "coalesce(lower(t.city), '')", label: "coalesce(min(t.city), 'No city')"},
			"country":        {key: "coalesce(t.country, '')", label: "coalesce(t.country, 'No country')"},
			"website_status": {key: "coalesce(t.website_status, '')", label: "coalesce(initcap(replace(t.website_status, '_', ' ')), 'Unchecked')"},
		},
	},
	"activities": {
		table: "activities", owner: "t.assignee_id", label: "activities",
		dates:       map[string]string{"created": "t.created_at", "due": "t.due_at", "completed": "t.completed_at"},
		defaultDate: "created",
		measures:    []string{"count"},
		groups: map[string]group{
			"owner": {key: "coalesce(u.id::text, '')", label: "coalesce(u.name, 'Nobody')", join: "LEFT JOIN users u ON u.id = t.assignee_id"},
			"kind":  {key: "t.kind", label: "initcap(t.kind)"},
		},
	},
	"messages": {
		table: "messages", owner: "t.user_id", label: "messages",
		dates:       map[string]string{"sent": "t.sent_at"},
		defaultDate: "sent",
		measures:    []string{"count"},
		groups: map[string]group{
			"owner":     {key: "coalesce(u.id::text, '')", label: "coalesce(u.name, 'Nobody')", join: "LEFT JOIN users u ON u.id = t.user_id"},
			"channel":   {key: "t.channel", label: "initcap(t.channel)"},
			"direction": {key: "t.direction", label: "initcap(t.direction)"},
		},
	},
}

var (
	periods = []string{"all", "this_month", "last_month", "this_quarter", "last_quarter", "this_year", "last_year", "last_30_days", "last_90_days", "last_12_months"}
	charts  = []string{"bar", "column", "number", "table"}
)

func Normalize(spec Spec) (Spec, error) {
	object, ok := shapes[spec.Object]
	if !ok {
		return spec, fmt.Errorf("reports cover deals, contacts, companies, activities and messages, not %q", spec.Object)
	}
	if spec.Measure == "" {
		spec.Measure = "count"
	}
	if !slices.Contains(object.measures, spec.Measure) {
		return spec, fmt.Errorf("%s can only be counted", object.label)
	}
	if spec.DateField == "" {
		spec.DateField = object.defaultDate
		if spec.Object == "deals" && spec.Measure == "win_rate" {
			spec.DateField = "closed"
		}
	}
	if _, ok := object.dates[spec.DateField]; !ok {
		return spec, fmt.Errorf("%s have no %s date", object.label, strings.ReplaceAll(spec.DateField, "_", " "))
	}
	if spec.GroupBy == "" {
		spec.GroupBy = "none"
	}
	if _, ok := object.groups[spec.GroupBy]; !ok && !slices.Contains([]string{"none", "month", "week"}, spec.GroupBy) {
		return spec, fmt.Errorf("%s cannot be grouped by %s", object.label, spec.GroupBy)
	}
	if spec.Period == "" {
		spec.Period = "all"
	}
	if !slices.Contains(periods, spec.Period) {
		return spec, fmt.Errorf("unknown period %q", spec.Period)
	}
	if spec.Status == "" || spec.Object != "deals" {
		spec.Status = "any"
	}
	if !slices.Contains([]string{"any", "open", "won", "lost"}, spec.Status) {
		return spec, fmt.Errorf("unknown deal status %q", spec.Status)
	}
	if !slices.Contains(charts, spec.Chart) {
		spec.Chart = "bar"
		if spec.GroupBy == "none" {
			spec.Chart = "number"
		} else if spec.GroupBy == "month" || spec.GroupBy == "week" {
			spec.Chart = "column"
		}
	}
	for _, id := range []string{spec.OwnerID, spec.PipelineID} {
		if id != "" {
			if _, err := uuid.Parse(id); err != nil {
				return spec, errors.New("owner and pipeline must be ids")
			}
		}
	}
	if spec.Object != "deals" {
		spec.PipelineID = ""
	}

	return spec, nil
}

func Run(ctx context.Context, tenant tenancy.Tenant, spec Spec) (Result, error) {
	spec, err := Normalize(spec)
	if err != nil {
		return Result{}, err
	}
	object := shapes[spec.Object]
	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		zone = time.UTC
	}
	dateColumn := object.dates[spec.DateField]

	joins := []string{}
	if spec.Object == "deals" {
		joins = append(joins,
			"JOIN pipeline_stages s ON s.workspace_id = t.workspace_id AND s.id = t.pipeline_stage_id",
			"JOIN pipelines p ON p.workspace_id = s.workspace_id AND p.id = s.pipeline_id")
	}
	where := []string{"t.workspace_id = ?", "t.deleted_at IS NULL"}
	args := []any{tenant.WorkspaceID}
	if spec.Status != "any" {
		where = append(where, "t.status = ?")
		args = append(args, spec.Status)
	}
	if spec.OwnerID != "" {
		where = append(where, object.owner+" = ?")
		args = append(args, spec.OwnerID)
	}
	if spec.PipelineID != "" {
		where = append(where, "p.id = ?")
		args = append(args, spec.PipelineID)
	}
	if from, to, bounded := window(date.Now(ctx).In(zone), spec.Period); bounded {
		where = append(where, dateColumn+" >= ? AND "+dateColumn+" < ?")
		args = append(args, from, to)
	}

	measure := map[string]string{
		"count":          "count(*)::float8",
		"value":          "coalesce(sum(t.base_value_minor), 0)::float8",
		"average_value":  "coalesce(avg(t.base_value_minor), 0)::float8",
		"weighted_value": "coalesce(sum(t.base_value_minor * s.probability / 100.0), 0)::float8",
		"win_rate":       "coalesce(100.0 * count(*) FILTER (WHERE t.status = 'won') / nullif(count(*) FILTER (WHERE t.status IN ('won', 'lost')), 0), 0)::float8",
	}[spec.Measure]

	var chosen group
	switch spec.GroupBy {
	case "none":
		chosen = group{key: "''", label: "'All'"}
	case "month", "week":
		bucket := fmt.Sprintf("date_trunc('%s', (%s) AT TIME ZONE '%s')", spec.GroupBy, dateColumn, zone.String())
		chosen = group{key: "to_char(" + bucket + ", 'YYYY-MM-DD')", label: "to_char(" + bucket + ", 'YYYY-MM-DD')", timeline: true}
		where = append(where, dateColumn+" IS NOT NULL")
	default:
		chosen = object.groups[spec.GroupBy]
		if chosen.join != "" {
			joins = append(joins, chosen.join)
		}
	}

	order := "value DESC, key"
	limit := 25
	switch {
	case chosen.timeline:
		order, limit = "key DESC", 60
	case chosen.order != "":
		order = chosen.order
	}
	labelExpr := chosen.label
	if !strings.HasPrefix(labelExpr, "coalesce(min(") {
		labelExpr = "min(" + labelExpr + ")"
	}

	from, filter := object.table+" t "+strings.Join(joins, " "), strings.Join(where, " AND ")
	grouped := fmt.Sprintf(`SELECT %s AS key, %s AS label, %s AS value FROM %s WHERE %s GROUP BY 1 ORDER BY %s LIMIT %d`,
		chosen.key, labelExpr, measure, from, filter, order, limit+1)
	whole := fmt.Sprintf(`SELECT %s FROM %s WHERE %s`, measure, from, filter)

	var total float64
	rows, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]Row, error) {
		rows, err := db.Select[Row](ctx, grouped, args...)
		if err != nil {
			return nil, err
		}
		total, err = db.SelectOne[float64](ctx, whole, args...)
		return rows, err
	})
	if err != nil {
		return Result{}, err
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	if chosen.timeline {
		slices.Reverse(rows)
	}

	unit := "count"
	switch spec.Measure {
	case "value", "average_value", "weighted_value":
		unit = "money"
	case "win_rate":
		unit = "percent"
	}

	return Result{Spec: spec, Rows: rows, Total: total, Truncated: truncated, Unit: unit, Currency: tenant.Currency, Title: Describe(spec)}, nil
}

func Describe(spec Spec) string {
	measures := map[string]string{
		"count": "Number of " + spec.Object, "value": "Value of deals", "average_value": "Average deal value",
		"weighted_value": "Weighted value of deals", "win_rate": "Win rate",
	}
	title := measures[spec.Measure]
	if spec.Status != "any" && spec.Object == "deals" {
		title += ", " + spec.Status
	}
	if spec.GroupBy != "none" {
		title += " by " + spec.GroupBy
	}
	if spec.Period != "all" {
		title += ", " + strings.ReplaceAll(spec.Period, "_", " ")
	}

	return title
}

func window(now time.Time, period string) (time.Time, time.Time, bool) {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	quarter := time.Date(now.Year(), time.Month((int(now.Month())-1)/3*3+1), 1, 0, 0, 0, 0, now.Location())
	year := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, now.Location())

	switch period {
	case "this_month":
		return month, month.AddDate(0, 1, 0), true
	case "last_month":
		return month.AddDate(0, -1, 0), month, true
	case "this_quarter":
		return quarter, quarter.AddDate(0, 3, 0), true
	case "last_quarter":
		return quarter.AddDate(0, -3, 0), quarter, true
	case "this_year":
		return year, year.AddDate(1, 0, 0), true
	case "last_year":
		return year.AddDate(-1, 0, 0), year, true
	case "last_30_days":
		return day.AddDate(0, 0, -29), day.AddDate(0, 0, 1), true
	case "last_90_days":
		return day.AddDate(0, 0, -89), day.AddDate(0, 0, 1), true
	case "last_12_months":
		return month.AddDate(0, -11, 0), month.AddDate(0, 1, 0), true
	}

	return time.Time{}, time.Time{}, false
}
