import { ArrowRight } from 'lucide-react';
import { Head, Link } from '@inertiajs/react';
import { useState } from 'react';
import { TaskRow } from '@/components/activity';
import { HealthBadge } from '@/components/assistant';
import {
    MonthBars,
    type MonthPoint,
    ReportChart,
    type ReportResult,
    StageBars,
    type StagePoint,
} from '@/components/charts';
import { Avatar, Badge, Empty, PageHeader, Panel, Readout, ReadoutGrid, Select } from '@/components/ui';
import { ago, count, daysSince, date, money, plural } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Activity, Deal } from '@/types';

interface Props {
    reports: Array<{ id: string; name: string; result: ReportResult }>;
    forecast: {
        label: string;
        quota_minor: number;
        won_minor: number;
        commit_minor: number;
        best_case_minor: number;
        pipeline_minor: number;
    };
    at_risk: Array<{
        id: string;
        title: string;
        company: string | null;
        owner: string;
        value_minor: number;
        health_score: number;
        reasons: string | null;
    }>;
    inbox: {
        awaiting: number;
        buying: number;
        oldest: Array<{
            message_id: string;
            contact_id: string;
            contact: string;
            channel: string;
            preview: string | null;
            intent: string | null;
            sent_at: string;
            deal_id: string | null;
        }>;
    };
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
                <ReadoutGrid columns={tenant.partners ? 6 : 5}>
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
                    {tenant.partners && (
                        <Readout
                            label="Commission owed"
                            value={money(props.commission_owed, currency, { compact: true })}
                            detail={<Link href={'/commissions?status=accrued'}>Accrued and approved</Link>}
                            tone={props.commission_owed > 0 ? 'warning' : undefined}
                        />
                    )}
                </ReadoutGrid>
                <ForecastPanel forecast={props.forecast} currency={currency} />

