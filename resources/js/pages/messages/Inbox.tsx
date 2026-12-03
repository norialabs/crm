import { Head, Link, router } from '@inertiajs/react';
import { Inbox as InboxIcon, Search } from 'lucide-react';
import { useEffect, useState } from 'react';
import { MessageRow } from '@/components/messages';
import { Empty, Input, PageHeader, Pagination, Segmented } from '@/components/ui';
import { useTenant } from '@/layouts';
import type { Channel, MailboxConnection, Message, Paginated } from '@/types';

interface Props {
    messages: Paginated<Message>;
    filters: { channel: Channel | null; direction: 'inbound' | 'outbound' | null; q: string | null };
    mailboxes: MailboxConnection[];
}

export default function Inbox({ messages, filters, mailboxes }: Props) {
    const tenant = useTenant();
    const [q, setQ] = useState(filters.q ?? '');
    const navigate = (changes: Partial<Props['filters']>) => {
        const next = { ...filters, ...changes };
        router.get(tenant.path('/inbox'), Object.fromEntries(Object.entries(next).filter(([, value]) => value)), {
            preserveState: true,
            replace: true,
        });
    };

    useEffect(() => {
        if (q === (filters.q ?? '')) return;
        const timer = setTimeout(() => navigate({ q: q || null }), 300);
        return () => clearTimeout(timer);
    });

    return (
        <>
            <Head title="Inbox" />
            <PageHeader eyebrow="Conversations" title="Inbox">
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
                    <div className="relative w-64">
                        <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
                        <Input
                            className="pl-9"
                            placeholder="Subject or text"
                            value={q}
                            onChange={(event) => setQ(event.target.value)}
                        />
                    </div>
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                {mailboxes.length === 0 && (
                    <p className="mb-3 text-sm text-muted-foreground">
                        <InboxIcon className="mr-1 inline size-4" />
                        Connect your mailbox on{' '}
                        <Link href={tenant.path('/account')} className="text-primary hover:underline">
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
                                <MessageRow key={message.id} message={message} />
                            ))}
                        </ul>
                    )}
                    <Pagination page={messages} />
                </div>
            </div>
        </>
    );
}
