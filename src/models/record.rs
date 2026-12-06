use laravel::db::{Condition, Json};
use laravel::model::{BelongsTo, HasMany, model};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::{Timestamp, civil::Date};
use serde::{Deserialize, Serialize};

use crate::models::{Company, Contact, Deal, User};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum Entity {
    Deal,
    Company,
    Contact,
    Partner,
    Product,
    Activity,
    Commission,
    Pipeline,
    Member,
    Workspace,
    Quote,
    Message,
    Team,
    Automation,
    Sequence,
    Object,
}

impl Entity {
    pub const LINKABLE: [Entity; 4] = [Entity::Deal, Entity::Company, Entity::Contact, Entity::Partner];

    pub fn as_str(self) -> &'static str {
        match self {
            Entity::Deal => "deal",
            Entity::Company => "company",
            Entity::Contact => "contact",
            Entity::Partner => "partner",
            Entity::Product => "product",
            Entity::Activity => "activity",
            Entity::Commission => "commission",
            Entity::Pipeline => "pipeline",
            Entity::Member => "member",
            Entity::Workspace => "workspace",
            Entity::Quote => "quote",
            Entity::Message => "message",
            Entity::Team => "team",
            Entity::Automation => "automation",
            Entity::Sequence => "sequence",
            Entity::Object => "object",
        }
    }

    pub fn parse(text: &str) -> Option<Entity> {
        [
            Entity::Deal,
            Entity::Company,
            Entity::Contact,
            Entity::Partner,
            Entity::Product,
            Entity::Activity,
            Entity::Commission,
            Entity::Pipeline,
            Entity::Member,
            Entity::Workspace,
            Entity::Quote,
            Entity::Message,
            Entity::Team,
            Entity::Automation,
            Entity::Sequence,
            Entity::Object,
        ]
        .into_iter()
        .find(|entity| entity.as_str() == text)
    }

    pub fn is_linkable(self) -> bool {
        Self::LINKABLE.contains(&self)
    }

    pub fn is_attachable(self) -> bool {
        self.is_linkable() || self == Entity::Object
    }

    pub fn column(self) -> &'static str {
        match self {
            Entity::Deal => "deal_id",
            Entity::Company => "company_id",
            Entity::Contact => "contact_id",
            Entity::Partner => "partner_id",
            Entity::Product => "product_id",
            Entity::Activity => "activity_id",
            Entity::Commission => "commission_id",
            Entity::Pipeline => "pipeline_id",
            Entity::Member => "member_id",
            Entity::Workspace => "workspace_id",
            Entity::Quote => "quote_id",
            Entity::Message => "message_id",
            Entity::Team => "team_id",
            Entity::Automation => "automation_id",
            Entity::Sequence => "sequence_id",
            Entity::Object => "object_id",
        }
    }

    pub fn table(self) -> &'static str {
        match self {
            Entity::Activity => "activities",
            Entity::Member => "memberships",
            Entity::Company => "companies",
            Entity::Deal => "deals",
            Entity::Contact => "contacts",
            Entity::Partner => "partners",
            Entity::Product => "products",
            Entity::Commission => "commissions",
            Entity::Pipeline => "pipelines",
            Entity::Workspace => "workspaces",
            Entity::Quote => "quotes",
            Entity::Message => "messages",
            Entity::Team => "teams",
            Entity::Automation => "automations",
            Entity::Sequence => "sequences",
            Entity::Object => "objects",
        }
    }

    pub fn path(self) -> &'static str {
        match self {
            Entity::Object => "records",
            Entity::Activity => "tasks",
            other => other.table(),
        }
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct RecordLink {
    pub deal_id: Option<Uuid>,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub object_id: Option<Uuid>,
}

impl RecordLink {
    pub fn to(entity: Entity, id: Uuid) -> Self {
        let mut link = Self::default();
        match entity {
            Entity::Deal => link.deal_id = Some(id),
            Entity::Company => link.company_id = Some(id),
            Entity::Contact => link.contact_id = Some(id),
            Entity::Partner => link.partner_id = Some(id),
            Entity::Object => link.object_id = Some(id),
            _ => {}
        }
        link
    }

    pub fn parent(&self) -> Option<(Entity, Uuid)> {
        [
            (Entity::Deal, self.deal_id),
            (Entity::Company, self.company_id),
            (Entity::Contact, self.contact_id),
            (Entity::Partner, self.partner_id),
            (Entity::Object, self.object_id),
        ]
        .into_iter()
        .find_map(|(entity, id)| id.map(|id| (entity, id)))
    }
}

