package feature_test

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.laravel.com/httpclienttest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/ai"
	"app/models"
	"app/pdf"
	"app/tenancy"
	"app/tests"
)

func TestKnowledgeUploadsReadPDFAndWordDocuments(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	page := tests.Path(workspace, "/settings/knowledge")
	doc := pdf.New()
	doc.AddPage().Text(20, 80, pdf.Regular, 12, "Fleet warranty is three years.")
	files := []webtest.File{
		{Field: "file", Name: "warranty.pdf", Content: doc.Bytes()},
		{Field: "file", Name: "policy.docx", Content: wordFixture(t)},
	}
	for _, file := range files {
		client.ActingAs(&owner).From(page).Upload(tests.Path(workspace, "/knowledge"),
			url.Values{"title": {file.Name}, "kind": {"file"}}, file).AssertRedirect(page)
	}
	hits := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]ai.KnowledgeHit, error) {
		tenant, _, err := tenancy.Member(ctx, workspace.ID, owner.ID)
		if err != nil {
			return nil, err
		}
		return ai.SearchKnowledge(ctx, tenant, "warranty", 10)
	})
	if len(hits) != 2 {
		t.Fatalf("expected both documents in keyword search, got %+v", hits)
	}
}

func wordFixture(t *testing.T) []byte {
	t.Helper()
	var file bytes.Buffer
	doc := zip.NewWriter(&file)
	for _, part := range []struct{ name, value string }{
		{"[Content_Types].xml", `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`},
		{"_rels/.rels", `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
		{"word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Battery warranty covers labour.</w:t></w:r></w:p></w:body></w:document>`},
	} {
		entry, err := doc.Create(part.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, part.value); err != nil {
			t.Fatal(err)
		}
	}
	if err := doc.Close(); err != nil {
		t.Fatal(err)
	}
	return file.Bytes()
}

func TestKnowledgeRefreshReplacesTextAndKeepsTheLastGoodCopyOnFailure(t *testing.T) {
	client := tests.New(t)
	http := httpclienttest.New(client)
	answer := httpclienttest.Text("Support closes at five.")
	http.Respond("docs.example.test/support", httpclienttest.AnswerFunc(func(_ *httpclienttest.Request) httpclienttest.Answer { return answer }))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	page := tests.Path(workspace, "/settings/knowledge")
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/knowledge"), map[string]any{
		"title": "Support", "kind": "url", "url": "https://docs.example.test/support", "refresh_days": 1,
	}).AssertRedirect(page)
	client.Travel(25 * time.Hour)
	answer = httpclienttest.Text("Support closes at six.")
	if err := ai.RefreshKnowledge(client.Context()); err != nil {
		t.Fatal(err)
	}
	client.Travel(25 * time.Hour)
	answer = httpclienttest.Status(503)
	if err := ai.RefreshKnowledge(client.Context()); err != nil {
		t.Fatal(err)
	}
	passage := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.KnowledgeChunk, error) {
		return model.Query[models.KnowledgeChunk]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if !strings.Contains(passage.Content, "six") {
		t.Fatalf("expected refreshed text after an upstream failure, got %q", passage.Content)
	}
	client.ActingAs(&owner).Get(page).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("sources.0.status", "ready").Where("sources.0.error", func(value string) bool { return value != "" })
	})
}

