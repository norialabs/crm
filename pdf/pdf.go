package pdf

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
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

//go:embed fonts/NotoSans-Regular.ttf fonts/NotoSans-Bold.ttf
var fontFiles embed.FS

var fontNames = [2]string{"NotoSans-Regular", "NotoSans-Bold"}

var (
	loadFonts sync.Once
	faces     [2]*face
)

func faceOf(font Font) *face {
	loadFonts.Do(func() {
		for index, name := range fontNames {
			data, err := fontFiles.ReadFile("fonts/" + name + ".ttf")
			if err != nil {
				panic(err)
			}
			parsed, err := parseFace(data)
			if err != nil {
				panic(fmt.Sprintf("read %s: %v", name, err))
			}
			faces[index] = parsed
		}
	})

	return faces[font]
}

type Document struct {
	pages []*Page
	used  [2]map[uint16]rune
}

type Page struct {
	document *Document
	content  bytes.Buffer
}

func New() *Document {
	return &Document{used: [2]map[uint16]rune{{0: 0}, {0: 0}}}
}

func (d *Document) AddPage() *Page {
	page := &Page{document: d}
	d.pages = append(d.pages, page)

	return page
}

func Width(text string, font Font, size float64) float64 {
	typeface := faceOf(font)
	total := 0
	for _, r := range text {
		total += typeface.advance(typeface.glyph(r))
	}

	return float64(total) * size / float64(typeface.unitsPerEm)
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
	typeface := faceOf(font)
	var hex strings.Builder
	for _, r := range text {
		glyph := typeface.glyph(r)
		if typeface.cmap[r] != glyph {
			r = typeface.runeOf(glyph)
		}
		p.document.used[font][glyph] = r
		fmt.Fprintf(&hex, "%04X", glyph)
	}
	fmt.Fprintf(&p.content, "BT /F%d %.2f Tf %.2f %.2f Td <%s> Tj ET\n", font+1, size, x, PageHeight-y, hex.String())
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
	object := func(body string) int {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
		return len(offsets)
	}
	stream := func(dictionary string, data []byte) int {
		return object(fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dictionary, len(data), data))
	}

	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	object("<< /Type /Catalog /Pages 2 0 R >>")
	offsets = append(offsets, 0)

	var fontRefs [2]int
	for index := range faces {
		fontRefs[index] = d.embedFont(Font(index), object, stream)
	}

	kids := make([]string, 0, len(d.pages))
	for _, page := range d.pages {
		contents := stream("", page.content.Bytes())
		kids = append(kids, fmt.Sprintf("%d 0 R", object(fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.0f %.0f] /Resources << /Font << /F1 %d 0 R /F2 %d 0 R >> >> /Contents %d 0 R >>",
			PageWidth, PageHeight, fontRefs[0], fontRefs[1], contents))))
	}

	pages := fmt.Sprintf("2 0 obj\n<< /Type /Pages /Kids [%s] /Count %d >>\nendobj\n", strings.Join(kids, " "), len(d.pages))
	offsets[1] = out.Len()
	out.WriteString(pages)

	start := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, start)

	return out.Bytes()
}

func (d *Document) embedFont(font Font, object func(string) int, stream func(string, []byte) int) int {
	typeface := faceOf(font)
	used := d.used[font]
	glyphs := make([]uint16, 0, len(used))
	for glyph := range used {
		glyphs = append(glyphs, glyph)
	}
	slices.Sort(glyphs)

	subset := typeface.subset(glyphs)
	var packed bytes.Buffer
	writer := zlib.NewWriter(&packed)
	_, _ = writer.Write(subset)
	_ = writer.Close()
	file := stream(fmt.Sprintf("/Filter /FlateDecode /Length1 %d", len(subset)), packed.Bytes())

	digest := sha256.Sum256(fmt.Append(nil, glyphs))
	tag := make([]byte, 6)
	for index := range tag {
		tag[index] = 'A' + digest[index]%26
	}
	name := string(tag) + "+" + fontNames[font]
	scale := func(value int) int { return value * 1000 / int(typeface.unitsPerEm) }

	descriptor := object(fmt.Sprintf(
		"<< /Type /FontDescriptor /FontName /%s /Flags 32 /FontBBox [%d %d %d %d] /ItalicAngle 0 /Ascent %d /Descent %d /CapHeight %d /StemV %d /FontFile2 %d 0 R >>",
		name, scale(typeface.box[0]), scale(typeface.box[1]), scale(typeface.box[2]), scale(typeface.box[3]),
		scale(typeface.ascent), scale(typeface.descent), scale(typeface.capHeight), 80+int(font)*60, file))

	var widths strings.Builder
	for _, glyph := range glyphs {
		fmt.Fprintf(&widths, "%d [%d] ", glyph, scale(typeface.advance(glyph)))
	}
	descendant := object(fmt.Sprintf(
		"<< /Type /Font /Subtype /CIDFontType2 /BaseFont /%s /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /FontDescriptor %d 0 R /DW 1000 /W [%s] /CIDToGIDMap /Identity >>",
		name, descriptor, strings.TrimSpace(widths.String())))

	toUnicode := stream("", toUnicodeMap(used, glyphs))

	return object(fmt.Sprintf("<< /Type /Font /Subtype /Type0 /BaseFont /%s /Encoding /Identity-H /DescendantFonts [%d 0 R] /ToUnicode %d 0 R >>",
		name, descendant, toUnicode))
}

