import { Head, Link, router, useForm } from '@inertiajs/react';
import { ArrowDown, ArrowUp, Copy, ExternalLink, Pencil, Plus, Sparkles, Trash2, X } from 'lucide-react';
import { RequestError, confirmFirst, postJSON } from '@/lib/http';
import { useState } from 'react';
import { Badge, Button, Dialog, Empty, Field, Input, PageHeader, Panel, Select, Textarea, cx } from '@/components/ui';
import { fieldKindLabels } from '@/lib/format';
import { SettingsTabs, useTenant } from '@/layouts';
import type { Choice, CustomField } from '@/types';

type QuestionKind = 'name' | 'email' | 'phone' | 'company' | 'message' | 'custom';

interface NewField {
    entity: 'contact' | 'company' | 'deal';
    label: string;
    kind: CustomField['kind'];
    options: string[];
}

interface Question {
    kind: QuestionKind;
    custom_field_id: string | null;
    new_field: NewField | null;
    label: string;
    placeholder: string | null;
    required: boolean;
}

interface Draft {
    name: string;
    title: string;
    intro: string;
    thanks: string;
    submit_label: string;
    consent_text: string;
    creates_deal: boolean;
    pipeline_stage_id: string | null;
    fields: Question[];
}

interface Standard {
    kind: QuestionKind;
    label: string;
    placeholder: string;
    required: boolean;
}

const standardNames: Record<string, string> = {
    name: "The person's name",
    email: 'Their email',
    phone: 'Their phone',
    company: 'Their company, which becomes a company',
    message: 'What they wrote, saved as a note',
};

const entityNames: Record<string, string> = { contact: 'Contact', company: 'Company', deal: 'Deal' };

interface LeadForm {
    id: string;
    name: string;
    token: string;
    title: string;
    intro: string | null;
    thanks: string | null;
    submit_label: string | null;
    fields: Question[];
    consent_text: string | null;
    creates_deal: boolean;
    pipeline_stage_id: string | null;
    assignment: 'fixed' | 'round_robin';
    owner_id: string | null;
    team_id: string | null;
    active: boolean;
    submissions: number;
}

interface Props {
    forms: LeadForm[];
    questions: Record<'contact' | 'company' | 'deal', CustomField[]>;
    standard: Standard[];
    members: Choice[];
    teams: Choice[];
    pipelines: Array<{ id: string; name: string; stages: Array<{ id: string; name: string }> }>;
    base_url: string;
    ideal_customer: string | null;
    ai_ready: boolean;
}

