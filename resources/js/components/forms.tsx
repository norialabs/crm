import { Check, Plus } from 'lucide-react';
import { useForm } from '@inertiajs/react';
import { Button, Combobox, Field, Input, Select, Textarea } from '@/components/ui';
import { currencySymbol, toMajor } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { BillingPeriod, Choice, Contact, Deal, Lookups, Company, Partner, PartnerStatus, Product } from '@/types';

export const partnerStatuses: PartnerStatus[] = ['prospect', 'onboarding', 'active', 'paused', 'ended'];

export function partnerTone(status: PartnerStatus) {
    return status === 'active'
        ? 'success'
        : status === 'onboarding'
          ? 'primary'
          : status === 'paused'
            ? 'warning'
            : 'neutral';
}

export const billingPeriods: Array<{ value: BillingPeriod; label: string }> = [
    { value: 'one_off', label: 'One-off' },
    { value: 'monthly', label: 'Monthly' },
    { value: 'quarterly', label: 'Quarterly' },
    { value: 'yearly', label: 'Yearly' },
];

function Actions({ processing, editing, onCancel }: { processing: boolean; editing: boolean; onCancel?: () => void }) {
    return (
        <div className="flex justify-end gap-2 border-t pt-4">
            {onCancel && (
                <Button tone="ghost" onClick={onCancel}>
                    Cancel
                </Button>
            )}
            <Button type="submit" tone="primary" loading={processing} icon={editing ? <Check /> : <Plus />}>
                {editing ? 'Save' : 'Add'}
            </Button>
        </div>
    );
}

