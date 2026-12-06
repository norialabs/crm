use laravel::db;
use laravel::model::{create, update};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::civil::Date;
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

use crate::actions;
use crate::ai;
use crate::http::handlers::{accounts, activities, deals, objects, partners, products, quotes, records};
use crate::models::{
    Activity, ActivityKind, Channel, Commission, CommissionStatus, Company, Discovery, Entity, ObjectType,
    PipelineStage, RecordLink,
};
use crate::money;
use crate::prospecting;
use crate::reports;
use crate::tenancy::Tenant;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Effect {
    Read,
    Change,
    External,
}

#[derive(Clone)]
pub struct Tool {
    pub name: &'static str,
    pub title: &'static str,
    pub description: &'static str,
    pub effect: Effect,
    pub partners_only: bool,
    pub input_schema: Value,
}

impl Tool {
    pub fn writes(&self) -> bool {
        self.effect != Effect::Read
    }
}

fn obj(required: &[&str], props: Value) -> Value {
    json!({
        "type": "object",
        "additionalProperties": false,
        "required": required,
        "properties": props,
    })
}

fn txt(desc: &str) -> Value {
    json!({ "type": "string", "description": desc })
}

fn choice(desc: &str, values: &[&str]) -> Value {
    json!({ "type": "string", "description": desc, "enum": values })
}