export default function FormSettings(props: Props) {
    const tenant = useTenant();
    const [editing, setEditing] = useState<LeadForm | 'new' | null>(null);
    const ideal = useForm({ ideal_customer: props.ideal_customer ?? '' });
    const [copied, setCopied] = useState<string | null>(null);
    const copy = (key: string, text: string) => {
        void navigator.clipboard.writeText(text);
        setCopied(key);
        setTimeout(() => setCopied(null), 1500);
    };

    return (
        <>
            <Head title="Forms" />
            <PageHeader eyebrow={tenant.name} title="Settings">
                <SettingsTabs current="forms" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                <Panel
                    title="Lead forms"
                    note="Each becomes a contact, an optional deal and a note, assigned to someone"
                    actions={
                        <Button size="sm" tone="primary" icon={<Plus />} onClick={() => setEditing('new')}>
                            New form
                        </Button>
                    }
                    flush
                >
                    {props.forms.length === 0 ? (
                        <Empty title="No forms yet">
                            A hosted page or an embed for your website that feeds leads straight in.
                        </Empty>
                    ) : (
                        <ul className="divide-y">
                            {props.forms.map((form) => {
                                const link = `${props.base_url}/f/${form.token}`;
                                const embed = `<iframe src="${link}?embed=1" title="${form.title}" style="width:100%;min-height:620px;border:0"></iframe>`;
                                return (
                                    <li key={form.id} className="space-y-2 px-4 py-3">
                                        <div className="flex flex-wrap items-center gap-2">
                                            <span className="text-sm font-medium">{form.name}</span>
                                            <Badge tone={form.active ? 'success' : 'neutral'}>
                                                {form.active ? 'Live' : 'Off'}
                                            </Badge>
                                            <span className="figure text-[11px] text-muted-foreground">
                                                {form.submissions} {form.submissions === 1 ? 'lead' : 'leads'}
                                            </span>
                                            <span className="flex-1" />
                                            <Button
                                                size="sm"
                                                tone="ghost"
                                                icon={<Pencil />}
                                                aria-label={`Edit ${form.name}`}
                                                onClick={() => setEditing(form)}
                                            />
                                            <Button
                                                size="sm"
                                                tone="ghost"
                                                icon={<Trash2 />}
                                                aria-label={`Remove ${form.name}`}
                                                onClick={() =>
                                                    confirmFirst(
                                                        {
                                                            title: `Remove ${form.name}?`,
                                                            description:
                                                                'The hosted form link will stop accepting submissions.',
                                                            confirmLabel: 'Remove',
                                                            destructive: true,
                                                        },
                                                        () =>
                                                            router.delete(`/forms/${form.id}`, {
                                                                preserveScroll: true,
                                                            }),
                                                    )
                                                }
                                            />
                                        </div>
                                        <div className="flex flex-wrap gap-2">
                                            <a
                                                href={link}
                                                target="_blank"
                                                rel="noreferrer"
                                                className="inline-flex items-center gap-1 text-xs text-primary hover:underline"
                                            >
                                                <ExternalLink className="size-3.5" /> Open the page
                                            </a>
                                            <Button
                                                size="sm"
                                                tone="ghost"
                                                icon={<Copy />}
                                                onClick={() => copy(`link-${form.id}`, link)}
                                            >
                                                {copied === `link-${form.id}` ? 'Copied' : 'Copy link'}
                                            </Button>
                                            <Button
                                                size="sm"
                                                tone="ghost"
                                                icon={<Copy />}
                                                onClick={() => copy(`embed-${form.id}`, embed)}
                                            >
                                                {copied === `embed-${form.id}` ? 'Copied' : 'Copy embed code'}
                                            </Button>
                                        </div>
                                    </li>
                                );
                            })}
                        </ul>
                    )}
                </Panel>
                <Panel
                    title="A good customer"
                    note={props.ai_ready ? 'The assistant judges each new lead against this' : 'Used once AI is on'}
                >
                    <form
                        className="space-y-2"
                        onSubmit={(event) => {
                            event.preventDefault();
                            ideal.transform((data) => ({ ideal_customer: data.ideal_customer || null }));
                            ideal.put('/ai', { preserveScroll: true });
                        }}
                    >
                        <Textarea
                            rows={3}
                            value={ideal.data.ideal_customer}
                            placeholder="Businesses in Nairobi with 20 to 200 staff that buy every quarter and pay on account"
                            onChange={(event) => ideal.setData('ideal_customer', event.target.value)}
                        />
                        <div className="flex justify-end">
                            <Button type="submit" loading={ideal.processing}>
                                Save
                            </Button>
                        </div>
                    </form>
                </Panel>
            </div>
            <Dialog
                open={editing !== null}
                onClose={() => setEditing(null)}
                title={editing === 'new' ? 'New form' : 'Edit form'}
                wide
            >
                {editing !== null && (
                    <FormEditor
                        form={editing === 'new' ? null : editing}
                        props={props}
                        onDone={() => setEditing(null)}
                    />
                )}
            </Dialog>
        </>
    );
}

