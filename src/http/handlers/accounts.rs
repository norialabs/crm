use laravel::db::Builder;
use laravel::http::Download;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;

use crate::http::handlers::lookups;
use crate::http::handlers::transfer::{self as transfer_handlers, ExportQuery};
use crate::models::{Activity, Contact, Deal, Membership, Organization, Partner, TransferKind};
use crate::tenancy::Tenant;
use crate::transfer::{self, Exporter};

#[laravel::query]
#[derive(serde::Serialize)]
pub struct AccountFilters {
    #[validate(max_length(128))]
    q: Option<String>,
    owner: Option<Uuid>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
}

pub async fn ensure_member(tenant: &Tenant, user_id: Option<Uuid>, field: &str) -> laravel::Result<()> {
    let Some(user_id) = user_id else {
        return Ok(());
    };

    let seated = Membership::query()
        .filter(Membership::workspace_id.eq(tenant.workspace_id) & Membership::user_id.eq(user_id))
        .filter(Membership::is_live())
        .exists()
        .await?;

    if !seated {
        invalid!(field.to_owned() => "Pick someone in this workspace.");
    }

    Ok(())
}

pub async fn ensure_organization(tenant: &Tenant, id: Option<Uuid>) -> laravel::Result<()> {
    let Some(id) = id else {
        return Ok(());
    };

    let found = Organization::query()
        .filter(Organization::workspace_id.eq(tenant.workspace_id) & Organization::id.eq(id))
        .filter(Organization::is_live())
        .exists()
        .await?;

    if !found {
        invalid!(organization_id => "Pick an organization in this workspace.");
    }

    Ok(())
}

pub async fn ensure_partner(tenant: &Tenant, id: Option<Uuid>) -> laravel::Result<()> {
    let Some(id) = id else {
        return Ok(());
    };

    let found = Partner::query()
        .filter(Partner::workspace_id.eq(tenant.workspace_id) & Partner::id.eq(id) & Partner::is_live())
        .exists()
        .await?;

    if !found {
        invalid!(partner_id => "Pick a partner in this workspace.");
    }

    Ok(())
}

pub mod organizations {
    use super::*;

    #[derive(serde::Deserialize)]
    pub struct OrganizationParams {
        organization: Uuid,
    }

    #[laravel::input(fills = Organization)]
    #[validate(authenticated)]
    pub struct OrganizationForm {
        #[validate(required, max_length(256))]
        name: String,
        #[validate(url, max_length(256))]
        website: Option<String>,
        #[transform(lowercase)]
        #[validate(email, max_length(256))]
        email: Option<String>,
        #[validate(max_length(16), regex(r"\A\+?[0-9 ]{6,16}\z"))]
        phone: Option<String>,
        #[validate(max_length(128))]
        city: Option<String>,
        #[transform(uppercase)]
        #[validate(regex(r"\A[A-Z]{2}\z"))]
        country: Option<String>,
        owner_id: Option<Uuid>,
        #[validate(max_length(10000))]
        notes: Option<String>,
    }

    pub fn listing(tenant: &Tenant, filters: &AccountFilters) -> Builder<Organization> {
        Organization::query()
            .filter(Organization::workspace_id.eq(tenant.workspace_id) & Organization::is_live())
            .filter(filters.q.as_ref().map(|q| {
                Organization::name.contains(q) | Organization::city.contains(q) | Organization::email.contains(q)
            }))
            .filter(filters.owner.map(|owner| Organization::owner_id.eq(owner)))
            .order_by(Organization::name)
            .order_by(Organization::id)
    }

    pub async fn export(
        tenant: Tenant,
        Query(filters): Query<AccountFilters>,
        Query(export): Query<ExportQuery>,
    ) -> laravel::Result<Download> {
        let records = tenant
            .scope(async || {
                listing(&tenant, &filters)
                    .with(Organization::owner)
                    .limit(transfer::MAX_EXPORT_ROWS)
                    .get()
                    .await
            })
            .await?;

        transfer_handlers::download(
            &tenant,
            TransferKind::Organizations,
            export.format,
            Exporter::new(&tenant).organizations(records),
        )
    }

    pub async fn index(tenant: Tenant, Query(filters): Query<AccountFilters>) -> laravel::Result<Page> {
        let (organizations, members) = tenant
            .scope(async || {
                let organizations = listing(&tenant, &filters)
                    .with(Organization::owner)
                    .paginate(50)
                    .await?
                    .appends(&filters);

                Ok((organizations, lookups::members(&tenant).await?))
            })
            .await?;

        Ok(inertia::render(
            "organizations/Index",
            props! { organizations, members, filters },
        ))
    }

