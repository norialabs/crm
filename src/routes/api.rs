use laravel::context;
use laravel::db;
use laravel::http::NoContent;
use laravel::http::middleware::Throttle;
use laravel::prelude::*;
use serde::{Deserialize, Serialize};

use crate::http::middleware::authenticate_api;
use crate::models::{
    Activity, ActivityKind, CallDirection, CallOutcome, Channel, Commission, CommissionStatus, Contact, CustomField,
    Deal, DealStatus, Entity, Message, Object, ObjectType, Partner, PartnerStatus, Quote, QuoteStatus, Tag,
    TokenAbility, User,
};
use crate::tenancy::Tenant;

#[laravel::input]
#[validate(anyone)]
struct ApiCompanyInput {
    #[validate(required, max_length(256))]
    name: String,
    #[validate(url, max_length(256))]
    website: Option<String>,
    #[transform(lowercase)]
    #[validate(email, max_length(256))]
    email: Option<String>,
    #[validate(max_length(16), regex(r"\A\+?[0-9 ]{6,16}\z"))]
    phone: Option<String>,
    #[validate(max_length(128))]
    city: Option<String>,
    #[transform(uppercase)]
    #[validate(regex(r"\A[A-Z]{2}\z"))]
    country: Option<String>,
    owner_id: Option<laravel::str::Uuid>,
    #[validate(max_length(10000))]
    notes: Option<String>,
    #[serde(default)]
    fields: std::collections::HashMap<String, Vec<String>>,
    #[serde(default)]
    tags: Option<Vec<String>>,
}

#[laravel::input]
#[validate(anyone)]
struct ApiDealStageInput {
    pipeline_stage_id: laravel::str::Uuid,
}

#[laravel::input]
#[validate(anyone)]
struct ApiDealOutcomeInput {
    #[validate(required, max_length(16))]
    outcome: String,
    #[validate(max_length(256))]
    lost_reason: Option<String>,
    #[validate(max_length(256))]
    won_reason: Option<String>,
}

impl From<ApiCompanyInput> for crate::http::handlers::accounts::companies::CompanyForm {
    fn from(input: ApiCompanyInput) -> Self {
        Self {
            name: input.name,
            website: input.website,
            email: input.email,
            phone: input.phone,
            city: input.city,
            country: input.country,
            owner_id: input.owner_id,
            notes: input.notes,
        }
    }
}

#[laravel::input]
#[validate(anyone)]
struct ApiContactInput {
    #[validate(required, max_length(128))]
    first_name: String,
    #[validate(max_length(128))]
    last_name: Option<String>,
    #[validate(max_length(128))]
    job_title: Option<String>,
    #[transform(lowercase)]
    #[validate(email, max_length(256))]
    email: Option<String>,
    #[validate(max_length(16), regex(r"\A\+?[0-9 ]{6,16}\z"))]
    phone: Option<String>,
    company_id: Option<laravel::str::Uuid>,
    partner_id: Option<laravel::str::Uuid>,
    owner_id: Option<laravel::str::Uuid>,
    #[validate(max_length(10000))]
    notes: Option<String>,
    #[serde(default)]
    fields: std::collections::HashMap<String, Vec<String>>,
    #[serde(default)]
    tags: Option<Vec<String>>,
}

impl From<ApiContactInput> for crate::http::handlers::accounts::contacts::ContactForm {
    fn from(input: ApiContactInput) -> Self {
        Self {
            first_name: input.first_name,
            last_name: input.last_name,
            job_title: input.job_title,
            email: input.email,
            phone: input.phone,
            company_id: input.company_id,
            partner_id: input.partner_id,
            owner_id: input.owner_id,
            notes: input.notes,
        }
    }
}

#[derive(Serialize)]
struct ApiWorkspace {
    id: laravel::str::Uuid,
    slug: String,
    name: String,
    currency: String,
    timezone: String,
}

#[derive(Serialize)]
struct ApiIdentity {
    workspace: ApiWorkspace,
    user: User,
    role: crate::models::Role,
    ability: crate::models::TokenAbility,
}

#[derive(Serialize)]
struct Data<T> {
    data: T,
}

#[laravel::query]
#[derive(Serialize)]
struct ContactPage {
    #[validate(max_length(128))]
    q: Option<String>,
    owner_id: Option<laravel::str::Uuid>,
    company_id: Option<laravel::str::Uuid>,
    tag_id: Option<laravel::str::Uuid>,
    updated_since: Option<laravel::time::Timestamp>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    #[validate(min_value(1), max_value(100))]
    per_page: Option<u64>,
}

#[derive(Serialize)]
struct ContactData {
    data: Contact,
    fields: Vec<crate::http::handlers::records::FieldEntry>,
    tags: Vec<Tag>,
}

#[laravel::query]
#[derive(Serialize)]
struct DealPage {
    #[validate(max_length(128))]
    q: Option<String>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    #[validate(min_value(1), max_value(100))]
    per_page: Option<u64>,
    status: Option<DealStatus>,
    owner_id: Option<laravel::str::Uuid>,
    pipeline_id: Option<laravel::str::Uuid>,
    company_id: Option<laravel::str::Uuid>,
    contact_id: Option<laravel::str::Uuid>,
    partner_id: Option<laravel::str::Uuid>,
    tag_id: Option<laravel::str::Uuid>,
    updated_since: Option<laravel::time::Timestamp>,
}

#[laravel::query]
#[derive(Serialize)]
struct ProductPage {
    #[validate(max_length(128))]
    q: Option<String>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    #[validate(min_value(1), max_value(100))]
    per_page: Option<u64>,
    #[default]
    include_archived: bool,
    updated_since: Option<laravel::time::Timestamp>,
}

#[laravel::query]
#[derive(Serialize)]
struct MessagePage {
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    #[validate(min_value(1), max_value(100))]
    per_page: Option<u64>,
    channel: Option<Channel>,
    direction: Option<String>,
    deal_id: Option<laravel::str::Uuid>,
    contact_id: Option<laravel::str::Uuid>,
    company_id: Option<laravel::str::Uuid>,
    partner_id: Option<laravel::str::Uuid>,
    updated_since: Option<laravel::time::Timestamp>,
}

#[laravel::input]
#[validate(anyone)]
struct ApiMessageInput {
    channel: Channel,
    #[validate(max_length(256))]
    to: Option<String>,
    #[validate(max_length(998))]
    subject: Option<String>,
    #[validate(required, max_length(50000))]
    body: String,
}

#[derive(Deserialize)]
struct RecordMessageParams {
    record: laravel::str::Uuid,
}

#[laravel::query]
#[derive(Serialize)]
struct ObjectTypePage {
    updated_since: Option<laravel::time::Timestamp>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    #[validate(min_value(1), max_value(100))]
    per_page: Option<u64>,
}

#[laravel::query]
#[derive(Serialize)]
struct ObjectPage {
    #[validate(max_length(128))]
    q: Option<String>,
    object_type_id: Option<laravel::str::Uuid>,
    updated_since: Option<laravel::time::Timestamp>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    #[validate(min_value(1), max_value(100))]
    per_page: Option<u64>,
}

#[laravel::input]
#[validate(anyone)]
struct ApiObjectInput {
    #[validate(required)]
    object_type_id: laravel::str::Uuid,
    #[validate(required, max_length(256))]
    name: String,
    owner_id: Option<laravel::str::Uuid>,
    company_id: Option<laravel::str::Uuid>,
    contact_id: Option<laravel::str::Uuid>,
    deal_id: Option<laravel::str::Uuid>,
    #[validate(max_length(20000))]
    notes: Option<String>,
    #[serde(default)]
    fields: std::collections::HashMap<String, Vec<String>>,
    #[serde(default)]
    tags: Option<Vec<String>>,
}

#[laravel::query]
#[derive(Serialize)]
struct QuotePage {
    deal_id: Option<laravel::str::Uuid>,
    status: Option<QuoteStatus>,
    updated_since: Option<laravel::time::Timestamp>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    #[validate(min_value(1), max_value(100))]
    per_page: Option<u64>,
}

#[laravel::input]
#[validate(anyone)]
struct ApiQuoteDetails {
    #[validate(required, max_length(256))]
    title: String,
    valid_until: laravel::time::civil::Date,
    #[validate(min_value(0), max_value(100))]
    tax_percent: Option<laravel::numeric::Decimal>,
    #[validate(min_value(0))]
    discount: Option<laravel::numeric::Decimal>,
    #[validate(max_length(10000))]
    notes: Option<String>,
    #[validate(max_length(20000))]
    terms: Option<String>,
}

