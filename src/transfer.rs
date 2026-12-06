use std::collections::{BTreeMap, HashMap, HashSet};
use std::io::Cursor;

use calamine::{Data, Reader};
use laravel::model::{create, update};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use laravel::time::civil::{Date, DateTime};
use serde::{Deserialize, Serialize};
use serde_json::Value;

use crate::actions;
use crate::http::handlers::records;
use crate::models::{
    Activity, ActivityKind, BillingPeriod, Commission, Company, Contact, CustomField, Deal, DealStatus, Entity, Import,
    Membership, Object, ObjectType, Partner, PartnerStatus, Pipeline, PipelineStage, Product, TransferKind, User,
};
use crate::money::{self, Money};
use crate::tenancy::Tenant;

pub const MAX_ROWS: usize = 5_000;
pub const MAX_EXPORT_ROWS: u64 = 50_000;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Default, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum Format {
    #[default]
    Csv,
    Xlsx,
    Json,
}

impl Format {
    pub fn from_file_name(name: &str) -> Option<(Format, bool)> {
        let extension = name.rsplit_once('.')?.1.to_ascii_lowercase();

        match extension.as_str() {
            "csv" | "txt" | "tsv" => Some((Format::Csv, false)),
            "xlsx" | "xlsm" | "xls" | "ods" => Some((Format::Xlsx, true)),
            "json" => Some((Format::Json, false)),
            _ => None,
        }
    }

    pub fn extension(self) -> &'static str {
        match self {
            Format::Csv => "csv",
            Format::Xlsx => "xlsx",
            Format::Json => "json",
        }
    }
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct Sheet {
    pub headers: Vec<String>,
    pub rows: Vec<Vec<String>>,
}

pub fn read(bytes: &[u8], format: Format) -> Result<Sheet, String> {
    let table = match format {
        Format::Csv => read_csv(bytes)?,
        Format::Xlsx => read_workbook(bytes)?,
        Format::Json => read_json(bytes)?,
    };

    let mut rows = table
        .into_iter()
        .map(|row| row.into_iter().map(|cell| cell.trim().to_owned()).collect::<Vec<_>>())
        .filter(|row| row.iter().any(|cell| !cell.is_empty()));

    let Some(header_row) = rows.next() else {
        return Err("The file is empty.".to_owned());
    };

    let rows: Vec<Vec<String>> = rows.collect();

    if rows.is_empty() {
        return Err("The file has a header row but no records under it.".to_owned());
    }

    if rows.len() > MAX_ROWS {
        return Err(format!(
            "The file has {} rows. Import at most {} at a time.",
            rows.len(),
            MAX_ROWS
        ));
    }

    let width = rows.iter().map(Vec::len).chain([header_row.len()]).max().unwrap_or(0);
    let mut seen = HashSet::new();
    let headers = (0..width)
        .map(|index| {
            let header = header_row.get(index).cloned().unwrap_or_default();
            let mut header = if header.is_empty() {
                format!("Column {}", index + 1)
            } else {
                header
            };
            while !seen.insert(header.to_lowercase()) {
                header.push_str(" (2)");
            }
            header
        })
        .collect();

    let rows = rows
        .into_iter()
        .map(|mut row| {
            row.resize(width, String::new());
            row
        })
        .collect();

    Ok(Sheet { headers, rows })
}

fn read_csv(bytes: &[u8]) -> Result<Vec<Vec<String>>, String> {
    let text = decode_text(bytes);
    let first_line = text.lines().next().unwrap_or_default();
    let delimiter = b",;\t"
        .iter()
        .copied()
        .max_by_key(|delimiter| first_line.bytes().filter(|byte| byte == delimiter).count())
        .unwrap_or(b',');

    csv::ReaderBuilder::new()
        .has_headers(false)
        .flexible(true)
        .delimiter(delimiter)
        .from_reader(text.as_bytes())
        .records()
        .map(|record| {
            record
                .map(|record| record.iter().map(str::to_owned).collect())
                .map_err(|_| "The CSV file could not be read. Save it as UTF-8 CSV and try again.".to_owned())
        })
        .collect()
}

fn decode_text(bytes: &[u8]) -> String {
    let bytes = bytes.strip_prefix(b"\xEF\xBB\xBF").unwrap_or(bytes);

    match std::str::from_utf8(bytes) {
        Ok(text) => text.to_owned(),
        Err(_) => bytes.iter().map(|&byte| char::from(byte)).collect(),
    }
}

fn read_workbook(bytes: &[u8]) -> Result<Vec<Vec<String>>, String> {
    let unreadable = || "The spreadsheet could not be read. Save it as .xlsx and try again.".to_owned();
    let mut workbook = calamine::open_workbook_auto_from_rs(Cursor::new(bytes.to_vec())).map_err(|_| unreadable())?;
    let range = workbook
        .worksheet_range_at(0)
        .ok_or_else(|| "The spreadsheet has no sheets.".to_owned())?
        .map_err(|_| unreadable())?;

    Ok(range
        .rows()
        .map(|row| row.iter().map(workbook_cell).collect())
        .collect())
}

fn workbook_cell(cell: &Data) -> String {
    match cell {
        Data::Int(value) => value.to_string(),
        Data::Float(value) if value.fract() == 0.0 && value.abs() < 1e15 => format!("{value:.0}"),
        Data::Float(value) => value.to_string(),
        Data::String(value) | Data::DateTimeIso(value) | Data::DurationIso(value) => value.clone(),
        Data::Bool(value) => if *value { "yes" } else { "no" }.to_owned(),
        Data::DateTime(value) => {
            let (year, month, day, hour, minute, _, _) = value.to_ymd_hms_milli();
            if hour == 0 && minute == 0 {
                format!("{year:04}-{month:02}-{day:02}")
            } else {
                format!("{year:04}-{month:02}-{day:02} {hour:02}:{minute:02}")
            }
        }
        Data::Error(_) | Data::Empty => String::new(),
    }
}

fn read_json(bytes: &[u8]) -> Result<Vec<Vec<String>>, String> {
    let document: Value = serde_json::from_slice(decode_text(bytes).as_bytes())
        .map_err(|_| "The JSON file could not be read. Check that it is valid JSON.".to_owned())?;

    let records = match document {
        Value::Array(records) => records,
        Value::Object(object) => object
            .into_iter()
            .find_map(|(_, value)| match value {
                Value::Array(records) => Some(records),
                _ => None,
            })
            .ok_or_else(|| "The JSON file needs a list of records.".to_owned())?,
        _ => return Err("The JSON file needs a list of records.".to_owned()),
    };

    let mut headers: Vec<String> = Vec::new();
    let mut objects = Vec::with_capacity(records.len());

    for record in records {
        let Value::Object(object) = record else {
            return Err("Each record in the JSON file must be an object.".to_owned());
        };
        for key in object.keys() {
            if !headers.contains(key) {
                headers.push(key.clone());
            }
        }
        objects.push(object);
    }

    let mut table = vec![headers.clone()];
    table.extend(objects.into_iter().map(|object| {
        headers
            .iter()
            .map(|header| match object.get(header) {
                None | Some(Value::Null) => String::new(),
                Some(Value::String(value)) => value.clone(),
                Some(Value::Bool(value)) => if *value { "yes" } else { "no" }.to_owned(),
                Some(other) => other.to_string(),
            })
            .collect()
    }));

    Ok(table)
}

pub fn write(format: Format, headers: &[&str], rows: Vec<Vec<Value>>) -> laravel::Result<Vec<u8>> {
    match format {
        Format::Csv => {
            let mut writer = csv::Writer::from_writer(Vec::new());
            writer.write_record(headers).map_err(failed)?;
            for row in rows {
                writer.write_record(row.iter().map(plain)).map_err(failed)?;
            }
            writer.into_inner().map_err(|error| failed(error.into_error()))
        }
        Format::Json => {
            let records: Vec<serde_json::Map<String, Value>> = rows
                .into_iter()
                .map(|row| headers.iter().map(|header| (*header).to_owned()).zip(row).collect())
                .collect();
            serde_json::to_vec_pretty(&records).map_err(failed)
        }
        Format::Xlsx => {
            let mut workbook = rust_xlsxwriter::Workbook::new();
            let sheet = workbook.add_worksheet();
            let bold = rust_xlsxwriter::Format::new().set_bold();

            for (column, header) in headers.iter().enumerate() {
                sheet
                    .write_string_with_format(0, column as u16, *header, &bold)
                    .map_err(failed)?;
            }

            for (index, row) in rows.iter().enumerate() {
                let line = index as u32 + 1;
                for (column, value) in row.iter().enumerate() {
                    let column = column as u16;
                    match value {
                        Value::Number(number) => {
                            sheet
                                .write_number(line, column, number.as_f64().unwrap_or_default())
                                .map_err(failed)?;
                        }
                        Value::Null => {}
                        other => {
                            sheet.write_string(line, column, plain(other)).map_err(failed)?;
                        }
                    }
                }
            }

            sheet.set_freeze_panes(1, 0).map_err(failed)?;
            sheet.autofit();
            workbook.save_to_buffer().map_err(failed)
        }
    }
}

