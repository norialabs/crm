import { Head, router } from '@inertiajs/react';
import { Archive, Copy, ExternalLink, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { TagChip } from '@/components/records';
import { Button, Dialog, Empty, Field, Input, PageHeader, Panel, RowActions, Select, Textarea } from '@/components/ui';
import { SettingsTabs, useShared, useTenant } from '@/layouts';
import type { CustomField, Entity, FieldKind, Tag } from '@/types';

interface Props {
    fields: CustomField[];
    tags: Tag[];
    kinds: FieldKind[];
    colors: string[];
    can_manage: boolean;
}

const entities: Array<{ value: Entity; label: string }> = [
    { value: 'deal', label: 'Deals' },
    { value: 'organization', label: 'Organizations' },
    { value: 'contact', label: 'Contacts' },
    { value: 'partner', label: 'Partners' },
];

const kindLabels: Record<FieldKind, string> = {
    text: 'Short text',
    long_text: 'Long text',
    number: 'Number',
    money: 'Amount',
    date: 'Date',
    boolean: 'Yes or no',
    choice: 'One choice',
    multi_choice: 'Several choices',
    url: 'Web address',
    email: 'Email',
    phone: 'Phone',
};

export default function FieldsSettings({ fields, tags, kinds, colors, can_manage }: Props) {
    const tenant = useTenant();
    const [editing, setEditing] = useState<CustomField | 'new' | null>(null);
    const [entity, setEntity] = useState<Entity>('deal');
    const [tagEditing, setTagEditing] = useState<Tag | 'new' | null>(null);

    return (
        <>
            <Head title="Fields and tags" />
            <PageHeader eyebrow="Settings" title="Fields and tags">
                <SettingsTabs current="fields" />
            </PageHeader>
            <div className="grid gap-4 p-4 sm:p-6 xl:grid-cols-[1fr_22rem]">
                <div className="space-y-4">
                    {entities
                        .filter((group) => tenant.partners || group.value !== 'partner')
                        .map((group) => {
                            const own = fields.filter((field) => field.entity === group.value);
                            return (
                                <Panel
                                    key={group.value}
                                    title={group.label}
                                    flush
                                    actions={
                                        can_manage && (
                                            <Button
                                                size="sm"
                                                icon={<Plus />}
                                                onClick={() => {
                                                    setEntity(group.value);
                                                    setEditing('new');
                                                }}
                                            >
                                                Add field
                                            </Button>
                                        )
                                    }
                                >
                                    {own.length === 0 ? (
                                        <p className="px-4 py-3 text-sm text-muted-foreground">No custom fields.</p>
                                    ) : (
                                        <ul>
                                            {own.map((field) => (
                                                <li
                                                    key={field.id}
                                                    className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                                                >
                                                    <div className="min-w-0 flex-1">
                                                        <p className="text-sm font-medium">{field.label}</p>
                                                        <p className="text-xs text-muted-foreground">
                                                            {kindLabels[field.kind]}
                                                            {field.options &&
                                                                field.options.length > 0 &&
                                                                `: ${field.options.map((option) => option.label).join(', ')}`}
                                                        </p>
                                                    </div>
                                                    <code className="figure text-[11px] text-muted-foreground">
                                                        {field.key}
                                                    </code>
                                                    <RowActions
                                                        label={`Actions for ${field.label}`}
                                                        actions={[
                                                            can_manage && {
                                                                label: 'Edit',
                                                                icon: Pencil,
                                                                onSelect: () => setEditing(field),
                                                            },
                                                            {
                                                                label: 'Copy key',
                                                                icon: Copy,
                                                                onSelect: () =>
                                                                    navigator.clipboard?.writeText(field.key),
                                                            },
                                                            can_manage && {
                                                                label: 'Archive',
                                                                icon: Archive,
                                                                destructive: true,
                                                                onSelect: () =>
                                                                    router.delete(`/fields/${field.id}`, {
                                                                        preserveScroll: true,
                                                                    }),
                                                                confirm: {
                                                                    title: `Archive ${field.label}?`,
                                                                    description:
                                                                        'It leaves forms and lists. Values already saved are kept.',
                                                                    confirmLabel: 'Archive',
                                                                },
                                                            },
                                                        ]}
                                                    />
                                                </li>
                                            ))}
                                        </ul>
                                    )}
                                </Panel>
                            );
                        })}
                </div>
                <aside>
                    <Panel
                        title="Tags"
                        actions={
                            <Button size="sm" icon={<Plus />} onClick={() => setTagEditing('new')}>
                                Add
                            </Button>
                        }
                    >
                        {tags.length === 0 ? (
                            <Empty title="No tags yet">Tags group records across lists, such as key accounts.</Empty>
                        ) : (
                            <ul className="space-y-2">
                                {tags.map((tag) => (
                                    <li key={tag.id} className="flex items-center justify-between gap-2">
                                        <TagChip tag={tag} />
                                        <RowActions
                                            label={`Actions for ${tag.name}`}
                                            actions={[
                                                can_manage && {
                                                    label: 'Edit',
                                                    icon: Pencil,
                                                    onSelect: () => setTagEditing(tag),
                                                },
                                                {
                                                    label: 'Tagged deals',
                                                    icon: ExternalLink,
                                                    href: `/deals?view=list&tag=${tag.id}`,
                                                },
                                                {
                                                    label: 'Tagged contacts',
                                                    icon: ExternalLink,
                                                    href: `/contacts?tag=${tag.id}`,
                                                },
                                                {
                                                    label: 'Tagged organizations',
                                                    icon: ExternalLink,
                                                    href: `/organizations?tag=${tag.id}`,
                                                },
                                                can_manage && {
                                                    label: 'Delete',
                                                    icon: Trash2,
                                                    destructive: true,
                                                    onSelect: () =>
                                                        router.delete(`/tags/${tag.id}`, { preserveScroll: true }),
                                                    confirm: {
                                                        title: `Delete ${tag.name}?`,
                                                        description:
                                                            'It comes off every record that has it. This cannot be undone.',
                                                        confirmLabel: 'Delete',
                                                    },
                                                },
                                            ]}
                                        />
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
                title={editing === 'new' ? 'New field' : 'Edit field'}
            >
                {editing !== null && (
                    <FieldForm
                        key={editing === 'new' ? `new-${entity}` : editing.id}
                        field={editing === 'new' ? null : editing}
                        entity={entity}
                        kinds={kinds}
                        onDone={() => setEditing(null)}
                    />
                )}
            </Dialog>
            <Dialog
                open={tagEditing !== null}
                onClose={() => setTagEditing(null)}
                title={tagEditing === 'new' ? 'New tag' : 'Edit tag'}
            >
                {tagEditing !== null && (
                    <TagForm
                        tag={tagEditing === 'new' ? null : tagEditing}
                        colors={colors}
                        onDone={() => setTagEditing(null)}
                    />
                )}
            </Dialog>
        </>
    );
}

function FieldForm({
    field,
    entity,
    kinds,
    onDone,
}: {
    field: CustomField | null;
    entity: Entity;
    kinds: FieldKind[];
    onDone: () => void;
}) {
    const { errors } = useShared();
    const [label, setLabel] = useState(field?.label ?? '');
    const [kind, setKind] = useState<FieldKind>(field?.kind ?? 'text');
    const [options, setOptions] = useState((field?.options ?? []).map((option) => option.label).join('\n'));
    const [processing, setProcessing] = useState(false);
    const hasOptions = kind === 'choice' || kind === 'multi_choice';

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                const data = { entity, label, kind, options: hasOptions ? options.split('\n') : [] };
                const visit = {
                    preserveScroll: true,
                    onStart: () => setProcessing(true),
                    onFinish: () => setProcessing(false),
                    onSuccess: onDone,
                };
                if (field) router.put(`/fields/${field.id}`, data, visit);
                else router.post('/fields', data, visit);
            }}
        >
            <Field label="Label" error={errors.label}>
                <Input
                    placeholder="Industry"
                    autoFocus
                    value={label}
                    onChange={(event) => setLabel(event.target.value)}
                />
            </Field>
            <Field label="Type" error={errors.kind} hint={field ? 'The type is fixed once a field exists.' : undefined}>
                <Select value={kind} disabled={!!field} onChange={(event) => setKind(event.target.value as FieldKind)}>
                    {kinds.map((option) => (
                        <option key={option} value={option}>
                            {kindLabels[option]}
                        </option>
                    ))}
                </Select>
            </Field>
            {hasOptions && (
                <Field
                    label="Choices"
                    error={errors.options}
                    hint="One per line. Removing a choice keeps it on records that already have it."
                >
                    <Textarea
                        placeholder="One choice per line"
                        rows={5}
                        value={options}
                        onChange={(event) => setOptions(event.target.value)}
                    />
                </Field>
            )}
            <div className="flex justify-end">
                <Button tone="primary" type="submit" loading={processing} disabled={!label.trim()}>
                    Save
                </Button>
            </div>
        </form>
    );
}

function TagForm({ tag, colors, onDone }: { tag: Tag | null; colors: string[]; onDone: () => void }) {
    const { errors } = useShared();
    const [name, setName] = useState(tag?.name ?? '');
    const [color, setColor] = useState(tag?.color ?? 'slate');

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                const visit = { preserveScroll: true, onSuccess: onDone };
                if (tag) router.put(`/tags/${tag.id}`, { name, color }, visit);
                else router.post('/tags', { name, color }, visit);
            }}
        >
            <Field label="Name" error={errors.name}>
                <Input
                    placeholder="Key account"
                    autoFocus
                    value={name}
                    onChange={(event) => setName(event.target.value)}
                />
            </Field>
            <Field label="Color">
                <div className="flex flex-wrap gap-2">
                    {colors.map((option) => (
                        <button
                            key={option}
                            type="button"
                            onClick={() => setColor(option)}
                            className={option === color ? 'rounded-sm ring-2 ring-ring' : ''}
                        >
                            <TagChip tag={{ id: option, name: name || option, color: option }} />
                        </button>
                    ))}
                </div>
            </Field>
            <div className="flex justify-end">
                <Button tone="primary" type="submit" disabled={!name.trim()}>
                    Save
                </Button>
            </div>
        </form>
    );
}
