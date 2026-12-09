import { Head, router, useForm } from '@inertiajs/react';
import { Copy, Pause, Pencil, Play, Plus, Trash2, Workflow, X, Zap } from 'lucide-react';
import { useState } from 'react';
import { SmsLengthHint } from '@/components/messages';
import {
    Badge,
    Button,
    Dialog,
    Empty,
    Field,
    Input,
    PageHeader,
    Panel,
    RowActions,
    Select,
    Textarea,
    cx,
} from '@/components/ui';
import { ago } from '@/lib/format';
import { useShared, useTenant } from '@/layouts';
import type { CustomField, Lookups, Tag } from '@/types';

type Condition = {
    field: string;
    operator: string;
    value: string | null;
};

type Action = {
    kind: string;
    delay_minutes: number;
    subject: string | null;
    body: string | null;
    assignee_id: string | null;
    stage_id: string | null;
    tag_id: string | null;
    sequence_id: string | null;
    object_type_id: string | null;
    field: string | null;
    value: string | null;
    due_in_days: number | null;
};

interface Automation {
    id: string;
    name: string;
    trigger: string;
    active: boolean;
    run_count: number;
    last_run_at: string | null;
    conditions?: Condition[];
    actions?: Action[];
}

type Step = {
    wait_days: number;
    channel: 'email' | 'whatsapp' | 'sms' | 'task';
    subject: string | null;
    body: string;
    written_by_ai?: boolean;
};

interface Sequence {
    id: string;
    name: string;
    active: boolean;
    stop_on_reply: boolean;
    steps?: Step[];
}

interface Run {
    id: string;
    automation_id: string;
    entity: string;
    record_id: string;
    status: 'succeeded' | 'skipped' | 'failed';
    detail: string | null;
    ran_at: string;
}

interface Props {
    automations: Automation[];
    runs: Run[];
    sequences: Sequence[];
    counts: Array<{ sequence_id: string; status: string; total: number }>;
    triggers: string[];
    operators: string[];
    kinds: string[];
    lookups: Lookups;
    tags: Tag[];
    fields: CustomField[];
    can_manage: boolean;
}

const triggerLabels: Record<string, string> = {
    'deal.created': 'A deal is created',
    'deal.stage_changed': 'A deal moves stage',
    'deal.won': 'A deal is won',
    'deal.lost': 'A deal is lost',
    'deal.reassigned': 'A deal changes owner',
    'deal.rotting': 'A deal sits too long in its stage',
    'deal.updated': 'A deal is edited',
    'contact.created': 'A contact is added',
    'company.created': 'A company is added',
    'partner.created': 'A partner is added',
    'activity.overdue': 'A task becomes overdue',
    'message.received': 'A message comes in',
    'quote.accepted': 'A quote is accepted',
    'quote.declined': 'A quote is declined',
};

const operatorLabels: Record<string, string> = {
    equals: 'is',
    not_equals: 'is not',
    contains: 'contains',
    greater_than: 'is more than',
    less_than: 'is less than',
    is_set: 'is set',
    is_not_set: 'is empty',
    changed: 'changed',
    changed_to: 'changed to',
};

const kindLabels: Record<string, string> = {
    create_task: 'Create a task',
    create_object: 'Create a linked custom record',
    send_email: 'Send an email to the contact',
    send_whatsapp: 'Send a WhatsApp to the contact',
    send_sms: 'Send an SMS to the contact',
    notify_owner: 'Email the owner',
    notify_team: 'Post to the team Telegram',
    assign_owner: 'Assign an owner',
    add_tag: 'Add a tag',
    set_stage: 'Move the deal to a stage',
    set_field: 'Set a custom field',
    enroll_sequence: 'Enroll the contact in a sequence',
    ai_summary: 'Write an AI summary note',
    ai_draft: 'Draft an AI reply for review',
};

const commonFields = [
    'pipeline_stage_id',
    'owner_id',
    'status',
    'value_minor',
    'title',
    'channel',
    'direction',
    'kind',
    'partner_id',
    'company_id',
];

const blankAction = (kind = 'create_task'): Action => ({
    kind,
    delay_minutes: 0,
    subject: null,
    body: null,
    assignee_id: null,
    stage_id: null,
    tag_id: null,
    sequence_id: null,
    object_type_id: null,
    field: null,
    value: null,
    due_in_days: kind === 'create_task' ? 1 : null,
});

