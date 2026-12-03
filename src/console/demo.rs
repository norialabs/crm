use laravel::console::{Console, command};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;

use crate::actions;
use crate::models::{
    Activity, ActivityKind, BillingPeriod, Commission, CommissionStatus, Contact, Deal, DealProduct, Membership,
    Organization, Partner, PartnerProduct, PartnerStatus, PipelineStage, Product, Role, User, Workspace,
};
use crate::tenancy;

const PRODUCTS: &[(&str, &str, i64, BillingPeriod)] = &[
    ("NoriaPOS", "POS", 250_000, BillingPeriod::Monthly),
    ("NoriaBooks", "BOOKS", 350_000, BillingPeriod::Monthly),
    ("PesaTrack", "PESA", 400_000, BillingPeriod::Monthly),
    ("SchoolTrack", "SCHOOL", 12_000_000, BillingPeriod::Yearly),
    ("BillGrid", "BILLGRID", 1_500_000, BillingPeriod::Monthly),
    (
        "Onboarding and data migration",
        "SETUP",
        2_500_000,
        BillingPeriod::OneOff,
    ),
];

const PARTNERS: &[(&str, PartnerStatus, i32, &str)] = &[
    ("Savannah Systems", PartnerStatus::Active, 1_500, "Nairobi"),
    ("Lakeside Tech Resellers", PartnerStatus::Active, 1_200, "Kisumu"),
    ("Coastline Digital", PartnerStatus::Onboarding, 1_000, "Mombasa"),
    ("Highland IT Partners", PartnerStatus::Prospect, 1_000, "Nyeri"),
];

const ORGANIZATIONS: &[(&str, &str, &str, &str)] = &[
    ("Mwangaza Supermarkets", "Nairobi", "Grace", "Wambui"),
    ("Baraka Pharmacy Group", "Nakuru", "Peter", "Otieno"),
    ("Tumaini Academy", "Kiambu", "Esther", "Njeri"),
    ("Kijani Agrovet", "Eldoret", "Daniel", "Kiprop"),
    ("Umoja Sacco", "Machakos", "Faith", "Mutua"),
    ("Jua Kali Motors", "Thika", "Samuel", "Kamau"),
    ("Neema Clinics", "Kisumu", "Mercy", "Achieng"),
    ("Pwani Fresh Foods", "Mombasa", "Hassan", "Omar"),
];

struct Plan {
    title: &'static str,
    organization: usize,
    partner: Option<usize>,
    lines: &'static [(usize, i32)],
    stage: usize,
    outcome: Option<&'static str>,
    days_ago: i64,
}

const DEALS: &[Plan] = &[
    Plan {
        title: "POS for 12 branches",
        organization: 0,
        partner: Some(0),
        lines: &[(0, 12), (5, 1)],
        stage: 4,
        outcome: Some("won"),
        days_ago: 150,
    },
    Plan {
        title: "Pharmacy books and payments",
        organization: 1,
        partner: None,
        lines: &[(1, 4), (2, 4)],
        stage: 3,
        outcome: Some("won"),
        days_ago: 110,
    },
    Plan {
        title: "School management, 2027 intake",
        organization: 2,
        partner: Some(1),
        lines: &[(3, 1), (5, 1)],
        stage: 4,
        outcome: Some("won"),
        days_ago: 70,
    },
    Plan {
        title: "Agrovet stock and tills",
        organization: 3,
        partner: Some(1),
        lines: &[(0, 3)],
        stage: 2,
        outcome: Some("lost"),
        days_ago: 60,
    },
    Plan {
        title: "Member billing platform",
        organization: 4,
        partner: None,
        lines: &[(4, 1), (5, 1)],
        stage: 4,
        outcome: Some("won"),
        days_ago: 35,
    },
    Plan {
        title: "Workshop invoicing",
        organization: 5,
        partner: Some(0),
        lines: &[(1, 2)],
        stage: 3,
        outcome: Some("won"),
        days_ago: 12,
    },
    Plan {
        title: "Clinic billing pilot",
        organization: 6,
        partner: Some(1),
        lines: &[(4, 1)],
        stage: 1,
        outcome: Some("lost"),
        days_ago: 20,
    },
    Plan {
        title: "Fresh foods POS rollout",
        organization: 7,
        partner: Some(2),
        lines: &[(0, 6), (2, 6)],
        stage: 3,
        outcome: None,
        days_ago: 26,
    },
    Plan {
        title: "Second campus SchoolTrack",
        organization: 2,
        partner: Some(1),
        lines: &[(3, 1)],
        stage: 2,
        outcome: None,
        days_ago: 18,
    },
    Plan {
        title: "Mwangaza payments reconciliation",
        organization: 0,
        partner: None,
        lines: &[(2, 12)],
        stage: 2,
        outcome: None,
        days_ago: 9,
    },
    Plan {
        title: "Sacco loan tracking",
        organization: 4,
        partner: None,
        lines: &[(2, 1), (5, 1)],
        stage: 1,
        outcome: None,
        days_ago: 6,
    },
    Plan {
        title: "Pharmacy branch expansion",
        organization: 1,
        partner: Some(0),
        lines: &[(0, 5)],
        stage: 0,
        outcome: None,
        days_ago: 3,
    },
    Plan {
        title: "Agrovet books",
        organization: 3,
        partner: None,
        lines: &[(1, 1)],
        stage: 0,
        outcome: None,
        days_ago: 2,
    },
    Plan {
        title: "Clinic group BillGrid",
        organization: 6,
        partner: Some(3),
        lines: &[(4, 3)],
        stage: 3,
        outcome: None,
        days_ago: 40,
    },
    Plan {
        title: "Motors parts POS",
        organization: 5,
        partner: None,
        lines: &[(0, 2)],
        stage: 4,
        outcome: None,
        days_ago: 15,
    },
];