export function DealForm({
    lookups,
    deal,
    stageId,
    companyId,
    contactId,
    partnerId,
    onDone,
}: {
    lookups: Lookups;
    deal?: Deal;
    stageId?: string;
    companyId?: string;
    contactId?: string;
    partnerId?: string;
    onDone: () => void;
}) {
    const tenant = useTenant();
    const firstStage = lookups.pipelines[0]?.stages[0]?.id ?? '';

    const form = useForm(deal ? 'put' : 'post', deal ? `/deals/${deal.id}` : '/deals', {
        title: deal?.title ?? '',
        pipeline_stage_id: deal?.pipeline_stage_id ?? stageId ?? firstStage,
        company_id: deal?.company_id ?? companyId ?? null,
        contact_id: deal?.contact_id ?? contactId ?? null,
        partner_id: deal?.partner_id ?? partnerId ?? null,
        owner_id: deal?.owner_id ?? tenant.user_id,
        value: deal ? toMajor(deal.value_minor, deal.currency) : '',
        currency: deal?.currency ?? tenant.currency,
        expected_close_on: deal?.expected_close_on ?? '',
        description: deal?.description ?? '',
        stay: true,
    });

    const contacts: Choice[] = form.data.company_id
        ? lookups.contacts.filter((contact) => contact.parent_id === form.data.company_id)
        : lookups.contacts;

    return (
        <form
            className="space-y-4"
            onSubmit={(event) => {
                event.preventDefault();
                const options = { preserveScroll: true, onSuccess: onDone };
                if (deal) form.put(`/deals/${deal.id}`, options);
                else form.post('/deals', options);
            }}
        >
            <Field label="Title" error={form.errors.title}>
                <Input
                    autoFocus
                    placeholder="What are you selling, to whom"
                    value={form.data.title}
                    onChange={(event) => form.setData('title', event.target.value)}
                    onBlur={() => form.validate('title')}
                />
            </Field>
            {!deal && (
                <Field label="Stage" error={form.errors.pipeline_stage_id}>
                    <Select
                        value={form.data.pipeline_stage_id}
                        onChange={(event) => form.setData('pipeline_stage_id', event.target.value)}
                    >
                        {lookups.pipelines.map((pipeline) => (
                            <optgroup key={pipeline.id} label={pipeline.name}>
                                {pipeline.stages.map((stage) => (
                                    <option key={stage.id} value={stage.id}>
                                        {stage.name} ({stage.probability}%)
                                    </option>
                                ))}
                            </optgroup>
                        ))}
                    </Select>
                </Field>
            )}
            <div className="grid gap-4 sm:grid-cols-2">
                <Field
                    label={`Value (${currencySymbol(form.data.currency)})`}
                    error={form.errors.value ?? form.errors.currency}
                >
                    <div className="flex gap-2">
                        {(lookups.currencies?.length ?? 0) > 1 && (
                            <div className="w-26 shrink-0">
                                <Select
                                    aria-label="Currency"
                                    value={form.data.currency}
                                    onChange={(event) => form.setData('currency', event.target.value)}
                                >
                                    {lookups.currencies.map((code) => (
                                        <option key={code} value={code}>
                                            {code}
                                        </option>
                                    ))}
                                </Select>
                            </div>
                        )}
                        <Input
                            inputMode="decimal"
                            className="figure"
                            placeholder="0"
                            value={form.data.value}
                            onChange={(event) => form.setData('value', event.target.value)}
                        />
                    </div>
                </Field>
                <Field label="Expected close" error={form.errors.expected_close_on}>
                    <Input
                        placeholder="Pick a date"
                        type="date"
                        value={form.data.expected_close_on}
                        onChange={(event) => form.setData('expected_close_on', event.target.value)}
                    />
                </Field>
            </div>
            <div className="grid gap-4 sm:grid-cols-2">
                <Field label="Company" error={form.errors.company_id}>
                    <Combobox
                        choices={lookups.companies}
                        value={form.data.company_id}
                        onChange={(value) => form.setData((data) => ({ ...data, company_id: value, contact_id: null }))}
                    />
                </Field>
                <Field label="Contact" error={form.errors.contact_id}>
                    <Combobox
                        choices={contacts}
                        value={form.data.contact_id}
                        onChange={(value) => form.setData('contact_id', value)}
                    />
                </Field>
                {tenant.partners && (
                    <Field label="Sourced by partner" error={form.errors.partner_id}>
                        <Combobox
                            choices={lookups.partners}
                            value={form.data.partner_id}
                            placeholder="Direct"
                            onChange={(value) => form.setData('partner_id', value)}
                        />
                    </Field>
                )}
                <Field label="Owner" error={form.errors.owner_id}>
                    <Combobox
                        choices={lookups.members}
                        value={form.data.owner_id}
                        allowEmpty={false}
                        onChange={(value) => value && form.setData('owner_id', value)}
                    />
                </Field>
            </div>
            <Field label="Notes" error={form.errors.description}>
                <Textarea
                    placeholder="Context, decision makers, next steps"
                    value={form.data.description}
                    onChange={(event) => form.setData('description', event.target.value)}
                />
            </Field>
            <Actions processing={form.processing} editing={Boolean(deal)} onCancel={onDone} />
        </form>
    );
}

