package actions

import (
	"context"
	"math/big"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/models"
	"app/tenancy"
)

func MoveToStage(ctx context.Context, deal models.Deal, stage models.PipelineStage, changerID uuid.UUID) (models.Deal, error) {
	if deal.PipelineStageID == stage.ID && deal.PipelineID == stage.PipelineID {
		return deal, nil
	}

	fromStageID := deal.PipelineStageID

	err := model.Update(ctx, &deal, db.Values{
		"pipeline_id":       stage.PipelineID,
		"pipeline_stage_id": stage.ID,
		"stage_entered_at":  date.Now(ctx),
		"rot_alerted_at":    nil,
	})
	if err != nil {
		return deal, err
	}

	status := deal.Status

	return deal, recordChange(ctx, deal, &fromStageID, &status, changerID)
}

func Win(ctx context.Context, deal models.Deal, reason *string, changerID uuid.UUID) (models.Deal, error) {
	fromStatus := deal.Status

	err := model.Update(ctx, &deal, db.Values{
		"status":      models.DealWon,
		"closed_at":   date.Now(ctx),
		"lost_reason": nil,
		"won_reason":  reason,
	})
	if err != nil {
		return deal, err
	}

	stageID := deal.PipelineStageID
	if err := recordChange(ctx, deal, &stageID, &fromStatus, changerID); err != nil {
		return deal, err
	}

	_, err = AccrueCommission(ctx, deal)

	return deal, err
}

func Lose(ctx context.Context, deal models.Deal, reason *string, changerID uuid.UUID) (models.Deal, error) {
	fromStatus := deal.Status

	err := model.Update(ctx, &deal, db.Values{
		"status":      models.DealLost,
		"closed_at":   date.Now(ctx),
		"lost_reason": reason,
		"won_reason":  nil,
	})
	if err != nil {
		return deal, err
	}

	stageID := deal.PipelineStageID
	if err := recordChange(ctx, deal, &stageID, &fromStatus, changerID); err != nil {
		return deal, err
	}

	return deal, VoidUnpaidCommissions(ctx, deal, date.Now(ctx))
}

func Reopen(ctx context.Context, deal models.Deal, changerID uuid.UUID) (models.Deal, error) {
	fromStatus := deal.Status

	err := model.Update(ctx, &deal, db.Values{
		"status":           models.DealOpen,
		"closed_at":        nil,
		"lost_reason":      nil,
		"stage_entered_at": date.Now(ctx),
	})
	if err != nil {
		return deal, err
	}

	stageID := deal.PipelineStageID
	if err := recordChange(ctx, deal, &stageID, &fromStatus, changerID); err != nil {
		return deal, err
	}

	return deal, VoidUnpaidCommissions(ctx, deal, date.Now(ctx))
}

func RecordOpening(ctx context.Context, deal models.Deal, changerID uuid.UUID) error {
	return recordChange(ctx, deal, nil, nil, changerID)
}

func SyncValue(ctx context.Context, deal models.Deal) (models.Deal, error) {
	lines, err := liveLines(ctx, deal)
	if err != nil || len(lines) == 0 {
		return deal, err
	}

	total := new(big.Int)
	for _, line := range lines {
		total.Add(total, big.NewInt(line.TotalMinor()))
	}

	return deal, model.Update(ctx, &deal, db.Values{"value_minor": saturate(total)})
}

func AccrueCommission(ctx context.Context, deal models.Deal) (*models.Commission, error) {
	if deal.PartnerID == nil {
		return nil, nil
	}
	enabled, err := db.SelectOne[bool](tenancy.Without(ctx), "SELECT partners_enabled FROM workspaces WHERE id = ?", deal.WorkspaceID)
	if err != nil || !enabled {
		return nil, err
	}

	hasLive, err := model.Query[models.Commission]().
		WhereEq("workspace_id", deal.WorkspaceID).
		WhereEq("deal_id", deal.ID).
		Scope(models.LiveCommissions).
		Exists(ctx)
	if err != nil || hasLive {
		return nil, err
	}

	partner, err := model.Query[models.Partner]().
		WhereEq("workspace_id", deal.WorkspaceID).
		WhereEq("id", *deal.PartnerID).
		First(ctx)
	if err != nil {
		return nil, err
	}

	amount, err := commissionAmount(ctx, deal, partner)
	if err != nil {
		return nil, err
	}

	if amount == 0 || deal.ValueMinor == 0 {
		return nil, nil
	}

	rate := models.QuoRounded(new(big.Int).Mul(big.NewInt(amount), big.NewInt(10_000)), big.NewInt(deal.ValueMinor))
	rateBps := int32(10_000)
	if rate.IsInt64() && rate.Int64() >= -1<<31 && rate.Int64() < 1<<31 {
		rateBps = int32(rate.Int64())
	}

	commission := models.Commission{
		WorkspaceID: deal.WorkspaceID,
		PartnerID:   *deal.PartnerID,
		DealID:      deal.ID,
		BaseMinor:   deal.ValueMinor,
		RateBps:     rateBps,
		AmountMinor: amount,
		Currency:    deal.Currency,
	}
	if err := model.Create(ctx, &commission); err != nil {
		return nil, err
	}

	return &commission, nil
}

func VoidUnpaidCommissions(ctx context.Context, deal models.Deal, at time.Time) error {
	_, err := model.Query[models.Commission]().
		WhereEq("workspace_id", deal.WorkspaceID).
		WhereEq("deal_id", deal.ID).
		Scope(models.UnpaidCommissions).
		Update(ctx, db.Values{"status": models.CommissionVoid, "voided_at": at})

	return err
}

func commissionAmount(ctx context.Context, deal models.Deal, partner models.Partner) (int64, error) {
	lines, err := liveLines(ctx, deal)
	if err != nil {
		return 0, err
	}

	if len(lines) == 0 {
		return models.Share(deal.ValueMinor, partner.CommissionBps), nil
	}

	overrides, err := model.Query[models.PartnerProduct]().
		WhereEq("workspace_id", deal.WorkspaceID).
		WhereEq("partner_id", partner.ID).
		Scope(models.LivePartnerProducts).
		Get(ctx)
	if err != nil {
		return 0, err
	}

	total := new(big.Int)
	for _, line := range lines {
		rate := partner.CommissionBps
		for _, authorized := range overrides {
			if authorized.ProductID == line.ProductID {
				if authorized.CommissionBps != nil {
					rate = *authorized.CommissionBps
				}
				break
			}
		}

		total.Add(total, big.NewInt(models.Share(line.TotalMinor(), rate)))
	}

	return saturate(total), nil
}

func liveLines(ctx context.Context, deal models.Deal) ([]models.DealProduct, error) {
	return model.Query[models.DealProduct]().
		WhereEq("workspace_id", deal.WorkspaceID).
		WhereEq("deal_id", deal.ID).
		Scope(models.LiveDealProducts).
		Get(ctx)
}

func recordChange(ctx context.Context, deal models.Deal, fromStageID *uuid.UUID, fromStatus *models.DealStatus, changerID uuid.UUID) error {
	change := models.DealStageChange{
		WorkspaceID: deal.WorkspaceID,
		DealID:      deal.ID,
		FromStageID: fromStageID,
		ToStageID:   deal.PipelineStageID,
		FromStatus:  fromStatus,
		ToStatus:    deal.Status,
		ChangerID:   changerID,
		ChangedAt:   date.Now(ctx),
	}

	return model.Create(ctx, &change)
}

func saturate(n *big.Int) int64 {
	if !n.IsInt64() {
		return 1<<63 - 1
	}

	return n.Int64()
}
