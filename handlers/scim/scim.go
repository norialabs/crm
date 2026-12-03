package scim

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/tenancy"
)

const (
	userSchema  = "urn:ietf:params:scim:schemas:core:2.0:User"
	groupSchema = "urn:ietf:params:scim:schemas:core:2.0:Group"
	listSchema  = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	errorSchema = "urn:ietf:params:scim:api:messages:2.0:Error"
)

type name struct {
	GivenName  string `json:"givenName,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
	Formatted  string `json:"formatted,omitempty"`
}

type email struct {
	Value   string `json:"value"`
	Primary bool   `json:"primary,omitempty"`
}

type meta struct {
	ResourceType string    `json:"resourceType"`
	Created      time.Time `json:"created"`
	LastModified time.Time `json:"lastModified"`
}

type User struct {
	Schemas    []string `json:"schemas"`
	ID         string   `json:"id,omitempty"`
	ExternalID string   `json:"externalId,omitempty"`
	UserName   string   `json:"userName"`
	Name       name     `json:"name"`
	Emails     []email  `json:"emails"`
	Active     *bool    `json:"active"`
	Meta       *meta    `json:"meta,omitempty"`
}

type member struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
}

type Group struct {
	Schemas     []string `json:"schemas"`
	ID          string   `json:"id,omitempty"`
	DisplayName string   `json:"displayName"`
	Members     []member `json:"members"`
	Meta        *meta    `json:"meta,omitempty"`
}

type patch struct {
	Operations []struct {
		Op    string          `json:"op"`
		Path  string          `json:"path"`
		Value json.RawMessage `json:"value"`
	} `json:"Operations"`
}

func ServiceProviderConfig(r *web.Request) *web.Response {
	return scimJSON(http.StatusOK, map[string]any{
		"schemas":        []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
		"patch":          map[string]bool{"supported": true},
		"bulk":           map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":         map[string]any{"supported": true, "maxResults": 200},
		"changePassword": map[string]bool{"supported": false},
		"sort":           map[string]bool{"supported": false},
		"etag":           map[string]bool{"supported": false},
		"authenticationSchemes": []map[string]any{{
			"type": "oauthbearertoken", "name": "Bearer token", "description": "A SCIM token from Settings, Access", "primary": true,
		}},
	})
}

func ResourceTypes(r *web.Request) *web.Response {
	return scimJSON(http.StatusOK, map[string]any{
		"schemas":      []string{listSchema},
		"totalResults": 2,
		"Resources": []map[string]any{
			{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"}, "id": "User", "name": "User", "endpoint": "/Users", "schema": userSchema},
			{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"}, "id": "Group", "name": "Group", "endpoint": "/Groups", "schema": groupSchema},
		},
	})
}

var userNameFilter = regexp.MustCompile(`(?i)^\s*(userName|emails(\.value)?)\s+eq\s+"([^"]+)"\s*$`)
var displayNameFilter = regexp.MustCompile(`(?i)^\s*displayName\s+eq\s+"([^"]+)"\s*$`)

func ListUsers(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return fail(err)
	}

	start, count := window(r)
	filter := r.URL.Query().Get("filter")
	var wanted string
	if filter != "" {
		match := userNameFilter.FindStringSubmatch(filter)
		if match == nil {
			return scimError(http.StatusBadRequest, "invalidFilter", "Only userName eq and emails eq filters are supported.")
		}
		wanted = strings.ToLower(match[3])
	}

	seats, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().
			With("user").
			WhereEq("workspace_id", tenant.WorkspaceID).
			OrderBy("created_at").
			OrderBy("id").
			Get(ctx)
	})
	if err != nil {
		return fail(err)
	}

	users := []User{}
	for _, seat := range seats {
		if wanted != "" && strings.ToLower(seat.User.Email) != wanted {
			continue
		}
		users = append(users, view(seat))
	}

	return scimJSON(http.StatusOK, page(users, start, count))
}

func ShowUser(r *web.Request) *web.Response {
	tenant, seat, err := findSeat(r)
	if err != nil {
		return fail(err)
	}
	_ = tenant

	return scimJSON(http.StatusOK, view(seat))
}

