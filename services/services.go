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
	Places    Places
}

type Places struct {
	Key string
}

type AI struct {
	APIKey           string
	BaseURL          string
	AnthropicKey     string
	AnthropicBaseURL string
	OpenAIKey        string
	OpenAIBaseURL    string
}

type Mailboxes struct {
	GoogleClientID     string
	GoogleClientSecret string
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
	AlertTemplate  string
	AlertLanguage  string
	SigninFallback string
	HookSecret     string
	TelegramBot    string
	WhatsAppNumber string
}

type Telegram struct {
	BotToken string
	OpsChat  string
	OpsTopic int64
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
			AlertTemplate:  env.String("REACH_WHATSAPP_ALERT_TEMPLATE", ""),
			AlertLanguage:  env.String("REACH_WHATSAPP_ALERT_LANGUAGE", "en"),
			SigninFallback: env.String("MAIL_SIGNIN_FALLBACK", ""),
			HookSecret:     env.String("REACH_ASSISTANT_SECRET", ""),
			TelegramBot:    env.String("REACH_TELEGRAM_BOT", ""),
			WhatsAppNumber: env.String("REACH_WHATSAPP_NUMBER", ""),
		},
		Mailboxes: Mailboxes{
			GoogleClientID:     env.String("GOOGLE_CLIENT_ID", ""),
			GoogleClientSecret: env.String("GOOGLE_CLIENT_SECRET", ""),
		},
		Places: Places{Key: env.String("GOOGLE_MAPS_API_KEY", "")},
		AI: AI{
			APIKey:           env.String("OPENROUTER_API_KEY", ""),
			BaseURL:          env.String("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1"),
			AnthropicKey:     env.String("ANTHROPIC_API_KEY", ""),
			AnthropicBaseURL: env.String("ANTHROPIC_BASE_URL", "https://api.anthropic.com"),
			OpenAIKey:        env.String("OPENAI_API_KEY", ""),
			OpenAIBaseURL:    env.String("OPENAI_BASE_URL", "https://api.openai.com/v1"),
		},
		Telegram: Telegram{
			BotToken: env.String("TELEGRAM_BOT_TOKEN", ""),
			OpsChat:  env.String("TELEGRAM_OPS_CHAT", ""),
			OpsTopic: int64(env.Int("TELEGRAM_OPS_TOPIC", 0)),
			APIURL:   env.String("TELEGRAM_API_URL", "https://api.telegram.org"),
		},
	}
}

func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}
