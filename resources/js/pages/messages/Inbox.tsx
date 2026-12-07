import { Head, Link } from '@inertiajs/react';
import { ExternalLink, Inbox as InboxIcon } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import {
    MessageComposer,
    MessageRow,
    channelIcon,
    channelLabels,
    messageActions,
    statusTone,
} from '@/components/messages';
import {
    Badge,
    ButtonLink,
    ClearFilters,
    Dialog,
    Empty,
    PageHeader,
    Pagination,
    SearchInput,
    Segmented,
    Select,
    cx,
    useListQuery,
} from '@/components/ui';
import { dateTime, fullName } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Channel, Entity, MailboxConnection, Message, Paginated } from '@/types';

interface Props {
    messages: Paginated<Message>;
    filters: { channel: Channel | null; direction: 'inbound' | 'outbound' | null; q: string | null };
    mailboxes: MailboxConnection[];
}

export default function Inbox({ messages, filters, mailboxes }: Props) {
    const tenant = useTenant();
    const { params, visit } = useListQuery();
    const navigate = (changes: Partial<Props['filters']>) => visit(changes, { replace: true });
    const [selectedId, setSelectedId] = useState<string | null>(() => messages.data[0]?.id ?? null);
    const [mobileReading, setMobileReading] = useState<Message | null>(null);
    const listRef = useRef<HTMLUListElement>(null);
    const oldest = params.get('dir') === 'asc';
    const active = messages.data.find((message) => message.id === selectedId) ?? messages.data[0] ?? null;

    useEffect(() => {
        const media = window.matchMedia('(min-width: 1024px)');
        const sync = () => {
            if (media.matches) setMobileReading(null);
        };
        media.addEventListener('change', sync);
        return () => media.removeEventListener('change', sync);
    }, []);

    useEffect(() => {
        const onKey = (event: KeyboardEvent) => {
            if (event.metaKey || event.ctrlKey || event.altKey) return;
            const target = event.target as HTMLElement | null;
            if (target && (target.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(target.tagName)))
                return;
            if (messages.data.length === 0) return;
            if (event.key !== 'j' && event.key !== 'k') return;
            event.preventDefault();
            const index = active ? messages.data.findIndex((entry) => entry.id === active.id) : -1;
            const nextIndex =
                event.key === 'j' ? Math.min(messages.data.length - 1, index + 1) : Math.max(0, index - 1);
            const next = messages.data[nextIndex];
            if (next) {
                setSelectedId(next.id);
                (listRef.current?.children[nextIndex] as HTMLElement | undefined)?.scrollIntoView({ block: 'nearest' });
            }
        };
        window.addEventListener('keydown', onKey);
        return () => window.removeEventListener('keydown', onKey);
    }, [messages.data, active]);

    const openMessage = (message: Message) => {
        setSelectedId(message.id);
        if (!window.matchMedia('(min-width: 1024px)').matches) setMobileReading(message);
    };

    return (
        <>
            <Head title="Inbox" />
            <PageHeader
                collapsible
                eyebrow="Conversations"
                title="Inbox"
                controls={
                    <Segmented
                        value={filters.channel ?? 'all'}
                        onChange={(channel) => navigate({ channel: channel === 'all' ? null : (channel as Channel) })}
                        options={[
                            { value: 'all', label: 'All' },
                            { value: 'email', label: 'Email' },
                            { value: 'whatsapp', label: 'WhatsApp' },
                            { value: 'sms', label: 'SMS' },
                        ]}
                    />
                }
            >
                <div className="flex flex-wrap items-center gap-2">
                    <div className="w-36">
                        <Select
                            aria-label="Direction"
                            value={filters.direction ?? ''}
                            onChange={(event) =>
                                navigate({
                                    direction: (event.target.value || null) as 'inbound' | 'outbound' | null,
                                })
                            }
                        >
                            <option value="">Both ways</option>
                            <option value="inbound">Received</option>
                            <option value="outbound">Sent</option>
                        </Select>
                    </div>
                    <div className="w-32">
                        <Select
                            aria-label="Order"
                            value={oldest ? 'oldest' : 'newest'}
                            onChange={(event) =>
                                visit({
                                    sort: event.target.value === 'oldest' ? 'sent' : null,
                                    dir: event.target.value === 'oldest' ? 'asc' : null,
                                })
                            }
                        >
                            <option value="newest">Newest</option>
                            <option value="oldest">Oldest</option>
                        </Select>
                    </div>
                    <SearchInput placeholder="Search messages" />
                    <ClearFilters keys={['q', 'channel', 'direction']} />
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                {mailboxes.length === 0 && (
                    <p className="mb-3 text-sm text-muted-foreground">
                        <InboxIcon className="mr-1 inline size-4" />
                        Connect your mailbox on{' '}
                        <Link href={'/account'} className="text-primary hover:underline">
                            your account
                        </Link>{' '}
                        to bring in email and meetings with your contacts.
                    </p>
                )}
                {messages.data.length === 0 ? (
                    <div className="rounded-lg border bg-card">
                        <Empty title="No messages yet">
                            Email with your contacts and WhatsApp or SMS replies collect here.
                        </Empty>
                        <Pagination page={messages} />
                    </div>
                ) : (
                    <div className="overflow-hidden rounded-lg border bg-card lg:grid lg:min-h-[calc(100dvh-14rem)] lg:grid-cols-[minmax(0,26rem)_minmax(0,1fr)] xl:grid-cols-[minmax(0,30rem)_minmax(0,1fr)]">
                        <div className="flex flex-col lg:max-h-[calc(100dvh-14rem)] lg:border-r">
                            <ul ref={listRef} className="flex-1 overflow-y-auto">
                                {messages.data.map((message) => (
                                    <MessageRow
                                        key={message.id}
                                        message={message}
                                        selected={active?.id === message.id}
                                        onSelect={() => openMessage(message)}
                                        actions={messageActions(message, () => openMessage(message))}
                                    />
                                ))}
                            </ul>
                            <Pagination page={messages} />
                        </div>
                        <div className="hidden min-w-0 flex-col lg:flex lg:max-h-[calc(100dvh-14rem)]">
                            {active ? (
                                <MessageDetail message={active} timezone={tenant.timezone} />
                            ) : (
                                <Empty title="Pick a message">
                                    Select a conversation on the left to read and reply.
                                </Empty>
                            )}
                        </div>
                    </div>
                )}
            </div>
            <Dialog
                open={mobileReading !== null}
                onClose={() => setMobileReading(null)}
                title={mobileReading?.subject || 'Message'}
            >
                {mobileReading && <MessageDetail message={mobileReading} timezone={tenant.timezone} compact />}
            </Dialog>
        </>
    );
}

