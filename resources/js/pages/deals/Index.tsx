import { Head, Link, router } from '@inertiajs/react';
import {
    AlertTriangle,
    ArrowRightLeft,
    CalendarClock,
    CalendarPlus,
    Check,
    Plus,
    ThumbsDown,
    Trophy,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { scheduleTask } from '@/components/activity';
import { DealForm } from '@/components/forms';
import { HealthBadge } from '@/components/assistant';
import { BulkBar, CloseDialog, ListTools, SelectBox, TagChips, dealActions, useSelection } from '@/components/records';
import { ExportMenu, ImportButton } from '@/components/transfer';
import {
    ActionsTd,
    ActionsTh,
    Avatar,
    Badge,
    Button,
    ClearFilters,
    ColumnsMenu,
    Combobox,
    Dialog,
    Empty,
    Field,
    InlineEdit,
    InlineSelect,
    PageHeader,
    Pagination,
    RowActions,
    SearchInput,
    Segmented,
    Select,
    SortTh,
    StatusBadge,
    Table,
    Td,
    Th,
    cx,
    useColumns,
    useListQuery,
} from '@/components/ui';
import { ago, count, date, dateTime, daysSince, money, toMajor } from '@/lib/format';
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
    const { visit } = useListQuery();
    const navigate = (changes: Partial<Filters>) => visit(changes, { replace: true });

    const pipeline = props.lookups.pipelines.find((entry) => entry.id === props.pipeline_id);
    const firstStage = pipeline?.stages[0]?.id;
    useOpenOnNew(() => setCreating(firstStage ?? ''));
    const ownerLabel = props.lookups.members.find((member) => member.id === props.filters.owner)?.label;
    const partnerLabel = props.lookups.partners.find((partner) => partner.id === props.filters.partner)?.label;
    const chips = [
        ...(props.view === 'list' && props.filters.status
            ? [
                  {
                      key: 'status',
                      label: `Status: ${props.filters.status}`,
                      onClear: () => navigate({ status: null }),
                  },
              ]
            : []),
        ...(ownerLabel
            ? [{ key: 'owner', label: `Owner: ${ownerLabel}`, onClear: () => navigate({ owner: null }) }]
            : []),
        ...(tenant.partners && partnerLabel
            ? [{ key: 'partner', label: `Source: ${partnerLabel}`, onClear: () => navigate({ partner: null }) }]
            : []),
    ];

    return (
        <>
            <Head title="Deals" />
            <PageHeader
                collapsible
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
                controls={
                    <>
                        <Segmented
                            value={props.view}
                            onChange={(view) => navigate({ view })}
                            options={[
                                { value: 'board', label: 'Board' },
                                { value: 'list', label: 'List' },
                            ]}
                        />
                        {(props.view === 'board' || props.lookups.pipelines.length > 1) && (
                            <div className="w-44 max-sm:min-w-0 max-sm:flex-1">
                                <Select
                                    value={
                                        props.view === 'board'
                                            ? (props.pipeline_id ?? '')
                                            : (props.filters.pipeline ?? '')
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
                    </>
                }
            >
                <div className="flex flex-wrap items-center gap-2">
                    <SearchInput placeholder="Search deals" />
                    <ListTools
                        entity="deal"
                        extras={props.extras}
                        filters={props.filters}
                        onChange={navigate}
                        chips={chips}
                        extraCount={chips.length}
                    >
                        {props.view === 'list' && (
                            <Field label="Status">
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
                            </Field>
                        )}
                        <Field label="Owner">
                            <Combobox
                                choices={props.lookups.members}
                                value={props.filters.owner}
                                placeholder="Any owner"
                                onChange={(owner) => navigate({ owner })}
                            />
                        </Field>
                        {tenant.partners && (
                            <Field label="Source">
                                <Combobox
                                    choices={props.lookups.partners}
                                    value={props.filters.partner}
                                    placeholder="Any source"
                                    onChange={(partner) => navigate({ partner })}
                                />
                            </Field>
                        )}
                    </ListTools>
                    <ClearFilters keys={['q', 'status', 'owner', 'partner', 'tag', 'field', 'value']} />
                </div>
            </PageHeader>

            {props.view === 'board' && pipeline ? (
                <Board
                    deals={props.deals as Deal[]}
                    stages={pipeline.stages}
                    nextTasks={props.next_tasks ?? {}}
                    tags={props.extras.row_tags}
                    reasons={props.lookups.close_reasons}
                    filtered={Boolean(
                        props.filters.q ||
                        props.filters.owner ||
                        props.filters.partner ||
                        props.filters.tag ||
                        props.filters.field,
                    )}
                    onAdd={(stageId) => setCreating(stageId)}
                />
            ) : (
                <DealTable page={props.deals as Paginated<Deal>} lookups={props.lookups} extras={props.extras} />
            )}

            <Dialog open={creating !== null} onClose={() => setCreating(null)} title="New deal">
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
    reasons,
    filtered,
    onAdd,
}: {
    deals: Deal[];
    stages: Lookups['pipelines'][number]['stages'];
    nextTasks: Record<string, Activity>;
    tags: ListExtras['row_tags'];
    reasons: Lookups['close_reasons'];
    filtered: boolean;
    onAdd: (stageId: string) => void;
}) {
    const tenant = useTenant();
    const [placement, setPlacement] = useState<Record<string, string>>({});
    const [dragging, setDragging] = useState<string | null>(null);
    const [over, setOver] = useState<string | null>(null);
    const [closing, setClosing] = useState<{ deal: Deal; outcome: 'won' | 'lost' } | null>(null);
    const [moving, setMoving] = useState<Deal | null>(null);
    const columnRefs = useRef<Record<string, HTMLElement | null>>({});

    useEffect(() => setPlacement({}), [deals]);

    const columns = useMemo(
        () =>
            stages.map((stage) => {
                const inStage = deals.filter((deal) => (placement[deal.id] ?? deal.pipeline_stage_id) === stage.id);
                const total = inStage.reduce((sum, deal) => sum + deal.base_value_minor, 0);
                return {
                    stage,
                    deals: inStage,
                    total,
                    weighted: Math.round((total * stage.probability) / 100),
                };
            }),
        [deals, stages, placement],
    );

    const move = (dealId: string, stageId: string) => {
        const deal = deals.find((entry) => entry.id === dealId);
        if (!deal || (placement[dealId] ?? deal.pipeline_stage_id) === stageId) return;
        place(dealId, stageId);
    };

    const place = (dealId: string, stageId: string) => {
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

    const close = (dealId: string, outcome: 'won' | 'lost', reason: string | null) => {
        setPlacement((current) => ({ ...current, [dealId]: 'closed' }));
        router.post(
            `/deals/${dealId}/outcome`,
            outcome === 'won' ? { outcome, won_reason: reason } : { outcome, lost_reason: reason },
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
        setClosing({ deal, outcome });
    };

    if (filtered && deals.length === 0) {
        return (
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    <Empty title="No deals match">Try another filter, or clear filters to see the board.</Empty>
                </div>
            </div>
        );
    }

    return (
        <>
            {columns.length > 1 && (
                <div className="flex gap-1.5 overflow-x-auto border-b bg-card/50 px-4 py-2 [scrollbar-width:none] sm:px-6 lg:hidden [&::-webkit-scrollbar]:hidden">
                    {columns.map(({ stage, deals: stageDeals }) => (
                        <button
                            key={stage.id}
                            type="button"
                            onClick={() =>
                                columnRefs.current[stage.id]?.scrollIntoView({
                                    behavior: 'smooth',
                                    inline: 'start',
                                    block: 'nearest',
                                })
                            }
                            className="inline-flex shrink-0 items-center gap-1.5 rounded-full border bg-card px-2.5 py-1 text-xs font-medium text-foreground transition-colors hover:bg-accent"
                        >
                            <span>{stage.name}</span>
                            <span className="figure text-[11px] text-muted-foreground">{count(stageDeals.length)}</span>
                        </button>
                    ))}
                </div>
            )}
            <div className="flex min-h-[calc(100dvh-12rem)] snap-x snap-mandatory scroll-px-4 gap-3 overflow-x-auto p-4 max-lg:min-h-[calc(100dvh-16rem)] sm:px-6 lg:snap-none">
                {columns.map(({ stage, deals: stageDeals, total, weighted }, stageIndex) => (
                    <section
                        key={stage.id}
                        ref={(element) => {
                            columnRefs.current[stage.id] = element;
                        }}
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
                        style={{
                            borderTopColor: `color-mix(in oklab, var(--primary) ${25 + Math.round((stageIndex / Math.max(1, columns.length - 1)) * 75)}%, var(--border))`,
                        }}
                        className={cx(
                            'flex min-w-[82%] flex-1 basis-0 snap-start flex-col rounded-lg border border-t-2 bg-secondary/40 transition-colors sm:min-w-64 lg:min-w-56 2xl:max-w-80',
                            over === stage.id && dragging && 'border-primary/50 bg-primary/5',
                        )}
                    >
                        <header className="flex items-start justify-between gap-2 border-b bg-card/60 px-3 py-2.5">
                            <div className="min-w-0">
                                <div className="flex items-center gap-1.5">
                                    <h2 className="truncate text-sm font-semibold">{stage.name}</h2>
                                    <span className="figure rounded-sm bg-secondary px-1.5 text-[10px] leading-4 text-muted-foreground">
                                        {count(stageDeals.length)}
                                    </span>
                                </div>
                                <p className="figure mt-0.5 truncate text-[11px] text-muted-foreground">
                                    {money(total, tenant.currency, { compact: true })}
                                    {weighted > 0 && weighted !== total && (
                                        <span> · {money(weighted, tenant.currency, { compact: true })} wtd</span>
                                    )}{' '}
                                    · {stage.probability}%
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
                                            'group/card cursor-grab rounded-md border bg-card p-3 shadow-xs transition-[opacity,box-shadow] hover:shadow-sm active:cursor-grabbing',
                                            dragging === deal.id && 'opacity-40',
                                            stale && 'border-l-2 border-l-warning',
                                        )}
                                    >
                                        <div className="-mt-1 -mr-1.5 flex items-start gap-1">
                                            <Link
                                                href={`/deals/${deal.id}`}
                                                className="mt-1 line-clamp-2 min-w-0 flex-1 text-sm font-medium hover:text-primary"
                                            >
                                                {deal.title}
                                            </Link>
                                            <span className="opacity-0 transition-opacity group-hover/card:opacity-100 focus-within:opacity-100 has-[[aria-expanded=true]]:opacity-100 [@media(hover:none)]:opacity-100">
                                                <RowActions
                                                    label={`Actions for ${deal.title}`}
                                                    actions={[
                                                        ...dealActions(deal).slice(0, 1),
                                                        stages.length > 1 && {
                                                            label: 'Move to stage',
                                                            icon: ArrowRightLeft,
                                                            onSelect: () => setMoving(deal),
                                                        },
                                                        {
                                                            label: 'Schedule a task',
                                                            icon: CalendarPlus,
                                                            onSelect: () =>
                                                                scheduleTask({
                                                                    deal_id: deal.id,
                                                                    company_id: deal.company_id,
                                                                    contact_id: deal.contact_id,
                                                                }),
                                                        },
                                                        {
                                                            label: 'Mark won',
                                                            icon: Trophy,
                                                            onSelect: () => setClosing({ deal, outcome: 'won' }),
                                                        },
                                                        {
                                                            label: 'Mark lost',
                                                            icon: ThumbsDown,
                                                            onSelect: () => setClosing({ deal, outcome: 'lost' }),
                                                        },
                                                        ...dealActions(deal)
                                                            .slice(1)
                                                            .filter(
                                                                (action) =>
                                                                    !action ||
                                                                    (action.label !== 'Mark won' &&
                                                                        action.label !== 'Mark lost'),
                                                            ),
                                                    ]}
                                                />
                                            </span>
                                        </div>
                                        <p className="mt-0.5 truncate text-xs text-muted-foreground">
                                            {deal.company?.name ?? deal.contact?.first_name ?? 'No company'}
                                        </p>
                                        <TagChips tags={tags[deal.id]} limit={2} />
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
                                                {deal.owner && <Avatar user={deal.owner} size="sm" />}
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
                <div className="fixed inset-x-0 bottom-[var(--bottom-inset,0px)] z-40 flex animate-settle justify-center gap-3 p-4 lg:left-[var(--sidebar-w,15rem)]">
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
            <CloseDialog
                deal={closing?.deal ?? null}
                outcome={closing?.outcome ?? 'lost'}
                reasons={reasons}
                onClose={() => setClosing(null)}
                onConfirm={(reason) => {
                    if (closing) close(closing.deal.id, closing.outcome, reason);
                    setClosing(null);
                }}
            />
            <Dialog open={moving !== null} onClose={() => setMoving(null)} title="Move to stage">
                {moving && (
                    <div className="space-y-3">
                        <p className="text-sm text-muted-foreground">
                            Choose a stage for <span className="font-medium text-foreground">{moving.title}</span>.
                        </p>
                        <ul className="divide-y rounded-md border">
                            {stages.map((stage) => {
                                const current = (placement[moving.id] ?? moving.pipeline_stage_id) === stage.id;
                                return (
                                    <li key={stage.id}>
                                        <button
                                            type="button"
                                            disabled={current}
                                            onClick={() => {
                                                const target = moving;
                                                setMoving(null);
                                                move(target.id, stage.id);
                                            }}
                                            className="flex w-full items-center justify-between px-3 py-2.5 text-left text-sm transition-colors hover:bg-accent disabled:opacity-50"
                                        >
                                            <span className="font-medium">{stage.name}</span>
                                            <span className="figure flex items-center gap-2 text-xs text-muted-foreground">
                                                {stage.probability}%
                                                {current && <Check className="size-4 text-primary" />}
                                            </span>
                                        </button>
                                    </li>
                                );
                            })}
                        </ul>
                    </div>
                )}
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
    const [closing, setClosing] = useState<{ deal: Deal; outcome: 'won' | 'lost' } | null>(null);
    const picker = useColumns('deals', [
        { key: 'stage', label: 'Stage' },
        { key: 'status', label: 'Status' },
        { key: 'owner', label: 'Owner' },
        { key: 'close', label: 'Expected close' },
        { key: 'value', label: 'Value' },
        { key: 'updated', label: 'Updated' },
    ]);
    const shows = picker.shows;
    const bulk = (deal: Deal, change: Record<string, string>) => {
        router.post('/bulk', { entity: 'deal', ids: [deal.id], ...change }, { preserveScroll: true });
    };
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
                    <Pagination page={page} />
                </div>
            </div>
        );
    }

    return (
        <div className="p-4 sm:p-6">
            <div className="rounded-lg border bg-card">
                <div className="flex items-center justify-between gap-2 border-b px-4 py-1.5">
                    <span className="figure text-xs text-muted-foreground">
                        {count(page.total)} {page.total === 1 ? 'deal' : 'deals'}
                    </span>
                    <ColumnsMenu picker={picker} />
                </div>
                <Table scroll>
                    <thead>
                        <tr>
                            <Th>
                                <SelectBox label="Select all" checked={selection.all} onChange={selection.toggleAll} />
                            </Th>
                            <SortTh column="title">Deal</SortTh>
                            {shows('stage') && <SortTh column="stage">Stage</SortTh>}
                            {shows('status') && <SortTh column="status">Status</SortTh>}
                            {shows('owner') && <SortTh column="owner">Owner</SortTh>}
                            {shows('close') && <SortTh column="close">Expected close</SortTh>}
                            {shows('updated') && (
                                <SortTh column="updated" first="desc">
                                    Updated
                                </SortTh>
                            )}
                            {shows('value') && (
                                <SortTh column="value" align="right" first="desc">
                                    Value
                                </SortTh>
                            )}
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
                                <Td className="min-w-60">
                                    <Link href={`/deals/${deal.id}`} className="font-medium hover:text-primary">
                                        {deal.title}
                                    </Link>
                                    <span className="block text-xs text-muted-foreground">
                                        {deal.company?.name ?? 'No company'}
                                        {tenant.partners && deal.partner && ` via ${deal.partner.name}`}
                                    </span>
                                    <TagChips tags={extras.row_tags[deal.id]} />
                                </Td>
                                {shows('stage') && (
                                    <Td label="Stage" className="text-muted-foreground">
                                        {deal.status === 'open' ? (
                                            <InlineSelect
                                                label={`Stage of ${deal.title}`}
                                                value={deal.pipeline_stage_id}
                                                choices={(
                                                    lookups.pipelines.find((entry) => entry.id === deal.pipeline_id)
                                                        ?.stages ?? []
                                                ).map((stage) => ({ id: stage.id, label: stage.name }))}
                                                onChange={(stage_id) => bulk(deal, { action: 'stage', stage_id })}
                                            >
                                                {deal.pipeline_stage?.name}
                                            </InlineSelect>
                                        ) : (
                                            deal.pipeline_stage?.name
                                        )}
                                    </Td>
                                )}
                                {shows('status') && (
                                    <Td label="Status">
                                        <StatusBadge status={deal.status} />
                                    </Td>
                                )}
                                {shows('owner') && (
                                    <Td label="Owner">
                                        <InlineSelect
                                            label={`Owner of ${deal.title}`}
                                            value={deal.owner_id}
                                            choices={lookups.members}
                                            onChange={(owner_id) => bulk(deal, { action: 'owner', owner_id })}
                                        >
                                            {deal.owner?.name ?? '-'}
                                        </InlineSelect>
                                    </Td>
                                )}
                                {shows('close') && (
                                    <Td
                                        label="Close"
                                        className="figure text-xs whitespace-nowrap"
                                        empty={!deal.expected_close_on}
                                    >
                                        <InlineEdit
                                            label={`Expected close of ${deal.title}`}
                                            type="date"
                                            placeholder="Pick a date"
                                            value={deal.expected_close_on ?? ''}
                                            onSave={(expected_close_on) =>
                                                router.patch(
                                                    `/deals/${deal.id}`,
                                                    { expected_close_on: expected_close_on || null },
                                                    { preserveScroll: true },
                                                )
                                            }
                                        >
                                            {date(deal.expected_close_on)}
                                        </InlineEdit>
                                    </Td>
                                )}
                                {shows('updated') && (
                                    <Td
                                        label="Updated"
                                        className="figure text-xs whitespace-nowrap text-muted-foreground"
                                    >
                                        {ago(deal.updated_at)}
                                    </Td>
                                )}
                                {shows('value') && (
                                    <Td label="Value" align="right" className="figure whitespace-nowrap">
                                        <InlineEdit
                                            label={`Value of ${deal.title}`}
                                            numeric
                                            placeholder="0"
                                            value={toMajor(deal.value_minor, deal.currency)}
                                            onSave={(value) =>
                                                router.patch(
                                                    `/deals/${deal.id}`,
                                                    { value: value.replaceAll(',', '') || '0' },
                                                    { preserveScroll: true },
                                                )
                                            }
                                        >
                                            {money(deal.value_minor, deal.currency)}
                                        </InlineEdit>
                                    </Td>
                                )}
                                <ActionsTd>
                                    <RowActions
                                        label={`Actions for ${deal.title}`}
                                        actions={dealActions(
                                            deal,
                                            () => setEditing(deal),
                                            (outcome) => setClosing({ deal, outcome }),
                                        )}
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
            <Dialog open={editing !== null} onClose={() => setEditing(null)} title="Edit deal">
                {editing && <DealForm lookups={lookups} deal={editing} onDone={() => setEditing(null)} />}
            </Dialog>
            <CloseDialog
                deal={closing?.deal ?? null}
                outcome={closing?.outcome ?? 'lost'}
                reasons={lookups.close_reasons}
                onClose={() => setClosing(null)}
                onConfirm={(reason) => {
                    if (closing) {
                        router.post(
                            `/deals/${closing.deal.id}/outcome`,
                            closing.outcome === 'won'
                                ? { outcome: 'won', won_reason: reason }
                                : { outcome: 'lost', lost_reason: reason },
                            { preserveScroll: true },
                        );
                    }
                    setClosing(null);
                }}
            />
        </div>
    );
}
