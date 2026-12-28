package models

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
)

type Entity string

const (
	EntityDeal       Entity = "deal"
	EntityCompany    Entity = "company"
	EntityContact    Entity = "contact"
	EntityPartner    Entity = "partner"
	EntityProduct    Entity = "product"
	EntityActivity   Entity = "activity"
	EntityCommission Entity = "commission"
	EntityPipeline   Entity = "pipeline"
	EntityMember     Entity = "member"
	EntityWorkspace  Entity = "workspace"
	EntityQuote      Entity = "quote"
	EntityMessage    Entity = "message"
	EntityTeam       Entity = "team"
	EntityAutomation Entity = "automation"
	EntitySequence   Entity = "sequence"
	EntityObject     Entity = "object"
)

var LinkableEntities = []Entity{EntityDeal, EntityCompany, EntityContact, EntityPartner}

func (e Entity) Linkable() bool {
	for _, linkable := range LinkableEntities {
		if e == linkable {
			return true
		}
	}

	return false
}

func (e Entity) Attachable() bool {
	return e.Linkable() || e == EntityObject
}

func (e Entity) Column() string {
	return string(e) + "_id"
}

func (e Entity) Table() string {
	switch e {
	case EntityActivity:
		return "activities"
	case EntityMember:
		return "memberships"
	case EntityCompany:
		return "companies"
	}

	return string(e) + "s"
}

func (e Entity) Path() string {
	switch e {
	case EntityObject:
		return "records"
	case EntityActivity:
		return "tasks"
	}
	return e.Table()
}

type RecordLink struct {
	DealID    *uuid.UUID `json:"deal_id"`
	CompanyID *uuid.UUID `json:"company_id"`
	ContactID *uuid.UUID `json:"contact_id"`
	PartnerID *uuid.UUID `json:"partner_id"`
	ObjectID  *uuid.UUID `json:"object_id"`
}

func LinkTo(entity Entity, id uuid.UUID) RecordLink {
	var link RecordLink
	switch entity {
	case EntityDeal:
		link.DealID = &id
	case EntityCompany:
		link.CompanyID = &id
	case EntityContact:
		link.ContactID = &id
	case EntityPartner:
		link.PartnerID = &id
	case EntityObject:
		link.ObjectID = &id
	}

	return link
}

func (l RecordLink) Parent() (Entity, uuid.UUID) {
	switch {
	case l.DealID != nil:
		return EntityDeal, *l.DealID
	case l.CompanyID != nil:
		return EntityCompany, *l.CompanyID
	case l.ContactID != nil:
		return EntityContact, *l.ContactID
	case l.PartnerID != nil:
		return EntityPartner, *l.PartnerID
	case l.ObjectID != nil:
		return EntityObject, *l.ObjectID
	}

	return "", uuid.UUID{}
}

type JSONObject = map[string]any

type RecordEvent struct {
	model.Model

	ID          uuid.UUID           `json:"id"`
	WorkspaceID uuid.UUID           `json:"workspace_id"`
	Entity      Entity              `json:"entity"`
	RecordID    uuid.UUID           `json:"record_id"`
	Type        string              `json:"type"`
	ActorID     *uuid.UUID          `json:"actor_id"`
	Source      string              `json:"source"`
	Metadata    db.JSON[JSONObject] `json:"metadata,omitzero" db:",default"`
	OccurredAt  time.Time           `json:"occurred_at"`

	Actor   *User               `json:"actor,omitzero" model:"belongs_to,foreign_key=actor_id"`
	Changes []RecordEventChange `json:"changes,omitzero" model:"has_many"`
}

type RecordEventChange struct {
	model.Model

	ID            uuid.UUID `json:"id"`
	WorkspaceID   uuid.UUID `json:"workspace_id"`
	RecordEventID uuid.UUID `json:"record_event_id"`
	Field         string    `json:"field"`
	BeforeValue   *string   `json:"before_value"`
	AfterValue    *string   `json:"after_value"`
}

