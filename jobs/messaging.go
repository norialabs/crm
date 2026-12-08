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

type SMSReceipt struct {
	WorkspaceID uuid.UUID            `json:"workspace_id"`
	ExternalID  string               `json:"external_id"`
	Status      models.MessageStatus `json:"status"`
}

func (SMSReceipt) JobName() string { return "messages.sms_receipt" }

func (SMSReceipt) JobOptions() queue.Options {
	return queue.Options{RetryFor: 2 * time.Minute}
}

func (j SMSReceipt) ApplyOrQueue(ctx context.Context) error {
	found, err := j.apply(ctx)
	if err != nil || found {
		return err
	}
	_, err = queue.Delay(5*time.Second).Dispatch(ctx, j)
	return err
}

func (j SMSReceipt) Handle(ctx context.Context) error {
	found, err := j.apply(ctx)
	if err == nil && !found {
		return queue.Release(10 * time.Second)
	}
	return err
}

func (j SMSReceipt) apply(ctx context.Context) (bool, error) {
	return tenancy.RunValue(tenancy.Without(ctx), j.WorkspaceID, func(ctx context.Context) (bool, error) {
		var failure *string
		if j.Status == models.MessageFailed {
			failure = new("Noria SMS could not deliver this message.")
		}
		return actions.UpdateDelivery(ctx, j.WorkspaceID, channels.NoriaSMS, j.ExternalID, "", j.Status, failure)
	})
}
