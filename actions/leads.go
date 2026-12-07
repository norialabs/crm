package actions

import (
	"context"
	"strings"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/events"
	"app/models"
	"app/tenancy"
)

type Lead struct {
	Name      string
	Email     string
	Phone     string
	Company   string
	Message   string
	Details   []string
	PageURL   string
	Consented bool
}

type Intake struct {
	Contact    models.Contact
	Deal       *models.Deal
	AssigneeID uuid.UUID
}

func TakeLead(ctx context.Context, form models.Form, lead Lead) (Intake, error) {
	ctx = events.As(ctx, nil, events.SourcePublic)
	assignee, err := nextAssignee(ctx, &form)
	if err != nil {
		return Intake{}, err
	}

	contact, err := leadContact(ctx, form.WorkspaceID, assignee, lead)
	if err != nil {
		return Intake{}, err
	}
	if name := strings.TrimSpace(lead.Company); name != "" && contact.CompanyID == nil {
		company, err := leadCompany(ctx, form.WorkspaceID, assignee, name)
		if err != nil {
			return Intake{}, err
		}
		if err := model.Update(ctx, &contact, db.Values{"company_id": company.ID}); err != nil {
			return Intake{}, err
		}
	}

	intake := Intake{Contact: contact, AssigneeID: assignee}
	if form.CreatesDeal && form.PipelineStageID != nil {
		stage, err := model.Query[models.PipelineStage]().WhereEq("workspace_id", form.WorkspaceID).WhereEq("id", *form.PipelineStageID).
			Scope(models.ActiveStages).First(ctx)
		if err == nil {
			workspace, err := model.Find[models.Workspace](ctx, form.WorkspaceID)
			if err != nil {
				return Intake{}, err
			}
			title := cleanText(cmpText(lead.Company, contact.FullName()), 200) + " - " + form.Title
			deal := models.Deal{
				WorkspaceID: form.WorkspaceID, PipelineID: stage.PipelineID, PipelineStageID: stage.ID, Title: clipText(title, 256),
				CompanyID: contact.CompanyID, ContactID: &contact.ID, OwnerID: assignee, Currency: workspace.Currency,
				StageEnteredAt: date.Now(ctx),
			}
			if err := model.Create(ctx, &deal); err != nil {
				return Intake{}, err
			}
			if err := RecordOpening(ctx, deal, assignee); err != nil {
				return Intake{}, err
			}
			intake.Deal = &deal
		} else if !db.IsNotFound(err) {
			return Intake{}, err
		}
	}

	body := strings.TrimSpace(lead.Message)
	if len(lead.Details) > 0 {
		body = strings.TrimSpace(body + "\n\n" + strings.Join(lead.Details, "\n"))
	}
	if phone := strings.TrimSpace(lead.Phone); phone != "" {
		if normalized, ok := models.NormalizePhone(phone); !ok || contact.Phone == nil || *contact.Phone != normalized {
			body = strings.TrimSpace(body + "\n\nPhone as typed: " + clipText(phone, 32))
		}
	}
	if lead.PageURL != "" {
		body = strings.TrimSpace(body + "\n\nSent from " + clipText(lead.PageURL, 512))
	}
	note := models.Activity{
		WorkspaceID: form.WorkspaceID, Kind: models.ActivityNote, Subject: clipText("Filled in "+form.Name, 256), Body: optional(body),
		CreatorID: assignee, ContactID: &contact.ID, CompletedAt: new(date.Now(ctx)),
	}
	if intake.Deal != nil {
		note.DealID, note.ContactID = &intake.Deal.ID, nil
	}
	if err := model.Create(ctx, &note); err != nil {
		return Intake{}, err
	}

	if email := leadEmail(lead); lead.Consented && email != "" && contact.Email != nil && strings.EqualFold(*contact.Email, email) {
		if err := RecordConsent(ctx, models.Consent{
			WorkspaceID: form.WorkspaceID, ContactID: contact.ID, Channel: string(models.ChannelEmail), Status: "granted",
			Basis: "consent", Source: clipText("Form: "+form.Name, 64),
		}); err != nil {
			return Intake{}, err
		}
	}

	payload := models.JSONObject{}
	if value := strings.TrimSpace(lead.Name); value != "" {
		payload["name"] = value
	}
	if value := leadEmail(lead); value != "" {
		payload["email"] = value
	}
	if value := strings.TrimSpace(lead.Phone); value != "" {
		payload["phone"] = value
	}
	if value := strings.TrimSpace(lead.Company); value != "" {
		payload["company"] = value
	}
	if value := strings.TrimSpace(lead.Message); value != "" {
		payload["message"] = value
	}
	if len(lead.Details) > 0 {
		payload["details"] = lead.Details
	}
	if value := strings.TrimSpace(lead.PageURL); value != "" {
		payload["page_url"] = clipText(value, 512)
	}
	if lead.Consented {
		payload["consented"] = true
	}

	submission := models.FormSubmission{
		WorkspaceID: form.WorkspaceID, FormID: form.ID, ContactID: &contact.ID,
		Payload: db.NewJSON(payload), CreatedAt: date.Now(ctx),
	}
	if intake.Deal != nil {
		submission.DealID = &intake.Deal.ID
	}

	return intake, model.Create(ctx, &submission)
}

