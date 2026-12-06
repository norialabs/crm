import { Head, Link } from '@inertiajs/react';
import { ChevronLeft, ChevronRight, Plus } from 'lucide-react';
import { useState } from 'react';
import { CompleteToggle, Composer, TaskRow, activityActions, editActivity, kindIcon } from '@/components/activity';
import { ExportMenu, ImportButton } from '@/components/transfer';
import {
    ActionsTd,
    ActionsTh,
    Avatar,
    Button,
    ClearFilters,
    Combobox,
    Dialog,
    Empty,
    PageHeader,
    Pagination,
    Panel,
    RowActions,
    SearchInput,
    Segmented,
    Select,
    SortTh,
    Table,
    Td,
    Th,
    cx,
    useListQuery,
} from '@/components/ui';
import { dateTime, fullName } from '@/lib/format';
import { useOpenOnNew, useTenant } from '@/layouts';
import type { Activity, ActivityKind, Lookups, Paginated } from '@/types';

type Whose = 'mine' | 'everyone';

type View = 'list' | 'table' | 'week';

type Status = 'open' | 'overdue' | 'done' | 'all';

interface Props {
    agenda: { overdue: Activity[]; today: Activity[]; upcoming: Activity[]; done: Activity[] };
    calendar: { start: string; activities: Activity[] } | null;
    table: Paginated<Activity> | null;
    lookups: Lookups;
    whose: Whose;
    filters: {
        whose: Whose | null;
        assignee: string | null;
        view: View | null;
        week: string | null;
        q: string | null;
        kind: ActivityKind | null;
        status: Status | null;
    };
}

const kindLabels: Record<ActivityKind, string> = {
    task: 'Task',
    call: 'Call',
    meeting: 'Meeting',
    email: 'Email',
    note: 'Note',
};

