package models

import (
	"fmt"
	"path"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/model"
)

type Workspace struct {
	model.Model

	ID                   uuid.UUID                `json:"id"`
	Name                 string                   `json:"name"`
	Slug                 string                   `json:"slug"`
	Currency             string                   `json:"currency"`
	Timezone             string                   `json:"timezone" db:",default"`
	TelegramChat         *string                  `json:"telegram_chat"`
	TelegramDeals        *int32                   `json:"telegram_deals_topic" db:"telegram_deals_topic"`
	TelegramPartners     *int32                   `json:"telegram_partners_topic" db:"telegram_partners_topic"`
	TelegramCommissions  *int32                   `json:"telegram_commissions_topic" db:"telegram_commissions_topic"`
	TelegramTeam         *int32                   `json:"telegram_team_topic" db:"telegram_team_topic"`
	TelegramAutomations  *int32                   `json:"telegram_automations_topic" db:"telegram_automations_topic"`
	Visibility           Visibility               `json:"member_visibility" db:"member_visibility,default"`
	QuoteTerms           *string                  `json:"quote_terms"`
	TaxBps               int32                    `json:"tax_bps" db:",default"`
	ReachSigningSecret   *crypt.Encrypted[string] `json:"-"`
	AIEnabled            bool                     `json:"ai_enabled" db:"ai_enabled,default"`
	AIProvider           AIProvider               `json:"ai_provider" db:"ai_provider,default"`
	AIOpenRouterKey      *crypt.Encrypted[string] `json:"-" db:"ai_openrouter_key"`
	AIAnthropicKey       *crypt.Encrypted[string] `json:"-" db:"ai_anthropic_key"`
	AIOpenAIKey          *crypt.Encrypted[string] `json:"-" db:"ai_openai_key"`
	AIModel              *string                  `json:"ai_model" db:"ai_model"`
	AIQuickModel         *string                  `json:"ai_quick_model" db:"ai_quick_model"`
	AIAppliesChanges     bool                     `json:"ai_applies_changes" db:"ai_applies_changes,default"`
	AISendsMessages      bool                     `json:"ai_sends_messages" db:"ai_sends_messages,default"`
	AIBudgetMinor        *int64                   `json:"ai_budget_minor" db:"ai_budget_minor"`
	AIBudgetCurrency     string                   `json:"ai_budget_currency" db:"ai_budget_currency,default"`
	PlacesMonthlyLimit   *int32                   `json:"places_monthly_limit"`
	PlacesUsed           int32                    `json:"places_used" db:",default"`
	PlacesMonth          *string                  `json:"places_month"`
	IdealCustomer        *string                  `json:"ideal_customer"`
	QuoteApprovalBps     *int32                   `json:"quote_approval_bps"`
	BrandColor           *string                  `json:"brand_color"`
	LogoPath             *string                  `json:"-"`
	MessageRetentionDays *int32                   `json:"message_retention_days"`
	OutreachNeedsConsent bool                     `json:"outreach_needs_consent" db:",default"`
	OutreachFollowUpDays int32                    `json:"outreach_follow_up_days" db:",default"`
	OutreachCloseDays    int32                    `json:"outreach_close_days" db:",default"`
	OutreachLoseDeals    bool                     `json:"outreach_lose_deals" db:",default"`
	OutreachOptOutWords  *string                  `json:"outreach_opt_out_words"`
	PartnersEnabled      bool                     `json:"partners_enabled" db:"partners_enabled,default"`
	SMSAlerts            bool                     `json:"sms_alerts" db:"sms_alerts,default"`
	WhatsAppAlerts       bool                     `json:"whatsapp_alerts" db:"whatsapp_alerts,default"`
	Settings             db.JSON[JSONObject]      `json:"settings,omitzero" db:",default"`
	DeletionRequestedAt  *time.Time               `json:"deletion_requested_at"`
	SuspendedAt          *time.Time               `json:"suspended_at"`
	CreatedAt            time.Time                `json:"created_at"`
	UpdatedAt            time.Time                `json:"updated_at"`
}

type AIProvider string

const (
	ProviderOpenRouter AIProvider = "openrouter"
	ProviderAnthropic  AIProvider = "anthropic"
	ProviderOpenAI     AIProvider = "openai"
)

