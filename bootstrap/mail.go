package bootstrap

import (
	laravel "go.laravel.com"
	"go.laravel.com/config"

	"app/mails"
	"app/reach"
	"app/telegram"
)

func configureMail(cfg *config.Config, env *config.Env) {}

func registerMail(app *laravel.Registrar) error {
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
	if mailer != "reach" {
		return []string{mailer}, []string{mailer}
	}

	signin = []string{"reach_signin"}
	if signinFallback != "" {
		signin = append(signin, signinFallback)
	}

	return []string{"reach_secure"}, signin
}
