import { Head } from '@inertiajs/react';
import { ArrowRight, Check, LoaderCircle, RotateCcw } from 'lucide-react';
import { type InputHTMLAttributes, type ReactNode, useState } from 'react';
import { BrandBackdrop, PoweredBy, WorkspaceMark, brandStyle, type WorkspaceBrand } from '@/components/brand';
import { Select, cx } from '@/components/ui';
import { RequestError, postJSON } from '@/lib/http';

interface PublicField {
    id: string;
    kind: 'name' | 'email' | 'phone' | 'company' | 'message' | 'custom';
    input: string;
    label: string;
    placeholder: string | null;
    required: boolean;
    options: Array<{ id: string; label: string }>;
}

interface PublicForm {
    title: string;
    intro: string | null;
    submit_label: string;
    fields: PublicField[];
    consent_text: string | null;
    workspace: string;
    token: string;
    brand: WorkspaceBrand;
}

const blank = { name: '', email: '', phone: '', company: '', message: '', website: '', consented: false };
const autoComplete: Record<string, string> = { name: 'name', email: 'email', phone: 'tel', company: 'organization' };
const inputTypes: Record<string, string> = { email: 'email', phone: 'tel', url: 'url', date: 'date' };

const fieldClass =
    'w-full rounded-xl border border-input bg-background/70 px-4 text-[15px] text-foreground shadow-xs transition-[border-color,box-shadow,background-color] placeholder:text-muted-foreground/60 hover:border-[color-mix(in_oklab,var(--brand)_35%,var(--border))] focus:border-[var(--brand)] focus:bg-background focus:ring-4 focus:ring-[color-mix(in_oklab,var(--brand)_16%,transparent)] focus:outline-none aria-invalid:border-destructive';

function PublicField({
    label,
    error,
    wide,
    optional,
    children,
}: {
    label: string;
    error?: string;
    wide?: boolean;
    optional?: boolean;
    children: ReactNode;
}) {
    return (
        <label className={cx('flex flex-col gap-2', wide && 'sm:col-span-2')}>
            <span className="flex items-baseline justify-between gap-2 text-sm font-medium text-foreground">
                {label}
                {optional && <span className="text-xs font-normal text-muted-foreground">Optional</span>}
            </span>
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
    const [answers, setAnswers] = useState<Record<string, string[]>>({});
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
            const result = await postJSON<{ message: string }>(`/f/${form.token}`, {
                ...values,
                answers,
                page_url: page,
            });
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
                    setAnswers({});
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
            {form.fields.map((field) => (
                <Question
                    key={field.id}
                    field={field}
                    value={field.kind === 'custom' ? (answers[field.id] ?? []) : [values[field.kind]]}
                    error={(field.kind === 'custom' ? errors[`answers.${field.id}`] : errors[field.kind])?.[0]}
                    onChange={(next) =>
                        field.kind === 'custom'
                            ? setAnswers((current) => ({ ...current, [field.id]: next }))
                            : set(field.kind, next[0] ?? '')
                    }
                />
            ))}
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
                {form.submit_label}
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

function Question({
    field,
    value,
    error,
    onChange,
}: {
    field: PublicField;
    value: string[];
    error?: string;
    onChange: (value: string[]) => void;
}) {
    const first = value[0] ?? '';
    const wide =
        field.input === 'long_text' ||
        field.input === 'multi_choice' ||
        field.input === 'boolean' ||
        (field.input === 'choice' && field.options.length <= 6);
    const optional = !field.required;

    if (field.input === 'boolean')
        return (
            <div className="sm:col-span-2">
                <label className="flex cursor-pointer items-center gap-3 rounded-xl border p-3.5 text-sm">
                    <input
                        type="checkbox"
                        className="size-4 shrink-0 accent-[var(--brand)]"
                        checked={first === '1'}
                        onChange={(event) => onChange(event.target.checked ? ['1'] : [])}
                    />
                    <span className="font-medium">{field.label}</span>
                </label>
                {error && <span className="mt-1 block text-xs text-destructive">{error}</span>}
            </div>
        );

    if (field.input === 'choice' || field.input === 'multi_choice') {
        const many = field.input === 'multi_choice';
        if (!many && field.options.length > 6)
            return (
                <PublicField label={field.label} error={error} optional={optional}>
                    <Select
                        value={first}
                        placeholder={field.placeholder ?? 'Choose one'}
                        className="h-12 rounded-xl text-[15px]"
                        onChange={(event) => onChange([event.target.value])}
                    >
                        {field.options.map((option) => (
                            <option key={option.id} value={option.id}>
                                {option.label}
                            </option>
                        ))}
                    </Select>
                </PublicField>
            );

        return (
            <fieldset className="flex flex-col gap-2 sm:col-span-2">
                <legend className="mb-2 flex w-full items-baseline justify-between gap-2 text-sm font-medium">
                    {field.label}
                    <span className="text-xs font-normal text-muted-foreground">
                        {many ? 'Pick any' : optional ? 'Optional' : ''}
                    </span>
                </legend>
                <div className="flex flex-wrap gap-2">
                    {field.options.map((option) => {
                        const chosen = value.includes(option.id);
                        return (
                            <button
                                key={option.id}
                                type="button"
                                aria-pressed={chosen}
                                onClick={() =>
                                    onChange(
                                        many
                                            ? chosen
                                                ? value.filter((id) => id !== option.id)
                                                : [...value, option.id]
                                            : chosen
                                              ? []
                                              : [option.id],
                                    )
                                }
                                className={cx(
                                    'inline-flex h-10 items-center gap-1.5 rounded-full border px-4 text-sm transition-colors',
                                    chosen
                                        ? 'border-[var(--brand)] bg-[color-mix(in_oklab,var(--brand)_12%,transparent)] font-medium text-[var(--brand)]'
                                        : 'hover:border-[color-mix(in_oklab,var(--brand)_40%,var(--border))]',
                                )}
                            >
                                {chosen && <Check className="size-3.5" />}
                                {option.label}
                            </button>
                        );
                    })}
                </div>
                {error && <span className="text-xs text-destructive">{error}</span>}
            </fieldset>
        );
    }

    if (field.input === 'long_text')
        return (
            <PublicField label={field.label} error={error} wide optional={optional}>
                <textarea
                    rows={5}
                    value={first}
                    placeholder={field.placeholder ?? ''}
                    aria-invalid={!!error}
                    className={cx(fieldClass, 'resize-y py-3 leading-relaxed')}
                    onChange={(event) => onChange([event.target.value])}
                />
            </PublicField>
        );

    return (
        <PublicField label={field.label} error={error} wide={wide} optional={optional}>
            <PublicInput
                type={inputTypes[field.input] ?? 'text'}
                inputMode={field.input === 'number' || field.input === 'money' ? 'decimal' : undefined}
                value={first}
                placeholder={field.placeholder ?? ''}
                autoComplete={autoComplete[field.kind]}
                aria-invalid={!!error}
                onChange={(event) => onChange([event.target.value])}
            />
        </PublicField>
    );
}
