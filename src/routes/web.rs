use laravel::auth::{Authenticate, RedirectIfAuthenticated};
use laravel::prelude::*;

use crate::http::handlers::{auth, dashboard, workspaces};
use crate::tenancy::resolve_workspace;

pub fn routes(route: &mut Router) {
    route.get("/", async || Redirect::to("/workspaces"));

    route.middleware(RedirectIfAuthenticated).group(|route| {
        route.get("/login", auth::show_login);
        route.post("/login", auth::login);
        route.get("/register", auth::show_register);
        route.post("/register", auth::register);
    });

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

    route.get("/settings", workspaces::settings::show);
    route.put("/settings", workspaces::settings::update);
    route.put("/members/{member}", workspaces::members::update);
    route.delete("/members/{member}", workspaces::members::destroy);
    route.post("/invitations", workspaces::invitations::store);
    route.delete("/invitations/{invitation}", workspaces::invitations::destroy);
}
