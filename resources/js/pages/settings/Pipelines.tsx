import { Head, router, useForm, usePage } from '@inertiajs/react';
import { Archive, ArrowDown, ArrowUp, Check, ExternalLink, Pencil, Plus, Sparkles, X } from 'lucide-react';
import { useState } from 'react';
import { Badge, Button, Field, FieldAction, Input, PageHeader, Panel, RowActions, Textarea, cx } from '@/components/ui';
import { RequestError, postJSON } from '@/lib/http';
import { SettingsTabs, useTenant } from '@/layouts';
import type { CloseReason, PipelineStage } from '@/types';

const stageGrid = 'grid grid-cols-[1.25rem_1fr_5rem_6rem_3.5rem_11rem] items-center gap-2 px-3';

interface PipelineRow {
    id: string;
    name: string;
    stages: Array<PipelineStage & { open_deals: number }>;
}

export default function PipelineSettings({
    pipelines,
    close_reasons,
    ai_ready,
}: {
    pipelines: PipelineRow[];
    close_reasons: CloseReason[];
    ai_ready: boolean;
}) {
    const tenant = useTenant();
    const canManage = tenant.role !== 'member';
    const create = useForm({ name: '' });
    const errors = usePage().props.errors as Record<string, string>;

    return (
        <>
            <Head title="Pipelines" />
            <PageHeader eyebrow={tenant.name} title="Settings">
                <SettingsTabs current="pipelines" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                {(errors.pipeline || errors.stage || errors.stage_ids) && (
                    <p className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive">
                        {errors.pipeline ?? errors.stage ?? errors.stage_ids}
                    </p>
                )}
                {canManage && ai_ready && <AssistantSetup fresh={pipelines.length === 1} />}
                {pipelines.map((pipeline) => (
                    <PipelineCard
                        key={pipeline.id}
                        pipeline={pipeline}
                        canManage={canManage}
                        removable={pipelines.length > 1}
                    />
                ))}
                {canManage && (
                    <Panel title="New pipeline">
                        <form
                            className="grid gap-3 sm:grid-cols-[1fr_auto] sm:items-start"
                            onSubmit={(event) => {
                                event.preventDefault();
                                create.post('/pipelines', {
                                    preserveScroll: true,
                                    onSuccess: () => create.reset(),
                                });
                            }}
                        >
                            <Field
                                label="Name"
                                error={create.errors.name}
                                hint="Starts with the default stages; rename them as you like"
                            >
                                <Input
                                    placeholder="Onboarding, Renewals"
                                    value={create.data.name}
                                    onChange={(event) => create.setData('name', event.target.value)}
                                />
                            </Field>
                            <FieldAction>
                                <Button type="submit" tone="primary" icon={<Plus />} loading={create.processing}>
                                    Add
                                </Button>
                            </FieldAction>
                        </form>
                    </Panel>
                )}
                <CloseReasons reasons={close_reasons} canManage={canManage} />
            </div>
        </>
    );
}

function CloseReasons({ reasons, canManage }: { reasons: CloseReason[]; canManage: boolean }) {
    return (
        <Panel title="Win and loss reasons" note="Offered when a deal closes, and grouped in reports">
            {reasons.length === 0 ? (
                <div className="flex flex-wrap items-center justify-between gap-3">
                    <p className="text-sm text-muted-foreground">No reasons yet. People can still type their own.</p>
                    {canManage && (
                        <Button
                            size="sm"
                            icon={<Plus />}
                            onClick={() => router.post('/close-reasons/usual', {}, { preserveScroll: true })}
                        >
                            Add the usual reasons
                        </Button>
                    )}
                </div>
            ) : (
                <div className="grid gap-4 sm:grid-cols-2">
                    {(['won', 'lost'] as const).map((outcome) => (
                        <ReasonList
                            key={outcome}
                            outcome={outcome}
                            reasons={reasons.filter((reason) => reason.outcome === outcome)}
                            canManage={canManage}
                        />
                    ))}
                </div>
            )}
        </Panel>
    );
}

