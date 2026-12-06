import { Head, Link, router } from '@inertiajs/react';
import { ChevronLeft, ChevronRight, ExternalLink, KanbanSquare, ListChecks, ThumbsDown, Trophy } from 'lucide-react';
import { useState } from 'react';
import {
    ActionsTd,
    ActionsTh,
    Button,
    Empty,
    Input,
    PageHeader,
    Panel,
    Readout,
    ReadoutGrid,
    RowActions,
    Segmented,
    Select,
    Table,
    Td,
    Th,
    cx,
} from '@/components/ui';
import { currencySymbol, date, money, toMajor } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { ForecastCategory } from '@/types';

interface Row {
    user_id: string;
    name: string;
    quota_minor: number;
    month_quota_minor: number;
    won_minor: number;
    commit_minor: number;
    best_case_minor: number;
    pipeline_minor: number;
    weighted_minor: number;
    predicted_minor: number;
}

interface Line {
    id: string;
    title: string;
    owner_id: string;
    value_minor: number;
    currency: string;
    expected_close_on: string | null;
    stage: string;
    probability: number;
    category: ForecastCategory;
    chosen: boolean;
    predicted: number;
    predicted_why: string;
}

interface Props {
    period: { start: string; end: string; month: string; span: 'month' | 'quarter'; label: string };
    rows: Row[];
    deals: Line[];
    categories: ForecastCategory[];
    can_manage: boolean;
}

const labels: Record<ForecastCategory, string> = {
    commit: 'Commit',
    best_case: 'Best case',
    pipeline: 'Pipeline',
    omitted: 'Omitted',
};

function shift(month: string, by: number): string {
    const [year, number] = month.split('-').map(Number) as [number, number];
    const moved = new Date(Date.UTC(year, number - 1 + by, 1));
    return `${moved.getUTCFullYear()}-${String(moved.getUTCMonth() + 1).padStart(2, '0')}`;
}