fn failed(error: impl std::fmt::Display) -> laravel::Error {
    laravel::Error::msg(error.to_string())
}

fn plain(value: &Value) -> String {
    match value {
        Value::Null => String::new(),
        Value::String(text) => text.clone(),
        Value::Bool(flag) => if *flag { "yes" } else { "no" }.to_owned(),
        other => other.to_string(),
    }
}

#[derive(Clone, Copy, Debug, Serialize)]
pub struct Field {
    pub key: &'static str,
    pub label: &'static str,
    pub required: bool,
    pub hint: &'static str,
    #[serde(skip)]
    aliases: &'static [&'static str],
}

const fn field(key: &'static str, label: &'static str, aliases: &'static [&'static str]) -> Field {
    Field {
        key,
        label,
        required: false,
        hint: "",
        aliases,
    }
}

const fn required(key: &'static str, label: &'static str, aliases: &'static [&'static str]) -> Field {
    Field {
        required: true,
        ..field(key, label, aliases)
    }
}

const fn hinted(mut field: Field, hint: &'static str) -> Field {
    field.hint = hint;
    field
}

const COMPANY_FIELDS: &[Field] = &[
    required("name", "Name", &["company", "company name", "account", "business"]),
    field("website", "Website", &["url", "web", "site", "domain"]),
    field("email", "Email", &["e-mail", "mail", "email address"]),
    field("phone", "Phone", &["telephone", "tel", "mobile", "phone number"]),
    field("city", "City", &["town", "location"]),
    hinted(field("country", "Country", &["country code"]), "2-letter code, like KE"),
    hinted(
        field("owner", "Owner", &["account owner", "owner email", "assigned to"]),
        "Member email or name",
    ),
    field("notes", "Notes", &["note", "description", "comments"]),
];

const CONTACT_FIELDS: &[Field] = &[
    required(
        "first_name",
        "First name",
        &["first", "given name", "firstname", "name", "full name"],
    ),
    field(
        "last_name",
        "Last name",
        &["last", "surname", "family name", "lastname"],
    ),
    field("job_title", "Job title", &["title", "role", "position", "designation"]),
    field("email", "Email", &["e-mail", "mail", "email address"]),
    field("phone", "Phone", &["telephone", "tel", "mobile", "phone number"]),
    hinted(
        field("company", "Company", &["company name", "account", "employer"]),
        "Existing company name",
    ),
    hinted(
        field("partner", "Partner", &["reseller", "partner name"]),
        "Existing partner name",
    ),
    hinted(
        field("owner", "Owner", &["contact owner", "owner email", "assigned to"]),
        "Member email or name",
    ),
    field("notes", "Notes", &["note", "description", "comments"]),
];

const PARTNER_FIELDS: &[Field] = &[
    required("name", "Name", &["partner", "reseller", "company"]),
    hinted(
        field("status", "Status", &["stage"]),
        "Prospect, onboarding, active, paused or ended",
    ),
    hinted(
        field("commission", "Commission %", &["commission", "rate", "commission rate"]),
        "Like 12.5",
    ),
    field("website", "Website", &["url", "web", "site", "domain"]),
    field("email", "Email", &["e-mail", "mail", "email address"]),
    field("phone", "Phone", &["telephone", "tel", "mobile", "phone number"]),
    field("city", "City", &["town", "location"]),
    hinted(field("country", "Country", &["country code"]), "2-letter code, like KE"),
    hinted(
        field("owner", "Owner", &["partner manager", "managed by", "owner email"]),
        "Member email or name",
    ),
    hinted(
        field(
            "joined_on",
            "Joined",
            &["joined on", "join date", "since", "start date"],
        ),
        "Date, like 2026-03-01",
    ),
    field("notes", "Notes", &["note", "description", "comments"]),
];

const PRODUCT_FIELDS: &[Field] = &[
    required("name", "Name", &["product", "product name", "item"]),
    required("code", "Code", &["sku", "product code", "item code"]),
    field("description", "Description", &["details", "notes"]),
    hinted(
        field("price", "Price", &["list price", "unit price", "amount", "cost"]),
        "In the workspace currency",
    ),
    hinted(
        field(
            "billing_period",
            "Billing period",
            &["billing", "period", "billed", "frequency"],
        ),
        "One-off, monthly, quarterly or yearly",
    ),
];

const DEAL_FIELDS: &[Field] = &[
    required("title", "Title", &["deal", "deal name", "name", "opportunity"]),
    hinted(
        field("pipeline", "Pipeline", &["pipeline name"]),
        "Defaults to the first pipeline",
    ),
    hinted(
        field("stage", "Stage", &["deal stage", "pipeline stage"]),
        "Defaults to the first stage",
    ),
    hinted(
        field("value", "Value", &["amount", "deal value", "price", "worth"]),
        "In the workspace currency",
    ),
    hinted(
        field(
            "expected_close_on",
            "Expected close",
            &["close date", "expected close date", "closing date"],
        ),
        "Date, like 2026-03-01",
    ),
    hinted(field("status", "Status", &["outcome", "state"]), "Open, won or lost"),
    hinted(
        field(
            "closed_on",
            "Closed on",
            &["closed", "won on", "lost on", "close date actual"],
        ),
        "For won and lost deals",
    ),
    field("lost_reason", "Lost reason", &["reason", "loss reason"]),
    hinted(
        field("company", "Company", &["company name", "account", "client"]),
        "Existing company name",
    ),
    hinted(
        field("contact", "Contact", &["person", "contact email", "contact name"]),
        "Existing contact email or name",
    ),
    hinted(
        field("partner", "Partner", &["reseller", "source"]),
        "Existing partner name",
    ),
    hinted(
        field(
            "owner",
            "Owner",
            &["deal owner", "owner email", "assigned to", "salesperson"],
        ),
        "Member email or name",
    ),
    field("description", "Description", &["notes", "details"]),
];

const ACTIVITY_FIELDS: &[Field] = &[
    hinted(
        required("kind", "Type", &["type", "activity type", "kind"]),
        "Note, call, meeting, email or task",
    ),
    required("subject", "Subject", &["summary", "title", "activity"]),
    field("body", "Details", &["notes", "description", "body"]),
    hinted(
        field("due_at", "Due", &["due", "due date", "due at", "date"]),
        "Date and time, like 2026-03-01 14:30",
    ),
    hinted(field("done", "Done", &["completed", "complete", "status"]), "Yes or no"),
    hinted(
        field("assignee", "Assignee", &["assigned to", "owner", "assignee email"]),
        "Member email or name",
    ),
    hinted(
        field("deal", "Deal", &["deal title", "opportunity"]),
        "Existing deal title",
    ),
    hinted(
        field("company", "Company", &["company name", "account"]),
        "Existing company name",
    ),
    hinted(
        field("contact", "Contact", &["person", "contact email", "contact name"]),
        "Existing contact email or name",
    ),
    hinted(field("partner", "Partner", &["reseller"]), "Existing partner name"),
];

const OBJECT_FIELDS: &[Field] = &[
    hinted(
        required("type", "Record type", &["type", "kind", "object type"]),
        "Existing record type name or key",
    ),
    required("name", "Name", &["title", "record name"]),
    field("owner", "Owner", &["owner email", "assigned to"]),
    field("company", "Company", &["company name"]),
    field("contact", "Contact", &["contact email", "contact name"]),
    field("deal", "Deal", &["deal title"]),
    field("notes", "Notes", &["description", "details"]),
    hinted(
        field("fields", "Custom fields", &["fields", "custom fields"]),
        r#"JSON with field keys and lists of values, like {"registration":["KAA 123A"]}"#,
    ),
];

pub fn fields(kind: TransferKind) -> &'static [Field] {
    match kind {
        TransferKind::Companies => COMPANY_FIELDS,
        TransferKind::Contacts => CONTACT_FIELDS,
        TransferKind::Partners => PARTNER_FIELDS,
        TransferKind::Products => PRODUCT_FIELDS,
        TransferKind::Deals => DEAL_FIELDS,
        TransferKind::Activities => ACTIVITY_FIELDS,
        TransferKind::Objects => OBJECT_FIELDS,
        TransferKind::Commissions => &[],
    }
}

pub fn matches_existing(kind: TransferKind) -> Option<&'static str> {
    match kind {
        TransferKind::Companies | TransferKind::Partners => Some("name"),
        TransferKind::Contacts => Some("email"),
        TransferKind::Products => Some("code"),
        _ => None,
    }
}

fn normalize(text: &str) -> String {
    text.chars()
        .filter(char::is_ascii_alphanumeric)
        .collect::<String>()
        .to_ascii_lowercase()
}

pub fn suggest_mapping(kind: TransferKind, headers: &[String]) -> BTreeMap<&'static str, Option<usize>> {
    let normalized: Vec<String> = headers.iter().map(|header| normalize(header)).collect();
    let mut taken = HashSet::new();

    fields(kind)
        .iter()
        .map(|field| {
            let names: Vec<String> = [field.key, field.label]
                .into_iter()
                .chain(field.aliases.iter().copied())
                .map(normalize)
                .collect();
            let column = names.iter().find_map(|name| {
                normalized
                    .iter()
                    .position(|header| header == name)
                    .filter(|index| !taken.contains(index))
            });
            if let Some(index) = column {
                taken.insert(index);
            }
            (field.key, column)
        })
        .collect()
}

