package actions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/str"
	"go.laravel.com/web"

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
	return db.TransactionValue(ctx, func(ctx context.Context) (models.Workspace, error) {
		workspace, err := insertWithFreeSlug(ctx, name, currency)
		if err != nil {
			return workspace, err
		}

		err = tenancy.Run(ctx, workspace.ID, func(ctx context.Context) error {
			membership := models.Membership{WorkspaceID: workspace.ID, UserID: owner.ID, Role: models.RoleOwner}
			if err := model.Create(ctx, &membership); err != nil {
				return err
			}

			_, err := SeedDefaultPipeline(ctx, workspace.ID)

			return err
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
			if err := model.Update(ctx, &seat, db.Values{"role": invitation.Role, "deleted_at": nil}); err != nil {
				return err
			}
		}

		return model.Update(ctx, &invitation, db.Values{"accepted_at": date.Now(ctx)})
	})
}

func RemoveMember(ctx context.Context, workspaceID uuid.UUID, member models.Membership, successorID uuid.UUID) error {
	return tenancy.Run(tenancy.Without(ctx), workspaceID, func(ctx context.Context) error {
		userID := member.UserID

		if _, err := model.Query[models.Deal]().
			WhereEq("workspace_id", workspaceID).WhereEq("owner_id", userID).
			Update(ctx, db.Values{"owner_id": successorID}); err != nil {
			return err
		}

		if _, err := model.Query[models.Organization]().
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

		return model.Update(ctx, &member, db.Values{"deleted_at": date.Now(ctx)})
	})
}

func insertWithFreeSlug(ctx context.Context, name, currency string) (models.Workspace, error) {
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
			workspace := models.Workspace{Name: name, Slug: slug, Currency: currency}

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
			return seat, model.Update(ctx, &seat, db.Values{"role": role, "deleted_at": nil})
		}

		return seat, nil
	})
}
