package assistant

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/storage"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"
	"go.laravel.com/workflow"

	"app/ai"
	engine "app/automations"
	"app/events"
	"app/handlers/activities"
	"app/handlers/deals"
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
		return web.Fail(Explain(err))
	}

	inertia.Flash(r, "toast", "Summary written.")

	return web.Back()
}

func StoreFit(r *web.Request) *web.Response {
	tenant, entity, id, err := subject(r)
	if err != nil {
		return web.Fail(err)
	}
	if entity != models.EntityContact && entity != models.EntityCompany {
		return web.Abort(http.StatusNotFound)
	}

	fit, err := ai.JudgeFit(r, tenant, entity, id)
	if errors.Is(err, ai.ErrNoIdealCustomer) {
		return web.Fail(lookups.Invalid("ai", "Describe a good customer under Settings, Forms first."))
	}
	if err != nil {
		return web.Fail(Explain(err))
	}

	inertia.Flash(r, "toast", "Fit: "+fit.Fit+".")

	return web.Back()
}

func AssessHealth(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "deal")
	if err != nil {
		return web.Fail(err)
	}
	if _, err := deals.Find(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	if _, err := ai.AssessDeal(r, tenant, id, &tenant.UserID); err != nil {
		return web.Fail(Explain(err))
	}

	inertia.Flash(r, "toast", "Deal assessed.")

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
		return web.Fail(Explain(err))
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
		return web.Fail(Explain(err))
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
			DealID: link.DealID, CompanyID: link.CompanyID, ContactID: link.ContactID, PartnerID: link.PartnerID,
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

type Recording struct {
	File *web.Upload `json:"file"`
	ID   string      `json:"id"`
}

func (f *Recording) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.File, rule.Required, rule.Extensions(ai.AudioFormats...), rule.Max(20480)),
		rule.Field(&f.ID, rule.UUID),
	)
}

func StoreRecording(r *web.Request) *web.Response {
	tenant, entity, id, err := subject(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[Recording]()
	if err != nil {
		return web.Fail(err)
	}

	transcript, err := listen(r, tenant, form.File)
	if err != nil {
		return web.Fail(Explain(err))
	}
	notes, err := ai.MeetingNotes(r, tenant, entity, id, transcript)
	if err != nil {
		return web.Fail(Explain(err))
	}

	body := notes.Summary
	if len(notes.ActionItems) > 0 {
		body += "\n\nFollow-ups:"
		for _, item := range notes.ActionItems {
			body += "\n- " + item.Subject
		}
	}
	body += "\n\nTranscript:\n" + transcript

	err = tenancy.Run(r, tenant.WorkspaceID, func(ctx context.Context) error {
		link := models.LinkTo(entity, id)
		now := date.Now(ctx)
		activity := models.Activity{
			WorkspaceID: tenant.WorkspaceID, Kind: models.ActivityCall, Subject: "Call recording",
			Body: &body, CompletedAt: &now, CreatorID: tenant.UserID,
			DealID: link.DealID, CompanyID: link.CompanyID, ContactID: link.ContactID, PartnerID: link.PartnerID,
		}
		return model.Create(ctx, &activity)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "ai_notes", noteResult{ActionItems: notes.ActionItems, Value: notes.Value, CloseDate: notes.CloseDate})
	inertia.Flash(r, "toast", "Recording transcribed and saved to the timeline.")

	return web.Back()
}

func StoreVoiceNote(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[Recording]()
	if err != nil {
		return web.Fail(err)
	}
	if form.ID == "" {
		return web.Fail(lookups.Invalid("id", "Send the voice note's id."))
	}

	transcript, err := listen(r, tenant, form.File)
	if err != nil {
		return web.Fail(Explain(err))
	}
	if err := activities.SaveCapture(r, tenant, activities.Captured{ID: form.ID, Kind: models.ActivityNote, Text: "Voice note\n" + transcript}); err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"saved": []string{form.ID}, "transcript": transcript})
}

func listen(ctx context.Context, tenant tenancy.Tenant, upload *web.Upload) (string, error) {
	file, err := upload.Open()
	if err != nil {
		return "", err
	}
	defer file.Close()
	audio, err := io.ReadAll(io.LimitReader(file, 21<<20))
	if err != nil {
		return "", err
	}
	format := upload.Extension()

	return ai.Transcribe(ctx, tenant.WorkspaceID, &tenant.UserID, audio, format)
}

type SetupDescription struct {
	Description string `json:"description"`
}

