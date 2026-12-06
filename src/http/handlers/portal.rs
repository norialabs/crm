use std::collections::HashMap;

use laravel::auth::Authenticated;
use laravel::cache;
use laravel::context;
use laravel::db;
use laravel::http::{Next, middleware};
use laravel::inertia::{self, Page, props};
use laravel::mail;
use laravel::model::{create, update};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use laravel::str::{self, Uuid};
use laravel::time::{Timestamp, civil::Date};
use laravel::url;
use laravel::validation::{ValidRequest, invalid};
use serde::{Deserialize, Serialize};

use crate::actions;
use crate::events::{self, Change, Source};
use crate::mail::{PortalCodeEmail, PortalInvitationEmail, RegistrationDecisionEmail, RegistrationReceivedEmail};
use crate::models::{
    AlertTopic, Company, Contact, Deal, DealRegistration, Entity, Partner, PipelineStage, PortalUser,
    RegistrationStatus, User, Workspace,
};
use crate::money::{self, Money};
use crate::notifications;
use crate::telegram::TelegramMessage;
use crate::tenancy::{self, Tenant};

const SESSION_KEY: &str = "portal_seat";
const EMAIL_KEY: &str = "portal_email";
const CODE_MINUTES: i64 = 15;

#[derive(Clone, Serialize, Deserialize)]
struct Seat {
    workspace_id: Uuid,
    portal_user_id: Uuid,
}

#[derive(Clone, Serialize, Deserialize)]
struct PortalVisitor {
    workspace_id: Uuid,
    workspace_slug: String,
    workspace_name: String,
    workspace_currency: String,
    partner_id: Uuid,
    partner_name: String,
    partner_owner_id: Option<Uuid>,
    portal_user_id: Uuid,
    portal_user_name: String,
}

#[derive(Deserialize)]
pub struct WorkspaceParams {
    workspace: String,
}

#[derive(Deserialize)]
pub struct PartnerParams {
    partner: Uuid,
}

#[derive(Deserialize)]
pub struct PortalUserParams {
    portal_user: Uuid,
}

#[derive(Deserialize)]
pub struct RegistrationParams {
    registration: Uuid,
}

async fn workspace_of(slug: &str) -> laravel::Result<Workspace> {
    let Some(workspace) = Workspace::query().filter(Workspace::slug.eq(slug)).first().await? else {
        laravel::abort!(404);
    };
    if !workspace.is_available() || !workspace.partners_enabled {
        laravel::abort!(404);
    }
    Ok(workspace)
}

fn current_visitor() -> laravel::Result<PortalVisitor> {
    context::get_hidden::<PortalVisitor>("portal_visitor").ok_or_else(|| laravel::abort(404))
}

#[middleware]
pub async fn resolve(session: Session, request: Request, next: Next) -> laravel::Result<Response> {
    let slug = request.route("workspace").unwrap_or_default().to_owned();
    let workspace = workspace_of(&slug).await?;
    let login_url = url::to(&format!("/p/{}/login", workspace.slug));
    let Some(saved) = session.get::<Seat>(SESSION_KEY) else {
        return Ok(Redirect::to(login_url).into_response());
    };
    if saved.workspace_id != workspace.id {
        return Ok(Redirect::to(login_url).into_response());
    }

    let workspace_id = workspace.id;
    let portal_user_id = saved.portal_user_id;
    let loaded = tenancy::run(workspace_id, async || {
        let Some(user) = PortalUser::query()
            .with(PortalUser::partner)
            .filter(
                PortalUser::workspace_id.eq(workspace_id) & PortalUser::id.eq(portal_user_id) & PortalUser::is_live(),
            )
            .first()
            .await?
        else {
            return Ok(None);
        };
        let partner = &*user.partner;
        if partner.deleted_at.is_some() {
            return Ok(None);
        }
        Ok(Some(PortalVisitor {
            workspace_id: workspace.id,
            workspace_slug: workspace.slug.clone(),
            workspace_name: workspace.name.clone(),
            workspace_currency: workspace.currency.clone(),
            partner_id: partner.id,
            partner_name: partner.name.clone(),
            partner_owner_id: partner.owner_id,
            portal_user_id: user.id,
            portal_user_name: user.name.clone(),
        }))
    })
    .await?;

    let Some(visitor) = loaded else {
        session.forget(SESSION_KEY);
        return Ok(Redirect::to(login_url).into_response());
    };

    inertia::share(
        "portal",
        serde_json::json!({
            "workspace": visitor.workspace_name,
            "slug": visitor.workspace_slug,
            "partner": visitor.partner_name,
            "name": visitor.portal_user_name,
            "currency": visitor.workspace_currency,
        }),
    )?;
    inertia::share("portal_brand", workspace.brand())?;
    context::add_hidden("portal_visitor", visitor);

    events::as_actor(None, Source::Portal, async || Ok(next.run(request).await)).await
}

