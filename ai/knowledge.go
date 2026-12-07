package ai

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/ledongthuc/pdf"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	pdfmodel "github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/storage"
	"go.laravel.com/workflow"

	"app/mailboxes"
	"app/models"
	"app/tenancy"
)

const KnowledgeFileBytes = 50 << 20

var KnowledgeExtensions = []string{"txt", "md", "csv", "tsv", "json", "html", "htm", "xml", "pdf", "docx", "xlsx", "pptx",
	"odt", "ods", "odp", "rtf", "png", "jpg", "jpeg", "webp"}

var ErrNoText = errors.New("There was no readable text in this file.")

var errKnowledgeTextLimit = errors.New("This document contains more than 50 MiB of readable text.")

var LegacyFormats = map[string]string{
	"doc": "Old Word (.doc) files can't be read. Open it in Word or Google Docs, save it as .docx, and upload that.",
	"xls": "Old Excel (.xls) files can't be read. Open it in Excel or Google Sheets, save it as .xlsx, and upload that.",
	"ppt": "Old PowerPoint (.ppt) files can't be read. Open it in PowerPoint or Google Slides, save it as .pptx, and upload that.",
}

func Readable(extension string) bool {
	return slices.Contains([]string{"pdf", "png", "jpg", "jpeg", "webp"}, strings.ToLower(extension))
}

func KnowledgeText(extension string, data []byte) (text string, err error) {
	defer func() {
		if recover() != nil {
			text, err = "", errors.New("The document could not be read.")
		}
	}()
	if message, legacy := LegacyFormats[strings.ToLower(extension)]; legacy {
		return "", errors.New(message)
	}
	switch strings.ToLower(extension) {
	case "docx":
		text, err = officeText(data, "Word document", func(name string) bool {
			return name == "word/document.xml" || strings.HasPrefix(name, "word/footnotes") || strings.HasPrefix(name, "word/endnotes")
		}, wordRules)
	case "pptx":
		text, err = officeText(data, "PowerPoint presentation", func(name string) bool {
			return strings.HasPrefix(name, "ppt/slides/slide") || strings.HasPrefix(name, "ppt/notesSlides/notesSlide")
		}, slideRules)
	case "xlsx":
		text, err = sheetText(data)
	case "odt", "ods", "odp":
		text, err = officeText(data, "OpenDocument file", func(name string) bool { return name == "content.xml" }, openDocumentRules)
	case "rtf":
		text = rtfText(data)
	case "pdf":
		pages, readErr := pdfPages(bytes.NewReader(data), int64(len(data)))
		text, err = extractedPDFText(pages), readErr
	case "png", "jpg", "jpeg", "webp":
		return "", ErrNoText
	case "html", "htm":
		text = mailboxes.StripHTML(string(data))
	default:
		text = string(data)
	}
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", ""), ""))
	if len(text) > KnowledgeFileBytes {
		return "", errKnowledgeTextLimit
	}
	if text == "" {
		return "", ErrNoText
	}
	return text, nil
}

func extensionFor(contentType, address string) string {
	media, _, _ := mime.ParseMediaType(contentType)
	switch {
	case strings.Contains(media, "html"):
		return "html"
	case media == "application/pdf":
		return "pdf"
	case strings.Contains(media, "wordprocessingml.document"):
		return "docx"
	case strings.Contains(media, "spreadsheetml.sheet"):
		return "xlsx"
	case strings.Contains(media, "presentationml.presentation"):
		return "pptx"
	case strings.Contains(media, "opendocument.text"):
		return "odt"
	case strings.Contains(media, "opendocument.spreadsheet"):
		return "ods"
	case strings.Contains(media, "opendocument.presentation"):
		return "odp"
	case media == "application/msword":
		return "doc"
	case media == "application/vnd.ms-excel":
		return "xls"
	case media == "application/vnd.ms-powerpoint":
		return "ppt"
	case strings.Contains(media, "rtf"):
		return "rtf"
	case strings.HasPrefix(media, "image/"):
		return strings.TrimPrefix(strings.TrimPrefix(media, "image/"), "x-")
	}
	if extension := strings.TrimPrefix(strings.ToLower(path.Ext(address)), "."); slices.Contains(KnowledgeExtensions, extension) || LegacyFormats[extension] != "" {
		return extension
	}
	return "txt"
}