func (f *SetupDescription) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Description, rule.Required, rule.Max(2000)))
}

func StorePlan(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[SetupDescription]()
	if err != nil {
		return web.Fail(err)
	}

	plan, err := ai.PlanWorkspace(r, tenant, form.Description)
	if err != nil {
		return web.Fail(Explain(err))
	}

	return web.JSON(plan)
}

type SetupForm struct {
	Plan ai.SetupPlan `json:"plan"`
}

func (f *SetupForm) Rules() validation.Rules {
	return validation.For(f)
}

func StoreSetup(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[SetupForm]()
	if err != nil {
		return web.Fail(err)
	}

	pipelines, err := applyPipelines(r, tenant, form.Plan.Pipelines)
	if err != nil {
		return web.Fail(err)
	}
	fields, err := applyFields(r, tenant, form.Plan.Fields)
	if err != nil {
		return web.Fail(err)
	}
	tags := 0
	for _, name := range form.Plan.Tags {
		name = strings.TrimSpace(name)
		if name == "" || len([]rune(name)) > 64 || tags == 20 {
			continue
		}
		err := tenant.Scope(r, func(ctx context.Context) error {
			_, err := records.EnsureTag(ctx, tenant, name)
			return err
		})
		if err != nil {
			return web.Fail(err)
		}
		tags++
	}
	if pipelines+fields+tags == 0 {
		return web.Fail(lookups.Invalid("plan", "Keep at least one pipeline, field or tag to set up."))
	}

	inertia.Flash(r, "toast", fmt.Sprintf("Set up %d %s, %d %s and %d %s.",
		pipelines, plural(pipelines, "pipeline"), fields, plural(fields, "field"), tags, plural(tags, "tag")))

	return web.Back()
}

func applyPipelines(ctx context.Context, tenant tenancy.Tenant, planned []ai.PlannedPipeline) (int, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (int, error) {
		existing, err := model.Query[models.Pipeline]().WhereEq("workspace_id", tenant.WorkspaceID).OrderBy("position").OrderBy("id").Get(ctx)
		if err != nil {
			return 0, err
		}
		dealt, err := db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM deals WHERE workspace_id = ?)", tenant.WorkspaceID)
		if err != nil {
			return 0, err
		}

		made := 0
		for _, plan := range planned {
			name := strings.TrimSpace(plan.Name)
			var stages []ai.PlannedStage
			for _, stage := range plan.Stages {
				if title := strings.TrimSpace(stage.Name); title != "" && len([]rune(title)) <= 64 && len(stages) < 10 {
					stage.Name = title
					stages = append(stages, stage)
				}
			}
			if name == "" || len([]rune(name)) > 64 || len(stages) < 2 || made == 3 {
				continue
			}

			var pipeline models.Pipeline
			if made == 0 && len(existing) == 1 && !dealt {
				pipeline = existing[0]
				if _, err := db.Exec(ctx, "DELETE FROM pipeline_stages WHERE workspace_id = ? AND pipeline_id = ?", tenant.WorkspaceID, pipeline.ID); err != nil {
					return made, err
				}
				if err := model.Update(ctx, &pipeline, db.Values{"name": name}); err != nil {
					return made, err
				}
			} else {
				workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
				if err != nil {
					return made, err
				}
				if spec := workspace.PlanSpec(); spec.MaxPipelines > 0 && len(existing)+made >= spec.MaxPipelines {
					return made, lookups.Invalid("plan", fmt.Sprintf("Your %s plan allows up to %d pipeline(s). Upgrade in Settings, Billing to add more.", spec.Name, spec.MaxPipelines))
				}
				pipeline = models.Pipeline{WorkspaceID: tenant.WorkspaceID, Name: name, Position: int32(len(existing) + made)}
				if err := model.Create(ctx, &pipeline); err != nil {
					return made, err
				}
			}

			for position, stage := range stages {
				created := models.PipelineStage{
					WorkspaceID: tenant.WorkspaceID, PipelineID: pipeline.ID, Name: stage.Name, Position: int32(position),
					Probability: int16(min(max(stage.Probability, 0), 100)),
				}
				if stage.RotDays > 0 {
					created.RotDays = new(int16(min(stage.RotDays, 365)))
				}
				if err := model.Create(ctx, &created); err != nil {
					return made, err
				}
			}
			made++
		}

		return made, nil
	})
}

