package services

import (
	"cmp"
	"context"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
)

type Services struct {
	Reach     Reach
	Telegram  Telegram
	Messaging Messaging
	Mailboxes Mailboxes
	AI        AI
	Places    Places
}

type Messaging struct {
	Primary       string
	ReachFallback bool
	WorkspaceID   string
	Onfon         Onfon
	WhatsApp      WhatsApp
}

type Onfon struct {
	BaseURL, AllowedHosts, SenderID, APIKey, ClientID, AccessKey, WebhookSecret string
}

type WhatsApp struct {
	Version, PhoneNumberID, BusinessAccountID, Token, AppSecret, VerifyToken string
	Number, AlertTemplate, AlertLanguage                                     string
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
	BotToken       string
	OpsChat        string
	OpsTopic       int64
	APIURL         string
	Provider       string
	AssistantToken string
	AssistantBot   string
	WebhookSecret  string
	WorkspaceToken string
}

func (s Services) AssistantTelegramBot() string {
	if s.DirectTelegramAssistant() {
		return s.Telegram.AssistantBot
	}
	if s.Telegram.Provider == "reach" || s.Messaging.ReachFallback {
		return s.Reach.TelegramBot
	}
	return ""
}

func (s Services) DirectTelegramAssistant() bool {
	return s.Telegram.Provider == "direct" && s.Telegram.AssistantToken != "" && s.Telegram.WebhookSecret != "" && s.Telegram.AssistantBot != ""
}

func New(env *config.Env, app *laravel.App) Services {
	primary := cmp.Or(env.String("MESSAGING_PRIMARY", ""), "direct")
	return Services{
		Messaging: Messaging{
			Primary:       primary,
			ReachFallback: env.Bool("MESSAGING_REACH_FALLBACK", true),
			WorkspaceID:   env.String("NATIVE_MESSAGING_WORKSPACE_ID", ""),
			Onfon: Onfon{
				BaseURL:      env.String("ONFON_BASE_URL", "https://api.onfonmedia.co.ke/v1/sms"),
				AllowedHosts: env.String("ONFON_ALLOWED_HOSTS", "api.onfonmedia.co.ke"),
				SenderID:     env.String("ONFON_SENDER_ID", ""), APIKey: env.String("ONFON_API_KEY", ""),
				ClientID: env.String("ONFON_CLIENT_ID", ""), AccessKey: env.String("ONFON_ACCESS_KEY", ""),
				WebhookSecret: env.String("ONFON_WEBHOOK_SECRET", ""),
			},
			WhatsApp: WhatsApp{
				Version:           env.String("WHATSAPP_GRAPH_VERSION", "v25.0"),
				PhoneNumberID:     env.String("WHATSAPP_PHONE_NUMBER_ID", ""),
				BusinessAccountID: env.String("WHATSAPP_BUSINESS_ACCOUNT_ID", ""),
				Token:             env.String("WHATSAPP_TOKEN", ""), AppSecret: env.String("WHATSAPP_APP_SECRET", ""),
				VerifyToken: env.String("WHATSAPP_VERIFY_TOKEN", ""), Number: env.String("WHATSAPP_NUMBER", ""),
				AlertTemplate: env.String("WHATSAPP_ALERT_TEMPLATE", ""), AlertLanguage: env.String("WHATSAPP_ALERT_LANGUAGE", "en"),
			},
		},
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
			BotToken:       env.String("TELEGRAM_BOT_TOKEN", ""),
			OpsChat:        env.String("TELEGRAM_OPS_CHAT", ""),
			OpsTopic:       int64(env.Int("TELEGRAM_OPS_TOPIC", 0)),
			APIURL:         env.String("TELEGRAM_API_URL", "https://api.telegram.org"),
			Provider:       cmp.Or(env.String("TELEGRAM_PROVIDER", ""), primary),
			AssistantToken: env.String("TELEGRAM_ASSISTANT_BOT_TOKEN", ""),
			AssistantBot:   env.String("TELEGRAM_ASSISTANT_BOT", ""),
			WebhookSecret:  env.String("TELEGRAM_WEBHOOK_SECRET", ""),
			WorkspaceToken: env.String("TELEGRAM_WORKSPACE_BOT_TOKEN", ""),
		},
	}
}

func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}
