import { Head, Link, useForm } from '@inertiajs/react';
import { Button, Field, Input } from '@/components/ui';

export default function Login() {
    const form = useForm({ email: '', password: '', remember: true });

    return (
        <>
            <Head title="Sign in" />
            <div className="space-y-8">
                <div className="space-y-1.5">
                    <h1 className="font-display text-3xl font-semibold">Sign in</h1>
                    <p className="text-sm text-muted-foreground">Welcome back. Pick up where the pipeline left off.</p>
                </div>
                <form
                    className="space-y-4"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post('/login', { onFinish: () => form.reset('password') });
                    }}
                >
                    <Field label="Email" error={form.errors.email}>
                        <Input
                            type="email"
                            autoComplete="email"
                            autoFocus
                            value={form.data.email}
                            onChange={(event) => form.setData('email', event.target.value)}
                        />
                    </Field>
                    <Field label="Password" error={form.errors.password}>
                        <Input
                            type="password"
                            autoComplete="current-password"
                            value={form.data.password}
                            onChange={(event) => form.setData('password', event.target.value)}
                        />
                    </Field>
                    <label className="flex items-center gap-2 text-sm text-muted-foreground">
                        <input
                            type="checkbox"
                            checked={form.data.remember}
                            onChange={(event) => form.setData('remember', event.target.checked)}
                            className="size-4 accent-[var(--primary)]"
                        />
                        Keep me signed in on this device
                    </label>
                    <Button type="submit" tone="primary" className="w-full" disabled={form.processing}>
                        {form.processing ? 'Signing in' : 'Sign in'}
                    </Button>
                </form>
                <p className="text-sm text-muted-foreground">
                    New here?{' '}
                    <Link href="/register" className="font-medium text-foreground underline-offset-4 hover:underline">
                        Create a workspace
                    </Link>
                </p>
            </div>
        </>
    );
}
