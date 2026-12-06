use std::collections::{BTreeMap, HashMap, HashSet};

use laravel::db;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use laravel::str::{self, Uuid};
use laravel::validation::{InvalidInput, Valid, invalid};
use serde::{Deserialize, Serialize};

use crate::actions::leads::{self, Lead};
use crate::ai;
use crate::events::{self, Source};
use crate::http::handlers::{lookups, records};
use crate::models::{
    Assignment, CustomField, Entity, FieldKind, Form, FormField, FormFieldKind, FormSubmission, Role,
    STANDARD_FORM_FIELDS, User, Workspace,
};
use crate::notifications::{self, Kind, Notice};
use crate::tenancy::{self, Tenant};

const QUESTION_ENTITIES: [Entity; 3] = [Entity::Contact, Entity::Company, Entity::Deal];

#[derive(Deserialize)]
pub struct FormParams {
    form: Uuid,
}

#[derive(Deserialize)]
pub struct TokenParams {
    token: String,
}

#[derive(Serialize)]
pub struct FormView {
    #[serde(flatten)]
    form: Form,
    submissions: u64,
    fields: Vec<FormField>,
}

#[derive(Serialize)]
struct TeamChoice {
    id: Uuid,
    label: String,
}

pub async fn index(tenant: Tenant) -> laravel::Result<Page> {
    tenant.require_manager()?;
    let workspace_id = tenant.workspace_id;
    let (forms, questions, members, pipelines, teams, workspace) = tenant
        .scope(async || {
            let forms = Form::query()
                .filter(Form::workspace_id.eq(workspace_id) & Form::is_live())
                .order_by(Form::created_at)
                .get()
                .await?;
            let mut views = Vec::with_capacity(forms.len());
            for form in forms {
                let submissions = FormSubmission::query()
                    .filter(FormSubmission::workspace_id.eq(workspace_id) & FormSubmission::form_id.eq(form.id))
                    .count()
                    .await?;
                let fields = fields_of(workspace_id, form.id).await?;
                views.push(FormView {
                    form,
                    submissions,
                    fields,
                });
            }
            let mut questions = BTreeMap::new();
            for entity in QUESTION_ENTITIES {
                questions.insert(entity.as_str(), records::active_fields(&tenant, entity, None).await?);
            }
            let members = lookups::members(&tenant).await?;
            let pipelines = lookups::pipelines(&tenant).await?;
            let teams = db::query!(
                "SELECT id, name FROM teams WHERE workspace_id = {workspace_id} AND deleted_at IS NULL ORDER BY name"
            )
            .select_as::<(Uuid, String)>()
            .await?
            .into_iter()
            .map(|(id, label)| TeamChoice { id, label })
            .collect::<Vec<_>>();
            let workspace = Workspace::find_or_fail(workspace_id).await?;
            Ok((views, questions, members, pipelines, teams, workspace))
        })
        .await?;
    let ai_ready = ai::ready(workspace_id).await.is_ok();

    Ok(inertia::render(
        "settings/Forms",
        props! {
            forms,
            questions,
            standard => STANDARD_FORM_FIELDS,
            members,
            pipelines,
            teams,
            base_url => laravel::config().app.url.trim_end_matches('/'),
            ideal_customer => workspace.ideal_customer,
            ai_ready,
        },
    ))
}

#[laravel::input]
#[validate(authenticated)]
pub struct FormInput {
    #[validate(required, max_length(128))]
    pub name: String,
    #[validate(required, max_length(128))]
    pub title: String,
    #[validate(max_length(1024))]
    pub intro: Option<String>,
    #[validate(max_length(512))]
    pub thanks: Option<String>,
    #[validate(max_length(64))]
    pub submit_label: Option<String>,
    #[serde(default)]
    pub fields: Vec<FieldInput>,
    #[validate(max_length(512))]
    pub consent_text: Option<String>,
    #[serde(default)]
    pub creates_deal: bool,
    #[validate(required_if_accepted(creates_deal))]
    pub pipeline_stage_id: Option<Uuid>,
    #[validate(required)]
    pub assignment: Assignment,
    #[validate(required_if(assignment, "fixed"))]
    pub owner_id: Option<Uuid>,
    pub team_id: Option<Uuid>,
    #[serde(default)]
    pub active: bool,
}

