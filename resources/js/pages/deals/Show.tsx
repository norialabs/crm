import { Head, Link, router, useForm } from '@inertiajs/react';
import { Check, Pencil, Plus, RotateCcw, Trash2, Trophy, X } from 'lucide-react';
import { useState } from 'react';
import { Composer, Timeline } from '@/components/activity';
import { DealForm } from '@/components/forms';
import {
    Badge,
    Button,
    ConfirmButton,
    Dialog,
    Empty,
    Field,
    FieldAction,
    Input,
    PageHeader,
    Panel,
    Select,
    StatusBadge,
    Table,
    Td,
    Th,
    cx,
} from '@/components/ui';
import { ago, date, dateTime, fullName, lineTotal, money, percent, toMajor } from '@/lib/format';
import { useTenant } from '@/layouts';
import { HealthBadge } from '@/components/assistant';
import { RecordPanels } from '@/components/records';
import type { Extras, Activity, Commission, Deal, DealLine, Lookups, Quote, StageChange } from '@/types';
import { quoteTone } from '@/pages/quotes/Show';

interface Props {
    extras: Extras;
    quotes: Quote[];
    deal: Deal;
    lines: DealLine[];
    history: StageChange[];
    stage_names: Record<string, string>;
    activities: Activity[];
    commissions: Commission[];
    lookups: Lookups;
}