func applyFields(ctx context.Context, tenant tenancy.Tenant, planned []ai.PlannedField) (int, error) {
	made := 0
	for _, plan := range planned {
		entity := models.Entity(plan.Entity)
		kind := models.FieldKind(plan.Kind)
		label := strings.TrimSpace(plan.Label)
		usable := entity == models.EntityDeal || entity == models.EntityContact || entity == models.EntityCompany
		if !usable || !slices.Contains(models.FieldKinds, kind) || label == "" || len([]rune(label)) > 128 || made == 12 {
			continue
		}
		taken, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (bool, error) {
			return model.Query[models.CustomField]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("entity", entity).
				WhereRaw("lower(label) = lower(?)", label).Exists(ctx)
		})
		if err != nil {
			return made, err
		}
		if taken {
			continue
		}
		options := plan.Options
		if !kind.HasOptions() {
			options = nil
		} else if len(options) == 0 {
			continue
		}
		if _, err := records.CreateField(ctx, tenant, records.NewField{Entity: entity, Label: label, Kind: kind, Options: options}); err != nil {
			return made, err
		}
		made++
	}

	return made, nil
}

func plural(count int, word string) string {
	if count == 1 {
		return word
	}

	return word + "s"
}

func Knowledge(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	sources, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.KnowledgeSource, error) {
		return model.Query[models.KnowledgeSource]().With("creator").WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveKnowledge).
			OrderByDesc("created_at").OrderByDesc("id").Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("settings/Knowledge", inertia.Props{"sources": sources, "ai_ready": ai.Ready(r, tenant.WorkspaceID) == nil,
		"legacy_formats": ai.LegacyFormats})
}

type KnowledgeForm struct {
	Title       string      `json:"title"`
	Kind        string      `json:"kind"`
	Text        *string     `json:"text"`
	URL         *string     `json:"url"`
	File        *web.Upload `json:"file"`
	RefreshDays int32       `json:"refresh_days"`
}

func (f *KnowledgeForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Title, rule.Required, rule.Max(256)),
		rule.Field(&f.Kind, rule.Required, rule.In("text", "url", "file")),
		rule.Field(&f.Text, rule.When(f.Kind == "text", rule.Required), rule.Max(ai.KnowledgeFileBytes)),
		rule.Field(&f.URL, rule.When(f.Kind == "url", rule.Required), rule.URL, rule.Max(2048)),
		rule.Field(&f.File, rule.When(f.Kind == "file", rule.Required), rule.Extensions(slices.Concat(ai.KnowledgeExtensions, slices.Collect(maps.Keys(ai.LegacyFormats)))...), rule.Max(ai.KnowledgeFileBytes>>10)),
		rule.Field(&f.RefreshDays, rule.Min(0), rule.Max(365)),
	)
}

func StoreKnowledge(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[KnowledgeForm]()
	if err != nil {
		return web.Fail(err)
	}

	existingCount, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (int, error) {
		return model.Query[models.KnowledgeSource]().WhereEq("workspace_id", tenant.WorkspaceID).WhereNull("deleted_at").Count(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}
	workspace, err := model.Find[models.Workspace](r, tenant.WorkspaceID)
	if err != nil {
		return web.Fail(err)
	}
	if spec := workspace.PlanSpec(); spec.MaxKBSources > 0 && existingCount >= spec.MaxKBSources {
		return web.Fail(lookups.Invalid("title", fmt.Sprintf("Your %s plan allows up to %d knowledge base sources. Upgrade in Settings, Billing to add more.", spec.Name, spec.MaxKBSources)))
	}

	source := models.KnowledgeSource{ID: uuid.NewV7(), WorkspaceID: tenant.WorkspaceID, Title: strings.TrimSpace(form.Title), Kind: form.Kind, CreatorID: tenant.UserID}
	job := ai.KnowledgeJob{WorkspaceID: tenant.WorkspaceID, SourceID: source.ID}
	switch form.Kind {
	case "text":
		job.Text = *form.Text
	case "url":
		source.URL = form.URL
		source.RefreshDays = form.RefreshDays
		source.NextRefreshAt = ai.ScheduleKnowledge(r, form.RefreshDays)
	case "file":
		extension := strings.TrimPrefix(strings.ToLower(path.Ext(form.File.Name)), ".")
		if !slices.Contains(ai.KnowledgeExtensions, extension) && ai.LegacyFormats[extension] == "" {
			extension = form.File.Extension()
		}
		if message := ai.LegacyFormats[extension]; message != "" {
			return web.Fail(lookups.Invalid("file", message))
		}
		if !slices.Contains(ai.KnowledgeExtensions, extension) {
			return web.Fail(lookups.Invalid("file", "Choose a supported document format."))
		}
		if ai.Readable(extension) && ai.Ready(r, tenant.WorkspaceID) != nil {
			needsAI := true
			if extension == "pdf" {
				file, err := form.File.Open()
				if err != nil {
					return web.Fail(err)
				}
				needsAI, err = ai.PDFNeedsOCR(file, form.File.Size)
				_ = file.Close()
				if err != nil {
					return web.Fail(lookups.Invalid("file", err.Error()))
				}
			}
			if needsAI {
				return web.Fail(lookups.Invalid("file", "Turn on the assistant so it can read the scanned pages in this file."))
			}
		}
		job.Extension = extension
		job.File, err = form.File.StoreAs(r, storage.From(r), "knowledge/"+tenant.WorkspaceID.String(), source.ID.String()+"."+extension)
		if err != nil {
			return web.Fail(err)
		}
	}
	err = tenancy.Run(r, tenant.WorkspaceID, func(ctx context.Context) error {
		if err := model.Create(ctx, &source); err != nil {
			return err
		}
		_, err := workflow.PurgeWhenFinished().Start(ctx, job)
		return err
	})
	if err != nil {
		if job.File != "" {
			err = errors.Join(err, storage.Delete(context.WithoutCancel(r), job.File))
		}
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", source.Title+" added. The assistant can use it in a moment.")

	return web.Back()
}

type KnowledgeRefreshForm struct {
	Days int32 `json:"days"`
	Now  bool  `json:"now"`
}

func (f *KnowledgeRefreshForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Days, rule.Min(0), rule.Max(365)))
}

