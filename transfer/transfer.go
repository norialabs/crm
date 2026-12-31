package transfer

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"encoding/json/jsontext"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/tracing"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"
	"golang.org/x/text/cases"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	textunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/language"

	"app/actions"
	"app/handlers/records"
	"app/models"
	"app/money"
	"app/tenancy"
)

const (
	MaxRows       = 5_000
	MaxExportRows = 50_000
)

type Format string

const (
	FormatCSV  Format = "csv"
	FormatXLSX Format = "xlsx"
	FormatJSON Format = "json"
)

func FormatFromFileName(name string) (Format, bool) {
	dot := strings.LastIndexByte(name, '.')
	if dot < 0 {
		return "", false
	}

	switch asciiLower(name[dot+1:]) {
	case "csv", "txt", "tsv":
		return FormatCSV, true
	case "xlsx", "xlsm", "xls", "ods":
		return FormatXLSX, true
	case "json":
		return FormatJSON, true
	}

	return "", false
}

func (f Format) Extension() string {
	return string(f.normalized())
}

func (f Format) normalized() Format {
	if f == FormatXLSX || f == FormatJSON {
		return f
	}

	return FormatCSV
}

type ExportQuery struct {
	Format Format `json:"format"`
}

func (q *ExportQuery) Rules() validation.Rules {
	return validation.For(q,
		rule.Field(&q.Format, rule.In(FormatCSV, FormatXLSX, FormatJSON)),
	)
}

type Table struct {
	Headers []string
	Rows    [][]any
}

type Sheet struct {
	Headers []string   `json:"headers"`
	Rows    [][]string `json:"rows"`
}

func Read(data []byte, format Format) (Sheet, error) {
	var table [][]string
	var err error
	switch format.normalized() {
	case FormatXLSX:
		table, err = readWorkbook(data)
	case FormatJSON:
		table, err = readJSON(data)
	default:
		table = readCSV(data)
	}
	if err != nil {
		return Sheet{}, err
	}

	var rows [][]string
	for _, row := range table {
		trimmed := make([]string, len(row))
		filled := false
		for index, cell := range row {
			trimmed[index] = strings.TrimSpace(cell)
			filled = filled || trimmed[index] != ""
		}
		if filled {
			rows = append(rows, trimmed)
		}
	}

	if len(rows) == 0 {
		return Sheet{}, errors.New("The file is empty.")
	}

	header, rows := rows[0], rows[1:]
	if len(rows) == 0 {
		return Sheet{}, errors.New("The file has a header row but no records under it.")
	}
	if len(rows) > MaxRows {
		return Sheet{}, fmt.Errorf("The file has %d rows. Import at most %d at a time.", len(rows), MaxRows)
	}

	width := len(header)
	for _, row := range rows {
		width = max(width, len(row))
	}

	seen := map[string]bool{}
	headers := make([]string, width)
	for index := range width {
		name := ""
		if index < len(header) {
			name = header[index]
		}
		if name == "" {
			name = fmt.Sprintf("Column %d", index+1)
		}
		for seen[strings.ToLower(name)] {
			name += " (2)"
		}
		seen[strings.ToLower(name)] = true
		headers[index] = name
	}

	for index, row := range rows {
		for len(row) < width {
			row = append(row, "")
		}
		rows[index] = row
	}

	return Sheet{Headers: headers, Rows: rows}, nil
}

func readCSV(data []byte) [][]string {
	text := decodeText(data)
	firstLine, _, found := strings.Cut(text, "\n")
	if found {
		firstLine = strings.TrimSuffix(firstLine, "\r")
	}

	delimiter, most := byte(','), -1
	for _, candidate := range []byte{',', ';', '\t'} {
		if count := strings.Count(firstLine, string(candidate)); count >= most {
			delimiter, most = candidate, count
		}
	}

	return parseCSV(text, delimiter)
}

func parseCSV(text string, delimiter byte) [][]string {
	const (
		startRecord = iota
		startField
		inField
		inQuotedField
		inDoubleEscapedQuote
		afterCarriageReturn
	)

	var records [][]string
	var record []string
	var field []byte
	state := startRecord

	endField := func() {
		record = append(record, string(field))
		field = field[:0]
	}
	endRecord := func(c byte) {
		endField()
		records = append(records, record)
		record = nil
		if c == '\r' {
			state = afterCarriageReturn
		} else {
			state = startRecord
		}
	}

	for index := 0; index < len(text); {
		c := text[index]
		terminator := c == '\r' || c == '\n'

		switch state {
		case startRecord:
			if terminator {
				index++
				continue
			}
			state = startField
			continue
		case afterCarriageReturn:
			state = startRecord
			if c == '\n' {
				index++
			}
			continue
		case startField:
			switch {
			case c == '"':
				state = inQuotedField
			case c == delimiter:
				endField()
			case terminator:
				endRecord(c)
			default:
				field = append(field, c)
				state = inField
			}
		case inField:
			switch {
			case c == delimiter:
				endField()
				state = startField
			case terminator:
				endRecord(c)
			default:
				field = append(field, c)
			}
		case inQuotedField:
			if c == '"' {
				state = inDoubleEscapedQuote
			} else {
				field = append(field, c)
			}
		case inDoubleEscapedQuote:
			switch {
			case c == '"':
				field = append(field, c)
				state = inQuotedField
			case c == delimiter:
				endField()
				state = startField
			case terminator:
				endRecord(c)
			default:
				field = append(field, c)
				state = inField
			}
		}
		index++
	}

	if state != startRecord && state != afterCarriageReturn {
		endField()
		records = append(records, record)
	}

	return records
}

func decodeText(data []byte) string {
	data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
	if utf8.Valid(data) {
		return string(data)
	}

	runes := make([]rune, len(data))
	for index, b := range data {
		runes[index] = rune(b)
	}

	return string(runes)
}

type jsonKind int

const (
	jsonNull jsonKind = iota
	jsonBool
	jsonInteger
	jsonFloat
	jsonString
	jsonArray
	jsonObject
)

type jsonValue struct {
	kind   jsonKind
	text   string
	float  float64
	flag   bool
	items  []jsonValue
	keys   []string
	values []jsonValue
}

const jsonDepthLimit = 128

func readJSON(data []byte) ([][]string, error) {
	unreadable := errors.New("The JSON file could not be read. Check that it is valid JSON.")
	needsRecords := errors.New("The JSON file needs a list of records.")

	decoder := jsontext.NewDecoder(strings.NewReader(decodeText(data)), jsontext.AllowDuplicateNames(true))
	document, err := decodeJSON(decoder, 0)
	if err != nil {
		return nil, unreadable
	}
	if _, err := decoder.ReadToken(); err != io.EOF {
		return nil, unreadable
	}

	var records []jsonValue
	switch document.kind {
	case jsonArray:
		records = document.items
	case jsonObject:
		found := false
		for _, value := range document.values {
			if value.kind == jsonArray {
				records, found = value.items, true
				break
			}
		}
		if !found {
			return nil, needsRecords
		}
	default:
		return nil, needsRecords
	}

	var headers []string
	for _, record := range records {
		if record.kind != jsonObject {
			return nil, errors.New("Each record in the JSON file must be an object.")
		}
		for _, key := range record.keys {
			if !slices.Contains(headers, key) {
				headers = append(headers, key)
			}
		}
	}

	table := [][]string{slices.Clone(headers)}
	for _, record := range records {
		row := make([]string, len(headers))
		for index, header := range headers {
			position := slices.Index(record.keys, header)
			if position < 0 {
				continue
			}
			switch value := record.values[position]; value.kind {
			case jsonNull:
			case jsonString:
				row[index] = value.text
			case jsonBool:
				row[index] = yesNo(value.flag)
			default:
				row[index] = compactJSON(value)
			}
		}
		table = append(table, row)
	}

	return table, nil
}

func decodeJSON(decoder *jsontext.Decoder, depth int) (jsonValue, error) {
	token, err := decoder.ReadToken()
	if err != nil {
		return jsonValue{}, err
	}

	switch token.Kind() {
	case 'n':
		return jsonValue{kind: jsonNull}, nil
	case 't', 'f':
		return jsonValue{kind: jsonBool, flag: token.Kind() == 't'}, nil
	case '"':
		return jsonValue{kind: jsonString, text: token.String()}, nil
	case '0':
		return jsonNumber(token.String())
	case '[':
		if depth+1 >= jsonDepthLimit {
			return jsonValue{}, errors.New("recursion limit exceeded")
		}
		value := jsonValue{kind: jsonArray}
		for decoder.PeekKind() != ']' {
			item, err := decodeJSON(decoder, depth+1)
			if err != nil {
				return jsonValue{}, err
			}
			value.items = append(value.items, item)
		}
		_, err := decoder.ReadToken()
		return value, err
	case '{':
		if depth+1 >= jsonDepthLimit {
			return jsonValue{}, errors.New("recursion limit exceeded")
		}
		value := jsonValue{kind: jsonObject}
		for decoder.PeekKind() != '}' {
			token, err := decoder.ReadToken()
			if err != nil {
				return jsonValue{}, err
			}
			name := token.String()
			item, err := decodeJSON(decoder, depth+1)
			if err != nil {
				return jsonValue{}, err
			}
			if position := slices.Index(value.keys, name); position >= 0 {
				value.values[position] = item
				continue
			}
			value.keys = append(value.keys, name)
			value.values = append(value.values, item)
		}
		_, err := decoder.ReadToken()
		return value, err
	}

	return jsonValue{}, errors.New("unexpected token")
}

func jsonNumber(literal string) (jsonValue, error) {
	if !strings.ContainsAny(literal, ".eE") {
		if !strings.HasPrefix(literal, "-") {
			if _, err := strconv.ParseUint(literal, 10, 64); err == nil {
				return jsonValue{kind: jsonInteger, text: literal}, nil
			}
		} else if integer, err := strconv.ParseInt(literal, 10, 64); err == nil {
			if integer == 0 {
				return jsonValue{kind: jsonFloat, float: math.Copysign(0, -1)}, nil
			}
			return jsonValue{kind: jsonInteger, text: literal}, nil
		}
	}

	float, err := strconv.ParseFloat(literal, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return jsonValue{}, err
	}
	if math.IsInf(float, 0) {
		return jsonValue{}, errors.New("number out of range")
	}

	return jsonValue{kind: jsonFloat, float: float}, nil
}

func compactJSON(value jsonValue) string {
	var out strings.Builder
	writeCompactJSON(&out, value)

	return out.String()
}

func writeCompactJSON(out *strings.Builder, value jsonValue) {
	switch value.kind {
	case jsonNull:
		out.WriteString("null")
	case jsonBool:
		out.WriteString(strconv.FormatBool(value.flag))
	case jsonInteger:
		out.WriteString(value.text)
	case jsonFloat:
		out.WriteString(jsonFloatText(value.float))
	case jsonString:
		out.WriteString(jsonQuote(value.text))
	case jsonArray:
		out.WriteByte('[')
		for index, item := range value.items {
			if index > 0 {
				out.WriteByte(',')
			}
			writeCompactJSON(out, item)
		}
		out.WriteByte(']')
	case jsonObject:
		out.WriteByte('{')
		for index, key := range value.keys {
			if index > 0 {
				out.WriteByte(',')
			}
			out.WriteString(jsonQuote(key))
			out.WriteByte(':')
			writeCompactJSON(out, value.values[index])
		}
		out.WriteByte('}')
	}
}

func jsonQuote(text string) string {
	const hex = "0123456789abcdef"

	var out strings.Builder
	out.WriteByte('"')
	for index := 0; index < len(text); index++ {
		switch c := text[index]; c {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if c < 0x20 {
				out.WriteString(`\u00`)
				out.WriteByte(hex[c>>4])
				out.WriteByte(hex[c&0xF])
			} else {
				out.WriteByte(c)
			}
		}
	}
	out.WriteByte('"')

	return out.String()
}

func jsonFloatText(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "null"
	}

	sign := ""
	if math.Signbit(value) {
		sign, value = "-", -value
	}

	scientific := strconv.FormatFloat(value, 'e', -1, 64)
	mantissa, exponentText, _ := strings.Cut(scientific, "e")
	exponent, _ := strconv.Atoi(exponentText)
	digits := strings.Replace(mantissa, ".", "", 1)

	if exponent < -5 || exponent > 15 {
		if len(digits) > 1 {
			mantissa = digits[:1] + "." + digits[1:]
		} else {
			mantissa = digits
		}
		if exponent < 0 {
			return fmt.Sprintf("%s%se-%d", sign, mantissa, -exponent)
		}
		return fmt.Sprintf("%s%se+%d", sign, mantissa, exponent)
	}

	switch {
	case len(digits)-1 <= exponent:
		return sign + digits + strings.Repeat("0", exponent+1-len(digits)) + ".0"
	case exponent >= 0:
		return sign + digits[:exponent+1] + "." + digits[exponent+1:]
	default:
		return sign + "0." + strings.Repeat("0", -exponent-1) + digits
	}
}

func floatText(value float64) string {
	switch {
	case math.IsNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "inf"
	case math.IsInf(value, -1):
		return "-inf"
	}

	return strconv.FormatFloat(value, 'f', -1, 64)
}

func Write(format Format, table Table) ([]byte, error) {
	switch format.normalized() {
	case FormatJSON:
		return writeJSON(table), nil
	case FormatXLSX:
		return writeXLSX(table)
	}

	return writeCSV(table), nil
}

func writeCSV(table Table) []byte {
	var out bytes.Buffer
	writeLine := func(fields []string) {
		for index, field := range fields {
			if index > 0 {
				out.WriteByte(',')
			}
			if strings.ContainsAny(field, ",\"\r\n") {
				out.WriteByte('"')
				out.WriteString(strings.ReplaceAll(field, `"`, `""`))
				out.WriteByte('"')
			} else {
				out.WriteString(field)
			}
		}
		out.WriteByte('\n')
	}

	writeLine(table.Headers)
	for _, row := range table.Rows {
		fields := make([]string, len(row))
		for index, value := range row {
			fields[index] = plain(value)
		}
		writeLine(fields)
	}

	return out.Bytes()
}

func writeJSON(table Table) []byte {
	if len(table.Rows) == 0 {
		return []byte("[]")
	}

	var out strings.Builder
	out.WriteString("[\n")
	for rowIndex, row := range table.Rows {
		var keys []string
		var values []any
		for index, header := range table.Headers {
			if index >= len(row) {
				break
			}
			if position := slices.Index(keys, header); position >= 0 {
				values[position] = row[index]
				continue
			}
			keys = append(keys, header)
			values = append(values, row[index])
		}

		if len(keys) == 0 {
			out.WriteString("  {}")
		} else {
			out.WriteString("  {\n")
			for index, key := range keys {
				out.WriteString("    ")
				out.WriteString(jsonQuote(key))
				out.WriteString(": ")
				out.WriteString(jsonCell(values[index]))
				if index < len(keys)-1 {
					out.WriteByte(',')
				}
				out.WriteByte('\n')
			}
			out.WriteString("  }")
		}
		if rowIndex < len(table.Rows)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	out.WriteString("]")

	return []byte(out.String())
}

func jsonCell(value any) string {
	switch value := value.(type) {
	case nil:
		return "null"
	case string:
		return jsonQuote(value)
	case bool:
		return strconv.FormatBool(value)
	case float64:
		return jsonFloatText(value)
	case int:
		return strconv.Itoa(value)
	case int32:
		return strconv.FormatInt(int64(value), 10)
	case int64:
		return strconv.FormatInt(value, 10)
	}

	return jsonQuote(fmt.Sprint(value))
}

func plain(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case string:
		return value
	case bool:
		return yesNo(value)
	}

	return jsonCell(value)
}

func yesNo(flag bool) string {
	if flag {
		return "yes"
	}

	return "no"
}

func numberCell(value any) (float64, bool) {
	switch value := value.(type) {
	case float64:
		return value, true
	case int:
		return float64(value), true
	case int32:
		return float64(value), true
	case int64:
		return float64(value), true
	}

	return 0, false
}