pub fn catalog(tenant: &Tenant) -> Vec<Tool> {
    let all = vec![
        Tool {
            name: "search_crm",
            title: "Search the CRM",
            description: "Find deals, companies, contacts, partners, products, notes and messages by words.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(
                &["query"],
                json!({ "query": txt("Words to search for"), "limit": { "type": "integer" } }),
            ),
        },
        Tool {
            name: "list_deals",
            title: "List deals",
            description: "List deals with filters: status, owner, stage, close dates, minimum value, unhealthy only.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(
                &[],
                json!({
                    "status": choice("Defaults to open", &["open", "won", "lost"]),
                    "owner": txt("Part of the owner's name"),
                    "stage": txt("Part of the stage name"),
                    "closing_before": txt("YYYY-MM-DD"),
                    "closed_after": txt("YYYY-MM-DD"),
                    "min_value": { "type": "integer", "description": "Minimum value in major currency units" },
                    "unhealthy": { "type": "boolean" },
                    "limit": { "type": "integer" }
                }),
            ),
        },
        Tool {
            name: "get_record",
            title: "Read a record",
            description: "Read a deal, company, contact or partner in full, with recent activity and messages.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(
                &["entity", "id"],
                json!({
                    "entity": choice("Record type", &["deal", "company", "contact", "partner", "object"]),
                    "id": txt("Record UUID")
                }),
            ),
        },
        Tool {
            name: "pipeline_summary",
            title: "Pipeline summary",
            description: "Open deals by stage: count, value and weighted value.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(&[], json!({})),
        },
        Tool {
            name: "forecast",
            title: "Forecast",
            description: "Quota, wins, commit, best case and pipeline per person for a month.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(&[], json!({ "month": txt("YYYY-MM, defaults to this month") })),
        },
        Tool {
            name: "list_tasks",
            title: "List tasks",
            description: "Open tasks that are overdue, due today or due in the next 7 days.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(
                &["scope"],
                json!({
                    "scope": choice("Task dates", &["overdue", "today", "next_7_days"]),
                    "assignee": txt("Part of the assignee's name")
                }),
            ),
        },
        Tool {
            name: "create_deal",
            title: "Create a deal",
            description: "Add a deal to a pipeline stage. Stage is matched by name.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["title"],
                json!({
                    "title": txt("Deal title"),
                    "stage": txt("Stage name"),
                    "value": txt("Deal value"),
                    "company_id": txt("Company UUID"),
                    "contact_id": txt("Contact UUID"),
                    "expected_close_on": txt("YYYY-MM-DD"),
                    "description": txt("Notes")
                }),
            ),
        },
        Tool {
            name: "move_deal",
            title: "Move a deal",
            description: "Move an open deal to another stage, matched by name.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["deal_id", "stage"],
                json!({
                    "deal_id": txt("Deal UUID"),
                    "stage": txt("Target stage name")
                }),
            ),
        },
        Tool {
            name: "close_deal",
            title: "Close a deal",
            description: "Mark an open deal won or lost.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["deal_id", "outcome"],
                json!({
                    "deal_id": txt("Deal UUID"),
                    "outcome": choice("Outcome", &["won", "lost"]),
                    "reason": txt("Close reason")
                }),
            ),
        },
        Tool {
            name: "create_company",
            title: "Create a company",
            description: "Add a company. Search first to avoid duplicates.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["name"],
                json!({
                    "name": txt("Company name"),
                    "website": txt("Website URL"),
                    "email": txt("Email address"),
                    "phone": txt("Phone number"),
                    "city": txt("City"),
                    "country": txt("2-letter country code"),
                    "notes": txt("Notes")
                }),
            ),
        },
        Tool {
            name: "create_form",
            title: "Create a web form",
            description: "Draft and save a lead capture form from a plain description. The form starts switched off for review.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["description"],
                json!({ "description": txt("Who the form is for and what to ask") }),
            ),
        },
        Tool {
            name: "create_contact",
            title: "Create a contact",
            description: "Add a person. Search first to avoid duplicates.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["first_name"],
                json!({
                    "first_name": txt("First name"),
                    "last_name": txt("Last name"),
                    "job_title": txt("Job title"),
                    "email": txt("Email address"),
                    "phone": txt("Phone number"),
                    "company_id": txt("Company UUID"),
                    "notes": txt("Notes")
                }),
            ),
        },
        Tool {
            name: "update_deal",
            title: "Change a deal",
            description: "Change a deal's title, value, expected close, description, company or contact; only what you send changes, and null clears a field.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["deal_id"],
                json!({
                    "deal_id": txt("Deal UUID"),
                    "title": txt("Deal title"),
                    "value": txt("Deal value"),
                    "expected_close_on": txt("YYYY-MM-DD"),
                    "description": txt("Notes")
                }),
            ),
        },
        Tool {
            name: "update_company",
            title: "Change a company",
            description: "Change a company's details; only what you send changes, and null clears a field.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["company_id"],
                json!({
                    "company_id": txt("Company UUID"),
                    "name": txt("Company name"),
                    "website": txt("Website URL"),
                    "email": txt("Email address"),
                    "phone": txt("Phone number"),
                    "city": txt("City"),
                    "country": txt("2-letter country code"),
                    "notes": txt("Notes")
                }),
            ),
        },
        Tool {
            name: "update_contact",
            title: "Change a contact",
            description: "Change a person's details; only what you send changes, and null clears a field.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["contact_id"],
                json!({
                    "contact_id": txt("Contact UUID"),
                    "first_name": txt("First name"),
                    "last_name": txt("Last name"),
                    "job_title": txt("Job title"),
                    "email": txt("Email address"),
                    "phone": txt("Phone number"),
                    "notes": txt("Notes")
                }),
            ),
        },
        Tool {
            name: "merge_records",
            title: "Merge duplicates",
            description: "Merge a duplicate company or contact into the one that stays.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["entity", "survivor_id", "duplicate_id"],
                json!({
                    "entity": choice("Record type", &["company", "contact"]),
                    "survivor_id": txt("Survivor UUID"),
                    "duplicate_id": txt("Duplicate UUID")
                }),
            ),
        },
        Tool {
            name: "enrich_company",
            title: "Fill in a company from its website",
            description: "Read the company's own website and fill in its empty city, country, phone, email and description.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(&["company_id"], json!({ "company_id": txt("Company UUID") })),
        },
        Tool {
            name: "discover_companies",
            title: "Find companies in a public directory",
            description: "Search OpenStreetMap for businesses by town and keyword.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(
                &["town", "keyword"],
                json!({ "town": txt("Town or city"), "keyword": txt("Business keyword") }),
            ),
        },
        Tool {
            name: "check_discovered_website",
            title: "Verify a discovered business website",
            description: "Check the website of a business returned by discover_companies.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(&["source_url"], json!({ "source_url": txt("Exact source URL") })),
        },
        Tool {
            name: "add_discovered_company",
            title: "Add a researched company",
            description: "Add a company from discover_companies and optionally queue its drafted opener.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["source_url"],
                json!({
                    "source_url": txt("Exact source URL"),
                    "draft": txt("Optional opener"),
                    "channel": choice("Channel", &["whatsapp", "sms"])
                }),
            ),
        },
        Tool {
            name: "outreach_candidates",
            title: "Find companies to research",
            description: "List companies from this workspace that have a phone number and have not been queued or opted out.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(
                &[],
                json!({ "query": txt("Filter text"), "page": { "type": "integer" } }),
            ),
        },
        Tool {
            name: "check_website",
            title: "Check a company's public website",
            description: "Check whether the site works, redirects, is parked, or has a DNS, certificate or HTTP problem.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(&["company_id"], json!({ "company_id": txt("Company UUID") })),
        },
        Tool {
            name: "read_archived_site",
            title: "Find an archived company page",
            description: "Find publicly listed contact details on a company's archived website.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(&["company_id"], json!({ "company_id": txt("Company UUID") })),
        },
        Tool {
            name: "queue_outreach",
            title: "Queue a reviewed opener",
            description: "Add a proposed phone opener to the person's outreach queue.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["company_id", "channel", "draft"],
                json!({
                    "company_id": txt("Company UUID"),
                    "channel": choice("Channel", &["whatsapp", "sms"]),
                    "draft": txt("Message body")
                }),
            ),
        },
        Tool {
            name: "search_knowledge",
            title: "Search the workspace's documents",
            description: "Search the product sheets, price lists, FAQs and pages the workspace uploaded.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(
                &["query"],
                json!({ "query": txt("Question or keywords"), "limit": { "type": "integer" } }),
            ),
        },
        Tool {
            name: "run_report",
            title: "Run a report",
            description: "Count or total deals, contacts, companies, activities or messages, grouped and over a period.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(
                &["object", "measure"],
                json!({
                    "object": choice("Object", &["deals", "contacts", "companies", "activities", "messages"]),
                    "measure": choice("Measure", &["count", "value", "average_value", "weighted_value", "win_rate"]),
                    "group_by": txt("Group by field"),
                    "period": txt("Time period")
                }),
            ),
        },
        Tool {
            name: "list_records",
            title: "List custom records",
            description: "List the workspace's own kinds of records, or the records of one kind.",
            effect: Effect::Read,
            partners_only: false,
            input_schema: obj(
                &[],
                json!({ "kind": txt("Record type name or key"), "query": txt("Filter text") }),
            ),
        },
        Tool {
            name: "create_record",
            title: "Create a custom record",
            description: "Add a record of one of the workspace's own kinds.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["kind", "name"],
                json!({
                    "kind": txt("Record type name or key"),
                    "name": txt("Record name"),
                    "notes": txt("Notes")
                }),
            ),
        },
        Tool {
            name: "update_record",
            title: "Change a custom record",
            description: "Change a custom record's name or notes; only what you send changes.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["id"],
                json!({ "id": txt("Record UUID"), "name": txt("Record name"), "notes": txt("Notes") }),
            ),
        },
        Tool {
            name: "log_to_timeline",
            title: "Log to the timeline",
            description: "Record a note, call, meeting or email on the timeline of a deal, company, contact or partner.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["entity", "record_id", "kind", "subject"],
                json!({
                    "entity": choice("Entity", &["deal", "company", "contact", "partner", "object"]),
                    "record_id": txt("Record UUID"),
                    "kind": choice("Kind", &["note", "call", "meeting", "email"]),
                    "subject": txt("Short subject"),
                    "body": txt("Details")
                }),
            ),
        },
        Tool {
            name: "create_task",
            title: "Create a task",
            description: "Schedule a follow-up task, optionally on a record.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["subject"],
                json!({
                    "subject": txt("Task subject"),
                    "body": txt("Notes"),
                    "due_at": txt("ISO timestamp or YYYY-MM-DD"),
                    "entity": choice("Entity", &["deal", "company", "contact", "partner"]),
                    "record_id": txt("Record UUID")
                }),
            ),
        },
        Tool {
            name: "complete_task",
            title: "Complete a task",
            description: "Mark a task done.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(&["task_id"], json!({ "task_id": txt("Task UUID") })),
        },
        Tool {
            name: "update_task",
            title: "Change a task",
            description: "Change a task's subject, notes or due time; only what you send changes.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["task_id"],
                json!({
                    "task_id": txt("Task UUID"),
                    "subject": txt("Task subject"),
                    "body": txt("Notes")
                }),
            ),
        },
        Tool {
            name: "add_deal_product",
            title: "Add a product to a deal",
            description: "Add a catalog product to a deal; the deal's value follows its products.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["deal_id", "product_id"],
                json!({
                    "deal_id": txt("Deal UUID"),
                    "product_id": txt("Product UUID"),
                    "quantity": { "type": "integer" }
                }),
            ),
        },
        Tool {
            name: "draft_quote",
            title: "Draft a quote",
            description: "Draft a quote from a deal's products.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(&["deal_id"], json!({ "deal_id": txt("Deal UUID") })),
        },
        Tool {
            name: "send_quote",
            title: "Send a quote",
            description: "Publish a quote's accept page, and email it when an address is given.",
            effect: Effect::External,
            partners_only: false,
            input_schema: obj(
                &["quote_id"],
                json!({ "quote_id": txt("Quote UUID"), "email": txt("Recipient email") }),
            ),
        },
        Tool {
            name: "list_commissions",
            title: "List commissions",
            description: "Commission owed to partners, newest first.",
            effect: Effect::Read,
            partners_only: true,
            input_schema: obj(
                &[],
                json!({
                    "status": choice("Status", &["accrued", "approved", "paid", "void"]),
                    "limit": { "type": "integer" }
                }),
            ),
        },
        Tool {
            name: "settle_commission",
            title: "Approve or pay a commission",
            description: "Move a commission to approved or paid. Managers only.",
            effect: Effect::External,
            partners_only: true,
            input_schema: obj(
                &["commission_id", "status"],
                json!({
                    "commission_id": txt("Commission UUID"),
                    "status": choice("Status", &["approved", "paid"]),
                    "reference": txt("Payment reference")
                }),
            ),
        },
        Tool {
            name: "send_message",
            title: "Send a message",
            description: "Send an email, WhatsApp or SMS to a deal, company, contact or partner.",
            effect: Effect::External,
            partners_only: false,
            input_schema: obj(
                &["entity", "record_id", "channel", "body"],
                json!({
                    "entity": choice("Entity", &["deal", "company", "contact", "partner"]),
                    "record_id": txt("Record UUID"),
                    "channel": choice("Channel", &["email", "whatsapp", "sms"]),
                    "subject": txt("Email subject"),
                    "body": txt("Message body")
                }),
            ),
        },
        Tool {
            name: "archive_product",
            title: "Archive or restore a product",
            description: "Take a product out of the catalog, or put it back. Managers only.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["product_id", "archived"],
                json!({
                    "product_id": txt("Product UUID"),
                    "archived": { "type": "boolean" }
                }),
            ),
        },
        Tool {
            name: "restore_record",
            title: "Restore a deleted record",
            description: "Bring back a deleted deal, company, contact, partner or task.",
            effect: Effect::Change,
            partners_only: false,
            input_schema: obj(
                &["entity", "record_id"],
                json!({
                    "entity": choice("Entity", &["deal", "company", "contact", "partner", "activity"]),
                    "record_id": txt("Record UUID")
                }),
            ),
        },
    ];
    all.into_iter()
        .filter(|tool| !tool.partners_only || tenant.offers(Entity::Partner))
        .collect()
}

