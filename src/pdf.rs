use std::collections::{BTreeMap, HashMap, HashSet};
use std::fmt::Write as _;
use std::io::Write as _;
use std::sync::LazyLock;

use flate2::Compression;
use flate2::write::ZlibEncoder;
use regex::bytes::Regex;
use sha2::{Digest, Sha256};

pub const PAGE_WIDTH: f64 = 595.0;
pub const PAGE_HEIGHT: f64 = 842.0;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Font {
    Regular,
    Bold,
}

impl Font {
    const ALL: [Font; 2] = [Font::Regular, Font::Bold];

    fn index(self) -> usize {
        match self {
            Font::Regular => 0,
            Font::Bold => 1,
        }
    }

    fn name(self) -> &'static str {
        match self {
            Font::Regular => "NotoSans-Regular",
            Font::Bold => "NotoSans-Bold",
        }
    }
}

static FACES: LazyLock<[Face; 2]> = LazyLock::new(|| {
    [
        Face::parse(include_bytes!("../resources/fonts/NotoSans-Regular.ttf")).expect("the regular font reads"),
        Face::parse(include_bytes!("../resources/fonts/NotoSans-Bold.ttf")).expect("the bold font reads"),
    ]
});

fn face_of(font: Font) -> &'static Face {
    &FACES[font.index()]
}

pub struct Document {
    pages: Vec<String>,
    used: [BTreeMap<u16, char>; 2],
}

pub struct Page<'a> {
    document: &'a mut Document,
    index: usize,
}

impl Default for Document {
    fn default() -> Self {
        Self::new()
    }
}

impl Document {
    pub fn new() -> Self {
        Self {
            pages: Vec::new(),
            used: [BTreeMap::from([(0, '\0')]), BTreeMap::from([(0, '\0')])],
        }
    }

