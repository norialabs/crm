use laravel::auth::{Auth, Passwords};
use laravel::cache;
use laravel::hash::Password;
use laravel::inertia::{self, Inertia, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use laravel::str;
use laravel::validation::{ValidRequest, invalid};
use serde::{Deserialize, Serialize};

use crate::actions;
use crate::http::handlers::workspaces;
use crate::models::{User, UserIdentity};
use crate::notifications;

const SIGN_IN_PROVIDERS: &[(&str, &str)] = &[("google", "Google")];
const CODE_MINUTES: i64 = 10;
const PENDING_SIGN_UP: &str = "pending_sign_up";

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

pub async fn login(auth: Auth<User>, login: ValidRequest<Login>) -> laravel::Result<Redirect> {
    let limit = Limit::per_minute(5);
    let key = format!("login:{}|{}", login.email, login.request().ip());

    rate_limit::check(&key, limit).await??;

    if let Err(error) = auth.attempt(&login.email, &login.password).remember(true).await {
        rate_limit::hit(&key, limit).await?;
        return Err(error);
    }

    rate_limit::clear(&key).await?;

    Ok(Redirect::intended(workspaces::index, ()))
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

    Ok(Redirect::to(format!("/w/{}", workspace.slug)))
}

pub async fn logout(auth: Auth<User>, inertia: Inertia) -> laravel::Result<Redirect> {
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
    auth.login(&user).remember(true).await?;

    Ok(Redirect::intended(workspaces::index, ()))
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
            auth.login(&user).remember(true).await?;

            return Ok(Redirect::intended(workspaces::index, ()));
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

    pub async fn show(tenant: Tenant, Authenticated(user): Authenticated<User>) -> laravel::Result<Page> {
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

        Ok(inertia::render(
            "account/Show",
            props! {
                account => serde_json::json!({ "name": user.name, "email": user.email }),
                has_password => user.password.is_some(),
                identities,
                providers => sign_in_providers(),
                path => tenant.path("/account"),
            },
        ))
    }

    pub async fn update(
        Authenticated(mut user): Authenticated<User>,
        Valid(form): Valid<Profile>,
    ) -> laravel::Result<Redirect> {
        update!(user { name: &form.name }).await?;

        inertia::flash("toast", "Profile saved.")?;

        Ok(Redirect::back())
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
