import { Head, useForm } from '@inertiajs/react';
import { ArrowRight, CalendarClock, Check, CircleAlert, FileDown, Printer, X } from 'lucide-react';
import { type ReactNode, useEffect, useState } from 'react';
import {
    BrandBackdrop,
    BrandButton,
    PoweredBy,
    WorkspaceMark,
    brandStyle,
    type WorkspaceBrand,
} from '@/components/brand';
import { cx } from '@/components/ui';
import { date, money, percent } from '@/lib/format';
import type { Quote } from '@/types';

interface Document {
    quote: Quote;
    reference: string;
    workspace: string;
    expired: boolean;
    token: string;
    brand: WorkspaceBrand;
}

const fieldClass =
    'w-full rounded-xl border border-input bg-background/70 px-4 text-[15px] text-foreground transition-[border-color,box-shadow] placeholder:text-muted-foreground/60 focus:border-[var(--brand)] focus:ring-4 focus:ring-[color-mix(in_oklab,var(--brand)_16%,transparent)] focus:outline-none';

export default function PublicQuote({ document: view, printing }: { document: Document; printing?: boolean }) {
    const { quote } = view;
    const lines = quote.lines ?? [];
    const [answer, setAnswer] = useState<'accept' | 'decline' | null>(null);
    const open = quote.status === 'sent' && !view.expired && !printing;
    const total = money(quote.total_minor, quote.currency);

    useEffect(() => {
        if (printing) setTimeout(() => window.print(), 300);
    }, [printing]);

    return (
        <div
            style={brandStyle(view.brand)}
            className="relative isolate min-h-dvh bg-background text-foreground print:bg-white"
        >
            <Head title={`${view.reference} from ${view.workspace}`} />
            <div className="print:hidden">
                <BrandBackdrop />
            </div>
            <div className="mx-auto max-w-6xl px-4 py-8 sm:px-8 sm:py-12 print:max-w-none print:p-0">
                <header className="mb-8 flex flex-wrap items-center justify-between gap-4 print:mb-6">
                    <div className="flex items-center gap-3">
                        <WorkspaceMark brand={view.brand} className={view.brand.logo ? 'h-10' : 'size-10 text-base'} />
                        {!view.brand.logo && (
                            <span className="font-display text-lg font-semibold">{view.workspace}</span>
                        )}
                    </div>
                    <StatusPill quote={quote} expired={view.expired} />
                </header>

                <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_21rem] lg:items-start print:block">
                    <article className="rounded-[1.35rem] border bg-card/95 shadow-2xl shadow-[color-mix(in_oklab,var(--brand)_10%,transparent)] backdrop-blur-xl print:rounded-none print:border-0 print:shadow-none">
                        <div className="space-y-5 border-b p-6 sm:p-10">
                            <p className="text-xs font-semibold tracking-[0.18em] text-[var(--brand)] uppercase">
                                Quote {view.reference}
                            </p>
                            <h1 className="font-display text-3xl leading-tight font-semibold tracking-tight text-balance sm:text-4xl">
                                {quote.title}
                            </h1>
                            <dl className="flex flex-wrap gap-x-8 gap-y-3 text-sm">
                                <Meta label="From">{view.workspace}</Meta>
                                <Meta label="Valid until">{date(quote.valid_until)}</Meta>
                                <Meta label="Total">
                                    <span className="figure font-semibold">{total}</span>
                                </Meta>
                            </dl>
                        </div>

                        <div className="p-6 sm:p-10">
                            <table className="w-full text-sm">
                                <thead>
                                    <tr className="text-left text-[11px] tracking-[0.12em] text-muted-foreground uppercase">
                                        <th className="pb-3 font-medium">Item</th>
                                        <th className="pb-3 text-right font-medium">Qty</th>
                                        <th className="hidden pb-3 text-right font-medium sm:table-cell">Unit price</th>
                                        <th className="pb-3 text-right font-medium">Amount</th>
                                    </tr>
                                </thead>
                                <tbody className="divide-y border-y">
                                    {lines.map((line) => (
                                        <tr key={line.id} className="align-top">
                                            <td className="py-4 pr-3">
                                                <span className="font-medium">{line.name}</span>
                                                {line.description && (
                                                    <span className="mt-0.5 block text-xs leading-relaxed text-muted-foreground">
                                                        {line.description}
                                                    </span>
                                                )}
                                                <span className="figure mt-0.5 block text-xs text-muted-foreground sm:hidden">
                                                    {money(line.unit_price_minor, quote.currency)} each
                                                </span>
                                                {line.discount_bps > 0 && (
                                                    <span className="mt-1 inline-block rounded-full bg-[color-mix(in_oklab,var(--brand)_12%,transparent)] px-2 py-0.5 text-[11px] font-medium text-[var(--brand)]">
                                                        Less {percent(line.discount_bps)}
                                                    </span>
                                                )}
                                            </td>
                                            <td className="figure py-4 text-right whitespace-nowrap">
                                                {line.quantity}
                                            </td>
                                            <td className="figure hidden py-4 text-right whitespace-nowrap sm:table-cell">
                                                {money(line.unit_price_minor, quote.currency)}
                                            </td>
                                            <td className="figure py-4 pl-3 text-right whitespace-nowrap">
                                                {money(line.total_minor, quote.currency)}
                                            </td>
                                        </tr>
                                    ))}
                                </tbody>
                            </table>

                            <dl className="mt-6 ml-auto max-w-xs space-y-2 text-sm">
                                <Row label="Subtotal">{money(quote.subtotal_minor, quote.currency)}</Row>
                                {quote.discount_minor > 0 && (
                                    <Row label="Discount">-{money(quote.discount_minor, quote.currency)}</Row>
                                )}
                                {quote.tax_bps > 0 && (
                                    <Row label={`Tax (${percent(quote.tax_bps)})`}>
                                        {money(quote.tax_minor, quote.currency)}
                                    </Row>
                                )}
                                <div className="flex items-baseline justify-between border-t pt-3">
                                    <dt className="font-semibold">Total</dt>
                                    <dd className="figure text-xl font-semibold">{total}</dd>
                                </div>
                            </dl>

                            {quote.notes && (
                                <p className="mt-10 rounded-xl bg-muted/50 p-4 text-sm leading-relaxed whitespace-pre-line">
                                    {quote.notes}
                                </p>
                            )}
                            {quote.terms && (
                                <section className="mt-8">
                                    <h2 className="text-[11px] font-medium tracking-[0.12em] text-muted-foreground uppercase">
                                        Terms
                                    </h2>
                                    <p className="mt-2 text-xs leading-relaxed whitespace-pre-line text-muted-foreground">
                                        {quote.terms}
                                    </p>
                                </section>
                            )}
                            {quote.status === 'accepted' && quote.accepted_name && (
                                <section className="mt-10 border-t pt-6">
                                    <p className="text-[11px] font-medium tracking-[0.12em] text-muted-foreground uppercase">
                                        Accepted by
                                    </p>
                                    <p className="mt-2 font-serif text-3xl italic">{quote.accepted_name}</p>
                                    {quote.accepted_at && (
                                        <p className="mt-1 text-xs text-muted-foreground">{date(quote.accepted_at)}</p>
                                    )}
                                </section>
                            )}
                        </div>
                    </article>

                    <aside className="space-y-4 lg:sticky lg:top-8 print:hidden">
                        <div className="rounded-[1.35rem] border bg-card/95 p-6 shadow-xl shadow-[color-mix(in_oklab,var(--brand)_10%,transparent)] backdrop-blur-xl">
                            <p className="text-xs text-muted-foreground">Total</p>
                            <p className="figure mt-1 text-3xl font-semibold tracking-tight">{total}</p>
                            <p className="mt-2 flex items-center gap-1.5 text-xs text-muted-foreground">
                                <CalendarClock className="size-3.5" /> Valid until {date(quote.valid_until)}
                            </p>
                            <div className="mt-6">
                                {quote.status === 'accepted' ? (
                                    <Outcome tone="brand" icon={<Check className="size-5" />} title="Accepted">
                                        Thank you. {view.workspace} has been told. Keep this page for your records.
                                    </Outcome>
                                ) : quote.status === 'declined' ? (
                                    <Outcome tone="muted" icon={<X className="size-5" />} title="Declined">
                                        {view.workspace} has been told.
                                    </Outcome>
                                ) : view.expired ? (
                                    <Outcome
                                        tone="muted"
                                        icon={<CircleAlert className="size-5" />}
                                        title="This quote has expired"
                                    >
                                        Ask {view.workspace} for a fresh one.
                                    </Outcome>
                                ) : open && answer ? (
                                    <AnswerForm token={view.token} decision={answer} onCancel={() => setAnswer(null)} />
                                ) : open ? (
                                    <div className="space-y-2">
                                        <BrandButton
                                            type="button"
                                            className="w-full"
                                            onClick={() => setAnswer('accept')}
                                        >
                                            Accept quote{' '}
                                            <ArrowRight className="size-4 transition-transform group-hover:translate-x-0.5" />
                                        </BrandButton>
                                        <button
                                            type="button"
                                            onClick={() => setAnswer('decline')}
                                            className="h-11 w-full rounded-xl border text-sm font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                                        >
                                            Decline
                                        </button>
                                    </div>
                                ) : null}
                            </div>
                            <div className="mt-5 flex justify-center gap-4 border-t pt-4 text-xs">
                                <a
                                    href={`/q/${view.token}/pdf`}
                                    download
                                    className="inline-flex items-center gap-1.5 text-muted-foreground hover:text-foreground"
                                >
                                    <FileDown className="size-3.5" /> Download PDF
                                </a>
                                <button
                                    type="button"
                                    onClick={() => window.print()}
                                    className="inline-flex items-center gap-1.5 text-muted-foreground hover:text-foreground"
                                >
                                    <Printer className="size-3.5" /> Print
                                </button>
                            </div>
                        </div>
                        <div className="flex justify-center">
                            <PoweredBy />
                        </div>
                    </aside>
                </div>
            </div>
        </div>
    );
}

