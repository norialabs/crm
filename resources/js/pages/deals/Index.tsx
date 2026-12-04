import { Head, Link, router } from '@inertiajs/react';
import {
    AlertTriangle,
    CalendarClock,
    ExternalLink,
    Pencil,
    Plus,
    RotateCcw,
    Search,
    ThumbsDown,
    Trash2,
    Trophy,
    X,
} from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { DealForm } from '@/components/forms';
import { HealthBadge } from '@/components/assistant';
import { BulkBar, ListTools, SelectBox, TagChips, useSelection } from '@/components/records';
import { ExportMenu, ImportButton } from '@/components/transfer';
import {
    ActionsTd,
    ActionsTh,
    Avatar,
    Badge,
    Button,
    Combobox,
    Dialog,
    Empty,
    Field,
    Input,
    PageHeader,
    Pagination,
    RowActions,
    Segmented,
    Select,
    StatusBadge,
    Table,
    Td,
    Th,
    cx,
    type MaybeAction,
} from '@/components/ui';
import { count, date, dateTime, daysSince, money } from '@/lib/format';
import { useOpenOnNew, useTenant } from '@/layouts';
import type { Activity, Deal, DealStatus, ListExtras, Lookups, Paginated } from '@/types';

type View = 'board' | 'list';

interface Filters {
    view: View | null;
    pipeline: string | null;
    owner: string | null;
    partner: string | null;
    status: DealStatus | null;
    q: string | null;
    tag: string | null;
    field: string | null;
    value: string | null;
}

interface Props {
    view: View;
    pipeline_id: string | null;
    deals: Deal[] | Paginated<Deal>;
    next_tasks?: Record<string, Activity>;
    lookups: Lookups;
    filters: Filters;
    extras: ListExtras;
}

export default function DealsIndex(props: Props) {
    const tenant = useTenant();
    const [creating, setCreating] = useState<string | null>(null);
    const [q, setQ] = useState(props.filters.q ?? '');

    const navigate = (changes: Partial<Filters>) => {
        const next = { ...props.filters, view: props.view, pipeline: props.pipeline_id, ...changes };
        const query = Object.fromEntries(Object.entries(next).filter(([, value]) => value !== null && value !== ''));
        router.get('/deals', query, { preserveState: true, preserveScroll: true, replace: true });
    };

    useEffect(() => {
        if (q === (props.filters.q ?? '')) return;
        const timer = setTimeout(() => navigate({ q: q || null }), 300);
        return () => clearTimeout(timer);
    });

    const pipeline = props.lookups.pipelines.find((entry) => entry.id === props.pipeline_id);
    const firstStage = pipeline?.stages[0]?.id;
    useOpenOnNew(() => setCreating(firstStage ?? ''));

    return (
        <>
            <Head title="Deals" />
            <PageHeader
                eyebrow="Pipeline"
                title="Deals"
                actions={
                    <>
                        <ImportButton kind="deals" />
                        <ExportMenu list="deals" />
                        <Button tone="primary" icon={<Plus />} onClick={() => setCreating(firstStage ?? '')}>
                            New deal
                        </Button>
                    </>
                }
            >
                <div className="flex flex-wrap items-center gap-2">
                    <Segmented
                        value={props.view}
                        onChange={(view) => navigate({ view })}
                        options={[
                            { value: 'board', label: 'Board' },
                            { value: 'list', label: 'List' },
                        ]}
                    />
                    {(props.view === 'board' || props.lookups.pipelines.length > 1) && (
                        <div className="w-44">
                            <Select
                                value={
                                    props.view === 'board' ? (props.pipeline_id ?? '') : (props.filters.pipeline ?? '')
                                }
                                onChange={(event) => navigate({ pipeline: event.target.value || null })}
                            >
                                {props.view === 'list' && <option value="">All pipelines</option>}
                                {props.lookups.pipelines.map((entry) => (
                                    <option key={entry.id} value={entry.id}>
                                        {entry.name}
                                    </option>
                                ))}
                            </Select>
                        </div>
                    )}
                    {props.view === 'list' && (
                        <div className="w-36">
                            <Select
                                value={props.filters.status ?? ''}
                                onChange={(event) =>
                                    navigate({ status: (event.target.value || null) as DealStatus | null })
                                }
                            >
                                <option value="">Any status</option>
                                <option value="open">Open</option>
                                <option value="won">Won</option>
                                <option value="lost">Lost</option>
                            </Select>
                        </div>
                    )}
                    <div className="w-48">
                        <Combobox
                            choices={props.lookups.members}
                            value={props.filters.owner}
                            placeholder="Any owner"
                            onChange={(owner) => navigate({ owner })}
                        />
                    </div>
                    {tenant.partners && (
                        <div className="w-48">
                            <Combobox
                                choices={props.lookups.partners}
                                value={props.filters.partner}
                                placeholder="Any source"
                                onChange={(partner) => navigate({ partner })}
                            />
                        </div>
                    )}
                    <div className="relative w-56">
                        <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
                        <Input
                            className="pl-9"
                            placeholder="Search deals"
                            value={q}
                            onChange={(event) => setQ(event.target.value)}
                        />
                    </div>
                    <ListTools entity="deal" extras={props.extras} filters={props.filters} onChange={navigate} />
                </div>
            </PageHeader>

            {props.view === 'board' && pipeline ? (
                <Board
                    deals={props.deals as Deal[]}
                    stages={pipeline.stages}
                    nextTasks={props.next_tasks ?? {}}
                    tags={props.extras.row_tags}
                    onAdd={(stageId) => setCreating(stageId)}
                />
            ) : (
                <DealTable page={props.deals as Paginated<Deal>} lookups={props.lookups} extras={props.extras} />
            )}

            <Dialog open={creating !== null} onClose={() => setCreating(null)} title="New deal" side>
                {creating !== null && (
                    <DealForm
                        lookups={props.lookups}
                        stageId={creating || undefined}
                        onDone={() => setCreating(null)}
                    />
                )}
            </Dialog>
        </>
    );
}

