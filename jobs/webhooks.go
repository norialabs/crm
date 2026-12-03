package jobs

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"
	"uuid"

	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/httpclient"
	"go.laravel.com/model"
	"go.laravel.com/queue"

	"app/models"
	"app/tenancy"
)

type DeliverWebhook struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	DeliveryID  uuid.UUID `json:"delivery_id"`
}

func (DeliverWebhook) JobName() string { return "webhooks.deliver" }

func (DeliverWebhook) JobOptions() queue.Options {
	return queue.Options{
		Tries:   8,
		Backoff: []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 12 * time.Hour},
		Timeout: 30 * time.Second,
	}
}

var ErrPrivateAddress = errors.New("the address resolves to a private network")

func (j DeliverWebhook) Handle(ctx context.Context) error {
	ctx = tenancy.Without(ctx)

	delivery, endpoint, err := j.load(ctx)
	if db.IsNotFound(err) {
		return queue.Delete()
	}
	if err != nil {
		return err
	}
	if delivery.Status == models.DeliveryDelivered || endpoint.DeletedAt != nil || endpoint.DisabledAt != nil {
		return queue.Delete()
	}

	timestamp := strconv.FormatInt(date.Now(ctx).Unix(), 10)
	response, err := Outbound(ctx).Timeout(15*time.Second).
		Headers(map[string]string{
			"Noria-Event-Id":   delivery.RecordEventID.String(),
			"Noria-Event-Type": delivery.EventType,
			"Noria-Delivery":   delivery.ID.String(),
			"Noria-Signature":  "t=" + timestamp + ",v1=" + Sign(endpoint.Secret.Value, timestamp, delivery.Payload),
			"User-Agent":       "Noria-CRM-Webhooks/1",
		}).
		Body([]byte(delivery.Payload), "application/json").
		Post(ctx, endpoint.URL)
	if errors.Is(err, ErrPrivateAddress) {
		j.record(ctx, delivery, nil, err)
		return queue.Fail(err)
	}
	if err != nil {
		j.record(ctx, delivery, nil, err)
		return err
	}

	status := int32(response.Status)
	if !response.Successful() {
		failure := fmt.Errorf("the endpoint answered %d", response.Status)
		j.record(ctx, delivery, &status, failure)
		return failure
	}

	return tenancy.Run(ctx, j.WorkspaceID, func(ctx context.Context) error {
		return model.Update(ctx, &delivery, db.Values{
			"status":          models.DeliveryDelivered,
			"attempts":        delivery.Attempts + 1,
			"response_status": status,
			"last_error":      nil,
			"delivered_at":    date.Now(ctx),
		})
	})
}

func (j DeliverWebhook) Failed(ctx context.Context, cause error) error {
	return tenancy.Run(tenancy.Without(ctx), j.WorkspaceID, func(ctx context.Context) error {
		delivery, err := model.Query[models.WebhookDelivery]().
			WhereEq("workspace_id", j.WorkspaceID).
			WhereEq("id", j.DeliveryID).
			First(ctx)
		if err != nil {
			return err
		}

		return model.Update(ctx, &delivery, db.Values{"status": models.DeliveryFailed, "failed_at": date.Now(ctx)})
	})
}

func (j DeliverWebhook) load(ctx context.Context) (models.WebhookDelivery, models.WebhookEndpoint, error) {
	var delivery models.WebhookDelivery
	var endpoint models.WebhookEndpoint

	err := tenancy.Run(ctx, j.WorkspaceID, func(ctx context.Context) error {
		var err error
		delivery, err = model.Query[models.WebhookDelivery]().
			WhereEq("workspace_id", j.WorkspaceID).
			WhereEq("id", j.DeliveryID).
			First(ctx)
		if err != nil {
			return err
		}

		endpoint, err = model.Query[models.WebhookEndpoint]().
			WhereEq("workspace_id", j.WorkspaceID).
			WhereEq("id", delivery.WebhookEndpointID).
			First(ctx)

		return err
	})

	return delivery, endpoint, err
}

func (j DeliverWebhook) record(ctx context.Context, delivery models.WebhookDelivery, status *int32, failure error) {
	message := failure.Error()
	if len(message) > 1024 {
		message = message[:1024]
	}

	_ = tenancy.Run(ctx, j.WorkspaceID, func(ctx context.Context) error {
		return model.Update(ctx, &delivery, db.Values{
			"attempts":        delivery.Attempts + 1,
			"response_status": status,
			"last_error":      message,
		})
	})
}

func Sign(secret, timestamp, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "." + payload))

	return hex.EncodeToString(mac.Sum(nil))
}

var sharedAddressSpace = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

func PublicIP(ip net.IP) bool {
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.Equal(net.IPv4bcast) || sharedAddressSpace.Contains(ip))
}

// Checked at connect time, so neither a DNS change nor a redirect can reach a private address.
func Outbound(ctx context.Context) *httpclient.Client {
	client := httpclient.Timeout(15 * time.Second)
	if config.From(ctx).App.Env != config.Production {
		return client
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		if ip := net.ParseIP(host); ip == nil || !PublicIP(ip) {
			return ErrPrivateAddress
		}
		return nil
	}}

	return client.Transport(&http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
	})
}
