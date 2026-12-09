import { Head, Link, router, useForm } from '@inertiajs/react';
import {
    ArrowRightLeft,
    Building2,
    Check,
    Mail,
    Pencil,
    Phone,
    Plus,
    RotateCcw,
    Trash2,
    Trophy,
    X,
} from 'lucide-react';
import { useState } from 'react';
import { DealForm } from '@/components/forms';
import {
    ActionsTd,
    ActionsTh,
    Avatar,
    Badge,
    Button,
    Dialog,
    Empty,
    Field,
    FieldAction,
    Input,
    PageHeader,
    Panel,
    RowActions,
    Select,
    StatusBadge,
    Table,
    Td,
    Th,
    cx,
} from '@/components/ui';
import { ago, date, dateTime, fullName, lineTotal, money, percent, toMajor } from '@/lib/format';
import { useShared, useTenant } from '@/layouts';
import { HealthBadge } from '@/components/assistant';
import { CloseDialog, RecordPage, RetroPanel } from '@/components/records';
import type { Extras, Activity, Commission, Deal, DealLine, Lookups, ObjectType, Quote, StageChange } from '@/types';
import { quoteTone } from '@/pages/quotes/Show';
import { PhoneLinks } from '@/components/messages';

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
    const { object_types } = useShared();
    const recordTypes = object_types ?? [];
    const [editing, setEditing] = useState(false);
    const [closing, setClosing] = useState<'won' | 'lost' | null>(null);
    const [creatingRecord, setCreatingRecord] = useState(false);
    const stages = lookups.pipelines.find((pipeline) => pipeline.id === deal.pipeline_id)?.stages ?? [];
    const currentIndex = stages.findIndex((stage) => stage.id === deal.pipeline_stage_id);
    const open = deal.status === 'open';

    return (
        <>
            <Head title={deal.title} />
            <PageHeader
                eyebrow={
                    <Link href={`/deals?pipeline=${deal.pipeline_id}`} className="hover:text-foreground">
                        {deal.pipeline?.name ?? 'Deals'}
                    </Link>
                }
                title={
                    <span className="flex flex-wrap items-center gap-x-3 gap-y-1 whitespace-normal">
                        {deal.title} <StatusBadge status={deal.status} />
                        {deal.status === 'open' && (
                            <HealthBadge score={deal.health_score} reasons={deal.health_reasons} />
                        )}
                    </span>
                }
                actions={
                    <>
                        <span className="figure mr-auto text-lg font-medium sm:mr-2 sm:text-xl">
                            {money(deal.value_minor, deal.currency)}
                        </span>
                        {open ? (
                            <>
                                <Button tone="primary" icon={<Trophy />} onClick={() => setClosing('won')}>
                                    Won
                                </Button>
                                <Button icon={<X />} onClick={() => setClosing('lost')}>
                                    Lost
                                </Button>
                            </>
                        ) : (
                            <>
                                {deal.status === 'won' && recordTypes.length > 0 && (
                                    <Button icon={<Plus />} onClick={() => setCreatingRecord(true)}>
                                        New record
                                    </Button>
                                )}
                                <Button
                                    icon={<RotateCcw />}
                                    onClick={() => router.delete(`/deals/${deal.id}/outcome`, { preserveScroll: true })}
                                >
                                    Reopen
                                </Button>
                            </>
                        )}
                        <RowActions
                            variant="page"
                            actions={[
                                { label: 'Edit', icon: Pencil, onSelect: () => setEditing(true) },
                                ...(recordTypes.length > 0
                                    ? [
                                          {
                                              label: 'Create linked record',
                                              icon: Plus,
                                              onSelect: () => setCreatingRecord(true),
                                          },
                                      ]
                                    : []),
                                {
                                    label: 'Delete',
                                    icon: Trash2,
                                    destructive: true,
                                    onSelect: () => router.delete(`/deals/${deal.id}`),
                                    confirm: {
                                        title: `Delete ${deal.title}?`,
                                        description: 'It moves to Settings, Deleted, where you can restore it.',
                                        confirmLabel: 'Delete',
                                    },
                                },
                            ]}
                        />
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
                                    type="button"
                                    aria-current={current ? 'step' : undefined}
                                    disabled={!open || current}
                                    onClick={() =>
                                        router.put(
                                            `/deals/${deal.id}/stage`,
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
                {deal.status !== 'open' && (deal.lost_reason || deal.won_reason) && (
                    <p className="text-sm text-muted-foreground">
                        {deal.status === 'won' ? 'Won' : 'Lost'} {ago(deal.closed_at)}:{' '}
                        <span className="text-foreground">{deal.won_reason ?? deal.lost_reason}</span>
                    </p>
                )}
            </PageHeader>

            <RecordPage
                entity="deal"
                name={deal.title}
                phone={deal.contact?.phone ?? deal.company?.phone}
                id={deal.id}
                extras={{
                    ...extras,
                    history: extras.history.filter(
                        (event) => !stageEvents.has(event.type.slice(event.type.indexOf('.') + 1)),
                    ),
                }}
                lookups={lookups}
                activities={activities}
                links={{ deal_id: deal.id, company_id: deal.company_id, contact_id: deal.contact_id }}
                history={history.map((change) => ({
                    id: change.id,
                    at: change.changed_at,
                    node: <StageChangeItem change={change} names={stage_names} />,
                }))}
                side={
                    <>
                        <SummaryPanel deal={deal} stage={stages[currentIndex]} />
                        <PeoplePanel deal={deal} />
                        {tenant.partners && (deal.partner || commissions.length > 0) && (
                            <CommissionPanel commissions={commissions} />
                        )}
                    </>
                }
                main={
                    <>
                        {deal.status !== 'open' && <RetroPanel retro={extras.retro} outcome={deal.status} />}
                        <Lines deal={deal} lines={lines} lookups={lookups} />
                        <QuotesPanel deal={deal} quotes={quotes} />
                    </>
                }
            />

            <Dialog open={editing} onClose={() => setEditing(false)} title="Edit deal">
                <DealForm lookups={lookups} deal={deal} onDone={() => setEditing(false)} />
            </Dialog>
            {recordTypes.length > 0 && (
                <Dialog open={creatingRecord} onClose={() => setCreatingRecord(false)} title="Create linked record">
                    <LinkedRecordForm deal={deal} types={recordTypes} onDone={() => setCreatingRecord(false)} />
                </Dialog>
            )}
            <CloseDialog
                deal={closing ? deal : null}
                outcome={closing ?? 'lost'}
                reasons={lookups.close_reasons}
                onClose={() => setClosing(null)}
                onConfirm={(reason) =>
                    router.post(
                        `/deals/${deal.id}/outcome`,
                        closing === 'won'
                            ? { outcome: 'won', won_reason: reason }
                            : { outcome: 'lost', lost_reason: reason },
                        { preserveScroll: true, onSuccess: () => setClosing(null) },
                    )
                }
            />
        </>
    );
}

const stageEvents = new Set(['created', 'stage_changed', 'won', 'lost', 'reopened']);

function describeChange(change: StageChange, names: Record<string, string>): string {
    const to = names[change.to_stage_id] ?? 'a stage';

    if (change.from_status === null) return `Opened in ${to}`;
    if (change.to_status === 'won' && change.from_status !== 'won') return 'Marked won';
    if (change.to_status === 'lost' && change.from_status !== 'lost') return 'Marked lost';
    if (change.to_status === 'open' && change.from_status !== 'open') return `Reopened in ${to}`;

    const from = change.from_stage_id ? (names[change.from_stage_id] ?? 'a stage') : 'nowhere';
    return `Moved from ${from} to ${to}`;
}

function StageChangeItem({ change, names }: { change: StageChange; names: Record<string, string> }) {
    const tenant = useTenant();

    return (
        <li className="flex gap-3 border-b border-rule px-4 py-2.5 last:border-0">
            <span className="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-full bg-primary/10 text-primary">
                <ArrowRightLeft className="size-3.5" />
            </span>
            <p className="flex min-w-0 flex-1 flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5 self-center">
                <span className="text-sm">{describeChange(change, names)}</span>
                <span
                    className="figure text-[11px] text-muted-foreground"
                    title={dateTime(change.changed_at, tenant.timezone)}
                >
                    {change.changer.name}, {ago(change.changed_at)}
                </span>
            </p>
        </li>
    );
}

function daysSince(instant: string): number {
    return Math.max(0, Math.floor((Date.now() - new Date(instant).getTime()) / 86_400_000));
}

function SummaryPanel({ deal, stage }: { deal: Deal; stage?: { name: string; probability: number } }) {
    const tenant = useTenant();
    const inStage = daysSince(deal.stage_entered_at);

    return (
        <Panel title="Summary" flush>
            {deal.status === 'open' && stage && (
                <div className="border-b border-rule px-4 py-3">
                    <p className="eyebrow">Weighted at {stage.probability}%</p>
                    <p className="figure mt-1 text-2xl font-medium">
                        {money(Math.round((deal.value_minor * stage.probability) / 100), deal.currency)}
                    </p>
                    <p className="mt-1 text-xs text-muted-foreground">
                        {stage.name},{' '}
                        {inStage === 0 ? 'since today' : `${inStage} ${inStage === 1 ? 'day' : 'days'} in stage`}
                    </p>
                </div>
            )}
            <dl className="divide-y divide-rule text-sm">
                <Detail label="Expected close">
                    <span className="figure">{date(deal.expected_close_on)}</span>
                </Detail>
                <Detail label="Owner">
                    {deal.owner ? (
                        <span className="flex items-center gap-2">
                            <Avatar user={deal.owner} size="sm" />
                            <span className="truncate">{deal.owner.name}</span>
                        </span>
                    ) : (
                        '-'
                    )}
                </Detail>
                {tenant.partners && (
                    <Detail label="Source">
                        {deal.partner ? (
                            <Link href={`/partners/${deal.partner.id}`} className="hover:text-primary">
                                {deal.partner.name}
                            </Link>
                        ) : (
                            'Direct'
                        )}
                    </Detail>
                )}
                {deal.status === 'open' && (
                    <Detail label="Forecast">
                        <div className="w-36">
                            <Select
                                dense
                                aria-label="Forecast category"
                                value={deal.forecast_category ?? ''}
                                onChange={(event) =>
                                    router.put(
                                        `/deals/${deal.id}/forecast`,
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
                    </Detail>
                )}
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
    );
}

function PeoplePanel({ deal }: { deal: Deal }) {
    const contact = deal.contact;
    const company = deal.company;

    return (
        <Panel title="People" flush>
            {!contact && !company ? (
                <p className="px-4 py-3 text-sm text-muted-foreground">
                    No person or company yet. Edit the deal to add them.
                </p>
            ) : (
                <ul>
                    {contact && (
                        <li className="space-y-1.5 border-b border-rule px-4 py-3 last:border-0">
                            <Link
                                href={`/contacts/${contact.id}`}
                                className="flex items-center gap-2.5 hover:text-primary"
                            >
                                <Avatar name={fullName(contact)} />
                                <span className="min-w-0">
                                    <span className="block truncate text-sm font-medium">{fullName(contact)}</span>
                                    {contact.job_title && (
                                        <span className="block truncate text-xs text-muted-foreground">
                                            {contact.job_title}
                                        </span>
                                    )}
                                </span>
                            </Link>
                            {contact.email && (
                                <a
                                    href={`mailto:${contact.email}`}
                                    className="flex items-center gap-2 text-xs text-muted-foreground hover:text-primary"
                                >
                                    <Mail className="size-3.5 shrink-0" />
                                    <span className="truncate">{contact.email}</span>
                                </a>
                            )}
                            {contact.phone && (
                                <span className="flex items-center gap-1.5">
                                    <a
                                        href={`tel:${contact.phone}`}
                                        className="figure flex items-center gap-2 text-xs text-muted-foreground hover:text-primary"
                                    >
                                        <Phone className="size-3.5 shrink-0" />
                                        {contact.phone}
                                    </a>
                                    <PhoneLinks
                                        phone={contact.phone}
                                        target={{ entity: 'deal', id: deal.id, name: deal.title }}
                                    />
                                </span>
                            )}
                        </li>
                    )}
                    {company && (
                        <li className="px-4 py-3">
                            <Link
                                href={`/companies/${company.id}`}
                                className="flex items-center gap-2.5 hover:text-primary"
                            >
                                <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-secondary text-muted-foreground">
                                    <Building2 className="size-4" />
                                </span>
                                <span className="min-w-0">
                                    <span className="block truncate text-sm font-medium">{company.name}</span>
                                    {company.city && (
                                        <span className="block truncate text-xs text-muted-foreground">
                                            {company.city}
                                        </span>
                                    )}
                                </span>
                            </Link>
                        </li>
                    )}
                </ul>
            )}
        </Panel>
    );
}

function CommissionPanel({ commissions }: { commissions: Commission[] }) {
    return (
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
                                    {money(commission.base_minor, commission.currency, { compact: true })}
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
    );
}

function Detail({ label, children }: { label: string; children: React.ReactNode }) {
    return (
        <div className="grid grid-cols-[7.5rem_1fr] items-center gap-2 px-4 py-2.5">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="min-w-0 truncate">{children}</dd>
        </div>
    );
}

function Lines({ deal, lines, lookups }: { deal: Deal; lines: DealLine[]; lookups: Lookups }) {
    const [adding, setAdding] = useState(false);
    const [editing, setEditing] = useState<DealLine | null>(null);
    const form = useForm({ product_id: '', quantity: '1', unit_price: '', discount_percent: '' });
    const total = lines.reduce((sum, line) => sum + lineTotal(line), 0);
    const discounted = lines.some((line) => line.discount_bps > 0);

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
                        : 'Add products to the catalog to itemize deals.'}
                </Empty>
            ) : (
                <Table stack>
                    <thead>
                        <tr>
                            <Th>Product</Th>
                            <Th align="right">Qty</Th>
                            <Th align="right">Unit price</Th>
                            {discounted && <Th align="right">Discount</Th>}
                            <Th align="right">Total</Th>
                            <ActionsTh />
                        </tr>
                    </thead>
                    <tbody>
                        {lines.map((line) => (
                            <tr key={line.id}>
                                <Td>
                                    <span className="block">{line.product.name}</span>
                                    <span className="figure block text-[11px] text-muted-foreground">
                                        {line.product.code}
                                    </span>
                                </Td>
                                <Td label="Qty" align="right" className="figure">
                                    {line.quantity}
                                </Td>
                                <Td label="Unit" align="right" className="figure">
                                    {money(line.unit_price_minor, line.currency)}
                                </Td>
                                {discounted && (
                                    <Td label="Discount" align="right" className="figure text-muted-foreground">
                                        {line.discount_bps > 0 ? percent(line.discount_bps) : '-'}
                                    </Td>
                                )}
                                <Td label="Total" align="right" className="figure">
                                    {money(lineTotal(line), line.currency)}
                                </Td>
                                <ActionsTd>
                                    <RowActions
                                        label={`Actions for ${line.product.name}`}
                                        actions={[
                                            { label: 'Edit line', icon: Pencil, onSelect: () => setEditing(line) },
                                            {
                                                label: 'Remove line',
                                                icon: Trash2,
                                                destructive: true,
                                                onSelect: () =>
                                                    router.delete(`/deals/${deal.id}/products/${line.id}`, {
                                                        preserveScroll: true,
                                                    }),
                                                confirm: {
                                                    title: `Remove ${line.product.name}?`,
                                                    description: 'The deal value drops by this line.',
                                                    confirmLabel: 'Remove',
                                                },
                                            },
                                        ]}
                                    />
                                </ActionsTd>
                            </tr>
                        ))}
                        {lines.length > 0 && (
                            <tr>
                                <Td className="font-medium">Total</Td>
                                <Td />
                                <Td />
                                {discounted && <Td />}
                                <Td align="right" className="figure font-medium">
                                    {money(total, deal.currency)}
                                </Td>
                                <ActionsTd>{null}</ActionsTd>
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
                        form.post(`/deals/${deal.id}/products`, {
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
            <Dialog
                open={editing !== null}
                onClose={() => setEditing(null)}
                title={`Edit ${editing?.product.name ?? 'line'}`}
            >
                {editing && <LineEditor deal={deal} line={editing} onDone={() => setEditing(null)} />}
            </Dialog>
        </Panel>
    );
}

function LineEditor({ deal, line, onDone }: { deal: Deal; line: DealLine; onDone: () => void }) {
    const form = useForm({
        product_id: line.product_id,
        quantity: String(line.quantity),
        unit_price: toMajor(line.unit_price_minor, line.currency),
        discount_percent: line.discount_bps > 0 ? String(line.discount_bps / 100) : '',
    });

    return (
        <form
            className="space-y-4"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) => ({ ...data, discount_percent: data.discount_percent || null }));
                form.put(`/deals/${deal.id}/products/${line.id}`, { preserveScroll: true, onSuccess: onDone });
            }}
        >
            <div className="grid gap-3 sm:grid-cols-3">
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
            </div>
            <div className="flex justify-end gap-2">
                <Button tone="ghost" onClick={onDone}>
                    Cancel
                </Button>
                <Button type="submit" tone="primary" icon={<Check />} loading={form.processing}>
                    Save
                </Button>
            </div>
        </form>
    );
}

const forecastLabels = { pipeline: 'Pipeline', best_case: 'Best case', commit: 'Commit', omitted: 'Omitted' };

function QuotesPanel({ deal, quotes }: { deal: Deal; quotes: Quote[] }) {
    const [creating, setCreating] = useState(false);

    return (
        <Panel
            title="Quotes"
            flush
            actions={
                <Button
                    size="sm"
                    icon={<Plus />}
                    loading={creating}
                    onClick={() =>
                        router.post(
                            `/deals/${deal.id}/quotes`,
                            {},
                            {
                                onStart: () => setCreating(true),
                                onFinish: () => setCreating(false),
                            },
                        )
                    }
                >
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
                            <Link href={`/quotes/${quote.id}`} className="min-w-0 flex-1 text-sm hover:text-primary">
                                <span className="figure">Q-{String(quote.number).padStart(4, '0')}</span>{' '}
                                <span className="text-muted-foreground">{quote.title}</span>
                            </Link>
                            <span className="figure shrink-0 text-xs">
                                {money(quote.total_minor, quote.currency, { compact: true })}
                            </span>
                            <Badge tone={quoteTone(quote.status)}>{quote.status}</Badge>
                        </li>
                    ))}
                </ul>
            )}
        </Panel>
    );
}