#[model]
pub struct RecordEvent {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub entity: Entity,
    pub record_id: Uuid,
    #[column("type")]
    #[serde(rename = "type")]
    pub kind: String,
    pub actor_id: Option<Uuid>,
    pub source: String,
    pub occurred_at: Timestamp,

    #[belongs_to(foreign_key = "actor_id")]
    pub actor: BelongsTo<Option<User>>,
    #[has_many]
    pub changes: HasMany<RecordEventChange>,
}

#[model]
pub struct RecordEventChange {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub record_event_id: Uuid,
    pub field: String,
    pub before_value: Option<String>,
    pub after_value: Option<String>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum FieldKind {
    Text,
    LongText,
    Number,
    Money,
    Date,
    Boolean,
    Choice,
    MultiChoice,
    Url,
    Email,
    Phone,
}

impl FieldKind {
    pub const ALL: [FieldKind; 11] = [
        FieldKind::Text,
        FieldKind::LongText,
        FieldKind::Number,
        FieldKind::Money,
        FieldKind::Date,
        FieldKind::Boolean,
        FieldKind::Choice,
        FieldKind::MultiChoice,
        FieldKind::Url,
        FieldKind::Email,
        FieldKind::Phone,
    ];

    pub fn has_options(self) -> bool {
        matches!(self, FieldKind::Choice | FieldKind::MultiChoice)
    }
}

#[model]
pub struct CustomField {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub entity: Entity,
    pub object_type_id: Option<Uuid>,
    pub key: String,
    pub label: String,
    pub kind: FieldKind,
    #[default]
    pub position: i32,
    pub archived_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[has_many]
    pub options: HasMany<CustomFieldOption>,
}

impl CustomField {
    pub fn is_active() -> Condition {
        CustomField::archived_at.is_null()
    }
}

#[model]
pub struct CustomFieldOption {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub custom_field_id: Uuid,
    pub label: String,
    #[default]
    pub position: i32,
    pub archived_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl CustomFieldOption {
    pub fn is_active() -> Condition {
        CustomFieldOption::archived_at.is_null()
    }
}

#[model]
pub struct CustomFieldValue {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub custom_field_id: Uuid,
    pub deal_id: Option<Uuid>,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub object_id: Option<Uuid>,
    pub text_value: Option<String>,
    pub number_value: Option<Decimal>,
    pub minor_value: Option<i64>,
    pub date_value: Option<Date>,
    pub boolean_value: Option<bool>,
    pub option_id: Option<Uuid>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

pub const TAG_COLORS: [&str; 8] = ["slate", "blue", "cyan", "green", "amber", "orange", "red", "violet"];

#[model]
pub struct Tag {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    #[default]
    pub color: String,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl Tag {
    pub fn is_live() -> Condition {
        Tag::deleted_at.is_null()
    }
}

#[model]
pub struct Tagging {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub tag_id: Uuid,
    pub deal_id: Option<Uuid>,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub object_id: Option<Uuid>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub tag: BelongsTo<Tag>,
}

#[model]
pub struct SavedView {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub owner_id: Uuid,
    pub entity: Entity,
    pub name: String,
    #[column("query")]
    #[serde(rename = "query")]
    pub query_string: String,
    #[default]
    pub shared: bool,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

#[model]
pub struct Attachment {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub deal_id: Option<Uuid>,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub object_id: Option<Uuid>,
    pub file_name: String,
    pub content_type: String,
    pub size_bytes: i64,
    #[serde(skip)]
    pub path: String,
    pub uploader_id: Uuid,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "uploader_id")]
    pub uploader: BelongsTo<User>,
}

impl Attachment {
    pub fn is_live() -> Condition {
        Attachment::deleted_at.is_null()
    }