func WithoutPartnerChanges(history []RecordEvent) []RecordEvent {
	kept := make([]RecordEvent, 0, len(history))
	for _, event := range history {
		changed := len(event.Changes) > 0
		event.Changes = slices.DeleteFunc(event.Changes, func(change RecordEventChange) bool { return change.Field == "partner_id" })
		if changed && len(event.Changes) == 0 {
			continue
		}
		kept = append(kept, event)
	}
	return kept
}

type FieldKind string

const (
	FieldText        FieldKind = "text"
	FieldLongText    FieldKind = "long_text"
	FieldNumber      FieldKind = "number"
	FieldMoney       FieldKind = "money"
	FieldDate        FieldKind = "date"
	FieldBoolean     FieldKind = "boolean"
	FieldChoice      FieldKind = "choice"
	FieldMultiChoice FieldKind = "multi_choice"
	FieldURL         FieldKind = "url"
	FieldEmail       FieldKind = "email"
	FieldPhone       FieldKind = "phone"
)

var FieldKinds = []FieldKind{
	FieldText, FieldLongText, FieldNumber, FieldMoney, FieldDate, FieldBoolean,
	FieldChoice, FieldMultiChoice, FieldURL, FieldEmail, FieldPhone,
}

func (k FieldKind) HasOptions() bool {
	return k == FieldChoice || k == FieldMultiChoice
}

type CustomField struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Entity      Entity     `json:"entity"`
	ObjectType  *uuid.UUID `json:"object_type_id" db:"object_type_id"`
	Key         string     `json:"key"`
	Label       string     `json:"label"`
	Kind        FieldKind  `json:"kind"`
	Position    int32      `json:"position" db:",default"`
	ArchivedAt  *time.Time `json:"archived_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Options []CustomFieldOption `json:"options,omitzero" model:"has_many"`
}

func ActiveFields(q *model.Builder[CustomField]) *model.Builder[CustomField] {
	return q.WhereNull("archived_at")
}

type CustomFieldOption struct {
	model.Model

	ID            uuid.UUID  `json:"id"`
	WorkspaceID   uuid.UUID  `json:"workspace_id"`
	CustomFieldID uuid.UUID  `json:"custom_field_id"`
	Label         string     `json:"label"`
	Position      int32      `json:"position" db:",default"`
	ArchivedAt    *time.Time `json:"archived_at"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func ActiveOptions(q *model.Builder[CustomFieldOption]) *model.Builder[CustomFieldOption] {
	return q.WhereNull("archived_at")
}