export function CompanyForm({
    members,
    company,
    onDone,
}: {
    members: Choice[];
    company?: Company;
    onDone: () => void;
}) {
    const tenant = useTenant();
    const form = useForm(company ? 'put' : 'post', company ? `/companies/${company.id}` : '/companies', {
        name: company?.name ?? '',
        website: company?.website ?? '',
        email: company?.email ?? '',
        phone: company?.phone ?? '',
        city: company?.city ?? '',
        country: company?.country ?? '',
        owner_id: (company?.owner_id ?? tenant.user_id) as string | null,
        notes: company?.notes ?? '',
    });

    return (
        <form
            className="space-y-4"
            onSubmit={(event) => {
                event.preventDefault();
                const options = { preserveScroll: true, onSuccess: onDone };
                if (company) form.put(`/companies/${company.id}`, options);
                else form.post('/companies', options);
            }}
        >
            <Field label="Name" error={form.errors.name}>
                <Input
                    placeholder="Company name"
                    autoFocus
                    value={form.data.name}
                    onChange={(event) => form.setData('name', event.target.value)}
                    onBlur={() => form.validate('name')}
                />
            </Field>
            <div className="grid gap-4 sm:grid-cols-2">
                <Field label="Website" error={form.errors.website}>
                    <Input
                        placeholder="https://"
                        value={form.data.website}
                        onChange={(event) => form.setData('website', event.target.value)}
                        onBlur={() => form.validate('website')}
                    />
                </Field>
                <Field label="Email" error={form.errors.email}>
                    <Input
                        placeholder="info@company.co.ke"
                        type="email"
                        value={form.data.email}
                        onChange={(event) => form.setData('email', event.target.value)}
                        onBlur={() => form.validate('email')}
                    />
                </Field>
                <Field label="Phone" error={form.errors.phone}>
                    <Input
                        type="tel"
                        placeholder="+254"
                        value={form.data.phone}
                        onChange={(event) => form.setData('phone', event.target.value)}
                    />
                </Field>
                <Field label="Owner" error={form.errors.owner_id}>
                    <Combobox
                        choices={members}
                        value={form.data.owner_id}
                        onChange={(value) => form.setData('owner_id', value)}
                    />
                </Field>
                <Field label="City" error={form.errors.city}>
                    <Input
                        placeholder="Nairobi"
                        value={form.data.city}
                        onChange={(event) => form.setData('city', event.target.value)}
                    />
                </Field>
                <Field label="Country" error={form.errors.country} hint="Two-letter code, like KE">
                    <Input
                        placeholder="KE"
                        maxLength={2}
                        className="figure uppercase"
                        value={form.data.country}
                        onChange={(event) => form.setData('country', event.target.value.toUpperCase())}
                    />
                </Field>
            </div>
            <Field label="Notes" error={form.errors.notes}>
                <Textarea
                    placeholder="Anything the team should know"
                    value={form.data.notes}
                    onChange={(event) => form.setData('notes', event.target.value)}
                />
            </Field>
            <Actions processing={form.processing} editing={Boolean(company)} onCancel={onDone} />
        </form>
    );
}

export function ContactForm({
    lookups,
    contact,
    companyId,
    partnerId,
    onDone,
}: {
    lookups: Lookups;
    contact?: Contact;
    companyId?: string;
    partnerId?: string;
    onDone: () => void;
}) {
    const tenant = useTenant();
    const form = useForm(contact ? 'put' : 'post', contact ? `/contacts/${contact.id}` : '/contacts', {
        first_name: contact?.first_name ?? '',
        last_name: contact?.last_name ?? '',
        job_title: contact?.job_title ?? '',
        email: contact?.email ?? '',
        phone: contact?.phone ?? '',
        company_id: contact?.company_id ?? companyId ?? null,
        partner_id: contact?.partner_id ?? partnerId ?? null,
        owner_id: (contact?.owner_id ?? tenant.user_id) as string | null,
        notes: contact?.notes ?? '',
    });

    return (
        <form
            className="space-y-4"
            onSubmit={(event) => {
                event.preventDefault();
                const options = { preserveScroll: true, onSuccess: onDone };
                if (contact) form.put(`/contacts/${contact.id}`, options);
                else form.post('/contacts', options);
            }}
        >
            <div className="grid gap-4 sm:grid-cols-2">
                <Field label="First name" error={form.errors.first_name}>
                    <Input
                        placeholder="First name"
                        autoFocus
                        value={form.data.first_name}
                        onChange={(event) => form.setData('first_name', event.target.value)}
                        onBlur={() => form.validate('first_name')}
                    />
                </Field>
                <Field label="Last name" error={form.errors.last_name}>
                    <Input
                        placeholder="Last name"
                        value={form.data.last_name}
                        onChange={(event) => form.setData('last_name', event.target.value)}
                    />
                </Field>
                <Field label="Job title" error={form.errors.job_title}>
                    <Input
                        placeholder="Head of operations"
                        value={form.data.job_title}
                        onChange={(event) => form.setData('job_title', event.target.value)}
                    />
                </Field>
                <Field label="Owner" error={form.errors.owner_id}>
                    <Combobox
                        choices={lookups.members}
                        value={form.data.owner_id}
                        onChange={(value) => form.setData('owner_id', value)}
                    />
                </Field>
                <Field label="Email" error={form.errors.email}>
                    <Input
                        placeholder="name@company.co.ke"
                        type="email"
                        value={form.data.email}
                        onChange={(event) => form.setData('email', event.target.value)}
                    />
                </Field>
                <Field label="Phone" error={form.errors.phone}>
                    <Input
                        type="tel"
                        placeholder="+254"
                        value={form.data.phone}
                        onChange={(event) => form.setData('phone', event.target.value)}
                    />
                </Field>
                <Field label="Company" error={form.errors.company_id}>
                    <Combobox
                        choices={lookups.companies}
                        value={form.data.company_id}
                        onChange={(value) => form.setData('company_id', value)}
                    />
                </Field>
                {tenant.partners && (
                    <Field label="Works at partner" error={form.errors.partner_id}>
                        <Combobox
                            choices={lookups.partners}
                            value={form.data.partner_id}
                            onChange={(value) => form.setData('partner_id', value)}
                        />
                    </Field>
                )}
            </div>
            <Field label="Notes" error={form.errors.notes}>
                <Textarea
                    placeholder="Anything the team should know"
                    value={form.data.notes}
                    onChange={(event) => form.setData('notes', event.target.value)}
                />
            </Field>
            <Actions processing={form.processing} editing={Boolean(contact)} onCancel={onDone} />
        </form>
    );
}

