import { Head, useForm, usePage } from '@inertiajs/react';
import { Download, Plus } from 'lucide-react';
import { useState } from 'react';
import {
    Badge,
    Button,
    Dialog,
    Empty,
    Field,
    Input,
    Panel,
    Readout,
    ReadoutGrid,
    StatusBadge,
    Table,
    Td,
    Textarea,
    Th,
} from '@/components/ui';
import { currencySymbol, date, money, percent, plural } from '@/lib/format';
import type { DealStatus } from '@/types';

interface Props {
    deals: Array<{
        id: string;
        title: string;
        organization: string | null;
        stage: string;
        status: DealStatus;
        value_minor: number;
        base_value_minor: number;
        currency: string;
        expected_close_on: string | null;
    }>;
    commissions: Array<{
        id: string;
        deal: string;
        base_minor: number;
        rate_bps: number;
        amount_minor: number;
        currency: string;
        status: string;
        reference: string | null;
        created_at: string;
        paid_at: string | null;
    }>;
    totals: Record<string, number>;
    registrations: Array<{
        id: string;
        company_name: string;
        contact_name: string;
        estimated_value_minor: number;
        currency: string;
        status: 'pending' | 'approved' | 'rejected';
        decision_note: string | null;
        created_at: string;
    }>;
}

