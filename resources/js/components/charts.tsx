import { useState } from 'react';
import { Field, Select, cx } from '@/components/ui';
import { count, money } from '@/lib/format';

export interface MonthPoint {
    month: string;
    won_deals: number;
    won_value_minor: number;
}

export function MonthBars({ points, currency }: { points: MonthPoint[]; currency: string }) {
    const [hover, setHover] = useState<number | null>(null);
    const months = lastSixMonths(points);
    const peak = Math.max(1, ...months.map((point) => point.won_value_minor));
    const focus = hover === null ? months[months.length - 1] : months[hover];

    return (
        <div className="space-y-3">
            <div className="flex items-baseline justify-between">
                <span className="figure text-lg font-medium">{money(focus?.won_value_minor ?? 0, currency)}</span>
                <span className="text-xs text-muted-foreground">
                    {focus ? `${monthLabel(focus.month, true)} - ${count(focus.won_deals)} won` : ''}
                </span>
            </div>
            <div className="relative">
                <div
                    className="pointer-events-none absolute inset-x-0 top-0 bottom-5 flex flex-col justify-between"
                    aria-hidden
                >
                    <span className="border-t border-dashed border-[var(--chart-grid)]" />
                    <span className="border-t border-dashed border-[var(--chart-grid)]" />
                    <span className="border-t border-dashed border-[var(--chart-grid)]" />
                </div>
                <div className="relative flex h-36 items-end gap-2" onMouseLeave={() => setHover(null)}>
                    {months.map((point, index) => (
                        <button
                            key={point.month}
                            type="button"
                            aria-label={`${monthLabel(point.month, true)}: ${money(point.won_value_minor, currency)}, ${count(point.won_deals)} won`}
                            className="flex h-full flex-1 flex-col justify-end gap-1.5 text-left"
                            onMouseEnter={() => setHover(index)}
                            onFocus={() => setHover(index)}
                            onClick={() => setHover(index)}
                        >
                            <div className="relative w-full flex-1">
                                <div
                                    className={cx(
                                        'absolute inset-x-0 bottom-0 rounded-t-sm transition-[height,opacity] duration-300',
                                        hover === null || hover === index ? 'opacity-100' : 'opacity-45',
                                    )}
                                    style={{
                                        height: `${Math.max(point.won_value_minor > 0 ? 3 : 1, (point.won_value_minor / peak) * 100)}%`,
                                        background: point.won_value_minor > 0 ? 'var(--chart-1)' : 'var(--chart-grid)',
                                    }}
                                />
                            </div>
                            <span
                                className={cx(
                                    'w-full text-center text-[10px] transition-colors',
                                    hover === index ? 'font-medium text-foreground' : 'text-muted-foreground',
                                )}
                            >
                                {monthLabel(point.month)}
                            </span>
                        </button>
                    ))}
                </div>
            </div>
        </div>
    );
}

export interface StagePoint {
    stage_id: string;
    stage: string;
    probability: number;
    deals: number;
    value_minor: number;
}

const sequence = [
    'var(--chart-seq-1)',
    'var(--chart-seq-2)',
    'var(--chart-seq-3)',
    'var(--chart-seq-4)',
    'var(--chart-seq-5)',
];

export function StageBars({ stages, currency }: { stages: StagePoint[]; currency: string }) {
    const peak = Math.max(1, ...stages.map((stage) => stage.value_minor));

    return (
        <ul className="space-y-1.5">
            {stages.map((stage, index) => (
                <li
                    key={stage.stage_id}
                    className="-mx-1.5 grid grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 rounded-sm px-1.5 py-1 text-sm transition-colors hover:bg-accent/50 sm:grid-cols-[7rem_1fr_auto] sm:py-0.5"
                >
                    <span className="truncate text-muted-foreground" title={`${stage.stage} (${stage.probability}%)`}>
                        {stage.stage}
                    </span>
                    <div className="col-span-2 h-4 rounded-sm bg-[var(--chart-grid)]/60 sm:order-none sm:col-span-1 sm:h-5">
                        <div
                            className="h-full rounded-sm transition-[width] duration-700"
                            style={{
                                width: `${stage.value_minor > 0 ? Math.max(2, (stage.value_minor / peak) * 100) : 0}%`,
                                background:
                                    sequence[
                                        Math.min(
                                            sequence.length - 1,
                                            Math.floor(
                                                (index / Math.max(1, stages.length - 1)) * (sequence.length - 1),
                                            ),
                                        )
                                    ],
                            }}
                        />
                    </div>
                    <span className="figure order-first col-start-2 row-start-1 text-right text-xs sm:order-none sm:col-start-auto sm:row-start-auto sm:w-36">
                        {money(stage.value_minor, currency, { compact: true })}
                        <span className="ml-1.5 text-muted-foreground">{count(stage.deals)}</span>
                    </span>
                </li>
            ))}
        </ul>
    );
}