export function PartnerForm({
    members,
    partner,
    onDone,
}: {
    members: Choice[];
    partner?: Partner;
    onDone: () => void;
}) {
    const tenant = useTenant();
    const form = useForm(partner ? 'put' : 'post', partner ? `/partners/${partner.id}` : '/partners', {
        name: partner?.name ?? '',
        status: partner?.status ?? ('prospect' as PartnerStatus),
        commission_percent: partner ? String(partner.commission_bps / 100) : '10',
        website: partner?.website ?? '',
        email: partner?.email ?? '',
        phone: partner?.phone ?? '',
        city: partner?.city ?? '',
        country: partner?.country ?? '',
        owner_id: (partner?.owner_id ?? tenant.user_id) as string | null,
        joined_on: partner?.joined_on ?? '',
        notes: partner?.notes ?? '',
    });

    return (
        <form
            className="space-y-4"
            onSubmit={(event) => {
                event.preventDefault();
                const options = { preserveScroll: true, onSuccess: onDone };
                if (partner) form.put(`/partners/${partner.id}`, options);
                else form.post('/partners', options);
            }}
        >
            <Field label="Name" error={form.errors.name}>
                <Input
                    placeholder="Partner company name"
                    autoFocus
                    value={form.data.name}
                    onChange={(event) => form.setData('name', event.target.value)}
                    onBlur={() => form.validate('name')}
                />
            </Field>
            <div className="grid gap-4 sm:grid-cols-2">
                <Field label="Status" error={form.errors.status}>
                    <Select
                        value={form.data.status}
                        onChange={(event) => form.setData('status', event.target.value as PartnerStatus)}
                    >
                        {partnerStatuses.map((status) => (
                            <option key={status} value={status} className="capitalize">
                                {status[0]?.toUpperCase() + status.slice(1)}
                            </option>
                        ))}
                    </Select>
                </Field>
                <Field
                    label="Default commission (%)"
                    error={form.errors.commission_percent}
                    hint="Applied to deals they bring in, unless a product overrides it"
                >
                    <Input
                        placeholder="10"
                        inputMode="decimal"
                        className="figure"
                        value={form.data.commission_percent}
                        onChange={(event) => form.setData('commission_percent', event.target.value)}
                    />
                </Field>
                <Field label="Partner manager" error={form.errors.owner_id}>
                    <Combobox
                        choices={members}
                        value={form.data.owner_id}
                        onChange={(value) => form.setData('owner_id', value)}
                    />
                </Field>
                <Field label="Partner since" error={form.errors.joined_on}>
                    <Input
                        placeholder="Pick a date"
                        type="date"
                        value={form.data.joined_on}
                        onChange={(event) => form.setData('joined_on', event.target.value)}
                    />
                </Field>
                <Field label="Email" error={form.errors.email}>
                    <Input
                        placeholder="hello@partner.co.ke"
                        type="email"
                        value={form.data.email}
                        onChange={(event) => form.setData('email', event.target.value)}
                    />
                </Field>
                <Field label="Phone" error={form.errors.phone}>
                    <Input
                        type="tel"
                        placeholder="+254"
                        value={form.data.phone}
                        onChange={(event) => form.setData('phone', event.target.value)}
                    />
                </Field>
                <Field label="Website" error={form.errors.website}>
                    <Input
                        placeholder="https://"
                        value={form.data.website}
                        onChange={(event) => form.setData('website', event.target.value)}
                    />
                </Field>
                <div className="grid grid-cols-[1fr_5rem] gap-3">
                    <Field label="City" error={form.errors.city}>
                        <Input
                            placeholder="Nairobi"
                            value={form.data.city}
                            onChange={(event) => form.setData('city', event.target.value)}
                        />
                    </Field>
                    <Field label="Country" error={form.errors.country}>
                        <Input
                            placeholder="KE"
                            maxLength={2}
                            className="figure uppercase"
                            value={form.data.country}
                            onChange={(event) => form.setData('country', event.target.value.toUpperCase())}
                        />
                    </Field>
                </div>
            </div>
            <Field label="Notes" error={form.errors.notes}>
                <Textarea
                    placeholder="Territory, terms, who to call"
                    value={form.data.notes}
                    onChange={(event) => form.setData('notes', event.target.value)}
                />
            </Field>
            <Actions processing={form.processing} editing={Boolean(partner)} onCancel={onDone} />
        </form>
    );
}

