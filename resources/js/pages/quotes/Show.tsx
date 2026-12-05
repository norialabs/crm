import { Head, Link, router, useForm } from '@inertiajs/react';
import {
    Check,
    Copy,
    Copy as Duplicate,
    ExternalLink,
    FileDown,
    Pencil,
    Plus,
    Printer,
    Send,
    ShieldAlert,
    ShieldCheck,
    Trash2,
    Undo2,
} from 'lucide-react';
import { useState } from 'react';
import {
    ActionsTd,
    ActionsTh,
    Badge,
    Button,
    ButtonLink,
    ConfirmButton,
    Dialog,
    Field,
    Input,
    PageHeader,
    Panel,
    RowActions,
    Select,
    Table,
    Td,
    Textarea,
    Th,
} from '@/components/ui';
import { currencySymbol, date, dateTime, fullName, money, percent, toMajor } from '@/lib/format';
import { useShared, useTenant } from '@/layouts';
import type { Contact, ProductChoice, Quote, QuoteLine, QuoteStatus } from '@/types';

interface Approval {
    discount_bps: number;
    threshold_bps: number | null;
    needed: boolean;
}

interface Props {
    approval: Approval;
    quote: Quote;
    reference: string;
    link: string | null;
    expired: boolean;
    products: ProductChoice[];
    contact: Contact | null;
}

function ApprovalBar({
    approval,
    quote,
    base,
    manager,
}: {
    approval: Approval;
    quote: Quote;
    base: string;
    manager: boolean;
}) {
    const discount = percent(approval.discount_bps);
    if (!approval.needed) {
        if (!quote.approved_at || !quote.approved_discount_bps) return null;
        return (
            <p className="flex items-center gap-2 rounded-md border border-success/30 bg-success/5 px-3 py-2 text-sm">
                <Check className="size-4 text-success" />
                Discount up to {percent(quote.approved_discount_bps)} approved {date(quote.approved_at)}.
            </p>
        );
    }
    const limit =
        approval.threshold_bps === null ? '' : ` Discounts above ${percent(approval.threshold_bps)} need a manager.`;

    return (
        <div className="flex flex-wrap items-center gap-3 rounded-md border border-warning/40 bg-warning/5 px-3 py-2 text-sm">
            <ShieldAlert className="size-4 text-warning" />
            <p className="min-w-0 flex-1">
                {quote.approval_requested_at
                    ? `Waiting for approval of a ${discount} discount.`
                    : `This quote gives a ${discount} discount.${limit}`}
                {manager && !quote.approval_requested_at && ' Sending it approves it.'}
            </p>
            {quote.approval_requested_at && manager ? (
                <>
                    <Button
                        size="sm"
                        tone="ghost"
                        icon={<Undo2 />}
                        onClick={() => router.delete(`${base}/approval-request`, { preserveScroll: true })}
                    >
                        Send back
                    </Button>
                    <Button
                        size="sm"
                        tone="primary"
                        icon={<Check />}
                        onClick={() => router.post(`${base}/approval`, {}, { preserveScroll: true })}
                    >
                        Approve
                    </Button>
                </>
            ) : (
                !manager &&
                !quote.approval_requested_at && (
                    <Button
                        size="sm"
                        icon={<ShieldCheck />}
                        onClick={() => router.post(`${base}/approval-request`, {}, { preserveScroll: true })}
                    >
                        Ask for approval
                    </Button>
                )
            )}
        </div>
    );
}

export function quoteTone(status: QuoteStatus, expired = false) {
    if (expired) return 'warning';
    return status === 'accepted'
        ? 'success'
        : status === 'declined'
          ? 'destructive'
          : status === 'sent'
            ? 'primary'
            : 'neutral';
}