type documentPage struct {
	text string
	scan bool
}

func pdfPages(reader io.ReaderAt, size int64) (pages []documentPage, err error) {
	defer func() {
		if recover() != nil {
			pages, err = nil, errors.New("This PDF could not be read.")
		}
	}()
	doc, err := pdf.NewReader(reader, size)
	if err != nil {
		return nil, errors.New("This PDF is damaged or password-protected.")
	}
	total := 0
	for n := 1; n <= doc.NumPage(); n++ {
		page := doc.Page(n)
		fonts := map[string]*pdf.Font{}
		for _, name := range page.Fonts() {
			font := page.Font(name)
			fonts[name] = &font
		}
		plain, err := page.GetPlainText(fonts)
		if err != nil {
			plain = ""
		}
		plain = strings.TrimSpace(strings.ToValidUTF8(strings.ReplaceAll(plain, "\x00", ""), ""))
		total += len(plain) + 2
		if total > KnowledgeFileBytes {
			return nil, errKnowledgeTextLimit
		}
		pages = append(pages, documentPage{text: plain, scan: plain == "" && hasPageContent(page.V.Key("Contents"))})
	}
	return pages, nil
}

func hasPageContent(contents pdf.Value) bool {
	switch contents.Kind() {
	case pdf.Array:
		for i := range contents.Len() {
			if hasPageContent(contents.Index(i)) {
				return true
			}
		}
	case pdf.Stream:
		stream := contents.Reader()
		defer stream.Close()
		var sample [4096]byte
		n, err := io.ReadFull(stream, sample[:])
		return len(bytes.TrimSpace(sample[:n])) > 0 || (!errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF))
	}
	return false
}

func extractedPDFText(pages []documentPage) string {
	var text strings.Builder
	for _, page := range pages {
		if page.text != "" {
			if text.Len() > 0 {
				text.WriteString("\n\n")
			}
			text.WriteString(page.text)
		}
	}
	return text.String()
}

func PDFNeedsOCR(reader io.ReaderAt, size int64) (bool, error) {
	pages, err := pdfPages(reader, size)
	return slices.ContainsFunc(pages, func(page documentPage) bool { return page.scan }), err
}

type xmlRules struct {
	text  []string
	start map[string]string
	end   map[string]string
}

var wordRules = xmlRules{text: []string{"t"}, start: map[string]string{"br": "\n", "tab": "\t", "cr": "\n"}, end: map[string]string{"p": "\n\n", "tc": "\t", "tr": "\n"}}
var slideRules = xmlRules{text: []string{"t"}, start: map[string]string{"br": "\n"}, end: map[string]string{"p": "\n", "sp": "\n"}}
var openDocumentRules = xmlRules{start: map[string]string{"line-break": "\n", "tab": "\t", "s": " "},
	end: map[string]string{"p": "\n", "h": "\n\n", "table-cell": "\t", "table-row": "\n"}}

const maxOfficeXML = 128 << 20

func officeText(data []byte, kind string, wanted func(string) bool, rules xmlRules) (string, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("This %s is damaged or password-protected.", kind)
	}
	entries := []*zip.File{}
	for _, entry := range archive.File {
		if wanted(entry.Name) && strings.HasSuffix(entry.Name, ".xml") {
			entries = append(entries, entry)
		}
	}
	if len(entries) == 0 {
		return "", fmt.Errorf("The file does not contain a %s.", kind)
	}
	slices.SortFunc(entries, func(a, b *zip.File) int { return naturalCompare(a.Name, b.Name) })
	var text strings.Builder
	budget := int64(maxOfficeXML)
	for _, entry := range entries {
		if entry.UncompressedSize64 > uint64(budget) {
			return "", errors.New("The expanded Office document is too large.")
		}
		file, err := entry.Open()
		if err != nil {
			return "", err
		}
		read, err := xmlText(io.LimitReader(file, budget), rules, &text)
		_ = file.Close()
		if err != nil {
			return "", fmt.Errorf("read the %s: %w", kind, err)
		}
		budget -= read
		text.WriteString("\n\n")
		if text.Len() > KnowledgeFileBytes {
			return "", errKnowledgeTextLimit
		}
	}
	return text.String(), nil
}

type countingReader struct {
	reader io.Reader
	read   int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	c.read += int64(n)
	return n, err
}