    pub async fn show(tenant: Tenant, Params(params): Params<OrganizationParams>) -> laravel::Result<Page> {
        let workspace_id = tenant.workspace_id;

        let (organization, contacts, deals, activities, lookups) = tenant
            .scope(async || {
                let mut organization = find(&tenant, params.organization).await?;
                organization.load(Organization::owner).await?;

                let contacts = Contact::query()
                    .filter(Contact::workspace_id.eq(workspace_id) & Contact::organization_id.eq(organization.id))
                    .filter(Contact::is_live())
                    .order_by(Contact::first_name)
                    .order_by(Contact::id)
                    .get()
                    .await?;

                let deals = Deal::query()
                    .with((Deal::pipeline_stage, Deal::owner))
                    .filter(Deal::workspace_id.eq(workspace_id) & Deal::organization_id.eq(organization.id))
                    .filter(Deal::is_live())
                    .order_by(Deal::created_at.desc())
                    .order_by(Deal::id.desc())
                    .get()
                    .await?;

                let deal_ids: Vec<Uuid> = deals.iter().map(|deal| deal.id).collect();

                let activities = Activity::query()
                    .with((Activity::creator, Activity::assignee, Activity::deal))
                    .filter(Activity::workspace_id.eq(workspace_id) & Activity::is_live())
                    .filter(Activity::organization_id.eq(organization.id) | Activity::deal_id.is_in(deal_ids))
                    .order_by(Activity::created_at.desc())
                    .order_by(Activity::id.desc())
                    .limit(100)
                    .get()
                    .await?;

                Ok((organization, contacts, deals, activities, lookups::load(&tenant).await?))
            })
            .await?;

        Ok(inertia::render(
            "organizations/Show",
            props! { organization, contacts, deals, activities, lookups },
        ))
    }

    pub async fn store(tenant: Tenant, Valid(form): Valid<OrganizationForm>) -> laravel::Result<Redirect> {
        let organization = tenant
            .scope(async || {
                ensure_member(&tenant, form.owner_id, "owner_id").await?;

                create!(Organization {
                    workspace_id: tenant.workspace_id,
                    ..&form
                })
                .await
            })
            .await?;

        inertia::flash("toast", format!("{} added.", organization.name))?;

        Ok(Redirect::to(
            tenant.path(&format!("/organizations/{}", organization.id)),
        ))
    }

    pub async fn update(
        tenant: Tenant,
        Params(params): Params<OrganizationParams>,
        Valid(form): Valid<OrganizationForm>,
    ) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                ensure_member(&tenant, form.owner_id, "owner_id").await?;

                let mut organization = find(&tenant, params.organization).await?;

                update!(organization { ..&form }).await
            })
            .await?;

        inertia::flash("toast", "Organization saved.")?;

        Ok(Redirect::back())
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<OrganizationParams>) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                let mut organization = find(&tenant, params.organization).await?;

                let open = Deal::query()
                    .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::organization_id.eq(organization.id))
                    .filter(Deal::is_open())
                    .count()
                    .await?;

                if open > 0 {
                    invalid!(organization => format!("Close or move its {open} open deals first."));
                }

                update!(organization {
                    deleted_at: laravel::now()
                })
                .await
            })
            .await?;

        inertia::flash("toast", "Organization deleted.")?;

        Ok(Redirect::to(tenant.path("/organizations")))
    }

    async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Organization> {
        Organization::query()
            .filter(Organization::workspace_id.eq(tenant.workspace_id) & Organization::id.eq(id))
            .filter(Organization::is_live())
            .first_or_fail()
            .await
    }
}

pub mod contacts {
    use super::*;

    #[derive(serde::Deserialize)]
    pub struct ContactParams {
        contact: Uuid,
    }

    #[laravel::input(fills = Contact)]
    #[validate(authenticated)]
    pub struct ContactForm {
        #[validate(required, max_length(128))]
        first_name: String,
        #[validate(max_length(128))]
        last_name: Option<String>,
        #[validate(max_length(128))]
        job_title: Option<String>,
        #[transform(lowercase)]
        #[validate(email, max_length(256))]
        email: Option<String>,
        #[validate(max_length(16), regex(r"\A\+?[0-9 ]{6,16}\z"))]
        phone: Option<String>,
        organization_id: Option<Uuid>,
        partner_id: Option<Uuid>,
        owner_id: Option<Uuid>,
        #[validate(max_length(10000))]
        notes: Option<String>,
    }

    pub fn listing(tenant: &Tenant, filters: &AccountFilters) -> Builder<Contact> {
        Contact::query()
            .filter(Contact::workspace_id.eq(tenant.workspace_id) & Contact::is_live())
            .filter(filters.q.as_ref().map(|q| {
                Contact::first_name.contains(q)
                    | Contact::last_name.contains(q)
                    | Contact::email.contains(q)
                    | Contact::phone.contains(q)
            }))
            .filter(filters.owner.map(|owner| Contact::owner_id.eq(owner)))
            .order_by(Contact::first_name)
            .order_by(Contact::id)
    }