function FormEditor({ form, props, onDone }: { form: LeadForm | null; props: Props; onDone: () => void }) {
    const editor = useForm({
        name: form?.name ?? '',
        title: form?.title ?? 'Get in touch',
        intro: form?.intro ?? '',
        thanks: form?.thanks ?? '',
        submit_label: form?.submit_label ?? '',
        fields:
            form?.fields.map((field) => ({
                kind: field.kind,
                custom_field_id: field.custom_field_id,
                new_field: null as NewField | null,
                label: field.label,
                placeholder: field.placeholder,
                required: field.required,
            })) ??
            props.standard.map((field) => ({
                ...field,
                custom_field_id: null as string | null,
                new_field: null as NewField | null,
            })),
        consent_text: form?.consent_text ?? '',
        creates_deal: form?.creates_deal ?? false,
        pipeline_stage_id: form?.pipeline_stage_id ?? '',
        assignment: form?.assignment ?? 'fixed',
        owner_id: form?.owner_id ?? '',
        team_id: form?.team_id ?? '',
        active: form?.active ?? true,
    });
    const check = (key: 'creates_deal' | 'active', label: string) => (
        <label className="flex items-center gap-2 text-sm">
            <input
                type="checkbox"
                checked={editor.data[key]}
                onChange={(event) => editor.setData(key, event.target.checked)}
            />
            {label}
        </label>
    );

    const [idea, setIdea] = useState('');
    const [drafting, setDrafting] = useState(false);
    const [drafted, setDrafted] = useState<string | null>(null);
    const [draftError, setDraftError] = useState<string | null>(null);
    const draft = async () => {
        setDrafting(true);
        setDraftError(null);
        setDrafted(null);
        try {
            const { draft } = await postJSON<{ draft: Draft }>('/forms/plan', {
                description: idea,
                form_id: form?.id ?? null,
            });
            editor.setData({
                ...editor.data,
                name: form ? editor.data.name : draft.name,
                title: draft.title,
                intro: draft.intro,
                thanks: draft.thanks,
                submit_label: draft.submit_label,
                consent_text: draft.consent_text,
                creates_deal: draft.creates_deal,
                pipeline_stage_id: draft.pipeline_stage_id ?? editor.data.pipeline_stage_id,
                fields: draft.fields.map((field) => ({
                    kind: field.kind,
                    custom_field_id: field.custom_field_id,
                    new_field: field.new_field ?? null,
                    label: field.label,
                    placeholder: field.placeholder,
                    required: field.required,
                })),
            });
            const fresh = draft.fields.filter((field) => field.new_field).length;
            setDrafted(
                `${draft.fields.length} questions drafted${fresh ? `, with ${fresh} new ${fresh === 1 ? 'field' : 'fields'} added when you save` : ''}. Review the wording, then save.`,
            );
        } catch (failure) {
            setDraftError(
                failure instanceof RequestError
                    ? (failure.errors.ai?.[0] ?? failure.errors.description?.[0] ?? failure.message)
                    : 'The draft did not come through. Try again.',
            );
        } finally {
            setDrafting(false);
        }
    };

    return (
        <form
            className="grid gap-3 sm:grid-cols-2"
            onSubmit={(event) => {
                event.preventDefault();
                editor.transform((data) => ({
                    ...data,
                    intro: data.intro || null,
                    thanks: data.thanks || null,
                    submit_label: data.submit_label || null,
                    fields: data.fields.map((field) => ({ ...field, placeholder: field.placeholder || null })),
                    consent_text: data.consent_text || null,
                    pipeline_stage_id: data.creates_deal ? data.pipeline_stage_id || null : null,
                    owner_id: data.owner_id || null,
                    team_id: data.team_id || null,
                }));
                const options = { preserveScroll: true, onSuccess: onDone };
                if (form) editor.put(`/forms/${form.id}`, options);
                else editor.post('/forms', options);
            }}
        >
            {props.ai_ready && (
                <div className="space-y-2 rounded-lg border border-primary/25 bg-primary/5 p-3 sm:col-span-2">
                    <p className="flex items-center gap-1.5 text-xs font-medium text-primary">
                        <Sparkles className="size-3.5" />{' '}
                        {form ? 'Rework this form with the assistant' : 'Describe the form and the assistant drafts it'}
                    </p>
                    <Textarea
                        rows={2}
                        value={idea}
                        placeholder={
                            form
                                ? 'Shorter, and aimed at hospital procurement teams'
                                : 'For school bursars: how many students, which term they want delivery, and a rough budget'
                        }
                        onChange={(event) => setIdea(event.target.value)}
                    />
                    <div className="flex flex-wrap items-center justify-between gap-2">
                        <p className={cx('text-xs', draftError ? 'text-destructive' : 'text-muted-foreground')}>
                            {draftError ??
                                drafted ??
                                'It reuses your fields and only proposes new ones when nothing fits.'}
                        </p>
                        <Button
                            size="sm"
                            icon={<Sparkles />}
                            loading={drafting}
                            disabled={!idea.trim()}
                            onClick={() => void draft()}
                        >
                            {form ? 'Rework' : 'Draft'}
                        </Button>
                    </div>
                </div>
            )}
            <Field label="Name, for you" error={editor.errors.name}>
                <Input
                    value={editor.data.name}
                    placeholder="Website enquiries"
                    onChange={(event) => editor.setData('name', event.target.value)}
                />
            </Field>
            <Field label="Heading on the form" error={editor.errors.title}>
                <Input
                    value={editor.data.title}
                    placeholder="Get in touch"
                    onChange={(event) => editor.setData('title', event.target.value)}
                />
            </Field>
            <Field label="A line under the heading" className="sm:col-span-2" error={editor.errors.intro}>
                <Textarea
                    rows={2}
                    value={editor.data.intro}
                    placeholder="Tell us what you need and we will call you back today."
                    onChange={(event) => editor.setData('intro', event.target.value)}
                />
            </Field>
            <QuestionsEditor
                fields={editor.data.fields}
                createsDeal={editor.data.creates_deal}
                props={props}
                error={editor.errors.fields}
                onChange={(fields) => editor.setData('fields', fields)}
            />
            <Field label="Button" error={editor.errors.submit_label}>
                <Input
                    value={editor.data.submit_label}
                    placeholder="Send message"
                    onChange={(event) => editor.setData('submit_label', event.target.value)}
                />
            </Field>
            <Field
                label="Consent tick box"
                hint="Leave empty for none. Ticking it records consent to email."
                className="sm:col-span-2"
                error={editor.errors.consent_text}
            >
                <Input
                    value={editor.data.consent_text}
                    placeholder="Send me news and offers by email"
                    onChange={(event) => editor.setData('consent_text', event.target.value)}
                />
            </Field>
            <Field label="Thank-you message" className="sm:col-span-2" error={editor.errors.thanks}>
                <Input
                    value={editor.data.thanks}
                    placeholder="Thanks. We will be in touch soon."
                    onChange={(event) => editor.setData('thanks', event.target.value)}
                />
            </Field>
            <Field label="Who gets each lead" error={editor.errors.assignment}>
                <Select
                    value={editor.data.assignment}
                    onChange={(event) => editor.setData('assignment', event.target.value as 'fixed' | 'round_robin')}
                >
                    <option value="fixed">One person</option>
                    <option value="round_robin">Take turns</option>
                </Select>
            </Field>
            {editor.data.assignment === 'fixed' ? (
                <Field label="Owner" error={editor.errors.owner_id}>
                    <Select
                        value={editor.data.owner_id}
                        onChange={(event) => editor.setData('owner_id', event.target.value)}
                    >
                        <option value="">Pick someone</option>
                        {props.members.map((member) => (
                            <option key={member.id} value={member.id}>
                                {member.label}
                            </option>
                        ))}
                    </Select>
                </Field>
            ) : (
                <Field label="Among" error={editor.errors.team_id}>
                    <Select
                        value={editor.data.team_id}
                        onChange={(event) => editor.setData('team_id', event.target.value)}
                    >
                        <option value="">Everyone in the workspace</option>
                        {props.teams.map((team) => (
                            <option key={team.id} value={team.id}>
                                {team.label}
                            </option>
                        ))}
                    </Select>
                </Field>
            )}
            <div className="flex items-end sm:col-span-2">{check('creates_deal', 'Open a deal for each lead')}</div>
            {editor.data.creates_deal && (
                <Field label="In stage" className="sm:col-span-2" error={editor.errors.pipeline_stage_id}>
                    <Select
                        value={editor.data.pipeline_stage_id}
                        onChange={(event) => editor.setData('pipeline_stage_id', event.target.value)}
                    >
                        <option value="">Pick a stage</option>
                        {props.pipelines.map((pipeline) => (
                            <optgroup key={pipeline.id} label={pipeline.name}>
                                {pipeline.stages.map((stage) => (
                                    <option key={stage.id} value={stage.id}>
                                        {stage.name}
                                    </option>
                                ))}
                            </optgroup>
                        ))}
                    </Select>
                </Field>
            )}
            <div className="flex items-center justify-between gap-2 sm:col-span-2">
                {check('active', 'Live')}
                <Button type="submit" tone="primary" loading={editor.processing}>
                    Save
                </Button>
            </div>
        </form>
    );
}

