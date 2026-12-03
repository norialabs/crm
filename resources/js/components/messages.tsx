import { Link, useForm } from '@inertiajs/react';
import { ArrowDownLeft, ArrowUpRight, Mail, MessageCircle, Send, Smartphone } from 'lucide-react';
import { useState } from 'react';
import { DraftButton } from '@/components/assistant';
import { Badge, Button, Empty, Field, Input, Panel, Segmented, Textarea, cx } from '@/components/ui';
import { ago, dateTime, fullName } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Channel, Entity, Message } from '@/types';

export function channelIcon(channel: Channel) {
    return channel === 'email' ? Mail : channel === 'whatsapp' ? MessageCircle : Smartphone;
}

export const channelLabels: Record<Channel, string> = { email: 'Email', whatsapp: 'WhatsApp', sms: 'SMS' };

export function statusTone(status: Message['status']) {
    return status === 'failed'
        ? 'destructive'
        : status === 'read' || status === 'delivered'
          ? 'success'
          : status === 'received'
            ? 'primary'
            : 'neutral';
}

export function MessagesPanel({ entity, id, messages }: { entity: Entity; id: string; messages: Message[] }) {
    const tenant = useTenant();
    const [expanded, setExpanded] = useState<string | null>(null);
    const form = useForm({ channel: 'email' as Channel, to: '', subject: '', body: '' });

    return (
        <Panel title="Conversations" flush note="Email, WhatsApp and SMS">
            <form
                className="space-y-2 border-b px-4 py-3"
                onSubmit={(event) => {
                    event.preventDefault();
                    form.transform((data) => ({
                        ...data,
                        to: data.to || null,
                        subject: data.channel === 'email' ? data.subject : null,
                    }));
                    form.post(tenant.path(`/records/${entity}/${id}/messages`), {
                        preserveScroll: true,
                        onSuccess: () => form.reset('body', 'subject'),
                    });
                }}
            >
                <div className="flex flex-wrap items-center gap-2">
                    <Segmented
                        value={form.data.channel}
                        onChange={(channel) => form.setData('channel', channel)}
                        options={[
                            { value: 'email', label: 'Email' },
                            { value: 'whatsapp', label: 'WhatsApp' },
                            { value: 'sms', label: 'SMS' },
                        ]}
                    />
                    <Input
                        dense
                        className="min-w-0 flex-1"
                        placeholder={form.data.channel === 'email' ? 'To: their email' : 'To: their phone'}
                        value={form.data.to}
                        onChange={(event) => form.setData('to', event.target.value)}
                    />
                </div>
                {form.errors.channel && <p className="text-xs text-destructive">{form.errors.channel}</p>}
                {form.errors.to && <p className="text-xs text-destructive">{form.errors.to}</p>}
                {form.data.channel === 'email' && (
                    <Field label="Subject" error={form.errors.subject}>
                        <Input
                            dense
                            value={form.data.subject}
                            onChange={(event) => form.setData('subject', event.target.value)}
                        />
                    </Field>
                )}
                <Textarea
                    rows={3}
                    placeholder="Write a message"
                    value={form.data.body}
                    onChange={(event) => form.setData('body', event.target.value)}
                />
                {form.errors.body && <p className="text-xs text-destructive">{form.errors.body}</p>}
                <div className="flex justify-end gap-2">
                    <DraftButton
                        entity={entity}
                        id={id}
                        channel={form.data.channel}
                        onDraft={(draft) =>
                            form.setData({
                                ...form.data,
                                subject: draft.subject || form.data.subject,
                                body: draft.body,
                            })
                        }
                    />
                    <Button
                        size="sm"
                        tone="primary"
                        type="submit"
                        icon={<Send />}
                        loading={form.processing}
                        disabled={!form.data.body.trim()}
                    >
                        Send
                    </Button>
                </div>
            </form>
            {messages.length === 0 ? (
                <Empty title="No conversations yet">Synced email and WhatsApp or SMS replies show up here.</Empty>
            ) : (
                <ol>
                    {messages.map((message) => {
                        const Icon = channelIcon(message.channel);
                        const open = expanded === message.id;
                        return (
                            <li key={message.id} className="border-b border-rule px-4 py-2.5 last:border-0">
                                <button
                                    type="button"
                                    className="flex w-full items-start gap-3 text-left"
                                    onClick={() => setExpanded(open ? null : message.id)}
                                >
                                    <span
                                        className={cx(
                                            'mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-full',
                                            message.direction === 'inbound'
                                                ? 'bg-primary/10 text-primary'
                                                : 'bg-secondary text-muted-foreground',
                                        )}
                                    >
                                        <Icon className="size-3.5" />
                                    </span>
                                    <span className="min-w-0 flex-1">
                                        <span className="flex items-center gap-1.5 text-sm">
                                            {message.direction === 'inbound' ? (
                                                <ArrowDownLeft className="size-3 text-primary" />
                                            ) : (
                                                <ArrowUpRight className="size-3 text-muted-foreground" />
                                            )}
                                            <span className="truncate font-medium">
                                                {message.direction === 'inbound'
                                                    ? (message.from_name ?? message.from_address)
                                                    : `${message.user?.name ?? 'You'} to ${message.to_addresses ?? ''}`}
                                            </span>
                                            {message.status !== 'received' && message.status !== 'sent' && (
                                                <Badge tone={statusTone(message.status)}>{message.status}</Badge>
                                            )}
                                        </span>
                                        {message.subject && (
                                            <span className="block truncate text-sm">{message.subject}</span>
                                        )}
                                        <span
                                            className={cx(
                                                'block text-xs text-muted-foreground',
                                                open ? 'whitespace-pre-line' : 'truncate',
                                            )}
                                        >
                                            {open ? message.body_text : message.snippet}
                                        </span>
                                        {message.error && (
                                            <span className="block text-xs text-destructive">{message.error}</span>
                                        )}
                                        <span className="figure text-[11px] text-muted-foreground">
                                            {channelLabels[message.channel]} - {ago(message.sent_at)}
                                        </span>
                                    </span>
                                </button>
                            </li>
                        );
                    })}
                </ol>
            )}
        </Panel>
    );
}