function Meta({ label, children }: { label: string; children: ReactNode }) {
    return (
        <div>
            <dt className="text-xs text-muted-foreground">{label}</dt>
            <dd className="mt-0.5 font-medium">{children}</dd>
        </div>
    );
}

function Row({ label, children }: { label: string; children: ReactNode }) {
    return (
        <div className="flex justify-between">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="figure">{children}</dd>
        </div>
    );
}

function StatusPill({ quote, expired }: { quote: Quote; expired: boolean }) {
    const [label, tone] =
        quote.status === 'accepted'
            ? ['Accepted', 'bg-[color-mix(in_oklab,var(--brand)_14%,transparent)] text-[var(--brand)]']
            : quote.status === 'declined'
              ? ['Declined', 'bg-muted text-muted-foreground']
              : expired
                ? ['Expired', 'bg-warning/12 text-warning']
                : ['Awaiting your answer', 'bg-card/80 text-foreground border'];

    return <span className={cx('rounded-full px-3 py-1 text-xs font-medium backdrop-blur', tone)}>{label}</span>;
}

function Outcome({
    tone,
    icon,
    title,
    children,
}: {
    tone: 'brand' | 'muted';
    icon: ReactNode;
    title: string;
    children: ReactNode;
}) {
    return (
        <div className="flex gap-3">
            <span
                className={cx(
                    'flex size-10 shrink-0 items-center justify-center rounded-full',
                    tone === 'brand' ? 'bg-[var(--brand)] text-[var(--brand-ink)]' : 'bg-muted text-muted-foreground',
                )}
            >
                {icon}
            </span>
            <div>
                <p className="font-semibold">{title}</p>
                <p className="mt-0.5 text-sm text-muted-foreground">{children}</p>
            </div>
        </div>
    );
}

