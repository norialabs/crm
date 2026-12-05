package prospecting

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/jobs"
	"app/mailboxes"
	"app/models"
	"app/services"
	"app/tenancy"
)

type SiteCheck struct {
	URL       string    `json:"url"`
	FinalURL  string    `json:"final_url"`
	Status    string    `json:"status"`
	HTTP      int       `json:"http"`
	CheckedAt time.Time `json:"checked_at"`
}

func Website(address string) (*url.URL, error) {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	target, err := url.Parse(address)
	if err != nil || target.Hostname() == "" || target.User != nil || len(address) > 2048 ||
		(target.Scheme != "https" && target.Scheme != "http") ||
		(target.Port() != "" && target.Port() != "443" && target.Port() != "80") {
		return nil, errors.New("Enter a public HTTP or HTTPS website.")
	}
	target.Fragment = ""
	return target, nil
}

func siteHost(target *url.URL) string {
	return strings.TrimPrefix(strings.ToLower(target.Hostname()), "www.")
}

func Check(ctx context.Context, address string) (SiteCheck, error) {
	target, err := Website(address)
	if err != nil {
		return SiteCheck{}, err
	}
	checked := SiteCheck{URL: target.String(), FinalURL: target.String(), CheckedAt: date.Now(ctx)}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	client := jobs.Outbound(ctx).UserAgent("Noria-CRM/1 (website status)").
		CheckRedirect(func(next *http.Request, via []*http.Request) error {
			if len(via) >= 5 || next.URL.User != nil || siteHost(next.URL) != siteHost(target) {
				return http.ErrUseLastResponse
			}
			return nil
		})
	response, err := client.Stream(ctx, http.MethodGet, target.String())
	if err != nil {
		var dns *net.DNSError
		var trust x509.UnknownAuthorityError
		var host x509.HostnameError
		var expired x509.CertificateInvalidError
		switch {
		case errors.Is(err, jobs.ErrPrivateAddress):
			return SiteCheck{}, errors.New("Choose a public website.")
		case errors.As(err, &dns) && dns.IsNotFound:
			checked.Status = "no_dns"
		case errors.As(err, &trust), errors.As(err, &host), errors.As(err, &expired):
			checked.Status = "certificate"
		default:
			checked.Status = "unreachable"
		}
		return checked, nil
	}
	defer response.Body.Close()
	checked.HTTP = response.StatusCode
	if response.Request != nil && response.Request.URL != nil {
		checked.FinalURL = response.Request.URL.String()
	}
	switch {
	case response.StatusCode >= 300 && response.StatusCode < 400:
		checked.Status = "redirect"
		if location, err := response.Location(); err == nil {
			checked.FinalURL = location.String()
		}
	case response.StatusCode < 200 || response.StatusCode >= 400:
		checked.Status = "http_error"
	default:
		data, err := io.ReadAll(io.LimitReader(response.Body, 128<<10))
		if err != nil {
			return SiteCheck{}, err
		}
		plain := strings.ToLower(mailboxes.StripHTML(string(data)))
		checked.Status = "working"
		if strings.Contains(response.Header.Get("Content-Type"), "html") &&
			slices.ContainsFunc([]string{"buy this domain", "this domain is for sale", "domain parking", "this domain has expired", "this site is parked"}, func(marker string) bool {
				return strings.Contains(plain, marker)
			}) {
			checked.Status = "parked"
		}
	}
	return checked, nil
}

func SaveCheck(ctx context.Context, tenant tenancy.Tenant, companyID uuid.UUID, result SiteCheck) error {
	return tenant.Scope(ctx, func(ctx context.Context) error {
		company, err := model.Query[models.Company]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", companyID).
			Scope(models.LiveCompanies).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}
		if company.Website == nil {
			return errors.New("This company no longer has a website.")
		}
		current, err := Website(*company.Website)
		if err != nil || current.String() != result.URL {
			return errors.New("The company's website changed. Check the new address.")
		}
		return model.Update(ctx, &company, db.Values{"website_status": result.Status, "website_checked_at": result.CheckedAt, "website_checked_url": result.URL})
	})
}

