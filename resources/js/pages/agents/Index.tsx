import { Head, Link, router, useForm } from '@inertiajs/react';
import { BookOpen, Bot, MessageCircle, Pencil, Play, Plus, Send, Trash2 } from 'lucide-react';
import { useState } from 'react';
import {
    Badge,
    Button,
    Dialog,
    Empty,
    Field,
    Input,
    Panel,
    PageHeader,
    Select,
    Table,
    Td,
    Textarea,
    Th,
} from '@/components/ui';
import { ago, currencySymbol } from '@/lib/format';
import { postJSON } from '@/lib/http';
import { SettingsTabs, useTenant } from '@/layouts';
import type {
    CustomField,
    PipelineWithStages,
    WhatsAppConfig,
    WhatsAppPlaybookStep,
    WhatsAppConnectionSummary,
    WhatsAppSimulationResult,
} from '@/types';

type AgentKind = 'custom' | 'brief' | 'hygiene' | 'followup' | 'whatsapp';
type ApprovalMode = 'suggest' | 'ask' | 'do';
type Cadence = 'hourly' | 'daily' | 'weekdays' | 'weekly';

interface Agent {
    id: string;
    kind: AgentKind;
    name: string;
    purpose: string;
    instructions: string;
    owner_id: string | null;
    owner?: { name: string };
    cadence: Cadence;
    run_hour: number;
    run_weekday: number | null;
    applies_changes: boolean;
    change_mode?: ApprovalMode | null;
    message_mode?: ApprovalMode | null;
    event_trigger?: string | null;
    config?: WhatsAppConfig;
    enabled: boolean;
    budget_minor: number | null;
    spent: number;
    next_run_at: string | null;
    last_run_at: string | null;
}

interface Available {
    kind: AgentKind;
    name: string;
    purpose: string;
    cadence: Cadence;
    run_hour: number;
}

interface Run {
    id: string;
    agent_id: string;
    status: 'done' | 'failed' | 'skipped';
    summary: string | null;
    error: string | null;
    proposed: number;
    applied: number;
    started_at: string;
    user?: { name: string };
}

interface Props {
    agents: Agent[];
    available: Available[];
    runs: Run[];
    members: Array<{ id: string; label: string }>;
    cadences: Cadence[];
    event_triggers: string[];
    whatsapp_connections?: WhatsAppConnectionSummary[];
    pipelines?: PipelineWithStages[];
    custom_fields?: CustomField[];
    knowledge_count?: number;
    ai: {
        enabled: boolean;
        configured: boolean;
        spent: number;
        budget_minor: number | null;
        currency: string;
        applies_changes: boolean;
        sends_messages: boolean;
    };
}

const cadenceLabels: Record<Cadence, string> = {
    hourly: 'Every hour',
    daily: 'Every day',
    weekdays: 'Weekdays',
    weekly: 'Once a week',
};

const weekdays = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday'];

const dollars = (amount: number) => `${currencySymbol('USD')}${amount.toFixed(2)}`;

function schedule(agent: Pick<Agent, 'kind' | 'cadence' | 'run_hour' | 'run_weekday'>): string {
    if (agent.kind === 'followup') return 'As sequences advance and replies arrive';
    if (agent.kind === 'whatsapp') return 'When a customer messages WhatsApp';
    if (agent.cadence === 'hourly') return 'Every hour';
    const at = `${String(agent.run_hour).padStart(2, '0')}:00`;
    if (agent.cadence === 'weekly') return `${weekdays[(agent.run_weekday ?? 1) - 1]}s at ${at}`;
    return `${cadenceLabels[agent.cadence]} at ${at}`;
}

type Draft = Omit<Agent, 'id' | 'purpose' | 'owner' | 'spent' | 'next_run_at' | 'last_run_at'> & { id?: string };

function draftOf(agent: Agent | Available): Draft {
    if ('id' in agent) return agent;
    return {
        kind: agent.kind,
        name: agent.name,
        instructions: '',
        owner_id: null,
        cadence: agent.cadence,
        run_hour: agent.run_hour,
        run_weekday: null,
        applies_changes: false,
        enabled: true,
        budget_minor: null,
    };
}

function agentPayload(agent: Agent, enabled: boolean) {
    const cfg = agent.config;
    const base = {
        kind: agent.kind,
        name: agent.name,
        instructions: agent.instructions,
        owner_id: agent.owner_id,
        cadence: agent.cadence,
        run_hour: agent.run_hour,
        run_weekday: agent.run_weekday,
        applies_changes: agent.applies_changes,
        change_mode: agent.change_mode ?? null,
        message_mode: agent.message_mode ?? null,
        event_trigger: agent.event_trigger ?? null,
        enabled,
        budget: agent.budget_minor === null ? null : (agent.budget_minor / 100).toFixed(2),
    };
    if (!cfg) return base;
    return {
        ...base,
        config: {
            channel_connection_id: cfg.channel_connection_id ?? '',
            business_name: cfg.business_name ?? '',
            tone: cfg.tone ?? '',
            languages: cfg.languages ?? '',
            guardrails: cfg.guardrails ?? '',
            pipeline_id: cfg.pipeline_id ?? '',
            entry_stage_id: cfg.entry_stage_id ?? '',
            qualified_stage_id: cfg.qualified_stage_id ?? '',
            disqualified_stage_id: cfg.disqualified_stage_id ?? '',
            auto_create_deal: cfg.auto_create_deal ?? false,
            qualification_fields: cfg.qualification_fields ?? [],
            qualification_rules: cfg.qualification_rules ?? '',
            handoff_rules: cfg.handoff_rules ?? '',
            handoff_keywords: cfg.handoff_keywords ?? [],
            handoff_on_qualified: cfg.handoff_on_qualified ?? false,
            handoff_pause_ai: cfg.handoff_pause_ai ?? true,
            alert_owner_id: cfg.alert_owner_id ?? '',
            debounce_seconds: cfg.debounce_seconds ?? 3,
            human_takeover_minutes: cfg.human_takeover_minutes ?? 30,
            history_messages: cfg.history_messages ?? 24,
            max_reply_characters: cfg.max_reply_characters ?? 900,
            use_knowledge: cfg.use_knowledge ?? true,
            use_products: cfg.use_products ?? true,
            use_booking_links: cfg.use_booking_links ?? false,
            booking_keyword: cfg.booking_keyword ?? '',
            intake_keyword: cfg.intake_keyword ?? '',
            intake_question: cfg.intake_question ?? '',
            intake_accept: cfg.intake_accept ?? '',
            intake_decline: cfg.intake_decline ?? '',
            intake_steps: cfg.intake_steps ?? [],
        },
    };
}

