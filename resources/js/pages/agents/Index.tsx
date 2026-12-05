import { Head, Link, router, useForm } from '@inertiajs/react';
import { Bot, Pencil, Play, Plus, Trash2 } from 'lucide-react';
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
import { SettingsTabs, useTenant } from '@/layouts';

type AgentKind = 'custom' | 'brief' | 'hygiene' | 'followup';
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

export default function Agents({ agents, available, runs, members, cadences, event_triggers, ai }: Props) {
    const tenant = useTenant();
    const [editing, setEditing] = useState<Draft | null>(null);
    const named = Object.fromEntries(agents.map((agent) => [agent.id, agent.name]));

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
                <Panel
                    title="Agents"
                    note={`${dollars(ai.spent)} spent on AI this month${ai.budget_minor !== null ? ` of ${dollars(ai.budget_minor / 100)}` : ''}`}
                    flush
                >
                    {agents.length === 0 ? (
                        <Empty title="No agents yet">
                            Turn on one of the ready-made agents below, or write your own.
                        </Empty>
                    ) : (
                        <ul className="divide-y">
                            {agents.map((agent) => (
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
            {editing && (
                <AgentForm
                    draft={editing}
                    members={members}
                    cadences={cadences}
                    eventTriggers={event_triggers}
                    onClose={() => setEditing(null)}
                />
            )}
        </>
    );
}

function AgentRow({ agent, onEdit }: { agent: Agent; onEdit: () => void }) {
    const save = (changes: Partial<Draft>) =>
        router.put(
            `/agents/${agent.id}`,
            {
                ...draftOf(agent),
                budget: agent.budget_minor === null ? null : (agent.budget_minor / 100).toFixed(2),
                ...changes,
            },
            { preserveScroll: true },
        );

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
