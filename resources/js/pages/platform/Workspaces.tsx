import { Head, router, useForm } from '@inertiajs/react';
import { Ban, Crown, PlayCircle, Settings2, Trash2, Undo2 } from 'lucide-react';
import { useState } from 'react';
import {
    ActionsTd,
    ActionsTh,
    Badge,
    Button,
    ConfirmButton,
    Dialog,
    Empty,
    Field,
    FieldAction,
    Input,
    Panel,
    RowActions,
    Select,
    Table,
    Td,
    Th,
} from '@/components/ui';
import { date } from '@/lib/format';
import type { BillingCycle, Plan, PlanSpec, Role, SubscriptionStatus } from '@/types';

type Status = 'active' | 'suspended' | 'closing';

interface Seat {
    membership_id: string;
    person: { id: string; name: string; email: string };
    role: Role;
}

interface WorkspaceRow {
    id: string;
    name: string;
    slug: string;
    currency: string;
    status: Status;
    plan: Plan;
    billing_cycle: BillingCycle;
    subscription_status: SubscriptionStatus;
    trial_ends_at: string | null;
    current_period_ends_at: string | null;
    grace_ends_at: string | null;
    extra_seats: number;
    seat_limit: number;
    ai_topup_minor: number;
    pending_plan: Plan | null;
    mrr_minor: number;
    suspended_at: string | null;
    purge_on: string | null;
    seats: Seat[];
    created_at: string;
}

interface Props {
    workspaces: WorkspaceRow[];
    plans: PlanSpec[];
    totals: {
        workspaces: number;
        trial: number;
        grace: number;
        mrr_minor: number;
    };
}

const statusTone = { active: 'success', suspended: 'warning', closing: 'destructive' } as const;
const subTone: Record<SubscriptionStatus, 'success' | 'primary' | 'warning' | 'destructive'> = {
    active: 'success',
    trial: 'primary',
    grace: 'warning',
    suspended: 'destructive',
};

