import { Ban, Banknote, Check, ExternalLink } from 'lucide-react';
import { Link, router } from '@inertiajs/react';
import { ActionsTd, ActionsTh, Badge, Empty, Panel, RowActions, Table, Td, Th } from '@/components/ui';
import { date, money, percent } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Commission } from '@/types';

export function CommissionLedger({ commissions, showPartner }: { commissions: Commission[]; showPartner?: boolean }) {
    const tenant = useTenant();
    const canManage = tenant.role !== 'member';

    const transition = (commission: Commission, status: Commission['status']) =>
        router.put(`/commissions/${commission.id}`, { status }, { preserveScroll: true });

    return (
        <Panel title="Commission ledger" flush>
            {commissions.length === 0 ? (
                <Empty title="Nothing accrued yet">
                    Commission accrues automatically when one of their deals is won.
                </Empty>
            ) : (
                <Table>
                    <thead>
                        <tr>
                            <Th>Deal</Th>
                            {showPartner && <Th>Partner</Th>}
                            <Th>Status</Th>
                            <Th align="right">Rate</Th>
                            <Th align="right">Amount</Th>
                            <ActionsTh />
                        </tr>
                    </thead>
                    <tbody>
                        {commissions.map((commission) => (
                            <tr key={commission.id}>
                                <Td>
                                    {commission.deal ? (
                                        <Link href={`/deals/${commission.deal.id}`} className="hover:text-primary">
                                            {commission.deal.title}
                                        </Link>
                                    ) : (
                                        '-'
                                    )}
                                    <span className="figure block text-[11px] text-muted-foreground">
                                        {date(commission.paid_at ?? commission.created_at, tenant.timezone)}
                                        {commission.reference && ` - ref ${commission.reference}`}
                                    </span>
                                </Td>
                                {showPartner && (
                                    <Td>
                                        {commission.partner && (
                                            <Link
                                                href={`/partners/${commission.partner.id}`}
                                                className="hover:text-primary"
                                            >
                                                {commission.partner.name}
                                            </Link>
                                        )}
                                    </Td>
                                )}
                                <Td>
                                    <Badge
                                        tone={
                                            commission.status === 'paid'
                                                ? 'success'
                                                : commission.status === 'void'
                                                  ? 'neutral'
                                                  : commission.status === 'approved'
                                                    ? 'primary'
                                                    : 'warning'
                                        }
                                    >
                                        {commission.status}
                                    </Badge>
                                </Td>
                                <Td align="right" className="figure text-muted-foreground">
                                    {percent(commission.rate_bps)}
                                </Td>
                                <Td align="right" className="figure">
                                    {money(commission.amount_minor, commission.currency)}
                                </Td>
                                <ActionsTd>
                                    <RowActions
                                        label="Commission actions"
                                        actions={[
                                            commission.deal && {
                                                label: 'Open deal',
                                                icon: ExternalLink,
                                                href: `/deals/${commission.deal.id}`,
                                            },
                                            canManage &&
                                                commission.status === 'accrued' && {
                                                    label: 'Approve',
                                                    icon: Check,
                                                    onSelect: () => transition(commission, 'approved'),
                                                },
                                            canManage &&
                                                (commission.status === 'accrued' ||
                                                    commission.status === 'approved') && {
                                                    label: 'Mark paid',
                                                    icon: Banknote,
                                                    onSelect: () => transition(commission, 'paid'),
                                                    confirm: {
                                                        title: `Mark ${money(commission.amount_minor, commission.currency)} paid?`,
                                                        description: 'The partner is emailed that it was paid.',
                                                    },
                                                },
                                            canManage &&
                                                (commission.status === 'accrued' ||
                                                    commission.status === 'approved') && {
                                                    label: 'Void',
                                                    icon: Ban,
                                                    destructive: true,
                                                    onSelect: () => transition(commission, 'void'),
                                                    confirm: {
                                                        title: 'Void this commission?',
                                                        description: 'It will not be paid. This cannot be undone.',
                                                        confirmLabel: 'Void',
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
        </Panel>
    );
}