    pub fn add_page(&mut self) -> Page<'_> {
        self.pages.push(String::new());
        let index = self.pages.len() - 1;
        Page { document: self, index }
    }

    pub fn page(&mut self, index: usize) -> Page<'_> {
        Page { document: self, index }
    }

    pub fn page_count(&self) -> usize {
        self.pages.len()
    }

    pub fn bytes(mut self) -> Vec<u8> {
        if self.pages.is_empty() {
            self.add_page();
        }

        let mut out: Vec<u8> = Vec::new();
        let mut offsets: Vec<usize> = Vec::new();

        out.extend_from_slice(b"%PDF-1.4\n%\xe2\xe3\xcf\xd3\n");
        object(&mut out, &mut offsets, b"<< /Type /Catalog /Pages 2 0 R >>");
        offsets.push(0);

        let mut font_refs = [0usize; 2];
        for font in Font::ALL {
            font_refs[font.index()] = self.embed_font(font, &mut out, &mut offsets);
        }

        let mut kids = Vec::with_capacity(self.pages.len());
        for content in &self.pages {
            let contents = stream(&mut out, &mut offsets, "", content.as_bytes());
            let page = format!(
                "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 {PAGE_WIDTH:.0} {PAGE_HEIGHT:.0}] /Resources << /Font << /F1 {} 0 R /F2 {} 0 R >> >> /Contents {contents} 0 R >>",
                font_refs[0], font_refs[1]
            );
            kids.push(format!("{} 0 R", object(&mut out, &mut offsets, page.as_bytes())));
        }

        offsets[1] = out.len();
        out.extend_from_slice(
            format!(
                "2 0 obj\n<< /Type /Pages /Kids [{}] /Count {} >>\nendobj\n",
                kids.join(" "),
                self.pages.len()
            )
            .as_bytes(),
        );

        let start = out.len();
        let mut xref = format!("xref\n0 {}\n0000000000 65535 f \n", offsets.len() + 1);
        for offset in &offsets {
            let _ = writeln!(xref, "{offset:010} 00000 n ");
        }
        let _ = write!(
            xref,
            "trailer\n<< /Size {} /Root 1 0 R >>\nstartxref\n{start}\n%%EOF\n",
            offsets.len() + 1
        );
        out.extend_from_slice(xref.as_bytes());
        out
    }

    fn embed_font(&self, font: Font, out: &mut Vec<u8>, offsets: &mut Vec<usize>) -> usize {
        let typeface = face_of(font);
        let used = &self.used[font.index()];
        let glyphs: Vec<u16> = used.keys().copied().collect();

        let subset = typeface.subset(&glyphs);
        let mut encoder = ZlibEncoder::new(Vec::new(), Compression::default());
        let _ = encoder.write_all(&subset);
        let packed = encoder.finish().unwrap_or_default();
        let file = stream(
            out,
            offsets,
            &format!("/Filter /FlateDecode /Length1 {}", subset.len()),
            &packed,
        );

        let listed = format!("{glyphs:?}").replace(',', "");
        let digest = Sha256::digest(listed.as_bytes());
        let tag: String = digest[..6].iter().map(|byte| char::from(b'A' + byte % 26)).collect();
        let name = format!("{tag}+{}", font.name());
        let units = i64::from(typeface.units_per_em);
        let scale = |value: i64| value * 1000 / units;

        let descriptor = format!(
            "<< /Type /FontDescriptor /FontName /{name} /Flags 32 /FontBBox [{} {} {} {}] /ItalicAngle 0 /Ascent {} /Descent {} /CapHeight {} /StemV {} /FontFile2 {file} 0 R >>",
            scale(typeface.bbox[0]),
            scale(typeface.bbox[1]),
            scale(typeface.bbox[2]),
            scale(typeface.bbox[3]),
            scale(typeface.ascent),
            scale(typeface.descent),
            scale(typeface.cap_height),
            80 + font.index() * 60,
        );
        let descriptor = object(out, offsets, descriptor.as_bytes());

        let mut widths = String::new();
        for glyph in &glyphs {
            let _ = write!(widths, "{glyph} [{}] ", scale(i64::from(typeface.advance(*glyph))));
        }
        let descendant = format!(
            "<< /Type /Font /Subtype /CIDFontType2 /BaseFont /{name} /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /FontDescriptor {descriptor} 0 R /DW 1000 /W [{}] /CIDToGIDMap /Identity >>",
            widths.trim()
        );
        let descendant = object(out, offsets, descendant.as_bytes());

        let to_unicode = stream(out, offsets, "", &to_unicode_map(used));

        let font_object = format!(
            "<< /Type /Font /Subtype /Type0 /BaseFont /{name} /Encoding /Identity-H /DescendantFonts [{descendant} 0 R] /ToUnicode {to_unicode} 0 R >>"
        );
        object(out, offsets, font_object.as_bytes())
    }
}

fn object(out: &mut Vec<u8>, offsets: &mut Vec<usize>, body: &[u8]) -> usize {
    offsets.push(out.len());
    out.extend_from_slice(format!("{} 0 obj\n", offsets.len()).as_bytes());
    out.extend_from_slice(body);
    out.extend_from_slice(b"\nendobj\n");
    offsets.len()
}

fn stream(out: &mut Vec<u8>, offsets: &mut Vec<usize>, dictionary: &str, data: &[u8]) -> usize {
    let mut body = format!("<< {dictionary} /Length {} >>\nstream\n", data.len()).into_bytes();
    body.extend_from_slice(data);
    body.extend_from_slice(b"\nendstream");
    object(out, offsets, &body)
}