export default function Forecast({ period, rows, deals, categories, can_manage }: Props) {
    const tenant = useTenant();
    const currency = tenant.currency;
    const go = (month: string, span = period.span) =>
        router.get('/forecast', { month, span }, { preserveScroll: true });
    const total = (key: keyof Row) => rows.reduce((sum, row) => sum + (row[key] as number), 0);
    const quota = total('quota_minor');
    const won = total('won_minor');
    const commit = total('commit_minor');
    const names = new Map(rows.map((row) => [row.user_id, row.name]));
    const step = period.span === 'quarter' ? 3 : 1;

    return (
        <>
            <Head title="Forecast" />
            <PageHeader
                eyebrow="Sales"
                title="Forecast"
                actions={
                    <div className="flex flex-wrap items-center gap-2">
                        <Segmented
                            value={period.span}
                            onChange={(span) => go(period.month, span)}
                            options={[
                                { value: 'month', label: 'Month' },
                                { value: 'quarter', label: 'Quarter' },
                            ]}
                        />
                        <Button tone="ghost" aria-label="Earlier" onClick={() => go(shift(period.month, -step))}>
                            <ChevronLeft className="size-4" />
                        </Button>
                        <span className="w-28 text-center text-sm font-medium sm:w-32">{period.label}</span>
                        <Button tone="ghost" aria-label="Later" onClick={() => go(shift(period.month, step))}>
                            <ChevronRight className="size-4" />
                        </Button>
                    </div>
                }
            />
            <div className="space-y-4 p-4 sm:p-6">
                <ReadoutGrid columns={6}>
                    <Readout label="Quota" value={money(quota, currency, { compact: true })} />
                    <Readout
                        label="Won"
                        value={money(won, currency, { compact: true })}
                        tone="success"
                        detail={quota ? `${Math.round((won / quota) * 100)}% of quota` : undefined}
                    />
                    <Readout
                        label="Won + commit"
                        value={money(won + commit, currency, { compact: true })}
                        detail={quota ? `${Math.round(((won + commit) / quota) * 100)}% of quota` : undefined}
                    />
                    <Readout
                        label="Best case"
                        value={money(won + commit + total('best_case_minor'), currency, { compact: true })}
                    />
                    <Readout
                        label="Weighted open"
                        value={money(total('weighted_minor'), currency, { compact: true })}
                        detail="By stage probability"
                    />
                    <Readout
                        label="Predicted open"
                        value={money(total('predicted_minor'), currency, { compact: true })}
                        detail="From past results"
                    />
                </ReadoutGrid>

                <Panel title="By person" flush note={`${date(period.start)} to ${date(period.end)}`}>
                    <Table nowrap stack>
                        <thead>
                            <tr>
                                <Th>Person</Th>
                                <Th align="right">Quota</Th>
                                <Th align="right">Won</Th>
                                <Th align="right">Attainment</Th>
                                <Th align="right">Commit</Th>
                                <Th align="right">Best case</Th>
                                <Th align="right">Pipeline</Th>
                                <Th align="right">Gap to quota</Th>
                                <ActionsTh />
                            </tr>
                        </thead>
                        <tbody>
                            {rows.map((row) => {
                                const attainment = row.quota_minor
                                    ? Math.round((row.won_minor / row.quota_minor) * 100)
                                    : null;
                                const gap = Math.max(row.quota_minor - row.won_minor - row.commit_minor, 0);
                                return (
                                    <tr key={row.user_id}>
                                        <Td>{row.name}</Td>
                                        <Td label="Quota" align="right">
                                            {can_manage && period.span === 'month' ? (
                                                <QuotaInput row={row} month={period.month} currency={currency} />
                                            ) : (
                                                <span className="figure">
                                                    {row.quota_minor ? money(row.quota_minor, currency) : '-'}
                                                </span>
                                            )}
                                        </Td>
                                        <Td label="Won" align="right" className="figure text-success">
                                            {money(row.won_minor, currency)}
                                        </Td>
                                        <Td label="Attainment" align="right" className="figure">
                                            {attainment === null ? (
                                                '-'
                                            ) : (
                                                <span
                                                    className={cx(
                                                        attainment >= 100
                                                            ? 'text-success'
                                                            : attainment < 50
                                                              ? 'text-warning'
                                                              : '',
                                                    )}
                                                >
                                                    {attainment}%
                                                </span>
                                            )}
                                        </Td>
                                        <Td label="Commit" align="right" className="figure">
                                            {money(row.commit_minor, currency)}
                                        </Td>
                                        <Td label="Best case" align="right" className="figure">
                                            {money(row.best_case_minor, currency)}
                                        </Td>
                                        <Td label="Pipeline" align="right" className="figure text-muted-foreground">
                                            {money(row.pipeline_minor, currency)}
                                        </Td>
                                        <Td label="Gap" align="right" className="figure">
                                            {row.quota_minor ? money(gap, currency) : '-'}
                                        </Td>
                                        <ActionsTd>
                                            <RowActions
                                                label={`Actions for ${row.name}`}
                                                actions={[
                                                    {
                                                        label: 'View their open deals',
                                                        icon: KanbanSquare,
                                                        href: `/deals?view=list&status=open&owner=${row.user_id}`,
                                                    },
                                                    {
                                                        label: 'View their tasks',
                                                        icon: ListChecks,
                                                        href: `/tasks?whose=everyone&assignee=${row.user_id}`,
                                                    },
                                                ]}
                                            />
                                        </ActionsTd>
                                    </tr>
                                );
                            })}
                        </tbody>
                    </Table>
                </Panel>

                <Panel
                    title="Open deals closing in this period"
                    flush
                    note="Change a deal's category to move it in the forecast"
                >
                    {deals.length === 0 ? (
                        <Empty title="No open deals expected to close in this period" />
                    ) : (
                        <Table nowrap stack>
                            <thead>
                                <tr>
                                    <Th>Deal</Th>
                                    <Th>Owner</Th>
                                    <Th>Stage</Th>
                                    <Th>Expected close</Th>
                                    <Th align="right">Value</Th>
                                    <Th align="right">Predicted</Th>
                                    <Th>Category</Th>
                                    <ActionsTh />
                                </tr>
                            </thead>
                            <tbody>
                                {deals.map((deal) => (
                                    <tr key={deal.id}>
                                        <Td>
                                            <Link href={`/deals/${deal.id}`} className="font-medium hover:text-primary">
                                                {deal.title}
                                            </Link>
                                        </Td>
                                        <Td label="Owner">{names.get(deal.owner_id) ?? '-'}</Td>
                                        <Td label="Stage" className="text-muted-foreground">
                                            {deal.stage} <span className="figure text-xs">{deal.probability}%</span>
                                        </Td>
                                        <Td label="Close" className="figure text-xs">
                                            {date(deal.expected_close_on)}
                                        </Td>
                                        <Td label="Value" align="right" className="figure">
                                            {money(deal.value_minor, deal.currency)}
                                        </Td>
                                        <Td label="Predicted" align="right" className="figure">
                                            <span
                                                title={deal.predicted_why}
                                                className={cx(
                                                    deal.predicted < deal.probability - 15 && 'text-destructive',
                                                    deal.predicted > deal.probability + 15 && 'text-success',
                                                )}
                                            >
                                                {deal.predicted}%
                                            </span>
                                            {deal.predicted_why && (
                                                <span className="block max-w-44 truncate text-[11px] font-sans text-muted-foreground sm:hidden">
                                                    {deal.predicted_why}
                                                </span>
                                            )}
                                        </Td>
                                        <Td label="Category">
                                            <div className="w-44">
                                                <Select
                                                    dense
                                                    className="text-xs"
                                                    value={deal.chosen ? deal.category : ''}
                                                    onChange={(event) =>
                                                        router.put(
                                                            `/deals/${deal.id}/forecast`,
                                                            { category: event.target.value || null },
                                                            { preserveScroll: true },
                                                        )
                                                    }
                                                >
                                                    <option value="">Auto: {labels[deal.category]}</option>
                                                    {categories.map((category) => (
                                                        <option key={category} value={category}>
                                                            {labels[category]}
                                                        </option>
                                                    ))}
                                                </Select>
                                            </div>
                                        </Td>
                                        <ActionsTd>
                                            <RowActions
                                                label={`Actions for ${deal.title}`}
                                                actions={[
                                                    {
                                                        label: 'Open deal',
                                                        icon: ExternalLink,
                                                        href: `/deals/${deal.id}`,
                                                    },
                                                    {
                                                        label: 'Mark won',
                                                        icon: Trophy,
                                                        onSelect: () =>
                                                            router.post(
                                                                `/deals/${deal.id}/outcome`,
                                                                { outcome: 'won' },
                                                                { preserveScroll: true },
                                                            ),
                                                    },
                                                    {
                                                        label: 'Mark lost',
                                                        icon: ThumbsDown,
                                                        onSelect: () =>
                                                            router.post(
                                                                `/deals/${deal.id}/outcome`,
                                                                { outcome: 'lost' },
                                                                { preserveScroll: true },
                                                            ),
                                                        confirm: {
                                                            title: `Mark ${deal.title} lost?`,
                                                            description:
                                                                'You can add the reason on the deal, and reopen it later.',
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
            </div>
        </>
    );
}

function QuotaInput({ row, month, currency }: { row: Row; month: string; currency: string }) {
    const initial = row.month_quota_minor ? toMajor(row.month_quota_minor, currency) : '';
    const [value, setValue] = useState(initial);

    return (
        <form
            className="ml-auto w-28"
            onSubmit={(event) => {
                event.preventDefault();
                if (value.trim() === initial) return;
                router.put('/quotas', { user_id: row.user_id, month, amount: value || '0' }, { preserveScroll: true });
            }}
        >
            <Input
                dense
                inputMode="decimal"
                aria-label={`Quota for ${row.name}`}
                placeholder={currencySymbol(currency)}
                className="figure text-right"
                value={value}
                onChange={(event) => setValue(event.target.value)}
                onBlur={(event) => {
                    if (value.trim() !== initial) event.currentTarget.form?.requestSubmit();
                }}
            />
        </form>
    );
}