function ReasonList({
    outcome,
    reasons,
    canManage,
}: {
    outcome: 'won' | 'lost';
    reasons: CloseReason[];
    canManage: boolean;
}) {
    const form = useForm({ outcome, label: '' });

    return (
        <div className="space-y-2">
            <p className="eyebrow">{outcome === 'won' ? 'Won because' : 'Lost because'}</p>
            <ul className="divide-y rounded-md border">
                {reasons.map((reason) => (
                    <li key={reason.id} className="flex items-center gap-2 px-3 py-1.5 text-sm">
                        <span className="flex-1">{reason.label}</span>
                        {canManage && (
                            <Button
                                size="sm"
                                tone="ghost"
                                icon={<X />}
                                aria-label={`Remove ${reason.label}`}
                                onClick={() => router.delete(`/close-reasons/${reason.id}`, { preserveScroll: true })}
                            />
                        )}
                    </li>
                ))}
                {reasons.length === 0 && <li className="px-3 py-2 text-sm text-muted-foreground">None yet.</li>}
            </ul>
            {canManage && (
                <form
                    className="flex gap-2"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post('/close-reasons', { preserveScroll: true, onSuccess: () => form.reset('label') });
                    }}
                >
                    <Input
                        value={form.data.label}
                        placeholder={outcome === 'won' ? 'Faster delivery' : 'Lost to a cheaper quote'}
                        aria-invalid={!!form.errors.label}
                        onChange={(event) => form.setData('label', event.target.value)}
                    />
                    <Button type="submit" icon={<Plus />} loading={form.processing} disabled={!form.data.label.trim()}>
                        Add
                    </Button>
                </form>
            )}
            {form.errors.label && <p className="text-xs text-destructive">{form.errors.label}</p>}
        </div>
    );
}

interface Plan {
    pipelines: Array<{ name: string; stages: Array<{ name: string; probability: number; rot_days: number }> }>;
    fields: Array<{ entity: 'deal' | 'contact' | 'company'; label: string; kind: string; options: string[] }>;
    tags: string[];
}

function AssistantSetup({ fresh }: { fresh: boolean }) {
    const [description, setDescription] = useState('');
    const [plan, setPlan] = useState<Plan | null>(null);
    const [skipped, setSkipped] = useState<string[]>([]);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const toggle = (key: string) =>
        setSkipped((current) => (current.includes(key) ? current.filter((entry) => entry !== key) : [...current, key]));

    const propose = async () => {
        setBusy(true);
        setError(null);
        try {
            setPlan(await postJSON<Plan>('/setup/plan', { description }));
            setSkipped([]);
        } catch (failure) {
            setError(failure instanceof RequestError ? failure.message : 'The assistant could not propose a setup.');
        } finally {
            setBusy(false);
        }
    };

    const apply = () => {
        if (!plan) return;
        router.post(
            '/setup',
            {
                plan: {
                    pipelines: plan.pipelines.filter((_, index) => !skipped.includes(`pipeline-${index}`)),
                    fields: plan.fields.filter((_, index) => !skipped.includes(`field-${index}`)),
                    tags: plan.tags.filter((_, index) => !skipped.includes(`tag-${index}`)),
                },
            },
            { preserveScroll: true, onSuccess: () => setPlan(null) },
        );
    };

    const Item = ({ id, children }: { id: string; children: React.ReactNode }) => (
        <label className="flex items-start gap-2 text-sm">
            <input type="checkbox" className="mt-1" checked={!skipped.includes(id)} onChange={() => toggle(id)} />
            <span className="min-w-0 flex-1">{children}</span>
        </label>
    );

    return (
        <Panel
            title={
                <span className="flex items-center gap-1.5">
                    <Sparkles className="size-3.5 text-primary" /> Set up with the assistant
                </span>
            }
            note={
                fresh
                    ? 'Describe the business; the first pipeline replaces the default while it has no deals'
                    : 'Describe the business; new pipelines are added beside yours'
            }
        >
            <div className="space-y-3">
                <Field label="What does the business sell, and to whom?" error={error ?? undefined}>
                    <Textarea
                        rows={3}
                        value={description}
                        placeholder="We install solar for homes and businesses around Nairobi. Homes buy in a week after a site visit; businesses take months and need a proposal."
                        onChange={(event) => setDescription(event.target.value)}
                    />
                </Field>
                <div className="flex justify-end">
                    <Button
                        icon={<Sparkles />}
                        loading={busy}
                        disabled={!description.trim()}
                        onClick={() => void propose()}
                    >
                        {plan ? 'Propose again' : 'Propose a setup'}
                    </Button>
                </div>
                {plan && (
                    <div className="space-y-4 border-t pt-3">
                        <div className="space-y-2">
                            <p className="eyebrow">Pipelines</p>
                            {plan.pipelines.map((pipeline, index) => (
                                <Item key={pipeline.name} id={`pipeline-${index}`}>
                                    <span className="font-medium">{pipeline.name}</span>
                                    <span className="mt-1 flex flex-wrap gap-1">
                                        {pipeline.stages.map((stage) => (
                                            <Badge key={stage.name}>
                                                {stage.name} {stage.probability}%
                                            </Badge>
                                        ))}
                                    </span>
                                </Item>
                            ))}
                        </div>
                        {plan.fields.length > 0 && (
                            <div className="space-y-2">
                                <p className="eyebrow">Custom fields</p>
                                {plan.fields.map((field, index) => (
                                    <Item key={`${field.entity}-${field.label}`} id={`field-${index}`}>
                                        {field.label}{' '}
                                        <span className="text-xs text-muted-foreground">
                                            on {field.entity}s, {field.kind.replace('_', ' ')}
                                            {field.options.length > 0 && `: ${field.options.join(', ')}`}
                                        </span>
                                    </Item>
                                ))}
                            </div>
                        )}
                        {plan.tags.length > 0 && (
                            <div className="space-y-2">
                                <p className="eyebrow">Tags</p>
                                <div className="flex flex-wrap gap-3">
                                    {plan.tags.map((tag, index) => (
                                        <Item key={tag} id={`tag-${index}`}>
                                            {tag}
                                        </Item>
                                    ))}
                                </div>
                            </div>
                        )}
                        <div className="flex justify-end gap-2">
                            <Button tone="ghost" onClick={() => setPlan(null)}>
                                Discard
                            </Button>
                            <Button tone="primary" icon={<Check />} onClick={apply}>
                                Set it up
                            </Button>
                        </div>
                    </div>
                )}
            </div>
        </Panel>
    );
}

