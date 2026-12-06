mod support;

use app::ai::{self, EMBEDDING_MODEL};
use app::config::services::Reach as ReachConfig;
use app::models::{
    Agent, AgentAction, AgentRun, AiUsage, Company, Deal, Insight, KnowledgeChunk, KnowledgeSource, Pipeline, User,
    Workspace,
};
use app::tenancy::Tenant;
use hmac::{Hmac, KeyInit, Mac};
use laravel::cache;
use laravel::http::client;
use laravel::model::update;
use laravel::testing::prelude::*;
use sha2::Sha256;
use support::{company, deal, owner_with_workspace, path, reload};

fn router_models() -> serde_json::Value {
    json!({
        "data": [
            {
                "id": "deepseek/deepseek-v4.1-flash-1017",
                "name": "DeepSeek V4.1 Flash",
                "pricing": { "prompt": "0.00000002", "completion": "0.0000002" }
            },
            {
                "id": "google/gemini-3.7-flash",
                "name": "Google Gemini 3.7 Flash",
                "pricing": { "prompt": "0.00001", "completion": "0.00004" },
                "architecture": { "input_modalities": ["text", "audio", "image", "file"] }
            },
            {
                "id": EMBEDDING_MODEL,
                "name": "Gemini Embedding 2",
                "pricing": { "prompt": "0.0000001", "completion": "0" }
            }
        ]
    })
}

fn chat_reply(content: &str) -> serde_json::Value {
    json!({
        "id": "gen-test",
        "model": "deepseek/deepseek-v4.1-flash-1017",
        "choices": [{
            "index": 0,
            "message": { "role": "assistant", "content": content },
            "finish_reason": "stop"
        }],
        "usage": { "prompt_tokens": 120, "completion_tokens": 40, "cost": 0.0001 }
    })
}

fn chat_tool_call(id: &str, name: &str, args: serde_json::Value) -> serde_json::Value {
    json!({
        "id": "gen-tool",
        "model": "deepseek/deepseek-v4.1-flash-1017",
        "choices": [{
            "index": 0,
            "message": {
                "role": "assistant",
                "content": null,
                "tool_calls": [{
                    "id": id,
                    "type": "function",
                    "function": {
                        "name": name,
                        "arguments": args.to_string()
                    }
                }]
            },
            "finish_reason": "tool_calls"
        }],
        "usage": { "prompt_tokens": 100, "completion_tokens": 30, "cost": 0.0001 }
    })
}

async fn enable_ai(app: &Application, workspace: &Workspace, owner: &User) {
    let res = app
        .put(path(workspace, "/ai"))
        .from(&path(workspace, "/settings/workspace"))
        .acting_as(owner)
        .form(json!({
            "enabled": true,
            "provider": "openrouter",
            "openrouter_key": "test-openrouter-key",
            "applies_changes": false,
            "sends_messages": false,
            "budget": "25.00"
        }))
        .await;
    res.assert_redirect_back();
}

#[laravel::test]
async fn ai_stays_off_until_enabled_and_deal_summary_is_metered(app: Application) -> laravel::Result<()> {
    let summary_json = json!({
        "summary": "Strong champion, waiting on security review.",
        "risks": ["Security review pending"],
        "next_steps": [{ "subject": "Follow up with CISO", "due_in_days": 2, "why": "Unblock security" }]
    })
    .to_string();

    let _http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with("openrouter.ai/api/v1/chat/completions", chat_reply(&summary_json));

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let target = deal(&workspace, &owner, "Enterprise Renewal", 50000, None).await?;

    let blocked = app
        .post(path(&workspace, &format!("/records/deal/{}/ai/summary", target.id)))
        .from(&path(&workspace, &format!("/deals/{}", target.id)))
        .acting_as(&owner)
        .await;
    blocked.assert_status(422);

    let usage_before = reload(&workspace, async || {
        AiUsage::query()
            .filter(AiUsage::workspace_id.eq(workspace.id))
            .count()
            .await
    })
    .await?;
    assert_eq!(usage_before, 0);

    enable_ai(&app, &workspace, &owner).await;

    let summarized = app
        .post(path(&workspace, &format!("/records/deal/{}/ai/summary", target.id)))
        .from(&path(&workspace, &format!("/deals/{}", target.id)))
        .acting_as(&owner)
        .await;
    summarized.assert_redirect_back();

    let refreshed = reload(&workspace, async || Deal::find_or_fail(target.id).await).await?;
    assert!(refreshed.health_checked_at.is_some());
    let insight = reload(&workspace, async || {
        Insight::query()
            .filter(Insight::workspace_id.eq(workspace.id) & Insight::deal_id.eq(target.id))
            .first_or_fail()
            .await
    })
    .await?;
    assert!(insight.content.contains("Strong champion, waiting on security review."));

    let usage_after = reload(&workspace, async || {
        AiUsage::query()
            .filter(AiUsage::workspace_id.eq(workspace.id))
            .count()
            .await
    })
    .await?;
    assert!(usage_after > 0);

    Ok(())
}