pub async fn show_login(Params(params): Params<WorkspaceParams>) -> laravel::Result<Page> {
    let workspace = workspace_of(&params.workspace).await?;
    let name = workspace.name.clone();
    let slug = workspace.slug.clone();
    let brand = workspace.brand();
    Ok(inertia::render(
        "portal/Login",
        props! { workspace => name, slug, brand },
    ))
}

#[laravel::input]
#[validate(anyone)]
pub struct CodeRequest {
    #[transform(lowercase)]
    #[validate(required, email, max_length(256))]
    email: String,
}

pub async fn send_code(
    Params(params): Params<WorkspaceParams>,
    session: Session,
    request: ValidRequest<CodeRequest>,
) -> laravel::Result<Redirect> {
    let workspace = workspace_of(&params.workspace).await?;
    let email = request.email.clone();

    for (key, limit) in [
        (
            format!("portal-code:{}:{email}", workspace.id),
            Limit::per(3, 10.minutes()),
        ),
        (
            format!("portal-code-ip:{}", request.request().ip()),
            Limit::per_hour(30),
        ),
    ] {
        if rate_limit::attempt(&key, limit).await?.is_err() {
            invalid!(email => "Too many codes asked for. Wait a few minutes, then try again.");
        }
    }

    let workspace_id = workspace.id;
    let exists = tenancy::run(workspace_id, async || {
        let count = db::query!(
            "SELECT COUNT(*) FROM portal_users WHERE workspace_id = {workspace_id} AND lower(email) = {email} AND deleted_at IS NULL"
        )
        .scalar::<i64>()
        .await?
        .unwrap_or(0);
        Ok(count > 0)
    })
    .await?;

    if exists {
        let code = six_digits();
        cache::put(
            &code_key(workspace.id, &email),
            actions::workspaces::hash_token(&code),
            CODE_MINUTES.minutes(),
        )
        .await?;
        mail::mailer("secure")
            .to(email.as_str())
            .queue(PortalCodeEmail {
                code,
                minutes: CODE_MINUTES,
                workspace: workspace.name.clone(),
            })
            .await?;
    }

    session.put(EMAIL_KEY, &email);
    Ok(Redirect::to(url::to(&format!("/p/{}/login/code", workspace.slug))))
}

pub async fn show_code(Params(params): Params<WorkspaceParams>, session: Session) -> laravel::Result<Response> {
    let workspace = workspace_of(&params.workspace).await?;
    let Some(email) = session.get::<String>(EMAIL_KEY) else {
        return Ok(Redirect::to(url::to(&format!("/p/{}/login", workspace.slug))).into_response());
    };
    let name = workspace.name.clone();
    let slug = workspace.slug.clone();
    let brand = workspace.brand();
    Ok(inertia::render("portal/Code", props! { workspace => name, slug, email, brand }).into_response())
}

#[laravel::input]
#[validate(anyone)]
pub struct CodeAttempt {
    #[validate(required, max_length(12))]
    code: String,
}