function PipelineCard({
    pipeline,
    canManage,
    removable,
}: {
    pipeline: PipelineRow;
    canManage: boolean;
    removable: boolean;
}) {
    const [renaming, setRenaming] = useState(false);
    const rename = useForm({ name: pipeline.name });
    const stage = useForm({ name: '', probability: '50', rot_days: '' });

    const move = (index: number, offset: number) => {
        const ids = pipeline.stages.map((entry) => entry.id);
        const target = index + offset;
        if (target < 0 || target >= ids.length) return;
        [ids[index], ids[target]] = [ids[target] as string, ids[index] as string];
        router.put(`/pipelines/${pipeline.id}/stage-order`, { stage_ids: ids }, { preserveScroll: true });
    };

    return (
        <Panel
            title={
                renaming ? (
                    <form
                        className="flex items-center gap-2"
                        onSubmit={(event) => {
                            event.preventDefault();
                            rename.put(`/pipelines/${pipeline.id}`, {
                                preserveScroll: true,
                                onSuccess: () => setRenaming(false),
                            });
                        }}
                    >
                        <Input
                            placeholder="Pipeline name"
                            autoFocus
                            dense
                            value={rename.data.name}
                            onChange={(event) => rename.setData('name', event.target.value)}
                        />
                        <Button size="sm" type="submit" tone="primary" icon={<Check />}>
                            Save
                        </Button>
                        <Button size="sm" tone="ghost" onClick={() => setRenaming(false)}>
                            Cancel
                        </Button>
                    </form>
                ) : (
                    pipeline.name
                )
            }
            actions={
                canManage &&
                !renaming && (
                    <RowActions
                        label={`Actions for ${pipeline.name}`}
                        actions={[
                            { label: 'Rename', icon: Pencil, onSelect: () => setRenaming(true) },
                            {
                                label: 'Open the board',
                                icon: ExternalLink,
                                href: `/deals?view=board&pipeline=${pipeline.id}`,
                            },
                            removable && {
                                label: 'Archive',
                                icon: Archive,
                                destructive: true,
                                onSelect: () => router.delete(`/pipelines/${pipeline.id}`, { preserveScroll: true }),
                                confirm: {
                                    title: `Archive ${pipeline.name}?`,
                                    description: 'It leaves the board and new deals can no longer use it.',
                                    confirmLabel: 'Archive',
                                },
                            },
                        ]}
                    />
                )
            }
            flush
        >
            <div className="overflow-x-auto">
                <div className="min-w-[36rem]">
                    <div
                        className={cx(
                            stageGrid,
                            'h-9 border-b bg-secondary/40 text-[11px] font-medium tracking-wide text-muted-foreground uppercase',
                        )}
                    >
                        <span />
                        <span>Stage</span>
                        <span>Win %</span>
                        <span>Stale after</span>
                        <span className="text-right">Open</span>
                        <span />
                    </div>
                    <ol>
                        {pipeline.stages.map((entry, index) => (
                            <StageRow
                                key={entry.id}
                                stage={entry}
                                canManage={canManage}
                                onUp={index > 0 ? () => move(index, -1) : undefined}
                                onDown={index < pipeline.stages.length - 1 ? () => move(index, 1) : undefined}
                            />
                        ))}
                    </ol>
                    {canManage && (
                        <form
                            className={cx(stageGrid, 'py-2')}
                            onSubmit={(event) => {
                                event.preventDefault();
                                stage.transform((data) => ({ ...data, rot_days: data.rot_days || null }));
                                stage.post(`/pipelines/${pipeline.id}/stages`, {
                                    preserveScroll: true,
                                    onSuccess: () => stage.reset(),
                                });
                            }}
                        >
                            <Plus className="size-3.5 text-muted-foreground" />
                            <Input
                                dense
                                placeholder="New stage"
                                aria-label="New stage name"
                                value={stage.data.name}
                                onChange={(event) => stage.setData('name', event.target.value)}
                            />
                            <Input
                                placeholder="50"
                                dense
                                className="figure"
                                inputMode="numeric"
                                aria-label="Win percentage"
                                value={stage.data.probability}
                                onChange={(event) => stage.setData('probability', event.target.value)}
                            />
                            <Input
                                dense
                                className="figure"
                                inputMode="numeric"
                                placeholder="Never"
                                aria-label="Days before a deal goes stale"
                                value={stage.data.rot_days}
                                onChange={(event) => stage.setData('rot_days', event.target.value)}
                            />
                            <span />
                            <div className="flex justify-end">
                                <Button
                                    size="sm"
                                    type="submit"
                                    tone="primary"
                                    icon={<Plus />}
                                    loading={stage.processing}
                                    disabled={!stage.data.name}
                                >
                                    Add
                                </Button>
                            </div>
                            {Object.values(stage.errors)[0] && (
                                <p className="col-span-full text-xs text-destructive">
                                    {Object.values(stage.errors)[0]}
                                </p>
                            )}
                        </form>
                    )}
                </div>
            </div>
        </Panel>
    );
}