pub fn find(tenant: &Tenant, name: &str) -> Option<Tool> {
    catalog(tenant).into_iter().find(|tool| tool.name == name)
}

pub async fn run(tenant: &Tenant, name: &str, args: Value) -> Result<Value, String> {
    match name {
        "search_crm" | "list_deals" | "get_record" | "pipeline_summary" | "forecast" | "list_tasks" => {
            Box::pin(run_reads(tenant, name, args)).await
        }
        "create_deal" | "move_deal" | "close_deal" | "create_company" | "create_contact" | "update_deal"
        | "update_company" | "update_contact" | "merge_records" | "enrich_company" => {
            Box::pin(run_core_writes(tenant, name, args)).await
        }
        "create_form" => {
            tenant.require_manager().map_err(|err| err.to_string())?;
            let description = str_arg(&args, "description")?;
            let result = crate::http::handlers::forms::create_from_description(tenant, &description)
                .await
                .map_err(|err| err.to_string())?;
            Ok(result)
        }
        "discover_companies"
        | "check_discovered_website"
        | "add_discovered_company"
        | "outreach_candidates"
        | "check_website"
        | "read_archived_site"
        | "queue_outreach"
        | "search_knowledge"
        | "run_report"
        | "list_records"
        | "create_record"
        | "update_record" => Box::pin(run_prospecting_and_records(tenant, name, args)).await,
        "log_to_timeline" | "create_task" | "complete_task" | "update_task" | "add_deal_product" | "draft_quote"
        | "send_quote" | "list_commissions" | "settle_commission" | "send_message" | "archive_product"
        | "restore_record" => Box::pin(run_activities_and_sales(tenant, name, args)).await,
        _ => Err("Unknown tool.".to_owned()),
    }
}

async fn run_reads(tenant: &Tenant, name: &str, args: Value) -> Result<Value, String> {
    match name {
        "search_crm" => {
            let query = str_arg(&args, "query")?;
            let limit = args.get("limit").and_then(Value::as_i64).unwrap_or(15).clamp(1, 50);
            let hits = tenant
                .scope(async || records::find(tenant, &query, limit).await)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(hits))
        }
        "list_deals" => list_deals_for_tool(tenant, &args)
            .await
            .map_err(|error| error.to_string()),
        "get_record" => {
            let entity = parse_entity(&str_arg(&args, "entity")?)?;
            let id = uuid_arg(&args, "id")?;
            let brief = ai::brief(tenant, entity, id).await.map_err(|e| e.to_string())?;
            Ok(json!({ "record": brief, "path": tenant.path(&format!("/{}/{id}", entity.path())) }))
        }
        "pipeline_summary" => pipeline_for_tool(tenant).await.map_err(|error| error.to_string()),
        "forecast" => crate::http::handlers::forecast::tool_summary(tenant, args["month"].as_str())
            .await
            .map_err(|error| error.to_string()),
        "list_tasks" => tasks_for_tool(tenant, &args).await.map_err(|error| error.to_string()),
        _ => Err("Unknown tool.".to_owned()),
    }
}