export default function DealShow({
    deal,
    lines,
    history,
    stage_names,
    activities,
    commissions,
    lookups,
    extras,
    quotes,
}: Props) {
    const tenant = useTenant();
    const [editing, setEditing] = useState(false);
    const [losing, setLosing] = useState(false);
    const stages = lookups.pipelines.find((pipeline) => pipeline.id === deal.pipeline_id)?.stages ?? [];
    const currentIndex = stages.findIndex((stage) => stage.id === deal.pipeline_stage_id);
    const open = deal.status === 'open';

    return (
        <>
            <Head title={deal.title} />
            <PageHeader
                eyebrow={
                    <Link href={tenant.path(`/deals?pipeline=${deal.pipeline_id}`)} className="hover:text-foreground">
                        {deal.pipeline?.name ?? 'Deals'}
                    </Link>
                }
                title={
                    <span className="flex items-center gap-3">
                        {deal.title} <StatusBadge status={deal.status} />
                        {deal.status === 'open' && (
                            <HealthBadge score={deal.health_score} reasons={deal.health_reasons} />
                        )}
                    </span>
                }
                actions={
                    <>
                        <span className="figure mr-2 text-xl font-medium">
                            {money(deal.value_minor, deal.currency)}
                        </span>
                        {open ? (
                            <>
                                <Button
                                    tone="primary"
                                    icon={<Trophy />}
                                    onClick={() =>
                                        router.post(
                                            tenant.path(`/deals/${deal.id}/outcome`),
                                            { outcome: 'won' },
                                            { preserveScroll: true },
                                        )
                                    }
                                >
                                    Won
                                </Button>
                                <Button icon={<X />} onClick={() => setLosing(true)}>
                                    Lost
                                </Button>
                            </>
                        ) : (
                            <Button
                                icon={<RotateCcw />}
                                onClick={() =>
                                    router.delete(tenant.path(`/deals/${deal.id}/outcome`), { preserveScroll: true })
                                }
                            >
                                Reopen
                            </Button>
                        )}
                        <Button tone="ghost" icon={<Pencil />} onClick={() => setEditing(true)}>
                            Edit
                        </Button>
                    </>
                }
            >
                <ol className="flex overflow-x-auto rounded-md border bg-card">
                    {stages.map((stage, index) => {
                        const reached = index <= currentIndex;
                        const current = index === currentIndex;

                        return (
                            <li key={stage.id} className="min-w-28 flex-1">
                                <button
                                    disabled={!open || current}
                                    onClick={() =>
                                        router.put(
                                            tenant.path(`/deals/${deal.id}/stage`),
                                            { pipeline_stage_id: stage.id },
                                            { preserveScroll: true },
                                        )
                                    }
                                    className={cx(
                                        'flex h-10 w-full items-center justify-center gap-1.5 border-r px-3 text-xs font-medium transition-colors last:border-r-0',
                                        current && open && 'bg-primary text-primary-foreground',
                                        current && deal.status === 'won' && 'bg-success text-white',
                                        current && deal.status === 'lost' && 'bg-destructive/80 text-white',
                                        !current && reached && 'bg-primary/10 text-primary',
                                        !current && !reached && 'text-muted-foreground',
                                        open && !current && 'hover:bg-accent hover:text-foreground',
                                    )}
                                >
                                    {reached && !current && <Check className="size-3" />}
                                    <span className="truncate">{stage.name}</span>
                                </button>
                            </li>
                        );
                    })}
                </ol>
                {deal.status === 'lost' && deal.lost_reason && (
                    <p className="text-sm text-muted-foreground">
                        Lost {ago(deal.closed_at)}: <span className="text-foreground">{deal.lost_reason}</span>
                    </p>
                )}
            </PageHeader>

            <div className="grid gap-4 p-4 sm:p-6 xl:grid-cols-[1fr_22rem]">
                <div className="min-w-0 space-y-4">
                    <Panel title="Log activity">
                        <Composer
                            links={{
                                deal_id: deal.id,
                                organization_id: deal.organization_id,
                                contact_id: deal.contact_id,
                            }}
                            members={lookups.members}
                        />
                    </Panel>
                    <Lines deal={deal} lines={lines} lookups={lookups} />
                    <Panel title="Timeline" note={`${activities.length} entries`}>
                        <Timeline activities={activities} />
                    </Panel>
                </div>

                <aside className="space-y-4">
                    <QuotesPanel deal={deal} quotes={quotes} />
                    <RecordPanels entity="deal" id={deal.id} extras={extras} lookups={lookups} />
                    <Panel title="Details" flush>
                        <dl className="divide-y divide-rule text-sm">
                            <Detail label="Organization">
                                {deal.organization ? (
                                    <Link
                                        href={tenant.path(`/organizations/${deal.organization.id}`)}
                                        className="hover:text-primary"
                                    >
                                        {deal.organization.name}
                                    </Link>
                                ) : (
                                    '-'
                                )}
                            </Detail>
                            <Detail label="Contact">
                                {deal.contact ? (
                                    <Link
                                        href={tenant.path(`/contacts/${deal.contact.id}`)}
                                        className="hover:text-primary"
                                    >
                                        {fullName(deal.contact)}
                                    </Link>
                                ) : (
                                    '-'
                                )}
                            </Detail>
                            <Detail label="Source">
                                {deal.partner ? (
                                    <Link
                                        href={tenant.path(`/partners/${deal.partner.id}`)}
                                        className="hover:text-primary"
                                    >
                                        {deal.partner.name}
                                    </Link>
                                ) : (
                                    'Direct'
                                )}
                            </Detail>
                            <Detail label="Owner">{deal.owner?.name}</Detail>
                            <Detail label="Expected close">
                                <span className="figure">{date(deal.expected_close_on)}</span>
                            </Detail>
                            <Detail label="In stage since">
                                <span className="figure">{dateTime(deal.stage_entered_at, tenant.timezone)}</span>
                            </Detail>
                            <Detail label="Created">
                                <span className="figure">{date(deal.created_at, tenant.timezone)}</span>
                            </Detail>
                        </dl>
                        {deal.description && (
                            <p className="border-t px-4 py-3 text-sm whitespace-pre-line text-muted-foreground">
                                {deal.description}
                            </p>
                        )}
                    </Panel>

                    {(deal.partner || commissions.length > 0) && (
                        <Panel title="Partner commission" flush>
                            {commissions.length === 0 ? (
                                <p className="px-4 py-3 text-sm text-muted-foreground">
                                    Accrues when the deal is won, at the partner's rates.
                                </p>
                            ) : (
                                <ul>
                                    {commissions.map((commission) => (
                                        <li
                                            key={commission.id}
                                            className="flex items-center justify-between border-b border-rule px-4 py-2.5 last:border-0"
                                        >
                                            <div>
                                                <span className="figure text-sm">
                                                    {money(commission.amount_minor, commission.currency)}
                                                </span>
                                                <span className="ml-2 text-xs text-muted-foreground">
                                                    {percent(commission.rate_bps)} of{' '}
                                                    {money(commission.base_minor, commission.currency, {
                                                        compact: true,
                                                    })}
                                                </span>
                                            </div>
                                            <Badge
                                                tone={
                                                    commission.status === 'paid'
                                                        ? 'success'
                                                        : commission.status === 'void'
                                                          ? 'neutral'
                                                          : 'warning'
                                                }
                                            >
                                                {commission.status}
                                            </Badge>
                                        </li>
                                    ))}
                                </ul>
                            )}
                        </Panel>
                    )}

                    <Panel title="Stage history" flush>
                        <ol className="text-sm">
                            {history.map((change) => (
                                <li key={change.id} className="border-b border-rule px-4 py-2.5 last:border-0">
                                    <p>{describeChange(change, stage_names)}</p>
                                    <p className="figure text-[11px] text-muted-foreground">
                                        {change.changer.name} - {dateTime(change.changed_at, tenant.timezone)}
                                    </p>
                                </li>
                            ))}
                        </ol>
                    </Panel>

                    <div className="flex justify-end">
                        <ConfirmButton
                            icon={<Trash2 />}
                            onConfirm={() => router.delete(tenant.path(`/deals/${deal.id}`))}
                        >
                            Delete
                        </ConfirmButton>
                    </div>
                </aside>
            </div>

            <Dialog open={editing} onClose={() => setEditing(false)} title="Edit deal" side>
                <DealForm lookups={lookups} deal={deal} onDone={() => setEditing(false)} />
            </Dialog>
            <LoseDialog deal={deal} open={losing} onClose={() => setLosing(false)} />
        </>
    );
}