pub async fn verify_code(
    Params(params): Params<WorkspaceParams>,
    session: Session,
    Valid(form): Valid<CodeAttempt>,
) -> laravel::Result<Redirect> {
    let workspace = workspace_of(&params.workspace).await?;
    let Some(email) = session.get::<String>(EMAIL_KEY) else {
        return Ok(Redirect::to(url::to(&format!("/p/{}/login", workspace.slug))));
    };

    let attempts = format!("portal-verify:{}:{email}", workspace.id);
    let limit = Limit::per(5, 10.minutes());
    if rate_limit::check(&attempts, limit).await?.is_err() {
        invalid!(code => "Too many wrong codes. Ask for a new one in a few minutes.");
    }

    let expected: Option<String> = cache::get(&code_key(workspace.id, &email)).await?;
    if expected.as_deref() != Some(actions::workspaces::hash_token(form.code.trim()).as_str()) {
        rate_limit::hit(&attempts, limit).await?;
        invalid!(code => "That code is wrong or has expired.");
    }
    cache::forget(&code_key(workspace.id, &email)).await?;

    let workspace_id = workspace.id;
    let user = tenancy::run(workspace_id, async || {
        let Some(user_id) = db::query!(
            "SELECT id FROM portal_users WHERE workspace_id = {workspace_id} AND lower(email) = {email} AND deleted_at IS NULL LIMIT 1"
        )
        .scalar::<Uuid>()
        .await?
        else {
            laravel::abort!(404);
        };
        let mut user = PortalUser::query()
            .filter(PortalUser::workspace_id.eq(workspace_id) & PortalUser::id.eq(user_id))
            .first_or_fail()
            .await?;
        update!(user {
            last_signed_in_at: Some(laravel::now().timestamp()),
        })
        .await?;
        Ok(user)
    })
    .await?;

    session.regenerate()?;
    session.forget(EMAIL_KEY);
    session.put(
        SESSION_KEY,
        &Seat {
            workspace_id: workspace.id,
            portal_user_id: user.id,
        },
    );

    Ok(Redirect::to(url::to(&format!("/p/{}", workspace.slug))))
}

pub async fn logout(Params(params): Params<WorkspaceParams>, session: Session) -> laravel::Result<Redirect> {
    session.forget(SESSION_KEY);
    Ok(Redirect::to(url::to(&format!("/p/{}/login", params.workspace))))
}

#[derive(Serialize, db::FromRow)]
struct DealRow {
    id: Uuid,
    title: String,
    company: Option<String>,
    stage: String,
    status: String,
    value_minor: i64,
    currency: String,
    base_value_minor: i64,
    expected_close_on: Option<Date>,
    closed_at: Option<Timestamp>,
}

#[derive(Serialize, db::FromRow)]
struct CommissionRow {
    id: Uuid,
    deal: String,
    base_minor: i64,
    rate_bps: i32,
    amount_minor: i64,
    currency: String,
    status: String,
    reference: Option<String>,
    created_at: Timestamp,
    paid_at: Option<Timestamp>,
}

async fn partner_deals(visitor: &PortalVisitor) -> laravel::Result<Vec<DealRow>> {
    let workspace_id = visitor.workspace_id;
    let partner_id = visitor.partner_id;
    db::query!(
        "SELECT d.id, d.title, o.name AS company, s.name AS stage, d.status, d.value_minor, d.currency, d.base_value_minor,
            d.expected_close_on, d.closed_at
        FROM deals d JOIN pipeline_stages s ON s.workspace_id = d.workspace_id AND s.id = d.pipeline_stage_id
        LEFT JOIN companies o ON o.workspace_id = d.workspace_id AND o.id = d.company_id
        WHERE d.workspace_id = {workspace_id} AND d.partner_id = {partner_id} AND d.deleted_at IS NULL
        ORDER BY d.status = 'open' DESC, d.updated_at DESC LIMIT 200"
    )
    .select_as::<DealRow>()
    .await
}

