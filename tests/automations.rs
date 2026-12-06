mod support;

use app::automations::{
    self, AdvanceSequence,
    rules::{RunAction, RunRule},
};
use app::models::{
    Activity, Automation, AutomationRun, Contact, Deal, Message, RecordEvent, Role, Sequence, SequenceEnrollment, Tag,
};
use laravel::model::{create, update};
use laravel::testing::prelude::*;
use support::{contact, deal, member_of, owner_with_workspace, reload, stages};

#[laravel::test]
async fn stage_conditions_trigger_tasks_and_tags_once_per_event(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let stages = stages(&workspace).await?;
    let tag = reload(&workspace, async || {
        create!(Tag {
            workspace_id: workspace.id,
            name: "Hot",
            color: "blue"
        })
        .await
    })
    .await?;
    let form = json!({
        "name":"Proposal follow-up","trigger":"deal.stage_changed","active":true,
        "conditions":[{"field":"pipeline_stage_id","operator":"changed_to","value":stages[2].id}],
        "actions":[
            {"kind":"create_task","subject":"Call about {{deal.title}}","due_in_days":2},
            {"kind":"add_tag","tag_id":tag.id}
        ]
    });
    app.post("/automations")
        .acting_as(&member)
        .json(form.clone())
        .await
        .assert_forbidden();
    app.post("/automations")
        .acting_as(&owner)
        .from("/automations")
        .json(form)
        .await
        .assert_redirect_to("/automations");
    app.get("/automations")
        .acting_as(&member)
        .await
        .assert_inertia()
        .component("automations/Index")
        .equals("can_manage", false)
        .has_count("automations", 1);

    let deal = deal(&workspace, &owner, "Payroll", 5000, None).await?;
    let path = format!("/deals/{}", deal.id);
    for stage in &stages[1..3] {
        app.put(format!("{path}/stage"))
            .acting_as(&owner)
            .from(&path)
            .json(json!({"pipeline_stage_id":stage.id}))
            .await
            .assert_redirect_to(&path);
    }
    let (rule, record) = reload(&workspace, async || {
        let activity = Activity::query().first_or_fail().await?;
        assert_eq!(activity.subject, "Call about Payroll");
        assert_eq!(activity.assignee_id, Some(owner.id));
        let tag_event = RecordEvent::first_where(RecordEvent::kind.eq("deal.tags_changed"))
            .await?
            .unwrap();
        assert_eq!(tag_event.source, "automation");
        let rule = Automation::query().first_or_fail().await?;
        assert_eq!(rule.run_count, 1);
        let event = RecordEvent::query()
            .filter(RecordEvent::kind.eq("deal.stage_changed"))
            .order_by(RecordEvent::id.desc())
            .first_or_fail()
            .await?;
        assert_eq!(AutomationRun::query().count().await?, 2);
        Ok((rule, event))
    })
    .await?;
    app.job(RunRule {
        automation_id: rule.id,
        event: app::events::Happened {
            id: record.id,
            workspace_id: workspace.id,
            kind: record.kind,
            entity: record.entity,
            record_id: record.record_id,
            actor_id: record.actor_id,
            source: app::events::Source::Web,
            changes: Vec::new(),
            occurred_at: record.occurred_at,
        },
    })
    .await
    .assert_succeeded();
    reload(&workspace, async || {
        assert_eq!(Activity::query().count().await?, 1);
        assert_eq!(AutomationRun::query().count().await?, 2);
        Ok(())
    })
    .await
}

#[laravel::test]
async fn delayed_actions_run_once_and_recheck_the_rule_and_actor(app: Application) -> laravel::Result<()> {
    use app::models::AutomationAction;
    use laravel::queue;
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    app.post("/automations")
        .acting_as(&owner)
        .from("/automations")
        .json(json!({
            "name":"Later","trigger":"deal.created","active":true,
            "actions":[{"kind":"create_task","subject":"Later for {{deal.title}}","delay_minutes":5}]
        }))
        .await
        .assert_redirect_to("/automations");
    let queue = queue::fake();
    let deal = deal(&workspace, &owner, "Payroll", 100, None).await?;
    let (rule, action, record) = reload(&workspace, async || {
        Ok((
            Automation::query().first_or_fail().await?,
            AutomationAction::query().first_or_fail().await?,
            RecordEvent::first_where(RecordEvent::kind.eq("deal.created"))
                .await?
                .unwrap(),
        ))
    })
    .await?;
    let run = || RunRule {
        automation_id: rule.id,
        event: app::events::Happened {
            id: record.id,
            workspace_id: workspace.id,
            kind: record.kind.clone(),
            entity: record.entity,
            record_id: record.record_id,
            actor_id: record.actor_id,
            source: app::events::Source::Web,
            changes: Vec::new(),
            occurred_at: record.occurred_at,
        },
    };
    app.job(run()).await.assert_succeeded();
    queue.assert_pushed_where::<RunAction>(|job| job.action_id == action.id && job.delay() == 5.minutes());
    let job = || RunAction {
        workspace_id: workspace.id,
        automation_id: rule.id,
        action_id: action.id,
        event_id: record.id,
        entity: app::models::Entity::Deal,
        record_id: deal.id,
    };
    app.job(job()).await.assert_succeeded();
    app.job(job()).await.assert_succeeded();
    reload(&workspace, async || {
        assert_eq!(Activity::query().count().await?, 1);
        assert_eq!(Activity::query().first_or_fail().await?.subject, "Later for Payroll");
        Ok(())
    })
    .await
}