func CreateUser(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return fail(err)
	}

	var input User
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		return scimError(http.StatusBadRequest, "invalidSyntax", "The body is not a SCIM user.")
	}
	address := primaryEmail(input)
	if address == "" {
		return scimError(http.StatusBadRequest, "invalidValue", "A user needs an email address as userName or in emails.")
	}

	user, err := model.Query[models.User]().WhereEq("email", address).First(r)
	if db.IsNotFound(err) {
		now := date.Now(r)
		user = models.User{Name: displayName(input, address), Email: address, EmailVerifiedAt: &now}
		err = model.Create(r, &user)
	}
	if err != nil {
		return fail(err)
	}

	existing, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (bool, error) {
		return model.Query[models.Membership]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("user_id", user.ID).
			Scope(models.LiveMemberships).
			Exists(ctx)
	})
	if err != nil {
		return fail(err)
	}
	if existing {
		return scimError(http.StatusConflict, "uniqueness", "This person is already a member.")
	}

	seat, err := actions.JoinWorkspace(r, tenant.WorkspaceID, user, defaultRole(r, tenant))
	if err != nil {
		return fail(err)
	}
	seat.User = &user

	if input.Active != nil && !*input.Active {
		if err := deactivate(r, tenant, seat); err != nil {
			return fail(err)
		}
		seat.DeletedAt = new(date.Now(r))
	}

	return scimJSON(http.StatusCreated, view(seat))
}

func ReplaceUser(r *web.Request) *web.Response {
	tenant, seat, err := findSeat(r)
	if err != nil {
		return fail(err)
	}

	var input User
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		return scimError(http.StatusBadRequest, "invalidSyntax", "The body is not a SCIM user.")
	}

	if full := strings.TrimSpace(displayName(input, "")); full != "" && full != seat.User.Name {
		if err := model.Update(r, seat.User, db.Values{"name": full}); err != nil {
			return fail(err)
		}
	}

	if input.Active != nil {
		if seat, err = setActive(r, tenant, seat, *input.Active); err != nil {
			return fail(err)
		}
	}

	return scimJSON(http.StatusOK, view(seat))
}

func PatchUser(r *web.Request) *web.Response {
	tenant, seat, err := findSeat(r)
	if err != nil {
		return fail(err)
	}

	var input patch
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		return scimError(http.StatusBadRequest, "invalidSyntax", "The body is not a SCIM patch.")
	}

	for _, operation := range input.Operations {
		if !strings.EqualFold(operation.Op, "replace") && !strings.EqualFold(operation.Op, "add") {
			continue
		}

		active, hasActive := activeFrom(operation.Path, operation.Value)
		if hasActive {
			if seat, err = setActive(r, tenant, seat, active); err != nil {
				return fail(err)
			}
		}

		if strings.EqualFold(operation.Path, "name.formatted") || strings.EqualFold(operation.Path, "displayName") {
			var full string
			if json.Unmarshal(operation.Value, &full) == nil && strings.TrimSpace(full) != "" {
				if err := model.Update(r, seat.User, db.Values{"name": strings.TrimSpace(full)}); err != nil {
					return fail(err)
				}
			}
		}
	}

	return scimJSON(http.StatusOK, view(seat))
}

func DeleteUser(r *web.Request) *web.Response {
	tenant, seat, err := findSeat(r)
	if err != nil {
		return fail(err)
	}

	if seat.DeletedAt == nil {
		if err := deactivate(r, tenant, seat); err != nil {
			return fail(err)
		}
	}

	return web.NoContent()
}

func ListGroups(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return fail(err)
	}

	start, count := window(r)
	var wanted string
	if filter := r.URL.Query().Get("filter"); filter != "" {
		match := displayNameFilter.FindStringSubmatch(filter)
		if match == nil {
			return scimError(http.StatusBadRequest, "invalidFilter", "Only displayName eq filters are supported.")
		}
		wanted = strings.ToLower(match[1])
	}

	teams, err := loadTeams(r, tenant, nil)
	if err != nil {
		return fail(err)
	}

	groups := []Group{}
	for _, team := range teams {
		if wanted == "" || strings.ToLower(team.Name) == wanted {
			groups = append(groups, groupView(team))
		}
	}

	return scimJSON(http.StatusOK, page(groups, start, count))
}

