export type Uuid = string;
export type Instant = string;
export type CalendarDate = string;

export type Role = 'owner' | 'admin' | 'member';
export type DealStatus = 'open' | 'won' | 'lost';
export type PartnerStatus = 'prospect' | 'onboarding' | 'active' | 'paused' | 'ended';
export type CommissionStatus = 'accrued' | 'approved' | 'paid' | 'void';
export type BillingPeriod = 'one_off' | 'monthly' | 'quarterly' | 'yearly';
export type ActivityKind = 'note' | 'call' | 'meeting' | 'email' | 'task';

export type PlatformRole = 'owner';

export interface User {
    id: Uuid;
    name: string;
    email: string;
    phone: string | null;
    avatar?: string | null;
    platform_role: PlatformRole | null;
}

export interface Tenant {
    workspace_id: Uuid;
    slug: string;
    name: string;
    currency: string;
    timezone: string;
    user_id: Uuid;
    role: Role;
    partners: boolean;
}

export interface Seat {
    id: string;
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
    unread?: number;
    suggestions?: number;
    object_types?: ObjectType[];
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
    telegram_deals_topic?: number | null;
    telegram_partners_topic?: number | null;
    telegram_commissions_topic?: number | null;
    telegram_team_topic?: number | null;
    telegram_automations_topic?: number | null;
    tax_bps?: number;
    quote_terms?: string | null;
    quote_approval_bps: number | null;
    sms_alerts?: boolean;
    whatsapp_alerts?: boolean;
}

export interface PipelineStage {
    id: Uuid;
    pipeline_id: Uuid;
    name: string;
    position: number;
    probability: number;
    rot_days: number | null;
}

