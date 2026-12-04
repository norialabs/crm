import { Head, useForm } from '@inertiajs/react';
import { Check, FileDown, Printer, X } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Logo } from '@/components/brand';
import { Button, ButtonLink, Field, Input, Textarea } from '@/components/ui';
import { date, money, percent } from '@/lib/format';
import type { Quote } from '@/types';

interface Document {
    quote: Quote;
    reference: string;
    workspace: string;
    expired: boolean;
    token: string;
}

export default function PublicQuote({ document: view, printing }: { document: Document; printing?: boolean }) {
    const { quote } = view;
    const lines = quote.lines ?? [];
    const [answer, setAnswer] = useState<'accept' | 'decline' | null>(null);
    const open = quote.status === 'sent' && !view.expired && !printing;

    useEffect(() => {
        if (printing) setTimeout(() => window.print(), 300);
    }, [printing]);

    return (
        <div className="min-h-dvh bg-background py-8 print:bg-white print:py-0">
            <Head title={`${view.reference} from ${view.workspace}`} />
            <article className="mx-auto max-w-3xl rounded-lg border bg-card p-6 shadow-sm sm:p-10 print:max-w-none print:border-0 print:p-0 print:shadow-none">
                <header className="flex flex-wrap items-start justify-between gap-4 border-b pb-6">
                    <div>
                        <p className="eyebrow">{view.workspace}</p>
                        <h1 className="mt-1 font-display text-2xl font-semibold">{quote.title}</h1>
                        <p className="figure mt-1 text-sm text-muted-foreground">
                            {view.reference} - valid until {date(quote.valid_until)}
                        </p>
                    </div>
                    <div className="text-right">
                        <p className="eyebrow">Total</p>
                        <p className="figure text-2xl font-semibold">{money(quote.total_minor, quote.currency)}</p>
                        <Status quote={quote} expired={view.expired} />
                    </div>
                </header>

                <table className="mt-6 w-full text-sm">
                    <thead>
                        <tr className="border-b text-left text-[11px] tracking-wide text-muted-foreground uppercase">
                            <th className="py-2 font-medium">Item</th>
                            <th className="py-2 text-right font-medium">Qty</th>
                            <th className="py-2 text-right font-medium">Unit price</th>
                            <th className="py-2 text-right font-medium">Total</th>
                        </tr>
                    </thead>
                    <tbody>
                        {lines.map((line) => (
                            <tr key={line.id} className="border-b border-rule align-top">
                                <td className="py-3 pr-3">
                                    <span className="font-medium">{line.name}</span>
                                    {line.description && (
                                        <span className="block text-xs text-muted-foreground">{line.description}</span>
                                    )}
                                    {line.discount_bps > 0 && (
                                        <span className="block text-xs text-muted-foreground">
                                            Less {percent(line.discount_bps)}
                                        </span>
                                    )}
                                </td>
                                <td className="figure py-3 text-right whitespace-nowrap">{line.quantity}</td>
                                <td className="figure py-3 text-right whitespace-nowrap">
                                    {money(line.unit_price_minor, quote.currency)}
                                </td>
                                <td className="figure py-3 text-right whitespace-nowrap">
                                    {money(line.total_minor, quote.currency)}
                                </td>
                            </tr>
                        ))}
                    </tbody>
                </table>

                <dl className="mt-4 ml-auto max-w-xs space-y-1 text-sm">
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
                    <div className="flex justify-between border-t pt-1 text-base font-semibold">
                        <dt>Total</dt>
                        <dd className="figure">{money(quote.total_minor, quote.currency)}</dd>
                    </div>
                </dl>

                {quote.notes && <p className="mt-8 text-sm whitespace-pre-line">{quote.notes}</p>}
                {quote.terms && (
                    <section className="mt-8 border-t pt-4">
                        <h2 className="eyebrow">Terms</h2>
                        <p className="mt-2 text-xs whitespace-pre-line text-muted-foreground">{quote.terms}</p>
                    </section>
                )}

                {(quote.status === 'accepted' || quote.status === 'declined') && (
                    <section className="mt-8 border-t pt-6 text-sm print:hidden">
                        {quote.status === 'accepted'
                            ? `Thank you. ${quote.accepted_name} accepted this quote, and ${view.workspace} has been told. Keep this page for your records.`
                            : `This quote was declined. ${view.workspace} has been told.`}
                    </section>
                )}
                {open && (
                    <section className="mt-8 border-t pt-6 print:hidden">
                        {answer === null && (
                            <div className="flex flex-wrap gap-2">
                                <Button tone="primary" icon={<Check />} onClick={() => setAnswer('accept')}>
                                    Accept quote
                                </Button>
                                <Button tone="ghost" icon={<X />} onClick={() => setAnswer('decline')}>
                                    Decline
                                </Button>
                                <ButtonLink tone="ghost" icon={<FileDown />} href={`/q/${view.token}/pdf`} download>
                                    PDF
                                </ButtonLink>
                                <Button tone="ghost" icon={<Printer />} onClick={() => window.print()}>
                                    Print
                                </Button>
                            </div>
                        )}
                        {answer && <AnswerForm token={view.token} decision={answer} onCancel={() => setAnswer(null)} />}
                    </section>
                )}

                <footer className="mt-10 flex items-center justify-between border-t pt-4 text-xs text-muted-foreground print:hidden">
                    <span>Sent with</span>
                    <Logo className="h-5" />
                </footer>
            </article>
        </div>
    );
}