export default function Agents({
    agents,
    available,
    runs,
    members,
    cadences,
    event_triggers,
    whatsapp_connections = [],
    pipelines = [],
    custom_fields = [],
    knowledge_count = 0,
    ai,
}: Props) {
    const tenant = useTenant();
    const [editing, setEditing] = useState<Draft | null>(null);
    const [testing, setTesting] = useState<Agent | null>(null);
    const named = Object.fromEntries(agents.map((agent) => [agent.id, agent.name]));
    const whatsappResponders = agents.filter((agent) => agent.kind === 'whatsapp');
    const crmAgents = agents.filter((agent) => agent.kind !== 'whatsapp');

    return (
        <>
            <Head title="Agents" />
            <PageHeader eyebrow={tenant.name} title="Settings">
                <SettingsTabs current="agents" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                {(!ai.configured || !ai.enabled) && (
                    <p className="rounded-md border border-warning/30 bg-warning/5 px-3 py-2 text-sm">
                        {ai.configured
                            ? 'AI is off for this workspace, so no agent runs. Turn it on in '
                            : "AI has no key for this workspace's provider yet, so no agent runs. "}
                        {ai.configured && (
                            <Link href="/settings/workspace" className="text-primary hover:underline">
                                Workspace
                            </Link>
                        )}
                    </p>
                )}

                {tenant.features.whatsapp && (
                    <Panel
                        title="WhatsApp AI responders"
                        note={
                            tenant.features.knowledge
                                ? `${knowledge_count} knowledge source${knowledge_count === 1 ? '' : 's'} ready`
                                : undefined
                        }
                        actions={
                            <div className="flex flex-wrap items-center gap-2">
                                {tenant.features.knowledge && (
                                    <Link
                                        href="/settings/knowledge"
                                        className="inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1.5 text-xs font-medium hover:bg-accent"
                                    >
                                        <BookOpen className="size-3.5" />
                                        Knowledge base
                                    </Link>
                                )}
                                <Button
                                    size="sm"
                                    tone="primary"
                                    icon={<Plus />}
                                    onClick={() =>
                                        setEditing({
                                            kind: 'whatsapp',
                                            name: 'WhatsApp responder',
                                            instructions:
                                                'Greet the customer warmly, answer their questions using the knowledge base and catalog, ask qualifying questions naturally, and hand over to a person when requested.',
                                            owner_id: null,
                                            cadence: 'daily',
                                            run_hour: 8,
                                            run_weekday: null,
                                            applies_changes: true,
                                            enabled: true,
                                            budget_minor: null,
                                            config: {
                                                auto_create_deal: true,
                                                use_knowledge: true,
                                                use_products: true,
                                                use_booking_links: false,
                                                handoff_pause_ai: true,
                                                handoff_keywords: ['human', 'agent', 'person'],
                                                debounce_seconds: 3,
                                                human_takeover_minutes: 30,
                                                history_messages: 24,
                                                max_reply_characters: 900,
                                            },
                                        })
                                    }
                                >
                                    New responder
                                </Button>
                            </div>
                        }
                        flush
                    >
                        {whatsappResponders.length === 0 ? (
                            <Empty title="No WhatsApp AI responder yet">
                                Create a responder to answer inbound WhatsApp chats from your knowledge base, qualify
                                leads into your pipeline, and loop in a person when needed.
                            </Empty>
                        ) : (
                            <ul className="divide-y">
                                {whatsappResponders.map((agent) => {
                                    const conn = whatsapp_connections.find(
                                        (item) => item.id === agent.config?.channel_connection_id,
                                    );
                                    return (
                                        <li
                                            key={agent.id}
                                            className="flex flex-col gap-3 px-4 py-3 sm:flex-row sm:items-start"
                                        >
                                            <MessageCircle className="mt-0.5 hidden size-4 shrink-0 text-primary sm:block" />
                                            <div className="min-w-0 flex-1 space-y-1">
                                                <div className="flex flex-wrap items-center gap-2">
                                                    <p className="text-sm font-medium">{agent.name}</p>
                                                    <Badge tone={agent.enabled ? 'success' : 'neutral'}>
                                                        {agent.enabled ? 'On' : 'Off'}
                                                    </Badge>
                                                    <Badge tone="primary">
                                                        {conn ? conn.name || conn.sender : 'All WhatsApp numbers'}
                                                    </Badge>
                                                </div>
                                                <p className="line-clamp-2 text-xs text-muted-foreground">
                                                    {agent.config?.qualification_rules || agent.instructions}
                                                </p>
                                                <p className="figure text-[11px] text-muted-foreground">
                                                    {dollars(agent.spent)} this month
                                                    {agent.budget_minor !== null &&
                                                        ` of ${dollars(agent.budget_minor / 100)}`}
                                                    {agent.last_run_at && ` - last ran ${ago(agent.last_run_at)}`}
                                                </p>
                                            </div>
                                            <div className="flex shrink-0 flex-wrap gap-1.5">
                                                <Button
                                                    size="sm"
                                                    icon={<MessageCircle />}
                                                    onClick={() => setTesting(agent)}
                                                >
                                                    Test chat
                                                </Button>
                                                <Button
                                                    size="sm"
                                                    onClick={() =>
                                                        router.put(
                                                            `/agents/${agent.id}`,
                                                            agentPayload(agent, !agent.enabled),
                                                            { preserveScroll: true },
                                                        )
                                                    }
                                                >
                                                    {agent.enabled ? 'Turn off' : 'Turn on'}
                                                </Button>
                                                <Button
                                                    size="sm"
                                                    tone="ghost"
                                                    icon={<Pencil />}
                                                    aria-label={`Edit ${agent.name}`}
                                                    onClick={() => setEditing(draftOf(agent))}
                                                />
                                                <Button
                                                    size="sm"
                                                    tone="ghost"
                                                    icon={<Trash2 />}
                                                    aria-label={`Remove ${agent.name}`}
                                                    onClick={() =>
                                                        router.delete(`/agents/${agent.id}`, { preserveScroll: true })
                                                    }
                                                />
                                            </div>
                                        </li>
                                    );
                                })}
                            </ul>
                        )}
                    </Panel>
                )}

                <Panel
                    title="Agents"
                    note={`${dollars(ai.spent)} spent on AI this month${ai.budget_minor !== null ? ` of ${dollars(ai.budget_minor / 100)}` : ''}`}
                    flush
                >
                    {crmAgents.length === 0 ? (
                        <Empty title="No agents yet">
                            Turn on one of the ready-made agents below, or write your own.
                        </Empty>
                    ) : (
                        <ul className="divide-y">
                            {crmAgents.map((agent) => (
                                <AgentRow key={agent.id} agent={agent} onEdit={() => setEditing(draftOf(agent))} />
                            ))}
                        </ul>
                    )}
                </Panel>
                <Panel title="Add an agent" note="Each one works within the workspace's approval switches">
                    <div className="grid gap-3 sm:grid-cols-2">
                        {available.map((entry) => (
                            <div key={entry.kind} className="flex flex-col gap-2 rounded-md border p-3">
                                <p className="text-sm font-medium">{entry.name}</p>
                                <p className="flex-1 text-xs text-muted-foreground">{entry.purpose}</p>
                                <Button
                                    size="sm"
                                    icon={<Plus />}
                                    className="self-start"
                                    onClick={() => setEditing(draftOf(entry))}
                                >
                                    Set up
                                </Button>
                            </div>
                        ))}
                        <div className="flex flex-col gap-2 rounded-md border border-dashed p-3">
                            <p className="text-sm font-medium">Prospecting agent</p>
                            <p className="flex-1 text-xs text-muted-foreground">
                                Finds companies in a public directory, checks their sites and proposes prospects with an
                                opener.
                            </p>
                            <Button
                                size="sm"
                                icon={<Plus />}
                                className="self-start"
                                onClick={() =>
                                    setEditing({
                                        kind: 'custom',
                                        name: 'Prospecting',
                                        owner_id: null,
                                        cadence: 'weekly',
                                        run_hour: 8,
                                        run_weekday: 1,
                                        applies_changes: false,
                                        enabled: true,
                                        budget_minor: null,
                                        instructions:
                                            'Edit this brief with your target town, business keywords and what makes a good prospect. Each week find up to five companies from the public directory, check their websites, and propose the best matches with a short opener grounded in verified details. Cite their sources.',
                                    })
                                }
                            >
                                Set up prospecting
                            </Button>
                        </div>
                        <div className="flex flex-col gap-2 rounded-md border border-dashed p-3">
                            <p className="text-sm font-medium">Your own agent</p>
                            <p className="flex-1 text-xs text-muted-foreground">
                                Write what it should do in plain words. It runs on a schedule as the person you pick,
                                with their access.
                            </p>
                            <Button
                                size="sm"
                                icon={<Plus />}
                                className="self-start"
                                onClick={() =>
                                    setEditing({
                                        kind: 'custom',
                                        name: '',
                                        instructions: '',
                                        owner_id: null,
                                        cadence: 'weekdays',
                                        run_hour: 8,
                                        run_weekday: null,
                                        applies_changes: false,
                                        enabled: true,
                                        budget_minor: null,
                                    })
                                }
                            >
                                Write one
                            </Button>
                        </div>
                    </div>
                    <p className="mt-3 text-xs text-muted-foreground">
                        The assistant {ai.applies_changes ? 'may make changes without asking' : 'asks before changes'}{' '}
                        and {ai.sends_messages ? 'may send without asking' : 'asks before sending anything'} in this
                        workspace. An agent can be stricter, never looser.{' '}
                        <Link href="/settings/workspace" className="text-primary hover:underline">
                            Change the switches
                        </Link>
                    </p>
                </Panel>
                <Panel title="Recent runs" note="The last 40" flush>
                    {runs.length === 0 ? (
                        <Empty title="No runs yet">Each run lands here with what the agent found and did.</Empty>
                    ) : (
                        <Table>
                            <thead>
                                <tr>
                                    <Th>When</Th>
                                    <Th>Agent</Th>
                                    <Th>For</Th>
                                    <Th>Result</Th>
                                    <Th align="right">Proposed</Th>
                                    <Th align="right">Done</Th>
                                </tr>
                            </thead>
                            <tbody>
                                {runs.map((run) => (
                                    <tr key={run.id} className="align-top">
                                        <Td className="whitespace-nowrap text-muted-foreground">
                                            {ago(run.started_at)}
                                        </Td>
                                        <Td className="whitespace-nowrap">{named[run.agent_id] ?? 'Removed agent'}</Td>
                                        <Td className="whitespace-nowrap text-muted-foreground">
                                            {run.user?.name ?? '-'}
                                        </Td>
                                        <Td>
                                            <div className="flex items-start gap-2">
                                                <Badge
                                                    tone={
                                                        run.status === 'done'
                                                            ? 'success'
                                                            : run.status === 'failed'
                                                              ? 'destructive'
                                                              : 'neutral'
                                                    }
                                                >
                                                    {run.status}
                                                </Badge>
                                                <span className="text-xs whitespace-pre-line">
                                                    {run.error ?? run.summary ?? ''}
                                                </span>
                                            </div>
                                        </Td>
                                        <Td align="right" className="figure">
                                            {run.proposed}
                                        </Td>
                                        <Td align="right" className="figure">
                                            {run.applied}
                                        </Td>
                                    </tr>
                                ))}
                            </tbody>
                        </Table>
                    )}
                </Panel>
            </div>
            {editing?.kind === 'whatsapp' && (
                <WhatsAppResponderForm
                    draft={editing}
                    connections={whatsapp_connections}
                    pipelines={pipelines}
                    customFields={custom_fields}
                    members={members}
                    onClose={() => setEditing(null)}
                />
            )}
            {editing && editing.kind !== 'whatsapp' && (
                <AgentForm
                    draft={editing}
                    members={members}
                    cadences={cadences}
                    eventTriggers={event_triggers}
                    onClose={() => setEditing(null)}
                />
            )}
            {testing && <WhatsAppSimulator agent={testing} onClose={() => setTesting(null)} />}
        </>
    );
}