impl Page<'_> {
    pub fn text(&mut self, x: f64, y: f64, font: Font, size: f64, text: &str) {
        let typeface = face_of(font);
        let mut hex = String::new();
        for character in text.chars() {
            let glyph = typeface.glyph(character);
            let shown = if typeface.cmap.get(&character) == Some(&glyph) {
                character
            } else {
                typeface.char_of(glyph)
            };
            self.document.used[font.index()].insert(glyph, shown);
            let _ = write!(hex, "{glyph:04X}");
        }
        let _ = writeln!(
            self.document.pages[self.index],
            "BT /F{} {size:.2} Tf {x:.2} {:.2} Td <{hex}> Tj ET",
            font.index() + 1,
            PAGE_HEIGHT - y
        );
    }

    pub fn text_right(&mut self, right: f64, y: f64, font: Font, size: f64, text: &str) {
        self.text(right - width(text, font, size), y, font, size, text);
    }

    pub fn line(&mut self, x1: f64, y1: f64, x2: f64, y2: f64, width: f64, gray: f64) {
        let _ = writeln!(
            self.document.pages[self.index],
            "{gray:.2} G {width:.2} w {x1:.2} {:.2} m {x2:.2} {:.2} l S",
            PAGE_HEIGHT - y1,
            PAGE_HEIGHT - y2
        );
    }

    pub fn fill(&mut self, x: f64, y: f64, width: f64, height: f64, gray: f64) {
        let _ = writeln!(
            self.document.pages[self.index],
            "{gray:.2} g {x:.2} {:.2} {width:.2} {height:.2} re f 0 g",
            PAGE_HEIGHT - y - height
        );
    }
}

pub fn width(text: &str, font: Font, size: f64) -> f64 {
    let typeface = face_of(font);
    let total: u64 = text
        .chars()
        .map(|character| u64::from(typeface.advance(typeface.glyph(character))))
        .sum();
    total as f64 * size / f64::from(typeface.units_per_em)
}

pub fn wrap(text: &str, font: Font, size: f64, limit: f64) -> Vec<String> {
    let mut lines = Vec::new();
    for paragraph in text.replace("\r\n", "\n").split('\n') {
        let mut line = String::new();
        for word in paragraph.split_whitespace() {
            let candidate = format!("{line} {word}").trim().to_owned();
            if !line.is_empty() && width(&candidate, font, size) > limit {
                lines.push(std::mem::replace(&mut line, word.to_owned()));
                continue;
            }
            line = candidate;
        }
        lines.push(line);
    }
    lines
}

fn to_unicode_map(used: &BTreeMap<u16, char>) -> Vec<u8> {
    let mut out = String::from(
        "/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n",
    );
    let mapped: Vec<(u16, char)> = used
        .iter()
        .filter(|(_, character)| **character != '\0')
        .map(|(glyph, character)| (*glyph, *character))
        .collect();
    for block in mapped.chunks(100) {
        let _ = writeln!(out, "{} beginbfchar", block.len());
        for (glyph, character) in block {
            let mut units = [0u16; 2];
            let encoded: String = character
                .encode_utf16(&mut units)
                .iter()
                .map(|unit| format!("{unit:04X}"))
                .collect();
            let _ = writeln!(out, "<{glyph:04X}> <{encoded}>");
        }
        out.push_str("endbfchar\n");
    }
    out.push_str("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend");
    out.into_bytes()
}

static TEXT_RUN: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"/F(\d) [\d.]+ Tf [\d.-]+ [\d.-]+ Td <([0-9A-F]*)> Tj").expect("valid text run pattern")
});

pub fn text(document: &[u8]) -> String {
    TEXT_RUN
        .captures_iter(document)
        .map(|run| {
            let font = if &run[1] == b"2" { Font::Bold } else { Font::Regular };
            let typeface = face_of(font);
            run[2]
                .chunks(4)
                .filter(|chunk| chunk.len() == 4)
                .filter_map(|chunk| std::str::from_utf8(chunk).ok())
                .filter_map(|hex| u16::from_str_radix(hex, 16).ok())
                .map(|glyph| typeface.char_of(glyph))
                .collect::<String>()
        })
        .collect::<Vec<_>>()
        .join("\n")
}

struct Face {
    tables: HashMap<String, &'static [u8]>,
    units_per_em: u16,
    num_glyphs: u16,
    bbox: [i64; 4],
    ascent: i64,
    descent: i64,
    cap_height: i64,
    advances: Vec<u16>,
    locations: Vec<u32>,
    cmap: HashMap<char, u16>,
    reverse: HashMap<u16, char>,
    fallback: u16,
}