export default function ActivitiesIndex({ agenda, calendar, table, lookups, whose, filters }: Props) {
    const view: View = filters.view ?? 'list';
    const [creating, setCreating] = useState(false);
    useOpenOnNew(() => setCreating(true));
    const { visit } = useListQuery();
    const navigate = (changes: Partial<Props['filters']>) => visit(changes, { replace: true });

    const sections: Array<{ title: string; tasks: Activity[]; overdue?: boolean; empty: string }> = [
        { title: 'Overdue', tasks: agenda.overdue, overdue: true, empty: 'Nothing overdue.' },
        { title: 'Today', tasks: agenda.today, empty: 'Nothing else due today.' },
        { title: 'Coming up', tasks: agenda.upcoming, empty: 'Nothing scheduled.' },
    ];

    return (
        <>
            <Head title="Tasks" />
            <PageHeader
                collapsible
                eyebrow="Follow-ups"
                title="Tasks"
                actions={
                    <>
                        <ImportButton kind="activities" />
                        <ExportMenu list="activities" />
                        <Button tone="primary" icon={<Plus />} onClick={() => setCreating(true)}>
                            New task
                        </Button>
                    </>
                }
                controls={
                    <>
                        <Segmented
                            value={whose}
                            onChange={(value) => navigate({ whose: value, assignee: null })}
                            options={[
                                { value: 'mine', label: 'Mine' },
                                { value: 'everyone', label: 'Everyone' },
                            ]}
                        />
                        <Segmented
                            value={view}
                            onChange={(value) =>
                                visit(
                                    { view: value === 'list' ? null : value, week: null, sort: null, dir: null },
                                    { replace: true },
                                )
                            }
                            options={[
                                { value: 'list', label: 'Agenda' },
                                { value: 'table', label: 'Table' },
                                { value: 'week', label: 'Week' },
                            ]}
                        />
                    </>
                }
            >
                <div className="flex flex-wrap gap-2">
                    <SearchInput placeholder="Search tasks" className="w-56" />
                    <div className="w-36">
                        <Select
                            aria-label="Type"
                            value={filters.kind ?? ''}
                            onChange={(event) =>
                                navigate({ kind: (event.target.value || null) as ActivityKind | null })
                            }
                        >
                            <option value="">Any type</option>
                            {Object.entries(kindLabels).map(([value, label]) => (
                                <option key={value} value={value}>
                                    {label}
                                </option>
                            ))}
                        </Select>
                    </div>
                    {view === 'table' && (
                        <div className="w-36">
                            <Select
                                aria-label="Status"
                                value={filters.status ?? 'open'}
                                onChange={(event) =>
                                    navigate({
                                        status: event.target.value === 'open' ? null : (event.target.value as Status),
                                    })
                                }
                            >
                                <option value="open">Open</option>
                                <option value="overdue">Overdue</option>
                                <option value="done">Done</option>
                                <option value="all">All</option>
                            </Select>
                        </div>
                    )}
                    {whose === 'everyone' && (
                        <div className="w-52">
                            <Combobox
                                choices={lookups.members}
                                value={filters.assignee}
                                placeholder="Anyone"
                                onChange={(assignee) => navigate({ assignee })}
                            />
                        </div>
                    )}
                    <ClearFilters keys={['q', 'kind', 'status', 'assignee']} />
                </div>
            </PageHeader>
            {view === 'week' && calendar ? (
                <WeekView calendar={calendar} onWeek={(week) => navigate({ view: 'week', week })} />
            ) : view === 'table' && table ? (
                <TaskTable page={table} />
            ) : (
                <div className="grid gap-4 p-4 sm:p-6 xl:grid-cols-[1fr_24rem]">
                    <div className="min-w-0 space-y-4">
                        {sections.map((section) => (
                            <Panel key={section.title} title={section.title} note={`${section.tasks.length}`} flush>
                                {section.tasks.length === 0 ? (
                                    <p className="px-4 py-3 text-sm text-muted-foreground">{section.empty}</p>
                                ) : (
                                    <ul>
                                        {section.tasks.map((task) => (
                                            <TaskRow key={task.id} task={task} overdue={section.overdue} />
                                        ))}
                                    </ul>
                                )}
                            </Panel>
                        ))}
                        <Panel title="Recently done" flush>
                            {agenda.done.length === 0 ? (
                                <Empty title="Nothing completed yet" />
                            ) : (
                                <ul>
                                    {agenda.done.map((task) => (
                                        <TaskRow key={task.id} task={task} />
                                    ))}
                                </ul>
                            )}
                        </Panel>
                    </div>
                    <aside>
                        <Panel title="New task">
                            <Composer links={{}} members={lookups.members} defaultKind="task" />
                        </Panel>
                    </aside>
                </div>
            )}
            <Dialog open={creating} onClose={() => setCreating(false)} title="New task">
                <Composer links={{}} members={lookups.members} defaultKind="task" onDone={() => setCreating(false)} />
            </Dialog>
        </>
    );
}

