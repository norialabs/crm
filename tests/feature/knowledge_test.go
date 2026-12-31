package feature_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	pdfreader "github.com/ledongthuc/pdf"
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
	doc.AddPage()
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
	scan.AddPage().Fill(20, 80, 100, 40, 0)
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

func TestKnowledgeReadsOnlyTheScannedPagesOfAMixedPDFInOrder(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	doc := pdf.New()
	doc.AddPage().Text(20, 80, pdf.Regular, 12, "Cover page warranty")
	for range 22 {
		doc.AddPage().Fill(20, 80, 100, 40, 0)
	}
	doc.AddPage().Text(20, 80, pdf.Regular, 12, "Divider page warranty")
	doc.AddPage()
	doc.AddPage().Fill(20, 80, 100, 40, 0)
	fake.replies = []any{fake.reply("First scanned warranty"), fake.reply("Second scanned warranty"), fake.reply("Last scanned warranty")}
	page := tests.Path(workspace, "/settings/knowledge")
	client.ActingAs(&owner).From(page).Upload(tests.Path(workspace, "/knowledge"),
		url.Values{"title": {"Mixed document"}, "kind": {"file"}}, webtest.File{Field: "file", Name: "mixed.pdf", Content: doc.Bytes()}).AssertRedirect(page)

	if len(fake.requests) != 3 {
		t.Fatalf("want three OCR requests, got %d", len(fake.requests))
	}
	for i, want := range []int{20, 2, 1} {
		messages := fake.requests[i]["messages"].([]any)
		parts := messages[1].(map[string]any)["content"].([]any)
		encoded := parts[1].(map[string]any)["file"].(map[string]any)["file_data"].(string)
		data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, "data:application/pdf;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		batch, err := pdfreader.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if batch.NumPage() != want {
			t.Fatalf("OCR batch %d contained %d pages, want %d", i+1, batch.NumPage(), want)
		}
	}
	chunk := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.KnowledgeChunk, error) {
		return model.Query[models.KnowledgeChunk]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	want := "Cover page warranty\n\nFirst scanned warranty\n\nSecond scanned warranty\n\nDivider page warranty\n\nLast scanned warranty"
	if chunk.Content != want {
		t.Errorf("mixed PDF text is out of order or incomplete: %q", chunk.Content)
	}
}

func TestKnowledgeWorkerReadsFilesLargerThanTheDefaultStorageLimit(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	page := tests.Path(workspace, "/settings/knowledge")
	content := []byte(strings.Repeat(" ", 9<<20) + "The fleet warranty covers tyres.")
	client.ActingAs(&owner).From(page).Upload(tests.Path(workspace, "/knowledge"),
		url.Values{"title": {"Large warranty"}, "kind": {"file"}}, webtest.File{Field: "file", Name: "large.txt", Content: content}).AssertRedirect(page)
	chunk := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.KnowledgeChunk, error) {
		return model.Query[models.KnowledgeChunk]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if chunk.Content != "The fleet warranty covers tyres." {
		t.Errorf("large file content = %q", chunk.Content)
	}
}

func TestKnowledgeScansPDFsThroughTheSelectedNativeProvider(t *testing.T) {
	for _, provider := range []struct {
		name, key, baseURL, path, attachment, reply string
	}{
		{"openai", "OPENAI_API_KEY", "OPENAI_BASE_URL", "/responses", `"type":"input_file"`,
			`{"id":"resp_1","object":"response","status":"completed","model":"gpt-6-luna","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Annual inspection is included.","annotations":[]}]}],"usage":{"input_tokens":90,"output_tokens":15}}`},
		{"anthropic", "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "/v1/messages", `"type":"document"`,
			`{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"Annual inspection is included."}],"stop_reason":"end_turn","usage":{"input_tokens":90,"output_tokens":15}}`},
	} {
		t.Run(provider.name, func(t *testing.T) {
			native, address := newNativeProvider(t, provider.reply)
			client, router := withRouter(t, map[string]string{
				provider.key: "test-native-key", provider.baseURL: address, "OPENROUTER_API_KEY": "",
			})
			owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
			enableAI(t, client, workspace)
			settings := tests.Path(workspace, "/settings/workspace")
			client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"),
				map[string]any{"provider": provider.name, "budget": "130"}).AssertRedirect(settings)
			doc := pdf.New()
			doc.AddPage().Fill(20, 80, 100, 40, 0)
			page := tests.Path(workspace, "/settings/knowledge")
			client.ActingAs(&owner).From(page).Upload(tests.Path(workspace, "/knowledge"),
				url.Values{"title": {"Inspection"}, "kind": {"file"}}, webtest.File{Field: "file", Name: "scanned.pdf", Content: doc.Bytes()}).AssertRedirect(page)
			chunk := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.KnowledgeChunk, error) {
				return model.Query[models.KnowledgeChunk]().WhereEq("workspace_id", workspace.ID).First(ctx)
			})
			if chunk.Content != "Annual inspection is included." || len(native.requests) != 1 || router.modelRequests != 0 {
				t.Fatalf("native OCR produced %q, with %d native requests and %d OpenRouter model lookups", chunk.Content, len(native.requests), router.modelRequests)
			}
			body, _ := json.Marshal(native.requests[0])
			if native.paths[0] != provider.path || !strings.Contains(string(body), provider.attachment) {
				t.Errorf("unexpected native OCR request to %s", native.paths[0])
			}
		})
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