pub fn template(kind: TransferKind) -> (Vec<&'static str>, Vec<Vec<Value>>) {
    let headers = fields(kind).iter().map(|field| field.label).collect();
    let example: Vec<&str> = match kind {
        TransferKind::Companies => vec![
            "Tumaini Academy",
            "tumaini.ac.ke",
            "office@tumaini.ac.ke",
            "+254 712 345678",
            "Nairobi",
            "KE",
            "",
            "Three campuses",
        ],
        TransferKind::Contacts => vec![
            "Amina",
            "Wekesa",
            "Head of finance",
            "amina@tumaini.ac.ke",
            "+254 722 000111",
            "Tumaini Academy",
            "",
            "",
            "",
        ],
        TransferKind::Partners => vec![
            "Lakeside Tech",
            "Active",
            "12.5",
            "lakeside.co.ke",
            "hello@lakeside.co.ke",
            "",
            "Kisumu",
            "KE",
            "",
            "2026-03-01",
            "",
        ],
        TransferKind::Products => vec!["SchoolTrack", "SCHOOL", "School management suite", "120000", "Yearly"],
        TransferKind::Deals => vec![
            "Second campus rollout",
            "",
            "Proposal",
            "120000",
            "2026-06-30",
            "Open",
            "",
            "",
            "Tumaini Academy",
            "amina@tumaini.ac.ke",
            "",
            "",
            "",
        ],
        TransferKind::Activities => vec![
            "Task",
            "Send the revised proposal",
            "",
            "2026-06-02 10:00",
            "No",
            "",
            "Second campus rollout",
            "",
            "",
            "",
        ],
        TransferKind::Objects | TransferKind::Commissions => vec![],
    };

    (headers, vec![example.into_iter().map(Value::from).collect()])
}

pub type Row = BTreeMap<String, Option<String>>;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Default, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum MatchMode {
    #[default]
    Update,
    Skip,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum Outcome {
    New,
    Update,
    Skip,
    Issue,
}

#[derive(Debug, Serialize)]
pub struct RowCheck {
    pub outcome: Outcome,
    pub issues: BTreeMap<String, String>,
}

#[derive(Debug, Default, Serialize)]
pub struct Counts {
    pub new: usize,
    pub update: usize,
    pub skip: usize,
    pub issue: usize,
}

#[derive(Debug, Serialize)]
pub struct Review {
    pub rows: Vec<RowCheck>,
    pub counts: Counts,
}

#[derive(Default)]
struct Names(HashMap<String, Vec<Uuid>>);

impl Names {
    fn add(&mut self, name: &str, id: Uuid) {
        let key = name.trim().to_lowercase();
        if !key.is_empty() {
            let ids = self.0.entry(key).or_default();
            if !ids.contains(&id) {
                ids.push(id);
            }
        }
    }

    fn resolve(&self, name: &str, what: &str) -> Result<Uuid, String> {
        match self.0.get(&name.trim().to_lowercase()).map(Vec::as_slice) {
            Some([id]) => Ok(*id),
            Some([_, _, ..]) => Err(format!("More than one {what} is called {name}.")),
            _ => Err(format!("No {what} called {name}.")),
        }
    }
}

struct PipelineNames {
    id: Uuid,
    first_stage: Option<Uuid>,
    stages: Names,
}

struct Directory {
    members: Names,
    companies: Names,
    partners: Names,
    contacts: Names,
    deals: Names,
    products: Names,
    object_types: Names,
    pipelines: HashMap<String, usize>,
    pipeline_list: Vec<PipelineNames>,
}

impl Directory {
    async fn load(tenant: &Tenant) -> laravel::Result<Directory> {
        let workspace_id = tenant.workspace_id;
        let mut directory = Directory {
            members: Names::default(),
            companies: Names::default(),
            partners: Names::default(),
            contacts: Names::default(),
            deals: Names::default(),
            products: Names::default(),
            object_types: Names::default(),
            pipelines: HashMap::new(),
            pipeline_list: Vec::new(),
        };

        for membership in Membership::query()
            .with(Membership::user)
            .filter(Membership::workspace_id.eq(workspace_id) & Membership::is_live())
            .get()
            .await?
        {
            directory.members.add(&membership.user.email, membership.user_id);
            directory.members.add(&membership.user.name, membership.user_id);
        }

        for company in Company::query()
            .filter(Company::workspace_id.eq(workspace_id) & Company::is_live())
            .get()
            .await?
        {
            directory.companies.add(&company.name, company.id);
        }

        for partner in Partner::query()
            .filter(Partner::workspace_id.eq(workspace_id) & Partner::is_live())
            .get()
            .await?
        {
            directory.partners.add(&partner.name, partner.id);
        }

        for contact in Contact::query()
            .filter(Contact::workspace_id.eq(workspace_id) & Contact::is_live())
            .get()
            .await?
        {
            if let Some(email) = &contact.email {
                directory.contacts.add(email, contact.id);
            }
            directory.contacts.add(&contact.full_name(), contact.id);
        }

        for deal in Deal::query()
            .filter(Deal::workspace_id.eq(workspace_id) & Deal::is_live())
            .get()
            .await?
        {
            directory.deals.add(&deal.title, deal.id);
        }

        for product in Product::query()
            .filter(Product::workspace_id.eq(workspace_id))
            .get()
            .await?
        {
            directory.products.add(&product.code, product.id);
        }

        for kind in ObjectType::query()
            .filter(ObjectType::workspace_id.eq(workspace_id) & ObjectType::is_active())
            .get()
            .await?
        {
            directory.object_types.add(&kind.key, kind.id);
            directory.object_types.add(&kind.singular, kind.id);
            directory.object_types.add(&kind.plural, kind.id);
        }

        let stages = PipelineStage::query()
            .filter(PipelineStage::workspace_id.eq(workspace_id) & PipelineStage::is_active())
            .order_by(PipelineStage::position)
            .order_by(PipelineStage::id)
            .get()
            .await?;

        for pipeline in Pipeline::query()
            .filter(Pipeline::workspace_id.eq(workspace_id) & Pipeline::is_active())
            .order_by(Pipeline::position)
            .order_by(Pipeline::id)
            .get()
            .await?
        {
            let mut names = PipelineNames {
                id: pipeline.id,
                first_stage: None,
                stages: Names::default(),
            };
            for stage in stages.iter().filter(|stage| stage.pipeline_id == pipeline.id) {
                names.first_stage.get_or_insert(stage.id);
                names.stages.add(&stage.name, stage.id);
            }
            directory
                .pipelines
                .insert(pipeline.name.trim().to_lowercase(), directory.pipeline_list.len());
            directory.pipeline_list.push(names);
        }

        Ok(directory)
    }
}

struct Cells<'a> {
    row: &'a Row,
    issues: BTreeMap<String, String>,
}

impl<'a> Cells<'a> {
    fn new(row: &'a Row) -> Self {
        Cells {
            row,
            issues: BTreeMap::new(),
        }
    }

