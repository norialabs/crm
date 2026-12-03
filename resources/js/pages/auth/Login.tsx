import { Head, Link, router, useForm } from '@inertiajs/react';
import { ArrowRight, Building, Fingerprint, KeyRound, Mail } from 'lucide-react';
import { useState } from 'react';
import { OrDivider, ProviderButtons, type SignInProvider, StatusNote } from '@/components/auth';
import { Button, ButtonLink, Field, Input, PasswordInput } from '@/components/ui';
import { passkeysSupported, authenticateWithPasskey } from '@/lib/passkeys';

const linkClass = 'font-medium text-primary underline-offset-4 hover:underline';

export default function Login({ providers }: { providers: SignInProvider[] }) {
    const [usePassword, setUsePassword] = useState(false);
    const [passkeyError, setPasskeyError] = useState<string | null>(null);
    const [signingIn, setSigningIn] = useState(false);
    const form = useForm({ email: '', password: '' });

    const signInWithPasskey = async () => {
        setPasskeyError(null);
        setSigningIn(true);
        try {
            const redirect = await authenticateWithPasskey('/login/passkey/options', '/login/passkey');
            router.visit(redirect);
        } catch (error) {
            setPasskeyError(error instanceof Error ? error.message : 'The passkey did not work.');
        } finally {
            setSigningIn(false);
        }
    };

    return (
        <>
            <Head title="Sign in" />
            <div className="space-y-9">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">Sign in</h1>
                    <p className="text-[15px] text-muted-foreground">Pick up where your pipeline left off.</p>
                </div>

                <StatusNote />

                <div className="space-y-6">
                    <ProviderButtons providers={providers} />
                    <div className="grid gap-2 sm:grid-cols-2">
                        {passkeysSupported() && (
                            <Button icon={<Fingerprint />} loading={signingIn} onClick={signInWithPasskey}>
                                Passkey
                            </Button>
                        )}
                        <ButtonLink href="/sso" icon={<Building />}>
                            Company SSO
                        </ButtonLink>
                    </div>
                    {passkeyError && <p className="text-sm text-destructive">{passkeyError}</p>}
                    <OrDivider />

                    <form
                        className="space-y-5"
                        onSubmit={(event) => {
                            event.preventDefault();
                            if (usePassword) {
                                form.transform((data) => data);
                                form.post('/login', { onFinish: () => form.reset('password') });
                            } else {
                                form.transform(({ email }) => ({ email, password: '' }));
                                form.post('/login/code');
                            }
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
                        {usePassword && (
                            <Field
                                label="Password"
                                error={form.errors.password}
                                hint={
                                    <Link href="/forgot-password" className={linkClass}>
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
                        )}
                        <Button
                            type="submit"
                            tone="primary"
                            className="w-full text-[15px]"
                            loading={form.processing}
                            iconAfter={<ArrowRight />}
                        >
                            {usePassword ? 'Sign in' : 'Get OTP'}
                        </Button>
                        <button
                            type="button"
                            className="mx-auto flex items-center gap-1.5 text-sm text-muted-foreground underline-offset-4 hover:text-foreground hover:underline [&_svg]:size-3.5"
                            onClick={() => {
                                setUsePassword(!usePassword);
                                form.clearErrors();
                            }}
                        >
                            {usePassword ? <Mail /> : <KeyRound />}
                            {usePassword ? 'Use OTP' : 'Use password'}
                        </button>
                    </form>
                </div>

                <p className="border-t pt-6 text-sm text-muted-foreground">
                    Setting up for a new team?{' '}
                    <Link href="/register" className={linkClass}>
                        Create a workspace
                    </Link>
                </p>
            </div>
        </>
    );
}
