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
)

type Lead struct {
	Name      string
	Email     string
	Phone     string
	Company   string
	Message   string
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
	if company := strings.TrimSpace(lead.Company); company != "" && contact.OrganizationID == nil {
		organization, err := leadOrganization(ctx, form.WorkspaceID, assignee, company)
		if err != nil {
			return Intake{}, err
		}
		if err := model.Update(ctx, &contact, db.Values{"organization_id": organization.ID}); err != nil {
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
				OrganizationID: contact.OrganizationID, ContactID: &contact.ID, OwnerID: assignee, Currency: workspace.Currency,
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
	if phone := strings.TrimSpace(lead.Phone); phone != "" {
		if _, ok := models.NormalizePhone(phone); !ok {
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

	if lead.Consented && contact.Email != nil {
		if err := RecordConsent(ctx, models.Consent{
			WorkspaceID: form.WorkspaceID, ContactID: contact.ID, Channel: string(models.ChannelEmail), Status: "granted",
			Basis: "consent", Source: clipText("Form: "+form.Name, 64),
		}); err != nil {
			return Intake{}, err
		}
	}

	submission := models.FormSubmission{WorkspaceID: form.WorkspaceID, FormID: form.ID, ContactID: &contact.ID, CreatedAt: date.Now(ctx)}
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

func leadContact(ctx context.Context, workspaceID, ownerID uuid.UUID, lead Lead) (models.Contact, error) {
	email := strings.ToLower(strings.TrimSpace(lead.Email))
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
			contact := found[0]
			if contact.Phone == nil && phone != nil {
				return contact, model.Update(ctx, &contact, db.Values{"phone": *phone})
			}
			return contact, nil
		}
	}
	if phone != nil {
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

func leadOrganization(ctx context.Context, workspaceID, ownerID uuid.UUID, company string) (models.Organization, error) {
	found, err := model.Query[models.Organization]().WhereEq("workspace_id", workspaceID).WhereRaw("lower(name) = lower(?)", company).
		Scope(models.LiveOrganizations).OrderBy("created_at").First(ctx)
	if err == nil || !db.IsNotFound(err) {
		return found, err
	}
	organization := models.Organization{WorkspaceID: workspaceID, Name: clipText(company, 256), OwnerID: &ownerID}

	return organization, model.Create(ctx, &organization)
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
