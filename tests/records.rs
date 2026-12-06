mod support;

use app::models::{
    Attachment, Commission, CommissionStatus, Contact, CustomField, CustomFieldValue, Deal, Membership, Object,
    ObjectType, Role, SavedView, Tag,
};
use laravel::db;
use laravel::http::client::Attachment as Upload;
use laravel::model::update;
use laravel::storage;
use laravel::str::Uuid;
use laravel::testing::prelude::*;
use support::{company, contact, deal, events, member_of, owner_with_workspace, partner, reload, stages};

async fn find_deal(workspace: &app::models::Workspace, id: Uuid) -> laravel::Result<Deal> {
    reload(workspace, async || Deal::find_or_fail(id).await).await
}

#[laravel::test]
async fn editing_a_deal_records_who_changed_what(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let payroll = deal(&workspace, &owner, "Payroll", 5_000, None).await?;
    let page = format!("/deals/{}", payroll.id);
    let owner_id = owner.id.to_string();

    app.put(&page)
        .acting_as(&owner)
        .from(&page)
        .form([
            ("title", "Payroll for 40 staff"),
            ("owner_id", owner_id.as_str()),
            ("value", "5000"),
        ])
        .await
        .assert_redirect_back();

    let history = events(&workspace, payroll.id).await?;
    let last = history.last().expect("an event");
    assert_eq!(last.kind, "deal.updated");
    assert_eq!(last.actor_id, Some(owner.id));
    assert_eq!(last.source, "web");
    assert_eq!(
        last.changes.len(),
        1,
        "changes = {:?}",
        last.changes.iter().map(|c| &c.field).collect::<Vec<_>>()
    );
    assert_eq!(last.changes[0].field, "title");
    assert_eq!(last.changes[0].after_value.as_deref(), Some("Payroll for 40 staff"));
    Ok(())
}

#[laravel::test]
async fn winning_a_deal_is_recorded_as_a_win(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let payroll = deal(&workspace, &owner, "Payroll", 5_000, None).await?;
    let page = format!("/deals/{}", payroll.id);

    app.post(format!("{page}/outcome"))
        .acting_as(&owner)
        .from(&page)
        .form([("outcome", "won")])
        .await
        .assert_redirect_back();

    let history = events(&workspace, payroll.id).await?;
    assert_eq!(history.last().map(|event| event.kind.as_str()), Some("deal.won"));
    Ok(())
}

#[laravel::test]
async fn only_managers_define_fields(app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;

    app.post("/fields")
        .acting_as(&member)
        .form([("entity", "contact"), ("label", "Shoe size"), ("kind", "number")])
        .await
        .assert_forbidden();
    Ok(())
}

#[laravel::test]
async fn a_choice_field_needs_choices(app: Application) -> laravel::Result<()> {
    let (owner, _) = owner_with_workspace("Acme").await?;

    app.post("/fields")
        .acting_as(&owner)
        .form([("entity", "deal"), ("label", "Region"), ("kind", "choice")])
        .await
        .assert_invalid(&["options"]);
    Ok(())
}

