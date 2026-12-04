package commands

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/httpclient"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/notifications"
	"app/services"
	"app/telegram"
	"app/tenancy"
)

var All = []laravel.Command{
	&PruneInvitations{},
	&Digest{},
	&TelegramTest{},
	&Health{},
	&ScheduleLoop{},
	&DemoSeed{},
	&PlatformOwner{},
}

type PlatformOwner struct {
	setup actions.PlatformOwnerSetup
}

func (*PlatformOwner) Name() string { return "platform:owner" }

func (*PlatformOwner) Description() string {
	return "Make someone a platform owner with a verified account, owning the named workspace, creating either as needed"
}

func (p *PlatformOwner) Flags(flags *flag.FlagSet) {
	flags.StringVar(&p.setup.Name, "name", "", "Their full `name`")
	flags.StringVar(&p.setup.Email, "email", "", "Their sign-in `email`")
	flags.StringVar(&p.setup.Phone, "phone", "", "Their `phone` in international format")
	flags.StringVar(&p.setup.Workspace, "workspace", "", "The `name` of the workspace they own")
	flags.StringVar(&p.setup.Currency, "currency", "KES", "The workspace's `currency` when it is created")
}

func (p *PlatformOwner) Run(ctx context.Context, c *console.Console) error {
	if p.setup.Name == "" || p.setup.Email == "" || p.setup.Workspace == "" {
		return web.Errorf(http.StatusUnprocessableEntity, "--name, --email and --workspace are required")
	}

	user, workspace, err := actions.SetUpPlatformOwner(ctx, p.setup)
	if err != nil {
		return err
	}

	c.Successf("%s <%s> is a platform owner and owns %s (%s).", user.Name, user.Email, workspace.Name, workspace.Currency)

	return nil
}

type PruneInvitations struct{}

func (*PruneInvitations) Name() string { return "invitations:prune" }

func (*PruneInvitations) Description() string {
	return "Delete invitations that expired, or were accepted or revoked more than a week ago"
}

func (*PruneInvitations) Run(ctx context.Context, c *console.Console) error {
	pruned, err := PruneStaleInvitations(ctx)
	if err != nil {
		return err
	}

	c.Infof("Pruned %d invitations.", pruned)

	return nil
}

func PruneStaleInvitations(ctx context.Context) (int64, error) {
	now := date.Now(ctx)
	cutoff := now.AddDate(0, 0, -7)

	workspaces, err := model.Query[models.Workspace]().WhereNull("deletion_requested_at").Get(ctx)
	if err != nil {
		return 0, err
	}

	var pruned int64
	for _, workspace := range workspaces {
		deleted, err := tenancy.RunValue(ctx, workspace.ID, func(ctx context.Context) (int64, error) {
			return model.Query[models.Invitation]().
				WhereEq("workspace_id", workspace.ID).
				WhereGroup(func(q *model.Builder[models.Invitation]) *model.Builder[models.Invitation] {
					return q.WhereLt("expires_at", now).OrWhereLt("accepted_at", cutoff).OrWhereLt("deleted_at", cutoff)
				}).
				Delete(ctx)
		})
		if err != nil {
			return pruned, err
		}

		pruned += deleted
	}

	return pruned, nil
}

type Digest struct {
	force bool
}

func (*Digest) Name() string { return "tasks:digest" }

func (*Digest) Description() string {
	return "Email each person their tasks due today, at 07:00 in their workspace's timezone"
}

func (d *Digest) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&d.force, "force", false, "Send every workspace's digest now, whatever the hour")
}

func (d *Digest) Run(ctx context.Context, c *console.Console) error {
	workspaces, err := model.Query[models.Workspace]().WhereNull("deletion_requested_at").WhereNull("suspended_at").Get(ctx)
	if err != nil {
		return err
	}

	sent := 0
	for _, workspace := range workspaces {
		location, err := time.LoadLocation(workspace.Timezone)
		if err != nil {
			return err
		}

		if !d.force && date.Now(ctx).In(location).Hour() != 7 {
			continue
		}

		queued, err := notifications.TaskDigests(ctx, workspace)
		if err != nil {
			return err
		}

		sent += queued
	}

	c.Infof("Queued %d task digests.", sent)

	return nil
}