#[laravel::input]
#[validate(anyone)]
struct ApiQuoteLine {
    product_id: Option<laravel::str::Uuid>,
    #[validate(max_length(256))]
    name: Option<String>,
    #[validate(max_length(5000))]
    description: Option<String>,
    #[validate(required, min_value(1), max_value(1000000))]
    quantity: i32,
    #[validate(min_value(0))]
    unit_price: Option<laravel::numeric::Decimal>,
    #[validate(min_value(0), max_value(100))]
    discount_percent: Option<laravel::numeric::Decimal>,
}

#[laravel::input]
#[validate(anyone)]
struct ApiQuoteSending {
    #[validate(email, max_length(256))]
    email: Option<String>,
    #[validate(max_length(5000))]
    message: Option<String>,
}

#[derive(Deserialize)]
struct QuoteParams {
    quote: laravel::str::Uuid,
}

#[derive(Deserialize)]
struct QuoteLineParams {
    quote: laravel::str::Uuid,
    line: laravel::str::Uuid,
}

#[derive(Serialize)]
struct QuoteData {
    data: Quote,
    reference: String,
}

#[laravel::query]
#[derive(Serialize)]
struct ActivityPage {
    deal_id: Option<laravel::str::Uuid>,
    company_id: Option<laravel::str::Uuid>,
    contact_id: Option<laravel::str::Uuid>,
    partner_id: Option<laravel::str::Uuid>,
    owner_id: Option<laravel::str::Uuid>,
    open: Option<bool>,
    updated_since: Option<laravel::time::Timestamp>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    #[validate(min_value(1), max_value(100))]
    per_page: Option<u64>,
}

#[laravel::input]
#[validate(anyone)]
struct ApiActivityInput {
    kind: ActivityKind,
    #[validate(required, max_length(256))]
    subject: String,
    #[validate(max_length(20000))]
    body: Option<String>,
    due_at: Option<laravel::time::civil::DateTime>,
    ends_at: Option<laravel::time::civil::DateTime>,
    #[serde(default)]
    invite_contact: bool,
    call_direction: Option<CallDirection>,
    call_outcome: Option<CallOutcome>,
    call_minutes: laravel::validation::Sometimes<Option<i32>>,
    assignee_id: Option<laravel::str::Uuid>,
    deal_id: Option<laravel::str::Uuid>,
    company_id: Option<laravel::str::Uuid>,
    contact_id: Option<laravel::str::Uuid>,
    object_id: Option<laravel::str::Uuid>,
    partner_id: Option<laravel::str::Uuid>,
    #[serde(default)]
    done: bool,
}

#[derive(Deserialize)]
struct ActivityParams {
    activity: laravel::str::Uuid,
}

#[laravel::query]
#[derive(Serialize)]
struct CommissionPage {
    status: Option<CommissionStatus>,
    partner_id: Option<laravel::str::Uuid>,
    deal_id: Option<laravel::str::Uuid>,
    updated_since: Option<laravel::time::Timestamp>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    #[validate(min_value(1), max_value(100))]
    per_page: Option<u64>,
}

#[laravel::input]
#[validate(anyone)]
struct ApiCommissionInput {
    status: CommissionStatus,
    #[validate(max_length(128))]
    reference: Option<String>,
}

#[derive(Deserialize)]
struct CommissionParams {
    commission: laravel::str::Uuid,
}

#[laravel::query]
#[derive(Serialize)]
struct PartnerPage {
    #[validate(max_length(128))]
    q: Option<String>,
    status: Option<PartnerStatus>,
    tag_id: Option<laravel::str::Uuid>,
    updated_since: Option<laravel::time::Timestamp>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    #[validate(min_value(1), max_value(100))]
    per_page: Option<u64>,
}

#[derive(Deserialize)]
struct PartnerParams {
    partner: laravel::str::Uuid,
}

#[derive(Serialize)]
struct PartnerData {
    data: Partner,
    fields: Vec<crate::http::handlers::records::FieldEntry>,
    tags: Vec<Tag>,
}

#[derive(Deserialize)]
struct ObjectParams {
    object: laravel::str::Uuid,
}

#[derive(Deserialize)]
struct RecordParams {
    record: laravel::str::Uuid,
}

#[derive(Serialize)]
struct DealData {
    data: Deal,
    fields: Vec<crate::http::handlers::records::FieldEntry>,
    tags: Vec<Tag>,
}

#[derive(Serialize)]
struct CompanyData {
    data: crate::models::Company,
    fields: Vec<crate::http::handlers::records::FieldEntry>,
    tags: Vec<Tag>,
}

#[derive(Serialize)]
struct ObjectData {
    data: Object,
    fields: Vec<crate::http::handlers::records::FieldEntry>,
    tags: Vec<Tag>,
}

pub fn routes(route: &mut Router) {
    route
        .prefix("/v1")
        .middleware(authenticate_api)
        .middleware(Throttle::per_minute(600))
        .group(|route| {
            route.get("/me", me);
            route.get("/pipelines", pipelines);
            route.get("/members", members);
            route.get("/fields", fields);
            route.get("/search", search);
            route.get("/tags", tags);
            route.get("/record-types", object_types);
            route.get("/records", objects);
            route.post("/records", create_object);
            route.get("/records/{object}", show_object);
            route.patch("/records/{object}", update_object);
            route.delete("/records/{object}", delete_object);
            route.post("/records/{record}/restoration", restore_object);
            route.post("/deals/{record}/restoration", restore_deal);
            route.post("/companies/{record}/restoration", restore_company);
            route.post("/contacts/{record}/restoration", restore_contact);
            route.post("/partners/{record}/restoration", restore_partner);
            route.get("/messages", list_messages);
            route.get("/quotes", list_quotes);
            route.post("/deals/{deal}/quotes", create_quote);
            route.get("/quotes/{quote}", show_quote);
            route.patch("/quotes/{quote}", update_quote);
            route.delete("/quotes/{quote}", delete_quote);
            route.post("/quotes/{quote}/lines", create_quote_line);
            route.patch("/quotes/{quote}/lines/{line}", update_quote_line);
            route.delete("/quotes/{quote}/lines/{line}", delete_quote_line);
            route.post("/quotes/{quote}/sending", send_quote);
            route.post("/quotes/{quote}/revision", revise_quote);
            route.get("/timeline", list_activities);
            route.post("/timeline", create_activity);
            route.get("/timeline/{activity}", show_activity);
            route.patch("/timeline/{activity}", update_activity);
            route.delete("/timeline/{activity}", delete_activity);
            route.post("/timeline/{activity}/completion", complete_activity);
            route.post("/timeline/{record}/restoration", restore_activity);
            route.get("/commissions", list_commissions);
            route.patch("/commissions/{commission}", update_commission);
            route.get("/partners", list_partners);
            route.post("/partners", create_partner);
            route.get("/partners/{partner}", show_partner);
            route.patch("/partners/{partner}", update_partner);
            route.delete("/partners/{partner}", delete_partner);
            route.post("/contacts/{record}/messages", send_contact_message);
            route.post("/companies/{record}/messages", send_company_message);
            route.post("/deals/{record}/messages", send_deal_message);
            route.post("/partners/{record}/messages", send_partner_message);
            route.get("/deals", deals);
            route.post("/deals", create_deal);
            route.get("/deals/{deal}", show_deal);
            route.patch("/deals/{deal}", update_deal);
            route.post("/deals/{deal}/stage", move_deal);
            route.post("/deals/{deal}/outcome", close_deal);
            route.get("/deals/{deal}/products", deal_products);
            route.post("/deals/{deal}/products", add_deal_product);
            route.patch("/deals/{deal}/products/{line}", update_deal_product);
            route.delete("/deals/{deal}/products/{line}", delete_deal_product);
            route.delete("/deals/{deal}", delete_deal);
            route.get("/companies", companies);
            route.post("/companies", create_company);
            route.get("/companies/{company}", show_company);
            route.patch("/companies/{company}", update_company);
            route.delete("/companies/{company}", delete_company);
            route.get("/products", products);
            route.post("/products", create_product);
            route.get("/products/{product}", show_product);
            route.patch("/products/{product}", update_product);
            route.delete("/products/{product}", delete_product);
            route.get("/contacts", contacts);
            route.post("/contacts", create_contact);
            route.get("/contacts/{contact}", show_contact);
            route.patch("/contacts/{contact}", update_contact);
            route.delete("/contacts/{contact}", delete_contact);
        });
}