type Archive struct {
	URL       string   `json:"url"`
	Timestamp string   `json:"timestamp"`
	Emails    []string `json:"emails"`
	Phones    []string `json:"phones"`
}

var (
	mailAddress  = regexp.MustCompile(`(?i)[a-z0-9.!#$%&'*+/=?^_{|}~-]+@[a-z0-9.-]+\.[a-z]{2,24}`)
	number       = regexp.MustCompile(`(?:\+[0-9]|00[1-9])(?:[0-9 ()-]{6,21})[0-9]`)
	snapshotPath = regexp.MustCompile(`^/web/([0-9]{8,14})/((?:https?://).+)$`)
)

func Archived(ctx context.Context, address string) (Archive, error) {
	target, err := Website(address)
	if err != nil {
		return Archive{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	client := jobs.Outbound(ctx).UserAgent("Noria-CRM/1 (archived contacts)").
		CheckRedirect(func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse })
	query := url.Values{"url": {target.String()}}
	latest, err := client.Stream(ctx, http.MethodGet, "https://archive.org/wayback/available?"+query.Encode())
	if err != nil {
		return Archive{}, err
	}
	defer latest.Body.Close()
	if latest.StatusCode != 200 {
		return Archive{}, errors.New("The Internet Archive could not look up that website.")
	}
	var answer struct {
		Snapshots struct {
			Closest struct {
				Available bool   `json:"available"`
				URL       string `json:"url"`
				Timestamp string `json:"timestamp"`
			} `json:"closest"`
		} `json:"archived_snapshots"`
	}
	if err := readJSON(latest.Body, &answer); err != nil {
		return Archive{}, err
	}
	snapshot := answer.Snapshots.Closest
	if !snapshot.Available {
		return Archive{}, errors.New("No archived page was found.")
	}
	archived, err := url.Parse(snapshot.URL)
	if err != nil || archived.Hostname() != "web.archive.org" || archived.User != nil {
		return Archive{}, errors.New("The Internet Archive returned an invalid snapshot.")
	}
	parts := snapshotPath.FindStringSubmatch(archived.Path)
	if len(parts) == 0 {
		return Archive{}, errors.New("The Internet Archive returned an invalid snapshot.")
	}
	original, err := Website(parts[2])
	if err != nil || siteHost(original) != siteHost(target) {
		return Archive{}, errors.New("The snapshot belongs to another website.")
	}
	archived.Scheme, archived.Host = "https", "web.archive.org"
	archived.Path, archived.RawPath = "/web/"+parts[1]+"id_/"+parts[2], ""
	response, err := client.Stream(ctx, http.MethodGet, archived.String())
	if err != nil {
		return Archive{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return Archive{}, errors.New("The archived page could not be read.")
	}
	html, err := io.ReadAll(io.LimitReader(response.Body, 256<<10))
	if err != nil {
		return Archive{}, err
	}
	result := Archive{URL: archived.String(), Timestamp: snapshot.Timestamp, Emails: []string{}, Phones: []string{}}
	for _, email := range mailAddress.FindAllString(string(html), 30) {
		email = strings.ToLower(email)
		if !slices.Contains(result.Emails, email) {
			result.Emails = append(result.Emails, email)
		}
	}
	for _, raw := range number.FindAllString(mailboxes.StripHTML(string(html)), 24) {
		if phone, ok := models.NormalizePhone(raw); ok && !slices.Contains(result.Phones, phone) {
			result.Phones = append(result.Phones, phone)
		}
	}
	return result, nil
}

type PlaceResult struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Address     string  `json:"address"`
	Phone       string  `json:"phone"`
	Website     string  `json:"website"`
	Rating      float64 `json:"rating"`
	ReviewCount int     `json:"review_count"`
	MapURL      string  `json:"map_url"`
	Existing    bool    `json:"existing"`
}

type PlacePage struct {
	Results       []PlaceResult `json:"results"`
	NextPageToken string        `json:"next_page_token"`
}

func SearchPlaces(ctx context.Context, tenant tenancy.Tenant, query, page string) (PlacePage, error) {
	settings := services.From(ctx).Places
	if settings.Key == "" {
		return PlacePage{}, errors.New("Google Places is not configured.")
	}
	if err := reserveSearch(ctx, tenant.WorkspaceID); err != nil {
		return PlacePage{}, err
	}
	var answer placesResponse
	if err := fetchPlaces(ctx, settings.Key, query, page, &answer); err != nil {
		return PlacePage{}, err
	}

	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (PlacePage, error) {
		results := make([]PlaceResult, 0, len(answer.Places))
		for _, place := range answer.Places {
			domain := ""
			if site, err := Website(place.Website); err == nil {
				domain = siteHost(site)
			}
			phone, validPhone := models.NormalizePhone(place.Phone)
			if !validPhone {
				phone = ""
			}
			found, err := model.Query[models.Company]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveCompanies).
				WhereRaw(`(lower(name) = lower(?) OR (? <> '' AND regexp_replace(phone, '[^0-9]', '', 'g') = ?)
                    OR (? <> '' AND regexp_replace(split_part(lower(regexp_replace(website, '^https?://', '')), '/', 1), '^www\.', '') = ?))`,
					place.Name.Text, phone, strings.TrimPrefix(phone, "+"), domain, domain).Exists(ctx)
			if err != nil {
				return PlacePage{}, err
			}
			results = append(results, PlaceResult{ID: place.ID, Name: place.Name.Text, Address: place.Address,
				Phone: place.Phone, Website: place.Website, Rating: place.Rating, ReviewCount: place.ReviewCount, MapURL: place.MapURL, Existing: found})
		}
		return PlacePage{Results: results, NextPageToken: answer.NextPageToken}, nil
	})
}

