use laravel::cache;
use laravel::http::{Download, UploadedFile};
use laravel::inertia::{self, Page, props};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;
use serde::{Deserialize, Serialize};

use crate::models::{Import, TransferKind};
use crate::tenancy::Tenant;
use crate::transfer::{self, Committed, Format, MatchMode, Row, Sheet};

const DRAFT_HOURS: i64 = 2;

#[derive(Deserialize)]
pub struct KindParams {
    #[serde(deserialize_with = "by_label")]
    kind: TransferKind,
}

#[derive(Deserialize)]
pub struct DraftParams {
    #[serde(deserialize_with = "by_label")]
    kind: TransferKind,
    draft: Uuid,
}

fn by_label<'de, D: serde::Deserializer<'de>>(deserializer: D) -> Result<TransferKind, D::Error> {
    let label = String::deserialize(deserializer)?;
    TransferKind::labelled(&label).ok_or_else(|| serde::de::Error::custom("unknown import kind"))
}

#[derive(Deserialize)]
pub struct ImportParams {
    import: Uuid,
}

#[laravel::query]
pub struct ExportQuery {
    #[default]
    pub format: Format,
}

#[laravel::input]
#[validate(authenticated)]
pub struct Upload {
    #[validate(
        required,
        extensions("csv", "txt", "tsv", "xlsx", "xlsm", "xls", "ods", "json"),
        max_kilobytes(10240)
    )]
    file: UploadedFile,
}

#[laravel::input]
#[validate(authenticated)]
pub struct Submission {
    rows: Vec<Row>,
    #[serde(default)]
    mode: MatchMode,
}

#[derive(Serialize, Deserialize)]
struct Draft {
    workspace_id: Uuid,
    kind: TransferKind,
    file_name: String,
    sheet: Sheet,
}

