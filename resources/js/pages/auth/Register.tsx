import { Head, Link, useForm } from '@inertiajs/react';
import { ArrowRight } from 'lucide-react';
import { OrDivider, ProviderButtons, type SignInProvider } from '@/components/auth';
import { Badge, Button, Field, Input, Select, cx } from '@/components/ui';
import { currencyCodes, currencySymbol } from '@/lib/format';
import type { BillingCycle, Plan, PlanSpec } from '@/types';

interface Props {
    currency: string;
    email: string | null;
    name: string | null;
    provider: string | null;
    providers: SignInProvider[];
    plans: PlanSpec[];
    default_plan: Plan;
}

const linkClass = 'font-medium text-primary underline-offset-4 hover:underline';

export default function Register(props: Props) {
    return (
        <>
            <Head title="Create a workspace" />
            <div className="space-y-9">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Create a workspace
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        {props.email
                            ? "Almost there. Name yourself and your workspace, and you're in."
                            : "You'll be its owner. No password needed: confirm your email and you're in."}
                    </p>
                </div>
                {props.email ? <Finish {...props} email={props.email} /> : <Start providers={props.providers} />}
                <p className="border-t pt-6 text-sm text-muted-foreground">
                    Invited to a team? Open the link in your invitation email instead. Already have an account?{' '}
                    <Link href="/login" className={linkClass}>
                        Sign in
                    </Link>
                </p>
            </div>
        </>
    );
}

function Start({ providers }: { providers: SignInProvider[] }) {
    const form = useForm({ email: '' });

    return (
        <div className="space-y-6">
            <ProviderButtons providers={providers} />
            {providers.length > 0 && <OrDivider />}
            <form
                className="space-y-5"
                onSubmit={(event) => {
                    event.preventDefault();
                    form.post('/login/code');
                }}
            >
                <Field label="Work email" error={form.errors.email}>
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
                <Button
                    type="submit"
                    tone="primary"
                    className="w-full text-[15px]"
                    loading={form.processing}
                    iconAfter={<ArrowRight />}
                >
                    Get OTP
                </Button>
            </form>
        </div>
    );
}

function Finish({ currency, email, name, provider, plans, default_plan }: Props & { email: string }) {
    const form = useForm({
        name: name ?? '',
        workspace: '',
        currency,
        plan: default_plan,
        billing_cycle: 'monthly' as BillingCycle,
    });

    return (
        <form
            className="space-y-5"
            onSubmit={(event) => {
                event.preventDefault();
                form.post('/register');
            }}
        >
            <div className="flex items-center justify-between gap-3 rounded-md border bg-card px-3.5 py-2.5 text-sm">
                <span className="min-w-0 truncate">
                    <span className="text-muted-foreground">{provider ? `${provider} account` : 'Confirmed'} </span>
                    <span className="figure">{email}</span>
                </span>
                <Link
                    href="/login"
                    className="shrink-0 text-xs text-muted-foreground underline-offset-4 hover:underline"
                >
                    Not you?
                </Link>
            </div>
            <Field label="Your name" error={form.errors.name}>
                <Input
                    placeholder="Your full name"
                    autoComplete="name"
                    autoFocus={!name}
                    value={form.data.name}
                    onChange={(event) => form.setData('name', event.target.value)}
                />
            </Field>
            <div className="grid grid-cols-[1fr_6rem] gap-3">
                <Field label="Workspace name" error={form.errors.workspace}>
                    <Input
                        placeholder="Your company"
                        autoFocus={Boolean(name)}
                        value={form.data.workspace}
                        onChange={(event) => form.setData('workspace', event.target.value)}
                    />
                </Field>
                <Field label="Currency" error={form.errors.currency}>
                    <Select
                        value={form.data.currency}
                        onChange={(event) => form.setData('currency', event.target.value)}
                    >
                        {currencyCodes().map((code) => (
                            <option key={code} value={code}>
                                {code} ({currencySymbol(code)})
                            </option>
                        ))}
                    </Select>
                </Field>
            </div>
            <div className="space-y-2">
                <div className="flex items-center justify-between gap-2">
                    <span className="text-sm font-medium">Choose a plan</span>
                    <div className="inline-flex rounded-md border bg-muted/30 p-0.5 text-[11px]">
                        {(['monthly', 'annual'] as const).map((cycle) => (
                            <button
                                key={cycle}
                                type="button"
                                onClick={() => form.setData('billing_cycle', cycle)}
                                className={cx(
                                    'rounded px-2 py-0.5 font-medium capitalize',
                                    form.data.billing_cycle === cycle
                                        ? 'bg-card text-foreground shadow-sm'
                                        : 'text-muted-foreground',
                                )}
                            >
                                {cycle === 'annual' ? 'Annual (2 mo free)' : 'Monthly'}
                            </button>
                        ))}
                    </div>
                </div>
                <div className="grid grid-cols-2 gap-2">
                    {plans.map((spec) => {
                        const selected = form.data.plan === spec.key;
                        const price =
                            form.data.billing_cycle === 'annual' && spec.annual_monthly_minor > 0
                                ? spec.annual_monthly_minor
                                : spec.monthly_minor;
                        return (
                            <button
                                key={spec.key}
                                type="button"
                                onClick={() => form.setData('plan', spec.key)}
                                className={cx(
                                    'rounded-md border p-2.5 text-left transition-colors',
                                    selected ? 'border-primary bg-primary/5' : 'bg-card hover:bg-accent',
                                )}
                            >
                                <div className="flex items-center justify-between gap-1">
                                    <span className="text-sm font-semibold">{spec.name}</span>
                                    {spec.recommended && <Badge tone="success">Popular</Badge>}
                                </div>
                                <span className="figure mt-0.5 block text-xs font-medium">
                                    Ksh {price.toLocaleString()}/mo
                                </span>
                                <span className="mt-0.5 block text-[11px] text-muted-foreground">
                                    {spec.included_seats} {spec.included_seats === 1 ? 'user' : 'users'} -{' '}
                                    {spec.included_ai_replies}
                                </span>
                            </button>
                        );
                    })}
                </div>
                <p className="text-[11px] text-muted-foreground">
                    14-day trial capped at Ksh 200 in AI spend. No free tier. Prices are VAT-exclusive.
                </p>
            </div>
            <Button
                type="submit"
                tone="primary"
                className="w-full text-[15px]"
                loading={form.processing}
                iconAfter={<ArrowRight />}
            >
                Start 14-day trial
            </Button>
            <p className="text-xs text-muted-foreground">
                You'll sign in with {provider ?? 'an OTP sent to this email'}. A password is optional; add one from your
                account whenever you like.
            </p>
        </form>
    );
}
