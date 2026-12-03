import { Head, router } from '@inertiajs/react';
import { Composer, TaskRow } from '@/components/activity';
import { ExportMenu, ImportButton } from '@/components/transfer';
import { Combobox, Empty, PageHeader, Panel, Segmented } from '@/components/ui';
import { useTenant } from '@/layouts';
import type { Activity, Lookups } from '@/types';

type Whose = 'mine' | 'everyone';

interface Props {
    agenda: { overdue: Activity[]; today: Activity[]; upcoming: Activity[]; done: Activity[] };
    lookups: Lookups;
    whose: Whose;
    filters: { whose: Whose | null; assignee: string | null };
}

export default function ActivitiesIndex({ agenda, lookups, whose, filters }: Props) {
    const tenant = useTenant();

    const navigate = (changes: Partial<Props['filters']>) => {
        const next = { ...filters, whose, ...changes };
        const query = Object.fromEntries(Object.entries(next).filter(([, value]) => value));
        router.get(tenant.path('/activities'), query, { preserveState: true, replace: true });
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
        </>
    );
}