pub fn download(
    tenant: &Tenant,
    kind: TransferKind,
    format: Format,
    (headers, rows): (Vec<&'static str>, Vec<Vec<serde_json::Value>>),
) -> laravel::Result<Download> {
    let bytes = transfer::write(format, &headers, rows)?;

    Ok(Download::new(transfer::file_name(kind, &tenant.slug, format), bytes))
}

fn importable(tenant: &Tenant, kind: TransferKind) -> laravel::Result<()> {
    if !kind.importable() {
        laravel::abort!(404);
    }

    if kind == TransferKind::Products {
        tenant.require_manager()?;
    }

    Ok(())
}

fn list_path(tenant: &Tenant, kind: TransferKind) -> String {
    tenant.path(match kind {
        TransferKind::Companies => "/companies",
        TransferKind::Contacts => "/contacts",
        TransferKind::Partners => "/partners",
        TransferKind::Products => "/products",
        TransferKind::Deals => "/deals?view=list",
        TransferKind::Activities => "/tasks?whose=everyone",
        TransferKind::Objects => "/settings/imports",
        TransferKind::Commissions => "/commissions",
    })
}

fn draft_key(id: Uuid) -> String {
    format!("import-draft:{id}")
}

async fn load_draft(tenant: &Tenant, kind: TransferKind, id: Uuid) -> laravel::Result<Draft> {
    let draft: Option<Draft> = cache::get(&draft_key(id)).await?;

    draft
        .filter(|draft| draft.workspace_id == tenant.workspace_id && draft.kind == kind)
        .ok_or_else(|| laravel::abort(404))
}

pub async fn new(tenant: Tenant, Params(params): Params<KindParams>) -> laravel::Result<Page> {
    importable(&tenant, params.kind)?;

    Ok(inertia::render(
        "imports/New",
        props! {
            kind => params.kind,
            fields => transfer::fields(params.kind),
            matches_on => transfer::matches_existing(params.kind),
            max_rows => transfer::MAX_ROWS,
            back => list_path(&tenant, params.kind),
        },
    ))
}

pub async fn template(
    tenant: Tenant,
    Params(params): Params<KindParams>,
    Query(query): Query<ExportQuery>,
) -> laravel::Result<Download> {
    importable(&tenant, params.kind)?;

    let bytes = {
        let (headers, rows) = transfer::template(params.kind);
        transfer::write(query.format, &headers, rows)?
    };

    Ok(Download::new(
        format!(
            "{}-{}-template.{}",
            tenant.slug,
            params.kind.label(),
            query.format.extension()
        ),
        bytes,
    ))
}

pub async fn upload(
    tenant: Tenant,
    Params(params): Params<KindParams>,
    Valid(form): Valid<Upload>,
) -> laravel::Result<Redirect> {
    importable(&tenant, params.kind)?;

    let file_name = form.file.client_name().to_owned();
    let Some((format, _)) = Format::from_file_name(&file_name) else {
        invalid!(file => "Upload a CSV, Excel or JSON file.");
    };

    let bytes = form.file.bytes().await?;
    let sheet = match transfer::read(&bytes, format) {
        Ok(sheet) => sheet,
        Err(message) => invalid!(file => message),
    };

    let id = laravel::str::uuid7();
    cache::put(
        &draft_key(id),
        &Draft {
            workspace_id: tenant.workspace_id,
            kind: params.kind,
            file_name,
            sheet,
        },
        DRAFT_HOURS.hours(),
    )
    .await?;

    Ok(Redirect::to(
        tenant.path(&format!("/import/{}/{id}", params.kind.label())),
    ))
}

pub async fn review(tenant: Tenant, Params(params): Params<DraftParams>) -> laravel::Result<Page> {
    importable(&tenant, params.kind)?;
    let draft = load_draft(&tenant, params.kind, params.draft).await?;
    let mapping = transfer::suggest_mapping(params.kind, &draft.sheet.headers);

    Ok(inertia::render(
        "imports/Review",
        props! {
            kind => params.kind,
            fields => transfer::fields(params.kind),
            matches_on => transfer::matches_existing(params.kind),
            file_name => draft.file_name,
            headers => draft.sheet.headers,
            rows => draft.sheet.rows,
            mapping,
            path => tenant.path(&format!("/import/{}/{}", params.kind.label(), params.draft)),
            back => list_path(&tenant, params.kind),
            currency => tenant.currency.clone(),
        },
    ))
}

pub async fn check(
    tenant: Tenant,
    Params(params): Params<DraftParams>,
    Valid(form): Valid<Submission>,
) -> laravel::Result<Json<transfer::Review>> {
    importable(&tenant, params.kind)?;
    let draft = load_draft(&tenant, params.kind, params.draft).await?;

    if form.rows.len() > draft.sheet.rows.len() {
        laravel::abort!(422);
    }

    let review = tenant
        .scope(async || transfer::review(params.kind, &form.rows, form.mode, &tenant).await)
        .await?;

    Ok(Json(review))
}

pub async fn commit(
    tenant: Tenant,
    Params(params): Params<DraftParams>,
    Valid(form): Valid<Submission>,
) -> laravel::Result<Redirect> {
    importable(&tenant, params.kind)?;
    let draft = load_draft(&tenant, params.kind, params.draft).await?;

    if form.rows.len() > draft.sheet.rows.len() {
        laravel::abort!(422);
    }

    let committed = tenant
        .scope(async || transfer::commit(params.kind, &draft.file_name, &form.rows, form.mode, &tenant).await)
        .await?;

    let import = match committed {
        Committed::Done(import) => import,
        Committed::Blocked(counts) if counts.issue > 0 => {
            invalid!(rows => format!("Fix the {} flagged rows, or skip them, first.", counts.issue));
        }
        Committed::Blocked(_) => invalid!(rows => "Nothing to import: every row is skipped."),
    };

    cache::forget(&draft_key(params.draft)).await?;

    inertia::flash(
        "toast",
        format!(
            "Imported {}: {} new, {} updated. Undo it from Settings, Imports.",
            import.kind.label(),
            import.created_count,
            import.updated_count
        ),
    )?;

    Ok(Redirect::to(list_path(&tenant, params.kind)))
}

pub mod history {
    use super::*;

    #[derive(Serialize)]
    struct Entry {
        #[serde(flatten)]
        import: Import,
        can_undo: bool,
    }

    pub async fn index(tenant: Tenant) -> laravel::Result<Page> {
        let imports = tenant
            .scope(async || {
                Import::query()
                    .with(Import::importer)
                    .filter(Import::workspace_id.eq(tenant.workspace_id))
                    .order_by(Import::created_at.desc())
                    .order_by(Import::id.desc())
                    .limit(200)
                    .get()
                    .await
            })
            .await?;

        let imports: Vec<Entry> = imports
            .into_iter()
            .map(|import| Entry {
                can_undo: import.undone_at.is_none()
                    && (import.importer_id == tenant.user_id || tenant.role.can_manage_workspace()),
                import,
            })
            .collect();

        Ok(inertia::render("settings/Imports", props! { imports }))
    }

    pub async fn undo(tenant: Tenant, Params(params): Params<ImportParams>) -> laravel::Result<Redirect> {
        let undone = tenant
            .scope(async || {
                let import = Import::query()
                    .filter(Import::workspace_id.eq(tenant.workspace_id) & Import::id.eq(params.import))
                    .first_or_fail()
                    .await?;

                if import.importer_id != tenant.user_id && !tenant.role.can_manage_workspace() {
                    laravel::abort!(403);
                }

                if import.undone_at.is_some() {
                    return Ok(None);
                }

                transfer::undo(import, &tenant).await.map(Some)
            })
            .await?;

        if let Some(undone) = undone {
            let message = if undone.kept == 0 {
                format!("Import undone. {} records removed.", undone.removed)
            } else {
                format!(
                    "Import undone. {} records removed, {} kept because other records use them.",
                    undone.removed, undone.kept
                )
            };
            inertia::flash("toast", message)?;
        }

        Ok(Redirect::back())
    }
}
