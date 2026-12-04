package actions

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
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
			if err := VoidUnpaidCommissions(ctx, deal, now); err != nil {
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

var Restorable = []models.Entity{
	models.EntityDeal, models.EntityOrganization, models.EntityContact, models.EntityPartner, models.EntityActivity,
	models.EntityTeam, models.EntityAutomation, models.EntitySequence, models.EntityObject,
}

var managedSettings = []models.Entity{models.EntityTeam, models.EntityAutomation, models.EntitySequence}

const StoppedByDeletion = "The sequence was deleted."

var trashedNames = map[models.Entity]string{
	models.EntityDeal:         "r.title",
	models.EntityOrganization: "r.name",
	models.EntityContact:      "concat_ws(' ', r.first_name, r.last_name)",
	models.EntityPartner:      "r.name",
	models.EntityActivity:     "r.subject",
	models.EntityTeam:         "r.name",
	models.EntityAutomation:   "r.name",
	models.EntitySequence:     "r.name",
	models.EntityObject:       "r.name",
}

var restoreParents = map[models.Entity][]models.Entity{
	models.EntityDeal:     {models.EntityOrganization, models.EntityContact, models.EntityPartner},
	models.EntityObject:   {models.EntityOrganization, models.EntityContact, models.EntityDeal},
	models.EntityContact:  {models.EntityOrganization, models.EntityPartner},
	models.EntityActivity: {models.EntityDeal, models.EntityOrganization, models.EntityContact, models.EntityPartner},
}

var gonePermanently = []string{"merged_into", "erased"}

func ownerColumn(entity models.Entity) string {
	switch entity {
	case models.EntityActivity:
		return "assignee_id"
	case models.EntityTeam, models.EntityAutomation, models.EntitySequence:
		return ""
	}

	return "owner_id"
}

func trashedClause(entity models.Entity) (string, []any) {
	if slices.Contains(managedSettings, entity) {
		return "r.deleted_at IS NOT NULL", nil
	}
	if entity == models.EntityObject {
		return `r.deleted_at IS NOT NULL
        AND NOT EXISTS (SELECT 1 FROM record_events e WHERE e.workspace_id = r.workspace_id AND e.entity = ? AND e.record_id = r.id AND e.type IN (?, ?))`,
			[]any{entity, string(entity) + "." + gonePermanently[0], string(entity) + "." + gonePermanently[1]}
	}

	return `r.deleted_at IS NOT NULL
        AND NOT EXISTS (SELECT 1 FROM record_events e WHERE e.workspace_id = r.workspace_id AND e.entity = ? AND e.record_id = r.id AND e.type IN (?, ?))
        AND NOT EXISTS (SELECT 1 FROM imports i WHERE i.workspace_id = r.workspace_id AND i.id = r.import_id AND i.undone_at IS NOT NULL)`,
		[]any{entity, string(entity) + "." + gonePermanently[0], string(entity) + "." + gonePermanently[1]}
}

type Trashed struct {
	Entity      models.Entity `json:"entity"`
	ID          uuid.UUID     `json:"id"`
	Name        string        `json:"name"`
	DeletedAt   time.Time     `json:"deleted_at"`
	DeleterID   *uuid.UUID    `json:"deleter_id"`
	DeleterName *string       `json:"deleter_name"`
}

func Trash(ctx context.Context, workspaceID uuid.UUID, deleterID *uuid.UUID) ([]Trashed, error) {
	var all []Trashed
	for _, entity := range Restorable {
		if deleterID != nil && slices.Contains(managedSettings, entity) {
			continue
		}
		clause, args := trashedClause(entity)
		query := fmt.Sprintf(`SELECT * FROM (
            SELECT ?::varchar AS entity, r.id, %[2]s AS name, r.deleted_at, d.actor_id AS deleter_id, u.name AS deleter_name
            FROM %[1]s r
            LEFT JOIN LATERAL (SELECT e.actor_id FROM record_events e
                WHERE e.workspace_id = r.workspace_id AND e.entity = ? AND e.record_id = r.id AND e.type = ?
                ORDER BY e.occurred_at DESC, e.id DESC LIMIT 1) d ON true
            LEFT JOIN users u ON u.id = d.actor_id
            WHERE r.workspace_id = ? AND %[3]s) trashed
            WHERE ?::uuid IS NULL OR deleter_id = ?::uuid
            ORDER BY deleted_at DESC, id DESC LIMIT 200`, entity.Table(), trashedNames[entity], clause)
		values := append([]any{entity, entity, string(entity) + ".deleted", workspaceID}, args...)
		rows, err := db.Select[Trashed](ctx, query, append(values, deleterID, deleterID)...)
		if err != nil {
			return nil, fmt.Errorf("trash %s: %w", entity, err)
		}
		all = append(all, rows...)
	}

	slices.SortStableFunc(all, func(a, b Trashed) int { return b.DeletedAt.Compare(a.DeletedAt) })

	return all, nil
}

func Restore(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, id, restorerID uuid.UUID, anyone bool) error {
	if !slices.Contains(Restorable, entity) || (!anyone && slices.Contains(managedSettings, entity)) {
		return &web.Error{Status: http.StatusNotFound}
	}

	clause, args := trashedClause(entity)
	found, err := db.Select[Trashed](ctx, fmt.Sprintf(`SELECT ?::varchar AS entity, r.id, %[2]s AS name, r.deleted_at,
            (SELECT e.actor_id FROM record_events e WHERE e.workspace_id = r.workspace_id AND e.entity = ? AND e.record_id = r.id AND e.type = ?
                ORDER BY e.occurred_at DESC, e.id DESC LIMIT 1) AS deleter_id
        FROM %[1]s r WHERE r.workspace_id = ? AND r.id = ? AND %[3]s`, entity.Table(), trashedNames[entity], clause),
		append([]any{entity, entity, string(entity) + ".deleted", workspaceID, id}, args...)...)
	if err != nil {
		return err
	}
	if len(found) == 0 || (!anyone && (found[0].DeleterID == nil || *found[0].DeleterID != restorerID)) {
		return &web.Error{Status: http.StatusNotFound}
	}

	change, err := restoreLinks(ctx, workspaceID, entity, id)
	if err != nil {
		return err
	}

	var owner *uuid.UUID
	if column := ownerColumn(entity); column != "" {
		owner, err = db.SelectOne[*uuid.UUID](ctx, fmt.Sprintf("SELECT %s FROM %s WHERE workspace_id = ? AND id = ?", column, entity.Table()), workspaceID, id)
		if err != nil {
			return err
		}
	}
	if owner != nil {
		seated, err := model.Query[models.Membership]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("user_id", *owner).
			Scope(models.LiveMemberships).
			Exists(ctx)
		if err != nil {
			return err
		}
		if !seated {
			change[ownerColumn(entity)] = restorerID
		}
	}

	switch entity {
	case models.EntityDeal:
		return restoreDeal(ctx, workspaceID, id, found[0].DeletedAt, change, restorerID)
	case models.EntityOrganization:
		_, err = restoreRow[models.Organization](ctx, workspaceID, id, change)
	case models.EntityContact:
		_, err = restoreRow[models.Contact](ctx, workspaceID, id, change)
	case models.EntityPartner:
		_, err = restoreRow[models.Partner](ctx, workspaceID, id, change)
	case models.EntityActivity:
		_, err = restoreRow[models.Activity](ctx, workspaceID, id, change)
	case models.EntityTeam:
		err = restoreTeam(ctx, workspaceID, id, found[0].Name, change)
	case models.EntityAutomation:
		_, err = restoreRow[models.Automation](ctx, workspaceID, id, change)
	case models.EntitySequence:
		err = restoreSequence(ctx, workspaceID, id, change)
	case models.EntityObject:
		_, err = restoreRow[models.Object](ctx, workspaceID, id, change)
	}

	return err
}

func restoreTeam(ctx context.Context, workspaceID, id uuid.UUID, name string, change db.Values) error {
	taken, err := model.Query[models.Team]().
		WhereEq("workspace_id", workspaceID).
		WhereRaw("lower(name) = lower(?)", name).
		Scope(models.LiveTeams).
		Exists(ctx)
	if err != nil {
		return err
	}
	if taken {
		return &web.InputError{Fields: validation.Errors{{
			Field:    "record",
			Messages: []string{fmt.Sprintf("Another team is called %s. Rename it, then restore this one.", name)},
		}}}
	}

	_, err = restoreRow[models.Team](ctx, workspaceID, id, change)

	return err
}

func restoreSequence(ctx context.Context, workspaceID, id uuid.UUID, change db.Values) error {
	sequence, err := restoreRow[models.Sequence](ctx, workspaceID, id, change)
	if err != nil || !sequence.Active {
		return err
	}

	_, err = db.Exec(ctx, `UPDATE sequence_enrollments e SET status = 'active', next_run_at = ?, stopped_reason = NULL, updated_at = ?
        WHERE e.workspace_id = ? AND e.sequence_id = ? AND e.status = 'stopped' AND e.stopped_reason = ?
          AND NOT EXISTS (SELECT 1 FROM sequence_enrollments live WHERE live.workspace_id = e.workspace_id
              AND live.sequence_id = e.sequence_id AND live.contact_id = e.contact_id AND live.status = 'active')`,
		date.Now(ctx), date.Now(ctx), workspaceID, id, StoppedByDeletion)

	return err
}

func restoreLinks(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, id uuid.UUID) (db.Values, error) {
	type linked struct {
		ID      uuid.UUID `json:"id"`
		Name    string    `json:"name"`
		Deleted bool      `json:"deleted"`
		Gone    bool      `json:"gone"`
	}

	change := db.Values{}
	for _, parent := range restoreParents[entity] {
		clause, args := trashedClause(parent)
		rows, err := db.Select[linked](ctx, fmt.Sprintf(`SELECT r.id, %[3]s AS name, r.deleted_at IS NOT NULL AS deleted, r.deleted_at IS NOT NULL AND NOT (%[4]s) AS gone
            FROM %[1]s r JOIN %[2]s c ON c.workspace_id = r.workspace_id AND c.%[5]s = r.id
            WHERE c.workspace_id = ? AND c.id = ?`, parent.Table(), entity.Table(), trashedNames[parent], clause, parent.Column()),
			append(args, workspaceID, id)...)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 || !rows[0].Deleted {
			continue
		}
		if rows[0].Gone {
			change[parent.Column()] = nil
			continue
		}

		return nil, &web.InputError{Fields: validation.Errors{{
			Field:    "record",
			Messages: []string{fmt.Sprintf("Restore the %s %s first.", parent, rows[0].Name)},
		}}}
	}

	return change, nil
}

func restoreRow[T any](ctx context.Context, workspaceID, id uuid.UUID, change db.Values) (T, error) {
	record, err := model.Query[T]().
		WhereEq("workspace_id", workspaceID).
		WhereEq("id", id).
		WhereNotNull("deleted_at").
		First(ctx)
	if err != nil {
		return record, err
	}

	change["deleted_at"] = nil

	return record, model.Update(ctx, &record, change)
}

func restoreDeal(ctx context.Context, workspaceID, id uuid.UUID, deletedAt time.Time, change db.Values, restorerID uuid.UUID) error {
	deal, err := restoreRow[models.Deal](ctx, workspaceID, id, change)
	if err != nil {
		return err
	}

	if deal.Status == models.DealWon {
		voided, err := model.Query[models.Commission]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("deal_id", deal.ID).
			WhereEq("status", models.CommissionVoid).
			WhereEq("voided_at", deletedAt).
			Get(ctx)
		if err != nil {
			return err
		}
		for _, commission := range voided {
			status := models.CommissionAccrued
			if commission.ApprovedAt != nil {
				status = models.CommissionApproved
			}
			if err := model.Update(ctx, &commission, db.Values{"status": status, "voided_at": nil}); err != nil {
				return err
			}
		}
	}

	if deal.Status != models.DealOpen {
		return nil
	}

	stage, err := liveStageFor(ctx, workspaceID, deal)
	if err != nil {
		return err
	}
	_, err = MoveToStage(ctx, deal, stage, restorerID)

	return err
}

func liveStageFor(ctx context.Context, workspaceID uuid.UUID, deal models.Deal) (models.PipelineStage, error) {
	return model.Query[models.PipelineStage]().
		WhereEq("workspace_id", workspaceID).
		Scope(models.ActiveStages).
		WhereRaw("EXISTS (SELECT 1 FROM pipelines p WHERE p.workspace_id = pipeline_stages.workspace_id AND p.id = pipeline_stages.pipeline_id AND p.archived_at IS NULL)").
		OrderByRaw("(id = ?) DESC, (pipeline_id = ?) DESC", deal.PipelineStageID, deal.PipelineID).
		OrderByRaw("(SELECT p.position FROM pipelines p WHERE p.workspace_id = pipeline_stages.workspace_id AND p.id = pipeline_stages.pipeline_id)").
		OrderBy("position").
		OrderBy("id").
		First(ctx)
}