function Status({ quote, expired }: { quote: Quote; expired: boolean }) {
    if (quote.status === 'accepted')
        return <p className="mt-1 text-xs text-success">Accepted by {quote.accepted_name}</p>;
    if (quote.status === 'declined') return <p className="mt-1 text-xs text-destructive">Declined</p>;
    if (expired) return <p className="mt-1 text-xs text-warning">Expired</p>;
    return null;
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
            className="max-w-md space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                form.post(`/q/${token}`, { preserveScroll: true });
            }}
        >
            {decision === 'accept' ? (
                <>
                    <p className="text-sm">Type your name to accept this quote on behalf of your organization.</p>
                    <Field label="Full name" error={form.errors.name}>
                        <Input
                            placeholder="Your full name"
                            autoFocus
                            value={form.data.name}
                            onChange={(event) => form.setData('name', event.target.value)}
                        />
                    </Field>
                    <Field label="Email" error={form.errors.email}>
                        <Input
                            placeholder="you@company.co.ke"
                            type="email"
                            value={form.data.email}
                            onChange={(event) => form.setData('email', event.target.value)}
                        />
                    </Field>
                    {form.data.name.trim() && (
                        <div className="rounded-md border border-dashed px-4 py-3">
                            <p className="font-serif text-2xl italic">{form.data.name.trim()}</p>
                            <p className="text-xs text-muted-foreground">Your typed name is your signature</p>
                        </div>
                    )}
                    <label className="flex items-start gap-2 text-sm">
                        <input
                            type="checkbox"
                            className="mt-0.5"
                            checked={form.data.agree}
                            onChange={(event) => form.setData('agree', event.target.checked)}
                        />
                        <span>I accept this quote and its terms on behalf of my organization.</span>
                    </label>
                    {form.errors.agree && <p className="text-xs text-destructive">{form.errors.agree}</p>}
                </>
            ) : (
                <Field label="Anything we should know? (optional)" error={form.errors.reason}>
                    <Textarea
                        placeholder="Optional"
                        value={form.data.reason}
                        onChange={(event) => form.setData('reason', event.target.value)}
                    />
                </Field>
            )}
            {form.errors.decision && <p className="text-sm text-destructive">{form.errors.decision}</p>}
            <div className="flex gap-2">
                <Button type="submit" tone={decision === 'accept' ? 'primary' : 'danger'} loading={form.processing}>
                    {decision === 'accept' ? 'Accept' : 'Decline'}
                </Button>
                <Button tone="ghost" onClick={onCancel}>
                    Back
                </Button>
            </div>
        </form>
    );
}
