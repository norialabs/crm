package jobs

import (
	"app/channels"
	"app/reach"
	"app/telegram"
)

var All = []any{
	channels.Outbox{},
	OnfonReceipt{},
	reach.Outbox{},
	telegram.Outbox{},
	DeliverWebhook{},
	SyncMailbox{},
	PushMeeting{},
}