export default function PlatformWorkspaces({ workspaces, plans, totals }: Props) {
    const [managing, setManaging] = useState<string | null>(null);
    const current = workspaces.find((workspace) => workspace.id === managing);

    return (
        <>
            <Head title="Platform workspaces" />
            <Panel
                title="Workspaces"
                note={`${totals.workspaces} total - ${totals.trial} trial - ${totals.grace} grace - Ksh ${totals.mrr_minor.toLocaleString()} MRR`}
                flush
            >
                {workspaces.length === 0 ? (
                    <Empty title="No workspaces yet" />
                ) : (
                    <Table>
                        <thead>
                            <tr>
                                <Th>Workspace</Th>
                                <Th>Plan</Th>
                                <Th>Status</Th>
                                <Th>Owners</Th>
                                <Th align="right">Seats</Th>
                                <Th align="right">MRR</Th>
                                <Th>Created</Th>
                                <ActionsTh />
                            </tr>
                        </thead>
                        <tbody>
                            {workspaces.map((workspace) => (
                                <tr key={workspace.id}>
                                    <Td>
                                        <span className="font-medium">{workspace.name}</span>
                                        <span className="figure block text-xs text-muted-foreground">
                                            {workspace.slug} - {workspace.currency}
                                        </span>
                                    </Td>
                                    <Td>
                                        <span className="text-sm font-medium capitalize">{workspace.plan}</span>
                                        <span className="block text-xs capitalize text-muted-foreground">
                                            {workspace.billing_cycle}
                                            {workspace.pending_plan ? ` -> ${workspace.pending_plan}` : ''}
                                        </span>
                                    </Td>
                                    <Td>
                                        <div className="flex flex-wrap gap-1">
                                            <Badge tone={statusTone[workspace.status]}>{workspace.status}</Badge>
                                            <Badge tone={subTone[workspace.subscription_status]}>
                                                {workspace.subscription_status}
                                            </Badge>
                                        </div>
                                        {workspace.purge_on && (
                                            <span className="figure block text-xs text-destructive">
                                                Erased {date(workspace.purge_on)}
                                            </span>
                                        )}
                                    </Td>
                                    <Td>
                                        {workspace.seats
                                            .filter((seat) => seat.role === 'owner')
                                            .map((seat) => (
                                                <span key={seat.membership_id} className="block text-xs">
                                                    {seat.person.name}
                                                    <span className="figure text-muted-foreground">
                                                        {' '}
                                                        {seat.person.email}
                                                    </span>
                                                </span>
                                            ))}
                                    </Td>
                                    <Td align="right" className="figure">
                                        {workspace.seats.length}
                                        {workspace.seat_limit > 0 ? ` / ${workspace.seat_limit}` : ''}
                                    </Td>
                                    <Td align="right" className="figure text-xs">
                                        {workspace.subscription_status === 'active'
                                            ? `Ksh ${workspace.mrr_minor.toLocaleString()}`
                                            : '-'}
                                    </Td>
                                    <Td className="figure text-xs text-muted-foreground">
                                        {date(workspace.created_at)}
                                    </Td>
                                    <ActionsTd>
                                        <RowActions
                                            label={`Actions for ${workspace.name}`}
                                            actions={[
                                                {
                                                    label: 'Manage',
                                                    icon: Settings2,
                                                    onSelect: () => setManaging(workspace.id),
                                                },
                                                workspace.suspended_at
                                                    ? {
                                                          label: 'Restore',
                                                          icon: PlayCircle,
                                                          onSelect: () =>
                                                              router.delete(
                                                                  `/platform/workspaces/${workspace.id}/suspension`,
                                                                  {
                                                                      preserveScroll: true,
                                                                  },
                                                              ),
                                                      }
                                                    : {
                                                          label: 'Suspend',
                                                          icon: Ban,
                                                          destructive: true,
                                                          onSelect: () =>
                                                              router.post(
                                                                  `/platform/workspaces/${workspace.id}/suspension`,
                                                                  {},
                                                                  { preserveScroll: true },
                                                              ),
                                                          confirm: {
                                                              title: `Suspend ${workspace.name}?`,
                                                              description:
                                                                  'Its people are locked out and its automations pause until you restore it.',
                                                              confirmLabel: 'Suspend',
                                                          },
                                                      },
                                                workspace.purge_on && {
                                                    label: 'Keep, cancel the deletion',
                                                    icon: Undo2,
                                                    onSelect: () =>
                                                        router.delete(`/platform/workspaces/${workspace.id}/deletion`, {
                                                            preserveScroll: true,
                                                        }),
                                                },
                                                !workspace.purge_on && {
                                                    label: 'Delete',
                                                    icon: Trash2,
                                                    destructive: true,
                                                    onSelect: () => setManaging(workspace.id),
                                                },
                                            ]}
                                        />
                                    </ActionsTd>
                                </tr>
                            ))}
                        </tbody>
                    </Table>
                )}
            </Panel>
            <Dialog open={!!current} onClose={() => setManaging(null)} title={current?.name ?? ''} wide>
                {current && <ManageWorkspace workspace={current} plans={plans} />}
            </Dialog>
        </>
    );
}

