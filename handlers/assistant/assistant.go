package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"uuid"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/toolrunner"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/ai"
	engine "app/automations"
	"app/events"
	"app/handlers/forecast"
	"app/handlers/lookups"
	"app/handlers/records"
	"app/models"
	"app/money"
	"app/tenancy"
)

func Summarize(r *web.Request) *web.Response {
	tenant, entity, id, err := subject(r)
	if err != nil {
		return web.Fail(err)
	}

	if entity == models.EntityDeal {
		if _, err := ai.ScoreDeal(r, tenant.WorkspaceID, id); err != nil {
			return web.Fail(err)
		}
	}

	if _, err := ai.Summarize(r, tenant, entity, id); err != nil {
		return web.Fail(explain(err))
	}

	inertia.Flash(r, "toast", "Summary written.")

	return web.Back()
}

type DraftRequest struct {
	Channel     models.Channel `json:"channel"`
	Instruction *string        `json:"instruction"`
}

func (f *DraftRequest) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Channel, rule.Required, rule.In(models.Channels...)),
		rule.Field(&f.Instruction, rule.Max(2000)),
	)
}

func Draft(r *web.Request) *web.Response {
	tenant, entity, id, err := subject(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[DraftRequest]()
	if err != nil {
		return web.Fail(err)
	}

	instruction := ""
	if form.Instruction != nil {
		instruction = *form.Instruction
	}

	draft, err := ai.DraftMessage(r, tenant, entity, id, form.Channel, instruction)
	if err != nil {
		return web.Fail(explain(err))
	}

	return web.JSON(draft)
}

type NotesRequest struct {
	Transcript *string     `json:"transcript"`
	File       *web.Upload `json:"file"`
}

func (f *NotesRequest) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Transcript, rule.Max(400000)),
		rule.Field(&f.File, rule.Extensions("txt", "vtt", "srt", "md"), rule.Max(2048)),
	)
}

type noteResult struct {
	ActivityID  uuid.UUID       `json:"activity_id"`
	ActionItems []ai.Suggestion `json:"action_items"`
	Value       string          `json:"value"`
	CloseDate   string          `json:"close_date"`
}

func Notes(r *web.Request) *web.Response {
	tenant, entity, id, err := subject(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[NotesRequest]()
	if err != nil {
		return web.Fail(err)
	}

	transcript := ""
	if form.Transcript != nil {
		transcript = *form.Transcript
	}
	if form.File != nil {
		file, err := form.File.Open()
		if err != nil {
			return web.Fail(err)
		}
		raw, err := io.ReadAll(io.LimitReader(file, 2<<20))
		_ = file.Close()
		if err != nil {
			return web.Fail(err)
		}
		transcript = string(raw)
	}
	if strings.TrimSpace(transcript) == "" {
		return web.Fail(lookups.Invalid("transcript", "Paste a transcript or attach a text file."))
	}

	notes, err := ai.MeetingNotes(r, tenant, entity, id, transcript)
	if err != nil {
		return web.Fail(explain(err))
	}

	body := notes.Summary
	if len(notes.ActionItems) > 0 {
		body += "\n\nFollow-ups:"
		for _, item := range notes.ActionItems {
			body += "\n- " + item.Subject
		}
	}

	activity, err := tenancy.RunValue(events.As(r, &tenant.UserID, events.SourceAI), tenant.WorkspaceID, func(ctx context.Context) (models.Activity, error) {
		link := models.LinkTo(entity, id)
		now := date.Now(ctx)
		activity := models.Activity{
			WorkspaceID: tenant.WorkspaceID, Kind: models.ActivityMeeting, Subject: "Meeting notes",
			Body: &body, CompletedAt: &now, CreatorID: tenant.UserID,
			DealID: link.DealID, OrganizationID: link.OrganizationID, ContactID: link.ContactID, PartnerID: link.PartnerID,
		}

		return activity, model.Create(ctx, &activity)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "ai_notes", noteResult{ActivityID: activity.ID, ActionItems: notes.ActionItems, Value: notes.Value, CloseDate: notes.CloseDate})
	inertia.Flash(r, "toast", "Notes saved to the timeline.")

	return web.Back()
}

func Enrich(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "organization")
	if err != nil {
		return web.Fail(err)
	}

	organization, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Organization, error) {
		return model.Query[models.Organization]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LiveOrganizations).First(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	profile, err := ai.Enrich(r, tenant, organization)
	if err != nil {
		return web.Fail(explain(err))
	}

	filled := 0
	err = tenancy.Run(events.As(r, &tenant.UserID, events.SourceAI), tenant.WorkspaceID, func(ctx context.Context) error {
		change := db.Values{}
		fill := func(column string, current *string, value string, limit int) {
			value = strings.TrimSpace(value)
			if (current == nil || *current == "") && value != "" && len([]rune(value)) <= limit {
				change[column] = value
				filled++
			}
		}
		fill("city", organization.City, profile.City, 128)
		fill("phone", organization.Phone, strings.ReplaceAll(profile.Phone, " ", ""), 16)
		fill("email", organization.Email, strings.ToLower(profile.Email), 256)
		if len(profile.Country) == 2 {
			fill("country", organization.Country, strings.ToUpper(profile.Country), 2)
		}
		if profile.Description != "" {
			about := "About: " + profile.Description
			if profile.Size != "" {
				about += " Size: " + profile.Size + "."
			}
			if organization.Notes == nil || !strings.Contains(*organization.Notes, "About: ") {
				notes := about
				if organization.Notes != nil && *organization.Notes != "" {
					notes = about + "\n\n" + *organization.Notes
				}
				change["notes"] = notes
				filled++
			}
		}
		if len(change) == 0 {
			return nil
		}

		return model.Update(ctx, &organization, change)
	})
	if err != nil {
		return web.Fail(err)
	}

	if filled == 0 {
		inertia.Flash(r, "toast", "Nothing new found on their website.")
	} else {
		inertia.Flash(r, "toast", fmt.Sprintf("Filled in %d details from their website.", filled))
	}

	return web.Back()
}

type AskRequest struct {
	Question string    `json:"question"`
	History  []ai.Turn `json:"history"`
}

func (f *AskRequest) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Question, rule.Required, rule.Max(4000)),
		rule.Field(&f.History, rule.Max(20)),
	)
}