    pub fn parent(&self) -> Option<(Entity, Uuid)> {
        RecordLink {
            deal_id: self.deal_id,
            company_id: self.company_id,
            contact_id: self.contact_id,
            partner_id: self.partner_id,
            object_id: self.object_id,
        }
        .parent()
    }
}

#[model(table = "ai_insights")]
pub struct Insight {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub deal_id: Option<Uuid>,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub object_id: Option<Uuid>,
    pub kind: String,
    pub content: String,
    pub model: String,
    pub requester_id: Option<Uuid>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

#[model]
pub struct ObjectType {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub key: String,
    pub singular: String,
    pub plural: String,
    #[default]
    pub position: i32,
    pub archived_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl ObjectType {
    pub fn is_active() -> Condition {
        ObjectType::archived_at.is_null()
    }
}

#[model]
pub struct Object {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub object_type_id: Uuid,
    pub name: String,
    pub owner_id: Option<Uuid>,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub deal_id: Option<Uuid>,
    pub notes: Option<String>,
    pub import_id: Option<Uuid>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "object_type_id")]
    pub r#type: BelongsTo<ObjectType>,
    #[belongs_to(foreign_key = "owner_id")]
    pub owner: BelongsTo<Option<User>>,
    #[belongs_to]
    pub company: BelongsTo<Option<Company>>,
    #[belongs_to]
    pub contact: BelongsTo<Option<Contact>>,
    #[belongs_to]
    pub deal: BelongsTo<Option<Deal>>,
}

impl Object {
    pub fn is_live() -> Condition {
        Object::deleted_at.is_null()
    }
}

#[model(table = "ai_usage")]
pub struct AiUsage {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub user_id: Option<Uuid>,
    pub agent_id: Option<Uuid>,
    pub feature: String,
    pub model: String,
    pub input_tokens: i32,
    pub output_tokens: i32,
    pub cost_usd: Option<Decimal>,
    pub created_at: Timestamp,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum ActionStatus {
    Proposed,
    Applying,
    Applied,
    Dismissed,
    Failed,
    Undoing,
    Undone,
}

#[model]
pub struct AgentAction {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub requester_id: Uuid,
    pub agent_id: Option<Uuid>,
    pub tool: String,
    #[serde(skip)]
    pub arguments: serde_json::Value,
    pub summary: String,
    pub status: ActionStatus,
    pub model: Option<String>,
    pub entity: Option<Entity>,
    pub record_id: Option<Uuid>,
    #[serde(skip)]
    pub previous_value: Option<String>,
    #[serde(skip)]
    pub applied_value: Option<String>,
    pub enrollment_id: Option<Uuid>,
    pub step_position: Option<i32>,
    #[serde(skip)]
    pub step_id: Option<Uuid>,
    pub error: Option<String>,
    pub decider_id: Option<Uuid>,
    pub decided_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum AgentKind {
    Custom,
    Brief,
    Hygiene,
    #[serde(rename = "followup")]
    FollowUp,
    Capture,
}

impl AgentKind {
    pub const BUILT_IN: [AgentKind; 4] = [
        AgentKind::Capture,
        AgentKind::Brief,
        AgentKind::Hygiene,
        AgentKind::FollowUp,
    ];

