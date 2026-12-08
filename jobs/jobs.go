package jobs

import (
	"app/channels"
	"app/reach"
	"app/telegram"
)

var All = []any{
	channels.Outbox{},
	SMSReceipt{},
	reach.Outbox{},
	telegram.Outbox{},
	DeliverWebhook{},
	SyncMailbox{},
	PushMeeting{},
}