#[laravel::input]
#[derive(Clone, Serialize)]
pub struct FieldInput {
    pub kind: FormFieldKind,
    pub custom_field_id: Option<Uuid>,
    pub new_field: Option<NewFieldInput>,
    #[serde(default)]
    pub label: String,
    pub placeholder: Option<String>,
    #[serde(default)]
    pub required: bool,
}

#[laravel::input]
#[derive(Clone, Serialize)]
pub struct NewFieldInput {
    pub entity: Entity,
    #[serde(default)]
    pub label: String,
    pub kind: FieldKind,
    #[serde(default)]
    pub options: Vec<String>,
}

pub async fn store(tenant: Tenant, Valid(form): Valid<FormInput>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let name = form.name.clone();
    create_form(&tenant, form).await?;
    inertia::flash(
        "toast",
        format!("{name} is ready. Share its link or paste the embed code into your site."),
    )?;
    Ok(Redirect::back())
}

pub async fn create_form(tenant: &Tenant, mut form: FormInput) -> laravel::Result<Form> {
    check_fields(&form)?;
    tenant.scope(async || check_references(tenant, &form).await).await?;
    prepare_fields(tenant, &mut form).await?;

    tenant
        .scope(async || {
            let mut created = create!(Form {
                workspace_id: tenant.workspace_id,
                name: form.name.trim(),
                title: form.title.trim(),
                token: str::random(24),
            })
            .await?;
            apply(&mut created, &form).await?;
            save_fields(tenant, &created, &form).await?;
            Ok(created)
        })
        .await
}

pub async fn update(
    tenant: Tenant,
    Params(params): Params<FormParams>,
    Valid(mut form): Valid<FormInput>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    check_fields(&form)?;
    tenant.scope(async || check_references(&tenant, &form).await).await?;
    prepare_fields(&tenant, &mut form).await?;

    tenant
        .scope(async || {
            let mut found = find(&tenant, params.form).await?;
            apply(&mut found, &form).await?;
            save_fields(&tenant, &found, &form).await
        })
        .await?;

    inertia::flash("toast", "Form saved.")?;
    Ok(Redirect::back())
}

pub async fn destroy(tenant: Tenant, Params(params): Params<FormParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            let mut found = find(&tenant, params.form).await?;
            update!(found {
                deleted_at: Some(laravel::now()),
                active: false,
            })
            .await
        })
        .await?;

    inertia::flash("toast", "Form removed. Its link stops working.")?;
    Ok(Redirect::back())
}

#[derive(Serialize)]
pub struct PublicForm {
    title: String,
    intro: Option<String>,
    submit_label: String,
    fields: Vec<PublicField>,
    consent_text: Option<String>,
    workspace: String,
    token: String,
    brand: crate::models::Brand,
}

#[derive(Serialize)]
pub struct PublicField {
    id: Uuid,
    kind: FormFieldKind,
    input: Option<FieldKind>,
    label: String,
    placeholder: Option<String>,
    required: bool,
    options: Vec<OptionChoice>,
}

#[derive(Serialize)]
struct OptionChoice {
    id: Uuid,
    label: String,
}

struct Question {
    field: FormField,
    custom: Option<CustomField>,
}

fn standard_input(kind: FormFieldKind) -> Option<FieldKind> {
    match kind {
        FormFieldKind::Name | FormFieldKind::Company => Some(FieldKind::Text),
        FormFieldKind::Email => Some(FieldKind::Email),
        FormFieldKind::Phone => Some(FieldKind::Phone),
        FormFieldKind::Message => Some(FieldKind::LongText),
        FormFieldKind::Custom => None,
    }
}

async fn askable_fields(tenant: &Tenant) -> laravel::Result<HashMap<Uuid, CustomField>> {
    let mut known = HashMap::new();
    for entity in QUESTION_ENTITIES {
        for field in records::active_fields(tenant, entity, None).await? {
            known.insert(field.id, field);
        }
    }
    Ok(known)
}

