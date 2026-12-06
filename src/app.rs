use laravel::config::mail::MailerConfig;
use laravel::foundation::ApplicationBuilder;
use laravel::validation::PasswordRule;
use laravel::{Application, inertia, model};

use crate::http::middleware::HandleInertiaRequests;
use crate::models::User;
use crate::reach::{MailMode, ReachMail};
use crate::routes;

laravel::db::migrations!(fn migrations = "database/migrations");

pub fn configure() -> ApplicationBuilder {
    Application::configure()
        .with_migrations(migrations())
        .with_schema(laravel::db::schema!("database/schema"))
        .with_config(|config, env| {
            let mail = &mut config.mail;
            mail.add_mailer("reach", MailerConfig::custom("reach").settings(MailMode::default()));
            mail.add_mailer(
                "reach_secure",
                MailerConfig::custom("reach").settings(MailMode {
                    sensitive: true,
                    immediate: false,
                }),
            );
            mail.add_mailer(
                "reach_signin",
                MailerConfig::custom("reach").settings(MailMode {
                    sensitive: true,
                    immediate: true,
                }),
            );

            if mail.default == "reach" {
                let fallback: Option<String> = env.get("MAIL_SIGNIN_FALLBACK");
                let signin: Vec<String> = ["reach_signin".to_owned()]
                    .into_iter()
                    .chain(fallback.filter(|mailer| !mailer.trim().is_empty()))
                    .collect();
                mail.add_mailer("secure", MailerConfig::failover(["reach_secure"]));
                mail.add_mailer("signin", MailerConfig::failover(signin));
            } else {
                let default = mail.default.clone();
                mail.add_mailer("secure", MailerConfig::failover([default.clone()]));
                mail.add_mailer("signin", MailerConfig::failover([default]));
            }
        })
        .with_services(|app| {
            app.instance(PasswordRule::min(10));
            app.mail().extend("reach", async |_app, definition| {
                Ok(ReachMail {
                    mode: *definition.settings::<MailMode>()?,
                })
            });
        })
        .with_auth(|auth, _| {
            auth.session::<model::Users<User>>();
        })
        .with_errors(|errors, _| {
            errors.report_all(crate::telegram::report_failure);
        })
        .with_routing(|routing, _| {
            routing
                .web(routes::web::routes)
                .api(routes::api::routes)
                .channels(routes::channels::routes)
                .health("/up");
        })
        .with_middleware(|middleware, config| {
            let proxies = config.section::<crate::config::services::Proxies>().trusted.clone();

            if !proxies.is_empty() {
                middleware.trust_proxies(proxies);
            }

            middleware.web(|web| {
                web.append(inertia::middleware(HandleInertiaRequests));
            });
        })
}

pub fn create() -> Application {
    configure().create()
}