func writeXLSX(table Table) ([]byte, error) {
	var sharedTexts []string
	index := map[string]int{}
	shared := func(text string) int {
		if position, ok := index[text]; ok {
			return position
		}
		index[text] = len(sharedTexts)
		sharedTexts = append(sharedTexts, text)
		return index[text]
	}

	widths := map[int]int{}
	fit := func(column, pixels int) {
		if pixels > 0 {
			pixels = min(pixels+7, maxAutofitPixels)
			widths[column] = max(widths[column], pixels)
		}
	}

	var sheetData strings.Builder
	lastColumn := len(table.Headers) - 1
	writeRow := func(line int, cells func(*strings.Builder)) {
		fmt.Fprintf(&sheetData, `<row r="%d">`, line)
		cells(&sheetData)
		sheetData.WriteString(`</row>`)
	}

	writeRow(1, func(out *strings.Builder) {
		for column, header := range table.Headers {
			fmt.Fprintf(out, `<c r="%s1" s="1" t="s"><v>%d</v></c>`, columnName(column), shared(header))
			fit(column, textPixels(header))
		}
	})
	for rowIndex, row := range table.Rows {
		line := rowIndex + 2
		lastColumn = max(lastColumn, len(row)-1)
		writeRow(line, func(out *strings.Builder) {
			for column, value := range row {
				reference := fmt.Sprintf("%s%d", columnName(column), line)
				if number, ok := numberCell(value); ok {
					fmt.Fprintf(out, `<c r="%s"><v>%s</v></c>`, reference, floatText(number))
					fit(column, 7*len(floatText(number)))
					continue
				}
				if value == nil {
					continue
				}
				text := plain(value)
				fmt.Fprintf(out, `<c r="%s" t="s"><v>%d</v></c>`, reference, shared(text))
				fit(column, textPixels(text))
			}
		})
	}

	var cols strings.Builder
	for _, column := range slices.Sorted(maps.Keys(widths)) {
		width := float64(widths[column]*256/7) / 256
		fmt.Fprintf(&cols, `<col min="%d" max="%d" width="%s" bestFit="1" customWidth="1"/>`,
			column+1, column+1, strconv.FormatFloat(width, 'f', -1, 64))
	}

	dimension := "A1"
	if lastColumn >= 0 {
		dimension = fmt.Sprintf("A1:%s%d", columnName(lastColumn), len(table.Rows)+1)
	}

	var sheet strings.Builder
	sheet.WriteString(xmlHeader)
	sheet.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`)
	fmt.Fprintf(&sheet, `<dimension ref="%s"/>`, dimension)
	sheet.WriteString(`<sheetViews><sheetView tabSelected="1" workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/><selection pane="bottomLeft"/></sheetView></sheetViews>`)
	sheet.WriteString(`<sheetFormatPr defaultRowHeight="15"/>`)
	if cols.Len() > 0 {
		sheet.WriteString("<cols>" + cols.String() + "</cols>")
	}
	sheet.WriteString("<sheetData>" + sheetData.String() + "</sheetData>")
	sheet.WriteString(`<pageMargins left="0.7" right="0.7" top="0.75" bottom="0.75" header="0.3" footer="0.3"/></worksheet>`)

	var sst strings.Builder
	sst.WriteString(xmlHeader)
	fmt.Fprintf(&sst, `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="%d" uniqueCount="%d">`, len(sharedTexts), len(sharedTexts))
	for _, text := range sharedTexts {
		escaped := xlsxEscape(text)
		if text != strings.TrimSpace(text) {
			sst.WriteString(`<si><t xml:space="preserve">` + escaped + `</t></si>`)
		} else {
			sst.WriteString(`<si><t>` + escaped + `</t></si>`)
		}
	}
	sst.WriteString(`</sst>`)

	parts := []struct{ name, body string }{
		{"[Content_Types].xml", xmlHeader + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/><Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/></Types>`},
		{"_rels/.rels", xmlHeader + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", xmlHeader + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><bookViews><workbookView/></bookViews><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", xmlHeader + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/><Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/></Relationships>`},
		{"xl/styles.xml", xmlHeader + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><fonts count="2"><font><sz val="11"/><name val="Calibri"/><family val="2"/></font><font><b/><sz val="11"/><name val="Calibri"/><family val="2"/></font></fonts><fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills><borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/></cellXfs><cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`},
		{"xl/sharedStrings.xml", sst.String()},
		{"xl/worksheets/sheet1.xml", sheet.String()},
	}

	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	for _, part := range parts {
		writer, err := archive.Create(part.name)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(writer, part.body); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}

	return out.Bytes(), nil
}

const (
	xmlHeader        = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	maxAutofitPixels = 1790
)

func columnName(column int) string {
	name := ""
	for column++; column > 0; column = (column - 1) / 26 {
		name = string(rune('A'+(column-1)%26)) + name
	}

	return name
}

func xlsxEscape(text string) string {
	var out strings.Builder
	for index, r := range text {
		switch {
		case r == '&':
			out.WriteString("&amp;")
		case r == '<':
			out.WriteString("&lt;")
		case r == '>':
			out.WriteString("&gt;")
		case r == '_' && xmlEscapeAt(text, index):
			out.WriteString("_x005F_")
		case r < 0x20 && r != '\t' && r != '\n' && r != '\r', r == 0xFFFE, r == 0xFFFF:
			fmt.Fprintf(&out, "_x%04X_", r)
		default:
			out.WriteRune(r)
		}
	}

	return out.String()
}

func textPixels(text string) int {
	widest := 0
	for _, line := range splitLines(text) {
		widest = max(widest, linePixels(line))
	}

	return widest
}

func splitLines(text string) []string {
	var lines []string
	for text != "" {
		line, rest, found := strings.Cut(text, "\n")
		if found {
			line = strings.TrimSuffix(line, "\r")
		}
		lines = append(lines, line)
		text = rest
	}

	return lines
}

func linePixels(text string) int {
	if utf8.RuneCountInString(text) > 233 {
		return maxAutofitPixels
	}

	length := 0
	for _, r := range text {
		switch {
		case strings.ContainsRune(" '", r):
			length += 3
		case strings.ContainsRune(",.:;I`ijl", r):
			length += 4
		case strings.ContainsRune("!()-J[]frt{}", r):
			length += 5
		case strings.ContainsRune(`"/L\csz`, r):
			length += 6
		case strings.ContainsRune("#$*+0123456789<=>?EFSTYZ^_agkvxy|~", r):
			length += 7
		case strings.ContainsRune("BCKPRXbdehnopqu", r):
			length += 8
		case strings.ContainsRune("ADGHUV", r):
			length += 9
		case strings.ContainsRune("&NOQ", r):
			length += 10
		case strings.ContainsRune("%w", r):
			length += 11
		case strings.ContainsRune("Mm", r):
			length += 12
		case strings.ContainsRune("@W", r):
			length += 13
		default:
			length += 8
		}
	}

	return min(length, maxAutofitPixels)
}

func asciiLower(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, text)
}

type cellKind int

const (
	cellEmpty cellKind = iota
	cellString
	cellFloat
	cellInt
	cellBool
	cellDateTime
	cellError
)

type workbookCell struct {
	row, column uint32
	kind        cellKind
	text        string
	number      float64
	integer     int64
	flag        bool
	is1904      bool
}

func (c workbookCell) display() string {
	switch c.kind {
	case cellInt:
		return strconv.FormatInt(c.integer, 10)
	case cellFloat:
		if c.number-math.Trunc(c.number) == 0 && math.Abs(c.number) < 1e15 {
			return strconv.FormatFloat(c.number, 'f', 0, 64)
		}
		return floatText(c.number)
	case cellString:
		return c.text
	case cellBool:
		return yesNo(c.flag)
	case cellDateTime:
		year, month, day, hour, minute := excelDateTime(c.number, c.is1904)
		if hour == 0 && minute == 0 {
			return fmt.Sprintf("%04d-%02d-%02d", year, month, day)
		}
		return fmt.Sprintf("%04d-%02d-%02d %02d:%02d", year, month, day, hour, minute)
	}

	return ""
}

type cellFormat int

const (
	formatOther cellFormat = iota
	formatDateTime
	formatTimeDelta
)

func formatAt(formats []cellFormat, index int) cellFormat {
	if index >= 0 && index < len(formats) {
		return formats[index]
	}

	return formatOther
}

func floatCell(value float64, format cellFormat, is1904 bool) workbookCell {
	if format == formatOther {
		return workbookCell{kind: cellFloat, number: value}
	}

	return workbookCell{kind: cellDateTime, number: value, is1904: is1904}
}

func integerCell(value int64, format cellFormat, is1904 bool) workbookCell {
	if format == formatOther {
		return workbookCell{kind: cellInt, integer: value}
	}

	return floatCell(float64(value), format, is1904)
}

func detectNumberFormat(format string) cellFormat {
	escaped, quoted, ap, hms := false, false, false, false
	brackets := 0
	previous := ' '
	for _, s := range format {
		switch {
		case escaped:
			escaped = false
		case quoted && s == '"':
			quoted = false
		case quoted:
		case s == '_' || s == '\\' || s == '*':
			escaped = true
		case s == '"':
			quoted = true
		case s == ';':
			return formatOther
		case s == '[':
			brackets = (brackets + 1) % 256
		case s == ']' && brackets == 1 && hms:
			return formatTimeDelta
		case s == ']':
			brackets = max(brackets-1, 0)
		case (s == 'a' || s == 'A') && !ap && brackets == 0:
			ap = true
		case strings.ContainsRune("pm/PM", s) && ap && brackets == 0:
			return formatDateTime
		case strings.ContainsRune("dmhysDMHYS", s) && !ap && brackets == 0:
			return formatDateTime
		default:
			if !hms || asciiLower(string(s)) != asciiLower(string(previous)) {
				hms = previous == '[' && strings.ContainsRune("mhsMHS", s)
			}
		}
		previous = s
	}

	return formatOther
}

func builtinFormatByID(id string) cellFormat {
	switch id {
	case "14", "15", "16", "17", "18", "19", "20", "21", "22", "45", "47",
		"27", "28", "29", "30", "31", "32", "33", "34", "35", "36",
		"50", "51", "52", "53", "54", "55", "56", "57", "58":
		return formatDateTime
	case "46":
		return formatTimeDelta
	}

	return formatOther
}

func builtinFormatByCode(code uint16) cellFormat {
	switch {
	case code >= 14 && code <= 22, code >= 27 && code <= 36, code == 45, code == 47, code >= 50 && code <= 58:
		return formatDateTime
	case code == 46:
		return formatTimeDelta
	}

	return formatOther
}

func saturatingUint(value float64) uint64 {
	switch {
	case math.IsNaN(value) || value <= 0:
		return 0
	case value >= math.MaxUint64:
		return math.MaxUint64
	}

	return uint64(value)
}

func excelDateTime(serial float64, is1904 bool) (year, month, day, hour, minute uint64) {
	const (
		yearDays    = 365
		yearDays4   = yearDays*4 + 1
		yearDays100 = yearDays*100 + 25
		yearDays400 = yearDays*400 + 97
		daySeconds  = 24 * 60 * 60
	)
	months := [12]uint64{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

	days := saturatingUint(math.Floor(serial))
	if is1904 {
		days = min(days, 2_957_003) + 111_033
	} else if days = min(days, 2_958_465); days > yearDays {
		days += 109_571
	} else {
		days += 109_572
	}

	blocks400 := days / yearDays400
	days %= yearDays400

	var blocks100 uint64
	if days < yearDays100 {
		blocks100 = days / yearDays100
		days %= yearDays100
	} else {
		blocks100 = 1 + (days-yearDays100)/(yearDays100-1)
		days = (days - yearDays100) % (yearDays100 - 1)
	}

	var blocks4 uint64
	nonLeapBlock := false
	switch {
	case blocks100 == 0:
		blocks4 = days / yearDays4
		days %= yearDays4
	case days < yearDays4:
		blocks4 = days / (yearDays4 - 1)
		days %= yearDays4 - 1
		nonLeapBlock = true
	default:
		blocks4 = 1 + (days-(yearDays4-1))/yearDays4
		days = (days - (yearDays4 - 1)) % yearDays4
	}

	var blocks1 uint64
	switch {
	case nonLeapBlock:
		blocks1 = days / yearDays
		days %= yearDays
	case days < yearDays+1:
		blocks1 = days / (yearDays + 1)
		days %= yearDays + 1
	default:
		blocks1 = 1 + (days-(yearDays+1))/yearDays
		days = (days - (yearDays + 1)) % yearDays
	}

	year = 1600 + blocks400*400 + blocks100*100 + blocks4*4 + blocks1
	days++

	if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
		months[1] = 29
	}
	if !is1904 && year == 1900 {
		months[1] = 29
		if math.Trunc(serial) == 366 {
			days++
		}
	}

	month = 1
	for _, monthDays := range months {
		if days <= monthDays {
			break
		}
		days -= monthDays
		month++
	}
	day = days

	fraction := serial - math.Trunc(serial)
	seconds := fraction * daySeconds
	milli := saturatingUint(math.Round((seconds - math.Trunc(seconds)) * 1000))
	elapsed := saturatingUint(seconds)
	if milli == 1000 {
		elapsed++
	}
	if elapsed == daySeconds {
		return excelDateTime(math.Floor(serial)+1, is1904)
	}

	hour = elapsed / 3600
	minute = (elapsed - hour*3600) / 60

	return year % 65536, month, day, hour, minute
}

const (
	maxCells          = 100_000_000
	maxSheetRows      = 1_048_576
	maxSheetColumns   = 16_384
	unicodeEscapeSize = 7
)

func readWorkbook(data []byte) ([][]string, error) {
	unreadable := errors.New("The spreadsheet could not be read. Save it as .xlsx and try again.")

	cells, found, err := openFirstSheet(data)
	if err != nil {
		return nil, unreadable
	}
	if !found {
		return nil, errors.New("The spreadsheet has no sheets.")
	}

	rows, err := gridRows(cells)
	if err != nil {
		return nil, unreadable
	}

	return rows, nil
}

func openFirstSheet(data []byte) ([]workbookCell, bool, error) {
	if sheets, err := openXLS(data); err == nil {
		return lastSheetNamedFirst(sheets)
	}
	if book, err := openXLSX(data); err == nil {
		return book.firstSheet()
	}
	if sheets, err := openODS(data); err == nil {
		return lastSheetNamedFirst(sheets)
	}

	return nil, false, errors.New("cannot detect the file format")
}

type namedSheet struct {
	name  string
	cells []workbookCell
}

func lastSheetNamedFirst(sheets []namedSheet) ([]workbookCell, bool, error) {
	if len(sheets) == 0 {
		return nil, false, nil
	}

	var cells []workbookCell
	for _, sheet := range sheets {
		if sheet.name == sheets[0].name {
			cells = sheet.cells
		}
	}

	return cells, true, nil
}

func gridRows(cells []workbookCell) ([][]string, error) {
	if len(cells) == 0 {
		return nil, nil
	}

	top, left, bottom, right := cells[0].row, cells[0].column, cells[0].row, cells[0].column
	for _, cell := range cells {
		top, bottom = min(top, cell.row), max(bottom, cell.row)
		left, right = min(left, cell.column), max(right, cell.column)
	}
	if (uint64(bottom-top)+1)*(uint64(right-left)+1) > maxCells {
		return nil, errors.New("the sheet has too many cells")
	}

	width := int(right-left) + 1
	byRow := map[uint32][]string{}
	for _, cell := range cells {
		row, ok := byRow[cell.row]
		if !ok {
			row = make([]string, width)
			byRow[cell.row] = row
		}
		row[cell.column-left] = cell.display()
	}

	lines := make([]uint32, 0, len(byRow))
	for line := range byRow {
		lines = append(lines, line)
	}
	slices.Sort(lines)

	rows := make([][]string, len(lines))
	for index, line := range lines {
		rows[index] = byRow[line]
	}

	return rows, nil
}

func recoverInto(err *error) {
	if recovered := recover(); recovered != nil {
		*err = fmt.Errorf("malformed file: %v", recovered)
	}
}

func newXMLDecoder(input io.Reader) *xml.Decoder {
	decoder := xml.NewDecoder(input)
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) {
		return input, nil
	}

	return decoder
}

func qualifiedName(name xml.Name) string {
	if name.Space == "" {
		return name.Local
	}

	return name.Space + ":" + name.Local
}

func attribute(element xml.StartElement, key string) (string, bool) {
	for _, attr := range element.Attr {
		if qualifiedName(attr.Name) == key {
			return attr.Value, true
		}
	}

	return "", false
}

func skipElement(decoder *xml.Decoder) error {
	depth := 0
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return err
		}
		switch token.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			if depth == 0 {
				return nil
			}
			depth--
		}
	}
}

func elementText(decoder *xml.Decoder, name xml.Name) (string, error) {
	var text strings.Builder
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return "", err
		}
		switch token := token.(type) {
		case xml.CharData:
			text.Write(token)
		case xml.EndElement:
			if token.Name == name {
				return text.String(), nil
			}
		}
	}
}

func unescapeXML(text string) string {
	if !strings.Contains(text, "_x") {
		return text
	}

	var out strings.Builder
	for index := 0; index < len(text); {
		unit, ok := xmlEscape(text, index)
		if !ok {
			out.WriteByte(text[index])
			index++
			continue
		}
		index += unicodeEscapeSize
		switch {
		case unit >= 0xD800 && unit <= 0xDBFF:
			if low, ok := xmlEscape(text, index); ok && low >= 0xDC00 && low <= 0xDFFF {
				out.WriteRune(0x10000 + (rune(unit)-0xD800)<<10 + (rune(low) - 0xDC00))
				index += unicodeEscapeSize
			} else {
				out.WriteRune(utf8.RuneError)
			}
		case unit >= 0xDC00 && unit <= 0xDFFF:
			out.WriteRune(utf8.RuneError)
		default:
			out.WriteRune(rune(unit))
		}
	}

	return out.String()
}

func xmlEscapeAt(text string, index int) bool {
	_, ok := xmlEscape(text, index)

	return ok
}

func xmlEscape(text string, index int) (uint16, bool) {
	if index+unicodeEscapeSize > len(text) {
		return 0, false
	}
	candidate := text[index : index+unicodeEscapeSize]
	if candidate[0] != '_' || candidate[1] != 'x' || candidate[6] != '_' {
		return 0, false
	}
	for _, digit := range candidate[2:6] {
		if !strings.ContainsRune("0123456789abcdefABCDEF", digit) {
			return 0, false
		}
	}
	unit, err := strconv.ParseUint(candidate[2:6], 16, 16)

	return uint16(unit), err == nil
}

func parseUnsigned(text string) (uint64, bool) {
	value, err := strconv.ParseUint(strings.TrimPrefix(text, "+"), 10, 64)
	if err != nil || strings.HasPrefix(text, "++") || strings.HasPrefix(text, "+-") {
		return 0, false
	}

	return value, true
}

func parseExcelFloat(text string) (float64, bool) {
	if strings.ContainsAny(text, "xXpP_") {
		return 0, false
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}

	return value, true
}

type xlsxBook struct {
	parts        map[string]*zip.File
	xlPath       string
	workbookName string
	strings      []string
	formats      []cellFormat
	is1904       bool
	sheets       []namedPath
}

type namedPath struct {
	name, path string
}

type relationship struct {
	target, kind string
}

func openXLSX(data []byte) (book *xlsxBook, err error) {
	defer recoverInto(&err)

	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}

	book = &xlsxBook{parts: map[string]*zip.File{}, xlPath: "xl/", workbookName: "workbook.xml"}
	for _, file := range archive.File {
		book.parts[normalizeZipPath(file.Name)] = file
	}

	if err := book.readPackageRelationships(); err != nil {
		return nil, err
	}
	if err := book.readSharedStrings(); err != nil {
		return nil, err
	}
	if err := book.readStyles(); err != nil {
		return nil, err
	}
	relationships, err := book.readRelationships()
	if err != nil {
		return nil, err
	}
	if err := book.readWorkbook(relationships); err != nil {
		return nil, err
	}

	return book, nil
}

