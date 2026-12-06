use laravel::db;
use laravel::http::Download;
use laravel::inertia::{self, Page, props};
use laravel::mail::{self, Attachment};
use laravel::model::{create, update};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use laravel::str::Uuid;
use laravel::time::{ToSpan, civil::Date};
use laravel::validation::{ValidRequest, invalid};
use serde::{Deserialize, Serialize};

use crate::actions::workspaces::hash_token;
use crate::http::handlers::lookups;
use crate::mail::QuoteEmail;
use crate::models::{
    Brand, Contact, Deal, DealProduct, Product, Quote, QuoteLine, QuoteStatus, User, Workspace, line_total,
};
use crate::money::{self, Money};
use crate::notifications;
use crate::pdf::{self, Font, PAGE_HEIGHT, PAGE_WIDTH};
use crate::tenancy::{self, Tenant};

#[derive(Deserialize)]
pub struct DealParams {
    deal: Uuid,
}

#[derive(Deserialize)]
pub struct QuoteParams {
    quote: Uuid,
}

#[derive(Deserialize)]
pub struct LineParams {
    quote: Uuid,
    line: Uuid,
}

#[derive(Deserialize)]
pub struct TokenParams {
    token: String,
}

#[derive(Clone, Copy, Debug, Default, Serialize)]
pub struct Approval {
    pub discount_bps: i32,
    pub threshold_bps: Option<i32>,
    pub needed: bool,
}

#[derive(Serialize)]
pub struct QuoteDocument {
    quote: Quote,
    reference: String,
    workspace: String,
    expired: bool,
    token: String,
    brand: Brand,
}

pub async fn store(tenant: Tenant, Params(params): Params<DealParams>) -> laravel::Result<Redirect> {
    let quote = draft(&tenant, params.deal).await?;
    inertia::flash(
        "toast",
        format!("{} drafted. Check the lines, then send it.", quote.reference()),
    )?;
    Ok(Redirect::to(tenant.path(&format!("/quotes/{}", quote.id))))
}

pub async fn draft(tenant: &Tenant, deal_id: Uuid) -> laravel::Result<Quote> {
    tenant
        .scope(async || {
            let deal = Deal::query()
                .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(deal_id) & Deal::is_live())
                .first_or_fail()
                .await?;
            let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
            let number = next_number(tenant.workspace_id).await?;

            let quote = create!(Quote {
                workspace_id: tenant.workspace_id,
                deal_id: deal.id,
                number,
                title: &deal.title,
                currency: &deal.currency,
                tax_bps: workspace.tax_bps,
                valid_until: in_thirty_days(),
                terms: workspace.quote_terms.clone(),
                creator_id: tenant.user_id,
            })
            .await?;

            let lines = DealProduct::query()
                .with(DealProduct::product)
                .filter(DealProduct::workspace_id.eq(tenant.workspace_id) & DealProduct::deal_id.eq(deal.id))
                .filter(DealProduct::is_live())
                .order_by(DealProduct::created_at)
                .order_by(DealProduct::id)
                .get()
                .await?;

            for (position, line) in lines.iter().enumerate() {
                create!(QuoteLine {
                    workspace_id: tenant.workspace_id,
                    quote_id: quote.id,
                    product_id: Some(line.product_id),
                    name: &line.product.name,
                    description: line.product.description.clone(),
                    quantity: line.quantity,
                    unit_price_minor: line.unit_price_minor,
                    currency: &quote.currency,
                    discount_bps: line.discount_bps,
                    total_minor: line.total_minor(),
                    position: position as i32,
                })
                .await?;
            }

            if lines.is_empty() && deal.value_minor > 0 {
                create!(QuoteLine {
                    workspace_id: tenant.workspace_id,
                    quote_id: quote.id,
                    name: &deal.title,
                    quantity: 1,
                    unit_price_minor: deal.value_minor,
                    currency: &quote.currency,
                    total_minor: deal.value_minor,
                })
                .await?;
            }

            recompute(quote).await
        })
        .await
}

pub async fn show(tenant: Tenant, Params(params): Params<QuoteParams>) -> laravel::Result<Page> {
    let page = tenant
        .scope(async || {
            let mut quote = find(&tenant, params.quote).await?;
            quote.load((Quote::deal, Quote::creator)).await?;
            if !tenant.partners {
                quote.deal.partner_id = None;
            }
            load_lines(&mut quote).await?;
            let products = lookups::load(&tenant).await?.products;
            let contact = deal_contact(&tenant, &quote.deal).await?;
            let approval = approval_for(&tenant, &quote).await?;
            let reference = quote.reference();
            let link = public_link(&quote);
            let expired = quote.is_expired(today());
            Ok(props! { approval, quote, reference, link, expired, products, contact })
        })
        .await?;

    Ok(inertia::render("quotes/Show", page))
}

