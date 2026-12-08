package commands

import (
	"cmp"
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
	"uuid"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/httpclient"
	"go.laravel.com/mail"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/actions"
	"app/channels"
	"app/mails"
	"app/models"
	"app/notifications"
	"app/reach"
	"app/services"
	"app/telegram"
	"app/tenancy"
)

var All = []laravel.Command{
	&PruneInvitations{},
	&Digest{},
	&TelegramTest{},
	&TelegramWebhook{},
	&Health{},
	&ScheduleLoop{},
	&DemoSeed{},
	&PlatformOwner{},
	&ReachSend{},
	&ChannelTest{},
}

type ChannelTest struct {
	workspace, channel, to, body, template, language string
	balance                                          bool
}

func (*ChannelTest) Name() string { return "channels:test" }

func (*ChannelTest) Description() string { return "Test the configured SMS or WhatsApp sender" }

func (c *ChannelTest) Flags(flags *flag.FlagSet) {
	flags.StringVar(&c.workspace, "workspace", "", "Use the workspace connection for this UUID")
	flags.StringVar(&c.channel, "channel", "sms", "Use sms or whatsapp")
	flags.StringVar(&c.to, "to", "", "The recipient's phone number")
	flags.StringVar(&c.body, "text", "", "Text to send")
	flags.StringVar(&c.template, "template", "", "Approved WhatsApp template without parameters")
	flags.StringVar(&c.language, "language", "en", "WhatsApp template language")
	flags.BoolVar(&c.balance, "balance", false, "Read the Noria SMS balance without sending")
}

func (c *ChannelTest) Run(ctx context.Context, out *console.Console) error {
	channel := models.Channel(c.channel)
	if channel != models.ChannelSMS && channel != models.ChannelWhatsApp {
		return errors.New("use --channel sms or --channel whatsapp")
	}
	route := channels.Platform(ctx, channel)
	if c.workspace != "" {
		workspaceID, err := uuid.Parse(c.workspace)
		if err != nil {
			return errors.New("--workspace must be a workspace UUID")
		}
		route, err = channels.Workspace(ctx, workspaceID, channel)
		if err != nil {
			return err
		}
	}
	if c.balance {
		credits, err := route.SMSBalance(ctx)
		if err != nil {
			return err
		}
		out.Linef("Noria SMS credits: %d", credits)
		return nil
	}
	phone, ok := models.NormalizePhone(c.to)
	if !ok || (strings.TrimSpace(c.body) == "" && c.template == "") || (c.template != "" && channel != models.ChannelWhatsApp) {
		return errors.New("provide --to and --text, or provide --to and an approved --template for WhatsApp")
	}
	message := channels.Message{Channel: c.channel, To: phone, Text: c.body, Key: "test:" + uuid.NewV7().String()}
	if c.template != "" {
		message.Template = &channels.Template{Name: c.template, Language: c.language}
	}
	id, err := route.Send(ctx, message)
	if err != nil {
		return err
	}
	out.Linef("%s accepted %s", route.Provider, id)
	return nil
}

type TelegramWebhook struct{ set bool }

func (*TelegramWebhook) Name() string { return "telegram:webhook" }

func (*TelegramWebhook) Description() string {
	return "Inspect or register the direct Telegram assistant webhook"
}

func (c *TelegramWebhook) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&c.set, "set", false, "Register the webhook at APP_URL")
}

func (c *TelegramWebhook) Run(ctx context.Context, out *console.Console) error {
	address, err := telegram.ConfigureWebhook(ctx, c.set)
	if err != nil {
		return err
	}
	out.Line(cmp.Or(address, "Telegram has no webhook registered for this bot."))
	return nil
}

type ReachSend struct {
	user, email, phone, template, sms string
}

func (*ReachSend) Name() string { return "reach:send" }

func (*ReachSend) Description() string {
	return "Send an email template or an SMS through Reach now, to an account or to the address and phone given"
}

func (s *ReachSend) Flags(flags *flag.FlagSet) {
	flags.StringVar(&s.user, "user", "", "The `email` of the account whose address and phone receive it")
	flags.StringVar(&s.email, "email", "", "The `address` that receives the email, in place of the account's")
	flags.StringVar(&s.phone, "phone", "", "The `phone`, in international format, that receives the SMS, in place of the account's")
	flags.StringVar(&s.template, "template", "", "The email `template` to send: "+strings.Join(mails.Samples, ", "))
	flags.StringVar(&s.sms, "sms", "", "The `text` of the SMS to send")
}

func (s *ReachSend) Run(ctx context.Context, c *console.Console) error {
	if !reach.Configured(ctx) {
		return web.Errorf(http.StatusServiceUnavailable, "REACH_KEY is not set")
	}
	if s.template == "" && s.sms == "" {
		return web.Errorf(http.StatusUnprocessableEntity, "Pass --template, --sms or both")
	}

	email, phone := s.email, s.phone
	if s.user != "" {
		user, err := model.Query[models.User]().WhereEq("email", strings.ToLower(s.user)).WhereNull("retired_at").First(ctx)
		if db.IsNotFound(err) {
			return web.Errorf(http.StatusNotFound, "No account uses %s", s.user)
		}
		if err != nil {
			return err
		}
		email = cmp.Or(email, user.Email)
		if phone == "" && user.Phone != nil {
			phone = *user.Phone
		}
	}

	if s.template != "" {
		mailable := mails.Sample(ctx, s.template)
		if mailable == nil {
			return web.Errorf(http.StatusUnprocessableEntity, "There is no %s template. Pick one of %s", s.template, strings.Join(mails.Samples, ", "))
		}
		if email == "" {
			return web.Errorf(http.StatusUnprocessableEntity, "Pass --user or --email for the email")
		}
		if err := mail.To(mail.Addr(email, "")).Send(ctx, mailable); err != nil {
			return err
		}
		c.Successf("The %s email went to %s.", s.template, email)
	}

	if s.sms != "" {
		normalized, ok := models.NormalizePhone(phone)
		if !ok {
			return web.Errorf(http.StatusUnprocessableEntity, "Pass --user with a phone on the account, or --phone in international format")
		}
		accepted, err := reach.Send(ctx, reach.SMS(ctx, normalized, s.sms, "send:"+date.Now(ctx).Format(time.RFC3339Nano)))
		if err != nil {
			return err
		}
		c.Successf("The SMS to %s was accepted by Reach as %s (%s).", normalized, accepted.ID, accepted.Status)
	}

	return nil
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
		open := telegram.Button{Label: "Open Noria CRM", URL: config.From(ctx).App.URL}
		if field, err := notifications.TelegramCheck(ctx, workspace, open); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
	} else {
		settings := services.From(ctx).Telegram
		chat = settings.OpsChat
		if chat == "" {
			return web.Errorf(http.StatusNotFound, "TELEGRAM_OPS_CHAT is not set")
		}

		if err := telegram.DeliverDirect(ctx, chat, message.InTopic(settings.OpsTopic)); err != nil {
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
