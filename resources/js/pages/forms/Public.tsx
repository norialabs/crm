import { Head } from '@inertiajs/react';
import { Send } from 'lucide-react';
import { useState } from 'react';
import { Button, Field, Input, Textarea, cx } from '@/components/ui';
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
}

export default function FormPage({ form, embedded }: { form: PublicForm; embedded: boolean }) {
    const [values, setValues] = useState({
        name: '',
        email: '',
        phone: '',
        company: '',
        message: '',
        website: '',
        consented: false,
    });
    const [errors, setErrors] = useState<Record<string, string[]>>({});
    const [thanks, setThanks] = useState<string | null>(null);
    const [busy, setBusy] = useState(false);
    const set = (key: keyof typeof values, value: string | boolean) =>
        setValues((current) => ({ ...current, [key]: value }));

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

    return (
        <main
            className={cx(
                'bg-background text-foreground',
                embedded ? 'p-4' : 'flex min-h-dvh items-start justify-center px-4 py-10 sm:py-16',
            )}
        >
            <Head title={form.title} />
            <div
                className={cx(
                    'w-full max-w-lg space-y-5',
                    !embedded && 'rounded-lg border bg-card p-6 shadow-sm sm:p-8',
                )}
            >
                <div className="space-y-1.5">
                    <h1 className="text-xl font-semibold">{form.title}</h1>
                    {form.intro && <p className="text-sm whitespace-pre-line text-muted-foreground">{form.intro}</p>}
                </div>
                {thanks ? (
                    <p className="rounded-md border border-success/30 bg-success/8 px-3 py-3 text-sm">{thanks}</p>
                ) : (
                    <form
                        className="grid gap-3"
                        onSubmit={(event) => {
                            event.preventDefault();
                            void submit();
                        }}
                    >
                        <Field label="Your name" error={errors.name?.[0]}>
                            <Input
                                value={values.name}
                                placeholder="Full name"
                                autoComplete="name"
                                onChange={(event) => set('name', event.target.value)}
                            />
                        </Field>
                        <Field label="Email" error={errors.email?.[0]}>
                            <Input
                                type="email"
                                value={values.email}
                                placeholder="you@company.com"
                                autoComplete="email"
                                onChange={(event) => set('email', event.target.value)}
                            />
                        </Field>
                        {form.ask_phone && (
                            <Field label="Phone" error={errors.phone?.[0]}>
                                <Input
                                    type="tel"
                                    value={values.phone}
                                    placeholder="+254 7..."
                                    autoComplete="tel"
                                    onChange={(event) => set('phone', event.target.value)}
                                />
                            </Field>
                        )}
                        {form.ask_company && (
                            <Field label="Company" error={errors.company?.[0]}>
                                <Input
                                    value={values.company}
                                    placeholder="Where you work"
                                    autoComplete="organization"
                                    onChange={(event) => set('company', event.target.value)}
                                />
                            </Field>
                        )}
                        {form.ask_message && (
                            <Field label="How can we help?" error={errors.message?.[0]}>
                                <Textarea
                                    rows={4}
                                    value={values.message}
                                    placeholder="A few words about what you need"
                                    onChange={(event) => set('message', event.target.value)}
                                />
                            </Field>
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
                            <label className="flex items-start gap-2 text-sm">
                                <input
                                    type="checkbox"
                                    className="mt-1"
                                    checked={values.consented}
                                    onChange={(event) => set('consented', event.target.checked)}
                                />
                                <span className="text-muted-foreground">{form.consent_text}</span>
                            </label>
                        )}
                        {errors.form && <p className="text-sm text-destructive">{errors.form[0]}</p>}
                        <Button type="submit" tone="primary" iconAfter={<Send />} loading={busy}>
                            Send
                        </Button>
                    </form>
                )}
                {!embedded && <p className="text-center text-xs text-muted-foreground">{form.workspace}</p>}
            </div>
        </main>
    );
}
