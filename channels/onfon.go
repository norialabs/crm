package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/httpclient"

	"app/services"
)

var smsPunctuation = strings.NewReplacer("‘", "'", "’", "'", "“", "\"", "”", "\"", "–", "-", "—", "-", "…", "...", "\u200b", "", "\u200c", "", "\u200d", "", "\ufeff", "", "\u00a0", " ")

func sendOnfon(ctx context.Context, settings services.Onfon, message Message) (string, error) {
	base, err := onfonURL(settings)
	if err != nil {
		return "", err
	}
	phone, ok := destinationPhone(message.To)
	if !ok {
		return "", errors.New("Enter a valid SMS phone number.")
	}
	payload := map[string]any{
		"SenderId": settings.SenderID, "ApiKey": settings.APIKey, "ClientId": settings.ClientID,
		"MessageParameters": []map[string]string{{"Number": strings.TrimPrefix(phone, "+"), "Text": smsPunctuation.Replace(message.Text)}},
	}
	client := httpclient.Timeout(10 * time.Second).ConnectTimeout(3 * time.Second).CheckRedirect(refuseRedirect).JSON(payload)
	if settings.AccessKey != "" {
		client = client.Header("AccessKey", settings.AccessKey)
	}
	response, err := client.Post(ctx, base+"/SendBulkSMS")
	if err != nil {
		return "", errors.New("Onfon did not confirm whether the SMS was accepted.")
	}
	var result struct {
		ErrorCode json.RawMessage `json:"ErrorCode"`
		Data      []struct {
			MessageID json.RawMessage `json:"MessageId"`
		} `json:"Data"`
	}
	code := ""
	if json.Unmarshal(response.Body, &result) == nil {
		code = strings.Trim(string(result.ErrorCode), "\"")
	}
	if response.Successful() && (code == "0" || code == "000" || code == "") && len(result.Data) > 0 {
		id := strings.Trim(string(result.Data[0].MessageID), "\"")
		if id != "" && id != "null" && len(id) <= 512 {
			return id, nil
		}
	}
	if code == "0" || code == "000" || code == "" {
		return "", fmt.Errorf("Onfon did not confirm SMS acceptance (HTTP %d).", response.Status)
	}
	return "", fmt.Errorf("Onfon rejected the SMS (HTTP %d, provider code %s).", response.Status, numericCode(code))
}

func onfonURL(settings services.Onfon) (string, error) {
	base, err := url.Parse(settings.BaseURL)
	if err == nil && base.Scheme == "https" && base.User == nil && !base.ForceQuery && base.RawQuery == "" && base.Fragment == "" && (base.Port() == "" || base.Port() == "443") {
		host := strings.ToLower(base.Hostname())
		for _, allowed := range strings.Split(settings.AllowedHosts, ",") {
			allowed = strings.ToLower(strings.TrimSpace(allowed))
			if allowed != "" && host == allowed {
				return strings.TrimRight(base.String(), "/"), nil
			}
		}
	}
	return "", errors.New("The Onfon URL must use HTTPS and an approved provider host.")
}

func numericCode(code string) string {
	if len(code) > 12 || strings.ContainsFunc(code, func(r rune) bool { return r < '0' || r > '9' }) {
		return "unknown"
	}
	return code
}

func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

var creditLabel = regexp.MustCompile(`[^0-9.]`)

func (r Route) SMSBalance(ctx context.Context) (int64, error) {
	if r.Provider != Onfon {
		return 0, errors.New("an Onfon sender is required to read the SMS balance")
	}
	settings := r.SMS
	base, err := onfonURL(settings)
	if err != nil {
		return 0, err
	}
	client := httpclient.Timeout(10*time.Second).ConnectTimeout(3*time.Second).CheckRedirect(refuseRedirect).
		QueryParam("ApiKey", settings.APIKey).QueryParam("ClientId", settings.ClientID)
	if settings.AccessKey != "" {
		client = client.Header("AccessKey", settings.AccessKey)
	}
	response, err := client.Get(ctx, base+"/Balance")
	if err != nil || !response.Successful() {
		return 0, errors.New("Onfon could not return the SMS balance")
	}
	result, err := response.JSON[struct {
		ErrorCode json.RawMessage `json:"ErrorCode"`
		Data      []struct {
			Plugin  string          `json:"PluginType"`
			Credits json.RawMessage `json:"Credits"`
		} `json:"Data"`
	}]()
	code := strings.Trim(string(result.ErrorCode), `"`)
	if err != nil || (code != "0" && code != "000") || len(result.Data) == 0 {
		return 0, errors.New("Onfon returned an invalid SMS balance")
	}
	credits := result.Data[0].Credits
	for _, row := range result.Data {
		if strings.EqualFold(row.Plugin, "SMS") {
			credits = row.Credits
			break
		}
	}
	balance, err := strconv.ParseFloat(creditLabel.ReplaceAllString(string(credits), ""), 64)
	if err != nil || balance >= math.MaxInt64 {
		return 0, errors.New("Onfon returned an invalid SMS balance")
	}
	return int64(math.Round(balance)), nil
}