export default function QuoteShow({ approval, quote, reference, link, expired, products, contact }: Props) {
    const tenant = useTenant();
    const manager = tenant.role !== 'member';
    const blocked = approval.needed && !manager;
    const [sending, setSending] = useState(false);
    const draft = quote.status === 'draft';
    const base = `/quotes/${quote.id}`;
    const lines = quote.lines ?? [];

    return (
        <>
            <Head title={`${reference} ${quote.title}`} />
            <PageHeader
                eyebrow={
                    <Link href={`/deals/${quote.deal_id}`} className="hover:text-primary">
                        {quote.deal?.title ?? 'Deal'}
                    </Link>
                }
                title={
                    <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
                        {reference} {quote.title}
                        <Badge tone={quoteTone(quote.status, expired)}>{expired ? 'expired' : quote.status}</Badge>
                    </span>
                }
                actions={
                    <>
                        <ButtonLink tone="ghost" icon={<FileDown />} href={`${base}/pdf`} download>
                            PDF
                        </ButtonLink>
                        <ButtonLink tone="ghost" icon={<Printer />} href={`${base}/print`}>
                            Print
                        </ButtonLink>
                        {!draft && (
                            <Button tone="ghost" icon={<Duplicate />} onClick={() => router.post(`${base}/revision`)}>
                                Revise
                            </Button>
                        )}
                        {quote.status !== 'accepted' && quote.status !== 'declined' && (
                            <Button tone="primary" icon={<Send />} disabled={blocked} onClick={() => setSending(true)}>
                                {draft ? 'Send' : 'Send again'}
                            </Button>
                        )}
                    </>
                }
            />
            <div className="grid gap-4 p-4 sm:p-6 xl:grid-cols-[1fr_22rem]">
                <div className="min-w-0 space-y-4">
                    {(quote.status === 'draft' || quote.status === 'sent') && (
                        <ApprovalBar approval={approval} quote={quote} base={base} manager={manager} />
                    )}
                    <Panel title="Lines" flush>
                        <Table>
                            <thead>
                                <tr>
                                    <Th>Item</Th>
                                    <Th align="right">Qty</Th>
                                    <Th align="right">Unit price</Th>
                                    <Th align="right">Discount</Th>
                                    <Th align="right">Total</Th>
                                    {draft && <ActionsTh />}
                                </tr>
                            </thead>
                            <tbody>
                                {lines.map((line) => (
                                    <LineRow key={line.id} line={line} quote={quote} base={base} editable={draft} />
                                ))}
                            </tbody>
                        </Table>
                        {draft && <AddLine base={base} products={products} currency={quote.currency} />}
                        <Totals quote={quote} />
                    </Panel>
                    {draft ? (
                        <DetailsForm quote={quote} base={base} />
                    ) : (
                        <Panel title="Notes and terms">
                            <p className="text-sm whitespace-pre-line">{quote.notes || 'No notes.'}</p>
                            {quote.terms && (
                                <p className="mt-3 text-xs whitespace-pre-line text-muted-foreground">{quote.terms}</p>
                            )}
                        </Panel>
                    )}
                </div>
                <aside className="space-y-4">
                    <Panel title="Status">
                        <dl className="space-y-2 text-sm">
                            <Row label="Valid until">{date(quote.valid_until)}</Row>
                            <Row label="Sent">
                                {quote.sent_at ? dateTime(quote.sent_at, tenant.timezone) : 'Not yet'}
                            </Row>
                            <Row label="Opened">
                                {quote.viewed_at ? dateTime(quote.viewed_at, tenant.timezone) : 'Not yet'}
                            </Row>
                            {quote.accepted_at && (
                                <Row label="Accepted">
                                    {quote.accepted_name} ({quote.accepted_email}),{' '}
                                    {dateTime(quote.accepted_at, tenant.timezone)}
                                </Row>
                            )}
                            {quote.declined_at && (
                                <Row label="Declined">
                                    {dateTime(quote.declined_at, tenant.timezone)}
                                    {quote.declined_reason && `: ${quote.declined_reason}`}
                                </Row>
                            )}
                        </dl>
                    </Panel>
                    {link && (
                        <Panel title="Share link">
                            <div className="flex gap-2">
                                <Input
                                    placeholder="Share link"
                                    dense
                                    readOnly
                                    value={link}
                                    className="figure text-xs"
                                />
                                <Button
                                    size="sm"
                                    aria-label="Copy link"
                                    onClick={() => navigator.clipboard?.writeText(link)}
                                >
                                    <Copy className="size-3.5" />
                                </Button>
                                <a
                                    href={link}
                                    target="_blank"
                                    rel="noreferrer"
                                    className="rounded-md p-2 text-muted-foreground hover:bg-accent"
                                    aria-label="Open"
                                >
                                    <ExternalLink className="size-3.5" />
                                </a>
                            </div>
                            <p className="mt-2 text-xs text-muted-foreground">
                                Anyone with this link can view and answer the quote.
                            </p>
                        </Panel>
                    )}
                    {quote.status !== 'accepted' && (
                        <div className="flex justify-end">
                            <ConfirmButton icon={<Trash2 />} onConfirm={() => router.delete(base)}>
                                Delete quote
                            </ConfirmButton>
                        </div>
                    )}
                </aside>
            </div>
            <Dialog open={sending} onClose={() => setSending(false)} title={`Send ${reference}`}>
                {sending && <SendForm base={base} contact={contact} onDone={() => setSending(false)} />}
            </Dialog>
        </>
    );
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
    return (
        <div className="grid grid-cols-[6rem_1fr] gap-2">
            <dt className="text-muted-foreground">{label}</dt>
            <dd>{children}</dd>
        </div>
    );
}