func toUnicodeMap(used map[uint16]rune, glyphs []uint16) []byte {
	var out bytes.Buffer
	out.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n" +
		"/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n" +
		"/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")

	var mapped []uint16
	for _, glyph := range glyphs {
		if used[glyph] != 0 {
			mapped = append(mapped, glyph)
		}
	}
	for start := 0; start < len(mapped); start += 100 {
		block := mapped[start:min(start+100, len(mapped))]
		fmt.Fprintf(&out, "%d beginbfchar\n", len(block))
		for _, glyph := range block {
			var units strings.Builder
			for _, unit := range utf16.Encode([]rune{used[glyph]}) {
				fmt.Fprintf(&units, "%04X", unit)
			}
			fmt.Fprintf(&out, "<%04X> <%s>\n", glyph, units.String())
		}
		out.WriteString("endbfchar\n")
	}
	out.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend")

	return out.Bytes()
}

var textRun = regexp.MustCompile(`/F(\d) [\d.]+ Tf [\d.-]+ [\d.-]+ Td <([0-9A-F]*)> Tj`)

// Text reads back what this package wrote, one line per drawing call, for checking a document's content.
func Text(document []byte) string {
	var lines []string
	for _, match := range textRun.FindAllSubmatch(document, -1) {
		index, _ := strconv.Atoi(string(match[1]))
		typeface := faceOf(Font(index - 1))
		var line strings.Builder
		for at := 0; at+4 <= len(match[2]); at += 4 {
			glyph, _ := strconv.ParseUint(string(match[2][at:at+4]), 16, 16)
			line.WriteRune(typeface.runeOf(uint16(glyph)))
		}
		lines = append(lines, line.String())
	}

	return strings.Join(lines, "\n")
}

type face struct {
	data       []byte
	tables     map[string][]byte
	unitsPerEm uint16
	numGlyphs  uint16
	box        [4]int
	ascent     int
	descent    int
	capHeight  int
	advances   []uint16
	locations  []uint32
	cmap       map[rune]uint16
	reverse    map[uint16]rune
	fallback   uint16
}

