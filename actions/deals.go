package actions

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"strings"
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

type StageRecord struct {
	StageID uuid.UUID `json:"stage_id"`
	Won     int64     `json:"won"`
	Closed  int64     `json:"closed"`
}

func StageRecords(ctx context.Context, workspaceID uuid.UUID) (map[uuid.UUID]StageRecord, error) {
	rows, err := db.Select[StageRecord](ctx, `SELECT c.to_stage_id AS stage_id,
            count(DISTINCT d.id) FILTER (WHERE d.status = 'won') AS won, count(DISTINCT d.id) AS closed
        FROM deal_stage_changes c JOIN deals d ON d.workspace_id = c.workspace_id AND d.id = c.deal_id
        WHERE c.workspace_id = ? AND d.deleted_at IS NULL AND d.status IN ('won', 'lost')
        GROUP BY c.to_stage_id`, workspaceID)
	if err != nil {
		return nil, err
	}
	records := make(map[uuid.UUID]StageRecord, len(rows))
	for _, row := range rows {
		records[row.StageID] = row
	}

	return records, nil
}

const priorWeight = 5

func Predict(deal models.Deal, stage models.PipelineStage, record StageRecord, today date.Date) (int16, string) {
	rate := (float64(record.Won) + priorWeight*float64(stage.Probability)/100) / (float64(record.Closed) + priorWeight)
	reasons := []string{fmt.Sprintf("deals that reached %s here closed won %d of %d", stage.Name, record.Won, record.Closed)}
	if record.Closed == 0 {
		reasons = []string{fmt.Sprintf("no closed deals have reached %s yet, so the stage's %d%% stands", stage.Name, stage.Probability)}
	}

	if deal.HealthScore != nil {
		switch score := *deal.HealthScore; {
		case score < 40:
			rate *= 0.55
			reasons = append(reasons, fmt.Sprintf("health %d", score))
		case score < 70:
			rate *= 0.8
			reasons = append(reasons, fmt.Sprintf("health %d", score))
		}
	}
	if deal.ExpectedCloseOn != nil && deal.ExpectedCloseOn.Before(today) {
		rate *= 0.75
		reasons = append(reasons, "its close date has passed")
	}

	return int16(min(99, max(1, math.Round(rate*100)))), strings.Join(reasons, "; ")
}
