use laravel::db::Condition;
use laravel::model::{HasMany, model};
use laravel::str::Uuid;
use laravel::time::Timestamp;

#[model]
pub struct Pipeline {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    #[default]
    pub position: i32,
    pub archived_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[has_many]
    pub stages: HasMany<PipelineStage>,
}

impl Pipeline {
    pub fn is_active() -> Condition {
        Pipeline::archived_at.is_null()
    }
}

#[model]
pub struct PipelineStage {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub pipeline_id: Uuid,
    pub name: String,
    #[default]
    pub position: i32,
    #[default]
    pub probability: i16,
    pub rot_days: Option<i16>,
    pub archived_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl PipelineStage {
    pub fn is_active() -> Condition {
        PipelineStage::archived_at.is_null()
    }
}