function AgentRow({ agent, onEdit }: { agent: Agent; onEdit: () => void }) {
    const save = (changes: Partial<Draft>) =>
        router.put(`/agents/${agent.id}`, agentPayload(agent, changes.enabled ?? agent.enabled), {
            preserveScroll: true,
        });

    return (
        <li className="flex flex-col gap-3 px-4 py-3 sm:flex-row sm:items-start">
            <Bot className="mt-0.5 hidden size-4 shrink-0 text-primary sm:block" />
            <div className="min-w-0 flex-1 space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                    <p className="text-sm font-medium">{agent.name}</p>
                    <Badge tone={agent.enabled ? 'success' : 'neutral'}>{agent.enabled ? 'On' : 'Off'}</Badge>
                    {agent.kind !== 'custom' && <Badge tone="primary">Standard</Badge>}
                </div>
                <p className="text-xs text-muted-foreground">
                    {agent.kind === 'custom' ? agent.instructions : agent.purpose}
                </p>
                <p className="figure text-[11px] text-muted-foreground">
                    {schedule(agent)}
                    {agent.owner ? ` - works for ${agent.owner.name}` : agent.kind === 'brief' ? ' - for everyone' : ''}
                    {' - '}
                    {agent.applies_changes ? 'makes changes' : 'suggests changes'}
                    {' - '}
                    {dollars(agent.spent)} this month
                    {agent.budget_minor !== null && ` of ${dollars(agent.budget_minor / 100)}`}
                    {agent.last_run_at && ` - last ran ${ago(agent.last_run_at)}`}
                </p>
            </div>
            <div className="flex shrink-0 flex-wrap gap-1.5">
                <Button size="sm" onClick={() => save({ enabled: !agent.enabled })}>
                    {agent.enabled ? 'Turn off' : 'Turn on'}
                </Button>
                {agent.kind !== 'followup' && (
                    <Button
                        size="sm"
                        icon={<Play />}
                        onClick={() => router.post(`/agents/${agent.id}/runs`, {}, { preserveScroll: true })}
                    >
                        Run now
                    </Button>
                )}
                <Button size="sm" tone="ghost" icon={<Pencil />} aria-label={`Edit ${agent.name}`} onClick={onEdit} />
                <Button
                    size="sm"
                    tone="ghost"
                    icon={<Trash2 />}
                    aria-label={`Remove ${agent.name}`}
                    onClick={() => router.delete(`/agents/${agent.id}`, { preserveScroll: true })}
                />
            </div>
        </li>
    );
}