function AnswerForm({
    token,
    decision,
    onCancel,
}: {
    token: string;
    decision: 'accept' | 'decline';
    onCancel: () => void;
}) {
    const form = useForm({ decision, name: '', email: '', agree: false, reason: '' });

    return (
        <form
            className="space-y-4"
            onSubmit={(event) => {
                event.preventDefault();
                form.post(`/q/${token}`, { preserveScroll: true });
            }}
        >
            {decision === 'accept' ? (
                <>
                    <p className="text-sm text-muted-foreground">
                        Type your name to accept on behalf of your organization.
                    </p>
                    <label className="flex flex-col gap-1.5">
                        <span className="text-sm font-medium">Full name</span>
                        <input
                            autoFocus
                            value={form.data.name}
                            placeholder="Your full name"
                            className={cx(fieldClass, 'h-11')}
                            onChange={(event) => form.setData('name', event.target.value)}
                        />
                        {form.errors.name && <span className="text-xs text-destructive">{form.errors.name}</span>}
                    </label>
                    <label className="flex flex-col gap-1.5">
                        <span className="text-sm font-medium">Email</span>
                        <input
                            type="email"
                            value={form.data.email}
                            placeholder="you@company.com"
                            className={cx(fieldClass, 'h-11')}
                            onChange={(event) => form.setData('email', event.target.value)}
                        />
                        {form.errors.email && <span className="text-xs text-destructive">{form.errors.email}</span>}
                    </label>
                    <div className="rounded-xl border border-dashed px-4 py-3">
                        <p
                            className={cx(
                                'min-h-9 font-serif text-2xl italic',
                                !form.data.name.trim() && 'text-muted-foreground/40',
                            )}
                        >
                            {form.data.name.trim() || 'Your signature'}
                        </p>
                        <p className="text-[11px] text-muted-foreground">Your typed name is your signature</p>
                    </div>
                    <label className="flex cursor-pointer items-start gap-2.5 text-sm">
                        <input
                            type="checkbox"
                            className="mt-0.5 size-4 shrink-0 accent-[var(--brand)]"
                            checked={form.data.agree}
                            onChange={(event) => form.setData('agree', event.target.checked)}
                        />
                        <span>I accept this quote and its terms on behalf of my organization.</span>
                    </label>
                    {form.errors.agree && <p className="text-xs text-destructive">{form.errors.agree}</p>}
                </>
            ) : (
                <label className="flex flex-col gap-1.5">
                    <span className="text-sm font-medium">Anything we should know?</span>
                    <textarea
                        rows={4}
                        value={form.data.reason}
                        placeholder="Optional"
                        className={cx(fieldClass, 'py-3')}
                        onChange={(event) => form.setData('reason', event.target.value)}
                    />
                </label>
            )}
            {form.errors.decision && <p className="text-sm text-destructive">{form.errors.decision}</p>}
            <div className="space-y-2">
                {decision === 'accept' ? (
                    <BrandButton type="submit" busy={form.processing} className="w-full">
                        <Check className="size-4" /> Accept and sign
                    </BrandButton>
                ) : (
                    <button
                        type="submit"
                        disabled={form.processing}
                        className="h-11 w-full rounded-xl bg-destructive text-sm font-semibold text-white hover:brightness-110 disabled:opacity-70"
                    >
                        Decline quote
                    </button>
                )}
                <button
                    type="button"
                    onClick={onCancel}
                    className="h-10 w-full text-sm text-muted-foreground hover:text-foreground"
                >
                    Back
                </button>
            </div>
        </form>
    );
}