function TaskTable({ page }: { page: Paginated<Activity> }) {
    const tenant = useTenant();
    const now = new Date().toISOString();

    return (
        <div className="p-4 sm:p-6">
            <div className="rounded-lg border bg-card">
                {page.data.length === 0 ? (
                    <Empty title="No tasks match">Try another filter, or schedule one from a record.</Empty>
                ) : (
                    <Table scroll>
                        <thead>
                            <tr>
                                <Th>
                                    <span className="sr-only">Done</span>
                                </Th>
                                <SortTh column="subject">Task</SortTh>
                                <SortTh column="kind">Type</SortTh>
                                <Th>About</Th>
                                <SortTh column="assignee">Assignee</SortTh>
                                <SortTh column="due">Due</SortTh>
                                <SortTh column="done" first="desc">
                                    Done
                                </SortTh>
                                <ActionsTh />
                            </tr>
                        </thead>
                        <tbody>
                            {page.data.map((task) => {
                                const done = task.completed_at !== null;
                                const overdue = !done && (task.due_at ?? '') < now;
                                const about = task.deal
                                    ? { label: task.deal.title, href: `/deals/${task.deal.id}` }
                                    : task.company
                                      ? {
                                            label: task.company.name,
                                            href: `/companies/${task.company.id}`,
                                        }
                                      : task.contact
                                        ? { label: fullName(task.contact), href: `/contacts/${task.contact.id}` }
                                        : task.partner && tenant.partners
                                          ? { label: task.partner.name, href: `/partners/${task.partner.id}` }
                                          : null;
                                const Icon = kindIcon(task.kind);

                                return (
                                    <tr key={task.id} className="hover:bg-accent/60">
                                        <Td className="w-10" lead>
                                            <CompleteToggle activity={task} />
                                        </Td>
                                        <Td>
                                            <button
                                                type="button"
                                                onClick={() => editActivity(task)}
                                                className={cx(
                                                    'text-left font-medium hover:text-primary',
                                                    done && 'text-muted-foreground line-through',
                                                )}
                                            >
                                                {task.subject}
                                            </button>
                                        </Td>
                                        <Td label="Type" className="text-muted-foreground">
                                            <span className="inline-flex items-center gap-1.5 text-xs">
                                                <Icon className="size-3.5" />
                                                {kindLabels[task.kind]}
                                            </span>
                                        </Td>
                                        <Td label="About" className="max-w-56 truncate" empty={!about}>
                                            {about ? (
                                                <Link
                                                    href={about.href}
                                                    className="text-muted-foreground hover:text-primary"
                                                >
                                                    {about.label}
                                                </Link>
                                            ) : (
                                                <span className="text-muted-foreground">-</span>
                                            )}
                                        </Td>
                                        <Td label="Assignee" empty={!task.assignee}>
                                            {task.assignee ? (
                                                <span className="inline-flex items-center gap-2">
                                                    <Avatar user={task.assignee} size="sm" />
                                                    {task.assignee.name}
                                                </span>
                                            ) : (
                                                '-'
                                            )}
                                        </Td>
                                        <Td
                                            label="Due"
                                            className={cx(
                                                'figure text-xs whitespace-nowrap',
                                                overdue ? 'text-destructive' : 'text-muted-foreground',
                                            )}
                                            empty={!task.due_at}
                                        >
                                            {dateTime(task.due_at, tenant.timezone)}
                                        </Td>
                                        <Td
                                            label="Done"
                                            className="figure text-xs whitespace-nowrap text-muted-foreground"
                                            empty={!done}
                                        >
                                            {done ? dateTime(task.completed_at, tenant.timezone) : '-'}
                                        </Td>
                                        <ActionsTd>
                                            <RowActions
                                                label={`Actions for ${task.subject}`}
                                                actions={activityActions(task, tenant.timezone, tenant.partners)}
                                            />
                                        </ActionsTd>
                                    </tr>
                                );
                            })}
                        </tbody>
                    </Table>
                )}
                <Pagination page={page} />
            </div>
        </div>
    );
}

function shiftDays(day: string, by: number): string {
    const moved = new Date(`${day}T00:00:00Z`);
    moved.setUTCDate(moved.getUTCDate() + by);
    return moved.toISOString().slice(0, 10);
}