function describeChange(change: StageChange, names: Record<string, string>): string {
    const to = names[change.to_stage_id] ?? 'a stage';

    if (change.from_status === null) return `Opened in ${to}`;
    if (change.to_status === 'won' && change.from_status !== 'won') return 'Marked won';
    if (change.to_status === 'lost' && change.from_status !== 'lost') return 'Marked lost';
    if (change.to_status === 'open' && change.from_status !== 'open') return `Reopened in ${to}`;

    const from = change.from_stage_id ? (names[change.from_stage_id] ?? 'a stage') : 'nowhere';
    return `${from} to ${to}`;
}

function Detail({ label, children }: { label: string; children: React.ReactNode }) {
    return (
        <div className="grid grid-cols-[8rem_1fr] gap-2 px-4 py-2.5">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="min-w-0 truncate">{children}</dd>
        </div>
    );
}

function LoseDialog({ deal, open, onClose }: { deal: Deal; open: boolean; onClose: () => void }) {
    const tenant = useTenant();
    const form = useForm({ outcome: 'lost', lost_reason: '' });
    const reasons = ['Price', 'Went with a competitor', 'No budget', 'No decision', 'Timing', 'Not a fit'];

    return (
        <Dialog open={open} onClose={onClose} title="Mark as lost">
            <form
                className="space-y-4"
                onSubmit={(event) => {
                    event.preventDefault();
                    form.post(tenant.path(`/deals/${deal.id}/outcome`), { preserveScroll: true, onSuccess: onClose });
                }}
            >
                <div className="flex flex-wrap gap-1.5">
                    {reasons.map((reason) => (
                        <button
                            key={reason}
                            type="button"
                            onClick={() => form.setData('lost_reason', reason)}
                            className={cx(
                                'h-8 rounded-md border px-2.5 text-xs',
                                form.data.lost_reason === reason
                                    ? 'border-primary bg-primary/10 text-primary'
                                    : 'hover:bg-accent',
                            )}
                        >
                            {reason}
                        </button>
                    ))}
                </div>
                <Field label="Reason" error={form.errors.lost_reason}>
                    <Input
                        placeholder="Why it was lost"
                        autoFocus
                        value={form.data.lost_reason}
                        onChange={(event) => form.setData('lost_reason', event.target.value)}
                    />
                </Field>
                <div className="flex justify-end gap-2">
                    <Button tone="ghost" onClick={onClose}>
                        Cancel
                    </Button>
                    <Button type="submit" tone="danger" icon={<X />} loading={form.processing}>
                        Lost
                    </Button>
                </div>
            </form>
        </Dialog>
    );
}