func officeFixture(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var file bytes.Buffer
	archive := zip.NewWriter(&file)
	for name, value := range parts {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return file.Bytes()
}

func TestKnowledgeReadsSpreadsheetsSlidesOpenDocumentsAndRTF(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	page := tests.Path(workspace, "/settings/knowledge")
	files := []webtest.File{
		{Field: "file", Name: "fees.xlsx", Content: officeFixture(t, map[string]string{
			"xl/sharedStrings.xml":     `<sst><si><t>Delivery zone</t></si><si><t>Westlands</t></si></sst>`,
			"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="s"><v>0</v></c><c><v>1500</v></c></row><row><c t="s"><v>1</v></c><c t="inlineStr"><is><t>same day</t></is></c></row></sheetData></worksheet>`,
		})},
		{Field: "file", Name: "deck.pptx", Content: officeFixture(t, map[string]string{
			"ppt/slides/slide2.xml": `<p:sld><a:p><a:r><a:t>Installation in two visits</a:t></a:r></a:p></p:sld>`,
			"ppt/slides/slide1.xml": `<p:sld><a:p><a:r><a:t>Delivery promise</a:t></a:r></a:p></p:sld>`,
		})},
		{Field: "file", Name: "terms.odt", Content: officeFixture(t, map[string]string{
			"content.xml": `<office:document-content><office:body><office:text><text:p>Delivery is free above ten units.</text:p></office:text></office:body></office:document-content>`,
		})},
		{Field: "file", Name: "faq.rtf", Content: []byte(`{\rtf1\ansi{\fonttbl\f0 Arial;}\f0 Delivery takes two days.\par Caf\'e9 orders ship first.}`)},
		{Field: "file", Name: "catalog.txt", Content: []byte(strings.Repeat("Delivery catalogue line. ", 90000))},
	}
	for _, file := range files {
		client.ActingAs(&owner).From(page).Upload(tests.Path(workspace, "/knowledge"),
			url.Values{"title": {file.Name}, "kind": {"file"}}, file).AssertRedirect(page)
	}
	chunks := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.KnowledgeChunk, error) {
		return model.Query[models.KnowledgeChunk]().WhereEq("workspace_id", workspace.ID).OrderBy("id").Get(ctx)
	})
	everything := ""
	for _, chunk := range chunks {
		everything += chunk.Content + "\n"
	}
	for _, expected := range []string{"Delivery zone\t1500", "Westlands\tsame day", "Delivery promise\n", "Installation in two visits",
		"Delivery is free above ten units.", "Delivery takes two days.", "Café orders ship first."} {
		if !strings.Contains(everything, expected) {
			t.Errorf("missing %q from the ingested text", expected)
		}
	}
	if strings.Index(everything, "Delivery promise") > strings.Index(everything, "Installation in two visits") {
		t.Error("slides should be read in order")
	}
	if strings.Count(everything, "catalogue line") < 85000 {
		t.Errorf("a large file was clipped: %d lines kept", strings.Count(everything, "catalogue line"))
	}
}

func TestKnowledgeHasTheAssistantReadScannedPages(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	page := tests.Path(workspace, "/settings/knowledge")
	scan := pdf.New()
	scan.AddPage()
	upload := webtest.File{Field: "file", Name: "scanned-prices.pdf", Content: scan.Bytes()}
	client.ActingAs(&owner).From(page).Upload(tests.Path(workspace, "/knowledge"),
		url.Values{"title": {"Scanned prices"}, "kind": {"file"}}, upload).AssertInvalid("file")
	enableAI(t, client, workspace)
	fake.replies = []any{fake.reply("Tyre fitting costs 5000 per wheel.")}
	client.ActingAs(&owner).From(page).Upload(tests.Path(workspace, "/knowledge"),
		url.Values{"title": {"Scanned prices"}, "kind": {"file"}}, upload).AssertRedirect(page)
	hits := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]ai.KnowledgeHit, error) {
		tenant, _, err := tenancy.Member(ctx, workspace.ID, owner.ID)
		if err != nil {
			return nil, err
		}
		return ai.SearchKnowledge(ctx, tenant, "tyre fitting", 10)
	})
	if len(hits) != 1 || !strings.Contains(hits[0].Content, "5000 per wheel") {
		t.Fatalf("the scanned page was not read: %+v", hits)
	}
	sent := false
	for _, request := range fake.requests {
		if strings.Contains(fmt.Sprint(request["messages"]), "data:application/pdf;base64,") {
			sent = true
		}
	}
	if !sent {
		t.Fatal("the scanned PDF was never sent to the model")
	}
}

func TestKnowledgeRejectsOldOfficeFormatsWithWhatToDo(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	page := tests.Path(workspace, "/settings/knowledge")
	client.ActingAs(&owner).Get(page).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Where("legacy_formats.doc", func(message string) bool { return strings.Contains(message, ".docx") })
	})
	for name, modern := range map[string]string{"old.doc": ".docx", "old.xls": ".xlsx", "old.ppt": ".pptx"} {
		response := client.ActingAs(&owner).WithHeader("Accept", "application/json").Upload(tests.Path(workspace, "/knowledge"),
			url.Values{"title": {name}, "kind": {"file"}}, webtest.File{Field: "file", Name: name, Content: []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}})
		response.AssertInvalid("file")
		if !strings.Contains(response.Body, "save it as "+modern) {
			t.Errorf("%s: the rejection should say to save it as %s: %s", name, modern, response.Body)
		}
	}
}
