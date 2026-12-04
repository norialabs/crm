import { Head, router, usePage } from '@inertiajs/react';
import { RotateCcw } from 'lucide-react';
import { useState } from 'react';
import { ActionsTd, ActionsTh, Badge, Empty, PageHeader, Panel, RowActions, Table, Td, Th } from '@/components/ui';
import { dateTime } from '@/lib/format';
import { SettingsTabs, useTenant } from '@/layouts';

type TrashedEntity =
    | 'deal'
    | 'organization'
    | 'contact'
    | 'partner'
    | 'activity'
    | 'team'
    | 'automation'
    | 'sequence'
    | 'object';

interface Trashed {
    entity: TrashedEntity;
    id: string;
    name: string;
    deleted_at: string;
    deleter_name: string | null;
}

const entityLabels: Record<TrashedEntity, string> = {
    deal: 'Deal',
    organization: 'Organization',
    contact: 'Contact',
    partner: 'Partner',
    activity: 'Task',
    team: 'Team',
    automation: 'Automation',
    sequence: 'Sequence',
    object: 'Record',
};

export default function Trash({ trashed, everyone }: { trashed: Trashed[]; everyone: boolean }) {
    const tenant = useTenant();
    const errors = usePage().props.errors as Record<string, string>;
    const [restoring, setRestoring] = useState<string | null>(null);

    return (
        <>
            <Head title="Deleted" />
            <PageHeader eyebrow={tenant.name} title="Settings">
                <SettingsTabs current="trash" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                {errors.record && (
                    <p className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive">
                        {errors.record}
                    </p>
                )}
                <Panel
                    title="Deleted records"
                    note={everyone ? 'Everything deleted in this workspace' : 'What you deleted'}
                    flush
                >
                    {trashed.length === 0 ? (
                        <Empty title="Nothing deleted">
                            Deleted records, teams, automations and sequences wait here.
                        </Empty>
                    ) : (
                        <Table>
                            <thead>
                                <tr>
                                    <Th>Deleted</Th>
                                    <Th>Record</Th>
                                    <Th>Name</Th>
                                    <Th>By</Th>
                                    <ActionsTh />
                                </tr>
                            </thead>
                            <tbody>
                                {trashed
                                    .filter((record) => tenant.partners || record.entity !== 'partner')
                                    .map((record) => (
                                        <tr key={record.id}>
                                            <Td className="figure text-xs whitespace-nowrap text-muted-foreground">
                                                {dateTime(record.deleted_at, tenant.timezone)}
                                            </Td>
                                            <Td>
                                                <Badge>{entityLabels[record.entity]}</Badge>
                                            </Td>
                                            <Td className="max-w-72 truncate">{record.name}</Td>
                                            <Td className="text-muted-foreground">{record.deleter_name ?? 'System'}</Td>
                                            <ActionsTd>
                                                <RowActions
                                                    label={`Actions for ${record.name}`}
                                                    actions={[
                                                        {
                                                            label: restoring === record.id ? 'Restoring' : 'Restore',
                                                            icon: RotateCcw,
                                                            disabledReason:
                                                                restoring === record.id ? 'Already restoring' : null,
                                                            onSelect: () =>
                                                                router.post(
                                                                    `/records/${record.entity}/${record.id}/restoration`,
                                                                    {},
                                                                    {
                                                                        preserveScroll: true,
                                                                        onStart: () => setRestoring(record.id),
                                                                        onFinish: () => setRestoring(null),
                                                                    },
                                                                ),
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
            </div>
        </>
    );
}
