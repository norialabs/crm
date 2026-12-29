package actions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/storage"
	"go.laravel.com/str"
	"go.laravel.com/web"
	"go.laravel.com/workflow"

	"app/models"
	"app/tenancy"
)

var defaultStages = []struct {
	name        string
	probability int16
}{
	{"Lead", 10},
	{"Qualified", 25},
	{"Proposal", 50},
	{"Negotiation", 75},
	{"Commitment", 90},
}

const InvitationDays = 14

func CreateWorkspace(ctx context.Context, owner models.User, name, currency string) (models.Workspace, error) {
	return CreateWorkspaceWithPlan(ctx, owner, name, currency, models.PlanEnterprise, models.BillingCycleMonthly, models.SubscriptionActive)
}

func CreateWorkspaceWithPlan(
	ctx context.Context,
	owner models.User,
	name, currency string,
	plan models.Plan,
	cycle models.BillingCycle,
	status models.SubscriptionStatus,
) (models.Workspace, error) {
	if plan == "" {
		plan = models.PlanMicro
	}
	if cycle == "" {
		cycle = models.BillingCycleMonthly
	}
	if status == "" {
		status = models.SubscriptionTrial
	}
	now := date.Now(ctx)
	var trialEndsAt *time.Time
	if status == models.SubscriptionTrial {
		end := now.AddDate(0, 0, models.TrialDays)
		trialEndsAt = &end
	}

	return db.TransactionValue(ctx, func(ctx context.Context) (models.Workspace, error) {
		workspace, err := insertWithFreeSlug(ctx, name, currency, plan, cycle, status, trialEndsAt)
		if err != nil {
			return workspace, err
		}

		err = tenancy.Run(ctx, workspace.ID, func(ctx context.Context) error {
			settings := models.JSONObject{"features": workspace.DefaultFeaturesForPlan().Map()}
			if err := model.Update(ctx, &workspace, db.Values{
				"partners_enabled": false,
				"settings":         db.NewJSON(settings),
			}); err != nil {
				return err
			}

			membership := models.Membership{WorkspaceID: workspace.ID, UserID: owner.ID, Role: models.RoleOwner}
			if err := model.Create(ctx, &membership); err != nil {
				return err
			}

			if _, err := SeedDefaultPipeline(ctx, workspace.ID); err != nil {
				return err
			}

			if err := SeedCloseReasons(ctx, workspace.ID); err != nil {
				return err
			}

			kind := models.BillingActivated
			if status == models.SubscriptionTrial {
				kind = models.BillingTrialStarted
			}
			note := "Workspace created on " + workspace.PlanSpec().Name + " plan"
			if status == models.SubscriptionTrial {
				note += " (14-day trial)"
			}
			return RecordBillingEvent(ctx, workspace.ID, kind, &plan, &cycle, 0, "KES", nil, &note, &owner.ID)
		})

		return workspace, err
	})
}

func SeedDefaultPipeline(ctx context.Context, workspaceID uuid.UUID) (models.Pipeline, error) {
	pipeline := models.Pipeline{WorkspaceID: workspaceID, Name: "Sales", Position: 0}
	if err := model.Create(ctx, &pipeline); err != nil {
		return pipeline, err
	}

	for position, stage := range defaultStages {
		created := models.PipelineStage{
			WorkspaceID: workspaceID,
			PipelineID:  pipeline.ID,
			Name:        stage.name,
			Position:    int32(position),
			Probability: stage.probability,
		}
		if err := model.Create(ctx, &created); err != nil {
			return pipeline, err
		}
	}

	return pipeline, nil
}

func SeedCloseReasons(ctx context.Context, workspaceID uuid.UUID) error {
	for _, outcome := range []models.DealStatus{models.DealWon, models.DealLost} {
		for position, label := range models.DefaultCloseReasons[outcome] {
			reason := models.CloseReason{WorkspaceID: workspaceID, Outcome: outcome, Label: label, Position: int32(position)}
			if err := model.Create(ctx, &reason); err != nil {
				return err
			}
		}
	}

	return nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))

	return hex.EncodeToString(sum[:])
}

func Invite(ctx context.Context, workspaceID, inviterID uuid.UUID, email string, role models.Role) (models.Invitation, string, error) {
	token := str.Random(48)
	tokenHash := HashToken(token)

	invitation, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.Invitation, error) {
		_, err := model.Query[models.Invitation]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("email", email).
			WhereNull("accepted_at").
			WhereNull("deleted_at").
			Update(ctx, db.Values{"deleted_at": date.Now(ctx)})
		if err != nil {
			return models.Invitation{}, err
		}

		invitation := models.Invitation{
			WorkspaceID: workspaceID,
			Email:       email,
			Role:        role,
			TokenHash:   tokenHash,
			InviterID:   inviterID,
			ExpiresAt:   date.Now(ctx).Add(InvitationDays * 24 * time.Hour),
		}

		return invitation, model.Create(ctx, &invitation)
	})

	return invitation, token, err
}