export function ProductForm({ product, onDone }: { product?: Product; onDone: () => void }) {
    const tenant = useTenant();
    const form = useForm(product ? 'put' : 'post', product ? `/products/${product.id}` : '/products', {
        name: product?.name ?? '',
        code: product?.code ?? '',
        description: product?.description ?? '',
        price: product ? toMajor(product.price_minor, product.currency) : '',
        billing_period: product?.billing_period ?? ('monthly' as BillingPeriod),
    });

    return (
        <form
            className="space-y-4"
            onSubmit={(event) => {
                event.preventDefault();
                const options = { preserveScroll: true, onSuccess: onDone };
                if (product) form.put(`/products/${product.id}`, options);
                else form.post('/products', options);
            }}
        >
            <div className="grid gap-4 sm:grid-cols-[1fr_10rem]">
                <Field label="Name" error={form.errors.name}>
                    <Input
                        placeholder="Product name"
                        autoFocus
                        value={form.data.name}
                        onChange={(event) => form.setData('name', event.target.value)}
                        onBlur={() => form.validate('name')}
                    />
                </Field>
                <Field label="Code" error={form.errors.code}>
                    <Input
                        placeholder="SKU-001"
                        className="figure uppercase"
                        value={form.data.code}
                        onChange={(event) => form.setData('code', event.target.value.toUpperCase())}
                        onBlur={() => form.validate('code')}
                    />
                </Field>
            </div>
            <div className="grid gap-4 sm:grid-cols-2">
                <Field label={`Price (${currencySymbol(tenant.currency)})`} error={form.errors.price}>
                    <Input
                        placeholder="0.00"
                        inputMode="decimal"
                        className="figure"
                        value={form.data.price}
                        onChange={(event) => form.setData('price', event.target.value)}
                    />
                </Field>
                <Field label="Billed" error={form.errors.billing_period}>
                    <Select
                        value={form.data.billing_period}
                        onChange={(event) => form.setData('billing_period', event.target.value as BillingPeriod)}
                    >
                        {billingPeriods.map((period) => (
                            <option key={period.value} value={period.value}>
                                {period.label}
                            </option>
                        ))}
                    </Select>
                </Field>
            </div>
            <Field label="Description" error={form.errors.description}>
                <Textarea
                    placeholder="What the customer gets"
                    value={form.data.description}
                    onChange={(event) => form.setData('description', event.target.value)}
                />
            </Field>
            <Actions processing={form.processing} editing={Boolean(product)} onCancel={onDone} />
        </form>
    );
}