func nextAssignee(ctx context.Context, form *models.Form) (uuid.UUID, error) {
	if form.Assignment != models.AssignRoundRobin && form.OwnerID != nil {
		return *form.OwnerID, nil
	}

	sql := `SELECT m.user_id FROM memberships m WHERE m.workspace_id = ? AND m.deleted_at IS NULL`
	args := []any{form.WorkspaceID}
	if form.Assignment == models.AssignRoundRobin && form.TeamID != nil {
		sql += ` AND m.user_id IN (SELECT t.user_id FROM team_members t WHERE t.workspace_id = m.workspace_id AND t.team_id = ?)`
		args = append(args, *form.TeamID)
	}
	if form.Assignment != models.AssignRoundRobin {
		sql += ` AND m.role = 'owner'`
	}
	pool, err := db.Select[uuid.UUID](ctx, sql+` ORDER BY m.user_id`, args...)
	if err != nil {
		return uuid.UUID{}, err
	}
	if len(pool) == 0 {
		pool, err = db.Select[uuid.UUID](ctx, `SELECT user_id FROM memberships WHERE workspace_id = ? AND deleted_at IS NULL AND role = 'owner' ORDER BY user_id`, form.WorkspaceID)
		if err != nil || len(pool) == 0 {
			return uuid.UUID{}, err
		}
	}

	chosen := pool[0]
	if form.LastAssigneeID != nil {
		for index, candidate := range pool {
			if candidate == *form.LastAssigneeID {
				chosen = pool[(index+1)%len(pool)]
				break
			}
		}
	}
	if form.Assignment == models.AssignRoundRobin {
		if err := model.Update(ctx, form, db.Values{"last_assignee_id": chosen}); err != nil {
			return uuid.UUID{}, err
		}
	}

	return chosen, nil
}

func leadEmail(lead Lead) string {
	return strings.ToLower(strings.TrimSpace(lead.Email))
}

// An anonymous visitor proves neither address: a match never takes their phone onto the record, and a phone match never stands in for a different email.
func leadContact(ctx context.Context, workspaceID, ownerID uuid.UUID, lead Lead) (models.Contact, error) {
	email := leadEmail(lead)
	var phone *string
	if normalized, ok := models.NormalizePhone(lead.Phone); ok && normalized != "" {
		phone = &normalized
	}

	if email != "" {
		found, err := contactsByEmail(ctx, workspaceID, []string{email})
		if err != nil {
			return models.Contact{}, err
		}
		if len(found) > 0 {
			return found[0], nil
		}
	}
	if phone != nil && email == "" {
		found, err := model.Query[models.Contact]().WhereEq("workspace_id", workspaceID).WhereEq("phone", *phone).
			Scope(models.LiveContacts).OrderBy("created_at").First(ctx)
		if err == nil {
			return found, nil
		}
		if !db.IsNotFound(err) {
			return models.Contact{}, err
		}
	}

	first, last, _ := strings.Cut(strings.TrimSpace(lead.Name), " ")
	if first == "" {
		first, _, _ = strings.Cut(email, "@")
	}
	contact := models.Contact{
		WorkspaceID: workspaceID, FirstName: clipText(cmpText(first, "Unknown"), 128), LastName: optional(clipText(strings.TrimSpace(last), 128)),
		Phone: phone, OwnerID: &ownerID,
	}
	if email != "" {
		contact.Email = &email
	}

	return contact, model.Create(ctx, &contact)
}

func leadCompany(ctx context.Context, workspaceID, ownerID uuid.UUID, name string) (models.Company, error) {
	found, err := model.Query[models.Company]().WhereEq("workspace_id", workspaceID).WhereRaw("lower(name) = lower(?)", name).
		Scope(models.LiveCompanies).OrderBy("created_at").First(ctx)
	if err == nil || !db.IsNotFound(err) {
		return found, err
	}
	company := models.Company{WorkspaceID: workspaceID, Name: clipText(name, 256), OwnerID: &ownerID}

	return company, model.Create(ctx, &company)
}

func cmpText(text, fallback string) string {
	if strings.TrimSpace(text) == "" {
		return fallback
	}

	return strings.TrimSpace(text)
}

func cleanText(text string, limit int) string {
	return clipText(strings.Join(strings.Fields(text), " "), limit)
}