async fn list_deals_for_tool(tenant: &Tenant, args: &Value) -> laravel::Result<Value> {
    #[derive(db::FromRow)]
    struct Row {
        id: Uuid,
        title: String,
        value_minor: i64,
        currency: String,
        stage: String,
        owner: String,
        status: String,
        expected_close_on: Option<Date>,
        health_score: Option<i16>,
        health_reasons: Option<String>,
    }
    let workspace = tenant.workspace_id;
    let status = args["status"]
        .as_str()
        .filter(|status| !status.is_empty())
        .unwrap_or("open");
    let pattern = |key: &str| {
        args[key]
            .as_str()
            .filter(|value| !value.is_empty())
            .map(crate::http::handlers::lookups::containing)
    };
    let owner = pattern("owner");
    let stage = pattern("stage");
    let before = args["closing_before"]
        .as_str()
        .and_then(|value| value.parse::<Date>().ok());
    let after = args["closed_after"]
        .as_str()
        .and_then(|value| value.parse::<Date>().ok());
    let minimum = args["min_value"]
        .as_i64()
        .filter(|value| *value > 0)
        .map(|value| value.saturating_mul(10_i64.pow(money::exponent(&tenant.currency))));
    let unhealthy = args["unhealthy"].as_bool().unwrap_or_default();
    let limit = args["limit"]
        .as_i64()
        .filter(|value| (1..=100).contains(value))
        .unwrap_or(25);

    let rows = tenant
        .scope(async || {
            db::query!(
                "SELECT d.id, d.title, d.value_minor, d.currency, s.name AS stage, u.name AS owner, d.status,
            d.expected_close_on, d.health_score, d.health_reasons
         FROM deals d JOIN pipeline_stages s ON s.workspace_id=d.workspace_id AND s.id=d.pipeline_stage_id
         JOIN users u ON u.id=d.owner_id
         WHERE d.workspace_id={workspace} AND d.deleted_at IS NULL AND d.status={status}
           AND ({owner}::text IS NULL OR u.name ILIKE {owner})
           AND ({stage}::text IS NULL OR s.name ILIKE {stage})
           AND ({before}::date IS NULL OR d.expected_close_on <= {before})
           AND ({after}::date IS NULL OR d.closed_at >= {after}::date)
           AND ({minimum}::bigint IS NULL OR d.base_value_minor >= {minimum})
           AND (NOT {unhealthy} OR d.health_score < 60)
         ORDER BY d.base_value_minor DESC, d.id LIMIT {limit}"
            )
            .select_as::<Row>()
            .await
        })
        .await?;
    Ok(json!(rows.into_iter().map(|row| {
        let mut value = json!({"id":row.id,"title":row.title,"value":money::display(row.value_minor,&row.currency),
            "stage":row.stage,"owner":row.owner,"status":row.status,"path":tenant.path(&format!("/deals/{}",row.id))});
        if let Some(day) = row.expected_close_on { value["expected_close"] = json!(day); }
        if let Some(score) = row.health_score {
            value["health"] = json!(score);
            value["health_reasons"] = json!(row.health_reasons);
        }
        value
    }).collect::<Vec<_>>()))
}

async fn pipeline_for_tool(tenant: &Tenant) -> laravel::Result<Value> {
    #[derive(db::FromRow)]
    struct Row {
        pipeline: String,
        stage: String,
        deals: i64,
        value: i64,
        weighted: i64,
    }
    let workspace = tenant.workspace_id;
    let rows = tenant.scope(async || db::query!(
        "SELECT p.name AS pipeline, s.name AS stage, count(d.id)::bigint AS deals,
            coalesce(sum(d.base_value_minor), 0)::bigint AS value,
            coalesce(sum(d.base_value_minor * s.probability / 100), 0)::bigint AS weighted
         FROM pipeline_stages s JOIN pipelines p ON p.workspace_id=s.workspace_id AND p.id=s.pipeline_id
         LEFT JOIN deals d ON d.workspace_id=s.workspace_id AND d.pipeline_stage_id=s.id AND d.status='open' AND d.deleted_at IS NULL
         WHERE s.workspace_id={workspace} AND s.archived_at IS NULL AND p.archived_at IS NULL
         GROUP BY p.id, s.id ORDER BY p.position, s.position, s.id"
    ).select_as::<Row>().await).await?;
    Ok(json!(
        rows.into_iter()
            .map(
                |row| json!({"pipeline":row.pipeline,"stage":row.stage,"deals":row.deals,
        "value":money::display(row.value,&tenant.currency),"weighted":money::display(row.weighted,&tenant.currency)})
            )
            .collect::<Vec<_>>()
    ))
}