#[laravel::test]
async fn custom_field_values_are_saved_checked_and_recorded(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let wanjiru = contact(&workspace, "Wanjiru", None).await?;

    app.post("/fields")
        .acting_as(&owner)
        .from("/settings/fields")
        .form([
            ("entity", "contact"),
            ("label", "Preferred channel"),
            ("kind", "choice"),
            ("options[]", "WhatsApp"),
            ("options[]", "Email"),
        ])
        .await
        .assert_redirect_back();
    app.post("/fields")
        .acting_as(&owner)
        .from("/settings/fields")
        .form([("entity", "contact"), ("label", "Budget"), ("kind", "money")])
        .await
        .assert_redirect_back();

    let fields = reload(&workspace, async || {
        CustomField::query()
            .with(CustomField::options)
            .filter(CustomField::workspace_id.eq(workspace.id))
            .order_by(CustomField::position)
            .get()
            .await
    })
    .await?;
    assert_eq!(fields.len(), 2);
    assert_eq!(fields[0].key, "preferred_channel");
    assert_eq!(fields[0].options.len(), 2);
    let (channel, budget) = (&fields[0], &fields[1]);
    let values = format!("/records/contact/{}/fields", wanjiru.id);
    let page = format!("/contacts/{}", wanjiru.id);

    app.put(&values)
        .acting_as(&owner)
        .json(json!({ "values": { channel.id.to_string(): ["Nope"] } }))
        .await
        .assert_status(422);

    app.put(&values)
        .acting_as(&owner)
        .from(&page)
        .json(json!({ "values": { channel.id.to_string(): ["whatsapp"], budget.id.to_string(): ["12500"] } }))
        .await
        .assert_redirect_back();

    let saved = reload(&workspace, async || {
        CustomFieldValue::query()
            .filter(CustomFieldValue::workspace_id.eq(workspace.id) & CustomFieldValue::contact_id.eq(wanjiru.id))
            .get()
            .await
    })
    .await?;
    assert_eq!(saved.len(), 2);
    let whatsapp = channel
        .options
        .iter()
        .find(|option| option.label == "WhatsApp")
        .expect("WhatsApp");
    for value in &saved {
        if value.custom_field_id == budget.id {
            assert_eq!(value.minor_value, Some(12_500));
        }
        if value.custom_field_id == channel.id {
            assert_eq!(value.option_id, Some(whatsapp.id));
        }
    }

    let history = events(&workspace, wanjiru.id).await?;
    let last = history.last().expect("an event");
    assert_eq!(last.kind, "contact.fields_changed");
    assert_eq!(last.changes.len(), 2);

    app.get(&page)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("extras.fields.0.display", "WhatsApp")
        .equals("extras.fields.1.display", "Ksh 12,500");
    Ok(())
}

#[laravel::test]
async fn fields_cannot_be_set_on_another_workspaces_record(app: Application) -> laravel::Result<()> {
    let (owner, _) = owner_with_workspace("Acme").await?;
    let (_, other) = owner_with_workspace("Globex").await?;
    let theirs = contact(&other, "Otieno", None).await?;

    app.put(format!("/records/contact/{}/fields", theirs.id))
        .acting_as(&owner)
        .json(json!({ "values": {} }))
        .await
        .assert_not_found();
    Ok(())
}