type Score struct {
	ID      uuid.UUID `json:"id"`
	Score   int16     `json:"score"`
	Reasons string    `json:"reasons"`
}

const contactScores = `
    SELECT c.id,
        least(100, least(s.replies, 4) * 5 + least(s.meetings, 2) * 10
            + CASE WHEN s.last_touch >= ?::timestamptz - interval '7 days' THEN 20 WHEN s.last_touch >= ?::timestamptz - interval '30 days' THEN 10 ELSE 0 END
            + ((c.email IS NOT NULL)::int + (c.phone IS NOT NULL)::int + (c.job_title IS NOT NULL)::int + (c.company_id IS NOT NULL)::int) * 5
            + s.open_deal::int * 10 + s.won::int * 10 + s.clicked::int * 5)::smallint AS score,
        concat_ws(', ',
            CASE WHEN s.replies > 0 THEN s.replies || CASE WHEN s.replies = 1 THEN ' reply' ELSE ' replies' END || ' this month' END,
            CASE WHEN s.meetings > 0 THEN s.meetings || CASE WHEN s.meetings = 1 THEN ' call or meeting' ELSE ' calls or meetings' END || ' lately' END,
            CASE WHEN s.clicked THEN 'clicked an email link' END,
            CASE WHEN s.last_touch >= ?::timestamptz - interval '7 days' THEN 'in touch this week' WHEN s.last_touch IS NULL THEN 'no contact yet' END,
            CASE WHEN s.open_deal THEN 'an open deal' END,
            CASE WHEN s.won THEN 'bought before' END) AS reasons
    FROM contacts c
    CROSS JOIN LATERAL (SELECT
        (SELECT count(*) FROM messages m WHERE m.workspace_id = c.workspace_id AND m.contact_id = c.id AND m.deleted_at IS NULL
            AND m.direction = 'inbound' AND m.sent_at >= ?::timestamptz - interval '30 days') AS replies,
        (SELECT count(*) FROM activities a WHERE a.workspace_id = c.workspace_id AND a.contact_id = c.id AND a.deleted_at IS NULL
            AND a.kind IN ('call', 'meeting') AND coalesce(a.completed_at, a.due_at, a.created_at) BETWEEN ?::timestamptz - interval '60 days' AND ?) AS meetings,
        greatest(
            (SELECT max(m.sent_at) FROM messages m WHERE m.workspace_id = c.workspace_id AND m.contact_id = c.id AND m.deleted_at IS NULL),
            (SELECT max(coalesce(a.completed_at, a.created_at)) FROM activities a WHERE a.workspace_id = c.workspace_id AND a.contact_id = c.id
                AND a.deleted_at IS NULL AND a.kind <> 'task')) AS last_touch,
        EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = c.workspace_id AND d.contact_id = c.id AND d.deleted_at IS NULL AND d.status = 'open') AS open_deal,
        EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = c.workspace_id AND d.contact_id = c.id AND d.deleted_at IS NULL AND d.status = 'won') AS won,
        EXISTS (SELECT 1 FROM messages m WHERE m.workspace_id = c.workspace_id AND m.contact_id = c.id AND m.deleted_at IS NULL
            AND m.direction = 'outbound' AND m.clicked_at >= ?::timestamptz - interval '30 days') AS clicked
    ) s
    WHERE c.workspace_id = ? AND c.deleted_at IS NULL`

