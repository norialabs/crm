package calls

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/storage"
	"go.laravel.com/workflow"

	"app/actions"
	"app/ai"
	"app/channels"
	"app/events"
	"app/models"
	"app/tenancy"
)

type Call struct {
	Source     string
	ExternalID string
	Direction  models.CallDirection
	Outcome    models.CallOutcome
	Phone      string
	Seconds    int32
}

func (c Call) valid() error {
	switch {
	case c.Source == "" || len(c.Source) > 32:
		return errors.New("a call needs its provider name")
	case c.ExternalID == "" || len(c.ExternalID) > 128:
		return errors.New("a call needs the provider's call id")
	case c.Direction != models.CallInbound && c.Direction != models.CallOutbound:
		return errors.New("a call is inbound or outbound")
	}
	return nil
}

func Settings(ctx context.Context, workspaceID uuid.UUID) (models.CallSettings, error) {
	found, err := model.Query[models.CallSettings]().WhereEq("workspace_id", workspaceID).First(ctx)
	if db.IsNotFound(err) {
		return models.CallSettings{WorkspaceID: workspaceID, CallbackTasks: true, CallbackMinutes: 15,
			TemplateLanguage: "en", StartHour: 8, EndHour: 20}, nil
	}
	return found, err
}

func Record(ctx context.Context, workspaceID uuid.UUID, call Call) (uuid.UUID, error) {
	if err := call.valid(); err != nil {
		return uuid.Nil(), err
	}
	if normalized, ok := models.NormalizePhone(call.Phone); ok {
		call.Phone = normalized
	} else {
		call.Phone = ""
	}
	call.Seconds = max(call.Seconds, 0)
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceSync)
	return tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (uuid.UUID, error) {
		var id uuid.UUID
		if _, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "calls:"+workspaceID.String()); err != nil {
			return id, err
		}
		existing, err := model.Query[models.Activity]().WhereEq("workspace_id", workspaceID).
			WhereEq("source", call.Source).WhereEq("external_id", call.ExternalID).First(ctx)
		if err == nil {
			return existing.ID, nil
		}
		if !db.IsNotFound(err) {
			return id, err
		}
		workspace, err := model.Find[models.Workspace](ctx, workspaceID)
		if db.IsNotFound(err) || (err == nil && !workspace.Available()) {
			return id, nil
		}
		if err != nil {
			return id, err
		}
		settings, err := Settings(ctx, workspaceID)
		if err != nil {
			return id, err
		}
		owner, err := receiver(ctx, workspaceID, settings.AssigneeID)
		if err != nil {
			return id, err
		}

		now := date.Now(ctx)
		subject := "Inbound call"
		if call.Direction == models.CallOutbound {
			subject = "Outbound call"
		}
		missed := call.Direction == models.CallInbound && call.Outcome != models.CallConnected
		if missed {
			subject = "Missed call"
		}
		activity := models.Activity{
			WorkspaceID: workspaceID, Kind: models.ActivityCall, Subject: subject, CompletedAt: &now,
			CallDirection: &call.Direction, CallOutcome: &call.Outcome, DurationSeconds: &call.Seconds, CreatorID: owner,
			AssigneeID: &owner, Source: &call.Source, ExternalID: &call.ExternalID,
		}
		newCaller := false
		if call.Phone != "" {
			contacts, err := model.Query[models.Contact]().WhereEq("workspace_id", workspaceID).Scope(models.LiveContacts).
				WhereRaw("regexp_replace(phone, '[^0-9]', '', 'g') = ?", strings.TrimPrefix(call.Phone, "+")).Limit(2).Get(ctx)
			if err != nil {
				return id, err
			}
			switch len(contacts) {
			case 0:
				contact := models.Contact{WorkspaceID: workspaceID, FirstName: call.Phone, Phone: &call.Phone, OwnerID: &owner}
				if err := model.Create(ctx, &contact); err != nil {
					return id, err
				}
				contacts = append(contacts, contact)
				newCaller = true
			case 2:
				activity.Body = new("Several contacts use " + call.Phone + ". Match the call before following up.")
			}
			if len(contacts) == 1 {
				contact := contacts[0]
				activity.ContactID, activity.CompanyID = &contact.ID, contact.CompanyID
				if contact.OwnerID != nil {
					activity.AssigneeID = contact.OwnerID
				}
			}
		}
		if err := model.Create(ctx, &activity); err != nil {
			return id, err
		}
		changes := []events.Change{
			{Field: "direction", After: new(string(call.Direction))}, {Field: "outcome", After: new(string(call.Outcome))},
			{Field: "minutes", After: new(strconv.FormatFloat(float64(call.Seconds)/60, 'f', 2, 64))},
			{Field: "caller_new", After: new(strconv.FormatBool(newCaller))},
		}
		if err := events.RecordType(ctx, workspaceID, models.EntityActivity, activity.ID, "call.ended", changes...); err != nil {
			return id, err
		}
		if missed {
			if err := events.RecordType(ctx, workspaceID, models.EntityActivity, activity.ID, "call.missed", changes...); err != nil {
				return id, err
			}
		}
		if missed && settings.CallbackTasks {
			due := now.Add(time.Duration(settings.CallbackMinutes) * time.Minute)
			task := models.Activity{WorkspaceID: workspaceID, Kind: models.ActivityTask, Subject: "Return the missed call",
				DueAt: &due, CreatorID: activity.CreatorID, AssigneeID: activity.AssigneeID,
				ContactID: activity.ContactID, CompanyID: activity.CompanyID, Body: activity.Body}
			if err := model.Create(ctx, &task); err != nil {
				return id, err
			}
		}
		if activity.ContactID != nil && call.Direction == models.CallInbound && (missed || call.Outcome == models.CallConnected) &&
			((missed && settings.MissedTemplate != nil) || (!missed && settings.AnsweredTemplate != nil)) {
			if _, err := queue.Dispatch(ctx, FollowUpCall{WorkspaceID: workspaceID, ActivityID: activity.ID, Missed: missed}); err != nil {
				return id, err
			}
		}
		return activity.ID, nil
	})
}

