use std::net::{IpAddr, Ipv4Addr};

use hmac::{Hmac, KeyInit, Mac};
use laravel::http::client;
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::queue::{Attempt, Queueable, job};
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::Serialize;
use sha2::Sha256;
use url::Url;

use crate::actions::records::sql;

use crate::events::{self, Change, Source};
use crate::models::{DeliveryStatus, Entity, WebhookDelivery, WebhookEndpoint};
use crate::tenancy;

#[derive(Debug, thiserror::Error)]
enum DeliveryError {
    #[error("{0}")]
    Failed(String),
}

#[derive(Queueable)]
pub struct DeliverWebhook {
    pub workspace_id: Uuid,
    pub delivery_id: Uuid,
}

#[job(
    name = "webhooks.deliver",
    tries = 8,
    backoff = [10.seconds(), 1.minutes(), 5.minutes(), 30.minutes(), 2.hours(), 6.hours(), 12.hours()],
    timeout = 30.seconds(),
)]
impl DeliverWebhook {
    async fn handle(self, attempt: &Attempt) -> laravel::Result<()> {
        let loaded = self.load().await?;
        let Some((mut delivery, endpoint)) = loaded else {
            attempt.delete();
            return Ok(());
        };
        if delivery.status == DeliveryStatus::Delivered
            || endpoint.deleted_at.is_some()
            || endpoint.disabled_at.is_some()
        {
            attempt.delete();
            return Ok(());
        }

        if laravel::config().app.env.is_production()
            && let Err(reason) = verify_public_target(&endpoint.url).await
        {
            self.record_attempt(&mut delivery, None, reason).await;
            attempt.fail(laravel::Error::from(DeliveryError::Failed(reason.to_owned())));
            return Ok(());
        }

        let timestamp = laravel::now().timestamp().as_second().to_string();
        let signature = sign(endpoint.secret.as_str(), &timestamp, &delivery.payload);
        let response = client::post(&endpoint.url)
            .timeout(15.seconds())
            .headers([
                ("Noria-Event-Id", delivery.record_event_id.to_string()),
                ("Noria-Event-Type", delivery.event_type.clone()),
                ("Noria-Delivery", delivery.id.to_string()),
                ("Noria-Signature", format!("t={timestamp},v1={signature}")),
                ("User-Agent", "Noria-CRM-Webhooks/1".to_owned()),
            ])
            .body(delivery.payload.clone(), "application/json")
            .await;

        let response = match response {
            Ok(response) => response,
            Err(error) => {
                let message = error.to_string();
                self.record_attempt(&mut delivery, None, &message).await;
                return Err(error.into());
            }
        };

        let status = i32::from(response.status().as_u16());
        if !response.successful() {
            let message = format!("the endpoint answered {status}");
            self.record_attempt(&mut delivery, Some(status), &message).await;
            return Err(DeliveryError::Failed(message).into());
        }

        tenancy::run(self.workspace_id, async || {
            update!(delivery {
                status: DeliveryStatus::Delivered,
                attempts: delivery.attempts + 1,
                response_status: Some(status),
                last_error: None::<String>,
                delivered_at: Some(laravel::now().timestamp()),
            })
            .await
        })
        .await
    }

    async fn failed(self, _error: &laravel::Error) -> laravel::Result<()> {
        tenancy::run(self.workspace_id, async || {
            let Some(mut delivery) = WebhookDelivery::query()
                .filter(WebhookDelivery::workspace_id.eq(self.workspace_id) & WebhookDelivery::id.eq(self.delivery_id))
                .first()
                .await?
            else {
                return Ok(());
            };
            update!(delivery {
                status: DeliveryStatus::Failed,
                failed_at: Some(laravel::now().timestamp()),
            })
            .await
        })
        .await
    }

    async fn load(&self) -> laravel::Result<Option<(WebhookDelivery, WebhookEndpoint)>> {
        tenancy::run(self.workspace_id, async || {
            let Some(delivery) = WebhookDelivery::query()
                .filter(WebhookDelivery::workspace_id.eq(self.workspace_id) & WebhookDelivery::id.eq(self.delivery_id))
                .first()
                .await?
            else {
                return Ok(None);
            };
            let Some(endpoint) = WebhookEndpoint::query()
                .filter(
                    WebhookEndpoint::workspace_id.eq(self.workspace_id)
                        & WebhookEndpoint::id.eq(delivery.webhook_endpoint_id),
                )
                .first()
                .await?
            else {
                return Ok(None);
            };
            Ok(Some((delivery, endpoint)))
        })
        .await
    }

    async fn record_attempt(&self, delivery: &mut WebhookDelivery, status: Option<i32>, failure: &str) {
        let message = &failure[..failure.floor_char_boundary(1024)];
        let _ = tenancy::run(self.workspace_id, async || {
            update!(delivery {
                attempts: delivery.attempts + 1,
                response_status: status,
                last_error: Some(message),
            })
            .await
        })
        .await;
    }
}

