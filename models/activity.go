package models

import (
	"time"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/model"
)

type ActivityKind string

const (
	ActivityNote    ActivityKind = "note"
	ActivityCall    ActivityKind = "call"
	ActivityMeeting ActivityKind = "meeting"
	ActivityEmail   ActivityKind = "email"
	ActivityTask    ActivityKind = "task"
)

var ActivityKinds = []ActivityKind{ActivityNote, ActivityCall, ActivityMeeting, ActivityEmail, ActivityTask}

type CallDirection string

const (
	CallOutbound CallDirection = "outbound"
	CallInbound  CallDirection = "inbound"
)

var CallDirections = []CallDirection{CallOutbound, CallInbound}

type CallOutcome string

const (
	CallConnected   CallOutcome = "connected"
	CallNoAnswer    CallOutcome = "no_answer"
	CallVoicemail   CallOutcome = "left_voicemail"
	CallBusy        CallOutcome = "busy"
	CallWrongNumber CallOutcome = "wrong_number"
	CallFailed      CallOutcome = "failed"
	CallCanceled    CallOutcome = "canceled"
)

var CallOutcomes = []CallOutcome{CallConnected, CallNoAnswer, CallVoicemail, CallBusy, CallWrongNumber, CallFailed, CallCanceled}

type Activity struct {
	model.Model

	ID               uuid.UUID           `json:"id"`
	WorkspaceID      uuid.UUID           `json:"workspace_id"`
	Kind             ActivityKind        `json:"kind"`
	Subject          string              `json:"subject"`
	Body             *string             `json:"body"`
	DueAt            *time.Time          `json:"due_at"`
	EndsAt           *time.Time          `json:"ends_at"`
	InviteContact    bool                `json:"invite_contact" db:",default"`
	CallDirection    *CallDirection      `json:"call_direction"`
	CallOutcome      *CallOutcome        `json:"call_outcome"`
	DurationSeconds  *int32              `json:"duration_seconds"`
	CompletedAt      *time.Time          `json:"completed_at"`
	AssigneeID       *uuid.UUID          `json:"assignee_id"`
	CreatorID        uuid.UUID           `json:"creator_id"`
	DealID           *uuid.UUID          `json:"deal_id"`
	CompanyID        *uuid.UUID          `json:"company_id"`
	ContactID        *uuid.UUID          `json:"contact_id"`
	ObjectID         *uuid.UUID          `json:"object_id"`
	PartnerID        *uuid.UUID          `json:"partner_id"`
	ImportID         *uuid.UUID          `json:"import_id"`
	Source           *string             `json:"source"`
	ExternalID       *string             `json:"-"`
	Metadata         db.JSON[JSONObject] `json:"metadata,omitzero" db:",default"`
	OverdueAlertedAt *time.Time          `json:"-"`
	DeletedAt        *time.Time          `json:"deleted_at"`
	CreatedAt        time.Time           `json:"created_at"`
	UpdatedAt        time.Time           `json:"updated_at"`

	Assignee *User    `json:"assignee,omitzero" model:"belongs_to,foreign_key=assignee_id"`
	Creator  *User    `json:"creator,omitzero" model:"belongs_to,foreign_key=creator_id"`
	Deal     *Deal    `json:"deal,omitzero" model:"belongs_to"`
	Company  *Company `json:"company,omitzero" model:"belongs_to"`
	Contact  *Contact `json:"contact,omitzero" model:"belongs_to"`
	Object   *Object  `json:"object,omitzero" model:"belongs_to"`
	Partner  *Partner `json:"partner,omitzero" model:"belongs_to"`
}

func (a *Activity) ForgetPartner() {
	a.PartnerID, a.Partner = nil, nil
}

func LiveActivities(q *model.Builder[Activity]) *model.Builder[Activity] {
	return q.WhereNull("deleted_at")
}

func OpenTasks(q *model.Builder[Activity]) *model.Builder[Activity] {
	return q.WhereNull("deleted_at").WhereNull("completed_at").WhereNotNull("due_at")
}

type CallSettings struct {
	model.Model

	ID               uuid.UUID  `json:"id"`
	WorkspaceID      uuid.UUID  `json:"workspace_id"`
	AssigneeID       *uuid.UUID `json:"assignee_id"`
	CallbackTasks    bool       `json:"callback_tasks" db:",default"`
	CallbackMinutes  int32      `json:"callback_minutes" db:",default"`
	MissedTemplate   *string    `json:"missed_template"`
	AnsweredTemplate *string    `json:"answered_template"`
	TemplateLanguage string     `json:"template_language" db:",default"`
	StartHour        int16      `json:"start_hour" db:",default"`
	EndHour          int16      `json:"end_hour" db:",default"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}