fn u16_at(data: &[u8], at: usize) -> u16 {
    u16::from_be_bytes([data[at], data[at + 1]])
}

fn u32_at(data: &[u8], at: usize) -> u32 {
    u32::from_be_bytes([data[at], data[at + 1], data[at + 2], data[at + 3]])
}

fn i16_at(data: &[u8], at: usize) -> i64 {
    i64::from(u16_at(data, at) as i16)
}

impl Face {
    fn parse(data: &'static [u8]) -> Result<Face, String> {
        if data.len() < 12 {
            return Err("too short for a font".to_owned());
        }
        let mut tables = HashMap::new();
        for index in 0..usize::from(u16_at(data, 4)) {
            let record = 12 + 16 * index;
            let offset = u32_at(data, record + 8) as usize;
            let length = u32_at(data, record + 12) as usize;
            let tag = String::from_utf8_lossy(&data[record..record + 4]).into_owned();
            if offset + length > data.len() {
                return Err(format!("table {tag} runs past the file"));
            }
            tables.insert(tag, &data[offset..offset + length]);
        }
        for required in ["head", "hhea", "hmtx", "maxp", "loca", "glyf", "cmap"] {
            if !tables.contains_key(required) {
                return Err(format!("no {required} table"));
            }
        }

        let head = tables["head"];
        let hhea = tables["hhea"];
        let ascent = i16_at(hhea, 4);
        let mut cap_height = ascent * 7 / 10;
        if let Some(os2) = tables.get("OS/2")
            && os2.len() >= 90
            && u16_at(os2, 0) >= 2
        {
            cap_height = i16_at(os2, 88);
        }
        let num_glyphs = u16_at(tables["maxp"], 4);

        let metrics = usize::from(u16_at(hhea, 34));
        let hmtx = tables["hmtx"];
        let advances = (0..usize::from(num_glyphs))
            .map(|glyph| u16_at(hmtx, glyph.min(metrics - 1) * 4))
            .collect();

        let loca = tables["loca"];
        let long = u16_at(head, 50) == 1;
        let locations = (0..=usize::from(num_glyphs))
            .map(|glyph| {
                if long {
                    u32_at(loca, 4 * glyph)
                } else {
                    u32::from(u16_at(loca, 2 * glyph)) * 2
                }
            })
            .collect();

        let mut face = Face {
            units_per_em: u16_at(head, 18),
            bbox: [i16_at(head, 36), i16_at(head, 38), i16_at(head, 40), i16_at(head, 42)],
            ascent,
            descent: i16_at(hhea, 6),
            cap_height,
            num_glyphs,
            advances,
            locations,
            tables,
            cmap: HashMap::new(),
            reverse: HashMap::new(),
            fallback: 0,
        };
        face.read_cmap()?;
        face.fallback = face.cmap.get(&'?').copied().unwrap_or(0);
        Ok(face)
    }

    fn add(&mut self, code: u32, glyph: u16) {
        let Some(character) = char::from_u32(code) else {
            return;
        };
        if glyph == 0 {
            return;
        }
        self.cmap.insert(character, glyph);
        let keep = self.reverse.get(&glyph).is_some_and(|existing| *existing <= character);
        if !keep {
            self.reverse.insert(glyph, character);
        }
    }

