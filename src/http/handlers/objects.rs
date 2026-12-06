use laravel::db;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;
use serde::{Deserialize, Serialize};

use crate::http::handlers::lookups::{self, Sorting};
use crate::http::handlers::records;
use crate::models::{Activity, CustomField, Entity, FieldKind, Object, ObjectType};
use crate::tenancy::Tenant;

#[laravel::input]
#[validate(authenticated)]
pub struct TypeForm {
    #[validate(required, max_length(64))]
    pub singular: String,
    #[validate(required, max_length(64))]
    pub plural: String,
}

#[derive(Deserialize)]
pub struct TypeParams {
    r#type: Uuid,
}

#[derive(Deserialize)]
pub struct ObjectParams {
    object: Uuid,
}

#[derive(Serialize)]
pub struct TypeView {
    #[serde(flatten)]
    kind: ObjectType,
    records: u64,
    fields: Vec<CustomField>,
}

pub async fn types(tenant: Tenant) -> laravel::Result<Page> {
    tenant.require_manager()?;
    let workspace_id = tenant.workspace_id;
    let types = tenant
        .scope(async || {
            let kinds = ObjectType::query()
                .filter(ObjectType::workspace_id.eq(workspace_id) & ObjectType::is_active())
                .order_by(ObjectType::position)
                .order_by(ObjectType::id)
                .get()
                .await?;
            let mut views = Vec::with_capacity(kinds.len());
            for kind in kinds {
                let records = Object::query()
                    .filter(Object::workspace_id.eq(workspace_id) & Object::object_type_id.eq(kind.id))
                    .filter(Object::is_live())
                    .count()
                    .await?;
                let fields = records::active_fields(&tenant, Entity::Object, Some(kind.id)).await?;
                views.push(TypeView { kind, records, fields });
            }
            Ok(views)
        })
        .await?;

    Ok(inertia::render(
        "settings/Records",
        props! { types, kinds => FieldKind::ALL },
    ))
}

fn key_for(plural: &str) -> String {
    let mut key = String::new();
    for character in plural.to_lowercase().chars() {
        if character.is_ascii_lowercase() || character.is_ascii_digit() {
            key.push(character);
        } else if !key.ends_with('-') {
            key.push('-');
        }
    }
    let key = key.trim_matches('-');
    if key.is_empty() {
        "records".to_owned()
    } else {
        key.to_owned()
    }
}

pub async fn store_type(tenant: Tenant, Valid(form): Valid<TypeForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let workspace_id = tenant.workspace_id;
    tenant
        .scope(async || {
            let base = key_for(&form.plural);
            let mut key = base.clone();
            let mut attempt = 2;
            while ObjectType::query()
                .filter(ObjectType::workspace_id.eq(workspace_id) & ObjectType::key.eq(key.as_str()))
                .exists()
                .await?
            {
                key = format!("{base}-{attempt}");
                attempt += 1;
            }
            let count = ObjectType::query()
                .filter(ObjectType::workspace_id.eq(workspace_id))
                .count()
                .await?;
            create!(ObjectType {
                workspace_id,
                key,
                singular: form.singular.trim(),
                plural: form.plural.trim(),
                position: i32::try_from(count).unwrap_or(i32::MAX),
            })
            .await
        })
        .await?;

    inertia::flash(
        "toast",
        format!("{} added. Add the fields they need below.", form.plural),
    )?;
    Ok(Redirect::back())
}

pub async fn update_type(
    tenant: Tenant,
    Params(params): Params<TypeParams>,
    Valid(form): Valid<TypeForm>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            let mut kind = find_type(&tenant, params.r#type).await?;
            update!(kind {
                singular: form.singular.trim(),
                plural: form.plural.trim(),
            })
            .await
        })
        .await?;

    inertia::flash("toast", "Saved.")?;
    Ok(Redirect::back())
}