export function MessageRow({ message }: { message: Message }) {
    const tenant = useTenant();
    const Icon = channelIcon(message.channel);

    return (
        <li className="flex items-start gap-3 border-b border-rule px-4 py-3 last:border-0">
            <Icon className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
            <div className="min-w-0 flex-1">
                <p className="flex flex-wrap items-center gap-2 text-sm">
                    <span className="font-medium">
                        {message.direction === 'inbound'
                            ? (message.from_name ?? message.from_address)
                            : `${message.user?.name ?? 'Sent'} to ${message.to_addresses ?? ''}`}
                    </span>
                    {message.contact && (
                        <Link
                            href={tenant.path(`/contacts/${message.contact.id}`)}
                            className="text-xs text-primary hover:underline"
                        >
                            {fullName(message.contact)}
                        </Link>
                    )}
                    {message.deal && (
                        <Link
                            href={tenant.path(`/deals/${message.deal.id}`)}
                            className="text-xs text-muted-foreground hover:text-primary"
                        >
                            {message.deal.title}
                        </Link>
                    )}
                    <Badge tone={statusTone(message.status)}>{message.status}</Badge>
                </p>
                {message.subject && <p className="truncate text-sm">{message.subject}</p>}
                <p className="truncate text-xs text-muted-foreground">{message.snippet}</p>
            </div>
            <span
                className="figure shrink-0 text-xs text-muted-foreground"
                title={dateTime(message.sent_at, tenant.timezone)}
            >
                {ago(message.sent_at)}
            </span>
        </li>
    );
}