const companiescores = `
    SELECT o.id,
        least(100, least(s.replies, 4) * 5 + least(s.meetings, 2) * 10
            + CASE WHEN s.last_touch >= ?::timestamptz - interval '7 days' THEN 20 WHEN s.last_touch >= ?::timestamptz - interval '30 days' THEN 10 ELSE 0 END
            + ((o.website IS NOT NULL)::int + (o.email IS NOT NULL)::int + (o.phone IS NOT NULL)::int + (o.city IS NOT NULL)::int) * 5
            + s.open_deal::int * 10 + s.won::int * 10)::smallint AS score,
        concat_ws(', ',
            CASE WHEN s.replies > 0 THEN s.replies || CASE WHEN s.replies = 1 THEN ' reply' ELSE ' replies' END || ' this month' END,
            CASE WHEN s.meetings > 0 THEN s.meetings || CASE WHEN s.meetings = 1 THEN ' call or meeting' ELSE ' calls or meetings' END || ' lately' END,
            CASE WHEN s.last_touch >= ?::timestamptz - interval '7 days' THEN 'in touch this week' WHEN s.last_touch IS NULL THEN 'no contact yet' END,
            CASE WHEN s.open_deal THEN 'an open deal' END,
            CASE WHEN s.won THEN 'bought before' END) AS reasons
    FROM companies o
    CROSS JOIN LATERAL (SELECT
        (SELECT count(*) FROM messages m WHERE m.workspace_id = o.workspace_id AND m.deleted_at IS NULL AND m.direction = 'inbound'
            AND m.sent_at >= ?::timestamptz - interval '30 days'
            AND (m.company_id = o.id OR m.contact_id IN (SELECT c.id FROM contacts c WHERE c.workspace_id = o.workspace_id AND c.company_id = o.id))) AS replies,
        (SELECT count(*) FROM activities a WHERE a.workspace_id = o.workspace_id AND a.deleted_at IS NULL AND a.kind IN ('call', 'meeting')
            AND coalesce(a.completed_at, a.due_at, a.created_at) BETWEEN ?::timestamptz - interval '60 days' AND ?
            AND (a.company_id = o.id OR a.contact_id IN (SELECT c.id FROM contacts c WHERE c.workspace_id = o.workspace_id AND c.company_id = o.id))) AS meetings,
        greatest(
            (SELECT max(m.sent_at) FROM messages m WHERE m.workspace_id = o.workspace_id AND m.deleted_at IS NULL
                AND (m.company_id = o.id OR m.contact_id IN (SELECT c.id FROM contacts c WHERE c.workspace_id = o.workspace_id AND c.company_id = o.id))),
            (SELECT max(coalesce(a.completed_at, a.created_at)) FROM activities a WHERE a.workspace_id = o.workspace_id AND a.deleted_at IS NULL AND a.kind <> 'task'
                AND (a.company_id = o.id OR a.contact_id IN (SELECT c.id FROM contacts c WHERE c.workspace_id = o.workspace_id AND c.company_id = o.id)))) AS last_touch,
        EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = o.workspace_id AND d.company_id = o.id AND d.deleted_at IS NULL AND d.status = 'open') AS open_deal,
        EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = o.workspace_id AND d.company_id = o.id AND d.deleted_at IS NULL AND d.status = 'won') AS won
    ) s
    WHERE o.workspace_id = ? AND o.deleted_at IS NULL`

func scoreQuery(entity models.Entity) (string, bool) {
	switch entity {
	case models.EntityContact:
		return contactScores, true
	case models.EntityCompany:
		return companiescores, true
	}

	return "", false
}

func scoreArgs(ctx context.Context, entity models.Entity, workspaceID uuid.UUID) []any {
	now := date.Now(ctx)
	if entity == models.EntityContact {
		return []any{now, now, now, now, now, now, now, workspaceID}
	}

	return []any{now, now, now, now, now, now, workspaceID}
}

func ScoreOf(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, id uuid.UUID) (*Score, error) {
	query, ok := scoreQuery(entity)
	if !ok {
		return nil, nil
	}
	found, err := db.Select[Score](ctx, query+" AND "+map[models.Entity]string{models.EntityContact: "c", models.EntityCompany: "o"}[entity]+".id = ?",
		append(scoreArgs(ctx, entity, workspaceID), id)...)
	if err != nil || len(found) == 0 {
		return nil, err
	}

	return &found[0], nil
}

func ScoreWorkspace(ctx context.Context, workspaceID uuid.UUID) error {
	for entity, table := range map[models.Entity]string{models.EntityContact: "contacts", models.EntityCompany: "companies"} {
		query, _ := scoreQuery(entity)
		statement := `UPDATE ` + table + ` t SET score = s.score, score_reasons = nullif(left(s.reasons, 256), '')
            FROM (` + query + `) s WHERE t.workspace_id = ? AND t.id = s.id
              AND (t.score IS DISTINCT FROM s.score OR t.score_reasons IS DISTINCT FROM nullif(left(s.reasons, 256), ''))`
		if _, err := db.Exec(ctx, statement, append(scoreArgs(ctx, entity, workspaceID), workspaceID)...); err != nil {
			return err
		}
	}

	return nil
}

func ScoreRecords(ctx context.Context) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceSystem)
	workspaces, err := db.Select[uuid.UUID](ctx, "SELECT id FROM workspaces WHERE deletion_requested_at IS NULL AND suspended_at IS NULL ORDER BY id")
	if err != nil {
		return err
	}
	for _, workspaceID := range workspaces {
		if err := tenancy.Run(ctx, workspaceID, func(ctx context.Context) error { return ScoreWorkspace(ctx, workspaceID) }); err != nil {
			return err
		}
	}

	return nil
}

func DefaultFormFields(ctx context.Context, workspaceID, formID uuid.UUID) error {
	now := date.Now(ctx)
	rows := make([]models.FormField, 0, len(models.StandardFormFields))
	for position, standard := range models.StandardFormFields {
		placeholder := standard.Placeholder
		rows = append(rows, models.FormField{WorkspaceID: workspaceID, FormID: formID, Position: int32(position), Kind: standard.Kind,
			Label: standard.Label, Placeholder: &placeholder, Required: standard.Required, CreatedAt: now, UpdatedAt: now})
	}

	return model.InsertMany(ctx, rows)
}
