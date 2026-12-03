import { ArrowRight } from 'lucide-react';
import { Head, Link, useForm } from '@inertiajs/react';
import { Button, Field, Input, PasswordInput } from '@/components/ui';

interface Props {
    token: string;
    email: string;
    expired: boolean;
}

export default function ResetPassword({ token, email, expired }: Props) {
    const form = useForm({ token, email, password: '', password_confirmation: '' });

    if (expired) {
        return (
            <>
                <Head title="Link expired" />
                <div className="space-y-6">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        This link has expired
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        Reset links work once, for 60 minutes. Ask for a new one and use the latest email.
                    </p>
                    <Link
                        href="/forgot-password"
                        className="inline-flex h-11 items-center rounded-md bg-primary px-4 text-[15px] font-medium text-primary-foreground hover:bg-primary/90 sm:h-10"
                    >
                        Send a new link
                    </Link>
                </div>
            </>
        );
    }

    return (
        <>
            <Head title="Choose a new password" />
            <div className="space-y-9">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Choose a new password
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        Saving it signs you in here and signs out every other device.
                    </p>
                </div>

                <form
                    className="space-y-5"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post('/reset-password', {
                            onFinish: () => form.reset('password', 'password_confirmation'),
                        });
                    }}
                >
                    <Field label="Email" error={form.errors.email}>
                        <Input
                            placeholder="you@company.co.ke"
                            value={form.data.email}
                            readOnly
                            autoComplete="username"
                        />
                    </Field>
                    <Field label="New password" error={form.errors.password}>
                        <PasswordInput
                            placeholder="At least 10 characters"
                            autoComplete="new-password"
                            autoFocus
                            value={form.data.password}
                            onChange={(event) => form.setData('password', event.target.value)}
                        />
                    </Field>
                    <Field label="Confirm new password">
                        <PasswordInput
                            placeholder="Repeat the password"
                            autoComplete="new-password"
                            value={form.data.password_confirmation}
                            onChange={(event) => form.setData('password_confirmation', event.target.value)}
                        />
                    </Field>
                    <Button
                        type="submit"
                        tone="primary"
                        className="w-full text-[15px]"
                        loading={form.processing}
                        iconAfter={<ArrowRight />}
                    >
                        Save
                    </Button>
                </form>
            </div>
        </>
    );
}
