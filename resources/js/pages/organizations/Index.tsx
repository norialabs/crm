import { Head, Link, router } from '@inertiajs/react';
import { Copy, ExternalLink, Globe, Mail, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { OrganizationForm } from '@/components/forms';
import { BulkBar, HotToggle, ListTools, ScoreBadge, SelectBox, TagChips, useSelection } from '@/components/records';
import { ExportMenu, ImportButton } from '@/components/transfer';
import {
    ActionsTd,
    ActionsTh,
    Button,
    ButtonLink,
    ClearFilters,
    ColumnsMenu,
    Combobox,
    Dialog,
    Empty,
    InlineSelect,
    PageHeader,
    Pagination,
    RowActions,
    SearchInput,
    SortTh,
    Table,
    Td,
    Th,
    useColumns,
    useListQuery,
} from '@/components/ui';
import { ago, count } from '@/lib/format';
import type { Choice, ListExtras, Organization, Paginated } from '@/types';
import { useOpenOnNew } from '@/layouts';
import { phoneActions, PhoneLinks } from '@/components/messages';

interface Props {
    organizations: Paginated<Organization>;
    members: Choice[];
    filters: {
        q: string | null;
        owner: string | null;
        tag: string | null;
        field: string | null;
        value: string | null;
        hot: boolean;
        no_deal: boolean;
    };
    extras: ListExtras;
}

export default function OrganizationsIndex({ organizations, members, filters, extras }: Props) {
    const selection = useSelection(organizations.data.map((organization) => organization.id));
    const [creating, setCreating] = useState(false);
    const [editing, setEditing] = useState<Organization | null>(null);
    useOpenOnNew(() => setCreating(true));
    const { visit } = useListQuery();
    const picker = useColumns('organizations', [
        { key: 'city', label: 'Location' },
        { key: 'contact', label: 'Contact' },
        { key: 'owner', label: 'Owner' },
        { key: 'score', label: 'Score' },
        { key: 'updated', label: 'Updated' },
    ]);
    const shows = picker.shows;
    const navigate = (changes: Partial<Props['filters']>) => visit(changes, { replace: true });

    return (
        <>
            <Head title="Organizations" />
            <PageHeader
                collapsible
                eyebrow="Accounts"
                title="Organizations"
                actions={
                    <>
                        <ButtonLink
                            tone="ghost"
                            icon={<Copy />}
                            href={'/duplicates?entity=organization'}
                            className="max-sm:hidden"
                        >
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
                    <HotToggle hot={!!filters.hot} onChange={(hot) => navigate({ hot: hot ?? undefined })} />
                    <Button
                        tone={filters.no_deal ? 'primary' : 'secondary'}
                        aria-pressed={!!filters.no_deal}
                        onClick={() => navigate({ no_deal: filters.no_deal ? undefined : true })}
                    >
                        No deal yet
                    </Button>
                    <ClearFilters keys={['q', 'owner', 'tag', 'field', 'value', 'hot', 'no_deal']} />
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    <div className="flex items-center justify-between gap-2 border-b px-4 py-1.5">
                        <span className="figure text-xs text-muted-foreground">
                            {count(organizations.total)} {organizations.total === 1 ? 'organization' : 'organizations'}
                        </span>
                        <ColumnsMenu picker={picker} />
                    </div>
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
                                    {shows('city') && <SortTh column="city">Location</SortTh>}
                                    {shows('contact') && <SortTh column="contact">Contact</SortTh>}
                                    {shows('owner') && <SortTh column="owner">Owner</SortTh>}
                                    {shows('score') && (
                                        <SortTh column="score" align="right" first="desc">
                                            Score
                                        </SortTh>
                                    )}
                                    {shows('updated') && (
                                        <SortTh column="updated" align="right" first="desc">
                                            Updated
                                        </SortTh>
                                    )}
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
                                        <Td className="min-w-56">
                                            <Link
                                                href={`/organizations/${organization.id}`}
                                                className="font-medium hover:text-primary"
                                            >
                                                {organization.name}
                                            </Link>
                                            <TagChips tags={extras.row_tags[organization.id]} />
                                        </Td>
                                        {shows('city') && (
                                            <Td className="text-muted-foreground">
                                                {[organization.city, organization.country].filter(Boolean).join(', ') ||
                                                    '-'}
                                            </Td>
                                        )}
                                        {shows('contact') && (
                                            <Td className="figure text-xs text-muted-foreground">
                                                {organization.email ? (
                                                    organization.email
                                                ) : organization.phone ? (
                                                    <span className="inline-flex items-center gap-1.5">
                                                        {organization.phone}
                                                        <PhoneLinks phone={organization.phone} />
                                                    </span>
                                                ) : (
                                                    '-'
                                                )}
                                            </Td>
                                        )}
                                        {shows('owner') && (
                                            <Td>
                                                <InlineSelect
                                                    label={`Owner of ${organization.name}`}
                                                    value={organization.owner_id}
                                                    choices={members}
                                                    onChange={(owner_id) =>
                                                        router.post(
                                                            '/bulk',
                                                            {
                                                                entity: 'organization',
                                                                action: 'owner',
                                                                ids: [organization.id],
                                                                owner_id,
                                                            },
                                                            { preserveScroll: true },
                                                        )
                                                    }
                                                >
                                                    {organization.owner?.name ?? '-'}
                                                </InlineSelect>
                                            </Td>
                                        )}
                                        {shows('score') && (
                                            <Td align="right">
                                                <ScoreBadge
                                                    score={organization.score}
                                                    reasons={organization.score_reasons}
                                                />
                                            </Td>
                                        )}
                                        {shows('updated') && (
                                            <Td align="right" className="figure text-xs text-muted-foreground">
                                                {ago(organization.updated_at)}
                                            </Td>
                                        )}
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
                                                    ...phoneActions(organization.phone),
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