var AIProviders = []AIProvider{ProviderOpenRouter, ProviderAnthropic, ProviderOpenAI}

const (
	ModuleWhatsApp    = "whatsapp"
	ModuleEmail       = "email"
	ModuleSMS         = "sms"
	ModuleDeals       = "deals"
	ModuleCompanies   = "companies"
	ModuleProducts    = "products"
	ModuleQuotes      = "quotes"
	ModuleForecast    = "forecast"
	ModuleReports     = "reports"
	ModuleTasks       = "tasks"
	ModuleForms       = "forms"
	ModuleRecords     = "records"
	ModuleKnowledge   = "knowledge"
	ModuleAgents      = "agents"
	ModuleOutreach    = "outreach"
	ModuleAutomations = "automations"
	ModulePartners    = "partners"
)

type Module struct {
	Key         string   `json:"key"`
	Group       string   `json:"group"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Default     bool     `json:"default"`
	Requires    []string `json:"requires,omitempty"`
}

var Modules = []Module{
	{Key: ModuleWhatsApp, Group: "Channels", Label: "WhatsApp", Description: "Two-way WhatsApp Cloud API conversations, templates and AI responder.", Default: true},
	{Key: ModuleEmail, Group: "Channels", Label: "Email", Description: "Mailbox sync, email composer, sequences and email tracking.", Default: true},
	{Key: ModuleSMS, Group: "Channels", Label: "SMS", Description: "Direct SMS sending and delivery receipts.", Default: true},
	{Key: ModuleDeals, Group: "Sales and CRM", Label: "Deals and pipelines", Description: "Pipelines, stages and lead qualification boards.", Default: true},
	{Key: ModuleCompanies, Group: "Sales and CRM", Label: "Companies", Description: "Company records, websites and enrichment.", Default: true},
	{Key: ModuleProducts, Group: "Sales and CRM", Label: "Products and catalog", Description: "Items, pricing and billing periods the AI can quote.", Default: true},
	{Key: ModuleQuotes, Group: "Sales and CRM", Label: "Quotes", Description: "Quotes, approvals and downloadable PDFs.", Default: true, Requires: []string{ModuleDeals}},
	{Key: ModuleForecast, Group: "Sales and CRM", Label: "Forecast", Description: "Forecast categories, quotas and monthly targets.", Default: true, Requires: []string{ModuleDeals}},
	{Key: ModuleReports, Group: "Sales and CRM", Label: "Reports", Description: "Custom reports and saved charts.", Default: true},
	{Key: ModuleTasks, Group: "Sales and CRM", Label: "Tasks", Description: "Follow-up tasks and due-date lists.", Default: true},
	{Key: ModuleForms, Group: "Growth and tools", Label: "Lead forms", Description: "Hosted web forms, embeds and lead routing.", Default: true},
	{Key: ModuleRecords, Group: "Growth and tools", Label: "Custom records", Description: "Workspace-defined record types and linked objects.", Default: true},
	{Key: ModuleKnowledge, Group: "Growth and tools", Label: "Knowledge base", Description: "Documents and web pages searched by the assistant and responders.", Default: true},
	{Key: ModuleAgents, Group: "Growth and tools", Label: "AI agents", Description: "Scheduled, event-driven and WhatsApp AI responders plus Suggestions.", Default: true},
	{Key: ModuleOutreach, Group: "Growth and tools", Label: "Outreach and discovery", Description: "Prospect discovery, website checks and outbound openers.", Default: true},
	{Key: ModuleAutomations, Group: "Growth and tools", Label: "Automations and sequences", Description: "Rule-based workflows and multi-step follow-up sequences.", Default: true},
	{Key: ModulePartners, Group: "Growth and tools", Label: "Partners and commission", Description: "For businesses that sell through agents, resellers or referrers: partners on deals, commission on wins, and a partner portal.", Default: false},
}

type WorkspaceFeatures map[string]bool

func ModuleByKey(key string) (Module, bool) {
	for _, mod := range Modules {
		if mod.Key == key {
			return mod, true
		}
	}
	return Module{}, false
}

func DefaultFeatures(partners bool) WorkspaceFeatures {
	features := make(WorkspaceFeatures, len(Modules))
	for _, mod := range Modules {
		features[mod.Key] = mod.Default
	}
	features[ModulePartners] = partners
	return features
}

func FeaturesFromSelection(selected []string) (WorkspaceFeatures, error) {
	features := make(WorkspaceFeatures, len(Modules))
	for _, mod := range Modules {
		features[mod.Key] = false
	}
	var enable func(key string) error
	enable = func(key string) error {
		mod, ok := ModuleByKey(key)
		if !ok {
			return fmt.Errorf("unknown module %q", key)
		}
		if features[key] {
			return nil
		}
		features[key] = true
		for _, req := range mod.Requires {
			if err := enable(req); err != nil {
				return err
			}
		}
		return nil
	}
	for _, key := range selected {
		if err := enable(key); err != nil {
			return nil, err
		}
	}
	return features, nil
}

func ApplyFeatureChanges(current WorkspaceFeatures, changes map[string]bool) (WorkspaceFeatures, error) {
	features := make(WorkspaceFeatures, len(Modules))
	for _, mod := range Modules {
		features[mod.Key] = current.Has(mod.Key)
	}
	var enable func(key string)
	enable = func(key string) {
		mod, ok := ModuleByKey(key)
		if !ok {
			return
		}
		features[key] = true
		for _, req := range mod.Requires {
			enable(req)
		}
	}
	var disable func(key string)
	disable = func(key string) {
		features[key] = false
		for _, mod := range Modules {
			for _, req := range mod.Requires {
				if req == key && features[mod.Key] {
					disable(mod.Key)
				}
			}
		}
	}
	for key := range changes {
		if _, ok := ModuleByKey(key); !ok {
			return nil, fmt.Errorf("unknown module %q", key)
		}
	}
	for key, enabled := range changes {
		if enabled {
			enable(key)
		}
	}
	for key, enabled := range changes {
		if !enabled {
			disable(key)
		}
	}
	return features, nil
}

func (f WorkspaceFeatures) Has(key string) bool {
	if f != nil {
		if val, ok := f[key]; ok {
			return val
		}
	}
	if mod, ok := ModuleByKey(key); ok {
		return mod.Default
	}
	return true
}

func (f WorkspaceFeatures) ChannelEnabled(ch Channel) bool {
	switch ch {
	case ChannelWhatsApp:
		return f.Has(ModuleWhatsApp)
	case ChannelEmail:
		return f.Has(ModuleEmail)
	case ChannelSMS:
		return f.Has(ModuleSMS)
	default:
		return true
	}
}

func (f WorkspaceFeatures) Map() map[string]any {
	out := make(map[string]any, len(Modules))
	for _, mod := range Modules {
		out[mod.Key] = f.Has(mod.Key)
	}
	return out
}

func (w Workspace) Features() WorkspaceFeatures {
	features := DefaultFeatures(w.PartnersEnabled)
	if raw, ok := w.Settings.V["features"].(map[string]any); ok {
		for _, mod := range Modules {
			if value, exists := raw[mod.Key].(bool); exists {
				features[mod.Key] = value
			}
		}
	}
	features[ModulePartners] = w.PartnersEnabled
	changed := true
	for changed {
		changed = false
		for _, mod := range Modules {
			if !features[mod.Key] {
				continue
			}
			for _, req := range mod.Requires {
				if !features[req] {
					features[mod.Key] = false
					changed = true
					break
				}
			}
		}
	}
	return features
}

func (w Workspace) Closing() bool {
	return w.DeletionRequestedAt != nil
}

func (w Workspace) Suspended() bool {
	return w.SuspendedAt != nil
}

func (w Workspace) Available() bool {
	return !w.Closing() && !w.Suspended()
}

func (w Workspace) TelegramRoute() string {
	if w.TelegramChat == nil || strings.TrimSpace(*w.TelegramChat) == "" {
		return ""
	}

	return *w.TelegramChat
}

type AlertTopic string

const (
	AlertDeals       AlertTopic = "deals"
	AlertPartners    AlertTopic = "partners"
	AlertCommissions AlertTopic = "commissions"
	AlertTeam        AlertTopic = "team"
	AlertAutomations AlertTopic = "automations"
)

func AlertTopics() []AlertTopic {
	return []AlertTopic{AlertDeals, AlertPartners, AlertCommissions, AlertTeam, AlertAutomations}
}

func (t AlertTopic) Column() string { return "telegram_" + string(t) + "_topic" }

func (t AlertTopic) ForPartners() bool { return t == AlertPartners || t == AlertCommissions }

func (t AlertTopic) Describe() string {
	return map[AlertTopic]string{
		AlertDeals:       "New deals, deals won and lost, and accepted quotes",
		AlertPartners:    "Deal registrations from partners",
		AlertCommissions: "Commission accrued and paid",
		AlertTeam:        "New team members",
		AlertAutomations: "Automation alerts",
	}[t]
}

func (w Workspace) TelegramThread(topic AlertTopic) int64 {
	thread := map[AlertTopic]*int32{
		AlertDeals:       w.TelegramDeals,
		AlertPartners:    w.TelegramPartners,
		AlertCommissions: w.TelegramCommissions,
		AlertTeam:        w.TelegramTeam,
		AlertAutomations: w.TelegramAutomations,
	}[topic]
	if thread == nil {
		return 0
	}

	return int64(*thread)
}

type Visibility string

const (
	VisibleToEveryone Visibility = "everyone"
	VisibleToTeam     Visibility = "team"
	VisibleToOwner    Visibility = "own"
)

var Visibilities = []Visibility{VisibleToEveryone, VisibleToTeam, VisibleToOwner}

type Team struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Name        string     `json:"name"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Members []TeamMember `json:"members,omitzero" model:"has_many"`
}