    fn raw(&self, key: &str) -> Option<&'a str> {
        self.row
            .get(key)
            .and_then(|value| value.as_deref())
            .map(str::trim)
            .filter(|value| !value.is_empty())
    }

    fn flag(&mut self, key: &str, message: impl Into<String>) {
        self.issues.entry(key.to_owned()).or_insert_with(|| message.into());
    }

    fn text(&mut self, key: &str, max: usize) -> Option<String> {
        let value = self.raw(key)?;
        if value.chars().count() > max {
            self.flag(key, format!("Keep it under {max} characters."));
            return None;
        }
        Some(value.to_owned())
    }

    fn required_text(&mut self, key: &str, max: usize) -> String {
        if self.raw(key).is_none() {
            self.flag(key, "Required.");
        }
        self.text(key, max).unwrap_or_default()
    }

    fn email(&mut self, key: &str) -> Option<String> {
        let value = self.text(key, 256)?.to_lowercase();
        let valid = value.split_once('@').is_some_and(|(local, domain)| {
            !local.is_empty() && domain.contains('.') && !domain.starts_with('.') && !domain.ends_with('.')
        }) && !value.contains(char::is_whitespace)
            && value.matches('@').count() == 1;
        if !valid {
            self.flag(key, "Not a valid email address.");
            return None;
        }
        Some(value)
    }

    fn phone(&mut self, key: &str) -> Option<String> {
        let value: String = self
            .raw(key)?
            .chars()
            .filter(|c| !matches!(c, '-' | '(' | ')' | '.'))
            .collect();
        let value = value.split_whitespace().collect::<Vec<_>>().join(" ");
        let digits = value.strip_prefix('+').unwrap_or(&value);
        if !(6..=16).contains(&value.len()) || !digits.chars().all(|c| c.is_ascii_digit() || c == ' ') {
            self.flag(key, "Use digits and spaces, with an optional leading +.");
            return None;
        }
        Some(value)
    }

    fn website(&mut self, key: &str) -> Option<String> {
        let value = self.text(key, 248)?;
        let value = if value.contains("://") {
            value
        } else {
            format!("https://{value}")
        };
        let host = value.split("://").nth(1).unwrap_or_default();
        if !host.contains('.') || value.contains(char::is_whitespace) {
            self.flag(key, "Not a valid web address.");
            return None;
        }
        Some(value)
    }

    fn country(&mut self, key: &str) -> Option<String> {
        let value = self.raw(key)?.to_uppercase();
        if value.len() != 2 || !value.chars().all(|c| c.is_ascii_alphabetic()) {
            self.flag(key, "Use the 2-letter country code, like KE.");
            return None;
        }
        Some(value)
    }

    fn money(&mut self, key: &str, currency: &str) -> Option<Money> {
        let raw = self.raw(key)?;
        let cleaned: String = raw
            .chars()
            .filter(|c| c.is_ascii_digit() || matches!(c, '.' | '-'))
            .collect();
        let parsed = cleaned
            .parse::<Decimal>()
            .ok()
            .and_then(|amount| Money::from_decimal(&amount, currency));
        if parsed.is_none() {
            self.flag(key, format!("Not an amount in {}.", money::symbol(currency)));
        }
        parsed
    }

    fn percent(&mut self, key: &str) -> Option<i32> {
        let raw = self.raw(key)?;
        let cleaned: String = raw.chars().filter(|c| c.is_ascii_digit() || *c == '.').collect();
        let bps = cleaned
            .parse::<Decimal>()
            .ok()
            .and_then(|value| money::bps_from_percent(&value));
        if bps.is_none() {
            self.flag(key, "Use a percentage between 0 and 100.");
        }
        bps
    }

    fn date(&mut self, key: &str) -> Option<Date> {
        let raw = self.raw(key)?;
        let parsed = parse_date(raw);
        if parsed.is_none() {
            self.flag(key, "Use a date like 2026-03-01 or 01/03/2026.");
        }
        parsed
    }

    fn moment(&mut self, key: &str, timezone: &str) -> Option<Timestamp> {
        let raw = self.raw(key)?;
        let parsed = parse_date_time(raw)
            .and_then(|local| local.in_tz(timezone).ok())
            .map(|zoned| zoned.timestamp());
        if parsed.is_none() {
            self.flag(key, "Use a date and time like 2026-03-01 14:30.");
        }
        parsed
    }

    fn flag_value(&mut self, key: &str) -> Option<bool> {
        let raw = self.raw(key)?.to_lowercase();
        match raw.as_str() {
            "yes" | "y" | "true" | "1" | "done" | "x" | "completed" | "complete" => Some(true),
            "no" | "n" | "false" | "0" | "open" | "pending" => Some(false),
            _ => {
                self.flag(key, "Use yes or no.");
                None
            }
        }
    }

    fn choice<T: Copy>(&mut self, key: &str, options: &[(&str, T)], help: &str) -> Option<T> {
        let raw = normalize(self.raw(key)?);
        let found = options
            .iter()
            .find(|(name, _)| normalize(name) == raw)
            .map(|(_, value)| *value);
        if found.is_none() {
            self.flag(key, format!("Use {help}."));
        }
        found
    }

    fn reference(&mut self, key: &str, names: &Names, what: &str) -> Option<Uuid> {
        let raw = self.raw(key)?;
        match names.resolve(raw, what) {
            Ok(id) => Some(id),
            Err(message) => {
                self.flag(key, message);
                None
            }
        }
    }
}

fn parse_date(raw: &str) -> Option<Date> {
    let date_part = raw.split([' ', 'T']).next()?;
    let parts: Vec<&str> = date_part.split(['-', '/', '.']).collect();
    let [a, b, c] = parts.as_slice() else {
        return None;
    };
    let (year, month, day) = if a.len() == 4 {
        (a.parse::<i16>().ok()?, b.parse::<i8>().ok()?, c.parse::<i8>().ok()?)
    } else {
        let year = c.parse::<i16>().ok()?;
        let year = if c.len() == 2 { 2000 + year } else { year };
        (year, b.parse::<i8>().ok()?, a.parse::<i8>().ok()?)
    };
    Date::new(year, month, day).ok()
}

fn parse_date_time(raw: &str) -> Option<DateTime> {
    let date = parse_date(raw)?;
    let time = raw.split([' ', 'T']).nth(1).unwrap_or("09:00");
    let mut parts = time.split(':');
    let hour = parts.next()?.parse::<i8>().ok()?;
    let minute = parts.next().unwrap_or("0").parse::<i8>().ok()?;
    date.to_datetime(laravel::time::civil::Time::new(hour, minute, 0, 0).ok()?)
        .into()
}

const PARTNER_STATUSES: &[(&str, PartnerStatus)] = &[
    ("prospect", PartnerStatus::Prospect),
    ("onboarding", PartnerStatus::Onboarding),
    ("active", PartnerStatus::Active),
    ("paused", PartnerStatus::Paused),
    ("ended", PartnerStatus::Ended),
];

const BILLING_PERIODS: &[(&str, BillingPeriod)] = &[
    ("one-off", BillingPeriod::OneOff),
    ("one off", BillingPeriod::OneOff),
    ("once", BillingPeriod::OneOff),
    ("monthly", BillingPeriod::Monthly),
    ("quarterly", BillingPeriod::Quarterly),
    ("yearly", BillingPeriod::Yearly),
    ("annual", BillingPeriod::Yearly),
    ("annually", BillingPeriod::Yearly),
];

const DEAL_STATUSES: &[(&str, DealStatus)] = &[
    ("open", DealStatus::Open),
    ("won", DealStatus::Won),
    ("lost", DealStatus::Lost),
];

const ACTIVITY_KINDS: &[(&str, ActivityKind)] = &[
    ("note", ActivityKind::Note),
    ("call", ActivityKind::Call),
    ("meeting", ActivityKind::Meeting),
    ("email", ActivityKind::Email),
    ("task", ActivityKind::Task),
];

enum Draft {
    Company {
        name: String,
        website: Option<String>,
        email: Option<String>,
        phone: Option<String>,
        city: Option<String>,
        country: Option<String>,
        owner_id: Option<Uuid>,
        notes: Option<String>,
    },
    Contact {
        first_name: String,
        last_name: Option<String>,
        job_title: Option<String>,
        email: Option<String>,
        phone: Option<String>,
        company_id: Option<Uuid>,
        partner_id: Option<Uuid>,
        owner_id: Option<Uuid>,
        notes: Option<String>,
    },
    Partner {
        name: String,
        status: Option<PartnerStatus>,
        commission_bps: Option<i32>,
        website: Option<String>,
        email: Option<String>,
        phone: Option<String>,
        city: Option<String>,
        country: Option<String>,
        owner_id: Option<Uuid>,
        joined_on: Option<Date>,
        notes: Option<String>,
    },
    Product {
        name: String,
        code: String,
        description: Option<String>,
        price: Option<Money>,
        billing_period: Option<BillingPeriod>,
    },
    Deal {
        title: String,
        pipeline_id: Uuid,
        stage_id: Uuid,
        value: Option<Money>,
        expected_close_on: Option<Date>,
        status: DealStatus,
        closed_on: Option<Date>,
        lost_reason: Option<String>,
        company_id: Option<Uuid>,
        contact_id: Option<Uuid>,
        partner_id: Option<Uuid>,
        owner_id: Option<Uuid>,
        description: Option<String>,
    },
    Activity {
        kind: ActivityKind,
        subject: String,
        body: Option<String>,
        due_at: Option<Timestamp>,
        done: bool,
        assignee_id: Option<Uuid>,
        deal_id: Option<Uuid>,
        company_id: Option<Uuid>,
        contact_id: Option<Uuid>,
        partner_id: Option<Uuid>,
    },
    Object {
        object_type_id: Uuid,
        name: String,
        owner_id: Option<Uuid>,
        company_id: Option<Uuid>,
        contact_id: Option<Uuid>,
        deal_id: Option<Uuid>,
        notes: Option<String>,
        values: BTreeMap<String, Vec<String>>,
    },
}

