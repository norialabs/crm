package pdf

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	PageWidth  = 595.0
	PageHeight = 842.0
)

type Font int

const (
	Regular Font = iota
	Bold
)

var regularWidths = [95]int{
	278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
	1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
	333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
	556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584,
}

var boldWidths = [95]int{
	278, 333, 474, 556, 556, 889, 722, 238, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 333, 333, 584, 584, 584, 611,
	975, 722, 722, 722, 722, 667, 611, 778, 722, 278, 556, 722, 611, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 333, 278, 333, 584, 556,
	333, 556, 611, 556, 611, 556, 333, 611, 611, 278, 278, 556, 278, 889, 611, 611,
	611, 611, 389, 556, 333, 611, 556, 778, 556, 556, 500, 389, 280, 389, 584,
}

type Document struct {
	pages []*Page
}

type Page struct {
	content bytes.Buffer
}

func New() *Document {
	return &Document{}
}

func (d *Document) AddPage() *Page {
	page := &Page{}
	d.pages = append(d.pages, page)

	return page
}

func Width(text string, font Font, size float64) float64 {
	widths := regularWidths
	if font == Bold {
		widths = boldWidths
	}

	total := 0
	for _, r := range text {
		if r >= 32 && r <= 126 {
			total += widths[r-32]
		} else {
			total += 556
		}
	}

	return float64(total) * size / 1000
}

func Wrap(text string, font Font, size, width float64) []string {
	var lines []string
	for _, paragraph := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := ""
		for _, word := range strings.Fields(paragraph) {
			candidate := strings.TrimSpace(line + " " + word)
			if line != "" && Width(candidate, font, size) > width {
				lines = append(lines, line)
				line = word
				continue
			}
			line = candidate
		}
		lines = append(lines, line)
	}

	return lines
}

func (p *Page) Text(x, y float64, font Font, size float64, text string) {
	fmt.Fprintf(&p.content, "BT /F%d %.2f Tf %.2f %.2f Td (%s) Tj ET\n", font+1, size, x, PageHeight-y, encode(text))
}

func (p *Page) TextRight(right, y float64, font Font, size float64, text string) {
	p.Text(right-Width(text, font, size), y, font, size, text)
}

func (p *Page) Line(x1, y1, x2, y2, width, gray float64) {
	fmt.Fprintf(&p.content, "%.2f G %.2f w %.2f %.2f m %.2f %.2f l S\n", gray, width, x1, PageHeight-y1, x2, PageHeight-y2)
}

func (p *Page) Fill(x, y, width, height, gray float64) {
	fmt.Fprintf(&p.content, "%.2f g %.2f %.2f %.2f %.2f re f 0 g\n", gray, x, PageHeight-y-height, width, height)
}

func (d *Document) Bytes() []byte {
	if len(d.pages) == 0 {
		d.AddPage()
	}

	var out bytes.Buffer
	var offsets []int
	object := func(body string) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}

	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	pagesID := 2
	firstPage := 5
	kids := make([]string, len(d.pages))
	for index := range d.pages {
		kids[index] = fmt.Sprintf("%d 0 R", firstPage+index*2)
	}

	object(fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pagesID))
	object(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(d.pages)))
	object("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	object("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	for index, page := range d.pages {
		object(fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %.0f %.0f] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>",
			pagesID, PageWidth, PageHeight, firstPage+index*2+1))
		object(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", page.content.Len(), page.content.String()))
	}

	start := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, start)

	return out.Bytes()
}

var winAnsiExtras = map[rune]byte{
	'€': 0x80, '‚': 0x82, 'ƒ': 0x83, '„': 0x84, '…': 0x85, '†': 0x86, '‡': 0x87, 'ˆ': 0x88, '‰': 0x89, 'Š': 0x8A,
	'‹': 0x8B, 'Œ': 0x8C, 'Ž': 0x8E, '‘': 0x91, '’': 0x92, '“': 0x93, '”': 0x94, '•': 0x95, '–': 0x96, '—': 0x97,
	'˜': 0x98, '™': 0x99, 'š': 0x9A, '›': 0x9B, 'œ': 0x9C, 'ž': 0x9E, 'Ÿ': 0x9F,
}

func encode(text string) string {
	var out strings.Builder
	for len(text) > 0 {
		r, size := utf8.DecodeRuneInString(text)
		text = text[size:]

		switch {
		case r == '\\' || r == '(' || r == ')':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r >= 32 && r <= 126:
			out.WriteRune(r)
		case r >= 0xA0 && r <= 0xFF:
			fmt.Fprintf(&out, "\\%03o", r)
		default:
			if code, ok := winAnsiExtras[r]; ok {
				fmt.Fprintf(&out, "\\%03o", code)
			} else {
				out.WriteByte('?')
			}
		}
	}

	return out.String()
}
