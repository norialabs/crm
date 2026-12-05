import { Head, Link } from '@inertiajs/react';
import { Inbox as InboxIcon } from 'lucide-react';
import { useState } from 'react';
import { MessageRow, channelLabels, messageActions } from '@/components/messages';
import {
    ClearFilters,
    Dialog,
    Empty,
    PageHeader,
    Pagination,
    SearchInput,
    Segmented,
    useListQuery,
} from '@/components/ui';
import { dateTime, fullName } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Channel, MailboxConnection, Message, Paginated } from '@/types';

interface Props {
    messages: Paginated<Message>;
    filters: { channel: Channel | null; direction: 'inbound' | 'outbound' | null; q: string | null };
    mailboxes: MailboxConnection[];
}

export default function Inbox({ messages, filters, mailboxes }: Props) {
    const tenant = useTenant();
    const { params, visit } = useListQuery();
    const navigate = (changes: Partial<Props['filters']>) => visit(changes, { replace: true });
    const [reading, setReading] = useState<Message | null>(null);
    const oldest = params.get('dir') === 'asc';

    return (
        <>
            <Head title="Inbox" />
            <PageHeader collapsible eyebrow="Conversations" title="Inbox">
                <div className="flex flex-wrap gap-2">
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
                    <Segmented
                        value={filters.direction ?? 'all'}
                        onChange={(direction) =>
                            navigate({ direction: direction === 'all' ? null : (direction as 'inbound' | 'outbound') })
                        }
                        options={[
                            { value: 'all', label: 'Both ways' },
                            { value: 'inbound', label: 'Received' },
                            { value: 'outbound', label: 'Sent' },
                        ]}
                    />
                    <Segmented
                        value={oldest ? 'oldest' : 'newest'}
                        onChange={(order) =>
                            visit({ sort: order === 'oldest' ? 'sent' : null, dir: order === 'oldest' ? 'asc' : null })
                        }
                        options={[
                            { value: 'newest', label: 'Newest' },
                            { value: 'oldest', label: 'Oldest' },
                        ]}
                    />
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
                <div className="rounded-lg border bg-card">
                    {messages.data.length === 0 ? (
                        <Empty title="No messages yet">
                            Email with your contacts and WhatsApp or SMS replies collect here.
                        </Empty>
                    ) : (
                        <ul>
                            {messages.data.map((message) => (
                                <MessageRow
                                    key={message.id}
                                    message={message}
                                    actions={messageActions(message, () => setReading(message))}
                                />
                            ))}
                        </ul>
                    )}
                    <Pagination page={messages} />
                </div>
            </div>
            <Dialog open={reading !== null} onClose={() => setReading(null)} title={reading?.subject || 'Message'}>
                {reading && (
                    <div className="space-y-3 text-sm">
                        <dl className="grid grid-cols-[5rem_1fr] gap-x-3 gap-y-1 text-xs">
                            <dt className="text-muted-foreground">From</dt>
                            <dd className="figure">
                                {reading.from_name
                                    ? `${reading.from_name} <${reading.from_address ?? ''}>`
                                    : reading.from_address}
                            </dd>
                            <dt className="text-muted-foreground">To</dt>
                            <dd className="figure">{reading.to_addresses ?? '-'}</dd>
                            <dt className="text-muted-foreground">Sent</dt>
                            <dd className="figure">
                                {dateTime(reading.sent_at, tenant.timezone)}, {channelLabels[reading.channel]}
                            </dd>
                            {reading.contact && (
                                <>
                                    <dt className="text-muted-foreground">Contact</dt>
                                    <dd>
                                        <Link
                                            href={`/contacts/${reading.contact.id}`}
                                            className="text-primary hover:underline"
                                        >
                                            {fullName(reading.contact)}
                                        </Link>
                                    </dd>
                                </>
                            )}
                        </dl>
                        <p className="max-h-[60vh] overflow-y-auto border-t pt-3 whitespace-pre-line">
                            {reading.body_text || reading.snippet || 'No text.'}
                        </p>
                    </div>
                )}
            </Dialog>
        </>
    );
}
