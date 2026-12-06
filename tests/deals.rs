mod support;

use app::models::{Commission, CommissionStatus, Deal, DealProduct, DealStageChange, DealStatus, PartnerProduct};
use laravel::model::create;
use laravel::testing::prelude::*;
use support::{company, deal, owner_with_workspace, partner, path, product, reload, stages};

#[laravel::test]
async fn guests_are_sent_to_sign_in(app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;

    app.get(path(&workspace, "/deals")).await.assert_redirect_to("/login");

    Ok(())
}

#[laravel::test]
async fn the_board_shows_open_deals_in_the_first_pipeline(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    deal(&workspace, &owner, "Payroll rollout", 12_000_000, None).await?;

    app.get(path(&workspace, "/deals"))
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .component("deals/Index")
        .equals("view", "board")
        .has_count("deals", 1)
        .equals("deals.0.title", "Payroll rollout");

    Ok(())
}

#[laravel::test]
async fn creating_a_deal_records_where_it_opened(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let stage = stages(&workspace).await?.remove(1);
    let stage_id = stage.id.to_string();

    app.post(path(&workspace, "/deals"))
        .acting_as(&owner)
        .form([
            ("title", "Fleet tracking"),
            ("pipeline_stage_id", stage_id.as_str()),
            ("value", "1250.50"),
        ])
        .await
        .assert_redirect();

    let (deal, changes) = reload(&workspace, async || {
        let deal = Deal::first_where(Deal::title.eq("Fleet tracking"))
            .await?
            .expect("deal");
        let changes = DealStageChange::query()
            .filter(DealStageChange::deal_id.eq(deal.id))
            .get()
            .await?;
        Ok((deal, changes))
    })
    .await?;

    assert_eq!(deal.value_minor, 1_251);
    assert_eq!(deal.pipeline_stage_id, stage.id);
    assert_eq!(deal.owner_id, owner.id);
    assert_eq!(changes.len(), 1);
    assert_eq!(changes[0].from_stage_id, None);

    Ok(())
}

#[laravel::test]
async fn a_deal_cannot_point_at_another_workspaces_company(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (_, other) = owner_with_workspace("Globex").await?;
    let theirs = company(&other, "Their customer").await?;
    let stage_id = stages(&workspace).await?.remove(0).id.to_string();
    let theirs_id = theirs.id.to_string();

    app.post(path(&workspace, "/deals"))
        .acting_as(&owner)
        .form([
            ("title", "Sneaky"),
            ("pipeline_stage_id", stage_id.as_str()),
            ("company_id", theirs_id.as_str()),
        ])
        .await
        .assert_invalid(&["company_id"]);

    let created = reload(&workspace, async || Deal::query().count().await).await?;
    assert_eq!(created, 0);

    Ok(())
}

#[laravel::test]
async fn another_workspaces_deal_is_not_found(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (other_owner, other) = owner_with_workspace("Globex").await?;
    let theirs = deal(&other, &other_owner, "Their deal", 1_000, None).await?;

    app.get(path(&workspace, &format!("/deals/{}", theirs.id)))
        .acting_as(&owner)
        .await
        .assert_not_found();

    Ok(())
}

#[laravel::test]
async fn moving_a_deal_records_the_change(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let opened = deal(&workspace, &owner, "Payroll", 5_000, None).await?;
    let next = stages(&workspace).await?.remove(2);
    let next_id = next.id.to_string();

    app.put(path(&workspace, &format!("/deals/{}/stage", opened.id)))
        .acting_as(&owner)
        .form([("pipeline_stage_id", next_id.as_str())])
        .await
        .assert_redirect();

    let (moved, changes) = reload(&workspace, async || {
        let moved = Deal::find_or_fail(opened.id).await?;
        let changes = DealStageChange::query()
            .filter(DealStageChange::deal_id.eq(opened.id))
            .order_by(DealStageChange::id)
            .get()
            .await?;
        Ok((moved, changes))
    })
    .await?;

    assert_eq!(moved.pipeline_stage_id, next.id);
    assert_eq!(changes.len(), 2);
    assert_eq!(changes[1].from_stage_id, Some(opened.pipeline_stage_id));
    assert_eq!(changes[1].to_stage_id, next.id);

    Ok(())
}

