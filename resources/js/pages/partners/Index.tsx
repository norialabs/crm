import { Head, Link, router } from '@inertiajs/react';
import { ExternalLink, Mail, Pencil, Plus, Search, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { PartnerForm, partnerStatuses, partnerTone } from '@/components/forms';
import { BulkBar, ListTools, SelectBox, TagChips, useSelection } from '@/components/records';
import { ExportMenu, ImportButton } from '@/components/transfer';
import {
    ActionsTd,
    ActionsTh,
    Badge,
    Button,
    Dialog,
    Empty,
    Input,
    PageHeader,
    RowActions,
    Select,
    Table,
    Td,
    Th,
} from '@/components/ui';
import { money, percent, plural } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Choice, ListExtras, Partner, PartnerFigures, PartnerStatus } from '@/types';

interface Props {
    partners: Array<Partner & { figures: PartnerFigures }>;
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
    const selection = useSelection(partners.map((partner) => partner.id));
    const [creating, setCreating] = useState(false);
    const [editing, setEditing] = useState<Partner | null>(null);
    const [q, setQ] = useState(filters.q ?? '');

    const navigate = (changes: Partial<Props['filters']>) => {
        const next = { ...filters, ...changes };
        const query = Object.fromEntries(Object.entries(next).filter(([, value]) => value));
        router.get('/partners', query, { preserveState: true, replace: true });
    };

    useEffect(() => {
        if (q === (filters.q ?? '')) return;
        const timer = setTimeout(() => navigate({ q: q || null }), 300);
        return () => clearTimeout(timer);
    });

    return (
        <>
            <Head title="Partners" />
            <PageHeader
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
                <div className="flex flex-wrap gap-2">
                    <div className="relative w-64">
                        <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
                        <Input
                            className="pl-9"
                            placeholder="Name or city"
                            value={q}
                            onChange={(event) => setQ(event.target.value)}
                        />
                    </div>
                    <div className="w-40">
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
                    </div>
                    <ListTools entity="partner" extras={extras} filters={filters} onChange={navigate} />
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    {partners.length === 0 ? (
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
                                    <Th>Partner</Th>
                                    <Th>Status</Th>
                                    <Th align="right">Rate</Th>
                                    <Th align="right">Open</Th>
                                    <Th align="right">Won</Th>
                                    <Th align="right">Owed</Th>
                                    <Th>Manager</Th>
                                    <ActionsTh />
                                </tr>
                            </thead>
                            <tbody>
                                {partners.map((partner) => (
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
                                        <Td>
                                            <Badge tone={partnerTone(partner.status)}>{partner.status}</Badge>
                                        </Td>
                                        <Td align="right" className="figure">
                                            {percent(partner.commission_bps)}
                                        </Td>
                                        <Td align="right" className="figure">
                                            {money(partner.figures.open_value_minor, tenant.currency, {
                                                compact: true,
                                            })}
                                            <span className="block text-[11px] text-muted-foreground">
                                                {plural(partner.figures.open_deals, 'deal')}
                                            </span>
                                        </Td>
                                        <Td align="right" className="figure text-success">
                                            {money(partner.figures.won_value_minor, tenant.currency, { compact: true })}
                                            <span className="block text-[11px] text-muted-foreground">
                                                {plural(partner.figures.won_deals, 'deal')}
                                            </span>
                                        </Td>
                                        <Td align="right" className="figure">
                                            {partner.figures.unpaid_commission_minor > 0 ? (
                                                <span className="text-warning">
                                                    {money(partner.figures.unpaid_commission_minor, tenant.currency)}
                                                </span>
                                            ) : (
                                                <span className="text-muted-foreground">-</span>
                                            )}
                                        </Td>
                                        <Td>{partner.owner?.name ?? '-'}</Td>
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
                </div>
                <BulkBar
                    entity="partner"
                    selected={selection.selected}
                    onDone={selection.clear}
                    members={members}
                    tags={extras.tags}
                />
            </div>
            <Dialog open={editing !== null} onClose={() => setEditing(null)} title="Edit partner" side>
                {editing && <PartnerForm members={members} partner={editing} onDone={() => setEditing(null)} />}
            </Dialog>
            <Dialog open={creating} onClose={() => setCreating(false)} title="New partner" side>
                {creating && <PartnerForm members={members} onDone={() => setCreating(false)} />}
            </Dialog>
        </>
    );
}