async fn tasks_for_tool(tenant: &Tenant, args: &Value) -> laravel::Result<Value> {
    #[derive(db::FromRow)]
    struct Row {
        id: Uuid,
        subject: String,
        due_at: laravel::time::Timestamp,
        assignee: String,
        deal_id: Option<Uuid>,
    }
    let workspace = tenant.workspace_id;
    let now = laravel::now().in_tz(&tenant.timezone)?;
    let today = now.start_of_day()?.timestamp();
    let tomorrow = now.tomorrow()?.start_of_day()?.timestamp();
    let through_next_week = now.plus(8.days()).start_of_day()?.timestamp();
    let (from, to) = match args["scope"].as_str() {
        Some("overdue") => (None, now.timestamp()),
        Some("today") => (Some(today), tomorrow),
        _ => (Some(now.timestamp()), through_next_week),
    };
    let assignee = args["assignee"]
        .as_str()
        .filter(|value| !value.is_empty())
        .map(crate::http::handlers::lookups::containing);
    let rows = tenant.scope(async || db::query!(
        "SELECT a.id, a.subject, a.due_at, coalesce(u.name, '') AS assignee, a.deal_id
         FROM activities a LEFT JOIN users u ON u.id=a.assignee_id
         WHERE a.workspace_id={workspace} AND a.deleted_at IS NULL AND a.completed_at IS NULL AND a.due_at < {to}
           AND ({from}::timestamptz IS NULL OR a.due_at >= {from}) AND ({assignee}::text IS NULL OR u.name ILIKE {assignee})
         ORDER BY a.due_at, a.id LIMIT 50"
    ).select_as::<Row>().await).await?;
    let mut results = Vec::new();
    for row in rows {
        let due = row
            .due_at
            .in_tz(&tenant.timezone)?
            .strftime("%a %-d %b %H:%M")
            .to_string();
        let mut item = json!({"id":row.id,"subject":row.subject,"due":due,"assignee":row.assignee});
        if let Some(id) = row.deal_id {
            item["deal_path"] = json!(tenant.path(&format!("/deals/{id}")));
        }
        results.push(item);
    }
    Ok(json!(results))
}

async fn run_core_writes(tenant: &Tenant, name: &str, args: Value) -> Result<Value, String> {
    match name {
        "create_deal" => {
            let title = str_arg(&args, "title")?;
            let stage_name = args.get("stage").and_then(Value::as_str);
            let stage_id = stage_named(tenant, stage_name).await?;
            let value = args
                .get("value")
                .and_then(Value::as_str)
                .and_then(|v| v.parse::<Decimal>().ok());
            let company_id = opt_uuid(&args, "company_id");
            let contact_id = opt_uuid(&args, "contact_id");
            let expected_close_on = args
                .get("expected_close_on")
                .and_then(Value::as_str)
                .and_then(|d| d.parse::<Date>().ok());
            let description = args.get("description").and_then(Value::as_str).map(str::to_owned);
            let deal = deals::api_create(
                tenant,
                deals::ApiNewDeal {
                    title,
                    pipeline_stage_id: stage_id,
                    value,
                    currency: Some(tenant.currency.clone()),
                    company_id,
                    contact_id,
                    partner_id: None,
                    owner_id: Some(tenant.user_id),
                    expected_close_on,
                    description,
                    fields: Default::default(),
                    tags: None,
                },
            )
            .await
            .map_err(|e| e.to_string())?;
            Ok(json!(deal))
        }
        "move_deal" => {
            let deal_id = uuid_arg(&args, "deal_id")?;
            let stage_name = str_arg(&args, "stage")?;
            let stage_id = stage_named(tenant, Some(&stage_name)).await?;
            let deal = deals::api_move_stage(tenant, deal_id, stage_id)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(deal))
        }
        "close_deal" => {
            let deal_id = uuid_arg(&args, "deal_id")?;
            let outcome = str_arg(&args, "outcome")?;
            let reason = args.get("reason").and_then(Value::as_str).map(str::to_owned);
            let deal = deals::api_set_outcome(
                tenant,
                deal_id,
                &outcome,
                if outcome == "lost" { reason.clone() } else { None },
                if outcome == "won" { reason } else { None },
            )
            .await
            .map_err(|e| e.to_string())?;
            Ok(json!(deal))
        }
        "create_company" => {
            let name = str_arg(&args, "name")?;
            let form = accounts::companies::CompanyForm {
                name,
                website: opt_str(&args, "website"),
                email: opt_str(&args, "email"),
                phone: opt_str(&args, "phone"),
                city: opt_str(&args, "city"),
                country: opt_str(&args, "country"),
                owner_id: Some(tenant.user_id),
                notes: opt_str(&args, "notes"),
            };
            let created = accounts::companies::create_company(tenant, &form)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(created))
        }
        "create_contact" => {
            let first_name = str_arg(&args, "first_name")?;
            let form = accounts::contacts::ContactForm {
                first_name,
                last_name: opt_str(&args, "last_name"),
                job_title: opt_str(&args, "job_title"),
                email: opt_str(&args, "email"),
                phone: opt_str(&args, "phone"),
                company_id: opt_uuid(&args, "company_id"),
                partner_id: None,
                owner_id: Some(tenant.user_id),
                notes: opt_str(&args, "notes"),
            };
            let created = accounts::contacts::create_contact(tenant, &form)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(created))
        }
        "update_deal" => {
            let id = uuid_arg(&args, "deal_id")?;
            let current = tenant
                .scope(async || deals::api_find(tenant, id).await)
                .await
                .map_err(|e| e.to_string())?;
            let title = opt_str(&args, "title").unwrap_or(current.title);
            let value = args
                .get("value")
                .and_then(Value::as_str)
                .and_then(|v| v.parse::<Decimal>().ok())
                .or_else(|| {
                    money::major(current.value_minor, &current.currency)
                        .parse::<Decimal>()
                        .ok()
                });
            let updated = deals::api_edit(
                tenant,
                id,
                deals::ApiDealDetails {
                    title,
                    value,
                    currency: Some(current.currency),
                    company_id: current.company_id,
                    contact_id: current.contact_id,
                    partner_id: current.partner_id,
                    owner_id: Some(current.owner_id),
                    expected_close_on: current.expected_close_on,
                    description: opt_str(&args, "description").or(current.description),
                    fields: Default::default(),
                    tags: None,
                },
            )
            .await
            .map_err(|e| e.to_string())?;
            Ok(json!(updated))
        }
        "update_company" => {
            let id = uuid_arg(&args, "company_id")?;
            let current = tenant
                .scope(async || accounts::companies::find(tenant, id).await)
                .await
                .map_err(|e| e.to_string())?;
            let form = accounts::companies::CompanyForm {
                name: opt_str(&args, "name").unwrap_or(current.name),
                website: opt_str(&args, "website").or(current.website),
                email: opt_str(&args, "email").or(current.email),
                phone: opt_str(&args, "phone").or(current.phone),
                city: opt_str(&args, "city").or(current.city),
                country: opt_str(&args, "country").or(current.country),
                owner_id: current.owner_id,
                notes: opt_str(&args, "notes").or(current.notes),
            };
            let updated = accounts::companies::edit_company(tenant, id, &form)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(updated))
        }
        "update_contact" => {
            let id = uuid_arg(&args, "contact_id")?;
            let current = tenant
                .scope(async || accounts::contacts::find(tenant, id).await)
                .await
                .map_err(|e| e.to_string())?;
            let form = accounts::contacts::ContactForm {
                first_name: opt_str(&args, "first_name").unwrap_or(current.first_name),
                last_name: opt_str(&args, "last_name").or(current.last_name),
                job_title: opt_str(&args, "job_title").or(current.job_title),
                email: opt_str(&args, "email").or(current.email),
                phone: opt_str(&args, "phone").or(current.phone),
                company_id: current.company_id,
                partner_id: current.partner_id,
                owner_id: current.owner_id,
                notes: opt_str(&args, "notes").or(current.notes),
            };
            let updated = accounts::contacts::edit_contact(tenant, id, form)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(updated))
        }
        "merge_records" => {
            let entity = parse_entity(&str_arg(&args, "entity")?)?;
            let survivor = uuid_arg(&args, "survivor_id")?;
            let duplicate = uuid_arg(&args, "duplicate_id")?;
            tenant
                .scope(async || actions::records::merge(tenant.workspace_id, entity, survivor, duplicate).await)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "merged": true, "survivor_id": survivor }))
        }
        "enrich_company" => {
            let id = uuid_arg(&args, "company_id")?;
            let filled = crate::http::handlers::assistant::enrich_company(tenant, id)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "filled": filled }))
        }
        _ => Err("Unknown tool.".to_owned()),
    }
}