#[laravel::test]
async fn a_closed_deal_must_be_reopened_before_it_moves(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let opened = deal(&workspace, &owner, "Payroll", 5_000, None).await?;
    let next_id = stages(&workspace).await?.remove(1).id.to_string();

    app.post(path(&workspace, &format!("/deals/{}/outcome", opened.id)))
        .acting_as(&owner)
        .form([("outcome", "lost"), ("lost_reason", "Price")])
        .await
        .assert_redirect();

    app.put(path(&workspace, &format!("/deals/{}/stage", opened.id)))
        .acting_as(&owner)
        .form([("pipeline_stage_id", next_id.as_str())])
        .await
        .assert_invalid(&["pipeline_stage_id"]);

    let lost = reload(&workspace, async || Deal::find_or_fail(opened.id).await).await?;
    assert_eq!(lost.status, DealStatus::Lost);
    assert_eq!(lost.lost_reason.as_deref(), Some("Price"));
    assert!(lost.closed_at.is_some());

    Ok(())
}

#[laravel::test]
async fn winning_a_partner_deal_accrues_commission_at_the_partner_rates(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    let payroll = product(&workspace, "PAY", 1_000_000).await?;
    let tracking = product(&workspace, "TRK", 500_000).await?;
    let sold = deal(&workspace, &owner, "Bundle", 0, Some(reseller.id)).await?;

    reload(&workspace, async || {
        create!(PartnerProduct {
            workspace_id: workspace.id,
            partner_id: reseller.id,
            product_id: tracking.id,
            commission_bps: 2_000,
        })
        .await
    })
    .await?;

    let payroll_id = payroll.id.to_string();
    let tracking_id = tracking.id.to_string();

    app.post(path(&workspace, &format!("/deals/{}/products", sold.id)))
        .acting_as(&owner)
        .form([("product_id", payroll_id.as_str()), ("quantity", "2")])
        .await
        .assert_redirect();

    app.post(path(&workspace, &format!("/deals/{}/products", sold.id)))
        .acting_as(&owner)
        .form([
            ("product_id", tracking_id.as_str()),
            ("quantity", "1"),
            ("discount_percent", "10"),
        ])
        .await
        .assert_redirect();

    app.post(path(&workspace, &format!("/deals/{}/outcome", sold.id)))
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();

    let (won, commissions) = reload(&workspace, async || {
        let won = Deal::find_or_fail(sold.id).await?;
        let commissions = Commission::query()
            .filter(Commission::deal_id.eq(sold.id))
            .get()
            .await?;
        Ok((won, commissions))
    })
    .await?;

    assert_eq!(won.status, DealStatus::Won);
    assert_eq!(won.value_minor, 2_000_000 + 450_000);
    assert_eq!(commissions.len(), 1);
    assert_eq!(commissions[0].amount_minor, 200_000 + 90_000);
    assert_eq!(commissions[0].base_minor, won.value_minor);
    assert_eq!(commissions[0].status, CommissionStatus::Accrued);

    Ok(())
}

#[laravel::test]
async fn reopening_voids_unpaid_commission_and_winning_again_accrues_afresh(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_500).await?;
    let sold = deal(&workspace, &owner, "Licences", 100_000, Some(reseller.id)).await?;
    let outcome = path(&workspace, &format!("/deals/{}/outcome", sold.id));

    app.post(&outcome)
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();
    app.delete(&outcome).acting_as(&owner).await.assert_redirect();
    app.post(&outcome)
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();

    let commissions = reload(&workspace, async || {
        Commission::query()
            .filter(Commission::deal_id.eq(sold.id))
            .order_by(Commission::id)
            .get()
            .await
    })
    .await?;

    assert_eq!(commissions.len(), 2);
    assert_eq!(commissions[0].status, CommissionStatus::Void);
    assert_eq!(commissions[1].status, CommissionStatus::Accrued);
    assert_eq!(commissions[1].amount_minor, 15_000);

    Ok(())
}