fn draft(
    kind: TransferKind,
    row: &Row,
    tenant: &Tenant,
    directory: &Directory,
) -> (Option<Draft>, BTreeMap<String, String>) {
    let mut cells = Cells::new(row);
    let currency = tenant.currency.as_str();

    let draft = match kind {
        TransferKind::Companies => Draft::Company {
            name: cells.required_text("name", 256),
            website: cells.website("website"),
            email: cells.email("email"),
            phone: cells.phone("phone"),
            city: cells.text("city", 128),
            country: cells.country("country"),
            owner_id: cells.reference("owner", &directory.members, "member"),
            notes: cells.text("notes", 10_000),
        },
        TransferKind::Contacts => Draft::Contact {
            first_name: cells.required_text("first_name", 128),
            last_name: cells.text("last_name", 128),
            job_title: cells.text("job_title", 128),
            email: cells.email("email"),
            phone: cells.phone("phone"),
            company_id: cells.reference("company", &directory.companies, "company"),
            partner_id: cells.reference("partner", &directory.partners, "partner"),
            owner_id: cells.reference("owner", &directory.members, "member"),
            notes: cells.text("notes", 10_000),
        },
        TransferKind::Partners => Draft::Partner {
            name: cells.required_text("name", 256),
            status: cells.choice(
                "status",
                PARTNER_STATUSES,
                "prospect, onboarding, active, paused or ended",
            ),
            commission_bps: cells.percent("commission"),
            website: cells.website("website"),
            email: cells.email("email"),
            phone: cells.phone("phone"),
            city: cells.text("city", 128),
            country: cells.country("country"),
            owner_id: cells.reference("owner", &directory.members, "member"),
            joined_on: cells.date("joined_on"),
            notes: cells.text("notes", 10_000),
        },
        TransferKind::Products => {
            let code = cells.required_text("code", 32).to_uppercase();
            Draft::Product {
                name: cells.required_text("name", 128),
                code,
                description: cells.text("description", 10_000),
                price: cells.money("price", currency),
                billing_period: cells.choice(
                    "billing_period",
                    BILLING_PERIODS,
                    "one-off, monthly, quarterly or yearly",
                ),
            }
        }
        TransferKind::Deals => {
            let pipeline = match cells.raw("pipeline") {
                Some(name) => match directory.pipelines.get(&name.to_lowercase()) {
                    Some(index) => directory.pipeline_list.get(*index),
                    None => {
                        cells.flag("pipeline", format!("No pipeline called {name}."));
                        None
                    }
                },
                None => directory.pipeline_list.first(),
            };
            let stage_id = pipeline.and_then(|pipeline| match cells.raw("stage") {
                Some(_) => cells.reference("stage", &pipeline.stages, "stage in that pipeline"),
                None => pipeline.first_stage,
            });
            if pipeline.is_some() && stage_id.is_none() && cells.raw("stage").is_none() {
                cells.flag("stage", "That pipeline has no stages.");
            }
            let status = cells
                .choice("status", DEAL_STATUSES, "open, won or lost")
                .unwrap_or(DealStatus::Open);

            Draft::Deal {
                title: cells.required_text("title", 256),
                pipeline_id: pipeline.map(|pipeline| pipeline.id).unwrap_or_default(),
                stage_id: stage_id.unwrap_or_default(),
                value: cells.money("value", currency),
                expected_close_on: cells.date("expected_close_on"),
                status,
                closed_on: cells.date("closed_on"),
                lost_reason: cells.text("lost_reason", 256),
                company_id: cells.reference("company", &directory.companies, "company"),
                contact_id: cells.reference("contact", &directory.contacts, "contact"),
                partner_id: cells.reference("partner", &directory.partners, "partner"),
                owner_id: cells.reference("owner", &directory.members, "member"),
                description: cells.text("description", 10_000),
            }
        }
        TransferKind::Activities => {
            let kind = cells.choice("kind", ACTIVITY_KINDS, "note, call, meeting, email or task");
            if cells.raw("kind").is_none() {
                cells.flag("kind", "Required.");
            }
            let due_at = cells.moment("due_at", &tenant.timezone);
            if kind == Some(ActivityKind::Task) && due_at.is_none() && cells.raw("due_at").is_none() {
                cells.flag("due_at", "Tasks need a due date.");
            }

            Draft::Activity {
                kind: kind.unwrap_or(ActivityKind::Note),
                subject: cells.required_text("subject", 256),
                body: cells.text("body", 20_000),
                due_at,
                done: cells.flag_value("done").unwrap_or(false),
                assignee_id: cells.reference("assignee", &directory.members, "member"),
                deal_id: cells.reference("deal", &directory.deals, "deal"),
                company_id: cells.reference("company", &directory.companies, "company"),
                contact_id: cells.reference("contact", &directory.contacts, "contact"),
                partner_id: cells.reference("partner", &directory.partners, "partner"),
            }
        }
        TransferKind::Objects => {
            let _ = cells.required_text("type", 64);
            let object_type_id = cells.reference("type", &directory.object_types, "record type");
            let name = cells.required_text("name", 256);
            let owner_id = cells.reference("owner", &directory.members, "member");
            let company_id = cells.reference("company", &directory.companies, "company");
            let contact_id = cells.reference("contact", &directory.contacts, "contact");
            let deal_id = cells.reference("deal", &directory.deals, "deal");
            let notes = cells.text("notes", 20_000);
            let mut values = BTreeMap::new();
            if let Some(raw) = cells.text("fields", 20_000) {
                match serde_json::from_str::<BTreeMap<String, Vec<String>>>(&raw) {
                    Ok(parsed) if parsed.len() <= 100 => values = parsed,
                    _ => cells.flag("fields", "Use JSON with field keys and arrays of text values."),
                }
            }
            Draft::Object {
                object_type_id: object_type_id.unwrap_or_default(),
                name,
                owner_id,
                company_id,
                contact_id,
                deal_id,
                notes,
                values,
            }
        }
        TransferKind::Commissions => return (None, BTreeMap::new()),
    };

    let issues = cells.issues;
    ((issues.is_empty()).then_some(draft), issues)
}

fn match_key(kind: TransferKind, row: &Row) -> Option<String> {
    let key = matches_existing(kind)?;
    let value = row.get(key)?.as_deref()?.trim();
    if value.is_empty() {
        return None;
    }
    Some(if kind == TransferKind::Products {
        value.to_uppercase()
    } else {
        value.to_lowercase()
    })
}

fn existing(kind: TransferKind, key: &str, directory: &Directory, contacts_by_email: &Names) -> Option<Uuid> {
    let names = match kind {
        TransferKind::Companies => &directory.companies,
        TransferKind::Partners => &directory.partners,
        TransferKind::Products => &directory.products,
        TransferKind::Contacts => contacts_by_email,
        _ => return None,
    };
    names.resolve(key, "").ok()
}

struct Planned {
    check: RowCheck,
    draft: Option<Draft>,
    target: Option<Uuid>,
}

async fn plan(kind: TransferKind, rows: &[Row], mode: MatchMode, tenant: &Tenant) -> laravel::Result<Vec<Planned>> {
    let directory = Directory::load(tenant).await?;

    let mut contacts_by_email = Names::default();
    if kind == TransferKind::Contacts {
        for contact in Contact::query()
            .filter(Contact::workspace_id.eq(tenant.workspace_id) & Contact::is_live())
            .filter(Contact::email.is_not_null())
            .get()
            .await?
        {
            if let Some(email) = &contact.email {
                contacts_by_email.add(email, contact.id);
            }
        }
    }

    let mut first_seen: HashMap<String, usize> = HashMap::new();
    let mut planned = Vec::with_capacity(rows.len());
    let mut fields_by_type: HashMap<Uuid, Vec<CustomField>> = HashMap::new();

    for (index, row) in rows.iter().enumerate() {
        if row.get("_skip").is_some_and(|flag| flag.as_deref() == Some("1")) {
            planned.push(Planned {
                check: RowCheck {
                    outcome: Outcome::Skip,
                    issues: BTreeMap::new(),
                },
                draft: None,
                target: None,
            });
            continue;
        }

        let (mut draft, mut issues) = draft(kind, row, tenant, &directory);
        if let Some(Draft::Object {
            object_type_id, values, ..
        }) = &mut draft
            && !values.is_empty()
        {
            if !fields_by_type.contains_key(object_type_id) {
                let fields = records::active_fields(tenant, Entity::Object, Some(*object_type_id)).await?;
                fields_by_type.insert(*object_type_id, fields);
            }
            match resolve_object_fields(tenant, &fields_by_type[object_type_id], values) {
                Ok(keyed) => *values = keyed,
                Err(problem) => {
                    issues.insert("fields".to_owned(), problem);
                }
            }
        }
        let key = match_key(kind, row);

        if let (Some(key), Some(field)) = (&key, matches_existing(kind))
            && let Some(first) = first_seen.get(key)
        {
            issues.insert(
                field.to_owned(),
                format!("Same as row {}. Keep one of them.", first + 1),
            );
        }
        if let Some(key) = &key {
            first_seen.entry(key.clone()).or_insert(index);
        }

        let target = key
            .as_deref()
            .and_then(|key| existing(kind, key, &directory, &contacts_by_email));

        let outcome = if !issues.is_empty() {
            Outcome::Issue
        } else if target.is_some() {
            match mode {
                MatchMode::Update => Outcome::Update,
                MatchMode::Skip => Outcome::Skip,
            }
        } else {
            Outcome::New
        };

        planned.push(Planned {
            check: RowCheck { outcome, issues },
            draft: if outcome == Outcome::Issue { None } else { draft },
            target,
        });
    }

    Ok(planned)
}

