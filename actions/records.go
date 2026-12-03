package actions

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/web"

	"app/events"
	"app/models"
)

type reference struct {
	table  string
	column string
	unique []string
	when   string
	copied string
}

var MergeReferences = map[models.Entity][]reference{
	models.EntityContact: {
		{table: "deals", column: "contact_id"},
		{table: "activities", column: "contact_id"},
		{table: "attachments", column: "contact_id"},
		{table: "taggings", column: "contact_id", unique: []string{"tag_id"}},
		{table: "custom_field_values", column: "contact_id", unique: []string{"custom_field_id"}},
		{table: "messages", column: "contact_id"},
		{table: "sequence_enrollments", column: "contact_id", unique: []string{"sequence_id"}, when: "status = 'active'"},
		{table: "ai_insights", column: "contact_id", unique: []string{"kind"}},
		{table: "contact_consents", column: "contact_id", copied: "channel, status, basis, source, note, recorder_id, recorded_at"},
	},
	models.EntityOrganization: {
		{table: "contacts", column: "organization_id"},
		{table: "deals", column: "organization_id"},
		{table: "activities", column: "organization_id"},
		{table: "attachments", column: "organization_id"},
		{table: "taggings", column: "organization_id", unique: []string{"tag_id"}},
		{table: "custom_field_values", column: "organization_id", unique: []string{"custom_field_id"}},
		{table: "messages", column: "organization_id"},
		{table: "ai_insights", column: "organization_id", unique: []string{"kind"}},
	},
	models.EntityPartner: {
		{table: "contacts", column: "partner_id"},
		{table: "deals", column: "partner_id"},
		{table: "activities", column: "partner_id"},
		{table: "attachments", column: "partner_id"},
		{table: "commissions", column: "partner_id"},
		{table: "partner_products", column: "partner_id", unique: []string{"product_id"}},
		{table: "taggings", column: "partner_id", unique: []string{"tag_id"}},
		{table: "custom_field_values", column: "partner_id", unique: []string{"custom_field_id"}},
		{table: "messages", column: "partner_id"},
		{table: "ai_insights", column: "partner_id", unique: []string{"kind"}},
		{table: "portal_users", column: "partner_id"},
		{table: "deal_registrations", column: "partner_id"},
	},
}

var fillable = map[models.Entity][]string{
	models.EntityContact:      {"organization_id", "partner_id", "last_name", "job_title", "email", "phone", "owner_id"},
	models.EntityOrganization: {"website", "email", "phone", "city", "country", "owner_id"},
	models.EntityPartner:      {"website", "email", "phone", "city", "country", "owner_id", "joined_on"},
}