#[laravel::input]
#[validate(authenticated)]
pub struct QuoteDetails {
    #[validate(required, max_length(256))]
    pub title: String,
    pub valid_until: Date,
    #[validate(min_value(0), max_value(100), label = "tax rate")]
    pub tax_percent: Option<Decimal>,
    #[validate(min_value(0))]
    pub discount: Option<Decimal>,
    #[validate(max_length(10000))]
    pub notes: Option<String>,
    #[validate(max_length(20000))]
    pub terms: Option<String>,
}

pub async fn update(
    tenant: Tenant,
    Params(params): Params<QuoteParams>,
    Valid(form): Valid<QuoteDetails>,
) -> laravel::Result<Redirect> {
    edit(&tenant, params.quote, &form).await?;
    inertia::flash("toast", "Quote saved.")?;
    Ok(Redirect::back())
}

pub async fn edit(tenant: &Tenant, id: Uuid, form: &QuoteDetails) -> laravel::Result<Quote> {
    tenant
        .scope(async || {
            let mut quote = editable(tenant, id).await?;
            let tax_bps = match &form.tax_percent {
                Some(percent) => match money::bps_from_percent(percent) {
                    Some(bps) => bps,
                    None => invalid!(tax_percent => "Enter a tax rate between 0 and 100."),
                },
                None => quote.tax_bps,
            };
            let discount_minor = match &form.discount {
                Some(amount) => match Money::from_decimal(amount, &quote.currency) {
                    Some(discount) => discount.minor,
                    None => invalid!(discount => "Enter a valid amount."),
                },
                None => 0,
            };
            update!(quote {
                title: &form.title,
                valid_until: form.valid_until,
                notes: form.notes.clone(),
                terms: form.terms.clone(),
                tax_bps,
                discount_minor,
            })
            .await?;
            recompute(quote).await
        })
        .await
}

#[laravel::input]
#[validate(authenticated)]
pub struct LineForm {
    pub product_id: Option<Uuid>,
    #[validate(max_length(256))]
    pub name: Option<String>,
    #[validate(max_length(5000))]
    pub description: Option<String>,
    #[validate(required, min_value(1), max_value(1000000))]
    pub quantity: i32,
    #[validate(min_value(0))]
    pub unit_price: Option<Decimal>,
    #[validate(min_value(0), max_value(100), label = "discount")]
    pub discount_percent: Option<Decimal>,
}

pub async fn store_line(
    tenant: Tenant,
    Params(params): Params<QuoteParams>,
    Valid(form): Valid<LineForm>,
) -> laravel::Result<Redirect> {
    add_line(&tenant, params.quote, &form).await?;
    Ok(Redirect::back())
}

pub async fn add_line(tenant: &Tenant, id: Uuid, form: &LineForm) -> laravel::Result<Quote> {
    tenant
        .scope(async || {
            let quote = editable(tenant, id).await?;
            let line = line_from(tenant, &quote, form).await?;
            let count = QuoteLine::query()
                .filter(QuoteLine::workspace_id.eq(tenant.workspace_id) & QuoteLine::quote_id.eq(quote.id))
                .count()
                .await?;
            create!(QuoteLine {
                workspace_id: tenant.workspace_id,
                quote_id: quote.id,
                product_id: line.product_id,
                name: &line.name,
                description: line.description.clone(),
                quantity: line.quantity,
                unit_price_minor: line.unit_price_minor,
                currency: &quote.currency,
                discount_bps: line.discount_bps,
                total_minor: line.total_minor,
                position: count as i32,
            })
            .await?;
            recompute(quote).await
        })
        .await
}

pub async fn update_line(
    tenant: Tenant,
    Params(params): Params<LineParams>,
    Valid(form): Valid<LineForm>,
) -> laravel::Result<Redirect> {
    edit_line(&tenant, params.quote, params.line, &form).await?;
    Ok(Redirect::back())
}

pub async fn edit_line(tenant: &Tenant, id: Uuid, line_id: Uuid, form: &LineForm) -> laravel::Result<Quote> {
    tenant
        .scope(async || {
            let quote = editable(tenant, id).await?;
            let mut line = find_line(tenant, &quote, line_id).await?;
            let updated = line_from(tenant, &quote, form).await?;
            update!(line {
                product_id: updated.product_id,
                name: &updated.name,
                description: updated.description.clone(),
                quantity: updated.quantity,
                unit_price_minor: updated.unit_price_minor,
                discount_bps: updated.discount_bps,
                total_minor: updated.total_minor,
            })
            .await?;
            recompute(quote).await
        })
        .await
}

pub async fn destroy_line(tenant: Tenant, Params(params): Params<LineParams>) -> laravel::Result<Redirect> {
    remove_line(&tenant, params.quote, params.line).await?;
    Ok(Redirect::back())
}

pub async fn remove_line(tenant: &Tenant, id: Uuid, line_id: Uuid) -> laravel::Result<Quote> {
    tenant
        .scope(async || {
            let quote = editable(tenant, id).await?;
            find_line(tenant, &quote, line_id).await?.delete().await?;
            recompute(quote).await
        })
        .await
}