async fn me(tenant: Tenant) -> laravel::Result<Json<ApiIdentity>> {
    let ability = context::get_hidden::<TokenAbility>("api_ability").ok_or_else(|| laravel::abort(401))?;
    let user = User::find_or_fail(tenant.user_id).await?;
    Ok(Json(ApiIdentity {
        workspace: ApiWorkspace {
            id: tenant.workspace_id,
            slug: tenant.slug,
            name: tenant.name,
            currency: tenant.currency,
            timezone: tenant.timezone,
        },
        user,
        role: tenant.role,
        ability,
    }))
}

async fn pipelines(tenant: Tenant) -> laravel::Result<Json<Data<Vec<crate::http::handlers::lookups::PipelineChoice>>>> {
    let rows = tenant
        .scope(async || crate::http::handlers::lookups::pipelines(&tenant).await)
        .await?;
    Ok(Json(Data { data: rows }))
}

async fn members(tenant: Tenant) -> laravel::Result<Json<Data<Vec<crate::http::handlers::lookups::Choice>>>> {
    let rows = tenant
        .scope(async || crate::http::handlers::lookups::members(&tenant).await)
        .await?;
    Ok(Json(Data { data: rows }))
}

async fn fields(tenant: Tenant) -> laravel::Result<Json<Data<Vec<CustomField>>>> {
    let rows = tenant
        .scope(async || {
            let mut rows = Vec::new();
            for entity in Entity::LINKABLE.into_iter().filter(|entity| tenant.offers(*entity)) {
                rows.extend(crate::http::handlers::records::active_fields(&tenant, entity, None).await?);
            }
            Ok(rows)
        })
        .await?;
    Ok(Json(Data { data: rows }))
}

async fn search(
    tenant: Tenant,
    query: Query<crate::http::handlers::records::SearchQuery>,
) -> laravel::Result<Json<serde_json::Value>> {
    crate::http::handlers::records::search(tenant, query).await
}

async fn tags(tenant: Tenant) -> laravel::Result<Json<Data<Vec<Tag>>>> {
    let rows = tenant
        .scope(async || crate::http::handlers::records::tags(&tenant).await)
        .await?;
    Ok(Json(Data { data: rows }))
}

async fn object_types(tenant: Tenant, Query(filters): Query<ObjectTypePage>) -> laravel::Result<Response> {
    let rows = tenant
        .scope(async || {
            ObjectType::query()
                .filter(ObjectType::workspace_id.eq(tenant.workspace_id) & ObjectType::is_active())
                .filter(filters.updated_since.map(|since| ObjectType::updated_at.gt(since)))
                .order_by(ObjectType::position)
                .order_by(ObjectType::id)
                .paginate(filters.per_page.unwrap_or(50).min(100))
                .await
                .map(|page| page.appends(&filters))
        })
        .await?;
    Ok(Json(rows).into_response())
}

async fn objects(tenant: Tenant, Query(filters): Query<ObjectPage>) -> laravel::Result<Response> {
    let rows = tenant
        .scope(async || {
            Object::query()
                .with((
                    Object::r#type,
                    Object::owner,
                    Object::company,
                    Object::contact,
                    Object::deal,
                ))
                .filter(Object::workspace_id.eq(tenant.workspace_id) & Object::is_live())
                .filter(filters.updated_since.map(|since| Object::updated_at.gt(since)))
                .filter(filters.object_type_id.map(|id| Object::object_type_id.eq(id)))
                .filter(db::all(crate::http::handlers::lookups::matching_every_word(
                    filters.q.as_deref(),
                    &["objects.name", "objects.notes"],
                )))
                .order_by(Object::updated_at.desc())
                .order_by(Object::id.desc())
                .paginate(filters.per_page.unwrap_or(50).min(100))
                .await
                .map(|page| page.appends(&filters))
        })
        .await?;
    Ok(Json(rows).into_response())
}

async fn show_object(tenant: Tenant, Params(params): Params<ObjectParams>) -> laravel::Result<Json<ObjectData>> {
    let (object, extras) = tenant
        .scope(async || {
            let object = crate::http::handlers::objects::find(&tenant, params.object).await?;
            let extras = crate::http::handlers::records::load(&tenant, Entity::Object, object.id).await?;
            Ok((object, extras))
        })
        .await?;
    Ok(Json(ObjectData {
        data: object,
        fields: extras.fields,
        tags: extras.tags,
    }))
}

async fn create_object(tenant: Tenant, Valid(form): Valid<ApiObjectInput>) -> laravel::Result<Response> {
    let fields = form.fields.clone();
    let tags = form.tags.clone();
    let object_form = crate::http::handlers::objects::ObjectForm {
        object_type_id: form.object_type_id,
        name: form.name,
        owner_id: form.owner_id,
        company_id: form.company_id,
        contact_id: form.contact_id,
        deal_id: form.deal_id,
        notes: form.notes,
    };
    let object = crate::http::handlers::objects::create_object(&tenant, object_form).await?;
    let extras = tenant
        .scope(async || {
            crate::http::handlers::records::api_decorate(&tenant, Entity::Object, object.id, &fields, tags.as_deref())
                .await?;
            crate::http::handlers::records::load(&tenant, Entity::Object, object.id).await
        })
        .await?;
    Ok(Json(ObjectData {
        data: object,
        fields: extras.fields,
        tags: extras.tags,
    })
    .with_status(201)
    .into_response())
}

async fn update_object(
    tenant: Tenant,
    Params(params): Params<ObjectParams>,
    Json(patch): Json<serde_json::Value>,
) -> laravel::Result<Json<ObjectData>> {
    let current = tenant
        .scope(async || crate::http::handlers::objects::find(&tenant, params.object).await)
        .await?;
    let Some(changes) = patch.as_object() else {
        return Err(laravel::abort(400));
    };
    let mut merged = serde_json::json!({
        "object_type_id": current.object_type_id,
        "name": current.name,
        "owner_id": current.owner_id,
        "company_id": current.company_id,
        "contact_id": current.contact_id,
        "deal_id": current.deal_id,
        "notes": current.notes,
    });
    let target = merged.as_object_mut().ok_or_else(|| laravel::abort(400))?;
    for (key, value) in changes {
        target.insert(key.clone(), value.clone());
    }
    let form: ApiObjectInput = serde_json::from_value(merged)?;
    laravel::validation::Validate::validate(&form).await?;
    if form.object_type_id != current.object_type_id {
        return Err(laravel::abort_with(
            422,
            "The kind of an existing record cannot change.",
        ));
    }
    let fields = form.fields.clone();
    let tags = form.tags.clone();
    let object_form = crate::http::handlers::objects::ObjectForm {
        object_type_id: form.object_type_id,
        name: form.name,
        owner_id: form.owner_id,
        company_id: form.company_id,
        contact_id: form.contact_id,
        deal_id: form.deal_id,
        notes: form.notes,
    };
    let object = crate::http::handlers::objects::edit_object(&tenant, params.object, &object_form).await?;
    let extras = tenant
        .scope(async || {
            crate::http::handlers::records::api_decorate(&tenant, Entity::Object, object.id, &fields, tags.as_deref())
                .await?;
            crate::http::handlers::records::load(&tenant, Entity::Object, object.id).await
        })
        .await?;
    Ok(Json(ObjectData {
        data: object,
        fields: extras.fields,
        tags: extras.tags,
    }))
}

async fn delete_object(tenant: Tenant, Params(params): Params<ObjectParams>) -> laravel::Result<NoContent> {
    crate::http::handlers::objects::remove_object(&tenant, params.object).await?;
    Ok(NoContent)
}

async fn restore_object(tenant: Tenant, Params(params): Params<RecordParams>) -> laravel::Result<NoContent> {
    restore_entity(&tenant, Entity::Object, params.record).await?;
    Ok(NoContent)
}

async fn restore_deal(tenant: Tenant, Params(params): Params<RecordParams>) -> laravel::Result<NoContent> {
    restore_entity(&tenant, Entity::Deal, params.record).await?;
    Ok(NoContent)
}

async fn restore_company(tenant: Tenant, Params(params): Params<RecordParams>) -> laravel::Result<NoContent> {
    restore_entity(&tenant, Entity::Company, params.record).await?;
    Ok(NoContent)
}

