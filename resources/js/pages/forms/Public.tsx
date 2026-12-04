import { Head } from '@inertiajs/react';
import { ArrowRight, Check, LoaderCircle, RotateCcw } from 'lucide-react';
import { type InputHTMLAttributes, type ReactNode, useState } from 'react';
import { BrandBackdrop, PoweredBy, WorkspaceMark, brandStyle, type WorkspaceBrand } from '@/components/brand';
import { cx } from '@/components/ui';
import { RequestError, postJSON } from '@/lib/http';

interface PublicForm {
    title: string;
    intro: string | null;
    ask_phone: boolean;
    ask_company: boolean;
    ask_message: boolean;
    consent_text: string | null;
    workspace: string;
    token: string;
    brand: WorkspaceBrand;
}

const blank = { name: '', email: '', phone: '', company: '', message: '', website: '', consented: false };

const fieldClass =
    'w-full rounded-xl border border-input bg-background/70 px-4 text-[15px] text-foreground shadow-xs transition-[border-color,box-shadow,background-color] placeholder:text-muted-foreground/60 hover:border-[color-mix(in_oklab,var(--brand)_35%,var(--border))] focus:border-[var(--brand)] focus:bg-background focus:ring-4 focus:ring-[color-mix(in_oklab,var(--brand)_16%,transparent)] focus:outline-none aria-invalid:border-destructive';

function PublicField({
    label,
    error,
    wide,
    children,
}: {
    label: string;
    error?: string;
    wide?: boolean;
    children: ReactNode;
}) {
    return (
        <label className={cx('flex flex-col gap-2', wide && 'sm:col-span-2')}>
            <span className="text-sm font-medium text-foreground">{label}</span>
            {children}
            {error && <span className="text-xs text-destructive">{error}</span>}
        </label>
    );
}

function PublicInput(props: InputHTMLAttributes<HTMLInputElement> & { placeholder: string }) {
    return <input {...props} className={cx(fieldClass, 'h-12')} />;
}

