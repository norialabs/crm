import { Head, Link, router, useForm, usePage } from '@inertiajs/react';
import { ArrowRight, Fingerprint, LifeBuoy, Mail, Smartphone } from 'lucide-react';
import { useState } from 'react';
import { StatusNote } from '@/components/auth';
import { Button, Field, Input } from '@/components/ui';
import { passkeysSupported, authenticateWithPasskey } from '@/lib/passkeys';

interface Props {
    email: string;
    has_code: boolean;
    has_passkeys: boolean;
    email_code: boolean;
    code_sent: boolean;
    minutes: number;
}

export default function TwoFactor({ email, has_code, has_passkeys, email_code, code_sent, minutes }: Props) {
    const [recovery, setRecovery] = useState(false);
    const [passkeyError, setPasskeyError] = useState<string | null>(null);
    const [busy, setBusy] = useState(false);
    const form = useForm({ code: '', recovery_code: '' });
    const emailed = useForm({ email_code: '' });
    const resend = useForm({});
    const errors = usePage().props.errors as Record<string, string>;

    const passkey = async () => {
        setPasskeyError(null);
        setBusy(true);
        try {
            router.visit(await authenticateWithPasskey('/login/passkey/options', '/login/passkey'));
        } catch (error) {
            setPasskeyError(error instanceof Error ? error.message : 'The passkey did not work.');
        } finally {
            setBusy(false);
        }
    };

    return (
        <>
            <Head title="Confirm it's you" />
            <div className="space-y-8">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Confirm it's you
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        {email_code
                            ? code_sent
                                ? `Enter the code we emailed to ${email}. It works for ${minutes} minutes.`
                                : `Signing in with a password takes a second step for ${email}.`
                            : `${email} has a second step turned on.`}
                    </p>
                </div>
                <StatusNote />

                {has_passkeys && passkeysSupported() && (
                    <div className="space-y-2">
                        <Button
                            tone={has_code ? 'secondary' : 'primary'}
                            className="w-full"
                            icon={<Fingerprint />}
                            loading={busy}
                            onClick={passkey}
                        >
                            Use a passkey
                        </Button>
                        {passkeyError && <p className="text-sm text-destructive">{passkeyError}</p>}
                    </div>
                )}

                {email_code && code_sent && (
                    <form
                        className="space-y-5"
                        onSubmit={(event) => {
                            event.preventDefault();
                            emailed.post('/login/two-factor');
                        }}
                    >
                        <Field label="Code from your email" error={errors.email_code}>
                            <Input
                                autoFocus
                                inputMode="numeric"
                                autoComplete="one-time-code"
                                placeholder="123456"
                                className="figure tracking-[0.3em]"
                                value={emailed.data.email_code}
                                onChange={(event) =>
                                    emailed.setData('email_code', event.target.value.replace(/\D/g, '').slice(0, 6))
                                }
                            />
                        </Field>
                        <Button
                            type="submit"
                            tone="primary"
                            className="w-full"
                            loading={emailed.processing}
                            iconAfter={<ArrowRight />}
                        >
                            Continue
                        </Button>
                    </form>
                )}

                {email_code && (
                    <Button
                        tone={code_sent ? 'ghost' : 'secondary'}
                        className="w-full"
                        icon={<Mail />}
                        loading={resend.processing}
                        onClick={() => resend.post('/login/two-factor/email')}
                    >
                        {code_sent ? 'Send a new code' : 'Email me a code'}
                    </Button>
                )}
                {email_code && !code_sent && errors.email_code && (
                    <p className="text-sm text-destructive">{errors.email_code}</p>
                )}

                {has_code && (
                    <form
                        className="space-y-5"
                        onSubmit={(event) => {
                            event.preventDefault();
                            form.transform((data) =>
                                recovery ? { recovery_code: data.recovery_code } : { code: data.code },
                            );
                            form.post('/login/two-factor');
                        }}
                    >
                        {recovery ? (
                            <Field label="Recovery code" error={form.errors.recovery_code}>
                                <Input
                                    autoFocus
                                    autoComplete="off"
                                    placeholder="abcd-efgh"
                                    value={form.data.recovery_code}
                                    onChange={(event) => form.setData('recovery_code', event.target.value)}
                                />
                            </Field>
                        ) : (
                            <Field label="Code from your authenticator app" error={form.errors.code}>
                                <Input
                                    autoFocus
                                    inputMode="numeric"
                                    autoComplete="one-time-code"
                                    placeholder="123456"
                                    className="figure tracking-[0.3em]"
                                    value={form.data.code}
                                    onChange={(event) =>
                                        form.setData('code', event.target.value.replace(/\D/g, '').slice(0, 6))
                                    }
                                />
                            </Field>
                        )}
                        <Button
                            type="submit"
                            tone="primary"
                            className="w-full"
                            loading={form.processing}
                            iconAfter={<ArrowRight />}
                        >
                            Continue
                        </Button>
                        <button
                            type="button"
                            className="mx-auto flex items-center gap-1.5 text-sm text-muted-foreground underline-offset-4 hover:text-foreground hover:underline [&_svg]:size-3.5"
                            onClick={() => {
                                setRecovery(!recovery);
                                form.clearErrors();
                            }}
                        >
                            {recovery ? <Smartphone /> : <LifeBuoy />}
                            {recovery ? 'Use the app code' : 'Use a recovery code'}
                        </button>
                    </form>
                )}

                <p className="border-t pt-6 text-sm text-muted-foreground">
                    Not you?{' '}
                    <Link href="/login" className="font-medium text-primary underline-offset-4 hover:underline">
                        Start again
                    </Link>
                </p>
            </div>
        </>
    );
}