function Board({
    deals,
    stages,
    nextTasks,
    tags,
    onAdd,
}: {
    deals: Deal[];
    stages: Lookups['pipelines'][number]['stages'];
    nextTasks: Record<string, Activity>;
    tags: ListExtras['row_tags'];
    onAdd: (stageId: string) => void;
}) {
    const tenant = useTenant();
    const [placement, setPlacement] = useState<Record<string, string>>({});
    const [dragging, setDragging] = useState<string | null>(null);
    const [over, setOver] = useState<string | null>(null);
    const [losing, setLosing] = useState<Deal | null>(null);
    const [reason, setReason] = useState('');

    useEffect(() => setPlacement({}), [deals]);

    const columns = useMemo(
        () =>
            stages.map((stage) => {
                const inStage = deals.filter((deal) => (placement[deal.id] ?? deal.pipeline_stage_id) === stage.id);
                return {
                    stage,
                    deals: inStage,
                    total: inStage.reduce((sum, deal) => sum + deal.value_minor, 0),
                };
            }),
        [deals, stages, placement],
    );

    const move = (dealId: string, stageId: string) => {
        const deal = deals.find((entry) => entry.id === dealId);
        if (!deal || (placement[dealId] ?? deal.pipeline_stage_id) === stageId) return;

        setPlacement((current) => ({ ...current, [dealId]: stageId }));
        router.put(
            `/deals/${dealId}/stage`,
            { pipeline_stage_id: stageId },
            {
                preserveScroll: true,
                preserveState: true,
                onError: () =>
                    setPlacement((current) => {
                        const { [dealId]: _, ...rest } = current;
                        return rest;
                    }),
            },
        );
    };

    const close = (dealId: string, outcome: 'won' | 'lost', lostReason?: string) => {
        setPlacement((current) => ({ ...current, [dealId]: 'closed' }));
        router.post(
            `/deals/${dealId}/outcome`,
            { outcome, lost_reason: lostReason || null },
            {
                preserveScroll: true,
                onError: () =>
                    setPlacement((current) => {
                        const { [dealId]: _, ...rest } = current;
                        return rest;
                    }),
            },
        );
    };

    const dropOutcome = (outcome: 'won' | 'lost') => (event: React.DragEvent) => {
        event.preventDefault();
        const dealId = event.dataTransfer.getData('text/plain');
        setOver(null);
        setDragging(null);
        const deal = deals.find((entry) => entry.id === dealId);
        if (!deal) return;
        if (outcome === 'won') close(deal.id, 'won');
        else {
            setReason('');
            setLosing(deal);
        }
    };

    return (
        <>
            <div className="flex min-h-[calc(100dvh-12rem)] gap-3 overflow-x-auto p-4 sm:px-6">
                {columns.map(({ stage, deals: stageDeals, total }) => (
                    <section
                        key={stage.id}
                        onDragOver={(event) => {
                            event.preventDefault();
                            setOver(stage.id);
                        }}
                        onDragLeave={() => setOver((current) => (current === stage.id ? null : current))}
                        onDrop={(event) => {
                            event.preventDefault();
                            const dealId = event.dataTransfer.getData('text/plain');
                            setOver(null);
                            if (dealId) move(dealId, stage.id);
                        }}
                        className={cx(
                            'flex min-w-56 flex-1 basis-0 flex-col rounded-lg border bg-secondary/40 transition-colors 2xl:max-w-80',
                            over === stage.id && dragging && 'border-primary/50 bg-primary/5',
                        )}
                    >
                        <header className="flex items-start justify-between gap-2 border-b px-3 py-2.5">
                            <div className="min-w-0">
                                <h2 className="truncate text-sm font-semibold">{stage.name}</h2>
                                <p className="figure text-[11px] text-muted-foreground">
                                    {money(total, tenant.currency, { compact: true })} - {count(stageDeals.length)} -{' '}
                                    {stage.probability}%
                                </p>
                            </div>
                            <Button
                                size="sm"
                                tone="ghost"
                                aria-label={`Add deal to ${stage.name}`}
                                icon={<Plus />}
                                onClick={() => onAdd(stage.id)}
                            />
                        </header>
                        <ol className="flex flex-1 flex-col gap-2 p-2">
                            {stageDeals.map((deal) => {
                                const days = daysSince(deal.stage_entered_at);
                                const stale = stage.rot_days !== null && days > stage.rot_days;
                                const task = nextTasks[deal.id];

                                return (
                                    <li
                                        key={deal.id}
                                        draggable
                                        onDragStart={(event) => {
                                            event.dataTransfer.setData('text/plain', deal.id);
                                            event.dataTransfer.effectAllowed = 'move';
                                            setDragging(deal.id);
                                        }}
                                        onDragEnd={() => setDragging(null)}
                                        className={cx(
                                            'cursor-grab rounded-md border bg-card p-3 shadow-xs transition-[opacity,box-shadow] hover:shadow-sm active:cursor-grabbing',
                                            dragging === deal.id && 'opacity-40',
                                            stale && 'border-l-2 border-l-warning',
                                        )}
                                    >
                                        <Link
                                            href={`/deals/${deal.id}`}
                                            className="line-clamp-2 text-sm font-medium hover:text-primary"
                                        >
                                            {deal.title}
                                        </Link>
                                        <p className="mt-0.5 truncate text-xs text-muted-foreground">
                                            {deal.organization?.name ?? deal.contact?.first_name ?? 'No organization'}
                                        </p>
                                        <TagChips tags={tags[deal.id]} />
                                        {deal.health_score !== null &&
                                            deal.health_score !== undefined &&
                                            deal.health_score < 60 && (
                                                <span className="mt-1 block">
                                                    <HealthBadge
                                                        score={deal.health_score}
                                                        reasons={deal.health_reasons}
                                                    />
                                                </span>
                                            )}
                                        <div className="mt-2.5 flex items-center justify-between gap-2">
                                            <span className="figure shrink-0 text-sm whitespace-nowrap">
                                                {money(deal.value_minor, deal.currency)}
                                            </span>
                                            <div className="flex min-w-0 items-center justify-end gap-1.5">
                                                {tenant.partners && deal.partner && (
                                                    <Badge tone="primary">{deal.partner.name}</Badge>
                                                )}
                                                {deal.owner && <Avatar name={deal.owner.name} size="sm" />}
                                            </div>
                                        </div>
                                        <div className="mt-2 flex items-center justify-between gap-2 border-t border-rule pt-2 text-[11px]">
                                            <NextStep task={task} timezone={tenant.timezone} />
                                            <span
                                                className={cx(
                                                    'figure',
                                                    stale ? 'text-warning' : 'text-muted-foreground',
                                                )}
                                                title={`${days} days in this stage`}
                                            >
                                                {days}d
                                            </span>
                                        </div>
                                    </li>
                                );
                            })}
                            {stageDeals.length === 0 && (
                                <li className="flex flex-1 items-center justify-center rounded-md border border-dashed px-3 py-8 text-center text-xs text-muted-foreground">
                                    Drop a deal here
                                </li>
                            )}
                        </ol>
                    </section>
                ))}
            </div>
            {dragging && (
                <div className="fixed inset-x-0 bottom-0 z-40 flex animate-settle justify-center gap-3 p-4 lg:left-60">
                    {(
                        [
                            ['won', 'Won', Trophy, 'border-success/40 bg-success/10 text-success'],
                            ['lost', 'Lost', ThumbsDown, 'border-destructive/40 bg-destructive/10 text-destructive'],
                        ] as const
                    ).map(([outcome, label, Icon, tone]) => (
                        <div
                            key={outcome}
                            onDragOver={(event) => {
                                event.preventDefault();
                                setOver(outcome);
                            }}
                            onDragLeave={() => setOver((current) => (current === outcome ? null : current))}
                            onDrop={dropOutcome(outcome)}
                            className={cx(
                                'flex h-16 w-60 items-center justify-center gap-2 rounded-lg border-2 border-dashed bg-card text-sm font-semibold shadow-lg transition-transform',
                                tone,
                                over === outcome && 'scale-105 border-solid',
                            )}
                        >
                            <Icon className="size-4" /> {label}
                        </div>
                    ))}
                </div>
            )}
            <Dialog
                open={losing !== null}
                onClose={() => setLosing(null)}
                title={`Mark ${losing?.title ?? 'deal'} lost`}
            >
                <form
                    className="space-y-4"
                    onSubmit={(event) => {
                        event.preventDefault();
                        if (losing) close(losing.id, 'lost', reason);
                        setLosing(null);
                    }}
                >
                    <Field label="Why was it lost?" hint="Optional, but it makes the win rate report useful.">
                        <Input
                            placeholder="Went with a competitor, no budget, timing"
                            value={reason}
                            onChange={(event) => setReason(event.target.value)}
                        />
                    </Field>
                    <div className="flex justify-end gap-2">
                        <Button tone="ghost" icon={<X />} onClick={() => setLosing(null)}>
                            Cancel
                        </Button>
                        <Button type="submit" tone="danger" icon={<ThumbsDown />}>
                            Mark lost
                        </Button>
                    </div>
                </form>
            </Dialog>
        </>
    );
}