func receiver(ctx context.Context, workspaceID uuid.UUID, assignee *uuid.UUID) (uuid.UUID, error) {
	if assignee != nil {
		member, err := model.Query[models.Membership]().WhereEq("workspace_id", workspaceID).WhereEq("user_id", *assignee).
			Scope(models.LiveMemberships).First(ctx)
		if err == nil {
			return member.UserID, nil
		}
		if !db.IsNotFound(err) {
			return uuid.Nil(), err
		}
	}
	owner, err := model.Query[models.Membership]().WhereEq("workspace_id", workspaceID).WhereEq("role", models.RoleOwner).
		Scope(models.LiveMemberships).OrderBy("id").First(ctx)
	return owner.UserID, err
}

type FollowUpCall struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	ActivityID  uuid.UUID `json:"activity_id"`
	Missed      bool      `json:"missed"`
}

func (FollowUpCall) JobName() string { return "calls.follow_up" }

func (j FollowUpCall) Handle(ctx context.Context) error {
	ctx = tenancy.Without(ctx)
	workspace, err := model.Find[models.Workspace](ctx, j.WorkspaceID)
	if db.IsNotFound(err) || (err == nil && !workspace.Available()) {
		return nil
	}
	if err != nil {
		return err
	}
	recipes, err := tenancy.RunValue(ctx, j.WorkspaceID, func(ctx context.Context) (models.CallSettings, error) {
		return Settings(ctx, j.WorkspaceID)
	})
	if err != nil {
		return err
	}
	template := recipes.AnsweredTemplate
	if j.Missed {
		template = recipes.MissedTemplate
	}
	if template == nil || *template == "" {
		return nil
	}
	now := date.Now(ctx)
	zone, err := time.LoadLocation(workspace.Timezone)
	if err != nil {
		return err
	}
	local := now.In(zone)
	start := time.Date(local.Year(), local.Month(), local.Day(), int(recipes.StartHour), 0, 0, 0, zone)
	if local.Hour() >= int(recipes.EndHour) {
		start = start.AddDate(0, 0, 1)
	}
	if now.Before(start) {
		_, err := queue.Delay(start.Sub(now)).Dispatch(ctx, j)
		return err
	}
	route, err := channels.Workspace(ctx, j.WorkspaceID, models.ChannelWhatsApp)
	if err != nil || route.Provider == "" {
		return err
	}
	message, err := tenancy.RunValue(ctx, j.WorkspaceID, func(ctx context.Context) (models.Message, error) {
		activity, err := model.Query[models.Activity]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", j.ActivityID).
			Scope(models.LiveActivities).LockForUpdate().First(ctx)
		if db.IsNotFound(err) || (err == nil && activity.ContactID == nil) {
			return models.Message{}, nil
		}
		if err != nil {
			return models.Message{}, err
		}
		if activity.CompletedAt == nil || activity.CompletedAt.Before(now.Add(-24*time.Hour)) {
			return models.Message{}, nil
		}
		key := "call:" + activity.ID.String()
		sent, err := model.Query[models.Message]().WhereEq("workspace_id", j.WorkspaceID).
			WhereEq("direction", "outbound").WhereEq("channel", models.ChannelWhatsApp).WhereEq("thread_key", key).Exists(ctx)
		if err != nil || sent {
			return models.Message{}, err
		}
		contact, err := model.Query[models.Contact]().WhereEq("workspace_id", j.WorkspaceID).
			WhereEq("id", *activity.ContactID).Scope(models.LiveContacts).First(ctx)
		if db.IsNotFound(err) || (err == nil && contact.Phone == nil) {
			return models.Message{}, nil
		}
		if err != nil {
			return models.Message{}, err
		}
		allowed, _, err := actions.Reachable(ctx, j.WorkspaceID, contact.ID, models.ChannelWhatsApp, true)
		if err != nil || !allowed {
			return models.Message{}, err
		}
		phone, ok := models.NormalizePhone(*contact.Phone)
		if !ok {
			return models.Message{}, nil
		}
		text := "WhatsApp template: " + *template
		message := models.Message{WorkspaceID: j.WorkspaceID, ContactID: &contact.ID,
			CompanyID: contact.CompanyID, Channel: models.ChannelWhatsApp, Direction: "outbound", Provider: route.Provider,
			Status: models.MessageQueued, ThreadKey: &key, ToAddresses: &phone,
			BodyText: &text, Snippet: &text, SentAt: now}
		err = actions.RecordOutbound(ctx, &message)
		return message, err
	})
	if err != nil || message.ID == (uuid.UUID{}) {
		return err
	}
	externalID, sendErr := route.Send(ctx, channels.Message{Channel: "whatsapp", To: *message.ToAddresses, Key: *message.ThreadKey,
		Reference: message.ID.String(), Template: &channels.Template{Name: *template, Language: recipes.TemplateLanguage}})
	status := models.MessageSent
	var failure *string
	if sendErr != nil {
		status, failure = models.MessageFailed, new(sendErr.Error())
	}
	return tenancy.Run(ctx, j.WorkspaceID, func(ctx context.Context) error {
		return actions.RecordSendResult(ctx, &message, externalID, status, failure)
	})
}