func Merge(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, survivorID, duplicateID uuid.UUID) error {
	references, ok := MergeReferences[entity]
	if !ok || survivorID == duplicateID {
		return &web.Error{Status: http.StatusNotFound}
	}
	table := entity.Table()

	live, err := db.Select[uuid.UUID](ctx,
		"SELECT id FROM "+table+" WHERE workspace_id = ? AND id IN (?, ?) AND deleted_at IS NULL FOR UPDATE",
		workspaceID, survivorID, duplicateID)
	if err != nil {
		return err
	}
	if len(live) != 2 {
		return &web.Error{Status: http.StatusNotFound}
	}

	for _, ref := range references {
		if ref.copied != "" {
			_, err := db.Exec(ctx, fmt.Sprintf(`INSERT INTO %[1]s (workspace_id, %[2]s, %[3]s)
                SELECT workspace_id, ?, %[3]s FROM %[1]s WHERE workspace_id = ? AND %[2]s = ? ORDER BY recorded_at, id`,
				ref.table, ref.column, ref.copied), survivorID, workspaceID, duplicateID)
			if err != nil {
				return fmt.Errorf("merge %s: %w", ref.table, err)
			}
			continue
		}
		if len(ref.unique) > 0 {
			match := make([]string, 0, len(ref.unique))
			for _, column := range ref.unique {
				match = append(match, fmt.Sprintf("kept.%[1]s = moved.%[1]s", column))
			}
			if ref.when != "" {
				match = append(match, "kept."+ref.when, "moved."+ref.when)
			}
			_, err := db.Exec(ctx, fmt.Sprintf(`DELETE FROM %[1]s moved USING %[1]s kept
                WHERE moved.workspace_id = ? AND moved.%[2]s = ? AND kept.workspace_id = moved.workspace_id
                AND kept.%[2]s = ? AND %[3]s`, ref.table, ref.column, strings.Join(match, " AND ")),
				workspaceID, duplicateID, survivorID)
			if err != nil {
				return fmt.Errorf("merge %s: %w", ref.table, err)
			}
		}

		_, err := db.Exec(ctx, fmt.Sprintf("UPDATE %s SET %s = ? WHERE workspace_id = ? AND %s = ?", ref.table, ref.column, ref.column),
			survivorID, workspaceID, duplicateID)
		if err != nil {
			return fmt.Errorf("merge %s: %w", ref.table, err)
		}
	}

	assignments := make([]string, 0, len(fillable[entity])+1)
	for _, column := range fillable[entity] {
		assignments = append(assignments, fmt.Sprintf("%[1]s = coalesce(kept.%[1]s, gone.%[1]s)", column))
	}
	assignments = append(assignments,
		"notes = nullif(concat_ws(E'\\n\\n', kept.notes, gone.notes), '')",
		"updated_at = ?")
	_, err = db.Exec(ctx, fmt.Sprintf(`UPDATE %[1]s kept SET %[2]s FROM %[1]s gone
        WHERE kept.workspace_id = ? AND kept.id = ? AND gone.workspace_id = kept.workspace_id AND gone.id = ?`,
		table, strings.Join(assignments, ", ")),
		date.Now(ctx), workspaceID, survivorID, duplicateID)
	if err != nil {
		return fmt.Errorf("merge %s fields: %w", table, err)
	}

	if _, err := db.Exec(ctx, "UPDATE "+table+" SET deleted_at = ?, updated_at = ? WHERE workspace_id = ? AND id = ?",
		date.Now(ctx), date.Now(ctx), workspaceID, duplicateID); err != nil {
		return err
	}

	duplicate := duplicateID.String()
	survivor := survivorID.String()
	if err := events.Record(ctx, workspaceID, entity, duplicateID, "merged_into", events.Change{Field: "merged_into", After: &survivor}); err != nil {
		return err
	}

	return events.Record(ctx, workspaceID, entity, survivorID, "merged", events.Change{Field: "merged_from", After: &duplicate})
}

type BulkOutcome struct {
	Done    int
	Skipped int
	Reason  string
}

func (o *BulkOutcome) Skip(reason string) {
	o.Skipped++
	if o.Reason == "" {
		o.Reason = reason
	}
}

func BulkReassign(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, ids []uuid.UUID, ownerID uuid.UUID) (BulkOutcome, error) {
	var outcome BulkOutcome

	switch entity {
	case models.EntityDeal:
		return each(ctx, workspaceID, ids, models.LiveDeals, &outcome, func(deal models.Deal) error {
			return model.Update(ctx, &deal, db.Values{"owner_id": ownerID})
		})
	case models.EntityOrganization:
		return each(ctx, workspaceID, ids, models.LiveOrganizations, &outcome, func(organization models.Organization) error {
			return model.Update(ctx, &organization, db.Values{"owner_id": ownerID})
		})
	case models.EntityContact:
		return each(ctx, workspaceID, ids, models.LiveContacts, &outcome, func(contact models.Contact) error {
			return model.Update(ctx, &contact, db.Values{"owner_id": ownerID})
		})
	}

	return each(ctx, workspaceID, ids, models.LivePartners, &outcome, func(partner models.Partner) error {
		return model.Update(ctx, &partner, db.Values{"owner_id": ownerID})
	})
}