function LineRow({ line, quote, base, editable }: { line: QuoteLine; quote: Quote; base: string; editable: boolean }) {
    const [editing, setEditing] = useState(false);
    const form = useForm({
        name: line.name,
        description: line.description ?? '',
        quantity: String(line.quantity),
        unit_price: toMajor(line.unit_price_minor, quote.currency),
        discount_percent: String(line.discount_bps / 100),
    });

    if (editing) {
        return (
            <tr>
                <Td>
                    <Input
                        placeholder="Line name"
                        dense
                        value={form.data.name}
                        onChange={(event) => form.setData('name', event.target.value)}
                    />
                </Td>
                <Td align="right">
                    <Input
                        placeholder="1"
                        dense
                        className="w-20 text-right"
                        value={form.data.quantity}
                        onChange={(event) => form.setData('quantity', event.target.value)}
                    />
                </Td>
                <Td align="right">
                    <Input
                        placeholder="Price per unit"
                        dense
                        className="w-28 text-right"
                        value={form.data.unit_price}
                        onChange={(event) => form.setData('unit_price', event.target.value)}
                    />
                </Td>
                <Td align="right">
                    <Input
                        placeholder="0"
                        dense
                        className="w-20 text-right"
                        value={form.data.discount_percent}
                        onChange={(event) => form.setData('discount_percent', event.target.value)}
                    />
                </Td>
                <Td align="right" />
                <Td align="right">
                    <span className="inline-flex gap-1">
                        <Button size="sm" tone="ghost" onClick={() => setEditing(false)}>
                            Cancel
                        </Button>
                        <Button
                            size="sm"
                            tone="primary"
                            icon={<Check />}
                            onClick={() =>
                                form.put(`${base}/lines/${line.id}`, {
                                    preserveScroll: true,
                                    onSuccess: () => setEditing(false),
                                })
                            }
                        >
                            Save
                        </Button>
                    </span>
                </Td>
            </tr>
        );
    }

    return (
        <tr className="group">
            <Td>
                <span className="font-medium">{line.name}</span>
                {line.description && <span className="block text-xs text-muted-foreground">{line.description}</span>}
            </Td>
            <Td align="right" className="figure whitespace-nowrap">
                {line.quantity}
            </Td>
            <Td align="right" className="figure whitespace-nowrap">
                {money(line.unit_price_minor, quote.currency)}
            </Td>
            <Td align="right" className="figure text-muted-foreground">
                {line.discount_bps ? percent(line.discount_bps) : '-'}
            </Td>
            <Td align="right" className="figure whitespace-nowrap">
                {money(line.total_minor, quote.currency)}
            </Td>
            {editable && (
                <ActionsTd>
                    <RowActions
                        label={`Actions for ${line.name}`}
                        actions={[
                            { label: 'Edit line', icon: Pencil, onSelect: () => setEditing(true) },
                            {
                                label: 'Remove line',
                                icon: Trash2,
                                destructive: true,
                                onSelect: () => router.delete(`${base}/lines/${line.id}`, { preserveScroll: true }),
                                confirm: { title: `Remove ${line.name}?`, confirmLabel: 'Remove' },
                            },
                        ]}
                    />
                </ActionsTd>
            )}
        </tr>
    );
}