func ShowGroup(r *web.Request) *web.Response {
	tenant, team, err := findTeam(r)
	if err != nil {
		return fail(err)
	}
	_ = tenant

	return scimJSON(http.StatusOK, groupView(team))
}

func CreateGroup(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return fail(err)
	}

	var input Group
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || strings.TrimSpace(input.DisplayName) == "" {
		return scimError(http.StatusBadRequest, "invalidValue", "A group needs a displayName.")
	}

	team, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Team, error) {
		team := models.Team{WorkspaceID: tenant.WorkspaceID, Name: clip(input.DisplayName, 64)}
		if err := model.Create(ctx, &team); err != nil {
			return team, err
		}

		return team, setMembers(ctx, tenant, team, memberIDs(input.Members), true)
	})
	if db.IsUniqueViolation(err) {
		return scimError(http.StatusConflict, "uniqueness", "A team already has this name.")
	}
	if err != nil {
		return fail(err)
	}

	teams, err := loadTeams(r, tenant, &team.ID)
	if err != nil || len(teams) == 0 {
		return fail(err)
	}

	return scimJSON(http.StatusCreated, groupView(teams[0]))
}

func PatchGroup(r *web.Request) *web.Response {
	tenant, team, err := findTeam(r)
	if err != nil {
		return fail(err)
	}

	var input patch
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		return scimError(http.StatusBadRequest, "invalidSyntax", "The body is not a SCIM patch.")
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		for _, operation := range input.Operations {
			op, path := strings.ToLower(operation.Op), strings.ToLower(operation.Path)
			switch {
			case path == "displayname":
				var renamed string
				if json.Unmarshal(operation.Value, &renamed) == nil && strings.TrimSpace(renamed) != "" {
					if err := model.Update(ctx, &team, db.Values{"name": clip(renamed, 64)}); err != nil {
						return err
					}
				}
			case path == "members" || strings.HasPrefix(path, "members["):
				var members []member
				_ = json.Unmarshal(operation.Value, &members)
				if match := regexp.MustCompile(`value eq "([^"]+)"`).FindStringSubmatch(operation.Path); match != nil {
					members = append(members, member{Value: match[1]})
				}
				ids := memberIDs(members)
				switch op {
				case "add":
					if err := setMembers(ctx, tenant, team, ids, false); err != nil {
						return err
					}
				case "remove":
					for _, id := range ids {
						if _, err := db.Exec(ctx, "DELETE FROM team_members WHERE workspace_id = ? AND team_id = ? AND user_id = ?", tenant.WorkspaceID, team.ID, id); err != nil {
							return err
						}
					}
				case "replace":
					if err := setMembers(ctx, tenant, team, ids, true); err != nil {
						return err
					}
				}
			}
		}

		return nil
	})
	if err != nil {
		return fail(err)
	}

	teams, err := loadTeams(r, tenant, &team.ID)
	if err != nil || len(teams) == 0 {
		return fail(err)
	}

	return scimJSON(http.StatusOK, groupView(teams[0]))
}

func DeleteGroup(r *web.Request) *web.Response {
	tenant, team, err := findTeam(r)
	if err != nil {
		return fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		if _, err := db.Exec(ctx, "DELETE FROM team_members WHERE workspace_id = ? AND team_id = ?", tenant.WorkspaceID, team.ID); err != nil {
			return err
		}

		return model.Update(ctx, &team, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return fail(err)
	}

	return web.NoContent()
}

func findSeat(r *web.Request) (tenancy.Tenant, models.Membership, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, models.Membership{}, err
	}

	id, err := uuid.Parse(r.PathValue("user"))
	if err != nil {
		return tenant, models.Membership{}, &web.Error{Status: http.StatusNotFound}
	}

	seat, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().
			With("user").
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("user_id", id).
			First(ctx)
	})

	return tenant, seat, err
}

