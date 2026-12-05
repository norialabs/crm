package imports

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"time"
	"uuid"

	"go.laravel.com/cache"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/ai"
	"app/models"
	"app/tenancy"
	"app/transfer"
)

const draftLifetime = 2 * time.Hour

type FileUpload struct {
	File *web.Upload `json:"file"`
}

func (f *FileUpload) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.File, rule.Required, rule.Extensions("csv", "txt", "tsv", "xlsx", "xlsm", "xls", "ods", "json"), rule.Max(10240)),
	)
}

type Submission struct {
	Rows []transfer.Row     `json:"rows"`
	Mode transfer.MatchMode `json:"mode"`
}

func (f *Submission) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Rows, rule.Present.Message("The :attribute field is required.")),
		rule.Field(&f.Mode, rule.In(transfer.MatchUpdate, transfer.MatchSkip)),
	)
}

type draft struct {
	WorkspaceID uuid.UUID           `json:"workspace_id"`
	Kind        models.TransferKind `json:"kind"`
	FileName    string              `json:"file_name"`
	Sheet       transfer.Sheet      `json:"sheet"`
}

type entry struct {
	models.Import
	CanUndo bool `json:"can_undo"`
}

func History(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	imports, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Import, error) {
		return model.Query[models.Import]().With("importer").
			WhereEq("workspace_id", tenant.WorkspaceID).
			OrderByDesc("created_at").OrderByDesc("id").
			Limit(200).
			Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	entries := make([]entry, len(imports))
	for index, imported := range imports {
		entries[index] = entry{
			Import:  imported,
			CanUndo: imported.UndoneAt == nil && (imported.ImporterID == tenant.UserID || tenant.Role.CanManageWorkspace()),
		}
	}

	return inertia.Render("settings/Imports", inertia.Props{"imports": entries})
}

func Undo(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := uuid.Parse(r.PathValue("import"))
	if err != nil {
		return web.Abort(http.StatusNotFound)
	}

	undone, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (*transfer.Undone, error) {
		imported, err := model.Query[models.Import]().
			WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).First(ctx)
		if err != nil {
			return nil, err
		}
		if imported.ImporterID != tenant.UserID && !tenant.Role.CanManageWorkspace() {
			return nil, &web.Error{Status: http.StatusForbidden}
		}
		if imported.UndoneAt != nil {
			return nil, nil
		}

		undone, err := transfer.Undo(ctx, imported, tenant)
		return &undone, err
	})
	if err != nil {
		return web.Fail(err)
	}

	if undone != nil {
		message := fmt.Sprintf("Import undone. %d records removed.", undone.Removed)
		if undone.Kept > 0 {
			message = fmt.Sprintf("Import undone. %d records removed, %d kept because other records use them.", undone.Removed, undone.Kept)
		}
		inertia.Flash(r, "toast", message)
	}

	return web.Back()
}

func New(r *web.Request) *web.Response {
	tenant, kind, failed := importable(r)
	if failed != nil {
		return failed
	}

	return inertia.Render("imports/New", inertia.Props{
		"kind":       kind,
		"fields":     transfer.Fields(kind),
		"matches_on": matchesOn(kind),
		"max_rows":   transfer.MaxRows,
		"back":       listPath(tenant, kind),
	})
}

func Template(r *web.Request) *web.Response {
	kind, failed := routeKind(r)
	if failed != nil {
		return failed
	}
	query, err := r.Query[transfer.ExportQuery]()
	if err != nil {
		return web.Fail(err)
	}
	tenant, failed := allowed(r, kind)
	if failed != nil {
		return failed
	}

	contents, err := transfer.Write(query.Format, transfer.Template(kind))
	if err != nil {
		return web.Fail(err)
	}

	name := fmt.Sprintf("%s-%s-template.%s", tenant.Slug, kind.Label(), query.Format.Extension())

	return web.Attachment(name, bytes.NewReader(contents))
}