function LinkedRecordForm({ deal, types, onDone }: { deal: Deal; types: ObjectType[]; onDone: () => void }) {
    const form = useForm({
        object_type_id: types[0]?.id ?? '',
        name: deal.title,
        owner_id: deal.owner_id,
        company_id: deal.company_id,
        contact_id: deal.contact_id,
        deal_id: deal.id,
        notes: '',
    });

    return (
        <form
            className="space-y-4"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) => ({
                    ...data,
                    notes: data.notes.trim() || null,
                }));
                form.post('/records', { onSuccess: onDone });
            }}
        >
            <Field label="Record type" error={form.errors.object_type_id}>
                <Select
                    value={form.data.object_type_id}
                    onChange={(event) => form.setData('object_type_id', event.target.value)}
                >
                    {types.map((type) => (
                        <option key={type.id} value={type.id}>
                            {type.singular}
                        </option>
                    ))}
                </Select>
            </Field>
            <Field label="Name" error={form.errors.name}>
                <Input
                    value={form.data.name}
                    onChange={(event) => form.setData('name', event.target.value)}
                    placeholder="Record name"
                    required
                />
            </Field>
            <Field label="Notes" error={form.errors.notes}>
                <Input
                    value={form.data.notes}
                    onChange={(event) => form.setData('notes', event.target.value)}
                    placeholder="Optional notes"
                />
            </Field>
            <div className="flex justify-end gap-2 pt-2">
                <Button type="button" tone="ghost" onClick={onDone}>
                    Cancel
                </Button>
                <Button type="submit" tone="primary" loading={form.processing}>
                    Create
                </Button>
            </div>
        </form>
    );
}
