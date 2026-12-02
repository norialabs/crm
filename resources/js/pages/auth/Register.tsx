import { Head, Link, useForm } from '@inertiajs/react';
import { Button, Field, Input, PasswordInput } from '@/components/ui';

export default function Register({ currency }: { currency: string }) {
    const form = useForm({
        name: '',
        email: '',
        password: '',
        password_confirmation: '',
        workspace: '',
        currency,
    });

    return (
        <>
            <Head title="Create a workspace" />
            <div className="space-y-9">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Create a workspace
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        You'll be its owner. Invite your team once you're in.
                    </p>
                </div>
                <form
                    className="space-y-5"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post('/register', { onFinish: () => form.reset('password', 'password_confirmation') });
                    }}
                >
                    <Field label="Your name" error={form.errors.name}>
                        <Input
                            placeholder="Your full name"
                            autoComplete="name"
                            autoFocus
                            value={form.data.name}
                            onChange={(event) => form.setData('name', event.target.value)}
                        />
                    </Field>
                    <Field label="Email" error={form.errors.email}>
                        <Input
                            placeholder="you@company.co.ke"
                            type="email"
                            autoComplete="email"
                            value={form.data.email}
                            onChange={(event) => form.setData('email', event.target.value)}
                        />
                    </Field>
                    <div className="space-y-5">
                        <Field label="Password" error={form.errors.password}>
                            <PasswordInput
                                placeholder="At least 10 characters"
                                autoComplete="new-password"
                                value={form.data.password}
                                onChange={(event) => form.setData('password', event.target.value)}
                            />
                        </Field>
                        <Field label="Confirm password" error={form.errors.password_confirmation}>
                            <PasswordInput
                                placeholder="Repeat the password"
                                autoComplete="new-password"
                                value={form.data.password_confirmation}
                                onChange={(event) => form.setData('password_confirmation', event.target.value)}
                            />
                        </Field>
                    </div>
                    <div className="grid grid-cols-[1fr_6rem] gap-3">
                        <Field label="Workspace name" error={form.errors.workspace}>
                            <Input
                                placeholder="Your company"
                                value={form.data.workspace}
                                onChange={(event) => form.setData('workspace', event.target.value)}
                            />
                        </Field>
                        <Field label="Currency" error={form.errors.currency}>
                            <Input
                                placeholder="KES"
                                maxLength={3}
                                className="figure uppercase"
                                value={form.data.currency}
                                onChange={(event) => form.setData('currency', event.target.value.toUpperCase())}
                            />
                        </Field>
                    </div>
                    <Button type="submit" tone="primary" className="w-full" disabled={form.processing}>
                        {form.processing ? 'Creating' : 'Create workspace'}
                    </Button>
                </form>
                <p className="border-t pt-6 text-sm text-muted-foreground">
                    Already have an account?{' '}
                    <Link href="/login" className="font-medium text-primary underline-offset-4 hover:underline">
                        Sign in
                    </Link>
                </p>
            </div>
        </>
    );
}