function WhatsAppResponderForm({
    draft,
    connections,
    pipelines,
    customFields,
    members,
    onClose,
}: {
    draft: Draft;
    connections: WhatsAppConnectionSummary[];
    pipelines: PipelineWithStages[];
    customFields: CustomField[];
    members: Props['members'];
    onClose: () => void;
}) {
    const tenant = useTenant();
    const cfg = draft.config ?? {};
    const form = useForm({
        name: draft.name,
        instructions: draft.instructions,
        enabled: draft.enabled,
        budget: draft.budget_minor === null ? '' : (draft.budget_minor / 100).toFixed(2),
        channel_connection_id: cfg.channel_connection_id ?? '',
        business_name: cfg.business_name ?? '',
        tone: cfg.tone ?? '',
        languages: cfg.languages ?? '',
        guardrails: cfg.guardrails ?? '',
        pipeline_id: cfg.pipeline_id ?? '',
        entry_stage_id: cfg.entry_stage_id ?? '',
        qualified_stage_id: cfg.qualified_stage_id ?? '',
        disqualified_stage_id: cfg.disqualified_stage_id ?? '',
        auto_create_deal: cfg.auto_create_deal ?? true,
        qualification_fields: cfg.qualification_fields ?? [],
        qualification_rules: cfg.qualification_rules ?? '',
        handoff_rules: cfg.handoff_rules ?? '',
        handoff_keywords: (cfg.handoff_keywords ?? ['human', 'agent', 'person']).join(', '),
        handoff_on_qualified: cfg.handoff_on_qualified ?? false,
        handoff_pause_ai: cfg.handoff_pause_ai ?? true,
        alert_owner_id: cfg.alert_owner_id ?? '',
        debounce_seconds: cfg.debounce_seconds ?? 3,
        human_takeover_minutes: cfg.human_takeover_minutes ?? 30,
        history_messages: cfg.history_messages ?? 24,
        max_reply_characters: cfg.max_reply_characters ?? 900,
        use_knowledge: cfg.use_knowledge ?? true,
        use_products: cfg.use_products ?? true,
        use_booking_links: cfg.use_booking_links ?? false,
        booking_keyword: cfg.booking_keyword ?? '',
        intake_keyword: cfg.intake_keyword ?? '',
        intake_question: cfg.intake_question ?? '',
        intake_accept: cfg.intake_accept ?? '',
        intake_decline: cfg.intake_decline ?? '',
        intake_steps: cfg.intake_steps ?? [],
    });

    const selectedPipeline = pipelines.find((item) => item.id === form.data.pipeline_id) ?? pipelines[0];
    const stages = selectedPipeline?.stages ?? [];

    const toggleField = (key: string) => {
        const current = form.data.qualification_fields;
        const next = current.includes(key) ? current.filter((item) => item !== key) : [...current, key];
        form.setData('qualification_fields', next);
    };

    const submit = () => {
        form.transform((data) => ({
            kind: 'whatsapp',
            name: data.name,
            instructions: data.instructions,
            cadence: 'daily',
            run_hour: 8,
            applies_changes: true,
            enabled: data.enabled,
            budget: data.budget || null,
            config: {
                channel_connection_id: data.channel_connection_id,
                business_name: data.business_name.trim(),
                tone: data.tone.trim(),
                languages: data.languages.trim(),
                guardrails: data.guardrails.trim(),
                pipeline_id: data.pipeline_id,
                entry_stage_id: data.entry_stage_id,
                qualified_stage_id: data.qualified_stage_id,
                disqualified_stage_id: data.disqualified_stage_id,
                auto_create_deal: data.auto_create_deal,
                qualification_fields: data.qualification_fields,
                qualification_rules: data.qualification_rules.trim(),
                handoff_rules: data.handoff_rules.trim(),
                handoff_keywords: data.handoff_keywords
                    .split(',')
                    .map((word) => word.trim().toLowerCase())
                    .filter(Boolean),
                handoff_on_qualified: data.handoff_on_qualified,
                handoff_pause_ai: data.handoff_pause_ai,
                alert_owner_id: data.alert_owner_id,
                debounce_seconds: Number(data.debounce_seconds),
                human_takeover_minutes: Number(data.human_takeover_minutes),
                history_messages: Number(data.history_messages),
                max_reply_characters: Number(data.max_reply_characters),
                use_knowledge: data.use_knowledge,
                use_products: data.use_products,
                use_booking_links: data.use_booking_links,
                booking_keyword: data.booking_keyword.trim(),
                intake_keyword: data.intake_keyword.trim(),
                intake_question: data.intake_question.trim(),
                intake_accept: data.intake_accept.trim(),
                intake_decline: data.intake_decline.trim(),
                intake_steps: data.intake_keyword.trim() ? data.intake_steps : [],
            } satisfies WhatsAppConfig,
        }));
        const options = { preserveScroll: true, onSuccess: onClose };
        if (draft.id) form.put(`/agents/${draft.id}`, options);
        else form.post('/agents', options);
    };

    return (
        <Dialog open onClose={onClose} title={draft.id ? `Edit ${draft.name}` : 'New WhatsApp AI responder'}>
            <form
                className="grid max-h-[75vh] gap-4 overflow-y-auto pr-1"
                onSubmit={(event) => {
                    event.preventDefault();
                    submit();
                }}
            >
                <div className="grid gap-3 sm:grid-cols-2">
                    <Field label="Name" error={form.errors.name}>
                        <Input
                            placeholder="Sales responder"
                            value={form.data.name}
                            onChange={(event) => form.setData('name', event.target.value)}
                        />
                    </Field>
                    <Field label="WhatsApp number" error={(form.errors as Record<string, string | undefined>).config}>
                        <Select
                            value={form.data.channel_connection_id}
                            onChange={(event) => form.setData('channel_connection_id', event.target.value)}
                        >
                            <option value="">All WhatsApp numbers</option>
                            {connections.map((conn) => (
                                <option key={conn.id} value={conn.id}>
                                    {conn.name || conn.sender}
                                </option>
                            ))}
                        </Select>
                    </Field>
                </div>

                <div className="grid gap-3 sm:grid-cols-3">
                    <Field label="Business name">
                        <Input
                            value={form.data.business_name}
                            placeholder="Acme"
                            onChange={(event) => form.setData('business_name', event.target.value)}
                        />
                    </Field>
                    <Field label="Tone">
                        <Input
                            value={form.data.tone}
                            placeholder="Friendly, concise"
                            onChange={(event) => form.setData('tone', event.target.value)}
                        />
                    </Field>
                    <Field label="Languages">
                        <Input
                            value={form.data.languages}
                            placeholder="English, Swahili"
                            onChange={(event) => form.setData('languages', event.target.value)}
                        />
                    </Field>
                </div>

                <Field label="Playbook instructions" error={form.errors.instructions}>
                    <Textarea
                        rows={4}
                        placeholder="Describe how the assistant should greet customers, answer questions and qualify leads."
                        value={form.data.instructions}
                        onChange={(event) => form.setData('instructions', event.target.value)}
                    />
                </Field>

                <Field label="Guardrails" hint="Rules the assistant must never break.">
                    <Textarea
                        rows={2}
                        value={form.data.guardrails}
                        placeholder="Never promise discounts outside the catalog. Never give legal or medical advice."
                        onChange={(event) => form.setData('guardrails', event.target.value)}
                    />
                </Field>

                <div className="space-y-2 rounded-md border bg-secondary/20 p-3">
                    <p className="eyebrow">Tools</p>
                    <div className="flex flex-wrap gap-4 text-sm">
                        {Boolean(tenant.features.knowledge) && (
                            <label className="flex items-center gap-2">
                                <input
                                    type="checkbox"
                                    checked={form.data.use_knowledge}
                                    onChange={(event) => form.setData('use_knowledge', event.target.checked)}
                                />
                                Knowledge base
                            </label>
                        )}
                        {Boolean(tenant.features.products) && (
                            <label className="flex items-center gap-2">
                                <input
                                    type="checkbox"
                                    checked={form.data.use_products}
                                    onChange={(event) => form.setData('use_products', event.target.checked)}
                                />
                                Products and catalog
                            </label>
                        )}
                        <label className="flex items-center gap-2">
                            <input
                                type="checkbox"
                                checked={form.data.use_booking_links}
                                onChange={(event) => form.setData('use_booking_links', event.target.checked)}
                            />
                            Booking links (Cal.com)
                        </label>
                    </div>
                    {form.data.use_booking_links && (
                        <Field
                            label="Booking keyword"
                            hint="An exact match sends public booking links without AI. Leave blank to turn off."
                        >
                            <Input
                                placeholder="book"
                                maxLength={64}
                                value={form.data.booking_keyword}
                                onChange={(event) => form.setData('booking_keyword', event.target.value)}
                            />
                        </Field>
                    )}
                </div>

                <div className="space-y-3 rounded-md border bg-secondary/20 p-3">
                    <p className="eyebrow">Lead qualification</p>
                    <Field
                        label="Qualification playbook keyword"
                        hint="An exact match starts the saved questions instead of asking AI to reply."
                    >
                        <Input
                            placeholder="get started"
                            maxLength={64}
                            value={form.data.intake_keyword}
                            onChange={(event) => form.setData('intake_keyword', event.target.value)}
                        />
                    </Field>
                    {form.data.intake_keyword.trim() !== '' && form.data.intake_steps.length === 0 && (
                        <div className="grid gap-3 sm:grid-cols-2">
                            <div className="sm:col-span-2">
                                <Field label="Question">
                                    <Input
                                        placeholder="Are you ready for a consultation?"
                                        maxLength={1000}
                                        value={form.data.intake_question}
                                        onChange={(event) => form.setData('intake_question', event.target.value)}
                                    />
                                </Field>
                            </div>
                            <Field label="Qualify and book button">
                                <Input
                                    placeholder="Yes, book a time"
                                    maxLength={20}
                                    value={form.data.intake_accept}
                                    onChange={(event) => form.setData('intake_accept', event.target.value)}
                                />
                            </Field>
                            <Field label="Hand off button">
                                <Input
                                    placeholder="I need help"
                                    maxLength={20}
                                    value={form.data.intake_decline}
                                    onChange={(event) => form.setData('intake_decline', event.target.value)}
                                />
                            </Field>
                        </div>
                    )}
                    {form.data.intake_keyword.trim() !== '' && (
                        <WhatsAppPlaybookEditor
                            steps={form.data.intake_steps}
                            onChange={(steps) => form.setData('intake_steps', steps)}
                            fields={customFields}
                            legacy={{
                                kind: 'choice',
                                question: form.data.intake_question,
                                choices: [
                                    { label: form.data.intake_accept, next: 'next' },
                                    { label: form.data.intake_decline, next: 'human' },
                                ],
                            }}
                        />
                    )}
                    {'config' in form.errors && (
                        <p role="alert" className="text-danger">
                            {String(form.errors.config)}
                        </p>
                    )}
                    <label className="flex items-center gap-2 text-sm">
                        <input
                            type="checkbox"
                            checked={form.data.auto_create_deal}
                            onChange={(event) => form.setData('auto_create_deal', event.target.checked)}
                        />
                        Auto-create a deal/lead in the pipeline
                    </label>
                    {pipelines.length > 0 && (
                        <div className="grid gap-3 sm:grid-cols-2">
                            <Field label="Pipeline">
                                <Select
                                    value={form.data.pipeline_id}
                                    onChange={(event) =>
                                        form.setData({
                                            ...form.data,
                                            pipeline_id: event.target.value,
                                            entry_stage_id: '',
                                            qualified_stage_id: '',
                                            disqualified_stage_id: '',
                                        })
                                    }
                                >
                                    <option value="">Default pipeline</option>
                                    {pipelines.map((pipeline) => (
                                        <option key={pipeline.id} value={pipeline.id}>
                                            {pipeline.name}
                                        </option>
                                    ))}
                                </Select>
                            </Field>
                            <Field label="Entry stage">
                                <Select
                                    value={form.data.entry_stage_id}
                                    onChange={(event) => form.setData('entry_stage_id', event.target.value)}
                                >
                                    <option value="">First stage</option>
                                    {stages.map((stage) => (
                                        <option key={stage.id} value={stage.id}>
                                            {stage.name}
                                        </option>
                                    ))}
                                </Select>
                            </Field>
                            <Field label="Qualified stage">
                                <Select
                                    value={form.data.qualified_stage_id}
                                    onChange={(event) => form.setData('qualified_stage_id', event.target.value)}
                                >
                                    <option value="">Leave unchanged</option>
                                    {stages.map((stage) => (
                                        <option key={stage.id} value={stage.id}>
                                            {stage.name}
                                        </option>
                                    ))}
                                </Select>
                            </Field>
                            <Field label="Disqualified stage">
                                <Select
                                    value={form.data.disqualified_stage_id}
                                    onChange={(event) => form.setData('disqualified_stage_id', event.target.value)}
                                >
                                    <option value="">Leave unchanged</option>
                                    {stages.map((stage) => (
                                        <option key={stage.id} value={stage.id}>
                                            {stage.name}
                                        </option>
                                    ))}
                                </Select>
                            </Field>
                        </div>
                    )}
                    <Field label="Qualification rules">
                        <Textarea
                            rows={3}
                            value={form.data.qualification_rules}
                            placeholder="Mark qualified once we know their need, budget and timeline. Disqualify spam or out-of-area inquiries."
                            onChange={(event) => form.setData('qualification_rules', event.target.value)}
                        />
                    </Field>
                    {customFields.length > 0 && (
                        <div className="space-y-1.5">
                            <p className="text-xs font-medium text-muted-foreground">Custom fields to collect</p>
                            <div className="grid gap-2 sm:grid-cols-2">
                                {customFields.map((field) => (
                                    <label key={field.id} className="flex items-center gap-2 text-xs">
                                        <input
                                            type="checkbox"
                                            checked={form.data.qualification_fields.includes(field.key)}
                                            onChange={() => toggleField(field.key)}
                                        />
                                        <span>
                                            {field.label}{' '}
                                            <span className="text-muted-foreground">({field.entity})</span>
                                        </span>
                                    </label>
                                ))}
                            </div>
                        </div>
                    )}
                </div>

                <div className="space-y-3 rounded-md border bg-secondary/20 p-3">
                    <p className="eyebrow">Human loop-in and timing</p>
                    <Field label="Handoff rules">
                        <Textarea
                            rows={2}
                            value={form.data.handoff_rules}
                            placeholder="Hand over when someone is upset, asks for a custom quote, or needs account-specific help."
                            onChange={(event) => form.setData('handoff_rules', event.target.value)}
                        />
                    </Field>
                    <div className="grid gap-3 sm:grid-cols-2">
                        <Field label="Handoff keywords" hint="Comma-separated whole messages.">
                            <Input
                                placeholder="human, agent, person"
                                value={form.data.handoff_keywords}
                                onChange={(event) => form.setData('handoff_keywords', event.target.value)}
                            />
                        </Field>
                        <Field label="Alert team member">
                            <Select
                                value={form.data.alert_owner_id}
                                onChange={(event) => form.setData('alert_owner_id', event.target.value)}
                            >
                                <option value="">Workspace managers</option>
                                {members.map((member) => (
                                    <option key={member.id} value={member.id}>
                                        {member.label}
                                    </option>
                                ))}
                            </Select>
                        </Field>
                    </div>
                    <div className="flex flex-wrap gap-4 text-sm">
                        <label className="flex items-center gap-2">
                            <input
                                type="checkbox"
                                checked={form.data.handoff_on_qualified}
                                onChange={(event) => form.setData('handoff_on_qualified', event.target.checked)}
                            />
                            Hand off when lead qualifies
                        </label>
                        <label className="flex items-center gap-2">
                            <input
                                type="checkbox"
                                checked={form.data.handoff_pause_ai}
                                onChange={(event) => form.setData('handoff_pause_ai', event.target.checked)}
                            />
                            Pause AI on handoff
                        </label>
                    </div>
                    <div className="grid gap-3 sm:grid-cols-4">
                        <Field label="Debounce (s)">
                            <Input
                                type="number"
                                placeholder="3"
                                min={0}
                                max={60}
                                value={form.data.debounce_seconds}
                                onChange={(event) => form.setData('debounce_seconds', Number(event.target.value))}
                            />
                        </Field>
                        <Field label="Takeover (m)">
                            <Input
                                type="number"
                                placeholder="30"
                                min={1}
                                max={10080}
                                value={form.data.human_takeover_minutes}
                                onChange={(event) => form.setData('human_takeover_minutes', Number(event.target.value))}
                            />
                        </Field>
                        <Field label="History">
                            <Input
                                type="number"
                                placeholder="24"
                                min={1}
                                max={80}
                                value={form.data.history_messages}
                                onChange={(event) => form.setData('history_messages', Number(event.target.value))}
                            />
                        </Field>
                        <Field label="Max chars">
                            <Input
                                type="number"
                                placeholder="900"
                                min={100}
                                max={4096}
                                value={form.data.max_reply_characters}
                                onChange={(event) => form.setData('max_reply_characters', Number(event.target.value))}
                            />
                        </Field>
                    </div>
                </div>

                <div className="grid gap-3 sm:grid-cols-2">
                    <Field label="Monthly budget (USD)" error={form.errors.budget}>
                        <Input
                            inputMode="decimal"
                            value={form.data.budget}
                            placeholder="10.00"
                            onChange={(event) => form.setData('budget', event.target.value)}
                        />
                    </Field>
                    <label className="flex items-center gap-2 self-end pb-2 text-sm">
                        <input
                            type="checkbox"
                            checked={form.data.enabled}
                            onChange={(event) => form.setData('enabled', event.target.checked)}
                        />
                        Enabled
                    </label>
                </div>

                <div className="flex justify-end gap-2">
                    <Button type="button" tone="ghost" onClick={onClose}>
                        Cancel
                    </Button>
                    <Button type="submit" tone="primary" loading={form.processing}>
                        Save responder
                    </Button>
                </div>
            </form>
        </Dialog>
    );
}