func reserveSearch(ctx context.Context, workspaceID uuid.UUID) error {
	return tenancy.Run(ctx, workspaceID, func(ctx context.Context) error {
		workspace, err := model.Query[models.Workspace]().WhereEq("id", workspaceID).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}
		if !workspace.Available() {
			return errors.New("This workspace is unavailable.")
		}
		month := date.Now(ctx).UTC().Format("2006-01")
		used := workspace.PlacesUsed
		if workspace.PlacesMonth == nil || *workspace.PlacesMonth != month {
			used = 0
		}
		if limit := workspace.PlacesMonthlyLimit; limit != nil && used >= *limit {
			return fmt.Errorf("This workspace reached its limit of %d Google Places requests this month.", *limit)
		}
		return model.Update(ctx, &workspace, db.Values{"places_month": month, "places_used": used + 1})
	})
}

func SaveArchivedContact(ctx context.Context, tenant tenancy.Tenant, company models.Company, field, value string) error {
	if company.Website == nil {
		return errors.New("Add a website first.")
	}
	found, err := Archived(ctx, *company.Website)
	if err != nil {
		return err
	}
	now := date.Now(ctx)
	change := db.Values{}
	switch field {
	case "email":
		if !slices.Contains(found.Emails, value) {
			return errors.New("That email address is no longer present in the latest archived page.")
		}
		change["email"], change["email_source_url"], change["email_source_at"] = value, found.URL, now
	case "phone":
		if !slices.Contains(found.Phones, value) {
			return errors.New("That number is no longer present in the latest archived page.")
		}
		change["phone"], change["phone_source_url"], change["phone_source_at"] = value, found.URL, now
	default:
		return errors.New("Choose an email or phone number from the archived page.")
	}
	return tenant.Scope(ctx, func(ctx context.Context) error {
		current, err := companyLocked(ctx, tenant.WorkspaceID, company.ID, true)
		if err != nil {
			return err
		}
		if current.Website == nil || *current.Website != *company.Website {
			return errors.New("The company website changed. Look up its current archive.")
		}
		if (field == "email" && current.Email != nil && *current.Email != value) ||
			(field == "phone" && current.Phone != nil && *current.Phone != value) {
			return errors.New("Clear the existing value before replacing it with an archived value.")
		}
		return model.Update(ctx, &current, change)
	})
}
