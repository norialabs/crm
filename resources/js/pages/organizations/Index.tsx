import { Head, Link, router } from '@inertiajs/react';
import { Copy, Plus, Search } from 'lucide-react';
import { useEffect, useState } from 'react';
import { OrganizationForm } from '@/components/forms';
import { BulkBar, ListTools, SelectBox, TagChips, useSelection } from '@/components/records';
import { ExportMenu, ImportButton } from '@/components/transfer';
import {
    Button,
    ButtonLink,
    Combobox,
    Dialog,
    Empty,
    Input,
    PageHeader,
    Pagination,
    Table,
    Td,
    Th,
} from '@/components/ui';
import { ago } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Choice, ListExtras, Organization, Paginated } from '@/types';

interface Props {
    organizations: Paginated<Organization>;
    members: Choice[];
    filters: { q: string | null; owner: string | null; tag: string | null; field: string | null; value: string | null };
    extras: ListExtras;
}

export default function OrganizationsIndex({ organizations, members, filters, extras }: Props) {
    const tenant = useTenant();
    const selection = useSelection(organizations.data.map((organization) => organization.id));
    const [creating, setCreating] = useState(false);
    const [q, setQ] = useState(filters.q ?? '');

    const navigate = (changes: Partial<Props['filters']>) => {
        const next = { ...filters, ...changes };
        const query = Object.fromEntries(Object.entries(next).filter(([, value]) => value));
        router.get(tenant.path('/organizations'), query, { preserveState: true, replace: true });
    };

    useEffect(() => {
        if (q === (filters.q ?? '')) return;
        const timer = setTimeout(() => navigate({ q: q || null }), 300);
        return () => clearTimeout(timer);
    });

    return (
        <>
            <Head title="Organizations" />
            <PageHeader
                eyebrow="Accounts"
                title="Organizations"
                actions={
                    <>
                        <ButtonLink tone="ghost" icon={<Copy />} href={tenant.path('/duplicates?entity=organization')}>
                            Duplicates
                        </ButtonLink>
                        <ImportButton kind="organizations" />
                        <ExportMenu list="organizations" />
                        <Button tone="primary" icon={<Plus />} onClick={() => setCreating(true)}>
                            New organization
                        </Button>
                    </>
                }
            >
                <div className="flex flex-wrap gap-2">
                    <div className="relative w-64">
                        <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
                        <Input
                            className="pl-9"
                            placeholder="Name, city or email"
                            value={q}
                            onChange={(event) => setQ(event.target.value)}
                        />
                    </div>
                    <div className="w-52">
                        <Combobox
                            choices={members}
                            value={filters.owner}
                            placeholder="Any owner"
                            onChange={(owner) => navigate({ owner })}
                        />
                    </div>
                    <ListTools entity="organization" extras={extras} filters={filters} onChange={navigate} />
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    {organizations.data.length === 0 ? (
                        <Empty
                            title={
                                filters.q || filters.owner || filters.tag || filters.field
                                    ? 'No organizations match'
                                    : 'No organizations yet'
                            }
                        >
                            The companies you sell to. Add one, then hang its people and deals off it.
                        </Empty>
                    ) : (
                        <Table>
                            <thead>
                                <tr>
                                    <Th>
                                        <SelectBox
                                            label="Select all"
                                            checked={selection.all}
                                            onChange={selection.toggleAll}
                                        />
                                    </Th>
                                    <Th>Name</Th>
                                    <Th>Location</Th>
                                    <Th>Contact</Th>
                                    <Th>Owner</Th>
                                    <Th align="right">Updated</Th>
                                </tr>
                            </thead>
                            <tbody>
                                {organizations.data.map((organization) => (
                                    <tr key={organization.id} className="hover:bg-accent/60">
                                        <Td className="w-10">
                                            <SelectBox
                                                label={`Select ${organization.name}`}
                                                checked={selection.isSelected(organization.id)}
                                                onChange={() => selection.toggle(organization.id)}
                                            />
                                        </Td>
                                        <Td>
                                            <Link
                                                href={tenant.path(`/organizations/${organization.id}`)}
                                                className="font-medium hover:text-primary"
                                            >
                                                {organization.name}
                                            </Link>
                                            <TagChips tags={extras.row_tags[organization.id]} />
                                        </Td>
                                        <Td className="text-muted-foreground">
                                            {[organization.city, organization.country].filter(Boolean).join(', ') ||
                                                '-'}
                                        </Td>
                                        <Td className="figure text-xs text-muted-foreground">
                                            {organization.email ?? organization.phone ?? '-'}
                                        </Td>
                                        <Td>{organization.owner?.name ?? '-'}</Td>
                                        <Td align="right" className="figure text-xs text-muted-foreground">
                                            {ago(organization.updated_at)}
                                        </Td>
                                    </tr>
                                ))}
                            </tbody>
                        </Table>
                    )}
                    <Pagination page={organizations} />
                </div>
                <BulkBar
                    entity="organization"
                    selected={selection.selected}
                    onDone={selection.clear}
                    members={members}
                    tags={extras.tags}
                />
            </div>
            <Dialog open={creating} onClose={() => setCreating(false)} title="New organization" side>
                <OrganizationForm members={members} onDone={() => setCreating(false)} />
            </Dialog>
        </>
    );
}
