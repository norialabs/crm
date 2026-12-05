package models

import (
	"time"
	"uuid"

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
)

var CallOutcomes = []CallOutcome{CallConnected, CallNoAnswer, CallVoicemail, CallBusy, CallWrongNumber}

type Activity struct {
	ID               uuid.UUID      `json:"id"`
	WorkspaceID      uuid.UUID      `json:"workspace_id"`
	Kind             ActivityKind   `json:"kind"`
	Subject          string         `json:"subject"`
	Body             *string        `json:"body"`
	DueAt            *time.Time     `json:"due_at"`
	EndsAt           *time.Time     `json:"ends_at"`
	InviteContact    bool           `json:"invite_contact" db:",default"`
	CallDirection    *CallDirection `json:"call_direction"`
	CallOutcome      *CallOutcome   `json:"call_outcome"`
	DurationSeconds  *int32         `json:"duration_seconds"`
	CompletedAt      *time.Time     `json:"completed_at"`
	AssigneeID       *uuid.UUID     `json:"assignee_id"`
	CreatorID        uuid.UUID      `json:"creator_id"`
	DealID           *uuid.UUID     `json:"deal_id"`
	OrganizationID   *uuid.UUID     `json:"organization_id"`
	ContactID        *uuid.UUID     `json:"contact_id"`
	PartnerID        *uuid.UUID     `json:"partner_id"`
	ImportID         *uuid.UUID     `json:"import_id"`
	Source           *string        `json:"source"`
	ExternalID       *string        `json:"-"`
	OverdueAlertedAt *time.Time     `json:"-"`
	DeletedAt        *time.Time     `json:"deleted_at"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`

	Assignee     *User         `json:"assignee,omitzero" model:"belongs_to,foreign_key=assignee_id"`
	Creator      *User         `json:"creator,omitzero" model:"belongs_to,foreign_key=creator_id"`
	Deal         *Deal         `json:"deal,omitzero" model:"belongs_to"`
	Organization *Organization `json:"organization,omitzero" model:"belongs_to"`
	Contact      *Contact      `json:"contact,omitzero" model:"belongs_to"`
	Partner      *Partner      `json:"partner,omitzero" model:"belongs_to"`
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