    pub async fn export(
        tenant: Tenant,
        Query(filters): Query<AccountFilters>,
        Query(export): Query<ExportQuery>,
    ) -> laravel::Result<Download> {
        let records = tenant
            .scope(async || {
                listing(&tenant, &filters)
                    .with((Contact::organization, Contact::partner, Contact::owner))
                    .limit(transfer::MAX_EXPORT_ROWS)
                    .get()
                    .await
            })
            .await?;

        transfer_handlers::download(
            &tenant,
            TransferKind::Contacts,
            export.format,
            Exporter::new(&tenant).contacts(records),
        )
    }

    pub async fn index(tenant: Tenant, Query(filters): Query<AccountFilters>) -> laravel::Result<Page> {
        let (contacts, lookups) = tenant
            .scope(async || {
                let contacts = listing(&tenant, &filters)
                    .with((Contact::organization, Contact::partner, Contact::owner))
                    .paginate(50)
                    .await?
                    .appends(&filters);

                Ok((contacts, lookups::load(&tenant).await?))
            })
            .await?;

        Ok(inertia::render("contacts/Index", props! { contacts, lookups, filters }))
    }

    pub async fn show(tenant: Tenant, Params(params): Params<ContactParams>) -> laravel::Result<Page> {
        let workspace_id = tenant.workspace_id;

        let (contact, deals, activities, lookups) = tenant
            .scope(async || {
                let mut contact = find(&tenant, params.contact).await?;
                contact
                    .load((Contact::organization, Contact::partner, Contact::owner))
                    .await?;

                let deals = Deal::query()
                    .with((Deal::pipeline_stage, Deal::owner, Deal::organization))
                    .filter(Deal::workspace_id.eq(workspace_id) & Deal::contact_id.eq(contact.id) & Deal::is_live())
                    .order_by(Deal::created_at.desc())
                    .order_by(Deal::id.desc())
                    .get()
                    .await?;

                let activities = Activity::query()
                    .with((Activity::creator, Activity::assignee, Activity::deal))
                    .filter(Activity::workspace_id.eq(workspace_id) & Activity::is_live())
                    .filter(Activity::contact_id.eq(contact.id))
                    .order_by(Activity::created_at.desc())
                    .order_by(Activity::id.desc())
                    .limit(100)
                    .get()
                    .await?;

                Ok((contact, deals, activities, lookups::load(&tenant).await?))
            })
            .await?;

        Ok(inertia::render(
            "contacts/Show",
            props! { contact, deals, activities, lookups },
        ))
    }

    pub async fn store(tenant: Tenant, Valid(form): Valid<ContactForm>) -> laravel::Result<Redirect> {
        let contact = tenant
            .scope(async || {
                ensure_references(&tenant, &form).await?;

                create!(Contact {
                    workspace_id: tenant.workspace_id,
                    ..&form
                })
                .await
            })
            .await?;

        inertia::flash("toast", format!("{} added.", contact.full_name()))?;

        Ok(Redirect::back())
    }

    pub async fn update(
        tenant: Tenant,
        Params(params): Params<ContactParams>,
        Valid(form): Valid<ContactForm>,
    ) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                ensure_references(&tenant, &form).await?;

                let mut contact = find(&tenant, params.contact).await?;

                update!(contact { ..&form }).await
            })
            .await?;

        inertia::flash("toast", "Contact saved.")?;

        Ok(Redirect::back())
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<ContactParams>) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                let mut contact = find(&tenant, params.contact).await?;

                let open = Deal::query()
                    .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::contact_id.eq(contact.id))
                    .filter(Deal::is_open())
                    .count()
                    .await?;

                if open > 0 {
                    invalid!(contact => format!("They are the contact on {open} open deals. Change those first."));
                }

                update!(contact {
                    deleted_at: laravel::now()
                })
                .await
            })
            .await?;

        inertia::flash("toast", "Contact deleted.")?;

        Ok(Redirect::to(tenant.path("/contacts")))
    }

    async fn ensure_references(tenant: &Tenant, form: &ContactForm) -> laravel::Result<()> {
        ensure_member(tenant, form.owner_id, "owner_id").await?;
        ensure_organization(tenant, form.organization_id).await?;
        ensure_partner(tenant, form.partner_id).await
    }

    async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Contact> {
        Contact::query()
            .filter(Contact::workspace_id.eq(tenant.workspace_id) & Contact::id.eq(id) & Contact::is_live())
            .first_or_fail()
            .await
    }
}
