use base64::Engine;
use base64::engine::general_purpose::URL_SAFE_NO_PAD;
use laravel::auth::{Auth, Authenticated, Passwords, RememberToken};
use laravel::cache;
use laravel::db;
use laravel::hash::{self, Password};
use laravel::http::UploadedFile;
use laravel::inertia::{self, Inertia, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use laravel::str::{self, Uuid};
use laravel::time::Timestamp;
use laravel::url;
use laravel::validation::{ValidRequest, invalid};
use serde::{Deserialize, Serialize};

use crate::actions;
use crate::factors;
use crate::http::handlers::workspaces;
use crate::models::{Membership, Passkey, User, UserIdentity};
use crate::notifications;
use crate::tenancy::Tenant;

const SIGN_IN_PROVIDERS: &[(&str, &str)] = &[("google", "Google")];
const CODE_MINUTES: i64 = 10;
const PENDING_SIGN_UP: &str = "pending_sign_up";
const PENDING_FACTOR: &str = "pending_factor";
const PENDING_AFTER_PASSWORD: &str = "pending_after_password";
const PASSKEY_CHALLENGE: &str = "passkey_challenge";
const PASSKEY_REGISTERED: &str = "passkey_registration";
const LINK_MINUTES: i64 = 15;

#[derive(Serialize)]
pub struct SignInProvider {
    name: &'static str,
    label: &'static str,
}

pub fn sign_in_providers() -> Vec<SignInProvider> {
    SIGN_IN_PROVIDERS
        .iter()
        .filter(|(name, _)| laravel::config().social.client(name).is_some())
        .map(|&(name, label)| SignInProvider { name, label })
        .collect()
}

fn provider_label(name: &str) -> String {
    SIGN_IN_PROVIDERS
        .iter()
        .find(|(provider, _)| *provider == name)
        .map_or_else(|| name.to_owned(), |(_, label)| (*label).to_owned())
}

#[derive(Serialize, Deserialize)]
struct PendingSignUp {
    email: String,
    name: Option<String>,
    provider: Option<String>,
    subject: Option<String>,
}

#[laravel::input]
#[validate(anyone)]
pub struct Login {
    #[transform(lowercase)]
    #[validate(required, email)]
    email: String,
    #[validate(required)]
    password: Password,
}

#[laravel::input]
#[validate(anyone)]
pub struct Register {
    #[validate(required, max_length(128))]
    name: String,
    #[validate(required, max_length(128), label = "workspace name")]
    workspace: String,
    #[transform(uppercase)]
    #[validate(required, regex(r"\A[A-Z]{3}\z"))]
    currency: String,
}

#[laravel::auth::page(login)]
pub async fn show_login() -> Page {
    inertia::render("auth/Login", props! { providers => sign_in_providers() })
}

pub async fn login(session: Session, login: ValidRequest<Login>) -> laravel::Result<Redirect> {
    let limit = Limit::per_minute(5);
    let key = format!("login:{}|{}", login.email, login.request().ip());

    rate_limit::check(&key, limit).await??;

    let user = User::first_where(User::email.eq(&login.email)).await?;
    let valid = match user.as_ref().and_then(|user| user.password.as_ref()) {
        Some(hash) => hash::check(&login.password, hash).await,
        None => false,
    };
    let Some(user) = user.filter(|_| valid) else {
        rate_limit::hit(&key, limit).await?;
        invalid!(email => "These credentials do not match our records.");
    };

    rate_limit::clear(&key).await?;

    second_step_after_password(&session, &user).await
}

async fn second_step_after_password(session: &Session, user: &User) -> laravel::Result<Redirect> {
    session.put(PENDING_FACTOR, user.id.to_string());
    session.put(PENDING_AFTER_PASSWORD, true);

    if !user.has_two_factor() {
        let has_passkeys = Passkey::query().filter(Passkey::user_id.eq(user.id)).count().await? > 0;
        if !has_passkeys {
            send_factor_code_for(user).await?;
        }
    }

    Ok(Redirect::to(url::to("/login/two-factor")))
}

fn email_code_offered(session: &Session, user: &User) -> bool {
    session.get::<bool>(PENDING_AFTER_PASSWORD).unwrap_or(false) && !user.has_two_factor()
}

fn factor_code_key(user: &User) -> String {
    format!("two-factor-email:{}", user.id)
}

async fn send_factor_code_for(user: &User) -> laravel::Result<()> {
    let key = format!("two-factor-email:send:{}", user.id);
    if rate_limit::attempt(&key, Limit::per(3, 10.minutes())).await?.is_err() {
        invalid!(email_code => "Too many codes asked for. Wait a few minutes, then try again.");
    }
    let code = generate_six_digits();
    cache::put(
        &factor_code_key(user),
        actions::workspaces::hash_token(&code),
        CODE_MINUTES.minutes(),
    )
    .await?;
    notifications::sign_in_code(&user.email, &code, CODE_MINUTES, url::to("/login/two-factor")).await?;
    Ok(())
}

fn generate_six_digits() -> String {
    let mut code = String::with_capacity(6);
    while code.len() < 6 {
        let missing = 6 - code.len();
        code.extend(str::random(32).chars().filter(char::is_ascii_digit).take(missing));
    }
    code
}

async fn finish_sign_in(auth: &Auth<User>, session: &Session, user: &User) -> laravel::Result<Redirect> {
    let needs_factor =
        user.has_two_factor() || Passkey::query().filter(Passkey::user_id.eq(user.id)).count().await? > 0;
    if needs_factor {
        session.put(PENDING_FACTOR, user.id.to_string());
        session.forget(PENDING_AFTER_PASSWORD);
        return Ok(Redirect::to(url::to("/login/two-factor")));
    }

    auth.login(user).remember(true).await?;
    Ok(Redirect::intended(workspaces::index, ()))
}

async fn pending_user(session: &Session) -> laravel::Result<Option<User>> {
    let Some(raw) = session.get::<String>(PENDING_FACTOR) else {
        return Ok(None);
    };
    let Ok(id) = raw.parse::<Uuid>() else {
        return Ok(None);
    };
    User::find(id).await
}

pub async fn show_register(session: Session) -> Page {
    let pending: Option<PendingSignUp> = session.get(PENDING_SIGN_UP);

    inertia::render(
        "auth/Register",
        props! {
            currency => "KES",
            email => pending.as_ref().map(|pending| pending.email.clone()),
            name => pending.as_ref().and_then(|pending| pending.name.clone()),
            provider => pending.as_ref().and_then(|pending| pending.provider.as_deref().map(provider_label)),
            providers => sign_in_providers(),
        },
    )
}

pub async fn register(auth: Auth<User>, session: Session, Valid(form): Valid<Register>) -> laravel::Result<Redirect> {
    let Some(pending) = session.get::<PendingSignUp>(PENDING_SIGN_UP) else {
        return Ok(redirect!(show_register));
    };

    if User::first_where(User::email.eq(&pending.email)).await?.is_some() {
        session.forget(PENDING_SIGN_UP);
        invalid!(name => "This email already has an account. Sign in instead.");
    }

    let user = create!(User {
        name: &form.name,
        email: &pending.email,
        email_verified_at: laravel::now(),
    })
    .await?;

    if let (Some(provider), Some(subject)) = (&pending.provider, &pending.subject) {
        link_identity(&user, provider, subject, Some(&pending.email)).await?;
    }

    let workspace = actions::workspaces::create(&user, &form.workspace, &form.currency).await?;

    notifications::settle(notifications::welcome(&user, &workspace).await);

    session.forget(PENDING_SIGN_UP);
    auth.login(&user).remember(true).await?;

    crate::tenancy::switch_to(user.id, workspace.id).await?;

    Ok(Redirect::to("/"))
}

pub async fn logout(
    auth: Auth<User>,
    Authenticated(mut user): Authenticated<User>,
    inertia: Inertia,
) -> laravel::Result<Redirect> {
    update!(user {
        remember_token: None::<RememberToken>,
    })
    .await?;
    auth.logout().await?;

    inertia.clear_history();

    Ok(redirect!(show_login))
}

async fn sign_in_verified(auth: &Auth<User>, session: &Session, pending: PendingSignUp) -> laravel::Result<Redirect> {
    let Some(mut user) = User::first_where(User::email.eq(&pending.email)).await? else {
        session.put(PENDING_SIGN_UP, &pending);
        return Ok(redirect!(show_register));
    };

    if user.email_verified_at.is_none() {
        update!(user {
            password: None::<laravel::hash::PasswordHash>,
            email_verified_at: laravel::now(),
        })
        .await?;
    }

    if let (Some(provider), Some(subject)) = (&pending.provider, &pending.subject) {
        link_identity(&user, provider, subject, Some(&pending.email)).await?;
    }

    session.forget(PENDING_SIGN_UP);
    finish_sign_in(auth, session, &user).await
}

async fn link_identity(
    user: &User,
    provider: &str,
    subject: &str,
    email: Option<&str>,
) -> laravel::Result<UserIdentity> {
    create!(UserIdentity {
        user_id: user.id,
        provider,
        subject,
        email,
    })
    .await
}

pub mod codes {
    use super::*;

    #[laravel::input]
    #[validate(anyone)]
    pub struct CodeRequest {
        #[transform(lowercase)]
        #[validate(required, email, max_length(256))]
        email: String,
    }

    #[laravel::input]
    #[validate(anyone)]
    pub struct CodeAttempt {
        #[transform(lowercase)]
        #[validate(required, email, max_length(256))]
        email: String,
        #[validate(required, regex(r"\A\d{6}\z"), label = "code")]
        code: String,
    }

    #[laravel::query]
    pub struct CodeLink {
        #[default]
        email: String,
        #[default]
        code: String,
    }

    pub async fn send(request: ValidRequest<CodeRequest>) -> laravel::Result<Redirect> {
        let email = request.email.clone();

        for (key, limit) in [
            (format!("sign-in-code:send:{email}"), Limit::per(3, 10.minutes())),
            (
                format!("sign-in-code:send-ip:{}", request.request().ip()),
                Limit::per_hour(30),
            ),
        ] {
            if rate_limit::attempt(&key, limit).await?.is_err() {
                invalid!(email => "Too many codes asked for. Wait a few minutes, then try again.");
            }
        }

        let code = generate();
        cache::put(
            &cache_key(&email),
            actions::workspaces::hash_token(&code),
            CODE_MINUTES.minutes(),
        )
        .await?;

        let url = route!(show, email = &email, code = &code)?;
        notifications::sign_in_code(&email, &code, CODE_MINUTES, url).await?;

        Ok(Redirect::to(route!(show, email = &email)?))
    }

    pub async fn show(Query(link): Query<CodeLink>) -> Response {
        if link.email.is_empty() {
            return redirect!(show_login).into_response();
        }

        inertia::render(
            "auth/Code",
            props! { email => link.email, code => link.code, minutes => CODE_MINUTES },
        )
        .into_response()
    }

    pub async fn verify(
        auth: Auth<User>,
        session: Session,
        Valid(form): Valid<CodeAttempt>,
    ) -> laravel::Result<Redirect> {
        let attempts = format!("sign-in-code:verify:{}", form.email);
        let limit = Limit::per(5, 10.minutes());

        if rate_limit::check(&attempts, limit).await?.is_err() {
            invalid!(code => "Too many wrong codes. Ask for a new one in a few minutes.");
        }

        let expected: Option<String> = cache::get(&cache_key(&form.email)).await?;

        if expected.as_deref() != Some(actions::workspaces::hash_token(&form.code).as_str()) {
            rate_limit::hit(&attempts, limit).await?;
            invalid!(code => "That code is wrong or has expired.");
        }

        cache::forget(&cache_key(&form.email)).await?;
        rate_limit::clear(&attempts).await?;

        sign_in_verified(
            &auth,
            &session,
            PendingSignUp {
                email: form.email.clone(),
                name: None,
                provider: None,
                subject: None,
            },
        )
        .await
    }

    fn cache_key(email: &str) -> String {
        format!("sign-in-code:{email}")
    }

    fn generate() -> String {
        let mut code = String::with_capacity(6);

        while code.len() < 6 {
            let missing = 6 - code.len();
            code.extend(str::random(32).chars().filter(char::is_ascii_digit).take(missing));
        }

        code
    }
}

pub mod social {
    use laravel::auth::social::{self, Provider};

    use super::*;

    #[laravel::query]
    pub struct Return {
        #[default]
        to: String,
    }

    const RETURN_TO: &str = "social_return_to";

    pub async fn redirect(
        Params(provider): Params<Provider>,
        session: Session,
        Query(back): Query<Return>,
    ) -> laravel::Result<Redirect> {
        if !SIGN_IN_PROVIDERS.iter().any(|(name, _)| provider == *name) {
            laravel::abort!(404);
        }

        if back.to.starts_with('/') && !back.to.starts_with("//") {
            session.put(RETURN_TO, &back.to);
        }

        social::redirect(provider)
    }

    pub async fn callback(
        Params(provider): Params<Provider>,
        auth: Auth<User>,
        session: Session,
    ) -> laravel::Result<Redirect> {
        if !SIGN_IN_PROVIDERS.iter().any(|(name, _)| provider == *name) {
            laravel::abort!(404);
        }

        let label = provider_label(provider.as_str());
        let return_to: Option<String> = session.pull(RETURN_TO);

        let profile = match social::user(&provider).await {
            Ok(profile) => profile,
            Err(social::Error::Denied) => {
                return Ok(match return_to {
                    Some(path) => Redirect::to(path),
                    None => redirect!(show_login),
                });
            }
            Err(error) => return Err(error.into()),
        };

        let linked = UserIdentity::first_where(
            UserIdentity::provider.eq(provider.as_str()) & UserIdentity::subject.eq(&profile.id),
        )
        .await?;

        if let Some(user) = auth.user().await? {
            let back = return_to.unwrap_or_else(|| "/workspaces".to_owned());

            match linked {
                Some(identity) if identity.user_id != user.id => {
                    inertia::flash("toast", format!("That {label} account is linked to someone else."))?;
                }
                Some(_) => {}
                None => {
                    link_identity(
                        &user,
                        provider.as_str(),
                        &profile.id,
                        profile.email.as_ref().map(|email| email.address.as_str()),
                    )
                    .await?;
                    inertia::flash("toast", format!("{label} linked. You can sign in with it from now on."))?;
                }
            }

            return Ok(Redirect::to(back));
        }

        if let Some(identity) = linked {
            let user = User::find_or_fail(identity.user_id).await?;
            return finish_sign_in(&auth, &session, &user).await;
        }

        let Some(email) = profile.verified_email() else {
            inertia::flash(
                "status",
                format!("{label} didn't confirm an email address. Sign in with a code instead."),
            )?;
            return Ok(redirect!(show_login));
        };

        sign_in_verified(
            &auth,
            &session,
            PendingSignUp {
                email: email.to_lowercase(),
                name: profile.name.clone(),
                provider: Some(provider.as_str().to_owned()),
                subject: Some(profile.id.clone()),
            },
        )
        .await
    }
}

pub mod account {
    use laravel::auth::Authenticated;
    use laravel::hash::{self, PasswordHash};
    use laravel::str::Uuid;

    use super::*;
    use crate::tenancy::Tenant;

    #[laravel::input]
    #[validate(authenticated)]
    pub struct Profile {
        #[validate(required, max_length(128))]
        name: String,
        #[validate(max_length(32))]
        phone: Option<String>,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct AccountDeletion {
        #[validate(required, max_length(16))]
        confirm: String,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct NewPassword {
        current_password: Option<Password>,
        #[validate(required, password, confirmed)]
        password: Password,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct PasswordRemoval {
        current_password: Option<Password>,
    }

    #[derive(Deserialize)]
    pub struct IdentityParams {
        identity: Uuid,
    }

    #[derive(Serialize)]
    struct LinkedIdentity {
        id: Uuid,
        provider: String,
        label: String,
        email: Option<String>,
    }

    pub async fn show(
        tenant: Tenant,
        session: Session,
        Authenticated(user): Authenticated<User>,
    ) -> laravel::Result<Page> {
        let user = User::find_or_fail(user.id).await?;
        let identities: Vec<LinkedIdentity> = UserIdentity::query()
            .filter(UserIdentity::user_id.eq(user.id))
            .order_by(UserIdentity::created_at)
            .order_by(UserIdentity::id)
            .get()
            .await?
            .into_iter()
            .map(|identity| LinkedIdentity {
                id: identity.id,
                label: provider_label(&identity.provider),
                provider: identity.provider,
                email: identity.email,
            })
            .collect();

        let security = security_of(&session, &user).await?;
        let workspace = crate::models::Workspace::find_or_fail(tenant.workspace_id).await?;
        let mut preferences = notifications::preferences_of(tenant.workspace_id, user.id).await?;
        if !workspace.partners_enabled {
            preferences.retain(|preference| preference.info.kind != notifications::Kind::CommissionApproval);
        }
        let mailboxes = crate::http::handlers::messages::connections::index(&tenant).await?;
        let booking = crate::http::handlers::bookings::current(&tenant).await?;
        let reach = laravel::config().section::<crate::config::services::Reach>().clone();
        let configured = |value: &Option<String>| value.as_deref().is_some_and(|value| !value.is_empty());

        Ok(inertia::render(
            "account/Show",
            props! {
                account => serde_json::json!({ "name": user.name, "email": user.email, "phone": user.phone }),
                has_password => user.password.is_some(),
                identities,
                security,
                mailboxes,
                booking,
                mailbox_providers => serde_json::json!({ "google": crate::mailboxes::configured(crate::mailboxes::GOOGLE) }),
                providers => sign_in_providers(),
                path => tenant.path("/account"),
                notifications => preferences,
                text_channels => notifications::text_channels_for(&workspace, &user),
                assistant => serde_json::json!({
                    "telegram_linked": user.telegram_chat.is_some(),
                    "whatsapp_linked": user.whatsapp_phone.is_some(),
                    "telegram_available": configured(&reach.telegram_bot),
                    "whatsapp_available": configured(&reach.whatsapp_number),
                }),
            },
        ))
    }

    pub async fn update(
        Authenticated(mut user): Authenticated<User>,
        Valid(form): Valid<Profile>,
    ) -> laravel::Result<Redirect> {
        let phone = match form.phone.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
            Some(raw) => match crate::models::normalize_phone(raw) {
                Some(normalized) => Some(normalized),
                None => invalid!(phone => "Enter a phone number with country code, like +254712345678."),
            },
            None => None,
        };
        update!(user {
            name: &form.name,
            phone: phone.as_deref(),
        })
        .await?;

        inertia::flash("toast", "Profile saved.")?;

        Ok(Redirect::back())
    }

    pub async fn destroy(
        auth: Auth<User>,
        inertia: Inertia,
        Authenticated(user): Authenticated<User>,
        Valid(form): Valid<AccountDeletion>,
    ) -> laravel::Result<Redirect> {
        if form.confirm.trim() != "DELETE" {
            invalid!(confirm => "Type DELETE to confirm.");
        }
        let fresh = User::find_or_fail(user.id).await?;
        let sole = actions::workspaces::sole_owner_of(fresh.id).await?;
        if !sole.is_empty() {
            invalid!(confirm => format!(
                "You are the only owner of {}. Hand it to someone or delete it first.",
                sole.join(", ")
            ));
        }
        if actions::workspaces::last_platform_owner(&fresh).await? {
            invalid!(confirm => "You are the only platform owner. Make someone else a platform owner first.");
        }

        actions::workspaces::retire_user(fresh.clone()).await?;
        notifications::settle(notifications::account_deleted(&fresh).await);
        auth.logout().await?;
        inertia.clear_history();
        inertia::flash(
            "status",
            "Your account is deleted. Your name and email are gone from every workspace.",
        )?;

        Ok(redirect!(show_login))
    }

    pub async fn set_password(
        auth: Auth<User>,
        Authenticated(user): Authenticated<User>,
        Valid(form): Valid<NewPassword>,
    ) -> laravel::Result<Redirect> {
        confirm_current(&user, form.current_password.as_ref()).await?;

        let change = if user.password.is_some() { "changed" } else { "set" };
        auth.update_password(&form.password).await?;

        notifications::settle(notifications::password_changed(&user, change).await);
        inertia::flash(
            "toast",
            format!("Password {change}. Other devices have been signed out."),
        )?;

        Ok(Redirect::back())
    }

    pub async fn remove_password(
        auth: Auth<User>,
        Authenticated(mut user): Authenticated<User>,
        Valid(form): Valid<PasswordRemoval>,
    ) -> laravel::Result<Redirect> {
        if user.password.is_none() {
            return Ok(Redirect::back());
        }

        confirm_current(&user, form.current_password.as_ref()).await?;

        update!(user {
            password: None::<PasswordHash>
        })
        .await?;
        auth.login(&user).remember(true).await?;

        notifications::settle(notifications::password_changed(&user, "removed").await);
        inertia::flash("toast", "Password removed. Sign in with an email code from now on.")?;

        Ok(Redirect::back())
    }

    pub async fn unlink(
        Authenticated(user): Authenticated<User>,
        Params(params): Params<IdentityParams>,
    ) -> laravel::Result<Redirect> {
        let identity = UserIdentity::query()
            .filter(UserIdentity::user_id.eq(user.id) & UserIdentity::id.eq(params.identity))
            .first_or_fail()
            .await?;
        let label = provider_label(&identity.provider);

        identity.delete().await?;

        inertia::flash("toast", format!("{label} unlinked."))?;

        Ok(Redirect::back())
    }

    async fn confirm_current(user: &User, current: Option<&Password>) -> laravel::Result<()> {
        let Some(hash) = &user.password else {
            return Ok(());
        };

        let Some(current) = current else {
            invalid!(current_password => "Enter your current password.");
        };

        if !hash::check(current, hash).await {
            invalid!(current_password => "The password is incorrect.");
        }

        Ok(())
    }
}

pub mod passwords {
    use super::*;

    #[laravel::input]
    #[validate(anyone)]
    pub struct ForgotPassword {
        #[transform(lowercase)]
        #[validate(required, email)]
        email: String,
    }

    #[laravel::input]
    #[validate(anyone)]
    pub struct ResetPassword {
        #[validate(required)]
        token: String,
        #[transform(lowercase)]
        #[validate(required, email)]
        email: String,
        #[validate(required, password, confirmed)]
        password: Password,
    }

    #[laravel::query]
    pub struct ResetLink {
        #[default]
        email: String,
    }

    pub async fn show_forgot() -> Page {
        inertia::render("auth/ForgotPassword", ())
    }

    pub async fn send_link(
        passwords: Passwords<User>,
        Valid(form): Valid<ForgotPassword>,
    ) -> laravel::Result<Redirect> {
        passwords
            .send_reset_link_with(&form.email, async |user, token| {
                let url = route!(show_reset, token = &token, email = &form.email)?;

                notifications::reset_link(&user, url).await
            })
            .await?;

        inertia::flash(
            "status",
            "If that email has an account, a reset link is on its way. It works for 60 minutes.",
        )?;

        Ok(Redirect::back())
    }

    #[laravel::auth::page(reset_password)]
    pub async fn show_reset(
        passwords: Passwords<User>,
        Params(token): Params<String>,
        Query(ResetLink { email }): Query<ResetLink>,
    ) -> laravel::Result<Page> {
        let expired = passwords.validate(&email, &token).await?.is_none();

        Ok(inertia::render("auth/ResetPassword", props! { token, email, expired }))
    }

    pub async fn reset(
        passwords: Passwords<User>,
        auth: Auth<User>,
        Valid(form): Valid<ResetPassword>,
    ) -> laravel::Result<Redirect> {
        let user = passwords.reset(&form.email, &form.token, &form.password).await?;

        notifications::settle(notifications::password_changed(&user, "changed").await);

        auth.login(&user).await?;
        inertia::flash("toast", "Password changed. Every other device has been signed out.")?;

        Ok(redirect!(workspaces::index))
    }
}

#[derive(Serialize)]
struct PasskeyView {
    id: Uuid,
    name: String,
    last_used_at: Option<Timestamp>,
    created_at: Timestamp,
}

#[derive(Serialize, db::FromRow)]
struct SessionView {
    id: String,
    ip_address: Option<String>,
    user_agent: Option<String>,
    last_activity: Timestamp,
    current: bool,
}

#[derive(Serialize)]
struct SecurityView {
    two_factor: bool,
    pending_secret: Option<String>,
    pending_uri: Option<String>,
    recovery_left: usize,
    passkeys: Vec<PasskeyView>,
    sessions: Vec<SessionView>,
}

async fn security_of(session: &Session, user: &User) -> laravel::Result<SecurityView> {
    let mut pending_secret = None;
    let mut pending_uri = None;
    if let Some(secret) = &user.two_factor_secret
        && user.two_factor_confirmed_at.is_none()
    {
        let value = secret.as_str().to_owned();
        let uri = factors::provisioning_uri(&value, &laravel::config().app.name, &user.email);
        pending_secret = Some(value);
        pending_uri = Some(uri);
    }
    let recovery_left = user.two_factor_recovery_codes.as_ref().map_or(0, |codes| codes.len());

    let keys = Passkey::query()
        .filter(Passkey::user_id.eq(user.id))
        .order_by(Passkey::created_at)
        .order_by(Passkey::id)
        .get()
        .await?;
    let passkeys = keys
        .into_iter()
        .map(|key| PasskeyView {
            id: key.id,
            name: key.name,
            last_used_at: key.last_used_at,
            created_at: key.created_at,
        })
        .collect();

    let user_id = user.id;
    let current_id = session.id().to_owned();
    let mut sessions = db::query!(
        "SELECT id, ip_address, user_agent, last_activity, false AS current
         FROM sessions WHERE user_id = {user_id} ORDER BY last_activity DESC LIMIT 50"
    )
    .select_as::<SessionView>()
    .await?;
    for entry in &mut sessions {
        entry.current = entry.id == current_id;
    }

    Ok(SecurityView {
        two_factor: user.has_two_factor(),
        pending_secret,
        pending_uri,
        recovery_left,
        passkeys,
        sessions,
    })
}

pub mod two_factor {
    use super::*;

    #[laravel::input]
    #[validate(anyone)]
    pub struct FactorAttempt {
        #[validate(max_length(16))]
        code: Option<String>,
        #[validate(max_length(32))]
        recovery_code: Option<String>,
        #[validate(max_length(16))]
        email_code: Option<String>,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct FactorCode {
        #[validate(required, max_length(16))]
        code: String,
    }

    pub async fn show_challenge(session: Session) -> laravel::Result<Response> {
        let Some(user) = pending_user(&session).await? else {
            return Ok(redirect!(show_login).into_response());
        };
        let has_passkeys = Passkey::query().filter(Passkey::user_id.eq(user.id)).count().await? > 0;
        let code_sent = cache::get::<String>(&factor_code_key(&user))
            .await?
            .is_some_and(|value| !value.is_empty());

        let has_code = user.has_two_factor();
        let email_code = email_code_offered(&session, &user);
        Ok(inertia::render(
            "auth/TwoFactor",
            props! {
                email => user.email,
                has_code,
                has_passkeys,
                email_code,
                code_sent,
                minutes => CODE_MINUTES,
            },
        )
        .into_response())
    }

    pub async fn send_factor_code(session: Session) -> laravel::Result<Redirect> {
        let Some(user) = pending_user(&session).await? else {
            return Ok(redirect!(show_login));
        };
        if !email_code_offered(&session, &user) {
            return Ok(redirect!(show_login));
        }
        send_factor_code_for(&user).await?;
        inertia::flash("status", format!("A new code is on its way to {}.", user.email))?;
        Ok(Redirect::to(url::to("/login/two-factor")))
    }

    pub async fn verify_challenge(
        auth: Auth<User>,
        session: Session,
        Valid(form): Valid<FactorAttempt>,
    ) -> laravel::Result<Redirect> {
        let Some(mut user) = pending_user(&session).await? else {
            return Ok(redirect!(show_login));
        };
        let by_email = form.email_code.is_some();
        if (by_email && !email_code_offered(&session, &user)) || (!by_email && !user.has_two_factor()) {
            return Ok(redirect!(show_login));
        }

        let key = format!("two-factor:{}", user.id);
        let limit = Limit::per(5, 10.minutes());
        if rate_limit::check(&key, limit).await?.is_err() {
            invalid!(code => "Too many wrong codes. Try again in a few minutes.");
        }

        let mut passed = false;
        let mut new_recovery: Option<Vec<String>> = None;
        let mut new_step: Option<i64> = None;

        if let Some(email_code) = &form.email_code {
            let expected: Option<String> = cache::get(&factor_code_key(&user)).await?;
            passed = expected.as_deref() == Some(actions::workspaces::hash_token(email_code.trim()).as_str());
            if passed {
                cache::forget(&factor_code_key(&user)).await?;
            }
        } else if let Some(recovery) = &form.recovery_code
            && let Some(codes) = &user.two_factor_recovery_codes
        {
            let (left, used) = factors::use_recovery_code(codes, recovery);
            passed = used;
            if used {
                new_recovery = Some(left);
            }
        } else if let Some(code) = &form.code
            && let Some(secret) = &user.two_factor_secret
            && let Some(step) = factors::verify(
                secret.as_str(),
                code,
                laravel::now().timestamp(),
                user.two_factor_last_step,
            )
        {
            passed = true;
            new_step = Some(step);
        }

        if !passed {
            rate_limit::hit(&key, limit).await?;
            if by_email {
                invalid!(email_code => "That code didn't work.");
            }
            if form.recovery_code.is_some() {
                invalid!(recovery_code => "That code didn't work.");
            }
            invalid!(code => "That code didn't work.");
        }

        if let Some(left) = new_recovery {
            update!(user {
                two_factor_recovery_codes: Some(left),
            })
            .await?;
        }
        if let Some(step) = new_step {
            update!(user {
                two_factor_last_step: Some(step),
            })
            .await?;
        }
        rate_limit::clear(&key).await?;

        session.forget(PENDING_FACTOR);
        session.forget(PENDING_AFTER_PASSWORD);
        auth.login(&user).remember(true).await?;
        Ok(Redirect::intended(workspaces::index, ()))
    }

    pub async fn store(Authenticated(user): Authenticated<User>) -> laravel::Result<Redirect> {
        let mut user = User::find_or_fail(user.id).await?;
        if user.has_two_factor() {
            return Ok(Redirect::back());
        }
        let secret = factors::new_secret();
        update!(user {
            two_factor_secret: Some(secret),
            two_factor_confirmed_at: None::<Timestamp>,
        })
        .await?;
        Ok(Redirect::back())
    }

    pub async fn confirm(
        Authenticated(user): Authenticated<User>,
        Valid(form): Valid<FactorCode>,
    ) -> laravel::Result<Redirect> {
        let mut user = User::find_or_fail(user.id).await?;
        let Some(secret) = user.two_factor_secret.as_ref().filter(|_| !user.has_two_factor()) else {
            return Ok(Redirect::back());
        };
        let Some(step) = factors::verify(secret.as_str(), &form.code, laravel::now().timestamp(), None) else {
            invalid!(code => "That code didn't match. Check the time on your phone and try again.");
        };

        let codes = factors::recovery_codes();
        update!(user {
            two_factor_confirmed_at: Some(laravel::now().timestamp()),
            two_factor_last_step: Some(step),
            two_factor_recovery_codes: Some(codes.clone()),
        })
        .await?;

        inertia::flash("recovery_codes", codes)?;
        inertia::flash("toast", "Two-factor sign-in is on.")?;
        Ok(Redirect::back())
    }

    pub async fn destroy(
        Authenticated(user): Authenticated<User>,
        Valid(form): Valid<FactorCode>,
    ) -> laravel::Result<Redirect> {
        let mut user = User::find_or_fail(user.id).await?;
        if user.two_factor_secret.is_none() {
            return Ok(Redirect::back());
        }
        if user.has_two_factor()
            && let Some(secret) = &user.two_factor_secret
            && factors::verify(secret.as_str(), &form.code, laravel::now().timestamp(), None).is_none()
        {
            invalid!(code => "Enter a current code from your authenticator app to turn this off.");
        }

        update!(user {
            two_factor_secret: None::<String>,
            two_factor_confirmed_at: None::<Timestamp>,
            two_factor_recovery_codes: None::<Vec<String>>,
            two_factor_last_step: None::<i64>,
        })
        .await?;

        inertia::flash("toast", "Two-factor sign-in is off.")?;
        Ok(Redirect::back())
    }

    pub async fn store_recovery_codes(
        Authenticated(user): Authenticated<User>,
        Valid(form): Valid<FactorCode>,
    ) -> laravel::Result<Redirect> {
        let mut user = User::find_or_fail(user.id).await?;
        if !user.has_two_factor() {
            return Ok(Redirect::back());
        }
        if let Some(secret) = &user.two_factor_secret
            && factors::verify(secret.as_str(), &form.code, laravel::now().timestamp(), None).is_none()
        {
            invalid!(code => "Enter a current code from your authenticator app to make new recovery codes.");
        }

        let codes = factors::recovery_codes();
        update!(user {
            two_factor_recovery_codes: Some(codes.clone()),
        })
        .await?;

        inertia::flash("recovery_codes", codes)?;
        Ok(Redirect::back())
    }
}

pub mod passkeys {
    use super::*;

    #[derive(Serialize)]
    struct CredentialDescriptor {
        #[serde(rename = "type")]
        kind: &'static str,
        id: String,
    }

    #[derive(Deserialize)]
    pub struct PasskeyParams {
        passkey: Uuid,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct NewPasskey {
        #[validate(required, max_length(64))]
        name: String,
        #[validate(required, max_length(4096))]
        client_data_json: String,
        #[validate(required, max_length(16384))]
        attestation_object: String,
    }

    fn party() -> laravel::Result<factors::Party> {
        factors::Party::for_url(&laravel::config().app.url).map_err(Into::into)
    }

    pub async fn options(session: Session) -> laravel::Result<Json<serde_json::Value>> {
        let relying = party()?;
        let challenge = factors::challenge();
        session.put(PASSKEY_CHALLENGE, &challenge);

        let mut allowed = Vec::new();
        if let Some(user) = pending_user(&session).await? {
            let keys = Passkey::query().filter(Passkey::user_id.eq(user.id)).get().await?;
            for key in keys {
                allowed.push(CredentialDescriptor {
                    kind: "public-key",
                    id: key.credential_id,
                });
            }
        }

        Ok(Json(serde_json::json!({
            "challenge": challenge,
            "rpId": relying.id,
            "timeout": 60000,
            "userVerification": "preferred",
            "allowCredentials": allowed,
        })))
    }

    #[laravel::input]
    #[validate(anyone)]
    pub struct AssertionInput {
        #[validate(required)]
        credential_id: String,
        #[validate(required)]
        client_data_json: String,
        #[validate(required)]
        authenticator_data: String,
        #[validate(required)]
        signature: String,
    }

    pub async fn sign_in(
        auth: Auth<User>,
        session: Session,
        request: ValidRequest<AssertionInput>,
    ) -> laravel::Result<Json<serde_json::Value>> {
        let ip = request.request().ip().to_owned();
        let assertion = factors::Assertion {
            credential_id: request.credential_id.clone(),
            client_data_json: request.client_data_json.clone(),
            authenticator_data: request.authenticator_data.clone(),
            signature: request.signature.clone(),
        };
        let Some(challenge) = session.pull::<String>(PASSKEY_CHALLENGE) else {
            invalid!(passkey => "Start again: the passkey request expired.");
        };

        let key = format!("passkey:{ip}");
        let limit = Limit::per(20, 10.minutes());
        rate_limit::check(&key, limit).await??;

        let Some(mut stored) = Passkey::query()
            .filter(Passkey::credential_id.eq(&assertion.credential_id))
            .first()
            .await?
        else {
            let _ = rate_limit::hit(&key, limit).await;
            invalid!(passkey => "This passkey isn't registered here.");
        };

        if let Some(pending) = pending_user(&session).await?
            && pending.id != stored.user_id
        {
            invalid!(passkey => "This passkey belongs to another account.");
        }

        let relying = party()?;
        let credential = factors::Credential {
            id: stored.credential_id.clone(),
            public_key: stored.public_key.clone(),
            algorithm: stored.algorithm,
            sign_count: stored.sign_count,
        };
        let Ok(count) = factors::verify_assertion(&relying, &challenge, &credential, &assertion) else {
            let _ = rate_limit::hit(&key, limit).await;
            invalid!(passkey => "The passkey could not be verified.");
        };

        update!(stored {
            sign_count: count,
            last_used_at: Some(laravel::now().timestamp()),
        })
        .await?;

        let user = User::find_or_fail(stored.user_id).await?;
        session.forget(PENDING_FACTOR);
        session.forget(PENDING_AFTER_PASSWORD);
        auth.login(&user).remember(true).await?;

        Ok(Json(serde_json::json!({ "redirect": url::to("/workspaces") })))
    }

    pub async fn registration_options(
        session: Session,
        Authenticated(user): Authenticated<User>,
    ) -> laravel::Result<Json<serde_json::Value>> {
        let relying = party()?;
        let keys = Passkey::query().filter(Passkey::user_id.eq(user.id)).get().await?;
        let excluded: Vec<_> = keys
            .into_iter()
            .map(|key| CredentialDescriptor {
                kind: "public-key",
                id: key.credential_id,
            })
            .collect();

        let challenge = factors::challenge();
        session.put(PASSKEY_REGISTERED, &challenge);

        Ok(Json(serde_json::json!({
            "challenge": challenge,
            "rp": { "id": relying.id, "name": laravel::config().app.name },
            "user": {
                "id": URL_SAFE_NO_PAD.encode(user.id.as_bytes()),
                "name": user.email,
                "displayName": user.name,
            },
            "pubKeyCredParams": [
                { "type": "public-key", "alg": -7 },
                { "type": "public-key", "alg": -8 },
                { "type": "public-key", "alg": -257 },
            ],
            "timeout": 60000,
            "attestation": "none",
            "excludeCredentials": excluded,
            "authenticatorSelection": {
                "residentKey": "preferred",
                "userVerification": "preferred",
            },
        })))
    }

    pub async fn store(
        session: Session,
        Authenticated(user): Authenticated<User>,
        Valid(form): Valid<NewPasskey>,
    ) -> laravel::Result<Redirect> {
        let Some(challenge) = session.pull::<String>(PASSKEY_REGISTERED) else {
            invalid!(name => "Start again: the passkey request expired.");
        };
        let relying = party()?;
        let Ok(credential) = factors::verify_registration(
            &relying,
            &challenge,
            &factors::Registration {
                client_data_json: form.client_data_json,
                attestation_object: form.attestation_object,
            },
        ) else {
            invalid!(name => "Your device's response could not be verified.");
        };

        create!(Passkey {
            user_id: user.id,
            name: form.name.trim(),
            credential_id: credential.id,
            public_key: credential.public_key,
            algorithm: credential.algorithm,
            sign_count: credential.sign_count,
        })
        .await?;

        inertia::flash("toast", "Passkey added.")?;
        Ok(Redirect::back())
    }

    pub async fn destroy(
        Authenticated(user): Authenticated<User>,
        Params(params): Params<PasskeyParams>,
    ) -> laravel::Result<Redirect> {
        let passkey = Passkey::query()
            .filter(Passkey::user_id.eq(user.id) & Passkey::id.eq(params.passkey))
            .first_or_fail()
            .await?;
        passkey.delete().await?;
        inertia::flash("toast", "Passkey removed.")?;
        Ok(Redirect::back())
    }
}

pub mod sessions {
    use super::*;

    #[derive(Deserialize)]
    pub struct SessionParams {
        session: String,
    }

    pub async fn destroy(
        current: Session,
        Authenticated(mut user): Authenticated<User>,
        Params(params): Params<SessionParams>,
    ) -> laravel::Result<Redirect> {
        if params.session == current.id() {
            invalid!(session => "Sign out of this device from the menu instead.");
        }
        let session_id = params.session;
        let user_id = user.id;
        let affected = db::query!("DELETE FROM sessions WHERE id = {session_id} AND user_id = {user_id}")
            .statement()
            .await?;
        if affected.rows_affected() > 0 {
            update!(user {
                remember_token: None::<RememberToken>,
            })
            .await?;
        }

        inertia::flash("toast", "That device is signed out.")?;
        Ok(Redirect::back())
    }

    pub async fn destroy_others(
        current: Session,
        Authenticated(mut user): Authenticated<User>,
    ) -> laravel::Result<Redirect> {
        let current_id = current.id().to_owned();
        let user_id = user.id;
        db::query!("DELETE FROM sessions WHERE user_id = {user_id} AND id <> {current_id}")
            .statement()
            .await?;
        update!(user {
            remember_token: None::<RememberToken>,
        })
        .await?;

        inertia::flash("toast", "Every other device is signed out.")?;
        Ok(Redirect::back())
    }
}

pub mod avatars {
    use super::*;

    #[laravel::input]
    #[validate(authenticated)]
    pub struct NewAvatar {
        #[validate(
            required,
            file,
            mimes("jpg", "jpeg", "png", "webp"),
            max_kilobytes(4096),
            label = "photo"
        )]
        photo: UploadedFile,
    }

    #[derive(Deserialize)]
    pub struct UserParams {
        user: Uuid,
    }

    pub async fn store(
        Authenticated(user): Authenticated<User>,
        Valid(form): Valid<NewAvatar>,
    ) -> laravel::Result<Redirect> {
        let mut user = User::find_or_fail(user.id).await?;
        let path = form.photo.store(format!("avatars/{}", user.id)).await?;
        let previous = user.avatar_path.clone();
        update!(user {
            avatar_path: Some(path),
        })
        .await?;
        if let Some(old) = previous {
            let _ = laravel::storage::delete(&old).await;
        }
        inertia::flash("toast", "Photo saved.")?;
        Ok(Redirect::back())
    }

    pub async fn destroy(Authenticated(user): Authenticated<User>) -> laravel::Result<Redirect> {
        let mut user = User::find_or_fail(user.id).await?;
        if let Some(old) = user.avatar_path.clone() {
            update!(user {
                avatar_path: None::<String>,
            })
            .await?;
            let _ = laravel::storage::delete(&old).await;
        }
        inertia::flash("toast", "Photo removed.")?;
        Ok(Redirect::back())
    }

    pub async fn show(
        tenant: Tenant,
        Authenticated(viewer): Authenticated<User>,
        Params(params): Params<UserParams>,
    ) -> laravel::Result<Response> {
        if params.user != viewer.id {
            let shared = tenant
                .scope(async || {
                    let count = Membership::query()
                        .filter(Membership::workspace_id.eq(tenant.workspace_id) & Membership::user_id.eq(params.user))
                        .count()
                        .await?;
                    Ok(count > 0)
                })
                .await?;
            if !shared {
                laravel::abort!(404);
            }
        }
        let owner = User::find_or_fail(params.user).await?;
        let Some(path) = owner.avatar_path else {
            laravel::abort!(404);
        };
        Ok(laravel::storage::response(&path)?.into_response())
    }
}

pub mod assistant_links {
    use super::*;

    #[derive(Clone, Serialize, Deserialize)]
    struct PendingLink {
        user_id: Uuid,
        channel: String,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct LinkRequest {
        #[validate(required, max_length(16))]
        channel: String,
    }

    #[derive(Deserialize)]
    pub struct ChannelParams {
        channel: String,
    }

    pub async fn new_link_code(user_id: Uuid, channel: &str) -> laravel::Result<String> {
        const LETTERS: &[u8] = b"ABCDEFGHJKLMNPQRSTUVWXYZ23456789";
        let code: String = factors::random_bytes(6)
            .into_iter()
            .map(|byte| LETTERS[(byte as usize) % LETTERS.len()] as char)
            .collect();
        cache::put(
            &format!("assistant:link:{code}"),
            PendingLink {
                user_id,
                channel: channel.to_owned(),
            },
            LINK_MINUTES.minutes(),
        )
        .await?;
        Ok(code)
    }

    pub async fn redeem_link_code(code: &str, channel: &str) -> laravel::Result<Option<Uuid>> {
        let key = format!("assistant:link:{}", code.trim().to_ascii_uppercase());
        let Some(link) = cache::get::<PendingLink>(&key).await? else {
            return Ok(None);
        };
        if link.channel != channel {
            return Ok(None);
        }
        cache::forget(&key).await?;
        Ok(Some(link.user_id))
    }

    pub async fn store(
        Authenticated(user): Authenticated<User>,
        Valid(form): Valid<LinkRequest>,
    ) -> laravel::Result<Json<serde_json::Value>> {
        let channel = form.channel.as_str();
        if channel != "telegram" && channel != "whatsapp" {
            invalid!(channel => "Choose Telegram or WhatsApp.");
        }
        let reach = laravel::config().section::<crate::config::services::Reach>().clone();
        let bot = reach.telegram_bot.as_deref().unwrap_or("");
        let number = reach.whatsapp_number.as_deref().unwrap_or("");
        if (channel == "telegram" && bot.is_empty()) || (channel == "whatsapp" && number.is_empty()) {
            invalid!(channel => "This server has no assistant number for that app yet.");
        }

        let code = new_link_code(user.id, channel).await?;
        if channel == "telegram" {
            let handle = bot.trim_start_matches('@');
            return Ok(Json(serde_json::json!({
                "code": code,
                "url": format!("https://t.me/{handle}?start=LINK-{code}"),
            })));
        }

        let clean = number.trim_start_matches('+');
        let text: String = form_urlencoded::byte_serialize(format!("LINK {code}").as_bytes()).collect();
        Ok(Json(serde_json::json!({
            "code": code,
            "url": format!("https://wa.me/{clean}?text={text}"),
            "number": number,
        })))
    }

    pub async fn destroy(
        Authenticated(mut user): Authenticated<User>,
        Params(params): Params<ChannelParams>,
    ) -> laravel::Result<Redirect> {
        match params.channel.as_str() {
            "telegram" => {
                update!(user {
                    telegram_chat: None::<String>,
                })
                .await?;
            }
            "whatsapp" => {
                update!(user {
                    whatsapp_phone: None::<String>,
                })
                .await?;
            }
            _ => laravel::abort!(404),
        }
        inertia::flash("toast", "Unlinked.")?;
        Ok(Redirect::back())
    }
}
