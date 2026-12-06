mod support;

use app::actions::workspaces::hash_token;
use app::models::{
    Activity, ApiToken, Channel, Commission, Company, Contact, Deal, DealProduct, Message, MessageStatus, Object,
    ObjectType, Partner, Product, Quote, QuoteLine, Tag, TokenAbility,
};
use laravel::model::create;
use laravel::testing::prelude::*;
use support::{
    company as make_company, contact, deal as make_deal, owner_with_workspace, partner as make_partner,
    product as make_product, reload, stages,
};

async fn token(user_id: laravel::str::Uuid, workspace_id: laravel::str::Uuid, plain: &str) -> laravel::Result<()> {
    token_with_ability(user_id, workspace_id, plain, TokenAbility::Read).await
}

async fn token_with_ability(
    user_id: laravel::str::Uuid,
    workspace_id: laravel::str::Uuid,
    plain: &str,
    ability: TokenAbility,
) -> laravel::Result<()> {
    app::tenancy::run(workspace_id, async || {
        create!(ApiToken {
            workspace_id,
            user_id,
            name: "Test integration",
            prefix: "noria_test",
            token_hash: hash_token(plain),
            ability,
        })
        .await?;
        Ok(())
    })
    .await
}

#[laravel::test]
async fn contact_creation_requires_a_write_token_and_returns_the_created_record(
    app: Application,
) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let read = "noria_read_contact_token";
    let write = "noria_write_contact_token";
    token_with_ability(owner.id, workspace.id, read, TokenAbility::Read).await?;
    token_with_ability(owner.id, workspace.id, write, TokenAbility::Write).await?;

    app.post("/api/v1/contacts")
        .token(read)
        .json(json!({"first_name":"Amina"}))
        .await
        .assert_forbidden();

    let response = app
        .post("/api/v1/contacts")
        .token(write)
        .json(json!({"first_name":"Amina", "email":"AMINA@example.com", "tags":["Prospect"]}))
        .await;
    response
        .assert_created()
        .assert_json_path("data.first_name", "Amina")
        .assert_json_path("data.email", "amina@example.com")
        .assert_json_count_at("fields", 0)
        .assert_json_path("tags.0.name", "Prospect");
    let person = reload(&workspace, async || {
        Contact::query()
            .filter(Contact::workspace_id.eq(workspace.id) & Contact::email.eq("amina@example.com"))
            .first_or_fail()
            .await
    })
    .await?;
    app.patch(format!("/api/v1/contacts/{}", person.id))
        .token(write)
        .json(json!({"last_name":"Otieno"}))
        .await
        .assert_ok()
        .assert_json_path("data.last_name", "Otieno")
        .assert_json_path("data.email", "amina@example.com")
        .assert_json_path("tags.0.name", "Prospect");
    app.delete(format!("/api/v1/contacts/{}", person.id))
        .token(write)
        .await
        .assert_no_content();
    app.get(format!("/api/v1/contacts/{}", person.id))
        .token(write)
        .await
        .assert_not_found();
    app.post(format!("/api/v1/contacts/{}/restoration", person.id))
        .token(write)
        .await
        .assert_no_content();
    app.get(format!("/api/v1/contacts/{}", person.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.email", "amina@example.com");
    Ok(())
}

#[laravel::test]
async fn companies_api_supports_tenant_scoped_crud_for_write_tokens(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let read = "noria_read_company_token";
    let write = "noria_write_company_token";
    token_with_ability(owner.id, workspace.id, read, TokenAbility::Read).await?;
    token_with_ability(owner.id, workspace.id, write, TokenAbility::Write).await?;

    app.post("/api/v1/companies")
        .token(read)
        .json(json!({"name":"Northwind"}))
        .await
        .assert_forbidden();
    app.post("/api/v1/companies")
        .token(write)
        .json(json!({"name":"Northwind", "email":"OPS@NORTHWIND.test", "city":"Nairobi", "tags":["Customer"]}))
        .await
        .assert_created()
        .assert_json_path("data.name", "Northwind")
        .assert_json_path("data.email", "ops@northwind.test")
        .assert_json_path("tags.0.name", "Customer");

    let company = reload(&workspace, async || {
        Company::query()
            .filter(Company::workspace_id.eq(workspace.id) & Company::name.eq("Northwind"))
            .first_or_fail()
            .await
    })
    .await?;
    app.get("/api/v1/companies?q=Northwind")
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.name", "Northwind");
    let tag = reload(&workspace, async || {
        Tag::query()
            .filter(Tag::workspace_id.eq(workspace.id) & Tag::name.eq("Customer"))
            .first_or_fail()
            .await
    })
    .await?;
    app.get(format!("/api/v1/companies?tag_id={}", tag.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.name", "Northwind");
    app.get("/api/v1/companies?updated_since=2999-01-01T00:00:00Z")
        .token(read)
        .await
        .assert_ok()
        .assert_json_count_at("data", 0);
    app.get("/api/v1/search?q=Northwind")
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("results.0.title", "Northwind");
    app.get("/api/v1/tags")
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.name", "Customer");
    app.get(format!("/api/v1/companies/{}", company.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.city", "Nairobi");

    app.patch(format!("/api/v1/companies/{}", company.id))
        .token(write)
        .json(json!({"city":"Mombasa"}))
        .await
        .assert_ok()
        .assert_json_path("data.city", "Mombasa")
        .assert_json_path("data.email", "ops@northwind.test");
    app.delete(format!("/api/v1/companies/{}", company.id))
        .token(write)
        .await
        .assert_no_content();
    app.get(format!("/api/v1/companies/{}", company.id))
        .token(read)
        .await
        .assert_not_found();

    let (_other_owner, other_workspace) = owner_with_workspace("Outside").await?;
    let outside = make_company(&other_workspace, "Outside company").await?;
    app.get(format!("/api/v1/companies/{}", outside.id))
        .token(read)
        .await
        .assert_not_found();
    Ok(())
}

#[laravel::test]
async fn deals_api_lists_filters_and_shows_only_workspace_records(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let read = "noria_read_deal_token";
    let write = "noria_write_deal_token";
    token_with_ability(owner.id, workspace.id, read, TokenAbility::Read).await?;
    token_with_ability(owner.id, workspace.id, write, TokenAbility::Write).await?;
    let current = make_deal(&workspace, &owner, "Renewal", 10000, None).await?;
    app::tenancy::run(workspace.id, async || {
        create!(Message {
            workspace_id: workspace.id,
            deal_id: current.id,
            channel: Channel::Sms,
            direction: "outbound",
            provider: "test",
            subject: "API SMS",
            status: MessageStatus::Delivered,
            sent_at: laravel::now().timestamp(),
        })
        .await
    })
    .await?;

    app.get("/api/v1/deals?q=Renewal")
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.title", "Renewal")
        .assert_json_path("data.0.value_minor", 10000);
    app.get(format!("/api/v1/deals/{}", current.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.title", "Renewal")
        .assert_json_count_at("fields", 0)
        .assert_json_count_at("tags", 0);
    app.get(format!("/api/v1/messages?channel=sms&deal_id={}", current.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.subject", "API SMS");

    let (other_owner, other_workspace) = owner_with_workspace("Outside").await?;
    let outside = make_deal(&other_workspace, &other_owner, "Private", 5000, None).await?;
    app.get(format!("/api/v1/deals/{}", outside.id))
        .token(read)
        .await
        .assert_not_found();

    let stage = stages(&workspace).await?.remove(0);
    let product = make_product(&workspace, "SEAT", 2000).await?;
    app.post("/api/v1/deals")
        .token(write)
        .json(json!({"title":"Expansion", "pipeline_stage_id":stage.id, "tags":["Expansion"]}))
        .await
        .assert_created()
        .assert_json_path("data.title", "Expansion")
        .assert_json_path("tags.0.name", "Expansion");
    let created = reload(&workspace, async || {
        Deal::query()
            .filter(Deal::workspace_id.eq(workspace.id) & Deal::title.eq("Expansion"))
            .first_or_fail()
            .await
    })
    .await?;
    app.patch(format!("/api/v1/deals/{}", created.id))
        .token(write)
        .json(json!({"description":"Updated through the API"}))
        .await
        .assert_ok()
        .assert_json_path("data.title", "Expansion")
        .assert_json_path("data.description", "Updated through the API")
        .assert_json_path("tags.0.name", "Expansion");
    app.get(format!("/api/v1/deals/{}/products", created.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_count_at("data", 0);
    app.post(format!("/api/v1/deals/{}/products", created.id))
        .token(write)
        .json(json!({"product_id":product.id, "quantity":2}))
        .await
        .assert_created()
        .assert_json_path("data.quantity", 2);
    let line = reload(&workspace, async || {
        DealProduct::query()
            .filter(DealProduct::workspace_id.eq(workspace.id) & DealProduct::deal_id.eq(created.id))
            .filter(DealProduct::is_live())
            .first_or_fail()
            .await
    })
    .await?;
    app.patch(format!("/api/v1/deals/{}/products/{}", created.id, line.id))
        .token(write)
        .json(json!({"product_id":product.id, "quantity":3, "discount_percent":"10"}))
        .await
        .assert_ok()
        .assert_json_path("data.quantity", 3)
        .assert_json_path("data.discount_bps", 1000);
    app.post(format!("/api/v1/deals/{}/quotes", created.id))
        .token(write)
        .await
        .assert_created()
        .assert_json_path("data.title", "Expansion");
    let quote = reload(&workspace, async || {
        Quote::query()
            .filter(Quote::workspace_id.eq(workspace.id) & Quote::deal_id.eq(created.id))
            .first_or_fail()
            .await
    })
    .await?;
    app.get(format!("/api/v1/quotes?deal_id={}", created.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.title", "Expansion");
    app.patch(format!("/api/v1/quotes/{}", quote.id))
        .token(write)
        .json(json!({"title":"Expansion proposal"}))
        .await
        .assert_ok()
        .assert_json_path("data.title", "Expansion proposal");
    app.post(format!("/api/v1/quotes/{}/lines", quote.id))
        .token(write)
        .json(json!({"name":"Installation", "quantity":1, "unit_price":"50"}))
        .await
        .assert_created()
        .assert_json_path("data.lines.1.name", "Installation");
    let quote_line = reload(&workspace, async || {
        QuoteLine::query()
            .filter(QuoteLine::workspace_id.eq(workspace.id) & QuoteLine::quote_id.eq(quote.id))
            .filter(QuoteLine::name.eq("Installation"))
            .first_or_fail()
            .await
    })
    .await?;
    app.patch(format!("/api/v1/quotes/{}/lines/{}", quote.id, quote_line.id))
        .token(write)
        .json(json!({"quantity":2}))
        .await
        .assert_ok();
    app.delete(format!("/api/v1/quotes/{}/lines/{}", quote.id, quote_line.id))
        .token(write)
        .await
        .assert_ok();
    app.post(format!("/api/v1/quotes/{}/sending", quote.id))
        .token(write)
        .json(json!({}))
        .await
        .assert_ok()
        .assert_json_path("data.status", "sent");
    app.post(format!("/api/v1/quotes/{}/revision", quote.id))
        .token(write)
        .await
        .assert_created();
    app.delete(format!("/api/v1/deals/{}/products/{}", created.id, line.id))
        .token(write)
        .await
        .assert_no_content();
    let next_stage = stages(&workspace).await?.remove(0);
    app.post(format!("/api/v1/deals/{}/stage", created.id))
        .token(read)
        .json(json!({"pipeline_stage_id":next_stage.id}))
        .await
        .assert_forbidden();
    app.post(format!("/api/v1/deals/{}/stage", created.id))
        .token(write)
        .json(json!({"pipeline_stage_id":next_stage.id}))
        .await
        .assert_ok()
        .assert_json_path("data.pipeline_stage_id", next_stage.id);
    app.post(format!("/api/v1/deals/{}/outcome", created.id))
        .token(write)
        .json(json!({"outcome":"won", "won_reason":"Budget approved"}))
        .await
        .assert_ok()
        .assert_json_path("data.status", "won");
    app.post(format!("/api/v1/deals/{}/outcome", created.id))
        .token(write)
        .json(json!({"outcome":"open"}))
        .await
        .assert_ok()
        .assert_json_path("data.status", "open");
    app.delete(format!("/api/v1/deals/{}", created.id))
        .token(write)
        .await
        .assert_no_content();
    app.get(format!("/api/v1/deals/{}", created.id))
        .token(read)
        .await
        .assert_not_found();
    Ok(())
}

#[laravel::test]
async fn products_api_supports_manager_crud_and_archived_filters(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let read = "noria_read_product_token";
    let write = "noria_write_product_token";
    token_with_ability(owner.id, workspace.id, read, TokenAbility::Read).await?;
    token_with_ability(owner.id, workspace.id, write, TokenAbility::Write).await?;

    app.post("/api/v1/products")
        .token(read)
        .json(json!({"name":"Consulting", "code":"CONSULT", "price":"25.50", "billing_period":"monthly"}))
        .await
        .assert_forbidden();
    app.post("/api/v1/products")
        .token(write)
        .json(json!({"name":"Consulting", "code":"consult", "price":"25.50", "billing_period":"monthly"}))
        .await
        .assert_created()
        .assert_json_path("data.code", "CONSULT")
        .assert_json_path("data.price_minor", 26);

    let product = reload(&workspace, async || {
        Product::query()
            .filter(Product::workspace_id.eq(workspace.id) & Product::code.eq("CONSULT"))
            .first_or_fail()
            .await
    })
    .await?;
    app.get("/api/v1/products?q=Consulting")
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.code", "CONSULT");
    app.get(format!("/api/v1/products/{}", product.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.price_minor", 26);
    app.patch(format!("/api/v1/products/{}", product.id))
        .token(write)
        .json(json!({"name":"Consulting Plus"}))
        .await
        .assert_ok()
        .assert_json_path("data.name", "Consulting Plus")
        .assert_json_path("data.code", "CONSULT");
    app.delete(format!("/api/v1/products/{}", product.id))
        .token(write)
        .await
        .assert_no_content();
    app.get("/api/v1/products?q=Consulting")
        .token(read)
        .await
        .assert_ok()
        .assert_json_count_at("data", 0);
    app.get("/api/v1/products?q=Consulting&include_archived=true")
        .token(read)
        .await
        .assert_ok()
        .assert_json_count_at("data", 1);
    Ok(())
}

#[laravel::test]
async fn timeline_api_supports_filtered_crud_completion_and_restoration(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let read = "noria_read_activity_token";
    let write = "noria_write_activity_token";
    token_with_ability(owner.id, workspace.id, read, TokenAbility::Read).await?;
    token_with_ability(owner.id, workspace.id, write, TokenAbility::Write).await?;

    app.post("/api/v1/timeline")
        .token(write)
        .json(json!({"kind":"task", "subject":"Call the buyer", "due_at":"2026-12-20T09:00:00"}))
        .await
        .assert_created()
        .assert_json_path("data.subject", "Call the buyer");
    let task = reload(&workspace, async || {
        Activity::query()
            .filter(Activity::workspace_id.eq(workspace.id) & Activity::subject.eq("Call the buyer"))
            .first_or_fail()
            .await
    })
    .await?;
    app.get("/api/v1/timeline?open=true")
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.subject", "Call the buyer");
    app.get("/api/v1/timeline?updated_since=2999-01-01T00:00:00Z")
        .token(read)
        .await
        .assert_ok()
        .assert_json_count_at("data", 0);
    app.patch(format!("/api/v1/timeline/{}", task.id))
        .token(write)
        .json(json!({"subject":"Call the finance lead"}))
        .await
        .assert_ok()
        .assert_json_path("data.subject", "Call the finance lead");
    app.post(format!("/api/v1/timeline/{}/completion", task.id))
        .token(write)
        .await
        .assert_ok()
        .assert_json_path("data.subject", "Call the finance lead");
    app.get("/api/v1/timeline")
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.subject", "Call the finance lead");
    app.delete(format!("/api/v1/timeline/{}", task.id))
        .token(write)
        .await
        .assert_no_content();
    app.get(format!("/api/v1/timeline/{}", task.id))
        .token(read)
        .await
        .assert_not_found();
    app.post(format!("/api/v1/timeline/{}/restoration", task.id))
        .token(write)
        .await
        .assert_no_content();
    app.get(format!("/api/v1/timeline/{}", task.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.subject", "Call the finance lead");
    Ok(())
}

#[laravel::test]
async fn partners_api_supports_manager_crud_for_partner_workspaces(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let read = "noria_read_partner_token";
    let write = "noria_write_partner_token";
    token_with_ability(owner.id, workspace.id, read, TokenAbility::Read).await?;
    token_with_ability(owner.id, workspace.id, write, TokenAbility::Write).await?;
    let _existing = make_partner(&workspace, "Existing partner", 1000).await?;

    app.post("/api/v1/partners")
        .token(write)
        .json(json!({"name":"API partner", "status":"active", "commission_percent":"12.5"}))
        .await
        .assert_created()
        .assert_json_path("data.name", "API partner");
    let partner = reload(&workspace, async || {
        Partner::query()
            .filter(Partner::workspace_id.eq(workspace.id) & Partner::name.eq("API partner"))
            .first_or_fail()
            .await
    })
    .await?;
    app.get("/api/v1/partners?q=API")
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.name", "API partner");
    app.patch(format!("/api/v1/partners/{}", partner.id))
        .token(write)
        .json(json!({"name":"API partner updated"}))
        .await
        .assert_ok()
        .assert_json_path("data.name", "API partner updated");
    app.delete(format!("/api/v1/partners/{}", partner.id))
        .token(write)
        .await
        .assert_no_content();
    app.get(format!("/api/v1/partners/{}", partner.id))
        .token(read)
        .await
        .assert_not_found();
    Ok(())
}

#[laravel::test]
async fn commissions_api_lists_and_settles_partner_earnings(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let read = "noria_read_commission_token";
    let write = "noria_write_commission_token";
    token_with_ability(owner.id, workspace.id, read, TokenAbility::Read).await?;
    token_with_ability(owner.id, workspace.id, write, TokenAbility::Write).await?;
    let partner = make_partner(&workspace, "Referral partner", 1000).await?;
    let sale = make_deal(&workspace, &owner, "Partner sourced", 20000, Some(partner.id)).await?;

    app.post(format!("/api/v1/deals/{}/outcome", sale.id))
        .token(write)
        .json(json!({"outcome":"won"}))
        .await
        .assert_ok();
    app.get(format!("/api/v1/commissions?partner_id={}", partner.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.status", "accrued")
        .assert_json_path("data.0.amount_minor", 2000);
    let commission = reload(&workspace, async || {
        Commission::query()
            .filter(Commission::workspace_id.eq(workspace.id) & Commission::deal_id.eq(sale.id))
            .first_or_fail()
            .await
    })
    .await?;
    app.patch(format!("/api/v1/commissions/{}", commission.id))
        .token(write)
        .json(json!({"status":"paid", "reference":"BANK-204"}))
        .await
        .assert_ok()
        .assert_json_path("data.status", "paid")
        .assert_json_path("data.reference", "BANK-204");
    Ok(())
}

#[laravel::test]
async fn custom_object_api_supports_types_crud_tags_and_restoration(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let read = "noria_read_object_token";
    let write = "noria_write_object_token";
    token_with_ability(owner.id, workspace.id, read, TokenAbility::Read).await?;
    token_with_ability(owner.id, workspace.id, write, TokenAbility::Write).await?;
    let object_type = app::tenancy::run(workspace.id, async || {
        create!(ObjectType {
            workspace_id: workspace.id,
            key: "asset",
            singular: "Asset",
            plural: "Assets",
        })
        .await
    })
    .await?;

    app.get("/api/v1/record-types")
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.key", "asset");
    app.post("/api/v1/records")
        .token(write)
        .json(json!({"object_type_id":object_type.id, "name":"Loader 7", "tags":["Fleet"]}))
        .await
        .assert_created()
        .assert_json_path("data.name", "Loader 7")
        .assert_json_path("tags.0.name", "Fleet");
    let object = reload(&workspace, async || {
        Object::query()
            .filter(Object::workspace_id.eq(workspace.id) & Object::name.eq("Loader 7"))
            .first_or_fail()
            .await
    })
    .await?;
    app.get(format!("/api/v1/records?object_type_id={}", object_type.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.0.name", "Loader 7");
    app.patch(format!("/api/v1/records/{}", object.id))
        .token(write)
        .json(json!({"name":"Loader 8"}))
        .await
        .assert_ok()
        .assert_json_path("data.name", "Loader 8")
        .assert_json_path("tags.0.name", "Fleet");
    app.delete(format!("/api/v1/records/{}", object.id))
        .token(write)
        .await
        .assert_no_content();
    app.get(format!("/api/v1/records/{}", object.id))
        .token(read)
        .await
        .assert_not_found();
    app.post(format!("/api/v1/records/{}/restoration", object.id))
        .token(write)
        .await
        .assert_no_content();
    app.get(format!("/api/v1/records/{}", object.id))
        .token(read)
        .await
        .assert_ok()
        .assert_json_path("data.name", "Loader 8");
    Ok(())
}

#[laravel::test]
async fn versioned_api_authenticates_scoped_tokens_and_reports_their_identity(app: Application) -> laravel::Result<()> {
    let (mut owner, workspace) = owner_with_workspace("Acme").await?;
    laravel::model::update!(owner {
        phone: "+254711000399",
        avatar_path: "/avatars/owner.png"
    })
    .await?;
    let person = contact(&workspace, "Neema", Some("neema@example.com")).await?;
    let plain = "noria_test_read_token";
    token(owner.id, workspace.id, plain).await?;

    app.get("/api/v1/me")
        .await
        .assert_unauthorized()
        .assert_json(json!({"message": "Send a valid API token as a Bearer token."}));
    let response = app.get("/api/v1/me").token(plain).await;
    response.assert_ok().assert_json(json!({
        "workspace": { "id": workspace.id, "slug": workspace.slug, "name": "Acme", "currency": "KES" },
        "user": { "id": owner.id, "email": owner.email },
        "role": "owner",
        "ability": "read"
    }));
    response
        .assert_json_path("user.phone", "+254711000399")
        .assert_json_path("user.avatar", "/avatars/owner.png")
        .assert_json_missing_path("user.password")
        .assert_json_missing_path("user.two_factor_secret");
    app.get("/api/v1/pipelines")
        .token(plain)
        .await
        .assert_ok()
        .assert_json_count_at("data", 1)
        .assert_json_path("data.0.name", "Sales");
    app.get("/api/v1/members")
        .token(plain)
        .await
        .assert_ok()
        .assert_json_path("data.0.label", &owner.name);
    app.get("/api/v1/fields")
        .token(plain)
        .await
        .assert_ok()
        .assert_json(json!({"data": []}));
    app.get("/api/v1/contacts?q=Neema")
        .token(plain)
        .await
        .assert_ok()
        .assert_json_path("data.0.first_name", "Neema");
    app.get(format!("/api/v1/contacts/{}", person.id))
        .token(plain)
        .await
        .assert_ok()
        .assert_json_path("data.email", "neema@example.com");
    let (_other_owner, other_workspace) = owner_with_workspace("Outside").await?;
    let outside = contact(&other_workspace, "Outside contact", Some("outside@example.com")).await?;
    app.get(format!("/api/v1/contacts/{}", outside.id))
        .token(plain)
        .await
        .assert_not_found();

    let used = reload(&workspace, async || {
        ApiToken::query()
            .filter(ApiToken::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;
    assert!(used.last_used_at.is_some());
    app.delete(format!("/tokens/{}", used.id))
        .acting_as(&owner)
        .from("/settings/access")
        .await
        .assert_redirect_back();
    app.get("/api/v1/me").token(plain).await.assert_unauthorized();
    Ok(())
}

#[laravel::test]
async fn access_page_creates_and_revokes_api_tokens(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    app.get("/settings/access")
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .component("settings/Access")
        .has("tokens");

    app.post("/tokens")
        .acting_as(&owner)
        .from("/settings/access")
        .form([("name", "Nightly sync"), ("ability", "read")])
        .await
        .assert_redirect_back();
    let created = reload(&workspace, async || {
        ApiToken::query()
            .filter(ApiToken::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;
    assert_eq!(created.name, "Nightly sync");
    assert_eq!(created.ability, TokenAbility::Read);
    assert!(created.prefix.starts_with("noria_"));
    assert_eq!(created.prefix.len(), 10);

    app.delete(format!("/tokens/{}", created.id))
        .acting_as(&owner)
        .from("/settings/access")
        .await
        .assert_redirect_back();
    let revoked = reload(&workspace, async || ApiToken::find_or_fail(created.id).await).await?;
    assert!(revoked.revoked_at.is_some());
    Ok(())
}