type CustomFieldValue struct {
	model.Model

	ID            uuid.UUID        `json:"id"`
	WorkspaceID   uuid.UUID        `json:"workspace_id"`
	CustomFieldID uuid.UUID        `json:"custom_field_id"`
	DealID        *uuid.UUID       `json:"deal_id"`
	CompanyID     *uuid.UUID       `json:"company_id"`
	ContactID     *uuid.UUID       `json:"contact_id"`
	PartnerID     *uuid.UUID       `json:"partner_id"`
	ObjectID      *uuid.UUID       `json:"object_id"`
	TextValue     *string          `json:"text_value"`
	NumberValue   *numeric.Decimal `json:"number_value"`
	MinorValue    *int64           `json:"minor_value"`
	DateValue     *date.Date       `json:"date_value"`
	BooleanValue  *bool            `json:"boolean_value"`
	OptionID      *uuid.UUID       `json:"option_id"`
	CreatedAt     time.Time        `json:"created_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
}

type Tag struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Name        string     `json:"name"`
	Color       string     `json:"color" db:",default"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

var TagColors = []string{"slate", "blue", "cyan", "green", "amber", "orange", "red", "violet"}

func LiveTags(q *model.Builder[Tag]) *model.Builder[Tag] {
	return q.WhereNull("deleted_at")
}

type Tagging struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	TagID       uuid.UUID  `json:"tag_id"`
	DealID      *uuid.UUID `json:"deal_id"`
	CompanyID   *uuid.UUID `json:"company_id"`
	ContactID   *uuid.UUID `json:"contact_id"`
	PartnerID   *uuid.UUID `json:"partner_id"`
	ObjectID    *uuid.UUID `json:"object_id"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Tag *Tag `json:"tag,omitzero" model:"belongs_to"`
}

type SavedView struct {
	model.Model

	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	OwnerID     uuid.UUID `json:"owner_id"`
	Entity      Entity    `json:"entity"`
	Name        string    `json:"name"`
	Query       string    `json:"query"`
	Shared      bool      `json:"shared" db:",default"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Attachment struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	DealID      *uuid.UUID `json:"deal_id"`
	CompanyID   *uuid.UUID `json:"company_id"`
	ContactID   *uuid.UUID `json:"contact_id"`
	PartnerID   *uuid.UUID `json:"partner_id"`
	ObjectID    *uuid.UUID `json:"object_id"`
	FileName    string     `json:"file_name"`
	Label       *string    `json:"label"`
	ContentType string     `json:"content_type"`
	SizeBytes   int64      `json:"size_bytes"`
	Path        string     `json:"-"`
	UploaderID  uuid.UUID  `json:"uploader_id"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Uploader *User `json:"uploader,omitzero" model:"belongs_to,foreign_key=uploader_id"`
}

func (a Attachment) Parent() (Entity, uuid.UUID) {
	return RecordLink{DealID: a.DealID, CompanyID: a.CompanyID, ContactID: a.ContactID, PartnerID: a.PartnerID, ObjectID: a.ObjectID}.Parent()
}

func LiveAttachments(q *model.Builder[Attachment]) *model.Builder[Attachment] {
	return q.WhereNull("deleted_at")
}

type Insight struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	DealID      *uuid.UUID `json:"deal_id"`
	CompanyID   *uuid.UUID `json:"company_id"`
	ContactID   *uuid.UUID `json:"contact_id"`
	PartnerID   *uuid.UUID `json:"partner_id"`
	ObjectID    *uuid.UUID `json:"object_id"`
	Kind        string     `json:"kind"`
	Content     string     `json:"content"`
	Model       string     `json:"model"`
	RequesterID *uuid.UUID `json:"requester_id"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func (Insight) TableName() string {
	return "ai_insights"
}

type AIUsage struct {
	ID           uuid.UUID  `json:"id"`
	WorkspaceID  uuid.UUID  `json:"workspace_id"`
	UserID       *uuid.UUID `json:"user_id"`
	AgentID      *uuid.UUID `json:"agent_id"`
	Feature      string     `json:"feature"`
	Model        string     `json:"model"`
	InputTokens  int32      `json:"input_tokens"`
	OutputTokens int32      `json:"output_tokens"`
	CostUSD      *float64   `json:"cost_usd"`
	CreatedAt    time.Time  `json:"created_at"`
}

func (AIUsage) TableName() string {
	return "ai_usage"
}

type ActionStatus string

const (
	ActionProposed  ActionStatus = "proposed"
	ActionApplying  ActionStatus = "applying"
	ActionApplied   ActionStatus = "applied"
	ActionDismissed ActionStatus = "dismissed"
	ActionFailed    ActionStatus = "failed"
	ActionUndoing   ActionStatus = "undoing"
	ActionUndone    ActionStatus = "undone"
)

type AgentAction struct {
	ID           uuid.UUID                `json:"id"`
	WorkspaceID  uuid.UUID                `json:"workspace_id"`
	RequesterID  uuid.UUID                `json:"requester_id"`
	AgentID      *uuid.UUID               `json:"agent_id"`
	Tool         string                   `json:"tool"`
	Arguments    db.JSON[json.RawMessage] `json:"-"`
	Summary      string                   `json:"summary"`
	Status       ActionStatus             `json:"status"`
	Model        *string                  `json:"model"`
	Entity       *Entity                  `json:"entity"`
	RecordID     *uuid.UUID               `json:"record_id"`
	Previous     *string                  `json:"-" db:"previous_value"`
	Applied      *string                  `json:"-" db:"applied_value"`
	EnrollmentID *uuid.UUID               `json:"enrollment_id"`
	StepPosition *int32                   `json:"step_position"`
	StepID       *uuid.UUID               `json:"-"`
	Error        *string                  `json:"error"`
	DeciderID    *uuid.UUID               `json:"decider_id"`
	DecidedAt    *time.Time               `json:"decided_at"`
	CreatedAt    time.Time                `json:"created_at"`
	UpdatedAt    time.Time                `json:"updated_at"`
}

type AgentKind string

const (
	AgentCustom   AgentKind = "custom"
	AgentBrief    AgentKind = "brief"
	AgentHygiene  AgentKind = "hygiene"
	AgentFollowUp AgentKind = "followup"
	AgentCapture  AgentKind = "capture"
	AgentWhatsApp AgentKind = "whatsapp"
)

var BuiltInAgents = []AgentKind{AgentCapture, AgentBrief, AgentHygiene, AgentFollowUp}

func (k AgentKind) Scheduled() bool {
	return k != AgentFollowUp && k != AgentCapture && k != AgentWhatsApp
}

type WhatsAppConfig struct {
	ChannelConnectionID  string                 `json:"channel_connection_id,omitempty"`
	BusinessName         string                 `json:"business_name,omitempty"`
	Tone                 string                 `json:"tone,omitempty"`
	Languages            string                 `json:"languages,omitempty"`
	Guardrails           string                 `json:"guardrails,omitempty"`
	PipelineID           string                 `json:"pipeline_id,omitempty"`
	EntryStageID         string                 `json:"entry_stage_id,omitempty"`
	QualifiedStageID     string                 `json:"qualified_stage_id,omitempty"`
	DisqualifiedStageID  string                 `json:"disqualified_stage_id,omitempty"`
	AutoCreateDeal       bool                   `json:"auto_create_deal,omitempty"`
	QualificationFields  []string               `json:"qualification_fields,omitempty"`
	QualificationRules   string                 `json:"qualification_rules,omitempty"`
	HandoffRules         string                 `json:"handoff_rules,omitempty"`
	HandoffKeywords      []string               `json:"handoff_keywords,omitempty"`
	HandoffOnQualified   bool                   `json:"handoff_on_qualified,omitempty"`
	HandoffPauseAI       *bool                  `json:"handoff_pause_ai,omitempty"`
	AlertOwnerID         string                 `json:"alert_owner_id,omitempty"`
	DebounceSeconds      int                    `json:"debounce_seconds,omitempty"`
	HumanTakeoverMinutes int                    `json:"human_takeover_minutes,omitempty"`
	HistoryMessages      int                    `json:"history_messages,omitempty"`
	MaxReplyCharacters   int                    `json:"max_reply_characters,omitempty"`
	UseKnowledge         *bool                  `json:"use_knowledge,omitempty"`
	UseProducts          *bool                  `json:"use_products,omitempty"`
	UseBookingLinks      *bool                  `json:"use_booking_links,omitempty"`
	BookingKeyword       string                 `json:"booking_keyword,omitempty"`
	IntakeKeyword        string                 `json:"intake_keyword,omitempty"`
	IntakeQuestion       string                 `json:"intake_question,omitempty"`
	IntakeAccept         string                 `json:"intake_accept,omitempty"`
	IntakeDecline        string                 `json:"intake_decline,omitempty"`
	IntakeSteps          []WhatsAppPlaybookStep `json:"intake_steps,omitempty"`
}

type WhatsAppPlaybookStep struct {
	Kind     string                   `json:"kind"`
	Question string                   `json:"question"`
	Validate string                   `json:"validate,omitempty"`
	FieldID  *uuid.UUID               `json:"field_id,omitempty"`
	Next     string                   `json:"next,omitempty"`
	Choices  []WhatsAppPlaybookChoice `json:"choices,omitempty"`
}

type WhatsAppPlaybookChoice struct {
	Label string `json:"label"`
	Next  string `json:"next"`
}

func WhatsAppPlaybookTarget(steps []WhatsAppPlaybookStep, current int, target string) (int, string, bool) {
	switch target {
	case "", "next":
		if current+1 == len(steps) {
			return 0, "book", true
		}
		return current + 1, "", true
	case "book", "human", "end":
		return 0, target, true
	default:
		raw, ok := strings.CutPrefix(target, "step:")
		step, err := strconv.Atoi(raw)
		return step, "", ok && err == nil && step > current && step < len(steps)
	}
}

func (f CustomField) AcceptsWhatsAppText(validation string) bool {
	switch validation {
	case "email":
		return f.Kind == FieldEmail
	case "phone":
		return f.Kind == FieldPhone
	default:
		return f.Kind == FieldText || f.Kind == FieldLongText
	}
}

func (c WhatsAppConfig) KnowledgeEnabled() bool {
	return c.UseKnowledge == nil || *c.UseKnowledge
}

func (c WhatsAppConfig) ProductsEnabled() bool {
	return c.UseProducts == nil || *c.UseProducts
}

func (c WhatsAppConfig) BookingLinksEnabled() bool {
	return c.UseBookingLinks != nil && *c.UseBookingLinks
}

func (c WhatsAppConfig) PauseOnHandoff() bool {
	return c.HandoffPauseAI == nil || *c.HandoffPauseAI
}

func (c WhatsAppConfig) Debounce() int {
	if c.DebounceSeconds < 0 {
		return 0
	}
	if c.DebounceSeconds > 60 {
		return 60
	}
	return c.DebounceSeconds
}

func (c WhatsAppConfig) TakeoverMinutes() int {
	if c.HumanTakeoverMinutes <= 0 {
		return 30
	}
	if c.HumanTakeoverMinutes > 10080 {
		return 10080
	}
	return c.HumanTakeoverMinutes
}

func (c WhatsAppConfig) History() int {
	if c.HistoryMessages <= 0 {
		return 24
	}
	if c.HistoryMessages > 80 {
		return 80
	}
	return c.HistoryMessages
}

func (c WhatsAppConfig) MaxReply() int {
	if c.MaxReplyCharacters <= 0 {
		return 900
	}
	if c.MaxReplyCharacters < 100 {
		return 100
	}
	if c.MaxReplyCharacters > 4096 {
		return 4096
	}
	return c.MaxReplyCharacters
}

func (a Agent) WhatsApp() WhatsAppConfig {
	var cfg WhatsAppConfig
	if len(a.Config.V) == 0 {
		return cfg
	}
	raw, err := json.Marshal(a.Config.V)
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(raw, &cfg)
	return cfg
}

type Cadence string

const (
	CadenceHourly   Cadence = "hourly"
	CadenceDaily    Cadence = "daily"
	CadenceWeekdays Cadence = "weekdays"
	CadenceWeekly   Cadence = "weekly"
)

var Cadences = []Cadence{CadenceHourly, CadenceDaily, CadenceWeekdays, CadenceWeekly}

type ApprovalMode string

const (
	ApprovalSuggest ApprovalMode = "suggest"
	ApprovalAsk     ApprovalMode = "ask"
	ApprovalDo      ApprovalMode = "do"
)

var ApprovalModes = []ApprovalMode{ApprovalSuggest, ApprovalAsk, ApprovalDo}

var AgentEventTriggers = []string{
	"deal.created", "deal.updated", "deal.stage_changed", "deal.won", "deal.lost", "deal.reopened", "deal.reassigned", "deal.rotting",
	"company.created", "company.updated", "company.merged",
	"contact.created", "contact.updated", "contact.merged", "contact.consent_changed",
	"partner.created", "partner.updated", "partner.registration_submitted",
	"activity.created", "activity.completed", "activity.overdue", "activity.transcribed", "call.ended", "call.missed",
	"quote.sent", "quote.accepted", "quote.declined",
	"message.received", "message.sent", "message.triaged",
	"object.created", "object.updated",
}

type Agent struct {
	model.Model

	ChangeMode     *ApprovalMode       `json:"change_mode"`
	MessageMode    *ApprovalMode       `json:"message_mode"`
	EventTrigger   *string             `json:"event_trigger"`
	Config         db.JSON[JSONObject] `json:"config,omitzero" db:",default"`
	ID             uuid.UUID           `json:"id"`
	WorkspaceID    uuid.UUID           `json:"workspace_id"`
	Kind           AgentKind           `json:"kind"`
	Name           string              `json:"name"`
	Instructions   string              `json:"instructions" db:",default"`
	OwnerID        *uuid.UUID          `json:"owner_id"`
	Cadence        Cadence             `json:"cadence"`
	RunHour        int16               `json:"run_hour" db:",default"`
	RunWeekday     *int16              `json:"run_weekday"`
	AppliesChanges bool                `json:"applies_changes" db:",default"`
	Enabled        bool                `json:"enabled" db:",default"`
	BudgetMinor    *int64              `json:"budget_minor"`
	Currency       string              `json:"currency" db:",default"`
	NextRunAt      *time.Time          `json:"next_run_at"`
	LastRunAt      *time.Time          `json:"last_run_at"`
	DeletedAt      *time.Time          `json:"deleted_at"`
	CreatedAt      time.Time           `json:"created_at"`
	UpdatedAt      time.Time           `json:"updated_at"`

	Owner *User `json:"owner,omitzero" model:"belongs_to,foreign_key=owner_id"`
}

func LiveAgents(q *model.Builder[Agent]) *model.Builder[Agent] {
	return q.WhereNull("deleted_at")
}

func (a Agent) NextRun(after time.Time, timezone string) time.Time {
	zone, err := time.LoadLocation(timezone)
	if err != nil {
		zone = time.UTC
	}
	local := after.In(zone)
	if a.Cadence == CadenceHourly {
		return local.Truncate(time.Hour).Add(time.Hour)
	}

	next := time.Date(local.Year(), local.Month(), local.Day(), int(a.RunHour), 0, 0, 0, zone)
	for !next.After(local) || !a.runsOn(next.Weekday()) {
		next = next.AddDate(0, 0, 1)
	}

	return next
}

func (a Agent) runsOn(day time.Weekday) bool {
	switch a.Cadence {
	case CadenceWeekdays:
		return day != time.Saturday && day != time.Sunday
	case CadenceWeekly:
		wanted := time.Monday
		if a.RunWeekday != nil {
			wanted = time.Weekday(*a.RunWeekday % 7)
		}
		return day == wanted
	}

	return true
}

type RunStatus string

const (
	RunDone    RunStatus = "done"
	RunFailed  RunStatus = "failed"
	RunSkipped RunStatus = "skipped"
)

type AgentRun struct {
	model.Model

	ID          uuid.UUID           `json:"id"`
	WorkspaceID uuid.UUID           `json:"workspace_id"`
	AgentID     uuid.UUID           `json:"agent_id"`
	UserID      *uuid.UUID          `json:"user_id"`
	Status      RunStatus           `json:"status"`
	Summary     *string             `json:"summary"`
	Error       *string             `json:"error"`
	Proposed    int32               `json:"proposed" db:",default"`
	Applied     int32               `json:"applied" db:",default"`
	Metadata    db.JSON[JSONObject] `json:"metadata,omitzero" db:",default"`
	StartedAt   time.Time           `json:"started_at"`
	FinishedAt  time.Time           `json:"finished_at"`

	User *User `json:"user,omitzero" model:"belongs_to,foreign_key=user_id"`
}

type ObjectType struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Key         string     `json:"key"`
	Singular    string     `json:"singular"`
	Plural      string     `json:"plural"`
	Position    int32      `json:"position" db:",default"`
	ArchivedAt  *time.Time `json:"archived_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func ActiveObjectTypes(q *model.Builder[ObjectType]) *model.Builder[ObjectType] {
	return q.WhereNull("archived_at")
}

type Object struct {
	model.Model

	ID           uuid.UUID  `json:"id"`
	WorkspaceID  uuid.UUID  `json:"workspace_id"`
	ObjectTypeID uuid.UUID  `json:"object_type_id"`
	Name         string     `json:"name"`
	OwnerID      *uuid.UUID `json:"owner_id"`
	CompanyID    *uuid.UUID `json:"company_id"`
	ContactID    *uuid.UUID `json:"contact_id"`
	DealID       *uuid.UUID `json:"deal_id"`
	Notes        *string    `json:"notes"`
	ImportID     *uuid.UUID `json:"import_id"`
	DeletedAt    *time.Time `json:"deleted_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`

	Type    *ObjectType `json:"type,omitzero" model:"belongs_to,foreign_key=object_type_id"`
	Owner   *User       `json:"owner,omitzero" model:"belongs_to,foreign_key=owner_id"`
	Company *Company    `json:"company,omitzero" model:"belongs_to"`
	Contact *Contact    `json:"contact,omitzero" model:"belongs_to"`
	Deal    *Deal       `json:"deal,omitzero" model:"belongs_to"`
}