func setActive(ctx context.Context, tenant tenancy.Tenant, seat models.Membership, active bool) (models.Membership, error) {
	switch {
	case active && seat.DeletedAt != nil:
		restored, err := actions.JoinWorkspace(ctx, tenant.WorkspaceID, *seat.User, seat.Role)
		restored.User = seat.User

		return restored, err
	case !active && seat.DeletedAt == nil:
		if err := deactivate(ctx, tenant, seat); err != nil {
			return seat, err
		}
		seat.DeletedAt = new(date.Now(ctx))
	}

	return seat, nil
}

func deactivate(ctx context.Context, tenant tenancy.Tenant, seat models.Membership) error {
	if seat.UserID == tenant.UserID {
		return &web.Error{Status: http.StatusConflict, Message: "The SCIM token's own owner can't be deprovisioned with it."}
	}
	if seat.Role == models.RoleOwner {
		return &web.Error{Status: http.StatusConflict, Message: "Workspace owners are removed in the app, not by SCIM."}
	}

	return actions.RemoveMember(ctx, tenant.WorkspaceID, seat, tenant.UserID)
}

func defaultRole(ctx context.Context, tenant tenancy.Tenant) models.Role {
	connection, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.SSOConnection, error) {
		return model.Query[models.SSOConnection]().WhereEq("workspace_id", tenant.WorkspaceID).First(ctx)
	})
	if err != nil {
		return models.RoleMember
	}

	return connection.DefaultRole
}

func activeFrom(path string, raw json.RawMessage) (bool, bool) {
	if strings.EqualFold(path, "active") {
		var active bool
		if json.Unmarshal(raw, &active) == nil {
			return active, true
		}
		var text string
		if json.Unmarshal(raw, &text) == nil {
			return strings.EqualFold(text, "true"), true
		}
	}
	if path == "" {
		var values map[string]any
		if json.Unmarshal(raw, &values) == nil {
			switch active := values["active"].(type) {
			case bool:
				return active, true
			case string:
				return strings.EqualFold(active, "true"), true
			}
		}
	}

	return false, false
}

func view(seat models.Membership) User {
	active := seat.DeletedAt == nil
	given, family, _ := strings.Cut(seat.User.Name, " ")

	return User{
		Schemas:  []string{userSchema},
		ID:       seat.UserID.String(),
		UserName: seat.User.Email,
		Name:     name{GivenName: given, FamilyName: family, Formatted: seat.User.Name},
		Emails:   []email{{Value: seat.User.Email, Primary: true}},
		Active:   &active,
		Meta:     &meta{ResourceType: "User", Created: seat.CreatedAt, LastModified: seat.UpdatedAt},
	}
}

func primaryEmail(input User) string {
	for _, address := range input.Emails {
		if address.Primary && strings.Contains(address.Value, "@") {
			return strings.ToLower(strings.TrimSpace(address.Value))
		}
	}
	if strings.Contains(input.UserName, "@") {
		return strings.ToLower(strings.TrimSpace(input.UserName))
	}
	for _, address := range input.Emails {
		if strings.Contains(address.Value, "@") {
			return strings.ToLower(strings.TrimSpace(address.Value))
		}
	}

	return ""
}

func displayName(input User, fallback string) string {
	if input.Name.Formatted != "" {
		return clip(input.Name.Formatted, 128)
	}
	if full := strings.TrimSpace(input.Name.GivenName + " " + input.Name.FamilyName); full != "" {
		return clip(full, 128)
	}
	if fallback != "" {
		return strings.Split(fallback, "@")[0]
	}

	return ""
}

func loadTeams(ctx context.Context, tenant tenancy.Tenant, only *uuid.UUID) ([]models.Team, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]models.Team, error) {
		return model.Query[models.Team]().
			WithQuery("members", func(q *model.Builder[models.TeamMember]) *model.Builder[models.TeamMember] { return q.With("user") }).
			WhereEq("workspace_id", tenant.WorkspaceID).
			When(only != nil, func(q *model.Builder[models.Team]) *model.Builder[models.Team] { return q.WhereEq("id", *only) }).
			Scope(models.LiveTeams).
			OrderBy("name").
			Get(ctx)
	})
}