func SaveRecording(ctx context.Context, workspaceID uuid.UUID, source, externalID string, audio []byte, format string) error {
	if len(audio) == 0 {
		return errors.New("the recording is empty")
	}
	file := "recordings/" + workspaceID.String() + "/" + uuid.NewV7().String() + "." + format
	if err := storage.Put(ctx, file, audio); err != nil {
		return err
	}
	_, err := workflow.PurgeWhenFinished().Start(ctx, TranscribeCall{WorkspaceID: workspaceID, Source: source, ExternalID: externalID, File: file, Format: format})
	return err
}

var Workflows = []any{TranscribeCall{}}

type TranscribeCall struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	Source      string    `json:"source"`
	ExternalID  string    `json:"external_id"`
	File        string    `json:"file"`
	Format      string    `json:"format"`
}

type transcribePrep struct {
	Ready      bool      `json:"ready"`
	Pieces     int       `json:"pieces"`
	ActivityID uuid.UUID `json:"activity_id"`
	CreatorID  uuid.UUID `json:"creator_id"`
}

func (TranscribeCall) WorkflowName() string { return "calls.transcribe" }

func (j TranscribeCall) Handle(run *workflow.Run) error {
	prep, err := run.Step("prepare", j.prepare)
	if err != nil {
		return err
	}
	if !prep.Ready {
		return nil
	}
	var parts []string
	for n := 0; n < prep.Pieces; n++ {
		text, err := run.Step(fmt.Sprintf("transcribe chunk %d", n), func(ctx context.Context) (string, error) {
			return j.transcribe(ctx, prep.CreatorID, n)
		}, workflow.Tries(3), workflow.Backoff(time.Minute, 5*time.Minute), workflow.Timeout(30*time.Minute))
		if err != nil {
			return err
		}
		parts = append(parts, strings.TrimSpace(text))
	}
	return run.Do("save transcript", func(ctx context.Context) error {
		return j.save(ctx, prep.ActivityID, strings.Join(parts, "\n\n"))
	})
}