function lastSixMonths(points: MonthPoint[]): MonthPoint[] {
    const now = new Date();
    const months: MonthPoint[] = [];

    for (let offset = 5; offset >= 0; offset--) {
        const date = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - offset, 1));
        const key = date.toISOString().slice(0, 10);
        months.push(points.find((point) => point.month === key) ?? { month: key, won_deals: 0, won_value_minor: 0 });
    }

    return months;
}

function monthLabel(month: string, long = false): string {
    return new Intl.DateTimeFormat('en-GB', { month: long ? 'long' : 'short', timeZone: 'UTC' }).format(
        new Date(`${month}T00:00:00Z`),
    );
}

export interface ReportSpec {
    object: string;
    measure: string;
    group_by: string;
    date_field: string;
    period: string;
    status: string;
    chart: string;
    owner_id: string;
    pipeline_id: string;
}

export interface ReportResult {
    spec: ReportSpec;
    rows: Array<{ key: string; label: string; value: number }>;
    total: number;
    truncated: boolean;
    unit: 'count' | 'money' | 'percent';
    currency: string;
    title: string;
}

export const blankSpec: ReportSpec = {
    object: 'deals',
    measure: 'value',
    group_by: 'stage',
    date_field: 'created',
    period: 'all',
    status: 'open',
    chart: 'bar',
    owner_id: '',
    pipeline_id: '',
};

const objects: Record<string, { label: string; measures: string[]; groups: string[]; dates: string[]; owner: string }> =
    {
        deals: {
            label: 'Deals',
            measures: ['count', 'value', 'average_value', 'weighted_value', 'win_rate'],
            groups: [
                'none',
                'stage',
                'pipeline',
                'owner',
                'status',
                'reason',
                'month',
                'week',
                'company',
                'forecast',
                'whatsapp_source',
            ],
            dates: ['created', 'closed', 'expected_close'],
            owner: 'Owner',
        },
        contacts: {
            label: 'Contacts',
            measures: ['count'],
            groups: ['none', 'owner', 'company', 'month', 'week', 'whatsapp_first_touch'],
            dates: ['created'],
            owner: 'Owner',
        },
        companies: {
            label: 'Companies',
            measures: ['count'],
            groups: ['none', 'owner', 'city', 'country', 'month', 'week'],
            dates: ['created'],
            owner: 'Owner',
        },
        activities: {
            label: 'Timeline entries',
            measures: ['count'],
            groups: ['none', 'owner', 'kind', 'month', 'week'],
            dates: ['created', 'due', 'completed'],
            owner: 'Assigned to',
        },
        messages: {
            label: 'Messages',
            measures: ['count'],
            groups: ['none', 'owner', 'channel', 'direction', 'month', 'week'],
            dates: ['sent'],
            owner: 'Sent by',
        },
        whatsapp_inquiries: {
            label: 'WhatsApp inquiries',
            measures: ['count', 'qualified', 'booked', 'direct_bookings', 'won', 'won_revenue'],
            groups: ['none', 'whatsapp_source', 'month', 'week'],
            dates: ['sent'],
            owner: '',
        },
    };

const words: Record<string, string> = {
    count: 'How many',
    value: 'Total value',
    average_value: 'Average value',
    weighted_value: 'Weighted value',
    win_rate: 'Win rate',
    none: 'Nothing, one figure',
    stage: 'Stage',
    pipeline: 'Pipeline',
    owner: 'Owner',
    status: 'Status',
    month: 'Month',
    week: 'Week',
    company: 'Company',
    forecast: 'Forecast category',
    whatsapp_source: 'WhatsApp ad or post',
    whatsapp_first_touch: 'First WhatsApp referral',
    qualified: 'Qualified inquiries',
    booked: 'Inquiries with bookings',
    direct_bookings: 'Inquiries booked through a tracked link',
    won_revenue: 'Won revenue',
    reason: 'Win or loss reason',
    kind: 'Kind',
    channel: 'Channel',
    direction: 'Direction',
    city: 'City',
    country: 'Country',
    created: 'Created',
    closed: 'Closed',
    expected_close: 'Expected close',
    due: 'Due',
    completed: 'Completed',
    sent: 'Sent',
    all: 'All time',
    this_month: 'This month',
    last_month: 'Last month',
    this_quarter: 'This quarter',
    last_quarter: 'Last quarter',
    this_year: 'This year',
    last_year: 'Last year',
    last_30_days: 'Last 30 days',
    last_90_days: 'Last 90 days',
    last_12_months: 'Last 12 months',
    any: 'Any status',
    open: 'Open',
    won: 'Won',
    lost: 'Lost',
    bar: 'Bars',
    column: 'Columns over time',
    number: 'One figure',
    table: 'Table',
};