func normalizeZipPath(path string) string {
	normalized := []byte(path)
	for index, b := range normalized {
		switch {
		case b == '\\':
			normalized[index] = '/'
		case b >= 'A' && b <= 'Z':
			normalized[index] = b + ('a' - 'A')
		}
	}

	return string(normalized)
}

func (b *xlsxBook) part(path string) (*xml.Decoder, func(), bool, error) {
	file, ok := b.parts[normalizeZipPath(path)]
	if !ok {
		return nil, nil, false, nil
	}
	reader, err := file.Open()
	if err != nil {
		return nil, nil, true, err
	}

	return newXMLDecoder(reader), func() { reader.Close() }, true, nil
}

func (b *xlsxBook) readPackageRelationships() error {
	decoder, done, ok, err := b.part("_rels/.rels")
	if !ok {
		return errors.New("_rels/.rels is missing")
	}
	if err != nil {
		return err
	}
	defer done()

	for {
		token, err := decoder.RawToken()
		if err != nil {
			return err
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "Relationships" {
			break
		}
	}

	target, found := "", false
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return err
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "Relationship" {
			kind, _ := attribute(start, "Type")
			if value, ok := attribute(start, "Target"); ok && strings.HasSuffix(kind, "/relationships/officeDocument") {
				target, found = value, true
			}
		}
		if end, ok := token.(xml.EndElement); ok && end.Name.Local == "Relationships" {
			break
		}
	}
	if !found {
		return errors.New("the workbook relationship is missing")
	}

	directory, name := "", target
	if slash := strings.LastIndexByte(target, '/'); slash >= 0 {
		directory, name = target[:slash+1], target[slash+1:]
	}
	b.xlPath = strings.TrimPrefix(directory, "/")
	if name != "" {
		b.workbookName = name
	}

	return nil
}

func (b *xlsxBook) readSharedStrings() error {
	decoder, done, ok, err := b.part(b.xlPath + "sharedStrings.xml")
	if !ok {
		return nil
	}
	if err != nil {
		return err
	}
	defer done()

	for {
		token, err := decoder.RawToken()
		if err != nil {
			return err
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "sst" {
			break
		}
	}

	for {
		token, err := decoder.RawToken()
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if token.Name.Local == "si" {
				text, err := readRichString(decoder, token.Name)
				if err != nil {
					return err
				}
				b.strings = append(b.strings, text)
			}
		case xml.EndElement:
			if token.Name.Local == "sst" {
				return nil
			}
		}
	}
}

func readRichString(decoder *xml.Decoder, closing xml.Name) (string, error) {
	var rich *string
	phonetic := false
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return "", err
		}
		switch token := token.(type) {
		case xml.StartElement:
			switch {
			case token.Name.Local == "r" && rich == nil:
				rich = new(string)
			case token.Name.Local == "rPh":
				phonetic = true
			case token.Name.Local == "t" && !phonetic:
				space, _ := attribute(token, "xml:space")
				value, err := elementText(decoder, token.Name)
				if err != nil {
					return "", err
				}
				if space != "preserve" {
					value = strings.Trim(value, " \t\r\n")
				}
				value = unescapeXML(value)
				if rich != nil {
					*rich += value
				} else {
					rich = &value
				}
			}
		case xml.EndElement:
			if token.Name == closing {
				if rich == nil {
					return "", nil
				}
				return *rich, nil
			}
			if token.Name.Local == "rPh" {
				phonetic = false
			}
		}
	}
}

func (b *xlsxBook) readStyles() error {
	decoder, done, ok, err := b.part(b.xlPath + "styles.xml")
	if !ok {
		return nil
	}
	if err != nil {
		return err
	}
	defer done()

	numberFormats := map[string]string{}
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			switch token.Name.Local {
			case "numFmts":
				if err := readNumberFormats(decoder, numberFormats); err != nil {
					return err
				}
			case "cellXfs":
				if err := b.readCellFormats(decoder, numberFormats); err != nil {
					return err
				}
			}
		case xml.EndElement:
			if token.Name.Local == "styleSheet" {
				return nil
			}
		}
	}
}

func readNumberFormats(decoder *xml.Decoder, formats map[string]string) error {
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if token.Name.Local == "numFmt" {
				id, hasID := attribute(token, "numFmtId")
				code, hasCode := attribute(token, "formatCode")
				if hasID && hasCode {
					formats[id] = code
				}
			}
		case xml.EndElement:
			if token.Name.Local == "numFmts" {
				return nil
			}
		}
	}
}

func (b *xlsxBook) readCellFormats(decoder *xml.Decoder, numberFormats map[string]string) error {
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if token.Name.Local != "xf" {
				continue
			}
			format := formatOther
			if id, ok := attribute(token, "numFmtId"); ok {
				if code, custom := numberFormats[id]; custom {
					format = detectNumberFormat(code)
				} else {
					format = builtinFormatByID(id)
				}
			}
			b.formats = append(b.formats, format)
			for {
				token, err := decoder.RawToken()
				if err != nil {
					return err
				}
				if end, ok := token.(xml.EndElement); ok && end.Name.Local == "xf" {
					break
				}
			}
		case xml.EndElement:
			if token.Name.Local == "cellXfs" {
				return nil
			}
		}
	}
}

func (b *xlsxBook) readRelationships() (map[string]relationship, error) {
	path := b.xlPath + "_rels/" + b.workbookName + ".rels"
	decoder, done, ok, err := b.part(path)
	if !ok {
		return nil, errors.New(path + " is missing")
	}
	if err != nil {
		return nil, err
	}
	defer done()

	relationships := map[string]relationship{}
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return nil, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if token.Name.Local == "Relationship" {
				if id, ok := attribute(token, "Id"); ok {
					target, _ := attribute(token, "Target")
					kind, _ := attribute(token, "Type")
					relationships[id] = relationship{target: target, kind: kind}
				}
			}
		case xml.EndElement:
			if token.Name.Local == "Relationships" {
				return relationships, nil
			}
		}
	}
}

func (b *xlsxBook) readWorkbook(relationships map[string]relationship) error {
	decoder, done, ok, err := b.part(b.xlPath + b.workbookName)
	if !ok {
		return nil
	}
	if err != nil {
		return err
	}
	defer done()

	for {
		token, err := decoder.RawToken()
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			switch token.Name.Local {
			case "sheet":
				if err := b.addSheet(token, relationships); err != nil {
					return err
				}
			case "workbookPr":
				if value, ok := attribute(token, "date1904"); ok {
					b.is1904 = value == "1" || value == "true"
				}
			case "definedName":
				if _, ok := attribute(token, "name"); ok {
					if _, err := elementText(decoder, token.Name); err != nil {
						return err
					}
				}
			}
		case xml.EndElement:
			if token.Name.Local == "workbook" {
				return nil
			}
		}
	}
}

func (b *xlsxBook) addSheet(element xml.StartElement, relationships map[string]relationship) error {
	name, id := "", ""
	for _, attr := range element.Attr {
		switch {
		case qualifiedName(attr.Name) == "name":
			name = attr.Value
		case qualifiedName(attr.Name) == "state":
			if !slices.Contains([]string{"visible", "hidden", "veryHidden"}, attr.Value) {
				return errors.New("unrecognized sheet state")
			}
		case attr.Name.Local == "id":
			id = attr.Value
		}
	}

	related, ok := relationships[id]
	if !ok {
		return errors.New("the sheet relationship is missing")
	}

	path := b.xlPath + related.target
	if absolute, ok := strings.CutPrefix(related.target, "/"); ok {
		path = absolute
	}

	kind := related.kind[strings.LastIndexByte(related.kind, '/')+1:]
	if !slices.Contains([]string{"worksheet", "chartsheet", "dialogsheet", "xlMacrosheet", "xlIntlMacrosheet"}, kind) {
		return errors.New("unrecognized sheet type")
	}

	b.sheets = append(b.sheets, namedPath{name: name, path: path})

	return nil
}

func (b *xlsxBook) firstSheet() (cells []workbookCell, found bool, err error) {
	defer recoverInto(&err)

	if len(b.sheets) == 0 {
		return nil, false, nil
	}

	decoder, done, ok, err := b.part(b.sheets[0].path)
	if !ok {
		return nil, true, errors.New("the worksheet is missing")
	}
	if err != nil {
		return nil, true, err
	}
	defer done()

	cells, err = b.readSheet(decoder)

	return cells, true, err
}

func (b *xlsxBook) readSheet(decoder *xml.Decoder) ([]workbookCell, error) {
	sawElement := false
	for inHeader := true; inHeader; {
		token, err := decoder.RawToken()
		if err == io.EOF && sawElement {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "dimension":
			reference, ok := attribute(start, "ref")
			if !ok {
				return nil, errors.New("the dimension has no reference")
			}
			if err := checkDimension(reference); err != nil {
				return nil, err
			}
		case "sheetData":
			inHeader = false
		default:
			sawElement = true
		}
	}

	var cells []workbookCell
	var row, column uint32
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return nil, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			switch token.Name.Local {
			case "row":
				if reference, ok := attribute(token, "r"); ok {
					line, _, err := parseReference(reference)
					if err != nil {
						return nil, err
					}
					row = line
				}
			case "c":
				position := [2]uint32{row, column}
				if reference, ok := attribute(token, "r"); ok {
					line, place, err := parseReference(reference)
					if err != nil {
						return nil, err
					}
					if place < 0 {
						return nil, errors.New("the cell reference has no column")
					}
					column = uint32(place)
					position = [2]uint32{line, column}
				}
				style, hasStyle := attribute(token, "s")
				kind, hasKind := attribute(token, "t")
				value, err := b.readCell(decoder, style, hasStyle, kind, hasKind)
				if err != nil {
					return nil, err
				}
				column++
				if value.kind != cellEmpty {
					value.row, value.column = position[0], position[1]
					cells = append(cells, value)
				}
			}
		case xml.EndElement:
			switch token.Name.Local {
			case "row":
				row++
				column = 0
			case "sheetData":
				return cells, nil
			}
		}
	}
}

func checkDimension(reference string) error {
	parts := strings.Split(reference, ":")
	if len(parts) > 2 {
		return errors.New("the dimension has too many parts")
	}
	for _, part := range parts {
		if _, column, err := parseReference(part); err != nil || column < 0 {
			return errors.New("the dimension is invalid")
		}
	}

	return nil
}

func parseReference(reference string) (uint32, int, error) {
	invalid := errors.New("invalid cell reference")

	var column, row uint32
	index := 0
	for ; index < len(reference); index++ {
		c := reference[index]
		if c >= '0' && c <= '9' {
			row = uint32(c - '0')
			index++
			break
		}
		switch {
		case c >= 'A' && c <= 'Z':
			column = column*26 + uint32(c-'A') + 1
		case c >= 'a' && c <= 'z':
			column = column*26 + uint32(c-'a') + 1
		default:
			return 0, 0, invalid
		}
		if column > maxSheetColumns {
			return 0, 0, invalid
		}
	}

	for ; index < len(reference); index++ {
		c := reference[index]
		if c < '0' || c > '9' {
			return 0, 0, invalid
		}
		row = row*10 + uint32(c-'0')
		if row > maxSheetRows {
			return 0, 0, invalid
		}
	}

	if row == 0 {
		return 0, 0, invalid
	}

	return row - 1, int(column) - 1, nil
}

func (b *xlsxBook) readCell(decoder *xml.Decoder, style string, hasStyle bool, kind string, hasKind bool) (workbookCell, error) {
	value := workbookCell{}
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return value, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			value, err = b.readValue(decoder, token, style, hasStyle, kind, hasKind)
			if err != nil {
				return value, err
			}
		case xml.EndElement:
			if token.Name.Local == "c" {
				return value, nil
			}
		}
	}
}

func (b *xlsxBook) readValue(decoder *xml.Decoder, element xml.StartElement, style string, hasStyle bool, kind string, hasKind bool) (workbookCell, error) {
	inline := hasKind && (kind == "inlineStr" || kind == "is")

	switch element.Name.Local {
	case "is":
		text, err := readRichString(decoder, element.Name)
		return workbookCell{kind: cellString, text: text}, err
	case "v":
		if inline {
			return workbookCell{}, skipElement(decoder)
		}
		if !hasKind || kind == "n" || kind == "s" || kind == "b" {
			token, err := decoder.RawToken()
			if err != nil {
				return workbookCell{}, err
			}
			if end, ok := token.(xml.EndElement); ok && end.Name == element.Name {
				return workbookCell{}, nil
			}
			value := workbookCell{}
			if text, ok := token.(xml.CharData); ok {
				if value, err = b.cellValue(string(text), style, hasStyle, kind, hasKind); err != nil {
					return value, err
				}
			}
			if _, isStart := token.(xml.StartElement); isStart {
				if err := skipElement(decoder); err != nil {
					return value, err
				}
			}
			return value, skipElement(decoder)
		}
		text, err := elementText(decoder, element.Name)
		if err != nil {
			return workbookCell{}, err
		}
		return b.cellValue(text, style, hasStyle, kind, hasKind)
	case "f":
		return workbookCell{}, skipElement(decoder)
	}

	return workbookCell{}, errors.New("unexpected cell element " + element.Name.Local)
}

func (b *xlsxBook) cellValue(text, style string, hasStyle bool, kind string, hasKind bool) (workbookCell, error) {
	format := formatOther
	if hasStyle {
		id, err := strconv.ParseUint(style, 10, 64)
		if err != nil {
			id = 0
		}
		format = formatAt(b.formats, int(min(id, math.MaxInt32)))
	}

	switch {
	case hasKind && kind == "s":
		if text == "" {
			return workbookCell{}, nil
		}
		id, err := strconv.ParseUint(text, 10, 64)
		if err != nil {
			id = 0
		}
		if id >= uint64(len(b.strings)) {
			return workbookCell{}, errors.New("the shared string is missing")
		}
		return workbookCell{kind: cellString, text: b.strings[id]}, nil
	case hasKind && kind == "b":
		switch value := strings.TrimSpace(text); {
		case value == "":
			return workbookCell{}, nil
		case value == "0" || strings.EqualFold(value, "false"):
			return workbookCell{kind: cellBool, flag: false}, nil
		case value == "1" || strings.EqualFold(value, "true"):
			return workbookCell{kind: cellBool, flag: true}, nil
		}
		return workbookCell{}, errors.New("unrecognized boolean cell value")
	case hasKind && kind == "d":
		return workbookCell{kind: cellString, text: text}, nil
	case hasKind && kind == "e":
		return workbookCell{kind: cellError}, nil
	case hasKind && kind == "str":
		return workbookCell{kind: cellString, text: unescapeXML(text)}, nil
	case !hasKind || kind == "n":
		if text == "" {
			return workbookCell{}, nil
		}
		if number, ok := parseExcelFloat(text); ok {
			return floatCell(number, format, b.is1904), nil
		}
		if !hasKind {
			return workbookCell{kind: cellString, text: text}, nil
		}
		return workbookCell{}, errors.New("the number cell is not a number")
	}

	return workbookCell{}, errors.New("unrecognized cell type " + kind)
}

func openODS(data []byte) (sheets []namedSheet, err error) {
	defer recoverInto(&err)

	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}

	entry := func(name string) *zip.File {
		var found *zip.File
		for _, file := range archive.File {
			if file.Name == name {
				found = file
			}
		}
		return found
	}

	mimetype := entry("mimetype")
	if mimetype == nil {
		return nil, errors.New("the mimetype is missing")
	}
	reader, err := mimetype.Open()
	if err != nil {
		return nil, err
	}
	head := make([]byte, 46)
	_, err = io.ReadFull(reader, head)
	reader.Close()
	if err != nil || string(head) != "application/vnd.oasis.opendocument.spreadsheet" {
		return nil, errors.New("not an OpenDocument spreadsheet")
	}

	if err := checkODSManifest(entry("META-INF/manifest.xml")); err != nil {
		return nil, err
	}

	content := entry("content.xml")
	if content == nil {
		return nil, errors.New("content.xml is missing")
	}
	reader, err = content.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	return readODSContent(newXMLDecoder(reader))
}

func checkODSManifest(manifest *zip.File) error {
	if manifest == nil {
		return errors.New("the manifest is missing")
	}
	reader, err := manifest.Open()
	if err != nil {
		return err
	}
	defer reader.Close()

	decoder := newXMLDecoder(reader)
	for {
		token, err := decoder.RawToken()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		start, ok := token.(xml.StartElement)
		if !ok || qualifiedName(start.Name) != "manifest:file-entry" {
			continue
		}
		for {
			token, err := decoder.RawToken()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if start, ok := token.(xml.StartElement); ok && qualifiedName(start.Name) == "manifest:encryption-data" {
				return errors.New("the spreadsheet is password protected")
			}
		}
	}
}

func readODSContent(decoder *xml.Decoder) ([]namedSheet, error) {
	var sheets []namedSheet
	hasStyle := false
	for {
		token, err := decoder.RawToken()
		if err == io.EOF {
			return sheets, nil
		}
		if err != nil {
			return nil, err
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch qualifiedName(start.Name) {
		case "style:style":
			_, hasStyle = attribute(start, "style:name")
		case "style:table-properties":
			if display, ok := attribute(start, "table:display"); hasStyle && ok && display != "true" && display != "false" {
				return nil, errors.New("invalid table display")
			}
		case "table:table":
			if name, ok := attribute(start, "table:name"); ok {
				cells, err := readODSTable(decoder)
				if err != nil {
					return nil, err
				}
				sheets = append(sheets, namedSheet{name: name, cells: cells})
			}
		case "table:named-expressions":
			if err := readODSNamedExpressions(decoder); err != nil {
				return nil, err
			}
		}
	}
}

func readODSTable(decoder *xml.Decoder) ([]workbookCell, error) {
	var cells []workbookCell
	rows := uint64(0)
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return nil, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if qualifiedName(token.Name) != "table:table-row" {
				continue
			}
			repeats := uint64(1)
			if value, ok := attribute(token, "table:number-rows-repeated"); ok {
				if repeats, ok = parseUnsigned(value); !ok {
					return nil, errors.New("invalid row repeat")
				}
			}
			repeats = min(repeats, maxSheetRows-rows)
			row, err := readODSRow(decoder)
			if err != nil {
				return nil, err
			}
			for repeat := range repeats {
				for _, cell := range row {
					cell.row = uint32(rows + repeat)
					cells = append(cells, cell)
				}
			}
			rows += repeats
		case xml.EndElement:
			if qualifiedName(token.Name) == "table:table" {
				return cells, nil
			}
		}
	}
}