async fn questions_of(tenant: &Tenant, form: &Form) -> laravel::Result<Vec<Question>> {
    let fields = fields_of(form.workspace_id, form.id).await?;
    let mut custom = askable_fields(tenant).await?;

    let mut questions = Vec::with_capacity(fields.len());
    for field in fields {
        if field.kind != FormFieldKind::Custom {
            questions.push(Question { field, custom: None });
            continue;
        }
        let Some(definition) = field.custom_field_id.and_then(|id| custom.remove(&id)) else {
            continue;
        };
        if definition.entity == Entity::Deal && !form.creates_deal {
            continue;
        }
        questions.push(Question {
            field,
            custom: Some(definition),
        });
    }
    Ok(questions)
}

fn public_fields(questions: &[Question]) -> Vec<PublicField> {
    questions
        .iter()
        .map(|question| {
            let (input, options) = match &question.custom {
                Some(custom) => (
                    Some(custom.kind),
                    custom
                        .options
                        .iter()
                        .map(|option| OptionChoice {
                            id: option.id,
                            label: option.label.clone(),
                        })
                        .collect(),
                ),
                None => (standard_input(question.field.kind), Vec::new()),
            };
            PublicField {
                id: question.field.id,
                kind: question.field.kind,
                input,
                label: question.field.label.clone(),
                placeholder: question.field.placeholder.clone(),
                required: question.field.required,
                options,
            }
        })
        .collect()
}

fn public_tenant(workspace: &Workspace, user_id: Uuid) -> Tenant {
    Tenant {
        workspace_id: workspace.id,
        slug: workspace.slug.clone(),
        name: workspace.name.clone(),
        currency: workspace.currency.clone(),
        timezone: workspace.timezone.clone(),
        user_id,
        role: Role::Member,
        visibility: workspace.member_visibility,
        partners: workspace.partners_enabled,
    }
}

#[laravel::query]
pub struct Embedding {
    embed: Option<String>,
}

pub async fn show(Params(params): Params<TokenParams>, Query(embedding): Query<Embedding>) -> laravel::Result<Page> {
    let (form, workspace) = by_token(&params.token).await?;
    let tenant = public_tenant(&workspace, Uuid::nil());
    let questions = tenancy::run(form.workspace_id, async || questions_of(&tenant, &form).await).await?;

    let shown = PublicForm {
        title: form.title.clone(),
        intro: form.intro.clone(),
        submit_label: submit_label(&form),
        fields: public_fields(&questions),
        consent_text: form.consent_text.clone(),
        workspace: workspace.name.clone(),
        token: form.token.clone(),
        brand: workspace.brand(),
    };
    Ok(inertia::render(
        "forms/Public",
        props! { form => shown, embedded => embedding.embed.as_deref() == Some("1") },
    ))
}

fn submit_label(form: &Form) -> String {
    form.submit_label
        .as_deref()
        .map(str::trim)
        .filter(|label| !label.is_empty())
        .unwrap_or("Send message")
        .to_owned()
}

#[laravel::input]
#[validate(anyone)]
pub struct Submission {
    #[serde(default)]
    #[validate(required.message("Please tell us your name."), max_length(256))]
    pub name: String,
    #[serde(default)]
    #[validate(
        required.message("Please add your email."),
        email.message("Enter an email like name@company.com."),
        max_length(256)
    )]
    pub email: String,
    #[serde(default)]
    #[validate(max_length(32))]
    pub phone: String,
    #[serde(default)]
    #[validate(max_length(256))]
    pub company: String,
    #[serde(default)]
    #[validate(max_length(5000))]
    pub message: String,
    #[serde(default)]
    pub answers: HashMap<String, Vec<String>>,
    #[serde(default)]
    pub consented: bool,
    #[serde(default)]
    #[validate(max_length(2048))]
    pub page_url: String,
    #[serde(default)]
    pub website: String,
}