export function ReportBuilder({
    spec,
    onChange,
    members,
    pipelines,
}: {
    spec: ReportSpec;
    onChange: (spec: ReportSpec) => void;
    members: Array<{ id: string; label: string }>;
    pipelines: Array<{ id: string; name: string }>;
}) {
    const shape = objects[spec.object] ?? objects.deals!;
    const set = (key: keyof ReportSpec, value: string) => {
        const next = { ...spec, [key]: value };
        if (key === 'object') {
            const fresh = objects[value]!;
            next.measure = fresh.measures.includes(next.measure) ? next.measure : 'count';
            next.group_by = fresh.groups.includes(next.group_by) ? next.group_by : 'none';
            next.date_field = fresh.dates[0]!;
            next.status = value === 'deals' ? next.status : 'any';
            next.pipeline_id = value === 'deals' ? next.pipeline_id : '';
        }
        if (key === 'group_by')
            next.chart = value === 'none' ? 'number' : value === 'month' || value === 'week' ? 'column' : 'bar';
        onChange(next);
    };
    const choose = (key: keyof ReportSpec, label: string, options: string[]) => (
        <Field label={label}>
            <Select value={spec[key]} onChange={(event) => set(key, event.target.value)}>
                {options.map((option) => (
                    <option key={option} value={option}>
                        {words[option] ?? option}
                    </option>
                ))}
            </Select>
        </Field>
    );

    return (
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <Field label="Report on">
                <Select value={spec.object} onChange={(event) => set('object', event.target.value)}>
                    {Object.entries(objects).map(([value, entry]) => (
                        <option key={value} value={value}>
                            {entry.label}
                        </option>
                    ))}
                </Select>
            </Field>
            {choose('measure', 'Measure', shape.measures)}
            {choose('group_by', 'Split by', shape.groups)}
            {choose('chart', 'Show as', ['bar', 'column', 'number', 'table'])}
            {choose(
                'period',
                'Period',
                Object.keys(words).filter((key) => key === 'all' || key.startsWith('this_') || key.startsWith('last_')),
            )}
            {choose('date_field', 'By date', shape.dates)}
            {spec.object === 'deals' && choose('status', 'Status', ['any', 'open', 'won', 'lost'])}
            {shape.owner && (
                <Field label={shape.owner}>
                    <Select value={spec.owner_id} onChange={(event) => set('owner_id', event.target.value)}>
                        <option value="">Everyone</option>
                        {members.map((member) => (
                            <option key={member.id} value={member.id}>
                                {member.label}
                            </option>
                        ))}
                    </Select>
                </Field>
            )}
            {spec.object === 'deals' && pipelines.length > 1 && (
                <Field label="Pipeline">
                    <Select value={spec.pipeline_id} onChange={(event) => set('pipeline_id', event.target.value)}>
                        <option value="">Every pipeline</option>
                        {pipelines.map((pipeline) => (
                            <option key={pipeline.id} value={pipeline.id}>
                                {pipeline.name}
                            </option>
                        ))}
                    </Select>
                </Field>
            )}
        </div>
    );
}

export function reportValue(result: Pick<ReportResult, 'unit' | 'currency'>, value: number, compact = false): string {
    if (result.unit === 'money') return money(Math.round(value), result.currency, { compact });
    if (result.unit === 'percent') return `${value.toFixed(1)}%`;
    return count(Math.round(value * 10) / 10);
}

export function ReportChart({ result }: { result: ReportResult }) {
    if (result.rows.length === 0)
        return <p className="py-6 text-center text-sm text-muted-foreground">Nothing matches this report yet.</p>;
    if (result.spec.chart === 'number' || result.spec.group_by === 'none')
        return <p className="figure py-4 text-3xl font-medium">{reportValue(result, result.total)}</p>;
    if (!result.truncated) return <ReportGroups result={result} />;

    const timeline = result.spec.group_by === 'month' || result.spec.group_by === 'week';
    return (
        <div className="space-y-2">
            <ReportGroups result={result} />
            <p className="text-xs text-muted-foreground">
                {timeline ? `Latest ${result.rows.length} periods` : `First ${result.rows.length} groups`} of more.
                Total across all: <span className="figure text-foreground">{reportValue(result, result.total)}</span>
            </p>
        </div>
    );
}