func xmlText(reader io.Reader, rules xmlRules, text *strings.Builder) (int64, error) {
	counted := &countingReader{reader: reader}
	decoder := xml.NewDecoder(counted)
	depth := 0
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return counted.read, nil
		}
		if err != nil {
			return counted.read, err
		}
		switch tag := token.(type) {
		case xml.StartElement:
			if slices.Contains(rules.text, tag.Name.Local) {
				depth++
			}
			text.WriteString(rules.start[tag.Name.Local])
		case xml.EndElement:
			if slices.Contains(rules.text, tag.Name.Local) {
				depth--
			}
			text.WriteString(rules.end[tag.Name.Local])
		case xml.CharData:
			if rules.text == nil || depth > 0 {
				text.Write(tag)
			}
		}
		if text.Len() > KnowledgeFileBytes {
			return counted.read, errKnowledgeTextLimit
		}
	}
}

var digits = regexp.MustCompile(`\d+`)

func naturalCompare(a, b string) int {
	pad := func(name string) string {
		return digits.ReplaceAllStringFunc(name, func(number string) string { return fmt.Sprintf("%012s", number) })
	}
	return strings.Compare(pad(a), pad(b))
}

func sheetText(data []byte) (string, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("This Excel workbook is damaged or password-protected.")
	}
	var shared []string
	var sheets []*zip.File
	budget := uint64(maxOfficeXML)
	for _, entry := range archive.File {
		isShared := entry.Name == "xl/sharedStrings.xml"
		isSheet := strings.HasPrefix(entry.Name, "xl/worksheets/sheet") && strings.HasSuffix(entry.Name, ".xml")
		if !isShared && !isSheet {
			continue
		}
		if entry.UncompressedSize64 > budget {
			return "", errors.New("The expanded Excel workbook is too large.")
		}
		budget -= entry.UncompressedSize64
		switch {
		case isShared:
			if shared, err = sharedStrings(entry); err != nil {
				return "", err
			}
		case isSheet:
			sheets = append(sheets, entry)
		}
	}
	if len(sheets) == 0 {
		return "", errors.New("The file does not contain an Excel workbook.")
	}
	slices.SortFunc(sheets, func(a, b *zip.File) int { return naturalCompare(a.Name, b.Name) })
	var text strings.Builder
	for _, sheet := range sheets {
		if err := sheetRows(sheet, shared, &text); err != nil {
			return "", err
		}
		text.WriteString("\n")
	}
	return text.String(), nil
}

func sharedStrings(entry *zip.File) ([]string, error) {
	file, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	decoder := xml.NewDecoder(io.LimitReader(file, maxOfficeXML))
	var values []string
	var current strings.Builder
	var total int
	inText := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return values, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the workbook: %w", err)
		}
		switch tag := token.(type) {
		case xml.StartElement:
			if tag.Name.Local == "si" {
				current.Reset()
			}
			inText = tag.Name.Local == "t"
		case xml.EndElement:
			if tag.Name.Local == "si" {
				total += current.Len()
				if total > KnowledgeFileBytes {
					return nil, errKnowledgeTextLimit
				}
				values = append(values, current.String())
			}
			if tag.Name.Local == "t" {
				inText = false
			}
		case xml.CharData:
			if inText {
				current.Write(tag)
			}
		}
	}
}

func sheetRows(entry *zip.File, shared []string, text *strings.Builder) error {
	file, err := entry.Open()
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := xml.NewDecoder(io.LimitReader(file, maxOfficeXML))
	var cells []string
	var value strings.Builder
	rowBytes := 0
	hasData := false
	kind, capture := "", false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the workbook: %w", err)
		}
		switch tag := token.(type) {
		case xml.StartElement:
			switch tag.Name.Local {
			case "row":
				cells = cells[:0]
				rowBytes, hasData = 0, false
			case "c":
				kind = ""
				for _, attribute := range tag.Attr {
					if attribute.Name.Local == "t" {
						kind = attribute.Value
					}
				}
				value.Reset()
			case "v", "t":
				capture = true
			}
		case xml.EndElement:
			switch tag.Name.Local {
			case "v", "t":
				capture = false
			case "c":
				cell := value.String()
				if kind == "s" {
					if index, err := strconv.Atoi(cell); err == nil && index >= 0 && index < len(shared) {
						cell = shared[index]
					}
				}
				cell = strings.TrimSpace(cell)
				rowBytes += len(cell) + 1
				if text.Len()+rowBytes > KnowledgeFileBytes {
					return errKnowledgeTextLimit
				}
				hasData = hasData || cell != ""
				cells = append(cells, cell)
			case "row":
				if hasData {
					text.WriteString(strings.Join(cells, "\t"))
					text.WriteString("\n")
				}
			}
		case xml.CharData:
			if capture {
				value.Write(tag)
			}
		}
	}
}