func FindInvitation(ctx context.Context, token string) (*models.Invitation, error) {
	tokenHash := HashToken(token)

	return tenancy.ByInvitationToken(ctx, tokenHash, func(ctx context.Context) (*models.Invitation, error) {
		invitation, err := model.Query[models.Invitation]().
			With("workspace").
			WhereEq("token_hash", tokenHash).
			Scope(models.PendingInvitations).
			First(ctx)
		if db.IsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}

		return &invitation, nil
	})
}

func AcceptInvitation(ctx context.Context, invitation models.Invitation, user models.User) error {
	return tenancy.Run(ctx, invitation.WorkspaceID, func(ctx context.Context) error {
		seat, err := model.Query[models.Membership]().
			WhereEq("workspace_id", invitation.WorkspaceID).
			WhereEq("user_id", user.ID).
			First(ctx)

		switch {
		case db.IsNotFound(err):
			membership := models.Membership{WorkspaceID: invitation.WorkspaceID, UserID: user.ID, Role: invitation.Role}
			if err := model.Create(ctx, &membership); err != nil {
				return err
			}
		case err != nil:
			return err
		case seat.DeletedAt != nil:
			if err := revive(ctx, &seat, invitation.Role); err != nil {
				return err
			}
		}

		return model.Update(ctx, &invitation, db.Values{"accepted_at": date.Now(ctx)})
	})
}

func RemoveMember(ctx context.Context, workspaceID uuid.UUID, member models.Membership, successorID uuid.UUID) error {
	return tenancy.Run(tenancy.Without(ctx), workspaceID, func(ctx context.Context) error {
		userID := member.UserID
		if err := tenancy.LockMember(ctx, workspaceID, userID); err != nil {
			return err
		}

		if _, err := model.Query[models.Deal]().
			WhereEq("workspace_id", workspaceID).WhereEq("owner_id", userID).
			Update(ctx, db.Values{"owner_id": successorID}); err != nil {
			return err
		}

		if _, err := model.Query[models.Company]().
			WhereEq("workspace_id", workspaceID).WhereEq("owner_id", userID).
			Update(ctx, db.Values{"owner_id": nil}); err != nil {
			return err
		}

		if _, err := model.Query[models.Contact]().
			WhereEq("workspace_id", workspaceID).WhereEq("owner_id", userID).
			Update(ctx, db.Values{"owner_id": nil}); err != nil {
			return err
		}

		if _, err := model.Query[models.Partner]().
			WhereEq("workspace_id", workspaceID).WhereEq("owner_id", userID).
			Update(ctx, db.Values{"owner_id": nil}); err != nil {
			return err
		}

		if _, err := model.Query[models.Activity]().
			WhereEq("workspace_id", workspaceID).WhereEq("assignee_id", userID).
			Update(ctx, db.Values{"assignee_id": nil}); err != nil {
			return err
		}

		if _, err := db.Exec(ctx, "DELETE FROM team_members WHERE workspace_id = ? AND user_id = ?", workspaceID, userID); err != nil {
			return err
		}

		now := date.Now(ctx)
		if _, err := db.Exec(ctx, "UPDATE api_tokens SET revoked_at = ?, updated_at = ? WHERE workspace_id = ? AND user_id = ? AND revoked_at IS NULL",
			now, now, workspaceID, userID); err != nil {
			return err
		}
		if _, err := db.Exec(ctx, "UPDATE oauth_codes SET used_at = ? WHERE workspace_id = ? AND user_id = ? AND used_at IS NULL",
			now, workspaceID, userID); err != nil {
			return err
		}

		if _, err := db.Exec(ctx, `UPDATE mailbox_connections SET deleted_at = ?, access_token = '', refresh_token = NULL, updated_at = ?
            WHERE workspace_id = ? AND user_id = ? AND deleted_at IS NULL`, now, now, workspaceID, userID); err != nil {
			return err
		}

		type running struct {
			WorkflowRunID *uuid.UUID `db:"workflow_run_id"`
		}
		runs, err := db.Select[running](ctx, `SELECT workflow_run_id FROM sequence_enrollments
            WHERE workspace_id = ? AND enroller_id = ? AND status = 'active' AND workflow_run_id IS NOT NULL`, workspaceID, userID)
		if err != nil {
			return err
		}
		if _, err := db.Exec(ctx, `UPDATE sequence_enrollments SET status = 'stopped', next_run_at = NULL, stopped_reason = ?, updated_at = ?
            WHERE workspace_id = ? AND enroller_id = ? AND status = 'active'`, "The person who enrolled them left the workspace.", now, workspaceID, userID); err != nil {
			return err
		}
		for _, run := range runs {
			if run.WorkflowRunID != nil {
				if _, err := workflow.Cancel(ctx, workflow.RunID(run.WorkflowRunID.String()), "The person who enrolled them left the workspace."); err != nil {
					return err
				}
			}
		}

		return model.Update(ctx, &member, db.Values{"deleted_at": now})
	})
}