func LiveObjects(q *model.Builder[Object]) *model.Builder[Object] {
	return q.WhereNull("deleted_at")
}

type Report struct {
	model.Model

	ID          uuid.UUID           `json:"id"`
	WorkspaceID uuid.UUID           `json:"workspace_id"`
	Name        string              `json:"name"`
	Spec        db.JSON[ReportSpec] `json:"spec"`
	CreatorID   uuid.UUID           `json:"creator_id"`
	Shared      bool                `json:"shared" db:",default"`
	Pinned      bool                `json:"pinned" db:",default"`
	DeletedAt   *time.Time          `json:"deleted_at"`
	CreatedAt   time.Time           `json:"created_at"`
	UpdatedAt   time.Time           `json:"updated_at"`

	Creator *User `json:"creator,omitzero" model:"belongs_to,foreign_key=creator_id"`
}

type ReportSpec struct {
	Object     string `json:"object" ai:"enum=deals|contacts|companies|activities|messages|whatsapp_inquiries"`
	Measure    string `json:"measure" description:"value, average_value, weighted_value and win_rate are for deals; qualified, booked, direct_bookings, won and won_revenue are for whatsapp_inquiries" ai:"enum=count|value|average_value|weighted_value|win_rate|qualified|booked|direct_bookings|won|won_revenue"`
	GroupBy    string `json:"group_by" ai:"enum=none|stage|pipeline|owner|status|reason|month|week|company|forecast|kind|channel|direction|city|country|website_status|whatsapp_source|whatsapp_first_touch"`
	DateField  string `json:"date_field" description:"Which date the period and month or week grouping use" ai:"enum=created|closed|expected_close|due|completed|sent"`
	Period     string `json:"period" ai:"enum=all|this_month|last_month|this_quarter|last_quarter|this_year|last_year|last_30_days|last_90_days|last_12_months"`
	Status     string `json:"status" description:"Deals only" ai:"enum=any|open|won|lost"`
	Chart      string `json:"chart" ai:"enum=bar|column|number|table"`
	OwnerID    string `json:"owner_id" description:"A member's id to narrow to, or empty"`
	PipelineID string `json:"pipeline_id" description:"A pipeline's id to narrow deals to, or empty"`
}

