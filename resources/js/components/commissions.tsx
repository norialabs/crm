import { Ban, Banknote, Check } from 'lucide-react';
import { Link, router } from '@inertiajs/react';
import { Badge, Button, ConfirmButton, Empty, Panel, Table, Td, Th } from '@/components/ui';
import { date, money, percent } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Commission } from '@/types';

export function CommissionLedger({ commissions, showPartner }: { commissions: Commission[]; showPartner?: boolean }) {
    const tenant = useTenant();
    const canManage = tenant.role !== 'member';

    const transition = (commission: Commission, status: Commission['status']) =>
        router.put(tenant.path(`/commissions/${commission.id}`), { status }, { preserveScroll: true });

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
                            <Th />
                        </tr>
                    </thead>
                    <tbody>
                        {commissions.map((commission) => (
                            <tr key={commission.id}>
                                <Td>
                                    {commission.deal ? (
                                        <Link
                                            href={tenant.path(`/deals/${commission.deal.id}`)}
                                            className="hover:text-primary"
                                        >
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
                                                href={tenant.path(`/partners/${commission.partner.id}`)}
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
                                <Td align="right">
                                    {canManage &&
                                        (commission.status === 'accrued' || commission.status === 'approved') && (
                                            <div className="flex justify-end gap-1">
                                                {commission.status === 'accrued' && (
                                                    <Button
                                                        size="sm"
                                                        icon={<Check />}
                                                        onClick={() => transition(commission, 'approved')}
                                                    >
                                                        Approve
                                                    </Button>
                                                )}
                                                <Button
                                                    size="sm"
                                                    tone="primary"
                                                    icon={<Banknote />}
                                                    onClick={() => transition(commission, 'paid')}
                                                >
                                                    Paid
                                                </Button>
                                                <ConfirmButton
                                                    icon={<Ban />}
                                                    onConfirm={() => transition(commission, 'void')}
                                                >
                                                    Void
                                                </ConfirmButton>
                                            </div>
                                        )}
                                </Td>
                            </tr>
                        ))}
                    </tbody>
                </Table>
            )}
        </Panel>
    );
}