func (j TranscribeCall) Failed(ctx context.Context, _ error) error {
	if j.File == "" {
		return nil
	}
	return storage.Delete(tenancy.Without(ctx), j.File)
}

func (j TranscribeCall) prepare(ctx context.Context) (transcribePrep, error) {
	ctx = tenancy.Without(ctx)
	prep := transcribePrep{}
	if ai.Ready(ctx, j.WorkspaceID) != nil {
		return prep, storage.Delete(ctx, j.File)
	}
	activity, err := tenancy.RunValue(ctx, j.WorkspaceID, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("source", j.Source).
			WhereEq("external_id", j.ExternalID).Scope(models.LiveActivities).First(ctx)
	})
	if db.IsNotFound(err) || (err == nil && activity.Body != nil && strings.Contains(*activity.Body, "Transcript\n")) {
		return prep, storage.Delete(ctx, j.File)
	}
	if err != nil {
		return prep, err
	}
	audio, err := storage.Get(ctx, j.File)
	if err != nil {
		return prep, err
	}
	pieces := [][]byte{audio}
	if j.Format == "mp3" {
		pieces = ai.SplitMP3(audio, ai.AudioPartBytes)
	}
	prep.Ready = true
	prep.Pieces = len(pieces)
	prep.ActivityID = activity.ID
	prep.CreatorID = activity.CreatorID
	return prep, nil
}

func (j TranscribeCall) transcribe(ctx context.Context, creatorID uuid.UUID, n int) (string, error) {
	ctx = tenancy.Without(ctx)
	audio, err := storage.Get(ctx, j.File)
	if err != nil {
		return "", err
	}
	pieces := [][]byte{audio}
	if j.Format == "mp3" {
		pieces = ai.SplitMP3(audio, ai.AudioPartBytes)
	}
	if n < 0 || n >= len(pieces) {
		return "", nil
	}
	return ai.Transcribe(ctx, j.WorkspaceID, &creatorID, pieces[n], j.Format)
}

func (j TranscribeCall) save(ctx context.Context, activityID uuid.UUID, transcript string) error {
	ctx = tenancy.Without(ctx)
	err := tenancy.Run(ctx, j.WorkspaceID, func(ctx context.Context) error {
		current, err := model.Query[models.Activity]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", activityID).
			Scope(models.LiveActivities).LockForUpdate().First(ctx)
		if db.IsNotFound(err) || (err == nil && current.Body != nil && strings.Contains(*current.Body, "Transcript\n")) {
			return nil
		}
		if err != nil {
			return err
		}
		body := "Transcript\n" + transcript
		if current.Body != nil {
			body = *current.Body + "\n\n" + body
		}
		if err := model.Update(ctx, &current, db.Values{"body": body}); err != nil {
			return err
		}
		return events.Record(ctx, j.WorkspaceID, models.EntityActivity, current.ID, "transcribed")
	})
	if err != nil {
		return err
	}
	return storage.Delete(ctx, j.File)
}