func readODSRow(decoder *xml.Decoder) ([]workbookCell, error) {
	mismatch := errors.New("unexpected content in a table row")

	var cells []workbookCell
	column := uint64(0)
	emptyRepeats := uint64(0)
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return nil, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			name := qualifiedName(token.Name)
			if name != "table:table-cell" && name != "table:covered-table-cell" {
				return nil, mismatch
			}
			repeats := uint64(1)
			if value, ok := attribute(token, "table:number-columns-repeated"); ok {
				if repeats, ok = parseUnsigned(value); !ok {
					return nil, errors.New("invalid column repeat")
				}
			}
			value, formula, closed, err := readODSCell(decoder, token)
			if err != nil {
				return nil, err
			}
			column += min(emptyRepeats, maxSheetColumns-min(column, maxSheetColumns))
			emptyRepeats = 0
			repeats = min(repeats, maxSheetColumns-min(column, maxSheetColumns))
			if value.kind == cellEmpty && formula == "" {
				emptyRepeats = repeats
			} else {
				for range repeats {
					if value.kind != cellEmpty {
						value.column = uint32(column)
						cells = append(cells, value)
					}
					column++
				}
			}
			if !closed {
				if err := skipElement(decoder); err != nil {
					return nil, err
				}
			}
		case xml.CharData:
			if strings.Trim(string(token), " \t\r\n") != "" {
				return nil, mismatch
			}
		case xml.EndElement:
			if qualifiedName(token.Name) != "table:table-row" {
				return nil, mismatch
			}
			return cells, nil
		default:
			return nil, mismatch
		}
	}
}

func readODSCell(decoder *xml.Decoder, element xml.StartElement) (workbookCell, string, bool, error) {
	isString, isError, isSet := false, false, false
	value := workbookCell{}
	formula := ""
	for _, attr := range element.Attr {
		switch key := qualifiedName(attr.Name); {
		case key == "office:value" && !isSet:
			number, ok := parseExcelFloat(attr.Value)
			if !ok {
				return value, "", false, errors.New("invalid number")
			}
			value, isSet = workbookCell{kind: cellFloat, number: number}, true
		case (key == "office:string-value" || key == "office:date-value" || key == "office:time-value") && !isSet:
			value, isSet = workbookCell{kind: cellString, text: attr.Value}, true
		case key == "office:boolean-value" && !isSet:
			value, isSet = workbookCell{kind: cellBool, flag: attr.Value == "TRUE" || attr.Value == "true"}, true
		case key == "office:value-type" && !isSet:
			isString = attr.Value == "string"
		case key == "calcext:value-type":
			isError = attr.Value == "error"
		case key == "table:formula":
			formula = attr.Value
		}
	}

	if !(!isSet && isString) && !(isError && value.kind == cellString && value.text == "") {
		return value, formula, false, nil
	}

	var text strings.Builder
	firstParagraph := true
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return value, "", false, err
		}
		switch token := token.(type) {
		case xml.CharData:
			text.Write(token)
		case xml.EndElement:
			if name := qualifiedName(token.Name); name == "table:table-cell" || name == "table:covered-table-cell" {
				return workbookCell{kind: cellString, text: text.String()}, formula, true, nil
			}
		case xml.StartElement:
			switch qualifiedName(token.Name) {
			case "office:annotation":
				for {
					token, err := decoder.RawToken()
					if err != nil {
						return value, "", false, err
					}
					if end, ok := token.(xml.EndElement); ok && qualifiedName(end.Name) == "office:annotation" {
						break
					}
				}
			case "text:p":
				if !firstParagraph {
					text.WriteByte('\n')
				}
				firstParagraph = false
			case "text:s":
				count := uint64(1)
				if value, ok := attribute(token, "text:c"); ok {
					if count, ok = parseUnsigned(value); !ok {
						return workbookCell{}, "", false, errors.New("invalid space count")
					}
				}
				text.WriteString(strings.Repeat(" ", int(min(count, math.MaxInt32))))
			case "text:tab":
				text.WriteByte('\t')
			case "text:line-break":
				text.WriteByte('\n')
			}
		}
	}
}

func readODSNamedExpressions(decoder *xml.Decoder) error {
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if name := qualifiedName(token.Name); name == "table:named-range" || name == "table:named-expression" {
				continue
			}
		case xml.EndElement:
			switch qualifiedName(token.Name) {
			case "table:named-range", "table:named-expression":
				continue
			case "table:named-expressions":
				return nil
			}
		}
		return errors.New("unexpected content in named expressions")
	}
}

type biffVersion int

const (
	biff5 biffVersion = iota
	biff8
)

type xlsRecord struct {
	kind      uint16
	data      []byte
	continued [][]byte
}

func (r *xlsRecord) nextContinue() bool {
	if len(r.continued) == 0 {
		return false
	}
	r.data, r.continued = r.continued[0], r.continued[1:]

	return true
}

func (r *xlsRecord) need(length int) error {
	if len(r.data) < length {
		return fmt.Errorf("record %04X is too short", r.kind)
	}

	return nil
}

func (r *xlsRecord) skip(length int) error {
	for length > 0 {
		if len(r.data) == 0 && !r.nextContinue() {
			return errors.New("the continue record is too short")
		}
		step := min(length, len(r.data))
		r.data = r.data[step:]
		length -= step
	}

	return nil
}

func nextXLSRecord(stream []byte) (xlsRecord, []byte, error) {
	if len(stream) < 4 {
		return xlsRecord{}, nil, errors.New("the stream ends inside a record header")
	}
	kind := le16(stream)
	length := int(le16(stream[2:]))
	if len(stream) < length+4 {
		return xlsRecord{}, nil, errors.New("the stream ends inside a record")
	}
	record := xlsRecord{kind: kind, data: stream[4 : length+4]}
	stream = stream[length+4:]

	if len(stream) > 4 && le16(stream) == 0x003C {
		for len(stream) > 4 && le16(stream) == 0x003C {
			length = int(le16(stream[2:]))
			if len(stream) < length+4 {
				return xlsRecord{}, nil, errors.New("the stream ends inside a continue record")
			}
			record.continued = append(record.continued, stream[4:length+4])
			stream = stream[length+4:]
		}
	}

	return record, stream, nil
}

func le16(data []byte) uint16 {
	return binary.LittleEndian.Uint16(data[:2])
}

func le32(data []byte) uint32 {
	return binary.LittleEndian.Uint32(data[:4])
}

func openXLS(data []byte) (sheets []namedSheet, err error) {
	defer recoverInto(&err)

	compound, err := openCompoundFile(data)
	if err != nil {
		return nil, err
	}
	stream, err := compound.stream("Workbook")
	if err != nil {
		if stream, err = compound.stream("Book"); err != nil {
			return nil, err
		}
	}

	return parseXLSWorkbook(stream)
}

type sheetEntry struct {
	position int
	name     string
}

func parseXLSWorkbook(stream []byte) ([]namedSheet, error) {
	var entries []sheetEntry
	var sharedStrings []string
	customFormats := map[uint16]cellFormat{}
	var xfs []uint16
	biff := biff8
	is1904 := false
	textEncoding, err := codepageEncoding(1200)
	if err != nil {
		return nil, err
	}

	for rest := stream; len(rest) > 0; {
		var record xlsRecord
		if record, rest, err = nextXLSRecord(rest); err != nil {
			return nil, err
		}
		switch record.kind {
		case 0x002F:
			if err := record.need(2); err != nil {
				return nil, err
			}
			if le16(record.data) != 0 {
				return nil, errors.New("the spreadsheet is password protected")
			}
		case 0x0042:
			if err := record.need(2); err != nil {
				return nil, err
			}
			if textEncoding, err = codepageEncoding(le16(record.data)); err != nil {
				return nil, err
			}
		case 0x0022:
			if err := record.need(2); err != nil {
				return nil, err
			}
			if le16(record.data) == 1 {
				is1904 = true
			}
		case 0x041E:
			if len(record.data) >= 2 {
				if code, err := parseXLSString(record.data[2:], textEncoding, biff); err == nil {
					customFormats[le16(record.data)] = detectNumberFormat(code)
				}
			}
		case 0x00E0:
			if err := record.need(4); err != nil {
				return nil, err
			}
			xfs = append(xfs, le16(record.data[2:]))
		case 0x0085:
			entry, err := parseBoundSheet(&record, textEncoding, biff)
			if err != nil {
				return nil, err
			}
			entries = append(entries, entry)
		case 0x0809:
			if err := record.need(2); err != nil {
				return nil, err
			}
			biff = parseBOF(record.data)
		case 0x0018:
			if err := checkLabel(record.data, textEncoding, biff); err != nil {
				return nil, err
			}
		case 0x0017:
			if err := record.need(2); err != nil {
				return nil, err
			}
		case 0x00FC:
			if sharedStrings, err = parseSST(&record, textEncoding); err != nil {
				return nil, err
			}
		}
		if record.kind == 0x000A {
			break
		}
	}

	formats := make([]cellFormat, len(xfs))
	for index, code := range xfs {
		if format, ok := customFormats[code]; ok {
			formats[index] = format
		} else {
			formats[index] = builtinFormatByCode(code)
		}
	}

	sheets := make([]namedSheet, 0, len(entries))
	for _, entry := range entries {
		if entry.position > len(stream) {
			return nil, errors.New("the sheet starts past the end of the stream")
		}
		cells, err := parseXLSSheet(stream[entry.position:], sharedStrings, formats, is1904, textEncoding, biff)
		if err != nil {
			return nil, err
		}
		sheets = append(sheets, namedSheet{name: entry.name, cells: cells})
	}

	return sheets, nil
}

func parseBOF(data []byte) biffVersion {
	kind := uint16(0)
	if len(data) >= 4 {
		kind = le16(data[2:])
	}

	switch le16(data) {
	case 0x0200, 0x0002, 0x0007, 0x0300, 0x0400, 0x0500:
		return biff5
	case 0:
		if kind == 0x1000 {
			return biff5
		}
	}

	return biff8
}

func parseBoundSheet(record *xlsRecord, textEncoding xlsEncoding, biff biffVersion) (sheetEntry, error) {
	if err := record.need(6); err != nil {
		return sheetEntry{}, err
	}
	position := int(le32(record.data))
	if state := record.data[4] & 0b0011_1111; state > 2 {
		return sheetEntry{}, errors.New("unrecognized sheet state")
	}
	if kind := record.data[5]; kind != 0 && kind != 1 && kind != 2 && kind != 6 {
		return sheetEntry{}, errors.New("unrecognized sheet type")
	}
	record.data = record.data[6:]

	name, err := parseShortString(record, textEncoding, biff)
	if err != nil {
		return sheetEntry{}, err
	}

	return sheetEntry{position: position, name: strings.ReplaceAll(name, "\x00", "")}, nil
}

func checkLabel(data []byte, textEncoding xlsEncoding, biff biffVersion) error {
	if len(data) < 14 {
		return errors.New("the defined name is too short")
	}
	characters := int(data[3])
	formulaLength := int(le16(data[4:]))

	nameLength := 0
	if biff == biff8 {
		if len(data) == 14 {
			return errors.New("the defined name has no flags")
		}
		nameLength = 1 + characters
		if data[14]&0x1 != 0 {
			nameLength = 1 + 2*characters
		}
		if len(data)-14 < nameLength {
			return errors.New("the defined name is too short")
		}
	} else {
		var name strings.Builder
		_, nameLength = textEncoding.decodeTo(data[14:], characters, &name, nil)
	}

	start := 14 + nameLength
	if start+formulaLength > len(data) {
		return errors.New("the defined name formula is too short")
	}
	formula := data[start : start+formulaLength]
	if len(formula) == 0 {
		return nil
	}

	required := 0
	switch formula[0] {
	case 0x3a, 0x5a, 0x7a:
		required = map[biffVersion]int{biff5: 18, biff8: 7}[biff]
	case 0x3b, 0x5b, 0x7b:
		required = map[biffVersion]int{biff5: 21, biff8: 11}[biff]
	case 0x3c, 0x5c, 0x7c, 0x3d, 0x5d, 0x7d:
		required = map[biffVersion]int{biff5: 13, biff8: 3}[biff]
	}
	if len(formula) < required {
		return errors.New("the defined name formula is too short")
	}

	return nil
}

func parseShortString(record *xlsRecord, textEncoding xlsEncoding, biff biffVersion) (string, error) {
	if len(record.data) == 0 || len(record.data) < 2 && biff == biff8 {
		return "", errors.New("the short string is too short")
	}

	characters := int(record.data[0])
	record.data = record.data[1:]
	var highByte *bool
	if biff == biff8 {
		high := record.data[0]&0x1 != 0
		highByte = &high
		record.data = record.data[1:]
	}

	var text strings.Builder
	textEncoding.decodeTo(record.data, characters, &text, highByte)

	return text.String(), nil
}

func parseXLSString(data []byte, textEncoding xlsEncoding, biff biffVersion) (string, error) {
	expected := 2
	if biff == biff8 {
		expected = 3
	}
	if len(data) < expected {
		if len(data) == 2 && le16(data) == 0 {
			return "", nil
		}
		return "", errors.New("the string is too short")
	}

	var highByte *bool
	if biff == biff8 {
		high := data[2]&0x1 != 0
		highByte = &high
	}

	var text strings.Builder
	textEncoding.decodeTo(data[expected:], int(le16(data)), &text, highByte)

	return text.String(), nil
}

func parseSST(record *xlsRecord, textEncoding xlsEncoding) ([]string, error) {
	if err := record.need(8); err != nil {
		return nil, err
	}
	record.data = record.data[8:]

	var table []string
	for len(record.data) > 0 || record.nextContinue() {
		text, err := readRichExtendedString(record, textEncoding)
		if err != nil {
			return nil, err
		}
		table = append(table, text)
	}

	return table, nil
}

func readRichExtendedString(record *xlsRecord, textEncoding xlsEncoding) (string, error) {
	if len(record.data) == 0 {
		return "", nil
	}
	if len(record.data) < 3 {
		return "", errors.New("the rich string is too short")
	}

	characters := int(le16(record.data))
	flags := record.data[2]
	record.data = record.data[3:]
	highByte := flags&0x1 != 0

	runs, extra := 0, 0
	if flags&0x8 != 0 {
		runs = int(le16(record.data))
		record.data = record.data[2:]
	}
	if flags&0x4 != 0 {
		size := int32(le32(record.data))
		if size < 0 {
			return "", errors.New("the rich string extension is too long")
		}
		extra = int(size)
		record.data = record.data[4:]
	}

	var text strings.Builder
	for characters > 0 {
		read, consumed := textEncoding.decodeTo(record.data, characters, &text, &highByte)
		record.data = record.data[consumed:]
		characters -= read
		if characters > 0 {
			if !record.nextContinue() {
				return "", errors.New("the string continues past the record")
			}
			highByte = record.data[0]&0x1 != 0
			record.data = record.data[1:]
		}
	}

	if err := record.skip(runs * 4); err != nil {
		return "", err
	}
	if err := record.skip(extra); err != nil {
		return "", err
	}

	return text.String(), nil
}

func parseXLSSheet(stream []byte, sharedStrings []string, formats []cellFormat, is1904 bool, textEncoding xlsEncoding, biff biffVersion) ([]workbookCell, error) {
	var cells []workbookCell
	var formulaRow, formulaColumn uint32
	seenBOF := false
	depth := 0

	add := func(row, column uint16, value workbookCell) {
		value.row, value.column = uint32(row), uint32(column)
		cells = append(cells, value)
	}

	for rest := stream; len(rest) > 0; {
		record, next, err := nextXLSRecord(rest)
		if err != nil {
			return nil, err
		}
		rest = next
		data := record.data

		if depth > 0 {
			switch record.kind {
			case 0x0809:
				depth++
			case 0x000A:
				depth--
			}
			continue
		}

		switch record.kind {
		case 0x0809:
			if seenBOF {
				depth++
			}
			seenBOF = true
		case 0x0200:
			if len(data) != 10 && len(data) != 14 && len(data) != 16 {
				return nil, errors.New("the dimensions record has the wrong length")
			}
		case 0x0203:
			if len(data) < 14 {
				return nil, errors.New("the number record is too short")
			}
			value := math.Float64frombits(binary.LittleEndian.Uint64(data[6:14]))
			add(le16(data), le16(data[2:]), floatCell(value, formatAt(formats, int(le16(data[4:]))), is1904))
		case 0x0204, 0x00D6:
			if len(data) < 6 {
				return nil, errors.New("the label record is too short")
			}
			text, err := parseXLSString(data[6:], textEncoding, biff)
			if err != nil {
				return nil, err
			}
			add(le16(data), le16(data[2:]), workbookCell{kind: cellString, text: text})
		case 0x0205:
			if len(data) < 8 {
				return nil, errors.New("the boolean record is too short")
			}
			switch data[7] {
			case 0x00:
				add(le16(data), le16(data[2:]), workbookCell{kind: cellBool, flag: data[6] != 0})
			case 0x01:
				if !knownXLSError(data[6]) {
					return nil, errors.New("unrecognized error value")
				}
				add(le16(data), le16(data[2:]), workbookCell{kind: cellError})
			default:
				return nil, errors.New("unrecognized boolean record")
			}
		case 0x0207:
			text, err := parseXLSString(data, textEncoding, biff)
			if err != nil {
				return nil, err
			}
			cells = append(cells, workbookCell{row: formulaRow, column: formulaColumn, kind: cellString, text: text})
		case 0x027E:
			if len(data) < 10 {
				return nil, errors.New("the rk record is too short")
			}
			add(le16(data), le16(data[2:]), rkNumber(data[4:10], formats, is1904))
		case 0x00FD:
			if len(data) < 10 {
				return nil, errors.New("the shared label record is too short")
			}
			if index := le32(data[6:]); int64(index) < int64(len(sharedStrings)) {
				add(le16(data), le16(data[2:]), workbookCell{kind: cellString, text: sharedStrings[index]})
			}
		case 0x00BD:
			if len(data) < 6 {
				return nil, errors.New("the mulrk record is too short")
			}
			row, first, last := le16(data), le16(data[2:]), le16(data[len(data)-2:])
			if len(data) != 6+6*int(uint16(last-first+1)) {
				return nil, errors.New("the mulrk record has the wrong length")
			}
			for offset, column := 4, uint32(first); offset+6 <= len(data)-2; offset, column = offset+6, column+1 {
				value := rkNumber(data[offset:offset+6], formats, is1904)
				value.row, value.column = uint32(row), column
				cells = append(cells, value)
			}
		case 0x00E5:
			if len(data) < 2 || len(data) < 2+8*int(le16(data)) {
				return nil, errors.New("the merged cells record is too short")
			}
		case 0x0006:
			if len(data) < 20 {
				return nil, errors.New("the formula record is too short")
			}
			formulaRow, formulaColumn = uint32(le16(data)), uint32(le16(data[2:]))
			value, ok, err := formulaValue(data[6:14], formatAt(formats, int(le16(data[4:]))), is1904)
			if err != nil {
				return nil, err
			}
			if ok {
				value.row, value.column = formulaRow, formulaColumn
				cells = append(cells, value)
			}
		}
		if record.kind == 0x000A {
			break
		}
	}

	return cells, nil
}