func parseFace(data []byte) (*face, error) {
	if len(data) < 12 {
		return nil, fmt.Errorf("too short for a font")
	}
	typeface := &face{data: data, tables: map[string][]byte{}}
	count := int(binary.BigEndian.Uint16(data[4:]))
	for index := range count {
		record := data[12+16*index:]
		offset, length := binary.BigEndian.Uint32(record[8:]), binary.BigEndian.Uint32(record[12:])
		if int(offset+length) > len(data) {
			return nil, fmt.Errorf("table %s runs past the file", record[:4])
		}
		typeface.tables[string(record[:4])] = data[offset : offset+length]
	}
	for _, required := range []string{"head", "hhea", "hmtx", "maxp", "loca", "glyf", "cmap"} {
		if typeface.tables[required] == nil {
			return nil, fmt.Errorf("no %s table", required)
		}
	}

	head, hhea := typeface.tables["head"], typeface.tables["hhea"]
	typeface.unitsPerEm = binary.BigEndian.Uint16(head[18:])
	for index := range typeface.box {
		typeface.box[index] = int(int16(binary.BigEndian.Uint16(head[36+2*index:])))
	}
	typeface.ascent = int(int16(binary.BigEndian.Uint16(hhea[4:])))
	typeface.descent = int(int16(binary.BigEndian.Uint16(hhea[6:])))
	typeface.capHeight = typeface.ascent * 7 / 10
	if os2 := typeface.tables["OS/2"]; len(os2) >= 90 && binary.BigEndian.Uint16(os2) >= 2 {
		typeface.capHeight = int(int16(binary.BigEndian.Uint16(os2[88:])))
	}
	typeface.numGlyphs = binary.BigEndian.Uint16(typeface.tables["maxp"][4:])

	metrics := int(binary.BigEndian.Uint16(hhea[34:]))
	hmtx := typeface.tables["hmtx"]
	typeface.advances = make([]uint16, typeface.numGlyphs)
	for glyph := range int(typeface.numGlyphs) {
		at := min(glyph, metrics-1) * 4
		typeface.advances[glyph] = binary.BigEndian.Uint16(hmtx[at:])
	}

	loca := typeface.tables["loca"]
	long := binary.BigEndian.Uint16(head[50:]) == 1
	typeface.locations = make([]uint32, int(typeface.numGlyphs)+1)
	for glyph := range typeface.locations {
		if long {
			typeface.locations[glyph] = binary.BigEndian.Uint32(loca[4*glyph:])
		} else {
			typeface.locations[glyph] = uint32(binary.BigEndian.Uint16(loca[2*glyph:])) * 2
		}
	}

	if err := typeface.readCmap(); err != nil {
		return nil, err
	}
	typeface.fallback = typeface.cmap['?']

	return typeface, nil
}

func (f *face) readCmap() error {
	table := f.tables["cmap"]
	f.cmap, f.reverse = map[rune]uint16{}, map[uint16]rune{}
	add := func(r rune, glyph uint16) {
		if glyph == 0 {
			return
		}
		f.cmap[r] = glyph
		if existing, ok := f.reverse[glyph]; !ok || r < existing {
			f.reverse[glyph] = r
		}
	}

	var best []byte
	bestFormat := uint16(0)
	for index := range int(binary.BigEndian.Uint16(table[2:])) {
		record := table[4+8*index:]
		platform, encoding := binary.BigEndian.Uint16(record), binary.BigEndian.Uint16(record[2:])
		subtable := table[binary.BigEndian.Uint32(record[4:]):]
		format := binary.BigEndian.Uint16(subtable)
		unicode := platform == 0 || (platform == 3 && (encoding == 1 || encoding == 10))
		if unicode && (format == 12 || (format == 4 && bestFormat != 12)) {
			best, bestFormat = subtable, format
		}
	}

	switch bestFormat {
	case 12:
		groups := binary.BigEndian.Uint32(best[12:])
		for index := range groups {
			group := best[16+12*index:]
			first, last, glyph := binary.BigEndian.Uint32(group), binary.BigEndian.Uint32(group[4:]), binary.BigEndian.Uint32(group[8:])
			for code := first; code <= last; code++ {
				add(rune(code), uint16(glyph+code-first))
			}
		}
	case 4:
		segments := int(binary.BigEndian.Uint16(best[6:]) / 2)
		ends, starts := best[14:], best[16+2*segments:]
		deltas, ranges := best[16+4*segments:], best[16+6*segments:]
		for segment := range segments {
			end, start := binary.BigEndian.Uint16(ends[2*segment:]), binary.BigEndian.Uint16(starts[2*segment:])
			delta, rangeOffset := binary.BigEndian.Uint16(deltas[2*segment:]), binary.BigEndian.Uint16(ranges[2*segment:])
			for code := uint32(start); code <= uint32(end) && code != 0xFFFF; code++ {
				glyph := uint16(code) + delta
				if rangeOffset != 0 {
					at := 2*segment + int(rangeOffset) + 2*int(uint16(code)-start)
					value := binary.BigEndian.Uint16(ranges[at:])
					if value == 0 {
						continue
					}
					glyph = value + delta
				}
				add(rune(code), glyph)
			}
		}
	default:
		return fmt.Errorf("no Unicode character map")
	}

	return nil
}

func (f *face) glyph(r rune) uint16 {
	if glyph, ok := f.cmap[r]; ok {
		return glyph
	}

	return f.fallback
}

func (f *face) runeOf(glyph uint16) rune {
	if r, ok := f.reverse[glyph]; ok {
		return r
	}

	return '?'
}