                <div className="grid gap-4 xl:grid-cols-2">
                    <Panel
                        title="Deals at risk"
                        note="Lowest health scores among open deals"
                        actions={
                            <Link
                                className="inline-flex items-center gap-1 text-xs text-primary [&_svg]:size-3.5"
                                href={'/forecast'}
                            >
                                Forecast
                                <ArrowRight />
                            </Link>
                        }
                        flush
                    >
                        {props.at_risk.length === 0 ? (
                            <Empty title="Nothing at risk">Every scored open deal is above 60.</Empty>
                        ) : (
                            <ul>
                                {props.at_risk.map((deal) => (
                                    <li
                                        key={deal.id}
                                        className="flex items-center gap-3 border-b border-rule px-4 py-2.5 transition-colors last:border-0 hover:bg-accent/50"
                                    >
                                        <HealthBadge score={deal.health_score} reasons={deal.reasons} />
                                        <div className="min-w-0 flex-1">
                                            <Link
                                                href={`/deals/${deal.id}`}
                                                className="block truncate text-sm hover:text-primary"
                                            >
                                                {deal.title}
                                            </Link>
                                            <span className="block truncate text-xs text-muted-foreground">
                                                {deal.reasons ?? deal.company ?? deal.owner}
                                            </span>
                                        </div>
                                        <div className="shrink-0 text-right">
                                            <span className="figure block text-xs">
                                                {money(deal.value_minor, currency, { compact: true })}
                                            </span>
                                            <span className="text-[11px] text-muted-foreground">{deal.owner}</span>
                                        </div>
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>
                    <Panel
                        title="Awaiting a reply"
                        note={`${count(props.inbox.awaiting)} in the last 30 days, ${count(props.inbox.buying)} buying`}
                        actions={
                            <Link
                                className="inline-flex items-center gap-1 text-xs text-primary [&_svg]:size-3.5"
                                href={'/inbox?direction=inbound'}
                            >
                                Inbox
                                <ArrowRight />
                            </Link>
                        }
                        flush
                    >
                        {props.inbox.oldest.length === 0 ? (
                            <Empty title="Nobody is waiting">Every contact's latest message has an answer.</Empty>
                        ) : (
                            <ul>
                                {props.inbox.oldest.map((waiting) => (
                                    <li
                                        key={waiting.message_id}
                                        className="flex items-center gap-3 border-b border-rule px-4 py-2.5 transition-colors last:border-0 hover:bg-accent/50"
                                    >
                                        <Avatar name={waiting.contact} size="sm" />
                                        <div className="min-w-0 flex-1">
                                            <Link
                                                href={
                                                    waiting.deal_id
                                                        ? `/deals/${waiting.deal_id}`
                                                        : `/contacts/${waiting.contact_id}`
                                                }
                                                className="block truncate text-sm hover:text-primary"
                                            >
                                                {waiting.contact}
                                            </Link>
                                            <span className="block truncate text-xs text-muted-foreground">
                                                {waiting.preview ?? waiting.channel}
                                            </span>
                                        </div>
                                        <div className="flex shrink-0 items-center gap-2">
                                            {waiting.intent === 'buying' && <Badge tone="success">buying</Badge>}
                                            <span className="figure text-[11px] text-muted-foreground">
                                                {ago(waiting.sent_at)}
                                            </span>
                                        </div>
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>
                </div>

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
                                href={'/tasks'}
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

                {props.reports.length > 0 && (
                    <div className="grid gap-4 lg:grid-cols-2">
                        {props.reports.map((report) => (
                            <Panel
                                key={report.id}
                                title={
                                    <Link href={`/reports/${report.id}`} className="hover:underline">
                                        {report.name}
                                    </Link>
                                }
                                note={report.result.title}
                            >
                                <ReportChart result={report.result} />
                            </Panel>
                        ))}
                    </div>
                )}

                {tenant.partners && (
                    <Panel
                        title="Partners this quarter"
                        note="Won since the quarter began, plus what they have open"
                        flush
                    >
                        {props.partners.length === 0 ? (
                            <Empty title="No partner deals yet">Deals brought in by a partner show up here.</Empty>
                        ) : (
                            <ul>
                                {props.partners.map((partner) => (
                                    <li
                                        key={partner.partner_id}
                                        className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 border-b border-rule px-4 py-2.5 transition-colors last:border-0 hover:bg-accent/50"
                                    >
                                        <Link
                                            href={`/partners/${partner.partner_id}`}
                                            className="min-w-0 flex-1 truncate text-sm font-medium hover:text-primary"
                                        >
                                            {partner.partner}
                                        </Link>
                                        <div className="flex shrink-0 items-baseline gap-4">
                                            <span className="figure text-right text-sm text-success">
                                                {money(partner.won_value_minor, currency, { compact: true })}
                                                <span className="ml-1.5 text-xs text-muted-foreground">
                                                    {partner.won_deals} won
                                                </span>
                                            </span>
                                            <span className="figure text-right text-xs text-muted-foreground">
                                                {money(partner.open_value_minor, currency, { compact: true })} open
                                            </span>
                                        </div>
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>
                )}
            </div>
        </>
    );
}

function ForecastPanel({ forecast, currency }: { forecast: Props['forecast']; currency: string }) {
    const committed = forecast.won_minor + forecast.commit_minor;
    const bestCase = committed + forecast.best_case_minor;
    const scale = Math.max(forecast.quota_minor, bestCase, 1);
    const width = (minor: number) => `${Math.min(100, (minor / scale) * 100)}%`;
    const attained = forecast.quota_minor > 0 ? Math.round((forecast.won_minor / forecast.quota_minor) * 100) : null;

    return (
        <Panel
            title={`Forecast, ${forecast.label}`}
            note={
                forecast.quota_minor > 0
                    ? attained !== null
                        ? `${attained}% of team quota won`
                        : 'Against the team quota'
                    : 'No quota set for this month'
            }
            actions={
                <Link
                    className="inline-flex items-center gap-1 text-xs text-primary [&_svg]:size-3.5"
                    href={'/forecast'}
                >
                    Details
                    <ArrowRight />
                </Link>
            }
        >
            <div className="space-y-3">
                <div className="flex flex-wrap items-baseline gap-x-6 gap-y-2">
                    <div>
                        <span className="eyebrow block">Quota</span>
                        <span className="figure text-base font-medium">
                            {money(forecast.quota_minor, currency, { compact: true })}
                        </span>
                    </div>
                    <div>
                        <span className="eyebrow block">Won</span>
                        <span
                            className={
                                attained !== null && attained >= 100
                                    ? 'figure text-base font-medium text-success'
                                    : 'figure text-base font-medium'
                            }
                        >
                            {money(forecast.won_minor, currency, { compact: true })}
                        </span>
                    </div>
                    <div>
                        <span className="eyebrow block">Commit</span>
                        <span className="figure text-base font-medium">
                            {money(forecast.commit_minor, currency, { compact: true })}
                        </span>
                    </div>
                    <div>
                        <span className="eyebrow block">Best case</span>
                        <span className="figure text-base font-medium">
                            {money(forecast.best_case_minor, currency, { compact: true })}
                        </span>
                    </div>
                    <div>
                        <span className="eyebrow block">Pipeline</span>
                        <span className="figure text-base font-medium text-muted-foreground">
                            {money(forecast.pipeline_minor, currency, { compact: true })}
                        </span>
                    </div>
                </div>
                <div className="relative h-2.5 overflow-hidden rounded-sm bg-secondary" aria-hidden>
                    <span className="absolute inset-y-0 left-0 bg-primary/25" style={{ width: width(bestCase) }} />
                    <span className="absolute inset-y-0 left-0 bg-primary/55" style={{ width: width(committed) }} />
                    <span
                        className="absolute inset-y-0 left-0 bg-success"
                        style={{ width: width(forecast.won_minor) }}
                    />
                    {forecast.quota_minor > 0 && (
                        <span
                            className="absolute inset-y-0 w-0.5 bg-foreground"
                            style={{ left: width(forecast.quota_minor) }}
                        />
                    )}
                </div>
                <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px] text-muted-foreground">
                    <span className="inline-flex items-center gap-1.5">
                        <span className="size-2 rounded-xs bg-success" />
                        Won
                    </span>
                    <span className="inline-flex items-center gap-1.5">
                        <span className="size-2 rounded-xs bg-primary/55" />
                        Commit
                    </span>
                    <span className="inline-flex items-center gap-1.5">
                        <span className="size-2 rounded-xs bg-primary/25" />
                        Best case
                    </span>
                    {forecast.quota_minor > 0 && (
                        <span className="inline-flex items-center gap-1.5">
                            <span className="h-2.5 w-0.5 bg-foreground" />
                            Quota
                        </span>
                    )}
                </div>
            </div>
        </Panel>
    );
}

function DealList({ deals, empty, detail }: { deals: Deal[]; empty: string; detail: (deal: Deal) => string }) {
    if (deals.length === 0) return <Empty title="Nothing here">{empty}</Empty>;

    return (
        <ul>
            {deals.map((deal) => (
                <li
                    key={deal.id}
                    className="flex items-center gap-3 border-b border-rule px-4 py-2.5 transition-colors last:border-0 hover:bg-accent/50"
                >
                    {deal.owner && <Avatar user={deal.owner} size="sm" />}
                    <div className="min-w-0 flex-1">
                        <Link href={`/deals/${deal.id}`} className="block truncate text-sm hover:text-primary">
                            {deal.title}
                        </Link>
                        <span className="block truncate text-xs text-muted-foreground">
                            {deal.company?.name ?? 'No company'}
                        </span>
                    </div>
                    <div className="shrink-0 text-right">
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
