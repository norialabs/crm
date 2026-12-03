import { Head, Link, useForm } from '@inertiajs/react';
import { ArrowRight } from 'lucide-react';
import { StatusNote } from '@/components/auth';
import { Button, Field, Input } from '@/components/ui';

export default function SSO() {
    const form = useForm({ email: '' });

    return (
        <>
            <Head title="Company sign-in" />
            <div className="space-y-8">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Company sign-in
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        Sign in through your company's identity provider, such as Okta, Microsoft Entra or Google
                        Workspace.
                    </p>
                </div>
                <StatusNote />
                <form
                    className="space-y-5"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post('/sso');
                    }}
                >
                    <Field label="Work email" error={form.errors.email}>
                        <Input
                            type="email"
                            autoFocus
                            autoComplete="email"
                            placeholder="you@company.co.ke"
                            value={form.data.email}
                            onChange={(event) => form.setData('email', event.target.value)}
                        />
                    </Field>
                    <Button
                        type="submit"
                        tone="primary"
                        className="w-full"
                        loading={form.processing}
                        iconAfter={<ArrowRight />}
                    >
                        Continue
                    </Button>
                </form>
                <p className="border-t pt-6 text-sm text-muted-foreground">
                    <Link href="/login" className="font-medium text-primary underline-offset-4 hover:underline">
                        Other ways to sign in
                    </Link>
                </p>
            </div>
        </>
    );
}