#[laravel::test]
async fn tagging_creates_the_tag_and_filters_the_list(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let tagged = company(&workspace, "Mwangaza Stores").await?;
    company(&workspace, "Umoja Sacco").await?;

    app.put(format!("/records/company/{}/tags", tagged.id))
        .acting_as(&owner)
        .from(&format!("/companies/{}", tagged.id))
        .form([("new_tag", "Key account")])
        .await
        .assert_redirect_back();

    let tag = reload(&workspace, async || {
        Tag::query()
            .filter(Tag::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;
    assert_eq!(tag.name, "Key account");

    app.get(format!("/companies?tag={}", tag.id))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("companies.data", 1)
        .equals("companies.data.0.name", "Mwangaza Stores")
        .equals(&format!("extras.row_tags.{}.0.name", tagged.id), "Key account");
    Ok(())
}

#[laravel::test]
async fn files_attach_download_and_remove(app: Application) -> laravel::Result<()> {
    storage::fake("local")?;
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let payroll = deal(&workspace, &owner, "Payroll", 5_000, None).await?;
    let page = format!("/deals/{}", payroll.id);

    app.post(format!("/records/deal/{}/attachments", payroll.id))
        .acting_as(&owner)
        .from(&page)
        .attach(
            "file",
            Upload::from_data(
                b"%PDF-1.4\n%\xe2\xe3\xcf\xd3\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n".to_vec(),
                "proposal.pdf",
            ),
        )
        .await
        .assert_redirect_back();

    let attachment = reload(&workspace, async || {
        Attachment::query()
            .filter(Attachment::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;
    assert_eq!(attachment.file_name, "proposal.pdf");
    assert_eq!(attachment.content_type, "application/pdf");

    let link = format!("/attachments/{}", attachment.id);
    app.get(&link)
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_download("proposal.pdf");

    let (_, other) = owner_with_workspace("Globex").await?;
    let stranger = member_of(&other, Role::Owner).await?;
    app.get(&link).acting_as(&stranger).await.assert_not_found();

    app.delete(&link)
        .acting_as(&owner)
        .from(&page)
        .await
        .assert_redirect_back();
    app.get(&link).acting_as(&owner).await.assert_not_found();
    Ok(())
}

#[laravel::test]
async fn search_finds_records_across_areas_in_the_workspace_only(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (other_owner, other) = owner_with_workspace("Globex").await?;
    contact(&workspace, "Achieng", Some("achieng@mwangaza.co.ke")).await?;
    company(&workspace, "Mwangaza Stores").await?;
    deal(&other, &other_owner, "Mwangaza rollout", 1_000, None).await?;

    app.get("/search?q=mwangaza")
        .acting_as(&owner)
        .header("accept", "application/json")
        .await
        .assert_ok()
        .assert_json_count_at("results", 2);
    app.get("/search?q=m")
        .acting_as(&owner)
        .header("accept", "application/json")
        .await
        .assert_json_count_at("results", 0);
    Ok(())
}

#[laravel::test]
async fn duplicates_are_found_and_merged_into_one(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let kept = contact(&workspace, "Achieng", Some("achieng@mwangaza.co.ke")).await?;
    let twin = contact(&workspace, "Achieng O.", Some("ACHIENG@mwangaza.co.ke")).await?;
    let mut payroll = deal(&workspace, &owner, "Payroll", 5_000, None).await?;
    reload(&workspace, async || update!(payroll { contact_id: twin.id }).await).await?;

    app.get("/duplicates?entity=contact")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("pairs", 1)
        .equals("pairs.0.reason", "Same email");

    let (kept_id, twin_id) = (kept.id.to_string(), twin.id.to_string());
    app.post("/merges")
        .acting_as(&owner)
        .from("/duplicates")
        .form([
            ("entity", "contact"),
            ("survivor_id", kept_id.as_str()),
            ("duplicate_id", twin_id.as_str()),
        ])
        .await
        .assert_redirect_back();

    assert_eq!(find_deal(&workspace, payroll.id).await?.contact_id, Some(kept.id));
    let gone = reload(&workspace, async || Contact::find_or_fail(twin.id).await).await?;
    assert!(gone.deleted_at.is_some(), "the duplicate should be deleted");
    let history = events(&workspace, kept.id).await?;
    assert_eq!(history.last().map(|event| event.kind.as_str()), Some("contact.merged"));
    Ok(())
}

#[laravel::test]
async fn saved_views_belong_to_their_owner_unless_shared(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;

    app.post("/views")
        .acting_as(&owner)
        .from("/deals")
        .form([
            ("entity", "deal"),
            ("name", "Mine, won"),
            ("query", "?status=won&page=3"),
        ])
        .await
        .assert_redirect_back();

    let view = reload(&workspace, async || {
        SavedView::query()
            .filter(SavedView::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;
    assert_eq!(view.query_string, "status=won");

    app.get("/deals?view=list")
        .acting_as(&member)
        .await
        .assert_inertia()
        .has_count("extras.views", 0);
    app.delete(format!("/views/{}", view.id))
        .acting_as(&member)
        .await
        .assert_forbidden();
    app.get("/deals?view=list")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("extras.views", 1);
    Ok(())
}

#[laravel::test]
async fn bulk_reassign_and_bulk_delete_skip_what_cannot_go(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let mut first = deal(&workspace, &owner, "First", 1_000, None).await?;
    let second = deal(&workspace, &owner, "Second", 1_000, None).await?;
    let busy = company(&workspace, "Busy").await?;
    let idle = company(&workspace, "Idle").await?;
    reload(&workspace, async || update!(first { company_id: busy.id }).await).await?;

    let (member_id, first_id, second_id) = (member.id.to_string(), first.id.to_string(), second.id.to_string());
    app.post("/bulk")
        .acting_as(&owner)
        .from("/deals")
        .form([
            ("entity", "deal"),
            ("action", "owner"),
            ("owner_id", member_id.as_str()),
            ("ids[]", first_id.as_str()),
            ("ids[]", second_id.as_str()),
        ])
        .await
        .assert_redirect_back();

    for id in [first.id, second.id] {
        assert_eq!(find_deal(&workspace, id).await?.owner_id, member.id);
    }

    let (busy_id, idle_id) = (busy.id.to_string(), idle.id.to_string());
    app.post("/bulk")
        .acting_as(&owner)
        .from("/deals")
        .form([
            ("entity", "company"),
            ("action", "delete"),
            ("ids[]", busy_id.as_str()),
            ("ids[]", idle_id.as_str()),
        ])
        .await
        .assert_redirect_back();

    let workspace_id = workspace.id;
    let live = reload(&workspace, async || {
        db::query!("SELECT id FROM companies WHERE workspace_id = {workspace_id} AND deleted_at IS NULL")
            .select_as::<Uuid>()
            .await
    })
    .await?;
    assert_eq!(live, vec![busy.id]);
    Ok(())
}

async fn restore(
    app: &Application,
    user: &app::models::User,
    entity: &str,
    id: Uuid,
) -> laravel::testing::TestResponse {
    app.post(format!("/records/{entity}/{id}/restoration"))
        .acting_as(user)
        .from("/settings/deleted")
        .await
}

async fn trashed(app: &Application, user: &app::models::User, count: usize) {
    app.get("/settings/deleted")
        .acting_as(user)
        .await
        .assert_ok()
        .assert_inertia()
        .component("settings/Deleted")
        .has_count("trashed", count);
}

#[laravel::test]
async fn a_deleted_won_deal_comes_back_with_its_approved_commission(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Savannah Systems", 1_000).await?;
    let payroll = deal(&workspace, &owner, "Payroll", 100_000, Some(reseller.id)).await?;
    let page = format!("/deals/{}", payroll.id);
    app.post(format!("{page}/outcome"))
        .acting_as(&owner)
        .from(&page)
        .form([("outcome", "won")])
        .await
        .assert_redirect_back();
    let commission = reload(&workspace, async || {
        Commission::query()
            .filter(Commission::workspace_id.eq(workspace.id) & Commission::deal_id.eq(payroll.id))
            .first_or_fail()
            .await
    })
    .await?;
    app.put(format!("/commissions/{}", commission.id))
        .acting_as(&owner)
        .from("/commissions")
        .form([("status", "approved")])
        .await
        .assert_redirect_back_without_errors();

    app.delete(&page).acting_as(&owner).await.assert_redirect_to("/deals");
    app.get(&page).acting_as(&owner).await.assert_not_found();
    app.get("/settings/deleted")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("trashed", 1)
        .equals("trashed.0.entity", "deal")
        .equals("trashed.0.name", "Payroll")
        .equals("trashed.0.deleter_name", owner.name.as_str());
    let voided = reload(&workspace, async || Commission::find_or_fail(commission.id).await).await?;
    assert_eq!(voided.status, CommissionStatus::Void);

    restore(&app, &owner, "deal", payroll.id)
        .await
        .assert_redirect_back_without_errors();

    app.get(&page).acting_as(&owner).await.assert_ok();
    trashed(&app, &owner, 0).await;
    let back = reload(&workspace, async || Commission::find_or_fail(commission.id).await).await?;
    assert_eq!(back.status, CommissionStatus::Approved);
    assert!(back.voided_at.is_none());
    assert_eq!(back.amount_minor, voided.amount_minor);
    let history = events(&workspace, payroll.id).await?;
    assert_eq!(history.last().map(|event| event.kind.as_str()), Some("deal.restored"));
    restore(&app, &owner, "deal", payroll.id).await.assert_not_found();
    Ok(())
}

#[laravel::test]
async fn a_restored_open_deal_whose_stage_went_moves_to_a_live_stage(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let stages = stages(&workspace).await?;
    let payroll = deal(&workspace, &owner, "Payroll", 1_000, None).await?;

    app.delete(format!("/deals/{}", payroll.id))
        .acting_as(&owner)
        .await
        .assert_redirect_to("/deals");
    app.delete(format!("/stages/{}", stages[0].id))
        .acting_as(&owner)
        .from("/settings/pipelines")
        .await
        .assert_redirect_back_without_errors();

    restore(&app, &owner, "deal", payroll.id)
        .await
        .assert_redirect_back_without_errors();

    assert_eq!(find_deal(&workspace, payroll.id).await?.pipeline_stage_id, stages[1].id);
    Ok(())
}

#[laravel::test]
async fn a_record_comes_back_only_after_what_it_belongs_to(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let kilimo = company(&workspace, "Kilimo Traders").await?;
    let mut achieng = contact(&workspace, "Achieng", None).await?;
    reload(&workspace, async || update!(achieng { company_id: kilimo.id }).await).await?;

    app.delete(format!("/contacts/{}", achieng.id))
        .acting_as(&owner)
        .await
        .assert_redirect_to("/contacts");
    app.delete(format!("/companies/{}", kilimo.id))
        .acting_as(&owner)
        .await
        .assert_redirect_to("/companies");
    trashed(&app, &owner, 2).await;

    restore(&app, &owner, "contact", achieng.id)
        .await
        .assert_invalid_messages(&[("record", "Restore the company Kilimo Traders first.")]);
    restore(&app, &owner, "company", kilimo.id)
        .await
        .assert_redirect_back_without_errors();
    restore(&app, &owner, "contact", achieng.id)
        .await
        .assert_redirect_back_without_errors();
    app.get(format!("/contacts/{}", achieng.id))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("contact.company_id", kilimo.id.to_string());
    Ok(())
}

#[laravel::test]
async fn members_restore_only_what_they_deleted(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let (outsider, _) = owner_with_workspace("Other").await?;
    let mine = deal(&workspace, &member, "Mine", 1_000, None).await?;
    let theirs = deal(&workspace, &member, "Theirs", 1_000, None).await?;
    app.delete(format!("/deals/{}", mine.id))
        .acting_as(&member)
        .await
        .assert_redirect_to("/deals");
    app.delete(format!("/deals/{}", theirs.id))
        .acting_as(&owner)
        .await
        .assert_redirect_to("/deals");

    trashed(&app, &member, 1).await;
    trashed(&app, &owner, 2).await;
    restore(&app, &member, "deal", theirs.id).await.assert_not_found();
    restore(&app, &outsider, "deal", mine.id).await.assert_not_found();
    restore(&app, &member, "deal", mine.id)
        .await
        .assert_redirect_back_without_errors();
    restore(&app, &owner, "deal", theirs.id)
        .await
        .assert_redirect_back_without_errors();
    restore(&app, &owner, "pipeline", theirs.id).await.assert_not_found();
    Ok(())
}

#[laravel::test]
async fn a_record_whose_owner_left_comes_back_to_whoever_restores_it(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let seller = member_of(&workspace, Role::Member).await?;
    let payroll = deal(&workspace, &seller, "Payroll", 1_000, None).await?;
    app.delete(format!("/deals/{}", payroll.id))
        .acting_as(&owner)
        .await
        .assert_redirect_to("/deals");
    let seat = reload(&workspace, async || {
        Membership::query()
            .filter(Membership::workspace_id.eq(workspace.id) & Membership::user_id.eq(seller.id))
            .first_or_fail()
            .await
    })
    .await?;
    app.delete(format!("/members/{}", seat.id))
        .acting_as(&owner)
        .await
        .assert_redirect();

    restore(&app, &owner, "deal", payroll.id)
        .await
        .assert_redirect_back_without_errors();

    assert_eq!(find_deal(&workspace, payroll.id).await?.owner_id, owner.id);
    Ok(())
}

#[laravel::test]
async fn merged_and_undone_import_records_stay_gone(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let kept = contact(&workspace, "Achieng", Some("achieng@client.co.ke")).await?;
    let twin = contact(&workspace, "Achieng", Some("achieng@client.co.ke")).await?;
    let imported = company(&workspace, "Imported Ltd").await?;

    let (kept_id, twin_id) = (kept.id.to_string(), twin.id.to_string());
    app.post("/merges")
        .acting_as(&owner)
        .from("/duplicates")
        .form([
            ("entity", "contact"),
            ("survivor_id", kept_id.as_str()),
            ("duplicate_id", twin_id.as_str()),
        ])
        .await
        .assert_redirect_back();
    let (workspace_id, owner_id, imported_id) = (workspace.id, owner.id, imported.id);
    reload(&workspace, async || {
        let import_id = db::query!(
            "INSERT INTO imports (id, workspace_id, kind, file_name, importer_id, undone_at, created_at, updated_at)
             VALUES (gen_random_uuid(), {workspace_id}, 'companies', 'orgs.csv', {owner_id}, now(), now(), now())
             RETURNING id"
        )
        .scalar::<Uuid>()
        .await?;
        db::query!(
            "UPDATE companies SET import_id = {import_id}, deleted_at = now() WHERE workspace_id = {workspace_id}
                AND id = {imported_id}"
        )
        .statement()
        .await?;
        Ok(())
    })
    .await?;

    trashed(&app, &owner, 0).await;
    restore(&app, &owner, "contact", twin.id).await.assert_not_found();
    restore(&app, &owner, "company", imported.id).await.assert_not_found();
    Ok(())
}

#[laravel::test]
async fn deleting_offers_undo_and_a_task_waits_for_its_deal(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let payroll = deal(&workspace, &owner, "Payroll", 1_000, None).await?;
    let reseller = partner(&workspace, "Savannah Systems", 1_000).await?;
    let deal_id = payroll.id.to_string();
    app.post("/timeline")
        .acting_as(&owner)
        .from("/tasks")
        .form([
            ("kind", "task"),
            ("subject", "Call the finance lead"),
            ("due_at", "2026-12-10T09:00"),
            ("deal_id", deal_id.as_str()),
        ])
        .await
        .assert_redirect_back_without_errors();
    let task = reload(&workspace, async || {
        app::models::Activity::query()
            .filter(
                app::models::Activity::workspace_id.eq(workspace.id)
                    & app::models::Activity::subject.eq("Call the finance lead"),
            )
            .first_or_fail()
            .await
    })
    .await?;

    app.delete(format!("/timeline/{}", task.id))
        .acting_as(&owner)
        .from("/tasks")
        .follow_redirects()
        .await
        .assert_inertia()
        .flash("undo", format!("/records/activity/{}/restoration", task.id));
    app.delete(format!("/deals/{}", payroll.id))
        .acting_as(&owner)
        .follow_redirects()
        .await
        .assert_inertia()
        .flash("undo", format!("/records/deal/{}/restoration", payroll.id));
    app.delete(format!("/partners/{}", reseller.id))
        .acting_as(&owner)
        .await
        .assert_redirect_to("/partners");
    trashed(&app, &owner, 3).await;

    restore(&app, &owner, "activity", task.id)
        .await
        .assert_invalid_messages(&[("record", "Restore the deal Payroll first.")]);
    restore(&app, &owner, "deal", payroll.id)
        .await
        .assert_redirect_back_without_errors();
    restore(&app, &owner, "activity", task.id)
        .await
        .assert_redirect_back_without_errors();
    restore(&app, &owner, "partner", reseller.id)
        .await
        .assert_redirect_back_without_errors();
    trashed(&app, &owner, 0).await;
    app.get(format!("/partners/{}", reseller.id))
        .acting_as(&owner)
        .await
        .assert_ok();
    Ok(())
}

#[laravel::test]
async fn every_sortable_column_sorts_both_ways(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Savannah Systems", 1_000).await?;
    deal(&workspace, &owner, "Branch laptops", 50_000, Some(reseller.id)).await?;
    deal(&workspace, &owner, "Printers", 20_000, None).await?;
    company(&workspace, "Kilimo Traders").await?;
    contact(&workspace, "Grace", None).await?;
    support::product(&workspace, "LAP-B", 95_000).await?;

    let lists: [(&str, &[&str]); 6] = [
        (
            "/deals?view=list",
            &[
                "title", "company", "stage", "status", "owner", "close", "value", "updated", "created",
            ],
        ),
        (
            "/companies",
            &["name", "city", "contact", "owner", "updated", "created"],
        ),
        (
            "/contacts",
            &["name", "company", "email", "phone", "owner", "updated", "created"],
        ),
        (
            "/partners",
            &[
                "name", "status", "rate", "manager", "open", "won", "owed", "joined", "created",
            ],
        ),
        ("/products", &["name", "code", "billed", "price", "created"]),
        (
            "/commissions",
            &["deal", "partner", "status", "rate", "amount", "created"],
        ),
    ];
    for (list, columns) in lists {
        let joiner = if list.contains('?') { '&' } else { '?' };
        for column in columns {
            for dir in ["asc", "desc"] {
                app.get(format!("{list}{joiner}sort={column}&dir={dir}&per_page=10"))
                    .acting_as(&owner)
                    .await
                    .assert_ok();
            }
        }
    }
    Ok(())
}

#[laravel::test]
async fn contacts_and_companies_are_scored_from_what_happened(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let warm = contact(&workspace, "Wanjiku", Some("wanjiku@kilimo.co.ke")).await?;
    let cold = contact(&workspace, "Baraka", None).await?;
    let buyer = company(&workspace, "Kilimo Traders").await?;
    let (workspace_id, owner_id, warm_id, buyer_id) = (workspace.id, owner.id, warm.id, buyer.id);
    reload(&workspace, async || {
        db::query!(
            "UPDATE contacts SET company_id = {buyer_id} WHERE workspace_id = {workspace_id} AND id = {warm_id}"
        )
        .statement()
        .await?;
        for days in 1..=3 {
            let external_id = format!("score-{days}");
            db::query!(
                "INSERT INTO messages (id, workspace_id, channel, direction, provider, external_id, sent_at, contact_id,
                    status, created_at, updated_at)
                 VALUES (gen_random_uuid(), {workspace_id}, 'email', 'inbound', 'test', {external_id},
                    now() - make_interval(days => {days}), {warm_id}, 'received', now(), now())"
            )
            .statement()
            .await?;
        }
        db::query!(
            "INSERT INTO activities (id, workspace_id, kind, subject, creator_id, contact_id, completed_at, created_at,
                updated_at)
             VALUES (gen_random_uuid(), {workspace_id}, 'meeting', 'Demo', {owner_id}, {warm_id}, now(), now(), now())"
        )
        .statement()
        .await?;
        Ok(())
    })
    .await?;
    let printers = deal(&workspace, &owner, "Printers", 50_000, None).await?;
    let printers_id = printers.id;
    reload(&workspace, async || {
        db::query!(
            "UPDATE deals SET contact_id = {warm_id}, company_id = {buyer_id}
             WHERE workspace_id = {workspace_id} AND id = {printers_id}"
        )
        .statement()
        .await?;
        Ok(())
    })
    .await?;

    app.get(format!("/contacts/{}", warm.id))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("extras.score.score", 65)
        .equals(
            "extras.score.reasons",
            "3 replies this month, 1 call or meeting lately, in touch this week, an open deal",
        );
    app::actions::leads::score_records().await?;
    app.get("/contacts?sort=score&dir=desc")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("contacts.data.0.id", warm.id.to_string())
        .equals("contacts.data.0.score", 65)
        .equals("contacts.data.1.score", 0);
    app.get("/contacts?hot=1")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("contacts.data", 1);
    app.get("/companies?sort=score&dir=desc")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("companies.data.0.id", buyer.id.to_string())
        .equals("companies.data.0.score", 55);
    assert_eq!(
        events(&workspace, cold.id).await?.len(),
        1,
        "scoring must not write to a record's history"
    );
    Ok(())
}

async fn object_type(
    app: &Application,
    owner: &app::models::User,
    workspace: &app::models::Workspace,
    singular: &str,
    plural: &str,
) -> laravel::Result<ObjectType> {
    let page = "/settings/records";
    app.post("/record-types")
        .acting_as(owner)
        .from(page)
        .json(json!({"singular": singular, "plural": plural}))
        .await
        .assert_redirect_to(page);
    let workspace_id = workspace.id;
    reload(workspace, async || {
        ObjectType::query()
            .filter(ObjectType::workspace_id.eq(workspace_id) & ObjectType::plural.eq(plural))
            .first_or_fail()
            .await
    })
    .await
}

async fn object_named(workspace: &app::models::Workspace, name: &str) -> laravel::Result<Object> {
    let workspace_id = workspace.id;
    reload(workspace, async || {
        Object::query()
            .filter(Object::workspace_id.eq(workspace_id) & Object::name.eq(name))
            .first_or_fail()
            .await
    })
    .await
}

#[laravel::test]
async fn a_workspace_defines_its_own_kinds_of_records(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let (other_owner, other) = owner_with_workspace("Globex").await?;
    let buyer = company(&workspace, "Kilimo Traders").await?;
    let settings = "/settings/records";

    app.post("/record-types")
        .acting_as(&member)
        .from(settings)
        .json(json!({"singular": "Vehicle", "plural": "Vehicles"}))
        .await
        .assert_forbidden();
    let vehicles = object_type(&app, &owner, &workspace, "Vehicle", "Vehicles").await?;
    let sites = object_type(&app, &owner, &workspace, "Site", "Sites").await?;
    assert_eq!(vehicles.key, "vehicles");

    app.post("/fields")
        .acting_as(&owner)
        .from(settings)
        .json(json!({"entity": "object", "label": "Fuel", "kind": "choice", "options": ["Petrol", "Diesel"]}))
        .await
        .assert_invalid(&["object_type_id"]);
    for kind in [&vehicles, &sites] {
        app.post("/fields")
            .acting_as(&owner)
            .from(settings)
            .json(
                json!({"entity": "object", "object_type_id": kind.id, "label": "Fuel", "kind": "choice",
                "options": ["Petrol", "Diesel"]}),
            )
            .await
            .assert_redirect_to(settings);
    }
    app.get(settings)
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .component("settings/Records")
        .has_count("types", 2)
        .has_count("types.0.fields", 1)
        .has_count("types.1.fields", 1);
    app.get("/deals")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("object_types", 2);

    let list = "/records?type=vehicles";
    app.post("/records")
        .acting_as(&member)
        .from(list)
        .json(
            json!({"object_type_id": vehicles.id, "name": "KDA 123A", "company_id": buyer.id, "notes": "Delivery van"}),
        )
        .await
        .assert_redirect();
    let van = object_named(&workspace, "KDA 123A").await?;
    assert_eq!(van.owner_id, Some(member.id));
    assert_eq!(van.company_id, Some(buyer.id));
    let elsewhere = company(&other, "Their org").await?;
    app.post("/records")
        .acting_as(&member)
        .from(list)
        .json(json!({"object_type_id": vehicles.id, "name": "Elsewhere", "company_id": elsewhere.id}))
        .await
        .assert_invalid(&["company_id"]);

    let page = format!("/records/{}", van.id);
    let (workspace_id, vehicles_id) = (workspace.id, vehicles.id);
    let fuel = reload(&workspace, async || {
        CustomField::query()
            .filter(CustomField::workspace_id.eq(workspace_id) & CustomField::object_type_id.eq(vehicles_id))
            .first_or_fail()
            .await
    })
    .await?;
    app.put(format!("/records/object/{}/fields", van.id))
        .acting_as(&member)
        .from(&page)
        .json(json!({"values": {fuel.id.to_string(): ["Diesel"]}}))
        .await
        .assert_redirect_to(&page);
    app.get(&page)
        .acting_as(&member)
        .await
        .assert_ok()
        .assert_inertia()
        .component("records/Show")
        .equals("object.name", "KDA 123A")
        .equals("object.type.singular", "Vehicle")
        .has_count("extras.fields", 1)
        .equals("extras.fields.0.display", "Diesel")
        .has_count("extras.history", 2);
    app.get(list)
        .acting_as(&member)
        .await
        .assert_ok()
        .assert_inertia()
        .component("records/Index")
        .has_count("objects.data", 1)
        .equals("type.plural", "Vehicles");
    app.get("/records?type=sites")
        .acting_as(&member)
        .await
        .assert_inertia()
        .has_count("objects.data", 0);
    app.get("/search?q=KDA")
        .acting_as(&member)
        .header("accept", "application/json")
        .await
        .assert_ok()
        .assert_json_path("results.0.entity", "object")
        .assert_json_path("results.0.url", format!("/records/{}", van.id));

    app.get(&page).acting_as(&other_owner).await.assert_not_found();

    app.put(&page)
        .acting_as(&member)
        .from(&page)
        .json(json!({"object_type_id": vehicles.id, "name": "KDA 123B", "owner_id": member.id}))
        .await
        .assert_redirect_to(&page);
    app.delete(&page)
        .acting_as(&member)
        .from(&page)
        .await
        .assert_redirect_to(list);
    app.get(&page).acting_as(&member).await.assert_not_found();
    app.post(format!("/records/object/{}/restoration", van.id))
        .acting_as(&member)
        .from(list)
        .await
        .assert_redirect();
    assert!(
        object_named(&workspace, "KDA 123B").await?.deleted_at.is_none(),
        "a deleted record comes back from Undo"
    );
    Ok(())
}
