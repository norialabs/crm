package jobs

import "app/reach"

var All = []any{
	reach.Outbox{},
	DeliverWebhook{},
	SyncMailbox{},
	PushMeeting{},
}
