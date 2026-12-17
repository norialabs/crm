package models

import (
	"time"
	"uuid"

	"go.laravel.com/model"
)

var AutomationTriggers = []string{
	"deal.created", "deal.stage_changed", "deal.won", "deal.lost", "deal.reassigned", "deal.rotting", "deal.updated",
	"contact.created", "company.created", "partner.created",
	"activity.overdue", "call.ended", "call.missed", "message.received", "message.triaged", "quote.accepted", "quote.declined",
}

var ConditionOperators = []string{"equals", "not_equals", "contains", "greater_than", "less_than", "is_set", "is_not_set", "changed", "changed_to"}

var ActionKinds = []string{
	"create_task", "create_object", "send_email", "send_whatsapp", "send_sms", "notify_owner", "notify_team",
	"assign_owner", "add_tag", "set_stage", "set_field", "enroll_sequence", "ai_summary", "ai_draft",
}

type Automation struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Name        string     `json:"name"`
	Trigger     string     `json:"trigger"`
	Active      bool       `json:"active" db:",default"`
	CreatorID   uuid.UUID  `json:"creator_id"`
	RunCount    int32      `json:"run_count" db:",default"`
	LastRunAt   *time.Time `json:"last_run_at"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Conditions []AutomationCondition `json:"conditions,omitzero" model:"has_many"`
	Actions    []AutomationAction    `json:"actions,omitzero" model:"has_many"`
}

func LiveAutomations(q *model.Builder[Automation]) *model.Builder[Automation] {
	return q.WhereNull("deleted_at")
}

type AutomationCondition struct {
	model.Model

	ID           uuid.UUID `json:"id"`
	WorkspaceID  uuid.UUID `json:"workspace_id"`
	AutomationID uuid.UUID `json:"automation_id"`
	Field        string    `json:"field"`
	Operator     string    `json:"operator"`
	Value        *string   `json:"value"`
	Position     int32     `json:"position" db:",default"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type AutomationAction struct {
	model.Model

	ID           uuid.UUID  `json:"id"`
	WorkspaceID  uuid.UUID  `json:"workspace_id"`
	AutomationID uuid.UUID  `json:"automation_id"`
	Kind         string     `json:"kind"`
	Position     int32      `json:"position" db:",default"`
	DelayMinutes int32      `json:"delay_minutes" db:",default"`
	Subject      *string    `json:"subject"`
	Body         *string    `json:"body"`
	AssigneeID   *uuid.UUID `json:"assignee_id"`
	StageID      *uuid.UUID `json:"stage_id"`
	TagID        *uuid.UUID `json:"tag_id"`
	SequenceID   *uuid.UUID `json:"sequence_id"`
	ObjectTypeID *uuid.UUID `json:"object_type_id"`
	Field        *string    `json:"field"`
	Value        *string    `json:"value"`
	DueInDays    *int32     `json:"due_in_days"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type AutomationRun struct {
	model.Model

	ID            uuid.UUID  `json:"id"`
	WorkspaceID   uuid.UUID  `json:"workspace_id"`
	AutomationID  uuid.UUID  `json:"automation_id"`
	RecordEventID *uuid.UUID `json:"record_event_id"`
	Entity        Entity     `json:"entity"`
	RecordID      uuid.UUID  `json:"record_id"`
	Status        string     `json:"status"`
	Detail        *string    `json:"detail"`
	RanAt         time.Time  `json:"ran_at"`
}

type Sequence struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Name        string     `json:"name"`
	Active      bool       `json:"active" db:",default"`
	StopOnReply bool       `json:"stop_on_reply" db:",default"`
	CreatorID   uuid.UUID  `json:"creator_id"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Steps []SequenceStep `json:"steps,omitzero" model:"has_many"`
}

func LiveSequences(q *model.Builder[Sequence]) *model.Builder[Sequence] {
	return q.WhereNull("deleted_at")
}

type SequenceStep struct {
	model.Model

	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	SequenceID  uuid.UUID `json:"sequence_id"`
	Position    int32     `json:"position" db:",default"`
	WaitDays    int32     `json:"wait_days" db:",default"`
	Channel     string    `json:"channel"`
	Subject     *string   `json:"subject"`
	Body        string    `json:"body"`
	WrittenByAI bool      `json:"written_by_ai" db:"written_by_ai,default"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type SequenceEnrollment struct {
	model.Model

	ID            uuid.UUID  `json:"id"`
	WorkspaceID   uuid.UUID  `json:"workspace_id"`
	SequenceID    uuid.UUID  `json:"sequence_id"`
	ContactID     uuid.UUID  `json:"contact_id"`
	DealID        *uuid.UUID `json:"deal_id"`
	EnrollerID    uuid.UUID  `json:"enroller_id"`
	StepPosition  int32      `json:"step_position" db:",default"`
	NextRunAt     *time.Time `json:"next_run_at"`
	Status        string     `json:"status" db:",default"`
	StoppedReason *string    `json:"stopped_reason"`
	WorkflowRunID *uuid.UUID `json:"workflow_run_id"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`

	Contact  *Contact  `json:"contact,omitzero" model:"belongs_to"`
	Sequence *Sequence `json:"sequence,omitzero" model:"belongs_to"`
}