func knownXLSError(code byte) bool {
	return slices.Contains([]byte{0x00, 0x07, 0x0F, 0x17, 0x1D, 0x24, 0x2A, 0x2B}, code)
}

func rkNumber(rk []byte, formats []cellFormat, is1904 bool) workbookCell {
	divided := rk[2]&1 != 0
	isInteger := rk[2]&2 != 0
	format := formatAt(formats, int(le16(rk)))

	var raw [8]byte
	copy(raw[4:], rk[2:6])
	raw[4] &= 0xFC

	if isInteger {
		value := int64(int32(le32(raw[4:])) >> 2)
		if divided && value%100 != 0 {
			return floatCell(float64(value)/100, format, is1904)
		}
		if divided {
			value /= 100
		}
		return integerCell(value, format, is1904)
	}

	value := math.Float64frombits(binary.LittleEndian.Uint64(raw[:]))
	if divided {
		value /= 100
	}

	return floatCell(value, format, is1904)
}

func formulaValue(data []byte, format cellFormat, is1904 bool) (workbookCell, bool, error) {
	if data[6] == 0xFF && data[7] == 0xFF {
		switch data[0] {
		case 0x00:
			return workbookCell{}, false, nil
		case 0x01:
			return workbookCell{kind: cellBool, flag: data[2] != 0}, true, nil
		case 0x02:
			if !knownXLSError(data[2]) {
				return workbookCell{}, false, errors.New("unrecognized error value")
			}
			return workbookCell{kind: cellError}, true, nil
		case 0x03:
			return workbookCell{kind: cellString}, true, nil
		}
		return workbookCell{}, false, errors.New("unrecognized formula value")
	}

	return floatCell(math.Float64frombits(binary.LittleEndian.Uint64(data)), format, is1904), true, nil
}

type xlsEncoding struct {
	encoding encoding.Encoding
	utf16LE  bool
	utf16    bool
}

func codepageEncoding(codepage uint16) (xlsEncoding, error) {
	littleEndian := textunicode.UTF16(textunicode.LittleEndian, textunicode.IgnoreBOM)
	encodings := map[uint16]encoding.Encoding{
		65001: textunicode.UTF8, 1200: littleEndian, 21010: littleEndian,
		1201: textunicode.UTF16(textunicode.BigEndian, textunicode.IgnoreBOM),
		1252: charmap.Windows1252, 28591: charmap.Windows1252, 1251: charmap.Windows1251,
		936: simplifiedchinese.GBK, 20936: simplifiedchinese.GBK, 51936: simplifiedchinese.GBK,
		932: japanese.ShiftJIS, 949: korean.EUCKR, 20949: korean.EUCKR, 51949: korean.EUCKR,
		1250: charmap.Windows1250, 1256: charmap.Windows1256, 1254: charmap.Windows1254, 28599: charmap.Windows1254,
		950: traditionalchinese.Big5, 951: traditionalchinese.Big5, 874: charmap.Windows874, 28601: charmap.Windows874,
		1255: charmap.Windows1255, 1253: charmap.Windows1253, 1257: charmap.Windows1257, 1258: charmap.Windows1258,
		20932: japanese.EUCJP, 28592: charmap.ISO8859_2, 28605: charmap.ISO8859_15, 28597: charmap.ISO8859_7,
		20866: charmap.KOI8R, 54936: simplifiedchinese.GB18030, 28595: charmap.ISO8859_5, 38598: charmap.ISO8859_8I,
		28594: charmap.ISO8859_4, 28596: charmap.ISO8859_6, 50220: japanese.ISO2022JP, 50221: japanese.ISO2022JP,
		50222: japanese.ISO2022JP, 21866: charmap.KOI8U, 28603: charmap.ISO8859_13, 28593: charmap.ISO8859_3,
		866: charmap.CodePage866, 28600: charmap.ISO8859_10, 28598: charmap.ISO8859_8, 10000: charmap.Macintosh,
		10017: charmap.MacintoshCyrillic, 10007: charmap.MacintoshCyrillic, 28604: charmap.ISO8859_14,
		28606: charmap.ISO8859_16, 50225: encoding.Replacement, 50227: encoding.Replacement, 52936: encoding.Replacement,
	}

	found, ok := encodings[codepage]
	if !ok {
		return xlsEncoding{}, fmt.Errorf("codepage %X not found", codepage)
	}

	return xlsEncoding{
		encoding: found,
		utf16LE:  codepage == 1200 || codepage == 21010,
		utf16:    codepage == 1200 || codepage == 21010 || codepage == 1201,
	}, nil
}

func (e xlsEncoding) decodeTo(stream []byte, length int, text *strings.Builder, highByte *bool) (int, int) {
	if highByte == nil && e.utf16 {
		highByte = new(bool)
	}

	switch {
	case highByte == nil:
		count := min(len(stream), length)
		text.WriteString(e.decode(stream[:count]))
		return count, count
	case !*highByte && e.utf16LE:
		count := min(len(stream), length)
		for _, b := range stream[:count] {
			text.WriteRune(rune(b))
		}
		return count, count
	case !*highByte:
		count := min(len(stream), length)
		padded := make([]byte, count*2)
		for index, b := range stream[:count] {
			padded[2*index] = b
		}
		text.WriteString(e.decode(padded))
		return count, count
	}

	count := min(len(stream)/2, length)
	text.WriteString(e.decode(stream[:2*count]))

	return count, 2 * count
}

func (e xlsEncoding) decode(data []byte) string {
	decoder := e.encoding
	switch {
	case bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}):
		decoder, data = textunicode.UTF8, data[3:]
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		decoder, data = textunicode.UTF16(textunicode.LittleEndian, textunicode.IgnoreBOM), data[2:]
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		decoder, data = textunicode.UTF16(textunicode.BigEndian, textunicode.IgnoreBOM), data[2:]
	}

	decoded, err := decoder.NewDecoder().Bytes(data)
	if err != nil {
		return strings.ToValidUTF8(string(data), "�")
	}

	return string(decoded)
}

type compoundFile struct {
	data       []byte
	sectorSize int
	fat        []uint32
	miniFAT    []uint32
	miniStream []byte
	entries    []compoundEntry
}

type compoundEntry struct {
	name               string
	kind               byte
	left, right, child uint32
	start              uint32
	size               uint64
}

const (
	endOfChain = 0xFFFFFFFE
	freeSector = 0xFFFFFFFF
	noStream   = 0xFFFFFFFF
	miniCutoff = 4096
	miniSector = 64
	entrySize  = 128
)

func openCompoundFile(data []byte) (*compoundFile, error) {
	invalid := errors.New("not a compound file")
	if len(data) < 512 || !bytes.Equal(data[:8], []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}) {
		return nil, invalid
	}

	major, shift := le16(data[0x1A:]), le16(data[0x1E:])
	if !(major == 3 && shift == 9) && !(major == 4 && shift == 12) || le16(data[0x1C:]) != 0xFFFE || le16(data[0x20:]) != 6 {
		return nil, invalid
	}

	file := &compoundFile{data: data, sectorSize: 1 << shift}
	fatSectorCount := int(le32(data[0x2C:]))
	firstDirectory := le32(data[0x30:])
	firstMiniFAT := le32(data[0x3C:])
	firstDIFAT := le32(data[0x44:])

	var fatSectors []uint32
	for index := 0; index < 109 && len(fatSectors) < fatSectorCount; index++ {
		if sector := le32(data[0x4C+4*index:]); sector != freeSector {
			fatSectors = append(fatSectors, sector)
		}
	}
	for sector, visited := firstDIFAT, 0; sector != endOfChain && sector != freeSector && len(fatSectors) < fatSectorCount; visited++ {
		if visited > len(data)/file.sectorSize {
			return nil, invalid
		}
		block, err := file.sector(sector)
		if err != nil || len(block) < file.sectorSize {
			return nil, invalid
		}
		perSector := file.sectorSize/4 - 1
		for index := 0; index < perSector && len(fatSectors) < fatSectorCount; index++ {
			if entry := le32(block[4*index:]); entry != freeSector {
				fatSectors = append(fatSectors, entry)
			}
		}
		sector = le32(block[4*perSector:])
	}
	if len(fatSectors) < fatSectorCount {
		return nil, invalid
	}

	for _, sector := range fatSectors {
		block, err := file.sector(sector)
		if err != nil || len(block) < file.sectorSize {
			return nil, invalid
		}
		for offset := 0; offset+4 <= len(block); offset += 4 {
			file.fat = append(file.fat, le32(block[offset:]))
		}
	}

	directory, err := file.readChain(firstDirectory, file.fat, file.sector)
	if err != nil {
		return nil, err
	}
	for offset := 0; offset+entrySize <= len(directory); offset += entrySize {
		raw := directory[offset : offset+entrySize]
		nameLength := min(int(le16(raw[64:])), 64)
		units := make([]uint16, 0, 32)
		for index := 0; index+1 < nameLength-1; index += 2 {
			units = append(units, le16(raw[index:]))
		}
		size := binary.LittleEndian.Uint64(raw[120:128])
		if major == 3 {
			size &= 0xFFFFFFFF
		}
		file.entries = append(file.entries, compoundEntry{
			name:  string(utf16Runes(units)),
			kind:  raw[66],
			left:  le32(raw[68:]),
			right: le32(raw[72:]),
			child: le32(raw[76:]),
			start: le32(raw[116:]),
			size:  size,
		})
	}
	if len(file.entries) == 0 || file.entries[0].kind != 5 {
		return nil, invalid
	}

	root := file.entries[0]
	if root.start != endOfChain {
		stream, err := file.readChain(root.start, file.fat, file.sector)
		if err != nil {
			return nil, err
		}
		if uint64(len(stream)) < root.size {
			return nil, invalid
		}
		file.miniStream = stream[:root.size]
	}

	if firstMiniFAT != endOfChain && firstMiniFAT != freeSector {
		table, err := file.readChain(firstMiniFAT, file.fat, file.sector)
		if err != nil {
			return nil, err
		}
		for offset := 0; offset+4 <= len(table); offset += 4 {
			file.miniFAT = append(file.miniFAT, le32(table[offset:]))
		}
	}

	return file, nil
}

func utf16Runes(units []uint16) []rune {
	var runes []rune
	for index := 0; index < len(units); index++ {
		unit := rune(units[index])
		if unit >= 0xD800 && unit <= 0xDBFF && index+1 < len(units) && units[index+1] >= 0xDC00 && units[index+1] <= 0xDFFF {
			runes = append(runes, 0x10000+(unit-0xD800)<<10+(rune(units[index+1])-0xDC00))
			index++
			continue
		}
		runes = append(runes, unit)
	}

	return runes
}

func (c *compoundFile) sector(id uint32) ([]byte, error) {
	start := (int(id) + 1) * c.sectorSize
	if id >= endOfChain-1 || start >= len(c.data) {
		return nil, errors.New("the sector is past the end of the file")
	}

	return c.data[start:min(start+c.sectorSize, len(c.data))], nil
}

func (c *compoundFile) miniSector(id uint32) ([]byte, error) {
	start := int(id) * miniSector
	if start+miniSector > len(c.miniStream) {
		return nil, errors.New("the mini sector is past the end of the mini stream")
	}

	return c.miniStream[start : start+miniSector], nil
}

func (c *compoundFile) readChain(start uint32, table []uint32, sector func(uint32) ([]byte, error)) ([]byte, error) {
	var out []byte
	for id, steps := start, 0; id != endOfChain; steps++ {
		if int(id) >= len(table) || steps > len(table) {
			return nil, errors.New("the sector chain is broken")
		}
		block, err := sector(id)
		if err != nil {
			return nil, err
		}
		out = append(out, block...)
		id = table[id]
	}

	return out, nil
}

func (c *compoundFile) stream(name string) ([]byte, error) {
	entry, ok := c.find(name)
	if !ok {
		return nil, errors.New("stream " + name + " not found")
	}
	if entry.kind != 2 {
		return nil, errors.New(name + " is not a stream")
	}
	if entry.size == 0 {
		return nil, nil
	}

	var data []byte
	var err error
	if entry.size < miniCutoff {
		data, err = c.readChain(entry.start, c.miniFAT, c.miniSector)
	} else {
		data, err = c.readChain(entry.start, c.fat, c.sector)
	}
	if err != nil {
		return nil, err
	}
	if uint64(len(data)) < entry.size {
		return nil, errors.New("the stream is truncated")
	}

	return data[:entry.size], nil
}

func (c *compoundFile) find(name string) (compoundEntry, bool) {
	pending := []uint32{c.entries[0].child}
	visited := map[uint32]bool{}
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if id == noStream || int(id) >= len(c.entries) || visited[id] {
			continue
		}
		visited[id] = true
		entry := c.entries[id]
		if strings.EqualFold(entry.name, name) {
			return entry, true
		}
		pending = append(pending, entry.left, entry.right)
	}

	return compoundEntry{}, false
}

type Field struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Required bool   `json:"required"`
	Hint     string `json:"hint"`
	aliases  []string
}

func field(key, label string, aliases ...string) Field {
	return Field{Key: key, Label: label, aliases: aliases}
}

func required(key, label string, aliases ...string) Field {
	f := field(key, label, aliases...)
	f.Required = true

	return f
}

func (f Field) hinted(hint string) Field {
	f.Hint = hint

	return f
}

var companyFields = []Field{
	required("name", "Name", "company", "company name", "account", "business"),
	field("website", "Website", "url", "web", "site", "domain"),
	field("email", "Email", "e-mail", "mail", "email address"),
	field("phone", "Phone", "telephone", "tel", "mobile", "phone number"),
	field("city", "City", "town", "location"),
	field("country", "Country", "country code").hinted("2-letter code, like KE"),
	field("owner", "Owner", "account owner", "owner email", "assigned to").hinted("Member email or name"),
	field("tags", "Tags", "tag", "categories", "category", "labels", "label").hinted("Comma-separated tags"),
	field("notes", "Notes", "note", "description", "comments"),
}

var contactFields = []Field{
	required("first_name", "First name", "first", "given name", "firstname", "name", "full name"),
	field("last_name", "Last name", "last", "surname", "family name", "lastname"),
	field("job_title", "Job title", "title", "role", "position", "designation"),
	field("email", "Email", "e-mail", "mail", "email address"),
	field("phone", "Phone", "telephone", "tel", "mobile", "phone number"),
	field("company", "Company", "company name", "account", "employer").hinted("Existing company name"),
	field("partner", "Partner", "reseller", "partner name").hinted("Existing partner name"),
	field("owner", "Owner", "contact owner", "owner email", "assigned to").hinted("Member email or name"),
	field("notes", "Notes", "note", "description", "comments"),
}

var partnerFields = []Field{
	required("name", "Name", "partner", "reseller", "company"),
	field("status", "Status", "stage").hinted("Prospect, onboarding, active, paused or ended"),
	field("commission", "Commission %", "commission", "rate", "commission rate").hinted("Like 12.5"),
	field("website", "Website", "url", "web", "site", "domain"),
	field("email", "Email", "e-mail", "mail", "email address"),
	field("phone", "Phone", "telephone", "tel", "mobile", "phone number"),
	field("city", "City", "town", "location"),
	field("country", "Country", "country code").hinted("2-letter code, like KE"),
	field("owner", "Owner", "partner manager", "managed by", "owner email").hinted("Member email or name"),
	field("joined_on", "Joined", "joined on", "join date", "since", "start date").hinted("Date, like 2026-03-01"),
	field("notes", "Notes", "note", "description", "comments"),
}

var productFields = []Field{
	required("name", "Name", "product", "product name", "item"),
	required("code", "Code", "sku", "product code", "item code"),
	field("description", "Description", "details", "notes"),
	field("price", "Price", "list price", "unit price", "amount", "cost").hinted("In the workspace currency"),
	field("billing_period", "Billing period", "billing", "period", "billed", "frequency").hinted("One-off, monthly, quarterly or yearly"),
}