function StageRow({
    stage,
    canManage,
    onUp,
    onDown,
}: {
    stage: PipelineStage & { open_deals: number };
    canManage: boolean;
    onUp?: () => void;
    onDown?: () => void;
}) {
    const form = useForm({
        name: stage.name,
        probability: String(stage.probability),
        rot_days: stage.rot_days === null ? '' : String(stage.rot_days),
    });

    return (
        <li className={cx(stageGrid, 'border-b border-rule py-2')}>
            <div className="flex flex-col items-center">
                <button
                    type="button"
                    disabled={!canManage || !onUp}
                    onClick={onUp}
                    className="inline-flex size-7 items-center justify-center rounded text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-20 sm:size-6"
                    aria-label="Move up"
                >
                    <ArrowUp className="size-3.5" />
                </button>
                <button
                    type="button"
                    disabled={!canManage || !onDown}
                    onClick={onDown}
                    className="inline-flex size-7 items-center justify-center rounded text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-20 sm:size-6"
                    aria-label="Move down"
                >
                    <ArrowDown className="size-3.5" />
                </button>
            </div>
            <Input
                placeholder="Stage name"
                disabled={!canManage}
                dense
                value={form.data.name}
                onChange={(event) => form.setData('name', event.target.value)}
            />
            <Input
                placeholder="0"
                disabled={!canManage}
                dense
                className="figure"
                inputMode="numeric"
                value={form.data.probability}
                onChange={(event) => form.setData('probability', event.target.value)}
            />
            <Input
                disabled={!canManage}
                dense
                className="figure"
                inputMode="numeric"
                placeholder="Never"
                value={form.data.rot_days}
                onChange={(event) => form.setData('rot_days', event.target.value)}
            />
            <span className="figure text-right text-xs text-muted-foreground">{stage.open_deals}</span>
            {canManage && (
                <div className="flex justify-end gap-1">
                    <Button
                        size="sm"
                        icon={<Check />}
                        loading={form.processing}
                        disabled={!form.isDirty}
                        onClick={() => {
                            form.transform((data) => ({ ...data, rot_days: data.rot_days || null }));
                            form.put(`/stages/${stage.id}`, { preserveScroll: true });
                        }}
                    >
                        Save
                    </Button>
                    <RowActions
                        label={`Actions for ${stage.name}`}
                        actions={[
                            onUp && { label: 'Move up', icon: ArrowUp, onSelect: onUp },
                            onDown && { label: 'Move down', icon: ArrowDown, onSelect: onDown },
                            {
                                label: 'Remove',
                                icon: X,
                                destructive: true,
                                disabledReason: stage.open_deals > 0 ? 'Move its open deals first' : null,
                                onSelect: () => router.delete(`/stages/${stage.id}`, { preserveScroll: true }),
                                confirm: {
                                    title: `Remove ${stage.name}?`,
                                    description: 'Closed deals that passed through it keep their history.',
                                    confirmLabel: 'Remove',
                                },
                            },
                        ]}
                    />
                </div>
            )}
            {Object.values(form.errors)[0] && (
                <p className="col-span-full text-xs text-destructive">{Object.values(form.errors)[0]}</p>
            )}
        </li>
    );
}