async fn partner_commissions(visitor: &PortalVisitor) -> laravel::Result<Vec<CommissionRow>> {
    let workspace_id = visitor.workspace_id;
    let partner_id = visitor.partner_id;
    db::query!(
        "SELECT c.id, d.title AS deal, c.base_minor, c.rate_bps, c.amount_minor, c.currency, c.status,
            c.reference, c.created_at, c.paid_at
        FROM commissions c JOIN deals d ON d.workspace_id = c.workspace_id AND d.id = c.deal_id
        WHERE c.workspace_id = {workspace_id} AND c.partner_id = {partner_id} AND c.status <> 'void'
        ORDER BY c.created_at DESC LIMIT 500"
    )
    .select_as::<CommissionRow>()
    .await
}

pub async fn home() -> laravel::Result<Page> {
    let visitor = current_visitor()?;
    let (deals, commissions, totals, registrations) = tenancy::run(visitor.workspace_id, async || {
        let deals = partner_deals(&visitor).await?;
        let commissions = partner_commissions(&visitor).await?;
        let registrations = DealRegistration::query()
            .filter(
                DealRegistration::workspace_id.eq(visitor.workspace_id)
                    & DealRegistration::partner_id.eq(visitor.partner_id),
            )
            .order_by(DealRegistration::created_at.desc())
            .limit(50)
            .get()
            .await?;
        let mut totals: HashMap<String, i64> = HashMap::new();
        for commission in &commissions {
            *totals.entry(commission.status.clone()).or_insert(0) += commission.amount_minor;
        }
        Ok((deals, commissions, totals, registrations))
    })
    .await?;

    Ok(inertia::render(
        "portal/Home",
        props! { deals, commissions, totals, registrations },
    ))
}

pub async fn statement() -> laravel::Result<Response> {
    let visitor = current_visitor()?;
    let commissions = tenancy::run(visitor.workspace_id, async || partner_commissions(&visitor).await).await?;

    let mut writer = csv::Writer::from_writer(Vec::new());
    writer
        .write_record([
            "Deal",
            "Base",
            "Rate",
            "Commission",
            "Currency",
            "Status",
            "Reference",
            "Accrued",
            "Paid",
        ])
        .map_err(|err| laravel::abort_with(500, err.to_string()))?;

    for row in commissions {
        let paid = row
            .paid_at
            .map(|at| at.strftime("%Y-%m-%d").to_string())
            .unwrap_or_default();
        let reference = row.reference.unwrap_or_default();
        let accrued = row.created_at.strftime("%Y-%m-%d").to_string();
        writer
            .write_record([
                row.deal,
                money::major(row.base_minor, &row.currency),
                money::display_bps(row.rate_bps),
                money::major(row.amount_minor, &row.currency),
                row.currency,
                row.status,
                reference,
                accrued,
                paid,
            ])
            .map_err(|err| laravel::abort_with(500, err.to_string()))?;
    }
    let bytes = writer
        .into_inner()
        .map_err(|err| laravel::abort_with(500, err.to_string()))?;
    let body = String::from_utf8(bytes).map_err(|err| laravel::abort_with(500, err.to_string()))?;
    let name = format!("commission-statement-{}.csv", laravel::now().strftime("%Y-%m-%d"));

    Ok(body
        .with_header("content-type", "text/csv; charset=utf-8")
        .with_header("content-disposition", format!("attachment; filename=\"{name}\""))
        .into_response())
}

#[laravel::input]
#[validate(anyone)]
pub struct RegistrationForm {
    #[validate(required, max_length(256))]
    company_name: String,
    #[validate(required, max_length(256))]
    contact_name: String,
    #[transform(lowercase)]
    #[validate(email, max_length(256))]
    contact_email: Option<String>,
    #[validate(max_length(16), regex(r"\A\+?[0-9 ]{6,16}\z"))]
    contact_phone: Option<String>,
    #[validate(min_value(0))]
    estimated_value: Option<Decimal>,
    expected_close_on: Option<Date>,
    #[validate(max_length(5000))]
    notes: Option<String>,
}