async fn run_prospecting_and_records(tenant: &Tenant, name: &str, args: Value) -> Result<Value, String> {
    match name {
        "discover_companies" => {
            let town = str_arg(&args, "town")?;
            let keyword = str_arg(&args, "keyword")?;
            let found = prospecting::discover(tenant, &town, &keyword)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "found": found }))
        }
        "check_discovered_website" => {
            let source_url = str_arg(&args, "source_url")?;
            let found = tenant
                .scope(async || {
                    Discovery::query()
                        .filter(Discovery::workspace_id.eq(tenant.workspace_id) & Discovery::source_url.eq(&source_url))
                        .first_or_fail()
                        .await
                })
                .await
                .map_err(|e| e.to_string())?;
            let Some(site) = found.website.as_deref() else {
                return Err("This business has no website.".to_owned());
            };
            let checked = prospecting::check(site).await.map_err(|e| e.to_string())?;
            Ok(json!(checked))
        }
        "add_discovered_company" => {
            let source_url = str_arg(&args, "source_url")?;
            let found = tenant
                .scope(async || {
                    Discovery::query()
                        .filter(Discovery::workspace_id.eq(tenant.workspace_id) & Discovery::source_url.eq(&source_url))
                        .first_or_fail()
                        .await
                })
                .await
                .map_err(|e| e.to_string())?;
            let channel = if opt_str(&args, "channel").as_deref() == Some("sms") {
                Channel::Sms
            } else {
                Channel::Whatsapp
            };
            let company = prospecting::accept_discovery(
                tenant,
                &found,
                prospecting::Acceptance {
                    draft: opt_str(&args, "draft").unwrap_or_default(),
                    channel,
                    require_problem: false,
                    first_stage_id: None,
                    reply_stage_id: None,
                    queue_search_id: None,
                },
            )
            .await
            .map_err(|e| e.to_string())?;
            Ok(json!(company))
        }
        "outreach_candidates" => {
            let q = opt_str(&args, "query").unwrap_or_default().to_lowercase();
            let rows = tenant
                .scope(async || {
                    let list = Company::query()
                        .filter(
                            Company::workspace_id.eq(tenant.workspace_id)
                                & Company::is_live()
                                & Company::phone.is_not_null()
                                & Company::outreach_opted_out_at.is_null(),
                        )
                        .order_by(Company::name)
                        .limit(50)
                        .get()
                        .await?;
                    Ok(list
                        .into_iter()
                        .filter(|c| q.is_empty() || c.name.to_lowercase().contains(&q))
                        .collect::<Vec<_>>())
                })
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "candidates": rows }))
        }
        "check_website" => {
            let id = uuid_arg(&args, "company_id")?;
            let company = prospecting::company(tenant, id).await.map_err(|e| e.to_string())?;
            let Some(site) = company.website.as_deref() else {
                return Err("Add a website to this company first.".to_owned());
            };
            let checked = prospecting::check(site).await.map_err(|e| e.to_string())?;
            prospecting::save_check(tenant, id, &checked)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(checked))
        }
        "read_archived_site" => {
            let id = uuid_arg(&args, "company_id")?;
            let company = prospecting::company(tenant, id).await.map_err(|e| e.to_string())?;
            let Some(site) = company.website.as_deref() else {
                return Err("Add a website to this company first.".to_owned());
            };
            let archive = prospecting::archived(site).await.map_err(|e| e.to_string())?;
            Ok(json!(archive))
        }
        "queue_outreach" => {
            let company_id = uuid_arg(&args, "company_id")?;
            let channel = if str_arg(&args, "channel")? == "sms" {
                Channel::Sms
            } else {
                Channel::Whatsapp
            };
            let draft = str_arg(&args, "draft")?;
            let entry = prospecting::add(
                tenant,
                &prospecting::QueueInput {
                    company_id,
                    channel,
                    draft,
                    segment: None,
                    priority: 0,
                    first_stage_id: None,
                    reply_stage_id: None,
                    needs_site_problem: false,
                },
                None,
                None,
            )
            .await
            .map_err(|e| e.to_string())?;
            Ok(json!(entry))
        }
        "search_knowledge" => {
            let query = str_arg(&args, "query")?;
            let limit = args.get("limit").and_then(Value::as_i64).unwrap_or(5).clamp(1, 20);
            let hits = tenant
                .scope(async || ai::search_knowledge(tenant, &query, limit).await)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "hits": hits }))
        }
        "run_report" => {
            let spec = reports::Spec {
                object: str_arg(&args, "object")?,
                measure: str_arg(&args, "measure")?,
                group_by: opt_str(&args, "group_by").unwrap_or_else(|| "none".to_owned()),
                period: opt_str(&args, "period").unwrap_or_else(|| "all".to_owned()),
                ..Default::default()
            };
            let result = reports::run(tenant, spec).await.map_err(|e| e.to_string())?;
            Ok(json!(result))
        }
        "list_records" => {
            let kind_name = opt_str(&args, "kind");
            let rows = tenant
                .scope(async || match kind_name {
                    None => {
                        let types = ObjectType::query()
                            .filter(ObjectType::workspace_id.eq(tenant.workspace_id) & ObjectType::is_active())
                            .get()
                            .await?;
                        Ok(json!({ "record_types": types }))
                    }
                    Some(k) => {
                        let types = ObjectType::query()
                            .filter(ObjectType::workspace_id.eq(tenant.workspace_id) & ObjectType::is_active())
                            .get()
                            .await?;
                        let lower = k.to_lowercase();
                        let found = types.into_iter().find(|t| {
                            t.key == lower || t.singular.to_lowercase() == lower || t.plural.to_lowercase() == lower
                        });
                        let Some(ot) = found else {
                            return Ok(json!({ "records": [] }));
                        };
                        let list = crate::models::Object::query()
                            .filter(
                                crate::models::Object::workspace_id.eq(tenant.workspace_id)
                                    & crate::models::Object::object_type_id.eq(ot.id)
                                    & crate::models::Object::is_live(),
                            )
                            .limit(50)
                            .get()
                            .await?;
                        Ok(json!({ "records": list }))
                    }
                })
                .await
                .map_err(|e| e.to_string())?;
            Ok(rows)
        }
        "create_record" => {
            let kind = str_arg(&args, "kind")?;
            let name = str_arg(&args, "name")?;
            let lower = kind.to_lowercase();
            let types = tenant
                .scope(async || {
                    ObjectType::query()
                        .filter(ObjectType::workspace_id.eq(tenant.workspace_id) & ObjectType::is_active())
                        .get()
                        .await
                })
                .await
                .map_err(|e| e.to_string())?;
            let ot = types
                .into_iter()
                .find(|t| t.key == lower || t.singular.to_lowercase() == lower || t.plural.to_lowercase() == lower)
                .ok_or_else(|| format!("Unknown record type '{kind}'."))?;
            let obj = objects::create_object(
                tenant,
                objects::ObjectForm {
                    object_type_id: ot.id,
                    name,
                    owner_id: Some(tenant.user_id),
                    company_id: None,
                    contact_id: None,
                    deal_id: None,
                    notes: opt_str(&args, "notes"),
                },
            )
            .await
            .map_err(|e| e.to_string())?;
            Ok(json!(obj))
        }
        "update_record" => {
            let id = uuid_arg(&args, "id")?;
            let current = tenant
                .scope(async || objects::find(tenant, id).await)
                .await
                .map_err(|e| e.to_string())?;
            let updated = objects::edit_object(
                tenant,
                id,
                &objects::ObjectForm {
                    object_type_id: current.object_type_id,
                    name: opt_str(&args, "name").unwrap_or(current.name),
                    owner_id: current.owner_id,
                    company_id: current.company_id,
                    contact_id: current.contact_id,
                    deal_id: current.deal_id,
                    notes: opt_str(&args, "notes").or(current.notes),
                },
            )
            .await
            .map_err(|e| e.to_string())?;
            Ok(json!(updated))
        }
        _ => Err("Unknown tool.".to_owned()),
    }
}