func Ask(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[AskRequest]()
	if err != nil {
		return web.Fail(err)
	}

	answer, err := Answer(r, tenant, form.Question, form.History)
	if err != nil {
		return web.Fail(explain(err))
	}

	return web.JSON(map[string]string{"answer": answer})
}

func Answer(ctx context.Context, tenant tenancy.Tenant, question string, history []ai.Turn) (string, error) {
	tools, err := Tools(tenant)
	if err != nil {
		return "", err
	}

	return ai.Converse(ctx, ai.Call{
		WorkspaceID: tenant.WorkspaceID,
		UserID:      &tenant.UserID,
		Feature:     "ask",
		System: fmt.Sprintf(`Answer questions about the %s workspace using the tools. Look things up rather than guessing.
Amounts are in %s. When you mention a record, link it as a markdown link using the path the tools return, like [Deal title](/w/%s/deals/ID).
Keep answers short: a sentence or two, or a short list.`, tenant.Name, tenant.Currency, tenant.Slug),
		Prompt: question,
	}, history, tools)
}

type searchInput struct {
	Query string `json:"query" jsonschema:"required,description=Words to look for in names, titles, emails and phones"`
}

type DealsInput struct {
	Status        string `json:"status,omitempty" jsonschema:"enum=open,enum=won,enum=lost,description=Defaults to open"`
	Owner         string `json:"owner,omitempty" jsonschema:"description=Part of the owner's name"`
	Stage         string `json:"stage,omitempty" jsonschema:"description=Part of the stage name"`
	ClosingBefore string `json:"closing_before,omitempty" jsonschema:"description=Expected close on or before this date, YYYY-MM-DD"`
	ClosedAfter   string `json:"closed_after,omitempty" jsonschema:"description=For won or lost deals, closed on or after this date, YYYY-MM-DD"`
	MinValue      int64  `json:"min_value,omitempty" jsonschema:"description=Minimum value in major currency units"`
	Unhealthy     bool   `json:"unhealthy,omitempty" jsonschema:"description=Only deals with a health score under 60"`
	Limit         int    `json:"limit,omitempty" jsonschema:"description=At most this many, default 25"`
}

