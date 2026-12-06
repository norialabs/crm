use laravel::auth::{Authenticate, RedirectIfAuthenticated};
use laravel::http::middleware::{LimitBody, LimitUploads, PreventRequestForgery, Timeout};
use laravel::prelude::*;

use crate::http::handlers::{
    access, accounts, activities, agents, assistant, auth, automations, bookings, dashboard, deals, exchange_rates,
    forecast, forms, mail_previews, mcp, message_templates, message_tracking, messages, notifications, objects,
    partners, pipelines, platform, portal, privacy, products, prospects, quotes, records, reports, transfer,
    workspaces,
};
use crate::http::middleware::api_auth;
use crate::tenancy::{require_partners, resolve_current_workspace};

pub fn routes(route: &mut Router) {
    route.middleware(RedirectIfAuthenticated).group(|route| {
        route.get("/login", auth::show_login);
        route.post("/login", auth::login);
        route.post("/login/code", auth::codes::send);
        route.get("/login/code", auth::codes::show);
        route.post("/login/code/verify", auth::codes::verify);
        route.get("/register", auth::show_register);
        route.post("/register", auth::register);
        route.get("/forgot-password", auth::passwords::show_forgot);
        route.post("/forgot-password", auth::passwords::send_link);
        route.get("/reset-password/{token}", auth::passwords::show_reset);
        route.post("/reset-password", auth::passwords::reset);
        route.get("/login/two-factor", auth::two_factor::show_challenge);
        route.post("/login/two-factor", auth::two_factor::verify_challenge);
        route.post("/login/two-factor/email", auth::two_factor::send_factor_code);
        route.post("/login/passkey/options", auth::passkeys::options);
        route.post("/login/passkey", auth::passkeys::sign_in);
    });

    route.get("/dev/mail", mail_previews::index);
    route.get("/dev/mail/{name}", mail_previews::show);

    route.get("/auth/{provider}/redirect", auth::social::redirect);
    route.get("/auth/{provider}/callback", auth::social::callback);

    route.get("/p/{workspace}/login", portal::show_login);
    route.post("/p/{workspace}/login", portal::send_code);
    route.get("/p/{workspace}/login/code", portal::show_code);
    route.post("/p/{workspace}/login/code", portal::verify_code);
    route.post("/p/{workspace}/logout", portal::logout);
    route
        .prefix("/p/{workspace}")
        .middleware(portal::resolve)
        .group(|route| {
            route.get("/", portal::home);
            route.get("/statement", portal::statement);
            route.post("/registrations", portal::register);
        });

    route.get("/logos/{workspace}", workspaces::settings::logo);
    route
        .post("/hooks/calcom/{workspace}/{connection}", bookings::receive)
        .middleware(LimitBody::megabytes(1))
        .without_middleware::<PreventRequestForgery>();
    route
        .post("/hooks/reach/{workspace}", messages::reach_events::receive)
        .middleware(LimitBody::megabytes(1))
        .without_middleware::<PreventRequestForgery>();
    route
        .post("/hooks/assistant", agents::assistant_hook)
        .middleware(LimitBody::megabytes(1))
        .without_middleware::<PreventRequestForgery>();
    route.get("/t/{workspace}/{token}/open.gif", message_tracking::open);
    route.get("/t/{workspace}/{token}/{signature}/{link}", message_tracking::click);
    route.get("/q/{token}", quotes::show_public);
    route.get("/q/{token}/pdf", quotes::download_public);
    route.post("/q/{token}", quotes::answer_public);
    route.get("/f/{token}", forms::show);
    route
        .post("/f/{token}", forms::submit)
        .without_middleware::<PreventRequestForgery>();
    route.get("/invitations/{invitation}", workspaces::invitations::show);
    route.post("/invitations/{invitation}", workspaces::invitations::accept);

    route.get("/.well-known/oauth-protected-resource", access::protected_resource);
    route.get("/.well-known/oauth-protected-resource/mcp", access::protected_resource);
    route.get("/.well-known/oauth-authorization-server", access::authorization_server);
    route
        .post("/oauth/register", access::register)
        .without_middleware::<PreventRequestForgery>();
    route
        .post("/oauth/token", access::issue_oauth_token)
        .without_middleware::<PreventRequestForgery>();
    route.get("/mcp", mcp::refuse);
    route
        .post("/mcp", mcp::handle)
        .middleware(api_auth::authenticate_mcp)
        .without_middleware::<PreventRequestForgery>();

    route.middleware(Authenticate).group(|route| {
        route.post("/logout", auth::logout);
        route.get("/mailboxes/callback", messages::connections::callback);
        route.middleware(platform::gate).group(|route| {
            route.get("/platform/workspaces", platform::workspaces);
            route.get("/platform/people", platform::people);
            route.post("/platform/workspaces/{workspace}/suspension", platform::suspend);
            route.delete("/platform/workspaces/{workspace}/suspension", platform::restore);
            route.post("/platform/workspaces/{workspace}/deletion", platform::schedule_deletion);
            route.delete("/platform/workspaces/{workspace}/deletion", platform::keep_deletion);
            route.post("/platform/workspaces/{workspace}/owners", platform::make_owner);
            route.put("/platform/people/{user}/role", platform::update_role);
        });
        route.get("/workspaces", workspaces::index);
        route.post("/workspaces", workspaces::store);
        route.post("/workspaces/{workspace}/switch", workspaces::switch);
        route.get("/workspaces/{workspace}/open", workspaces::open);
        route.post("/workspaces/{workspace}/keeping", workspaces::keep);
        route.get("/oauth/authorize", access::authorize);
        route.post("/oauth/authorize", access::consent);

        route.middleware(resolve_current_workspace).group(workspace_routes);
    });

    route.fallback(async || laravel::abort(404));
}

