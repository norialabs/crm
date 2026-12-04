package actions

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/models"
	"app/money"
	"app/tenancy"
)

type PlatformOwnerSetup struct {
	Name      string `json:"name"`
	Email     string `json:"email"`
	Phone     string `json:"phone"`
	Workspace string `json:"workspace"`
	Currency  string `json:"currency"`
}

func (s *PlatformOwnerSetup) Rules() validation.Rules {
	return validation.For(s,
		rule.Field(&s.Name, rule.Required, rule.Max(128)),
		rule.Field(&s.Email, rule.Required, rule.Email, rule.Max(256)),
		rule.Field(&s.Phone, rule.Func(func(ctx context.Context, field validation.Field) error {
			if _, ok := models.NormalizePhone(field.String()); field.String() != "" && !ok {
				return field.Fail("The :attribute must be in international format, such as +254 712 345 678.")
			}

			return nil
		})),
		rule.Field(&s.Workspace, rule.Required, rule.Max(128)),
		rule.Field(&s.Currency, rule.Required, rule.In(money.Codes()...)),
	)
}

func SetUpPlatformOwner(ctx context.Context, setup PlatformOwnerSetup) (models.User, models.Workspace, error) {
	setup.Currency = strings.ToUpper(setup.Currency)
	failed, err := validation.Validate(ctx, &setup)
	if err != nil {
		return models.User{}, models.Workspace{}, err
	}
	if len(failed) > 0 {
		var problems []string
		for _, messages := range failed.All() {
			problems = append(problems, messages...)
		}

		return models.User{}, models.Workspace{}, web.Errorf(http.StatusUnprocessableEntity, "%s", strings.Join(problems, " "))
	}
	phone, _ := models.NormalizePhone(setup.Phone)
	email := strings.ToLower(strings.TrimSpace(setup.Email))
	ctx = tenancy.Without(ctx)

	user, err := db.TransactionValue(ctx, func(ctx context.Context) (models.User, error) {
		user, err := model.Query[models.User]().WhereEq("email", email).First(ctx)
		if err != nil && !db.IsNotFound(err) {
			return user, err
		}
		if db.IsNotFound(err) {
			user = models.User{Name: setup.Name, Email: email}
			if err := model.Create(ctx, &user); err != nil {
				return user, err
			}
		}

		values := db.Values{"name": setup.Name, "platform_role": models.PlatformOwner}
		if user.EmailVerifiedAt == nil {
			values["email_verified_at"] = date.Now(ctx)
		}
		if phone != "" {
			values["phone"] = phone
		}

		return user, model.Update(ctx, &user, values)
	})
	if err != nil {
		return user, models.Workspace{}, err
	}

	workspace, err := ownedWorkspaceNamed(ctx, user, setup.Workspace)
	if db.IsNotFound(err) {
		workspace, err = CreateWorkspace(ctx, user, setup.Workspace, setup.Currency)
	}
	if err != nil {
		return user, workspace, err
	}

	return user, workspace, tenancy.SwitchTo(ctx, user.ID, workspace.ID)
}

func ownedWorkspaceNamed(ctx context.Context, user models.User, name string) (models.Workspace, error) {
	memberships, err := tenancy.AsUser(ctx, user.ID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().
			With("workspace").
			WhereEq("user_id", user.ID).
			WhereEq("role", models.RoleOwner).
			Scope(models.LiveMemberships).
			Get(ctx)
	})
	if err != nil {
		return models.Workspace{}, err
	}

	for _, membership := range memberships {
		if strings.EqualFold(membership.Workspace.Name, name) {
			return *membership.Workspace, nil
		}
	}

	return models.Workspace{}, sql.ErrNoRows
}

func LastPlatformOwner(ctx context.Context, user models.User) (bool, error) {
	if !user.IsPlatformOwner() {
		return false, nil
	}

	others, err := model.Query[models.User]().
		WhereEq("platform_role", models.PlatformOwner).
		WhereNull("retired_at").
		WhereNe("id", user.ID).
		Exists(tenancy.Without(ctx))

	return !others, err
}

var (
	ErrLastPlatformOwner = errors.New("the platform needs at least one owner")
	ErrUnverifiedOwner   = errors.New("only a verified account can own the platform")
)

func SetPlatformRole(ctx context.Context, actor, user models.User, role *models.PlatformRole) error {
	if role != nil && user.EmailVerifiedAt == nil {
		return ErrUnverifiedOwner
	}
	if role == nil {
		last, err := LastPlatformOwner(ctx, user)
		if err != nil {
			return err
		}
		if last {
			return ErrLastPlatformOwner
		}
	}

	if err := model.Update(tenancy.Without(ctx), &user, db.Values{"platform_role": role}); err != nil {
		return err
	}
	granted := "none"
	if role != nil {
		granted = string(*role)
	}
	logPlatform(ctx, actor, "platform_role", "user", user.ID, "role", granted)

	return nil
}

func SuspendWorkspace(ctx context.Context, actor models.User, workspaceID uuid.UUID) error {
	now := date.Now(ctx)
	if _, err := db.Exec(tenancy.Without(ctx), "UPDATE workspaces SET suspended_at = ?, updated_at = ? WHERE id = ? AND suspended_at IS NULL",
		now, now, workspaceID); err != nil {
		return err
	}
	logPlatform(ctx, actor, "suspend", "workspace", workspaceID)

	return nil
}

func RestoreWorkspace(ctx context.Context, actor models.User, workspaceID uuid.UUID) error {
	if _, err := db.Exec(tenancy.Without(ctx), "UPDATE workspaces SET suspended_at = NULL, updated_at = ? WHERE id = ?",
		date.Now(ctx), workspaceID); err != nil {
		return err
	}
	logPlatform(ctx, actor, "restore", "workspace", workspaceID)

	return nil
}

func MakeOwner(ctx context.Context, actor models.User, workspaceID, membershipID uuid.UUID) (models.Membership, error) {
	membership, err := tenancy.RunValue(tenancy.Without(ctx), workspaceID, func(ctx context.Context) (models.Membership, error) {
		membership, err := model.Query[models.Membership]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("id", membershipID).
			Scope(models.LiveMemberships).
			First(ctx)
		if err != nil {
			return membership, err
		}

		return membership, model.Update(ctx, &membership, db.Values{"role": models.RoleOwner})
	})
	if err != nil {
		return membership, err
	}
	logPlatform(ctx, actor, "make_owner", "workspace", workspaceID, "member", membership.UserID)

	return membership, nil
}

func logPlatform(ctx context.Context, actor models.User, action, kind string, target uuid.UUID, extra ...any) {
	attributes := append([]any{"action", action, "actor", actor.ID, "actor_email", actor.Email, kind, target}, extra...)
	slog.InfoContext(ctx, "platform action", attributes...)
}
