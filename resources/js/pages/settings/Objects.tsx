import { Head, Link, router, useForm } from '@inertiajs/react';
import { Archive, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Badge, Button, Field, FieldAction, Input, PageHeader, Panel, Select } from '@/components/ui';
import { fieldKindLabels } from '@/lib/format';
import { SettingsTabs, useTenant } from '@/layouts';
import type { CustomField, FieldKind, ObjectType } from '@/types';

interface TypeView extends ObjectType {
    records: number;
    fields: CustomField[];
}

export default function ObjectSettings({ types, kinds }: { types: TypeView[]; kinds: FieldKind[] }) {
    const tenant = useTenant();
    const create = useForm({ singular: '', plural: '' });

    return (
        <>
            <Head title="Records" />
            <PageHeader eyebrow={tenant.name} title="Settings">
                <SettingsTabs current="objects" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                <Panel title="Your own kinds of records" note="Whatever this business tracks beyond deals and contacts">
                    <form
                        className="grid gap-3 sm:grid-cols-[1fr_1fr_auto] sm:items-start"
                        onSubmit={(event) => {
                            event.preventDefault();
                            create.post('/object-types', { preserveScroll: true, onSuccess: () => create.reset() });
                        }}
                    >
                        <Field label="One of them is called" error={create.errors.singular}>
                            <Input
                                value={create.data.singular}
                                placeholder="Site"
                                onChange={(event) => create.setData('singular', event.target.value)}
                            />
                        </Field>
                        <Field label="Several are called" error={create.errors.plural}>
                            <Input
                                value={create.data.plural}
                                placeholder="Sites"
                                onChange={(event) => create.setData('plural', event.target.value)}
                            />
                        </Field>
                        <FieldAction>
                            <Button type="submit" tone="primary" icon={<Plus />} loading={create.processing}>
                                Add
                            </Button>
                        </FieldAction>
                    </form>
                </Panel>
                {types.map((type) => (
                    <TypeCard key={type.id} type={type} kinds={kinds} />
                ))}
            </div>
        </>
    );
}

function TypeCard({ type, kinds }: { type: TypeView; kinds: FieldKind[] }) {
    const [renaming, setRenaming] = useState(false);
    const rename = useForm({ singular: type.singular, plural: type.plural });
    const field = useForm({
        entity: 'object',
        object_type_id: type.id,
        label: '',
        kind: 'text' as FieldKind,
        options: '',
    });
    const choosing = field.data.kind === 'choice' || field.data.kind === 'multi_choice';

    return (
        <Panel
            title={type.plural}
            note={`${type.records} ${type.records === 1 ? 'record' : 'records'}`}
            actions={
                <>
                    <Link href={`/objects?type=${type.key}`} className="text-xs text-primary hover:underline">
                        Open list
                    </Link>
                    <Button
                        size="sm"
                        tone="ghost"
                        icon={<Pencil />}
                        aria-label="Rename"
                        onClick={() => setRenaming(!renaming)}
                    />
                    <Button
                        size="sm"
                        tone="ghost"
                        icon={<Archive />}
                        aria-label={`Archive ${type.plural}`}
                        onClick={() => router.delete(`/object-types/${type.id}`, { preserveScroll: true })}
                    />
                </>
            }
        >
            <div className="space-y-4">
                {renaming && (
                    <form
                        className="grid gap-3 sm:grid-cols-[1fr_1fr_auto] sm:items-start"
                        onSubmit={(event) => {
                            event.preventDefault();
                            rename.put(`/object-types/${type.id}`, {
                                preserveScroll: true,
                                onSuccess: () => setRenaming(false),
                            });
                        }}
                    >
                        <Field label="One" error={rename.errors.singular}>
                            <Input
                                value={rename.data.singular}
                                placeholder="Site"
                                onChange={(event) => rename.setData('singular', event.target.value)}
                            />
                        </Field>
                        <Field label="Several" error={rename.errors.plural}>
                            <Input
                                value={rename.data.plural}
                                placeholder="Sites"
                                onChange={(event) => rename.setData('plural', event.target.value)}
                            />
                        </Field>
                        <FieldAction>
                            <Button type="submit" loading={rename.processing}>
                                Save
                            </Button>
                        </FieldAction>
                    </form>
                )}
                <div>
                    <p className="eyebrow pb-1.5">Fields</p>
                    {type.fields.length === 0 ? (
                        <p className="text-sm text-muted-foreground">
                            Every record has a name, an owner, notes and links. Add what else to track.
                        </p>
                    ) : (
                        <ul className="divide-y rounded-md border">
                            {type.fields.map((entry) => (
                                <li key={entry.id} className="flex items-center gap-2 px-3 py-2 text-sm">
                                    <span className="flex-1">{entry.label}</span>
                                    <Badge>{fieldKindLabels[entry.kind]}</Badge>
                                    <Button
                                        size="sm"
                                        tone="ghost"
                                        icon={<Trash2 />}
                                        aria-label={`Remove ${entry.label}`}
                                        onClick={() => router.delete(`/fields/${entry.id}`, { preserveScroll: true })}
                                    />
                                </li>
                            ))}
                        </ul>
                    )}
                </div>
                <form
                    className="grid gap-3 sm:grid-cols-[1fr_12rem_auto] sm:items-start"
                    onSubmit={(event) => {
                        event.preventDefault();
                        field.transform((data) => ({
                            ...data,
                            options: data.options
                                .split(',')
                                .map((option) => option.trim())
                                .filter(Boolean),
                        }));
                        field.post('/fields', {
                            preserveScroll: true,
                            onSuccess: () => field.reset('label', 'options'),
                        });
                    }}
                >
                    <Field
                        label="New field"
                        error={field.errors.label ?? field.errors.options ?? field.errors.object_type_id}
                    >
                        <Input
                            value={field.data.label}
                            placeholder="Reference number"
                            onChange={(event) => field.setData('label', event.target.value)}
                        />
                    </Field>
                    <Field label="Kind">
                        <Select
                            value={field.data.kind}
                            onChange={(event) => field.setData('kind', event.target.value as FieldKind)}
                        >
                            {kinds.map((kind) => (
                                <option key={kind} value={kind}>
                                    {fieldKindLabels[kind]}
                                </option>
                            ))}
                        </Select>
                    </Field>
                    <FieldAction>
                        <Button type="submit" icon={<Plus />} loading={field.processing}>
                            Add field
                        </Button>
                    </FieldAction>
                    {choosing && (
                        <Field label="Choices, separated by commas" className="sm:col-span-3">
                            <Input
                                value={field.data.options}
                                placeholder="Small, Medium, Large"
                                onChange={(event) => field.setData('options', event.target.value)}
                            />
                        </Field>
                    )}
                </form>
            </div>
        </Panel>
    );
}