#[laravel::test]
async fn drafts_notes_and_enrichment_work_with_fake_provider(app: Application) -> laravel::Result<()> {
    let enriched = json!({
        "description": "Cloud logistics platform.",
        "city": "Nairobi",
        "country": "KE",
        "phone": "+254700111222",
        "email": "hello@acme.example",
        "size": "51-200"
    })
    .to_string();

    let notes = json!({
        "summary": "Confirmed Q3 rollout.",
        "sentiment": "positive",
        "action_items": [{ "subject": "Send MSA", "due_in_days": 2, "why": "Close Q3" }],
        "value": "",
        "close_date": ""
    })
    .to_string();

    let draft_json = json!({
        "subject": "Q3 rollout",
        "body": "Following up on our Q3 rollout timeline."
    })
    .to_string();

    let _http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
            "https://acme.example/*",
            client::response()
                .body("<html><body><h1>Acme Logistics</h1><p>Nairobi, Kenya</p></body></html>")
                .header("content-type", "text/html"),
        )
        .with(
            "openrouter.ai/api/v1/chat/completions",
            client::sequence()
                .push(chat_reply(&enriched))
                .push(chat_reply(&draft_json))
                .push(chat_reply(&notes)),
        );

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;
    let target_deal = deal(&workspace, &owner, "Q3 Rollout", 25000, None).await?;
    let mut target_company = company(&workspace, "Acme Logistics").await?;
    reload(&workspace, async || {
        update!(target_company {
            website: Some("https://acme.example"),
        })
        .await
    })
    .await?;

    let enrich_res = app
        .post(path(
            &workspace,
            &format!("/companies/{}/enrichment", target_company.id),
        ))
        .from(&path(&workspace, &format!("/companies/{}", target_company.id)))
        .acting_as(&owner)
        .await;
    enrich_res.assert_redirect_back();

    let refreshed_company = reload(&workspace, async || Company::find_or_fail(target_company.id).await).await?;
    assert_eq!(refreshed_company.city.as_deref(), Some("Nairobi"));
    assert_eq!(refreshed_company.country.as_deref(), Some("KE"));

    let draft_res = app
        .post(path(&workspace, &format!("/records/deal/{}/ai/draft", target_deal.id)))
        .acting_as(&owner)
        .json(json!({ "channel": "email", "instruction": "Follow up" }))
        .await;
    draft_res.assert_ok();

    let notes_res = app
        .post(path(&workspace, &format!("/records/deal/{}/ai/notes", target_deal.id)))
        .from(&path(&workspace, &format!("/deals/{}", target_deal.id)))
        .acting_as(&owner)
        .form(json!({ "transcript": "Met CTO, confirmed Q3 rollout, send MSA in 2 days." }))
        .await;
    notes_res.assert_redirect_back();

    Ok(())
}

#[laravel::test]
async fn assistant_proposes_confirms_and_undoes_deal_update(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;
    let mut target = deal(&workspace, &owner, "Old Deal Name", 10000, None).await?;
    let original_title = target.title.clone();

    let _http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
            "openrouter.ai/api/v1/chat/completions",
            client::sequence()
                .push(chat_tool_call(
                    "call_1",
                    "update_deal",
                    json!({ "deal_id": target.id, "title": "Renamed Deal" }),
                ))
                .push(chat_reply("I proposed renaming the deal.")),
        );

    let ask = app
        .post(path(&workspace, "/ask"))
        .acting_as(&owner)
        .json(json!({
            "question": "Rename the deal to Renamed Deal",
            "history": []
        }))
        .await;
    ask.assert_ok();
    let ask_body = ask.json();
    let action_id = ask_body["actions"][0]["id"].as_str().expect("proposed action id");

    let before = reload(&workspace, async || Deal::find_or_fail(target.id).await).await?;
    assert_eq!(before.title, original_title);

    let confirm = app
        .post(path(&workspace, &format!("/agent-actions/{action_id}")))
        .acting_as(&owner)
        .await;
    confirm.assert_ok();

    let after_confirm = reload(&workspace, async || Deal::find_or_fail(target.id).await).await?;
    assert_eq!(after_confirm.title, "Renamed Deal");

    let undo = app
        .post(path(&workspace, &format!("/agent-actions/{action_id}/undo")))
        .acting_as(&owner)
        .await;
    undo.assert_ok();

    target = reload(&workspace, async || Deal::find_or_fail(target.id).await).await?;
    assert_eq!(target.title, original_title);

    Ok(())
}