func ScheduleKnowledge(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "source")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[KnowledgeRefreshForm]()
	if err != nil {
		return web.Fail(err)
	}
	err = tenant.Scope(r, func(ctx context.Context) error {
		source, err := model.Query[models.KnowledgeSource]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).
			WhereEq("kind", "url").Scope(models.LiveKnowledge).LockForUpdate().First(ctx)
		if db.IsNotFound(err) {
			return &web.Error{Status: http.StatusNotFound}
		}
		if err != nil {
			return err
		}
		if source.CreatorID != tenant.UserID && !tenant.Role.CanManageWorkspace() {
			return &web.Error{Status: http.StatusForbidden}
		}
		update := db.Values{"refresh_days": form.Days, "next_refresh_at": ai.ScheduleKnowledge(ctx, form.Days)}
		if form.Now && source.Chunks == 0 {
			update["status"], update["error"] = "pending", nil
		}
		if err := model.Update(ctx, &source, update); err != nil {
			return err
		}
		if form.Now {
			_, err := workflow.PurgeWhenFinished().Start(ctx, ai.KnowledgeJob{WorkspaceID: tenant.WorkspaceID, SourceID: source.ID})
			return err
		}
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.NoContent()
}

func DestroyKnowledge(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "source")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		source, err := model.Query[models.KnowledgeSource]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LiveKnowledge).First(ctx)
		if db.IsNotFound(err) {
			return &web.Error{Status: http.StatusNotFound}
		}
		if err != nil {
			return err
		}
		if source.CreatorID != tenant.UserID && !tenant.Role.CanManageWorkspace() {
			return &web.Error{Status: http.StatusForbidden}
		}
		if _, err := db.Exec(ctx, "DELETE FROM embeddings WHERE workspace_id = ? AND entity = 'knowledge' AND record_id IN (SELECT id FROM knowledge_chunks WHERE workspace_id = ? AND source_id = ?)",
			tenant.WorkspaceID, tenant.WorkspaceID, source.ID); err != nil {
			return err
		}
		return model.Update(ctx, &source, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Removed. The assistant no longer uses it.")

	return web.Back()
}

func Enrich(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "company")
	if err != nil {
		return web.Fail(err)
	}

	filled, err := EnrichCompany(r, tenant, id)
	if err != nil {
		return web.Fail(Explain(err))
	}

	if filled == 0 {
		inertia.Flash(r, "toast", "Nothing new found on their website.")
	} else {
		inertia.Flash(r, "toast", fmt.Sprintf("Filled in %d details from their website.", filled))
	}

	return web.Back()
}

