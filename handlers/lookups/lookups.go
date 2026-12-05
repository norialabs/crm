package lookups

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/models"
	"app/tenancy"
)

type Choice struct {
	ID       uuid.UUID  `json:"id"`
	Label    string     `json:"label"`
	Hint     *string    `json:"hint"`
	ParentID *uuid.UUID `json:"parent_id"`
}

type ProductChoice struct {
	ID         uuid.UUID `json:"id"`
	Label      string    `json:"label"`
	Code       string    `json:"code"`
	PriceMinor int64     `json:"price_minor"`
	Currency   string    `json:"currency"`
}

type PipelineChoice struct {
	ID     uuid.UUID              `json:"id"`
	Name   string                 `json:"name"`
	Stages []models.PipelineStage `json:"stages"`
}

type Lookups struct {
	Members       []Choice             `json:"members"`
	Organizations []Choice             `json:"organizations"`
	Contacts      []Choice             `json:"contacts"`
	Partners      []Choice             `json:"partners"`
	Products      []ProductChoice      `json:"products"`
	Pipelines     []PipelineChoice     `json:"pipelines"`
	CloseReasons  []models.CloseReason `json:"close_reasons"`
	Currencies    []string             `json:"currencies"`
}

func Invalid(field, message string) error {
	return &web.InputError{Fields: validation.Errors{{Field: field, Messages: []string{message}}}}
}

func RouteID(r *web.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		return id, &web.Error{Status: http.StatusNotFound}
	}

	return id, nil
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func Containing(text string) string {
	return "%" + likeEscaper.Replace(text) + "%"
}

func SearchWords(text string) []string {
	words := strings.Fields(text)
	if len(words) > 8 {
		words = words[:8]
	}
	patterns := make([]string, 0, len(words))
	for _, word := range words {
		patterns = append(patterns, Containing(word))
	}

	return patterns
}

func MatchingEveryWord[T any](text string, columns ...string) func(*model.Builder[T]) *model.Builder[T] {
	return func(q *model.Builder[T]) *model.Builder[T] {
		for _, pattern := range SearchWords(text) {
			q = q.WhereGroup(func(q *model.Builder[T]) *model.Builder[T] {
				for index, column := range columns {
					if index == 0 {
						q = q.WhereRaw(column+" ILIKE ?", pattern)
					} else {
						q = q.OrWhereRaw(column+" ILIKE ?", pattern)
					}
				}

				return q
			})
		}

		return q
	}
}

// rule.Regex reads the submitted text before a transform tag applies, so a transformed field matches with this instead...
func Matches(pattern string) rule.Func {
	compiled := regexp.MustCompile(pattern)

	return func(ctx context.Context, field validation.Field) error {
		if !compiled.MatchString(field.String()) {
			return field.Fail("The :attribute field format is invalid.")
		}

		return nil
	}
}

func Phone(ctx context.Context, field validation.Field) error {
	if field.String() == "" {
		return nil
	}
	if _, ok := models.NormalizePhone(field.String()); !ok {
		return field.Fail("Enter the :attribute in international format, such as +254 712 345 678.")
	}

	return nil
}

func Load(ctx context.Context, tenant tenancy.Tenant) (Lookups, error) {
	var lookups Lookups
	var err error

	if lookups.Members, err = Members(ctx, tenant); err != nil {
		return lookups, err
	}

	organizations, err := model.Query[models.Organization]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.LiveOrganizations).
		OrderBy("name").
		Get(ctx)
	if err != nil {
		return lookups, err
	}
	lookups.Organizations = make([]Choice, 0, len(organizations))
	for _, organization := range organizations {
		lookups.Organizations = append(lookups.Organizations, Choice{ID: organization.ID, Label: organization.Name, Hint: organization.City})
	}

	contacts, err := model.Query[models.Contact]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.LiveContacts).
		OrderBy("first_name").
		Get(ctx)
	if err != nil {
		return lookups, err
	}
	lookups.Contacts = make([]Choice, 0, len(contacts))
	for _, contact := range contacts {
		lookups.Contacts = append(lookups.Contacts, Choice{
			ID:       contact.ID,
			Label:    contact.FullName(),
			Hint:     contact.JobTitle,
			ParentID: contact.OrganizationID,
		})
	}

	lookups.Partners = []Choice{}
	if tenant.Partners {
		partners, err := model.Query[models.Partner]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LivePartners).
			OrderBy("name").
			Get(ctx)
		if err != nil {
			return lookups, err
		}
		for _, partner := range partners {
			lookups.Partners = append(lookups.Partners, Choice{ID: partner.ID, Label: partner.Name})
		}
	}

	products, err := model.Query[models.Product]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.ActiveProducts).
		OrderBy("name").
		Get(ctx)
	if err != nil {
		return lookups, err
	}
	lookups.Products = make([]ProductChoice, 0, len(products))
	for _, product := range products {
		lookups.Products = append(lookups.Products, ProductChoice{
			ID:         product.ID,
			Label:      product.Name,
			Code:       product.Code,
			PriceMinor: product.PriceMinor,
			Currency:   product.Currency,
		})
	}

	if lookups.Pipelines, err = Pipelines(ctx, tenant); err != nil {
		return lookups, err
	}
	if lookups.CloseReasons, err = CloseReasons(ctx, tenant); err != nil {
		return lookups, err
	}
	rated, err := db.Select[string](ctx, "SELECT currency FROM exchange_rates WHERE workspace_id = ? ORDER BY currency", tenant.WorkspaceID)
	lookups.Currencies = append([]string{tenant.Currency}, rated...)

	return lookups, err
}

