package jobs

import (
	"context"
	"time"
	"uuid"

	"go.laravel.com/queue"

	"app/actions"
	"app/channels"
	"app/models"
	"app/tenancy"
)

type OnfonReceipt struct {
	WorkspaceID uuid.UUID            `json:"workspace_id"`
	ExternalID  string               `json:"external_id"`
	Status      models.MessageStatus `json:"status"`
}

func (OnfonReceipt) JobName() string { return "messages.onfon_receipt" }

func (OnfonReceipt) JobOptions() queue.Options {
	return queue.Options{RetryFor: 2 * time.Minute}
}

func (j OnfonReceipt) ApplyOrQueue(ctx context.Context) error {
	found, err := j.apply(ctx)
	if err != nil || found {
		return err
	}
	_, err = queue.Delay(5*time.Second).Dispatch(ctx, j)
	return err
}

func (j OnfonReceipt) Handle(ctx context.Context) error {
	found, err := j.apply(ctx)
	if err == nil && !found {
		return queue.Release(10 * time.Second)
	}
	return err
}

func (j OnfonReceipt) apply(ctx context.Context) (bool, error) {
	return tenancy.RunValue(tenancy.Without(ctx), j.WorkspaceID, func(ctx context.Context) (bool, error) {
		var failure *string
		if j.Status == models.MessageFailed {
			failure = new("Onfon could not deliver this message.")
		}
		return actions.UpdateDelivery(ctx, j.WorkspaceID, channels.Onfon, j.ExternalID, "", j.Status, failure)
	})
}