interface SimTurn {
    role: 'user' | 'assistant';
    content: string;
    result?: WhatsAppSimulationResult;
}

function WhatsAppPlaybookEditor({
    steps,
    onChange,
    fields,
    legacy,
}: {
    steps: WhatsAppPlaybookStep[];
    onChange: (steps: WhatsAppPlaybookStep[]) => void;
    fields: CustomField[];
    legacy: WhatsAppPlaybookStep;
}) {
    const edit = (index: number, changes: Partial<WhatsAppPlaybookStep>) =>
        onChange(steps.map((step, position) => (position === index ? { ...step, ...changes } : step)));
    const remove = (index: number) => {
        const target = (value: string) => {
            if (!value.startsWith('step:')) return value;
            const position = Number(value.slice(5));
            if (position === index) return 'human';
            return position > index ? `step:${position - 1}` : value;
        };
        onChange(
            steps
                .filter((_, position) => position !== index)
                .map((step) => ({
                    ...step,
                    next: target(step.next ?? 'next'),
                    choices: step.choices?.map((choice) => ({ ...choice, next: target(choice.next) })),
                })),
        );
    };
    const branch = (index: number, value: string | undefined, change: (value: string) => void) => (
        <Select aria-label="Next step" value={value ?? 'next'} onChange={(event) => change(event.target.value)}>
            <option value="next">{index + 1 === steps.length ? 'Qualify and book' : 'Next question'}</option>
            <option value="book">Qualify and book now</option>
            <option value="human">Hand off to a person</option>
            <option value="end">End playbook</option>
            {steps.map(
                (_, position) =>
                    position > index + 1 && (
                        <option key={position} value={`step:${position}`}>
                            Go to question {position + 1}
                        </option>
                    ),
            )}
        </Select>
    );

    return (
        <div className="space-y-3">
            {steps.map((step, index) => (
                <div key={index} className="space-y-3 rounded-md border border-rule bg-card p-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="text-sm font-medium">Question {index + 1}</span>
                        <Button size="sm" tone="ghost" onClick={() => remove(index)}>
                            Remove
                        </Button>
                    </div>
                    <div className="grid gap-3 sm:grid-cols-2">
                        <Field label="Question">
                            <Input
                                placeholder="Ask the customer a question"
                                maxLength={1000}
                                value={step.question}
                                onChange={(event) => edit(index, { question: event.target.value })}
                            />
                        </Field>
                        <Field label="Answer type">
                            <Select
                                value={step.kind}
                                onChange={(event) => {
                                    const kind = event.target.value as WhatsAppPlaybookStep['kind'];
                                    edit(index, {
                                        kind,
                                        field_id: null,
                                        next: 'next',
                                        validate: 'text',
                                        choices:
                                            kind === 'choice'
                                                ? [
                                                      { label: '', next: 'next' },
                                                      { label: '', next: 'human' },
                                                  ]
                                                : [],
                                    });
                                }}
                            >
                                <option value="choice">Buttons</option>
                                <option value="text">Text, email, or phone</option>
                                <option value="document">Attachment</option>
                            </Select>
                        </Field>
                    </div>
                    {step.kind === 'choice' ? (
                        <>
                            {step.choices?.map((choice, position) => (
                                <div key={position} className="grid gap-3 sm:grid-cols-2">
                                    <Field label={`Button ${position + 1}`}>
                                        <Input
                                            placeholder="Button label"
                                            maxLength={20}
                                            value={choice.label}
                                            onChange={(event) =>
                                                edit(index, {
                                                    choices: step.choices?.map((item, i) =>
                                                        i === position ? { ...item, label: event.target.value } : item,
                                                    ),
                                                })
                                            }
                                        />
                                    </Field>
                                    <Field label="Then">
                                        {branch(index, choice.next, (next) =>
                                            edit(index, {
                                                choices: step.choices?.map((item, i) =>
                                                    i === position ? { ...item, next } : item,
                                                ),
                                            }),
                                        )}
                                    </Field>
                                </div>
                            ))}
                            {step.choices?.length === 2 ? (
                                <Button
                                    size="sm"
                                    onClick={() =>
                                        edit(index, {
                                            choices: [...(step.choices ?? []), { label: '', next: 'human' }],
                                        })
                                    }
                                >
                                    Add third button
                                </Button>
                            ) : (
                                <Button
                                    size="sm"
                                    tone="ghost"
                                    onClick={() => edit(index, { choices: step.choices?.slice(0, 2) })}
                                >
                                    Remove third button
                                </Button>
                            )}
                        </>
                    ) : (
                        <div className="grid gap-3 sm:grid-cols-2">
                            {step.kind === 'text' && (
                                <>
                                    <Field label="Validate as">
                                        <Select
                                            value={step.validate ?? 'text'}
                                            onChange={(event) =>
                                                edit(index, {
                                                    validate: event.target.value as WhatsAppPlaybookStep['validate'],
                                                    field_id: null,
                                                })
                                            }
                                        >
                                            <option value="text">Text</option>
                                            <option value="email">Email address</option>
                                            <option value="phone">International phone</option>
                                        </Select>
                                    </Field>
                                    <Field label="Save to contact field">
                                        <Select
                                            value={step.field_id ?? ''}
                                            onChange={(event) => edit(index, { field_id: event.target.value || null })}
                                        >
                                            <option value="">Keep answer in the playbook summary only</option>
                                            {fields
                                                .filter(
                                                    (field) =>
                                                        field.entity === 'contact' &&
                                                        (step.validate === 'email' || step.validate === 'phone'
                                                            ? field.kind === step.validate
                                                            : ['text', 'long_text'].includes(field.kind)),
                                                )
                                                .map((field) => (
                                                    <option key={field.id} value={field.id}>
                                                        {field.label}
                                                    </option>
                                                ))}
                                        </Select>
                                    </Field>
                                </>
                            )}
                            <Field label="Then">{branch(index, step.next, (next) => edit(index, { next }))}</Field>
                        </div>
                    )}
                </div>
            ))}
            {steps.length < 8 && (
                <Button
                    size="sm"
                    onClick={() => {
                        const first =
                            legacy.question && legacy.choices?.every((choice) => choice.label)
                                ? legacy
                                : { kind: 'text' as const, question: '', validate: 'text' as const, next: 'next' };
                        onChange(
                            steps.length === 0
                                ? [first]
                                : [...steps, { kind: 'text', question: '', validate: 'text', next: 'next' }],
                        );
                    }}
                >
                    {steps.length === 0 ? 'Build a multi-step playbook' : 'Add question'}
                </Button>
            )}
        </div>
    );
}