#[laravel::test]
async fn sequence_sends_once_and_stops_on_a_signed_reply(app: Application) -> laravel::Result<()> {
    use app::mail::CrmMessageEmail;
    use laravel::mail;
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let mut buyer = contact(&workspace, "Amani", Some("amani@example.com")).await?;
    reload(&workspace, async || update!(buyer { phone: "+254711000222" }).await).await?;
    let secret = "whsec_sequence";
    app.put("/messaging")
        .acting_as(&owner)
        .json(json!({"reach_signing_secret":secret}))
        .await
        .assert_redirect();
    app.post("/sequences")
        .acting_as(&owner)
        .from("/automations")
        .json(json!({
            "name":"Onboarding","active":true,"stop_on_reply":true,"steps":[
                {"wait_days":0,"channel":"email","subject":"Welcome {{contact.first_name}}","body":"Welcome."},
                {"wait_days":0,"channel":"email","subject":"Checking in","body":"How is it going?"}
            ]
        }))
        .await
        .assert_redirect_to("/automations");
    let sequence = reload(&workspace, async || Sequence::query().first_or_fail().await).await?;
    let url = format!("/sequences/{}/enrollments", sequence.id);
    let page = format!("/contacts/{}", buyer.id);
    app.post(&url)
        .acting_as(&owner)
        .from(&page)
        .json(json!({"contact_id":buyer.id}))
        .await
        .assert_redirect_to(&page);
    app.post(&url)
        .acting_as(&owner)
        .from(&page)
        .json(json!({"contact_id":buyer.id}))
        .await
        .assert_invalid(&["contact_id"]);
    let enrollment = reload(&workspace, async || SequenceEnrollment::query().first_or_fail().await).await?;
    let mail = mail::fake();
    let first = || AdvanceSequence {
        workspace_id: workspace.id,
        enrollment_id: enrollment.id,
        position: 0,
    };
    app.job(first()).await.assert_succeeded();
    app.job(first()).await.assert_succeeded();
    mail.assert_sent_times::<CrmMessageEmail>(1);
    mail.assert_sent_where::<CrmMessageEmail>(|email| {
        email.subject() == "Welcome Amani" && email.has_to("amani@example.com")
    });

    let payload = json!({"type":"message.received","data":{"id":"reply-1","channel":"whatsapp","from":"+254711000222","text":"Thanks"}}).to_string();
    let timestamp = laravel::now().timestamp().as_second().to_string();
    let signature = app::reach::sign(secret, &timestamp, payload.as_bytes());
    app.post(format!("/hooks/reach/{}", workspace.id))
        .header("reach-signature", format!("t={timestamp},v1={signature}"))
        .body(payload)
        .await
        .assert_no_content();
    automations::advance_sequences().await?;
    mail.assert_sent_times::<CrmMessageEmail>(1);
    reload(&workspace, async || {
        let updated = SequenceEnrollment::find_or_fail(enrollment.id).await?;
        assert_eq!(updated.status, "stopped");
        assert_eq!(updated.step_position, 1);
        assert!(updated.next_run_at.is_none());
        let sent = Message::query()
            .filter(Message::direction.eq("outbound"))
            .count()
            .await?;
        assert_eq!(sent, 1);
        Ok(())
    })
    .await
}

#[laravel::test]
async fn failed_sends_and_removed_enrollers_do_not_advance(app: Application) -> laravel::Result<()> {
    use app::models::Membership;
    use laravel::mail;
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let buyer = contact(&workspace, "Buyer", Some("buyer@example.com")).await?;
    let other = contact(&workspace, "Other", Some("other@example.com")).await?;
    app.post("/sequences").acting_as(&owner).from("/automations").json(json!({
        "name":"Texts","active":true,"stop_on_reply":true,"steps":[
            {"wait_days":0,"channel":"sms","body":"First"}, {"wait_days":0,"channel":"email","subject":"No","body":"No"}
        ]
    })).await.assert_redirect_to("/automations");
    let sequence = reload(&workspace, async || Sequence::query().first_or_fail().await).await?;
    reload(&workspace, async || {
        let mut buyer = Contact::find_or_fail(buyer.id).await?;
        update!(buyer { phone: "+254712345678" }).await
    })
    .await?;
    let url = format!("/sequences/{}/enrollments", sequence.id);
    app.post(&url)
        .acting_as(&owner)
        .from("/automations")
        .json(json!({"contact_id":buyer.id}))
        .await
        .assert_redirect();
    app.post(&url)
        .acting_as(&member)
        .from("/automations")
        .json(json!({"contact_id":other.id}))
        .await
        .assert_redirect();
    reload(&workspace, async || {
        let mut seat = Membership::first_where(Membership::user_id.eq(member.id))
            .await?
            .unwrap();
        update!(seat {
            deleted_at: laravel::now()
        })
        .await
    })
    .await?;
    let mail = mail::fake();
    automations::advance_sequences().await?;
    automations::advance_sequences().await?;
    mail.assert_nothing_sent();
    reload(&workspace, async || {
        let enrollments = SequenceEnrollment::query().get().await?;
        assert_eq!(enrollments.len(), 2);
        assert!(
            enrollments
                .iter()
                .all(|row| row.status == "stopped" && row.step_position == 0)
        );
        let failed = Message::query().first_or_fail().await?;
        assert_eq!(failed.status, app::models::MessageStatus::Failed);
        Ok(())
    })
    .await
}