pub async fn submit(Params(params): Params<TokenParams>, request: Request) -> laravel::Result<Response> {
    let limit = Limit::per_minute(10);
    let key = format!("forms:{}:{}", params.token, request.ip());
    rate_limit::check(&key, limit).await??;
    rate_limit::hit(&key, limit).await?;

    let (mut form, workspace) = by_token(&params.token).await?;
    let wants_json = request.header("X-Inertia").is_none()
        && request
            .header("Accept")
            .is_some_and(|accept| accept.contains("application/json"));
    let submitted: Submission = request.validate().await?;
    let thanks = form
        .thanks
        .clone()
        .filter(|thanks| !thanks.is_empty())
        .unwrap_or_else(|| "Thanks. We will be in touch soon.".to_owned());
    if !submitted.website.is_empty() {
        return respond(wants_json, thanks);
    }

    let tenant = public_tenant(&workspace, Uuid::nil());
    let questions = tenancy::run(form.workspace_id, async || questions_of(&tenant, &form).await).await?;

    let mut lead = Lead {
        name: submitted.name.clone(),
        email: submitted.email.clone(),
        page_url: submitted.page_url.clone(),
        consented: submitted.consented && form.consent_text.is_some(),
        ..Lead::default()
    };
    let mut answers: HashMap<Entity, BTreeMap<String, Vec<String>>> = HashMap::new();
    let mut problems = InvalidInput::new();
    for question in &questions {
        let field = &question.field;
        let value = match field.kind {
            FormFieldKind::Phone => &submitted.phone,
            FormFieldKind::Company => &submitted.company,
            FormFieldKind::Message => &submitted.message,
            FormFieldKind::Custom => {
                let Some(custom) = &question.custom else {
                    continue;
                };
                let key = field.id.to_string();
                let mut values = submitted.answers.get(&key).cloned().unwrap_or_default();
                values.truncate(20);
                if !values.iter().any(|value| !value.trim().is_empty()) {
                    if field.required {
                        problems.add(format!("answers.{key}"), "Please fill this in.");
                    }
                    continue;
                }
                if let Err(message) = records::check_value(&tenant, custom, &values) {
                    problems.add(format!("answers.{key}"), message);
                    continue;
                }
                lead.details
                    .push(format!("{}: {}", field.label, answer_text(custom, &values).join(", ")));
                answers
                    .entry(custom.entity)
                    .or_default()
                    .insert(custom.id.to_string(), values);
                continue;
            }
            FormFieldKind::Name | FormFieldKind::Email => continue,
        };
        if field.required && value.trim().is_empty() {
            problems.add(field.kind.as_str(), "Please fill this in.");
        }
        match field.kind {
            FormFieldKind::Phone => lead.phone = value.clone(),
            FormFieldKind::Company => lead.company = value.clone(),
            _ => lead.message = value.clone(),
        }
    }
    if !problems.is_empty() {
        return Err(problems.into());
    }

    let intake = tenancy::run(workspace.id, async || {
        let intake = leads::take_lead(&mut form, &lead).await?;
        let owner = public_tenant(&workspace, intake.assignee_id);
        let mut targets = HashMap::from([(Entity::Contact, Some(intake.contact.id))]);
        targets.insert(Entity::Company, intake.contact.company_id);
        targets.insert(Entity::Deal, intake.deal.as_ref().map(|deal| deal.id));
        events::as_actor(None, Source::Public, async || {
            for (entity, values) in &answers {
                if let Some(Some(id)) = targets.get(entity) {
                    records::save_values(&owner, *entity, *id, values).await?;
                }
            }
            Ok(())
        })
        .await?;
        Ok(intake)
    })
    .await?;

    if let Some(assignee) = User::find(intake.assignee_id).await? {
        let path = match &intake.deal {
            Some(deal) => format!("/deals/{}", deal.id),
            None => format!("/contacts/{}", intake.contact.id),
        };
        let mut body = format!("{} <{}>", submitted.name, submitted.email);
        if !lead.company.is_empty() {
            body.push_str(&format!(", {}", lead.company));
        }
        if !lead.message.is_empty() {
            body.push_str(&format!(": {}", lead.message));
        }
        let notice = Notice::new(format!("New lead from {}", form.name), body, &path);
        notifications::settle(notifications::deliver(&workspace, &assignee, Kind::LeadReceived, notice).await);
    }

    respond(wants_json, thanks)
}

