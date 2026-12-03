package services

import (
	"context"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
)

type Services struct {
	Reach     Reach
	Telegram  Telegram
	Mailboxes Mailboxes
	AI        AI
}

type AI struct {
	APIKey  string
	BaseURL string
	Model   string
}

type Mailboxes struct {
	GoogleClientID        string
	GoogleClientSecret    string
	MicrosoftClientID     string
	MicrosoftClientSecret string
	MicrosoftTenant       string
}

type Reach struct {
	URL            string
	Key            string
	KeyPrefix      string
	Timeout        time.Duration
	Attempts       int
	RetryWindow    time.Duration
	EmailSender    string
	SMSSender      string
	TelegramSender string
	WhatsAppSender string
	SigninFallback string
}

type Telegram struct {
	BotToken string
	OpsChat  string
	APIURL   string
}

func New(env *config.Env, app *laravel.App) Services {
	return Services{
		Reach: Reach{
			URL:            env.String("REACH_URL", "https://reach.noria.co.ke"),
			Key:            env.String("REACH_KEY", ""),
			KeyPrefix:      env.String("REACH_KEY_PREFIX", "crm"),
			Timeout:        time.Duration(env.Int("REACH_TIMEOUT", 10)) * time.Second,
			Attempts:       env.Int("REACH_ATTEMPTS", 3),
			RetryWindow:    time.Duration(env.Int("REACH_RETRY_WINDOW", 20)) * time.Second,
			EmailSender:    env.String("REACH_EMAIL_SENDER", ""),
			SMSSender:      env.String("REACH_SMS_SENDER", ""),
			TelegramSender: env.String("REACH_TELEGRAM_SENDER", ""),
			WhatsAppSender: env.String("REACH_WHATSAPP_SENDER", ""),
			SigninFallback: env.String("MAIL_SIGNIN_FALLBACK", ""),
		},
		Mailboxes: Mailboxes{
			GoogleClientID:        env.String("GOOGLE_CLIENT_ID", ""),
			GoogleClientSecret:    env.String("GOOGLE_CLIENT_SECRET", ""),
			MicrosoftClientID:     env.String("MICROSOFT_CLIENT_ID", ""),
			MicrosoftClientSecret: env.String("MICROSOFT_CLIENT_SECRET", ""),
			MicrosoftTenant:       env.String("MICROSOFT_TENANT", "common"),
		},
		AI: AI{
			APIKey:  env.String("ANTHROPIC_API_KEY", ""),
			BaseURL: env.String("ANTHROPIC_BASE_URL", ""),
			Model:   env.String("AI_MODEL", "claude-opus-5-5"),
		},
		Telegram: Telegram{
			BotToken: env.String("TELEGRAM_BOT_TOKEN", ""),
			OpsChat:  env.String("TELEGRAM_OPS_CHAT", ""),
			APIURL:   env.String("TELEGRAM_API_URL", "https://api.telegram.org"),
		},
	}
}

func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}
