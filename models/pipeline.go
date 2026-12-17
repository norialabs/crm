package models

import (
	"time"
	"uuid"

	"go.laravel.com/model"
)

type Pipeline struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Name        string     `json:"name"`
	Position    int32      `json:"position" db:",default"`
	ArchivedAt  *time.Time `json:"archived_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Stages []PipelineStage `json:"stages,omitzero" model:"has_many"`
}

func ActivePipelines(q *model.Builder[Pipeline]) *model.Builder[Pipeline] {
	return q.WhereNull("archived_at")
}

type PipelineStage struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	PipelineID  uuid.UUID  `json:"pipeline_id"`
	Name        string     `json:"name"`
	Position    int32      `json:"position" db:",default"`
	Probability int16      `json:"probability" db:",default"`
	RotDays     *int16     `json:"rot_days"`
	ArchivedAt  *time.Time `json:"archived_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func ActiveStages(q *model.Builder[PipelineStage]) *model.Builder[PipelineStage] {
	return q.WhereNull("archived_at")
}
