import { Head, router, useForm } from '@inertiajs/react';
import { Copy, ExternalLink, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Badge, Button, Dialog, Empty, Field, Input, PageHeader, Panel, Select, Textarea } from '@/components/ui';
import { SettingsTabs, useTenant } from '@/layouts';
import type { Choice } from '@/types';

interface LeadForm {
    id: string;
    name: string;
    token: string;
    title: string;
    intro: string | null;
    thanks: string | null;
    ask_phone: boolean;
    ask_company: boolean;
    ask_message: boolean;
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
                                                    router.delete(`/forms/${form.id}`, { preserveScroll: true })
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
        ask_phone: form?.ask_phone ?? true,
        ask_company: form?.ask_company ?? true,
        ask_message: form?.ask_message ?? true,
        consent_text: form?.consent_text ?? '',
        creates_deal: form?.creates_deal ?? false,
        pipeline_stage_id: form?.pipeline_stage_id ?? '',
        assignment: form?.assignment ?? 'fixed',
        owner_id: form?.owner_id ?? '',
        team_id: form?.team_id ?? '',
        active: form?.active ?? true,
    });
    const check = (key: 'ask_phone' | 'ask_company' | 'ask_message' | 'creates_deal' | 'active', label: string) => (
        <label className="flex items-center gap-2 text-sm">
            <input
                type="checkbox"
                checked={editor.data[key]}
                onChange={(event) => editor.setData(key, event.target.checked)}
            />
            {label}
        </label>
    );

    return (
        <form
            className="grid gap-3 sm:grid-cols-2"
            onSubmit={(event) => {
                event.preventDefault();
                editor.transform((data) => ({
                    ...data,
                    intro: data.intro || null,
                    thanks: data.thanks || null,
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
            <div className="flex flex-wrap gap-4 sm:col-span-2">
                {check('ask_phone', 'Ask for a phone number')}
                {check('ask_company', 'Ask for the company')}
                {check('ask_message', 'Ask for a message')}
            </div>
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
                <Field label="Person" error={editor.errors.owner_id}>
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
