use email_address::EmailAddress;
use laravel::console::{Console, command};
use laravel::db;
use laravel::model::{create, update};

use crate::actions::workspaces;
use crate::http::handlers::mail_previews;
use crate::models::{PlatformRole, Role, User, normalize_phone};
use crate::reach::{self, Outgoing};
use crate::tenancy;

#[command("platform:owner")]
async fn platform_owner(
    #[arg(long)] name: String,
    #[arg(long)] email: String,
    #[arg(long)] workspace: String,
    #[arg(long)] phone: Option<String>,
    #[arg(long, default_value = "KES")] currency: String,
    console: &mut Console,
) -> laravel::Result<()> {
    let name = name.trim();
    let email = email.trim().to_ascii_lowercase();
    let workspace = workspace.trim();
    let currency = currency.to_ascii_uppercase();
    if name.is_empty()
        || name.chars().count() > 128
        || workspace.is_empty()
        || workspace.chars().count() > 128
        || !EmailAddress::is_valid(&email)
        || !crate::money::is_offered(&currency)
    {
        return Err(laravel::abort_with(
            422,
            "Provide a name, email address, workspace name and supported currency.",
        ));
    }
    let phone = phone
        .as_deref()
        .map(|number| {
            normalize_phone(number)
                .ok_or_else(|| laravel::abort_with(422, "Pass a phone number in international format."))
        })
        .transpose()?;
    let (user, workspace) = db::transaction(async |_| {
        db::query!("SELECT pg_advisory_xact_lock(hashtextextended({email}, 0))")
            .statement()
            .await?;
        let mut user = match User::first_where(User::email.eq(&email)).await? {
            Some(user) if user.retired_at.is_none() => user,
            Some(_) => return Err(laravel::abort_with(409, "That account is retired.")),
            None => {
                create!(User {
                    name,
                    email: email.as_str()
                })
                .await?
            }
        };
        let verified_at = user.email_verified_at.unwrap_or_else(|| laravel::now().timestamp());
        let phone = phone.or_else(|| user.phone.clone());
        update!(user {
            name,
            platform_role: PlatformRole::Owner,
            email_verified_at: verified_at,
            phone
        })
        .await?;

        let existing = tenancy::seats_for(user.id).await?.into_iter().find(|seat| {
            seat.role == Role::Owner
                && seat.workspace.is_available()
                && seat.workspace.name.eq_ignore_ascii_case(workspace)
        });
        let workspace = match existing {
            Some(seat) => (*seat.workspace).clone(),
            None => workspaces::create(&user, workspace, &currency).await?,
        };
        tenancy::switch_to(user.id, workspace.id).await?;
        Ok((user, workspace))
    })
    .await?;
    console.success(format!(
        "{} <{}> is a platform owner and owns {} ({}).",
        user.name, user.email, workspace.name, workspace.currency
    ));
    Ok(())
}

#[command("reach:send")]
async fn reach_send(
    #[arg(long)] user: Option<String>,
    #[arg(long)] email: Option<String>,
    #[arg(long)] phone: Option<String>,
    #[arg(long)] template: Option<String>,
    #[arg(long)] sms: Option<String>,
    console: &mut Console,
) -> laravel::Result<()> {
    if !reach::configured() {
        return Err(laravel::abort_with(503, "REACH_KEY is not set"));
    }
    if template.is_none() && sms.is_none() {
        return Err(laravel::abort_with(422, "Pass --template, --sms or both."));
    }
    let user = match user {
        Some(email) => Some(
            User::query()
                .filter(User::email.eq(email.trim().to_ascii_lowercase()) & User::retired_at.is_null())
                .first_or_fail()
                .await?,
        ),
        None => None,
    };
    let email = email.or_else(|| user.as_ref().map(|user| user.email.clone()));
    let phone = phone.or_else(|| user.and_then(|user| user.phone));
    let message = template
        .map(|name| {
            let recipient = email
                .filter(|address| EmailAddress::is_valid(address))
                .ok_or_else(|| laravel::abort_with(422, "Pass --user or --email with a valid email address."))?;
            if !mail_previews::PREVIEWS.contains(&name.as_str()) {
                return Err(laravel::abort_with(
                    422,
                    format!("Choose one of these templates: {}.", mail_previews::PREVIEWS.join(", ")),
                ));
            }
            Ok((name.clone(), recipient, mail_previews::sample(&name)?))
        })
        .transpose()?;
    let text = sms
        .map(|text| {
            let phone = phone.as_deref().and_then(normalize_phone).ok_or_else(|| {
                laravel::abort_with(
                    422,
                    "Pass --user with a phone number or --phone in international format.",
                )
            })?;
            Ok::<_, laravel::Error>((phone, text))
        })
        .transpose()?;

    if let Some((name, recipient, message)) = message {
        laravel::mail::mailer("reach")
            .to(recipient.as_str())
            .send(message)
            .await?;
        console.success(format!("The {name} email went to {recipient}."));
    }
    if let Some((phone, text)) = text {
        let key = format!("send:{}", laravel::str::uuid7());
        let accepted = reach::send(&Outgoing::sms(&phone, &text, &key))
            .await
            .map_err(|err| laravel::abort_with(502, err.to_string()))?;
        console.success(format!(
            "Reach accepted the SMS to {phone} as {} ({}).",
            accepted.id.as_deref().unwrap_or("unknown"),
            accepted.status.as_deref().unwrap_or("unknown")
        ));
    }
    Ok(())
}