#[laravel::test]
async fn stalled_detection_emits_once_for_the_same_stage_and_due_date(_app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let mut deal = deal(&workspace, &owner, "Aging", 100, None).await?;
    reload(&workspace, async || {
        let mut stage = app::models::PipelineStage::find_or_fail(deal.pipeline_stage_id).await?;
        update!(stage { rot_days: 2 }).await?;
        update!(deal {
            stage_entered_at: laravel::now().minus(3.days())
        })
        .await?;
        create!(Activity {
            workspace_id: workspace.id,
            creator_id: owner.id,
            assignee_id: owner.id,
            kind: app::models::ActivityKind::Task,
            subject: "Overdue",
            due_at: laravel::now().minus(1.days()),
        })
        .await?;
        Ok(())
    })
    .await?;
    automations::rules::detect_stalled().await?;
    automations::rules::detect_stalled().await?;
    reload(&workspace, async || {
        assert_eq!(
            RecordEvent::query()
                .filter(RecordEvent::kind.eq("deal.rotting"))
                .count()
                .await?,
            1
        );
        assert_eq!(
            RecordEvent::query()
                .filter(RecordEvent::kind.eq("activity.overdue"))
                .count()
                .await?,
            1
        );
        assert!(Deal::find_or_fail(deal.id).await?.rot_alerted_at.is_some());
        Ok(())
    })
    .await
}

#[laravel::test]
async fn automated_email_uses_the_record_owner_and_respects_outreach_consent(app: Application) -> laravel::Result<()> {
    use app::actions::privacy::{ConsentEntry, record_consent};
    use app::mail::CrmMessageEmail;
    use laravel::mail;

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let seller = member_of(&workspace, Role::Member).await?;
    let mut buyer = contact(&workspace, "Buyer", Some("buyer@example.com")).await?;
    let mut target = deal(&workspace, &seller, "Payroll", 5000, None).await?;
    let stages = stages(&workspace).await?;
    reload(&workspace, async || {
        update!(buyer { owner_id: seller.id }).await?;
        update!(target { contact_id: buyer.id }).await?;
        Ok(())
    })
    .await?;
    app.post("/automations")
        .acting_as(&owner)
        .from("/automations")
        .json(json!({
            "name":"Follow-up","trigger":"deal.stage_changed","active":true,
            "actions":[{"kind":"send_email","subject":"Hello {{contact.first_name}}","body":"Following up."}]
        }))
        .await
        .assert_redirect_to("/automations");
    let mail = mail::fake();
    let path = format!("/deals/{}", target.id);
    app.put(format!("{path}/stage"))
        .acting_as(&owner)
        .from(&path)
        .json(json!({"pipeline_stage_id":stages[1].id}))
        .await
        .assert_redirect_to(&path);
    mail.assert_sent_times::<CrmMessageEmail>(1);
    reload(&workspace, async || {
        let message = Message::query().first_or_fail().await?;
        assert_eq!(message.user_id, Some(seller.id));
        assert_eq!(message.deal_id, Some(target.id));
        assert_eq!(message.subject.as_deref(), Some("Hello Buyer"));
        record_consent(ConsentEntry {
            workspace_id: workspace.id,
            contact_id: buyer.id,
            channel: "email".into(),
            basis: "consent".into(),
            status: "withdrawn".into(),
            source: "test".into(),
            ..ConsentEntry::default()
        })
        .await?;
        Ok(())
    })
    .await?;
    app.put(format!("{path}/stage"))
        .acting_as(&owner)
        .from(&path)
        .json(json!({"pipeline_stage_id":stages[2].id}))
        .await
        .assert_redirect_to(&path);
    mail.assert_sent_times::<CrmMessageEmail>(1);
    reload(&workspace, async || {
        assert_eq!(Message::query().count().await?, 1);
        assert_eq!(
            AutomationRun::query()
                .filter(AutomationRun::status.eq("failed"))
                .count()
                .await?,
            1
        );
        Ok(())
    })
    .await
}
