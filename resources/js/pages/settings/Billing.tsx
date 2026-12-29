import { Head, router, useForm } from '@inertiajs/react';
import { Check, CreditCard, ShieldCheck, Sparkles, X } from 'lucide-react';
import { useState } from 'react';
import { Badge, Button, ConfirmButton, Field, Input, PageHeader, Panel, Table, Td, Th, cx } from '@/components/ui';
import { SettingsTabs } from '@/layouts';
import { date } from '@/lib/format';
import type { BillingCycle, BillingEvent, BillingUsage, Plan, PlanSpec, SubscriptionStatus } from '@/types';

interface AddOn {
    key: string;
    name: string;
    price: string;
    note: string;
}

interface BillingInfo {
    plan: Plan;
    billing_cycle: BillingCycle;
    subscription_status: SubscriptionStatus;
    trial_ends_at: string | null;
    current_period_ends_at: string | null;
    grace_ends_at: string | null;
    extra_seats: number;
    pending_plan: Plan | null;
    pending_billing_cycle: BillingCycle | null;
    monthly_recurring_minor: number;
    period_amount_minor: number;
    trial_days: number;
    grace_days: number;
    trial_ai_budget_minor: number;
}

interface Props {
    billing: BillingInfo;
    current_spec: PlanSpec;
    plans: PlanSpec[];
    usage: BillingUsage;
    addons: AddOn[];
    events: BillingEvent[];
    can_manage: boolean;
}

const statusTone: Record<SubscriptionStatus, 'success' | 'primary' | 'warning' | 'destructive'> = {
    active: 'success',
    trial: 'primary',
    grace: 'warning',
    suspended: 'destructive',
};

const eventLabels: Record<string, string> = {
    trial_started: 'Trial started',
    activated: 'Plan activated',
    plan_changed: 'Plan changed',
    downgrade_scheduled: 'Downgrade scheduled',
    downgrade_canceled: 'Downgrade canceled',
    extra_seats_updated: 'Extra seats updated',
    topup_added: 'AI credit top-up',
    grace_entered: 'Grace period started',
    suspended: 'Workspace suspended',
    restored: 'Workspace restored',
    platform_updated: 'Subscription updated',
};

function ksh(amount: number): string {
    return `Ksh ${Math.round(amount).toLocaleString()}`;
}

function limitLabel(limit: number): string {
    if (limit <= 0) return 'Unlimited';
    return limit.toLocaleString();
}

