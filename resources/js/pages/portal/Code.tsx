import { Head, Link, useForm } from '@inertiajs/react';
import { ArrowRight } from 'lucide-react';
import { Button, Field, Input } from '@/components/ui';

export default function PortalCode({ workspace, slug, email }: { workspace: string; slug: string; email: string }) {
    const form = useForm({ code: '' });

    return (
        <>
            <Head title={`${workspace} partner portal`} />
            <div className="space-y-8">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Check your email
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        If {email} has access, a code is on its way. It works for 15 minutes.
                    </p>
                </div>
                <form
                    className="space-y-5"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post(`/p/${slug}/login/code`);
                    }}
                >
                    <Field label="Code" error={form.errors.code}>
                        <Input
                            placeholder="123456"
                            autoFocus
                            inputMode="numeric"
                            autoComplete="one-time-code"
                            className="figure tracking-[0.3em]"
                            value={form.data.code}
                            onChange={(event) =>
                                form.setData('code', event.target.value.replace(/\D/g, '').slice(0, 6))
                            }
                        />
                    </Field>
                    <Button
                        type="submit"
                        tone="primary"
                        className="w-full"
                        loading={form.processing}
                        iconAfter={<ArrowRight />}
                    >
                        Sign in
                    </Button>
                </form>
                <p className="border-t pt-6 text-sm text-muted-foreground">
                    <Link
                        href={`/p/${slug}/login`}
                        className="font-medium text-primary underline-offset-4 hover:underline"
                    >
                        Use another email
                    </Link>
                </p>
            </div>
        </>
    );
}