func (f *face) advance(glyph uint16) int {
	if int(glyph) >= len(f.advances) {
		return 0
	}

	return int(f.advances[glyph])
}

func (f *face) outline(glyph uint16) []byte {
	start, end := f.locations[glyph], f.locations[glyph+1]
	if end <= start {
		return nil
	}

	return f.tables["glyf"][start:end]
}

func (f *face) components(glyph uint16) []uint16 {
	data := f.outline(glyph)
	if len(data) < 10 || int16(binary.BigEndian.Uint16(data)) >= 0 {
		return nil
	}

	var parts []uint16
	at := 10
	for at+4 <= len(data) {
		flags := binary.BigEndian.Uint16(data[at:])
		parts = append(parts, binary.BigEndian.Uint16(data[at+2:]))
		at += 4
		if flags&0x0001 != 0 {
			at += 4
		} else {
			at += 2
		}
		switch {
		case flags&0x0008 != 0:
			at += 2
		case flags&0x0040 != 0:
			at += 4
		case flags&0x0080 != 0:
			at += 8
		}
		if flags&0x0020 == 0 {
			break
		}
	}

	return parts
}

func (f *face) subset(glyphs []uint16) []byte {
	keep := map[uint16]bool{0: true}
	pending := slices.Clone(glyphs)
	for len(pending) > 0 {
		glyph := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if keep[glyph] && glyph != 0 {
			continue
		}
		keep[glyph] = true
		pending = append(pending, f.components(glyph)...)
	}

	var glyf bytes.Buffer
	loca := make([]byte, 4*(int(f.numGlyphs)+1))
	for glyph := range int(f.numGlyphs) {
		binary.BigEndian.PutUint32(loca[4*glyph:], uint32(glyf.Len()))
		if keep[uint16(glyph)] {
			glyf.Write(f.outline(uint16(glyph)))
			for glyf.Len()%4 != 0 {
				glyf.WriteByte(0)
			}
		}
	}
	binary.BigEndian.PutUint32(loca[4*int(f.numGlyphs):], uint32(glyf.Len()))

	head := slices.Clone(f.tables["head"])
	binary.BigEndian.PutUint32(head[8:], 0)
	binary.BigEndian.PutUint16(head[50:], 1)

	tables := map[string][]byte{"head": head, "hhea": f.tables["hhea"], "hmtx": f.tables["hmtx"], "maxp": f.tables["maxp"], "loca": loca, "glyf": glyf.Bytes()}
	for _, optional := range []string{"cvt ", "fpgm", "prep", "cmap", "OS/2"} {
		if table := f.tables[optional]; table != nil {
			tables[optional] = table
		}
	}

	return assemble(tables)
}

func assemble(tables map[string][]byte) []byte {
	tags := make([]string, 0, len(tables))
	for tag := range tables {
		tags = append(tags, tag)
	}
	sort.Strings(tags)

	power, shift := 1, 0
	for power*2 <= len(tags) {
		power, shift = power*2, shift+1
	}

	var out bytes.Buffer
	header := make([]byte, 12+16*len(tags))
	binary.BigEndian.PutUint32(header, 0x00010000)
	binary.BigEndian.PutUint16(header[4:], uint16(len(tags)))
	binary.BigEndian.PutUint16(header[6:], uint16(power*16))
	binary.BigEndian.PutUint16(header[8:], uint16(shift))
	binary.BigEndian.PutUint16(header[10:], uint16(len(tags)*16-power*16))
	out.Write(header)

	headAt := 0
	for index, tag := range tags {
		table := tables[tag]
		record := header[12+16*index:]
		copy(record, tag)
		binary.BigEndian.PutUint32(record[4:], checksum(table))
		binary.BigEndian.PutUint32(record[8:], uint32(out.Len()))
		binary.BigEndian.PutUint32(record[12:], uint32(len(table)))
		if tag == "head" {
			headAt = out.Len()
		}
		out.Write(table)
		for out.Len()%4 != 0 {
			out.WriteByte(0)
		}
	}

	font := out.Bytes()
	copy(font, header)
	binary.BigEndian.PutUint32(font[headAt+8:], 0xB1B0AFBA-checksum(font))

	return font
}

func checksum(data []byte) uint32 {
	var sum uint32
	for at := 0; at < len(data); at += 4 {
		var word [4]byte
		copy(word[:], data[at:])
		sum += binary.BigEndian.Uint32(word[:])
	}

	return sum
}