var dealFields = []Field{
	required("title", "Title", "deal", "deal name", "name", "opportunity"),
	field("pipeline", "Pipeline", "pipeline name").hinted("Defaults to the first pipeline"),
	field("stage", "Stage", "deal stage", "pipeline stage").hinted("Defaults to the first stage"),
	field("value", "Value", "amount", "deal value", "price", "worth").hinted("In the workspace currency"),
	field("expected_close_on", "Expected close", "close date", "expected close date", "closing date").hinted("Date, like 2026-03-01"),
	field("status", "Status", "outcome", "state").hinted("Open, won or lost"),
	field("closed_on", "Closed on", "closed", "won on", "lost on", "close date actual").hinted("For won and lost deals"),
	field("lost_reason", "Lost reason", "reason", "loss reason"),
	field("company", "Company", "company name", "account", "client").hinted("Existing company name"),
	field("contact", "Contact", "person", "contact email", "contact name").hinted("Existing contact email or name"),
	field("partner", "Partner", "reseller", "source").hinted("Existing partner name"),
	field("owner", "Owner", "deal owner", "owner email", "assigned to", "salesperson").hinted("Member email or name"),
	field("description", "Description", "notes", "details"),
}

var activityFields = []Field{
	required("kind", "Type", "type", "activity type", "kind").hinted("Note, call, meeting, email or task"),
	required("subject", "Subject", "summary", "title", "activity"),
	field("body", "Details", "notes", "description", "body"),
	field("due_at", "Due", "due", "due date", "due at", "date").hinted("Date and time, like 2026-03-01 14:30"),
	field("done", "Done", "completed", "complete", "status").hinted("Yes or no"),
	field("assignee", "Assignee", "assigned to", "owner", "assignee email").hinted("Member email or name"),
	field("deal", "Deal", "deal title", "opportunity").hinted("Existing deal title"),
	field("company", "Company", "company name", "account").hinted("Existing company name"),
	field("contact", "Contact", "person", "contact email", "contact name").hinted("Existing contact email or name"),
	field("partner", "Partner", "reseller").hinted("Existing partner name"),
}

var objectFields = []Field{
	required("type", "Record type", "type", "kind", "object type").hinted("Existing record type name or key"),
	required("name", "Name", "title", "record name"),
	field("owner", "Owner", "owner email", "assigned to"),
	field("company", "Company", "company name"),
	field("contact", "Contact", "contact email", "contact name"),
	field("deal", "Deal", "deal title"),
	field("notes", "Notes", "description", "details"),
	field("fields", "Custom fields", "fields", "custom fields").hinted(`JSON with field keys and lists of values, like {"registration":["KAA 123A"]}`),
}

func Fields(kind models.TransferKind) []Field {
	switch kind {
	case models.TransferCompanies:
		return companyFields
	case models.TransferContacts:
		return contactFields
	case models.TransferPartners:
		return partnerFields
	case models.TransferProducts:
		return productFields
	case models.TransferDeals:
		return dealFields
	case models.TransferObjects:
		return objectFields
	case models.TransferActivities:
		return activityFields
	}

	return []Field{}
}

func MatchesExisting(kind models.TransferKind) (string, bool) {
	switch kind {
	case models.TransferCompanies, models.TransferPartners:
		return "name", true
	case models.TransferContacts:
		return "email", true
	case models.TransferProducts:
		return "code", true
	}

	return "", false
}

func normalize(text string) string {
	var out strings.Builder
	for _, r := range text {
		switch {
		case r >= 'A' && r <= 'Z':
			out.WriteRune(r + ('a' - 'A'))
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			out.WriteRune(r)
		}
	}

	return out.String()
}

func SuggestMapping(kind models.TransferKind, headers []string) map[string]*int {
	normalized := make([]string, len(headers))
	for index, header := range headers {
		normalized[index] = normalize(header)
	}

	taken := map[int]bool{}
	mapping := map[string]*int{}
	for _, f := range Fields(kind) {
		mapping[f.Key] = nil
		for _, name := range append([]string{f.Key, f.Label}, f.aliases...) {
			column := slices.Index(normalized, normalize(name))
			if column >= 0 && !taken[column] {
				taken[column] = true
				mapping[f.Key] = &column
				break
			}
		}
	}

	return mapping
}

func Template(kind models.TransferKind) Table {
	examples := map[models.TransferKind][]string{
		models.TransferCompanies:  {"Tumaini Academy", "tumaini.ac.ke", "office@tumaini.ac.ke", "+254 712 345678", "Nairobi", "KE", "", "Three campuses"},
		models.TransferContacts:   {"Amina", "Wekesa", "Head of finance", "amina@tumaini.ac.ke", "+254 722 000111", "Tumaini Academy", "", "", ""},
		models.TransferPartners:   {"Lakeside Tech", "Active", "12.5", "lakeside.co.ke", "hello@lakeside.co.ke", "", "Kisumu", "KE", "", "2026-03-01", ""},
		models.TransferProducts:   {"SchoolTrack", "SCHOOL", "School management suite", "120000", "Yearly"},
		models.TransferDeals:      {"Second campus rollout", "", "Proposal", "120000", "2026-06-30", "Open", "", "", "Tumaini Academy", "amina@tumaini.ac.ke", "", "", ""},
		models.TransferActivities: {"Task", "Send the revised proposal", "", "2026-06-02 10:00", "No", "", "Second campus rollout", "", "", ""},
	}

	fields := Fields(kind)
	headers := make([]string, len(fields))
	for index, f := range fields {
		headers[index] = f.Label
	}

	example := make([]any, len(examples[kind]))
	for index, value := range examples[kind] {
		example[index] = value
	}

	return Table{Headers: headers, Rows: [][]any{example}}
}

type Row map[string]*string

type MatchMode string

const (
	MatchUpdate MatchMode = "update"
	MatchSkip   MatchMode = "skip"
)

type Outcome string

const (
	OutcomeNew    Outcome = "new"
	OutcomeUpdate Outcome = "update"
	OutcomeSkip   Outcome = "skip"
	OutcomeIssue  Outcome = "issue"
)

type RowCheck struct {
	Outcome Outcome           `json:"outcome"`
	Issues  map[string]string `json:"issues"`
}

type Counts struct {
	New    int `json:"new"`
	Update int `json:"update"`
	Skip   int `json:"skip"`
	Issue  int `json:"issue"`
}

type Review struct {
	Rows   []RowCheck `json:"rows"`
	Counts Counts     `json:"counts"`
}

type names map[string][]uuid.UUID

func (n names) add(name string, id uuid.UUID) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key != "" && !slices.Contains(n[key], id) {
		n[key] = append(n[key], id)
	}
}

func (n names) resolve(name, what string) (uuid.UUID, string) {
	switch ids := n[strings.ToLower(strings.TrimSpace(name))]; {
	case len(ids) == 1:
		return ids[0], ""
	case len(ids) > 1:
		return uuid.Nil(), fmt.Sprintf("More than one %s is called %s.", what, name)
	}

	return uuid.Nil(), fmt.Sprintf("No %s called %s.", what, name)
}

type pipelineNames struct {
	id         uuid.UUID
	firstStage *uuid.UUID
	stages     names
}

type directory struct {
	members, companies, partners, contacts, deals, products, objectTypes names
	pipelines                                                            map[string]int
	pipelineList                                                         []pipelineNames
}

func loadDirectory(ctx context.Context, tenant tenancy.Tenant) (directory, error) {
	workspaceID := tenant.WorkspaceID
	found := directory{
		members: names{}, companies: names{}, partners: names{}, contacts: names{}, deals: names{}, products: names{},
		pipelines: map[string]int{}, objectTypes: names{},
	}

	memberships, err := model.Query[models.Membership]().With("user").
		WhereEq("workspace_id", workspaceID).Scope(models.LiveMemberships).Get(ctx)
	if err != nil {
		return found, err
	}
	for _, membership := range memberships {
		if membership.User != nil {
			found.members.add(membership.User.Email, membership.UserID)
			found.members.add(membership.User.Name, membership.UserID)
		}
	}

	companies, err := model.Query[models.Company]().
		WhereEq("workspace_id", workspaceID).Scope(models.LiveCompanies).Get(ctx)
	if err != nil {
		return found, err
	}
	for _, company := range companies {
		found.companies.add(company.Name, company.ID)
	}

	partners, err := model.Query[models.Partner]().
		WhereEq("workspace_id", workspaceID).Scope(models.LivePartners).Get(ctx)
	if err != nil {
		return found, err
	}
	for _, partner := range partners {
		found.partners.add(partner.Name, partner.ID)
	}

	contacts, err := model.Query[models.Contact]().
		WhereEq("workspace_id", workspaceID).Scope(models.LiveContacts).Get(ctx)
	if err != nil {
		return found, err
	}
	for _, contact := range contacts {
		if contact.Email != nil {
			found.contacts.add(*contact.Email, contact.ID)
		}
		found.contacts.add(contact.FullName(), contact.ID)
	}

	deals, err := model.Query[models.Deal]().
		WhereEq("workspace_id", workspaceID).Scope(models.LiveDeals).Get(ctx)
	if err != nil {
		return found, err
	}
	for _, deal := range deals {
		found.deals.add(deal.Title, deal.ID)
	}

	products, err := model.Query[models.Product]().WhereEq("workspace_id", workspaceID).Get(ctx)
	if err != nil {
		return found, err
	}
	for _, product := range products {
		found.products.add(product.Code, product.ID)
	}

	stages, err := model.Query[models.PipelineStage]().
		WhereEq("workspace_id", workspaceID).Scope(models.ActiveStages).
		OrderBy("position").OrderBy("id").Get(ctx)
	if err != nil {
		return found, err
	}

	pipelines, err := model.Query[models.Pipeline]().
		WhereEq("workspace_id", workspaceID).Scope(models.ActivePipelines).
		OrderBy("position").OrderBy("id").Get(ctx)
	if err != nil {
		return found, err
	}
	for _, pipeline := range pipelines {
		listed := pipelineNames{id: pipeline.ID, stages: names{}}
		for _, stage := range stages {
			if stage.PipelineID != pipeline.ID {
				continue
			}
			if listed.firstStage == nil {
				listed.firstStage = &stage.ID
			}
			listed.stages.add(stage.Name, stage.ID)
		}
		found.pipelines[strings.ToLower(strings.TrimSpace(pipeline.Name))] = len(found.pipelineList)
		found.pipelineList = append(found.pipelineList, listed)
	}

	types, err := model.Query[models.ObjectType]().WhereEq("workspace_id", workspaceID).Scope(models.ActiveObjectTypes).Get(ctx)
	if err != nil {
		return found, err
	}
	for _, kind := range types {
		found.objectTypes.add(kind.Key, kind.ID)
		found.objectTypes.add(kind.Singular, kind.ID)
		found.objectTypes.add(kind.Plural, kind.ID)
	}
	return found, nil
}

type cells struct {
	row    Row
	issues map[string]string
}

func (c *cells) raw(key string) (string, bool) {
	value, ok := c.row[key]
	if !ok || value == nil {
		return "", false
	}
	trimmed := strings.TrimSpace(*value)

	return trimmed, trimmed != ""
}

func (c *cells) flag(key, message string) {
	if _, ok := c.issues[key]; !ok {
		c.issues[key] = message
	}
}

func (c *cells) text(key string, limit int) *string {
	value, ok := c.raw(key)
	if !ok {
		return nil
	}
	if utf8.RuneCountInString(value) > limit {
		c.flag(key, fmt.Sprintf("Keep it under %d characters.", limit))
		return nil
	}

	return &value
}

func (c *cells) requiredText(key string, limit int) string {
	if _, ok := c.raw(key); !ok {
		c.flag(key, "Required.")
	}
	if value := c.text(key, limit); value != nil {
		return *value
	}

	return ""
}

func (c *cells) email(key string) *string {
	text := c.text(key, 256)
	if text == nil {
		return nil
	}
	value := strings.ToLower(*text)

	local, domain, found := strings.Cut(value, "@")
	valid := found && local != "" && strings.Contains(domain, ".") &&
		!strings.HasPrefix(domain, ".") && !strings.HasSuffix(domain, ".") &&
		!strings.ContainsFunc(value, unicode.IsSpace) && strings.Count(value, "@") == 1
	if !valid {
		c.flag(key, "Not a valid email address.")
		return nil
	}

	return &value
}

func (c *cells) phone(key string) *string {
	raw, ok := c.raw(key)
	if !ok {
		return nil
	}
	stripped := strings.Map(func(r rune) rune {
		if strings.ContainsRune("-().", r) {
			return -1
		}
		return r
	}, raw)
	value := strings.Join(strings.Fields(stripped), " ")
	digits := strings.TrimPrefix(value, "+")

	if len(value) < 6 || len(value) > 16 || strings.ContainsFunc(digits, func(r rune) bool { return (r < '0' || r > '9') && r != ' ' }) {
		c.flag(key, "Use digits and spaces, with an optional leading +.")
		return nil
	}

	return &value
}

func (c *cells) website(key string) *string {
	text := c.text(key, 248)
	if text == nil {
		return nil
	}
	value := *text
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}

	host := ""
	if parts := strings.Split(value, "://"); len(parts) > 1 {
		host = parts[1]
	}
	if !strings.Contains(host, ".") || strings.ContainsFunc(value, unicode.IsSpace) {
		c.flag(key, "Not a valid web address.")
		return nil
	}

	return &value
}

func (c *cells) tags(key string) []string {
	raw, ok := c.raw(key)
	if !ok {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' })
	seen := map[string]bool{}
	var out []string
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		if utf8.RuneCountInString(name) > 64 {
			c.flag(key, "Each tag must be at most 64 characters.")
			return nil
		}
		norm := strings.ToLower(name)
		if seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, name)
	}
	return out
}

func (c *cells) country(key string) *string {
	raw, ok := c.raw(key)
	if !ok {
		return nil
	}
	value := upper(raw)
	if len(value) != 2 || strings.ContainsFunc(value, func(r rune) bool { return (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') }) {
		c.flag(key, "Use the 2-letter country code, like KE.")
		return nil
	}

	return &value
}

func (c *cells) money(key, currency string) *money.Money {
	raw, ok := c.raw(key)
	if !ok {
		return nil
	}
	cleaned := strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || r == '.' || r == '-' {
			return r
		}
		return -1
	}, raw)

	if amount, err := numeric.Parse(cleaned); err == nil {
		if parsed, ok := money.FromDecimal(amount, currency); ok {
			return &parsed
		}
	}
	c.flag(key, fmt.Sprintf("Not an amount in %s.", money.Symbol(currency)))

	return nil
}

func (c *cells) percent(key string) *int32 {
	raw, ok := c.raw(key)
	if !ok {
		return nil
	}
	cleaned := strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || r == '.' {
			return r
		}
		return -1
	}, raw)

	if value, err := numeric.Parse(cleaned); err == nil {
		if bps, ok := money.BpsFromPercent(value); ok {
			return &bps
		}
	}
	c.flag(key, "Use a percentage between 0 and 100.")

	return nil
}

func (c *cells) date(key string) *date.Date {
	raw, ok := c.raw(key)
	if !ok {
		return nil
	}
	parsed, ok := parseDate(raw)
	if !ok {
		c.flag(key, "Use a date like 2026-03-01 or 01/03/2026.")
		return nil
	}

	return &parsed
}

func (c *cells) moment(key string, location *time.Location) *time.Time {
	raw, ok := c.raw(key)
	if !ok {
		return nil
	}
	day, hour, minute, ok := parseDateTime(raw)
	if !ok || location == nil {
		c.flag(key, "Use a date and time like 2026-03-01 14:30.")
		return nil
	}
	moment := time.Date(day.Year, day.Month, day.Day, hour, minute, 0, 0, location).UTC()

	return &moment
}

func (c *cells) yesNo(key string) *bool {
	raw, ok := c.raw(key)
	if !ok {
		return nil
	}

	switch strings.ToLower(raw) {
	case "yes", "y", "true", "1", "done", "x", "completed", "complete":
		return new(true)
	case "no", "n", "false", "0", "open", "pending":
		return new(false)
	}
	c.flag(key, "Use yes or no.")

	return nil
}

func (c *cells) reference(key string, known names, what string) *uuid.UUID {
	raw, ok := c.raw(key)
	if !ok {
		return nil
	}
	id, problem := known.resolve(raw, what)
	if problem != "" {
		c.flag(key, problem)
		return nil
	}

	return &id
}

type option[T any] struct {
	name  string
	value T
}

func choose[T any](c *cells, key string, options []option[T], help string) (T, bool) {
	var zero T
	raw, ok := c.raw(key)
	if !ok {
		return zero, false
	}
	wanted := normalize(raw)
	for _, candidate := range options {
		if normalize(candidate.name) == wanted {
			return candidate.value, true
		}
	}
	c.flag(key, "Use "+help+".")

	return zero, false
}

func parseDate(raw string) (date.Date, bool) {
	parts := splitAny(splitAny(raw, " T")[0], "-/.")
	if len(parts) != 3 {
		return date.Date{}, false
	}

	yearText, monthText, dayText := parts[2], parts[1], parts[0]
	if len(parts[0]) == 4 {
		yearText, dayText = parts[0], parts[2]
	}

	year, yearErr := strconv.ParseInt(yearText, 10, 16)
	month, monthErr := strconv.ParseInt(monthText, 10, 8)
	day, dayErr := strconv.ParseInt(dayText, 10, 8)
	if yearErr != nil || monthErr != nil || dayErr != nil {
		return date.Date{}, false
	}
	if len(parts[0]) != 4 && len(parts[2]) == 2 {
		year += 2000
	}

	if year < -9999 || year > 9999 || month < 1 || month > 12 || day < 1 || day > int64(daysIn(int(year), int(month))) {
		return date.Date{}, false
	}

	return date.Date{Year: int(year), Month: time.Month(month), Day: int(day)}, true
}

func splitAny(text, separators string) []string {
	var parts []string
	for {
		index := strings.IndexAny(text, separators)
		if index < 0 {
			return append(parts, text)
		}
		parts = append(parts, text[:index])
		_, size := utf8.DecodeRuneInString(text[index:])
		text = text[index+size:]
	}
}

func daysIn(year, month int) int {
	switch month {
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}

	return 31
}