export default function PortalHome({ deals, commissions, totals, registrations }: Props) {
    const portal = usePage().props.portal as { slug: string; currency: string };
    const [registering, setRegistering] = useState(false);
    const currency = portal.currency;
    const open = deals.filter((deal) => deal.status === 'open');

    return (
        <>
            <Head title="Partner portal" />
            <div className="space-y-4 p-4 sm:p-6">
                <div className="flex flex-wrap items-center justify-between gap-2">
                    <h1 className="font-display text-2xl font-semibold">Your business</h1>
                    <Button tone="primary" icon={<Plus />} onClick={() => setRegistering(true)}>
                        Register a deal
                    </Button>
                </div>
                <ReadoutGrid columns={4}>
                    <Readout
                        label="Open pipeline"
                        value={money(
                            open.reduce((sum, deal) => sum + deal.base_value_minor, 0),
                            currency,
                            { compact: true },
                        )}
                        detail={plural(open.length, 'deal')}
                    />
                    <Readout label="Commission accrued" value={money(totals.accrued ?? 0, currency)} />
                    <Readout
                        label="Approved, to be paid"
                        value={money(totals.approved ?? 0, currency)}
                        tone="warning"
                    />
                    <Readout label="Paid" value={money(totals.paid ?? 0, currency)} tone="success" />
                </ReadoutGrid>

                <Panel title="Deals you brought in" flush>
                    {deals.length === 0 ? (
                        <Empty title="No deals yet">Register a deal to get started.</Empty>
                    ) : (
                        <Table>
                            <thead>
                                <tr>
                                    <Th>Deal</Th>
                                    <Th>Stage</Th>
                                    <Th>Status</Th>
                                    <Th>Expected close</Th>
                                    <Th align="right">Value</Th>
                                </tr>
                            </thead>
                            <tbody>
                                {deals.map((deal) => (
                                    <tr key={deal.id}>
                                        <Td>
                                            <span className="font-medium">{deal.title}</span>
                                            {deal.organization && (
                                                <span className="block text-xs text-muted-foreground">
                                                    {deal.organization}
                                                </span>
                                            )}
                                        </Td>
                                        <Td className="text-muted-foreground">{deal.stage}</Td>
                                        <Td>
                                            <StatusBadge status={deal.status} />
                                        </Td>
                                        <Td className="figure text-xs">{date(deal.expected_close_on)}</Td>
                                        <Td align="right" className="figure">
                                            {money(deal.value_minor, deal.currency)}
                                        </Td>
                                    </tr>
                                ))}
                            </tbody>
                        </Table>
                    )}
                </Panel>

                <div className="grid gap-4 lg:grid-cols-2">
                    <Panel
                        title="Commission statement"
                        flush
                        actions={
                            <a
                                href={`/p/${portal.slug}/statement`}
                                className="inline-flex h-8 items-center gap-1.5 rounded-md px-2.5 text-xs font-medium hover:bg-accent [&_svg]:size-3.5"
                            >
                                <Download /> CSV
                            </a>
                        }
                    >
                        {commissions.length === 0 ? (
                            <Empty title="No commission yet">It accrues when a deal you brought in is won.</Empty>
                        ) : (
                            <ul>
                                {commissions.map((row) => (
                                    <li
                                        key={row.id}
                                        className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                                    >
                                        <div className="min-w-0 flex-1">
                                            <p className="truncate text-sm">{row.deal}</p>
                                            <p className="figure text-[11px] text-muted-foreground">
                                                {percent(row.rate_bps)} of {money(row.base_minor, row.currency)} -{' '}
                                                {date(row.created_at)}
                                                {row.reference && ` - ref ${row.reference}`}
                                            </p>
                                        </div>
                                        <span className="figure text-sm">{money(row.amount_minor, row.currency)}</span>
                                        <Badge
                                            tone={
                                                row.status === 'paid'
                                                    ? 'success'
                                                    : row.status === 'approved'
                                                      ? 'warning'
                                                      : 'neutral'
                                            }
                                        >
                                            {row.status}
                                        </Badge>
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>
                    <Panel title="Registrations" flush>
                        {registrations.length === 0 ? (
                            <Empty title="Nothing registered yet" />
                        ) : (
                            <ul>
                                {registrations.map((registration) => (
                                    <li
                                        key={registration.id}
                                        className="border-b border-rule px-4 py-2.5 last:border-0"
                                    >
                                        <p className="flex items-center justify-between gap-2 text-sm">
                                            <span className="truncate font-medium">{registration.company_name}</span>
                                            <Badge
                                                tone={
                                                    registration.status === 'approved'
                                                        ? 'success'
                                                        : registration.status === 'rejected'
                                                          ? 'destructive'
                                                          : 'primary'
                                                }
                                            >
                                                {registration.status}
                                            </Badge>
                                        </p>
                                        <p className="text-xs text-muted-foreground">
                                            {registration.contact_name} - {date(registration.created_at)}
                                            {registration.estimated_value_minor > 0 &&
                                                ` - ${money(registration.estimated_value_minor, registration.currency)}`}
                                        </p>
                                        {registration.decision_note && (
                                            <p className="text-xs">{registration.decision_note}</p>
                                        )}
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>
                </div>
            </div>
            <Dialog open={registering} onClose={() => setRegistering(false)} title="Register a deal">
                {registering && (
                    <RegistrationForm slug={portal.slug} currency={currency} onDone={() => setRegistering(false)} />
                )}
            </Dialog>
        </>
    );
}

function RegistrationForm({ slug, currency, onDone }: { slug: string; currency: string; onDone: () => void }) {
    const form = useForm({
        company_name: '',
        contact_name: '',
        contact_email: '',
        contact_phone: '',
        estimated_value: '',
        expected_close_on: '',
        notes: '',
    });

    return (
        <form
            className="grid gap-3 sm:grid-cols-2"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) =>
                    Object.fromEntries(Object.entries(data).map(([key, value]) => [key, value || null])),
                );
                form.post(`/p/${slug}/registrations`, { preserveScroll: true, onSuccess: onDone });
            }}
        >
            <Field label="Company" error={form.errors.company_name} className="sm:col-span-2">
                <Input
                    placeholder="Company name"
                    autoFocus
                    value={form.data.company_name}
                    onChange={(event) => form.setData('company_name', event.target.value)}
                />
            </Field>
            <Field label="Contact person" error={form.errors.contact_name}>
                <Input
                    placeholder="Grace Atieno"
                    value={form.data.contact_name}
                    onChange={(event) => form.setData('contact_name', event.target.value)}
                />
            </Field>
            <Field label="Their email" error={form.errors.contact_email}>
                <Input
                    placeholder="grace@company.co.ke"
                    type="email"
                    value={form.data.contact_email}
                    onChange={(event) => form.setData('contact_email', event.target.value)}
                />
            </Field>
            <Field label="Their phone" error={form.errors.contact_phone}>
                <Input
                    placeholder="+254 712 345 678"
                    type="tel"
                    value={form.data.contact_phone}
                    onChange={(event) => form.setData('contact_phone', event.target.value)}
                />
            </Field>
            <Field label={`Estimated value (${currencySymbol(currency)})`} error={form.errors.estimated_value}>
                <Input
                    placeholder="300000"
                    inputMode="decimal"
                    value={form.data.estimated_value}
                    onChange={(event) => form.setData('estimated_value', event.target.value)}
                />
            </Field>
            <Field label="Expected close" error={form.errors.expected_close_on}>
                <Input
                    placeholder="Pick a date"
                    type="date"
                    value={form.data.expected_close_on}
                    onChange={(event) => form.setData('expected_close_on', event.target.value)}
                />
            </Field>
            <Field label="What do they need?" error={form.errors.notes} className="sm:col-span-2">
                <Textarea
                    placeholder="What they want to buy, and when"
                    value={form.data.notes}
                    onChange={(event) => form.setData('notes', event.target.value)}
                />
            </Field>
            <div className="flex justify-end sm:col-span-2">
                <Button type="submit" tone="primary" loading={form.processing}>
                    Send registration
                </Button>
            </div>
        </form>
    );
}
