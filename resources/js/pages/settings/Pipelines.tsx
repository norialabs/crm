import { Head, router, useForm, usePage } from '@inertiajs/react';
import { Archive, ArrowDown, ArrowUp, Check, ExternalLink, Pencil, Plus, X } from 'lucide-react';
import { useState } from 'react';
import { Button, Field, FieldAction, Input, PageHeader, Panel, RowActions, cx } from '@/components/ui';
import { SettingsTabs, useTenant } from '@/layouts';
import type { PipelineStage } from '@/types';

const stageGrid = 'grid grid-cols-[1.25rem_1fr_5rem_6rem_3.5rem_11rem] items-center gap-2 px-3';

interface PipelineRow {
    id: string;
    name: string;
    stages: Array<PipelineStage & { open_deals: number }>;
}

export default function PipelineSettings({ pipelines }: { pipelines: PipelineRow[] }) {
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
            </div>
        </>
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
                    disabled={!canManage || !onUp}
                    onClick={onUp}
                    className="text-muted-foreground disabled:opacity-20"
                    aria-label="Move up"
                >
                    <ArrowUp className="size-3.5" />
                </button>
                <button
                    disabled={!canManage || !onDown}
                    onClick={onDown}
                    className="text-muted-foreground disabled:opacity-20"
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