function MessageDetail({ message, timezone, compact }: { message: Message; timezone: string; compact?: boolean }) {
    const Icon = channelIcon(message.channel);
    const replyEntity: Entity | null = message.deal_id ? 'deal' : message.contact_id ? 'contact' : null;
    const replyId = message.deal_id ?? message.contact_id;
    const replyTo =
        message.direction === 'inbound'
            ? (message.from_address ?? '')
            : (message.to_addresses?.split(',')[0]?.trim() ?? '');
    const replySubject =
        message.channel === 'email' && message.subject
            ? message.subject.startsWith('Re:')
                ? message.subject
                : `Re: ${message.subject}`
            : '';

    return (
        <div className={cx('flex min-h-0 flex-1 flex-col', compact && 'gap-4')}>
            <header className={cx('space-y-3 border-b', compact ? 'pb-4' : 'px-6 py-4')}>
                <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="min-w-0 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                            <Icon className="size-4 text-muted-foreground" />
                            <h2 className="text-base font-semibold">
                                {message.subject || `${channelLabels[message.channel]} message`}
                            </h2>
                            <Badge tone={statusTone(message.status)}>{message.status}</Badge>
                        </div>
                        <p className="figure text-xs text-muted-foreground">
                            {dateTime(message.sent_at, timezone)} · {channelLabels[message.channel]}
                        </p>
                    </div>
                    <div className="flex flex-wrap items-center gap-1.5">
                        {message.contact && (
                            <ButtonLink size="sm" href={`/contacts/${message.contact.id}`} iconAfter={<ExternalLink />}>
                                {fullName(message.contact)}
                            </ButtonLink>
                        )}
                        {message.deal && (
                            <ButtonLink size="sm" href={`/deals/${message.deal.id}`} iconAfter={<ExternalLink />}>
                                {message.deal.title}
                            </ButtonLink>
                        )}
                    </div>
                </div>
                <dl className="grid grid-cols-[3.5rem_1fr] gap-x-3 gap-y-1 text-xs">
                    <dt className="text-muted-foreground">From</dt>
                    <dd className="figure truncate">
                        {message.from_name
                            ? `${message.from_name} <${message.from_address ?? ''}>`
                            : (message.from_address ?? '-')}
                    </dd>
                    <dt className="text-muted-foreground">To</dt>
                    <dd className="figure truncate">{message.to_addresses ?? '-'}</dd>
                </dl>
            </header>
            <div
                className={cx(
                    'flex-1 overflow-y-auto text-sm leading-relaxed whitespace-pre-line',
                    compact ? 'py-2' : 'p-6',
                )}
            >
                {message.body_text || message.snippet || 'No text.'}
                {message.metadata?.whatsapp_media_id && (
                    <a className="mt-2 block text-primary hover:underline" href={`/messages/${message.id}/attachment`}>
                        Download WhatsApp attachment
                    </a>
                )}
                {message.error && (
                    <p className="mt-4 rounded-md border border-destructive/30 bg-destructive/8 px-3 py-2 text-xs text-destructive">
                        {message.error}
                    </p>
                )}
            </div>
            {replyEntity && replyId && (
                <div className={cx('border-t bg-secondary/25', compact ? 'pt-4' : 'p-4')}>
                    <MessageComposer
                        key={message.id}
                        entity={replyEntity}
                        id={replyId}
                        phone={message.contact?.phone}
                        name={message.contact ? fullName(message.contact) : undefined}
                        defaultChannel={message.channel}
                        defaultTo={replyTo}
                        defaultSubject={replySubject}
                    />
                </div>
            )}
        </div>
    );
}
