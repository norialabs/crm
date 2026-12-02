import { Head, router, useForm, usePage } from '@inertiajs/react';
import { ArrowDown, ArrowUp, Plus } from 'lucide-react';
import { useState } from 'react';
import { Button, ConfirmButton, Field, Input, PageHeader, Panel } from '@/components/ui';
import { SettingsTabs, useTenant } from '@/layouts';
import type { PipelineStage } from '@/types';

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
                            className="flex items-end gap-3"
                            onSubmit={(event) => {
                                event.preventDefault();
                                create.post(tenant.path('/pipelines'), {
                                    preserveScroll: true,
                                    onSuccess: () => create.reset(),
                                });
                            }}
                        >
                            <Field
                                label="Name"
                                error={create.errors.name}
                                className="flex-1"
                                hint="Starts with the default stages; rename them as you like"
                            >
                                <Input
                                    placeholder="Partner onboarding, Renewals"
                                    value={create.data.name}
                                    onChange={(event) => create.setData('name', event.target.value)}
                                />
                            </Field>
                            <Button type="submit" tone="primary" disabled={create.processing}>
                                Add pipeline
                            </Button>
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
    const tenant = useTenant();
    const [renaming, setRenaming] = useState(false);
    const rename = useForm({ name: pipeline.name });
    const stage = useForm({ name: '', probability: '50', rot_days: '' });

    const move = (index: number, offset: number) => {
        const ids = pipeline.stages.map((entry) => entry.id);
        const target = index + offset;
        if (target < 0 || target >= ids.length) return;
        [ids[index], ids[target]] = [ids[target] as string, ids[index] as string];
        router.put(tenant.path(`/pipelines/${pipeline.id}/stage-order`), { stage_ids: ids }, { preserveScroll: true });
    };

    return (
        <Panel
            title={
                renaming ? (
                    <form
                        className="flex items-center gap-2"
                        onSubmit={(event) => {
                            event.preventDefault();
                            rename.put(tenant.path(`/pipelines/${pipeline.id}`), {
                                preserveScroll: true,
                                onSuccess: () => setRenaming(false),
                            });
                        }}
                    >
                        <Input
                            autoFocus
                            className="h-8"
                            value={rename.data.name}
                            onChange={(event) => rename.setData('name', event.target.value)}
                        />
                        <Button size="sm" type="submit" tone="primary">
                            Save
                        </Button>
                    </form>
                ) : (
                    pipeline.name
                )
            }
            actions={
                canManage &&
                !renaming && (
                    <>
                        <Button size="sm" tone="ghost" onClick={() => setRenaming(true)}>
                            Rename
                        </Button>
                        {removable && (
                            <ConfirmButton
                                confirmLabel="Archive pipeline"
                                onConfirm={() =>
                                    router.delete(tenant.path(`/pipelines/${pipeline.id}`), { preserveScroll: true })
                                }
                            >
                                Archive
                            </ConfirmButton>
                        )}
                    </>
                )
            }
            flush
        >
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
                    className="grid grid-cols-[1fr_6rem_7rem_auto] items-end gap-2 border-t p-3"
                    onSubmit={(event) => {
                        event.preventDefault();
                        stage.transform((data) => ({ ...data, rot_days: data.rot_days || null }));
                        stage.post(tenant.path(`/pipelines/${pipeline.id}/stages`), {
                            preserveScroll: true,
                            onSuccess: () => stage.reset(),
                        });
                    }}
                >
                    <Field label="New stage" error={stage.errors.name}>
                        <Input
                            value={stage.data.name}
                            onChange={(event) => stage.setData('name', event.target.value)}
                        />
                    </Field>
                    <Field label="Win %" error={stage.errors.probability}>
                        <Input
                            className="figure"
                            inputMode="numeric"
                            value={stage.data.probability}
                            onChange={(event) => stage.setData('probability', event.target.value)}
                        />
                    </Field>
                    <Field label="Stale after (days)" error={stage.errors.rot_days}>
                        <Input
                            className="figure"
                            inputMode="numeric"
                            value={stage.data.rot_days}
                            onChange={(event) => stage.setData('rot_days', event.target.value)}
                        />
                    </Field>
                    <Button
                        type="submit"
                        icon={<Plus className="size-4" />}
                        disabled={stage.processing || !stage.data.name}
                    >
                        Add
                    </Button>
                </form>
            )}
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
    const tenant = useTenant();
    const form = useForm({
        name: stage.name,
        probability: String(stage.probability),
        rot_days: stage.rot_days === null ? '' : String(stage.rot_days),
    });

    return (
        <li className="grid grid-cols-[auto_1fr_6rem_7rem_auto] items-center gap-2 border-b border-rule px-3 py-2">
            <div className="flex flex-col">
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
            <div>
                <Input
                    disabled={!canManage}
                    className="h-9"
                    value={form.data.name}
                    onChange={(event) => form.setData('name', event.target.value)}
                />
                <span className="text-[11px] text-muted-foreground">{stage.open_deals} open deals</span>
            </div>
            <Input
                disabled={!canManage}
                className="figure h-9"
                inputMode="numeric"
                value={form.data.probability}
                onChange={(event) => form.setData('probability', event.target.value)}
            />
            <Input
                disabled={!canManage}
                className="figure h-9"
                inputMode="numeric"
                placeholder="Never"
                value={form.data.rot_days}
                onChange={(event) => form.setData('rot_days', event.target.value)}
            />
            {canManage && (
                <div className="flex gap-1">
                    <Button
                        size="sm"
                        disabled={!form.isDirty || form.processing}
                        onClick={() => {
                            form.transform((data) => ({ ...data, rot_days: data.rot_days || null }));
                            form.put(tenant.path(`/stages/${stage.id}`), { preserveScroll: true });
                        }}
                    >
                        Save
                    </Button>
                    <ConfirmButton
                        confirmLabel="Remove"
                        onConfirm={() => router.delete(tenant.path(`/stages/${stage.id}`), { preserveScroll: true })}
                    >
                        Remove
                    </ConfirmButton>
                </div>
            )}
            {Object.values(form.errors)[0] && (
                <p className="col-span-5 text-xs text-destructive">{Object.values(form.errors)[0]}</p>
            )}
        </li>
    );
}
