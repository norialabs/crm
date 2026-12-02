use laravel::inertia::{self, Page};

use crate::tenancy::Tenant;

pub async fn show(_tenant: Tenant) -> laravel::Result<Page> {
    Ok(inertia::render("Dashboard", ()))
}
