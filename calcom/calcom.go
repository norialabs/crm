package calcom

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.laravel.com/httpclient"
)

const (
	CloudURL         = "https://api.cal.com"
	webhookVersion   = "2021-10-20"
	eventTypeVersion = "2026-06-12"
)

var Triggers = []string{"BOOKING_CREATED", "BOOKING_RESCHEDULED", "BOOKING_CANCELLED", "BOOKING_REJECTED", "BOOKING_NO_SHOW_UPDATED"}

var ErrRefused = errors.New("Cal.com refused the API key")

type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("Cal.com answered %d: %s", e.Status, e.Message)
}

type Profile struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	TimeZone string `json:"timeZone"`
}

type EventType struct {
	ID              int64  `json:"id"`
	Title           string `json:"title"`
	Slug            string `json:"slug"`
	LengthInMinutes int    `json:"lengthInMinutes"`
	Hidden          bool   `json:"hidden"`
	BookingURL      string `json:"bookingUrl"`
}

func request(key string) *httpclient.Client {
	return httpclient.Timeout(15 * time.Second).Token(key).AcceptJSON()
}

func failure(response *httpclient.Response) error {
	if response.Status == http.StatusUnauthorized || response.Status == http.StatusForbidden {
		return ErrRefused
	}
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(response.Body, &body)

	return &APIError{Status: response.Status, Message: cmp.Or(body.Error.Message, body.Message, http.StatusText(response.Status))}
}

func Me(ctx context.Context, base, key string) (Profile, error) {
	response, err := request(key).Get(ctx, strings.TrimRight(base, "/")+"/v2/me")
	if err != nil {
		return Profile{}, err
	}
	if !response.Successful() {
		return Profile{}, failure(response)
	}
	answer, err := response.JSON[struct {
		Data Profile `json:"data"`
	}]()

	return answer.Data, err
}

func EventTypes(ctx context.Context, base, key, username string) ([]EventType, error) {
	response, err := request(key).
		Header("cal-api-version", eventTypeVersion).
		QueryParam("username", username).
		Get(ctx, strings.TrimRight(base, "/")+"/v2/event-types")
	if err != nil {
		return nil, err
	}
	if !response.Successful() {
		return nil, failure(response)
	}
	answer, err := response.JSON[struct {
		Data []EventType `json:"data"`
	}]()

	return answer.Data, err
}

func CreateWebhook(ctx context.Context, base, key, subscriber, secret string) (string, error) {
	response, err := request(key).
		JSON(map[string]any{
			"subscriberUrl": subscriber,
			"triggers":      Triggers,
			"active":        true,
			"secret":        secret,
			"version":       webhookVersion,
		}).
		Post(ctx, strings.TrimRight(base, "/")+"/v2/webhooks")
	if err != nil {
		return "", err
	}
	if !response.Successful() {
		return "", failure(response)
	}
	answer, err := response.JSON[struct {
		Data struct {
			ID json.RawMessage `json:"id"`
		} `json:"data"`
	}]()
	if err != nil {
		return "", err
	}

	return strings.Trim(string(answer.Data.ID), `"`), nil
}

func DeleteWebhook(ctx context.Context, base, key, id string) error {
	response, err := request(key).Delete(ctx, strings.TrimRight(base, "/")+"/v2/webhooks/"+id)
	if err != nil {
		return err
	}
	if !response.Successful() && response.Status != http.StatusNotFound {
		return failure(response)
	}

	return nil
}

func ValidSignature(secret, header string, body []byte) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)

	return hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(strings.TrimSpace(header)))
}

type Person struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	TimeZone string `json:"timeZone"`
}

type Booking struct {
	UID                string    `json:"uid"`
	Title              string    `json:"title"`
	Description        string    `json:"description"`
	AdditionalNotes    string    `json:"additionalNotes"`
	StartTime          time.Time `json:"startTime"`
	EndTime            time.Time `json:"endTime"`
	Location           string    `json:"location"`
	Status             string    `json:"status"`
	Organizer          Person    `json:"organizer"`
	Attendees          []Person  `json:"attendees"`
	RescheduleUID      string    `json:"rescheduleUid"`
	CancellationReason string    `json:"cancellationReason"`
	Metadata           struct {
		VideoCallURL string `json:"videoCallUrl"`
		NoriaBooking string `json:"noria_booking"`
	} `json:"metadata"`
	Responses map[string]struct {
		Value json.RawMessage `json:"value"`
	} `json:"responses"`
	UTMContent string `json:"utm_content"`
	Tracking   struct {
		UTMContent string `json:"utmContent"`
		Content    string `json:"utm_content"`
	} `json:"tracking"`
}

func (b Booking) NoriaAttribution() string {
	if b.Metadata.NoriaBooking != "" {
		return b.Metadata.NoriaBooking
	}
	var answer string
	if json.Unmarshal(b.Responses["noria_booking"].Value, &answer) == nil && answer != "" {
		return answer
	}
	for _, value := range []string{b.UTMContent, b.Tracking.UTMContent, b.Tracking.Content} {
		if token, ok := strings.CutPrefix(value, "noria:"); ok {
			return token
		}
	}
	return ""
}

type Event struct {
	Trigger string  `json:"triggerEvent"`
	Payload Booking `json:"payload"`
}

func (b Booking) Guest() (Person, bool) {
	for _, attendee := range b.Attendees {
		if attendee.Email != "" && !strings.EqualFold(attendee.Email, b.Organizer.Email) {
			return attendee, true
		}
	}

	return Person{}, false
}