pub async fn register(Valid(form): Valid<RegistrationForm>) -> laravel::Result<Redirect> {
    let visitor = current_visitor()?;
    let value = match &form.estimated_value {
        Some(decimal) => match Money::from_decimal(decimal, &visitor.workspace_currency) {
            Some(amount) => amount.minor,
            None => invalid!(estimated_value => "Enter a valid amount."),
        },
        None => 0,
    };

    let company_name = form.company_name.trim().to_owned();
    let contact_name = form.contact_name.trim().to_owned();
    let workspace_id = visitor.workspace_id;

    let registration = tenancy::run(workspace_id, async || {
        let duplicate = db::query!(
            "SELECT EXISTS (SELECT 1 FROM deal_registrations WHERE workspace_id = {workspace_id}
                AND status = 'pending' AND lower(company_name) = lower({company_name}))"
        )
        .scalar::<bool>()
        .await?
        .unwrap_or(false);
        if duplicate {
            invalid!(company_name => "This company already has a registration waiting for review.");
        }

        let registration = create!(DealRegistration {
            workspace_id,
            partner_id: visitor.partner_id,
            portal_user_id: visitor.portal_user_id,
            company_name: company_name.as_str(),
            contact_name: contact_name.as_str(),
            contact_email: form.contact_email.as_deref(),
            contact_phone: form.contact_phone.as_deref(),
            estimated_value_minor: value,
            currency: visitor.workspace_currency.as_str(),
            expected_close_on: form.expected_close_on,
            notes: form.notes.as_deref(),
        })
        .await?;

        events::record(
            workspace_id,
            Entity::Partner,
            visitor.partner_id,
            "registration_submitted",
            vec![Change::new("company", None, Some(registration.company_name.clone()))],
        )
        .await?;

        Ok(registration)
    })
    .await?;

    notifications::settle(announce(&visitor, &registration).await);
    inertia::flash("toast", "Registration sent. You'll hear back by email.")?;
    Ok(Redirect::back())
}

async fn announce(visitor: &PortalVisitor, registration: &DealRegistration) -> laravel::Result<()> {
    let url = url::to(&tenancy::link(
        visitor.workspace_id,
        &format!("/partners/{}", visitor.partner_id),
    ));
    let value = if registration.estimated_value_minor > 0 {
        money::display(registration.estimated_value_minor, &registration.currency)
    } else {
        String::new()
    };

    if let Some(owner_id) = visitor.partner_owner_id
        && let Some(owner) = User::find(owner_id).await?
    {
        let first = owner.name.split_whitespace().next().unwrap_or("").to_owned();
        mail::to(owner.email.as_str())
            .queue(RegistrationReceivedEmail {
                name: first,
                partner: visitor.partner_name.clone(),
                company: registration.company_name.clone(),
                value: value.clone(),
                workspace: visitor.workspace_name.clone(),
                url: url.clone(),
            })
            .await?;
    }

    let workspace = Workspace::find_or_fail(visitor.workspace_id).await?;
    let mut message = TelegramMessage::titled("🤝", "New deal registration")
        .headline(&registration.company_name)
        .field("Partner", &visitor.partner_name);
    if !value.is_empty() {
        message = message.figure("Estimated", &value);
    }
    notifications::alert(&workspace, AlertTopic::Partners, message.button("Review", &url)).await
}

#[laravel::input]
#[validate(authenticated)]
pub struct InvitationForm {
    #[transform(lowercase)]
    #[validate(required, email, max_length(256))]
    email: String,
    #[validate(required, max_length(128))]
    name: String,
}