async fn run_activities_and_sales(tenant: &Tenant, name: &str, args: Value) -> Result<Value, String> {
    match name {
        "log_to_timeline" => {
            let entity = parse_entity(&str_arg(&args, "entity")?)?;
            let record_id = uuid_arg(&args, "record_id")?;
            let kind = match str_arg(&args, "kind")?.as_str() {
                "call" => ActivityKind::Call,
                "meeting" => ActivityKind::Meeting,
                "email" => ActivityKind::Email,
                _ => ActivityKind::Note,
            };
            let subject = str_arg(&args, "subject")?;
            let link = RecordLink::to(entity, record_id);
            let created = tenant
                .scope(async || {
                    create!(Activity {
                        workspace_id: tenant.workspace_id,
                        kind,
                        subject: subject.as_str(),
                        body: opt_str(&args, "body").as_deref(),
                        completed_at: Some(laravel::now().timestamp()),
                        creator_id: tenant.user_id,
                        deal_id: link.deal_id,
                        company_id: link.company_id,
                        contact_id: link.contact_id,
                        partner_id: link.partner_id,
                        object_id: link.object_id,
                    })
                    .await
                })
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(created))
        }
        "create_task" => {
            let subject = str_arg(&args, "subject")?;
            let link = match (opt_str(&args, "entity"), opt_uuid(&args, "record_id")) {
                (Some(e), Some(id)) => RecordLink::to(parse_entity(&e)?, id),
                _ => RecordLink::default(),
            };
            let created = tenant
                .scope(async || {
                    create!(Activity {
                        workspace_id: tenant.workspace_id,
                        kind: ActivityKind::Task,
                        subject: subject.as_str(),
                        body: opt_str(&args, "body").as_deref(),
                        due_at: Some(laravel::now().plus(24.hours()).timestamp()),
                        creator_id: tenant.user_id,
                        assignee_id: Some(tenant.user_id),
                        deal_id: link.deal_id,
                        company_id: link.company_id,
                        contact_id: link.contact_id,
                        partner_id: link.partner_id,
                        object_id: link.object_id,
                    })
                    .await
                })
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(created))
        }
        "complete_task" => {
            let task_id = uuid_arg(&args, "task_id")?;
            let done = tenant
                .scope(async || activities::completion::complete(tenant, task_id).await)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(done))
        }
        "update_task" => {
            let task_id = uuid_arg(&args, "task_id")?;
            let updated = tenant
                .scope(async || {
                    let mut task = Activity::query()
                        .filter(
                            Activity::workspace_id.eq(tenant.workspace_id)
                                & Activity::id.eq(task_id)
                                & Activity::is_live(),
                        )
                        .first_or_fail()
                        .await?;
                    let subject = opt_str(&args, "subject").unwrap_or(task.subject.clone());
                    let body = opt_str(&args, "body").or(task.body.clone());
                    update!(task {
                        subject: subject.as_str(),
                        body: body.as_deref(),
                    })
                    .await?;
                    Ok(task)
                })
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(updated))
        }
        "add_deal_product" => {
            let deal_id = uuid_arg(&args, "deal_id")?;
            let product_id = uuid_arg(&args, "product_id")?;
            let quantity = args
                .get("quantity")
                .and_then(Value::as_i64)
                .unwrap_or(1)
                .clamp(1, 100_000) as i32;
            let line = deals::products::api_add_line(
                tenant,
                deal_id,
                deals::products::Line {
                    product_id,
                    quantity,
                    unit_price: None,
                    discount_percent: None,
                },
            )
            .await
            .map_err(|e| e.to_string())?;
            Ok(json!(line))
        }
        "draft_quote" => {
            let deal_id = uuid_arg(&args, "deal_id")?;
            let quote = quotes::draft(tenant, deal_id).await.map_err(|e| e.to_string())?;
            Ok(json!(quote))
        }
        "send_quote" => {
            let quote_id = uuid_arg(&args, "quote_id")?;
            let (quote, link) = quotes::publish(tenant, quote_id).await.map_err(|e| e.to_string())?;
            Ok(json!({ "quote": quote, "url": link }))
        }
        "list_commissions" => {
            tenant.require_partners().map_err(|e| e.to_string())?;
            let limit = args.get("limit").and_then(Value::as_i64).unwrap_or(25).clamp(1, 100);
            let rows = tenant
                .scope(async || {
                    Commission::query()
                        .filter(Commission::workspace_id.eq(tenant.workspace_id))
                        .order_by(Commission::created_at.desc())
                        .limit(limit as u64)
                        .get()
                        .await
                })
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "commissions": rows }))
        }
        "settle_commission" => {
            tenant.require_partners().map_err(|e| e.to_string())?;
            tenant.require_manager().map_err(|e| e.to_string())?;
            let id = uuid_arg(&args, "commission_id")?;
            let status = match str_arg(&args, "status")?.as_str() {
                "paid" => CommissionStatus::Paid,
                _ => CommissionStatus::Approved,
            };
            let reference = opt_str(&args, "reference");
            let updated = partners::commissions::api_update(tenant, id, status, reference)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(updated))
        }
        "send_message" => {
            let entity = parse_entity(&str_arg(&args, "entity")?)?;
            let record_id = uuid_arg(&args, "record_id")?;
            let channel = match str_arg(&args, "channel")?.as_str() {
                "whatsapp" => Channel::Whatsapp,
                "sms" => Channel::Sms,
                _ => Channel::Email,
            };
            let body = str_arg(&args, "body")?;
            let subject = opt_str(&args, "subject");
            let sender = crate::models::User::find_or_fail(tenant.user_id)
                .await
                .map_err(|e| e.to_string())?;
            let msg = crate::http::handlers::messages::outbound::send(
                tenant,
                &sender,
                entity,
                record_id,
                channel,
                None,
                subject.as_deref(),
                &body,
            )
            .await
            .map_err(|e| e.to_string())?;
            Ok(json!(msg))
        }
        "archive_product" => {
            tenant.require_manager().map_err(|e| e.to_string())?;
            let id = uuid_arg(&args, "product_id")?;
            let archived = args.get("archived").and_then(Value::as_bool).unwrap_or(true);
            let now = laravel::now().timestamp();
            let updated = tenant
                .scope(async || {
                    let mut p = products::api_find(tenant, id).await?;
                    update!(p {
                        archived_at: archived.then_some(now),
                    })
                    .await?;
                    Ok(p)
                })
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!(updated))
        }
        "restore_record" => {
            let entity = parse_entity(&str_arg(&args, "entity")?)?;
            let id = uuid_arg(&args, "record_id")?;
            let anyone = tenant.require_manager().is_ok();
            tenant
                .scope(async || {
                    actions::records::restore(tenant.workspace_id, entity, id, tenant.user_id, anyone).await
                })
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "restored": true, "id": id }))
        }
        _ => Err("Unknown tool.".to_owned()),
    }
}