async fn restore_contact(tenant: Tenant, Params(params): Params<RecordParams>) -> laravel::Result<NoContent> {
    restore_entity(&tenant, Entity::Contact, params.record).await?;
    Ok(NoContent)
}

async fn restore_partner(tenant: Tenant, Params(params): Params<RecordParams>) -> laravel::Result<NoContent> {
    tenant.require_partners()?;
    restore_entity(&tenant, Entity::Partner, params.record).await?;
    Ok(NoContent)
}

async fn restore_entity(tenant: &Tenant, entity: Entity, id: laravel::str::Uuid) -> laravel::Result<()> {
    tenant
        .scope(async || {
            crate::actions::records::restore(
                tenant.workspace_id,
                entity,
                id,
                tenant.user_id,
                tenant.role.can_manage_workspace(),
            )
            .await
        })
        .await
}

async fn list_partners(tenant: Tenant, Query(filters): Query<PartnerPage>) -> laravel::Result<Response> {
    tenant.require_partners()?;
    let rows = tenant
        .scope(async || {
            Partner::query()
                .filter(Partner::workspace_id.eq(tenant.workspace_id) & Partner::is_live())
                .filter(filters.updated_since.map(|since| Partner::updated_at.gt(since)))
                .filter(filters.status.map(|status| Partner::status.eq(status)))
                .filter(db::all(crate::http::handlers::records::narrowed(
                    Entity::Partner,
                    tenant.workspace_id,
                    filters.tag_id,
                    None,
                    None,
                )))
                .filter(db::all(crate::http::handlers::lookups::matching_every_word(
                    filters.q.as_deref(),
                    &["partners.name", "partners.email", "partners.city"],
                )))
                .order_by(Partner::name)
                .order_by(Partner::id)
                .paginate(filters.per_page.unwrap_or(50).min(100))
                .await
                .map(|page| page.appends(&filters))
        })
        .await?;
    Ok(Json(rows).into_response())
}

async fn partner_response(tenant: &Tenant, partner: Partner, status: u16) -> laravel::Result<Response> {
    let extras = tenant
        .scope(async || crate::http::handlers::records::load(tenant, Entity::Partner, partner.id).await)
        .await?;
    Ok(Json(PartnerData {
        data: partner,
        fields: extras.fields,
        tags: extras.tags,
    })
    .with_status(status)
    .into_response())
}

async fn create_partner(
    tenant: Tenant,
    Valid(form): Valid<crate::http::handlers::partners::ApiPartnerForm>,
) -> laravel::Result<Response> {
    tenant.require_partners()?;
    let partner = crate::http::handlers::partners::api_create(&tenant, &form).await?;
    partner_response(&tenant, partner, 201).await
}

async fn show_partner(tenant: Tenant, Params(params): Params<PartnerParams>) -> laravel::Result<Response> {
    tenant.require_partners()?;
    let partner = crate::http::handlers::partners::api_find(&tenant, params.partner).await?;
    partner_response(&tenant, partner, 200).await
}

async fn update_partner(
    tenant: Tenant,
    Params(params): Params<PartnerParams>,
    Json(patch): Json<serde_json::Value>,
) -> laravel::Result<Response> {
    tenant.require_partners()?;
    let current = crate::http::handlers::partners::api_find(&tenant, params.partner).await?;
    let Some(changes) = patch.as_object() else {
        return Err(laravel::abort(400));
    };
    let mut merged = serde_json::json!({
        "name": current.name,
        "status": current.status,
        "commission_percent": percent_string(current.commission_bps),
        "website": current.website,
        "email": current.email,
        "phone": current.phone,
        "city": current.city,
        "country": current.country,
        "owner_id": current.owner_id,
        "joined_on": current.joined_on,
        "notes": current.notes,
    });
    let target = merged.as_object_mut().ok_or_else(|| laravel::abort(400))?;
    for (key, value) in changes {
        target.insert(key.clone(), value.clone());
    }
    let form: crate::http::handlers::partners::ApiPartnerForm = serde_json::from_value(merged)?;
    laravel::validation::Validate::validate(&form).await?;
    let partner = crate::http::handlers::partners::api_edit(&tenant, params.partner, &form).await?;
    partner_response(&tenant, partner, 200).await
}

async fn delete_partner(tenant: Tenant, Params(params): Params<PartnerParams>) -> laravel::Result<NoContent> {
    tenant.require_partners()?;
    crate::http::handlers::partners::api_remove(&tenant, params.partner).await?;
    Ok(NoContent)
}

async fn list_commissions(tenant: Tenant, Query(filters): Query<CommissionPage>) -> laravel::Result<Response> {
    tenant.require_partners()?;
    let rows = tenant
        .scope(async || {
            Commission::query()
                .with((Commission::partner, Commission::deal))
                .filter(Commission::workspace_id.eq(tenant.workspace_id))
                .filter(filters.updated_since.map(|since| Commission::updated_at.gt(since)))
                .filter(filters.status.map(|status| Commission::status.eq(status)))
                .filter(filters.partner_id.map(|id| Commission::partner_id.eq(id)))
                .filter(filters.deal_id.map(|id| Commission::deal_id.eq(id)))
                .order_by(Commission::created_at.desc())
                .order_by(Commission::id.desc())
                .paginate(filters.per_page.unwrap_or(50).min(100))
                .await
                .map(|page| page.appends(&filters))
        })
        .await?;
    Ok(Json(rows).into_response())
}

async fn update_commission(
    tenant: Tenant,
    Params(params): Params<CommissionParams>,
    Valid(form): Valid<ApiCommissionInput>,
) -> laravel::Result<Json<Data<Commission>>> {
    tenant.require_partners()?;
    tenant.require_manager()?;
    let commission = tenant
        .scope(async || {
            let mut commission = Commission::query()
                .filter(Commission::workspace_id.eq(tenant.workspace_id) & Commission::id.eq(params.commission))
                .first_or_fail()
                .await?;
            let allowed = matches!(
                (commission.status, form.status),
                (CommissionStatus::Accrued, CommissionStatus::Approved)
                    | (
                        CommissionStatus::Accrued | CommissionStatus::Approved,
                        CommissionStatus::Paid
                    )
                    | (
                        CommissionStatus::Accrued | CommissionStatus::Approved,
                        CommissionStatus::Void
                    )
            );
            if !allowed {
                return Err(laravel::abort_with(
                    422,
                    "That commission status transition is not allowed.",
                ));
            }
            let mut change = commission.update().status(form.status);
            change = match form.status {
                CommissionStatus::Approved => change.approved_at(laravel::now()),
                CommissionStatus::Paid => change.paid_at(laravel::now()).reference(form.reference.clone()),
                CommissionStatus::Void => change.voided_at(laravel::now()),
                CommissionStatus::Accrued => change,
            };
            change.await?;
            Ok(commission)
        })
        .await?;
    if form.status == CommissionStatus::Paid {
        crate::notifications::settle(
            crate::notifications::commission_paid(tenant.workspace_id, params.commission).await,
        );
    }
    Ok(Json(Data { data: commission }))
}

async fn list_activities(tenant: Tenant, Query(filters): Query<ActivityPage>) -> laravel::Result<Response> {
    let rows = tenant
        .scope(async || {
            let rows = Activity::query()
                .with((Activity::assignee, Activity::creator))
                .filter(Activity::workspace_id.eq(tenant.workspace_id) & Activity::is_live())
                .filter(filters.deal_id.map(|id| Activity::deal_id.eq(id)))
                .filter(filters.company_id.map(|id| Activity::company_id.eq(id)))
                .filter(filters.contact_id.map(|id| Activity::contact_id.eq(id)))
                .filter(
                    filters
                        .partner_id
                        .filter(|_| tenant.partners)
                        .map(|id| Activity::partner_id.eq(id)),
                )
                .filter(filters.owner_id.map(|id| Activity::assignee_id.eq(id)))
                .filter(filters.updated_since.map(|since| Activity::updated_at.gt(since)))
                .filter(filters.open.unwrap_or(false).then(Activity::is_open_task))
                .order_by(Activity::created_at.desc())
                .order_by(Activity::id.desc())
                .paginate(filters.per_page.unwrap_or(50).min(100))
                .await?
                .appends(&filters)
                .map(|mut activity| {
                    if !tenant.partners {
                        activity.partner_id = None;
                    }
                    activity
                });
            Ok(rows)
        })
        .await?;
    Ok(Json(rows).into_response())
}

