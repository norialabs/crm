import { Send } from 'lucide-react';
import { Head, Link, useForm, usePage } from '@inertiajs/react';
import { Button, Field, Input } from '@/components/ui';

export default function ForgotPassword() {
    const form = useForm({ email: '' });
    const status = (usePage().flash as Record<string, unknown> | undefined)?.status;

    return (
        <>
            <Head title="Reset your password" />
            <div className="space-y-9">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Reset your password
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        Enter the email you sign in with and we'll send you a link to choose a new password.
                    </p>
                </div>

                {typeof status === 'string' && (
                    <p role="status" className="rounded-md border border-primary/25 bg-primary/5 px-3.5 py-3 text-sm">
                        {status}
                    </p>
                )}

                <form
                    className="space-y-5"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post('/forgot-password', { preserveScroll: true });
                    }}
                >
                    <Field label="Email" error={form.errors.email}>
                        <Input
                            placeholder="you@company.co.ke"
                            type="email"
                            autoComplete="email"
                            autoFocus
                            value={form.data.email}
                            onChange={(event) => {
                                form.setData('email', event.target.value);
                                form.clearErrors('email');
                            }}
                        />
                    </Field>
                    <Button
                        type="submit"
                        tone="primary"
                        className="w-full text-[15px]"
                        loading={form.processing}
                        iconAfter={<Send />}
                    >
                        Send link
                    </Button>
                </form>

                <p className="border-t pt-6 text-sm text-muted-foreground">
                    Remembered it?{' '}
                    <Link href="/login" className="font-medium text-primary underline-offset-4 hover:underline">
                        Back to sign in
                    </Link>
                </p>
            </div>
        </>
    );
}