function WhatsAppSimulator({ agent, onClose }: { agent: Agent; onClose: () => void }) {
    const [turns, setTurns] = useState<SimTurn[]>([]);
    const [draft, setDraft] = useState('');
    const [sending, setSending] = useState(false);
    const [error, setError] = useState<string | null>(null);

    const lastLead = [...turns].reverse().find((turn) => turn.result?.lead)?.result?.lead;
    const lastHandoff = [...turns].reverse().find((turn) => turn.result?.handoff)?.result?.handoff;

    const send = async () => {
        const text = draft.trim();
        if (!text || sending) return;
        const history = turns.map((turn) => ({ role: turn.role, content: turn.content }));
        setTurns((current) => [...current, { role: 'user', content: text }]);
        setDraft('');
        setSending(true);
        setError(null);
        try {
            const result = await postJSON<WhatsAppSimulationResult>(`/agents/${agent.id}/simulate`, {
                message: text,
                history,
            });
            setTurns((current) => [
                ...current,
                { role: 'assistant', content: result.reply || '(No text reply)', result },
            ]);
        } catch (err) {
            setError(err instanceof Error ? err.message : 'Simulation failed.');
        } finally {
            setSending(false);
        }
    };

    return (
        <Dialog open onClose={onClose} title={`Test chat - ${agent.name}`}>
            <div className="grid gap-4">
                <p className="text-xs text-muted-foreground">
                    Simulates a real WhatsApp chat using your knowledge base, catalog and rules without sending messages
                    or creating records.
                </p>

                <div className="max-h-80 min-h-48 space-y-3 overflow-y-auto rounded-md border bg-secondary/20 p-3">
                    {turns.length === 0 ? (
                        <p className="text-center text-xs text-muted-foreground">
                            Send a sample customer message below to start testing.
                        </p>
                    ) : (
                        turns.map((turn, index) => (
                            <div
                                key={index}
                                className={turn.role === 'user' ? 'flex justify-end' : 'flex justify-start'}
                            >
                                <div
                                    className={
                                        turn.role === 'user'
                                            ? 'max-w-[82%] rounded-xl rounded-br-xs bg-primary/15 px-3 py-2 text-sm'
                                            : 'max-w-[88%] space-y-2 rounded-xl rounded-bl-xs border bg-card px-3 py-2 text-sm'
                                    }
                                >
                                    <p className="whitespace-pre-wrap">{turn.content}</p>
                                    {turn.result?.interactive?.buttons?.length ? (
                                        <div className="flex flex-wrap gap-1.5 pt-1">
                                            {turn.result.interactive.buttons.map((btn) => (
                                                <Badge key={btn.id} tone="primary">
                                                    {btn.title}
                                                </Badge>
                                            ))}
                                        </div>
                                    ) : null}
                                    {turn.result?.tool_calls?.length ? (
                                        <details className="pt-1 text-[11px] text-muted-foreground">
                                            <summary className="cursor-pointer font-medium">
                                                {turn.result.tool_calls.length} tool call
                                                {turn.result.tool_calls.length === 1 ? '' : 's'}
                                            </summary>
                                            <ul className="mt-1 space-y-1 font-mono">
                                                {turn.result.tool_calls.map((call, i) => (
                                                    <li key={i}>{call.name}</li>
                                                ))}
                                            </ul>
                                        </details>
                                    ) : null}
                                </div>
                            </div>
                        ))
                    )}
                </div>

                {(lastLead || lastHandoff) && (
                    <div className="grid gap-2 rounded-md border bg-secondary/20 p-3 text-xs sm:grid-cols-2">
                        {lastLead && (
                            <div className="space-y-1">
                                <p className="font-medium">Simulated lead</p>
                                {lastLead.qualification_status && (
                                    <Badge tone="primary">
                                        {lastLead.qualification_status}
                                        {lastLead.score !== undefined ? ` (${lastLead.score}/100)` : ''}
                                    </Badge>
                                )}
                                {lastLead.summary && <p className="text-muted-foreground">{lastLead.summary}</p>}
                            </div>
                        )}
                        {lastHandoff && (
                            <div className="space-y-1">
                                <p className="font-medium">Simulated handoff</p>
                                <Badge tone="warning">{lastHandoff.urgency || 'normal'}</Badge>
                                <p className="text-muted-foreground">{lastHandoff.reason}</p>
                            </div>
                        )}
                    </div>
                )}

                {error && <p className="text-xs text-destructive">{error}</p>}

                <div className="flex gap-2">
                    <Input
                        value={draft}
                        placeholder="Ask about pricing, policies, or ask for a human..."
                        onChange={(event) => setDraft(event.target.value)}
                        onKeyDown={(event) => {
                            if (event.key === 'Enter' && !event.shiftKey) {
                                event.preventDefault();
                                void send();
                            }
                        }}
                    />
                    <Button tone="primary" icon={<Send />} loading={sending} onClick={() => void send()}>
                        Send
                    </Button>
                </div>
                <div className="flex justify-between">
                    <Button size="sm" tone="ghost" onClick={() => setTurns([])}>
                        Reset
                    </Button>
                    <Button size="sm" tone="ghost" onClick={onClose}>
                        Close
                    </Button>
                </div>
            </div>
        </Dialog>
    );
}