async fn create_activity(tenant: Tenant, Valid(form): Valid<ApiActivityInput>) -> laravel::Result<Response> {
    let activity = crate::http::handlers::activities::create_activity(&tenant, &activity_form(form), None).await?;
    Ok(Json(Data { data: activity }).with_status(201).into_response())
}

async fn show_activity(
    tenant: Tenant,
    Params(params): Params<ActivityParams>,
) -> laravel::Result<Json<Data<Activity>>> {
    let mut activity = tenant
        .scope(async || crate::http::handlers::activities::find(&tenant, params.activity).await)
        .await?;
    if !tenant.partners {
        activity.partner_id = None;
    }
    Ok(Json(Data { data: activity }))
}

async fn update_activity(
    tenant: Tenant,
    Params(params): Params<ActivityParams>,
    Json(patch): Json<serde_json::Value>,
) -> laravel::Result<Json<Data<Activity>>> {
    let current = tenant
        .scope(async || crate::http::handlers::activities::find(&tenant, params.activity).await)
        .await?;
    let Some(changes) = patch.as_object() else {
        return Err(laravel::abort(400));
    };
    let due_at = current
        .due_at
        .map(|value| value.in_tz(&tenant.timezone).map(|local| local.datetime()))
        .transpose()?;
    let ends_at = current
        .ends_at
        .map(|value| value.in_tz(&tenant.timezone).map(|local| local.datetime()))
        .transpose()?;
    let mut merged = serde_json::json!({
        "kind": current.kind,
        "subject": current.subject,
        "body": current.body,
        "due_at": due_at,
        "ends_at": ends_at,
        "invite_contact": current.invite_contact,
        "call_direction": current.call_direction,
        "call_outcome": current.call_outcome,
        "call_minutes": current.duration_seconds.map(|seconds| seconds / 60),
        "assignee_id": current.assignee_id,
        "deal_id": current.deal_id,
        "company_id": current.company_id,
        "contact_id": current.contact_id,
        "object_id": current.object_id,
        "partner_id": current.partner_id.filter(|_| tenant.partners),
        "done": current.completed_at.is_some(),
    });
    let target = merged.as_object_mut().ok_or_else(|| laravel::abort(400))?;
    for (key, value) in changes {
        target.insert(key.clone(), value.clone());
    }
    let form: ApiActivityInput = serde_json::from_value(merged)?;
    laravel::validation::Validate::validate(&form).await?;
    let mut activity =
        crate::http::handlers::activities::edit_activity(&tenant, params.activity, &activity_form(form)).await?;
    let preserve_duration = !changes.contains_key("call_minutes")
        && !changes.contains_key("duration_seconds")
        && activity.kind == current.kind
        && activity.duration_seconds != current.duration_seconds;
    if preserve_duration {
        tenant
            .scope(async || {
                laravel::model::update!(activity {
                    duration_seconds: current.duration_seconds,
                })
                .await
            })
            .await?;
    }
    Ok(Json(Data { data: activity }))
}

async fn delete_activity(tenant: Tenant, Params(params): Params<ActivityParams>) -> laravel::Result<NoContent> {
    crate::http::handlers::activities::remove_activity(&tenant, params.activity).await?;
    Ok(NoContent)
}

async fn complete_activity(
    tenant: Tenant,
    Params(params): Params<ActivityParams>,
) -> laravel::Result<Json<Data<Activity>>> {
    let activity = crate::http::handlers::activities::completion::complete(&tenant, params.activity).await?;
    Ok(Json(Data { data: activity }))
}

async fn restore_activity(tenant: Tenant, Params(params): Params<RecordParams>) -> laravel::Result<NoContent> {
    restore_entity(&tenant, Entity::Activity, params.record).await?;
    Ok(NoContent)
}

fn activity_form(input: ApiActivityInput) -> crate::http::handlers::activities::ActivityForm {
    crate::http::handlers::activities::ActivityForm {
        kind: input.kind,
        subject: input.subject,
        body: input.body,
        due_at: input.due_at,
        ends_at: input.ends_at,
        invite_contact: input.invite_contact,
        call_direction: input.call_direction,
        call_outcome: input.call_outcome,
        call_minutes: input.call_minutes,
        assignee_id: input.assignee_id,
        deal_id: input.deal_id,
        company_id: input.company_id,
        contact_id: input.contact_id,
        object_id: input.object_id,
        partner_id: input.partner_id,
        done: input.done,
    }
}

async fn list_quotes(tenant: Tenant, Query(filters): Query<QuotePage>) -> laravel::Result<Response> {
    let rows = tenant
        .scope(async || {
            Quote::query()
                .with((Quote::deal, Quote::creator, Quote::lines))
                .filter(Quote::workspace_id.eq(tenant.workspace_id) & Quote::is_live())
                .filter(filters.updated_since.map(|since| Quote::updated_at.gt(since)))
                .filter(filters.deal_id.map(|id| Quote::deal_id.eq(id)))
                .filter(filters.status.map(|status| Quote::status.eq(status)))
                .order_by(Quote::number.desc())
                .order_by(Quote::id.desc())
                .paginate(filters.per_page.unwrap_or(50).min(100))
                .await
                .map(|page| page.appends(&filters))
        })
        .await?;
    Ok(Json(rows).into_response())
}

async fn quote_response(tenant: &Tenant, id: laravel::str::Uuid, status: u16) -> laravel::Result<Response> {
    let data = crate::http::handlers::quotes::load(tenant, id).await?;
    let reference = data.reference();
    Ok(Json(QuoteData { data, reference }).with_status(status).into_response())
}

async fn create_quote(tenant: Tenant, Params(params): Params<DealParams>) -> laravel::Result<Response> {
    let quote = crate::http::handlers::quotes::draft(&tenant, params.deal).await?;
    quote_response(&tenant, quote.id, 201).await
}

async fn show_quote(tenant: Tenant, Params(params): Params<QuoteParams>) -> laravel::Result<Response> {
    quote_response(&tenant, params.quote, 200).await
}

async fn update_quote(
    tenant: Tenant,
    Params(params): Params<QuoteParams>,
    Json(patch): Json<serde_json::Value>,
) -> laravel::Result<Response> {
    let current = crate::http::handlers::quotes::load(&tenant, params.quote).await?;
    let Some(changes) = patch.as_object() else {
        return Err(laravel::abort(400));
    };
    let mut merged = serde_json::json!({
        "title": current.title,
        "valid_until": current.valid_until,
        "tax_percent": percent_string(current.tax_bps),
        "discount": crate::money::major(current.discount_minor, &current.currency),
        "notes": current.notes,
        "terms": current.terms,
    });
    let target = merged.as_object_mut().ok_or_else(|| laravel::abort(400))?;
    for (key, value) in changes {
        target.insert(key.clone(), value.clone());
    }
    let form: ApiQuoteDetails = serde_json::from_value(merged)?;
    laravel::validation::Validate::validate(&form).await?;
    crate::http::handlers::quotes::edit(
        &tenant,
        params.quote,
        &crate::http::handlers::quotes::QuoteDetails {
            title: form.title,
            valid_until: form.valid_until,
            tax_percent: form.tax_percent,
            discount: form.discount,
            notes: form.notes,
            terms: form.terms,
        },
    )
    .await?;
    quote_response(&tenant, params.quote, 200).await
}

async fn delete_quote(tenant: Tenant, Params(params): Params<QuoteParams>) -> laravel::Result<NoContent> {
    crate::http::handlers::quotes::remove(&tenant, params.quote).await?;
    Ok(NoContent)
}

async fn create_quote_line(
    tenant: Tenant,
    Params(params): Params<QuoteParams>,
    Valid(form): Valid<ApiQuoteLine>,
) -> laravel::Result<Response> {
    crate::http::handlers::quotes::add_line(
        &tenant,
        params.quote,
        &crate::http::handlers::quotes::LineForm {
            product_id: form.product_id,
            name: form.name,
            description: form.description,
            quantity: form.quantity,
            unit_price: form.unit_price,
            discount_percent: form.discount_percent,
        },
    )
    .await?;
    quote_response(&tenant, params.quote, 201).await
}

