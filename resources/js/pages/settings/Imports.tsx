import { Head, router } from '@inertiajs/react';
import { RotateCcw } from 'lucide-react';
import { kindLabels, type TransferKind } from '@/components/transfer';
import { Badge, ConfirmButton, Empty, PageHeader, Panel, Table, Td, Th } from '@/components/ui';
import { count, dateTime } from '@/lib/format';
import { SettingsTabs, useTenant } from '@/layouts';

interface ImportEntry {
    id: string;
    kind: TransferKind;
    file_name: string;
    created_count: number;
    updated_count: number;
    skipped_count: number;
    undone_at: string | null;
    created_at: string;
    importer?: { name: string };
    can_undo: boolean;
}

export default function Imports({ imports }: { imports: ImportEntry[] }) {
    const tenant = useTenant();

    return (
        <>
            <Head title="Imports" />
            <PageHeader eyebrow={tenant.name} title="Settings">
                <SettingsTabs current="imports" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                <Panel
                    title="Imports"
                    note="Undo removes the records an import created. Updates to existing records stay."
                    flush
                >
                    {imports.length === 0 ? (
                        <Empty title="No imports yet">
                            Use Import on any list to bring in a CSV, Excel or JSON file.
                        </Empty>
                    ) : (
                        <Table>
                            <thead>
                                <tr>
                                    <Th>When</Th>
                                    <Th>Records</Th>
                                    <Th>File</Th>
                                    <Th>By</Th>
                                    <Th align="right">New</Th>
                                    <Th align="right">Updated</Th>
                                    <Th align="right">Skipped</Th>
                                    <Th />
                                </tr>
                            </thead>
                            <tbody>
                                {imports.map((entry) => (
                                    <tr key={entry.id}>
                                        <Td className="figure text-xs whitespace-nowrap text-muted-foreground">
                                            {dateTime(entry.created_at, tenant.timezone)}
                                        </Td>
                                        <Td className="capitalize">{kindLabels[entry.kind]}</Td>
                                        <Td className="max-w-56 truncate">{entry.file_name}</Td>
                                        <Td className="text-muted-foreground">{entry.importer?.name}</Td>
                                        <Td align="right" className="figure">
                                            {count(entry.created_count)}
                                        </Td>
                                        <Td align="right" className="figure">
                                            {count(entry.updated_count)}
                                        </Td>
                                        <Td align="right" className="figure text-muted-foreground">
                                            {count(entry.skipped_count)}
                                        </Td>
                                        <Td align="right">
                                            {entry.undone_at ? (
                                                <Badge>Undone</Badge>
                                            ) : entry.can_undo && entry.created_count > 0 ? (
                                                <ConfirmButton
                                                    icon={<RotateCcw />}
                                                    onConfirm={() =>
                                                        router.delete(tenant.path(`/imports/${entry.id}`), {
                                                            preserveScroll: true,
                                                        })
                                                    }
                                                >
                                                    Undo
                                                </ConfirmButton>
                                            ) : null}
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