pub async fn invite(
    tenant: Tenant,
    Authenticated(inviter): Authenticated<User>,
    Params(params): Params<PartnerParams>,
    Valid(form): Valid<InvitationForm>,
) -> laravel::Result<Redirect> {
    let name = form.name.trim().to_owned();
    let workspace_id = tenant.workspace_id;
    let email = form.email.clone();
    let partner = tenant
        .scope(async || {
            let partner = Partner::query()
                .filter(Partner::workspace_id.eq(workspace_id) & Partner::id.eq(params.partner) & Partner::is_live())
                .first_or_fail()
                .await?;
            let taken = db::query!(
                "SELECT EXISTS (SELECT 1 FROM portal_users WHERE workspace_id = {workspace_id}
                    AND lower(email) = {email} AND deleted_at IS NULL)"
            )
            .scalar::<bool>()
            .await?
            .unwrap_or(false);
            if taken {
                invalid!(email => "This address already has portal access.");
            }
            create!(PortalUser {
                workspace_id,
                partner_id: partner.id,
                email: email.as_str(),
                name: name.as_str(),
                inviter_id: tenant.user_id,
            })
            .await?;
            Ok(partner)
        })
        .await?;

    let first = name.split_whitespace().next().unwrap_or("").to_owned();
    mail::to(form.email.as_str())
        .queue(PortalInvitationEmail {
            name: first,
            partner: partner.name,
            workspace: tenant.name.clone(),
            inviter: inviter.name,
            url: url::to(&format!("/p/{}/login", tenant.slug)),
        })
        .await?;

    inertia::flash("toast", format!("{name} can now use the partner portal."))?;
    Ok(Redirect::back())
}

pub async fn revoke(tenant: Tenant, Params(params): Params<PortalUserParams>) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let mut user = PortalUser::query()
                .filter(
                    PortalUser::workspace_id.eq(tenant.workspace_id)
                        & PortalUser::id.eq(params.portal_user)
                        & PortalUser::is_live(),
                )
                .first_or_fail()
                .await?;
            update!(user {
                deleted_at: Some(laravel::now().timestamp()),
            })
            .await
        })
        .await?;

    inertia::flash("toast", "Portal access removed.")?;
    Ok(Redirect::back())
}

#[laravel::input]
#[validate(authenticated)]
pub struct DecisionForm {
    #[validate(required, max_length(16))]
    decision: String,
    #[validate(max_length(1024))]
    note: Option<String>,
    stage_id: Option<Uuid>,
}

pub async fn decide(
    tenant: Tenant,
    Params(params): Params<RegistrationParams>,
    Valid(form): Valid<DecisionForm>,
) -> laravel::Result<Redirect> {
    if form.decision != "approve" && form.decision != "reject" {
        invalid!(decision => "Choose approve or reject.");
    }

    let registration = tenant
        .scope(async || {
            let mut registration = DealRegistration::query()
                .with(DealRegistration::portal_user)
                .filter(
                    DealRegistration::workspace_id.eq(tenant.workspace_id)
                        & DealRegistration::id.eq(params.registration),
                )
                .first_or_fail()
                .await?;
            if registration.status != RegistrationStatus::Pending {
                invalid!(decision => "This registration was already decided.");
            }
            let (status, deal_id) = if form.decision == "approve" {
                let deal_id = approve(&tenant, &registration, form.stage_id).await?;
                (RegistrationStatus::Approved, Some(deal_id))
            } else {
                (RegistrationStatus::Rejected, None)
            };
            update!(registration {
                status,
                decider_id: Some(tenant.user_id),
                decided_at: Some(laravel::now().timestamp()),
                decision_note: form.note.as_deref(),
                deal_id,
            })
            .await?;
            Ok(registration)
        })
        .await?;

    let approved = registration.status == RegistrationStatus::Approved;
    let verdict = if approved { "approved" } else { "declined" }.to_owned();
    let note = form.note.unwrap_or_default();
    let portal_user = &registration.portal_user;
    let first = portal_user.name.split_whitespace().next().unwrap_or("").to_owned();
    notifications::settle(
        mail::to(portal_user.email.as_str())
            .queue(RegistrationDecisionEmail {
                name: first,
                company: registration.company_name.clone(),
                approved,
                verdict,
                note,
                workspace: tenant.name.clone(),
                url: url::to(&format!("/p/{}", tenant.slug)),
            })
            .await,
    );

    if approved {
        inertia::flash(
            "toast",
            format!("Approved. {} is now a deal.", registration.company_name),
        )?;
    } else {
        inertia::flash("toast", "Registration declined.")?;
    }
    Ok(Redirect::back())
}

