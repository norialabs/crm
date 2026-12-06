use std::io::{Cursor, Read};
use std::sync::LazyLock;
use std::time::Duration;

use base64::{Engine, engine::general_purpose::STANDARD};
use calamine::{Data, Reader, open_workbook_auto_from_rs};
use laravel::{http::client, str::Uuid};
use lopdf::Document;
use quick_xml::{Reader as XmlReader, events::Event};
use regex::Regex;
use serde_json::{Value, json};

use super::{
    AiError, AiProvider, AiResult, Call, KNOWLEDGE_FILE_BYTES, media_route, native_model, ready, reserve,
    send_openrouter, settle,
};

const SCAN_BYTES: usize = 16 << 20;
const SCAN_PAGES: usize = 20;
const OFFICE_BYTES: u64 = 128 << 20;
const TEXT_LIMIT: &str = "This document contains more than 50 MiB of readable text.";

pub(super) async fn read(workspace_id: Uuid, extension: &str, data: &[u8]) -> Result<String, String> {
    if extension != "pdf" {
        if super::readable(extension) {
            let mime = match extension {
                "jpg" | "jpeg" => "image/jpeg",
                "webp" => "image/webp",
                _ => "image/png",
            };
            return scan(workspace_id, mime, data, 1).await.map_err(|err| err.to_string());
        }
        return knowledge_text(extension, data);
    }

    let pdf = Pdf::open(data)?;
    let mut out = String::new();
    let mut at = 0;
    while at < pdf.pages.len() {
        if !pdf.pages[at].scan {
            append(&mut out, &pdf.pages[at].text)?;
            at += 1;
            continue;
        }
        let mut end = at + 1;
        while end < pdf.pages.len() && end - at < SCAN_PAGES && pdf.pages[end].scan {
            end += 1;
        }
        let mut batches = vec![(at, end)];
        while let Some((first, last)) = batches.pop() {
            let bytes = pdf.batch(first, last)?;
            let result = scan(workspace_id, "application/pdf", &bytes, last - first).await;
            match result {
                Ok(text) => append(&mut out, &text)?,
                Err(AiError::Message(reason))
                    if last - first > 1
                        && (reason == "Scanned page batch exceeds 16 MiB."
                            || reason == "The transcription exceeds the model's output limit.") =>
                {
                    let mid = (first + last) / 2;
                    batches.extend([(mid, last), (first, mid)]);
                }
                Err(err) => return Err(err.to_string()),
            }
        }
        at = end;
    }
    Ok(out)
}

struct Pdf {
    document: Document,
    pages: Vec<Page>,
}

struct Page {
    number: u32,
    text: String,
    scan: bool,
}

impl Pdf {
    fn open(data: &[u8]) -> Result<Self, String> {
        let document = Document::load_mem(data).map_err(|_| "This PDF is damaged or password-protected.".to_owned())?;
        let mut size = 0;
        let pages = document
            .get_pages()
            .into_iter()
            .map(|(number, id)| {
                let text = document
                    .extract_text_with_limit(&[number], SCAN_BYTES)
                    .unwrap_or_default();
                let text = text.replace('\0', "").trim().to_owned();
                size += text.len();
                if size > KNOWLEDGE_FILE_BYTES {
                    return Err(TEXT_LIMIT.to_owned());
                }
                let scan = text.is_empty() && !document.get_page_contents(id).is_empty();
                Ok(Page { number, text, scan })
            })
            .collect::<Result<Vec<_>, _>>()?;
        Ok(Self { document, pages })
    }

    fn batch(&self, first: usize, last: usize) -> Result<Vec<u8>, String> {
        let mut document = self.document.clone();
        let remove: Vec<_> = self.pages[..first]
            .iter()
            .chain(&self.pages[last..])
            .map(|page| page.number)
            .collect();
        document.delete_pages(&remove);
        document.prune_objects();
        let mut bytes = Vec::new();
        document
            .save_to(&mut bytes)
            .map_err(|_| "This PDF's scanned pages could not be extracted.".to_owned())?;
        Ok(bytes)
    }
}