export interface Company {
    id: Uuid;
    name: string;
    score?: number | null;
    score_reasons?: string | null;
    website: string | null;
    email: string | null;
    discovery_source_url?: string | null;
    discovered_at?: string | null;
    phone_source_url?: string | null;
    phone_source_at?: string | null;
    email_source_url?: string | null;
    email_source_at?: string | null;
    website_checked_at?: string | null;
    website_status?: string | null;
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
    score?: number | null;
    score_reasons?: string | null;
    company_id: Uuid | null;
    partner_id: Uuid | null;
    first_name: string;
    last_name: string | null;
    job_title: string | null;
    email: string | null;
    phone: string | null;
    owner_id: Uuid | null;
    notes: string | null;
    created_at: Instant;
    company?: Company | null;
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
    company_id: Uuid | null;
    contact_id: Uuid | null;
    partner_id: Uuid | null;
    owner_id: Uuid;
    value_minor: number;
    currency: string;
    base_value_minor: number;
    expected_close_on: CalendarDate | null;
    status: DealStatus;
    stage_entered_at: Instant;
    closed_at: Instant | null;
    lost_reason: string | null;
    won_reason: string | null;
    description: string | null;
    forecast_category?: ForecastCategory | null;
    health_score?: number | null;
    health_reasons?: string | null;
    created_at: Instant;
    updated_at: Instant;
    company?: Company | null;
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

export type CallDirection = 'outbound' | 'inbound';

export type CallOutcome =
    | 'connected'
    | 'no_answer'
    | 'left_voicemail'
    | 'busy'
    | 'wrong_number'
    | 'failed'
    | 'canceled';

export interface Activity {
    id: Uuid;
    kind: ActivityKind;
    subject: string;
    body: string | null;
    due_at: Instant | null;
    ends_at?: Instant | null;
    invite_contact?: boolean;
    call_direction?: CallDirection | null;
    call_outcome?: CallOutcome | null;
    duration_seconds?: number | null;
    completed_at: Instant | null;
    assignee_id: Uuid | null;
    object_id?: Uuid | null;
    object?: ObjectRecord | null;
    creator_id: Uuid;
    deal_id: Uuid | null;
    company_id: Uuid | null;
    contact_id: Uuid | null;
    partner_id: Uuid | null;
    created_at: Instant;
    assignee?: User | null;
    creator?: User;
    deal?: Deal | null;
    company?: Company | null;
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
    companies: Choice[];
    contacts: Choice[];
    partners: Choice[];
    products: ProductChoice[];
    pipelines: PipelineChoice[];
    close_reasons: CloseReason[];
    currencies: string[];
}

export interface CloseReason {
    id: Uuid;
    outcome: 'won' | 'lost';
    label: string;
    position: number;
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

export type Entity = 'deal' | 'company' | 'contact' | 'partner' | 'object';
export type FieldKind =
    | 'text'
    | 'long_text'
    | 'number'
    | 'money'
    | 'date'
    | 'boolean'
    | 'choice'
    | 'multi_choice'
    | 'url'
    | 'email'
    | 'phone';

export interface FieldOption {
    id: Uuid;
    label: string;
    position: number;
}

export interface CustomField {
    id: Uuid;
    entity: Entity;
    key: string;
    label: string;
    kind: FieldKind;
    position: number;
    options?: FieldOption[];
}

export interface FieldEntry {
    field: CustomField;
    values: string[];
    display: string | null;
}

export interface Tag {
    id: Uuid;
    name: string;
    color: string;
}

export interface Attachment {
    id: Uuid;
    file_name: string;
    label: string | null;
    content_type: string;
    size_bytes: number;
    created_at: Instant;
    uploader?: User;
}

export interface RecordChange {
    id: Uuid;
    field: string;
    before_value: string | null;
    after_value: string | null;
}

export interface RecordEvent {
    id: Uuid;
    entity: string;
    record_id: Uuid;
    type: string;
    source: string;
    occurred_at: Instant;
    actor?: User | null;
    changes?: RecordChange[];
}

export interface SavedView {
    id: Uuid;
    owner_id: Uuid;
    entity: string;
    name: string;
    query: string;
    shared: boolean;
}

export interface Extras {
    fields: FieldEntry[];
    tags: Tag[];
    all_tags: Tag[];
    attachments: Attachment[];
    history: RecordEvent[];
    messages: Message[];
    summary: Insight | null;
    health: Insight | null;
    suggestions: AgentAction[];
    links: RecordLink[];
    score: { score: number; reasons: string } | null;
    fit: Insight | null;
    retro: Insight | null;
}

export interface RecordLink {
    user_id: Uuid;
    name: string;
    touches: number;
    last_at: Instant;
    strength: 'strong' | 'steady' | 'faint';
}

export interface Insight {
    id: Uuid;
    kind: string;
    content: string;
    created_at: Instant;
}

export type AgentActionStatus = 'proposed' | 'applying' | 'applied' | 'dismissed' | 'failed' | 'undoing' | 'undone';

export interface AgentAction {
    id: Uuid;
    tool: string;
    summary: string;
    status: AgentActionStatus;
    path: string | null;
    undoable: boolean;
    error: string | null;
    created_at: Instant;
}

export interface AISuggestion {
    subject: string;
    due_in_days: number;
    why: string;
}

export interface ListExtras {
    views: SavedView[];
    tags: Tag[];
    fields: CustomField[];
    row_tags: Record<Uuid, Tag[]>;
}

export interface SearchHit {
    entity: string;
    id: Uuid;
    title: string;
    subtitle: string | null;
    url: string;
    score: number;
    match: 'words' | 'meaning';
}

export type QuoteStatus = 'draft' | 'sent' | 'accepted' | 'declined';
export type ForecastCategory = 'pipeline' | 'best_case' | 'commit' | 'omitted';

export interface QuoteLine {
    id: Uuid;
    product_id: Uuid | null;
    name: string;
    description: string | null;
    quantity: number;
    unit_price_minor: number;
    discount_bps: number;
    total_minor: number;
    position: number;
}

export interface Quote {
    id: Uuid;
    deal_id: Uuid;
    number: number;
    title: string;
    status: QuoteStatus;
    currency: string;
    subtotal_minor: number;
    discount_minor: number;
    tax_bps: number;
    tax_minor: number;
    total_minor: number;
    valid_until: CalendarDate;
    notes: string | null;
    terms: string | null;
    sent_at: Instant | null;
    viewed_at: Instant | null;
    accepted_at: Instant | null;
    accepted_name: string | null;
    accepted_email: string | null;
    declined_at: Instant | null;
    declined_reason: string | null;
    approval_requested_at: string | null;
    approval_requester_id: Uuid | null;
    approved_at: string | null;
    approver_id: Uuid | null;
    approved_discount_bps: number | null;
    created_at: Instant;
    deal?: Deal;
    creator?: User;
    lines?: QuoteLine[];
}

export type Channel = 'email' | 'whatsapp' | 'sms';

export interface Message {
    id: Uuid;
    channel: Channel;
    direction: 'inbound' | 'outbound';
    provider: string;
    from_address: string | null;
    from_name: string | null;
    to_addresses: string | null;
    subject: string | null;
    body_text: string | null;
    snippet: string | null;
    metadata?: { whatsapp_media_id?: string };
    status: 'queued' | 'sent' | 'delivered' | 'read' | 'failed' | 'received';
    opens?: number;
    clicks?: number;
    error: string | null;
    sent_at: Instant;
    contact_id: Uuid | null;
    deal_id: Uuid | null;
    contact?: Contact | null;
    deal?: Deal | null;
    user?: User | null;
}

export interface MailboxConnection {
    id: Uuid;
    provider: 'google';
    email: string;
    status: 'active' | 'error';
    last_error: string | null;
    mail_synced_until: Instant | null;
    calendar_synced_at: Instant | null;
}

export interface ObjectType {
    id: Uuid;
    key: string;
    singular: string;
    plural: string;
}

export interface ObjectRecord {
    id: Uuid;
    object_type_id: Uuid;
    name: string;
    owner_id: Uuid | null;
    company_id: Uuid | null;
    contact_id: Uuid | null;
    deal_id: Uuid | null;
    notes: string | null;
    created_at: Instant;
    updated_at: Instant;
    type?: ObjectType;
    owner?: User;
    company?: { id: Uuid; name: string };
    contact?: { id: Uuid; first_name: string; last_name: string | null };
    deal?: { id: Uuid; title: string };
}

export interface MessageTemplate {
    id: Uuid;
    name: string;
    channel: Channel;
    subject: string | null;
    body: string;
    shared: boolean;
    creator_id: Uuid;
    creator?: { name: string };
}

export interface KnowledgeSource {
    id: Uuid;
    title: string;
    kind: 'text' | 'url' | 'file';
    url: string | null;
    status: 'pending' | 'ready' | 'failed';
    error: string | null;
    chunks: number;
    refresh_days: number;
    next_refresh_at: string | null;
    last_read_at: string | null;
    creator_id: Uuid;
    created_at: string;
    creator?: { name: string };
}