#[laravel::input]
#[validate(authenticated)]
pub struct Sending {
    #[validate(email, max_length(256))]
    pub email: Option<String>,
    #[validate(max_length(5000))]
    pub message: Option<String>,
}

pub async fn send(
    tenant: Tenant,
    Authenticated(user): Authenticated<User>,
    Params(params): Params<QuoteParams>,
    Valid(form): Valid<Sending>,
) -> laravel::Result<Redirect> {
    let (quote, link) = publish(&tenant, params.quote).await?;
    match form.email.as_deref().map(str::to_lowercase) {
        Some(email) => {
            send_mail(
                &tenant,
                &quote,
                link.as_deref().unwrap_or_default(),
                &user,
                &email,
                form.message.as_deref(),
            )
            .await?;
            inertia::flash("toast", format!("{} sent to {email}.", quote.reference()))?;
        }
        None => inertia::flash("toast", format!("{} is ready to share.", quote.reference()))?,
    }
    Ok(Redirect::back())
}

pub async fn send_mail(
    tenant: &Tenant,
    quote: &Quote,
    link: &str,
    sender: &User,
    to: &str,
    message: Option<&str>,
) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
    let (document, name) = document(tenant.workspace_id, quote.id).await?;
    notifications::settle(
        mail::to(to)
            .queue(QuoteEmail {
                pdf: Attachment::from_bytes(document, name).content_type("application/pdf"),
                reply_to: mail::Address::new(&sender.email).with_name(&sender.name),
                workspace: workspace.name,
                sender: sender.name.clone(),
                reference: quote.reference(),
                title: quote.title.clone(),
                total: money::display(quote.total_minor, &quote.currency),
                valid_on: quote.valid_until.strftime("%-d %B %Y").to_string(),
                message: message.unwrap_or_default().to_owned(),
                url: link.to_owned(),
            })
            .await,
    );
    Ok(())
}

pub async fn publish(tenant: &Tenant, id: Uuid) -> laravel::Result<(Quote, Option<String>)> {
    let quote = tenant
        .scope(async || {
            let mut quote = lock(tenant, id).await?;
            if matches!(quote.status, QuoteStatus::Accepted | QuoteStatus::Declined) {
                invalid!(quote => "This quote already has an answer. Revise it to send a new one.");
            }
            let has_lines = QuoteLine::query()
                .filter(QuoteLine::workspace_id.eq(tenant.workspace_id) & QuoteLine::quote_id.eq(quote.id))
                .exists()
                .await?;
            if !has_lines {
                invalid!(quote => "Add at least one line before sending.");
            }

            let now = laravel::now().timestamp();
            let approval = approval_for(tenant, &quote).await?;
            if approval.needed && !tenant.role.can_manage_workspace() {
                invalid!(quote => format!(
                    "A {} discount needs a manager's approval before this quote goes out.",
                    money::display_bps(approval.discount_bps)
                ));
            }
            let (approved_at, approver_id, approved_discount_bps, approval_requested_at, approval_requester_id) =
                if approval.needed {
                    (Some(now), Some(tenant.user_id), Some(approval.discount_bps), None, None)
                } else {
                    (
                        quote.approved_at,
                        quote.approver_id,
                        quote.approved_discount_bps,
                        quote.approval_requested_at,
                        quote.approval_requester_id,
                    )
                };
            let token = match quote.public_token.as_deref() {
                Some(token) => token.to_owned(),
                None => laravel::str::random(32),
            };
            let sent_at = quote.sent_at.unwrap_or(now);
            update!(quote {
                status: QuoteStatus::Sent,
                sent_at: Some(sent_at),
                approved_at,
                approver_id,
                approved_discount_bps,
                approval_requested_at,
                approval_requester_id,
                public_token: Some(token.as_str()),
                token_hash: Some(hash_token(&token)),
            })
            .await?;
            Ok(quote)
        })
        .await?;

    let link = public_link(&quote);
    Ok((quote, link))
}

pub async fn revise(tenant: Tenant, Params(params): Params<QuoteParams>) -> laravel::Result<Redirect> {
    let revised = redraft(&tenant, params.quote).await?;
    inertia::flash(
        "toast",
        format!("{} drafted from the earlier quote.", revised.reference()),
    )?;
    Ok(Redirect::to(tenant.path(&format!("/quotes/{}", revised.id))))
}