fn workspace_routes(route: &mut Router) {
    route.get("/", dashboard::show);
    route.get("/forecast", forecast::show);
    route.put("/quotas", forecast::update_quota);
    route.put("/deals/{deal}/forecast", forecast::update_category);

    route.get("/deals", deals::index);
    route.get("/deals/export", deals::export);
    route.post("/deals", deals::store);
    route.get("/deals/{deal}", deals::show);
    route.put("/deals/{deal}", deals::update);
    route.patch("/deals/{deal}", deals::patch);
    route.delete("/deals/{deal}", deals::destroy);
    route.put("/deals/{deal}/stage", deals::stage::update);
    route.post("/deals/{deal}/outcome", deals::outcome::store);
    route.delete("/deals/{deal}/outcome", deals::outcome::destroy);
    route.post("/deals/{deal}/products", deals::products::store);
    route.put("/deals/{deal}/products/{line}", deals::products::update);
    route.delete("/deals/{deal}/products/{line}", deals::products::destroy);

    route.prefix("/companies").group(company_routes);

    route.get("/contacts", accounts::contacts::index);
    route.get("/contacts/export", accounts::contacts::export);
    route.post("/contacts", accounts::contacts::store);
    route.get("/contacts/{contact}", accounts::contacts::show);
    route.post("/contacts/{contact}/consents", privacy::store_consent);
    route.get("/contacts/{contact}/personal-data", privacy::export);
    route.delete("/contacts/{contact}/personal-data", privacy::erase);
    route.put("/contacts/{contact}", accounts::contacts::update);
    route.delete("/contacts/{contact}", accounts::contacts::destroy);

    route.middleware(require_partners).group(|route| {
        route.get("/partners", partners::index);
        route.get("/partners/export", partners::export);
        route.post("/partners", partners::store);
        route.get("/partners/{partner}", partners::show);
        route.put("/partners/{partner}", partners::update);
        route.delete("/partners/{partner}", partners::destroy);
        route.post("/partners/{partner}/products", partners::products::store);
        route.put(
            "/partners/{partner}/products/{authorization}",
            partners::products::update,
        );
        route.delete(
            "/partners/{partner}/products/{authorization}",
            partners::products::destroy,
        );
        route.get("/commissions", partners::commissions::index);
        route.get("/commissions/export", partners::commissions::export);
        route.put("/commissions/{commission}", partners::commissions::update);
        route.post("/partners/{partner}/portal-users", portal::invite);
        route.delete("/portal-users/{portal_user}", portal::revoke);
        route.put("/registrations/{registration}", portal::decide);
    });

    route.get("/products", products::index);
    route.get("/products/export", products::export);
    route.post("/products", products::store);
    route.put("/products/{product}", products::update);
    route.delete("/products/{product}", products::destroy);

    route.get("/tasks", activities::index);
    route.get("/tasks/export", activities::export);
    route.post("/timeline", activities::store);
    route.post("/captures", activities::captures::store);
    route.post("/captures/voice", assistant::store_voice_note);
    route.put("/timeline/{activity}", activities::update);
    route.delete("/timeline/{activity}", activities::destroy);
    route.post("/timeline/{activity}/completion", activities::completion::store);
    route.delete("/timeline/{activity}/completion", activities::completion::destroy);

    route.get("/account", auth::account::show);
    route.put("/account", auth::account::update);
    route.delete("/account", auth::account::destroy);
    route.post("/account/avatar", auth::avatars::store);
    route.delete("/account/avatar", auth::avatars::destroy);
    route.get("/avatars/{user}", auth::avatars::show);
    route.put("/account/password", auth::account::set_password);
    route.delete("/account/password", auth::account::remove_password);
    route.delete("/account/identities/{identity}", auth::account::unlink);
    route.post("/account/two-factor", auth::two_factor::store);
    route.put("/account/two-factor", auth::two_factor::confirm);
    route.delete("/account/two-factor", auth::two_factor::destroy);
    route.post("/account/recovery-codes", auth::two_factor::store_recovery_codes);
    route.post("/account/passkeys/options", auth::passkeys::registration_options);
    route.post("/account/passkeys", auth::passkeys::store);
    route.delete("/account/passkeys/{passkey}", auth::passkeys::destroy);
    route.delete("/account/sessions", auth::sessions::destroy_others);
    route.delete("/account/sessions/{session}", auth::sessions::destroy);
    route.post("/account/assistant-links", auth::assistant_links::store);
    route.delete("/account/assistant-links/{channel}", auth::assistant_links::destroy);

    route.get("/settings/workspace", workspaces::settings::show);
    route.put("/settings/workspace", workspaces::settings::update);
    route.put("/privacy", privacy::update_settings);
    route.post("/settings/brand", workspaces::settings::update_brand);
    route.put("/features", workspaces::settings::update_features);
    route.put("/ai", assistant::update_settings);
    route.post("/setup/plan", assistant::store_plan);
    route.post("/setup", assistant::store_setup);
    route.get("/settings/knowledge", assistant::knowledge);
    route
        .post("/knowledge", assistant::store_knowledge)
        .middleware((LimitUploads::megabytes(52), LimitBody::megabytes(52)));
    route.put("/knowledge/{source}/refresh", assistant::schedule_knowledge);
    route.delete("/knowledge/{source}", assistant::destroy_knowledge);
    route.get("/settings/agents", agents::list_agents);
    route.post("/agents", agents::store_agent);
    route.put("/agents/{agent}", agents::update_agent);
    route.delete("/agents/{agent}", agents::destroy_agent);
    route.post("/agents/{agent}/runs", agents::store_run);
    route.get("/suggestions", agents::index);
    route.post("/ask", agents::ask);
    route.post("/agent-actions/{action}", agents::store_action);
    route.delete("/agent-actions/{action}", agents::destroy_action);
    route.post("/agent-actions/{action}/undo", agents::undo_action);
    route.post("/deals/{deal}/ai/health", assistant::assess_health);
    route.post("/records/{entity}/{record}/ai/summary", assistant::summarize);
    route.post("/records/{entity}/{record}/ai/fit", assistant::store_fit);
    route.post("/records/{entity}/{record}/ai/draft", assistant::draft);
    route.post("/records/{entity}/{record}/ai/notes", assistant::notes);
    route.post("/records/{entity}/{record}/ai/recording", assistant::store_recording);
    route.delete("/workspace", workspaces::settings::destroy);
    route.get("/settings/access", access::show);
    route.post("/tokens", access::store_token);
    route.delete("/tokens/{token}", access::destroy_token);
    route.post("/webhooks", access::store_webhook);
    route.put("/webhooks/{webhook}", access::update_webhook);
    route.delete("/webhooks/{webhook}", access::destroy_webhook);
    route.post("/webhook-deliveries/{delivery}/retry", access::retry_delivery);
    route.put("/visibility", access::update_visibility);
    route.put("/exchange-rates", exchange_rates::store);
    route.delete("/exchange-rates/{currency}", exchange_rates::destroy);
    route.post("/teams", access::store_team);
    route.put("/teams/{team}", access::update_team);
    route.delete("/teams/{team}", access::destroy_team);
    route.post("/telegram-test", workspaces::telegram_test::store);
    route.put("/members/{member}", workspaces::members::update);
    route.delete("/members/{member}", workspaces::members::destroy);
    route.post("/members/{member}/ownership", workspaces::members::hand_over);
    route.post("/invitations", workspaces::invitations::store);
    route.delete("/invitations/{invitation}", workspaces::invitations::destroy);

    route.get("/inbox", messages::inbox);
    route.get("/outreach", prospects::index);
    route.post("/outreach", prospects::store);
    route.put("/outreach/settings", prospects::settings);
    route.post("/outreach/places", prospects::search_places);
    route.post("/outreach/directory", prospects::directory);
    route.post("/outreach/imported", prospects::adopt);
    route.post("/outreach/searches", prospects::store_search);
    route.put("/outreach/searches/{search}", prospects::update_search);
    route.post("/outreach/searches/{search}/run", prospects::run_search_now);
    route.delete("/outreach/searches/{search}", prospects::destroy_search);
    route.post("/outreach/discoveries/{discovery}/accept", prospects::accept_found);
    route.delete("/outreach/discoveries/{discovery}", prospects::dismiss_found);
    route.post("/outreach/{outreach}/prepare", prospects::prepare);
    route.post("/outreach/{outreach}/sent", prospects::mark_sent);
    route.post("/outreach/{outreach}/reply", prospects::record_reply);
    route.delete("/outreach/{outreach}", prospects::dismiss);
    route.get("/automations", automations::index);
    route.post("/automations", automations::store);
    route.put("/automations/{automation}", automations::change);
    route.delete("/automations/{automation}", automations::destroy);
    route.post("/sequences", automations::store_sequence);
    route.put("/sequences/{sequence}", automations::change_sequence);
    route.delete("/sequences/{sequence}", automations::destroy_sequence);
    route.post("/sequences/{sequence}/enrollments", automations::enroll);
    route.delete("/enrollments/{enrollment}", automations::stop);
    route.post("/booking-connections", bookings::connect);
    route.delete("/booking-connections", bookings::disconnect);
    route.get("/booking-links", bookings::links);
    route.get("/settings/templates", message_templates::index);
    route.post("/message-templates", message_templates::store);
    route.put("/message-templates/{template}", message_templates::change);
    route.delete("/message-templates/{template}", message_templates::destroy);
    route.put("/messaging", messages::reach_events::update_settings);
    route.post("/records/{entity}/{record}/messages", messages::outbound::store);
    route.post(
        "/records/{entity}/{record}/messages/phone",
        messages::outbound::log_phone,
    );
    route.get("/mailboxes/{provider}/connect", messages::connections::connect);
    route.post("/mailboxes/{mailbox}/sync", messages::connections::sync);
    route.delete("/mailboxes/{mailbox}", messages::connections::disconnect);
    route.get("/search", records::search);
    route.get("/duplicates", records::show_duplicates);
    route.post("/merges", records::store_merge);
    route.post("/bulk", records::store_bulk);
    route.post("/views", records::store_view);
    route.delete("/views/{view}", records::destroy_view);
    route.put("/records/{entity}/{record}/fields", records::update_values);
    route.put("/records/{entity}/{record}/tags", records::update_tags);
    route.post("/records/{entity}/{record}/restoration", records::restore);
    route.get("/settings/deleted", records::show_trash);
    route
        .post("/records/{entity}/{record}/attachments", records::store_attachment)
        .middleware(LimitUploads::megabytes(26));
    route.get("/attachments/{attachment}", records::show_attachment);
    route.delete("/attachments/{attachment}", records::destroy_attachment);
    route.get("/settings/fields", records::show_fields);
    route.get("/settings/records", objects::types);
    route.post("/record-types", objects::store_type);
    route.put("/record-types/{type}", objects::update_type);
    route.delete("/record-types/{type}", objects::destroy_type);
    route.get("/records", objects::index);
    route.post("/records", objects::store);
    route.get("/records/{object}", objects::show);
    route.put("/records/{object}", objects::update);
    route.delete("/records/{object}", objects::destroy);
    route.get("/settings/forms", forms::index);
    route.post("/forms/plan", forms::plan);
    route.post("/forms", forms::store);
    route.put("/forms/{form}", forms::update);
    route.delete("/forms/{form}", forms::destroy);
    route.post("/fields", records::store_field);
    route.put("/fields/{field}", records::update_field);
    route.delete("/fields/{field}", records::destroy_field);
    route.post("/tags", records::store_tag);
    route.put("/tags/{tag}", records::update_tag);
    route.delete("/tags/{tag}", records::destroy_tag);

    route.post("/deals/{deal}/quotes", quotes::store);
    route.get("/quotes/{quote}", quotes::show);
    route.get("/quotes/{quote}/print", quotes::print);
    route.get("/quotes/{quote}/pdf", quotes::download);
    route.put("/quotes/{quote}", quotes::update);
    route.delete("/quotes/{quote}", quotes::destroy);
    route.post("/quotes/{quote}/lines", quotes::store_line);
    route.put("/quotes/{quote}/lines/{line}", quotes::update_line);
    route.delete("/quotes/{quote}/lines/{line}", quotes::destroy_line);
    route.post("/quotes/{quote}/sending", quotes::send);
    route.post("/quotes/{quote}/approval-request", quotes::request_approval);
    route.post("/quotes/{quote}/approval", quotes::approve);
    route.delete("/quotes/{quote}/approval-request", quotes::decline_approval);
    route.post("/quotes/{quote}/revision", quotes::revise);

    route.get("/notifications", notifications::index);
    route.get("/notifications/latest", notifications::recent);
    route.post("/notifications/reading", notifications::read_all);
    route.post("/notifications/{notification}/reading", notifications::read);
    route.delete("/notifications/{notification}/reading", notifications::unread);
    route.put("/notification-preferences", notifications::update_preference);
    route.put("/text-alerts", notifications::update_text_alerts);

    route.get("/reports", reports::index);
    route.post("/reports/plan", reports::plan);
    route.post("/reports", reports::store);
    route.post("/reports/preview", reports::preview);
    route.get("/reports/{report}", reports::show);
    route.put("/reports/{report}", reports::update);
    route.delete("/reports/{report}", reports::destroy);

    route.get("/settings/pipelines", pipelines::index);
    route.post("/close-reasons", pipelines::store_reason);
    route.post("/close-reasons/usual", pipelines::restore_usual_reasons);
    route.delete("/close-reasons/{reason}", pipelines::destroy_reason);
    route.get("/settings/imports", transfer::history::index);
    route.delete("/imports/{import}", transfer::history::undo);

    route.get("/import/{kind}", transfer::new);
    route.get("/import/{kind}/template", transfer::template);
    route.post("/import/{kind}", transfer::upload);
    route.get("/import/{kind}/{draft}", transfer::review);
    route
        .post("/import/{kind}/{draft}/check", transfer::check)
        .middleware(LimitBody::megabytes(10));
    route
        .post("/import/{kind}/{draft}", transfer::commit)
        .middleware((LimitBody::megabytes(10), Timeout::after(2.minutes())));
    route.post("/pipelines", pipelines::store);
    route.put("/pipelines/{pipeline}", pipelines::update);
    route.delete("/pipelines/{pipeline}", pipelines::destroy);
    route.post("/pipelines/{pipeline}/stages", pipelines::stages::store);
    route.put("/pipelines/{pipeline}/stage-order", pipelines::stages::reorder);
    route.put("/stages/{stage}", pipelines::stages::update);
    route.delete("/stages/{stage}", pipelines::stages::destroy);
}

fn company_routes(route: &mut Router) {
    route.get("/", accounts::companies::index);
    route.get("/export", accounts::companies::export);
    route.post("/", accounts::companies::store);
    route.get("/{company}", accounts::companies::show);
    route.put("/{company}", accounts::companies::update);
    route.delete("/{company}", accounts::companies::destroy);
    route.post("/{company}/website-check", prospects::check_website);
    route.post("/{company}/website-archive", prospects::archive_website);
    route.post("/{company}/website-archive/contact", prospects::save_archive_contact);
    route.post("/{company}/outreach-draft", prospects::draft);
    route.post("/{company}/enrichment", assistant::enrich);
}