type recordInput struct {
	Entity string `json:"entity" jsonschema:"required,enum=deal,enum=organization,enum=contact,enum=partner"`
	ID     string `json:"id" jsonschema:"required"`
}

type forecastInput struct {
	Month string `json:"month,omitempty" jsonschema:"description=YYYY-MM, defaults to this month"`
}

type TasksInput struct {
	Scope    string `json:"scope" jsonschema:"required,enum=overdue,enum=today,enum=next_7_days"`
	Assignee string `json:"assignee,omitempty" jsonschema:"description=Part of the assignee's name"`
}

type empty struct{}

func Tools(tenant tenancy.Tenant) ([]anthropic.BetaTool, error) {
	var tools []anthropic.BetaTool
	add := func(tool anthropic.BetaTool, err error) error {
		if err != nil {
			return err
		}
		tools = append(tools, tool)
		return nil
	}

	if err := add(toolrunner.NewBetaToolFromJSONSchema("search_crm", "Find deals, organizations, contacts, partners, products and activities by text.",
		func(ctx context.Context, input searchInput) (anthropic.BetaToolResultBlockParamContentUnion, error) {
			hits, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]records.Hit, error) {
				return records.Find(ctx, tenant, input.Query, 15)
			})
			return result(hits, err)
		})); err != nil {
		return nil, err
	}

	if err := add(toolrunner.NewBetaToolFromJSONSchema("list_deals", "List deals with filters. Returns title, value, stage, owner, expected close, health and path.",
		func(ctx context.Context, input DealsInput) (anthropic.BetaToolResultBlockParamContentUnion, error) {
			return result(ListDeals(ctx, tenant, input))
		})); err != nil {
		return nil, err
	}

	if err := add(toolrunner.NewBetaToolFromJSONSchema("get_record", "Read one record in full, with its recent activity and messages.",
		func(ctx context.Context, input recordInput) (anthropic.BetaToolResultBlockParamContentUnion, error) {
			id, err := uuid.Parse(input.ID)
			entity := models.Entity(input.Entity)
			if err != nil || !entity.Linkable() {
				return result(nil, errors.New("give an entity and the record's id"))
			}
			brief, err := ai.Brief(ctx, tenant, entity, id)
			return result(map[string]string{"path": tenant.Path("/" + entity.Table() + "/" + id.String()), "record": brief}, err)
		})); err != nil {
		return nil, err
	}

	if err := add(toolrunner.NewBetaToolFromJSONSchema("pipeline_summary", "Open deals by pipeline stage: count, total value and weighted value.",
		func(ctx context.Context, _ empty) (anthropic.BetaToolResultBlockParamContentUnion, error) {
			return result(PipelineSummary(ctx, tenant))
		})); err != nil {
		return nil, err
	}

	if err := add(toolrunner.NewBetaToolFromJSONSchema("forecast", "This month's (or a given month's) quota, wins, commit, best case and pipeline per person.",
		func(ctx context.Context, input forecastInput) (anthropic.BetaToolResultBlockParamContentUnion, error) {
			return result(ForecastSummary(ctx, tenant, input.Month))
		})); err != nil {
		return nil, err
	}

	if err := add(toolrunner.NewBetaToolFromJSONSchema("list_tasks", "Open tasks that are overdue, due today or due in the next 7 days.",
		func(ctx context.Context, input TasksInput) (anthropic.BetaToolResultBlockParamContentUnion, error) {
			return result(ListTasks(ctx, tenant, input))
		})); err != nil {
		return nil, err
	}

	return tools, nil
}