async fn scan(workspace_id: Uuid, mime: &str, data: &[u8], pages: usize) -> AiResult<String> {
    if data.len() > SCAN_BYTES {
        return Err(AiError::Message("Scanned page batch exceeds 16 MiB.".to_owned()));
    }
    let workspace = ready(workspace_id).await?;
    let (connection, route) = media_route(&workspace, |model| model.vision)
        .await
        .ok_or_else(|| AiError::Message("No model that reads scanned pages is available.".to_owned()))?;
    let provider = connection.provider;
    let call = Call {
        workspace_id,
        feature: "knowledge_scan".to_owned(),
        ..Default::default()
    };
    let held = reserve(&call, provider, &route, pages as i64 * 2000, 16000).await?;
    let answer = scan_request(&connection, &route, mime, data).await;
    let (model, text, input, output, truncated) = match answer {
        Ok(values) => values,
        Err(err) => {
            let charged = !matches!(err, AiError::Provider { .. });
            settle(&call, &held, "", held.input, held.output, charged).await;
            return Err(err);
        }
    };
    settle(&call, &held, &model, input, output, true).await;
    if truncated {
        return Err(AiError::Message(
            "The transcription exceeds the model's output limit.".to_owned(),
        ));
    }
    let text = text.trim();
    Ok(if text == "[NO TEXT]" {
        String::new()
    } else {
        text.to_owned()
    })
}

async fn scan_request(
    conn: &super::Connection,
    route: &[String],
    mime: &str,
    data: &[u8],
) -> AiResult<(String, String, i64, i64, bool)> {
    const SYSTEM: &str = "Transcribe the attached pages in order. Preserve headings, lists and table rows. Return only the transcription. If no text is visible, return [NO TEXT].";
    const PROMPT: &str = "Transcribe this attachment.";
    let encoded = STANDARD.encode(data);
    let is_pdf = mime == "application/pdf";
    let uri = format!("data:{mime};base64,{encoded}");
    let file = if is_pdf {
        json!({"type":"file","file":{"filename":"pages.pdf","file_data":uri}})
    } else {
        json!({"type":"image_url","image_url":{"url":uri}})
    };
    if conn.provider == AiProvider::Openrouter {
        let response = send_openrouter(conn, &json!({
            "models":route,"messages":[{"role":"system","content":SYSTEM},{"role":"user","content":[{"type":"text","text":PROMPT},file]}],
            "max_tokens":16000,"provider":{"data_collection":"deny"}
        })).await?;
        let choice = response
            .choices
            .into_iter()
            .next()
            .ok_or_else(|| AiError::Message("The model returned no text.".to_owned()))?;
        return Ok((
            response.model,
            choice.message.content.unwrap_or_default(),
            response.usage.prompt_tokens,
            response.usage.completion_tokens,
            choice.finish_reason == "length",
        ));
    }
    let base = conn.base_url.trim_end_matches('/');
    for (index, model) in route.iter().enumerate() {
        let (request, payload) = if conn.provider == AiProvider::Anthropic {
            let kind = if is_pdf { "document" } else { "image" };
            (
                client::post(format!("{base}/v1/messages"))
                    .header("x-api-key", &conn.key)
                    .header("anthropic-version", "2023-06-01"),
                json!({"model":native_model(model),"system":SYSTEM,"max_tokens":16000,
                "messages":[{"role":"user","content":[{"type":"text","text":PROMPT},
                    {"type":kind,"source":{"type":"base64","media_type":mime,"data":encoded}}]}]}),
            )
        } else {
            let part = if is_pdf {
                json!({"type":"input_file","filename":"pages.pdf","file_data":uri})
            } else {
                json!({"type":"input_image","image_url":uri})
            };
            (
                client::post(format!("{base}/v1/responses")).token(&conn.key),
                json!({"model":native_model(model),"instructions":SYSTEM,"max_output_tokens":16000,"store":false,
                 "input":[{"role":"user","content":[{"type":"input_text","text":PROMPT},part]}]}),
            )
        };
        let response = request
            .json(&payload)
            .timeout(Duration::from_secs(180))
            .await
            .map_err(|err| AiError::Message(err.to_string()))?;
        let status = response.status().as_u16();
        if !response.successful() {
            if matches!(status, 404 | 429 | 500..=599) && index + 1 < route.len() {
                continue;
            }
            return Err(AiError::Provider {
                status,
                message: "The model could not read the attachment.".to_owned(),
            });
        }
        let raw: Value = response.json().map_err(|err| AiError::Message(err.to_string()))?;
        let text = if conn.provider == AiProvider::Anthropic {
            blocks_text(&raw["content"], "text")
        } else {
            raw["output"]
                .as_array()
                .into_iter()
                .flatten()
                .map(|item| blocks_text(&item["content"], "output_text"))
                .collect::<String>()
        };
        let truncated =
            raw["stop_reason"] == "max_tokens" || raw["incomplete_details"]["reason"] == "max_output_tokens";
        return Ok((
            model.clone(),
            text,
            raw["usage"]["input_tokens"].as_i64().unwrap_or(0),
            raw["usage"]["output_tokens"].as_i64().unwrap_or(0),
            truncated,
        ));
    }
    Err(AiError::Message("No model answered.".to_owned()))
}