func parseDateTime(raw string) (date.Date, int, int, bool) {
	day, ok := parseDate(raw)
	if !ok {
		return date.Date{}, 0, 0, false
	}

	clock := "09:00"
	if segments := splitAny(raw, " T"); len(segments) > 1 {
		clock = segments[1]
	}

	hourText, minuteText, found := strings.Cut(clock, ":")
	if found {
		minuteText, _, _ = strings.Cut(minuteText, ":")
	} else {
		minuteText = "0"
	}
	hour, hourErr := strconv.ParseInt(hourText, 10, 8)
	minute, minuteErr := strconv.ParseInt(minuteText, 10, 8)
	if hourErr != nil || minuteErr != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return date.Date{}, 0, 0, false
	}

	return day, int(hour), int(minute), true
}

var partnerStatuses = []option[models.PartnerStatus]{
	{"prospect", models.PartnerProspect},
	{"onboarding", models.PartnerOnboarding},
	{"active", models.PartnerActive},
	{"paused", models.PartnerPaused},
	{"ended", models.PartnerEnded},
}

var billingPeriods = []option[models.BillingPeriod]{
	{"one-off", models.BillingOneOff},
	{"one off", models.BillingOneOff},
	{"once", models.BillingOneOff},
	{"monthly", models.BillingMonthly},
	{"quarterly", models.BillingQuarterly},
	{"yearly", models.BillingYearly},
	{"annual", models.BillingYearly},
	{"annually", models.BillingYearly},
}

var dealStatuses = []option[models.DealStatus]{
	{"open", models.DealOpen},
	{"won", models.DealWon},
	{"lost", models.DealLost},
}

var activityKinds = []option[models.ActivityKind]{
	{"note", models.ActivityNote},
	{"call", models.ActivityCall},
	{"meeting", models.ActivityMeeting},
	{"email", models.ActivityEmail},
	{"task", models.ActivityTask},
}

type draft struct {
	objectTypeID                          *uuid.UUID
	objectValues                          map[string][]string
	name, code, title, subject, firstName string

	website, email, phone, city, country, notes *string
	tags                                        []string
	lastName, jobTitle, description, lostReason *string
	body                                        *string

	ownerID, companyID, partnerID, contactID, dealID, assigneeID *uuid.UUID

	partnerStatus   *models.PartnerStatus
	commissionBps   *int32
	joinedOn        *date.Date
	price, value    *money.Money
	billingPeriod   *models.BillingPeriod
	pipelineID      uuid.UUID
	stageID         uuid.UUID
	expectedCloseOn *date.Date
	dealStatus      models.DealStatus
	closedOn        *date.Date
	activityKind    models.ActivityKind
	dueAt           *time.Time
	done            bool
}

func optional[T any](value T, ok bool) *T {
	if !ok {
		return nil
	}

	return &value
}

func makeDraft(kind models.TransferKind, row Row, tenant tenancy.Tenant, location *time.Location, known *directory) (*draft, map[string]string) {
	c := &cells{row: row, issues: map[string]string{}}
	d := &draft{}

	switch kind {
	case models.TransferCompanies:
		d.name = c.requiredText("name", 256)
		d.website = c.website("website")
		d.email = c.email("email")
		d.phone = c.phone("phone")
		d.city = c.text("city", 128)
		d.country = c.country("country")
		d.ownerID = c.reference("owner", known.members, "member")
		d.tags = c.tags("tags")
		d.notes = c.text("notes", 10_000)
	case models.TransferContacts:
		d.firstName = c.requiredText("first_name", 128)
		d.lastName = c.text("last_name", 128)
		d.jobTitle = c.text("job_title", 128)
		d.email = c.email("email")
		d.phone = c.phone("phone")
		d.companyID = c.reference("company", known.companies, "company")
		d.partnerID = c.reference("partner", known.partners, "partner")
		d.ownerID = c.reference("owner", known.members, "member")
		d.tags = c.tags("tags")
		d.notes = c.text("notes", 10_000)
	case models.TransferPartners:
		d.name = c.requiredText("name", 256)
		d.partnerStatus = optional(choose(c, "status", partnerStatuses, "prospect, onboarding, active, paused or ended"))
		d.commissionBps = c.percent("commission")
		d.website = c.website("website")
		d.email = c.email("email")
		d.phone = c.phone("phone")
		d.city = c.text("city", 128)
		d.country = c.country("country")
		d.ownerID = c.reference("owner", known.members, "member")
		d.joinedOn = c.date("joined_on")
		d.notes = c.text("notes", 10_000)
	case models.TransferProducts:
		d.code = upper(c.requiredText("code", 32))
		d.name = c.requiredText("name", 128)
		d.description = c.text("description", 10_000)
		d.price = c.money("price", tenant.Currency)
		d.billingPeriod = optional(choose(c, "billing_period", billingPeriods, "one-off, monthly, quarterly or yearly"))
	case models.TransferDeals:
		var pipeline *pipelineNames
		if name, ok := c.raw("pipeline"); ok {
			if index, found := known.pipelines[strings.ToLower(name)]; found {
				pipeline = &known.pipelineList[index]
			} else {
				c.flag("pipeline", fmt.Sprintf("No pipeline called %s.", name))
			}
		} else if len(known.pipelineList) > 0 {
			pipeline = &known.pipelineList[0]
		}

		var stageID *uuid.UUID
		_, hasStage := c.raw("stage")
		if pipeline != nil {
			if hasStage {
				stageID = c.reference("stage", pipeline.stages, "stage in that pipeline")
			} else {
				stageID = pipeline.firstStage
			}
		}
		if pipeline != nil && stageID == nil && !hasStage {
			c.flag("stage", "That pipeline has no stages.")
		}

		status, ok := choose(c, "status", dealStatuses, "open, won or lost")
		if !ok {
			status = models.DealOpen
		}

		d.title = c.requiredText("title", 256)
		if pipeline != nil {
			d.pipelineID = pipeline.id
		}
		if stageID != nil {
			d.stageID = *stageID
		}
		d.value = c.money("value", tenant.Currency)
		d.expectedCloseOn = c.date("expected_close_on")
		d.dealStatus = status
		d.closedOn = c.date("closed_on")
		d.lostReason = c.text("lost_reason", 256)
		d.companyID = c.reference("company", known.companies, "company")
		d.contactID = c.reference("contact", known.contacts, "contact")
		d.partnerID = c.reference("partner", known.partners, "partner")
		d.ownerID = c.reference("owner", known.members, "member")
		d.description = c.text("description", 10_000)
	case models.TransferObjects:
		_ = c.requiredText("type", 64)
		d.objectTypeID = c.reference("type", known.objectTypes, "record type")
		d.name = c.requiredText("name", 256)
		d.ownerID = c.reference("owner", known.members, "member")
		d.companyID = c.reference("company", known.companies, "company")
		d.contactID = c.reference("contact", known.contacts, "contact")
		d.dealID = c.reference("deal", known.deals, "deal")
		d.notes = c.text("notes", 20000)
		if raw := c.text("fields", 20000); raw != nil {
			if err := json.Unmarshal([]byte(*raw), &d.objectValues); err != nil || len(d.objectValues) > 100 {
				c.flag("fields", "Use JSON with field keys and arrays of text values.")
			}
		}
	case models.TransferActivities:
		activityKind, hasKind := choose(c, "kind", activityKinds, "note, call, meeting, email or task")
		if _, ok := c.raw("kind"); !ok {
			c.flag("kind", "Required.")
		}
		dueAt := c.moment("due_at", location)
		if _, ok := c.raw("due_at"); hasKind && activityKind == models.ActivityTask && dueAt == nil && !ok {
			c.flag("due_at", "Tasks need a due date.")
		}
		if !hasKind {
			activityKind = models.ActivityNote
		}

		d.activityKind = activityKind
		d.subject = c.requiredText("subject", 256)
		d.body = c.text("body", 20_000)
		d.dueAt = dueAt
		if done := c.yesNo("done"); done != nil {
			d.done = *done
		}
		d.assigneeID = c.reference("assignee", known.members, "member")
		d.dealID = c.reference("deal", known.deals, "deal")
		d.companyID = c.reference("company", known.companies, "company")
		d.contactID = c.reference("contact", known.contacts, "contact")
		d.partnerID = c.reference("partner", known.partners, "partner")
	default:
		return nil, map[string]string{}
	}

	if len(c.issues) > 0 {
		return nil, c.issues
	}

	return d, c.issues
}

func matchKey(kind models.TransferKind, row Row) (string, bool) {
	key, ok := MatchesExisting(kind)
	if !ok {
		return "", false
	}
	value, ok := row[key]
	if !ok || value == nil || strings.TrimSpace(*value) == "" {
		return "", false
	}
	if kind == models.TransferProducts {
		return upper(strings.TrimSpace(*value)), true
	}

	return strings.ToLower(strings.TrimSpace(*value)), true
}

func existing(kind models.TransferKind, key string, known *directory, contactsByEmail names) *uuid.UUID {
	var table names
	switch kind {
	case models.TransferCompanies:
		table = known.companies
	case models.TransferPartners:
		table = known.partners
	case models.TransferProducts:
		table = known.products
	case models.TransferContacts:
		table = contactsByEmail
	default:
		return nil
	}

	id, problem := table.resolve(key, "")
	if problem != "" {
		return nil
	}

	return &id
}

type planned struct {
	check  RowCheck
	draft  *draft
	target *uuid.UUID
}

func plan(ctx context.Context, kind models.TransferKind, rows []Row, mode MatchMode, tenant tenancy.Tenant) ([]planned, error) {
	known, err := loadDirectory(ctx, tenant)
	if err != nil {
		return nil, err
	}

	contactsByEmail := names{}
	if kind == models.TransferContacts {
		contacts, err := model.Query[models.Contact]().
			WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveContacts).
			WhereNotNull("email").Get(ctx)
		if err != nil {
			return nil, err
		}
		for _, contact := range contacts {
			if contact.Email != nil {
				contactsByEmail.add(*contact.Email, contact.ID)
			}
		}
	}

	fieldsByType := map[uuid.UUID][]models.CustomField{}

	location, err := time.LoadLocation(tenant.Timezone)
	if err != nil || tenant.Timezone == "" || tenant.Timezone == "Local" {
		location = nil
	}

	matchField, matches := MatchesExisting(kind)
	firstSeen := map[string]int{}
	result := make([]planned, 0, len(rows))
	for index, row := range rows {
		if skip, ok := row["_skip"]; ok && skip != nil && *skip == "1" {
			result = append(result, planned{check: RowCheck{Outcome: OutcomeSkip, Issues: map[string]string{}}})
			continue
		}

		d, issues := makeDraft(kind, row, tenant, location, &known)
		if d != nil && d.objectTypeID != nil && len(d.objectValues) > 0 {
			fieldType := *d.objectTypeID
			fields, known := fieldsByType[fieldType]
			if !known {
				fields, err = records.ObjectFields(ctx, tenant, fieldType)
				if err != nil {
					return nil, err
				}
				fieldsByType[fieldType] = fields
			}
			values, problem := resolveObjectFields(tenant, fields, d.objectValues)
			if problem != "" {
				issues["fields"] = problem
			} else {
				d.objectValues = values
			}
		}
		key, hasKey := matchKey(kind, row)
		if hasKey && matches {
			if first, seen := firstSeen[key]; seen {
				issues[matchField] = fmt.Sprintf("Same as row %d. Keep one of them.", first+1)
			}
		}
		if _, seen := firstSeen[key]; hasKey && !seen {
			firstSeen[key] = index
		}

		var target *uuid.UUID
		if hasKey {
			target = existing(kind, key, &known, contactsByEmail)
		}

		outcome := OutcomeNew
		switch {
		case len(issues) > 0:
			outcome = OutcomeIssue
		case target != nil && mode == MatchSkip:
			outcome = OutcomeSkip
		case target != nil:
			outcome = OutcomeUpdate
		}
		if outcome == OutcomeIssue {
			d = nil
		}

		result = append(result, planned{check: RowCheck{Outcome: outcome, Issues: issues}, draft: d, target: target})
	}

	return result, nil
}

func countOutcomes(steps []planned) Counts {
	var counts Counts
	for _, step := range steps {
		switch step.check.Outcome {
		case OutcomeNew:
			counts.New++
		case OutcomeUpdate:
			counts.Update++
		case OutcomeSkip:
			counts.Skip++
		case OutcomeIssue:
			counts.Issue++
		}
	}

	return counts
}

func resolveObjectFields(tenant tenancy.Tenant, fields []models.CustomField, values map[string][]string) (map[string][]string, string) {
	keyed := make(map[string][]string, len(values))
	for key, submitted := range values {
		index := slices.IndexFunc(fields, func(field models.CustomField) bool {
			return field.Key == key || field.ID.String() == key
		})
		if index < 0 {
			return nil, fmt.Sprintf("No field with key %q on this record type.", key)
		}
		field := fields[index]
		if err := records.CheckValue(tenant, field, submitted); err != nil {
			return nil, field.Label + ": " + err.Error()
		}
		keyed[field.ID.String()] = submitted
	}
	return keyed, ""
}

func Check(ctx context.Context, kind models.TransferKind, rows []Row, mode MatchMode, tenant tenancy.Tenant) (Review, error) {
	steps, err := plan(ctx, kind, rows, mode, tenant)
	if err != nil {
		return Review{}, err
	}

	review := Review{Rows: make([]RowCheck, len(steps)), Counts: countOutcomes(steps)}
	for index, step := range steps {
		review.Rows[index] = step.check
	}

	return review, nil
}

type Committed struct {
	Import *models.Import
	Counts Counts
}

func Commit(ctx context.Context, kind models.TransferKind, fileName string, rows []Row, mode MatchMode, tenant tenancy.Tenant) (Committed, error) {
	ctx, span := tracing.Start(ctx, "transfer.commit",
		"workspace.id", tenant.WorkspaceID.String(),
		"transfer.kind", string(kind),
		"transfer.rows", len(rows),
	)
	defer span.End()

	steps, err := plan(ctx, kind, rows, mode, tenant)
	if err != nil {
		return Committed{}, err
	}

	counts := countOutcomes(steps)
	if counts.Issue > 0 || counts.New+counts.Update == 0 {
		return Committed{Counts: counts}, nil
	}

	imported := models.Import{
		WorkspaceID: tenant.WorkspaceID,
		Kind:        kind,
		FileName:    fileName,
		ImporterID:  tenant.UserID,
	}
	if err := model.Create(ctx, &imported); err != nil {
		return Committed{}, err
	}

	for _, step := range steps {
		if step.draft == nil {
			continue
		}
		switch step.check.Outcome {
		case OutcomeNew:
			err = insert(ctx, kind, step.draft, tenant, imported.ID)
		case OutcomeUpdate:
			if step.target != nil {
				err = revise(ctx, kind, step.draft, *step.target, tenant)
			}
		}
		if err != nil {
			return Committed{}, err
		}
	}

	err = model.Update(ctx, &imported, db.Values{
		"created_count": int32(counts.New),
		"updated_count": int32(counts.Update),
		"skipped_count": int32(counts.Skip),
	})
	if err != nil {
		return Committed{}, err
	}

	return Committed{Import: &imported, Counts: counts}, nil
}

func insert(ctx context.Context, kind models.TransferKind, d *draft, tenant tenancy.Tenant, importID uuid.UUID) error {
	workspaceID := tenant.WorkspaceID

	switch kind {
	case models.TransferCompanies:
		company := models.Company{
			WorkspaceID: workspaceID, Name: d.name, Website: d.website, Email: d.email, Phone: d.phone,
			City: d.city, Country: d.country, OwnerID: d.ownerID, Notes: d.notes, ImportID: &importID,
		}
		if err := model.Create(ctx, &company); err != nil {
			return err
		}
		return attachCompanyTags(ctx, tenant, company.ID, d.tags)
	case models.TransferContacts:
		return model.Create(ctx, &models.Contact{
			WorkspaceID: workspaceID, FirstName: d.firstName, LastName: d.lastName, JobTitle: d.jobTitle,
			Email: d.email, Phone: d.phone, CompanyID: d.companyID, PartnerID: d.partnerID,
			OwnerID: d.ownerID, Notes: d.notes, ImportID: &importID,
		})
	case models.TransferPartners:
		status := models.PartnerProspect
		if d.partnerStatus != nil {
			status = *d.partnerStatus
		}
		commission := int32(0)
		if d.commissionBps != nil {
			commission = *d.commissionBps
		}
		return model.Create(ctx, &models.Partner{
			WorkspaceID: workspaceID, Name: d.name, Status: status, CommissionBps: commission,
			Website: d.website, Email: d.email, Phone: d.phone, City: d.city, Country: d.country,
			OwnerID: d.ownerID, JoinedOn: d.joinedOn, Notes: d.notes, ImportID: &importID,
		})
	case models.TransferProducts:
		price := int64(0)
		if d.price != nil {
			price = d.price.Minor
		}
		period := models.BillingOneOff
		if d.billingPeriod != nil {
			period = *d.billingPeriod
		}
		return model.Create(ctx, &models.Product{
			WorkspaceID: workspaceID, Name: d.name, Code: d.code, Description: d.description,
			PriceMinor: price, Currency: tenant.Currency, BillingPeriod: period, ImportID: &importID,
		})
	case models.TransferDeals:
		return insertDeal(ctx, d, tenant, importID)
	case models.TransferObjects:
		owner := d.ownerID
		if owner == nil {
			owner = &tenant.UserID
		}
		object := models.Object{WorkspaceID: workspaceID, ObjectTypeID: *d.objectTypeID, Name: d.name, OwnerID: owner, CompanyID: d.companyID,
			ContactID: d.contactID, DealID: d.dealID, Notes: d.notes, ImportID: &importID}
		if err := model.Create(ctx, &object); err != nil {
			return err
		}
		if len(d.objectValues) != 0 {
			return records.SaveValues(ctx, tenant, models.EntityObject, object.ID, d.objectValues)
		}
		return nil
	case models.TransferActivities:
		isTask := d.activityKind == models.ActivityTask || d.dueAt != nil
		assigneeID := d.assigneeID
		if isTask && assigneeID == nil {
			assigneeID = &tenant.UserID
		}
		var completedAt *time.Time
		if !isTask || d.done {
			completedAt = new(date.Now(ctx))
		}
		return model.Create(ctx, &models.Activity{
			WorkspaceID: workspaceID, Kind: d.activityKind, Subject: d.subject, Body: d.body, DueAt: d.dueAt,
			CompletedAt: completedAt, AssigneeID: assigneeID, CreatorID: tenant.UserID, DealID: d.dealID,
			CompanyID: d.companyID, ContactID: d.contactID, PartnerID: d.partnerID, ImportID: &importID,
		})
	}

	return nil
}