fn answer_text(field: &CustomField, values: &[String]) -> Vec<String> {
    values
        .iter()
        .map(|value| value.trim())
        .filter(|value| !value.is_empty())
        .map(|value| {
            let mut label = field
                .options
                .iter()
                .find(|option| option.id.to_string() == value)
                .map_or_else(|| value.to_owned(), |option| option.label.clone());
            if field.kind == FieldKind::Boolean {
                label = if label == "1" || label == "true" { "Yes" } else { "No" }.to_owned();
            }
            label
        })
        .collect()
}

fn respond(wants_json: bool, thanks: String) -> laravel::Result<Response> {
    if wants_json {
        return Ok(Json(serde_json::json!({ "message": thanks })).into_response());
    }
    inertia::flash("thanks", thanks)?;
    Ok(Redirect::back().into_response())
}

async fn by_token(token: &str) -> laravel::Result<(Form, Workspace)> {
    let form = tenancy::by_token_hash(token, async || {
        Form::query()
            .filter(Form::token.eq(token) & Form::is_live() & Form::active.eq(true))
            .first_or_fail()
            .await
    })
    .await?;
    let workspace = Workspace::find_or_fail(form.workspace_id).await?;
    if !workspace.is_available() {
        laravel::abort!(404);
    }
    Ok((form, workspace))
}

async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Form> {
    Form::query()
        .filter(Form::workspace_id.eq(tenant.workspace_id) & Form::id.eq(id) & Form::is_live())
        .first_or_fail()
        .await
}

async fn check_references(tenant: &Tenant, form: &FormInput) -> laravel::Result<()> {
    let workspace_id = tenant.workspace_id;
    lookups::ensure_member(tenant, form.owner_id, "owner_id").await?;
    if let Some(team_id) = form.team_id {
        let known = db::query!(
            "SELECT EXISTS (SELECT 1 FROM teams WHERE workspace_id = {workspace_id} AND id = {team_id} AND deleted_at IS NULL)"
        )
        .scalar::<bool>()
        .await?
        .unwrap_or(false);
        if !known {
            invalid!(team_id => "That team is not in this workspace.");
        }
    }
    if form.creates_deal
        && let Some(stage_id) = form.pipeline_stage_id
    {
        let known = db::query!(
            "SELECT EXISTS (SELECT 1 FROM pipeline_stages WHERE workspace_id = {workspace_id} AND id = {stage_id} AND archived_at IS NULL)"
        )
        .scalar::<bool>()
        .await?
        .unwrap_or(false);
        if !known {
            invalid!(pipeline_stage_id => "Pick a stage in this workspace.");
        }
    }
    Ok(())
}

async fn apply(found: &mut Form, form: &FormInput) -> laravel::Result<()> {
    let stage_id = if form.creates_deal {
        form.pipeline_stage_id
    } else {
        None
    };
    update!(found {
        name: form.name.trim(),
        title: form.title.trim(),
        intro: form.intro.clone(),
        thanks: form.thanks.clone(),
        submit_label: form.submit_label.clone(),
        consent_text: form.consent_text.clone(),
        creates_deal: form.creates_deal,
        pipeline_stage_id: stage_id,
        assignment: form.assignment,
        owner_id: form.owner_id,
        team_id: form.team_id,
        active: form.active,
    })
    .await
}

async fn fields_of(workspace_id: Uuid, form_id: Uuid) -> laravel::Result<Vec<FormField>> {
    FormField::query()
        .filter(FormField::workspace_id.eq(workspace_id) & FormField::form_id.eq(form_id))
        .order_by(FormField::position)
        .order_by(FormField::id)
        .get()
        .await
}