func BulkMove(ctx context.Context, workspaceID uuid.UUID, ids []uuid.UUID, stageID uuid.UUID, changerID uuid.UUID) (BulkOutcome, error) {
	var outcome BulkOutcome

	stage, err := model.Query[models.PipelineStage]().
		WhereEq("workspace_id", workspaceID).
		WhereEq("id", stageID).
		Scope(models.ActiveStages).
		First(ctx)
	if db.IsNotFound(err) {
		return outcome, &web.InputError{Fields: validation.Errors{{Field: "stage_id", Messages: []string{"Pick a stage in this workspace."}}}}
	}
	if err != nil {
		return outcome, err
	}

	return each(ctx, workspaceID, ids, models.LiveDeals, &outcome, func(deal models.Deal) error {
		if deal.Status != models.DealOpen {
			outcome.Skip("closed deals stay where they closed.")
			return errSkipped
		}
		_, err := MoveToStage(ctx, deal, stage, changerID)

		return err
	})
}

func BulkDelete(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, ids []uuid.UUID) (BulkOutcome, error) {
	var outcome BulkOutcome
	now := date.Now(ctx)

	switch entity {
	case models.EntityDeal:
		return each(ctx, workspaceID, ids, models.LiveDeals, &outcome, func(deal models.Deal) error {
			if err := VoidUnpaidCommissions(ctx, deal); err != nil {
				return err
			}
			return model.Update(ctx, &deal, db.Values{"deleted_at": now})
		})
	case models.EntityContact:
		return each(ctx, workspaceID, ids, models.LiveContacts, &outcome, func(contact models.Contact) error {
			open, err := model.Query[models.Deal]().
				WhereEq("workspace_id", workspaceID).
				WhereEq("contact_id", contact.ID).
				Scope(models.OpenDeals).
				Exists(ctx)
			if err != nil {
				return err
			}
			if open {
				outcome.Skip("they are the contact on open deals.")
				return errSkipped
			}
			return model.Update(ctx, &contact, db.Values{"deleted_at": now})
		})
	case models.EntityOrganization:
		return each(ctx, workspaceID, ids, models.LiveOrganizations, &outcome, func(organization models.Organization) error {
			open, err := model.Query[models.Deal]().
				WhereEq("workspace_id", workspaceID).
				WhereEq("organization_id", organization.ID).
				Scope(models.OpenDeals).
				Exists(ctx)
			if err != nil {
				return err
			}
			if open {
				outcome.Skip("they still have open deals.")
				return errSkipped
			}
			return model.Update(ctx, &organization, db.Values{"deleted_at": now})
		})
	}

	return each(ctx, workspaceID, ids, models.LivePartners, &outcome, func(partner models.Partner) error {
		open, err := model.Query[models.Deal]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("partner_id", partner.ID).
			Scope(models.OpenDeals).
			Exists(ctx)
		if err != nil {
			return err
		}
		unpaid, err := model.Query[models.Commission]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("partner_id", partner.ID).
			Scope(models.UnpaidCommissions).
			Exists(ctx)
		if err != nil {
			return err
		}
		if open || unpaid {
			outcome.Skip("they still have open deals or unpaid commission.")
			return errSkipped
		}
		return model.Update(ctx, &partner, db.Values{"deleted_at": now})
	})
}

type skipped struct{}

func (skipped) Error() string { return "skipped" }

var errSkipped error = skipped{}

func each[T any](ctx context.Context, workspaceID uuid.UUID, ids []uuid.UUID, live func(*model.Builder[T]) *model.Builder[T], outcome *BulkOutcome, apply func(T) error) (BulkOutcome, error) {
	records, err := model.Query[T]().
		WhereEq("workspace_id", workspaceID).
		WhereIn("id", ids).
		Scope(live).
		Get(ctx)
	if err != nil {
		return *outcome, err
	}

	for range len(ids) - len(records) {
		outcome.Skip("some were not found.")
	}

	for _, record := range records {
		err := apply(record)
		if err == errSkipped {
			continue
		}
		if err != nil {
			return *outcome, err
		}
		outcome.Done++
	}

	return *outcome, nil
}