function ReportGroups({ result }: { result: ReportResult }) {
    const rows = result.rows;
    const peak = Math.max(1, ...rows.map((row) => row.value));

    if (result.spec.chart === 'table') {
        return (
            <table className="w-full text-sm">
                <tbody>
                    {rows.map((row) => (
                        <tr key={row.key} className="border-t border-rule first:border-t-0">
                            <td className="py-1.5">{timeLabel(result, row.label)}</td>
                            <td className="figure py-1.5 text-right">{reportValue(result, row.value)}</td>
                        </tr>
                    ))}
                </tbody>
            </table>
        );
    }
    if (result.spec.chart === 'column') {
        const wide = rows.length > 8;
        return (
            <div className={cx('relative', wide && 'overflow-x-auto pb-1')}>
                <div className={cx('relative', wide && 'min-w-[34rem]')}>
                    <div
                        className="pointer-events-none absolute inset-x-0 top-4 bottom-5 flex flex-col justify-between"
                        aria-hidden
                    >
                        <span className="border-t border-dashed border-[var(--chart-grid)]" />
                        <span className="border-t border-dashed border-[var(--chart-grid)]" />
                        <span className="border-t border-dashed border-[var(--chart-grid)]" />
                    </div>
                    <div className="relative flex h-44 items-end gap-1.5">
                        {rows.map((row) => (
                            <div
                                key={row.key}
                                className="group flex h-full min-w-0 flex-1 flex-col justify-end gap-1"
                                title={`${timeLabel(result, row.label)}: ${reportValue(result, row.value)}`}
                            >
                                <span className="figure truncate text-center text-[10px] text-muted-foreground group-hover:text-foreground">
                                    {reportValue(result, row.value, true)}
                                </span>
                                <div className="relative flex-1">
                                    <div
                                        className="absolute inset-x-0 bottom-0 rounded-t-sm transition-opacity group-hover:opacity-85"
                                        style={{
                                            height: `${Math.max(row.value > 0 ? 3 : 1, (row.value / peak) * 100)}%`,
                                            background: row.value > 0 ? 'var(--chart-1)' : 'var(--chart-grid)',
                                        }}
                                    />
                                </div>
                                <span className="truncate text-center text-[10px] text-muted-foreground group-hover:text-foreground">
                                    {timeLabel(result, row.label)}
                                </span>
                            </div>
                        ))}
                    </div>
                </div>
            </div>
        );
    }

    return (
        <ul className="space-y-1.5">
            {rows.map((row) => (
                <li
                    key={row.key}
                    className="-mx-1.5 grid grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 rounded-sm px-1.5 py-1 text-sm transition-colors hover:bg-accent/50 sm:grid-cols-[minmax(0,9rem)_1fr_auto] sm:py-0.5"
                >
                    <span className="truncate text-muted-foreground" title={row.label}>
                        {timeLabel(result, row.label)}
                    </span>
                    <div className="col-span-2 h-4 rounded-sm bg-[var(--chart-grid)]/60 sm:col-span-1 sm:h-5">
                        <div
                            className="h-full rounded-sm"
                            style={{
                                width: `${row.value > 0 ? Math.max(2, (row.value / peak) * 100) : 0}%`,
                                background: 'var(--chart-1)',
                            }}
                        />
                    </div>
                    <span className="figure col-start-2 row-start-1 text-right text-xs sm:col-start-auto sm:row-start-auto sm:w-28">
                        {reportValue(result, row.value, true)}
                    </span>
                </li>
            ))}
        </ul>
    );
}

function timeLabel(result: ReportResult, label: string): string {
    if (result.spec.group_by !== 'month' && result.spec.group_by !== 'week') return label;
    const date = new Date(`${label}T00:00:00Z`);
    if (Number.isNaN(date.getTime())) return label;
    return new Intl.DateTimeFormat(
        'en-GB',
        result.spec.group_by === 'month'
            ? { month: 'short', year: '2-digit', timeZone: 'UTC' }
            : { day: 'numeric', month: 'short', timeZone: 'UTC' },
    ).format(date);
}
