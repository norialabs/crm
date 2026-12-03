use laravel::auth::{Authenticate, RedirectIfAuthenticated};
use laravel::http::middleware::{LimitBody, Timeout};
use laravel::prelude::*;

use crate::http::handlers::{
    accounts, activities, auth, dashboard, deals, mail_previews, partners, pipelines, products, transfer, workspaces,
};
use crate::tenancy::resolve_workspace;

pub fn routes(route: &mut Router) {
    route.get("/", async || Redirect::to("/workspaces"));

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
    });

    route.get("/dev/mail", mail_previews::index);
    route.get("/dev/mail/{name}", mail_previews::show);

    route.get("/auth/{provider}/redirect", auth::social::redirect);
    route.get("/auth/{provider}/callback", auth::social::callback);

    route.get("/invitations/{token}", workspaces::invitations::show);
    route.post("/invitations/{token}", workspaces::invitations::accept);

    route.middleware(Authenticate).group(|route| {
        route.post("/logout", auth::logout);
        route.get("/workspaces", workspaces::index);
        route.post("/workspaces", workspaces::store);

        route
            .prefix("/w/{workspace:slug}")
            .middleware(resolve_workspace)
            .group(workspace_routes);
    });

    route.fallback(async || laravel::abort(404));
}

fn workspace_routes(route: &mut Router) {
    route.get("/", dashboard::show);

    route.get("/deals", deals::index);
    route.get("/deals/export", deals::export);
    route.post("/deals", deals::store);
    route.get("/deals/{deal}", deals::show);
    route.put("/deals/{deal}", deals::update);
    route.delete("/deals/{deal}", deals::destroy);
    route.put("/deals/{deal}/stage", deals::stage::update);
    route.post("/deals/{deal}/outcome", deals::outcome::store);
    route.delete("/deals/{deal}/outcome", deals::outcome::destroy);
    route.post("/deals/{deal}/products", deals::products::store);
    route.put("/deals/{deal}/products/{line}", deals::products::update);
    route.delete("/deals/{deal}/products/{line}", deals::products::destroy);

    route.get("/organizations", accounts::organizations::index);
    route.get("/organizations/export", accounts::organizations::export);
    route.post("/organizations", accounts::organizations::store);
    route.get("/organizations/{organization}", accounts::organizations::show);
    route.put("/organizations/{organization}", accounts::organizations::update);
    route.delete("/organizations/{organization}", accounts::organizations::destroy);

    route.get("/contacts", accounts::contacts::index);
    route.get("/contacts/export", accounts::contacts::export);
    route.post("/contacts", accounts::contacts::store);
    route.get("/contacts/{contact}", accounts::contacts::show);
    route.put("/contacts/{contact}", accounts::contacts::update);
    route.delete("/contacts/{contact}", accounts::contacts::destroy);

    route.get("/partners", partners::index);
    route.get("/partners/export", partners::export);
    route.post("/partners", partners::store);
    route.get("/partners/{partner}", partners::show);
    route.put("/partners/{partner}", partners::update);
    route.delete("/partners/{partner}", partners::destroy);
    route.post("/partners/{partner}/products", partners::products::store);
    route.put(
        "/partners/{partner}/products/{authorisation}",
        partners::products::update,
    );
    route.delete(
        "/partners/{partner}/products/{authorisation}",
        partners::products::destroy,
    );

    route.get("/commissions", partners::commissions::index);
    route.get("/commissions/export", partners::commissions::export);
    route.put("/commissions/{commission}", partners::commissions::update);

    route.get("/products", products::index);
    route.get("/products/export", products::export);
    route.post("/products", products::store);
    route.put("/products/{product}", products::update);
    route.delete("/products/{product}", products::destroy);

    route.get("/activities", activities::index);
    route.get("/activities/export", activities::export);
    route.post("/activities", activities::store);
    route.put("/activities/{activity}", activities::update);
    route.delete("/activities/{activity}", activities::destroy);
    route.post("/activities/{activity}/completion", activities::completion::store);
    route.delete("/activities/{activity}/completion", activities::completion::destroy);

    route.get("/account", auth::account::show);
    route.put("/account", auth::account::update);
    route.put("/account/password", auth::account::set_password);
    route.delete("/account/password", auth::account::remove_password);
    route.delete("/account/identities/{identity}", auth::account::unlink);

    route.get("/settings", workspaces::settings::show);
    route.put("/settings", workspaces::settings::update);
    route.post("/telegram-test", workspaces::telegram_test::store);
    route.put("/members/{member}", workspaces::members::update);
    route.delete("/members/{member}", workspaces::members::destroy);
    route.post("/invitations", workspaces::invitations::store);
    route.delete("/invitations/{invitation}", workspaces::invitations::destroy);

    route.get("/settings/pipelines", pipelines::index);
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