function dayKey(instant: Date, timezone: string): number {
    return Date.parse(new Intl.DateTimeFormat('en-CA', { timeZone: timezone }).format(instant));
}

function NextStep({ task, timezone }: { task?: Activity; timezone: string }) {
    if (!task?.due_at) {
        return (
            <span className="flex items-center gap-1 text-warning">
                <AlertTriangle className="size-3" /> No next step
            </span>
        );
    }

    const due = new Date(task.due_at);
    const now = new Date();
    const days = Math.round((dayKey(due, timezone) - dayKey(now, timezone)) / 86_400_000);
    const overdue = due < now;
    const time = new Intl.DateTimeFormat('en-GB', { timeZone: timezone, hour: '2-digit', minute: '2-digit' }).format(
        due,
    );
    const when = overdue
        ? days === 0
            ? 'Overdue today'
            : `${-days}d overdue`
        : days === 0
          ? `Today ${time}`
          : days === 1
            ? `Tomorrow ${time}`
            : date(task.due_at, timezone);

    return (
        <span
            className={cx(
                'flex min-w-0 items-center gap-1',
                overdue ? 'text-destructive' : days === 0 ? 'text-success' : 'text-muted-foreground',
            )}
            title={`${task.subject}, ${dateTime(task.due_at, timezone)}`}
        >
            <CalendarClock className="size-3 shrink-0" />
            <span className="truncate">
                {when} - {task.subject}
            </span>
        </span>
    );
}

