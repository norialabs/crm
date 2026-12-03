import { Head, Link, useForm } from '@inertiajs/react';
import { ArrowRight, RotateCw } from 'lucide-react';
import { useState } from 'react';
import { Button, Field, Input } from '@/components/ui';

interface Props {
    email: string;
    code: string;
    minutes: number;
}

export default function Code({ email, code, minutes }: Props) {
    const form = useForm({ email, code });
    const resend = useForm({ email });
    const [resent, setResent] = useState(false);

    const submit = (value = form.data.code) => {
        form.transform((data) => ({ ...data, code: value }));
        form.post('/login/code/verify', { onError: () => form.setData('code', '') });
    };

    return (
        <>
            <Head title="Check your email" />
            <div className="space-y-9">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Check your email
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        We sent a 6-digit OTP to <span className="figure text-foreground">{email}</span>. It works for{' '}
                        {minutes} minutes.
                    </p>
                </div>

                <form
                    className="space-y-5"
                    onSubmit={(event) => {
                        event.preventDefault();
                        submit();
                    }}
                >
                    <Field label="OTP" error={form.errors.code ?? form.errors.email ?? resend.errors.email}>
                        <Input
                            placeholder="000000"
                            inputMode="numeric"
                            autoComplete="one-time-code"
                            autoFocus
                            maxLength={6}
                            className="figure h-14 text-center text-2xl tracking-[0.4em] sm:h-14"
                            value={form.data.code}
                            onChange={(event) => {
                                const digits = event.target.value.replace(/\D/g, '').slice(0, 6);
                                form.setData('code', digits);
                                form.clearErrors('code');
                                if (digits.length === 6 && code === '') submit(digits);
                            }}
                        />
                    </Field>
                    <Button
                        type="submit"
                        tone="primary"
                        className="w-full text-[15px]"
                        loading={form.processing}
                        disabled={form.data.code.length !== 6}
                        iconAfter={<ArrowRight />}
                    >
                        Verify
                    </Button>
                </form>

                <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-6 text-sm text-muted-foreground">
                    <Link href="/login" className="underline-offset-4 hover:text-foreground hover:underline">
                        Change email
                    </Link>
                    <button
                        type="button"
                        disabled={resend.processing}
                        className="flex items-center gap-1.5 font-medium text-primary underline-offset-4 hover:underline disabled:opacity-50 [&_svg]:size-3.5"
                        onClick={() =>
                            resend.post('/login/code', {
                                preserveState: true,
                                preserveScroll: true,
                                onSuccess: () => setResent(true),
                            })
                        }
                    >
                        <RotateCw className={resend.processing ? 'animate-spin' : undefined} />
                        {resent ? 'OTP sent' : 'Resend OTP'}
                    </button>
                </div>
            </div>
        </>
    );
}