async fn update_quote_line(
    tenant: Tenant,
    Params(params): Params<QuoteLineParams>,
    Json(patch): Json<serde_json::Value>,
) -> laravel::Result<Response> {
    let current = crate::http::handlers::quotes::load(&tenant, params.quote).await?;
    let line = current
        .lines
        .iter()
        .find(|line| line.id == params.line)
        .ok_or_else(|| laravel::abort(404))?;
    let Some(changes) = patch.as_object() else {
        return Err(laravel::abort(400));
    };
    let mut merged = serde_json::json!({
        "product_id": line.product_id,
        "name": line.name,
        "description": line.description,
        "quantity": line.quantity,
        "unit_price": crate::money::major(line.unit_price_minor, &line.currency),
        "discount_percent": percent_string(line.discount_bps),
    });
    let target = merged.as_object_mut().ok_or_else(|| laravel::abort(400))?;
    for (key, value) in changes {
        target.insert(key.clone(), value.clone());
    }
    let form: ApiQuoteLine = serde_json::from_value(merged)?;
    laravel::validation::Validate::validate(&form).await?;
    crate::http::handlers::quotes::edit_line(
        &tenant,
        params.quote,
        params.line,
        &crate::http::handlers::quotes::LineForm {
            product_id: form.product_id,
            name: form.name,
            description: form.description,
            quantity: form.quantity,
            unit_price: form.unit_price,
            discount_percent: form.discount_percent,
        },
    )
    .await?;
    quote_response(&tenant, params.quote, 200).await
}

async fn delete_quote_line(tenant: Tenant, Params(params): Params<QuoteLineParams>) -> laravel::Result<Response> {
    crate::http::handlers::quotes::remove_line(&tenant, params.quote, params.line).await?;
    quote_response(&tenant, params.quote, 200).await
}

async fn send_quote(
    tenant: Tenant,
    Params(params): Params<QuoteParams>,
    Valid(form): Valid<ApiQuoteSending>,
) -> laravel::Result<Json<serde_json::Value>> {
    let (quote, link) = crate::http::handlers::quotes::publish(&tenant, params.quote).await?;
    if let Some(email) = form.email.as_deref() {
        let sender = User::find_or_fail(tenant.user_id).await?;
        crate::http::handlers::quotes::send_mail(
            &tenant,
            &quote,
            link.as_deref().unwrap_or_default(),
            &sender,
            email,
            form.message.as_deref(),
        )
        .await?;
    }
    Ok(Json(
        serde_json::json!({"data": quote, "reference": quote.reference(), "link": link}),
    ))
}

async fn revise_quote(tenant: Tenant, Params(params): Params<QuoteParams>) -> laravel::Result<Response> {
    let quote = crate::http::handlers::quotes::redraft(&tenant, params.quote).await?;
    quote_response(&tenant, quote.id, 201).await
}

fn percent_string(basis_points: i32) -> String {
    format!("{}.{:02}", basis_points / 100, basis_points % 100)
}

async fn list_messages(tenant: Tenant, Query(filters): Query<MessagePage>) -> laravel::Result<Response> {
    let rows = tenant
        .scope(async || {
            let rows = Message::query()
                .filter(Message::workspace_id.eq(tenant.workspace_id) & Message::is_live())
                .filter((!tenant.partners).then(Message::is_not_partner_only))
                .filter(filters.channel.map(|channel| Message::channel.eq(channel)))
                .filter(
                    filters
                        .direction
                        .as_deref()
                        .map(|direction| Message::direction.eq(direction)),
                )
                .filter(filters.deal_id.map(|id| Message::deal_id.eq(id)))
                .filter(filters.contact_id.map(|id| Message::contact_id.eq(id)))
                .filter(filters.company_id.map(|id| Message::company_id.eq(id)))
                .filter(
                    filters
                        .partner_id
                        .filter(|_| tenant.partners)
                        .map(|id| Message::partner_id.eq(id)),
                )
                .filter(filters.updated_since.map(|since| Message::updated_at.gt(since)))
                .order_by(Message::sent_at.desc())
                .order_by(Message::id.desc())
                .paginate(filters.per_page.unwrap_or(50).min(100))
                .await?
                .appends(&filters)
                .map(|mut message| {
                    if !tenant.partners {
                        message.partner_id = None;
                    }
                    message
                });
            Ok(rows)
        })
        .await?;
    Ok(Json(rows).into_response())
}

async fn send_contact_message(
    tenant: Tenant,
    Params(params): Params<RecordMessageParams>,
    Valid(form): Valid<ApiMessageInput>,
) -> laravel::Result<Response> {
    send_message(tenant, Entity::Contact, params.record, form).await
}

async fn send_company_message(
    tenant: Tenant,
    Params(params): Params<RecordMessageParams>,
    Valid(form): Valid<ApiMessageInput>,
) -> laravel::Result<Response> {
    send_message(tenant, Entity::Company, params.record, form).await
}

async fn send_deal_message(
    tenant: Tenant,
    Params(params): Params<RecordMessageParams>,
    Valid(form): Valid<ApiMessageInput>,
) -> laravel::Result<Response> {
    send_message(tenant, Entity::Deal, params.record, form).await
}

async fn send_partner_message(
    tenant: Tenant,
    Params(params): Params<RecordMessageParams>,
    Valid(form): Valid<ApiMessageInput>,
) -> laravel::Result<Response> {
    tenant.require_partners()?;
    send_message(tenant, Entity::Partner, params.record, form).await
}

async fn send_message(
    tenant: Tenant,
    entity: Entity,
    id: laravel::str::Uuid,
    form: ApiMessageInput,
) -> laravel::Result<Response> {
    if form.channel == Channel::Email && form.subject.as_deref().is_none_or(str::is_empty) {
        return Err(laravel::abort_with(422, "Email requires a subject."));
    }
    let sender = User::find_or_fail(tenant.user_id).await?;
    let outgoing = crate::http::handlers::messages::outbound::Outgoing {
        channel: form.channel,
        to: form.to,
        subject: form.subject,
        body: form.body,
    };
    let message = tenant
        .scope(async || {
            crate::http::handlers::messages::outbound::prepare(&tenant, &sender, entity, id, &outgoing, false, None)
                .await
        })
        .await?;
    let message = crate::http::handlers::messages::outbound::send_prepared(&tenant, &sender, message).await?;
    Ok(Json(Data { data: message }).with_status(201).into_response())
}

async fn deals(tenant: Tenant, Query(filters): Query<DealPage>) -> laravel::Result<Response> {
    let rows = tenant
        .scope(async || {
            let page = crate::http::handlers::deals::api_listing(&tenant, filters.q.clone())
                .filter(filters.status.map(|status| Deal::status.eq(status)))
                .filter(filters.owner_id.map(|owner| Deal::owner_id.eq(owner)))
                .filter(filters.pipeline_id.map(|pipeline| Deal::pipeline_id.eq(pipeline)))
                .filter(filters.company_id.map(|company| Deal::company_id.eq(company)))
                .filter(filters.contact_id.map(|contact| Deal::contact_id.eq(contact)))
                .filter(
                    filters
                        .partner_id
                        .filter(|_| tenant.partners)
                        .map(|partner| Deal::partner_id.eq(partner)),
                )
                .filter(filters.updated_since.map(|since| Deal::updated_at.gt(since)))
                .filter(db::all(crate::http::handlers::records::narrowed(
                    Entity::Deal,
                    tenant.workspace_id,
                    filters.tag_id,
                    None,
                    None,
                )))
                .paginate(filters.per_page.unwrap_or(50).min(100))
                .await?
                .appends(&filters)
                .map(|mut deal| {
                    if !tenant.partners {
                        deal.partner_id = None;
                    }
                    deal
                });
            Ok(page)
        })
        .await?;
    Ok(Json(rows).into_response())
}

#[derive(Deserialize)]
struct DealParams {
    deal: laravel::str::Uuid,
}

async fn show_deal(tenant: Tenant, Params(params): Params<DealParams>) -> laravel::Result<Json<DealData>> {
    let (deal, extras) = tenant
        .scope(async || {
            let deal = crate::http::handlers::deals::api_find(&tenant, params.deal).await?;
            let extras = crate::http::handlers::records::load(&tenant, Entity::Deal, deal.id).await?;
            Ok((deal, extras))
        })
        .await?;
    Ok(Json(DealData {
        data: deal,
        fields: extras.fields,
        tags: extras.tags,
    }))
}