func findTeam(r *web.Request) (tenancy.Tenant, models.Team, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, models.Team{}, err
	}

	id, err := uuid.Parse(r.PathValue("group"))
	if err != nil {
		return tenant, models.Team{}, &web.Error{Status: http.StatusNotFound}
	}

	teams, err := loadTeams(r, tenant, &id)
	if err != nil {
		return tenant, models.Team{}, err
	}
	if len(teams) == 0 {
		return tenant, models.Team{}, &web.Error{Status: http.StatusNotFound}
	}

	return tenant, teams[0], nil
}

func setMembers(ctx context.Context, tenant tenancy.Tenant, team models.Team, ids []uuid.UUID, replace bool) error {
	if replace {
		if _, err := db.Exec(ctx, "DELETE FROM team_members WHERE workspace_id = ? AND team_id = ?", tenant.WorkspaceID, team.ID); err != nil {
			return err
		}
	}

	for _, id := range ids {
		seated, err := model.Query[models.Membership]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("user_id", id).
			Scope(models.LiveMemberships).
			Exists(ctx)
		if err != nil {
			return err
		}
		if !seated {
			continue
		}
		if _, err := db.Exec(ctx, `INSERT INTO team_members (id, workspace_id, team_id, user_id, created_at, updated_at)
            VALUES (uuidv7(), ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, tenant.WorkspaceID, team.ID, id, date.Now(ctx), date.Now(ctx)); err != nil {
			return err
		}
	}

	return nil
}

func memberIDs(members []member) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(members))
	for _, entry := range members {
		if id, err := uuid.Parse(entry.Value); err == nil {
			ids = append(ids, id)
		}
	}

	return ids
}

func groupView(team models.Team) Group {
	members := []member{}
	for _, entry := range team.Members {
		display := ""
		if entry.User != nil {
			display = entry.User.Email
		}
		members = append(members, member{Value: entry.UserID.String(), Display: display})
	}

	return Group{
		Schemas:     []string{groupSchema},
		ID:          team.ID.String(),
		DisplayName: team.Name,
		Members:     members,
		Meta:        &meta{ResourceType: "Group", Created: team.CreatedAt, LastModified: team.UpdatedAt},
	}
}

func window(r *web.Request) (int, int) {
	start, err := strconv.Atoi(r.URL.Query().Get("startIndex"))
	if err != nil || start < 1 {
		start = 1
	}
	count, err := strconv.Atoi(r.URL.Query().Get("count"))
	if err != nil || count < 0 || count > 200 {
		count = 100
	}

	return start, count
}

func page[T any](items []T, start, count int) map[string]any {
	from := min(start-1, len(items))
	to := min(from+count, len(items))

	return map[string]any{
		"schemas":      []string{listSchema},
		"totalResults": len(items),
		"startIndex":   start,
		"itemsPerPage": to - from,
		"Resources":    items[from:to],
	}
}

func clip(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) > limit {
		return string(runes[:limit])
	}

	return string(runes)
}

func scimJSON(status int, body any) *web.Response {
	return web.JSON(body).WithStatus(status).WithHeader("Content-Type", "application/scim+json")
}

func scimError(status int, kind, detail string) *web.Response {
	return scimJSON(status, map[string]any{"schemas": []string{errorSchema}, "status": strconv.Itoa(status), "scimType": kind, "detail": detail})
}

func fail(err error) *web.Response {
	if err == nil {
		return scimError(http.StatusNotFound, "", "Not found.")
	}
	if db.IsNotFound(err) {
		return scimError(http.StatusNotFound, "", "Not found.")
	}
	if webErr, ok := err.(*web.Error); ok {
		detail := webErr.Message
		if detail == "" {
			detail = http.StatusText(webErr.Status)
		}

		return scimError(webErr.Status, "", detail)
	}

	return web.Fail(err)
}
