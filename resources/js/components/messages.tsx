import { Link, useForm } from '@inertiajs/react';
import { ArrowDownLeft, ArrowUpRight, CalendarPlus, Mail, MessageCircle, Send, Smartphone } from 'lucide-react';
import { useState } from 'react';
import { DraftButton } from '@/components/assistant';
import { Badge, Button, Empty, Field, Input, Panel, Segmented, Textarea, cx } from '@/components/ui';
import { ago, dateTime, fullName } from '@/lib/format';
import { workspaceHeader } from '@/lib/http';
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
                    form.post(`/records/${entity}/${id}/messages`, {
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
                            placeholder="What it is about"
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
                    <BookingLinkButton
                        onPick={(link) =>
                            form.setData(
                                'body',
                                form.data.body.trim() ? `${form.data.body.trimEnd()}\n\n${link}` : link,
                            )
                        }
                    />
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

interface BookingLink {
    title: string;
    minutes: number;
    url: string;
}

function BookingLinkButton({ onPick }: { onPick: (url: string) => void }) {
    const [open, setOpen] = useState(false);
    const [loading, setLoading] = useState(false);
    const [state, setState] = useState<{ connected: boolean; links: BookingLink[]; error?: string } | null>(null);

    const load = async () => {
        setOpen(!open);
        if (state || open) return;
        setLoading(true);
        try {
            const response = await fetch('/booking-links', {
                headers: { Accept: 'application/json', ...workspaceHeader() },
            });
            setState(await response.json());
        } catch {
            setState({ connected: true, links: [], error: 'Cal.com could not be reached.' });
        } finally {
            setLoading(false);
        }
    };

    return (
        <div className="relative">
            <Button size="sm" tone="ghost" icon={<CalendarPlus />} loading={loading} onClick={load}>
                Booking link
            </Button>
            {open && state && (
                <div className="absolute right-0 bottom-full z-20 mb-1 w-72 rounded-md border bg-card py-1 shadow-lg">
                    {!state.connected && (
                        <p className="px-3 py-2 text-xs text-muted-foreground">
                            Connect Cal.com under{' '}
                            <Link href="/account" className="text-primary">
                                Your account
                            </Link>{' '}
                            to share booking links.
                        </p>
                    )}
                    {state.error && <p className="px-3 py-2 text-xs text-destructive">{state.error}</p>}
                    {state.connected && !state.error && state.links.length === 0 && (
                        <p className="px-3 py-2 text-xs text-muted-foreground">No public event types in Cal.com.</p>
                    )}
                    {state.links.map((link) => (
                        <button
                            key={link.url}
                            type="button"
                            className="flex w-full items-center justify-between gap-3 px-3 py-1.5 text-left text-sm hover:bg-accent"
                            onClick={() => {
                                onPick(link.url);
                                setOpen(false);
                            }}
                        >
                            <span className="truncate">{link.title}</span>
                            <span className="figure shrink-0 text-[11px] text-muted-foreground">
                                {link.minutes} min
                            </span>
                        </button>
                    ))}
                </div>
            )}
        </div>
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
                        <Link href={`/contacts/${message.contact.id}`} className="text-xs text-primary hover:underline">
                            {fullName(message.contact)}
                        </Link>
                    )}
                    {message.deal && (
                        <Link
                            href={`/deals/${message.deal.id}`}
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