func LiveTeams(q *model.Builder[Team]) *model.Builder[Team] {
	return q.WhereNull("deleted_at")
}

type TeamMember struct {
	model.Model

	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	TeamID      uuid.UUID `json:"team_id"`
	UserID      uuid.UUID `json:"user_id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`

	User *User `json:"user,omitzero" model:"belongs_to"`
}

type TokenAbility string

const (
	AbilityRead  TokenAbility = "read"
	AbilityWrite TokenAbility = "write"
)

type APIToken struct {
	model.Model

	ID               uuid.UUID    `json:"id"`
	WorkspaceID      uuid.UUID    `json:"workspace_id"`
	UserID           uuid.UUID    `json:"user_id"`
	Name             string       `json:"name"`
	Prefix           string       `json:"prefix"`
	TokenHash        string       `json:"-"`
	Ability          TokenAbility `json:"ability"`
	LastUsedAt       *time.Time   `json:"last_used_at"`
	ExpiresAt        *time.Time   `json:"expires_at"`
	RevokedAt        *time.Time   `json:"revoked_at"`
	OAuthClientID    *uuid.UUID   `json:"oauth_client_id" db:"oauth_client_id"`
	OAuthResource    *string      `json:"-" db:"oauth_resource"`
	RefreshHash      *string      `json:"-"`
	RefreshExpiresAt *time.Time   `json:"-"`
	CreatedAt        time.Time    `json:"created_at"`
	UpdatedAt        time.Time    `json:"updated_at"`

	User *User `json:"user,omitzero" model:"belongs_to"`
}