fn resolve_object_fields(
    tenant: &Tenant,
    fields: &[CustomField],
    values: &BTreeMap<String, Vec<String>>,
) -> Result<BTreeMap<String, Vec<String>>, String> {
    let mut keyed = BTreeMap::new();
    for (key, submitted) in values {
        let Some(field) = fields
            .iter()
            .find(|field| field.key == *key || field.id.to_string() == *key)
        else {
            return Err(format!("No field with key \"{key}\" on this record type."));
        };
        records::check_value(tenant, field, submitted).map_err(|message| format!("{}: {message}", field.label))?;
        keyed.insert(field.id.to_string(), submitted.clone());
    }
    Ok(keyed)
}

fn counts<'a>(checks: impl Iterator<Item = &'a RowCheck>) -> Counts {
    let mut counts = Counts::default();
    for check in checks {
        match check.outcome {
            Outcome::New => counts.new += 1,
            Outcome::Update => counts.update += 1,
            Outcome::Skip => counts.skip += 1,
            Outcome::Issue => counts.issue += 1,
        }
    }
    counts
}

pub async fn review(kind: TransferKind, rows: &[Row], mode: MatchMode, tenant: &Tenant) -> laravel::Result<Review> {
    let planned = plan(kind, rows, mode, tenant).await?;
    let counts = counts(planned.iter().map(|planned| &planned.check));

    Ok(Review {
        rows: planned.into_iter().map(|planned| planned.check).collect(),
        counts,
    })
}

pub enum Committed {
    Done(Import),
    Blocked(Counts),
}

pub async fn commit(
    kind: TransferKind,
    file_name: &str,
    rows: &[Row],
    mode: MatchMode,
    tenant: &Tenant,
) -> laravel::Result<Committed> {
    let planned = plan(kind, rows, mode, tenant).await?;
    let counts = counts(planned.iter().map(|planned| &planned.check));

    if counts.issue > 0 || counts.new + counts.update == 0 {
        return Ok(Committed::Blocked(counts));
    }

    let mut import = create!(Import {
        workspace_id: tenant.workspace_id,
        kind,
        file_name,
        importer_id: tenant.user_id,
    })
    .await?;

    for planned in planned {
        let Some(draft) = planned.draft else {
            continue;
        };
        match planned.check.outcome {
            Outcome::New => insert(draft, tenant, import.id).await?,
            Outcome::Update => {
                if let Some(target) = planned.target {
                    revise(draft, target, tenant).await?;
                }
            }
            Outcome::Skip | Outcome::Issue => {}
        }
    }

    update!(import {
        created_count: counts.new as i32,
        updated_count: counts.update as i32,
        skipped_count: counts.skip as i32,
    })
    .await?;

    Ok(Committed::Done(import))
}

async fn insert(draft: Draft, tenant: &Tenant, import_id: Uuid) -> laravel::Result<()> {
    let workspace_id = tenant.workspace_id;

    match draft {
        Draft::Company {
            name,
            website,
            email,
            phone,
            city,
            country,
            owner_id,
            notes,
        } => {
            create!(Company {
                workspace_id,
                name,
                website,
                email,
                phone,
                city,
                country,
                owner_id,
                notes,
                import_id,
            })
            .await?;
        }
        Draft::Contact {
            first_name,
            last_name,
            job_title,
            email,
            phone,
            company_id,
            partner_id,
            owner_id,
            notes,
        } => {
            create!(Contact {
                workspace_id,
                first_name,
                last_name,
                job_title,
                email,
                phone,
                company_id,
                partner_id,
                owner_id,
                notes,
                import_id,
            })
            .await?;
        }
        Draft::Partner {
            name,
            status,
            commission_bps,
            website,
            email,
            phone,
            city,
            country,
            owner_id,
            joined_on,
            notes,
        } => {
            create!(Partner {
                workspace_id,
                name,
                status: status.unwrap_or(PartnerStatus::Prospect),
                commission_bps: commission_bps.unwrap_or(0),
                website,
                email,
                phone,
                city,
                country,
                owner_id,
                joined_on,
                notes,
                import_id,
            })
            .await?;
        }
        Draft::Product {
            name,
            code,
            description,
            price,
            billing_period,
        } => {
            create!(Product {
                workspace_id,
                name,
                code,
                description,
                price_minor: price.map_or(0, |price| price.minor),
                currency: &tenant.currency,
                billing_period: billing_period.unwrap_or(BillingPeriod::OneOff),
                import_id,
            })
            .await?;
        }
        Draft::Deal {
            title,
            pipeline_id,
            stage_id,
            value,
            expected_close_on,
            status,
            closed_on,
            lost_reason,
            company_id,
            contact_id,
            partner_id,
            owner_id,
            description,
        } => {
            let deal = create!(Deal {
                workspace_id,
                pipeline_id,
                pipeline_stage_id: stage_id,
                title,
                company_id,
                contact_id,
                partner_id,
                owner_id: owner_id.unwrap_or(tenant.user_id),
                value_minor: value.map_or(0, |value| value.minor),
                currency: &tenant.currency,
                expected_close_on,
                stage_entered_at: laravel::now(),
                description,
                import_id,
            })
            .await?;

            actions::deals::record_opening(&deal, tenant.user_id).await?;

            let mut closed = match status {
                DealStatus::Open => return Ok(()),
                DealStatus::Won => actions::deals::win(deal, None, tenant.user_id).await?,
                DealStatus::Lost => actions::deals::lose(deal, lost_reason, tenant.user_id).await?,
            };

            if let Some(closed_on) = closed_on {
                let closed_at = closed_on
                    .to_datetime(laravel::time::civil::Time::midnight())
                    .in_tz(&tenant.timezone)?
                    .timestamp();
                update!(closed { closed_at }).await?;
            }
        }
        Draft::Activity {
            kind,
            subject,
            body,
            due_at,
            done,
            assignee_id,
            deal_id,
            company_id,
            contact_id,
            partner_id,
        } => {
            let is_task = kind == ActivityKind::Task || due_at.is_some();
            let assignee_id = if is_task {
                Some(assignee_id.unwrap_or(tenant.user_id))
            } else {
                assignee_id
            };

            create!(Activity {
                workspace_id,
                kind,
                subject,
                body,
                due_at,
                completed_at: (!is_task || done).then(laravel::now),
                assignee_id,
                creator_id: tenant.user_id,
                deal_id,
                company_id,
                contact_id,
                partner_id,
                import_id,
            })
            .await?;
        }
        Draft::Object {
            object_type_id,
            name,
            owner_id,
            company_id,
            contact_id,
            deal_id,
            notes,
            values,
        } => {
            let object = create!(Object {
                workspace_id,
                object_type_id,
                name,
                owner_id: Some(owner_id.unwrap_or(tenant.user_id)),
                company_id,
                contact_id,
                deal_id,
                notes,
                import_id: Some(import_id),
            })
            .await?;
            if !values.is_empty() {
                records::save_values(tenant, Entity::Object, object.id, &values).await?;
            }
        }
    }

    Ok(())
}

async fn revise(draft: Draft, target: Uuid, tenant: &Tenant) -> laravel::Result<()> {
    let workspace_id = tenant.workspace_id;

    match draft {
        Draft::Company {
            website,
            email,
            phone,
            city,
            country,
            owner_id,
            notes,
            ..
        } => {
            let mut company = Company::query()
                .filter(Company::workspace_id.eq(workspace_id) & Company::id.eq(target))
                .first_or_fail()
                .await?;
            let mut change = company.update();
            if let Some(value) = website {
                change = change.website(Some(value));
            }
            if let Some(value) = email {
                change = change.email(Some(value));
            }
            if let Some(value) = phone {
                change = change.phone(Some(value));
            }
            if let Some(value) = city {
                change = change.city(Some(value));
            }
            if let Some(value) = country {
                change = change.country(Some(value));
            }
            if let Some(value) = owner_id {
                change = change.owner_id(Some(value));
            }
            if let Some(value) = notes {
                change = change.notes(Some(value));
            }
            change.await?;
        }
        Draft::Contact {
            first_name,
            last_name,
            job_title,
            phone,
            company_id,
            partner_id,
            owner_id,
            notes,
            ..
        } => {
            let mut contact = Contact::query()
                .filter(Contact::workspace_id.eq(workspace_id) & Contact::id.eq(target))
                .first_or_fail()
                .await?;
            let mut change = contact.update().first_name(first_name);
            if let Some(value) = last_name {
                change = change.last_name(Some(value));
            }
            if let Some(value) = job_title {
                change = change.job_title(Some(value));
            }
            if let Some(value) = phone {
                change = change.phone(Some(value));
            }
            if let Some(value) = company_id {
                change = change.company_id(Some(value));
            }
            if let Some(value) = partner_id {
                change = change.partner_id(Some(value));
            }
            if let Some(value) = owner_id {
                change = change.owner_id(Some(value));
            }
            if let Some(value) = notes {
                change = change.notes(Some(value));
            }
            change.await?;
        }
        Draft::Partner {
            status,
            commission_bps,
            website,
            email,
            phone,
            city,
            country,
            owner_id,
            joined_on,
            notes,
            ..
        } => {
            let mut partner = Partner::query()
                .filter(Partner::workspace_id.eq(workspace_id) & Partner::id.eq(target))
                .first_or_fail()
                .await?;
            let mut change = partner.update();
            if let Some(value) = status {
                change = change.status(value);
            }
            if let Some(value) = commission_bps {
                change = change.commission_bps(value);
            }
            if let Some(value) = website {
                change = change.website(Some(value));
            }
            if let Some(value) = email {
                change = change.email(Some(value));
            }
            if let Some(value) = phone {
                change = change.phone(Some(value));
            }
            if let Some(value) = city {
                change = change.city(Some(value));
            }
            if let Some(value) = country {
                change = change.country(Some(value));
            }
            if let Some(value) = owner_id {
                change = change.owner_id(Some(value));
            }
            if let Some(value) = joined_on {
                change = change.joined_on(Some(value));
            }
            if let Some(value) = notes {
                change = change.notes(Some(value));
            }
            change.await?;
        }
        Draft::Product {
            name,
            description,
            price,
            billing_period,
            ..
        } => {
            let mut product = Product::query()
                .filter(Product::workspace_id.eq(workspace_id) & Product::id.eq(target))
                .first_or_fail()
                .await?;
            let mut change = product.update().name(name);
            if let Some(value) = description {
                change = change.description(Some(value));
            }
            if let Some(value) = price {
                change = change.price_minor(value.minor);
            }
            if let Some(value) = billing_period {
                change = change.billing_period(value);
            }
            change.await?;
        }
        Draft::Deal { .. } | Draft::Activity { .. } | Draft::Object { .. } => {}
    }

    Ok(())
}

