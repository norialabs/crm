import { Head, Link, router } from '@inertiajs/react';
import { Copy, ExternalLink, Globe, Mail, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { CompanyForm } from '@/components/forms';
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
    Field,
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
import type { Choice, ListExtras, Company, Paginated } from '@/types';
import { useOpenOnNew } from '@/layouts';
import { phoneActions, PhoneLinks } from '@/components/messages';

interface Props {
    companies: Paginated<Company>;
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

export default function CompaniesIndex({ companies, members, filters, extras }: Props) {
    const selection = useSelection(companies.data.map((company) => company.id));
    const [creating, setCreating] = useState(false);
    const [editing, setEditing] = useState<Company | null>(null);
    useOpenOnNew(() => setCreating(true));
    const { visit } = useListQuery();
    const picker = useColumns('companies', [
        { key: 'city', label: 'Location' },
        { key: 'contact', label: 'Contact' },
        { key: 'owner', label: 'Owner' },
        { key: 'score', label: 'Score' },
        { key: 'updated', label: 'Updated' },
    ]);
    const shows = picker.shows;
    const navigate = (changes: Partial<Props['filters']>) => visit(changes, { replace: true });
    const ownerLabel = members.find((member) => member.id === filters.owner)?.label;
    const chips = [
        ...(ownerLabel
            ? [{ key: 'owner', label: `Owner: ${ownerLabel}`, onClear: () => navigate({ owner: null }) }]
            : []),
        ...(filters.hot ? [{ key: 'hot', label: 'Score 60+', onClear: () => navigate({ hot: false }) }] : []),
        ...(filters.no_deal
            ? [{ key: 'no_deal', label: 'No deal yet', onClear: () => navigate({ no_deal: false }) }]
            : []),
    ];

    return (
        <>
            <Head title="Companies" />
            <PageHeader
                collapsible
                eyebrow="Accounts"
                title="Companies"
                actions={
                    <>
                        <ButtonLink tone="ghost" icon={<Copy />} href={'/duplicates?entity=company'}>
                            Duplicates
                        </ButtonLink>
                        <ImportButton kind="companies" />
                        <ExportMenu list="companies" />
                        <Button tone="primary" icon={<Plus />} onClick={() => setCreating(true)}>
                            New company
                        </Button>
                    </>
                }
            >
                <div className="flex flex-wrap items-center gap-2">
                    <SearchInput placeholder="Search companies" />
                    <ListTools
                        entity="company"
                        extras={extras}
                        filters={filters}
                        onChange={navigate}
                        chips={chips}
                        extraCount={chips.length}
                    >
                        <Field label="Owner">
                            <Combobox
                                choices={members}
                                value={filters.owner}
                                placeholder="Any owner"
                                onChange={(owner) => navigate({ owner })}
                            />
                        </Field>
                        <div className="flex flex-wrap gap-2">
                            <HotToggle hot={!!filters.hot} onChange={(hot) => navigate({ hot: hot ?? undefined })} />
                            <Button
                                tone={filters.no_deal ? 'primary' : 'secondary'}
                                aria-pressed={!!filters.no_deal}
                                onClick={() => navigate({ no_deal: filters.no_deal ? undefined : true })}
                            >
                                No deal yet
                            </Button>
                        </div>
                    </ListTools>
                    <ClearFilters keys={['q', 'owner', 'tag', 'field', 'value', 'hot', 'no_deal']} />
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    <div className="flex items-center justify-between gap-2 border-b px-4 py-1.5">
                        <span className="figure text-xs text-muted-foreground">
                            {count(companies.total)} {companies.total === 1 ? 'company' : 'companies'}
                        </span>
                        <ColumnsMenu picker={picker} />
                    </div>
                    {companies.data.length === 0 ? (
                        <Empty
                            title={
                                filters.q ||
                                filters.owner ||
                                filters.tag ||
                                filters.field ||
                                filters.hot ||
                                filters.no_deal
                                    ? 'No companies match'
                                    : 'No companies yet'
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
                                {companies.data.map((company) => (
                                    <tr key={company.id} className="hover:bg-accent/60">
                                        <Td className="w-10">
                                            <SelectBox
                                                label={`Select ${company.name}`}
                                                checked={selection.isSelected(company.id)}
                                                onChange={() => selection.toggle(company.id)}
                                            />
                                        </Td>
                                        <Td className="min-w-56">
                                            <Link
                                                href={`/companies/${company.id}`}
                                                className="font-medium hover:text-primary"
                                            >
                                                {company.name}
                                            </Link>
                                            <TagChips tags={extras.row_tags[company.id]} />
                                        </Td>
                                        {shows('city') && (
                                            <Td
                                                label="Location"
                                                className="text-muted-foreground"
                                                empty={!company.city && !company.country}
                                            >
                                                {[company.city, company.country].filter(Boolean).join(', ') || '-'}
                                            </Td>
                                        )}
                                        {shows('contact') && (
                                            <Td
                                                label="Contact"
                                                className="figure text-xs text-muted-foreground"
                                                empty={!company.email && !company.phone}
                                            >
                                                {company.email ? (
                                                    company.email
                                                ) : company.phone ? (
                                                    <span className="inline-flex items-center gap-1.5">
                                                        {company.phone}
                                                        <PhoneLinks
                                                            phone={company.phone}
                                                            target={{
                                                                entity: 'company',
                                                                id: company.id,
                                                                name: company.name,
                                                            }}
                                                        />
                                                    </span>
                                                ) : (
                                                    '-'
                                                )}
                                            </Td>
                                        )}
                                        {shows('owner') && (
                                            <Td label="Owner">
                                                <InlineSelect
                                                    label={`Owner of ${company.name}`}
                                                    value={company.owner_id}
                                                    choices={members}
                                                    onChange={(owner_id) =>
                                                        router.post(
                                                            '/bulk',
                                                            {
                                                                entity: 'company',
                                                                action: 'owner',
                                                                ids: [company.id],
                                                                owner_id,
                                                            },
                                                            { preserveScroll: true },
                                                        )
                                                    }
                                                >
                                                    {company.owner?.name ?? '-'}
                                                </InlineSelect>
                                            </Td>
                                        )}
                                        {shows('score') && (
                                            <Td
                                                label="Score"
                                                align="right"
                                                empty={company.score === null || company.score === undefined}
                                            >
                                                <ScoreBadge score={company.score} reasons={company.score_reasons} />
                                            </Td>
                                        )}
                                        {shows('updated') && (
                                            <Td
                                                label="Updated"
                                                align="right"
                                                className="figure text-xs text-muted-foreground"
                                            >
                                                {ago(company.updated_at)}
                                            </Td>
                                        )}
                                        <ActionsTd>
                                            <RowActions
                                                label={`Actions for ${company.name}`}
                                                actions={[
                                                    {
                                                        label: 'Open',
                                                        icon: ExternalLink,
                                                        href: `/companies/${company.id}`,
                                                    },
                                                    {
                                                        label: 'Edit',
                                                        icon: Pencil,
                                                        onSelect: () => setEditing(company),
                                                    },
                                                    company.website && {
                                                        label: 'Visit website',
                                                        icon: Globe,
                                                        href: company.website.startsWith('http')
                                                            ? company.website
                                                            : `https://${company.website}`,
                                                        external: true,
                                                    },
                                                    company.email && {
                                                        label: 'Email',
                                                        icon: Mail,
                                                        href: `mailto:${company.email}`,
                                                        external: true,
                                                    },
                                                    ...phoneActions(company.phone, {
                                                        entity: 'company',
                                                        id: company.id,
                                                        name: company.name,
                                                    }),
                                                    {
                                                        label: 'Delete',
                                                        icon: Trash2,
                                                        destructive: true,
                                                        onSelect: () =>
                                                            router.delete(`/companies/${company.id}`, {
                                                                preserveScroll: true,
                                                            }),
                                                        confirm: {
                                                            title: `Delete ${company.name}?`,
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
                    <Pagination page={companies} />
                </div>
                <BulkBar
                    entity="company"
                    selected={selection.selected}
                    onDone={selection.clear}
                    members={members}
                    tags={extras.tags}
                />
            </div>
            <Dialog open={editing !== null} onClose={() => setEditing(null)} title="Edit company">
                {editing && <CompanyForm members={members} company={editing} onDone={() => setEditing(null)} />}
            </Dialog>
            <Dialog open={creating} onClose={() => setCreating(false)} title="New company">
                <CompanyForm members={members} onDone={() => setCreating(false)} />
            </Dialog>
        </>
    );
}
