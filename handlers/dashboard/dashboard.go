package dashboard

import (
	"context"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/handlers/forecast"
	"app/handlers/reports"
	"app/models"
	"app/tenancy"
)

type Pipeline struct {
	OpenDeals          int64 `json:"open_deals"`
	OpenValueMinor     int64 `json:"open_value_minor"`
	WeightedValueMinor int64 `json:"weighted_value_minor"`
}

type Closed struct {
	WonDeals      int64 `json:"won_deals"`
	WonValueMinor int64 `json:"won_value_minor"`
	LostDeals     int64 `json:"lost_deals"`
}

type Cycle struct {
	WonDeals         int64    `json:"won_deals"`
	LostDeals        int64    `json:"lost_deals"`
	AverageWonMinor  int64    `json:"average_won_minor"`
	AverageCycleDays *float64 `json:"average_cycle_days"`
}

type MonthTotal struct {
	Month         date.Date `json:"month"`
	WonDeals      int64     `json:"won_deals"`
	WonValueMinor int64     `json:"won_value_minor"`
}

type StageTotal struct {
	PipelineID  uuid.UUID `json:"pipeline_id"`
	Pipeline    string    `json:"pipeline"`
	StageID     uuid.UUID `json:"stage_id"`
	Stage       string    `json:"stage"`
	Probability int16     `json:"probability"`
	Deals       int64     `json:"deals"`
	ValueMinor  int64     `json:"value_minor"`
}

type PartnerTotal struct {
	PartnerID      uuid.UUID `json:"partner_id"`
	Partner        string    `json:"partner"`
	WonDeals       int64     `json:"won_deals"`
	WonValueMinor  int64     `json:"won_value_minor"`
	OpenValueMinor int64     `json:"open_value_minor"`
}

type ForecastTotal struct {
	Label         string `json:"label"`
	QuotaMinor    int64  `json:"quota_minor"`
	WonMinor      int64  `json:"won_minor"`
	CommitMinor   int64  `json:"commit_minor"`
	BestCaseMinor int64  `json:"best_case_minor"`
	PipelineMinor int64  `json:"pipeline_minor"`
}

type AtRisk struct {
	ID           uuid.UUID `json:"id"`
	Title        string    `json:"title"`
	Organization *string   `json:"organization"`
	Owner        string    `json:"owner"`
	ValueMinor   int64     `json:"value_minor"`
	HealthScore  int16     `json:"health_score"`
	Reasons      *string   `json:"reasons"`
}

type Waiting struct {
	MessageID uuid.UUID  `json:"message_id"`
	ContactID uuid.UUID  `json:"contact_id"`
	Contact   string     `json:"contact"`
	Channel   string     `json:"channel"`
	Preview   *string    `json:"preview"`
	Intent    *string    `json:"intent"`
	SentAt    time.Time  `json:"sent_at"`
	DealID    *uuid.UUID `json:"deal_id"`
}

type InboxTotal struct {
	Awaiting int64     `json:"awaiting"`
	Buying   int64     `json:"buying"`
	Oldest   []Waiting `json:"oldest"`
}

const awaitingReply = `FROM (
        SELECT DISTINCT ON (m.contact_id) m.id, m.contact_id, m.channel, m.direction, coalesce(m.subject, m.snippet) AS preview,
            m.ai_intent, m.sent_at, m.deal_id
        FROM messages m
        WHERE m.workspace_id = ? AND m.deleted_at IS NULL AND m.contact_id IS NOT NULL AND m.sent_at >= ?
        ORDER BY m.contact_id, m.sent_at DESC, m.id DESC
    ) latest
    JOIN contacts c ON c.workspace_id = ? AND c.id = latest.contact_id AND c.deleted_at IS NULL
    WHERE latest.direction = 'inbound'`

type Periods struct {
	MonthStart   time.Time `json:"month_start"`
	QuarterStart time.Time `json:"quarter_start"`
	Timezone     string    `json:"timezone"`
}

