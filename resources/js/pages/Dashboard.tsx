import { ArrowRight } from 'lucide-react';
import { Head, Link } from '@inertiajs/react';
import { useState } from 'react';
import { TaskRow } from '@/components/activity';
import { MonthBars, type MonthPoint, StageBars, type StagePoint } from '@/components/charts';
import { Avatar, Empty, PageHeader, Panel, Readout, ReadoutGrid, Select } from '@/components/ui';
import { count, daysSince, date, money, plural } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Activity, Deal } from '@/types';

interface Props {
    pipeline: { open_deals: number; open_value_minor: number; weighted_value_minor: number };
    this_month: { won_deals: number; won_value_minor: number; lost_deals: number };
    this_quarter: { won_deals: number; won_value_minor: number; lost_deals: number };
    cycle: { won_deals: number; lost_deals: number; average_won_minor: number; average_cycle_days: number | null };
    months: MonthPoint[];
    stages: Array<StagePoint & { pipeline_id: string; pipeline: string }>;
    partners: Array<{
        partner_id: string;
        partner: string;
        won_deals: number;
        won_value_minor: number;
        open_value_minor: number;
    }>;
    commission_owed: number;
    my_tasks: Activity[];
    stale: Deal[];
    closing: Deal[];
}

export default function Dashboard(props: Props) {
    const tenant = useTenant();
    const currency = tenant.currency;
    const pipelines = [...new Map(props.stages.map((stage) => [stage.pipeline_id, stage.pipeline])).entries()];
    const [pipelineId, setPipelineId] = useState(pipelines[0]?.[0] ?? '');

    const decided = props.cycle.won_deals + props.cycle.lost_deals;
    const winRate = decided > 0 ? Math.round((props.cycle.won_deals / decided) * 100) : null;
    const overdue = props.my_tasks.filter((task) => task.due_at && new Date(task.due_at) < new Date()).length;

    return (
        <>
            <Head title="Dashboard" />
            <PageHeader eyebrow={tenant.name} title="Dashboard" />
            <div className="space-y-4 p-4 sm:p-6">
                <ReadoutGrid columns={6}>
                    <Readout
                        label="Open pipeline"
                        value={money(props.pipeline.open_value_minor, currency, { compact: true })}
                        detail={plural(props.pipeline.open_deals, 'open deal')}
                    />
                    <Readout
                        label="Weighted"
                        value={money(props.pipeline.weighted_value_minor, currency, { compact: true })}
                        detail="Value times stage probability"
                    />
                    <Readout
                        label="Won this month"
                        value={money(props.this_month.won_value_minor, currency, { compact: true })}
                        detail={`${count(props.this_month.won_deals)} won, ${count(props.this_month.lost_deals)} lost`}
                        tone={props.this_month.won_value_minor > 0 ? 'success' : undefined}
                    />
                    <Readout
                        label="Won this quarter"
                        value={money(props.this_quarter.won_value_minor, currency, { compact: true })}
                        detail={plural(props.this_quarter.won_deals, 'deal')}
                    />
                    <Readout
                        label="Win rate, 90 days"
                        value={winRate === null ? '-' : `${winRate}%`}
                        detail={
                            props.cycle.average_cycle_days === null
                                ? `${decided} decided`
                                : `${Math.round(props.cycle.average_cycle_days)} days to win, on average`
                        }
                    />
                    <Readout
                        label="Commission owed"
                        value={money(props.commission_owed, currency, { compact: true })}
                        detail={<Link href={tenant.path('/commissions?status=accrued')}>Accrued and approved</Link>}
                        tone={props.commission_owed > 0 ? 'warning' : undefined}
                    />
                </ReadoutGrid>

                <div className="grid gap-4 xl:grid-cols-2">
                    <Panel title="Won, last six months">
                        <MonthBars points={props.months} currency={currency} />
                    </Panel>
                    <Panel
                        title="Open pipeline by stage"
                        actions={
                            pipelines.length > 1 && (
                                <div className="w-44">
                                    <Select value={pipelineId} onChange={(event) => setPipelineId(event.target.value)}>
                                        {pipelines.map(([id, name]) => (
                                            <option key={id} value={id}>
                                                {name}
                                            </option>
                                        ))}
                                    </Select>
                                </div>
                            )
                        }
                    >
                        <StageBars
                            stages={props.stages.filter((stage) => stage.pipeline_id === pipelineId)}
                            currency={currency}
                        />
                    </Panel>
                </div>

                <div className="grid gap-4 xl:grid-cols-3">
                    <Panel
                        title="My tasks"
                        note={overdue > 0 ? `${overdue} overdue` : 'Due today or earlier'}
                        actions={
                            <Link
                                className="inline-flex items-center gap-1 text-xs text-primary [&_svg]:size-3.5"
                                href={tenant.path('/activities')}
                            >
                                All tasks
                                <ArrowRight />
                            </Link>
                        }
                        flush
                    >
                        {props.my_tasks.length === 0 ? (
                            <Empty title="You're clear">Nothing due today.</Empty>
                        ) : (
                            <ul>
                                {props.my_tasks.map((task) => (
                                    <TaskRow
                                        key={task.id}
                                        task={task}
                                        overdue={task.due_at !== null && new Date(task.due_at) < new Date()}
                                    />
                                ))}
                            </ul>
                        )}
                    </Panel>
                    <Panel title="Going stale" note="Past their stage's time limit" flush>
                        <DealList
                            deals={props.stale}
                            empty="No stale deals. Set time limits on stages in Settings."
                            detail={(deal) =>
                                `${daysSince(deal.stage_entered_at)}d in ${deal.pipeline_stage?.name ?? ''}`
                            }
                        />
                    </Panel>
                    <Panel title="Closing in two weeks" note="Including overdue" flush>
                        <DealList
                            deals={props.closing}
                            empty="No open deals expected to close soon."
                            detail={(deal) => date(deal.expected_close_on)}
                        />
                    </Panel>
                </div>

                <Panel title="Partners this quarter" note="Won since the quarter began, plus what they have open" flush>
                    {props.partners.length === 0 ? (
                        <Empty title="No partner deals yet">Deals sourced by a reseller partner show up here.</Empty>
                    ) : (
                        <ul>
                            {props.partners.map((partner) => (
                                <li
                                    key={partner.partner_id}
                                    className="grid grid-cols-[1fr_auto_auto] items-center gap-6 border-b border-rule px-4 py-2.5 last:border-0"
                                >
                                    <Link
                                        href={tenant.path(`/partners/${partner.partner_id}`)}
                                        className="truncate text-sm font-medium hover:text-primary"
                                    >
                                        {partner.partner}
                                    </Link>
                                    <span className="figure text-right text-sm text-success">
                                        {money(partner.won_value_minor, currency)}
                                        <span className="ml-1.5 text-xs text-muted-foreground">
                                            {partner.won_deals} won
                                        </span>
                                    </span>
                                    <span className="figure w-40 text-right text-xs text-muted-foreground">
                                        {money(partner.open_value_minor, currency, { compact: true })} open
                                    </span>
                                </li>
                            ))}
                        </ul>
                    )}
                </Panel>
            </div>
        </>
    );
}

function DealList({ deals, empty, detail }: { deals: Deal[]; empty: string; detail: (deal: Deal) => string }) {
    const tenant = useTenant();

    if (deals.length === 0) return <Empty title="Nothing here">{empty}</Empty>;

    return (
        <ul>
            {deals.map((deal) => (
                <li key={deal.id} className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0">
                    {deal.owner && <Avatar name={deal.owner.name} size="sm" />}
                    <div className="min-w-0 flex-1">
                        <Link
                            href={tenant.path(`/deals/${deal.id}`)}
                            className="block truncate text-sm hover:text-primary"
                        >
                            {deal.title}
                        </Link>
                        <span className="truncate text-xs text-muted-foreground">
                            {deal.organization?.name ?? 'No organization'}
                        </span>
                    </div>
                    <div className="text-right">
                        <span className="figure block text-xs">
                            {money(deal.value_minor, deal.currency, { compact: true })}
                        </span>
                        <span className="figure text-[11px] text-muted-foreground">{detail(deal)}</span>
                    </div>
                </li>
            ))}
        </ul>
    );
}