export default function Automations(props: Props) {
    const [editing, setEditing] = useState<Automation | 'new' | null>(null);
    const [sequence, setSequence] = useState<Sequence | 'new' | null>(null);
    const names = new Map(props.automations.map((automation) => [automation.id, automation.name]));
    const count = (id: string, status: string) =>
        props.counts.find((entry) => entry.sequence_id === id && entry.status === status)?.total ?? 0;

    return (
        <>
            <Head title="Automations" />
            <PageHeader
                eyebrow="Workflow"
                title="Automations"
                actions={
                    props.can_manage && (
                        <>
                            <Button icon={<Plus />} onClick={() => setSequence('new')}>
                                Sequence
                            </Button>
                            <Button tone="primary" icon={<Plus />} onClick={() => setEditing('new')}>
                                Automation
                            </Button>
                        </>
                    )
                }
            />
            <div className="grid gap-4 p-4 sm:p-6 xl:grid-cols-[1fr_24rem]">
                <div className="min-w-0 space-y-4">
                    <Panel title="Automations" flush note="When something happens, do this">
                        {props.automations.length === 0 ? (
                            <Empty title="No automations yet">
                                Create a task when a deal reaches proposal, nudge owners when deals go quiet, or reply
                                to new WhatsApp leads.
                            </Empty>
                        ) : (
                            <ul>
                                {props.automations.map((automation) => (
                                    <li
                                        key={automation.id}
                                        className="flex items-center gap-3 border-b border-rule px-4 py-3 last:border-0"
                                    >
                                        <Zap
                                            className={cx(
                                                'size-4',
                                                automation.active ? 'text-primary' : 'text-muted-foreground',
                                            )}
                                        />
                                        <div className="min-w-0 flex-1">
                                            <p className="text-sm font-medium">
                                                {automation.name} {!automation.active && <Badge>paused</Badge>}
                                            </p>
                                            <p className="truncate text-xs text-muted-foreground">
                                                {triggerLabels[automation.trigger] ?? automation.trigger}
                                                {(automation.conditions?.length ?? 0) > 0 &&
                                                    `, if ${automation.conditions?.length} conditions hold`}
                                                {', then '}
                                                {(automation.actions ?? [])
                                                    .map((action) => kindLabels[action.kind]?.toLowerCase())
                                                    .join(', ')}
                                            </p>
                                        </div>
                                        <span className="figure text-xs text-muted-foreground">
                                            {automation.run_count} runs
                                            {automation.last_run_at && `, last ${ago(automation.last_run_at)}`}
                                        </span>
                                        {props.can_manage && (
                                            <RowActions
                                                label={`Actions for ${automation.name}`}
                                                actions={[
                                                    {
                                                        label: 'Edit',
                                                        icon: Pencil,
                                                        onSelect: () => setEditing(automation),
                                                    },
                                                    {
                                                        label: automation.active ? 'Pause' : 'Resume',
                                                        icon: automation.active ? Pause : Play,
                                                        onSelect: () =>
                                                            router.put(
                                                                `/automations/${automation.id}`,
                                                                {
                                                                    name: automation.name,
                                                                    trigger: automation.trigger,
                                                                    active: !automation.active,
                                                                    conditions: automation.conditions ?? [],
                                                                    actions: automation.actions ?? [],
                                                                },
                                                                { preserveScroll: true },
                                                            ),
                                                    },
                                                    {
                                                        label: 'Duplicate',
                                                        icon: Copy,
                                                        onSelect: () =>
                                                            router.post(
                                                                '/automations',
                                                                {
                                                                    name: `${automation.name} (copy)`.slice(0, 128),
                                                                    trigger: automation.trigger,
                                                                    active: false,
                                                                    conditions: automation.conditions ?? [],
                                                                    actions: automation.actions ?? [],
                                                                },
                                                                { preserveScroll: true },
                                                            ),
                                                    },
                                                    {
                                                        label: 'Delete',
                                                        icon: Trash2,
                                                        destructive: true,
                                                        onSelect: () =>
                                                            router.delete(`/automations/${automation.id}`, {
                                                                preserveScroll: true,
                                                            }),
                                                        confirm: {
                                                            title: `Delete ${automation.name}?`,
                                                            description:
                                                                'It stops running. It moves to Settings, Deleted, where you can restore it.',
                                                            confirmLabel: 'Delete',
                                                        },
                                                    },
                                                ]}
                                            />
                                        )}
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>

                    <Panel title="Sequences" flush note="Timed follow-ups that stop when they reply">
                        {props.sequences.length === 0 ? (
                            <Empty title="No sequences yet">
                                A sequence sends a series of emails, WhatsApps, SMS or tasks over days.
                            </Empty>
                        ) : (
                            <ul>
                                {props.sequences.map((item) => (
                                    <li
                                        key={item.id}
                                        className="flex items-center gap-3 border-b border-rule px-4 py-3 last:border-0"
                                    >
                                        <Workflow className="size-4 text-muted-foreground" />
                                        <div className="min-w-0 flex-1">
                                            <p className="text-sm font-medium">
                                                {item.name} {!item.active && <Badge>paused</Badge>}
                                            </p>
                                            <p className="text-xs text-muted-foreground">
                                                {item.steps?.length ?? 0} steps - {count(item.id, 'active')} active,{' '}
                                                {count(item.id, 'completed')} completed, {count(item.id, 'stopped')}{' '}
                                                stopped
                                            </p>
                                        </div>
                                        {props.can_manage && (
                                            <RowActions
                                                label={`Actions for ${item.name}`}
                                                actions={[
                                                    { label: 'Edit', icon: Pencil, onSelect: () => setSequence(item) },
                                                    {
                                                        label: item.active ? 'Pause' : 'Resume',
                                                        icon: item.active ? Pause : Play,
                                                        onSelect: () =>
                                                            router.put(
                                                                `/sequences/${item.id}`,
                                                                {
                                                                    name: item.name,
                                                                    active: !item.active,
                                                                    stop_on_reply: item.stop_on_reply,
                                                                    steps: item.steps ?? [],
                                                                },
                                                                { preserveScroll: true },
                                                            ),
                                                    },
                                                    {
                                                        label: 'Delete',
                                                        icon: Trash2,
                                                        destructive: true,
                                                        onSelect: () =>
                                                            router.delete(`/sequences/${item.id}`, {
                                                                preserveScroll: true,
                                                            }),
                                                        confirm: {
                                                            title: `Delete ${item.name}?`,
                                                            description:
                                                                'Nobody new is enrolled and pending steps stop. It moves to Settings, Deleted, where you can restore it.',
                                                            confirmLabel: 'Delete',
                                                        },
                                                    },
                                                ]}
                                            />
                                        )}
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>
                </div>
                <aside>
                    <Panel title="Recent runs" flush>
                        {props.runs.length === 0 ? (
                            <Empty title="Nothing has run yet" />
                        ) : (
                            <ul>
                                {props.runs.map((run) => (
                                    <li key={run.id} className="border-b border-rule px-4 py-2.5 last:border-0">
                                        <p className="flex items-center justify-between gap-2 text-sm">
                                            <span className="truncate">
                                                {names.get(run.automation_id) ?? 'Removed automation'}
                                            </span>
                                            <Badge
                                                tone={
                                                    run.status === 'succeeded'
                                                        ? 'success'
                                                        : run.status === 'failed'
                                                          ? 'destructive'
                                                          : 'neutral'
                                                }
                                            >
                                                {run.status}
                                            </Badge>
                                        </p>
                                        {run.detail && (
                                            <p className="truncate text-xs text-muted-foreground" title={run.detail}>
                                                {run.detail}
                                            </p>
                                        )}
                                        <p className="figure text-[11px] text-muted-foreground">
                                            {run.entity} - {ago(run.ran_at)}
                                        </p>
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>
                </aside>
            </div>

            <Dialog
                open={editing !== null}
                onClose={() => setEditing(null)}
                title={editing === 'new' ? 'New automation' : 'Edit automation'}
                wide
            >
                {editing !== null && (
                    <AutomationForm
                        automation={editing === 'new' ? null : editing}
                        {...props}
                        onDone={() => setEditing(null)}
                    />
                )}
            </Dialog>
            <Dialog
                open={sequence !== null}
                onClose={() => setSequence(null)}
                title={sequence === 'new' ? 'New sequence' : 'Edit sequence'}
                wide
            >
                {sequence !== null && (
                    <SequenceForm sequence={sequence === 'new' ? null : sequence} onDone={() => setSequence(null)} />
                )}
            </Dialog>
        </>
    );
}

function AutomationForm({
    automation,
    onDone,
    ...props
}: Props & { automation: Automation | null; onDone: () => void }) {
    const tenant = useTenant();
    const { errors } = useShared();
    const form = useForm({
        name: automation?.name ?? '',
        trigger: automation?.trigger ?? props.triggers[0] ?? 'deal.created',
        active: automation?.active ?? true,
        conditions: (automation?.conditions ?? []) as Condition[],
        actions: (automation?.actions?.length ? automation.actions : [blankAction()]) as Action[],
    });
    const stages = props.lookups.pipelines.flatMap((pipeline) =>
        pipeline.stages.map((stage) => ({ id: stage.id, label: `${pipeline.name}: ${stage.name}` })),
    );

    const setCondition = (index: number, change: Partial<Condition>) =>
        form.setData(
            'conditions',
            form.data.conditions.map((condition, position) =>
                position === index ? { ...condition, ...change } : condition,
            ),
        );
    const setAction = (index: number, change: Partial<Action>) =>
        form.setData(
            'actions',
            form.data.actions.map((action, position) => (position === index ? { ...action, ...change } : action)),
        );

    const valueInput = (condition: Condition, index: number) => {
        if (condition.operator === 'is_set' || condition.operator === 'is_not_set' || condition.operator === 'changed')
            return null;
        if (condition.field === 'pipeline_stage_id') {
            return (
                <Select
                    value={condition.value ?? ''}
                    onChange={(event) => setCondition(index, { value: event.target.value })}
                >
                    <option value="">Pick a stage</option>
                    {stages.map((stage) => (
                        <option key={stage.id} value={stage.id}>
                            {stage.label}
                        </option>
                    ))}
                </Select>
            );
        }
        if (condition.field === 'owner_id') {
            return (
                <Select
                    value={condition.value ?? ''}
                    onChange={(event) => setCondition(index, { value: event.target.value })}
                >
                    <option value="">Pick someone</option>
                    {props.lookups.members.map((member) => (
                        <option key={member.id} value={member.id}>
                            {member.label}
                        </option>
                    ))}
                </Select>
            );
        }
        return (
            <Input
                placeholder="Value to compare"
                value={condition.value ?? ''}
                onChange={(event) => setCondition(index, { value: event.target.value })}
            />
        );
    };

    return (
        <form
            className="space-y-4"
            onSubmit={(event) => {
                event.preventDefault();
                const options = { preserveScroll: true, onSuccess: onDone };
                if (automation) form.put(`/automations/${automation.id}`, options);
                else form.post('/automations', options);
            }}
        >
            <div className="grid gap-3 sm:grid-cols-[1fr_1fr_auto]">
                <Field label="Name" error={form.errors.name}>
                    <Input
                        placeholder="Nudge owners on stalled deals"
                        autoFocus
                        value={form.data.name}
                        onChange={(event) => form.setData('name', event.target.value)}
                    />
                </Field>
                <Field label="When" error={form.errors.trigger}>
                    <Select value={form.data.trigger} onChange={(event) => form.setData('trigger', event.target.value)}>
                        {props.triggers
                            .filter((trigger) => tenant.partners || !trigger.startsWith('partner.'))
                            .map((trigger) => (
                                <option key={trigger} value={trigger}>
                                    {triggerLabels[trigger] ?? trigger}
                                </option>
                            ))}
                    </Select>
                </Field>
                <label className="flex items-center gap-2 self-end pb-2.5 text-sm">
                    <input
                        type="checkbox"
                        checked={form.data.active}
                        onChange={(event) => form.setData('active', event.target.checked)}
                    />
                    Active
                </label>
            </div>

            <section className="space-y-2">
                <h3 className="eyebrow">Only if</h3>
                {form.data.conditions.length === 0 && (
                    <p className="text-xs text-muted-foreground">Every time it happens.</p>
                )}
                {form.data.conditions.map((condition, index) => (
                    <div key={index} className="grid gap-2 sm:grid-cols-[1fr_9rem_1fr_auto]">
                        <Input
                            list="automation-fields"
                            placeholder="Field"
                            value={condition.field}
                            onChange={(event) => setCondition(index, { field: event.target.value })}
                        />
                        <Select
                            value={condition.operator}
                            onChange={(event) => setCondition(index, { operator: event.target.value })}
                        >
                            {props.operators.map((operator) => (
                                <option key={operator} value={operator}>
                                    {operatorLabels[operator]}
                                </option>
                            ))}
                        </Select>
                        {valueInput(condition, index) ?? <span />}
                        <Button
                            tone="ghost"
                            aria-label="Remove condition"
                            onClick={() =>
                                form.setData(
                                    'conditions',
                                    form.data.conditions.filter((_, position) => position !== index),
                                )
                            }
                        >
                            <X className="size-4" />
                        </Button>
                    </div>
                ))}
                <datalist id="automation-fields">
                    {commonFields
                        .filter((field) => tenant.partners || field !== 'partner_id')
                        .map((field) => (
                            <option key={field} value={field} />
                        ))}
                </datalist>
                <Button
                    size="sm"
                    tone="ghost"
                    icon={<Plus />}
                    onClick={() =>
                        form.setData('conditions', [
                            ...form.data.conditions,
                            { field: 'pipeline_stage_id', operator: 'changed_to', value: '' },
                        ])
                    }
                >
                    Add condition
                </Button>
            </section>

            <section className="space-y-3">
                <h3 className="eyebrow">Then</h3>
                {errors.actions && <p className="text-xs text-destructive">{errors.actions}</p>}
                {form.data.actions.map((action, index) => (
                    <div key={index} className="space-y-2 rounded-md border p-3">
                        <div className="flex gap-2">
                            <Select
                                value={action.kind}
                                onChange={(event) => setAction(index, { ...blankAction(event.target.value) })}
                            >
                                {props.kinds.map((kind) => (
                                    <option key={kind} value={kind}>
                                        {kindLabels[kind] ?? kind}
                                    </option>
                                ))}
                            </Select>
                            <Input
                                className="w-36"
                                inputMode="numeric"
                                aria-label="Delay in minutes"
                                placeholder="Delay, minutes"
                                value={action.delay_minutes || ''}
                                onChange={(event) =>
                                    setAction(index, { delay_minutes: Number(event.target.value) || 0 })
                                }
                            />
                            <Button
                                tone="ghost"
                                aria-label="Remove action"
                                onClick={() =>
                                    form.setData(
                                        'actions',
                                        form.data.actions.filter((_, position) => position !== index),
                                    )
                                }
                            >
                                <X className="size-4" />
                            </Button>
                        </div>
                        <ActionFields
                            action={action}
                            onChange={(change) => setAction(index, change)}
                            props={props}
                            stages={stages}
                        />
                        {errors[`actions.${index}`] && (
                            <p className="text-xs text-destructive">{errors[`actions.${index}`]}</p>
                        )}
                    </div>
                ))}
                <Button
                    size="sm"
                    tone="ghost"
                    icon={<Plus />}
                    onClick={() => form.setData('actions', [...form.data.actions, blankAction()])}
                >
                    Add action
                </Button>
                <p className="text-xs text-muted-foreground">
                    Write {'{{deal.title}}'}, {'{{contact.first_name}}'}, {'{{contact.name}}'}, {'{{company.name}}'} or{' '}
                    {'{{owner.name}}'} to fill in details.
                </p>
            </section>

            <div className="flex justify-end">
                <Button
                    type="submit"
                    tone="primary"
                    loading={form.processing}
                    disabled={!form.data.name.trim() || form.data.actions.length === 0}
                >
                    Save
                </Button>
            </div>
        </form>
    );
}

function ActionFields({
    action,
    onChange,
    props,
    stages,
}: {
    action: Action;
    onChange: (change: Partial<Action>) => void;
    props: Props;
    stages: Array<{ id: string; label: string }>;
}) {
    const subject = (label = 'Subject') => (
        <Input
            placeholder={label}
            value={action.subject ?? ''}
            onChange={(event) => onChange({ subject: event.target.value })}
        />
    );
    const body = (label = 'Message') => (
        <Textarea
            rows={3}
            placeholder={label}
            value={action.body ?? ''}
            onChange={(event) => onChange({ body: event.target.value })}
        />
    );
    const member = (empty: string) => (
        <Select
            value={action.assignee_id ?? ''}
            onChange={(event) => onChange({ assignee_id: event.target.value || null })}
        >
            <option value="">{empty}</option>
            {props.lookups.members.map((choice) => (
                <option key={choice.id} value={choice.id}>
                    {choice.label}
                </option>
            ))}
        </Select>
    );

    const { object_types } = useShared();
    const recordTypes = object_types ?? [];

    switch (action.kind) {
        case 'create_task':
            return (
                <div className="grid gap-2 sm:grid-cols-[1fr_12rem_9rem]">
                    {subject('Task')}
                    {member('The record owner')}
                    <label className="flex items-center gap-1.5 text-xs whitespace-nowrap text-muted-foreground">
                        Due in
                        <div className="w-16 shrink-0">
                            <Input
                                placeholder="1"
                                inputMode="numeric"
                                aria-label="Due in days"
                                className="text-center"
                                value={action.due_in_days ?? ''}
                                onChange={(event) =>
                                    onChange({
                                        due_in_days: event.target.value === '' ? null : Number(event.target.value),
                                    })
                                }
                            />
                        </div>
                        days
                    </label>
                    <div className="sm:col-span-3">{body('Notes')}</div>
                </div>
            );
        case 'create_object':
            return (
                <div className="grid gap-2 sm:grid-cols-[12rem_1fr_12rem]">
                    <Select
                        value={action.object_type_id ?? ''}
                        onChange={(event) => onChange({ object_type_id: event.target.value || null })}
                    >
                        <option value="">Pick a record type</option>
                        {recordTypes.map((type) => (
                            <option key={type.id} value={type.id}>
                                {type.singular}
                            </option>
                        ))}
                    </Select>
                    {subject('Record name (defaults to deal/record)')}
                    {member('The record owner')}
                    <div className="sm:col-span-3">{body('Notes')}</div>
                </div>
            );
        case 'send_email':
        case 'notify_owner':
        case 'notify_team':
            return (
                <>
                    {subject()}
                    {body()}
                </>
            );
        case 'send_whatsapp':
        case 'send_sms':
            return body();
        case 'assign_owner':
            return member('Whoever has the fewest open deals');
        case 'add_tag':
            return (
                <Select
                    value={action.tag_id ?? ''}
                    onChange={(event) => onChange({ tag_id: event.target.value || null })}
                >
                    <option value="">Pick a tag</option>
                    {props.tags.map((tag) => (
                        <option key={tag.id} value={tag.id}>
                            {tag.name}
                        </option>
                    ))}
                </Select>
            );
        case 'set_stage':
            return (
                <Select
                    value={action.stage_id ?? ''}
                    onChange={(event) => onChange({ stage_id: event.target.value || null })}
                >
                    <option value="">Pick a stage</option>
                    {stages.map((stage) => (
                        <option key={stage.id} value={stage.id}>
                            {stage.label}
                        </option>
                    ))}
                </Select>
            );
        case 'set_field':
            return (
                <div className="grid gap-2 sm:grid-cols-2">
                    <Select
                        value={action.field ?? ''}
                        onChange={(event) => onChange({ field: event.target.value || null })}
                    >
                        <option value="">Pick a field</option>
                        {props.fields.map((field) => (
                            <option key={field.id} value={field.key}>
                                {field.label} ({field.entity})
                            </option>
                        ))}
                    </Select>
                    <Input
                        placeholder="Value"
                        value={action.value ?? ''}
                        onChange={(event) => onChange({ value: event.target.value })}
                    />
                </div>
            );
        case 'enroll_sequence':
            return (
                <Select
                    value={action.sequence_id ?? ''}
                    onChange={(event) => onChange({ sequence_id: event.target.value || null })}
                >
                    <option value="">Pick a sequence</option>
                    {props.sequences.map((sequence) => (
                        <option key={sequence.id} value={sequence.id}>
                            {sequence.name}
                        </option>
                    ))}
                </Select>
            );
        case 'ai_summary':
        case 'ai_draft':
            return body('Instructions for the assistant (optional)');
    }

    return null;
}

function SequenceForm({ sequence, onDone }: { sequence: Sequence | null; onDone: () => void }) {
    const { errors } = useShared();
    const form = useForm({
        name: sequence?.name ?? '',
        active: sequence?.active ?? true,
        stop_on_reply: sequence?.stop_on_reply ?? true,
        steps: (sequence?.steps?.length
            ? sequence.steps
            : [{ wait_days: 0, channel: 'email', subject: '', body: '' }]) as Step[],
    });
    const setStep = (index: number, change: Partial<Step>) =>
        form.setData(
            'steps',
            form.data.steps.map((step, position) => (position === index ? { ...step, ...change } : step)),
        );

    return (
        <form
            className="space-y-4"
            onSubmit={(event) => {
                event.preventDefault();
                const options = { preserveScroll: true, onSuccess: onDone };
                if (sequence) form.put(`/sequences/${sequence.id}`, options);
                else form.post('/sequences', options);
            }}
        >
            <div className="grid gap-3 sm:grid-cols-[1fr_auto_auto]">
                <Field label="Name" error={form.errors.name}>
                    <Input
                        placeholder="New lead follow-up"
                        autoFocus
                        value={form.data.name}
                        onChange={(event) => form.setData('name', event.target.value)}
                    />
                </Field>
                <label className="flex items-center gap-2 self-end pb-2.5 text-sm">
                    <input
                        type="checkbox"
                        checked={form.data.active}
                        onChange={(event) => form.setData('active', event.target.checked)}
                    />
                    Active
                </label>
                <label className="flex items-center gap-2 self-end pb-2.5 text-sm">
                    <input
                        type="checkbox"
                        checked={form.data.stop_on_reply}
                        onChange={(event) => form.setData('stop_on_reply', event.target.checked)}
                    />
                    Stop when they reply
                </label>
            </div>
            {form.data.steps.map((step, index) => (
                <div key={index} className="space-y-2 rounded-md border p-3">
                    <div className="flex items-center gap-2">
                        <span className="eyebrow shrink-0 whitespace-nowrap">Step {index + 1}</span>
                        <div className="w-16 shrink-0">
                            <Input
                                placeholder="0"
                                className="text-center"
                                inputMode="numeric"
                                aria-label="Wait days"
                                value={step.wait_days}
                                onChange={(event) => setStep(index, { wait_days: Number(event.target.value) || 0 })}
                            />
                        </div>
                        <span className="min-w-0 flex-1 text-xs text-muted-foreground">
                            days {index === 0 ? 'after enrolling' : 'after the last step'}
                        </span>
                        <div className="w-36 shrink-0">
                            <Select
                                value={step.channel}
                                onChange={(event) => setStep(index, { channel: event.target.value as Step['channel'] })}
                            >
                                <option value="email">Email</option>
                                <option value="whatsapp">WhatsApp</option>
                                <option value="sms">SMS</option>
                                <option value="task">Task for me</option>
                            </Select>
                        </div>
                        <Button
                            tone="ghost"
                            aria-label="Remove step"
                            onClick={() =>
                                form.setData(
                                    'steps',
                                    form.data.steps.filter((_, position) => position !== index),
                                )
                            }
                        >
                            <X className="size-4" />
                        </Button>
                    </div>
                    {step.channel !== 'task' && (
                        <label className="flex items-start gap-2 text-xs">
                            <input
                                type="checkbox"
                                className="mt-0.5"
                                checked={step.written_by_ai ?? false}
                                onChange={(event) => setStep(index, { written_by_ai: event.target.checked })}
                            />
                            <span>
                                The assistant writes this one for each contact
                                <span className="block text-muted-foreground">
                                    Describe what it should say; the follow-up writer agent turns it into a message from
                                    the contact's history.
                                </span>
                            </span>
                        </label>
                    )}
                    {(step.channel === 'task' || (step.channel === 'email' && !step.written_by_ai)) && (
                        <Input
                            placeholder={step.channel === 'task' ? 'Task' : 'Subject'}
                            value={step.subject ?? ''}
                            onChange={(event) => setStep(index, { subject: event.target.value })}
                        />
                    )}
                    <Textarea
                        rows={3}
                        placeholder={
                            step.written_by_ai && step.channel !== 'task'
                                ? 'What it should say, such as: thank them for the call and ask which date suits them for a demo'
                                : 'Message'
                        }
                        value={step.body}
                        onChange={(event) => setStep(index, { body: event.target.value })}
                    />
                    {step.channel === 'sms' && !step.written_by_ai && <SmsLengthHint text={step.body} />}
                    {(errors[`steps.${index}.subject`] || errors[`steps.${index}.body`]) && (
                        <p className="text-xs text-destructive">
                            {errors[`steps.${index}.subject`] ?? errors[`steps.${index}.body`]}
                        </p>
                    )}
                </div>
            ))}
            <Button
                size="sm"
                tone="ghost"
                icon={<Plus />}
                onClick={() =>
                    form.setData('steps', [
                        ...form.data.steps,
                        { wait_days: 2, channel: 'email', subject: '', body: '' },
                    ])
                }
            >
                Add step
            </Button>
            <div className="flex justify-end">
                <Button
                    type="submit"
                    tone="primary"
                    loading={form.processing}
                    disabled={!form.data.name.trim() || form.data.steps.length === 0}
                >
                    Save
                </Button>
            </div>
        </form>
    );
}
