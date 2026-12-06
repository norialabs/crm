mod support;

use app::calls::{self, Call};
use app::models::{Activity, ActivityKind, CallDirection, CallOutcome, CallSettings, RecordEvent, Role};
use laravel::model::create;
use laravel::queue;
use laravel::testing::prelude::*;
use support::{member_of, owner_with_workspace, reload};

#[laravel::test]
async fn repeated_provider_calls_create_one_call_one_task_and_one_follow_up(_app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;
    let rep = member_of(&workspace, Role::Member).await?;
    reload(&workspace, async || {
        create!(CallSettings {
            workspace_id: workspace.id,
            assignee_id: rep.id,
            callback_tasks: true,
            callback_minutes: 45,
            missed_template: "missed_call",
        })
        .await?;
        Ok(())
    })
    .await?;
    let fake = queue::fake().only::<calls::FollowUpCall>();
    let miss = || Call {
        source: "provider".to_owned(),
        external_id: "call-1".to_owned(),
        direction: CallDirection::Inbound,
        outcome: CallOutcome::NoAnswer,
        phone: "+254711000601".to_owned(),
        seconds: 15,
    };
    let recorded = calls::record(workspace.id, miss()).await?.unwrap();
    assert_eq!(calls::record(workspace.id, miss()).await?, Some(recorded));
    fake.assert_pushed_times::<calls::FollowUpCall>(1);
    reload(&workspace, async || {
        let call = Activity::find_or_fail(recorded).await?;
        let task = Activity::query()
            .filter(Activity::kind.eq(ActivityKind::Task))
            .first_or_fail()
            .await?;
        assert_eq!(task.contact_id, call.contact_id);
        assert_eq!(task.assignee_id, Some(rep.id));
        assert_eq!(
            task.due_at.unwrap().as_second() - call.completed_at.unwrap().as_second(),
            45 * 60
        );
        assert_eq!(call.duration_seconds, Some(15));
        assert_eq!(
            RecordEvent::query()
                .filter(RecordEvent::kind.eq("call.missed"))
                .count()
                .await?,
            1
        );
        Ok(())
    })
    .await
}

#[test]
fn long_mp3s_split_at_frame_boundaries() {
    let mut data = vec![0; 24];
    data[13..17].copy_from_slice(&[0xff, 0xfb, 0x90, 0x00]);
    let parts = calls::split_mp3(&data, 10);
    assert_eq!(parts.iter().map(|part| part.len()).collect::<Vec<_>>(), [13, 11]);
    assert_eq!(parts.concat(), data);
}

fn with_reach() -> Application {
    app::testing::configure()
        .with_envs([
            ("REACH_URL", "https://reach.test"),
            ("REACH_KEY", "test_key"),
            ("REACH_WHATSAPP_SENDER", "test_sender"),
        ])
        .create()
}

#[laravel::test(app = with_reach)]
async fn a_missed_call_sends_the_template_and_records_the_message_once(_app: Application) -> laravel::Result<()> {
    use app::models::Message;
    use laravel::http::client;
    let (_, workspace) = owner_with_workspace("Acme").await?;
    reload(&workspace, async || {
        create!(CallSettings {
            workspace_id: workspace.id,
            callback_tasks: false,
            missed_template: "return_call",
            template_language: "en",
            start_hour: 0_i16,
            end_hour: 24_i16,
        })
        .await?;
        Ok(())
    })
    .await?;
    let http = client::fake().with("reach.test/v1/messages", json!({"id":"message-ref","status":"queued"}));
    let missed = || Call {
        source: "provider".to_owned(),
        external_id: "call-sent".to_owned(),
        direction: CallDirection::Inbound,
        outcome: CallOutcome::NoAnswer,
        phone: "+254711000722".to_owned(),
        seconds: 10,
    };
    let first = calls::record(workspace.id, missed()).await?;
    assert_eq!(calls::record(workspace.id, missed()).await?, first);
    http.assert_sent_count(1);
    http.assert_sent(|request| {
        request.data()["template"]["name"] == "return_call" && request.data()["to"] == "+254711000722"
    });
    reload(&workspace, async || {
        let message = Message::query().first_or_fail().await?;
        assert_eq!(message.external_id.as_deref(), Some("message-ref"));
        assert!(message.contact_id.is_some());
        Ok(())
    })
    .await
}