export default function FormPage({ form, embedded }: { form: PublicForm; embedded: boolean }) {
    const [values, setValues] = useState(blank);
    const [errors, setErrors] = useState<Record<string, string[]>>({});
    const [thanks, setThanks] = useState<string | null>(null);
    const [busy, setBusy] = useState(false);
    const set = (key: keyof typeof values, value: string | boolean) =>
        setValues((current) => ({ ...current, [key]: value }));
    const first = values.name.trim().split(/\s+/)[0] ?? '';

    const submit = async () => {
        setBusy(true);
        setErrors({});
        try {
            const page = embedded && document.referrer ? document.referrer : window.location.href;
            const result = await postJSON<{ message: string }>(`/f/${form.token}`, { ...values, page_url: page });
            setThanks(result.message);
        } catch (failure) {
            const fields = failure instanceof RequestError ? failure.errors : {};
            setErrors(
                Object.keys(fields).length > 0
                    ? fields
                    : {
                          form: [
                              failure instanceof RequestError ? failure.message : 'Something went wrong. Try again.',
                          ],
                      },
            );
        } finally {
            setBusy(false);
        }
    };

    const body = thanks ? (
        <div className="flex flex-col items-center gap-5 py-10 text-center">
            <span className="relative flex size-16 items-center justify-center">
                <span className="absolute inset-0 animate-ping rounded-full bg-[color-mix(in_oklab,var(--brand)_25%,transparent)] [animation-iteration-count:1]" />
                <span className="relative flex size-16 items-center justify-center rounded-full bg-[var(--brand)] text-[var(--brand-ink)] shadow-lg shadow-[color-mix(in_oklab,var(--brand)_40%,transparent)]">
                    <Check className="size-8" strokeWidth={2.5} />
                </span>
            </span>
            <div className="space-y-2">
                <h2 className="font-display text-2xl font-semibold tracking-tight">
                    {first ? `Thank you, ${first}` : 'Thank you'}
                </h2>
                <p className="mx-auto max-w-sm text-[15px] text-muted-foreground">{thanks}</p>
            </div>
            <button
                type="button"
                onClick={() => {
                    setValues(blank);
                    setThanks(null);
                }}
                className="inline-flex items-center gap-1.5 text-sm font-medium text-[var(--brand)] hover:underline"
            >
                <RotateCcw className="size-3.5" /> Send another
            </button>
        </div>
    ) : (
        <form
            className="grid gap-5 sm:grid-cols-2"
            noValidate
            onSubmit={(event) => {
                event.preventDefault();
                void submit();
            }}
        >
            <PublicField label="Your name" error={errors.name?.[0]}>
                <PublicInput
                    value={values.name}
                    placeholder="Jane Wanjiru"
                    autoComplete="name"
                    aria-invalid={!!errors.name}
                    onChange={(event) => set('name', event.target.value)}
                />
            </PublicField>
            <PublicField label="Email" error={errors.email?.[0]}>
                <PublicInput
                    type="email"
                    value={values.email}
                    placeholder="jane@company.com"
                    autoComplete="email"
                    aria-invalid={!!errors.email}
                    onChange={(event) => set('email', event.target.value)}
                />
            </PublicField>
            {form.ask_phone && (
                <PublicField label="Phone" error={errors.phone?.[0]}>
                    <PublicInput
                        type="tel"
                        value={values.phone}
                        placeholder="+254 712 345 678"
                        autoComplete="tel"
                        aria-invalid={!!errors.phone}
                        onChange={(event) => set('phone', event.target.value)}
                    />
                </PublicField>
            )}
            {form.ask_company && (
                <PublicField label="Company" error={errors.company?.[0]}>
                    <PublicInput
                        value={values.company}
                        placeholder="Where you work"
                        autoComplete="organization"
                        aria-invalid={!!errors.company}
                        onChange={(event) => set('company', event.target.value)}
                    />
                </PublicField>
            )}
            {form.ask_message && (
                <PublicField label="How can we help?" error={errors.message?.[0]} wide>
                    <textarea
                        rows={5}
                        value={values.message}
                        placeholder="A few words about what you need"
                        aria-invalid={!!errors.message}
                        className={cx(fieldClass, 'resize-y py-3 leading-relaxed')}
                        onChange={(event) => set('message', event.target.value)}
                    />
                </PublicField>
            )}
            <input
                type="text"
                tabIndex={-1}
                autoComplete="off"
                aria-hidden
                placeholder="Leave empty"
                className="absolute -left-[9999px] h-0 w-0 opacity-0"
                value={values.website}
                onChange={(event) => set('website', event.target.value)}
            />
            {form.consent_text && (
                <label className="flex cursor-pointer items-start gap-3 rounded-xl border border-dashed p-3.5 text-sm sm:col-span-2">
                    <input
                        type="checkbox"
                        className="mt-0.5 size-4 shrink-0 accent-[var(--brand)]"
                        checked={values.consented}
                        onChange={(event) => set('consented', event.target.checked)}
                    />
                    <span className="text-muted-foreground">{form.consent_text}</span>
                </label>
            )}
            {errors.form && (
                <p className="rounded-xl border border-destructive/30 bg-destructive/5 px-4 py-3 text-sm text-destructive sm:col-span-2">
                    {errors.form[0]}
                </p>
            )}
            <button
                type="submit"
                disabled={busy}
                className="group inline-flex h-12 items-center justify-center gap-2 rounded-xl bg-[var(--brand)] px-6 text-[15px] font-semibold text-[var(--brand-ink)] shadow-lg shadow-[color-mix(in_oklab,var(--brand)_30%,transparent)] transition-[transform,filter,box-shadow] hover:brightness-110 active:scale-[0.99] disabled:opacity-70 sm:col-span-2"
            >
                {busy ? <LoaderCircle className="size-4 animate-spin" /> : null}
                Send message
                {!busy && <ArrowRight className="size-4 transition-transform group-hover:translate-x-0.5" />}
            </button>
        </form>
    );

    if (embedded)
        return (
            <main style={brandStyle(form.brand)} className="bg-transparent p-1 text-foreground">
                <Head title={form.title} />
                <div className="space-y-6 rounded-2xl border bg-card p-6 shadow-sm sm:p-8">
                    {!thanks && (
                        <div className="space-y-1.5">
                            <h1 className="font-display text-2xl font-semibold tracking-tight">{form.title}</h1>
                            {form.intro && (
                                <p className="text-[15px] whitespace-pre-line text-muted-foreground">{form.intro}</p>
                            )}
                        </div>
                    )}
                    {body}
                    <div className="flex justify-center border-t pt-4">
                        <PoweredBy />
                    </div>
                </div>
            </main>
        );

    return (
        <main style={brandStyle(form.brand)} className="relative isolate min-h-dvh bg-background text-foreground">
            <Head title={`${form.title} - ${form.brand.name}`} />
            <BrandBackdrop />
            <div className="mx-auto grid min-h-dvh max-w-6xl gap-10 px-5 py-10 sm:px-8 lg:grid-cols-[minmax(0,0.9fr)_minmax(0,1.1fr)] lg:items-center lg:gap-16 lg:py-16">
                <section className="flex flex-col gap-6 lg:self-stretch lg:py-6">
                    <WorkspaceMark brand={form.brand} />
                    <div className="space-y-4 lg:my-auto">
                        <p className="text-xs font-semibold tracking-[0.18em] text-[var(--brand)] uppercase">
                            {form.brand.name}
                        </p>
                        <h1 className="font-display text-4xl leading-[1.05] font-semibold tracking-tight text-balance sm:text-5xl">
                            {form.title}
                        </h1>
                        {form.intro && (
                            <p className="max-w-md text-base leading-relaxed text-pretty whitespace-pre-line text-muted-foreground sm:text-lg">
                                {form.intro}
                            </p>
                        )}
                    </div>
                    <div className="hidden lg:block">
                        <PoweredBy />
                    </div>
                </section>
                <section className="relative">
                    <div className="absolute -inset-px rounded-[1.4rem] bg-[linear-gradient(140deg,color-mix(in_oklab,var(--brand)_45%,transparent),transparent_45%,color-mix(in_oklab,var(--brand)_20%,transparent))] opacity-70" />
                    <div className="relative rounded-[1.35rem] border bg-card/95 p-6 shadow-2xl shadow-[color-mix(in_oklab,var(--brand)_12%,transparent)] backdrop-blur-xl sm:p-9">
                        {body}
                    </div>
                    <div className="mt-6 flex justify-center lg:hidden">
                        <PoweredBy />
                    </div>
                </section>
            </div>
        </main>
    );
}
