import { Link, useForm } from '@inertiajs/react';
import {
    ArrowDownLeft,
    ArrowUpRight,
    CalendarPlus,
    ChevronUp,
    Copy,
    ExternalLink,
    Eye,
    FileText,
    Mail,
    MessageCircle,
    Reply,
    Send,
    Smartphone,
    User,
} from 'lucide-react';
import { useState } from 'react';
import { DraftButton } from '@/components/assistant';
import {
    Badge,
    Button,
    Dialog,
    Field,
    Input,
    MenuHeader,
    RowActions,
    Segmented,
    Textarea,
    cx,
    type MaybeAction,
} from '@/components/ui';
import { ago, dateTime, fullName } from '@/lib/format';
import { workspaceHeader } from '@/lib/http';
import { useTenant } from '@/layouts';
import type { Channel, Entity, Message, MessageTemplate } from '@/types';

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

export function MessageComposer({ entity, id }: { entity: Entity; id: string }) {
    const form = useForm({ channel: 'email' as Channel, to: '', subject: '', body: '' });

    return (
        <form
            className="space-y-2"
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
                        form.setData('body', form.data.body.trim() ? `${form.data.body.trimEnd()}\n\n${link}` : link)
                    }
                />
                <TemplatePicker
                    channel={form.data.channel}
                    onPick={(template) =>
                        form.setData({
                            ...form.data,
                            subject: template.subject ?? form.data.subject,
                            body: template.body,
                        })
                    }
                />
                <DraftButton
                    entity={entity}
                    id={id}
                    channel={form.data.channel}
                    seed={form.data.body}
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
    );
}

function TemplatePicker({ channel, onPick }: { channel: Channel; onPick: (template: MessageTemplate) => void }) {
    const [open, setOpen] = useState(false);
    const [templates, setTemplates] = useState<MessageTemplate[] | null>(null);

    const show = async () => {
        setOpen(true);
        if (templates) return;
        const response = await fetch('/settings/templates', {
            headers: { Accept: 'application/json', ...workspaceHeader() },
        });
        const body = response.ok ? ((await response.json()) as { templates: MessageTemplate[] }) : { templates: [] };
        setTemplates(body.templates);
    };
    const usable = (templates ?? []).filter((template) => template.channel === channel);

    return (
        <>
            <Button size="sm" tone="ghost" icon={<FileText />} onClick={() => void show()}>
                Template
            </Button>
            <Dialog open={open} onClose={() => setOpen(false)} title="Insert a template">
                {templates === null ? (
                    <p className="text-sm text-muted-foreground">Loading...</p>
                ) : usable.length === 0 ? (
                    <p className="text-sm text-muted-foreground">
                        No templates for this channel yet. Add them under{' '}
                        <Link href="/settings/templates" className="text-primary hover:underline">
                            Settings, Templates
                        </Link>
                        .
                    </p>
                ) : (
                    <ul className="divide-y rounded-md border">
                        {usable.map((template) => (
                            <li key={template.id}>
                                <button
                                    type="button"
                                    className="w-full px-3 py-2 text-left hover:bg-accent"
                                    onClick={() => {
                                        onPick(template);
                                        setOpen(false);
                                    }}
                                >
                                    <span className="block text-sm font-medium">{template.name}</span>
                                    <span className="block truncate text-xs text-muted-foreground">
                                        {template.body}
                                    </span>
                                </button>
                            </li>
                        ))}
                    </ul>
                )}
            </Dialog>
        </>
    );
}

export function MessageItem({ message }: { message: Message }) {
    const [open, setOpen] = useState(false);
    const Icon = channelIcon(message.channel);

    return (
        <li className="border-b border-rule px-4 py-2.5 last:border-0">
            <button type="button" className="flex w-full items-start gap-3 text-left" onClick={() => setOpen(!open)}>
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
                        {(message.clicks ?? 0) > 0 && (
                            <Badge tone="success">
                                {message.clicks === 1 ? 'Clicked' : `Clicked ${message.clicks} times`}
                            </Badge>
                        )}
                        {(message.clicks ?? 0) === 0 && (message.opens ?? 0) > 0 && <Badge>Opened</Badge>}
                    </span>
                    {message.subject && <span className="block truncate text-sm">{message.subject}</span>}
                    <span
                        className={cx('block text-xs text-muted-foreground', open ? 'whitespace-pre-line' : 'truncate')}
                    >
                        {open ? message.body_text : message.snippet}
                    </span>
                    {message.error && <span className="block text-xs text-destructive">{message.error}</span>}
                    <span className="figure text-[11px] text-muted-foreground">
                        {channelLabels[message.channel]} - {ago(message.sent_at)}
                    </span>
                </span>
            </button>
            {open && (
                <div className="mt-1 flex justify-end">
                    <Button size="sm" tone="ghost" icon={<ChevronUp />} onClick={() => setOpen(false)}>
                        Show less
                    </Button>
                </div>
            )}
        </li>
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
                <div className="absolute right-0 bottom-full z-20 mb-1 w-72 rounded-md border bg-card pb-1 shadow-lg">
                    <MenuHeader title="Booking links" onClose={() => setOpen(false)} />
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

export function messageActions(message: Message, onRead: () => void): MaybeAction[] {
    const record = message.deal
        ? `/deals/${message.deal.id}`
        : message.contact
          ? `/contacts/${message.contact.id}`
          : null;

    return [
        { label: 'Read', icon: Eye, onSelect: onRead },
        record && { label: message.direction === 'inbound' ? 'Reply' : 'Follow up', icon: Reply, href: record },
        message.contact && { label: 'Open contact', icon: User, href: `/contacts/${message.contact.id}` },
        message.deal && { label: 'Open deal', icon: ExternalLink, href: `/deals/${message.deal.id}` },
        message.from_address && {
            label: 'Copy address',
            icon: Copy,
            onSelect: () => navigator.clipboard?.writeText(message.from_address ?? ''),
        },
    ];
}

export function MessageRow({ message, actions }: { message: Message; actions?: MaybeAction[] }) {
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
            {actions && <RowActions label={`Actions for ${message.subject ?? 'this message'}`} actions={actions} />}
        </li>
    );
}