function Lines({ deal, lines, lookups }: { deal: Deal; lines: DealLine[]; lookups: Lookups }) {
    const tenant = useTenant();
    const [adding, setAdding] = useState(false);
    const form = useForm({ product_id: '', quantity: '1', unit_price: '', discount_percent: '' });
    const total = lines.reduce((sum, line) => sum + lineTotal(line), 0);

    const pickProduct = (productId: string) => {
        const product = lookups.products.find((entry) => entry.id === productId);
        form.setData((data) => ({
            ...data,
            product_id: productId,
            unit_price: product ? toMajor(product.price_minor, product.currency) : '',
        }));
    };

    return (
        <Panel
            title="Products"
            note={lines.length > 0 ? 'The deal value follows these lines' : undefined}
            flush
            actions={
                !adding &&
                lookups.products.length > 0 && (
                    <Button size="sm" icon={<Plus />} onClick={() => setAdding(true)}>
                        Add line
                    </Button>
                )
            }
        >
            {lines.length === 0 && !adding ? (
                <Empty title="No products on this deal">
                    {lookups.products.length > 0
                        ? 'Add the products being sold and the deal value adds itself up.'
                        : 'Add products to the catalogue to itemise deals.'}
                </Empty>
            ) : (
                <Table>
                    <thead>
                        <tr>
                            <Th>Product</Th>
                            <Th align="right">Qty</Th>
                            <Th align="right">Unit price</Th>
                            <Th align="right">Discount</Th>
                            <Th align="right">Total</Th>
                            <Th />
                        </tr>
                    </thead>
                    <tbody>
                        {lines.map((line) => (
                            <tr key={line.id}>
                                <Td>
                                    {line.product.name}
                                    <span className="figure ml-2 text-xs text-muted-foreground">
                                        {line.product.code}
                                    </span>
                                </Td>
                                <Td align="right" className="figure">
                                    {line.quantity}
                                </Td>
                                <Td align="right" className="figure">
                                    {money(line.unit_price_minor, line.currency)}
                                </Td>
                                <Td align="right" className="figure text-muted-foreground">
                                    {line.discount_bps > 0 ? percent(line.discount_bps) : '-'}
                                </Td>
                                <Td align="right" className="figure">
                                    {money(lineTotal(line), line.currency)}
                                </Td>
                                <Td align="right">
                                    <ConfirmButton
                                        icon={<X />}
                                        aria-label="Remove line"
                                        onConfirm={() =>
                                            router.delete(tenant.path(`/deals/${deal.id}/products/${line.id}`), {
                                                preserveScroll: true,
                                            })
                                        }
                                    />
                                </Td>
                            </tr>
                        ))}
                        {lines.length > 0 && (
                            <tr>
                                <Td className="font-medium">Total</Td>
                                <Td />
                                <Td />
                                <Td />
                                <Td align="right" className="figure font-medium">
                                    {money(total, deal.currency)}
                                </Td>
                                <Td />
                            </tr>
                        )}
                    </tbody>
                </Table>
            )}
            {adding && (
                <form
                    className="grid gap-3 border-t p-4 sm:grid-cols-[1fr_5rem_8rem_6rem_auto] sm:items-start"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.transform((data) => ({
                            ...data,
                            unit_price: data.unit_price || null,
                            discount_percent: data.discount_percent || null,
                        }));
                        form.post(tenant.path(`/deals/${deal.id}/products`), {
                            preserveScroll: true,
                            onSuccess: () => {
                                form.reset();
                                setAdding(false);
                            },
                        });
                    }}
                >
                    <Field label="Product" error={form.errors.product_id}>
                        <Select value={form.data.product_id} onChange={(event) => pickProduct(event.target.value)}>
                            <option value="">Choose</option>
                            {lookups.products.map((product) => (
                                <option key={product.id} value={product.id}>
                                    {product.label} ({product.code})
                                </option>
                            ))}
                        </Select>
                    </Field>
                    <Field label="Qty" error={form.errors.quantity}>
                        <Input
                            placeholder="1"
                            inputMode="numeric"
                            className="figure"
                            value={form.data.quantity}
                            onChange={(event) => form.setData('quantity', event.target.value)}
                        />
                    </Field>
                    <Field label="Unit price" error={form.errors.unit_price}>
                        <Input
                            placeholder="List price"
                            inputMode="decimal"
                            className="figure"
                            value={form.data.unit_price}
                            onChange={(event) => form.setData('unit_price', event.target.value)}
                        />
                    </Field>
                    <Field label="Discount %" error={form.errors.discount_percent}>
                        <Input
                            placeholder="0"
                            inputMode="decimal"
                            className="figure"
                            value={form.data.discount_percent}
                            onChange={(event) => form.setData('discount_percent', event.target.value)}
                        />
                    </Field>
                    <FieldAction>
                        <Button tone="ghost" onClick={() => setAdding(false)}>
                            Cancel
                        </Button>
                        <Button
                            type="submit"
                            tone="primary"
                            icon={<Plus />}
                            loading={form.processing}
                            disabled={!form.data.product_id}
                        >
                            Add
                        </Button>
                    </FieldAction>
                </form>
            )}
        </Panel>
    );
}