func ListDeals(ctx context.Context, tenant tenancy.Tenant, input DealsInput) ([]map[string]any, error) {
	type row struct {
		ID              uuid.UUID  `json:"id"`
		Title           string     `json:"title"`
		ValueMinor      int64      `json:"value_minor"`
		Stage           string     `json:"stage"`
		Owner           string     `json:"owner"`
		Status          string     `json:"status"`
		ExpectedCloseOn *date.Date `json:"expected_close_on"`
		HealthScore     *int16     `json:"health_score"`
		HealthReasons   *string    `json:"health_reasons"`
	}

	status := input.Status
	if status == "" {
		status = "open"
	}
	limit := input.Limit
	if limit <= 0 || limit > 100 {
		limit = 25
	}

	sql := `SELECT d.id, d.title, d.value_minor, s.name AS stage, u.name AS owner, d.status, d.expected_close_on, d.health_score, d.health_reasons
        FROM deals d JOIN pipeline_stages s ON s.workspace_id = d.workspace_id AND s.id = d.pipeline_stage_id
        JOIN users u ON u.id = d.owner_id
        WHERE d.workspace_id = ? AND d.deleted_at IS NULL AND d.status = ?`
	args := []any{tenant.WorkspaceID, status}
	if input.Owner != "" {
		sql += " AND u.name ILIKE ?"
		args = append(args, lookups.Containing(input.Owner))
	}
	if input.Stage != "" {
		sql += " AND s.name ILIKE ?"
		args = append(args, lookups.Containing(input.Stage))
	}
	if day, err := date.Parse(input.ClosingBefore); err == nil {
		sql += " AND d.expected_close_on <= ?"
		args = append(args, day)
	}
	if day, err := date.Parse(input.ClosedAfter); err == nil {
		sql += " AND d.closed_at >= ?"
		args = append(args, day)
	}
	if input.MinValue > 0 {
		sql += " AND d.value_minor >= ?"
		args = append(args, input.MinValue*unit(tenant.Currency))
	}
	if input.Unhealthy {
		sql += " AND d.health_score < 60"
	}
	sql += " ORDER BY d.value_minor DESC, d.id LIMIT ?"
	args = append(args, limit)

	rows, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]row, error) {
		return db.Select[row](ctx, sql, args...)
	})
	if err != nil {
		return nil, err
	}

	out := make([]map[string]any, 0, len(rows))
	for _, deal := range rows {
		entry := map[string]any{
			"title": deal.Title, "value": money.Display(deal.ValueMinor, tenant.Currency), "stage": deal.Stage,
			"owner": deal.Owner, "status": deal.Status, "path": tenant.Path("/deals/" + deal.ID.String()), "id": deal.ID,
		}
		if deal.ExpectedCloseOn != nil {
			entry["expected_close"] = deal.ExpectedCloseOn.String()
		}
		if deal.HealthScore != nil {
			entry["health"] = *deal.HealthScore
			entry["health_reasons"] = deal.HealthReasons
		}
		out = append(out, entry)
	}

	return out, nil
}

func ListTasks(ctx context.Context, tenant tenancy.Tenant, input TasksInput) ([]map[string]any, error) {
	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		zone = time.UTC
	}
	now := date.Now(ctx).In(zone)
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)

	sql := `SELECT a.id, a.subject, a.due_at, coalesce(u.name, '') AS assignee, a.deal_id FROM activities a
        LEFT JOIN users u ON u.id = a.assignee_id
        WHERE a.workspace_id = ? AND a.deleted_at IS NULL AND a.completed_at IS NULL AND a.due_at IS NOT NULL`
	args := []any{tenant.WorkspaceID}
	switch input.Scope {
	case "overdue":
		sql += " AND a.due_at < ?"
		args = append(args, now)
	case "today":
		sql += " AND a.due_at >= ? AND a.due_at < ?"
		args = append(args, startOfDay, startOfDay.AddDate(0, 0, 1))
	default:
		sql += " AND a.due_at >= ? AND a.due_at < ?"
		args = append(args, now, startOfDay.AddDate(0, 0, 8))
	}
	if input.Assignee != "" {
		sql += " AND u.name ILIKE ?"
		args = append(args, lookups.Containing(input.Assignee))
	}
	sql += " ORDER BY a.due_at LIMIT 50"

	type row struct {
		ID       uuid.UUID  `json:"id"`
		Subject  string     `json:"subject"`
		DueAt    time.Time  `json:"due_at"`
		Assignee string     `json:"assignee"`
		DealID   *uuid.UUID `json:"deal_id"`
	}
	rows, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]row, error) {
		return db.Select[row](ctx, sql, args...)
	})
	if err != nil {
		return nil, err
	}

	out := make([]map[string]any, 0, len(rows))
	for _, task := range rows {
		entry := map[string]any{"subject": task.Subject, "due": task.DueAt.In(zone).Format("Mon 2 Jan 15:04"), "assignee": task.Assignee}
		if task.DealID != nil {
			entry["deal_path"] = tenant.Path("/deals/" + task.DealID.String())
		}
		out = append(out, entry)
	}

	return out, nil
}