type TelegramTest struct {
	workspace string
}

func (*TelegramTest) Name() string { return "telegram:test" }

func (*TelegramTest) Description() string {
	return "Send a test message to the ops chat, or to a workspace's Telegram group"
}

func (t *TelegramTest) Flags(flags *flag.FlagSet) {
	flags.StringVar(&t.workspace, "workspace", "", "The `slug` of the workspace whose group gets the message")
}

func (t *TelegramTest) Run(ctx context.Context, c *console.Console) error {
	message := telegram.Titled("🔔", "Noria CRM is connected").
		Line("Messages from this app will arrive here.").
		Button("Open Noria CRM", config.From(ctx).App.URL)

	var chat string
	if t.workspace != "" {
		workspace, err := model.Query[models.Workspace]().WhereEq("slug", t.workspace).First(ctx)
		if err != nil && !db.IsNotFound(err) {
			return err
		}
		if err != nil || workspace.TelegramChat == nil {
			return web.Errorf(http.StatusNotFound, "No Telegram group is set for %s", t.workspace)
		}

		chat = *workspace.TelegramChat
		if err := telegram.SendNow(ctx, chat, message); err != nil {
			return err
		}
	} else {
		chat = services.From(ctx).Telegram.OpsChat
		if chat == "" {
			return web.Errorf(http.StatusNotFound, "TELEGRAM_OPS_CHAT is not set")
		}

		if err := telegram.DeliverDirect(ctx, chat, message); err != nil {
			return err
		}
	}

	c.Successf("Sent to %s.", chat)

	return nil
}

type Health struct{}

func (*Health) Name() string { return "health" }

func (*Health) Description() string {
	return "Exit non-zero unless this container's server answers its health check"
}

func (*Health) Run(ctx context.Context, c *console.Console) error {
	settings := config.From(ctx)
	host := settings.App.URL
	if _, rest, ok := strings.Cut(host, "://"); ok {
		host = rest
	}
	host, _, _ = strings.Cut(host, "/")

	response, err := httpclient.
		BeforeSending(func(req *http.Request) error {
			req.Host = host

			return nil
		}).
		Timeout(3*time.Second).
		Get(ctx, fmt.Sprintf("http://127.0.0.1:%d/up", settings.Server.Port))
	if err != nil {
		return unavailable("the server is not answering")
	}

	if !response.Successful() {
		return unavailable(fmt.Sprintf("the health check answered %d %s", response.Status, http.StatusText(response.Status)))
	}

	c.Line("ok")

	return nil
}

type ScheduleLoop struct{}

func (*ScheduleLoop) Name() string { return "schedule:loop" }

func (*ScheduleLoop) Description() string {
	return "Run the scheduler at the start of every minute, for containers without cron"
}

func (*ScheduleLoop) LongRunning() bool { return true }

func (*ScheduleLoop) Run(ctx context.Context, c *console.Console) error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}

	c.Info("Running the schedule every minute.")

	for {
		run := exec.Command(binary, "schedule:run")
		run.Stdout, run.Stderr = os.Stdout, os.Stderr
		if err := run.Run(); err != nil {
			if _, failed := errors.AsType[*exec.ExitError](err); !failed {
				return err
			}

			slog.WarnContext(ctx, "schedule:run did not finish cleanly", "status", err)
		}

		second := date.Now(ctx).Second()
		select {
		case <-time.After(time.Duration(60-min(second, 59)) * time.Second):
		case <-ctx.Done():
			return nil
		}
	}
}

func unavailable(message string) error {
	return &web.Error{Status: http.StatusServiceUnavailable, Message: message, Err: errors.New(message)}
}