    fn read_cmap(&mut self) -> Result<(), String> {
        let table = self.tables["cmap"];
        let mut best: Option<&[u8]> = None;
        let mut best_format = 0;
        for index in 0..usize::from(u16_at(table, 2)) {
            let record = 4 + 8 * index;
            let platform = u16_at(table, record);
            let encoding = u16_at(table, record + 2);
            let subtable = &table[u32_at(table, record + 4) as usize..];
            let format = u16_at(subtable, 0);
            let unicode = platform == 0 || (platform == 3 && (encoding == 1 || encoding == 10));
            if unicode && (format == 12 || (format == 4 && best_format != 12)) {
                best = Some(subtable);
                best_format = format;
            }
        }

        let best = best.ok_or("no Unicode character map")?;
        match best_format {
            12 => {
                let groups = u32_at(best, 12) as usize;
                for index in 0..groups {
                    let group = 16 + 12 * index;
                    let (first, last, glyph) = (u32_at(best, group), u32_at(best, group + 4), u32_at(best, group + 8));
                    for code in first..=last {
                        self.add(code, (glyph + code - first) as u16);
                    }
                }
            }
            _ => {
                let segments = usize::from(u16_at(best, 6) / 2);
                let ends = 14;
                let starts = 16 + 2 * segments;
                let deltas = 16 + 4 * segments;
                let ranges = 16 + 6 * segments;
                for segment in 0..segments {
                    let end = u16_at(best, ends + 2 * segment);
                    let start = u16_at(best, starts + 2 * segment);
                    let delta = u16_at(best, deltas + 2 * segment);
                    let range_offset = u16_at(best, ranges + 2 * segment);
                    let mut code = u32::from(start);
                    while code <= u32::from(end) && code != 0xFFFF {
                        let mut glyph = (code as u16).wrapping_add(delta);
                        if range_offset != 0 {
                            let at = ranges
                                + 2 * segment
                                + usize::from(range_offset)
                                + 2 * usize::from((code as u16).wrapping_sub(start));
                            let value = u16_at(best, at);
                            if value == 0 {
                                code += 1;
                                continue;
                            }
                            glyph = value.wrapping_add(delta);
                        }
                        self.add(code, glyph);
                        code += 1;
                    }
                }
            }
        }
        Ok(())
    }

    fn glyph(&self, character: char) -> u16 {
        self.cmap.get(&character).copied().unwrap_or(self.fallback)
    }

    fn char_of(&self, glyph: u16) -> char {
        self.reverse.get(&glyph).copied().unwrap_or('?')
    }

    fn advance(&self, glyph: u16) -> u16 {
        self.advances.get(usize::from(glyph)).copied().unwrap_or(0)
    }

    fn outline(&self, glyph: u16) -> &'static [u8] {
        let start = self.locations[usize::from(glyph)] as usize;
        let end = self.locations[usize::from(glyph) + 1] as usize;
        if end <= start {
            return &[];
        }
        &self.tables["glyf"][start..end]
    }

    fn components(&self, glyph: u16) -> Vec<u16> {
        let data = self.outline(glyph);
        if data.len() < 10 || (u16_at(data, 0) as i16) >= 0 {
            return Vec::new();
        }
        let mut parts = Vec::new();
        let mut at = 10;
        while at + 4 <= data.len() {
            let flags = u16_at(data, at);
            parts.push(u16_at(data, at + 2));
            at += 4;
            at += if flags & 0x0001 != 0 { 4 } else { 2 };
            if flags & 0x0008 != 0 {
                at += 2;
            } else if flags & 0x0040 != 0 {
                at += 4;
            } else if flags & 0x0080 != 0 {
                at += 8;
            }
            if flags & 0x0020 == 0 {
                break;
            }
        }
        parts
    }

    fn subset(&self, glyphs: &[u16]) -> Vec<u8> {
        let mut keep: HashSet<u16> = HashSet::from([0]);
        let mut pending = glyphs.to_vec();
        while let Some(glyph) = pending.pop() {
            if glyph != 0 && !keep.insert(glyph) {
                continue;
            }
            pending.extend(self.components(glyph));
        }

        let mut glyf: Vec<u8> = Vec::new();
        let mut loca = vec![0u8; 4 * (usize::from(self.num_glyphs) + 1)];
        for glyph in 0..self.num_glyphs {
            let at = 4 * usize::from(glyph);
            loca[at..at + 4].copy_from_slice(&(glyf.len() as u32).to_be_bytes());
            if keep.contains(&glyph) {
                glyf.extend_from_slice(self.outline(glyph));
                while !glyf.len().is_multiple_of(4) {
                    glyf.push(0);
                }
            }
        }
        let last = 4 * usize::from(self.num_glyphs);
        loca[last..last + 4].copy_from_slice(&(glyf.len() as u32).to_be_bytes());

        let mut head = self.tables["head"].to_vec();
        head[8..12].copy_from_slice(&0u32.to_be_bytes());
        head[50..52].copy_from_slice(&1u16.to_be_bytes());

        let mut tables: BTreeMap<&str, Vec<u8>> = BTreeMap::from([
            ("head", head),
            ("hhea", self.tables["hhea"].to_vec()),
            ("hmtx", self.tables["hmtx"].to_vec()),
            ("maxp", self.tables["maxp"].to_vec()),
            ("loca", loca),
            ("glyf", glyf),
        ]);
        for optional in ["cvt ", "fpgm", "prep", "cmap", "OS/2"] {
            if let Some(table) = self.tables.get(optional) {
                tables.insert(optional, table.to_vec());
            }
        }
        assemble(&tables)
    }
}

