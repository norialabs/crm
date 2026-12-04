import { Head, Link, router } from '@inertiajs/react';
import { ChevronLeft, ChevronRight } from 'lucide-react';
import { Composer, TaskRow, kindIcon } from '@/components/activity';
import { ExportMenu, ImportButton } from '@/components/transfer';
import { Button, Combobox, Empty, PageHeader, Panel, Segmented, cx } from '@/components/ui';
import { fullName } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Activity, Lookups } from '@/types';

type Whose = 'mine' | 'everyone';

type View = 'list' | 'week';

interface Props {
    agenda: { overdue: Activity[]; today: Activity[]; upcoming: Activity[]; done: Activity[] };
    calendar: { start: string; activities: Activity[] } | null;
    lookups: Lookups;
    whose: Whose;
    filters: { whose: Whose | null; assignee: string | null; view: View | null; week: string | null };
}

export default function ActivitiesIndex({ agenda, calendar, lookups, whose, filters }: Props) {
    const view: View = filters.view ?? 'list';
    const navigate = (changes: Partial<Props['filters']>) => {
        const next = { ...filters, whose, ...changes };
        const query = Object.fromEntries(Object.entries(next).filter(([, value]) => value));
        router.get('/activities', query, { preserveState: true, replace: true });
    };

    const sections: Array<{ title: string; tasks: Activity[]; overdue?: boolean; empty: string }> = [
        { title: 'Overdue', tasks: agenda.overdue, overdue: true, empty: 'Nothing overdue.' },
        { title: 'Today', tasks: agenda.today, empty: 'Nothing else due today.' },
        { title: 'Coming up', tasks: agenda.upcoming, empty: 'Nothing scheduled.' },
    ];

    return (
        <>
            <Head title="Tasks" />
            <PageHeader
                eyebrow="Follow-ups"
                title="Tasks"
                actions={
                    <>
                        <ImportButton kind="activities" />
                        <ExportMenu list="activities" />
                    </>
                }
            >
                <div className="flex flex-wrap gap-2">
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
                        onChange={(value) => navigate({ view: value === 'list' ? null : value, week: null })}
                        options={[
                            { value: 'list', label: 'List' },
                            { value: 'week', label: 'Week' },
                        ]}
                    />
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
                </div>
            </PageHeader>
            {view === 'week' && calendar ? (
                <WeekView calendar={calendar} onWeek={(week) => navigate({ view: 'week', week })} />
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
        </>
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
            <div className="grid gap-px overflow-hidden rounded-lg border bg-border md:grid-cols-7">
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
                                          : activity.organization
                                            ? {
                                                  label: activity.organization.name,
                                                  href: `/organizations/${activity.organization.id}`,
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
                                            {about ? (
                                                <Link href={about.href} className={tone}>
                                                    {body}
                                                </Link>
                                            ) : (
                                                <div className={tone}>{body}</div>
                                            )}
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