func LiveReports(q *model.Builder[Report]) *model.Builder[Report] {
	return q.WhereNull("deleted_at")
}

type Assignment string

const (
	AssignFixed      Assignment = "fixed"
	AssignRoundRobin Assignment = "round_robin"
)

type Form struct {
	model.Model

	ID              uuid.UUID  `json:"id"`
	WorkspaceID     uuid.UUID  `json:"workspace_id"`
	Name            string     `json:"name"`
	Token           string     `json:"token"`
	Title           string     `json:"title"`
	Intro           *string    `json:"intro"`
	Thanks          *string    `json:"thanks"`
	SubmitLabel     *string    `json:"submit_label"`
	ConsentText     *string    `json:"consent_text"`
	CreatesDeal     bool       `json:"creates_deal" db:",default"`
	PipelineStageID *uuid.UUID `json:"pipeline_stage_id"`
	Assignment      Assignment `json:"assignment" db:",default"`
	OwnerID         *uuid.UUID `json:"owner_id"`
	TeamID          *uuid.UUID `json:"team_id"`
	LastAssigneeID  *uuid.UUID `json:"-" db:"last_assignee_id"`
	Active          bool       `json:"active" db:",default"`
	DeletedAt       *time.Time `json:"deleted_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type FormFieldKind string

const (
	FormName    FormFieldKind = "name"
	FormEmail   FormFieldKind = "email"
	FormPhone   FormFieldKind = "phone"
	FormCompany FormFieldKind = "company"
	FormMessage FormFieldKind = "message"
	FormCustom  FormFieldKind = "custom"
)

var FormFieldKinds = []FormFieldKind{FormName, FormEmail, FormPhone, FormCompany, FormMessage, FormCustom}

type FormField struct {
	model.Model

	ID            uuid.UUID     `json:"id"`
	WorkspaceID   uuid.UUID     `json:"workspace_id"`
	FormID        uuid.UUID     `json:"form_id"`
	Position      int32         `json:"position" db:",default"`
	Kind          FormFieldKind `json:"kind"`
	CustomFieldID *uuid.UUID    `json:"custom_field_id"`
	Label         string        `json:"label"`
	Placeholder   *string       `json:"placeholder"`
	Required      bool          `json:"required" db:",default"`
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at"`
}