function WeekView({
    calendar,
    onWeek,
}: {
    calendar: NonNullable<Props['calendar']>;
    onWeek: (week: string | null) => void;
}) {
    const tenant = useTenant();
    const dayOf = new Intl.DateTimeFormat('en-CA', { timeZone: tenant.timezone });
    const timeOf = new Intl.DateTimeFormat('en-GB', { timeZone: tenant.timezone, hour: '2-digit', minute: '2-digit' });
    const today = dayOf.format(new Date());
    const now = new Date();
    const days = Array.from({ length: 7 }, (_, index) => shiftDays(calendar.start, index));
    const label = (day: string, options: Intl.DateTimeFormatOptions) =>
        new Intl.DateTimeFormat('en-GB', { ...options, timeZone: 'UTC' }).format(new Date(`${day}T00:00:00Z`));

    return (
        <div className="space-y-3 p-4 sm:p-6">
            <div className="flex items-center gap-2">
                <Button
                    size="sm"
                    icon={<ChevronLeft />}
                    aria-label="Previous week"
                    onClick={() => onWeek(shiftDays(calendar.start, -7))}
                />
                <Button
                    size="sm"
                    icon={<ChevronRight />}
                    aria-label="Next week"
                    onClick={() => onWeek(shiftDays(calendar.start, 7))}
                />
                <Button size="sm" tone="ghost" onClick={() => onWeek(null)}>
                    This week
                </Button>
                <span className="ml-2 text-sm font-medium">
                    {label(days[0] ?? calendar.start, { day: 'numeric', month: 'short' })} to{' '}
                    {label(days[6] ?? calendar.start, { day: 'numeric', month: 'short', year: 'numeric' })}
                </span>
                <span className="ml-auto text-xs text-muted-foreground">{calendar.activities.length} planned</span>
            </div>
            <div className="grid gap-px overflow-hidden rounded-lg border bg-border sm:grid-cols-2 lg:grid-cols-4 xl:grid-cols-7">
                {days.map((day) => {
                    const items = calendar.activities.filter(
                        (activity) => activity.due_at && dayOf.format(new Date(activity.due_at)) === day,
                    );
                    return (
                        <section key={day} className="min-h-64 bg-card">
                            <header className="flex items-baseline justify-between border-b px-3 py-2">
                                <span className="eyebrow">{label(day, { weekday: 'short' })}</span>
                                <span
                                    className={cx(
                                        'figure flex size-6 items-center justify-center rounded-full text-xs',
                                        day === today && 'bg-primary font-semibold text-primary-foreground',
                                    )}
                                >
                                    {label(day, { day: 'numeric' })}
                                </span>
                            </header>
                            <ul className="space-y-1 p-1.5">
                                {items.map((activity) => {
                                    const Icon = kindIcon(activity.kind);
                                    const done = activity.completed_at !== null;
                                    const overdue =
                                        !done && activity.due_at !== null && new Date(activity.due_at) < now;
                                    const about = activity.deal
                                        ? { label: activity.deal.title, href: `/deals/${activity.deal.id}` }
                                        : activity.contact
                                          ? {
                                                label: fullName(activity.contact),
                                                href: `/contacts/${activity.contact.id}`,
                                            }
                                          : activity.company
                                            ? {
                                                  label: activity.company.name,
                                                  href: `/companies/${activity.company.id}`,
                                              }
                                            : null;
                                    const body = (
                                        <>
                                            <span className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
                                                <Icon className="size-3 shrink-0" />
                                                <span className="figure">
                                                    {activity.due_at ? timeOf.format(new Date(activity.due_at)) : ''}
                                                </span>
                                                {activity.assignee && (
                                                    <span className="truncate">{activity.assignee.name}</span>
                                                )}
                                            </span>
                                            <span
                                                className={cx(
                                                    'line-clamp-2 text-xs font-medium',
                                                    done && 'text-muted-foreground line-through',
                                                )}
                                            >
                                                {activity.subject}
                                            </span>
                                            {about && (
                                                <span className="block truncate text-[11px] text-muted-foreground">
                                                    {about.label}
                                                </span>
                                            )}
                                        </>
                                    );
                                    const tone = cx(
                                        'block rounded-md border bg-background px-2 py-1.5 transition-colors hover:border-primary/40',
                                        overdue && 'border-l-2 border-l-destructive',
                                    );
                                    return (
                                        <li key={activity.id}>
                                            <button
                                                type="button"
                                                title="Edit"
                                                onClick={() => editActivity(activity)}
                                                className={cx(tone, 'w-full text-left')}
                                            >
                                                {body}
                                            </button>
                                        </li>
                                    );
                                })}
                            </ul>
                        </section>
                    );
                })}
            </div>
        </div>
    );
}
