use laravel::db::{self, Builder};
use laravel::http::Download;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use laravel::validation::invalid;

use crate::http::handlers::lookups::{self, Sorting};
use crate::http::handlers::transfer::{self as transfer_handlers, ExportQuery};
use crate::http::handlers::{automations, privacy, records};
use crate::models::{Activity, Company, Contact, Deal, Entity, TransferKind};
use crate::tenancy::Tenant;
use crate::transfer::{self, Exporter};

pub use crate::http::handlers::lookups::{ensure_company, ensure_member, ensure_partner};

#[laravel::query]
#[derive(serde::Serialize)]
pub struct AccountFilters {
    #[validate(max_length(128))]
    q: Option<String>,
    owner: Option<Uuid>,
    tag: Option<Uuid>,
    field: Option<Uuid>,
    #[validate(max_length(128))]
    value: Option<String>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    hot: bool,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    no_deal: bool,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    sort: Option<String>,
    dir: Option<String>,
    per_page: Option<u64>,
}

impl AccountFilters {
    fn narrowed(&self, entity: Entity, workspace_id: Uuid) -> Vec<db::Condition> {
        records::narrowed(entity, workspace_id, self.tag, self.field, self.value.as_deref())
    }

    fn size(&self) -> u64 {
        lookups::page_size(self.per_page)
    }
}

const COMPANY_SORTING: Sorting = Sorting {
    table: "companies",
    columns: &[
        ("name", "lower(companies.name)"),
        ("city", "lower(companies.city)"),
        ("contact", "lower(coalesce(companies.email, companies.phone))"),
        (
            "owner",
            "(SELECT lower(u.name) FROM users u WHERE u.id = companies.owner_id)",
        ),
        ("score", "coalesce(companies.score, -1)"),
        ("updated", "companies.updated_at"),
        ("created", "companies.created_at"),
    ],
    fallback: "name",
    desc: false,
};

const CONTACT_SORTING: Sorting = Sorting {
    table: "contacts",
    columns: &[
        (
            "name",
            "lower(contacts.first_name || ' ' || coalesce(contacts.last_name, ''))",
        ),
        (
            "company",
            "(SELECT lower(o.name) FROM companies o WHERE o.workspace_id = contacts.workspace_id AND o.id = contacts.company_id)",
        ),
        ("email", "lower(contacts.email)"),
        ("phone", "contacts.phone"),
        (
            "owner",
            "(SELECT lower(u.name) FROM users u WHERE u.id = contacts.owner_id)",
        ),
        ("score", "coalesce(contacts.score, -1)"),
        ("updated", "contacts.updated_at"),
        ("created", "contacts.created_at"),
    ],
    fallback: "name",
    desc: false,
};

pub mod companies {
    use super::*;

    #[derive(serde::Deserialize)]
    pub struct CompanyParams {
        company: Uuid,
    }

    #[laravel::input(fills = Company)]
    #[validate(authenticated)]
    pub struct CompanyForm {
        #[validate(required, max_length(256))]
        pub name: String,
        #[validate(url, max_length(256))]
        pub website: Option<String>,
        #[transform(lowercase)]
        #[validate(email, max_length(256))]
        pub email: Option<String>,
        #[validate(max_length(16), regex(r"\A\+?[0-9 ]{6,16}\z"))]
        pub phone: Option<String>,
        #[validate(max_length(128))]
        pub city: Option<String>,
        #[transform(uppercase)]
        #[validate(regex(r"\A[A-Z]{2}\z"))]
        pub country: Option<String>,
        pub owner_id: Option<Uuid>,
        #[validate(max_length(10000))]
        pub notes: Option<String>,
    }