pub async fn redraft(tenant: &Tenant, id: Uuid) -> laravel::Result<Quote> {
    tenant
        .scope(async || {
            let mut original = lock(tenant, id).await?;
            load_lines(&mut original).await?;
            let number = next_number(tenant.workspace_id).await?;
            let copy = create!(Quote {
                workspace_id: tenant.workspace_id,
                deal_id: original.deal_id,
                number,
                title: &original.title,
                currency: &original.currency,
                discount_minor: original.discount_minor,
                tax_bps: original.tax_bps,
                valid_until: in_thirty_days(),
                notes: original.notes.clone(),
                terms: original.terms.clone(),
                creator_id: tenant.user_id,
            })
            .await?;
            for line in original.lines.iter() {
                create!(QuoteLine {
                    workspace_id: tenant.workspace_id,
                    quote_id: copy.id,
                    product_id: line.product_id,
                    name: &line.name,
                    description: line.description.clone(),
                    quantity: line.quantity,
                    unit_price_minor: line.unit_price_minor,
                    currency: &copy.currency,
                    discount_bps: line.discount_bps,
                    total_minor: line.total_minor,
                    position: line.position,
                })
                .await?;
            }
            recompute(copy).await
        })
        .await
}

pub async fn destroy(tenant: Tenant, Params(params): Params<QuoteParams>) -> laravel::Result<Redirect> {
    let deal_id = remove(&tenant, params.quote).await?;
    inertia::flash("toast", "Quote deleted.")?;
    Ok(Redirect::to(tenant.path(&format!("/deals/{deal_id}"))))
}

pub async fn remove(tenant: &Tenant, id: Uuid) -> laravel::Result<Uuid> {
    tenant
        .scope(async || {
            let mut quote = lock(tenant, id).await?;
            if quote.status == QuoteStatus::Accepted {
                invalid!(quote => "An accepted quote is kept as a record.");
            }
            update!(quote {
                deleted_at: laravel::now()
            })
            .await?;
            Ok(quote.deal_id)
        })
        .await
}

pub async fn load(tenant: &Tenant, id: Uuid) -> laravel::Result<Quote> {
    tenant
        .scope(async || {
            let mut quote = find(tenant, id).await?;
            load_lines(&mut quote).await?;
            Ok(quote)
        })
        .await
}

pub async fn show_public(Params(params): Params<TokenParams>) -> laravel::Result<Page> {
    let document = public_document(&params.token).await?;
    Ok(inertia::render("quotes/Public", props! { document }))
}

pub async fn print(tenant: Tenant, Params(params): Params<QuoteParams>) -> laravel::Result<Page> {
    let document = tenant
        .scope(async || {
            let mut quote = find(&tenant, params.quote).await?;
            load_lines(&mut quote).await?;
            let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
            Ok(QuoteDocument {
                reference: quote.reference(),
                workspace: tenant.name.clone(),
                expired: quote.is_expired(today()),
                token: String::new(),
                brand: workspace.brand(),
                quote,
            })
        })
        .await?;
    Ok(inertia::render("quotes/Public", props! { document, printing => true }))
}

#[laravel::input]
#[validate(anyone)]
pub struct Answer {
    #[validate(required, one_of("accept", "decline"))]
    pub decision: String,
    #[validate(max_length(128))]
    pub name: Option<String>,
    #[validate(email, max_length(256))]
    pub email: Option<String>,
    #[serde(default)]
    pub agree: bool,
    #[validate(max_length(256))]
    pub reason: Option<String>,
}

pub async fn answer_public(
    Params(params): Params<TokenParams>,
    input: ValidRequest<Answer>,
) -> laravel::Result<Redirect> {
    let (form, request) = input.into_parts();
    let ip = request.ip().to_string();
    let accepting = form.decision == "accept";
    let name = form.name.as_deref().map(str::trim).filter(|name| !name.is_empty());
    let email = form
        .email
        .as_deref()
        .map(str::to_lowercase)
        .filter(|email| !email.is_empty());
    if accepting {
        if name.is_none() {
            invalid!(name => "The name field is required.");
        }
        if email.is_none() {
            invalid!(email => "The email field is required.");
        }
        if !form.agree {
            invalid!(agree => "The Agreement field must be accepted.");
        }
    }

    let limit = Limit::per_minute(10);
    let key = format!("quote-answer:{ip}");
    rate_limit::check(&key, limit).await??;
    rate_limit::hit(&key, limit).await?;

    let found = by_token(&params.token).await?;
    let token_hash = found.token_hash.clone().unwrap_or_default();
    let quote = tenancy::run(found.workspace_id, async || {
        let mut quote = Quote::query()
            .filter(Quote::workspace_id.eq(found.workspace_id) & Quote::id.eq(found.id))
            .filter(Quote::token_hash.eq(token_hash.as_str()) & Quote::is_live())
            .lock_for_update()
            .first_or_fail()
            .await?;
        if quote.status != QuoteStatus::Sent {
            invalid!(decision => "This quote already has an answer.");
        }
        if quote.is_expired(today()) {
            invalid!(decision => "This quote has expired. Ask for a fresh one.");
        }
        let now = laravel::now().timestamp();
        if accepting {
            update!(quote {
                status: QuoteStatus::Accepted,
                accepted_at: Some(now),
                accepted_name: name,
                accepted_email: email.clone(),
                accepted_ip: Some(ip.as_str()),
            })
            .await?;
        } else {
            update!(quote {
                status: QuoteStatus::Declined,
                declined_at: Some(now),
                declined_reason: form.reason.clone(),
            })
            .await?;
        }
        Ok(quote)
    })
    .await?;

    match quote.status {
        QuoteStatus::Accepted => {
            notifications::settle(notifications::quote_accepted(quote.workspace_id, quote.id).await)
        }
        QuoteStatus::Declined => {
            notifications::settle(notifications::quote_declined(quote.workspace_id, quote.id).await)
        }
        _ => {}
    }
    Ok(Redirect::back())
}