func EnrichCompany(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (int, error) {
	company, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Company, error) {
		return model.Query[models.Company]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LiveCompanies).First(ctx)
	})
	if err != nil {
		return 0, err
	}

	profile, err := ai.Enrich(ctx, tenant, company)
	if err != nil {
		return 0, err
	}

	filled := 0
	err = tenancy.Run(events.As(ctx, &tenant.UserID, events.SourceAI), tenant.WorkspaceID, func(ctx context.Context) error {
		change := db.Values{}
		fill := func(column string, current *string, value string, limit int) {
			value = strings.TrimSpace(value)
			if (current == nil || *current == "") && value != "" && len([]rune(value)) <= limit {
				change[column] = value
				filled++
			}
		}
		fill("city", company.City, profile.City, 128)
		fill("phone", company.Phone, strings.ReplaceAll(profile.Phone, " ", ""), 16)
		fill("email", company.Email, strings.ToLower(profile.Email), 256)
		if len(profile.Country) == 2 {
			fill("country", company.Country, strings.ToUpper(profile.Country), 2)
		}
		if profile.Description != "" {
			about := "About: " + profile.Description
			if profile.Size != "" {
				about += " Size: " + profile.Size + "."
			}
			if company.Notes == nil || !strings.Contains(*company.Notes, "About: ") {
				notes := about
				if company.Notes != nil && *company.Notes != "" {
					notes = about + "\n\n" + *company.Notes
				}
				change["notes"] = notes
				filled++
			}
		}
		if len(change) == 0 {
			return nil
		}

		return model.Update(ctx, &company, change)
	})

	return filled, err
}

type Settings struct {
	Enabled        *bool                         `json:"enabled"`
	Provider       *models.AIProvider            `json:"provider"`
	OpenRouterKey  validation.Sometimes[*string] `json:"openrouter_key"`
	AnthropicKey   validation.Sometimes[*string] `json:"anthropic_key"`
	OpenAIKey      validation.Sometimes[*string] `json:"openai_key"`
	Model          validation.Sometimes[*string] `json:"model"`
	QuickModel     validation.Sometimes[*string] `json:"quick_model"`
	AppliesChanges *bool                         `json:"applies_changes"`
	SendsMessages  *bool                         `json:"sends_messages"`
	Budget         validation.Sometimes[*string] `json:"budget"`
	IdealCustomer  validation.Sometimes[*string] `json:"ideal_customer"`
}

func (f *Settings) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Model, rule.Max(64)), rule.Field(&f.QuickModel, rule.Max(64)), rule.Field(&f.IdealCustomer, rule.Max(2000)),
		rule.Field(&f.Provider, rule.In(models.ProviderOpenRouter, models.ProviderAnthropic, models.ProviderOpenAI)),
		rule.Field(&f.OpenRouterKey, rule.Max(512)), rule.Field(&f.AnthropicKey, rule.Max(512)), rule.Field(&f.OpenAIKey, rule.Max(512)))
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

		change := db.Values{}
		if form.Enabled != nil {
			change["ai_enabled"] = *form.Enabled
		}
		for column, typed := range map[string]validation.Sometimes[*string]{"ai_openrouter_key": form.OpenRouterKey,
			"ai_anthropic_key": form.AnthropicKey, "ai_openai_key": form.OpenAIKey} {
			if !typed.Present {
				continue
			}
			change[column] = nil
			if key := strings.TrimSpace(valueOr(typed.Value)); key != "" {
				change[column] = key
			}
		}
		provider := workspace.AIProvider
		if form.Provider != nil {
			provider = *form.Provider
			change["ai_provider"] = provider
			for column, current := range map[string]*string{"ai_model": workspace.AIModel, "ai_quick_model": workspace.AIQuickModel} {
				if current != nil && !ai.OffersFor(provider, *current) {
					change[column] = nil
				}
			}
		}
		for column, picked := range map[string]validation.Sometimes[*string]{"ai_model": form.Model, "ai_quick_model": form.QuickModel} {
			switch {
			case !picked.Present:
			case picked.Value == nil || *picked.Value == "":
				change[column] = nil
			case ai.OffersFor(provider, *picked.Value):
				change[column] = *picked.Value
			default:
				return lookups.Invalid(strings.TrimPrefix(column, "ai_"), "Pick one of the offered models.")
			}
		}
		if form.AppliesChanges != nil {
			change["ai_applies_changes"] = *form.AppliesChanges
		}
		if form.SendsMessages != nil {
			change["ai_sends_messages"] = *form.SendsMessages
		}
		if form.IdealCustomer.Present {
			change["ideal_customer"] = form.IdealCustomer.Value
		}
		if form.Budget.Present {
			change["ai_budget_minor"] = nil
			if typed := strings.TrimSpace(valueOr(form.Budget.Value)); typed != "" {
				invalid := lookups.Invalid("budget", "Enter a monthly budget in dollars, such as 25.")
				if workspace.AIBudgetCurrency == "KES" {
					invalid = lookups.Invalid("budget", "Enter a monthly budget in KES, such as 500.")
				}
				var amount numeric.Decimal
				if err := amount.UnmarshalText([]byte(strings.ReplaceAll(typed, ",", ""))); err != nil {
					return invalid
				}
				budget, ok := money.FromDecimal(amount, workspace.AIBudgetCurrency)
				if !ok || budget.Minor < 0 {
					return invalid
				}
				change["ai_budget_minor"] = budget.Minor
			}
		}
		if len(change) == 0 {
			return nil
		}

		return model.Update(ctx, &workspace, change)
	})
	if err != nil {
		return web.Fail(err)
	}

	switch {
	case form.Model.Present, form.QuickModel.Present:
		inertia.Flash(r, "toast", "AI model saved.")
	case form.IdealCustomer.Present:
		inertia.Flash(r, "toast", "Saved. New leads are judged against it.")
	case form.Budget.Present:
		inertia.Flash(r, "toast", "AI budget saved.")
	case form.AppliesChanges != nil && *form.AppliesChanges:
		inertia.Flash(r, "toast", "The assistant now makes changes without asking.")
	case form.AppliesChanges != nil:
		inertia.Flash(r, "toast", "The assistant now asks before making changes.")
	case form.SendsMessages != nil && *form.SendsMessages:
		inertia.Flash(r, "toast", "The assistant now sends messages and quotes without asking.")
	case form.SendsMessages != nil:
		inertia.Flash(r, "toast", "The assistant now asks before sending anything.")
	case form.Enabled != nil && *form.Enabled:
		inertia.Flash(r, "toast", "AI features are on.")
	case form.Enabled != nil:
		inertia.Flash(r, "toast", "AI features are off.")
	}

	return web.Back()
}