fn blocks_text(blocks: &Value, kind: &str) -> String {
    blocks
        .as_array()
        .into_iter()
        .flatten()
        .filter(|block| block["type"] == kind)
        .filter_map(|block| block["text"].as_str())
        .collect()
}

pub fn knowledge_text(extension: &str, data: &[u8]) -> Result<String, String> {
    if data.len() > KNOWLEDGE_FILE_BYTES {
        return Err("This document exceeds 50 MiB.".to_owned());
    }
    let text = match extension {
        "txt" | "md" | "csv" | "tsv" | "json" => String::from_utf8_lossy(data).into_owned(),
        "html" | "htm" => crate::mailboxes::strip_html(&String::from_utf8_lossy(data)),
        "xlsx" | "ods" => workbook(data)?,
        "docx" | "pptx" | "odt" | "odp" => office(extension, data)?,
        "xml" => xml(extension, data)?,
        "rtf" => rtf(data),
        "pdf" => {
            let pdf = Pdf::open(data)?;
            let mut out = String::new();
            for page in pdf.pages {
                append(&mut out, &page.text)?;
            }
            out
        }
        _ => return Err("Choose a supported document format.".to_owned()),
    };
    if text.len() > KNOWLEDGE_FILE_BYTES {
        return Err(TEXT_LIMIT.to_owned());
    }
    Ok(text)
}

fn append(out: &mut String, text: &str) -> Result<(), String> {
    if !text.trim().is_empty() {
        if out.len() + text.len() + 2 > KNOWLEDGE_FILE_BYTES {
            return Err(TEXT_LIMIT.to_owned());
        }
        if !out.is_empty() {
            out.push_str("\n\n");
        }
        out.push_str(text);
    }
    Ok(())
}

fn archive(data: &[u8]) -> Result<zip::ZipArchive<Cursor<&[u8]>>, String> {
    let archive = zip::ZipArchive::new(Cursor::new(data))
        .map_err(|_| "This document is damaged or password-protected.".to_owned())?;
    if archive
        .decompressed_size()
        .is_none_or(|size| size > u128::from(OFFICE_BYTES))
    {
        return Err("The expanded document exceeds 128 MiB.".to_owned());
    }
    Ok(archive)
}

fn workbook(data: &[u8]) -> Result<String, String> {
    archive(data)?;
    let mut workbook = open_workbook_auto_from_rs(Cursor::new(data))
        .map_err(|_| "This spreadsheet could not be opened.".to_owned())?;
    let mut out = String::new();
    for name in workbook.sheet_names() {
        let range = workbook
            .worksheet_range(&name)
            .map_err(|_| "This worksheet could not be read.".to_owned())?;
        append(&mut out, &name)?;
        for row in range.rows() {
            let line = row
                .iter()
                .map(|cell| match cell {
                    Data::Empty => String::new(),
                    other => other.to_string(),
                })
                .collect::<Vec<_>>()
                .join("\t");
            if !line.trim().is_empty() {
                if out.len() + line.len() + 1 > KNOWLEDGE_FILE_BYTES {
                    return Err(TEXT_LIMIT.to_owned());
                }
                out.push('\n');
                out.push_str(&line);
            }
        }
    }
    Ok(out)
}