fn str_arg(args: &Value, key: &str) -> Result<String, String> {
    args.get(key)
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_owned)
        .ok_or_else(|| format!("Missing required argument '{key}'."))
}

fn opt_str(args: &Value, key: &str) -> Option<String> {
    args.get(key)
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_owned)
}

fn uuid_arg(args: &Value, key: &str) -> Result<Uuid, String> {
    str_arg(args, key)?
        .parse::<Uuid>()
        .map_err(|_| format!("Invalid UUID for '{key}'."))
}

fn opt_uuid(args: &Value, key: &str) -> Option<Uuid> {
    args.get(key).and_then(Value::as_str).and_then(|s| s.parse().ok())
}

fn parse_entity(raw: &str) -> Result<Entity, String> {
    Entity::parse(raw).ok_or_else(|| format!("Unknown entity '{raw}'."))
}

async fn stage_named(tenant: &Tenant, name: Option<&str>) -> Result<Uuid, String> {
    let ws = tenant.workspace_id;
    let stage = tenant
        .scope(async || {
            let stages = PipelineStage::query()
                .filter(PipelineStage::workspace_id.eq(ws) & PipelineStage::is_active())
                .order_by(PipelineStage::position)
                .order_by(PipelineStage::id)
                .get()
                .await?;
            if let Some(target) = name.map(str::trim).filter(|s| !s.is_empty()) {
                let lower = target.to_lowercase();
                if let Some(found) = stages.iter().find(|s| s.name.to_lowercase() == lower) {
                    return Ok(Some(found.id));
                }
            }
            Ok(stages.first().map(|s| s.id))
        })
        .await
        .map_err(|e| e.to_string())?;
    stage.ok_or_else(|| "No active pipeline stage found.".to_owned())
}