function QuotesPanel({ deal, quotes }: { deal: Deal; quotes: Quote[] }) {
    const tenant = useTenant();
    const forecastLabels = { pipeline: 'Pipeline', best_case: 'Best case', commit: 'Commit', omitted: 'Omitted' };

    return (
        <Panel
            title="Quotes"
            flush
            actions={
                <Button size="sm" icon={<Plus />} onClick={() => router.post(tenant.path(`/deals/${deal.id}/quotes`))}>
                    New quote
                </Button>
            }
        >
            {quotes.length === 0 ? (
                <p className="px-4 py-3 text-sm text-muted-foreground">Draft a quote from this deal's products.</p>
            ) : (
                <ul>
                    {quotes.map((quote) => (
                        <li
                            key={quote.id}
                            className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                        >
                            <Link
                                href={tenant.path(`/quotes/${quote.id}`)}
                                className="min-w-0 flex-1 text-sm hover:text-primary"
                            >
                                <span className="figure">Q-{String(quote.number).padStart(4, '0')}</span>{' '}
                                <span className="text-muted-foreground">{quote.title}</span>
                            </Link>
                            <span className="figure text-xs">
                                {money(quote.total_minor, quote.currency, { compact: true })}
                            </span>
                            <Badge tone={quoteTone(quote.status)}>{quote.status}</Badge>
                        </li>
                    ))}
                </ul>
            )}
            {deal.status === 'open' && (
                <div className="flex items-center justify-between gap-2 border-t px-4 py-2.5">
                    <span className="text-xs text-muted-foreground">Forecast</span>
                    <div className="w-36">
                        <Select
                            className="h-8"
                            value={deal.forecast_category ?? ''}
                            onChange={(event) =>
                                router.put(
                                    tenant.path(`/deals/${deal.id}/forecast`),
                                    { category: event.target.value || null },
                                    { preserveScroll: true },
                                )
                            }
                        >
                            <option value="">From the stage</option>
                            {Object.entries(forecastLabels).map(([value, label]) => (
                                <option key={value} value={value}>
                                    {label}
                                </option>
                            ))}
                        </Select>
                    </div>
                </div>
            )}
        </Panel>
    );
}
