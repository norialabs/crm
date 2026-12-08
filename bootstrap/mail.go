package bootstrap

import (
	"cmp"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"app/mails"
	"app/reach"
	"app/telegram"
)

func configureMail(cfg *config.Config, env *config.Env) {
	if _, explicit := env.Lookup("MAIL_MAILER"); !explicit {
		cfg.Mail.Mailer = "ses"
	}
	if strings.TrimSpace(cfg.Mail.FromName) == "" {
		cfg.Mail.FromName = cmp.Or(strings.TrimSpace(cfg.App.Name), "Noria CRM")
	}
}

func registerMail(app *laravel.Registrar) error {
	app.Mailer("ses", mails.NewSES(app.Config().Mail.SES))
	app.Mailer("reach", reach.Mail{})
	app.Mailer("reach_delivery", reach.Mail{Immediate: true})
	app.Mailer("reach_secure", reach.Mail{Sensitive: true})
	app.Mailer("reach_signin", reach.Mail{Sensitive: true, Immediate: true})

	secure, signin := mailersFor(app.Config().Mail.Mailer, app.Env().String("MAIL_SIGNIN_FALLBACK", ""))
	app.Mailer("secure", mails.Failover{Mailers: secure})
	app.Mailer("signin", mails.Failover{Mailers: signin})

	app.NotificationChannels(telegram.Channel)

	return nil
}

func mailersFor(mailer, signinFallback string) (secure, signin []string) {
	secure, signin = []string{mailer}, []string{mailer}
	if mailer == "reach" {
		secure, signin = []string{"reach_secure"}, []string{"reach_signin"}
	}

	switch signinFallback {
	case "reach", "reach_delivery", "reach_secure":
		signinFallback = "reach_signin"
	}
	if signinFallback != "" && signinFallback != signin[0] && signinFallback != "signin" && signinFallback != "secure" {
		signin = append(signin, signinFallback)
	}

	return secure, signin
}