#[laravel::test]
async fn agent_lifecycle_run_and_approval(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;
    let target = deal(&workspace, &owner, "Stale Deal", 40000, None).await?;

    let _http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
            "openrouter.ai/api/v1/chat/completions",
            client::sequence()
                .push(chat_tool_call(
                    "call_agent_1",
                    "create_task",
                    json!({
                        "entity": "deal",
                        "record_id": target.id,
                        "subject": "Check in with champion"
                    }),
                ))
                .push(chat_reply("Suggested a follow-up task.")),
        );

    let created = app
        .post(path(&workspace, "/agents"))
        .from(&path(&workspace, "/settings/agents"))
        .acting_as(&owner)
        .form(json!({
            "kind": "custom",
            "name": "Deal Nudge",
            "instructions": "Review open deals and propose follow-up tasks.",
            "owner_id": owner.id,
            "cadence": "daily",
            "run_hour": 9,
            "run_weekday": 1,
            "change_mode": "ask",
            "message_mode": "ask",
            "enabled": true
        }))
        .await;
    created.assert_redirect_back();

    let agent = reload(&workspace, async || {
        Agent::query()
            .filter(Agent::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;

    let run = app
        .post(path(&workspace, &format!("/agents/{}/runs", agent.id)))
        .from(&path(&workspace, "/settings/agents"))
        .acting_as(&owner)
        .await;
    run.assert_redirect_back();

    let runs = reload(&workspace, async || {
        AgentRun::query()
            .filter(AgentRun::workspace_id.eq(workspace.id) & AgentRun::agent_id.eq(agent.id))
            .count()
            .await
    })
    .await?;
    assert_eq!(runs, 1);

    let actions = reload(&workspace, async || {
        AgentAction::query()
            .filter(AgentAction::workspace_id.eq(workspace.id) & AgentAction::agent_id.eq(agent.id))
            .get()
            .await
    })
    .await?;
    assert_eq!(actions.len(), 1);

    let dismiss = app
        .delete(path(&workspace, &format!("/agent-actions/{}", actions[0].id)))
        .acting_as(&owner)
        .await;
    dismiss.assert_ok();

    Ok(())
}

#[laravel::test]
async fn knowledge_source_indexes_searches_and_deletes(app: Application) -> laravel::Result<()> {
    let vector = vec![0.1_f32; 1536];
    let _http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
            "openrouter.ai/api/v1/embeddings",
            json!({
                "model": EMBEDDING_MODEL,
                "data": [{ "index": 0, "embedding": vector }],
                "usage": { "prompt_tokens": 20, "total_tokens": 20 }
            }),
        );

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;

    let store = app
        .post(path(&workspace, "/knowledge"))
        .from(&path(&workspace, "/settings/knowledge"))
        .acting_as(&owner)
        .form(json!({
            "kind": "text",
            "title": "Security FAQ",
            "text": "We are SOC 2 Type II certified and encrypt all data at rest."
        }))
        .await;
    store.assert_redirect_back();

    let source = reload(&workspace, async || {
        KnowledgeSource::query()
            .filter(KnowledgeSource::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;

    ai::KnowledgeJob {
        workspace_id: workspace.id,
        source_id: source.id,
        text: "We are SOC 2 Type II certified and encrypt all data at rest.".to_owned(),
        file: String::new(),
        extension: String::new(),
    }
    .run()
    .await?;

    let chunks = reload(&workspace, async || {
        KnowledgeChunk::query()
            .filter(KnowledgeChunk::workspace_id.eq(workspace.id) & KnowledgeChunk::source_id.eq(source.id))
            .count()
            .await
    })
    .await?;
    assert!(chunks >= 1);

    let tenant = Tenant::for_member(workspace.id, owner.id).await?.expect("tenant");
    let hits = reload(&workspace, async || {
        ai::search_knowledge(&tenant, "SOC 2 certified", 3).await
    })
    .await?;
    assert!(!hits.is_empty());

    let destroy = app
        .delete(path(&workspace, &format!("/knowledge/{}", source.id)))
        .from(&path(&workspace, "/settings/knowledge"))
        .acting_as(&owner)
        .await;
    destroy.assert_redirect_back();

    Ok(())
}

#[laravel::test]
async fn setup_form_and_report_planning_routes(app: Application) -> laravel::Result<()> {
    let setup_plan = json!({
        "pipelines": [{
            "name": "Sales",
            "stages": [
                { "name": "Qualified", "probability": 25, "rot_days": 14 },
                { "name": "Proposal", "probability": 60, "rot_days": 10 }
            ]
        }],
        "fields": [{ "entity": "deal", "label": "Region", "kind": "text", "options": [] }],
        "tags": ["Enterprise"]
    })
    .to_string();

    let form_plan = json!({
        "name": "Partner Intake",
        "heading": "Register a lead",
        "intro": "Tell us about the prospect.",
        "submit_label": "Submit",
        "thank_you": "Thanks!",
        "questions": [{
            "label": "Company Name",
            "kind": "text",
            "required": true,
            "placeholder": "Acme",
            "help": "",
            "options": []
        }]
    })
    .to_string();

    let report_plan = json!({
        "object": "deals",
        "measure": "count",
        "group_by": "stage",
        "period": "this_quarter"
    })
    .to_string();

    let _http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
            "openrouter.ai/api/v1/chat/completions",
            client::sequence()
                .push(chat_reply(&setup_plan))
                .push(chat_reply(&form_plan))
                .push(chat_reply(&report_plan)),
        );

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;

    let planned = app
        .post(path(&workspace, "/setup/plan"))
        .acting_as(&owner)
        .json(json!({ "description": "B2B SaaS sales with regional tracking" }))
        .await;
    planned.assert_ok();
    assert_eq!(planned.json()["pipelines"][0]["name"], "Sales");

    let apply = app
        .post(path(&workspace, "/setup"))
        .acting_as(&owner)
        .json(json!({ "plan": planned.json() }))
        .await;
    apply.assert_redirect();

    let pipelines = reload(&workspace, async || {
        Pipeline::query()
            .filter(Pipeline::workspace_id.eq(workspace.id))
            .count()
            .await
    })
    .await?;
    assert!(pipelines >= 1);

    let form_res = app
        .post(path(&workspace, "/forms/plan"))
        .acting_as(&owner)
        .json(json!({ "description": "Partner lead intake form" }))
        .await;
    form_res.assert_ok();
    assert_eq!(form_res.json()["draft"]["name"], "Partner Intake");

    let report_res = app
        .post(path(&workspace, "/reports/plan"))
        .acting_as(&owner)
        .json(json!({ "question": "Open deals by stage" }))
        .await;
    report_res.assert_ok();
    assert_eq!(report_res.json()["spec"]["object"], "deals");

    Ok(())
}

fn assistant_app() -> Application {
    app::testing::configure()
        .with_envs([
            ("REACH_URL", "https://reach.test"),
            ("REACH_KEY", "reach_test_assistant"),
            ("REACH_TELEGRAM_BOT", "example_bot"),
            ("REACH_ASSISTANT_SECRET", "test-assistant-signing-key"),
            ("REACH_WHATSAPP_SENDER", "whatsapp-sender"),
        ])
        .create()
}

async fn send_assistant_event(app: &Application, payload: serde_json::Value) {
    let body = serde_json::to_vec(&payload).unwrap();
    let ts = laravel::now().timestamp().as_second();
    let reach = laravel::config().section::<ReachConfig>().clone();
    let mut mac = Hmac::<Sha256>::new_from_slice(reach.hook_secret.as_deref().unwrap().as_bytes()).unwrap();
    mac.update(format!("{ts}.").as_bytes());
    mac.update(&body);
    let sig = format!("t={ts},v1={}", hex::encode(mac.finalize().into_bytes()));
    app.post("/hooks/assistant")
        .header("reach-signature", sig)
        .header("content-type", "application/json")
        .body(body)
        .await
        .assert_no_content();
}

#[laravel::test(app = assistant_app)]
async fn assistant_telegram_hook_links_replies_and_deduplicates(app: Application) -> laravel::Result<()> {
    let http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with("openrouter.ai/api/v1/chat/completions", chat_reply("Hello from CRM!"))
        .with("reach.test/v1/messages", json!({ "id": "reply-1", "status": "queued" }));

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    app::tenancy::switch_to(owner.id, workspace.id).await?;
    enable_ai(&app, &workspace, &owner).await;
    let link = app
        .post("/account/assistant-links")
        .acting_as(&owner)
        .json(json!({"channel":"telegram"}))
        .await;
    link.assert_ok();
    let code = link.json()["code"].as_str().unwrap().to_owned();
    send_assistant_event(
        &app,
        json!({
            "id": "link-1", "type": "telegram.chat_linked",
            "data": {"chat_id":"1233456", "start_param":format!("LINK-{code}")}
        }),
    )
    .await;
    assert_eq!(
        User::find_or_fail(owner.id).await?.telegram_chat.as_deref(),
        Some("1233456")
    );
    let payload = json!({"id":"text-1","type":"message.received",
        "data":{"channel":"telegram","from":"1233456","chat_id":"1233456","text":"What is in my CRM?"}});
    send_assistant_event(&app, payload.clone()).await;
    send_assistant_event(&app, payload).await;
    http.assert_sent(|request| {
        request.url().ends_with("/v1/messages")
            && request.data()["to"] == "1233456"
            && request.data()["text"]
                .as_str()
                .is_some_and(|text| text.starts_with("Linked."))
    });
    http.assert_sent(|request| {
        request.url().ends_with("/v1/messages")
            && request.has_header("idempotency-key", "crm:telegram:assistant:text-1")
            && request.data()["to"] == "1233456"
            && request.data()["text"] == "Hello from CRM!"
    });
    assert_eq!(
        http.recorded()
            .iter()
            .filter(|(request, _)| request.url().ends_with("/v1/messages"))
            .count(),
        2
    );
    Ok(())
}

#[laravel::test(app = assistant_app)]
async fn assistant_transcribes_reach_whatsapp_audio(app: Application) -> laravel::Result<()> {
    let http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
            "openrouter.ai/api/v1/chat/completions",
            client::sequence()
                .push(chat_reply("Show me open deals"))
                .push(chat_reply("There are no open deals.")),
        )
        .with(
            "reach.test/v1/whatsapp/media/*",
            client::response()
                .header("content-type", "audio/ogg")
                .body("test-audio"),
        )
        .with("reach.test/v1/messages", json!({"id":"reply-1","status":"queued"}));
    let (mut owner, workspace) = owner_with_workspace("Acme").await?;
    update!(owner {
        whatsapp_phone: "+254711000699"
    })
    .await?;
    app::tenancy::switch_to(owner.id, workspace.id).await?;
    enable_ai(&app, &workspace, &owner).await;
    send_assistant_event(
        &app,
        json!({"id":"audio-1","type":"message.received","data":{
            "channel":"whatsapp","from":"+254711000699","sender_id":"workspace-sender","kind":"audio",
            "content":{"audio":{"id":"17654"}}
        }}),
    )
    .await;
    http.assert_sent(|request| {
        request
            .url()
            .contains("/v1/whatsapp/media/17654?sender_id=workspace-sender")
    });
    http.assert_sent(|request| {
        request.url().ends_with("/v1/messages") && request.data()["text"] == "There are no open deals."
    });
    Ok(())
}

#[laravel::test]
async fn a_crm_event_runs_a_matching_custom_agent(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;
    let http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
            "openrouter.ai/api/v1/chat/completions",
            chat_reply("Company is ready to review."),
        );
    app.post("/agents")
        .from("/settings/agents")
        .acting_as(&owner)
        .form(json!({
            "kind":"custom","name":"Company review","instructions":"Review the new company","owner_id":owner.id,
            "cadence":"daily","run_hour":9,"change_mode":"suggest","message_mode":"suggest","enabled":true,
            "event_trigger":"company.created"
        }))
        .await
        .assert_redirect_back();
    let company = company(&workspace, "New Company").await?;
    reload(&workspace, async || {
        let run = AgentRun::query()
            .filter(AgentRun::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await?;
        assert_eq!(run.summary.as_deref(), Some("Company is ready to review."));
        Ok(())
    })
    .await?;
    http.assert_sent(|request| {
        request.url().ends_with("/chat/completions") && request.data().to_string().contains(&company.id.to_string())
    });
    Ok(())
}

#[laravel::test]
async fn create_form_tool_saves_an_inactive_draft(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;
    let _http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
        "openrouter.ai/api/v1/chat/completions",
        chat_reply(
            &json!({
                "name":"Inbound leads","heading":"Get in touch","intro":"","submit_label":"Send","thank_you":"Thanks",
                "questions":[{"label":"Email","kind":"email","required":true,"placeholder":"","help":"","options":[]}]
            })
            .to_string(),
        ),
    );
    let tenant = Tenant::for_member(workspace.id, owner.id).await?.unwrap();
    let response = app::tools::run(
        &tenant,
        "create_form",
        json!({"description":"Collect enquiry email addresses"}),
    )
    .await
    .map_err(|err| laravel::abort_with(422, err))?;
    assert_eq!(response["questions"], json!(["Your name", "Email"]));
    reload(&workspace, async || {
        let form = app::models::Form::query()
            .filter(app::models::Form::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await?;
        assert!(!form.active);
        assert_eq!(form.name, "Inbound leads");
        Ok(())
    })
    .await
}

#[laravel::test]
async fn scheduled_embed_prep_and_score_jobs_run_cleanly(app: Application) -> laravel::Result<()> {
    let vector = vec![0.1_f32; 3072];
    let prep_json = json!({
        "summary": "Review renewal pricing with CTO.",
        "points": ["Confirm annual seats", "Share security addendum"],
        "watch_out": ["Legal turnaround"]
    })
    .to_string();

    let _http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
            "openrouter.ai/api/v1/embeddings",
            json!({
                "model": EMBEDDING_MODEL,
                "data": [{ "index": 0, "embedding": vector }],
                "usage": { "prompt_tokens": 10, "total_tokens": 10 }
            }),
        )
        .with("openrouter.ai/api/v1/chat/completions", chat_reply(&prep_json));

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;
    let target = deal(&workspace, &owner, "Renewal Pitch", 60000, None).await?;

    let meeting_due = laravel::now().plus(30.minutes()).timestamp();
    let meeting = reload(&workspace, async || {
        laravel::model::create!(app::models::Agent {
            workspace_id: workspace.id,
            kind: app::models::AgentKind::Brief,
            name: "Morning Brief",
            instructions: "Prepare upcoming meetings.",
            owner_id: Some(owner.id),
            cadence: app::models::Cadence::Daily,
            run_hour: 7,
            enabled: true,
        })
        .await?;
        laravel::model::create!(app::models::Activity {
            workspace_id: workspace.id,
            kind: app::models::ActivityKind::Meeting,
            subject: "CTO Renewal Sync",
            due_at: Some(meeting_due),
            creator_id: owner.id,
            assignee_id: Some(owner.id),
            deal_id: Some(target.id),
        })
        .await
    })
    .await?;

    app::actions::leads::score_records().await?;
    ai::embed_changed().await?;

    let embedded: i64 = reload(&workspace, async || {
        let ws = workspace.id;
        let id = target.id;
        laravel::db::query!(
            "SELECT count(*)::bigint FROM embeddings WHERE workspace_id = {ws} AND entity = 'deal' AND record_id = {id}"
        )
        .scalar::<i64>()
        .await
        .map(|n| n.unwrap_or(0))
    })
    .await?;
    assert_eq!(embedded, 1);

    app::agents::prepare_meetings().await?;
    let notices: i64 = reload(&workspace, async || {
        let ws = workspace.id;
        let uid = owner.id;
        laravel::db::query!(
            "SELECT count(*)::bigint FROM notifications WHERE workspace_id = {ws} AND user_id = {uid} AND kind = 'meeting_prep'"
        )
        .scalar::<i64>()
        .await
        .map(|n| n.unwrap_or(0))
    })
    .await?;
    assert_eq!(notices, 1);

    // Second run is deduplicated by cache
    app::agents::prepare_meetings().await?;
    let notices_after: i64 = reload(&workspace, async || {
        let ws = workspace.id;
        let uid = owner.id;
        laravel::db::query!(
            "SELECT count(*)::bigint FROM notifications WHERE workspace_id = {ws} AND user_id = {uid} AND kind = 'meeting_prep'"
        )
        .scalar::<i64>()
        .await
        .map(|n| n.unwrap_or(0))
    })
    .await?;
    assert_eq!(notices_after, 1);

    cache::forget(&format!("agents:prep:{}", meeting.id)).await?;
    Ok(())
}

#[laravel::test]
async fn ai_follow_up_waits_for_approval_and_advances_once(app: Application) -> laravel::Result<()> {
    use app::automations::AdvanceSequence;
    use app::mail::CrmMessageEmail;
    use app::models::{Sequence, SequenceEnrollment};
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let buyer = support::contact(&workspace, "Amani", Some("amani@example.com")).await?;
    enable_ai(&app, &workspace, &owner).await;
    let _http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
            "openrouter.ai/api/v1/chat/completions",
            chat_reply(r#"{"subject":"Checking in","body":"Hello Amani, how is the rollout?"}"#),
        );
    app.post("/agents").acting_as(&owner).from("/settings/agents").form(json!({
        "kind":"followup","name":"Follow-up writer","enabled":true,"cadence":"daily","run_hour":9,"message_mode":"ask"
    })).await.assert_redirect_back();
    app.post("/sequences").acting_as(&owner).from("/automations").json(json!({
        "name":"Onboarding","active":true,"stop_on_reply":true,
        "steps":[{"wait_days":0,"channel":"email","subject":"Follow up","body":"Ask about the rollout","written_by_ai":true}]
    })).await.assert_redirect_to("/automations");
    let sequence = reload(&workspace, async || Sequence::query().first_or_fail().await).await?;
    app.post(format!("/sequences/{}/enrollments", sequence.id))
        .acting_as(&owner)
        .from("/contacts")
        .json(json!({"contact_id":buyer.id}))
        .await
        .assert_redirect();
    let enrollment = reload(&workspace, async || SequenceEnrollment::query().first_or_fail().await).await?;
    let mail = laravel::mail::fake();
    for _ in 0..2 {
        app.job(AdvanceSequence {
            workspace_id: workspace.id,
            enrollment_id: enrollment.id,
            position: 0,
        })
        .await
        .assert_succeeded();
    }
    mail.assert_sent_times::<CrmMessageEmail>(0);
    let action = reload(&workspace, async || {
        assert_eq!(AgentAction::query().count().await?, 1);
        AgentAction::query().first_or_fail().await
    })
    .await?;
    app.post(format!("/agent-actions/{}", action.id))
        .acting_as(&owner)
        .await
        .assert_ok();
    mail.assert_sent_where::<CrmMessageEmail>(|email| {
        email.subject() == "Checking in" && email.has_to("amani@example.com")
    });
    reload(&workspace, async || {
        let enrolled = SequenceEnrollment::find_or_fail(enrollment.id).await?;
        assert_eq!(enrolled.status, "completed");
        assert_eq!(enrolled.step_position, 1);
        Ok(())
    })
    .await
}

#[laravel::test(app = assistant_app)]
async fn reach_operator_command_sends_the_requested_email_and_sms(app: Application) {
    let http = client::fake().with(
        "reach.test/v1/messages",
        json!({"id":"operator-check","status":"queued"}),
    );
    app.command("reach:send --email ops@example.com --template welcome --phone +254711000605 --sms Check")
        .await
        .assert_successful();
    http.assert_sent(|request| request.data()["channel"] == "email" && request.data()["to"] == "ops@example.com");
    http.assert_sent(|request| request.data()["channel"] == "sms" && request.data()["to"] == "+254711000605");
}

#[laravel::test]
async fn morning_brief_is_scheduled_in_the_workspace_timezone_and_delivered(app: Application) -> laravel::Result<()> {
    use app::models::{Activity, ActivityKind, Notification};
    use laravel::model::create;
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;
    let http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
            "openrouter.ai/api/v1/chat/completions",
            chat_reply(
                r#"{"headline":"Follow up on the renewal","items":[{"text":"Call the buyer","path":"/tasks"}]}"#,
            ),
        );
    app.post("/agents")
        .acting_as(&owner)
        .from("/settings/agents")
        .form(json!({
            "kind":"brief","name":"Morning brief","cadence":"weekdays","run_hour":7,"enabled":true
        }))
        .await
        .assert_redirect_back();
    app::agents::run_due().await?;
    let scheduled = reload(&workspace, async || Agent::query().first_or_fail().await).await?;
    let local = scheduled.next_run_at.unwrap().in_tz(&workspace.timezone)?;
    assert_eq!(local.hour(), 7);
    assert!(local.weekday().to_monday_zero_offset() < 5);
    reload(&workspace, async || {
        let _task = create!(Activity {
            workspace_id: workspace.id,
            kind: ActivityKind::Task,
            subject: "Renewal call",
            due_at: laravel::now(),
            creator_id: owner.id,
            assignee_id: owner.id,
        })
        .await?;
        Ok(())
    })
    .await?;
    app.job(app::agents::RunJob {
        workspace_id: workspace.id,
        agent_id: scheduled.id,
    })
    .await
    .assert_succeeded();
    http.assert_sent(|request| {
        request.url().ends_with("/chat/completions") && request.data().to_string().contains("Renewal call")
    });
    reload(&workspace, async || {
        let notice = Notification::query()
            .filter(Notification::kind.eq("daily_brief"))
            .first_or_fail()
            .await?;
        assert_eq!(notice.user_id, owner.id);
        assert!(notice.title.contains("renewal"));
        Ok(())
    })
    .await
}