func CloseReasons(ctx context.Context, tenant tenancy.Tenant) ([]models.CloseReason, error) {
	return model.Query[models.CloseReason]().WhereEq("workspace_id", tenant.WorkspaceID).
		OrderBy("outcome").OrderBy("position").OrderBy("label").Get(ctx)
}

func Members(ctx context.Context, tenant tenancy.Tenant) ([]Choice, error) {
	memberships, err := model.Query[models.Membership]().
		With("user").
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.LiveMemberships).
		Get(ctx)
	if err != nil {
		return nil, err
	}

	members := make([]Choice, 0, len(memberships))
	for _, membership := range memberships {
		members = append(members, Choice{
			ID:    membership.UserID,
			Label: membership.User.Name,
			Hint:  &membership.User.Email,
		})
	}

	slices.SortStableFunc(members, func(a, b Choice) int {
		return cmp.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
	})

	return members, nil
}

func Pipelines(ctx context.Context, tenant tenancy.Tenant) ([]PipelineChoice, error) {
	pipelines, err := model.Query[models.Pipeline]().
		WithQuery("stages", func(q *model.Builder[models.PipelineStage]) *model.Builder[models.PipelineStage] {
			return q.Scope(models.ActiveStages).OrderBy("position").OrderBy("id")
		}).
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.ActivePipelines).
		OrderBy("position").
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil, err
	}

	choices := make([]PipelineChoice, 0, len(pipelines))
	for _, pipeline := range pipelines {
		stages := pipeline.Stages
		if stages == nil {
			stages = []models.PipelineStage{}
		}
		choices = append(choices, PipelineChoice{ID: pipeline.ID, Name: pipeline.Name, Stages: stages})
	}

	return choices, nil
}

func EnsureMember(ctx context.Context, tenant tenancy.Tenant, userID *uuid.UUID, field string) error {
	if userID == nil {
		return nil
	}

	seated, err := model.Query[models.Membership]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("user_id", *userID).
		Scope(models.LiveMemberships).
		Exists(ctx)
	if err != nil {
		return err
	}
	if !seated {
		return Invalid(field, "Pick someone in this workspace.")
	}

	return nil
}

func EnsureOwner(ctx context.Context, tenant tenancy.Tenant, userID *uuid.UUID, field string) error {
	if err := EnsureMember(ctx, tenant, userID, field); err != nil || userID == nil || *userID == tenant.UserID {
		return err
	}

	switch tenant.ViewScope() {
	case models.VisibleToOwner:
		return Invalid(field, "In this workspace you can only own records yourself.")
	case models.VisibleToTeam:
		shared, err := db.SelectOne[bool](ctx, `SELECT EXISTS (SELECT 1 FROM team_members mine JOIN team_members theirs
            ON theirs.workspace_id = mine.workspace_id AND theirs.team_id = mine.team_id
            JOIN teams t ON t.workspace_id = mine.workspace_id AND t.id = mine.team_id AND t.deleted_at IS NULL
            WHERE mine.workspace_id = ? AND mine.user_id = ? AND theirs.user_id = ?)`, tenant.WorkspaceID, tenant.UserID, *userID)
		if err != nil {
			return err
		}
		if !shared {
			return Invalid(field, "Pick yourself or someone on your team.")
		}
	}

	return nil
}

func EnsureOrganization(ctx context.Context, tenant tenancy.Tenant, id *uuid.UUID) error {
	if id == nil {
		return nil
	}

	found, err := model.Query[models.Organization]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", *id).
		Scope(models.LiveOrganizations).
		Exists(ctx)
	if err != nil {
		return err
	}
	if !found {
		return Invalid("organization_id", "Pick an organization in this workspace.")
	}

	return nil
}

func EnsurePartner(ctx context.Context, tenant tenancy.Tenant, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	if !tenant.Partners {
		return Invalid("partner_id", "Partners are turned off in this workspace.")
	}

	found, err := model.Query[models.Partner]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", *id).
		Scope(models.LivePartners).
		Exists(ctx)
	if err != nil {
		return err
	}
	if !found {
		return Invalid("partner_id", "Pick a partner in this workspace.")
	}

	return nil
}

func Deleted(r *web.Request, entity models.Entity, id uuid.UUID, toast string) {
	inertia.Flash(r, "toast", toast)
	inertia.Flash(r, "undo", "/records/"+string(entity)+"/"+id.String()+"/restoration")
}

var PageSizes = []int{10, 25, 50, 100}

const DefaultPageSize = 25

type Table struct {
	Sort    *string `json:"sort"`
	Dir     *string `json:"dir"`
	PerPage *int    `json:"per_page"`
}

func (t Table) Size() int {
	if t.PerPage != nil && slices.Contains(PageSizes, *t.PerPage) {
		return *t.PerPage
	}

	return DefaultPageSize
}

func (t Table) Append(values url.Values) url.Values {
	if t.Sort != nil {
		values.Set("sort", *t.Sort)
	}
	if t.Dir != nil {
		values.Set("dir", *t.Dir)
	}
	if t.PerPage != nil {
		values.Set("per_page", strconv.Itoa(t.Size()))
	}

	return values
}

type Sorting struct {
	Table    string
	Columns  map[string]string
	Fallback string
	Desc     bool
}

func Sorted[T any](q *model.Builder[T], table Table, sorting Sorting) *model.Builder[T] {
	key, desc := sorting.Fallback, sorting.Desc
	if table.Sort != nil {
		if _, ok := sorting.Columns[*table.Sort]; ok {
			key, desc = *table.Sort, table.Dir != nil && *table.Dir == "desc"
		}
	}
	direction := "ASC"
	if desc {
		direction = "DESC"
	}

	return q.Reorder().
		OrderByRaw(sorting.Columns[key] + " " + direction + " NULLS LAST").
		OrderByRaw(sorting.Table + ".id " + direction)
}