type OAuthClient struct {
	model.Model

	ID           uuid.UUID `json:"id"`
	ClientID     string    `json:"client_id"`
	Name         string    `json:"name"`
	RedirectURIs string    `json:"-" db:"redirect_uris"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (OAuthClient) TableName() string {
	return "oauth_clients"
}

type OAuthCode struct {
	model.Model

	ID            uuid.UUID    `json:"id"`
	WorkspaceID   uuid.UUID    `json:"workspace_id"`
	UserID        uuid.UUID    `json:"user_id"`
	OAuthClientID uuid.UUID    `json:"oauth_client_id" db:"oauth_client_id"`
	CodeHash      string       `json:"-"`
	RedirectURI   string       `json:"redirect_uri" db:"redirect_uri"`
	CodeChallenge string       `json:"-"`
	Ability       TokenAbility `json:"ability"`
	Resource      *string      `json:"resource"`
	ExpiresAt     time.Time    `json:"expires_at"`
	UsedAt        *time.Time   `json:"used_at"`
	CreatedAt     time.Time    `json:"created_at"`
}

func (OAuthCode) TableName() string {
	return "oauth_codes"
}

func (APIToken) TableName() string {
	return "api_tokens"
}

func LiveTokens(q *model.Builder[APIToken]) *model.Builder[APIToken] {
	return q.WhereNull("revoked_at")
}

type WebhookEndpoint struct {
	model.Model

	ID          uuid.UUID               `json:"id"`
	WorkspaceID uuid.UUID               `json:"workspace_id"`
	URL         string                  `json:"url"`
	Description *string                 `json:"description"`
	Events      string                  `json:"events"`
	Secret      crypt.Encrypted[string] `json:"-"`
	CreatorID   uuid.UUID               `json:"creator_id"`
	DisabledAt  *time.Time              `json:"disabled_at"`
	DeletedAt   *time.Time              `json:"deleted_at"`
	CreatedAt   time.Time               `json:"created_at"`
	UpdatedAt   time.Time               `json:"updated_at"`
}

func LiveWebhooks(q *model.Builder[WebhookEndpoint]) *model.Builder[WebhookEndpoint] {
	return q.WhereNull("deleted_at")
}

func (w WebhookEndpoint) Wants(eventType string) bool {
	for _, wanted := range strings.Split(w.Events, ",") {
		wanted = strings.TrimSpace(wanted)
		if wanted == "*" || wanted == eventType {
			return true
		}
		if prefix, ok := strings.CutSuffix(wanted, ".*"); ok && strings.HasPrefix(eventType, prefix+".") {
			return true
		}
	}

	return false
}

type DeliveryStatus string

const (
	DeliveryPending   DeliveryStatus = "pending"
	DeliveryDelivered DeliveryStatus = "delivered"
	DeliveryFailed    DeliveryStatus = "failed"
)

type WebhookDelivery struct {
	model.Model

	ID                uuid.UUID      `json:"id"`
	WorkspaceID       uuid.UUID      `json:"workspace_id"`
	WebhookEndpointID uuid.UUID      `json:"webhook_endpoint_id"`
	RecordEventID     uuid.UUID      `json:"record_event_id"`
	EventType         string         `json:"event_type"`
	Payload           string         `json:"payload"`
	Status            DeliveryStatus `json:"status" db:",default"`
	Attempts          int32          `json:"attempts" db:",default"`
	ResponseStatus    *int32         `json:"response_status"`
	LastError         *string        `json:"last_error"`
	DeliveredAt       *time.Time     `json:"delivered_at"`
	FailedAt          *time.Time     `json:"failed_at"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

func (WebhookDelivery) TableName() string {
	return "webhook_deliveries"
}

type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

var Roles = []Role{RoleOwner, RoleAdmin, RoleMember}

func (role Role) CanManageWorkspace() bool {
	return role == RoleOwner || role == RoleAdmin
}

func (role Role) CanGrant(granted Role) bool {
	switch role {
	case RoleOwner:
		return true
	case RoleAdmin:
		return granted != RoleOwner
	}

	return false
}

type Membership struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	UserID      uuid.UUID  `json:"user_id"`
	Role        Role       `json:"role"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	User      *User      `json:"user,omitzero" model:"belongs_to"`
	Workspace *Workspace `json:"workspace,omitzero" model:"belongs_to"`
}

func LiveMemberships(q *model.Builder[Membership]) *model.Builder[Membership] {
	return q.WhereNull("deleted_at")
}

type Invitation struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Email       string     `json:"email"`
	Role        Role       `json:"role"`
	TokenHash   string     `json:"-"`
	InviterID   uuid.UUID  `json:"inviter_id"`
	ExpiresAt   time.Time  `json:"expires_at"`
	AcceptedAt  *time.Time `json:"accepted_at"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Inviter   *User      `json:"inviter,omitzero" model:"belongs_to,foreign_key=inviter_id"`
	Workspace *Workspace `json:"workspace,omitzero" model:"belongs_to"`
}

func PendingInvitations(q *model.Builder[Invitation]) *model.Builder[Invitation] {
	return q.WhereNull("deleted_at").WhereNull("accepted_at").WhereFuture("expires_at")
}

type Brand struct {
	Name  string  `json:"name"`
	Color *string `json:"color"`
	Logo  *string `json:"logo"`
}

func (w Workspace) Brand() Brand {
	brand := Brand{Name: w.Name, Color: w.BrandColor}
	if w.LogoPath != nil {
		logo := "/logos/" + w.ID.String() + "?v=" + strings.TrimSuffix(path.Base(*w.LogoPath), path.Ext(*w.LogoPath))
		brand.Logo = &logo
	}

	return brand
}