async fn save_fields(tenant: &Tenant, form: &Form, input: &FormInput) -> laravel::Result<()> {
    let (workspace_id, form_id) = (tenant.workspace_id, form.id);
    if input.fields.is_empty() {
        db::query!("DELETE FROM form_fields WHERE workspace_id = {workspace_id} AND form_id = {form_id}")
            .statement()
            .await?;
        return leads::default_form_fields(workspace_id, form_id).await;
    }
    if input.fields.len() > 30 {
        invalid!(fields => "A form can ask at most 30 questions.");
    }

    let custom = askable_fields(tenant).await?;
    let mut seen = HashSet::new();
    let mut rows = Vec::with_capacity(input.fields.len());
    for field in &input.fields {
        let label = field.label.trim();
        if label.is_empty() || label.chars().count() > 128 {
            invalid!(fields => "Every question needs a label of up to 128 characters.");
        }
        if field
            .placeholder
            .as_deref()
            .is_some_and(|text| text.chars().count() > 256)
        {
            invalid!(fields => "Keep placeholders under 256 characters.");
        }
        let mut key = field.kind.as_str().to_owned();
        let mut custom_id = None;
        if field.kind == FormFieldKind::Custom {
            let Some(id) = field.custom_field_id else {
                invalid!(fields => "Pick the field each question fills.");
            };
            let Some(definition) = custom.get(&id) else {
                invalid!(fields => "One of the questions uses a field that is no longer in use.");
            };
            if definition.entity == Entity::Deal && !input.creates_deal {
                invalid!(fields => format!("\"{label}\" fills a deal field, so the form has to create a deal."));
            }
            key = definition.id.to_string();
            custom_id = Some(definition.id);
        }
        if !seen.insert(key) {
            invalid!(fields => format!("\"{label}\" is on the form twice."));
        }
        let placeholder = field
            .placeholder
            .as_deref()
            .map(str::trim)
            .filter(|text| !text.is_empty())
            .map(str::to_owned);
        let required = field.required || matches!(field.kind, FormFieldKind::Name | FormFieldKind::Email);
        rows.push((field.kind, custom_id, label.to_owned(), placeholder, required));
    }
    if !seen.contains("name") || !seen.contains("email") {
        invalid!(fields => "Every form asks for a name and an email, so leads can be reached.");
    }

    db::query!("DELETE FROM form_fields WHERE workspace_id = {workspace_id} AND form_id = {form_id}")
        .statement()
        .await?;
    for (position, (kind, custom_field_id, label, placeholder, required)) in rows.into_iter().enumerate() {
        create!(FormField {
            workspace_id,
            form_id,
            position: i32::try_from(position).unwrap_or(i32::MAX),
            kind,
            custom_field_id,
            label,
            placeholder,
            required,
        })
        .await?;
    }
    Ok(())
}

fn clean_choices(options: &[String]) -> Vec<String> {
    let mut cleaned: Vec<String> = Vec::new();
    for option in options {
        let option = tidy(option, 64);
        if option.is_empty() || cleaned.iter().any(|seen| seen.eq_ignore_ascii_case(&option)) {
            continue;
        }
        cleaned.push(option);
    }
    cleaned.truncate(12);
    cleaned
}

pub fn tidy(text: &str, limit: usize) -> String {
    let plain = text
        .replace('—', " - ")
        .replace('–', "-")
        .replace(['‘', '’'], "'")
        .replace(['“', '”'], "\"")
        .replace('…', "...");
    let joined = plain.split_whitespace().collect::<Vec<_>>().join(" ");
    if joined.chars().count() > limit {
        return joined.chars().take(limit).collect::<String>().trim().to_owned();
    }
    joined
}