pub async fn destroy_type(tenant: Tenant, Params(params): Params<TypeParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            let mut kind = find_type(&tenant, params.r#type).await?;
            update!(kind {
                archived_at: Some(laravel::now())
            })
            .await
        })
        .await?;

    inertia::flash(
        "toast",
        "Archived. Its records are kept and come back if you add the kind again.",
    )?;
    Ok(Redirect::back())
}

pub async fn find_type(tenant: &Tenant, id: Uuid) -> laravel::Result<ObjectType> {
    ObjectType::query()
        .filter(ObjectType::workspace_id.eq(tenant.workspace_id) & ObjectType::id.eq(id))
        .filter(ObjectType::is_active())
        .first_or_fail()
        .await
}

pub async fn type_by_key(tenant: &Tenant, key: &str) -> laravel::Result<ObjectType> {
    ObjectType::query()
        .filter(ObjectType::workspace_id.eq(tenant.workspace_id) & ObjectType::key.eq(key))
        .filter(ObjectType::is_active())
        .first_or_fail()
        .await
}

#[laravel::query]
#[derive(Serialize)]
pub struct Filters {
    #[serde(default)]
    r#type: String,
    #[validate(max_length(128))]
    q: Option<String>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    sort: Option<String>,
    dir: Option<String>,
    per_page: Option<u64>,
}

const SORTING: Sorting = Sorting {
    table: "objects",
    columns: &[
        ("name", "lower(objects.name)"),
        ("created", "objects.created_at"),
        ("updated", "objects.updated_at"),
    ],
    fallback: "updated",
    desc: false,
};

