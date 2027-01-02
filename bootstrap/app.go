package bootstrap

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"uuid"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/inertia"
	"go.laravel.com/middleware"
	"go.laravel.com/model"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/agents"
	"app/ai"
	"app/automations"
	"app/calls"
	"app/commands"
	"app/database/migrations"
	"app/database/schema"
	"app/database/seeders"
	"app/handlers/assistant"
	"app/handlers/messages"
	"app/jobs"
	"app/listeners"
	"app/logging"
	"app/models"
	"app/money"
	"app/notifications"
	"app/prospecting"
	"app/resources"
	"app/routes"
	"app/services"
	"app/telegram"
	"app/tenancy"
)

func Options() laravel.Options {
	var proxies []string
	tp := &otlpTracerProvider{}
	automations.Assist = assistant.Assist
	automations.WriteStep = agents.WriteStep
	automations.Consented = outreachAllowed
	tenancy.Unread = notifications.Unread

	return laravel.Options{
		Configure: func(cfg *config.Config, env *config.Env) {
			proxies = env.List("TRUSTED_PROXIES")
			cfg.Cache.RedisConnection = "default"
			cfg.Tracing.IgnoreIncomingTraces = true
			if isExcludedHealthCommand(os.Args) {
				cfg.Tracing.Endpoint = ""
			}
			tp.configure(cfg)
			configureMail(cfg, env)
			configureStorage(cfg, env)
		},
		TracerProvider: tp,
		Routes: laravel.Routes{
			Web:      routes.Web,
			API:      routes.API,
			Channels: routes.Channels,
			Bare:     routes.Bare,
		},
		Middleware: func(m *laravel.Middleware, cfg *config.Config) {
			if len(proxies) > 0 {
				m.TrustedProxies = proxies
			}
			m.Global.Remove(middleware.TrustHosts{})
			m.Global.Prepend(trustHosts{})

			m.Web.Append(auth.Session[models.User]{})

			m.Web.Append(inertia.Middleware{
				Share:          share,
				ErrorPage:      "Error",
				EncryptHistory: true,
			})
		},
		Views:      resources.Views,
		LogHandler: logging.Handler,
		Password:   rule.Password.Min(10),
		Errors:     web.Errors{Report: telegram.ReportFailure, Render: renderReadOnlyError},
		Register:   registerMail,

		Drivers:    []db.Driver{postgres.Driver},
		Migrations: migrations.All,
		Schema:     schema.Dumps,
		Seeders:    seeders.All,

		Commands:  commands.All,
		Schedule:  commands.Schedule,
		Listeners: listeners.All,
		Jobs:      slices.Concat(jobs.All, ai.Jobs, agents.Jobs, []any{calls.FollowUpCall{}, prospecting.DiscoveryJob{}, prospecting.DiscoveryOutreachJob{}}),
		Workflows: slices.Concat(calls.Workflows, ai.Workflows, automations.Workflows, prospecting.Workflows, messages.Workflows),

		Services: laravel.BuildServices(services.New),
	}
}

type trustHosts struct{}

func (trustHosts) Handle(r *web.Request, next web.Next) *web.Response {
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && (r.URL.Path == "/up" || r.URL.Path == "/status") {
		return next(r)
	}

	return (middleware.TrustHosts{}).Handle(r, next)
}

type seat struct {
	ID   uuid.UUID   `json:"id"`
	Slug string      `json:"slug"`
	Name string      `json:"name"`
	Role models.Role `json:"role"`
}

func share(r *web.Request) (inertia.Props, error) {
	user := models.CurrentUser(r)

	return inertia.Props{
		"name":       config.From(r).App.Name,
		"auth.user":  user,
		"tenant":     (*tenancy.Tenant)(nil),
		"currencies": money.Currencies(),
		"seats": inertia.Lazy(func(ctx context.Context) ([]seat, error) {
			if user == nil {
				return []seat{}, nil
			}

			return seats(ctx, *user)
		}),
	}, nil
}

func seats(ctx context.Context, user models.User) ([]seat, error) {
	memberships, err := tenancy.AsUser(ctx, user.ID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().
			With("workspace").
			WhereEq("user_id", user.ID).
			Scope(models.LiveMemberships).
			Get(ctx)
	})
	if err != nil {
		return nil, err
	}

	result := make([]seat, 0, len(memberships))
	for _, membership := range memberships {
		if membership.Workspace.Suspended() {
			continue
		}
		result = append(result, seat{ID: membership.WorkspaceID, Slug: membership.Workspace.Slug, Name: membership.Workspace.Name, Role: membership.Role})
	}

	slices.SortStableFunc(result, func(a, b seat) int {
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})

	return result, nil
}

func renderReadOnlyError(_ *web.Request, err error) *web.Response {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) && pgErr.SQLState() == "25006" {
		return web.JSON(map[string]string{
			"message": "Noria CRM is updating in read-only mode; try again in a moment.",
			"code":    "maintenance_read_only",
		}).WithStatus(http.StatusServiceUnavailable).WithHeader("Retry-After", "5")
	}
	return nil
}

func outreachAllowed(ctx context.Context, workspaceID, contactID uuid.UUID, channel models.Channel) bool {
	allowed, err := tenancy.RunValue(tenancy.Without(ctx), workspaceID, func(ctx context.Context) (bool, error) {
		allowed, _, err := actions.Reachable(ctx, workspaceID, contactID, channel, true)
		return allowed, err
	})

	return err == nil && allowed
}