function Meter({ label, used, limit, hint }: { label: string; used: number; limit: number; hint?: string }) {
    const unlimited = limit < 0;
    const percent = unlimited || limit === 0 ? 0 : Math.min(100, Math.round((used / limit) * 100));
    const full = !unlimited && limit > 0 && used >= limit;

    return (
        <div className="space-y-1.5 rounded-md border bg-card p-3">
            <div className="flex items-center justify-between gap-2 text-sm">
                <span className="font-medium">{label}</span>
                <span className={cx('figure text-xs', full ? 'font-medium text-destructive' : 'text-muted-foreground')}>
                    {used.toLocaleString()} / {unlimited ? 'Unlimited' : limit.toLocaleString()}
                </span>
            </div>
            {!unlimited && limit > 0 && (
                <div className="h-1.5 overflow-hidden rounded-full bg-muted">
                    <div
                        className={cx('h-full rounded-full transition-all', full ? 'bg-destructive' : 'bg-primary')}
                        style={{ width: `${percent}%` }}
                    />
                </div>
            )}
            {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
        </div>
    );
}

export default function Billing({ billing, current_spec, plans, usage, addons, events, can_manage }: Props) {
    const [cycle, setCycle] = useState<BillingCycle>(billing.billing_cycle);
    const currentIndex = plans.findIndex((spec) => spec.key === billing.plan);
    const seatForm = useForm({ extra_seats: String(billing.extra_seats) });

    const changePlan = (plan: Plan) => {
        router.put('/settings/billing/plan', { plan, billing_cycle: cycle }, { preserveScroll: true });
    };

    return (
        <>
            <Head title="Billing" />
            <PageHeader eyebrow="Settings" title="Billing">
                <SettingsTabs current="billing" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                <Panel title="Current subscription" note="No free tier; 14-day trial capped at Ksh 200 AI spend.">
                    <div className="flex flex-wrap items-start justify-between gap-4">
                        <div className="space-y-1.5">
                            <div className="flex flex-wrap items-center gap-2">
                                <span className="font-display text-2xl font-semibold">{current_spec.name}</span>
                                <Badge tone={statusTone[billing.subscription_status]}>
                                    {billing.subscription_status}
                                </Badge>
                                <Badge tone="neutral">{billing.billing_cycle}</Badge>
                            </div>
                            <p className="text-sm text-muted-foreground">{current_spec.tagline}</p>
                            <div className="space-y-0.5 text-xs text-muted-foreground">
                                {billing.subscription_status === 'trial' && billing.trial_ends_at && (
                                    <p>Trial ends {date(billing.trial_ends_at)}.</p>
                                )}
                                {billing.subscription_status === 'active' && billing.current_period_ends_at && (
                                    <p>Current period ends {date(billing.current_period_ends_at)}.</p>
                                )}
                                {billing.subscription_status === 'grace' && billing.grace_ends_at && (
                                    <p className="text-warning-foreground">
                                        Grace period ends {date(billing.grace_ends_at)}. Renew before then to avoid
                                        suspension.
                                    </p>
                                )}
                                {billing.extra_seats > 0 && (
                                    <p>
                                        Includes {billing.extra_seats} extra seat
                                        {billing.extra_seats === 1 ? '' : 's'} at {ksh(current_spec.extra_seat_minor)}
                                        /mo each.
                                    </p>
                                )}
                            </div>
                        </div>
                        <div className="rounded-md border bg-muted/30 px-4 py-3 text-right">
                            <p className="figure text-xl font-semibold">
                                {billing.plan === 'enterprise'
                                    ? `From ${ksh(billing.monthly_recurring_minor)}/mo`
                                    : `${ksh(billing.monthly_recurring_minor)}/mo`}
                            </p>
                            <p className="figure text-xs text-muted-foreground">
                                {billing.billing_cycle === 'annual'
                                    ? `${ksh(billing.period_amount_minor)}/yr (pay 10 months, 2 free)`
                                    : 'Billed monthly via M-Pesa / card'}
                            </p>
                        </div>
                    </div>
                    {billing.pending_plan && (
                        <div className="mt-4 flex flex-wrap items-center justify-between gap-3 rounded-md border border-warning/40 bg-warning/10 px-3 py-2.5 text-sm">
                            <span>
                                Downgrade to <strong className="font-medium capitalize">{billing.pending_plan}</strong>
                                {billing.pending_billing_cycle ? ` (${billing.pending_billing_cycle})` : ''} is
                                scheduled for your next billing cycle. Nothing is deleted.
                            </span>
                            {can_manage && (
                                <Button
                                    size="sm"
                                    icon={<X />}
                                    onClick={() => router.delete('/settings/billing/plan', { preserveScroll: true })}
                                >
                                    Keep {current_spec.name}
                                </Button>
                            )}
                        </div>
                    )}
                </Panel>

                <Panel title="Usage and limits" note="Tracked live against your current plan">
                    <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                        <Meter
                            label="Seats"
                            used={usage.seats_used}
                            limit={usage.seat_limit === 0 ? -1 : usage.seat_limit}
                            hint={
                                usage.pending_invitations > 0
                                    ? `${usage.pending_invitations} pending invitation${usage.pending_invitations === 1 ? '' : 's'}`
                                    : undefined
                            }
                        />
                        <Meter
                            label="WhatsApp numbers"
                            used={usage.whatsapp_used}
                            limit={usage.whatsapp_limit}
                            hint={
                                usage.whatsapp_limit === 0
                                    ? 'Click-to-chat only on Solo. Upgrade to Micro for Cloud API.'
                                    : undefined
                            }
                        />
                        <Meter label="Pipelines" used={usage.pipelines_used} limit={usage.pipelines_limit} />
                        <Meter label="Lead forms" used={usage.forms_used} limit={usage.forms_limit} />
                        <Meter label="Knowledge sources" used={usage.kb_used} limit={usage.kb_limit} />
                        <div className="space-y-1.5 rounded-md border bg-card p-3">
                            <div className="flex items-center justify-between gap-2 text-sm">
                                <span className="flex items-center gap-1.5 font-medium">
                                    <Sparkles className="size-3.5 text-primary" />
                                    AI allowance
                                </span>
                                <span className="figure text-xs text-muted-foreground">
                                    {usage.ai_using_own_key
                                        ? 'BYO key (unlimited)'
                                        : usage.ai_total_budget_minor === 0
                                          ? 'Custom'
                                          : `${ksh(usage.ai_spent_kes)} / ${ksh(usage.ai_total_budget_minor)}`}
                                </span>
                            </div>
                            {!usage.ai_using_own_key && usage.ai_total_budget_minor > 0 && (
                                <div className="h-1.5 overflow-hidden rounded-full bg-muted">
                                    <div
                                        className={cx(
                                            'h-full rounded-full transition-all',
                                            usage.ai_spent_kes >= usage.ai_total_budget_minor
                                                ? 'bg-destructive'
                                                : 'bg-primary',
                                        )}
                                        style={{
                                            width: `${Math.min(100, Math.round((usage.ai_spent_kes / usage.ai_total_budget_minor) * 100))}%`,
                                        }}
                                    />
                                </div>
                            )}
                            <p className="text-xs text-muted-foreground">
                                {usage.ai_using_own_key
                                    ? 'Using your own provider key at Ksh 0 markup.'
                                    : usage.ai_estimated_replies_left !== null
                                      ? `About ${usage.ai_estimated_replies_left.toLocaleString()} fast replies left this month.`
                                      : 'Custom monthly budget.'}
                                {usage.ai_topup_minor > 0 && (
                                    <>
                                        {' '}
                                        Includes {ksh(usage.ai_topup_minor)} top-up credit
                                        {usage.ai_topup_expires_at
                                            ? ` (expires ${date(usage.ai_topup_expires_at)})`
                                            : ''}
                                        .
                                    </>
                                )}
                            </p>
                        </div>
                    </div>

                    {can_manage && current_spec.allows_extra_seats && current_spec.extra_seat_minor > 0 && (
                        <form
                            className="mt-4 flex flex-wrap items-end gap-3 border-t pt-4"
                            onSubmit={(event) => {
                                event.preventDefault();
                                seatForm.transform((data) => ({ extra_seats: Number(data.extra_seats) || 0 }));
                                seatForm.put('/settings/billing/seats', { preserveScroll: true });
                            }}
                        >
                            <Field
                                label={`Extra seats (${ksh(current_spec.extra_seat_minor)}/mo each)`}
                                error={seatForm.errors.extra_seats}
                                className="w-56"
                            >
                                <Input
                                    type="number"
                                    placeholder="0"
                                    min={0}
                                    max={10000}
                                    value={seatForm.data.extra_seats}
                                    onChange={(event) => seatForm.setData('extra_seats', event.target.value)}
                                />
                            </Field>
                            <Button type="submit" loading={seatForm.processing}>
                                Update seats
                            </Button>
                        </form>
                    )}
                </Panel>

                <Panel
                    title="Plans"
                    note="Upgrade immediately or schedule a downgrade for the next billing cycle with zero data loss"
                >
                    <div className="mb-4 flex items-center justify-between gap-3">
                        <div className="inline-flex rounded-md border bg-muted/30 p-0.5 text-xs">
                            <button
                                type="button"
                                onClick={() => setCycle('monthly')}
                                className={cx(
                                    'rounded px-3 py-1.5 font-medium transition-colors',
                                    cycle === 'monthly'
                                        ? 'bg-card text-foreground shadow-sm'
                                        : 'text-muted-foreground hover:text-foreground',
                                )}
                            >
                                Monthly
                            </button>
                            <button
                                type="button"
                                onClick={() => setCycle('annual')}
                                className={cx(
                                    'rounded px-3 py-1.5 font-medium transition-colors',
                                    cycle === 'annual'
                                        ? 'bg-card text-foreground shadow-sm'
                                        : 'text-muted-foreground hover:text-foreground',
                                )}
                            >
                                Annual (2 months free)
                            </button>
                        </div>
                        <span className="text-xs text-muted-foreground">All prices are in KES (VAT-exclusive).</span>
                    </div>

                    <div className="grid gap-3 md:grid-cols-2 lg:grid-cols-3">
                        {plans.map((spec, index) => {
                            const isCurrent = spec.key === billing.plan;
                            const sameCycle = cycle === billing.billing_cycle;
                            const isUpgrade = index > currentIndex;
                            const monthlyPrice =
                                cycle === 'annual' && spec.annual_monthly_minor > 0
                                    ? spec.annual_monthly_minor
                                    : spec.monthly_minor;

                            return (
                                <div
                                    key={spec.key}
                                    className={cx(
                                        'flex flex-col rounded-lg border bg-card p-4',
                                        isCurrent && 'border-primary ring-1 ring-primary/20',
                                    )}
                                >
                                    <div className="flex items-start justify-between gap-2">
                                        <div>
                                            <h3 className="font-display text-lg font-semibold">{spec.name}</h3>
                                            <p className="text-xs text-muted-foreground">{spec.tagline}</p>
                                        </div>
                                        {isCurrent ? (
                                            <Badge tone="primary">Current</Badge>
                                        ) : (
                                            spec.recommended && <Badge tone="success">Popular</Badge>
                                        )}
                                    </div>
                                    <div className="mt-3">
                                        <p className="figure text-2xl font-semibold">
                                            {spec.self_serve ? ksh(monthlyPrice) : `From ${ksh(monthlyPrice)}`}
                                            <span className="text-xs font-normal text-muted-foreground">/mo</span>
                                        </p>
                                        <p className="figure text-[11px] text-muted-foreground">
                                            {spec.self_serve && cycle === 'annual'
                                                ? `${ksh(spec.annual_total_minor)}/yr (pay for 10 months)`
                                                : spec.self_serve
                                                  ? 'Billed monthly'
                                                  : 'Custom annual agreement'}
                                        </p>
                                    </div>
                                    <div className="mt-3 grid grid-cols-2 gap-1.5 rounded-md bg-muted/30 p-2 text-[11px]">
                                        <span>
                                            Seats: <strong>{spec.included_seats || 'Custom'}</strong>
                                        </span>
                                        <span>
                                            WhatsApp:{' '}
                                            <strong>
                                                {spec.max_whatsapp_numbers < 0 ? 'Custom' : spec.max_whatsapp_numbers}
                                            </strong>
                                        </span>
                                        <span>
                                            AI: <strong>{spec.included_ai_replies}</strong>
                                        </span>
                                        <span>
                                            KB: <strong>{limitLabel(spec.max_kb_sources)}</strong>
                                        </span>
                                    </div>
                                    <ul className="mt-3 flex-1 space-y-1.5 text-xs text-muted-foreground">
                                        {spec.highlights.map((item) => (
                                            <li key={item} className="flex items-start gap-1.5">
                                                <Check className="mt-0.5 size-3.5 shrink-0 text-primary" />
                                                <span>{item}</span>
                                            </li>
                                        ))}
                                    </ul>
                                    <div className="mt-4">
                                        {!spec.self_serve ? (
                                            <a
                                                href="mailto:hello@noria.co.ke?subject=Noria%20CRM%20Enterprise"
                                                className="inline-flex h-9 w-full items-center justify-center rounded-md border bg-background px-3 text-sm font-medium hover:bg-accent"
                                            >
                                                Contact sales
                                            </a>
                                        ) : !can_manage ? (
                                            <Button className="w-full" disabled>
                                                Managers only
                                            </Button>
                                        ) : isCurrent && sameCycle ? (
                                            <Button className="w-full" disabled>
                                                Current plan
                                            </Button>
                                        ) : isUpgrade || billing.subscription_status === 'trial' || isCurrent ? (
                                            <Button
                                                tone={isUpgrade ? 'primary' : 'secondary'}
                                                className="w-full"
                                                onClick={() => changePlan(spec.key)}
                                            >
                                                {isCurrent
                                                    ? `Switch to ${cycle}`
                                                    : isUpgrade
                                                      ? `Upgrade to ${spec.name}`
                                                      : `Switch to ${spec.name}`}
                                            </Button>
                                        ) : (
                                            <ConfirmButton
                                                confirmLabel={`Schedule ${spec.name}`}
                                                description={`Your workspace moves to ${spec.name} (${cycle}) on the next billing cycle. Nothing is deleted; extra modules and seats above the limit are gated until brought within limits.`}
                                                onConfirm={() => changePlan(spec.key)}
                                            >
                                                Downgrade to {spec.name}
                                            </ConfirmButton>
                                        )}
                                    </div>
                                </div>
                            );
                        })}
                    </div>
                </Panel>

                <Panel
                    title="Add-ons and pass-through fees"
                    note="Optional services billed via M-Pesa STK Push or invoice once Noria Pay is live"
                >
                    <div className="grid gap-3 sm:grid-cols-2">
                        {addons.map((addon) => (
                            <div key={addon.key} className="rounded-md border bg-card p-3">
                                <div className="flex items-start justify-between gap-2">
                                    <span className="text-sm font-medium">{addon.name}</span>
                                    <span className="figure shrink-0 text-xs font-medium text-primary">
                                        {addon.price}
                                    </span>
                                </div>
                                <p className="mt-1 text-xs text-muted-foreground">{addon.note}</p>
                            </div>
                        ))}
                    </div>
                    <p className="mt-3 flex items-center gap-2 text-xs text-muted-foreground">
                        <CreditCard className="size-3.5 shrink-0" />
                        Self-serve M-Pesa STK Push checkout and automatic eTIMS receipts connect through Noria Pay. To
                        activate a plan or add AI credit top-ups now, email{' '}
                        <a href="mailto:hello@noria.co.ke" className="text-primary hover:underline">
                            hello@noria.co.ke
                        </a>
                        .
                    </p>
                </Panel>

                <Panel title="Billing history" note="Append-only record of plan and credit changes" flush>
                    {events.length === 0 ? (
                        <p className="px-4 py-6 text-sm text-muted-foreground">No billing events yet.</p>
                    ) : (
                        <Table>
                            <thead>
                                <tr>
                                    <Th>Date</Th>
                                    <Th>Event</Th>
                                    <Th>Plan</Th>
                                    <Th align="right">Amount</Th>
                                    <Th>Reference</Th>
                                </tr>
                            </thead>
                            <tbody>
                                {events.map((event) => (
                                    <tr key={event.id}>
                                        <Td className="figure text-xs text-muted-foreground">
                                            {date(event.created_at)}
                                        </Td>
                                        <Td>
                                            <span className="flex items-center gap-1.5 text-sm font-medium">
                                                <ShieldCheck className="size-3.5 text-muted-foreground" />
                                                {eventLabels[event.kind] ?? event.kind}
                                            </span>
                                            {event.note && (
                                                <span className="block text-xs text-muted-foreground">
                                                    {event.note}
                                                </span>
                                            )}
                                        </Td>
                                        <Td className="text-xs capitalize text-muted-foreground">
                                            {event.plan ?? '-'}
                                            {event.billing_cycle ? ` (${event.billing_cycle})` : ''}
                                        </Td>
                                        <Td align="right" className="figure text-xs">
                                            {event.amount_minor > 0 ? ksh(event.amount_minor) : '-'}
                                        </Td>
                                        <Td className="figure text-xs text-muted-foreground">
                                            {event.reference ?? '-'}
                                        </Td>
                                    </tr>
                                ))}
                            </tbody>
                        </Table>
                    )}
                </Panel>
            </div>
        </>
    );
}
