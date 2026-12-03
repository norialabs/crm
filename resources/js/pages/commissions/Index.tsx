import { Head, router } from '@inertiajs/react';
import { CommissionLedger } from '@/components/commissions';
import { ExportMenu } from '@/components/transfer';
import { Combobox, PageHeader, Readout, ReadoutGrid, Segmented } from '@/components/ui';
import { money } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Choice, Commission, CommissionStatus } from '@/types';

interface Props {
    commissions: Commission[];
    totals: { accrued_minor: number; approved_minor: number; paid_minor: number };
    partners: Choice[];
    filters: { status: CommissionStatus | null; partner: string | null };
}

export default function CommissionsIndex({ commissions, totals, partners, filters }: Props) {
    const tenant = useTenant();

    const navigate = (changes: Partial<Props['filters']>) => {
        const next = { ...filters, ...changes };
        const query = Object.fromEntries(Object.entries(next).filter(([, value]) => value));
        router.get(tenant.path('/commissions'), query, { preserveState: true, replace: true });
    };

    return (
        <>
            <Head title="Commissions" />
            <PageHeader eyebrow="Resellers" title="Commissions" actions={<ExportMenu list="commissions" />}>
                <div className="flex flex-wrap gap-2">
                    <Segmented<'all' | CommissionStatus>
                        value={filters.status ?? 'all'}
                        onChange={(status) => navigate({ status: status === 'all' ? null : status })}
                        options={[
                            { value: 'all', label: 'All' },
                            { value: 'accrued', label: 'Accrued' },
                            { value: 'approved', label: 'Approved' },
                            { value: 'paid', label: 'Paid' },
                            { value: 'void', label: 'Void' },
                        ]}
                    />
                    <div className="w-56">
                        <Combobox
                            choices={partners}
                            value={filters.partner}
                            placeholder="Every partner"
                            onChange={(partner) => navigate({ partner })}
                        />
                    </div>
                </div>
            </PageHeader>
            <div className="space-y-4 p-4 sm:p-6">
                <ReadoutGrid columns={3}>
                    <Readout
                        label="Accrued"
                        value={money(totals.accrued_minor, tenant.currency)}
                        detail="Earned on won deals, not yet approved"
                        tone={totals.accrued_minor > 0 ? 'warning' : undefined}
                    />
                    <Readout
                        label="Approved"
                        value={money(totals.approved_minor, tenant.currency)}
                        detail="Ready to pay"
                    />
                    <Readout label="Paid" value={money(totals.paid_minor, tenant.currency)} tone="success" />
                </ReadoutGrid>
                <CommissionLedger commissions={commissions} showPartner />
            </div>
        </>
    );
}