#[laravel::test]
async fn hygiene_proposes_each_invalid_phone_check_once(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;
    let mut contact = support::contact(&workspace, "Amani", None).await?;
    reload(&workspace, async || update!(contact { phone: "555" }).await).await?;
    app.post("/agents").acting_as(&owner).from("/settings/agents").form(json!({
        "kind":"hygiene","name":"Data hygiene","cadence":"daily","run_hour":2,"owner_id":owner.id,"enabled":true,"change_mode":"ask"
    })).await.assert_redirect_back();
    let agent = reload(&workspace, async || Agent::query().first_or_fail().await).await?;
    for _ in 0..2 {
        app.job(app::agents::RunJob {
            workspace_id: workspace.id,
            agent_id: agent.id,
        })
        .await
        .assert_succeeded();
    }
    reload(&workspace, async || {
        let actions = AgentAction::query().get().await?;
        assert_eq!(actions.len(), 1);
        assert_eq!(actions[0].summary, "Check invalid phone");
        Ok(())
    })
    .await
}

#[laravel::test]
async fn capture_agent_suggests_a_task_from_a_logged_note(app: Application) -> laravel::Result<()> {
    use app::models::{Activity, ActivityKind};
    use laravel::model::create;
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;
    let buyer = deal(&workspace, &owner, "Annual renewal", 1000, None).await?;
    let http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with(
            "openrouter.ai/api/v1/chat/completions",
            client::sequence()
                .push(chat_tool_call(
                    "capture-task",
                    "create_task",
                    json!({
                        "entity":"deal","id":buyer.id,"subject":"Send the renewal quote"
                    }),
                ))
                .push(chat_reply("Suggested the task.")),
        );
    app.post("/agents").acting_as(&owner).from("/settings/agents").form(json!({
        "kind":"capture","name":"Capture","cadence":"daily","run_hour":7,"owner_id":owner.id,"enabled":true,"change_mode":"ask"
    })).await.assert_redirect_back();
    reload(&workspace, async || {
        create!(Activity {
            workspace_id: workspace.id,
            kind: ActivityKind::Note,
            subject: "I promised to send a quote on Thursday",
            creator_id: owner.id,
            deal_id: buyer.id,
        })
        .await?;
        Ok(())
    })
    .await?;
    http.assert_sent(|request| {
        request.url().ends_with("/chat/completions") && request.data().to_string().contains("send a quote on Thursday")
    });
    reload(&workspace, async || {
        let action = AgentAction::query().first_or_fail().await?;
        assert_eq!(action.tool, "create_task");
        assert_eq!(action.record_id, Some(buyer.id));
        Ok(())
    })
    .await
}