type Usage struct {
	Feature      string `json:"feature"`
	Model        string `json:"model"`
	Calls        int64  `json:"calls"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

func MonthUsage(ctx context.Context, tenant tenancy.Tenant) ([]Usage, error) {
	now := date.Now(ctx)
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	return db.Select[Usage](ctx, `SELECT feature, model, count(*) AS calls, coalesce(sum(input_tokens), 0)::bigint AS input_tokens,
        coalesce(sum(output_tokens), 0)::bigint AS output_tokens FROM ai_usage
        WHERE workspace_id = ? AND created_at >= ? GROUP BY feature, model ORDER BY feature, model`, tenant.WorkspaceID, start)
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
	ctx = tenancy.With(ctx, tenant)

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
			CompanyID: link.CompanyID, PartnerID: link.PartnerID,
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
	if !entity.Linkable() || !tenant.Offers(entity) {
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

func valueOr(text *string) string {
	if text == nil {
		return ""
	}

	return *text
}

func Explain(err error) error {
	switch {
	case errors.Is(err, ai.ErrNotConfigured):
		return lookups.Invalid("ai", "AI has no key for this workspace's provider yet. Add one in Settings, Workspace, or pick another provider.")
	case errors.Is(err, ai.ErrDisabled):
		return lookups.Invalid("ai", "An admin needs to turn on AI features in settings first.")
	case errors.Is(err, ai.ErrRefused):
		return lookups.Invalid("ai", "The assistant declined this one.")
	case errors.Is(err, ai.ErrNoListener):
		return lookups.Invalid("ai", "None of the offered models can listen to recordings right now.")
	case errors.Is(err, ai.ErrOverBudget):
		return lookups.Invalid("ai", "This month's AI budget is spent. A manager can raise it in settings.")
	case errors.Is(err, ai.ErrUnpriced):
		return lookups.Invalid("ai", "AI prices can't be read right now, so the budget can't be checked. Try again in a few minutes.")
	}
	var apiErr *ai.APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.Status == http.StatusPaymentRequired:
			return lookups.Invalid("ai", "The OpenRouter account is out of credits.")
		case apiErr.Status == http.StatusUnauthorized:
			return lookups.Invalid("ai", "The OpenRouter key was refused. Check OPENROUTER_API_KEY.")
		case apiErr.Status == http.StatusTooManyRequests || apiErr.Status >= 500:
			return lookups.Invalid("ai", "The assistant is busy. Try again in a minute.")
		}
		return lookups.Invalid("ai", "The assistant couldn't handle that request.")
	}

	return err
}