func insertWithFreeSlug(
	ctx context.Context,
	name, currency string,
	plan models.Plan,
	cycle models.BillingCycle,
	status models.SubscriptionStatus,
	trialEndsAt *time.Time,
) (models.Workspace, error) {
	base := str.Slug(str.ASCII(name))
	if runes := []rune(base); len(runes) > 48 {
		base = string(runes[:48])
	}
	if base == "" {
		base = "workspace"
	}

	slug := base
	for range 5 {
		workspace, err := db.TransactionValue(ctx, func(ctx context.Context) (models.Workspace, error) {
			workspace := models.Workspace{
				Name:               name,
				Slug:               slug,
				Currency:           currency,
				AIBudgetCurrency:   "KES",
				Plan:               plan,
				BillingCycle:       cycle,
				SubscriptionStatus: status,
				TrialEndsAt:        trialEndsAt,
			}

			return workspace, model.Create(ctx, &workspace)
		})
		if db.IsUniqueViolation(err) {
			slug = base + "-" + strings.ToLower(str.Random(5))
			continue
		}

		return workspace, err
	}

	return models.Workspace{}, &web.Error{Status: http.StatusConflict}
}

func JoinWorkspace(ctx context.Context, workspaceID uuid.UUID, user models.User, role models.Role) (models.Membership, error) {
	return tenancy.RunValue(tenancy.Without(ctx), workspaceID, func(ctx context.Context) (models.Membership, error) {
		seat, err := model.Query[models.Membership]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("user_id", user.ID).
			First(ctx)

		switch {
		case db.IsNotFound(err):
			membership := models.Membership{WorkspaceID: workspaceID, UserID: user.ID, Role: role}
			return membership, model.Create(ctx, &membership)
		case err != nil:
			return seat, err
		case seat.DeletedAt != nil:
			return seat, revive(ctx, &seat, role)
		}

		return seat, nil
	})
}

func revive(ctx context.Context, seat *models.Membership, role models.Role) error {
	now := date.Now(ctx)
	if _, err := db.Exec(ctx, "UPDATE api_tokens SET revoked_at = ?, updated_at = ? WHERE workspace_id = ? AND user_id = ? AND revoked_at IS NULL",
		now, now, seat.WorkspaceID, seat.UserID); err != nil {
		return err
	}

	return model.Update(ctx, seat, db.Values{"role": role, "deleted_at": nil})
}

const WorkspaceGraceDays = 30

func PurgeOn(workspace models.Workspace) *time.Time {
	if workspace.DeletionRequestedAt == nil {
		return nil
	}
	on := workspace.DeletionRequestedAt.AddDate(0, 0, WorkspaceGraceDays)

	return &on
}

func ScheduleWorkspaceDeletion(ctx context.Context, workspaceID uuid.UUID) error {
	now := date.Now(ctx)
	_, err := db.Exec(tenancy.Without(ctx), "UPDATE workspaces SET deletion_requested_at = ?, updated_at = ? WHERE id = ? AND deletion_requested_at IS NULL",
		now, now, workspaceID)

	return err
}

func KeepWorkspace(ctx context.Context, workspaceID uuid.UUID) error {
	_, err := db.Exec(tenancy.Without(ctx), "UPDATE workspaces SET deletion_requested_at = NULL, updated_at = ? WHERE id = ?", date.Now(ctx), workspaceID)

	return err
}

func PurgeDueWorkspaces(ctx context.Context) error {
	_, err := PurgeWorkspaces(ctx)

	return err
}

func PurgeWorkspaces(ctx context.Context) (int, error) {
	ctx = tenancy.Without(ctx)
	due, err := db.Select[uuid.UUID](ctx, "SELECT id FROM workspaces WHERE deletion_requested_at <= ? ORDER BY id",
		date.Now(ctx).AddDate(0, 0, -WorkspaceGraceDays))
	if err != nil {
		return 0, err
	}

	for _, workspaceID := range due {
		err := db.Transaction(ctx, func(ctx context.Context) error {
			if _, err := db.Exec(ctx, "SELECT set_config('app.purging_workspace', ?, true)", workspaceID.String()); err != nil {
				return err
			}
			_, err := db.Exec(ctx, "DELETE FROM workspaces WHERE id = ? AND deletion_requested_at IS NOT NULL", workspaceID)

			return err
		})
		if err != nil {
			return 0, fmt.Errorf("purge workspace %s: %w", workspaceID, err)
		}
		if err := storage.DeleteDirectory(ctx, "attachments/"+workspaceID.String()); err != nil {
			return 0, fmt.Errorf("purge workspace %s files: %w", workspaceID, err)
		}
		if err := storage.Use("public").DeleteDirectory(ctx, "crm/brand/"+workspaceID.String()); err != nil {
			return 0, fmt.Errorf("purge workspace %s brand files: %w", workspaceID, err)
		}
		if err := storage.Use("public").DeleteDirectory(ctx, "brand/"+workspaceID.String()); err != nil {
			return 0, fmt.Errorf("purge workspace %s legacy brand files: %w", workspaceID, err)
		}
	}

	return len(due), nil
}