func unit(currency string) int64 {
	value := int64(1)
	for range money.Exponent(currency) {
		value *= 10
	}

	return value
}

func result(value any, err error) (anthropic.BetaToolResultBlockParamContentUnion, error) {
	if err != nil {
		return anthropic.BetaToolResultBlockParamContentUnion{}, err
	}

	encoded, err := json.Marshal(value)
	if err != nil {
		return anthropic.BetaToolResultBlockParamContentUnion{}, err
	}

	return anthropic.BetaToolResultBlockParamContentUnion{OfText: &anthropic.BetaTextBlockParam{Text: string(encoded)}}, nil
}

type Settings struct {
	Enabled bool `json:"enabled"`
}

func (f *Settings) Rules() validation.Rules {
	return validation.For(f)
}

func UpdateSettings(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Settings]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return err
		}

		return model.Update(ctx, &workspace, db.Values{"ai_enabled": form.Enabled})
	})
	if err != nil {
		return web.Fail(err)
	}

	if form.Enabled {
		inertia.Flash(r, "toast", "AI features are on.")
	} else {
		inertia.Flash(r, "toast", "AI features are off.")
	}

	return web.Back()
}

type Usage struct {
	Feature      string `json:"feature"`
	Calls        int64  `json:"calls"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

func MonthUsage(ctx context.Context, tenant tenancy.Tenant) ([]Usage, error) {
	now := date.Now(ctx)
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	return db.Select[Usage](ctx, `SELECT feature, count(*) AS calls, coalesce(sum(input_tokens), 0)::bigint AS input_tokens,
        coalesce(sum(output_tokens), 0)::bigint AS output_tokens FROM ai_usage
        WHERE workspace_id = ? AND created_at >= ? GROUP BY feature ORDER BY feature`, tenant.WorkspaceID, start)
}

func Assist(ctx context.Context, automation models.Automation, action models.AutomationAction, subject engine.Subject) error {
	actor := automation.CreatorID
	if subject.OwnerID != nil {
		actor = *subject.OwnerID
	}
	tenant, err := tenancy.System(ctx, subject.WorkspaceID, actor)
	if err != nil {
		return err
	}

	entity, id := subject.Entity, subject.RecordID
	switch {
	case subject.DealID != nil:
		entity, id = models.EntityDeal, *subject.DealID
	case subject.ContactID != nil:
		entity, id = models.EntityContact, *subject.ContactID
	case !entity.Linkable():
		return errors.New("this record has no deal or contact to work from")
	}

	var subjectLine, body string
	var due *time.Time
	switch action.Kind {
	case "ai_summary":
		summary, err := ai.Summarize(ctx, tenant, entity, id)
		if err != nil {
			return err
		}
		subjectLine, body = "AI summary", summary.Summary
		if len(summary.NextSteps) > 0 {
			body += "\n\nSuggested next steps:"
			for _, step := range summary.NextSteps {
				body += "\n- " + step.Subject
			}
		}
	default:
		if subject.ContactID == nil {
			return engine.ErrNoRecipient
		}
		instruction := ""
		if action.Body != nil {
			instruction = engine.Fill(*action.Body, subject)
		}
		draft, err := ai.DraftMessage(ctx, tenant, entity, id, models.ChannelEmail, instruction)
		if err != nil {
			return err
		}
		subjectLine, body = "Review and send the drafted reply", "Subject: "+draft.Subject+"\n\n"+draft.Body
		now := date.Now(ctx)
		due = &now
	}

	return tenancy.Run(events.As(ctx, nil, events.SourceAI), subject.WorkspaceID, func(ctx context.Context) error {
		link := models.LinkTo(entity, id)
		activity := models.Activity{
			WorkspaceID: subject.WorkspaceID, Kind: models.ActivityNote, Subject: subjectLine, Body: &body,
			CreatorID: automation.CreatorID, DealID: link.DealID, ContactID: link.ContactID,
			OrganizationID: link.OrganizationID, PartnerID: link.PartnerID,
		}
		if due != nil {
			activity.Kind, activity.DueAt, activity.AssigneeID = models.ActivityTask, due, &actor
		} else {
			now := date.Now(ctx)
			activity.CompletedAt = &now
		}
		if activity.ContactID == nil {
			activity.ContactID = subject.ContactID
		}

		return model.Create(ctx, &activity)
	})
}

func subject(r *web.Request) (tenancy.Tenant, models.Entity, uuid.UUID, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, "", uuid.UUID{}, err
	}

	entity := models.Entity(r.PathValue("entity"))
	if !entity.Linkable() {
		return tenant, entity, uuid.UUID{}, &web.Error{Status: http.StatusNotFound}
	}
	id, err := lookups.RouteID(r, "record")
	if err != nil {
		return tenant, entity, id, err
	}

	err = tenancy.Run(r, tenant.WorkspaceID, func(ctx context.Context) error {
		found, err := db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM "+entity.Table()+" WHERE workspace_id = ? AND id = ? AND deleted_at IS NULL)", tenant.WorkspaceID, id)
		if err != nil {
			return err
		}
		if !found {
			return &web.Error{Status: http.StatusNotFound}
		}
		return nil
	})

	return tenant, entity, id, err
}

func explain(err error) error {
	switch {
	case errors.Is(err, ai.ErrNotConfigured):
		return lookups.Invalid("ai", "AI isn't set up on this server yet.")
	case errors.Is(err, ai.ErrDisabled):
		return lookups.Invalid("ai", "An admin needs to turn on AI features in settings first.")
	case errors.Is(err, ai.ErrRefused):
		return lookups.Invalid("ai", "The assistant declined this one.")
	}
	var apiErr *anthropic.Error
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode == http.StatusTooManyRequests || apiErr.StatusCode >= 500 {
			return lookups.Invalid("ai", "The assistant is busy. Try again in a minute.")
		}
		return lookups.Invalid("ai", "The assistant couldn't handle that request.")
	}

	return err
}

func PipelineSummary(ctx context.Context, tenant tenancy.Tenant) ([]map[string]any, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]map[string]any, error) {
		type stage struct {
			Pipeline string `json:"pipeline"`
			Stage    string `json:"stage"`
			Deals    int64  `json:"deals"`
			Value    int64  `json:"value"`
			Weighted int64  `json:"weighted"`
		}
		stages, err := db.Select[stage](ctx, `SELECT p.name AS pipeline, s.name AS stage, count(d.id) AS deals,
                    coalesce(sum(d.value_minor), 0)::bigint AS value, coalesce(sum(d.value_minor * s.probability / 100), 0)::bigint AS weighted
                    FROM pipeline_stages s JOIN pipelines p ON p.workspace_id = s.workspace_id AND p.id = s.pipeline_id
                    LEFT JOIN deals d ON d.workspace_id = s.workspace_id AND d.pipeline_stage_id = s.id AND d.status = 'open' AND d.deleted_at IS NULL
                    WHERE s.workspace_id = ? AND s.archived_at IS NULL AND p.archived_at IS NULL
                    GROUP BY p.name, p.position, s.name, s.position ORDER BY p.position, s.position`, tenant.WorkspaceID)
		out := make([]map[string]any, 0, len(stages))
		for _, row := range stages {
			out = append(out, map[string]any{"pipeline": row.Pipeline, "stage": row.Stage, "deals": row.Deals,
				"value": money.Display(row.Value, tenant.Currency), "weighted": money.Display(row.Weighted, tenant.Currency)})
		}
		return out, err
	})
}

func ForecastSummary(ctx context.Context, tenant tenancy.Tenant, month string) (map[string]any, error) {
	period := forecast.PeriodFor(ctx, tenant, month, "month")
	rows, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]forecast.Row, error) {
		rows, _, err := forecast.Build(ctx, tenant, period)
		return rows, err
	})
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{"person": row.Name, "quota": money.Display(row.QuotaMinor, tenant.Currency),
			"won": money.Display(row.WonMinor, tenant.Currency), "commit": money.Display(row.CommitMinor, tenant.Currency),
			"best_case": money.Display(row.BestCaseMinor, tenant.Currency), "pipeline": money.Display(row.PipelineMinor, tenant.Currency)})
	}

	return map[string]any{"period": period.Label, "people": out}, err
}