async fn prepare_fields(tenant: &Tenant, input: &mut FormInput) -> laravel::Result<()> {
    let mut fresh = 0;
    for field in &input.fields {
        let (FormFieldKind::Custom, Some(definition)) = (field.kind, &field.new_field) else {
            continue;
        };
        fresh += 1;
        let label = definition.label.trim();
        if fresh > 10 {
            invalid!(fields => "Add at most ten new fields at a time.");
        }
        if !QUESTION_ENTITIES.contains(&definition.entity) {
            invalid!(fields => "New fields belong on a contact, company or deal.");
        }
        if label.is_empty() || label.chars().count() > 128 {
            invalid!(fields => "Every new field needs a name of up to 128 characters.");
        }
        if definition.kind.has_options() && clean_choices(&definition.options).is_empty() {
            invalid!(fields => format!("\"{label}\" needs its choices."));
        }
        if definition.entity == Entity::Deal && !input.creates_deal {
            invalid!(fields => format!("\"{label}\" fills a deal field, so the form has to create a deal."));
        }
    }
    if fresh == 0 {
        return Ok(());
    }

    let mut known: Vec<CustomField> = tenant
        .scope(async || Ok(askable_fields(tenant).await?.into_values().collect()))
        .await?;
    for field in &mut input.fields {
        let (FormFieldKind::Custom, Some(definition)) = (field.kind, field.new_field.take()) else {
            continue;
        };
        let label = definition.label.trim().to_owned();
        let existing = known.iter().find(|existing| {
            existing.entity == definition.entity && existing.label.trim().eq_ignore_ascii_case(&label)
        });
        if let Some(existing) = existing {
            field.custom_field_id = Some(existing.id);
            continue;
        }
        let options = if definition.kind.has_options() {
            clean_choices(&definition.options)
        } else {
            Vec::new()
        };
        let created = records::create_field(
            tenant,
            records::NewField {
                entity: definition.entity,
                object_type_id: None,
                label,
                kind: definition.kind,
                options,
            },
        )
        .await?;
        field.custom_field_id = Some(created.id);
        known.push(created);
    }
    Ok(())
}

fn check_fields(form: &FormInput) -> laravel::Result<()> {
    if form.fields.is_empty() {
        return Ok(());
    }
    let mut has = HashSet::new();
    for field in &form.fields {
        let label = field.label.trim();
        if label.is_empty() || label.chars().count() > 128 {
            invalid!(fields => "Every question needs a label of up to 128 characters.");
        }
        if field
            .placeholder
            .as_deref()
            .is_some_and(|text| text.chars().count() > 256)
        {
            invalid!(fields => "Keep placeholders under 256 characters.");
        }
        if field.kind != FormFieldKind::Custom && has.contains(&field.kind) {
            invalid!(fields => format!("\"{label}\" is on the form twice."));
        }
        if field.kind == FormFieldKind::Custom && field.custom_field_id.is_none() && field.new_field.is_none() {
            invalid!(fields => "Pick the field each question fills.");
        }
        has.insert(field.kind);
    }
    if !has.contains(&FormFieldKind::Name) || !has.contains(&FormFieldKind::Email) {
        invalid!(fields => "Every form asks for a name and an email, so leads can be reached.");
    }
    if form.fields.len() > 30 {
        invalid!(fields => "A form can ask at most 30 questions.");
    }
    Ok(())
}

pub fn public_link(form: &Form) -> String {
    format!("{}/f/{}", laravel::config().app.url.trim_end_matches('/'), form.token)
}

#[laravel::input]
#[validate(authenticated)]
pub struct PlanRequest {
    #[validate(required, max_length(2000))]
    description: String,
    form_id: Option<Uuid>,
}

pub async fn plan(tenant: Tenant, Valid(form): Valid<PlanRequest>) -> laravel::Result<Json<serde_json::Value>> {
    tenant.require_manager()?;
    let existing = match form.form_id {
        Some(id) => tenant
            .scope(async || Ok(find(&tenant, id).await.ok()))
            .await?
            .map(|f| f.name),
        None => None,
    };
    let draft = draft_form(&tenant, &form.description, existing.as_deref()).await?;
    Ok(Json(serde_json::json!({ "draft": {
        "name": draft.name, "title": draft.title, "intro": draft.intro.unwrap_or_default(),
        "thanks": draft.thanks.unwrap_or_default(), "submit_label": draft.submit_label.unwrap_or_default(),
        "consent_text": draft.consent_text.unwrap_or_default(), "creates_deal": draft.creates_deal,
        "pipeline_stage_id": draft.pipeline_stage_id, "fields": draft.fields,
    }})))
}