type StandardField struct {
	Kind        FormFieldKind `json:"kind"`
	Label       string        `json:"label"`
	Placeholder string        `json:"placeholder"`
	Required    bool          `json:"required"`
}

var StandardFormFields = []StandardField{
	{FormName, "Your name", "Full name", true},
	{FormEmail, "Email", "you@company.com", true},
	{FormPhone, "Phone", "Best number to reach you", false},
	{FormCompany, "Company", "Company name", false},
	{FormMessage, "What are you looking for?", "Tell us what you need, and by when", false},
}

func LiveForms(q *model.Builder[Form]) *model.Builder[Form] {
	return q.WhereNull("deleted_at")
}

type FormSubmission struct {
	model.Model

	ID          uuid.UUID           `json:"id"`
	WorkspaceID uuid.UUID           `json:"workspace_id"`
	FormID      uuid.UUID           `json:"form_id"`
	ContactID   *uuid.UUID          `json:"contact_id"`
	DealID      *uuid.UUID          `json:"deal_id"`
	Payload     db.JSON[JSONObject] `json:"payload,omitzero" db:",default"`
	CreatedAt   time.Time           `json:"created_at"`
}

type KnowledgeSource struct {
	model.Model

	ID            uuid.UUID           `json:"id"`
	WorkspaceID   uuid.UUID           `json:"workspace_id"`
	Title         string              `json:"title"`
	Kind          string              `json:"kind"`
	URL           *string             `json:"url" db:"url"`
	Status        string              `json:"status" db:",default"`
	Error         *string             `json:"error"`
	Chunks        int32               `json:"chunks" db:",default"`
	RefreshDays   int32               `json:"refresh_days" db:",default"`
	NextRefreshAt *time.Time          `json:"next_refresh_at"`
	LastReadAt    *time.Time          `json:"last_read_at"`
	ContentHash   *string             `json:"-"`
	Metadata      db.JSON[JSONObject] `json:"metadata,omitzero" db:",default"`
	CreatorID     uuid.UUID           `json:"creator_id"`
	DeletedAt     *time.Time          `json:"deleted_at"`
	CreatedAt     time.Time           `json:"created_at"`
	UpdatedAt     time.Time           `json:"updated_at"`

	Creator *User `json:"creator,omitzero" model:"belongs_to,foreign_key=creator_id"`
}

func LiveKnowledge(q *model.Builder[KnowledgeSource]) *model.Builder[KnowledgeSource] {
	return q.WhereNull("deleted_at")
}

type KnowledgeChunk struct {
	model.Model

	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	SourceID    uuid.UUID `json:"source_id"`
	Position    int32     `json:"position"`
	Content     string    `json:"content"`
	CreatedAt   time.Time `json:"created_at"`
}