pub async fn index(tenant: Tenant, Query(filters): Query<Filters>) -> laravel::Result<Page> {
    let workspace_id = tenant.workspace_id;
    let (kind, objects, fields, lookups) = tenant
        .scope(async || {
            let kind = type_by_key(&tenant, &filters.r#type).await?;
            let query = Object::query()
                .with((Object::owner, Object::company, Object::contact, Object::deal))
                .filter(Object::workspace_id.eq(workspace_id) & Object::object_type_id.eq(kind.id))
                .filter(Object::is_live())
                .filter(db::all(lookups::matching_every_word(
                    filters.q.as_deref(),
                    &["objects.name", "objects.notes"],
                )));
            let objects = SORTING
                .apply(query, filters.sort.as_deref(), filters.dir.as_deref())
                .paginate(lookups::page_size(filters.per_page))
                .await?
                .appends(&filters);
            let fields = records::active_fields(&tenant, Entity::Object, Some(kind.id)).await?;
            let lookups = lookups::load(&tenant).await?;
            Ok((kind, objects, fields, lookups))
        })
        .await?;

    Ok(inertia::render(
        "records/Index",
        props! { "type" => kind, objects, filters, fields, lookups },
    ))
}

pub async fn show(tenant: Tenant, Params(params): Params<ObjectParams>) -> laravel::Result<Page> {
    let workspace_id = tenant.workspace_id;
    let id = params.object;
    let (object, extras, lookups, activities) = tenant
        .scope(async || {
            let object = find(&tenant, id).await?;
            let extras = records::load(&tenant, Entity::Object, id).await?;
            let activities = Activity::query()
                .with((Activity::assignee, Activity::creator))
                .filter(Activity::workspace_id.eq(workspace_id) & Activity::object_id.eq(id))
                .filter(Activity::is_live())
                .order_by(Activity::created_at.desc())
                .order_by(Activity::id.desc())
                .get()
                .await?;
            let lookups = lookups::load(&tenant).await?;
            Ok((object, extras, lookups, activities))
        })
        .await?;

    Ok(inertia::render(
        "records/Show",
        props! { object, extras, lookups, activities },
    ))
}

#[laravel::input]
#[validate(authenticated)]
pub struct ObjectForm {
    #[validate(required)]
    pub object_type_id: Uuid,
    #[validate(required, max_length(256))]
    pub name: String,
    pub owner_id: Option<Uuid>,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub deal_id: Option<Uuid>,
    #[validate(max_length(20000))]
    pub notes: Option<String>,
}

pub async fn store(tenant: Tenant, Valid(form): Valid<ObjectForm>) -> laravel::Result<Redirect> {
    let object = create_object(&tenant, form).await?;
    inertia::flash("toast", format!("{} added.", object.name))?;
    Ok(Redirect::to(tenant.path(&format!("/records/{}", object.id))))
}

pub async fn create_object(tenant: &Tenant, mut form: ObjectForm) -> laravel::Result<Object> {
    tenant
        .scope(async || {
            if find_type(tenant, form.object_type_id).await.is_err() {
                invalid!(object_type_id => "That kind of record is not in this workspace.");
            }
            form.owner_id.get_or_insert(tenant.user_id);
            references(tenant, &form).await?;
            create!(Object {
                workspace_id: tenant.workspace_id,
                object_type_id: form.object_type_id,
                name: form.name.trim(),
                owner_id: form.owner_id,
                company_id: form.company_id,
                contact_id: form.contact_id,
                deal_id: form.deal_id,
                notes: form.notes.clone(),
            })
            .await
        })
        .await
}

pub async fn update(
    tenant: Tenant,
    Params(params): Params<ObjectParams>,
    Valid(form): Valid<ObjectForm>,
) -> laravel::Result<Redirect> {
    edit_object(&tenant, params.object, &form).await?;
    inertia::flash("toast", "Saved.")?;
    Ok(Redirect::back())
}

pub async fn edit_object(tenant: &Tenant, id: Uuid, form: &ObjectForm) -> laravel::Result<Object> {
    tenant
        .scope(async || {
            let mut object = find(tenant, id).await?;
            references(tenant, form).await?;
            update!(object {
                name: form.name.trim(),
                owner_id: form.owner_id,
                company_id: form.company_id,
                contact_id: form.contact_id,
                deal_id: form.deal_id,
                notes: form.notes.clone(),
            })
            .await?;
            Ok(object)
        })
        .await
}

pub async fn destroy(tenant: Tenant, Params(params): Params<ObjectParams>) -> laravel::Result<Redirect> {
    let kind = remove_object(&tenant, params.object).await?;
    lookups::deleted(Entity::Object, params.object, &format!("{} deleted.", kind.singular))?;
    Ok(Redirect::to(tenant.path(&format!("/records?type={}", kind.key))))
}

pub async fn remove_object(tenant: &Tenant, id: Uuid) -> laravel::Result<ObjectType> {
    tenant
        .scope(async || {
            let mut object = find(tenant, id).await?;
            let kind = (*object.r#type).clone();
            update!(object {
                deleted_at: Some(laravel::now())
            })
            .await?;
            Ok(kind)
        })
        .await
}

pub async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Object> {
    Object::query()
        .with((
            Object::r#type,
            Object::owner,
            Object::company,
            Object::contact,
            Object::deal,
        ))
        .filter(Object::workspace_id.eq(tenant.workspace_id) & Object::id.eq(id) & Object::is_live())
        .first_or_fail()
        .await
}

async fn references(tenant: &Tenant, form: &ObjectForm) -> laravel::Result<()> {
    lookups::ensure_owner(tenant, form.owner_id, "owner_id").await?;
    lookups::ensure_company(tenant, form.company_id).await?;
    let workspace_id = tenant.workspace_id;
    if let Some(id) = form.contact_id {
        let found = db::query!(
            "SELECT EXISTS (SELECT 1 FROM contacts WHERE workspace_id = {workspace_id} AND id = {id} AND deleted_at IS NULL)"
        )
        .scalar::<bool>()
        .await?
        .unwrap_or(false);
        if !found {
            invalid!(contact_id => "That record is not in this workspace.");
        }
    }
    if let Some(id) = form.deal_id {
        let found = db::query!(
            "SELECT EXISTS (SELECT 1 FROM deals WHERE workspace_id = {workspace_id} AND id = {id} AND deleted_at IS NULL)"
        )
        .scalar::<bool>()
        .await?
        .unwrap_or(false);
        if !found {
            invalid!(deal_id => "That record is not in this workspace.");
        }
    }
    Ok(())
}