func Upload(r *web.Request) *web.Response {
	kind, failed := routeKind(r)
	if failed != nil {
		return failed
	}
	form, err := r.Validate[FileUpload]()
	if err != nil {
		return web.Fail(err)
	}
	tenant, failed := allowed(r, kind)
	if failed != nil {
		return failed
	}

	fileName := form.File.Name
	format, ok := transfer.FormatFromFileName(fileName)
	if !ok {
		return web.Invalid("file", "Upload a CSV, Excel or JSON file.")
	}

	contents, err := os.ReadFile(form.File.Path())
	if err != nil {
		return web.Fail(err)
	}
	sheet, err := transfer.Read(contents, format)
	if err != nil {
		return web.Invalid("file", err.Error())
	}

	id := uuid.NewV7()
	stored := draft{WorkspaceID: tenant.WorkspaceID, Kind: kind, FileName: fileName, Sheet: sheet}
	if err := cache.Put(r, draftKey(id), stored, draftLifetime); err != nil {
		return web.Fail(err)
	}

	return web.Redirect(tenant.Path(fmt.Sprintf("/import/%s/%s", kind.Label(), id)))
}

func Review(r *web.Request) *web.Response {
	tenant, kind, failed := importable(r)
	if failed != nil {
		return failed
	}
	id, stored, failed := loadDraft(r, tenant, kind)
	if failed != nil {
		return failed
	}

	mapping := transfer.SuggestMapping(kind, stored.Sheet.Headers)
	guessed := guessColumns(r, tenant, kind, id.String(), stored.Sheet, mapping)

	return inertia.Render("imports/Review", inertia.Props{
		"kind":       kind,
		"fields":     transfer.Fields(kind),
		"matches_on": matchesOn(kind),
		"file_name":  stored.FileName,
		"headers":    stored.Sheet.Headers,
		"rows":       stored.Sheet.Rows,
		"mapping":    mapping,
		"guessed":    guessed,
		"path":       tenant.Path(fmt.Sprintf("/import/%s/%s", kind.Label(), id)),
		"back":       listPath(tenant, kind),
		"currency":   tenant.Currency,
	})
}

func guessColumns(ctx context.Context, tenant tenancy.Tenant, kind models.TransferKind, draftID string, sheet transfer.Sheet, mapping map[string]*int) []string {
	guessed := []string{}
	if ai.Ready(ctx, tenant.WorkspaceID) != nil {
		return guessed
	}

	used := map[int]bool{}
	missing := map[string]string{}
	for _, f := range transfer.Fields(kind) {
		if column := mapping[f.Key]; column != nil {
			used[*column] = true
		} else {
			missing[f.Key] = f.Label
		}
	}
	if len(missing) == 0 || len(used) == len(sheet.Headers) {
		return guessed
	}

	key := "imports:columns:" + tenant.WorkspaceID.String() + ":" + draftID
	matches, found, err := cache.Get[map[string]int](ctx, key)
	if err != nil || !found {
		samples := sheet.Rows[:min(len(sheet.Rows), 3)]
		if matches, err = ai.MatchColumns(ctx, tenant, missing, sheet.Headers, samples); err != nil {
			return guessed
		}
		_ = cache.Put(ctx, key, matches, time.Hour)
	}

	for field, column := range matches {
		if _, wanted := missing[field]; !wanted || used[column] {
			continue
		}
		used[column] = true
		mapping[field] = &column
		guessed = append(guessed, field)
	}
	slices.Sort(guessed)

	return guessed
}

func Check(r *web.Request) *web.Response {
	tenant, kind, form, stored, failed := submitted(r)
	if failed != nil {
		return failed
	}
	if len(form.Rows) > len(stored.Sheet.Rows) {
		return web.Abort(http.StatusUnprocessableEntity)
	}

	review, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (transfer.Review, error) {
		return transfer.Check(ctx, kind, form.Rows, form.Mode, tenant)
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(review)
}

func Commit(r *web.Request) *web.Response {
	tenant, kind, form, stored, failed := submitted(r)
	if failed != nil {
		return failed
	}
	if len(form.Rows) > len(stored.Sheet.Rows) {
		return web.Abort(http.StatusUnprocessableEntity)
	}

	committed, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (transfer.Committed, error) {
		return transfer.Commit(ctx, kind, stored.FileName, form.Rows, form.Mode, tenant)
	})
	if err != nil {
		return web.Fail(err)
	}

	if committed.Import == nil {
		if committed.Counts.Issue > 0 {
			return web.Invalid("rows", fmt.Sprintf("Fix the %d flagged rows, or skip them, first.", committed.Counts.Issue))
		}
		return web.Invalid("rows", "Nothing to import: every row is skipped.")
	}

	id, _ := uuid.Parse(r.PathValue("draft"))
	if err := cache.Forget(r, draftKey(id)); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", fmt.Sprintf(
		"Imported %s: %d new, %d updated. Undo it from Settings, Imports.",
		committed.Import.Kind.Label(), committed.Import.CreatedCount, committed.Import.UpdatedCount,
	))

	return web.Redirect(listPath(tenant, kind))
}