fn assemble(tables: &BTreeMap<&str, Vec<u8>>) -> Vec<u8> {
    let count = tables.len();
    let (mut power, mut shift) = (1usize, 0u16);
    while power * 2 <= count {
        power *= 2;
        shift += 1;
    }

    let mut header = vec![0u8; 12 + 16 * count];
    header[0..4].copy_from_slice(&0x0001_0000u32.to_be_bytes());
    header[4..6].copy_from_slice(&(count as u16).to_be_bytes());
    header[6..8].copy_from_slice(&((power * 16) as u16).to_be_bytes());
    header[8..10].copy_from_slice(&shift.to_be_bytes());
    header[10..12].copy_from_slice(&((count * 16 - power * 16) as u16).to_be_bytes());

    let mut out = header.clone();
    let mut head_at = 0;
    for (index, (tag, table)) in tables.iter().enumerate() {
        let record = 12 + 16 * index;
        header[record..record + 4].copy_from_slice(tag.as_bytes());
        header[record + 4..record + 8].copy_from_slice(&checksum(table).to_be_bytes());
        header[record + 8..record + 12].copy_from_slice(&(out.len() as u32).to_be_bytes());
        header[record + 12..record + 16].copy_from_slice(&(table.len() as u32).to_be_bytes());
        if *tag == "head" {
            head_at = out.len();
        }
        out.extend_from_slice(table);
        while !out.len().is_multiple_of(4) {
            out.push(0);
        }
    }

    out[..header.len()].copy_from_slice(&header);
    let adjustment = 0xB1B0_AFBAu32.wrapping_sub(checksum(&out));
    out[head_at + 8..head_at + 12].copy_from_slice(&adjustment.to_be_bytes());
    out
}

fn checksum(data: &[u8]) -> u32 {
    data.chunks(4).fold(0u32, |sum, chunk| {
        let mut word = [0u8; 4];
        word[..chunk.len()].copy_from_slice(chunk);
        sum.wrapping_add(u32::from_be_bytes(word))
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_subset_keeps_the_glyphs_it_uses_and_their_parts() {
        let typeface = face_of(Font::Regular);
        let accented = typeface.glyph('ǽ');
        let parts = typeface.components(accented);
        if parts.is_empty() {
            return;
        }

        let bytes: &'static [u8] = Box::leak(typeface.subset(&[accented]).into_boxed_slice());
        let subset = Face::parse(bytes).expect("the subset is a readable font");
        for glyph in [0, accented].into_iter().chain(parts) {
            assert_eq!(subset.outline(glyph).len(), typeface.outline(glyph).len());
        }
        assert!(subset.outline(typeface.glyph('W')).is_empty());
        assert_eq!(subset.num_glyphs, typeface.num_glyphs);
        assert_eq!(subset.advance(accented), typeface.advance(accented));
    }

    #[test]
    fn text_reads_back_what_was_written() {
        let mut document = Document::new();
        let mut page = document.add_page();
        page.text(10.0, 10.0, Font::Bold, 12.0, "Łódź – Привет €");
        page.text(10.0, 30.0, Font::Regular, 10.0, "中");

        assert_eq!(text(&document.bytes()), "Łódź – Привет €\n?");
    }
}
