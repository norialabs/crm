import { ArrowRight } from 'lucide-react';
import { Head, Link, useForm } from '@inertiajs/react';
import { Button, Field, Input } from '@/components/ui';
import type { Role } from '@/types';

interface Props {
    token: string;
    workspace: string;
    email: string;
    role: Role;
    signed_in_as: string | null;
}

export default function Accept({ token, workspace, email, role, signed_in_as }: Props) {
    const signedIn = signed_in_as !== null;
    const form = useForm({ name: '', signed_in: signedIn });

    return (
        <>
            <Head title={`Join ${workspace}`} />
            <div className="space-y-9">
                <div className="space-y-2">
                    <span className="eyebrow">Invitation</span>
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Join {workspace}
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        You were invited as <span className="font-medium text-foreground capitalize">{role}</span> at{' '}
                        <span className="figure text-foreground">{email}</span>.
                    </p>
                </div>
                <form
                    className="space-y-5"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post(`/invitations/${token}`);
                    }}
                >
                    {signedIn ? (
                        <p className="rounded-md border bg-card px-3 py-2.5 text-sm text-muted-foreground">
                            Signed in as <span className="figure text-foreground">{signed_in_as}</span>
                        </p>
                    ) : (
                        <>
                            <Field label="Your name" error={form.errors.name}>
                                <Input
                                    placeholder="Your full name"
                                    autoFocus
                                    autoComplete="name"
                                    value={form.data.name}
                                    onChange={(event) => form.setData('name', event.target.value)}
                                />
                            </Field>
                            <p className="text-xs text-muted-foreground">
                                No password needed. Next time, sign in with a code sent to {email}.
                            </p>
                        </>
                    )}
                    {form.errors.signed_in && <p className="text-sm text-destructive">{form.errors.signed_in}</p>}
                    <Button
                        type="submit"
                        tone="primary"
                        className="w-full text-[15px]"
                        loading={form.processing}
                        iconAfter={<ArrowRight />}
                    >
                        Join
                    </Button>
                </form>
                {!signedIn && (
                    <p className="border-t pt-6 text-sm text-muted-foreground">
                        Already have an account?{' '}
                        <Link href="/login" className="font-medium text-primary underline-offset-4 hover:underline">
                            Sign in
                        </Link>{' '}
                        and you'll come straight back here.
                    </p>
                )}
            </div>
        </>
    );
}