func HandOver(ctx context.Context, workspaceID, ownerID uuid.UUID, successor models.Membership) error {
	return tenancy.Run(tenancy.Without(ctx), workspaceID, func(ctx context.Context) error {
		current, err := model.Query[models.Membership]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("user_id", ownerID).
			Scope(models.LiveMemberships).
			First(ctx)
		if err != nil {
			return err
		}
		if err := model.Update(ctx, &successor, db.Values{"role": models.RoleOwner}); err != nil {
			return err
		}

		return model.Update(ctx, &current, db.Values{"role": models.RoleAdmin})
	})
}

type seatHeld struct {
	membership models.Membership
	others     []uuid.UUID
	closing    bool
	name       string
}

func seatsOf(ctx context.Context, userID uuid.UUID) ([]seatHeld, error) {
	ctx = tenancy.Without(ctx)
	memberships, err := tenancy.AsUser(ctx, userID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().
			With("workspace").
			WhereEq("user_id", userID).
			Scope(models.LiveMemberships).
			OrderBy("created_at").
			Get(ctx)
	})
	if err != nil {
		return nil, err
	}

	seats := make([]seatHeld, 0, len(memberships))
	for _, membership := range memberships {
		others, err := tenancy.RunValue(ctx, membership.WorkspaceID, func(ctx context.Context) ([]uuid.UUID, error) {
			return db.Select[uuid.UUID](ctx, `SELECT user_id FROM memberships WHERE workspace_id = ? AND role = ? AND user_id <> ?
                AND deleted_at IS NULL ORDER BY created_at, id`, membership.WorkspaceID, models.RoleOwner, userID)
		})
		if err != nil {
			return nil, err
		}
		seats = append(seats, seatHeld{
			membership: membership,
			others:     others,
			closing:    membership.Workspace.Closing(),
			name:       membership.Workspace.Name,
		})
	}

	return seats, nil
}

func SoleOwnerOf(ctx context.Context, userID uuid.UUID) ([]string, error) {
	seats, err := seatsOf(ctx, userID)
	if err != nil {
		return nil, err
	}

	names := []string{}
	for _, seat := range seats {
		if seat.membership.Role == models.RoleOwner && len(seat.others) == 0 && !seat.closing {
			names = append(names, seat.name)
		}
	}

	return names, nil
}

func RetireUser(ctx context.Context, user models.User) error {
	return db.Transaction(tenancy.Without(ctx), func(ctx context.Context) error {
		return retire(ctx, user)
	})
}

func retire(ctx context.Context, user models.User) error {
	seats, err := seatsOf(ctx, user.ID)
	if err != nil {
		return err
	}
	now := date.Now(ctx)

	for _, seat := range seats {
		successor := user.ID
		if len(seat.others) > 0 {
			successor = seat.others[0]
		}
		workspaceID := seat.membership.WorkspaceID
		if err := RemoveMember(ctx, workspaceID, seat.membership, successor); err != nil {
			return err
		}
	}

	for _, statement := range []string{
		"DELETE FROM passkeys WHERE user_id = ?",
		"DELETE FROM user_identities WHERE user_id = ?",
		"DELETE FROM sessions WHERE user_id = ?",
		"UPDATE users SET current_workspace_id = NULL WHERE id = ?",
	} {
		if _, err := db.Exec(ctx, statement, user.ID); err != nil {
			return err
		}
	}

	fresh, err := model.Find[models.User](ctx, user.ID)
	if err != nil {
		return err
	}
	if fresh.AvatarPath != nil {
		if err := storage.From(ctx).Delete(ctx, *fresh.AvatarPath); err != nil {
			return err
		}
	}

	return model.Update(ctx, &user, db.Values{
		"name":                      "Deleted user",
		"avatar_path":               nil,
		"email":                     "retired-" + user.ID.String() + "@users.invalid",
		"password":                  nil,
		"remember_token":            nil,
		"two_factor_secret":         nil,
		"two_factor_recovery_codes": nil,
		"two_factor_confirmed_at":   nil,
		"two_factor_last_step":      nil,
		"phone":                     nil,
		"platform_role":             nil,
		"retired_at":                now,
	})
}
