package jobs

import (
	"context"
	"errors"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/queue"

	"app/actions"
	"app/events"
	"app/mailboxes"
	"app/models"
	"app/tenancy"
)

type SyncMailbox struct {
	WorkspaceID  uuid.UUID `json:"workspace_id"`
	ConnectionID uuid.UUID `json:"connection_id"`
}

func (SyncMailbox) JobName() string { return "mailboxes.sync" }

func (SyncMailbox) JobOptions() queue.Options {
	return queue.Options{Tries: 3, Backoff: []time.Duration{time.Minute, 5 * time.Minute}, Timeout: 5 * time.Minute, UniqueFor: 15 * time.Minute}
}

func (j SyncMailbox) UniqueID() string { return j.ConnectionID.String() }

func (j SyncMailbox) Handle(ctx context.Context) error {
	ctx = tenancy.Without(ctx)

	connection, err := tenancy.RunValue(ctx, j.WorkspaceID, func(ctx context.Context) (models.MailboxConnection, error) {
		return model.Query[models.MailboxConnection]().
			WhereEq("workspace_id", j.WorkspaceID).
			WhereEq("id", j.ConnectionID).
			Scope(models.LiveMailboxes).
			First(ctx)
	})
	if db.IsNotFound(err) {
		return queue.Delete()
	}
	if err != nil {
		return err
	}

	return SyncConnection(ctx, connection)
}

func SyncConnection(ctx context.Context, connection models.MailboxConnection) error {
	token, err := Token(ctx, &connection)
	if err != nil {
		return fail(ctx, connection, err)
	}

	now := date.Now(ctx)
	since := now.AddDate(0, 0, -30)
	if connection.MailSyncedUntil != nil {
		since = connection.MailSyncedUntil.Add(-10 * time.Minute)
	}

	messages, err := mailboxes.Messages(ctx, connection.Provider, token, since, 100)
	if err != nil {
		return fail(ctx, connection, err)
	}

	latest := since
	err = tenancy.Run(ctx, connection.WorkspaceID, func(ctx context.Context) error {
		for _, message := range messages {
			if _, err := actions.RecordEmail(ctx, connection, message); err != nil {
				return err
			}
			if message.SentAt.After(latest) {
				latest = message.SentAt
			}
		}

		return nil
	})
	if err != nil {
		return err
	}

	from := now.AddDate(0, 0, -30)
	if connection.CalendarSyncedAt != nil {
		from = now.AddDate(0, 0, -7)
	}
	meetings, err := mailboxes.Events(ctx, connection.Provider, token, from, now.AddDate(0, 0, 60))
	if err != nil {
		return fail(ctx, connection, err)
	}

	return tenancy.Run(ctx, connection.WorkspaceID, func(ctx context.Context) error {
		for _, meeting := range meetings {
			if _, err := actions.RecordMeeting(ctx, connection, meeting); err != nil {
				return err
			}
		}

		if len(messages) == 0 {
			latest = now
		}

		return model.Update(ctx, &connection, db.Values{
			"mail_synced_until":  latest,
			"calendar_synced_at": now,
			"status":             "active",
			"last_error":         nil,
		})
	})
}

func Token(ctx context.Context, connection *models.MailboxConnection) (string, error) {
	if connection.ExpiresAt == nil || connection.ExpiresAt.After(date.Now(ctx).Add(time.Minute)) {
		return connection.AccessToken.Value, nil
	}
	if connection.RefreshToken == nil {
		return "", errors.New("the mailbox needs to be connected again")
	}

	tokens, err := mailboxes.Refresh(ctx, connection.Provider, connection.RefreshToken.Value)
	if err != nil {
		return "", err
	}

	err = tenancy.Run(ctx, connection.WorkspaceID, func(ctx context.Context) error {
		return model.Update(ctx, connection, db.Values{
			"access_token":  tokens.AccessToken,
			"refresh_token": tokens.RefreshToken,
			"expires_at":    tokens.ExpiresAt,
		})
	})

	return tokens.AccessToken, err
}

func fail(ctx context.Context, connection models.MailboxConnection, cause error) error {
	message := cause.Error()
	if len(message) > 1024 {
		message = message[:1024]
	}
	_ = tenancy.Run(ctx, connection.WorkspaceID, func(ctx context.Context) error {
		return model.Update(ctx, &connection, db.Values{"status": "error", "last_error": message})
	})

	return queue.Fail(cause)
}