pub async fn create_from_description(tenant: &Tenant, description: &str) -> laravel::Result<serde_json::Value> {
    tenant.require_manager()?;
    if description.trim().is_empty() {
        invalid!(description => "Say who the form is for and what it should ask.");
    }
    let draft = draft_form(tenant, description, None).await?;
    let questions: Vec<_> = draft.fields.iter().map(|field| field.label.clone()).collect();
    let form = create_form(tenant, draft).await?;
    Ok(serde_json::json!({
        "id": form.id, "name": form.name, "title": form.title, "questions": questions,
        "live": false, "link": public_link(&form), "path": "/settings/forms",
        "note": "It is switched off. Review it and turn it on under Settings, Forms.",
    }))
}

async fn draft_form(tenant: &Tenant, description: &str, existing_name: Option<&str>) -> laravel::Result<FormInput> {
    let description: String = description.trim().chars().take(2000).collect();
    let plan = ai::plan_form(tenant, &description, existing_name)
        .await
        .map_err(|err| crate::agents::explain(&err))?;
    let existing = tenant
        .scope(async || {
            CustomField::query()
                .filter(CustomField::workspace_id.eq(tenant.workspace_id) & CustomField::is_active())
                .get()
                .await
        })
        .await?;
    let mut seen = HashSet::new();
    let mut fields = Vec::new();
    let optional = |word: &str, limit: usize| -> Option<String> {
        let word: String = word.trim().chars().take(limit).collect();
        (!word.is_empty()).then_some(word)
    };
    for question in plan.questions.into_iter().take(30) {
        let Some(label) = optional(&question.label, 128) else {
            continue;
        };
        let mut field = FieldInput {
            kind: FormFieldKind::Custom,
            custom_field_id: None,
            new_field: None,
            label: label.clone(),
            placeholder: optional(&question.placeholder, 256),
            required: question.required,
        };
        let key = if let Some(kind) = FormFieldKind::ALL
            .into_iter()
            .find(|kind| *kind != FormFieldKind::Custom && kind.as_str() == question.kind)
        {
            field.kind = kind;
            kind.as_str().to_owned()
        } else if let Some(found) = existing.iter().find(|existing| {
            QUESTION_ENTITIES.contains(&existing.entity) && existing.label.eq_ignore_ascii_case(&label)
        }) {
            field.custom_field_id = Some(found.id);
            found.id.to_string()
        } else {
            let Ok(kind) = serde_json::from_value::<FieldKind>(serde_json::Value::String(question.kind)) else {
                continue;
            };
            let options: Vec<_> = question
                .options
                .into_iter()
                .filter_map(|option| optional(&option, 128))
                .take(40)
                .collect();
            if kind.has_options() && options.len() < 2 {
                continue;
            }
            field.new_field = Some(NewFieldInput {
                entity: Entity::Contact,
                label: label.clone(),
                kind,
                options: if kind.has_options() { options } else { Vec::new() },
            });
            label.to_ascii_lowercase()
        };
        if seen.insert(key) {
            fields.push(field);
        }
    }
    for (index, standard) in STANDARD_FORM_FIELDS.iter().filter(|field| field.required).enumerate() {
        if let Some(field) = fields.iter_mut().find(|field| field.kind == standard.kind) {
            field.required = true;
        } else {
            fields.insert(
                index.min(fields.len()),
                FieldInput {
                    kind: standard.kind,
                    label: standard.label.to_owned(),
                    placeholder: Some(standard.placeholder.to_owned()),
                    required: true,
                    custom_field_id: None,
                    new_field: None,
                },
            );
        }
    }
    while fields.len() > 30 {
        let removable = fields
            .iter()
            .rposition(|field| !matches!(field.kind, FormFieldKind::Name | FormFieldKind::Email))
            .unwrap();
        fields.remove(removable);
    }
    Ok(FormInput {
        name: optional(&plan.name, 128).unwrap_or_else(|| "Web form".to_owned()),
        title: optional(&plan.heading, 128).unwrap_or_else(|| "Get in touch".to_owned()),
        intro: optional(&plan.intro, 1024),
        thanks: optional(&plan.thank_you, 512),
        submit_label: optional(&plan.submit_label, 64),
        fields,
        consent_text: None,
        creates_deal: false,
        pipeline_stage_id: None,
        assignment: Assignment::Fixed,
        owner_id: Some(tenant.user_id),
        team_id: None,
        active: false,
    })
}