func submitted(r *web.Request) (tenancy.Tenant, models.TransferKind, Submission, draft, *web.Response) {
	kind, failed := routeKind(r)
	if failed != nil {
		return tenancy.Tenant{}, kind, Submission{}, draft{}, failed
	}
	if _, err := uuid.Parse(r.PathValue("draft")); err != nil {
		return tenancy.Tenant{}, kind, Submission{}, draft{}, web.Abort(http.StatusNotFound)
	}
	form, err := r.Validate[Submission]()
	if err != nil {
		return tenancy.Tenant{}, kind, Submission{}, draft{}, web.Fail(err)
	}
	if form.Mode == "" {
		form.Mode = transfer.MatchUpdate
	}
	tenant, failed := allowed(r, kind)
	if failed != nil {
		return tenant, kind, form, draft{}, failed
	}
	_, stored, failed := loadDraft(r, tenant, kind)

	return tenant, kind, form, stored, failed
}

func importable(r *web.Request) (tenancy.Tenant, models.TransferKind, *web.Response) {
	kind, failed := routeKind(r)
	if failed != nil {
		return tenancy.Tenant{}, kind, failed
	}
	tenant, failed := allowed(r, kind)

	return tenant, kind, failed
}

func routeKind(r *web.Request) (models.TransferKind, *web.Response) {
	kind := models.TransferKind(r.PathValue("kind"))
	if !slices.Contains(models.TransferKinds, kind) {
		return kind, web.Abort(http.StatusNotFound)
	}

	return kind, nil
}

func allowed(r *web.Request, kind models.TransferKind) (tenancy.Tenant, *web.Response) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, web.Fail(err)
	}
	if !kind.Importable() || kind == models.TransferPartners && !tenant.Partners {
		return tenant, web.Abort(http.StatusNotFound)
	}
	if kind == models.TransferProducts {
		if err := tenant.RequireManager(); err != nil {
			return tenant, web.Fail(err)
		}
	}

	return tenant, nil
}

func loadDraft(r *web.Request, tenant tenancy.Tenant, kind models.TransferKind) (uuid.UUID, draft, *web.Response) {
	id, err := uuid.Parse(r.PathValue("draft"))
	if err != nil {
		return id, draft{}, web.Abort(http.StatusNotFound)
	}

	stored, found, err := cache.Get[draft](r, draftKey(id))
	if err != nil {
		return id, draft{}, web.Fail(err)
	}
	if !found || stored.WorkspaceID != tenant.WorkspaceID || stored.Kind != kind {
		return id, draft{}, web.Abort(http.StatusNotFound)
	}

	return id, stored, nil
}

func matchesOn(kind models.TransferKind) any {
	if key, ok := transfer.MatchesExisting(kind); ok {
		return key
	}

	return nil
}

func listPath(tenant tenancy.Tenant, kind models.TransferKind) string {
	paths := map[models.TransferKind]string{
		models.TransferCompanies:   "/companies",
		models.TransferContacts:    "/contacts",
		models.TransferPartners:    "/partners",
		models.TransferProducts:    "/products",
		models.TransferDeals:       "/deals?view=list",
		models.TransferActivities:  "/activities?whose=everyone",
		models.TransferObjects:     "/settings/imports",
		models.TransferCommissions: "/commissions",
	}

	return tenant.Path(paths[kind])
}

func draftKey(id uuid.UUID) string {
	return "import-draft:" + id.String()
}