fn office(extension: &str, data: &[u8]) -> Result<String, String> {
    let mut archive = archive(data)?;
    let mut entries: Vec<_> = archive
        .file_names()
        .filter_map(|name| {
            let name = name.ok()?;
            let name = name.as_ref();
            match extension {
                "docx" if name == "word/document.xml" => Some((0, name.to_owned())),
                "pptx" => name
                    .strip_prefix("ppt/slides/slide")?
                    .strip_suffix(".xml")?
                    .parse()
                    .ok()
                    .map(|number| (number, name.to_owned())),
                "odt" | "odp" if name == "content.xml" => Some((0, name.to_owned())),
                _ => None,
            }
        })
        .collect();
    if entries.is_empty() {
        return Err("This document has no readable contents.".to_owned());
    }
    entries.sort_unstable();
    let mut out = String::new();
    for (_, name) in entries {
        let file = archive.by_name(&name).map_err(|err| err.to_string())?;
        let mut source = Vec::new();
        file.take(OFFICE_BYTES + 1)
            .read_to_end(&mut source)
            .map_err(|err| err.to_string())?;
        if source.len() as u64 > OFFICE_BYTES {
            return Err("The expanded document exceeds 128 MiB.".to_owned());
        }
        append(&mut out, &xml(extension, &source)?)?;
    }
    Ok(out)
}

fn xml(extension: &str, data: &[u8]) -> Result<String, String> {
    let mut reader = XmlReader::from_reader(data);
    let mut out = String::new();
    let mut in_text = !matches!(extension, "docx" | "pptx");
    loop {
        match reader.read_event().map_err(|err| err.to_string())? {
            Event::Start(tag) if tag.local_name().as_ref() == "t" => in_text = true,
            Event::Empty(tag) if matches!(tag.local_name().as_ref(), "br" | "cr" | "line-break") => out.push('\n'),
            Event::Empty(tag) if tag.local_name().as_ref() == "ta" => out.push('\t'),
            Event::End(tag) => match tag.local_name().as_ref() {
                "t" if matches!(extension, "docx" | "pptx") => in_text = false,
                "p" | "h" | "tr" | "table-row" => out.push('\n'),
                "tc" | "table-cell" => out.push('\t'),
                _ => {}
            },
            Event::Text(text) if in_text => out.push_str(&text),
            Event::CData(text) if in_text => out.push_str(&text),
            Event::GeneralRef(entity) if in_text => {
                if let Some(character) = entity.resolve_char_ref().map_err(|err| err.to_string())? {
                    out.push(character);
                } else if let Some(value) = quick_xml::escape::resolve_predefined_entity(&entity) {
                    out.push_str(value);
                }
            }
            Event::Eof => break,
            _ => {}
        }
        if out.len() > KNOWLEDGE_FILE_BYTES {
            return Err(TEXT_LIMIT.to_owned());
        }
    }
    Ok(out.trim().to_owned())
}

fn rtf(data: &[u8]) -> String {
    static TOKEN: LazyLock<Regex> =
        LazyLock::new(|| Regex::new(r"\\([a-zA-Z]+)(-?\d+)? ?|\\'([0-9a-fA-F]{2})|\\([^a-zA-Z])|[{}\r\n]").unwrap());
    let source = String::from_utf8_lossy(data);
    let mut out = String::new();
    let mut groups = vec![false];
    let mut offset = 0;
    for part in TOKEN.captures_iter(&source) {
        let token = part.get(0).unwrap();
        if token.start() < offset {
            continue;
        }
        if !groups.last().copied().unwrap_or_default() {
            out.push_str(&source[offset..token.start()]);
        }
        offset = token.end();
        match token.as_str() {
            "{" => groups.push(groups.last().copied().unwrap_or_default()),
            "}" if groups.len() > 1 => {
                groups.pop();
            }
            _ => {}
        }
        let ignore = groups.last_mut().unwrap();
        if part.get(4).is_some_and(|symbol| symbol.as_str() == "*")
            || part.get(1).is_some_and(|word| {
                matches!(
                    word.as_str(),
                    "fonttbl"
                        | "colortbl"
                        | "stylesheet"
                        | "info"
                        | "pict"
                        | "header"
                        | "footer"
                        | "themedata"
                        | "datastore"
                )
            })
        {
            *ignore = true;
        }
        if *ignore {
            continue;
        }
        if let Some(hex) = part.get(3) {
            let byte = u8::from_str_radix(hex.as_str(), 16).unwrap_or_default();
            const HIGH: [char; 32] = [
                '€', '\u{81}', '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', '\u{8d}', 'Ž', '\u{8f}',
                '\u{90}', '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›', 'œ', '\u{9d}', 'ž', 'Ÿ',
            ];
            out.push(if (128..160).contains(&byte) {
                HIGH[usize::from(byte - 128)]
            } else {
                char::from(byte)
            });
        } else if let Some(symbol) = part.get(4) {
            if matches!(symbol.as_str(), "\\" | "{" | "}") {
                out.push_str(symbol.as_str());
            }
        } else if let Some(word) = part.get(1) {
            match word.as_str() {
                "par" | "line" | "row" => out.push('\n'),
                "tab" | "cell" => out.push('\t'),
                "u" => {
                    if let Some(character) = part
                        .get(2)
                        .and_then(|number| number.as_str().parse::<i32>().ok())
                        .and_then(|number| char::from_u32(u32::from(number as u16)))
                    {
                        out.push(character);
                        offset += usize::from(source[offset..].starts_with('?'));
                    }
                }
                _ => {}
            }
        }
    }
    if !groups.last().copied().unwrap_or_default() {
        out.push_str(&source[offset..]);
    }
    out.trim().to_owned()
}

