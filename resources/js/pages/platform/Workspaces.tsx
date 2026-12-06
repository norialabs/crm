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
    Table,
    Td,
    Th,
} from '@/components/ui';
import { date } from '@/lib/format';
import type { Role } from '@/types';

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
    suspended_at: string | null;
    purge_on: string | null;
    seats: Seat[];
    created_at: string;
}

interface Props {
    workspaces: WorkspaceRow[];
    totals: { workspaces: number };
}

const statusTone = { active: 'success', suspended: 'warning', closing: 'destructive' } as const;

export default function PlatformWorkspaces({ workspaces, totals }: Props) {
    const [managing, setManaging] = useState<string | null>(null);
    const current = workspaces.find((workspace) => workspace.id === managing);

    return (
        <>
            <Head title="Platform workspaces" />
            <Panel title="Workspaces" note={`${totals.workspaces} in total`} flush>
                {workspaces.length === 0 ? (
                    <Empty title="No workspaces yet" />
                ) : (
                    <Table>
                        <thead>
                            <tr>
                                <Th>Workspace</Th>
                                <Th>Status</Th>
                                <Th>Owners</Th>
                                <Th align="right">Seats</Th>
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
                                        <Badge tone={statusTone[workspace.status]}>{workspace.status}</Badge>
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
                {current && <ManageWorkspace workspace={current} />}
            </Dialog>
        </>
    );
}

function ManageWorkspace({ workspace }: { workspace: WorkspaceRow }) {
    const base = `/platform/workspaces/${workspace.id}`;
    const options = { preserveScroll: true };

    return (
        <div className="space-y-5">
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