var rtfControl = regexp.MustCompile(`\\([a-z]{1,32})(-?\d{1,10})? ?|\\'([0-9a-fA-F]{2})|\\([^a-z])|[{}]|\r|\n`)

func rtfText(data []byte) string {
	source := string(data)
	var text strings.Builder
	skip := []bool{false}
	position := 0
	for _, match := range rtfControl.FindAllStringSubmatchIndex(source, -1) {
		if !skip[len(skip)-1] {
			text.WriteString(source[position:match[0]])
		}
		position = match[1]
		token := source[match[0]:match[1]]
		switch {
		case token == "{":
			skip = append(skip, skip[len(skip)-1])
		case token == "}":
			if len(skip) > 1 {
				skip = skip[:len(skip)-1]
			}
		case token == "\r" || token == "\n":
		case match[6] >= 0:
			if !skip[len(skip)-1] {
				code, _ := strconv.ParseUint(source[match[6]:match[7]], 16, 8)
				text.WriteRune(windows1252(byte(code)))
			}
		case match[8] >= 0:
			symbol := source[match[8]:match[9]]
			if symbol == "*" {
				skip[len(skip)-1] = true
			} else if !skip[len(skip)-1] && (symbol == "\\" || symbol == "{" || symbol == "}") {
				text.WriteString(symbol)
			}
		default:
			word := source[match[2]:match[3]]
			if slices.Contains([]string{"fonttbl", "colortbl", "stylesheet", "info", "pict", "header", "footer", "themedata", "datastore"}, word) {
				skip[len(skip)-1] = true
			}
			if skip[len(skip)-1] {
				continue
			}
			switch word {
			case "par", "line", "row":
				text.WriteString("\n")
			case "tab", "cell":
				text.WriteString("\t")
			case "u":
				if match[4] >= 0 {
					code, _ := strconv.Atoi(source[match[4]:match[5]])
					if code < 0 {
						code += 65536
					}
					text.WriteRune(rune(code))
					if position < len(source) && source[position] == '?' {
						position++
					}
				}
			}
		}
	}
	if !skip[len(skip)-1] {
		text.WriteString(source[position:])
	}
	return text.String()
}

func windows1252(code byte) rune {
	high := []rune{'€', 0x81, '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', 0x8D, 'Ž', 0x8F,
		0x90, '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›', 'œ', 0x9D, 'ž', 'Ÿ'}
	if code >= 0x80 && code < 0xA0 {
		return high[code-0x80]
	}
	return rune(code)
}

const (
	scanPages = 20
	scanBytes = 16 << 20
	blankScan = "[NO TEXT]"
)

