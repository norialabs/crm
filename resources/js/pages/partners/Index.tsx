import { Head, Link, router } from '@inertiajs/react';
import { ExternalLink, Mail, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { PartnerForm, partnerStatuses, partnerTone } from '@/components/forms';
import { BulkBar, ListTools, SelectBox, TagChips, useSelection } from '@/components/records';
import { ExportMenu, ImportButton } from '@/components/transfer';
import {
    ActionsTd,
    ActionsTh,
    Badge,
    Button,
    ClearFilters,
    Dialog,
    Empty,
    Field,
    PageHeader,
    Pagination,
    RowActions,
    SearchInput,
    Select,
    SortTh,
    Table,
    Td,
    Th,
    useListQuery,
} from '@/components/ui';
import { money, percent, plural } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Choice, ListExtras, Paginated, Partner, PartnerFigures, PartnerStatus } from '@/types';

interface Props {
    partners: Paginated<Partner & { figures: PartnerFigures }>;
    members: Choice[];
    filters: {
        q: string | null;
        status: PartnerStatus | null;
        tag: string | null;
        field: string | null;
        value: string | null;
    };
    extras: ListExtras;
}

export default function PartnersIndex({ partners, members, filters, extras }: Props) {
    const tenant = useTenant();
    const selection = useSelection(partners.data.map((partner) => partner.id));
    const [creating, setCreating] = useState(false);
    const [editing, setEditing] = useState<Partner | null>(null);
    const { visit } = useListQuery();
    const navigate = (changes: Partial<Props['filters']>) => visit(changes, { replace: true });
    const chips = filters.status
        ? [
              {
                  key: 'status',
                  label: `Status: ${filters.status[0]?.toUpperCase()}${filters.status.slice(1)}`,
                  onClear: () => navigate({ status: null }),
              },
          ]
        : [];

    return (
        <>
            <Head title="Partners" />
            <PageHeader
                collapsible
                eyebrow="Sales network"
                title="Partners"
                actions={
                    <>
                        <ImportButton kind="partners" />
                        <ExportMenu list="partners" />
                        <Button tone="primary" icon={<Plus />} onClick={() => setCreating(true)}>
                            New partner
                        </Button>
                    </>
                }
            >
                <div className="flex flex-wrap items-center gap-2">
                    <SearchInput placeholder="Search partners" />
                    <ListTools
                        entity="partner"
                        extras={extras}
                        filters={filters}
                        onChange={navigate}
                        chips={chips}
                        extraCount={chips.length}
                    >
                        <Field label="Status">
                            <Select
                                value={filters.status ?? ''}
                                onChange={(event) =>
                                    navigate({ status: (event.target.value || null) as PartnerStatus | null })
                                }
                            >
                                <option value="">Any status</option>
                                {partnerStatuses.map((status) => (
                                    <option key={status} value={status}>
                                        {status[0]?.toUpperCase() + status.slice(1)}
                                    </option>
                                ))}
                            </Select>
                        </Field>
                    </ListTools>
                    <ClearFilters keys={['q', 'status', 'tag', 'field', 'value']} />
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    {partners.data.length === 0 ? (
                        <Empty
                            title={
                                filters.q || filters.status || filters.tag || filters.field
                                    ? 'No partners match'
                                    : 'No partners yet'
                            }
                        >
                            Agents, resellers and referrers who bring you business. Track what they bring in and what
                            you owe them.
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
                                    <SortTh column="name">Partner</SortTh>
                                    <SortTh column="status">Status</SortTh>
                                    <SortTh column="rate" align="right" first="desc">
                                        Rate
                                    </SortTh>
                                    <SortTh column="open" align="right" first="desc">
                                        Open
                                    </SortTh>
                                    <SortTh column="won" align="right" first="desc">
                                        Won
                                    </SortTh>
                                    <SortTh column="owed" align="right" first="desc">
                                        Owed
                                    </SortTh>
                                    <SortTh column="manager">Manager</SortTh>
                                    <ActionsTh />
                                </tr>
                            </thead>
                            <tbody>
                                {partners.data.map((partner) => (
                                    <tr key={partner.id} className="hover:bg-accent/60">
                                        <Td className="w-10">
                                            <SelectBox
                                                label={`Select ${partner.name}`}
                                                checked={selection.isSelected(partner.id)}
                                                onChange={() => selection.toggle(partner.id)}
                                            />
                                        </Td>
                                        <Td>
                                            <Link
                                                href={`/partners/${partner.id}`}
                                                className="font-medium hover:text-primary"
                                            >
                                                {partner.name}
                                            </Link>
                                            <span className="block text-xs text-muted-foreground">
                                                {[partner.city, partner.country].filter(Boolean).join(', ') || '-'}
                                            </span>
                                            <TagChips tags={extras.row_tags[partner.id]} />
                                        </Td>
                                        <Td label="Status">
                                            <Badge tone={partnerTone(partner.status)}>{partner.status}</Badge>
                                        </Td>
                                        <Td label="Rate" align="right" className="figure">
                                            {percent(partner.commission_bps)}
                                        </Td>
                                        <Td label="Open" align="right" className="figure">
                                            {money(partner.figures.open_value_minor, tenant.currency, {
                                                compact: true,
                                            })}
                                            <span className="block text-[11px] text-muted-foreground">
                                                {plural(partner.figures.open_deals, 'deal')}
                                            </span>
                                        </Td>
                                        <Td label="Won" align="right" className="figure text-success">
                                            {money(partner.figures.won_value_minor, tenant.currency, { compact: true })}
                                            <span className="block text-[11px] text-muted-foreground">
                                                {plural(partner.figures.won_deals, 'deal')}
                                            </span>
                                        </Td>
                                        <Td
                                            label="Owed"
                                            align="right"
                                            className="figure"
                                            empty={partner.figures.unpaid_commission_minor <= 0}
                                        >
                                            {partner.figures.unpaid_commission_minor > 0 ? (
                                                <span className="text-warning">
                                                    {money(partner.figures.unpaid_commission_minor, tenant.currency)}
                                                </span>
                                            ) : (
                                                <span className="text-muted-foreground">-</span>
                                            )}
                                        </Td>
                                        <Td label="Manager" empty={!partner.owner}>
                                            {partner.owner?.name ?? '-'}
                                        </Td>
                                        <ActionsTd>
                                            <RowActions
                                                label={`Actions for ${partner.name}`}
                                                actions={[
                                                    {
                                                        label: 'Open',
                                                        icon: ExternalLink,
                                                        href: `/partners/${partner.id}`,
                                                    },
                                                    {
                                                        label: 'Edit',
                                                        icon: Pencil,
                                                        onSelect: () => setEditing(partner),
                                                    },
                                                    partner.email && {
                                                        label: 'Email',
                                                        icon: Mail,
                                                        href: `mailto:${partner.email}`,
                                                        external: true,
                                                    },
                                                    {
                                                        label: 'Delete',
                                                        icon: Trash2,
                                                        destructive: true,
                                                        onSelect: () =>
                                                            router.delete(`/partners/${partner.id}`, {
                                                                preserveScroll: true,
                                                            }),
                                                        confirm: {
                                                            title: `Delete ${partner.name}?`,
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
                    <Pagination page={partners} />
                </div>
                <BulkBar
                    entity="partner"
                    selected={selection.selected}
                    onDone={selection.clear}
                    members={members}
                    tags={extras.tags}
                />
            </div>
            <Dialog open={editing !== null} onClose={() => setEditing(null)} title="Edit partner">
                {editing && <PartnerForm members={members} partner={editing} onDone={() => setEditing(null)} />}
            </Dialog>
            <Dialog open={creating} onClose={() => setCreating(false)} title="New partner">
                {creating && <PartnerForm members={members} onDone={() => setCreating(false)} />}
            </Dialog>
        </>
    );
}