const closedSince = `SELECT count(*) FILTER (WHERE status = 'won')::bigint AS won_deals,
        coalesce(sum(base_value_minor) FILTER (WHERE status = 'won'), 0)::bigint AS won_value_minor,
        count(*) FILTER (WHERE status = 'lost')::bigint AS lost_deals
 FROM deals
 WHERE workspace_id = ? AND deleted_at IS NULL AND closed_at >= ?`

func Show(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		return web.Fail(err)
	}

	now := date.Now(r).UTC()
	today := date.Of(now.In(zone))
	firstOfMonth := date.Date{Year: today.Year, Month: today.Month, Day: 1}
	quarterMonth := (today.Month-1)/3*3 + 1

	monthStart := midnight(firstOfMonth, zone).UTC()
	quarterStart := midnight(date.Date{Year: today.Year, Month: quarterMonth, Day: 1}, zone).UTC()
	ninetyDaysAgo := now.AddDate(0, 0, -90)
	sixMonthsAgo := midnight(firstOfMonth.AddMonths(-5), zone).UTC()
	todayEnd := midnight(today.AddDays(1), zone).UTC()
	fortnight := date.Of(now.AddDate(0, 0, 14).In(zone))
	workspaceID := tenant.WorkspaceID

	props, err := tenancy.RunValue(r, workspaceID, func(ctx context.Context) (inertia.Props, error) {
		pipeline, err := db.SelectOne[Pipeline](ctx,
			`SELECT count(*)::bigint AS open_deals,
			        coalesce(sum(d.base_value_minor), 0)::bigint AS open_value_minor,
			        coalesce(sum(round(d.base_value_minor * s.probability / 100.0)), 0)::bigint AS weighted_value_minor
			 FROM deals d
			 JOIN pipeline_stages s ON s.workspace_id = d.workspace_id AND s.id = d.pipeline_stage_id
			 WHERE d.workspace_id = ? AND d.deleted_at IS NULL AND d.status = 'open'`,
			workspaceID)
		if err != nil {
			return nil, err
		}

		thisMonth, err := db.SelectOne[Closed](ctx, closedSince, workspaceID, monthStart)
		if err != nil {
			return nil, err
		}

		thisQuarter, err := db.SelectOne[Closed](ctx, closedSince, workspaceID, quarterStart)
		if err != nil {
			return nil, err
		}

		cycle, err := db.SelectOne[Cycle](ctx,
			`SELECT count(*) FILTER (WHERE status = 'won')::bigint AS won_deals,
			        count(*) FILTER (WHERE status = 'lost')::bigint AS lost_deals,
			        coalesce(avg(base_value_minor) FILTER (WHERE status = 'won'), 0)::bigint AS average_won_minor,
			        (avg(extract(epoch FROM closed_at - created_at)) FILTER (WHERE status = 'won') / 86400)::float8
			            AS average_cycle_days
			 FROM deals
			 WHERE workspace_id = ? AND deleted_at IS NULL AND closed_at >= ?`,
			workspaceID, ninetyDaysAgo)
		if err != nil {
			return nil, err
		}

		months, err := db.Select[MonthTotal](ctx,
			`SELECT date_trunc('month', closed_at AT TIME ZONE ?)::date AS month,
			        count(*)::bigint AS won_deals,
			        coalesce(sum(base_value_minor), 0)::bigint AS won_value_minor
			 FROM deals
			 WHERE workspace_id = ? AND deleted_at IS NULL AND status = 'won'
			   AND closed_at >= ?
			 GROUP BY 1
			 ORDER BY 1`,
			tenant.Timezone, workspaceID, sixMonthsAgo)
		if err != nil {
			return nil, err
		}

		stages, err := db.Select[StageTotal](ctx,
			`SELECT p.id AS pipeline_id, p.name AS pipeline, s.id AS stage_id, s.name AS stage, s.probability,
			        count(d.id)::bigint AS deals,
			        coalesce(sum(d.base_value_minor), 0)::bigint AS value_minor
			 FROM pipeline_stages s
			 JOIN pipelines p ON p.workspace_id = s.workspace_id AND p.id = s.pipeline_id
			 LEFT JOIN deals d ON d.workspace_id = s.workspace_id AND d.pipeline_stage_id = s.id
			      AND d.deleted_at IS NULL AND d.status = 'open'
			 WHERE s.workspace_id = ? AND s.archived_at IS NULL AND p.archived_at IS NULL
			 GROUP BY p.id, p.name, p.position, s.id, s.name, s.probability, s.position
			 ORDER BY p.position, p.id, s.position, s.id`,
			workspaceID)
		if err != nil {
			return nil, err
		}

		partners := []PartnerTotal{}
		var commissionOwed int64
		if tenant.Partners {
			partners, err = db.Select[PartnerTotal](ctx,
				`SELECT pa.id AS partner_id, pa.name AS partner,
				        count(d.id) FILTER (WHERE d.status = 'won' AND d.closed_at >= ?)::bigint
				            AS won_deals,
				        coalesce(sum(d.base_value_minor) FILTER (WHERE d.status = 'won' AND d.closed_at >= ?), 0)
				            ::bigint AS won_value_minor,
				        coalesce(sum(d.base_value_minor) FILTER (WHERE d.status = 'open'), 0)::bigint AS open_value_minor
				 FROM partners pa
				 LEFT JOIN deals d ON d.workspace_id = pa.workspace_id AND d.partner_id = pa.id AND d.deleted_at IS NULL
				 WHERE pa.workspace_id = ? AND pa.deleted_at IS NULL
				 GROUP BY pa.id, pa.name
				 HAVING count(d.id) > 0
				 ORDER BY won_value_minor DESC, open_value_minor DESC, pa.id
				 LIMIT 6`,
				quarterStart, quarterStart, workspaceID)
			if err != nil {
				return nil, err
			}

			commissionOwed, err = db.SelectOne[int64](ctx,
				`SELECT coalesce(sum(amount_minor), 0)::bigint FROM commissions
				 WHERE workspace_id = ? AND status IN ('accrued', 'approved')`,
				workspaceID)
			if err != nil {
				return nil, err
			}
		}

		myTasks, err := model.Query[models.Activity]().
			With("deal", "organization", "contact", "partner").
			WhereEq("workspace_id", workspaceID).
			Scope(models.OpenTasks).
			WhereEq("assignee_id", tenant.UserID).
			WhereLt("due_at", todayEnd).
			OrderBy("due_at").
			OrderBy("id").
			Limit(10).
			Get(ctx)
		if err != nil {
			return nil, err
		}
		if !tenant.Partners {
			for index := range myTasks {
				myTasks[index].ForgetPartner()
			}
		}

		staleIDs, err := db.Select[uuid.UUID](ctx,
			`SELECT d.id FROM deals d
			 JOIN pipeline_stages s ON s.workspace_id = d.workspace_id AND s.id = d.pipeline_stage_id
			 WHERE d.workspace_id = ? AND d.deleted_at IS NULL AND d.status = 'open'
			   AND s.rot_days IS NOT NULL AND d.stage_entered_at < now() - make_interval(days => s.rot_days)
			 ORDER BY d.stage_entered_at, d.id
			 LIMIT 8`,
			workspaceID)
		if err != nil {
			return nil, err
		}

		stale, err := model.Query[models.Deal]().
			With("pipeline_stage", "organization", "owner").
			WhereEq("workspace_id", workspaceID).
			WhereIn("id", staleIDs).
			OrderBy("stage_entered_at").
			OrderBy("id").
			Get(ctx)
		if err != nil {
			return nil, err
		}

		closing, err := model.Query[models.Deal]().
			With("pipeline_stage", "organization", "owner").
			WhereEq("workspace_id", workspaceID).
			Scope(models.OpenDeals).
			WhereLe("expected_close_on", fortnight).
			OrderBy("expected_close_on").
			OrderBy("id").
			Limit(8).
			Get(ctx)
		if err != nil {
			return nil, err
		}

		rows, _, err := forecast.Build(ctx, tenant, forecast.PeriodFor(ctx, tenant, "", "month"))
		if err != nil {
			return nil, err
		}
		month := ForecastTotal{Label: forecast.PeriodFor(ctx, tenant, "", "month").Label}
		for _, row := range rows {
			month.QuotaMinor += row.QuotaMinor
			month.WonMinor += row.WonMinor
			month.CommitMinor += row.CommitMinor
			month.BestCaseMinor += row.BestCaseMinor
			month.PipelineMinor += row.PipelineMinor
		}

		atRisk, err := db.Select[AtRisk](ctx,
			`SELECT d.id, d.title, o.name AS organization, u.name AS owner, d.base_value_minor AS value_minor, d.health_score, d.health_reasons AS reasons
			 FROM deals d
			 JOIN users u ON u.id = d.owner_id
			 LEFT JOIN organizations o ON o.workspace_id = d.workspace_id AND o.id = d.organization_id
			 WHERE d.workspace_id = ? AND d.deleted_at IS NULL AND d.status = 'open' AND d.health_score IS NOT NULL AND d.health_score < 60
			 ORDER BY d.health_score, d.base_value_minor DESC, d.id
			 LIMIT 6`,
			workspaceID)
		if err != nil {
			return nil, err
		}

		since := now.AddDate(0, 0, -30)
		inbox, err := db.SelectOne[InboxTotal](ctx,
			`SELECT count(*)::bigint AS awaiting, count(*) FILTER (WHERE latest.ai_intent = 'buying')::bigint AS buying `+awaitingReply,
			workspaceID, since, workspaceID)
		if err != nil {
			return nil, err
		}
		inbox.Oldest, err = db.Select[Waiting](ctx,
			`SELECT latest.id AS message_id, latest.contact_id, c.first_name || coalesce(' ' || c.last_name, '') AS contact,
			        latest.channel, latest.preview, latest.ai_intent AS intent, latest.sent_at, latest.deal_id `+awaitingReply+`
			 ORDER BY (latest.ai_intent = 'buying') DESC NULLS LAST, latest.sent_at, latest.id
			 LIMIT 6`,
			workspaceID, since, workspaceID)
		if err != nil {
			return nil, err
		}

		return inertia.Props{
			"forecast":        month,
			"at_risk":         atRisk,
			"inbox":           inbox,
			"pipeline":        pipeline,
			"this_month":      thisMonth,
			"this_quarter":    thisQuarter,
			"cycle":           cycle,
			"months":          months,
			"stages":          stages,
			"partners":        partners,
			"commission_owed": commissionOwed,
			"my_tasks":        myTasks,
			"stale":           stale,
			"closing":         closing,
			"periods":         Periods{MonthStart: monthStart, QuarterStart: quarterStart, Timezone: tenant.Timezone},
		}, nil
	})
	if err != nil {
		return web.Fail(err)
	}
	if props["reports"], err = reports.PinnedFor(r, tenant); err != nil {
		return web.Fail(err)
	}

	return inertia.Render("Dashboard", props)
}

// time.Date can land either side of a DST gap or fold at midnight, and a period starts at the day's first instant...
func midnight(day date.Date, zone *time.Location) time.Time {
	t := time.Date(day.Year, day.Month, day.Day, 0, 0, 0, 0, zone)
	if date.Of(t) != day {
		_, end := t.ZoneBounds()

		return end
	}

	start, _ := t.ZoneBounds()
	if start.IsZero() {
		return t
	}

	_, offset := t.Zone()
	_, previous := start.Add(-time.Nanosecond).Zone()
	if earlier := t.Add(-time.Duration(previous-offset) * time.Second); previous > offset && earlier.Before(start) {
		return earlier
	}

	return t
}
