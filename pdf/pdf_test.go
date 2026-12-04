package pdf

import "testing"

func TestASubsetKeepsTheGlyphsItUsesAndTheirParts(t *testing.T) {
	typeface := faceOf(Regular)
	accented := typeface.glyph('ǽ')
	parts := typeface.components(accented)
	if len(parts) == 0 {
		t.Skip("this font draws ǽ without components")
	}

	subset, err := parseFace(typeface.subset([]uint16{accented}))
	if err != nil {
		t.Fatalf("the subset is not a readable font: %v", err)
	}
	for _, glyph := range append([]uint16{0, accented}, parts...) {
		if len(subset.outline(glyph)) != len(typeface.outline(glyph)) {
			t.Errorf("glyph %d lost its outline in the subset", glyph)
		}
	}
	if other := typeface.glyph('W'); len(subset.outline(other)) != 0 {
		t.Error("an unused glyph kept its outline")
	}
	if subset.numGlyphs != typeface.numGlyphs || subset.advance(accented) != typeface.advance(accented) {
		t.Error("glyph numbers or widths moved in the subset")
	}
}

func TestTextReadsBackWhatWasWritten(t *testing.T) {
	document := New()
	page := document.AddPage()
	page.Text(10, 10, Bold, 12, "Łódź – Привет €")
	page.Text(10, 30, Regular, 10, "中")

	if got := Text(document.Bytes()); got != "Łódź – Привет €\n?" {
		t.Errorf("read back %q", got)
	}
}
