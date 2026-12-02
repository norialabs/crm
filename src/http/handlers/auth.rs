use laravel::auth::{Auth, Passwords};
use laravel::hash::Password;
use laravel::inertia::{self, Inertia, Page, props};
use laravel::model::create;
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use laravel::validation::ValidRequest;

use crate::actions;
use crate::http::handlers::workspaces;
use crate::models::User;
use crate::notifications;

#[laravel::input]
#[validate(anyone)]
pub struct Login {
    #[transform(lowercase)]
    #[validate(required, email)]
    email: String,
    #[validate(required)]
    password: Password,
    #[serde(default)]
    remember: bool,
}

#[laravel::input]
#[validate(anyone)]
pub struct Register {
    #[validate(required, max_length(128))]
    name: String,
    #[transform(lowercase)]
    #[validate(required, email, max_length(256), unique(User::email))]
    email: String,
    #[validate(required, password, confirmed)]
    password: Password,
    #[validate(required, max_length(128), label = "workspace name")]
    workspace: String,
    #[transform(uppercase)]
    #[validate(required, regex(r"\A[A-Z]{3}\z"))]
    currency: String,
}

#[laravel::auth::page(login)]
pub async fn show_login() -> Page {
    inertia::render("auth/Login", ())
}

pub async fn login(auth: Auth<User>, login: ValidRequest<Login>) -> laravel::Result<Redirect> {
    let limit = Limit::per_minute(5);
    let key = format!("login:{}|{}", login.email, login.request().ip());

    rate_limit::check(&key, limit).await??;

    if let Err(error) = auth
        .attempt(&login.email, &login.password)
        .remember(login.remember)
        .await
    {
        rate_limit::hit(&key, limit).await?;
        return Err(error);
    }

    rate_limit::clear(&key).await?;

    Ok(Redirect::intended(workspaces::index, ()))
}

pub async fn show_register() -> Page {
    inertia::render("auth/Register", props! { currency => "KES" })
}

pub async fn register(auth: Auth<User>, Valid(form): Valid<Register>) -> laravel::Result<Redirect> {
    let user = create!(User {
        name: &form.name,
        email: &form.email,
        password: &form.password
    })
    .await?;

    let workspace = actions::workspaces::create(&user, &form.workspace, &form.currency).await?;

    notifications::settle(notifications::welcome(&user, &workspace).await);

    auth.login(&user).await?;

    Ok(Redirect::to(format!("/w/{}", workspace.slug)))
}

pub async fn logout(auth: Auth<User>, inertia: Inertia) -> laravel::Result<Redirect> {
    auth.logout().await?;

    inertia.clear_history();

    Ok(redirect!(show_login))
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

        notifications::settle(notifications::password_changed(&user).await);

        auth.login(&user).await?;
        inertia::flash("toast", "Password changed. Every other device has been signed out.")?;

        Ok(redirect!(workspaces::index))
    }
}
