import { Head, Link, router } from '@inertiajs/react';
import { Copy, ExternalLink, Globe, Mail, Pencil, Phone, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { OrganizationForm } from '@/components/forms';
import { BulkBar, ListTools, SelectBox, TagChips, useSelection } from '@/components/records';
import { ExportMenu, ImportButton } from '@/components/transfer';
import {
    ActionsTd,
    ActionsTh,
    Button,
    ButtonLink,
    ClearFilters,
    Combobox,
    Dialog,
    Empty,
    PageHeader,
    Pagination,
    RowActions,
    SearchInput,
    SortTh,
    Table,
    Td,
    Th,
    useListQuery,
} from '@/components/ui';
import { ago } from '@/lib/format';
import type { Choice, ListExtras, Organization, Paginated } from '@/types';
import { useOpenOnNew } from '@/layouts';

interface Props {
    organizations: Paginated<Organization>;
    members: Choice[];
    filters: { q: string | null; owner: string | null; tag: string | null; field: string | null; value: string | null };
    extras: ListExtras;
}

export default function OrganizationsIndex({ organizations, members, filters, extras }: Props) {
    const selection = useSelection(organizations.data.map((organization) => organization.id));
    const [creating, setCreating] = useState(false);
    const [editing, setEditing] = useState<Organization | null>(null);
    useOpenOnNew(() => setCreating(true));
    const { visit } = useListQuery();
    const navigate = (changes: Partial<Props['filters']>) => visit(changes, { replace: true });

    return (
        <>
            <Head title="Organizations" />
            <PageHeader
                eyebrow="Accounts"
                title="Organizations"
                actions={
                    <>
                        <ButtonLink tone="ghost" icon={<Copy />} href={'/duplicates?entity=organization'}>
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
                    <SearchInput placeholder="Search organizations" />
                    <div className="w-52">
                        <Combobox
                            choices={members}
                            value={filters.owner}
                            placeholder="Any owner"
                            onChange={(owner) => navigate({ owner })}
                        />
                    </div>
                    <ListTools entity="organization" extras={extras} filters={filters} onChange={navigate} />
                    <ClearFilters keys={['q', 'owner', 'tag', 'field', 'value']} />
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
                        <Table scroll>
                            <thead>
                                <tr>
                                    <Th>
                                        <SelectBox
                                            label="Select all"
                                            checked={selection.all}
                                            onChange={selection.toggleAll}
                                        />
                                    </Th>
                                    <SortTh column="name">Name</SortTh>
                                    <SortTh column="city">Location</SortTh>
                                    <SortTh column="contact">Contact</SortTh>
                                    <SortTh column="owner">Owner</SortTh>
                                    <SortTh column="updated" align="right" first="desc">
                                        Updated
                                    </SortTh>
                                    <ActionsTh />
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
                                                href={`/organizations/${organization.id}`}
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
                                        <ActionsTd>
                                            <RowActions
                                                label={`Actions for ${organization.name}`}
                                                actions={[
                                                    {
                                                        label: 'Open',
                                                        icon: ExternalLink,
                                                        href: `/organizations/${organization.id}`,
                                                    },
                                                    {
                                                        label: 'Edit',
                                                        icon: Pencil,
                                                        onSelect: () => setEditing(organization),
                                                    },
                                                    organization.website && {
                                                        label: 'Visit website',
                                                        icon: Globe,
                                                        href: organization.website.startsWith('http')
                                                            ? organization.website
                                                            : `https://${organization.website}`,
                                                        external: true,
                                                    },
                                                    organization.email && {
                                                        label: 'Email',
                                                        icon: Mail,
                                                        href: `mailto:${organization.email}`,
                                                        external: true,
                                                    },
                                                    organization.phone && {
                                                        label: 'Call',
                                                        icon: Phone,
                                                        href: `tel:${organization.phone}`,
                                                        external: true,
                                                    },
                                                    {
                                                        label: 'Delete',
                                                        icon: Trash2,
                                                        destructive: true,
                                                        onSelect: () =>
                                                            router.delete(`/organizations/${organization.id}`, {
                                                                preserveScroll: true,
                                                            }),
                                                        confirm: {
                                                            title: `Delete ${organization.name}?`,
                                                            description:
                                                                'It moves to Settings, Deleted, where you can restore it.',
                                                            confirmLabel: 'Delete',
                                                        },
                                                    },
                                                ]}
                                            />
                                        </ActionsTd>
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
            <Dialog open={editing !== null} onClose={() => setEditing(null)} title="Edit organization" side>
                {editing && (
                    <OrganizationForm members={members} organization={editing} onDone={() => setEditing(null)} />
                )}
            </Dialog>
            <Dialog open={creating} onClose={() => setCreating(false)} title="New organization" side>
                <OrganizationForm members={members} onDone={() => setCreating(false)} />
            </Dialog>
        </>
    );
}