async fn approve(tenant: &Tenant, registration: &DealRegistration, stage_id: Option<Uuid>) -> laravel::Result<Uuid> {
    let workspace_id = tenant.workspace_id;
    let partner = Partner::query()
        .filter(Partner::workspace_id.eq(workspace_id) & Partner::id.eq(registration.partner_id))
        .first_or_fail()
        .await?;

    let stage = PipelineStage::query()
        .filter(PipelineStage::workspace_id.eq(workspace_id) & PipelineStage::is_active())
        .when(stage_id.is_some(), |q| {
            q.filter(PipelineStage::id.eq(stage_id.unwrap()))
        })
        .when(stage_id.is_none(), |q| {
            q.order_by(PipelineStage::position).order_by(PipelineStage::id)
        })
        .first()
        .await?;
    let Some(stage) = stage else {
        invalid!(stage_id => "Pick a stage for the new deal.");
    };

    let company_name = registration.company_name.as_str();
    let existing_company_id = db::query!(
        "SELECT id FROM companies WHERE workspace_id = {workspace_id} AND lower(name) = lower({company_name}) AND deleted_at IS NULL LIMIT 1"
    )
    .scalar::<Uuid>()
    .await?;
    let company_id = match existing_company_id {
        Some(id) => id,
        None => {
            create!(Company {
                workspace_id,
                name: company_name,
                owner_id: partner.owner_id,
            })
            .await?
            .id
        }
    };

    let (first, last) = match registration.contact_name.split_once(' ') {
        Some((first, rest)) => (first, Some(rest).filter(|value| !value.is_empty())),
        None => (registration.contact_name.as_str(), None),
    };
    let contact = create!(Contact {
        workspace_id,
        company_id: Some(company_id),
        first_name: first,
        last_name: last,
        email: registration.contact_email.as_deref(),
        phone: registration.contact_phone.as_deref(),
    })
    .await?;

    let owner_id = partner.owner_id.unwrap_or(tenant.user_id);
    let deal = create!(Deal {
        workspace_id,
        pipeline_id: stage.pipeline_id,
        pipeline_stage_id: stage.id,
        title: company_name,
        company_id: Some(company_id),
        contact_id: Some(contact.id),
        partner_id: Some(partner.id),
        owner_id,
        value_minor: registration.estimated_value_minor,
        currency: registration.currency.as_str(),
        expected_close_on: registration.expected_close_on,
        stage_entered_at: laravel::now().timestamp(),
        description: registration.notes.as_deref(),
    })
    .await?;

    actions::deals::record_opening(&deal, tenant.user_id).await?;
    Ok(deal.id)
}

pub async fn for_partner(
    tenant: &Tenant,
    partner_id: Uuid,
) -> laravel::Result<(Vec<PortalUser>, Vec<DealRegistration>)> {
    let users = PortalUser::query()
        .filter(
            PortalUser::workspace_id.eq(tenant.workspace_id)
                & PortalUser::partner_id.eq(partner_id)
                & PortalUser::is_live(),
        )
        .order_by(PortalUser::created_at)
        .get()
        .await?;
    let mut registrations = DealRegistration::query()
        .with(DealRegistration::portal_user)
        .filter(DealRegistration::workspace_id.eq(tenant.workspace_id) & DealRegistration::partner_id.eq(partner_id))
        .order_by(DealRegistration::created_at.desc())
        .limit(50)
        .get()
        .await?;
    registrations.sort_by_key(|registration| registration.status != RegistrationStatus::Pending);
    Ok((users, registrations))
}

fn code_key(workspace_id: Uuid, email: &str) -> String {
    format!("portal-code:{workspace_id}:{email}")
}

fn six_digits() -> String {
    let mut code = String::with_capacity(6);
    while code.len() < 6 {
        let missing = 6 - code.len();
        code.extend(str::random(32).chars().filter(char::is_ascii_digit).take(missing));
    }
    code
}