async fn by_token(token: &str) -> laravel::Result<Quote> {
    let hash = hash_token(token);
    let quote = tenancy::by_token_hash(&hash, async || {
        Quote::query()
            .filter(Quote::token_hash.eq(hash.as_str()) & Quote::is_live())
            .first_or_fail()
            .await
    })
    .await?;
    if quote.status == QuoteStatus::Draft {
        laravel::abort!(404);
    }
    Ok(quote)
}

async fn public_document(token: &str) -> laravel::Result<QuoteDocument> {
    let found = by_token(token).await?;
    tenancy::run(found.workspace_id, async || {
        let mut quote = Quote::query()
            .filter(Quote::workspace_id.eq(found.workspace_id) & Quote::id.eq(found.id))
            .first_or_fail()
            .await?;
        load_lines(&mut quote).await?;
        if quote.viewed_at.is_none() {
            update!(quote {
                viewed_at: laravel::now()
            })
            .await?;
        }
        let workspace = Workspace::find_or_fail(quote.workspace_id).await?;
        if !workspace.is_available() {
            laravel::abort!(404);
        }
        Ok(QuoteDocument {
            reference: quote.reference(),
            workspace: workspace.name.clone(),
            expired: quote.is_expired(today()),
            token: token.to_owned(),
            brand: workspace.brand(),
            quote,
        })
    })
    .await
}

async fn recompute(mut quote: Quote) -> laravel::Result<Quote> {
    let (workspace_id, quote_id) = (quote.workspace_id, quote.id);
    let subtotal = db::query!(
        "SELECT coalesce(sum(total_minor), 0)::bigint FROM quote_lines WHERE workspace_id = {workspace_id} AND quote_id = {quote_id}"
    )
    .scalar::<i64>()
    .await?
    .unwrap_or(0);
    let discount = quote.discount_minor.min(subtotal);
    let taxable = subtotal - discount;
    let tax = money::saturate(money::divide_rounded(
        i128::from(taxable) * i128::from(quote.tax_bps),
        10_000,
    ));
    update!(quote {
        subtotal_minor: subtotal,
        discount_minor: discount,
        tax_minor: tax,
        total_minor: taxable + tax,
    })
    .await?;
    Ok(quote)
}

struct Drafted {
    product_id: Option<Uuid>,
    name: String,
    description: Option<String>,
    quantity: i32,
    unit_price_minor: i64,
    discount_bps: i32,
    total_minor: i64,
}

async fn line_from(tenant: &Tenant, quote: &Quote, form: &LineForm) -> laravel::Result<Drafted> {
    let mut line = Drafted {
        product_id: form.product_id,
        name: String::new(),
        description: form.description.clone(),
        quantity: form.quantity,
        unit_price_minor: 0,
        discount_bps: 0,
        total_minor: 0,
    };

    if let Some(product_id) = form.product_id {
        let product = Product::query()
            .filter(Product::workspace_id.eq(tenant.workspace_id) & Product::id.eq(product_id))
            .first()
            .await?;
        let Some(product) = product else {
            invalid!(product_id => "Pick a product in this workspace.");
        };
        if product.currency != quote.currency && form.unit_price.is_none() {
            invalid!(unit_price => format!(
                "{} is priced in {}. Enter its price in {}.",
                product.name, product.currency, quote.currency
            ));
        }
        line.name = product.name.clone();
        line.unit_price_minor = product.price_minor;
        if line.description.is_none() {
            line.description = product.description.clone();
        }
    }
    if let Some(name) = form.name.as_deref().map(str::trim).filter(|name| !name.is_empty()) {
        line.name = name.to_owned();
    }
    if line.name.is_empty() {
        invalid!(name => "Name the line or pick a product.");
    }
    if let Some(price) = &form.unit_price {
        match Money::from_decimal(price, &quote.currency) {
            Some(price) => line.unit_price_minor = price.minor,
            None => invalid!(unit_price => "Enter a valid price."),
        }
    }
    if let Some(percent) = &form.discount_percent {
        match money::bps_from_percent(percent) {
            Some(bps) => line.discount_bps = bps,
            None => invalid!(discount_percent => "Enter a discount between 0 and 100."),
        }
    }
    line.total_minor = line_total(line.quantity, line.unit_price_minor, line.discount_bps);
    Ok(line)
}

async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Quote> {
    Quote::query()
        .filter(Quote::workspace_id.eq(tenant.workspace_id) & Quote::id.eq(id) & Quote::is_live())
        .first_or_fail()
        .await
}

