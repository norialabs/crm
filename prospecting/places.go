package prospecting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"go.laravel.com/httpclient"
)

type placesResponse struct {
	Places []struct {
		ID   string `json:"id"`
		Name struct {
			Text string `json:"text"`
		} `json:"displayName"`
		Address     string  `json:"formattedAddress"`
		Phone       string  `json:"internationalPhoneNumber"`
		Website     string  `json:"websiteUri"`
		Rating      float64 `json:"rating"`
		ReviewCount int     `json:"userRatingCount"`
		MapURL      string  `json:"googleMapsUri"`
	} `json:"places"`
	NextPageToken string `json:"nextPageToken"`
}

func fetchPlaces(ctx context.Context, key, query, page string, found *placesResponse) error {
	body := map[string]any{"textQuery": query, "pageSize": 20}
	if page != "" {
		body["pageToken"] = page
	}
	response, err := httpclient.Timeout(12*time.Second).Header("X-Goog-Api-Key", key).
		Header("X-Goog-FieldMask", "places.id,places.displayName,places.formattedAddress,places.internationalPhoneNumber,places.websiteUri,places.rating,places.userRatingCount,places.googleMapsUri,nextPageToken").
		JSON(body).
		Post(ctx, "https://places.googleapis.com/v1/places:searchText")
	if err != nil {
		return err
	}
	if !response.Successful() {
		return fmt.Errorf("Google Places returned HTTP %d.", response.Status)
	}
	return json.Unmarshal(response.Body, found)
}

func readJSON(body io.Reader, into any) error {
	return readJSONWithin(body, into, 64<<10)
}

func readJSONWithin(body io.Reader, into any, limit int64) error {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > limit {
		return errors.New("The provider's response was too large.")
	}
	return json.Unmarshal(data, into)
}