type knowledgeSegment struct {
	Text  string `json:"text"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

type knowledgePlan struct {
	Done      bool               `json:"done"`
	Text      string             `json:"text"`
	Media     string             `json:"media"`
	File      string             `json:"file,omitempty"`
	Segments  []knowledgeSegment `json:"segments,omitempty"`
	CreatorID uuid.UUID          `json:"creator_id"`
}

type scanResult struct {
	Text  string `json:"text"`
	Split bool   `json:"split"`
	Done  bool   `json:"done"`
}

func planKnowledge(extension string, data []byte) (knowledgePlan, error) {
	if extension == "pdf" {
		pages, err := pdfPages(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return knowledgePlan{}, err
		}
		if len(pages) == 0 {
			return knowledgePlan{}, ErrNoText
		}
		if !slices.ContainsFunc(pages, func(page documentPage) bool { return page.scan }) {
			return knowledgePlan{Text: extractedPDFText(pages)}, nil
		}

		var segments []knowledgeSegment
		for start := 0; start < len(pages); {
			if !pages[start].scan {
				if pages[start].text != "" {
					segments = append(segments, knowledgeSegment{Text: pages[start].text})
				}
				start++
				continue
			}
			end := start + 1
			for end < min(len(pages), start+scanPages) && pages[end].scan {
				end++
			}
			segments = append(segments, knowledgeSegment{Start: start, End: end})
			start = end
		}
		return knowledgePlan{Segments: segments}, nil
	}
	if Readable(extension) {
		return knowledgePlan{Media: "image/" + strings.ReplaceAll(extension, "jpg", "jpeg")}, nil
	}
	text, err := KnowledgeText(extension, data)
	if err != nil {
		return knowledgePlan{}, err
	}
	return knowledgePlan{Text: text}, nil
}

func (j KnowledgeJob) readImage(ctx context.Context, creatorID uuid.UUID, file, media string) (scanResult, error) {
	release, err := acquireKnowledgeSlot(ctx)
	if err != nil {
		return scanResult{}, err
	}
	defer release()

	ctx = tenancy.Without(ctx)
	workspace, err := ready(ctx, j.WorkspaceID)
	if err != nil {
		if err := j.failReadFile(ctx, file, err); err != nil {
			return scanResult{}, err
		}
		return scanResult{Done: true}, nil
	}
	conn, route := mediaRoute(ctx, workspace, func(m Model) bool { return m.Vision })
	if len(route) == 0 {
		if err := j.failReadFile(ctx, file, errors.New("No model that reads scanned pages is available.")); err != nil {
			return scanResult{}, err
		}
		return scanResult{Done: true}, nil
	}
	data, err := storage.Get(ctx, file)
	if err != nil {
		return scanResult{}, err
	}
	call := Call{WorkspaceID: j.WorkspaceID, UserID: &creatorID, Feature: "read_document"}
	read, err := transcribeScan(ctx, call, conn, route, media, data, 1)
	if err != nil {
		if retryableKnowledgeError(err) {
			return scanResult{}, err
		}
		if err := j.failReadFile(ctx, file, err); err != nil {
			return scanResult{}, err
		}
		return scanResult{Done: true}, nil
	}
	return scanResult{Text: read}, nil
}

func (j KnowledgeJob) scanRange(run *workflow.Run, creatorID uuid.UUID, file string, start, end int) (string, bool, error) {
	result, err := run.Step(fmt.Sprintf("scan %d-%d", start+1, end), func(ctx context.Context) (scanResult, error) {
		return j.readRange(ctx, creatorID, file, start, end)
	}, workflow.Tries(4), workflow.Backoff(time.Minute, 5*time.Minute, 15*time.Minute), workflow.Timeout(30*time.Minute))
	if err != nil {
		return "", false, err
	}
	if result.Done {
		return "", true, nil
	}
	if result.Split && end-start > 1 {
		middle := start + (end-start)/2
		left, done, err := j.scanRange(run, creatorID, file, start, middle)
		if err != nil || done {
			return left, done, err
		}
		right, done, err := j.scanRange(run, creatorID, file, middle, end)
		if err != nil || done {
			return right, done, err
		}
		return left + "\n\n" + right, false, nil
	}
	return result.Text, false, nil
}

func (j KnowledgeJob) readRange(ctx context.Context, creatorID uuid.UUID, filePath string, start, end int) (scanResult, error) {
	release, err := acquireKnowledgeSlot(ctx)
	if err != nil {
		return scanResult{}, err
	}
	defer release()

	ctx = tenancy.Without(ctx)
	workspace, err := ready(ctx, j.WorkspaceID)
	if err != nil {
		if err := j.failReadFile(ctx, filePath, err); err != nil {
			return scanResult{}, err
		}
		return scanResult{Done: true}, nil
	}
	conn, route := mediaRoute(ctx, workspace, func(m Model) bool { return m.Vision })
	if len(route) == 0 {
		if err := j.failReadFile(ctx, filePath, errors.New("No model that reads scanned pages is available.")); err != nil {
			return scanResult{}, err
		}
		return scanResult{Done: true}, nil
	}
	data, err := storage.Get(ctx, filePath)
	if err != nil {
		return scanResult{}, err
	}
	conf := pdfmodel.NewStatelessConfiguration()
	conf.Optimize = false
	doc, err := api.ReadValidateAndOptimize(ctx, bytes.NewReader(data), conf, nil)
	if err != nil {
		if err := j.failReadFile(ctx, filePath, errors.New("This PDF's scanned pages could not be extracted.")); err != nil {
			return scanResult{}, err
		}
		return scanResult{Done: true}, nil
	}
	pageNumbers := make([]int, end-start)
	for i := range pageNumbers {
		pageNumbers[i] = start + i + 1
	}
	batch, err := pdfcpu.ExtractPages(ctx, doc, pageNumbers, false)
	if err != nil {
		return scanResult{}, fmt.Errorf("extract scanned pages %d-%d: %w", start+1, end, err)
	}
	var file bytes.Buffer
	if err := api.WriteContext(ctx, batch, &file); err != nil {
		return scanResult{}, fmt.Errorf("write scanned pages %d-%d: %w", start+1, end, err)
	}
	call := Call{WorkspaceID: j.WorkspaceID, UserID: &creatorID, Feature: "read_document"}
	read, err := transcribeScan(ctx, call, conn, route, "application/pdf", file.Bytes(), end-start)
	if (errors.Is(err, errScanSize) || errors.Is(err, errScanLength)) && end-start > 1 {
		return scanResult{Split: true}, nil
	}
	if err != nil {
		if retryableKnowledgeError(err) {
			return scanResult{}, err
		}
		if err := j.failReadFile(ctx, filePath, err); err != nil {
			return scanResult{}, err
		}
		return scanResult{Done: true}, nil
	}
	return scanResult{Text: read}, nil
}

func retryableKnowledgeError(err error) bool {
	var provider *APIError
	var transport *url.Error
	return (errors.As(err, &provider) && (provider.Status == http.StatusTooManyRequests || provider.Status >= 500)) || errors.As(err, &transport)
}

var errScanSize = errors.New("The scanned page or image exceeds the 16 MiB request limit.")
var errScanLength = errors.New("The transcription exceeds the model's output limit.")

func transcribeScan(ctx context.Context, call Call, conn connection, route []string, media string, data []byte, pages int) (string, error) {
	if len(data) > scanBytes {
		return "", errScanSize
	}
	encoded := "data:" + media + ";base64," + base64.StdEncoding.EncodeToString(data)
	part := map[string]any{"type": "image_url", "image_url": map[string]string{"url": encoded}}
	if media == "application/pdf" {
		part = map[string]any{"type": "file", "file": map[string]string{"filename": "pages.pdf", "file_data": encoded}}
	}
	const system = "Transcribe the attached pages in order. Preserve headings, lists and table rows. Return only the transcription. If no text is visible, return " + blankScan + "."
	read, err := multimodal(ctx, call, conn, route, system, "Transcribe this attachment.", part, int64(pages)*2000)
	read = strings.TrimSpace(read)
	if read == blankScan {
		read = ""
	}
	return read, err
}

func RefreshKnowledge(ctx context.Context) error {
	ctx = tenancy.Without(ctx)
	workspaces, err := db.Select[uuid.UUID](ctx, "SELECT id FROM workspaces WHERE deletion_requested_at IS NULL AND suspended_at IS NULL ORDER BY id")
	if err != nil {
		return err
	}
	var failures error
	for _, workspaceID := range workspaces {
		err := tenancy.Run(ctx, workspaceID, func(ctx context.Context) error {
			now := date.Now(ctx)
			due, err := model.Query[models.KnowledgeSource]().WhereEq("workspace_id", workspaceID).
				WhereEq("kind", "url").WhereRaw("refresh_days > 0 AND next_refresh_at <= ?", now).
				Scope(models.LiveKnowledge).OrderBy("next_refresh_at").OrderBy("id").LockForUpdate().Get(ctx)
			if err != nil {
				return err
			}
			for _, source := range due {
				if err := model.Update(ctx, &source, db.Values{"next_refresh_at": now.AddDate(0, 0, int(source.RefreshDays))}); err != nil {
					return err
				}
				if _, err := workflow.PurgeWhenFinished().Start(ctx, KnowledgeJob{WorkspaceID: workspaceID, SourceID: source.ID}); err != nil {
					return err
				}
			}
			return nil
		})
		failures = errors.Join(failures, err)
	}
	return failures
}

func ScheduleKnowledge(ctx context.Context, days int32) *time.Time {
	if days <= 0 {
		return nil
	}
	return new(date.Now(ctx).AddDate(0, 0, int(days)))
}