async fn lock(tenant: &Tenant, id: Uuid) -> laravel::Result<Quote> {
    Quote::query()
        .filter(Quote::workspace_id.eq(tenant.workspace_id) & Quote::id.eq(id) & Quote::is_live())
        .lock_for_update()
        .first_or_fail()
        .await
}

async fn editable(tenant: &Tenant, id: Uuid) -> laravel::Result<Quote> {
    let quote = lock(tenant, id).await?;
    if quote.status != QuoteStatus::Draft {
        invalid!(quote => "Sent quotes are fixed. Revise it to make changes.");
    }
    Ok(quote)
}

async fn editable_or_sent(tenant: &Tenant, id: Uuid) -> laravel::Result<Quote> {
    let quote = lock(tenant, id).await?;
    if !matches!(quote.status, QuoteStatus::Draft | QuoteStatus::Sent) {
        invalid!(quote => "This quote already has an answer.");
    }
    Ok(quote)
}

async fn find_line(tenant: &Tenant, quote: &Quote, id: Uuid) -> laravel::Result<QuoteLine> {
    QuoteLine::query()
        .filter(QuoteLine::workspace_id.eq(tenant.workspace_id) & QuoteLine::quote_id.eq(quote.id))
        .filter(QuoteLine::id.eq(id))
        .first_or_fail()
        .await
}

async fn load_lines(quote: &mut Quote) -> laravel::Result<()> {
    let workspace_id = quote.workspace_id;
    quote
        .load(Quote::lines.query(|lines| {
            lines
                .filter(QuoteLine::workspace_id.eq(workspace_id))
                .order_by(QuoteLine::position)
                .order_by(QuoteLine::id)
        }))
        .await
}

async fn deal_contact(tenant: &Tenant, deal: &Deal) -> laravel::Result<Option<Contact>> {
    let Some(contact_id) = deal.contact_id else {
        return Ok(None);
    };
    Contact::query()
        .filter(Contact::workspace_id.eq(tenant.workspace_id) & Contact::id.eq(contact_id))
        .first()
        .await
}

fn public_link(quote: &Quote) -> Option<String> {
    let token = quote.public_token.as_ref()?;
    Some(format!(
        "{}/q/{}",
        laravel::config().app.url.trim_end_matches('/'),
        token.as_str()
    ))
}

async fn next_number(workspace_id: Uuid) -> laravel::Result<i32> {
    db::query!(
        "UPDATE workspaces SET last_quote_number = last_quote_number + 1 WHERE id = {workspace_id} RETURNING last_quote_number"
    )
    .scalar::<i32>()
    .await?
    .ok_or_else(|| laravel::abort_with(404, "workspace not found"))
}

fn today() -> Date {
    laravel::now().date()
}

fn in_thirty_days() -> Date {
    laravel::now().plus(30.days()).date()
}

const PAGE_MARGIN: f64 = 48.0;
const PAGE_BOTTOM: f64 = PAGE_HEIGHT - 56.0;

pub async fn document(workspace_id: Uuid, quote_id: Uuid) -> laravel::Result<(Vec<u8>, String)> {
    let (quote, workspace, buyer) = tenancy::run(workspace_id, async || {
        let workspace = Workspace::find_or_fail(workspace_id).await?;
        let mut quote = Quote::query()
            .with(Quote::deal)
            .filter(Quote::workspace_id.eq(workspace_id) & Quote::id.eq(quote_id) & Quote::is_live())
            .first_or_fail()
            .await?;
        quote.deal.load((Deal::company, Deal::contact)).await?;
        load_lines(&mut quote).await?;
        let mut buyer = Vec::new();
        if let Some(company) = quote.deal.company.as_ref() {
            buyer.push(company.name.clone());
        }
        if let Some(contact) = quote.deal.contact.as_ref() {
            buyer.push(contact.full_name());
            if let Some(email) = &contact.email {
                buyer.push(email.clone());
            }
        }
        Ok((quote, workspace, buyer))
    })
    .await?;

    let name = format!("{}.pdf", quote.reference());
    Ok((render_quote(&quote, &workspace, &buyer), name))
}