#[derive(Debug, Default, Serialize)]
pub struct Undone {
    pub removed: usize,
    pub kept: usize,
}

pub async fn undo(mut import: Import, tenant: &Tenant) -> laravel::Result<Undone> {
    let workspace_id = tenant.workspace_id;
    let import_id = import.id;
    let mut undone = Undone::default();

    if import.kind == TransferKind::Objects {
        let objects = Object::query()
            .filter(Object::workspace_id.eq(workspace_id) & Object::import_id.eq(import_id) & Object::is_live())
            .get()
            .await?;
        for mut object in objects {
            let in_use = Activity::query()
                .filter(Activity::workspace_id.eq(workspace_id) & Activity::object_id.eq(object.id))
                .filter(Activity::is_live())
                .exists()
                .await?;
            if in_use {
                undone.kept += 1;
                continue;
            }
            update!(object {
                deleted_at: laravel::now()
            })
            .await?;
            undone.removed += 1;
        }
    }

    let activities = Activity::query()
        .filter(Activity::workspace_id.eq(workspace_id) & Activity::import_id.eq(import_id) & Activity::is_live())
        .get()
        .await?;
    for mut activity in activities {
        update!(activity {
            deleted_at: laravel::now()
        })
        .await?;
        undone.removed += 1;
    }

    let deals = Deal::query()
        .filter(Deal::workspace_id.eq(workspace_id) & Deal::import_id.eq(import_id) & Deal::is_live())
        .get()
        .await?;
    for mut deal in deals {
        let now = laravel::now().timestamp();
        actions::deals::void_unpaid_commissions(&deal, now).await?;
        update!(deal { deleted_at: now }).await?;
        undone.removed += 1;
    }

    let contacts = Contact::query()
        .filter(Contact::workspace_id.eq(workspace_id) & Contact::import_id.eq(import_id) & Contact::is_live())
        .get()
        .await?;
    for mut contact in contacts {
        let used = Deal::query()
            .filter(Deal::workspace_id.eq(workspace_id) & Deal::contact_id.eq(contact.id) & Deal::is_live())
            .exists()
            .await?;
        if used {
            undone.kept += 1;
        } else {
            update!(contact {
                deleted_at: laravel::now()
            })
            .await?;
            undone.removed += 1;
        }
    }

    let partners = Partner::query()
        .filter(Partner::workspace_id.eq(workspace_id) & Partner::import_id.eq(import_id) & Partner::is_live())
        .get()
        .await?;
    for mut partner in partners {
        let used = Deal::query()
            .filter(Deal::workspace_id.eq(workspace_id) & Deal::partner_id.eq(partner.id) & Deal::is_live())
            .exists()
            .await?
            || Contact::query()
                .filter(
                    Contact::workspace_id.eq(workspace_id) & Contact::partner_id.eq(partner.id) & Contact::is_live(),
                )
                .exists()
                .await?;
        if used {
            undone.kept += 1;
        } else {
            update!(partner {
                deleted_at: laravel::now()
            })
            .await?;
            undone.removed += 1;
        }
    }

    let companies = Company::query()
        .filter(Company::workspace_id.eq(workspace_id) & Company::import_id.eq(import_id) & Company::is_live())
        .get()
        .await?;
    for mut company in companies {
        let used = Deal::query()
            .filter(Deal::workspace_id.eq(workspace_id) & Deal::company_id.eq(company.id) & Deal::is_live())
            .exists()
            .await?
            || Contact::query()
                .filter(
                    Contact::workspace_id.eq(workspace_id) & Contact::company_id.eq(company.id) & Contact::is_live(),
                )
                .exists()
                .await?;
        if used {
            undone.kept += 1;
        } else {
            update!(company {
                deleted_at: laravel::now()
            })
            .await?;
            undone.removed += 1;
        }
    }

    let products = Product::query()
        .filter(Product::workspace_id.eq(workspace_id) & Product::import_id.eq(import_id) & Product::is_active())
        .get()
        .await?;
    for mut product in products {
        update!(product {
            archived_at: laravel::now()
        })
        .await?;
        undone.removed += 1;
    }

    update!(import {
        undone_at: laravel::now()
    })
    .await?;

    Ok(undone)
}

pub struct Exporter<'a> {
    tenant: &'a Tenant,
}

impl<'a> Exporter<'a> {
    pub fn new(tenant: &'a Tenant) -> Self {
        Exporter { tenant }
    }

    fn moment(&self, value: Option<Timestamp>) -> Value {
        value
            .and_then(|value| value.in_tz(&self.tenant.timezone).ok())
            .map_or(Value::Null, |zoned| {
                Value::from(zoned.strftime("%Y-%m-%d %H:%M").to_string())
            })
    }

    fn day(value: Option<Date>) -> Value {
        value.map_or(Value::Null, |date| Value::from(date.to_string()))
    }

    fn amount(minor: i64, currency: &str) -> Value {
        let exponent = money::exponent(currency);
        let major = minor as f64 / 10_f64.powi(exponent as i32);
        serde_json::Number::from_f64(major).map_or(Value::Null, Value::Number)
    }

    fn percent(bps: i32) -> Value {
        serde_json::Number::from_f64(f64::from(bps) / 100.0).map_or(Value::Null, Value::Number)
    }

    fn text(value: &Option<String>) -> Value {
        value.clone().map_or(Value::Null, Value::from)
    }

    fn user(value: Option<&User>) -> Value {
        value.map_or(Value::Null, |user| Value::from(user.email.clone()))
    }

    pub fn companies(&self, records: Vec<Company>) -> (Vec<&'static str>, Vec<Vec<Value>>) {
        let headers = vec![
            "ID", "Name", "Website", "Email", "Phone", "City", "Country", "Owner", "Notes", "Created",
        ];
        let rows = records
            .into_iter()
            .map(|record| {
                vec![
                    Value::from(record.id.to_string()),
                    Value::from(record.name.clone()),
                    Self::text(&record.website),
                    Self::text(&record.email),
                    Self::text(&record.phone),
                    Self::text(&record.city),
                    Self::text(&record.country),
                    Self::user(record.owner.as_ref()),
                    Self::text(&record.notes),
                    self.moment(Some(record.created_at)),
                ]
            })
            .collect();
        (headers, rows)
    }

    pub fn contacts(&self, records: Vec<Contact>) -> (Vec<&'static str>, Vec<Vec<Value>>) {
        let headers = vec![
            "ID",
            "First name",
            "Last name",
            "Job title",
            "Email",
            "Phone",
            "Company",
            "Partner",
            "Owner",
            "Notes",
            "Created",
        ];
        let rows = records
            .into_iter()
            .map(|record| {
                vec![
                    Value::from(record.id.to_string()),
                    Value::from(record.first_name.clone()),
                    Self::text(&record.last_name),
                    Self::text(&record.job_title),
                    Self::text(&record.email),
                    Self::text(&record.phone),
                    record
                        .company
                        .as_ref()
                        .map_or(Value::Null, |company: &Company| Value::from(company.name.clone())),
                    record
                        .partner
                        .as_ref()
                        .map_or(Value::Null, |partner: &Partner| Value::from(partner.name.clone())),
                    Self::user(record.owner.as_ref()),
                    Self::text(&record.notes),
                    self.moment(Some(record.created_at)),
                ]
            })
            .collect();
        (headers, rows)
    }