#[derive(Serialize)]
struct WebhookPayload<'a> {
    id: Uuid,
    #[serde(rename = "type")]
    kind: &'a str,
    occurred_at: Timestamp,
    workspace_id: Uuid,
    entity: Entity,
    record_id: Uuid,
    actor_id: Option<Uuid>,
    source: Source,
    changes: &'a [Change],
    data: serde_json::Value,
}

pub async fn enqueue(event: &events::Happened) -> laravel::Result<()> {
    let delivery_ids = tenancy::run(event.workspace_id, async || {
        let endpoints = WebhookEndpoint::query()
            .filter(
                WebhookEndpoint::workspace_id.eq(event.workspace_id)
                    & WebhookEndpoint::is_live()
                    & WebhookEndpoint::disabled_at.is_null(),
            )
            .get()
            .await?;
        let wanted: Vec<_> = endpoints
            .into_iter()
            .filter(|endpoint| endpoint.wants(&event.kind))
            .collect();
        if wanted.is_empty() {
            return Ok(Vec::new());
        }

        let data = load_record_json(event.workspace_id, event.entity, event.record_id).await?;
        let payload = serde_json::to_string(&WebhookPayload {
            id: event.id,
            kind: &event.kind,
            occurred_at: event.occurred_at,
            workspace_id: event.workspace_id,
            entity: event.entity,
            record_id: event.record_id,
            actor_id: event.actor_id,
            source: event.source,
            changes: &event.changes,
            data,
        })?;

        let mut ids = Vec::with_capacity(wanted.len());
        for endpoint in wanted {
            let delivery = create!(WebhookDelivery {
                workspace_id: event.workspace_id,
                webhook_endpoint_id: endpoint.id,
                record_event_id: event.id,
                event_type: event.kind.as_str(),
                payload: payload.as_str(),
            })
            .await?;
            ids.push(delivery.id);
        }
        Ok(ids)
    })
    .await?;

    for delivery_id in delivery_ids {
        dispatch_delivery(event.workspace_id, delivery_id).await;
    }
    Ok(())
}

pub async fn dispatch_delivery(workspace_id: Uuid, delivery_id: Uuid) {
    if let Err(error) = (DeliverWebhook {
        workspace_id,
        delivery_id,
    })
    .dispatch()
    .await
    {
        tracing::warn!(%error, %delivery_id, "webhook delivery attempt failed");
    }
}

async fn load_record_json(workspace_id: Uuid, entity: Entity, record_id: Uuid) -> laravel::Result<serde_json::Value> {
    if matches!(entity, Entity::Member | Entity::Workspace) {
        return Ok(serde_json::Value::Null);
    }
    let table = entity.table();
    let row = sql(format!(
        "SELECT row_to_json(t)::text FROM {table} t WHERE workspace_id = $1 AND id = $2"
    ))?
    .bind(workspace_id)
    .bind(record_id)
    .scalar::<String>()
    .await?;
    match row {
        Some(text) => Ok(serde_json::from_str(&text)?),
        None => Ok(serde_json::Value::Null),
    }
}

pub fn sign(secret: &str, timestamp: &str, payload: &str) -> String {
    let mut mac = Hmac::<Sha256>::new_from_slice(secret.as_bytes()).expect("HMAC accepts any key size");
    mac.update(timestamp.as_bytes());
    mac.update(b".");
    mac.update(payload.as_bytes());
    hex::encode(mac.finalize().into_bytes())
}

pub fn is_public_ip(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => is_public_v4(v4),
        IpAddr::V6(v6) => {
            if let Some(v4) = v6.to_ipv4_mapped() {
                return is_public_v4(v4);
            }
            !(v6.is_loopback()
                || v6.is_unspecified()
                || v6.is_multicast()
                || v6.is_unique_local()
                || v6.is_unicast_link_local())
        }
    }
}

fn is_public_v4(v4: Ipv4Addr) -> bool {
    let octets = v4.octets();
    let shared_address_space = octets[0] == 100 && (octets[1] & 0b1100_0000) == 64;
    !(v4.is_loopback()
        || v4.is_private()
        || v4.is_link_local()
        || v4.is_unspecified()
        || v4.is_multicast()
        || v4.is_broadcast()
        || shared_address_space)
}

async fn verify_public_target(target: &str) -> Result<(), &'static str> {
    let parsed = Url::parse(target).map_err(|_| "the webhook address is not valid")?;
    let Some(host) = parsed.host_str() else {
        return Err("the webhook address has no host");
    };
    let port = parsed.port_or_known_default().unwrap_or(443);
    if let Ok(ip) = host.parse::<IpAddr>() {
        return if is_public_ip(ip) {
            Ok(())
        } else {
            Err("the address resolves to a private network")
        };
    }
    let resolved = tokio::net::lookup_host((host, port))
        .await
        .map_err(|_| "the address could not be resolved")?;
    let mut found = false;
    for addr in resolved {
        found = true;
        if !is_public_ip(addr.ip()) {
            return Err("the address resolves to a private network");
        }
    }
    if !found {
        return Err("the address could not be resolved");
    }
    Ok(())
}
