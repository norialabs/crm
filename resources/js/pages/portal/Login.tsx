import { Head, useForm } from '@inertiajs/react';
import { ArrowRight } from 'lucide-react';
import { Button, Field, Input } from '@/components/ui';

export default function PortalLogin({ workspace, slug }: { workspace: string; slug: string }) {
    const form = useForm({ email: '' });

    return (
        <>
            <Head title={`${workspace} partner portal`} />
            <div className="space-y-8">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Partner portal
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        Sign in to {workspace}'s portal with the email they invited.
                    </p>
                </div>
                <form
                    className="space-y-5"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post(`/p/${slug}/login`);
                    }}
                >
                    <Field label="Email" error={form.errors.email}>
                        <Input
                            placeholder="you@partner.co.ke"
                            type="email"
                            autoFocus
                            autoComplete="email"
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
                        Get OTP
                    </Button>
                </form>
            </div>
        </>
    );
}