#[laravel::test]
async fn removing_the_last_line_keeps_the_value_it_had(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let item = product(&workspace, "PAY", 3_000).await?;
    let sold = deal(&workspace, &owner, "Payroll", 0, None).await?;
    let item_id = item.id.to_string();

    app.post(path(&workspace, &format!("/deals/{}/products", sold.id)))
        .acting_as(&owner)
        .form([
            ("product_id", item_id.as_str()),
            ("quantity", "3"),
            ("unit_price", "25"),
        ])
        .await
        .assert_redirect();

    let line = reload(&workspace, async || {
        DealProduct::first_where(DealProduct::deal_id.eq(sold.id)).await
    })
    .await?
    .expect("line");
    assert_eq!(line.unit_price_minor, 25);

    let valued = reload(&workspace, async || Deal::find_or_fail(sold.id).await).await?;
    assert_eq!(valued.value_minor, 75);

    app.delete(path(&workspace, &format!("/deals/{}/products/{}", sold.id, line.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    let after = reload(&workspace, async || Deal::find_or_fail(sold.id).await).await?;
    assert_eq!(after.value_minor, 75);

    Ok(())
}

#[laravel::test]
async fn a_removed_line_is_kept_but_no_longer_counts_toward_the_value(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let payroll = product(&workspace, "PAY", 3_000).await?;
    let tracking = product(&workspace, "TRK", 1_000).await?;
    let sold = deal(&workspace, &owner, "Bundle", 0, None).await?;
    let lines = path(&workspace, &format!("/deals/{}/products", sold.id));

    for item in [&payroll, &tracking] {
        let item_id = item.id.to_string();

        app.post(&lines)
            .acting_as(&owner)
            .form([("product_id", item_id.as_str()), ("quantity", "1")])
            .await
            .assert_redirect();
    }

    let removed = reload(&workspace, async || {
        DealProduct::first_where(DealProduct::deal_id.eq(sold.id) & DealProduct::product_id.eq(tracking.id)).await
    })
    .await?
    .expect("line");

    app.delete(format!("{lines}/{}", removed.id))
        .acting_as(&owner)
        .await
        .assert_redirect();

    let (valued, kept) = reload(&workspace, async || {
        Ok((
            Deal::find_or_fail(sold.id).await?,
            DealProduct::find_or_fail(removed.id).await?,
        ))
    })
    .await?;
    assert_eq!(valued.value_minor, 3_000);
    assert!(kept.deleted_at.is_some());

    app.delete(format!("{lines}/{}", removed.id))
        .acting_as(&owner)
        .await
        .assert_not_found();

    Ok(())
}

#[laravel::test]
async fn deleting_a_won_deal_keeps_it_won_and_voids_unpaid_commission(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    let sold = deal(&workspace, &owner, "Licences", 100_000, Some(reseller.id)).await?;

    app.post(path(&workspace, &format!("/deals/{}/outcome", sold.id)))
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();

    app.delete(path(&workspace, &format!("/deals/{}", sold.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    let (deleted, commission) = reload(&workspace, async || {
        let deleted = Deal::find_or_fail(sold.id).await?;
        let commission = Commission::first_where(Commission::deal_id.eq(sold.id))
            .await?
            .expect("commission");
        Ok((deleted, commission))
    })
    .await?;

    assert_eq!(deleted.status, DealStatus::Won);
    assert!(deleted.deleted_at.is_some());
    assert_eq!(commission.status, CommissionStatus::Void);

    Ok(())
}

#[laravel::test]
async fn close_reasons_are_workspace_choices_and_closed_deals_keep_their_reason(
    app: Application,
) -> laravel::Result<()> {
    use app::models::{CloseOutcome, CloseReason, Role};

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (outside, other_workspace) = owner_with_workspace("Outside").await?;
    let member = support::member_of(&workspace, Role::Member).await?;
    let deal = deal(&workspace, &owner, "Payroll rollout", 10_000, None).await?;
    let settings = path(&workspace, "/settings/pipelines");
    let endpoint = path(&workspace, "/close-reasons");

    app.get(&settings)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("close_reasons", 11);
    app.post(&endpoint)
        .acting_as(&member)
        .form([("outcome", "won"), ("label", "Channel partner")])
        .await
        .assert_forbidden();
    app.post(&endpoint)
        .acting_as(&owner)
        .header("referer", &settings)
        .form([("outcome", "won"), ("label", " Channel partner ")])
        .await
        .assert_redirect_to(&settings);
    app.post(&endpoint)
        .acting_as(&owner)
        .header("referer", &settings)
        .form([("outcome", "won"), ("label", "channel PARTNER")])
        .await
        .assert_invalid(&["label"]);

    let reason = reload(&workspace, async || {
        CloseReason::query()
            .filter(CloseReason::label.eq("Channel partner"))
            .first_or_fail()
            .await
    })
    .await?;
    assert_eq!(reason.outcome, CloseOutcome::Won);
    app.delete(path(&other_workspace, &format!("/close-reasons/{}", reason.id)))
        .acting_as(&outside)
        .await
        .assert_not_found();

    let deal_page = path(&workspace, &format!("/deals/{}", deal.id));
    let outcome = format!("{deal_page}/outcome");
    app.post(&outcome)
        .acting_as(&owner)
        .header("referer", &deal_page)
        .form([("outcome", "won"), ("won_reason", "Channel partner")])
        .await
        .assert_redirect_to(&deal_page);
    app.delete(path(&workspace, &format!("/close-reasons/{}", reason.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();
    app.get(&deal_page)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("deal.won_reason", "Channel partner")
        .has_count("lookups.close_reasons", 11);
    app.delete(&outcome).acting_as(&owner).await.assert_redirect();
    let reopened = reload(&workspace, async || Deal::find_or_fail(deal.id).await).await?;
    assert_eq!(reopened.status, DealStatus::Open);
    assert!(reopened.won_reason.is_none());
    Ok(())
}

async fn active_pipelines(workspace: &app::models::Workspace) -> laravel::Result<Vec<app::models::Pipeline>> {
    use app::models::{Pipeline, PipelineStage};
    reload(workspace, async || {
        Pipeline::query()
            .with(Pipeline::stages.query(|stages| {
                stages
                    .filter(PipelineStage::is_active())
                    .order_by(PipelineStage::position)
                    .order_by(PipelineStage::id)
            }))
            .filter(Pipeline::workspace_id.eq(workspace.id) & Pipeline::is_active())
            .order_by(Pipeline::position)
            .get()
            .await
    })
    .await
}

fn stage_names(pipeline: &app::models::Pipeline) -> Vec<String> {
    pipeline.stages.iter().map(|stage| stage.name.clone()).collect()
}

async fn deal_commissions(workspace: &app::models::Workspace, deal: &Deal) -> laravel::Result<Vec<Commission>> {
    reload(workspace, async || {
        Commission::query()
            .filter(Commission::workspace_id.eq(workspace.id) & Commission::deal_id.eq(deal.id))
            .order_by(Commission::id)
            .get()
            .await
    })
    .await
}

#[laravel::test]
async fn commission_rounds_to_the_nearest_shilling(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_250).await?;
    let half_up = deal(&workspace, &owner, "Half up", 1_004, Some(reseller.id)).await?;
    let down = deal(&workspace, &owner, "Down", 1_003, Some(reseller.id)).await?;

    for sold in [&half_up, &down] {
        let page = path(&workspace, &format!("/deals/{}", sold.id));
        app.post(format!("{page}/outcome"))
            .acting_as(&owner)
            .from(&page)
            .form([("outcome", "won")])
            .await
            .assert_redirect_back();
    }

    assert_eq!(deal_commissions(&workspace, &half_up).await?[0].amount_minor, 126);
    assert_eq!(deal_commissions(&workspace, &down).await?[0].amount_minor, 125);
    Ok(())
}

#[laravel::test]
async fn managers_add_pipelines_and_shape_their_stages(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = support::member_of(&workspace, app::models::Role::Member).await?;
    let settings = "/settings/pipelines";

    app.post("/pipelines")
        .acting_as(&member)
        .form([("name", "Renewals")])
        .await
        .assert_forbidden();
    app.post("/pipelines")
        .acting_as(&owner)
        .from(settings)
        .form([("name", "Renewals")])
        .await
        .assert_redirect_back_without_errors();

    let pipelines = active_pipelines(&workspace).await?;
    assert_eq!(pipelines.len(), 2);
    assert_eq!(pipelines[1].name, "Renewals");
    assert_eq!(pipelines[1].stages.len(), 5);
    let renewals = &pipelines[1];
    let stages_path = format!("/pipelines/{}/stages", renewals.id);

    app.post(&stages_path)
        .acting_as(&member)
        .form([("name", "Signed"), ("probability", "100")])
        .await
        .assert_forbidden();
    app.post(&stages_path)
        .acting_as(&owner)
        .from(settings)
        .form([("name", "Signed"), ("probability", "120")])
        .await
        .assert_invalid(&["probability"]);
    app.post(&stages_path)
        .acting_as(&owner)
        .from(settings)
        .form([("name", "Signed"), ("probability", "100")])
        .await
        .assert_redirect_back_without_errors();

    let renewals = active_pipelines(&workspace).await?.remove(1);
    let names = stage_names(&renewals);
    assert_eq!(names.len(), 6);
    assert_eq!(names[5], "Signed");

    let first = format!("/stages/{}", renewals.stages[0].id);
    app.put(&first)
        .acting_as(&owner)
        .from(settings)
        .form([("name", "Discovery"), ("probability", "5"), ("rot_days", "14")])
        .await
        .assert_redirect_back_without_errors();
    app.put(&first)
        .acting_as(&owner)
        .from(settings)
        .form([("name", "Discovery"), ("probability", "5"), ("rot_days", "0")])
        .await
        .assert_invalid(&["rot_days"]);

    let reversed: Vec<String> = renewals.stages.iter().rev().map(|stage| stage.id.to_string()).collect();
    let order = format!("/pipelines/{}/stage-order", renewals.id);
    let pairs = |ids: &[String]| ids.iter().map(|id| ("stage_ids[]", id.clone())).collect::<Vec<_>>();
    app.put(&order)
        .acting_as(&member)
        .form(pairs(&reversed))
        .await
        .assert_forbidden();
    app.put(&order)
        .acting_as(&owner)
        .from(settings)
        .form(pairs(&reversed[1..]))
        .await
        .assert_invalid(&["stage_ids"]);
    let mut repeated = reversed[1..].to_vec();
    repeated.push(reversed[1].clone());
    app.put(&order)
        .acting_as(&owner)
        .from(settings)
        .form(pairs(&repeated))
        .await
        .assert_invalid(&["stage_ids"]);
    app.put(&order)
        .acting_as(&owner)
        .from(settings)
        .form(pairs(&reversed))
        .await
        .assert_redirect_back_without_errors();

    let renewals = active_pipelines(&workspace).await?.remove(1);
    assert_eq!(
        stage_names(&renewals),
        [
            "Signed",
            "Commitment",
            "Negotiation",
            "Proposal",
            "Qualified",
            "Discovery"
        ]
    );
    assert_eq!(renewals.stages[5].rot_days, Some(14));

    app.put(format!("/pipelines/{}", renewals.id))
        .acting_as(&owner)
        .from(settings)
        .form([("name", "Renewals and upsell")])
        .await
        .assert_redirect_back();
    assert_eq!(active_pipelines(&workspace).await?[1].name, "Renewals and upsell");
    Ok(())
}

#[laravel::test]
async fn stages_and_pipelines_holding_open_deals_stay(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let settings = "/settings/pipelines";
    let sales = active_pipelines(&workspace).await?.remove(0);
    let sold = deal(&workspace, &owner, "Payroll", 1_000, None).await?;
    let holding = sales.stages[0].clone();
    let sales_path = format!("/pipelines/{}", sales.id);
    let holding_path = format!("/stages/{}", holding.id);

    app.delete(&sales_path)
        .acting_as(&owner)
        .from(settings)
        .await
        .assert_invalid(&["pipeline"]);
    app.post("/pipelines")
        .acting_as(&owner)
        .from(settings)
        .form([("name", "Renewals")])
        .await
        .assert_redirect_back();
    app.delete(&sales_path)
        .acting_as(&owner)
        .from(settings)
        .await
        .assert_invalid(&["pipeline"]);
    app.delete(&holding_path)
        .acting_as(&owner)
        .from(settings)
        .await
        .assert_invalid(&["stage"]);

    let page = format!("/deals/{}", sold.id);
    app.post(format!("{page}/outcome"))
        .acting_as(&owner)
        .from(&page)
        .form([("outcome", "won")])
        .await
        .assert_redirect_back();

    app.delete(&holding_path)
        .acting_as(&owner)
        .from(settings)
        .await
        .assert_redirect_back_without_errors();
    let names = stage_names(&active_pipelines(&workspace).await?[0]);
    assert_eq!(names.len(), 4);
    assert!(!names.contains(&holding.name));
    app.get(&page)
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .equals("deal.pipeline_stage_id", holding.id.to_string());

    app.delete(&sales_path)
        .acting_as(&owner)
        .from(settings)
        .await
        .assert_redirect_back_without_errors();
    let remaining = active_pipelines(&workspace).await?;
    assert_eq!(remaining.len(), 1);
    assert_eq!(remaining[0].name, "Renewals");
    app.delete(format!("/pipelines/{}", remaining[0].id))
        .acting_as(&owner)
        .from(settings)
        .await
        .assert_invalid(&["pipeline"]);

    for stage in &remaining[0].stages[1..] {
        app.delete(format!("/stages/{}", stage.id))
            .acting_as(&owner)
            .from(settings)
            .await
            .assert_redirect_back();
    }
    app.delete(format!("/stages/{}", remaining[0].stages[0].id))
        .acting_as(&owner)
        .from(settings)
        .await
        .assert_invalid(&["stage"]);
    Ok(())
}

#[laravel::test]
async fn pipelines_and_stages_of_another_workspace_are_not_found(app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;
    let (outsider, _) = owner_with_workspace("Other").await?;
    let theirs = active_pipelines(&workspace).await?.remove(0);
    let stage = format!("/stages/{}", theirs.stages[0].id);
    let pipeline = format!("/pipelines/{}", theirs.id);

    app.put(&pipeline)
        .acting_as(&outsider)
        .form([("name", "Mine")])
        .await
        .assert_not_found();
    app.delete(&pipeline).acting_as(&outsider).await.assert_not_found();
    app.post(format!("{pipeline}/stages"))
        .acting_as(&outsider)
        .form([("name", "Mine"), ("probability", "10")])
        .await
        .assert_not_found();
    app.put(&stage)
        .acting_as(&outsider)
        .form([("name", "Mine"), ("probability", "10")])
        .await
        .assert_not_found();
    app.delete(&stage).acting_as(&outsider).await.assert_not_found();
    Ok(())
}

#[laravel::test]
async fn one_field_of_a_deal_changes_in_place(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (other_owner, _) = owner_with_workspace("Globex").await?;
    let sold = deal(&workspace, &owner, "Payroll", 5_000, None).await?;
    let page = "/deals";
    let deal_path = format!("/deals/{}", sold.id);
    let fresh = async || reload(&workspace, async || Deal::find_or_fail(sold.id).await).await;

    app.patch(&deal_path)
        .acting_as(&owner)
        .from(page)
        .json(json!({ "expected_close_on": "2027-03-31" }))
        .await
        .assert_redirect_to(page);
    let got = fresh().await?;
    assert_eq!(
        got.expected_close_on.map(|on| on.to_string()).as_deref(),
        Some("2027-03-31")
    );
    assert_eq!(got.value_minor, 5_000);

    app.patch(&deal_path)
        .acting_as(&owner)
        .from(page)
        .json(json!({ "value": "12500" }))
        .await
        .assert_redirect_to(page);
    let got = fresh().await?;
    assert_eq!(got.value_minor, 12_500);
    assert!(got.expected_close_on.is_some());
    assert_eq!(got.title, "Payroll");

    app.patch(&deal_path)
        .acting_as(&owner)
        .from(page)
        .json(json!({ "expected_close_on": null }))
        .await
        .assert_redirect_to(page);
    assert!(fresh().await?.expected_close_on.is_none());

    app.patch(&deal_path)
        .acting_as(&owner)
        .from(page)
        .json(json!({ "value": "-4" }))
        .await
        .assert_invalid(&["value"]);
    app.patch(&deal_path)
        .acting_as(&other_owner)
        .from(page)
        .json(json!({ "value": "1" }))
        .await
        .assert_not_found();

    let item = product(&workspace, "PAY", 3_000).await?;
    app.post(format!("{deal_path}/products"))
        .acting_as(&owner)
        .from(&deal_path)
        .json(json!({ "product_id": item.id, "quantity": 2 }))
        .await
        .assert_redirect_to(&deal_path);
    app.patch(&deal_path)
        .acting_as(&owner)
        .from(page)
        .json(json!({ "value": "1" }))
        .await
        .assert_invalid(&["value"]);
    Ok(())
}