func insertDeal(ctx context.Context, d *draft, tenant tenancy.Tenant, importID uuid.UUID) error {
	ownerID := tenant.UserID
	if d.ownerID != nil {
		ownerID = *d.ownerID
	}
	value := int64(0)
	if d.value != nil {
		value = d.value.Minor
	}

	deal := models.Deal{
		WorkspaceID:     tenant.WorkspaceID,
		PipelineID:      d.pipelineID,
		PipelineStageID: d.stageID,
		Title:           d.title,
		CompanyID:       d.companyID,
		ContactID:       d.contactID,
		PartnerID:       d.partnerID,
		OwnerID:         ownerID,
		ValueMinor:      value,
		Currency:        tenant.Currency,
		ExpectedCloseOn: d.expectedCloseOn,
		StageEnteredAt:  date.Now(ctx),
		Description:     d.description,
		ImportID:        &importID,
	}
	if err := model.Create(ctx, &deal); err != nil {
		return err
	}
	if err := actions.RecordOpening(ctx, deal, tenant.UserID); err != nil {
		return err
	}

	var closed models.Deal
	var err error
	switch d.dealStatus {
	case models.DealWon:
		closed, err = actions.Win(ctx, deal, nil, tenant.UserID)
	case models.DealLost:
		closed, err = actions.Lose(ctx, deal, d.lostReason, tenant.UserID)
	default:
		return nil
	}
	if err != nil {
		return err
	}

	if d.closedOn == nil {
		return nil
	}
	location, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		return err
	}

	return model.Update(ctx, &closed, db.Values{"closed_at": d.closedOn.In(location).UTC()})
}

func revise(ctx context.Context, kind models.TransferKind, d *draft, target uuid.UUID, tenant tenancy.Tenant) error {
	changes := db.Values{}

	switch kind {
	case models.TransferCompanies:
		setPresent(changes, "website", d.website)
		setPresent(changes, "email", d.email)
		setPresent(changes, "phone", d.phone)
		setPresent(changes, "city", d.city)
		setPresent(changes, "country", d.country)
		setPresent(changes, "owner_id", d.ownerID)
		setPresent(changes, "notes", d.notes)
		if len(changes) > 0 {
			if err := reviseRecord[models.Company](ctx, tenant, target, changes); err != nil {
				return err
			}
		}
		return attachCompanyTags(ctx, tenant, target, d.tags)
	case models.TransferContacts:
		changes["first_name"] = d.firstName
		setPresent(changes, "last_name", d.lastName)
		setPresent(changes, "job_title", d.jobTitle)
		setPresent(changes, "phone", d.phone)
		setPresent(changes, "company_id", d.companyID)
		setPresent(changes, "partner_id", d.partnerID)
		setPresent(changes, "owner_id", d.ownerID)
		setPresent(changes, "notes", d.notes)
		return reviseRecord[models.Contact](ctx, tenant, target, changes)
	case models.TransferPartners:
		setPresent(changes, "status", d.partnerStatus)
		setPresent(changes, "commission_bps", d.commissionBps)
		setPresent(changes, "website", d.website)
		setPresent(changes, "email", d.email)
		setPresent(changes, "phone", d.phone)
		setPresent(changes, "city", d.city)
		setPresent(changes, "country", d.country)
		setPresent(changes, "owner_id", d.ownerID)
		setPresent(changes, "joined_on", d.joinedOn)
		setPresent(changes, "notes", d.notes)
		return reviseRecord[models.Partner](ctx, tenant, target, changes)
	case models.TransferProducts:
		changes["name"] = d.name
		setPresent(changes, "description", d.description)
		if d.price != nil {
			changes["price_minor"] = d.price.Minor
		}
		setPresent(changes, "billing_period", d.billingPeriod)
		return reviseRecord[models.Product](ctx, tenant, target, changes)
	}

	return nil
}

func setPresent[T any](changes db.Values, column string, value *T) {
	if value != nil {
		changes[column] = *value
	}
}

func reviseRecord[M any](ctx context.Context, tenant tenancy.Tenant, target uuid.UUID, changes db.Values) error {
	record, err := model.Query[M]().
		WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", target).First(ctx)
	if err != nil {
		return err
	}

	return model.Update(ctx, &record, changes)
}

func attachCompanyTags(ctx context.Context, tenant tenancy.Tenant, companyID uuid.UUID, names []string) error {
	for _, name := range names {
		tag, err := records.EnsureTag(ctx, tenant, name)
		if err != nil {
			return err
		}
		exists, err := model.Query[models.Tagging]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("tag_id", tag.ID).
			WhereEq("company_id", companyID).
			Exists(ctx)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if err := model.Create(ctx, &models.Tagging{
			WorkspaceID: tenant.WorkspaceID,
			TagID:       tag.ID,
			CompanyID:   &companyID,
		}); err != nil {
			return err
		}
	}
	return nil
}

type Undone struct {
	Removed int `json:"removed"`
	Kept    int `json:"kept"`
}

func Undo(ctx context.Context, imported models.Import, tenant tenancy.Tenant) (Undone, error) {
	ctx, span := tracing.Start(ctx, "transfer.undo",
		"workspace.id", tenant.WorkspaceID.String(),
		"transfer.kind", string(imported.Kind),
		"import.id", imported.ID.String(),
	)
	defer span.End()

	workspaceID := tenant.WorkspaceID
	var undone Undone
	now := func() db.Values { return db.Values{"deleted_at": date.Now(ctx)} }

	if imported.Kind == models.TransferObjects {
		objects, err := model.Query[models.Object]().WhereEq("workspace_id", workspaceID).
			WhereEq("import_id", imported.ID).Scope(models.LiveObjects).Get(ctx)
		if err != nil {
			return undone, err
		}
		for _, object := range objects {
			inUse, err := model.Query[models.Activity]().WhereEq("workspace_id", workspaceID).
				WhereEq("object_id", object.ID).Scope(models.LiveActivities).Exists(ctx)
			if err != nil {
				return undone, err
			}
			if inUse {
				undone.Kept++
				continue
			}
			if err := model.Update(ctx, &object, now()); err != nil {
				return undone, err
			}
			undone.Removed++
		}
	}

	activities, err := model.Query[models.Activity]().
		WhereEq("workspace_id", workspaceID).WhereEq("import_id", imported.ID).Scope(models.LiveActivities).Get(ctx)
	if err != nil {
		return undone, err
	}
	for _, activity := range activities {
		if err := model.Update(ctx, &activity, now()); err != nil {
			return undone, err
		}
		undone.Removed++
	}

	deals, err := model.Query[models.Deal]().
		WhereEq("workspace_id", workspaceID).WhereEq("import_id", imported.ID).Scope(models.LiveDeals).Get(ctx)
	if err != nil {
		return undone, err
	}
	for _, deal := range deals {
		removed := now()
		if err := actions.VoidUnpaidCommissions(ctx, deal, removed["deleted_at"].(time.Time)); err != nil {
			return undone, err
		}
		if err := model.Update(ctx, &deal, removed); err != nil {
			return undone, err
		}
		undone.Removed++
	}

	inUse := func(column string, id uuid.UUID, withContacts bool) (bool, error) {
		used, err := model.Query[models.Deal]().
			WhereEq("workspace_id", workspaceID).WhereEq(column, id).Scope(models.LiveDeals).Exists(ctx)
		if err != nil || used || !withContacts {
			return used, err
		}
		return model.Query[models.Contact]().
			WhereEq("workspace_id", workspaceID).WhereEq(column, id).Scope(models.LiveContacts).Exists(ctx)
	}

	contacts, err := model.Query[models.Contact]().
		WhereEq("workspace_id", workspaceID).WhereEq("import_id", imported.ID).Scope(models.LiveContacts).Get(ctx)
	if err != nil {
		return undone, err
	}
	for _, contact := range contacts {
		used, err := inUse("contact_id", contact.ID, false)
		if err != nil {
			return undone, err
		}
		if used {
			undone.Kept++
			continue
		}
		if err := model.Update(ctx, &contact, now()); err != nil {
			return undone, err
		}
		undone.Removed++
	}

	partners, err := model.Query[models.Partner]().
		WhereEq("workspace_id", workspaceID).WhereEq("import_id", imported.ID).Scope(models.LivePartners).Get(ctx)
	if err != nil {
		return undone, err
	}
	for _, partner := range partners {
		used, err := inUse("partner_id", partner.ID, true)
		if err != nil {
			return undone, err
		}
		if used {
			undone.Kept++
			continue
		}
		if err := model.Update(ctx, &partner, now()); err != nil {
			return undone, err
		}
		undone.Removed++
	}

	companies, err := model.Query[models.Company]().
		WhereEq("workspace_id", workspaceID).WhereEq("import_id", imported.ID).Scope(models.LiveCompanies).Get(ctx)
	if err != nil {
		return undone, err
	}
	for _, company := range companies {
		used, err := inUse("company_id", company.ID, true)
		if err != nil {
			return undone, err
		}
		if used {
			undone.Kept++
			continue
		}
		if err := model.Update(ctx, &company, now()); err != nil {
			return undone, err
		}
		undone.Removed++
	}

	products, err := model.Query[models.Product]().
		WhereEq("workspace_id", workspaceID).WhereEq("import_id", imported.ID).Scope(models.ActiveProducts).Get(ctx)
	if err != nil {
		return undone, err
	}
	for _, product := range products {
		if err := model.Update(ctx, &product, db.Values{"archived_at": date.Now(ctx)}); err != nil {
			return undone, err
		}
		undone.Removed++
	}

	err = model.Update(ctx, &imported, db.Values{"undone_at": date.Now(ctx)})

	return undone, err
}

type Exporter struct {
	tenant   tenancy.Tenant
	location *time.Location
}

func NewExporter(tenant tenancy.Tenant) Exporter {
	location, err := time.LoadLocation(tenant.Timezone)
	if err != nil || tenant.Timezone == "" || tenant.Timezone == "Local" {
		location = nil
	}

	return Exporter{tenant: tenant, location: location}
}

func (e Exporter) moment(value *time.Time) any {
	if value == nil || e.location == nil {
		return nil
	}

	return value.In(e.location).Format("2006-01-02 15:04")
}

func day(value *date.Date) any {
	if value == nil {
		return nil
	}

	return value.String()
}

func amount(minor int64, currency string) any {
	return float64(minor) / math.Pow(10, float64(money.Exponent(currency)))
}

func percent(bps int32) any {
	return float64(bps) / 100
}

func text(value *string) any {
	if value == nil {
		return nil
	}

	return *value
}

func userEmail(value *models.User) any {
	if value == nil {
		return nil
	}

	return value.Email
}

func companyName(value *models.Company) any {
	if value == nil {
		return nil
	}

	return value.Name
}

func partnerName(value *models.Partner) any {
	if value == nil {
		return nil
	}

	return value.Name
}

func contactLabel(value *models.Contact) any {
	if value == nil {
		return nil
	}
	if value.Email != nil {
		return *value.Email
	}

	return value.FullName()
}

func labelOf[T comparable](options []option[T], value T) string {
	for _, candidate := range options {
		if candidate.value == value {
			first, size := utf8.DecodeRuneInString(candidate.name)
			return upper(string(first)) + candidate.name[size:]
		}
	}

	return ""
}

func (e Exporter) Companies(records []models.Company) Table {
	table := Table{Headers: []string{"ID", "Name", "Website", "Email", "Phone", "City", "Country", "Owner", "Notes", "Created"}}
	for _, record := range records {
		table.Rows = append(table.Rows, []any{
			record.ID.String(), record.Name, text(record.Website), text(record.Email), text(record.Phone),
			text(record.City), text(record.Country), userEmail(record.Owner), text(record.Notes), e.moment(&record.CreatedAt),
		})
	}

	return table
}

func (e Exporter) partnered(table Table) Table {
	column := slices.Index(table.Headers, "Partner")
	if e.tenant.Partners || column < 0 {
		return table
	}
	table.Headers = slices.Delete(slices.Clone(table.Headers), column, column+1)
	for index, row := range table.Rows {
		table.Rows[index] = slices.Delete(row, column, column+1)
	}

	return table
}

func (e Exporter) Contacts(records []models.Contact) Table {
	table := Table{Headers: []string{"ID", "First name", "Last name", "Job title", "Email", "Phone", "Company", "Partner", "Owner", "Notes", "Created"}}
	for _, record := range records {
		table.Rows = append(table.Rows, []any{
			record.ID.String(), record.FirstName, text(record.LastName), text(record.JobTitle), text(record.Email),
			text(record.Phone), companyName(record.Company), partnerName(record.Partner),
			userEmail(record.Owner), text(record.Notes), e.moment(&record.CreatedAt),
		})
	}

	return e.partnered(table)
}

func (e Exporter) Partners(records []models.Partner) Table {
	table := Table{Headers: []string{"ID", "Name", "Status", "Commission %", "Website", "Email", "Phone", "City", "Country", "Owner", "Joined", "Notes", "Created"}}
	for _, record := range records {
		table.Rows = append(table.Rows, []any{
			record.ID.String(), record.Name, labelOf(partnerStatuses, record.Status), percent(record.CommissionBps),
			text(record.Website), text(record.Email), text(record.Phone), text(record.City), text(record.Country),
			userEmail(record.Owner), day(record.JoinedOn), text(record.Notes), e.moment(&record.CreatedAt),
		})
	}

	return table
}

func (e Exporter) Products(records []models.Product) Table {
	table := Table{Headers: []string{"ID", "Name", "Code", "Description", "Price", "Currency", "Billing period", "Archived", "Created"}}
	for _, record := range records {
		table.Rows = append(table.Rows, []any{
			record.ID.String(), record.Name, record.Code, text(record.Description), amount(record.PriceMinor, record.Currency),
			record.Currency, labelOf(billingPeriods, record.BillingPeriod), record.ArchivedAt != nil, e.moment(&record.CreatedAt),
		})
	}

	return table
}

func (e Exporter) Deals(records []models.Deal) Table {
	table := Table{Headers: []string{"ID", "Title", "Pipeline", "Stage", "Value", "Currency", "Expected close", "Status", "Closed on", "Lost reason", "Company", "Contact", "Partner", "Owner", "Description", "Created"}}
	for _, record := range records {
		var closedOn, pipeline, stage any
		if record.ClosedAt != nil && e.location != nil {
			closedOn = date.Of(record.ClosedAt.In(e.location)).String()
		}
		if record.Pipeline != nil {
			pipeline = record.Pipeline.Name
		}
		if record.PipelineStage != nil {
			stage = record.PipelineStage.Name
		}
		table.Rows = append(table.Rows, []any{
			record.ID.String(), record.Title, pipeline, stage, amount(record.ValueMinor, record.Currency), record.Currency,
			day(record.ExpectedCloseOn), labelOf(dealStatuses, record.Status), closedOn, text(record.LostReason),
			companyName(record.Company), contactLabel(record.Contact), partnerName(record.Partner),
			userEmail(record.Owner), text(record.Description), e.moment(&record.CreatedAt),
		})
	}

	return e.partnered(table)
}

func (e Exporter) Activities(records []models.Activity) Table {
	table := Table{Headers: []string{"ID", "Type", "Subject", "Details", "Due", "Done", "Assignee", "Deal", "Company", "Contact", "Partner", "Created"}}
	for _, record := range records {
		var deal any
		if record.Deal != nil {
			deal = record.Deal.Title
		}
		table.Rows = append(table.Rows, []any{
			record.ID.String(), labelOf(activityKinds, record.Kind), record.Subject, text(record.Body), e.moment(record.DueAt),
			record.CompletedAt != nil, userEmail(record.Assignee), deal, companyName(record.Company),
			contactLabel(record.Contact), partnerName(record.Partner), e.moment(&record.CreatedAt),
		})
	}

	return e.partnered(table)
}

func (e Exporter) Commissions(records []models.Commission) Table {
	table := Table{Headers: []string{"ID", "Partner", "Deal", "Base", "Rate %", "Amount", "Currency", "Status", "Reference", "Approved", "Paid", "Voided", "Created"}}
	for _, record := range records {
		var deal any
		if record.Deal != nil {
			deal = record.Deal.Title
		}
		table.Rows = append(table.Rows, []any{
			record.ID.String(), partnerName(record.Partner), deal, amount(record.BaseMinor, record.Currency),
			percent(record.RateBps), amount(record.AmountMinor, record.Currency), record.Currency, string(record.Status),
			text(record.Reference), e.moment(record.ApprovedAt), e.moment(record.PaidAt), e.moment(record.VoidedAt),
			e.moment(&record.CreatedAt),
		})
	}

	return table
}

func FileName(ctx context.Context, kind models.TransferKind, workspace string, format Format) string {
	return fmt.Sprintf("%s-%s-%s.%s", workspace, kind.Label(), date.Now(ctx).UTC().Format("20060102"), format.Extension())
}

func Download(r *web.Request, tenant tenancy.Tenant, kind models.TransferKind, format Format, table Table) *web.Response {
	contents, err := Write(format, table)
	if err != nil {
		return web.Fail(err)
	}

	return web.Attachment(FileName(r, kind, tenant.Slug, format), bytes.NewReader(contents))
}

func upper(text string) string {
	return cases.Upper(language.Und).String(text)
}