function QuestionsEditor({
    fields,
    createsDeal,
    props,
    error,
    onChange,
}: {
    fields: Question[];
    createsDeal: boolean;
    props: Props;
    error?: string;
    onChange: (fields: Question[]) => void;
}) {
    const custom = new Map(
        (['contact', 'company', 'deal'] as const).flatMap((entity) =>
            props.questions[entity].map((field) => [field.id, field] as const),
        ),
    );
    const used = new Set(fields.map((field) => (field.kind === 'custom' ? field.custom_field_id : field.kind)));
    const missingStandard = props.standard.filter((field) => !used.has(field.kind));
    const update = (index: number, change: Partial<Question>) =>
        onChange(fields.map((field, position) => (position === index ? { ...field, ...change } : field)));
    const move = (index: number, by: number) => {
        const next = [...fields];
        const [moved] = next.splice(index, 1);
        if (moved) next.splice(index + by, 0, moved);
        onChange(next);
    };
    const add = (value: string) => {
        const standard = props.standard.find((field) => field.kind === value);
        if (standard) {
            onChange([...fields, { ...standard, custom_field_id: null, new_field: null }]);
            return;
        }
        const field = custom.get(value);
        if (field)
            onChange([
                ...fields,
                {
                    kind: 'custom',
                    custom_field_id: field.id,
                    new_field: null,
                    label: field.label,
                    placeholder: null,
                    required: false,
                },
            ]);
    };

    return (
        <div className="space-y-2 sm:col-span-2">
            <div className="flex items-baseline justify-between gap-2">
                <p className="text-xs font-medium text-muted-foreground">Questions</p>
                <Link href="/settings/fields" className="text-xs text-primary hover:underline">
                    Add a field to ask about
                </Link>
            </div>
            <ul className="divide-y rounded-lg border">
                {fields.map((field, index) => {
                    const definition = field.custom_field_id ? custom.get(field.custom_field_id) : undefined;
                    const fresh = field.new_field ?? null;
                    const fixed = field.kind === 'name' || field.kind === 'email';
                    const orphan = field.kind === 'custom' && !definition && !fresh;
                    const dealOnly = (definition?.entity ?? fresh?.entity) === 'deal' && !createsDeal;
                    const shape = definition?.kind ?? fresh?.kind;
                    return (
                        <li
                            key={`${field.kind}:${field.custom_field_id ?? fresh?.label ?? ''}`}
                            className="grid gap-2 p-3 sm:grid-cols-[auto_1fr_1fr_auto] sm:items-center"
                        >
                            <div className="flex gap-0.5 sm:flex-col">
                                <Button
                                    size="sm"
                                    tone="ghost"
                                    icon={<ArrowUp />}
                                    aria-label={`Move ${field.label} up`}
                                    disabled={index === 0}
                                    onClick={() => move(index, -1)}
                                />
                                <Button
                                    size="sm"
                                    tone="ghost"
                                    icon={<ArrowDown />}
                                    aria-label={`Move ${field.label} down`}
                                    disabled={index === fields.length - 1}
                                    onClick={() => move(index, 1)}
                                />
                            </div>
                            <div className="space-y-1">
                                <Input
                                    dense
                                    value={field.label}
                                    placeholder="Question"
                                    aria-label="Question"
                                    onChange={(event) => update(index, { label: event.target.value })}
                                />
                                <p
                                    className={cx(
                                        'text-[11px]',
                                        orphan || dealOnly ? 'text-destructive' : 'text-muted-foreground',
                                    )}
                                >
                                    {orphan
                                        ? 'Its field is no longer in use. Remove it.'
                                        : fresh
                                          ? `New ${entityNames[fresh.entity]?.toLowerCase()} field: ${fresh.label}, ${fieldKindLabels[fresh.kind].toLowerCase()}${fresh.options.length ? ` (${fresh.options.join(', ')})` : ''}. Added when you save.`
                                          : definition
                                            ? `${entityNames[definition.entity]}: ${definition.label}, ${fieldKindLabels[definition.kind].toLowerCase()}${dealOnly ? '. Only asked when the form opens a deal.' : ''}`
                                            : standardNames[field.kind]}
                                </p>
                            </div>
                            <Input
                                dense
                                value={field.placeholder ?? ''}
                                placeholder="Hint inside the box"
                                aria-label="Hint inside the box"
                                disabled={shape === 'boolean' || shape === 'choice' || shape === 'multi_choice'}
                                onChange={(event) => update(index, { placeholder: event.target.value })}
                            />
                            <div className="flex items-center gap-2">
                                <label
                                    className={cx(
                                        'flex items-center gap-1.5 text-xs',
                                        fixed && 'text-muted-foreground',
                                    )}
                                >
                                    <input
                                        type="checkbox"
                                        checked={fixed || field.required}
                                        disabled={fixed}
                                        onChange={(event) => update(index, { required: event.target.checked })}
                                    />
                                    Required
                                </label>
                                {fixed ? (
                                    <span className="w-8" />
                                ) : (
                                    <Button
                                        size="sm"
                                        tone="ghost"
                                        icon={<X />}
                                        aria-label={`Remove ${field.label}`}
                                        onClick={() => onChange(fields.filter((_, position) => position !== index))}
                                    />
                                )}
                            </div>
                        </li>
                    );
                })}
            </ul>
            <Select
                value=""
                placeholder="Add a question"
                aria-label="Add a question"
                onChange={(event) => add(event.target.value)}
            >
                {missingStandard.length > 0 && (
                    <optgroup label="Standard">
                        {missingStandard.map((field) => (
                            <option key={field.kind} value={field.kind}>
                                {field.label}
                            </option>
                        ))}
                    </optgroup>
                )}
                {(['contact', 'company', 'deal'] as const).map((entity) => {
                    const open = props.questions[entity].filter((field) => !used.has(field.id));
                    if (open.length === 0) return null;
                    return (
                        <optgroup
                            key={entity}
                            label={
                                entity === 'deal' && !createsDeal
                                    ? 'Deal (when the form opens a deal)'
                                    : entityNames[entity]
                            }
                        >
                            {open.map((field) => (
                                <option key={field.id} value={field.id} disabled={entity === 'deal' && !createsDeal}>
                                    {field.label}
                                </option>
                            ))}
                        </optgroup>
                    );
                })}
            </Select>
            {error && <p className="text-xs text-destructive">{error}</p>}
        </div>
    );
}
