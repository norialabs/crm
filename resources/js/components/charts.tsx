import { useState } from 'react';
import { cx } from '@/components/ui';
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
            <div className="flex h-36 items-end gap-2" onMouseLeave={() => setHover(null)}>
                {months.map((point, index) => (
                    <div
                        key={point.month}
                        className="flex h-full flex-1 flex-col justify-end gap-1.5"
                        onMouseEnter={() => setHover(index)}
                    >
                        <div className="relative flex-1">
                            <div
                                className={cx(
                                    'absolute inset-x-0 bottom-0 rounded-t-sm transition-[height,opacity] duration-500',
                                    hover === null || hover === index ? 'opacity-100' : 'opacity-45',
                                )}
                                style={{
                                    height: `${Math.max(point.won_value_minor > 0 ? 3 : 1, (point.won_value_minor / peak) * 100)}%`,
                                    background: point.won_value_minor > 0 ? 'var(--chart-1)' : 'var(--chart-grid)',
                                }}
                            />
                        </div>
                        <span className="text-center text-[10px] text-muted-foreground">{monthLabel(point.month)}</span>
                    </div>
                ))}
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
        <ul className="space-y-2.5">
            {stages.map((stage, index) => (
                <li key={stage.stage_id} className="grid grid-cols-[7rem_1fr_auto] items-center gap-3 text-sm">
                    <span className="truncate text-muted-foreground" title={stage.stage}>
                        {stage.stage}
                    </span>
                    <div className="h-5 rounded-sm bg-[var(--chart-grid)]/60">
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
                    <span className="figure w-36 text-right text-xs">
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