fn render_quote(quote: &Quote, workspace: &Workspace, buyer: &[String]) -> Vec<u8> {
    let mut document = pdf::Document::new();
    document.add_page();
    let mut current = 0;
    let right = PAGE_WIDTH - PAGE_MARGIN;
    let mut y = PAGE_MARGIN + 10.0;
    let amount = |minor: i64| money::display(minor, &quote.currency);
    let mut room = |document: &mut pdf::Document, y: &mut f64, needed: f64| {
        if *y + needed > PAGE_BOTTOM {
            document.add_page();
            current = document.page_count() - 1;
            *y = PAGE_MARGIN + 10.0;
        }
        current
    };

    let mut page = document.page(0);
    page.text(PAGE_MARGIN, y, Font::Bold, 18.0, &workspace.name);
    page.text_right(right, y, Font::Bold, 18.0, &format!("Quote {}", quote.reference()));
    y += 22.0;
    page.text(PAGE_MARGIN, y, Font::Regular, 11.0, &quote.title);
    let issued = quote.sent_at.unwrap_or(quote.created_at);
    page.text_right(
        right,
        y,
        Font::Regular,
        10.0,
        &format!("Issued {}", issued.strftime("%-d %B %Y")),
    );
    y += 15.0;
    page.text_right(
        right,
        y,
        Font::Regular,
        10.0,
        &format!("Valid until {}", quote.valid_until.strftime("%-d %B %Y")),
    );
    if !buyer.is_empty() {
        y += 12.0;
        page.text(PAGE_MARGIN, y, Font::Bold, 9.0, "PREPARED FOR");
        for line in buyer {
            y += 13.0;
            page.text(PAGE_MARGIN, y, Font::Regular, 10.0, line);
        }
    }
    y += 28.0;

    let columns = [
        ("Qty", 340.0),
        ("Unit price", 425.0),
        ("Discount", 480.0),
        ("Total", right),
    ];
    page.fill(PAGE_MARGIN, y - 12.0, right - PAGE_MARGIN, 18.0, 0.94);
    page.text(PAGE_MARGIN + 6.0, y, Font::Bold, 9.0, "ITEM");
    for (label, column) in columns {
        page.text_right(column - 6.0, y, Font::Bold, 9.0, &label.to_uppercase());
    }
    y += 20.0;

    for line in quote.lines.iter() {
        let description = match line.description.as_deref().map(str::trim) {
            Some(text) if !text.is_empty() => pdf::wrap(
                line.description.as_deref().unwrap_or_default(),
                Font::Regular,
                8.5,
                260.0,
            ),
            _ => Vec::new(),
        };
        let index = room(&mut document, &mut y, 16.0 + description.len() as f64 * 11.0);
        let mut page = document.page(index);
        for (row, name) in pdf::wrap(&line.name, Font::Regular, 10.0, 260.0).iter().enumerate() {
            page.text(PAGE_MARGIN + 6.0, y, Font::Regular, 10.0, name);
            if row == 0 {
                let discount = if line.discount_bps > 0 {
                    money::display_bps(line.discount_bps)
                } else {
                    String::new()
                };
                let values = [
                    line.quantity.to_string(),
                    amount(line.unit_price_minor),
                    discount,
                    amount(line.total_minor),
                ];
                for (value, (_, column)) in values.iter().zip(columns) {
                    page.text_right(column - 6.0, y, Font::Regular, 10.0, value);
                }
            }
            y += 13.0;
        }
        for text in &description {
            page.text(PAGE_MARGIN + 6.0, y, Font::Regular, 8.5, text);
            y += 11.0;
        }
        y += 4.0;
        page.line(PAGE_MARGIN, y - 8.0, right, y - 8.0, 0.5, 0.85);
    }

    let index = room(&mut document, &mut y, 90.0);
    let mut page = document.page(index);
    y += 8.0;
    let mut totals = vec![("Subtotal".to_owned(), amount(quote.subtotal_minor))];
    if quote.discount_minor > 0 {
        totals.push(("Discount".to_owned(), format!("-{}", amount(quote.discount_minor))));
    }
    if quote.tax_bps > 0 {
        totals.push((
            format!("Tax {}", money::display_bps(quote.tax_bps)),
            amount(quote.tax_minor),
        ));
    }
    for (label, value) in &totals {
        page.text(360.0, y, Font::Regular, 10.0, label);
        page.text_right(right - 6.0, y, Font::Regular, 10.0, value);
        y += 15.0;
    }
    page.line(360.0, y - 9.0, right, y - 9.0, 0.8, 0.2);
    y += 4.0;
    page.text(360.0, y, Font::Bold, 12.0, "Total");
    page.text_right(right - 6.0, y, Font::Bold, 12.0, &amount(quote.total_minor));
    y += 30.0;

    for (title, text) in [("NOTES", &quote.notes), ("TERMS", &quote.terms)] {
        let Some(text) = text.as_deref().filter(|text| !text.trim().is_empty()) else {
            continue;
        };
        let index = room(&mut document, &mut y, 30.0);
        document.page(index).text(PAGE_MARGIN, y, Font::Bold, 9.0, title);
        y += 14.0;
        for line in pdf::wrap(text, Font::Regular, 9.5, right - PAGE_MARGIN) {
            let index = room(&mut document, &mut y, 13.0);
            document.page(index).text(PAGE_MARGIN, y, Font::Regular, 9.5, &line);
            y += 13.0;
        }
        y += 12.0;
    }

    if let Some(link) = public_link(quote) {
        let index = room(&mut document, &mut y, 20.0);
        document.page(index).text(
            PAGE_MARGIN,
            y,
            Font::Regular,
            9.0,
            &format!("Accept or decline online: {link}"),
        );
    }

    document.bytes()
}