async fn update_deal(
    tenant: Tenant,
    Params(params): Params<DealParams>,
    Json(patch): Json<serde_json::Value>,
) -> laravel::Result<Response> {
    let current = tenant
        .scope(async || crate::http::handlers::deals::api_find(&tenant, params.deal).await)
        .await?;
    let Some(changes) = patch.as_object() else {
        return Err(laravel::abort(400));
    };
    let mut merged = serde_json::json!({
        "title": current.title,
        "company_id": current.company_id,
        "contact_id": current.contact_id,
        "partner_id": current.partner_id,
        "owner_id": current.owner_id,
        "value": crate::money::major(current.value_minor, &current.currency),
        "currency": current.currency,
        "expected_close_on": current.expected_close_on,
        "description": current.description,
    });
    let target = merged.as_object_mut().ok_or_else(|| laravel::abort(400))?;
    for (key, value) in changes {
        target.insert(key.clone(), value.clone());
    }
    let form: crate::http::handlers::deals::ApiDealDetails = serde_json::from_value(merged)?;
    laravel::validation::Validate::validate(&form).await?;
    let fields = form.fields.clone();
    let tags = form.tags.clone();
    let deal = crate::http::handlers::deals::api_edit(&tenant, params.deal, form).await?;
    tenant
        .scope(async || {
            crate::http::handlers::records::api_decorate(&tenant, Entity::Deal, deal.id, &fields, tags.as_deref()).await
        })
        .await?;
    deal_response(&tenant, deal, 200).await
}

async fn create_deal(
    tenant: Tenant,
    Valid(form): Valid<crate::http::handlers::deals::ApiNewDeal>,
) -> laravel::Result<Response> {
    let fields = form.fields.clone();
    let tags = form.tags.clone();
    let deal = crate::http::handlers::deals::api_create(&tenant, form).await?;
    tenant
        .scope(async || {
            crate::http::handlers::records::api_decorate(&tenant, Entity::Deal, deal.id, &fields, tags.as_deref()).await
        })
        .await?;
    crate::notifications::settle(
        crate::notifications::deal_created(tenant.workspace_id, deal.id, tenant.user_id).await,
    );
    let (deal, extras) = tenant
        .scope(async || {
            let deal = crate::http::handlers::deals::api_find(&tenant, deal.id).await?;
            let extras = crate::http::handlers::records::load(&tenant, Entity::Deal, deal.id).await?;
            Ok((deal, extras))
        })
        .await?;
    Ok(Json(DealData {
        data: deal,
        fields: extras.fields,
        tags: extras.tags,
    })
    .with_status(201)
    .into_response())
}

async fn delete_deal(tenant: Tenant, Params(params): Params<DealParams>) -> laravel::Result<NoContent> {
    crate::http::handlers::deals::api_delete(&tenant, params.deal).await?;
    Ok(NoContent)
}

async fn move_deal(
    tenant: Tenant,
    Params(params): Params<DealParams>,
    Valid(form): Valid<ApiDealStageInput>,
) -> laravel::Result<Response> {
    let deal = crate::http::handlers::deals::api_move_stage(&tenant, params.deal, form.pipeline_stage_id).await?;
    deal_response(&tenant, deal, 200).await
}

async fn close_deal(
    tenant: Tenant,
    Params(params): Params<DealParams>,
    Valid(form): Valid<ApiDealOutcomeInput>,
) -> laravel::Result<Response> {
    let deal = crate::http::handlers::deals::api_set_outcome(
        &tenant,
        params.deal,
        &form.outcome,
        form.lost_reason,
        form.won_reason,
    )
    .await?;
    deal_response(&tenant, deal, 200).await
}

async fn deal_response(tenant: &Tenant, deal: Deal, status: u16) -> laravel::Result<Response> {
    let extras = tenant
        .scope(async || crate::http::handlers::records::load(tenant, Entity::Deal, deal.id).await)
        .await?;
    Ok(Json(DealData {
        data: deal,
        fields: extras.fields,
        tags: extras.tags,
    })
    .with_status(status)
    .into_response())
}

#[derive(Deserialize)]
struct DealLineParams {
    deal: laravel::str::Uuid,
    line: laravel::str::Uuid,
}

async fn deal_products(
    tenant: Tenant,
    Params(params): Params<DealParams>,
) -> laravel::Result<Json<Data<Vec<crate::models::DealProduct>>>> {
    let lines = crate::http::handlers::deals::products::api_lines(&tenant, params.deal).await?;
    Ok(Json(Data { data: lines }))
}

async fn add_deal_product(
    tenant: Tenant,
    Params(params): Params<DealParams>,
    Valid(form): Valid<crate::http::handlers::deals::products::ApiLine>,
) -> laravel::Result<Response> {
    let line = crate::http::handlers::deals::products::api_add_line(
        &tenant,
        params.deal,
        crate::http::handlers::deals::products::Line::from(form),
    )
    .await?;
    Ok(Json(Data { data: line }).with_status(201).into_response())
}

async fn update_deal_product(
    tenant: Tenant,
    Params(params): Params<DealLineParams>,
    Valid(form): Valid<crate::http::handlers::deals::products::ApiLine>,
) -> laravel::Result<Json<Data<crate::models::DealProduct>>> {
    let line = crate::http::handlers::deals::products::api_update_line(
        &tenant,
        params.deal,
        params.line,
        crate::http::handlers::deals::products::Line::from(form),
    )
    .await?;
    Ok(Json(Data { data: line }))
}

async fn delete_deal_product(tenant: Tenant, Params(params): Params<DealLineParams>) -> laravel::Result<NoContent> {
    crate::http::handlers::deals::products::api_remove_line(&tenant, params.deal, params.line).await?;
    Ok(NoContent)
}

async fn contacts(tenant: Tenant, Query(filters): Query<ContactPage>) -> laravel::Result<Response> {
    let rows = tenant
        .scope(async || {
            let contacts = crate::http::handlers::accounts::contacts::api_listing(&tenant, filters.q.clone())
                .filter(filters.owner_id.map(|owner| Contact::owner_id.eq(owner)))
                .filter(filters.company_id.map(|company| Contact::company_id.eq(company)))
                .filter(filters.updated_since.map(|since| Contact::updated_at.gt(since)))
                .filter(db::all(crate::http::handlers::records::narrowed(
                    Entity::Contact,
                    tenant.workspace_id,
                    filters.tag_id,
                    None,
                    None,
                )))
                .paginate(filters.per_page.unwrap_or(50).min(100))
                .await?
                .appends(&filters)
                .map(|mut contact| {
                    if !tenant.partners {
                        contact.partner_id = None;
                    }
                    contact
                });
            Ok(contacts)
        })
        .await?;
    Ok(Json(rows).into_response())
}

async fn companies(tenant: Tenant, Query(filters): Query<ContactPage>) -> laravel::Result<Response> {
    let rows = tenant
        .scope(async || {
            Ok(
                crate::http::handlers::accounts::companies::api_listing(&tenant, filters.q.clone())
                    .filter(filters.owner_id.map(|owner| crate::models::Company::owner_id.eq(owner)))
                    .filter(
                        filters
                            .updated_since
                            .map(|since| crate::models::Company::updated_at.gt(since)),
                    )
                    .filter(db::all(crate::http::handlers::records::narrowed(
                        Entity::Company,
                        tenant.workspace_id,
                        filters.tag_id,
                        None,
                        None,
                    )))
                    .paginate(filters.per_page.unwrap_or(50).min(100))
                    .await?
                    .appends(&filters),
            )
        })
        .await?;
    Ok(Json(rows).into_response())
}

#[derive(Deserialize)]
struct CompanyParams {
    company: laravel::str::Uuid,
}

async fn show_company(tenant: Tenant, Params(params): Params<CompanyParams>) -> laravel::Result<Json<CompanyData>> {
    let (company, extras) = tenant
        .scope(async || {
            let company = crate::http::handlers::accounts::companies::find(&tenant, params.company).await?;
            let extras = crate::http::handlers::records::load(&tenant, Entity::Company, company.id).await?;
            Ok((company, extras))
        })
        .await?;
    Ok(Json(CompanyData {
        data: company,
        fields: extras.fields,
        tags: extras.tags,
    }))
}

async fn create_company(tenant: Tenant, Valid(form): Valid<ApiCompanyInput>) -> laravel::Result<Response> {
    let fields = form.fields.clone();
    let tags = form.tags.clone();
    let form = crate::http::handlers::accounts::companies::CompanyForm::from(form);
    let company = crate::http::handlers::accounts::companies::create_company(&tenant, &form).await?;
    let extras = tenant
        .scope(async || {
            crate::http::handlers::records::api_decorate(
                &tenant,
                Entity::Company,
                company.id,
                &fields,
                tags.as_deref(),
            )
            .await?;
            crate::http::handlers::records::load(&tenant, Entity::Company, company.id).await
        })
        .await?;
    Ok(Json(CompanyData {
        data: company,
        fields: extras.fields,
        tags: extras.tags,
    })
    .with_status(201)
    .into_response())
}