    pub fn partners(&self, records: Vec<Partner>) -> (Vec<&'static str>, Vec<Vec<Value>>) {
        let headers = vec![
            "ID",
            "Name",
            "Status",
            "Commission %",
            "Website",
            "Email",
            "Phone",
            "City",
            "Country",
            "Owner",
            "Joined",
            "Notes",
            "Created",
        ];
        let rows = records
            .into_iter()
            .map(|record| {
                vec![
                    Value::from(record.id.to_string()),
                    Value::from(record.name.clone()),
                    Value::from(label_of(PARTNER_STATUSES, record.status)),
                    Self::percent(record.commission_bps),
                    Self::text(&record.website),
                    Self::text(&record.email),
                    Self::text(&record.phone),
                    Self::text(&record.city),
                    Self::text(&record.country),
                    Self::user(record.owner.as_ref()),
                    Self::day(record.joined_on),
                    Self::text(&record.notes),
                    self.moment(Some(record.created_at)),
                ]
            })
            .collect();
        (headers, rows)
    }

    pub fn products(&self, records: Vec<Product>) -> (Vec<&'static str>, Vec<Vec<Value>>) {
        let headers = vec![
            "ID",
            "Name",
            "Code",
            "Description",
            "Price",
            "Currency",
            "Billing period",
            "Archived",
            "Created",
        ];
        let rows = records
            .into_iter()
            .map(|record| {
                vec![
                    Value::from(record.id.to_string()),
                    Value::from(record.name.clone()),
                    Value::from(record.code.clone()),
                    Self::text(&record.description),
                    Self::amount(record.price_minor, &record.currency),
                    Value::from(record.currency.clone()),
                    Value::from(label_of(BILLING_PERIODS, record.billing_period)),
                    Value::from(record.archived_at.is_some()),
                    self.moment(Some(record.created_at)),
                ]
            })
            .collect();
        (headers, rows)
    }

    pub fn deals(&self, records: Vec<Deal>) -> (Vec<&'static str>, Vec<Vec<Value>>) {
        let headers = vec![
            "ID",
            "Title",
            "Pipeline",
            "Stage",
            "Value",
            "Currency",
            "Expected close",
            "Status",
            "Closed on",
            "Lost reason",
            "Company",
            "Contact",
            "Partner",
            "Owner",
            "Description",
            "Created",
        ];
        let rows = records
            .into_iter()
            .map(|record| {
                let closed_on = record
                    .closed_at
                    .and_then(|closed| closed.in_tz(&self.tenant.timezone).ok())
                    .map_or(Value::Null, |zoned| Value::from(zoned.date().to_string()));
                vec![
                    Value::from(record.id.to_string()),
                    Value::from(record.title.clone()),
                    Value::from(record.pipeline.name.clone()),
                    Value::from(record.pipeline_stage.name.clone()),
                    Self::amount(record.value_minor, &record.currency),
                    Value::from(record.currency.clone()),
                    Self::day(record.expected_close_on),
                    Value::from(label_of(DEAL_STATUSES, record.status)),
                    closed_on,
                    Self::text(&record.lost_reason),
                    record
                        .company
                        .as_ref()
                        .map_or(Value::Null, |company: &Company| Value::from(company.name.clone())),
                    record.contact.as_ref().map_or(Value::Null, |contact: &Contact| {
                        Value::from(contact.email.clone().unwrap_or_else(|| contact.full_name()))
                    }),
                    record
                        .partner
                        .as_ref()
                        .map_or(Value::Null, |partner: &Partner| Value::from(partner.name.clone())),
                    Value::from(record.owner.email.clone()),
                    Self::text(&record.description),
                    self.moment(Some(record.created_at)),
                ]
            })
            .collect();
        (headers, rows)
    }

    pub fn activities(&self, records: Vec<Activity>) -> (Vec<&'static str>, Vec<Vec<Value>>) {
        let headers = vec![
            "ID", "Type", "Subject", "Details", "Due", "Done", "Assignee", "Deal", "Company", "Contact", "Partner",
            "Created",
        ];
        let rows = records
            .into_iter()
            .map(|record| {
                vec![
                    Value::from(record.id.to_string()),
                    Value::from(label_of(ACTIVITY_KINDS, record.kind)),
                    Value::from(record.subject.clone()),
                    Self::text(&record.body),
                    self.moment(record.due_at),
                    Value::from(record.completed_at.is_some()),
                    Self::user(record.assignee.as_ref()),
                    record
                        .deal
                        .as_ref()
                        .map_or(Value::Null, |deal: &Deal| Value::from(deal.title.clone())),
                    record
                        .company
                        .as_ref()
                        .map_or(Value::Null, |company: &Company| Value::from(company.name.clone())),
                    record.contact.as_ref().map_or(Value::Null, |contact: &Contact| {
                        Value::from(contact.email.clone().unwrap_or_else(|| contact.full_name()))
                    }),
                    record
                        .partner
                        .as_ref()
                        .map_or(Value::Null, |partner: &Partner| Value::from(partner.name.clone())),
                    self.moment(Some(record.created_at)),
                ]
            })
            .collect();
        (headers, rows)
    }

    pub fn commissions(&self, records: Vec<Commission>) -> (Vec<&'static str>, Vec<Vec<Value>>) {
        let headers = vec![
            "ID",
            "Partner",
            "Deal",
            "Base",
            "Rate %",
            "Amount",
            "Currency",
            "Status",
            "Reference",
            "Approved",
            "Paid",
            "Voided",
            "Created",
        ];
        let rows = records
            .into_iter()
            .map(|record| {
                vec![
                    Value::from(record.id.to_string()),
                    Value::from(record.partner.name.clone()),
                    Value::from(record.deal.title.clone()),
                    Self::amount(record.base_minor, &record.currency),
                    Self::percent(record.rate_bps),
                    Self::amount(record.amount_minor, &record.currency),
                    Value::from(record.currency.clone()),
                    serde_json::to_value(record.status).unwrap_or(Value::Null),
                    Self::text(&record.reference),
                    self.moment(record.approved_at),
                    self.moment(record.paid_at),
                    self.moment(record.voided_at),
                    self.moment(Some(record.created_at)),
                ]
            })
            .collect();
        (headers, rows)
    }
}

fn label_of<T: PartialEq + Copy>(options: &[(&'static str, T)], value: T) -> String {
    let name = options
        .iter()
        .find(|(_, option)| *option == value)
        .map_or("", |(name, _)| *name);
    let mut chars = name.chars();
    chars
        .next()
        .map(|first| first.to_uppercase().collect::<String>() + chars.as_str())
        .unwrap_or_default()
}

pub fn file_name(kind: TransferKind, workspace: &str, format: Format) -> String {
    format!(
        "{}-{}-{}.{}",
        workspace,
        kind.label(),
        laravel::now().timestamp().strftime("%Y%m%d"),
        format.extension()
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn csv_files_read_with_any_common_delimiter_and_a_bom() {
        let sheet = read(
            b"\xEF\xBB\xBFName;City\nAcme;Nairobi\n\n;\nGlobex;Mombasa\n",
            Format::Csv,
        )
        .unwrap();
        assert_eq!(sheet.headers, ["Name", "City"]);
        assert_eq!(sheet.rows, [["Acme", "Nairobi"], ["Globex", "Mombasa"]]);
    }

    #[test]
    fn json_files_read_as_records_in_first_seen_key_order() {
        let sheet = read(
            br#"[{"name":"Acme","seats":12},{"name":"Globex","active":true}]"#,
            Format::Json,
        )
        .unwrap();
        assert_eq!(sheet.headers, ["name", "seats", "active"]);
        assert_eq!(sheet.rows, [["Acme", "12", ""], ["Globex", "", "yes"]]);
    }

    #[test]
    fn spreadsheets_round_trip_through_the_writer() {
        let bytes = write(
            Format::Xlsx,
            &["Name", "Price"],
            vec![vec![Value::from("Tills"), Value::from(1250.5)]],
        )
        .unwrap();
        let sheet = read(&bytes, Format::Xlsx).unwrap();
        assert_eq!(sheet.headers, ["Name", "Price"]);
        assert_eq!(sheet.rows, [["Tills", "1250.5"]]);
    }

    #[test]
    fn dates_read_day_first_unless_the_year_leads() {
        assert_eq!(parse_date("2026-03-01"), Date::new(2026, 3, 1).ok());
        assert_eq!(parse_date("01/03/2026"), Date::new(2026, 3, 1).ok());
        assert_eq!(parse_date("1.3.26"), Date::new(2026, 3, 1).ok());
        assert_eq!(parse_date("2026-03-01 14:30"), Date::new(2026, 3, 1).ok());
        assert_eq!(parse_date("31/02/2026"), None);
        assert_eq!(parse_date("next week"), None);
    }

    #[test]
    fn headers_map_to_fields_by_label_key_or_alias() {
        let headers = [
            "Company".to_owned(),
            "E-mail".to_owned(),
            "Town".to_owned(),
            "Misc".to_owned(),
        ];
        let mapping = suggest_mapping(TransferKind::Companies, &headers);
        assert_eq!(mapping["name"], Some(0));
        assert_eq!(mapping["email"], Some(1));
        assert_eq!(mapping["city"], Some(2));
        assert_eq!(mapping["website"], None);
    }
}