    pub fn listing(tenant: &Tenant, filters: &AccountFilters) -> Builder<Company> {
        Company::query()
            .filter(Company::workspace_id.eq(tenant.workspace_id) & Company::is_live())
            .filter(db::all(lookups::matching_every_word(
                filters.q.as_deref(),
                &[
                    "companies.name",
                    "companies.city",
                    "companies.email",
                    "companies.phone",
                    "companies.website",
                ],
            )))
            .filter(filters.owner.map(|owner| Company::owner_id.eq(owner)))
            .when(filters.hot, |query| query.filter(Company::score.ge(60)))
            .when(filters.no_deal, |query| {
                query.filter(db::raw!(
                    "NOT EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = companies.workspace_id
                        AND d.company_id = companies.id AND d.deleted_at IS NULL)"
                ))
            })
            .filter(db::all(filters.narrowed(Entity::Company, tenant.workspace_id)))
            .order_by(Company::name)
            .order_by(Company::id)
    }

    pub fn api_listing(tenant: &Tenant, q: Option<String>) -> Builder<Company> {
        let filters = AccountFilters {
            q,
            owner: None,
            tag: None,
            field: None,
            value: None,
            hot: false,
            no_deal: false,
            page: 1,
            sort: None,
            dir: None,
            per_page: None,
        };
        listing(tenant, &filters)
            .with(Company::owner)
            .order_by(Company::updated_at.desc())
            .order_by(Company::id.desc())
    }

    pub async fn export(
        tenant: Tenant,
        Query(filters): Query<AccountFilters>,
        Query(export): Query<ExportQuery>,
    ) -> laravel::Result<Download> {
        let records = tenant
            .scope(async || {
                listing(&tenant, &filters)
                    .with(Company::owner)
                    .limit(transfer::MAX_EXPORT_ROWS)
                    .get()
                    .await
            })
            .await?;

        transfer_handlers::download(
            &tenant,
            TransferKind::Companies,
            export.format,
            Exporter::new(&tenant).companies(records),
        )
    }

    pub async fn index(tenant: Tenant, Query(filters): Query<AccountFilters>) -> laravel::Result<Page> {
        let (companies, members, extras) = tenant
            .scope(async || {
                let query = listing(&tenant, &filters).with(Company::owner);
                let companies = COMPANY_SORTING
                    .apply(query, filters.sort.as_deref(), filters.dir.as_deref())
                    .paginate(filters.size())
                    .await?
                    .appends(&filters);
                let ids: Vec<Uuid> = companies.items().iter().map(|company| company.id).collect();
                let extras = records::load_list(&tenant, Entity::Company, &ids).await?;
                Ok((companies, lookups::members(&tenant).await?, extras))
            })
            .await?;

        Ok(inertia::render(
            "companies/Index",
            props! { companies, members, filters, extras },
        ))
    }

    pub async fn show(tenant: Tenant, Params(params): Params<CompanyParams>) -> laravel::Result<Page> {
        let workspace_id = tenant.workspace_id;

        let (company, extras, contacts, deals, activities, lookups) = tenant
            .scope(async || {
                let mut company = find(&tenant, params.company).await?;
                company.load(Company::owner).await?;

                let contacts = Contact::query()
                    .filter(Contact::workspace_id.eq(workspace_id) & Contact::company_id.eq(company.id))
                    .filter(Contact::is_live())
                    .order_by(Contact::first_name)
                    .order_by(Contact::id)
                    .get()
                    .await?;

                let deals = Deal::query()
                    .with((Deal::pipeline_stage, Deal::owner))
                    .filter(Deal::workspace_id.eq(workspace_id) & Deal::company_id.eq(company.id))
                    .filter(Deal::is_live())
                    .order_by(Deal::created_at.desc())
                    .order_by(Deal::id.desc())
                    .get()
                    .await?;

                let deal_ids: Vec<Uuid> = deals.iter().map(|deal| deal.id).collect();

                let activities = Activity::query()
                    .with((Activity::creator, Activity::assignee, Activity::deal))
                    .filter(Activity::workspace_id.eq(workspace_id) & Activity::is_live())
                    .filter(Activity::company_id.eq(company.id) | Activity::deal_id.is_in(deal_ids))
                    .order_by(Activity::created_at.desc())
                    .order_by(Activity::id.desc())
                    .limit(100)
                    .get()
                    .await?;

                let lookups = lookups::load(&tenant).await?;
                let extras = records::load(&tenant, Entity::Company, company.id).await?;
                Ok((company, extras, contacts, deals, activities, lookups))
            })
            .await?;

        Ok(inertia::render(
            "companies/Show",
            props! { company, extras, contacts, deals, activities, lookups },
        ))
    }

    pub async fn store(tenant: Tenant, Valid(form): Valid<CompanyForm>) -> laravel::Result<Redirect> {
        let company = create_company(&tenant, &form).await?;
        inertia::flash("toast", format!("{} added.", company.name))?;
        Ok(Redirect::to(tenant.path(&format!("/companies/{}", company.id))))
    }

    pub async fn create_company(tenant: &Tenant, form: &CompanyForm) -> laravel::Result<Company> {
        tenant
            .scope(async || {
                lookups::ensure_owner(tenant, form.owner_id, "owner_id").await?;
                create!(Company {
                    workspace_id: tenant.workspace_id,
                    ..form
                })
                .await
            })
            .await
    }

    pub async fn update(
        tenant: Tenant,
        Params(params): Params<CompanyParams>,
        Valid(form): Valid<CompanyForm>,
    ) -> laravel::Result<Redirect> {
        edit_company(&tenant, params.company, &form).await?;
        inertia::flash("toast", "Company saved.")?;
        Ok(Redirect::back())
    }

    pub async fn edit_company(tenant: &Tenant, id: Uuid, form: &CompanyForm) -> laravel::Result<Company> {
        tenant
            .scope(async || {
                lookups::ensure_owner(tenant, form.owner_id, "owner_id").await?;
                let mut company = find(tenant, id).await?;
                let website_changed = company.website != form.website;
                let phone_changed = company.phone != form.phone;
                let email_changed = company.email != form.email;

                let mut change = company.update().fill(form);
                if website_changed {
                    change = change
                        .website_status(None::<String>)
                        .website_checked_at(None::<Timestamp>)
                        .website_checked_url(None::<String>);
                }
                if phone_changed {
                    change = change
                        .phone_source_url(None::<String>)
                        .phone_source_at(None::<Timestamp>);
                }
                if email_changed {
                    change = change
                        .email_source_url(None::<String>)
                        .email_source_at(None::<Timestamp>);
                }
                change.await?;
                Ok(company)
            })
            .await
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<CompanyParams>) -> laravel::Result<Redirect> {
        remove_company(&tenant, params.company).await?;
        lookups::deleted(Entity::Company, params.company, "Company deleted.")?;
        Ok(Redirect::to(tenant.path("/companies")))
    }

    pub async fn remove_company(tenant: &Tenant, id: Uuid) -> laravel::Result<()> {
        tenant
            .scope(async || {
                let mut company = find(tenant, id).await?;
                let open = Deal::query()
                    .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::company_id.eq(company.id))
                    .filter(Deal::is_open())
                    .count()
                    .await?;
                if open > 0 {
                    invalid!(company => format!("Close or move its {open} open deals first."));
                }
                update!(company {
                    deleted_at: laravel::now()
                })
                .await
            })
            .await
    }

    pub async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Company> {
        Company::query()
            .filter(Company::workspace_id.eq(tenant.workspace_id) & Company::id.eq(id))
            .filter(Company::is_live())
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
        pub first_name: String,
        #[validate(max_length(128))]
        pub last_name: Option<String>,
        #[validate(max_length(128))]
        pub job_title: Option<String>,
        #[transform(lowercase)]
        #[validate(email, max_length(256))]
        pub email: Option<String>,
        #[validate(max_length(16), regex(r"\A\+?[0-9 ]{6,16}\z"))]
        pub phone: Option<String>,
        pub company_id: Option<Uuid>,
        pub partner_id: Option<Uuid>,
        pub owner_id: Option<Uuid>,
        #[validate(max_length(10000))]
        pub notes: Option<String>,
    }

    pub fn listing(tenant: &Tenant, filters: &AccountFilters) -> Builder<Contact> {
        Contact::query()
            .filter(Contact::workspace_id.eq(tenant.workspace_id) & Contact::is_live())
            .filter(db::all(lookups::matching_every_word(
                filters.q.as_deref(),
                &[
                    "contacts.first_name",
                    "contacts.last_name",
                    "contacts.email",
                    "contacts.phone",
                    "contacts.job_title",
                    "(SELECT o.name FROM companies o WHERE o.workspace_id = contacts.workspace_id AND o.id = contacts.company_id)",
                ],
            )))
            .filter(filters.owner.map(|owner| Contact::owner_id.eq(owner)))
            .when(filters.hot, |query| query.filter(Contact::score.ge(60)))
            .filter(db::all(filters.narrowed(Entity::Contact, tenant.workspace_id)))
            .order_by(Contact::first_name)
            .order_by(Contact::id)
    }

    pub fn api_listing(tenant: &Tenant, q: Option<String>) -> Builder<Contact> {
        let filters = AccountFilters {
            q,
            owner: None,
            tag: None,
            field: None,
            value: None,
            hot: false,
            no_deal: false,
            page: 1,
            sort: None,
            dir: None,
            per_page: None,
        };
        listing(tenant, &filters)
            .with((Contact::company, Contact::owner))
            .order_by(Contact::updated_at.desc())
            .order_by(Contact::id.desc())
    }

    fn hide_partners(tenant: &Tenant, contacts: &mut [Contact]) {
        if tenant.partners {
            return;
        }
        for contact in contacts {
            contact.partner_id = None;
        }
    }

    pub async fn export(
        tenant: Tenant,
        Query(filters): Query<AccountFilters>,
        Query(export): Query<ExportQuery>,
    ) -> laravel::Result<Download> {
        let mut records = tenant
            .scope(async || {
                let query = listing(&tenant, &filters).with((Contact::company, Contact::owner));
                let query = if tenant.partners {
                    query.with(Contact::partner)
                } else {
                    query
                };
                query.limit(transfer::MAX_EXPORT_ROWS).get().await
            })
            .await?;
        hide_partners(&tenant, &mut records);

        transfer_handlers::download(
            &tenant,
            TransferKind::Contacts,
            export.format,
            Exporter::new(&tenant).contacts(records),
        )
    }

    pub async fn index(tenant: Tenant, Query(filters): Query<AccountFilters>) -> laravel::Result<Page> {
        let (contacts, lookups, extras) = tenant
            .scope(async || {
                let query = listing(&tenant, &filters).with((Contact::company, Contact::owner));
                let query = if tenant.partners {
                    query.with(Contact::partner)
                } else {
                    query
                };
                let contacts = CONTACT_SORTING
                    .apply(query, filters.sort.as_deref(), filters.dir.as_deref())
                    .paginate(filters.size())
                    .await?
                    .appends(&filters);
                let contacts = contacts.map(|mut contact| {
                    if !tenant.partners {
                        contact.partner_id = None;
                    }
                    contact
                });
                let ids: Vec<Uuid> = contacts.items().iter().map(|contact| contact.id).collect();
                let extras = records::load_list(&tenant, Entity::Contact, &ids).await?;
                Ok((contacts, lookups::load(&tenant).await?, extras))
            })
            .await?;

        Ok(inertia::render(
            "contacts/Index",
            props! { contacts, lookups, filters, extras },
        ))
    }

    pub async fn show(tenant: Tenant, Params(params): Params<ContactParams>) -> laravel::Result<Page> {
        let workspace_id = tenant.workspace_id;

        let page = tenant
            .scope(async || {
                let contact = find_loaded(&tenant, params.contact).await?;

                let deals = Deal::query()
                    .with((Deal::pipeline_stage, Deal::owner, Deal::company))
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

                let lookups = lookups::load(&tenant).await?;
                let extras = records::load(&tenant, Entity::Contact, contact.id).await?;
                let (sequences, enrollments) = automations::for_contact(&tenant, contact.id).await?;
                let (consents, consent_history) = privacy::for_contact(&tenant, contact.id).await?;

                Ok(inertia::render(
                    "contacts/Show",
                    props! {
                        contact,
                        extras,
                        sequences,
                        enrollments,
                        consents,
                        consent_history,
                        deals,
                        activities,
                        lookups,
                    },
                ))
            })
            .await?;

        Ok(page)
    }

    pub async fn store(tenant: Tenant, Valid(form): Valid<ContactForm>) -> laravel::Result<Redirect> {
        let contact = create_contact(&tenant, &form).await?;
        inertia::flash("toast", format!("{} added.", contact.full_name()))?;
        Ok(Redirect::back())
    }

    pub async fn create_contact(tenant: &Tenant, form: &ContactForm) -> laravel::Result<Contact> {
        tenant
            .scope(async || {
                ensure_references(tenant, form).await?;
                create!(Contact {
                    workspace_id: tenant.workspace_id,
                    ..form
                })
                .await
            })
            .await
    }

    pub async fn update(
        tenant: Tenant,
        Params(params): Params<ContactParams>,
        Valid(form): Valid<ContactForm>,
    ) -> laravel::Result<Redirect> {
        edit_contact(&tenant, params.contact, form).await?;
        inertia::flash("toast", "Contact saved.")?;
        Ok(Redirect::back())
    }

    pub async fn edit_contact(tenant: &Tenant, id: Uuid, mut form: ContactForm) -> laravel::Result<Contact> {
        tenant
            .scope(async || {
                let mut contact = find(tenant, id).await?;
                if !tenant.partners {
                    form.partner_id = None;
                }
                ensure_references(tenant, &form).await?;
                if !tenant.partners {
                    form.partner_id = contact.partner_id;
                }
                update!(contact { ..&form }).await?;
                Ok(contact)
            })
            .await
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<ContactParams>) -> laravel::Result<Redirect> {
        remove_contact(&tenant, params.contact).await?;
        lookups::deleted(Entity::Contact, params.contact, "Contact deleted.")?;
        Ok(Redirect::to(tenant.path("/contacts")))
    }

    pub async fn remove_contact(tenant: &Tenant, id: Uuid) -> laravel::Result<()> {
        tenant
            .scope(async || {
                let mut contact = find(tenant, id).await?;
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
            .await
    }

    pub async fn find_loaded(tenant: &Tenant, id: Uuid) -> laravel::Result<Contact> {
        let mut contact = find(tenant, id).await?;
        contact.load((Contact::company, Contact::owner)).await?;
        if tenant.partners {
            contact.load(Contact::partner).await?;
        } else {
            contact.partner_id = None;
        }
        Ok(contact)
    }

    async fn ensure_references(tenant: &Tenant, form: &ContactForm) -> laravel::Result<()> {
        lookups::ensure_owner(tenant, form.owner_id, "owner_id").await?;
        lookups::ensure_company(tenant, form.company_id).await?;
        lookups::ensure_partner(tenant, form.partner_id).await
    }

    pub async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Contact> {
        Contact::query()
            .filter(Contact::workspace_id.eq(tenant.workspace_id) & Contact::id.eq(id))
            .filter(Contact::is_live())
            .first_or_fail()
            .await
    }
}