function DealTable({ page, lookups, extras }: { page: Paginated<Deal>; lookups: Lookups; extras: ListExtras }) {
    const tenant = useTenant();
    const selection = useSelection(page.data.map((deal) => deal.id));
    const [editing, setEditing] = useState<Deal | null>(null);
    const stages = lookups.pipelines.flatMap((pipeline) =>
        pipeline.stages.map((stage) => ({
            id: stage.id,
            label: lookups.pipelines.length > 1 ? `${pipeline.name}: ${stage.name}` : stage.name,
        })),
    );

    if (page.data.length === 0) {
        return (
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    <Empty title="No deals match">Try another filter, or add a deal.</Empty>
                </div>
            </div>
        );
    }

    return (
        <div className="p-4 sm:p-6">
            <div className="rounded-lg border bg-card">
                <Table>
                    <thead>
                        <tr>
                            <Th>
                                <SelectBox label="Select all" checked={selection.all} onChange={selection.toggleAll} />
                            </Th>
                            <Th>Deal</Th>
                            <Th>Stage</Th>
                            <Th>Status</Th>
                            <Th>Owner</Th>
                            <Th>Expected close</Th>
                            <Th align="right">Value</Th>
                            <ActionsTh />
                        </tr>
                    </thead>
                    <tbody>
                        {page.data.map((deal) => (
                            <tr key={deal.id} className="hover:bg-accent/60">
                                <Td className="w-10">
                                    <SelectBox
                                        label={`Select ${deal.title}`}
                                        checked={selection.isSelected(deal.id)}
                                        onChange={() => selection.toggle(deal.id)}
                                    />
                                </Td>
                                <Td>
                                    <Link href={`/deals/${deal.id}`} className="font-medium hover:text-primary">
                                        {deal.title}
                                    </Link>
                                    <span className="block text-xs text-muted-foreground">
                                        {deal.organization?.name ?? 'No organization'}
                                        {tenant.partners && deal.partner && ` via ${deal.partner.name}`}
                                    </span>
                                    <TagChips tags={extras.row_tags[deal.id]} />
                                </Td>
                                <Td className="text-muted-foreground">{deal.pipeline_stage?.name}</Td>
                                <Td>
                                    <StatusBadge status={deal.status} />
                                </Td>
                                <Td>{deal.owner?.name}</Td>
                                <Td className="figure text-xs">{date(deal.expected_close_on)}</Td>
                                <Td align="right" className="figure">
                                    {money(deal.value_minor, deal.currency)}
                                </Td>
                                <ActionsTd>
                                    <RowActions
                                        label={`Actions for ${deal.title}`}
                                        actions={dealActions(deal, () => setEditing(deal))}
                                    />
                                </ActionsTd>
                            </tr>
                        ))}
                    </tbody>
                </Table>
                <Pagination page={page} />
            </div>
            <BulkBar
                entity="deal"
                selected={selection.selected}
                onDone={selection.clear}
                members={lookups.members}
                tags={extras.tags}
                stages={stages}
            />
            <Dialog open={editing !== null} onClose={() => setEditing(null)} title="Edit deal" side>
                {editing && <DealForm lookups={lookups} deal={editing} onDone={() => setEditing(null)} />}
            </Dialog>
        </div>
    );
}