function AgentForm({
    draft,
    members,
    cadences,
    eventTriggers,
    onClose,
}: {
    draft: Draft;
    members: Props['members'];
    cadences: Cadence[];
    eventTriggers: string[];
    onClose: () => void;
}) {
    const form = useForm({
        kind: draft.kind,
        name: draft.name,
        instructions: draft.instructions,
        owner_id: draft.owner_id ?? '',
        cadence: draft.cadence,
        run_hour: draft.run_hour,
        run_weekday: draft.run_weekday ?? 1,
        applies_changes: draft.applies_changes,
        change_mode: draft.change_mode ?? (draft.applies_changes ? 'do' : 'ask'),
        message_mode: draft.message_mode ?? (draft.applies_changes ? 'do' : 'ask'),
        event_trigger: draft.event_trigger ?? '',
        enabled: draft.enabled,
        budget: draft.budget_minor === null ? '' : (draft.budget_minor / 100).toFixed(2),
    });
    const custom = draft.kind === 'custom';
    const needsOwner = draft.kind === 'custom' || draft.kind === 'hygiene';
    const scheduled = draft.kind !== 'followup';

    const submit = () => {
        form.transform((data) => ({
            ...data,
            owner_id: data.owner_id || null,
            run_weekday: data.cadence === 'weekly' ? Number(data.run_weekday) : null,
            run_hour: Number(data.run_hour),
            budget: data.budget || null,
            event_trigger: data.event_trigger || null,
        }));
        const options = { preserveScroll: true, onSuccess: onClose };
        if (draft.id) form.put(`/agents/${draft.id}`, options);
        else form.post('/agents', options);
    };

    return (
        <Dialog open onClose={onClose} title={draft.id ? `Edit ${draft.name}` : 'Set up an agent'}>
            <form
                className="grid gap-3"
                onSubmit={(event) => {
                    event.preventDefault();
                    submit();
                }}
            >
                <Field label="Name" error={form.errors.name}>
                    <Input
                        value={form.data.name}
                        placeholder="Closing watch"
                        onChange={(event) => form.setData('name', event.target.value)}
                    />
                </Field>
                <Field
                    label={custom ? 'What it should do' : 'Extra instructions'}
                    error={form.errors.instructions}
                    hint={
                        custom
                            ? 'Plain words, as you would brief a colleague. It can search, read and change records, and draft messages.'
                            : 'Optional. Anything this workspace wants it to weigh or leave out.'
                    }
                >
                    <Textarea
                        rows={custom ? 5 : 3}
                        value={form.data.instructions}
                        placeholder={
                            custom
                                ? 'Every Monday, find deals expected to close this month with no meeting booked, and plan a call with each owner.'
                                : 'Put customers waiting for a reply first.'
                        }
                        onChange={(event) => form.setData('instructions', event.target.value)}
                    />
                </Field>
                {needsOwner && (
                    <Field
                        label="Works for"
                        error={form.errors.owner_id}
                        hint="It acts with this person's access, and its suggestions wait for them."
                    >
                        <Select
                            value={form.data.owner_id}
                            onChange={(event) => form.setData('owner_id', event.target.value)}
                        >
                            <option value="">Pick someone</option>
                            {members.map((member) => (
                                <option key={member.id} value={member.id}>
                                    {member.label}
                                </option>
                            ))}
                        </Select>
                    </Field>
                )}
                {custom && (
                    <Field label="Run when" error={form.errors.event_trigger}>
                        <Select
                            value={form.data.event_trigger}
                            onChange={(event) => form.setData('event_trigger', event.target.value)}
                        >
                            <option value="">On a schedule</option>
                            {eventTriggers.map((trigger) => (
                                <option key={trigger} value={trigger}>
                                    {trigger.replaceAll('.', ' ').replaceAll('_', ' ')}
                                </option>
                            ))}
                        </Select>
                    </Field>
                )}
                {scheduled && !form.data.event_trigger && (
                    <div className="grid gap-3 sm:grid-cols-3">
                        <Field label="Runs" error={form.errors.cadence}>
                            <Select
                                value={form.data.cadence}
                                onChange={(event) => form.setData('cadence', event.target.value as Cadence)}
                            >
                                {cadences.map((cadence) => (
                                    <option key={cadence} value={cadence}>
                                        {cadenceLabels[cadence]}
                                    </option>
                                ))}
                            </Select>
                        </Field>
                        {form.data.cadence === 'weekly' && (
                            <Field label="On" error={form.errors.run_weekday}>
                                <Select
                                    value={form.data.run_weekday}
                                    onChange={(event) => form.setData('run_weekday', Number(event.target.value))}
                                >
                                    {weekdays.map((day, index) => (
                                        <option key={day} value={index + 1}>
                                            {day}
                                        </option>
                                    ))}
                                </Select>
                            </Field>
                        )}
                        {form.data.cadence !== 'hourly' && (
                            <Field label="At" error={form.errors.run_hour}>
                                <Select
                                    value={form.data.run_hour}
                                    onChange={(event) => form.setData('run_hour', Number(event.target.value))}
                                >
                                    {Array.from({ length: 24 }, (_, hour) => (
                                        <option key={hour} value={hour}>
                                            {String(hour).padStart(2, '0')}:00
                                        </option>
                                    ))}
                                </Select>
                            </Field>
                        )}
                    </div>
                )}
                <Field
                    label="Monthly budget in dollars"
                    error={form.errors.budget}
                    hint="It stops for the month once its AI use reaches this. Leave empty for no cap of its own."
                >
                    <Input
                        inputMode="decimal"
                        value={form.data.budget}
                        placeholder="5.00"
                        onChange={(event) => form.setData('budget', event.target.value)}
                    />
                </Field>
                {draft.kind !== 'brief' && (
                    <div className="grid gap-3 sm:grid-cols-2">
                        {(['change_mode', 'message_mode'] as const).map((key) => (
                            <Field
                                key={key}
                                label={key === 'change_mode' ? 'Record changes' : 'Messages'}
                                error={form.errors[key]}
                            >
                                <Select
                                    value={form.data[key]}
                                    onChange={(event) => form.setData(key, event.target.value as ApprovalMode)}
                                >
                                    <option value="suggest">Suggest in the report</option>
                                    <option value="ask">Ask for approval</option>
                                    <option value="do">Apply when workspace allows</option>
                                </Select>
                            </Field>
                        ))}
                    </div>
                )}
                <label className="flex items-center gap-2 text-sm">
                    <input
                        type="checkbox"
                        checked={form.data.enabled}
                        onChange={(event) => form.setData('enabled', event.target.checked)}
                    />
                    On
                </label>
                {form.errors.kind && <p className="text-xs text-destructive">{form.errors.kind}</p>}
                <div className="flex justify-end gap-2">
                    <Button type="button" tone="ghost" onClick={onClose}>
                        Cancel
                    </Button>
                    <Button type="submit" tone="primary" loading={form.processing}>
                        Save
                    </Button>
                </div>
            </form>
        </Dialog>
    );
}