pub async fn download(tenant: Tenant, Params(params): Params<QuoteParams>) -> laravel::Result<Download> {
    tenant.scope(async || find(&tenant, params.quote).await).await?;
    let (body, name) = document(tenant.workspace_id, params.quote).await?;
    Ok(Download::new(name, body))
}

pub async fn download_public(Params(params): Params<TokenParams>) -> laravel::Result<Download> {
    let view = public_document(&params.token).await?;
    let (body, name) = document(view.quote.workspace_id, view.quote.id).await?;
    Ok(Download::new(name, body))
}

pub async fn approval_for(tenant: &Tenant, quote: &Quote) -> laravel::Result<Approval> {
    let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
    let (workspace_id, quote_id) = (tenant.workspace_id, quote.id);
    let gross = db::query!(
        "SELECT coalesce(sum(unit_price_minor * quantity), 0)::bigint FROM quote_lines WHERE workspace_id = {workspace_id} AND quote_id = {quote_id}"
    )
    .scalar::<i64>()
    .await?
    .unwrap_or(0);

    let mut approval = Approval {
        threshold_bps: workspace.quote_approval_bps,
        ..Approval::default()
    };
    let net = quote.subtotal_minor - quote.discount_minor;
    if gross > 0 && net < gross {
        approval.discount_bps = (i128::from(gross - net) * 10_000 / i128::from(gross)) as i32;
    }
    let approved = quote.approved_at.is_some()
        && quote
            .approved_discount_bps
            .is_some_and(|approved| approval.discount_bps <= approved);
    approval.needed = approval
        .threshold_bps
        .is_some_and(|threshold| approval.discount_bps > threshold)
        && !approved;
    Ok(approval)
}

pub async fn request_approval(
    tenant: Tenant,
    Authenticated(requester): Authenticated<User>,
    Params(params): Params<QuoteParams>,
) -> laravel::Result<Redirect> {
    let (reference, discount) = tenant
        .scope(async || {
            let mut quote = editable_or_sent(&tenant, params.quote).await?;
            let approval = approval_for(&tenant, &quote).await?;
            if !approval.needed {
                invalid!(quote => "This quote does not need approval.");
            }
            update!(quote {
                approval_requested_at: laravel::now(),
                approval_requester_id: Some(tenant.user_id),
            })
            .await?;
            Ok((quote.reference(), approval.discount_bps))
        })
        .await?;

    notifications::settle(
        notifications::quote_approval(
            tenant.workspace_id,
            params.quote,
            None,
            &format!("{reference} needs your approval"),
            &format!(
                "{} asks to send it with a {} discount.",
                requester.name,
                money::display_bps(discount)
            ),
        )
        .await,
    );
    inertia::flash("toast", "Approval requested. Managers have been told.")?;
    Ok(Redirect::back())
}

pub async fn approve(
    tenant: Tenant,
    approver: Authenticated<User>,
    params: Params<QuoteParams>,
) -> laravel::Result<Redirect> {
    answer_approval(tenant, approver, params, true).await
}

pub async fn decline_approval(
    tenant: Tenant,
    approver: Authenticated<User>,
    params: Params<QuoteParams>,
) -> laravel::Result<Redirect> {
    answer_approval(tenant, approver, params, false).await
}

async fn answer_approval(
    tenant: Tenant,
    Authenticated(approver): Authenticated<User>,
    Params(params): Params<QuoteParams>,
    approving: bool,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let (reference, requester) = tenant
        .scope(async || {
            let mut quote = editable_or_sent(&tenant, params.quote).await?;
            if quote.approval_requested_at.is_none() {
                invalid!(quote => "Nobody has asked to approve this quote.");
            }
            let requester = quote.approval_requester_id;
            if approving {
                let approval = approval_for(&tenant, &quote).await?;
                update!(quote {
                    approval_requested_at: None,
                    approved_at: laravel::now(),
                    approver_id: Some(tenant.user_id),
                    approved_discount_bps: Some(approval.discount_bps),
                })
                .await?;
            } else {
                update!(quote {
                    approval_requested_at: None,
                })
                .await?;
            }
            Ok((quote.reference(), requester))
        })
        .await?;

    if let Some(requester) = requester.filter(|requester| *requester != tenant.user_id) {
        let (title, body) = if approving {
            (
                format!("{reference} was approved"),
                format!("{} approved the discount. You can send it now.", approver.name),
            )
        } else {
            (
                format!("{reference} was not approved"),
                format!("{} declined the discount. Change it and ask again.", approver.name),
            )
        };
        notifications::settle(
            notifications::quote_approval(tenant.workspace_id, params.quote, Some(requester), &title, &body).await,
        );
    }
    let toast = if approving {
        format!("{reference} approved.")
    } else {
        format!("{reference} sent back.")
    };
    inertia::flash("toast", toast)?;
    Ok(Redirect::back())
}
