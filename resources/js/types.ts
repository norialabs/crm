export type Uuid = string;
export type Instant = string;
export type CalendarDate = string;

export type Role = 'owner' | 'admin' | 'member';
export type DealStatus = 'open' | 'won' | 'lost';
export type PartnerStatus = 'prospect' | 'onboarding' | 'active' | 'paused' | 'ended';
export type CommissionStatus = 'accrued' | 'approved' | 'paid' | 'void';
export type BillingPeriod = 'one_off' | 'monthly' | 'quarterly' | 'yearly';
export type ActivityKind = 'note' | 'call' | 'meeting' | 'email' | 'task';

export interface User {
    id: Uuid;
    name: string;
    email: string;
}

export interface Tenant {
    workspace_id: Uuid;
    slug: string;
    name: string;
    currency: string;
    timezone: string;
    user_id: Uuid;
    role: Role;
}

export interface Seat {
    slug: string;
    name: string;
    role: Role;
}

export interface Currency {
    symbol: string;
    exponent: number;
}

export interface SharedProps {
    name: string;
    auth: { user: User | null };
    tenant: Tenant | null;
    currencies: Record<string, Currency>;
    seats: Seat[];
    errors: Record<string, string>;
    [key: string]: unknown;
}

export interface Workspace {
    id: Uuid;
    name: string;
    slug: string;
    currency: string;
    timezone: string;
    telegram_chat: string | null;
}

export interface PipelineStage {
    id: Uuid;
    pipeline_id: Uuid;
    name: string;
    position: number;
    probability: number;
    rot_days: number | null;
}

export interface Organization {
    id: Uuid;
    name: string;
    website: string | null;
    email: string | null;
    phone: string | null;
    city: string | null;
    country: string | null;
    owner_id: Uuid | null;
    notes: string | null;
    created_at: Instant;
    updated_at: Instant;
    owner?: User | null;
}

export interface Partner {
    id: Uuid;
    name: string;
    status: PartnerStatus;
    commission_bps: number;
    website: string | null;
    email: string | null;
    phone: string | null;
    city: string | null;
    country: string | null;
    owner_id: Uuid | null;
    joined_on: CalendarDate | null;
    notes: string | null;
    created_at: Instant;
    owner?: User | null;
}

export interface Contact {
    id: Uuid;
    organization_id: Uuid | null;
    partner_id: Uuid | null;
    first_name: string;
    last_name: string | null;
    job_title: string | null;
    email: string | null;
    phone: string | null;
    owner_id: Uuid | null;
    notes: string | null;
    created_at: Instant;
    organization?: Organization | null;
    partner?: Partner | null;
    owner?: User | null;
}

export interface Product {
    id: Uuid;
    name: string;
    code: string;
    description: string | null;
    price_minor: number;
    currency: string;
    billing_period: BillingPeriod;
    archived_at: Instant | null;
}

export interface Deal {
    id: Uuid;
    pipeline_id: Uuid;
    pipeline_stage_id: Uuid;
    title: string;
    organization_id: Uuid | null;
    contact_id: Uuid | null;
    partner_id: Uuid | null;
    owner_id: Uuid;
    value_minor: number;
    currency: string;
    expected_close_on: CalendarDate | null;
    status: DealStatus;
    stage_entered_at: Instant;
    closed_at: Instant | null;
    lost_reason: string | null;
    description: string | null;
    created_at: Instant;
    updated_at: Instant;
    organization?: Organization | null;
    contact?: Contact | null;
    partner?: Partner | null;
    owner?: User;
    pipeline?: { id: Uuid; name: string };
    pipeline_stage?: PipelineStage;
}

export interface DealLine {
    id: Uuid;
    deal_id: Uuid;
    product_id: Uuid;
    quantity: number;
    unit_price_minor: number;
    currency: string;
    discount_bps: number;
    product: Product;
}

export interface StageChange {
    id: Uuid;
    from_stage_id: Uuid | null;
    to_stage_id: Uuid;
    from_status: DealStatus | null;
    to_status: DealStatus;
    changed_at: Instant;
    changer: User;
}

export interface Activity {
    id: Uuid;
    kind: ActivityKind;
    subject: string;
    body: string | null;
    due_at: Instant | null;
    completed_at: Instant | null;
    assignee_id: Uuid | null;
    creator_id: Uuid;
    deal_id: Uuid | null;
    organization_id: Uuid | null;
    contact_id: Uuid | null;
    partner_id: Uuid | null;
    created_at: Instant;
    assignee?: User | null;
    creator?: User;
    deal?: Deal | null;
    organization?: Organization | null;
    contact?: Contact | null;
    partner?: Partner | null;
}

export interface Commission {
    id: Uuid;
    partner_id: Uuid;
    deal_id: Uuid;
    base_minor: number;
    rate_bps: number;
    amount_minor: number;
    currency: string;
    status: CommissionStatus;
    reference: string | null;
    approved_at: Instant | null;
    paid_at: Instant | null;
    voided_at: Instant | null;
    created_at: Instant;
    partner?: Partner;
    deal?: Deal;
}

export interface Choice {
    id: Uuid;
    label: string;
    hint: string | null;
    parent_id: Uuid | null;
}

export interface ProductChoice {
    id: Uuid;
    label: string;
    code: string;
    price_minor: number;
    currency: string;
}

export interface PipelineChoice {
    id: Uuid;
    name: string;
    stages: PipelineStage[];
}

export interface Lookups {
    members: Choice[];
    organizations: Choice[];
    contacts: Choice[];
    partners: Choice[];
    products: ProductChoice[];
    pipelines: PipelineChoice[];
}

export interface Paginated<T> {
    data: T[];
    current_page: number;
    last_page: number;
    total: number;
    from: number | null;
    to: number | null;
    next_page_url: string | null;
    prev_page_url: string | null;
}

export interface PartnerFigures {
    open_deals: number;
    open_value_minor: number;
    won_deals: number;
    won_value_minor: number;
    unpaid_commission_minor: number;
    paid_commission_minor: number;
}