function dealActions(deal: Deal, edit: () => void): MaybeAction[] {
    const outcome = (value: 'won' | 'lost') => () =>
        router.post(`/deals/${deal.id}/outcome`, { outcome: value }, { preserveScroll: true });

    return [
        { label: 'Open', icon: ExternalLink, href: `/deals/${deal.id}` },
        { label: 'Edit', icon: Pencil, onSelect: edit },
        deal.status === 'open' && { label: 'Mark won', icon: Trophy, onSelect: outcome('won') },
        deal.status === 'open' && {
            label: 'Mark lost',
            icon: ThumbsDown,
            onSelect: outcome('lost'),
            confirm: {
                title: `Mark ${deal.title} lost?`,
                description: 'You can add the reason on the deal, and reopen it later if it comes back.',
            },
        },
        deal.status !== 'open' && {
            label: 'Reopen',
            icon: RotateCcw,
            onSelect: () => router.delete(`/deals/${deal.id}/outcome`, { preserveScroll: true }),
        },
        {
            label: 'Delete',
            icon: Trash2,
            destructive: true,
            onSelect: () => router.delete(`/deals/${deal.id}`, { preserveScroll: true }),
            confirm: {
                title: `Delete ${deal.title}?`,
                description: 'It moves to Settings, Deleted, where you can restore it.',
                confirmLabel: 'Delete',
            },
        },
    ];
}
