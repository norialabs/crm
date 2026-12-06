import { ImportButton } from '@/components/transfer';
import { Head, Link, router } from '@inertiajs/react';
import { Plus, Settings2 } from 'lucide-react';
import { useState } from 'react';
import { ObjectForm } from '@/components/records';
import {
    Button,
    ButtonLink,
    Dialog,
    Empty,
    PageHeader,
    Pagination,
    SearchInput,
    SortTh,
    Table,
    Td,
    Th,
} from '@/components/ui';
import { ago, fullName } from '@/lib/format';
import { useOpenOnNew, useTenant } from '@/layouts';
import type { CustomField, Lookups, ObjectRecord, ObjectType, Paginated } from '@/types';

export default function ObjectIndex({
    type,
    objects,
    lookups,
}: {
    type: ObjectType;
    objects: Paginated<ObjectRecord>;
    fields: CustomField[];
    lookups: Lookups;
}) {
    const tenant = useTenant();
    const [creating, setCreating] = useState(false);
    useOpenOnNew(() => setCreating(true));

    return (
        <>
            <Head title={type.plural} />
            <PageHeader
                collapsible
                eyebrow="Records"
                title={type.plural}
                actions={
                    <>
                        <ImportButton kind="objects" />
                        {tenant.role !== 'member' && (
                            <ButtonLink href="/settings/records" icon={<Settings2 />}>
                                Fields
                            </ButtonLink>
                        )}
                        <Button tone="primary" icon={<Plus />} onClick={() => setCreating(true)}>
                            New {type.singular.toLowerCase()}
                        </Button>
                    </>
                }
            >
                <SearchInput placeholder={`Search ${type.plural.toLowerCase()}`} />
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    {objects.data.length === 0 ? (
                        <Empty title={`No ${type.plural.toLowerCase()} yet`}>
                            Add the first one, or ask the assistant to add them from a conversation.
                        </Empty>
                    ) : (
                        <Table scroll>
                            <thead>
                                <tr>
                                    <SortTh column="name">{type.singular}</SortTh>
                                    <Th>Linked to</Th>
                                    <Th>Owner</Th>
                                    <SortTh column="updated" align="right" first="desc">
                                        Updated
                                    </SortTh>
                                </tr>
                            </thead>
                            <tbody>
                                {objects.data.map((object) => (
                                    <tr
                                        key={object.id}
                                        className="cursor-pointer hover:bg-accent/60"
                                        onClick={() => router.visit(`/records/${object.id}`)}
                                    >
                                        <Td>
                                            <Link
                                                href={`/records/${object.id}`}
                                                className="font-medium hover:underline"
                                            >
                                                {object.name}
                                            </Link>
                                        </Td>
                                        <Td label="Linked" className="text-muted-foreground">
                                            {[
                                                object.company?.name,
                                                object.contact && fullName(object.contact),
                                                object.deal?.title,
                                            ]
                                                .filter(Boolean)
                                                .join(', ') || '-'}
                                        </Td>
                                        <Td label="Owner" className="text-muted-foreground" empty={!object.owner}>
                                            {object.owner?.name ?? '-'}
                                        </Td>
                                        <Td
                                            label="Updated"
                                            align="right"
                                            className="figure text-xs text-muted-foreground"
                                        >
                                            {ago(object.updated_at)}
                                        </Td>
                                    </tr>
                                ))}
                            </tbody>
                        </Table>
                    )}
                    <Pagination page={objects} />
                </div>
            </div>
            <Dialog open={creating} onClose={() => setCreating(false)} title={`New ${type.singular.toLowerCase()}`}>
                {creating && <ObjectForm type={type} lookups={lookups} onDone={() => setCreating(false)} />}
            </Dialog>
        </>
    );
}