const DEMO_EMAIL: &str = "demo@noria.co.ke";
const DEMO_PASSWORD: &str = "Demo@2026!";
const WORKSPACE_NAME: &str = "Noria Technologies Demo";

/// Build the demo workspace, or reset the demo passwords if it already exists...
#[command("demo:seed")]
async fn seed(email: Option<String>, console: &mut Console) -> laravel::Result<()> {
    if laravel::config().app.env.is_production() {
        console.error("demo:seed does not run in production.");
        return Ok(());
    }

    let email = email.unwrap_or_else(|| DEMO_EMAIL.to_owned()).to_lowercase();
    let owner = demo_account("Demo Owner", &email).await?;
    let colleague = demo_account("Achieng Odhiambo", "achieng@noria.co.ke").await?;

    let seated = tenancy::as_user(owner.id, async || {
        Membership::query()
            .join("workspaces", Workspace::id.eq(Membership::workspace_id))
            .filter(Membership::user_id.eq(owner.id) & Workspace::name.eq(WORKSPACE_NAME))
            .exists()
            .await
    })
    .await?;

    if seated {
        console.info(format!(
            "{email} already has the demo workspace. Passwords reset to the demo password."
        ));
        return Ok(());
    }

    let workspace = actions::workspaces::create(&owner, WORKSPACE_NAME, "KES").await?;
    tenancy::run(workspace.id, async || {
        create!(Membership {
            workspace_id: workspace.id,
            user_id: colleague.id,
            role: Role::Admin
        })
        .await?;
        fill(workspace.id, &owner, &colleague).await
    })
    .await?;

    console.success(format!(
        "Demo workspace ready at /w/{}. Sign in as {email}.",
        workspace.slug
    ));

    Ok(())
}

async fn demo_account(name: &str, email: &str) -> laravel::Result<User> {
    match User::first_where(User::email.eq(email)).await? {
        Some(mut user) => {
            update!(user {
                password: DEMO_PASSWORD
            })
            .await?;
            Ok(user)
        }
        None => {
            create!(User {
                name,
                email,
                password: DEMO_PASSWORD,
                email_verified_at: laravel::now()
            })
            .await
        }
    }
}

