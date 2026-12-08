import { Head, router, useForm } from '@inertiajs/react';
import { Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { SmsLengthHint } from '@/components/messages';
import { Badge, Button, Dialog, Empty, Field, Input, PageHeader, Panel, Segmented, Textarea } from '@/components/ui';
import { SettingsTabs, useTenant } from '@/layouts';
import type { Channel, MessageTemplate } from '@/types';

const channelNames: Record<string, string> = { email: 'Email', whatsapp: 'WhatsApp', sms: 'SMS' };

export default function TemplateSettings({ templates }: { templates: MessageTemplate[]; channels: Channel[] }) {
    const tenant = useTenant();
    const [editing, setEditing] = useState<MessageTemplate | 'new' | null>(null);

    return (
        <>
            <Head title="Templates" />
            <PageHeader eyebrow={tenant.name} title="Settings">
                <SettingsTabs current="templates" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                <Panel
                    title="Message templates"
                    note="Yours, and the ones shared with everyone"
                    actions={
                        <Button size="sm" tone="primary" icon={<Plus />} onClick={() => setEditing('new')}>
                            New template
                        </Button>
                    }
                    flush
                >
                    {templates.length === 0 ? (
                        <Empty title="No templates yet">
                            Messages you send often, ready to insert from any record.
                        </Empty>
                    ) : (
                        <ul className="divide-y">
                            {templates.map((template) => (
                                <li key={template.id} className="flex items-start gap-3 px-4 py-3">
                                    <div className="min-w-0 flex-1 space-y-1">
                                        <div className="flex flex-wrap items-center gap-2">
                                            <span className="text-sm font-medium">{template.name}</span>
                                            <Badge>{channelNames[template.channel]}</Badge>
                                            {!template.shared && <Badge tone="primary">Only you</Badge>}
                                        </div>
                                        <p className="truncate text-xs text-muted-foreground">
                                            {template.subject ?? template.body}
                                        </p>
                                    </div>
                                    {(template.creator_id === tenant.user_id || tenant.role !== 'member') && (
                                        <>
                                            <Button
                                                size="sm"
                                                tone="ghost"
                                                icon={<Pencil />}
                                                aria-label={`Edit ${template.name}`}
                                                onClick={() => setEditing(template)}
                                            />
                                            <Button
                                                size="sm"
                                                tone="ghost"
                                                icon={<Trash2 />}
                                                aria-label={`Remove ${template.name}`}
                                                onClick={() =>
                                                    router.delete(`/message-templates/${template.id}`, {
                                                        preserveScroll: true,
                                                    })
                                                }
                                            />
                                        </>
                                    )}
                                </li>
                            ))}
                        </ul>
                    )}
                </Panel>
            </div>
            <Dialog
                open={editing !== null}
                onClose={() => setEditing(null)}
                title={editing === 'new' ? 'New template' : 'Edit template'}
            >
                {editing !== null && (
                    <TemplateEditor template={editing === 'new' ? null : editing} onDone={() => setEditing(null)} />
                )}
            </Dialog>
        </>
    );
}

function TemplateEditor({ template, onDone }: { template: MessageTemplate | null; onDone: () => void }) {
    const form = useForm({
        name: template?.name ?? '',
        channel: template?.channel ?? ('email' as Channel),
        subject: template?.subject ?? '',
        body: template?.body ?? '',
        shared: template?.shared ?? true,
    });

    return (
        <form
            className="grid gap-3"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) => ({
                    ...data,
                    subject: data.channel === 'email' ? data.subject || null : null,
                }));
                const options = { preserveScroll: true, onSuccess: onDone };
                if (template) form.put(`/message-templates/${template.id}`, options);
                else form.post('/message-templates', options);
            }}
        >
            <Field label="Name" error={form.errors.name}>
                <Input
                    value={form.data.name}
                    placeholder="Follow-up after a demo"
                    onChange={(event) => form.setData('name', event.target.value)}
                />
            </Field>
            <Segmented
                value={form.data.channel}
                onChange={(channel) => form.setData('channel', channel)}
                options={[
                    { value: 'email', label: 'Email' },
                    { value: 'whatsapp', label: 'WhatsApp' },
                    { value: 'sms', label: 'SMS' },
                ]}
            />
            {form.data.channel === 'email' && (
                <Field label="Subject" error={form.errors.subject}>
                    <Input
                        value={form.data.subject}
                        placeholder="Thanks for your time, {{first_name}}"
                        onChange={(event) => form.setData('subject', event.target.value)}
                    />
                </Field>
            )}
            <Field
                label="Message"
                error={form.errors.body}
                hint="Merge fields: {{first_name}}, {{last_name}}, {{full_name}}, {{company}}, {{deal}}, {{my_name}} and {{workspace}}."
            >
                <Textarea
                    rows={8}
                    value={form.data.body}
                    placeholder={'Hi {{first_name}},\n\nThanks for the call today.'}
                    onChange={(event) => form.setData('body', event.target.value)}
                />
                {form.data.channel === 'sms' && <SmsLengthHint text={form.data.body} />}
            </Field>
            <label className="flex items-center gap-2 text-sm">
                <input
                    type="checkbox"
                    checked={form.data.shared}
                    onChange={(event) => form.setData('shared', event.target.checked)}
                />
                Shared with everyone in the workspace
            </label>
            <div className="flex justify-end">
                <Button type="submit" tone="primary" loading={form.processing}>
                    Save
                </Button>
            </div>
        </form>
    );
}