function ManageWorkspace({ workspace, plans }: { workspace: WorkspaceRow; plans: PlanSpec[] }) {
    const base = `/platform/workspaces/${workspace.id}`;
    const options = { preserveScroll: true };
    const subForm = useForm({
        plan: workspace.plan,
        billing_cycle: workspace.billing_cycle,
        subscription_status: workspace.subscription_status,
        extra_seats: String(workspace.extra_seats),
        reference: '',
        note: '',
    });
    const topUpForm = useForm({
        packs: '1',
        reference: '',
        note: '',
    });

    return (
        <div className="space-y-5">
            <section className="space-y-3 rounded-md border p-3">
                <h3 className="eyebrow">Subscription</h3>
                <form
                    className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4"
                    onSubmit={(event) => {
                        event.preventDefault();
                        subForm.transform((data) => ({
                            ...data,
                            extra_seats: Number(data.extra_seats) || 0,
                            reference: data.reference.trim() || null,
                            note: data.note.trim() || null,
                        }));
                        subForm.put(`${base}/subscription`, options);
                    }}
                >
                    <Field label="Plan" error={subForm.errors.plan}>
                        <Select
                            value={subForm.data.plan}
                            onChange={(event) => subForm.setData('plan', event.target.value as Plan)}
                        >
                            {plans.map((spec) => (
                                <option key={spec.key} value={spec.key}>
                                    {spec.name}
                                </option>
                            ))}
                        </Select>
                    </Field>
                    <Field label="Cycle" error={subForm.errors.billing_cycle}>
                        <Select
                            value={subForm.data.billing_cycle}
                            onChange={(event) => subForm.setData('billing_cycle', event.target.value as BillingCycle)}
                        >
                            <option value="monthly">Monthly</option>
                            <option value="annual">Annual (2 mo free)</option>
                        </Select>
                    </Field>
                    <Field label="Status" error={subForm.errors.subscription_status}>
                        <Select
                            value={subForm.data.subscription_status}
                            onChange={(event) =>
                                subForm.setData('subscription_status', event.target.value as SubscriptionStatus)
                            }
                        >
                            <option value="trial">Trial</option>
                            <option value="active">Active</option>
                            <option value="grace">Grace</option>
                            <option value="suspended">Suspended</option>
                        </Select>
                    </Field>
                    <Field label="Extra seats" error={subForm.errors.extra_seats}>
                        <Input
                            type="number"
                            placeholder="0"
                            min={0}
                            max={10000}
                            value={subForm.data.extra_seats}
                            onChange={(event) => subForm.setData('extra_seats', event.target.value)}
                        />
                    </Field>
                    <Field label="Payment ref" error={subForm.errors.reference}>
                        <Input
                            placeholder="M-Pesa / invoice ref"
                            value={subForm.data.reference}
                            onChange={(event) => subForm.setData('reference', event.target.value)}
                        />
                    </Field>
                    <Field label="Note" error={subForm.errors.note} className="sm:col-span-2">
                        <Input
                            placeholder="Optional note"
                            value={subForm.data.note}
                            onChange={(event) => subForm.setData('note', event.target.value)}
                        />
                    </Field>
                    <FieldAction>
                        <Button type="submit" tone="primary" loading={subForm.processing}>
                            Save plan
                        </Button>
                    </FieldAction>
                </form>
            </section>

            <section className="space-y-3 rounded-md border p-3">
                <div className="flex items-center justify-between gap-2">
                    <h3 className="eyebrow">AI Credit Top-Up</h3>
                    <span className="figure text-xs text-muted-foreground">
                        Current top-up: Ksh {workspace.ai_topup_minor.toLocaleString()}
                    </span>
                </div>
                <form
                    className="grid gap-3 sm:grid-cols-[7rem_1fr_auto] sm:items-start"
                    onSubmit={(event) => {
                        event.preventDefault();
                        topUpForm.transform((data) => ({
                            packs: Number(data.packs) || 1,
                            reference: data.reference.trim(),
                            note: data.note.trim(),
                        }));
                        topUpForm.post(`${base}/topup`, {
                            ...options,
                            onSuccess: () => topUpForm.reset('reference', 'note'),
                        });
                    }}
                >
                    <Field label="Packs" error={topUpForm.errors.packs} hint="Ksh 750/pack">
                        <Input
                            type="number"
                            placeholder="1"
                            min={1}
                            max={100}
                            value={topUpForm.data.packs}
                            onChange={(event) => topUpForm.setData('packs', event.target.value)}
                        />
                    </Field>
                    <Field label="Reference" error={topUpForm.errors.reference}>
                        <Input
                            placeholder="M-Pesa / receipt ref"
                            value={topUpForm.data.reference}
                            onChange={(event) => topUpForm.setData('reference', event.target.value)}
                        />
                    </Field>
                    <FieldAction>
                        <Button type="submit" loading={topUpForm.processing}>
                            Add credit
                        </Button>
                    </FieldAction>
                </form>
            </section>

            <section className="space-y-2">
                <h3 className="eyebrow">Seats</h3>
                <ul className="divide-y rounded-md border">
                    {workspace.seats.map((seat) => (
                        <li key={seat.membership_id} className="flex items-center justify-between gap-3 px-3 py-2">
                            <span className="min-w-0">
                                <span className="block truncate text-sm font-medium">{seat.person.name}</span>
                                <span className="figure block truncate text-xs text-muted-foreground">
                                    {seat.person.email}
                                </span>
                            </span>
                            <span className="flex items-center gap-2">
                                <Badge tone={seat.role === 'owner' ? 'primary' : 'neutral'}>{seat.role}</Badge>
                                {seat.role !== 'owner' && (
                                    <ConfirmButton
                                        icon={<Crown />}
                                        confirmLabel="Make owner?"
                                        onConfirm={() =>
                                            router.post(
                                                `${base}/owners`,
                                                { membership_id: seat.membership_id },
                                                options,
                                            )
                                        }
                                    >
                                        Make owner
                                    </ConfirmButton>
                                )}
                            </span>
                        </li>
                    ))}
                    {workspace.seats.length === 0 && (
                        <li className="px-3 py-2 text-sm text-muted-foreground">Nobody holds a seat.</li>
                    )}
                </ul>
            </section>

            <section className="flex items-center justify-between gap-3 rounded-md border px-3 py-2.5">
                <span className="text-sm">
                    {workspace.status === 'suspended' ? (
                        <>Suspended on {date(workspace.suspended_at)}. Nobody can open it.</>
                    ) : (
                        <>Suspending signs everyone out of it and pauses its automations, until you restore it.</>
                    )}
                </span>
                {workspace.suspended_at ? (
                    <Button
                        size="sm"
                        icon={<PlayCircle />}
                        onClick={() => router.delete(`${base}/suspension`, options)}
                    >
                        Restore
                    </Button>
                ) : (
                    <ConfirmButton
                        icon={<Ban />}
                        confirmLabel="Suspend?"
                        onConfirm={() => router.post(`${base}/suspension`, {}, options)}
                    >
                        Suspend
                    </ConfirmButton>
                )}
            </section>

            {workspace.purge_on ? (
                <section className="flex items-center justify-between gap-3 rounded-md border border-destructive/30 px-3 py-2.5">
                    <span className="text-sm text-destructive">Erased on {date(workspace.purge_on)}.</span>
                    <Button size="sm" icon={<Undo2 />} onClick={() => router.delete(`${base}/deletion`, options)}>
                        Keep
                    </Button>
                </section>
            ) : (
                <DeleteWorkspace base={base} name={workspace.name} />
            )}
        </div>
    );
}

function DeleteWorkspace({ base, name }: { base: string; name: string }) {
    const form = useForm({ confirm: '' });

    return (
        <form
            className="grid gap-3 sm:grid-cols-[1fr_auto] sm:items-start"
            onSubmit={(event) => {
                event.preventDefault();
                form.post(`${base}/deletion`, { preserveScroll: true });
            }}
        >
            <Field
                label={`Type ${name} to delete it`}
                error={form.errors.confirm}
                hint="Its owners are emailed and can keep it for 30 days, then everything in it is erased."
            >
                <Input
                    placeholder={name}
                    autoComplete="off"
                    value={form.data.confirm}
                    onChange={(event) => form.setData('confirm', event.target.value)}
                />
            </Field>
            <FieldAction>
                <Button
                    type="submit"
                    tone="danger"
                    icon={<Trash2 />}
                    loading={form.processing}
                    disabled={form.data.confirm.trim() !== name}
                >
                    Delete
                </Button>
            </FieldAction>
        </form>
    );
}
