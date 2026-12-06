use laravel::model::{create, update};
use laravel::str::Uuid;
use laravel::time::Timestamp;

use crate::models::{
    Commission, CommissionStatus, Deal, DealProduct, DealStageChange, DealStatus, Partner, PartnerProduct,
    PipelineStage,
};

pub async fn move_to_stage(mut deal: Deal, stage: &PipelineStage, changer_id: Uuid) -> laravel::Result<Deal> {
    if deal.pipeline_stage_id == stage.id && deal.pipeline_id == stage.pipeline_id {
        return Ok(deal);
    }

    let from_stage_id = deal.pipeline_stage_id;

    update!(deal {
        pipeline_id: stage.pipeline_id,
        pipeline_stage_id: stage.id,
        stage_entered_at: laravel::now(),
        rot_alerted_at: Option::<Timestamp>::None,
    })
    .await?;

    record_change(&deal, Some(from_stage_id), Some(deal.status), changer_id).await?;

    Ok(deal)
}

pub async fn win(mut deal: Deal, reason: Option<String>, changer_id: Uuid) -> laravel::Result<Deal> {
    let from_status = deal.status;

    update!(deal {
        status: DealStatus::Won,
        closed_at: laravel::now(),
        lost_reason: None::<String>,
        won_reason: reason
    })
    .await?;

    record_change(&deal, Some(deal.pipeline_stage_id), Some(from_status), changer_id).await?;
    accrue_commission(&deal).await?;

    Ok(deal)
}

pub async fn lose(mut deal: Deal, reason: Option<String>, changer_id: Uuid) -> laravel::Result<Deal> {
    let from_status = deal.status;

    update!(deal {
        status: DealStatus::Lost,
        closed_at: laravel::now(),
        lost_reason: reason,
        won_reason: None::<String>
    })
    .await?;

    record_change(&deal, Some(deal.pipeline_stage_id), Some(from_status), changer_id).await?;
    void_unpaid_commissions(&deal, laravel::now().timestamp()).await?;

    Ok(deal)
}

pub async fn reopen(mut deal: Deal, changer_id: Uuid) -> laravel::Result<Deal> {
    let from_status = deal.status;

    update!(deal {
        status: DealStatus::Open,
        closed_at: None::<Timestamp>,
        lost_reason: None::<String>,
        won_reason: None::<String>,
        stage_entered_at: laravel::now(),
        rot_alerted_at: Option::<Timestamp>::None,
    })
    .await?;

    record_change(&deal, Some(deal.pipeline_stage_id), Some(from_status), changer_id).await?;
    void_unpaid_commissions(&deal, laravel::now().timestamp()).await?;

    Ok(deal)
}

pub async fn record_opening(deal: &Deal, changer_id: Uuid) -> laravel::Result<()> {
    record_change(deal, None, None, changer_id).await
}

pub async fn sync_value(mut deal: Deal) -> laravel::Result<Deal> {
    let lines = DealProduct::query()
        .filter(DealProduct::workspace_id.eq(deal.workspace_id) & DealProduct::deal_id.eq(deal.id))
        .filter(DealProduct::is_live())
        .get()
        .await?;

    if !lines.is_empty() {
        let total = lines.iter().map(DealProduct::total_minor).sum::<i64>();

        update!(deal { value_minor: total }).await?;
    }

    Ok(deal)
}

pub async fn accrue_commission(deal: &Deal) -> laravel::Result<Option<Commission>> {
    let Some(partner_id) = deal.partner_id else {
        return Ok(None);
    };

    let has_live = Commission::query()
        .filter(Commission::workspace_id.eq(deal.workspace_id) & Commission::deal_id.eq(deal.id))
        .filter(Commission::is_live())
        .exists()
        .await?;

    if has_live {
        return Ok(None);
    }

    let partner = Partner::query()
        .filter(Partner::workspace_id.eq(deal.workspace_id) & Partner::id.eq(partner_id))
        .first_or_fail()
        .await?;

    let amount = commission_amount(deal, &partner).await?;

    if amount == 0 || deal.value_minor == 0 {
        return Ok(None);
    }

    let rate = crate::money::divide_rounded(i128::from(amount) * 10_000, i128::from(deal.value_minor));
    let rate_bps = i32::try_from(rate).unwrap_or(10_000);

    let commission = create!(Commission {
        workspace_id: deal.workspace_id,
        partner_id,
        deal_id: deal.id,
        base_minor: deal.value_minor,
        rate_bps,
        amount_minor: amount,
        currency: &deal.currency,
    })
    .await?;

    Ok(Some(commission))
}

async fn commission_amount(deal: &Deal, partner: &Partner) -> laravel::Result<i64> {
    let lines = DealProduct::query()
        .filter(DealProduct::workspace_id.eq(deal.workspace_id) & DealProduct::deal_id.eq(deal.id))
        .filter(DealProduct::is_live())
        .get()
        .await?;

    if lines.is_empty() {
        return Ok(crate::money::share(deal.value_minor, partner.commission_bps));
    }

    let overrides = PartnerProduct::query()
        .filter(PartnerProduct::workspace_id.eq(deal.workspace_id) & PartnerProduct::partner_id.eq(partner.id))
        .filter(PartnerProduct::is_live())
        .get()
        .await?;

    let amount = lines
        .iter()
        .map(|line| {
            let rate = overrides
                .iter()
                .find(|authorised| authorised.product_id == line.product_id)
                .and_then(|authorised| authorised.commission_bps)
                .unwrap_or(partner.commission_bps);

            crate::money::share(line.total_minor(), rate)
        })
        .sum();

    Ok(amount)
}

pub async fn void_unpaid_commissions(deal: &Deal, now: Timestamp) -> laravel::Result<()> {
    update!(Commission::query()
        .filter(Commission::workspace_id.eq(deal.workspace_id) & Commission::deal_id.eq(deal.id))
        .filter(Commission::is_unpaid())
    {
        status: CommissionStatus::Void,
        voided_at: now,
    })
    .await?;

    Ok(())
}

async fn record_change(
    deal: &Deal,
    from_stage_id: Option<Uuid>,
    from_status: Option<DealStatus>,
    changer_id: Uuid,
) -> laravel::Result<()> {
    create!(DealStageChange {
        workspace_id: deal.workspace_id,
        deal_id: deal.id,
        from_stage_id,
        to_stage_id: deal.pipeline_stage_id,
        from_status,
        to_status: deal.status,
        changer_id,
        changed_at: laravel::now(),
    })
    .await?;

    Ok(())
}