func QueueMailboxSyncs(ctx context.Context) error {
	ctx = tenancy.Without(ctx)

	workspaces, err := db.Select[uuid.UUID](ctx, "SELECT id FROM workspaces WHERE deletion_requested_at IS NULL AND suspended_at IS NULL ORDER BY id")
	if err != nil {
		return err
	}

	for _, workspaceID := range workspaces {
		connections, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) ([]models.MailboxConnection, error) {
			return model.Query[models.MailboxConnection]().
				WhereEq("workspace_id", workspaceID).
				Scope(models.LiveMailboxes).
				Get(ctx)
		})
		if err != nil {
			return err
		}
		for _, connection := range connections {
			if _, err := queue.Dispatch(ctx, SyncMailbox{WorkspaceID: workspaceID, ConnectionID: connection.ID}); err != nil {
				return err
			}
		}
	}

	return nil
}

const meetingMinutes = 30

type PushMeeting struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	ActivityID  uuid.UUID `json:"activity_id"`
}

func (PushMeeting) JobName() string { return "calendar.push" }

func (PushMeeting) JobOptions() queue.Options {
	return queue.Options{Tries: 3, Backoff: []time.Duration{time.Minute, 5 * time.Minute}, Timeout: time.Minute, UniqueFor: 5 * time.Minute}
}

func (j PushMeeting) UniqueID() string { return j.ActivityID.String() }

func (j PushMeeting) Handle(ctx context.Context) error {
	ctx = tenancy.Without(ctx)

	activity, err := tenancy.RunValue(ctx, j.WorkspaceID, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().
			With("contact").
			WhereEq("workspace_id", j.WorkspaceID).
			WhereEq("id", j.ActivityID).
			First(ctx)
	})
	if db.IsNotFound(err) {
		return queue.Delete()
	}
	if err != nil {
		return err
	}

	provider := ""
	if activity.Source != nil {
		var found bool
		if provider, found = strings.CutSuffix(*activity.Source, "_calendar"); !found {
			return nil
		}
	}
	gone := activity.DeletedAt != nil || activity.Kind != models.ActivityMeeting || activity.DueAt == nil
	if gone && activity.ExternalID == nil {
		return nil
	}

	owner := activity.CreatorID
	if activity.AssigneeID != nil {
		owner = *activity.AssigneeID
	}
	connection, err := tenancy.RunValue(ctx, j.WorkspaceID, func(ctx context.Context) (models.MailboxConnection, error) {
		return model.Query[models.MailboxConnection]().
			WhereEq("workspace_id", j.WorkspaceID).
			WhereEq("user_id", owner).
			When(provider != "", func(q *model.Builder[models.MailboxConnection]) *model.Builder[models.MailboxConnection] {
				return q.WhereEq("provider", provider)
			}).
			Scope(models.LiveMailboxes).
			OrderBy("created_at").
			First(ctx)
	})
	if db.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}

	token, err := Token(ctx, &connection)
	if err != nil {
		return fail(ctx, connection, err)
	}

	if gone {
		err := mailboxes.DeleteEvent(ctx, connection.Provider, token, *activity.ExternalID, activity.InviteContact)
		if errors.Is(err, mailboxes.ErrCalendarAccess) {
			return fail(ctx, connection, err)
		}

		return err
	}

	externalID := ""
	if activity.ExternalID != nil {
		externalID = *activity.ExternalID
	}
	saved, err := mailboxes.SaveEvent(ctx, connection.Provider, token, externalID, meetingEvent(activity))
	if errors.Is(err, mailboxes.ErrCalendarAccess) {
		return fail(ctx, connection, err)
	}
	if err != nil {
		return err
	}
	if saved == externalID {
		return nil
	}

	source := connection.Provider + "_calendar"
	return tenancy.Run(events.As(ctx, nil, events.SourceSync), j.WorkspaceID, func(ctx context.Context) error {
		return model.Update(ctx, &activity, db.Values{"source": source, "external_id": saved})
	})
}

func meetingEvent(activity models.Activity) mailboxes.Event {
	var lines []string
	if activity.Body != nil && strings.TrimSpace(*activity.Body) != "" {
		lines = append(lines, *activity.Body)
	}
	if contact := activity.Contact; contact != nil {
		with := strings.TrimSpace(contact.FirstName + " " + valueOr(contact.LastName))
		if contact.Email != nil {
			with += " <" + *contact.Email + ">"
		}
		lines = append(lines, "With "+with)
	}

	end := activity.DueAt.Add(meetingMinutes * time.Minute)
	if activity.EndsAt != nil {
		end = *activity.EndsAt
	}
	event := mailboxes.Event{
		Subject:     activity.Subject,
		Description: strings.Join(lines, "\n\n"),
		Start:       *activity.DueAt,
		End:         end,
	}
	if contact := activity.Contact; activity.InviteContact && contact != nil && contact.Email != nil {
		event.Invite = []mailboxes.Address{{Name: strings.TrimSpace(contact.FirstName + " " + valueOr(contact.LastName)), Email: *contact.Email}}
	}

	return event
}

func valueOr(text *string) string {
	if text == nil {
		return ""
	}

	return *text
}