function AddLine({ base, products, currency }: { base: string; products: ProductChoice[]; currency: string }) {
    const form = useForm({ product_id: '', name: '', quantity: '1', unit_price: '', discount_percent: '' });

    return (
        <form
            className="flex flex-wrap items-end gap-2 border-t px-4 py-3"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) => ({
                    ...data,
                    product_id: data.product_id || null,
                    name: data.name || null,
                    unit_price: data.unit_price || null,
                    discount_percent: data.discount_percent || null,
                }));
                form.post(`${base}/lines`, { preserveScroll: true, onSuccess: () => form.reset() });
            }}
        >
            <Field label="Product" error={form.errors.product_id}>
                <Select
                    className="w-48"
                    value={form.data.product_id}
                    onChange={(event) => form.setData('product_id', event.target.value)}
                >
                    <option value="">Custom line</option>
                    {products.map((product) => (
                        <option key={product.id} value={product.id}>
                            {product.label} ({money(product.price_minor, product.currency)})
                        </option>
                    ))}
                </Select>
            </Field>
            {!form.data.product_id && (
                <Field label="Name" error={form.errors.name}>
                    <Input
                        placeholder="What you are selling"
                        className="w-48"
                        value={form.data.name}
                        onChange={(event) => form.setData('name', event.target.value)}
                    />
                </Field>
            )}
            <Field label="Qty" error={form.errors.quantity}>
                <Input
                    placeholder="1"
                    className="w-16"
                    value={form.data.quantity}
                    onChange={(event) => form.setData('quantity', event.target.value)}
                />
            </Field>
            <Field label={`Unit price (${currencySymbol(currency)})`} error={form.errors.unit_price}>
                <Input
                    className="w-28"
                    placeholder={form.data.product_id ? 'List price' : 'Price per unit'}
                    value={form.data.unit_price}
                    onChange={(event) => form.setData('unit_price', event.target.value)}
                />
            </Field>
            <Field label="Discount %" error={form.errors.discount_percent}>
                <Input
                    placeholder="0"
                    className="w-20"
                    value={form.data.discount_percent}
                    onChange={(event) => form.setData('discount_percent', event.target.value)}
                />
            </Field>
            <Button type="submit" icon={<Plus />} loading={form.processing}>
                Add line
            </Button>
        </form>
    );
}

export function Totals({ quote }: { quote: Quote }) {
    return (
        <dl className="ml-auto max-w-xs space-y-1 border-t px-4 py-3 text-sm">
            <div className="flex justify-between">
                <dt className="text-muted-foreground">Subtotal</dt>
                <dd className="figure">{money(quote.subtotal_minor, quote.currency)}</dd>
            </div>
            {quote.discount_minor > 0 && (
                <div className="flex justify-between">
                    <dt className="text-muted-foreground">Discount</dt>
                    <dd className="figure">-{money(quote.discount_minor, quote.currency)}</dd>
                </div>
            )}
            {quote.tax_bps > 0 && (
                <div className="flex justify-between">
                    <dt className="text-muted-foreground">Tax ({percent(quote.tax_bps)})</dt>
                    <dd className="figure">{money(quote.tax_minor, quote.currency)}</dd>
                </div>
            )}
            <div className="flex justify-between border-t pt-1 font-semibold">
                <dt>Total</dt>
                <dd className="figure">{money(quote.total_minor, quote.currency)}</dd>
            </div>
        </dl>
    );
}