async fn fill(workspace_id: Uuid, owner: &User, colleague: &User) -> laravel::Result<()> {
    let stages = PipelineStage::query()
        .filter(PipelineStage::workspace_id.eq(workspace_id))
        .order_by(PipelineStage::position)
        .order_by(PipelineStage::id)
        .get()
        .await?;

    for stage in stages.iter().filter(|stage| stage.probability >= 50).cloned() {
        let mut stage = stage;
        update!(stage { rot_days: 14_i16 }).await?;
    }

    let mut products = Vec::new();
    for (name, code, price_minor, billing_period) in PRODUCTS {
        products.push(
            create!(Product {
                workspace_id,
                name: *name,
                code: *code,
                price_minor: *price_minor,
                currency: "KES",
                billing_period: *billing_period,
            })
            .await?,
        );
    }

    let mut partners = Vec::new();
    for (index, (name, status, commission_bps, city)) in PARTNERS.iter().enumerate() {
        let partner = create!(Partner {
            workspace_id,
            name: *name,
            status: *status,
            commission_bps: *commission_bps,
            city: *city,
            country: "KE",
            owner_id: if index % 2 == 0 { owner.id } else { colleague.id },
        })
        .await?;

        for product in products.iter().take(3 + index % 3) {
            create!(PartnerProduct {
                workspace_id,
                partner_id: partner.id,
                product_id: product.id,
                commission_bps: (product.code == "SCHOOL").then_some(2_000),
            })
            .await?;
        }

        partners.push(partner);
    }

    let mut organizations = Vec::new();
    for (index, (name, city, first, last)) in ORGANIZATIONS.iter().enumerate() {
        let organization = create!(Organization {
            workspace_id,
            name: *name,
            city: *city,
            country: "KE",
            owner_id: if index % 3 == 0 { colleague.id } else { owner.id },
        })
        .await?;

        create!(Contact {
            workspace_id,
            organization_id: organization.id,
            first_name: *first,
            last_name: *last,
            job_title: "Operations lead",
            email: format!("{}@example.com", first.to_lowercase()),
            owner_id: owner.id,
        })
        .await?;

        organizations.push(organization);
    }

    for (index, plan) in DEALS.iter().enumerate() {
        let opened_at = laravel::now().minus(plan.days_ago.days()).timestamp();
        let stage = &stages[plan.stage.min(stages.len() - 1)];
        let owner_id = if index % 3 == 0 { colleague.id } else { owner.id };

        let deal = create!(Deal {
            workspace_id,
            pipeline_id: stage.pipeline_id,
            pipeline_stage_id: stage.id,
            title: plan.title,
            organization_id: organizations[plan.organization].id,
            partner_id: plan.partner.map(|partner| partners[partner].id),
            owner_id,
            currency: "KES",
            expected_close_on: laravel::now().plus(((index as i64 % 5) * 7 + 3).days()).date(),
            stage_entered_at: opened_at,
            created_at: opened_at,
        })
        .await?;

        actions::deals::record_opening(&deal, owner_id).await?;

        for (product, quantity) in plan.lines {
            let product = &products[*product];
            create!(DealProduct {
                workspace_id,
                deal_id: deal.id,
                product_id: product.id,
                quantity: *quantity,
                unit_price_minor: product.price_minor,
                currency: "KES",
            })
            .await?;
        }

        let deal = actions::deals::sync_value(deal).await?;
        let closed_at: Timestamp = laravel::now().minus((plan.days_ago / 2).days()).timestamp();

        match plan.outcome {
            Some("won") => {
                let mut deal = actions::deals::win(deal, owner_id).await?;
                update!(deal { closed_at }).await?;
            }
            Some(_) => {
                let mut deal = actions::deals::lose(deal, Some("Went with a competitor".to_owned()), owner_id).await?;
                update!(deal { closed_at }).await?;
            }
            None => {
                create!(Activity {
                    workspace_id,
                    kind: ActivityKind::Task,
                    subject: "Follow up on the proposal",
                    due_at: laravel::now().plus((index as i64 % 4 - 1).days()).timestamp(),
                    assignee_id: owner.id,
                    creator_id: owner.id,
                    deal_id: deal.id,
                    organization_id: deal.organization_id,
                })
                .await?;

                create!(Activity {
                    workspace_id,
                    kind: ActivityKind::Call,
                    subject: "Discovery call",
                    body: "Walked through their current process and where it hurts.",
                    completed_at: opened_at,
                    creator_id: owner_id,
                    deal_id: deal.id,
                    organization_id: deal.organization_id,
                })
                .await?;
            }
        }
    }

    let oldest = Commission::query()
        .filter(Commission::workspace_id.eq(workspace_id) & Commission::status.eq(CommissionStatus::Accrued))
        .order_by(Commission::id)
        .first()
        .await?;

    if let Some(mut commission) = oldest {
        update!(commission {
            status: CommissionStatus::Paid,
            approved_at: laravel::now(),
            paid_at: laravel::now(),
            reference: "MPESA-DEMO01",
        })
        .await?;
    }

    Ok(())
}
