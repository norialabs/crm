import { Head, Link, useForm } from '@inertiajs/react';
import { Button, Field, Input, PasswordInput } from '@/components/ui';

export default function Login() {
    const form = useForm({ email: '', password: '', remember: true });

    return (
        <>
            <Head title="Sign in" />
            <div className="space-y-9">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">Sign in</h1>
                    <p className="text-[15px] text-muted-foreground">Pick up where your pipeline left off.</p>
                </div>

                <form
                    className="space-y-5"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post('/login', { onFinish: () => form.reset('password') });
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
                    <Field
                        label="Password"
                        error={form.errors.password}
                        hint={
                            <Link href="/forgot-password" className="text-primary underline-offset-4 hover:underline">
                                Forgot your password?
                            </Link>
                        }
                    >
                        <PasswordInput
                            placeholder="Your password"
                            autoComplete="current-password"
                            value={form.data.password}
                            onChange={(event) => {
                                form.setData('password', event.target.value);
                                form.clearErrors('password');
                            }}
                        />
                    </Field>
                    <label className="flex w-fit cursor-pointer items-center gap-2.5 text-sm text-muted-foreground select-none">
                        <input
                            type="checkbox"
                            checked={form.data.remember}
                            onChange={(event) => form.setData('remember', event.target.checked)}
                            className="size-4 rounded-sm accent-[var(--primary)]"
                        />
                        Keep me signed in on this device
                    </label>
                    <Button type="submit" tone="primary" className="w-full text-[15px]" disabled={form.processing}>
                        {form.processing ? 'Signing in' : 'Sign in'}
                    </Button>
                </form>

                <p className="border-t pt-6 text-sm text-muted-foreground">
                    Setting up for a new team?{' '}
                    <Link href="/register" className="font-medium text-primary underline-offset-4 hover:underline">
                        Create a workspace
                    </Link>
                </p>
            </div>
        </>
    );
}