#[cfg(test)]
mod tests {
    use std::io::{Cursor, Write};

    use lopdf::{Dictionary, Object, Stream, content};
    use zip::{ZipWriter, write::SimpleFileOptions};

    use super::{Pdf, knowledge_text};

    #[test]
    fn slides_are_read_in_numeric_order_and_xml_entities_are_preserved() {
        let mut zip = ZipWriter::new(Cursor::new(Vec::new()));
        for (number, text) in [(10, "Third"), (2, "Second &amp; final"), (1, "First")] {
            zip.start_file(format!("ppt/slides/slide{number}.xml"), SimpleFileOptions::default())
                .unwrap();
            write!(zip, "<a:p xmlns:a=\"test\"><a:t>{text}</a:t></a:p>").unwrap();
        }
        let zip = zip.finish().unwrap().into_inner();
        assert_eq!(
            knowledge_text("pptx", &zip).unwrap(),
            "First\n\nSecond & final\n\nThird"
        );
        assert_eq!(
            knowledge_text("rtf", br"{\rtf1{\fonttbl Hidden}Hello\par Caf\'e9}").unwrap(),
            "Hello\nCafé"
        );
    }

    #[test]
    fn mixed_pdfs_keep_text_pages_out_of_the_ocr_batch() {
        let mut document = lopdf::Document::with_version("1.5");
        let tree = document.new_object_id();
        let font =
            document.add_object(lopdf::dictionary! {"Type" => "Font", "Subtype" => "Type1", "BaseFont" => "Helvetica"});
        let resources = lopdf::dictionary! {"Font" => lopdf::dictionary! {"F1" => font}};
        let mut kids = Vec::new();
        for word in [Some("First"), None, Some("Last")] {
            let ops = match word {
                Some(text) => vec![
                    content::Operation::new("BT", vec![]),
                    content::Operation::new("Tf", vec![Object::Name(b"F1".to_vec()), 16.into()]),
                    content::Operation::new("Td", vec![20.into(), 80.into()]),
                    content::Operation::new("Tj", vec![Object::string_literal(text)]),
                    content::Operation::new("ET", vec![]),
                ],
                None => vec![
                    content::Operation::new("re", vec![10.into(), 10.into(), 30.into(), 30.into()]),
                    content::Operation::new("f", vec![]),
                ],
            };
            let stream = document.add_object(Stream::new(
                Dictionary::new(),
                content::Content { operations: ops }.encode().unwrap(),
            ));
            let page = document.add_object(lopdf::dictionary! {
                "Type" => "Page", "Parent" => tree, "Resources" => resources.clone(),
                "Contents" => stream, "MediaBox" => vec![0.into(),0.into(),100.into(),100.into()]
            });
            kids.push(page.into());
        }
        document.objects.insert(
            tree,
            lopdf::dictionary! {"Type" => "Pages", "Kids" => Object::Array(kids), "Count" => 3}.into(),
        );
        let root = document.add_object(lopdf::dictionary! {"Type" => "Catalog", "Pages" => tree});
        document.trailer.set("Root", root);
        document.compress();
        let mut bytes = Vec::new();
        document.save_to(&mut bytes).unwrap();
        let pdf = Pdf::open(&bytes).unwrap();
        assert_eq!(
            pdf.pages
                .iter()
                .map(|page| (page.text.as_str(), page.scan))
                .collect::<Vec<_>>(),
            [("First", false), ("", true), ("Last", false)]
        );
        let scan = Pdf::open(&pdf.batch(1, 2).unwrap()).unwrap();
        assert_eq!(scan.pages.len(), 1);
        assert!(scan.pages[0].scan);
    }
}