    pub fn is_scheduled(self) -> bool {
        !matches!(self, AgentKind::FollowUp | AgentKind::Capture)
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum Cadence {
    Hourly,
    Daily,
    Weekdays,
    Weekly,
}

impl Cadence {
    pub const ALL: [Cadence; 4] = [Cadence::Hourly, Cadence::Daily, Cadence::Weekdays, Cadence::Weekly];
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum ApprovalMode {
    Suggest,
    Ask,
    Do,
}

impl ApprovalMode {
    pub const ALL: [ApprovalMode; 3] = [ApprovalMode::Suggest, ApprovalMode::Ask, ApprovalMode::Do];
}

pub const AGENT_EVENT_TRIGGERS: [&str; 31] = [
    "deal.created",
    "deal.updated",
    "deal.stage_changed",
    "deal.won",
    "deal.lost",
    "deal.reopened",
    "deal.reassigned",
    "deal.rotting",
    "company.created",
    "company.updated",
    "company.merged",
    "contact.created",
    "contact.updated",
    "contact.merged",
    "contact.consent_changed",
    "partner.created",
    "partner.updated",
    "partner.registration_submitted",
    "activity.created",
    "activity.completed",
    "activity.overdue",
    "activity.transcribed",
    "call.ended",
    "call.missed",
    "quote.sent",
    "quote.accepted",
    "quote.declined",
    "message.received",
    "message.sent",
    "message.triaged",
    "object.created",
];

#[model]
pub struct Agent {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub kind: AgentKind,
    pub name: String,
    #[default]
    pub instructions: String,
    pub owner_id: Option<Uuid>,
    pub cadence: Cadence,
    #[default]
    pub run_hour: i16,
    pub run_weekday: Option<i16>,
    #[default]
    pub applies_changes: bool,
    #[default]
    pub enabled: bool,
    pub budget_minor: Option<i64>,
    #[default]
    pub currency: String,
    pub change_mode: Option<ApprovalMode>,
    pub message_mode: Option<ApprovalMode>,
    pub event_trigger: Option<String>,
    pub next_run_at: Option<Timestamp>,
    pub last_run_at: Option<Timestamp>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "owner_id")]
    pub owner: BelongsTo<Option<User>>,
}

impl Agent {
    pub fn is_live() -> Condition {
        Agent::deleted_at.is_null()
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum RunStatus {
    Done,
    Failed,
    Skipped,
}

#[model]
pub struct AgentRun {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub agent_id: Uuid,
    pub user_id: Option<Uuid>,
    pub status: RunStatus,
    pub summary: Option<String>,
    pub error: Option<String>,
    #[default]
    pub proposed: i32,
    #[default]
    pub applied: i32,
    pub started_at: Timestamp,
    pub finished_at: Timestamp,

    #[belongs_to]
    pub user: BelongsTo<Option<User>>,
}

#[model]
pub struct Report {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    pub spec: Json<crate::reports::Spec>,
    pub creator_id: Uuid,
    #[default]
    pub shared: bool,
    #[default]
    pub pinned: bool,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "creator_id")]
    pub creator: BelongsTo<User>,
}

impl Report {
    pub fn is_live() -> Condition {
        Report::deleted_at.is_null()
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum Assignment {
    #[default]
    Fixed,
    RoundRobin,
}

#[model]
pub struct Form {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    pub token: String,
    pub title: String,
    pub intro: Option<String>,
    pub thanks: Option<String>,
    pub submit_label: Option<String>,
    pub consent_text: Option<String>,
    #[default]
    pub creates_deal: bool,
    pub pipeline_stage_id: Option<Uuid>,
    #[default]
    pub assignment: Assignment,
    pub owner_id: Option<Uuid>,
    pub team_id: Option<Uuid>,
    #[serde(skip)]
    pub last_assignee_id: Option<Uuid>,
    #[default]
    pub active: bool,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl Form {
    pub fn is_live() -> Condition {
        Form::deleted_at.is_null()
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum FormFieldKind {
    Name,
    Email,
    Phone,
    Company,
    Message,
    Custom,
}

impl FormFieldKind {
    pub const ALL: [FormFieldKind; 6] = [
        FormFieldKind::Name,
        FormFieldKind::Email,
        FormFieldKind::Phone,
        FormFieldKind::Company,
        FormFieldKind::Message,
        FormFieldKind::Custom,
    ];

    pub fn as_str(self) -> &'static str {
        match self {
            FormFieldKind::Name => "name",
            FormFieldKind::Email => "email",
            FormFieldKind::Phone => "phone",
            FormFieldKind::Company => "company",
            FormFieldKind::Message => "message",
            FormFieldKind::Custom => "custom",
        }
    }
}

#[model]
pub struct FormField {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub form_id: Uuid,
    #[default]
    pub position: i32,
    pub kind: FormFieldKind,
    pub custom_field_id: Option<Uuid>,
    pub label: String,
    pub placeholder: Option<String>,
    #[default]
    pub required: bool,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

#[derive(Clone, Debug, Serialize)]
pub struct StandardField {
    pub kind: FormFieldKind,
    pub label: &'static str,
    pub placeholder: &'static str,
    pub required: bool,
}

pub const STANDARD_FORM_FIELDS: [StandardField; 5] = [
    StandardField {
        kind: FormFieldKind::Name,
        label: "Your name",
        placeholder: "Full name",
        required: true,
    },
    StandardField {
        kind: FormFieldKind::Email,
        label: "Email",
        placeholder: "you@company.com",
        required: true,
    },
    StandardField {
        kind: FormFieldKind::Phone,
        label: "Phone",
        placeholder: "Best number to reach you",
        required: false,
    },
    StandardField {
        kind: FormFieldKind::Company,
        label: "Company",
        placeholder: "Company name",
        required: false,
    },
    StandardField {
        kind: FormFieldKind::Message,
        label: "What are you looking for?",
        placeholder: "Tell us what you need, and by when",
        required: false,
    },
];

#[model]
pub struct FormSubmission {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub form_id: Uuid,
    pub contact_id: Option<Uuid>,
    pub deal_id: Option<Uuid>,
    pub created_at: Timestamp,
}

#[model]
pub struct KnowledgeSource {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub title: String,
    pub kind: String,
    pub url: Option<String>,
    #[default]
    pub status: String,
    pub error: Option<String>,
    #[default]
    pub chunks: i32,
    #[default]
    pub refresh_days: i32,
    pub next_refresh_at: Option<Timestamp>,
    pub last_read_at: Option<Timestamp>,
    #[serde(skip)]
    pub content_hash: Option<String>,
    pub creator_id: Uuid,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "creator_id")]
    pub creator: BelongsTo<User>,
}

impl KnowledgeSource {
    pub fn is_live() -> Condition {
        KnowledgeSource::deleted_at.is_null()
    }
}

#[model]
pub struct KnowledgeChunk {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub source_id: Uuid,
    pub position: i32,
    pub content: String,
    pub created_at: Timestamp,
}