async fn update_company(
    tenant: Tenant,
    Params(params): Params<CompanyParams>,
    Json(patch): Json<serde_json::Value>,
) -> laravel::Result<Json<CompanyData>> {
    let current = tenant
        .scope(async || crate::http::handlers::accounts::companies::find(&tenant, params.company).await)
        .await?;
    let Some(changes) = patch.as_object() else {
        return Err(laravel::abort(400));
    };
    let mut merged = serde_json::json!({
        "name": current.name,
        "website": current.website,
        "email": current.email,
        "phone": current.phone,
        "city": current.city,
        "country": current.country,
        "owner_id": current.owner_id,
        "notes": current.notes,
    });
    let target = merged.as_object_mut().ok_or_else(|| laravel::abort(400))?;
    for (key, value) in changes {
        target.insert(key.clone(), value.clone());
    }
    let form: ApiCompanyInput = serde_json::from_value(merged)?;
    laravel::validation::Validate::validate(&form).await?;
    let fields = form.fields.clone();
    let tags = form.tags.clone();
    let form = crate::http::handlers::accounts::companies::CompanyForm::from(form);
    let company = crate::http::handlers::accounts::companies::edit_company(&tenant, params.company, &form).await?;
    let extras = tenant
        .scope(async || {
            crate::http::handlers::records::api_decorate(
                &tenant,
                Entity::Company,
                company.id,
                &fields,
                tags.as_deref(),
            )
            .await?;
            crate::http::handlers::records::load(&tenant, Entity::Company, company.id).await
        })
        .await?;
    Ok(Json(CompanyData {
        data: company,
        fields: extras.fields,
        tags: extras.tags,
    }))
}

async fn delete_company(tenant: Tenant, Params(params): Params<CompanyParams>) -> laravel::Result<NoContent> {
    crate::http::handlers::accounts::companies::remove_company(&tenant, params.company).await?;
    Ok(NoContent)
}

async fn products(tenant: Tenant, Query(filters): Query<ProductPage>) -> laravel::Result<Response> {
    let rows = tenant
        .scope(async || {
            Ok(
                crate::http::handlers::products::api_listing(&tenant, filters.q.clone(), filters.include_archived)
                    .filter(
                        filters
                            .updated_since
                            .map(|since| crate::models::Product::updated_at.gt(since)),
                    )
                    .paginate(filters.per_page.unwrap_or(50).min(100))
                    .await?
                    .appends(&filters),
            )
        })
        .await?;
    Ok(Json(rows).into_response())
}

#[derive(Deserialize)]
struct ProductParams {
    product: laravel::str::Uuid,
}

async fn show_product(
    tenant: Tenant,
    Params(params): Params<ProductParams>,
) -> laravel::Result<Json<Data<crate::models::Product>>> {
    let product = crate::http::handlers::products::api_find(&tenant, params.product).await?;
    Ok(Json(Data { data: product }))
}

async fn create_product(
    tenant: Tenant,
    Valid(form): Valid<crate::http::handlers::products::ApiProductInput>,
) -> laravel::Result<Response> {
    let product = crate::http::handlers::products::api_create(&tenant, form).await?;
    Ok(Json(Data { data: product }).with_status(201).into_response())
}

async fn update_product(
    tenant: Tenant,
    Params(params): Params<ProductParams>,
    Json(patch): Json<serde_json::Value>,
) -> laravel::Result<Json<Data<crate::models::Product>>> {
    let current = crate::http::handlers::products::api_find(&tenant, params.product).await?;
    let Some(changes) = patch.as_object() else {
        return Err(laravel::abort(400));
    };
    let mut merged = serde_json::json!({
        "name": current.name,
        "code": current.code,
        "description": current.description,
        "price": crate::money::major(current.price_minor, &current.currency),
        "billing_period": current.billing_period,
    });
    let target = merged.as_object_mut().ok_or_else(|| laravel::abort(400))?;
    for (key, value) in changes {
        target.insert(key.clone(), value.clone());
    }
    let form: crate::http::handlers::products::ApiProductInput = serde_json::from_value(merged)?;
    laravel::validation::Validate::validate(&form).await?;
    let product = crate::http::handlers::products::api_update(&tenant, params.product, form).await?;
    Ok(Json(Data { data: product }))
}

async fn delete_product(tenant: Tenant, Params(params): Params<ProductParams>) -> laravel::Result<NoContent> {
    crate::http::handlers::products::api_archive(&tenant, params.product).await?;
    Ok(NoContent)
}

#[derive(Deserialize)]
struct ContactParams {
    contact: laravel::str::Uuid,
}

async fn show_contact(tenant: Tenant, Params(params): Params<ContactParams>) -> laravel::Result<Json<ContactData>> {
    let (mut contact, extras) = tenant
        .scope(async || {
            let contact = crate::http::handlers::accounts::contacts::find(&tenant, params.contact).await?;
            let extras = crate::http::handlers::records::load(&tenant, Entity::Contact, contact.id).await?;
            Ok((contact, extras))
        })
        .await?;
    if !tenant.partners {
        contact.partner_id = None;
    }
    Ok(Json(ContactData {
        data: contact,
        fields: extras.fields,
        tags: extras.tags,
    }))
}

async fn create_contact(tenant: Tenant, Valid(form): Valid<ApiContactInput>) -> laravel::Result<Response> {
    let fields = form.fields.clone();
    let tags = form.tags.clone();
    let form = crate::http::handlers::accounts::contacts::ContactForm::from(form);
    let (mut contact, extras) = tenant
        .scope(async || {
            let contact = crate::http::handlers::accounts::contacts::create_contact(&tenant, &form).await?;
            crate::http::handlers::records::api_decorate(
                &tenant,
                Entity::Contact,
                contact.id,
                &fields,
                tags.as_deref(),
            )
            .await?;
            let extras = crate::http::handlers::records::load(&tenant, Entity::Contact, contact.id).await?;
            Ok((contact, extras))
        })
        .await?;
    if !tenant.partners {
        contact.partner_id = None;
    }
    Ok(Json(ContactData {
        data: contact,
        fields: extras.fields,
        tags: extras.tags,
    })
    .with_status(201)
    .into_response())
}

async fn delete_contact(tenant: Tenant, Params(params): Params<ContactParams>) -> laravel::Result<NoContent> {
    tenant
        .scope(async || crate::http::handlers::accounts::contacts::remove_contact(&tenant, params.contact).await)
        .await?;
    Ok(NoContent)
}

async fn update_contact(
    tenant: Tenant,
    Params(params): Params<ContactParams>,
    Json(patch): Json<serde_json::Value>,
) -> laravel::Result<Json<ContactData>> {
    let mut current = tenant
        .scope(async || crate::http::handlers::accounts::contacts::find(&tenant, params.contact).await)
        .await?;
    if !tenant.partners {
        current.partner_id = None;
    }
    let Some(changes) = patch.as_object() else {
        return Err(laravel::abort(400));
    };
    let mut merged = serde_json::json!({
        "first_name": current.first_name,
        "last_name": current.last_name,
        "job_title": current.job_title,
        "email": current.email,
        "phone": current.phone,
        "company_id": current.company_id,
        "partner_id": current.partner_id,
        "owner_id": current.owner_id,
        "notes": current.notes,
    });
    let target = merged.as_object_mut().ok_or_else(|| laravel::abort(400))?;
    for (key, value) in changes {
        target.insert(key.clone(), value.clone());
    }
    let form: ApiContactInput = serde_json::from_value(merged)?;
    laravel::validation::Validate::validate(&form).await?;
    let fields = form.fields.clone();
    let tags = form.tags.clone();
    let form = crate::http::handlers::accounts::contacts::ContactForm::from(form);
    let (contact, extras) = tenant
        .scope(async || {
            let contact =
                crate::http::handlers::accounts::contacts::edit_contact(&tenant, params.contact, form).await?;
            crate::http::handlers::records::api_decorate(
                &tenant,
                Entity::Contact,
                contact.id,
                &fields,
                tags.as_deref(),
            )
            .await?;
            let extras = crate::http::handlers::records::load(&tenant, Entity::Contact, contact.id).await?;
            Ok((contact, extras))
        })
        .await?;
    Ok(Json(ContactData {
        data: contact,
        fields: extras.fields,
        tags: extras.tags,
    }))
}