#[laravel::test]
async fn closing_a_deal_queues_and_writes_retro_insight(app: Application) -> laravel::Result<()> {
    let retro_json = json!({
        "summary": "They chose a cheaper tracker after the trial ran long.",
        "factors": ["Price", "Slow trial"],
        "lesson": "Time-box trials to two weeks."
    })
    .to_string();

    let _http = client::fake()
        .with("openrouter.ai/api/v1/models", router_models())
        .with("openrouter.ai/api/v1/chat/completions", chat_reply(&retro_json));

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_ai(&app, &workspace, &owner).await;
    let target = deal(&workspace, &owner, "Fleet tracking", 900_000, None).await?;
    let page = path(&workspace, &format!("/deals/{}", target.id));

    let res = app
        .post(format!("{page}/outcome"))
        .from(&page)
        .acting_as(&owner)
        .json(json!({ "outcome": "lost", "lost_reason": "Price" }))
        .await;
    res.assert_redirect();

    let retro = reload(&workspace, async || {
        Insight::query()
            .filter(Insight::workspace_id.eq(workspace.id) & Insight::deal_id.eq(target.id) & Insight::kind.eq("retro"))
            .first_or_fail()
            .await
    })
    .await?;
    assert!(retro.content.contains("Time-box trials to two weeks."));

    Ok(())
}