function DetailsForm({ quote, base }: { quote: Quote; base: string }) {
    const form = useForm({
        title: quote.title,
        valid_until: quote.valid_until,
        tax_percent: String(quote.tax_bps / 100),
        discount: quote.discount_minor ? toMajor(quote.discount_minor, quote.currency) : '',
        notes: quote.notes ?? '',
        terms: quote.terms ?? '',
    });

    return (
        <Panel title="Details">
            <form
                className="grid gap-3 sm:grid-cols-2"
                onSubmit={(event) => {
                    event.preventDefault();
                    form.transform((data) => ({
                        ...data,
                        discount: data.discount || null,
                        tax_percent: data.tax_percent || null,
                    }));
                    form.put(base, { preserveScroll: true });
                }}
            >
                <Field label="Title" error={form.errors.title} className="sm:col-span-2">
                    <Input
                        placeholder="Quote title"
                        value={form.data.title}
                        onChange={(event) => form.setData('title', event.target.value)}
                    />
                </Field>
                <Field label="Valid until" error={form.errors.valid_until}>
                    <Input
                        placeholder="Pick a date"
                        type="date"
                        value={form.data.valid_until}
                        onChange={(event) => form.setData('valid_until', event.target.value)}
                    />
                </Field>
                <div className="grid grid-cols-2 gap-3">
                    <Field label="Tax %" error={form.errors.tax_percent}>
                        <Input
                            placeholder="16"
                            inputMode="decimal"
                            value={form.data.tax_percent}
                            onChange={(event) => form.setData('tax_percent', event.target.value)}
                        />
                    </Field>
                    <Field label={`Discount (${currencySymbol(quote.currency)})`} error={form.errors.discount}>
                        <Input
                            placeholder="0"
                            inputMode="decimal"
                            value={form.data.discount}
                            onChange={(event) => form.setData('discount', event.target.value)}
                        />
                    </Field>
                </div>
                <Field label="Notes for the customer" error={form.errors.notes} className="sm:col-span-2">
                    <Textarea
                        placeholder="Anything the customer should know"
                        value={form.data.notes}
                        onChange={(event) => form.setData('notes', event.target.value)}
                    />
                </Field>
                <Field label="Terms" error={form.errors.terms} className="sm:col-span-2">
                    <Textarea
                        placeholder="Payment and delivery terms"
                        rows={4}
                        value={form.data.terms}
                        onChange={(event) => form.setData('terms', event.target.value)}
                    />
                </Field>
                <div className="flex justify-end sm:col-span-2">
                    <Button type="submit" tone="primary" loading={form.processing} disabled={!form.isDirty}>
                        Save
                    </Button>
                </div>
            </form>
        </Panel>
    );
}

function SendForm({ base, contact, onDone }: { base: string; contact: Contact | null; onDone: () => void }) {
    const { errors } = useShared();
    const form = useForm({ email: contact?.email ?? '', message: '' });

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) => ({ email: data.email || null, message: data.message || null }));
                form.post(`${base}/sending`, { preserveScroll: true, onSuccess: onDone });
            }}
        >
            <Field
                label="Email to"
                error={form.errors.email ?? errors.quote}
                hint={
                    contact
                        ? `The deal's contact is ${fullName(contact)}.`
                        : 'Leave blank to just create the share link.'
                }
            >
                <Input
                    placeholder="customer@company.co.ke"
                    type="email"
                    value={form.data.email}
                    onChange={(event) => form.setData('email', event.target.value)}
                />
            </Field>
            <Field label="Message" error={form.errors.message}>
                <Textarea
                    value={form.data.message}
                    onChange={(event) => form.setData('message', event.target.value)}
                    placeholder="Optional note with the quote"
                />
            </Field>
            <p className="text-xs text-muted-foreground">
                Sending fixes the quote. To change it later, revise it into a new version.
            </p>
            <div className="flex justify-end">
                <Button type="submit" tone="primary" icon={<Send />} loading={form.processing}>
                    {form.data.email ? 'Send' : 'Create link'}
                </Button>
            </div>
        </form>
    );
}
