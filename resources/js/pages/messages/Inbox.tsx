import { Head, Link, router } from '@inertiajs/react';
import {
    Bot,
    Clock,
    ExternalLink,
    Hand,
    Inbox as InboxIcon,
    MessageCircle,
    Pause,
    Play,
    Send,
    UserRound,
} from 'lucide-react';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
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
    Button,
    ButtonLink,
    ClearFilters,
    Dialog,
    Empty,
    Input,
    PageHeader,
    Pagination,
    SearchInput,
    Segmented,
    Select,
    Textarea,
    cx,
    useListQuery,
} from '@/components/ui';
import { dateTime, fullName } from '@/lib/format';
import { postJSON, workspaceHeader } from '@/lib/http';
import { useTenant } from '@/layouts';
import type {
    Channel,
    Choice,
    Entity,
    MailboxConnection,
    Message,
    Paginated,
    QualificationStatus,
    ThreadAIState,
    WhatsAppConnectionSummary,
    WhatsAppThread,
} from '@/types';

interface Props {
    messages: Paginated<Message>;
    filters: {
        channel: Channel | null;
        direction: 'inbound' | 'outbound' | null;
        q: string | null;
        ai_state: ThreadAIState | null;
        qualification_status: QualificationStatus | null;
        thread_status: 'open' | 'closed' | null;
        thread_queue: string | null;
    };
    mailboxes: MailboxConnection[];
    threads?: WhatsAppThread[];
    thread_members?: Choice[];
    thread_viewer_id: string;
    thread_page: number;
    more_threads: boolean;
    whatsapp_connections?: WhatsAppConnectionSummary[];
    enabled_channels?: Channel[];
}

interface ThreadDetail {
    thread: WhatsAppThread;
    messages: Message[];
    window_open: boolean;
    window_expires_at: string | null;
    ai_live: boolean;
    older: string | null;
}

const pauseChoices = [
    { label: '30m', minutes: 30 },
    { label: '1h', minutes: 60 },
    { label: '4h', minutes: 240 },
    { label: '24h', minutes: 1440 },
    { label: 'Until resumed', minutes: undefined },
];

export default function Inbox({
    messages,
    filters,
    mailboxes,
    threads = [],
    thread_members = [],
    thread_viewer_id,
    thread_page,
    more_threads,
    enabled_channels = ['email', 'whatsapp', 'sms'],
}: Props) {
    const tenant = useTenant();
    const { params, visit } = useListQuery();
    const navigate = (changes: Partial<Props['filters']>) =>
        visit({ ...changes, thread_page: null }, { replace: true });

    const onlyWhatsApp = tenant.features.whatsapp && !tenant.features.email && !tenant.features.sms;
    const requestedThread = params.get('thread');
    const [view, setView] = useState<'conversations' | 'messages'>(() =>
        tenant.features.whatsapp &&
        (onlyWhatsApp || Boolean(requestedThread) || Boolean(filters.thread_queue) || thread_page > 1)
            ? 'conversations'
            : 'messages',
    );

    const [selectedId, setSelectedId] = useState<string | null>(() => messages.data[0]?.id ?? null);
    const [mobileReading, setMobileReading] = useState<Message | null>(null);
    const listRef = useRef<HTMLUListElement>(null);
    const oldest = params.get('dir') === 'asc';
    const active = messages.data.find((message) => message.id === selectedId) ?? messages.data[0] ?? null;

    const channelOptions = useMemo(
        () => [
            { value: 'all', label: 'All' },
            ...enabled_channels.map((ch) => ({ value: ch, label: channelLabels[ch] })),
        ],
        [enabled_channels],
    );

    useEffect(() => {
        const media = window.matchMedia('(min-width: 1024px)');
        const sync = () => {
            if (media.matches) setMobileReading(null);
        };
        media.addEventListener('change', sync);
        return () => media.removeEventListener('change', sync);
    }, []);

    useEffect(() => {
        if (view !== 'messages') return;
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
    }, [messages.data, active, view]);

    const openMessage = (message: Message) => {
        setSelectedId(message.id);
        if (!window.matchMedia('(min-width: 1024px)').matches) setMobileReading(message);
    };

    return (
        <>
            <Head title="Inbox" />
            <PageHeader
                collapsible
                eyebrow={view === 'conversations' ? 'WhatsApp' : 'Conversations'}
                title="Inbox"
                controls={
                    tenant.features.whatsapp ? (
                        <div className="flex flex-wrap items-center gap-2">
                            {!onlyWhatsApp && (
                                <Segmented
                                    value={view}
                                    onChange={(next) => setView(next as 'conversations' | 'messages')}
                                    options={[
                                        { value: 'conversations', label: 'Conversations' },
                                        { value: 'messages', label: 'All messages' },
                                    ]}
                                />
                            )}
                            {view === 'messages' && channelOptions.length > 2 && (
                                <Segmented
                                    value={filters.channel ?? 'all'}
                                    onChange={(channel) =>
                                        navigate({ channel: channel === 'all' ? null : (channel as Channel) })
                                    }
                                    options={channelOptions}
                                />
                            )}
                        </div>
                    ) : channelOptions.length > 2 ? (
                        <Segmented
                            value={filters.channel ?? 'all'}
                            onChange={(channel) =>
                                navigate({ channel: channel === 'all' ? null : (channel as Channel) })
                            }
                            options={channelOptions}
                        />
                    ) : undefined
                }
            >
                {view === 'conversations' ? (
                    <div className="flex flex-wrap items-center gap-2">
                        <div className="w-40">
                            <Select
                                aria-label="Conversation queue"
                                value={filters.thread_queue ?? ''}
                                onChange={(event) =>
                                    navigate({ thread_queue: event.target.value || null, thread_status: null })
                                }
                            >
                                <option value="">All conversations</option>
                                <option value="mine">Mine</option>
                                <option value="unassigned">Unassigned</option>
                                <option value="human">Needs human</option>
                                <option value="expiring">Expiring</option>
                            </Select>
                        </div>
                        <div className="w-40">
                            <Select
                                aria-label="AI state"
                                value={filters.ai_state ?? ''}
                                onChange={(event) =>
                                    navigate({
                                        ai_state: (event.target.value || null) as ThreadAIState | null,
                                    })
                                }
                            >
                                <option value="">Any AI state</option>
                                <option value="handoff">Needs a person</option>
                                <option value="active">AI replying</option>
                                <option value="paused">AI paused</option>
                            </Select>
                        </div>
                        <div className="w-40">
                            <Select
                                aria-label="Qualification"
                                value={filters.qualification_status ?? ''}
                                onChange={(event) =>
                                    navigate({
                                        qualification_status: (event.target.value ||
                                            null) as QualificationStatus | null,
                                    })
                                }
                            >
                                <option value="">Any lead status</option>
                                <option value="new">New</option>
                                <option value="qualifying">Qualifying</option>
                                <option value="qualified">Qualified</option>
                                <option value="disqualified">Disqualified</option>
                            </Select>
                        </div>
                        <div className="w-32">
                            <Select
                                aria-label="Thread status"
                                value={filters.thread_status ?? ''}
                                onChange={(event) =>
                                    navigate({
                                        thread_status: (event.target.value || null) as 'open' | 'closed' | null,
                                    })
                                }
                            >
                                <option value="">Open and closed</option>
                                <option value="open">Open</option>
                                <option value="closed">Closed</option>
                            </Select>
                        </div>
                        <SearchInput placeholder="Search conversations" />
                        <ClearFilters
                            keys={[
                                'q',
                                'ai_state',
                                'qualification_status',
                                'thread_status',
                                'thread_queue',
                                'thread_page',
                            ]}
                        />
                        <Button size="sm" tone="ghost" onClick={() => router.reload()}>
                            Refresh queue
                        </Button>
                    </div>
                ) : (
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
                )}
            </PageHeader>
            <div className="p-4 sm:p-6">
                {tenant.features.email && mailboxes.length === 0 && view === 'messages' && (
                    <p className="mb-3 text-sm text-muted-foreground">
                        <InboxIcon className="mr-1 inline size-4" />
                        Connect your mailbox on{' '}
                        <Link href="/account" className="text-primary hover:underline">
                            your account
                        </Link>{' '}
                        to bring in email and meetings with your contacts.
                    </p>
                )}
                {view === 'conversations' ? (
                    <>
                        <WhatsAppConversations
                            key={`${filters.thread_queue ?? ''}:${thread_page}`}
                            initialThreads={threads}
                            initialThreadId={requestedThread}
                            timezone={tenant.timezone}
                            dealsEnabled={tenant.features.deals}
                            members={thread_members}
                            viewerId={thread_viewer_id}
                        />
                        {(thread_page > 1 || more_threads) && (
                            <nav aria-label="Conversation pages" className="flex justify-end gap-2">
                                <Button
                                    size="sm"
                                    disabled={thread_page <= 1}
                                    onClick={() => visit({ thread_page: thread_page - 1, thread: null })}
                                >
                                    Previous
                                </Button>
                                <Button
                                    size="sm"
                                    disabled={!more_threads}
                                    onClick={() => visit({ thread_page: thread_page + 1, thread: null })}
                                >
                                    Next
                                </Button>
                            </nav>
                        )}
                    </>
                ) : messages.data.length === 0 ? (
                    <div className="rounded-lg border bg-card">
                        <Empty title="No messages yet">
                            {tenant.features.email
                                ? 'Email with your contacts and WhatsApp or SMS replies collect here.'
                                : 'Messages and replies on your enabled channels collect here.'}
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

function qualificationTone(status: QualificationStatus): 'neutral' | 'primary' | 'success' | 'destructive' {
    switch (status) {
        case 'qualified':
            return 'success';
        case 'qualifying':
            return 'primary';
        case 'disqualified':
            return 'destructive';
        default:
            return 'neutral';
    }
}

function ThreadAIStateBadge({ thread }: { thread: WhatsAppThread }) {
    if (thread.ai_state === 'handoff') {
        return (
            <Badge tone="warning">
                <Hand className="mr-1 inline size-3" />
                Needs a person
            </Badge>
        );
    }
    if (thread.ai_state === 'paused' && (!thread.ai_paused_until || Date.parse(thread.ai_paused_until) > Date.now())) {
        return (
            <Badge tone="neutral">
                <Pause className="mr-1 inline size-3" />
                Paused
            </Badge>
        );
    }
    return (
        <Badge tone="success">
            <Bot className="mr-1 inline size-3" />
            AI active
        </Badge>
    );
}

function WhatsAppConversations({
    initialThreads,
    initialThreadId,
    timezone,
    dealsEnabled,
    members,
    viewerId,
}: {
    initialThreads: WhatsAppThread[];
    initialThreadId: string | null;
    timezone: string;
    dealsEnabled: boolean;
    members: Choice[];
    viewerId: string;
}) {
    const [threads, setThreads] = useState<WhatsAppThread[]>(initialThreads);
    const [activeId, setActiveId] = useState<string | null>(() => initialThreadId ?? initialThreads[0]?.id ?? null);
    const selectedThread = useRef(activeId);
    const [detail, setDetail] = useState<ThreadDetail | null>(null);
    const [loading, setLoading] = useState(false);
    const [loadingOlder, setLoadingOlder] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const [reply, setReply] = useState('');
    const [templateName, setTemplateName] = useState('');
    const [templateLang, setTemplateLang] = useState('en');
    const [templateParams, setTemplateParams] = useState('');
    const [keepAI, setKeepAI] = useState(false);
    const [sending, setSending] = useState(false);
    const [assigning, setAssigning] = useState(false);
    const [pauseOpen, setPauseOpen] = useState(false);
    const bottomRef = useRef<HTMLDivElement>(null);
    const historyRef = useRef<HTMLDivElement>(null);
    const historyAnchor = useRef<{ thread: string; top: number; height: number } | null>(null);
    const historyRequest = useRef<AbortController>(null);

    useEffect(() => {
        setThreads(initialThreads);
    }, [initialThreads]);

    const loadThread = useCallback(async (threadId: string) => {
        if (selectedThread.current !== threadId) return;
        historyRequest.current?.abort();
        const request = new AbortController();
        historyRequest.current = request;
        historyAnchor.current = null;
        setLoading(true);
        setLoadingOlder(false);
        setError(null);
        try {
            const response = await fetch(`/inbox/threads/${threadId}`, {
                credentials: 'same-origin',
                headers: { Accept: 'application/json', ...workspaceHeader() },
                signal: request.signal,
            });
            if (!response.ok) {
                throw new Error('Could not load conversation.');
            }
            const data = (await response.json()) as ThreadDetail;
            if (request.signal.aborted) return;
            setDetail(data);
            setThreads((current) =>
                current.map((item) => (item.id === data.thread.id ? { ...data.thread, unread_count: 0 } : item)),
            );
        } catch (err) {
            if (request.signal.aborted) return;
            setError(err instanceof Error ? err.message : 'Could not load conversation.');
            setDetail(null);
        } finally {
            if (!request.signal.aborted) setLoading(false);
        }
    }, []);

    useEffect(() => {
        if (activeId) {
            void loadThread(activeId);
        } else {
            setDetail(null);
        }
        return () => historyRequest.current?.abort();
    }, [activeId, loadThread]);

    useLayoutEffect(() => {
        const anchor = historyAnchor.current;
        const panel = historyRef.current;
        if (anchor && panel && anchor.thread === detail?.thread.id) {
            historyAnchor.current = null;
            panel.scrollTop = anchor.top + panel.scrollHeight - anchor.height;
            return;
        }
        bottomRef.current?.scrollIntoView({ block: 'end' });
    }, [detail?.thread.id, detail?.messages.length]);

    const loadOlder = async () => {
        const current = detail;
        if (!current?.older || loadingOlder) return;
        const request = historyRequest.current;
        setLoadingOlder(true);
        setError(null);
        try {
            const response = await fetch(
                `/inbox/threads/${current.thread.id}?before=${encodeURIComponent(current.older)}`,
                {
                    headers: { Accept: 'application/json', ...workspaceHeader() },
                    signal: request?.signal,
                },
            );
            if (!response.ok) throw new Error('Could not load earlier messages.');
            const page = (await response.json()) as ThreadDetail;
            if (request?.signal.aborted) return;
            const panel = historyRef.current;
            if (panel && page.messages.length > 0) {
                historyAnchor.current = { thread: current.thread.id, top: panel.scrollTop, height: panel.scrollHeight };
            }
            setDetail((active) =>
                active?.thread.id === current.thread.id && active.older === current.older
                    ? { ...active, older: page.older, messages: [...page.messages, ...active.messages] }
                    : active,
            );
        } catch (err) {
            if (!request?.signal.aborted)
                setError(err instanceof Error ? err.message : 'Could not load earlier messages.');
        } finally {
            if (!request?.signal.aborted) setLoadingOlder(false);
        }
    };

    const updateThreadInState = (updated: WhatsAppThread) => {
        setThreads((current) =>
            current.map((item) =>
                item.id === updated.id ? { ...item, ...updated, unread_count: item.unread_count } : item,
            ),
        );
        setDetail((current) =>
            current?.thread.id === updated.id ? { ...current, thread: { ...current.thread, ...updated } } : current,
        );
    };

    const assign = async (assignee: string | null) => {
        if (!detail || assigning) return;
        setAssigning(true);
        setError(null);
        try {
            const data = await postJSON<{ thread: WhatsAppThread }>(
                `/inbox/threads/${detail.thread.id}/assignment`,
                { assignee_id: assignee, previous_id: detail.thread.assignee_id },
                'PUT',
            );
            updateThreadInState(data.thread);
        } catch (err) {
            setError(err instanceof Error ? err.message : 'Could not change the assignee.');
        } finally {
            setAssigning(false);
        }
    };

    const pauseAI = async (minutes?: number) => {
        if (!detail) return;
        setError(null);
        setPauseOpen(false);
        try {
            const data = await postJSON<{ thread: WhatsAppThread }>(
                `/inbox/threads/${detail.thread.id}/ai/pause`,
                minutes ? { minutes } : {},
            );
            updateThreadInState(data.thread);
            setDetail((current) => (current ? { ...current, ai_live: false } : current));
        } catch (err) {
            setError(err instanceof Error ? err.message : 'Could not pause AI.');
        }
    };

    const resumeAI = async () => {
        if (!detail) return;
        setError(null);
        try {
            const data = await postJSON<{ thread: WhatsAppThread }>(`/inbox/threads/${detail.thread.id}/ai/resume`, {});
            updateThreadInState(data.thread);
            setDetail((current) => (current ? { ...current, ai_live: true } : current));
        } catch (err) {
            setError(err instanceof Error ? err.message : 'Could not resume AI.');
        }
    };

    const toggleStatus = async () => {
        if (!detail) return;
        const nextStatus = detail.thread.status === 'open' ? 'closed' : 'open';
        setError(null);
        try {
            const data = await postJSON<{ thread: WhatsAppThread }>(
                `/inbox/threads/${detail.thread.id}/status`,
                { status: nextStatus },
                'PUT',
            );
            updateThreadInState(data.thread);
        } catch (err) {
            setError(err instanceof Error ? err.message : 'Could not update conversation status.');
        }
    };

    const sendReply = async () => {
        if (!detail) return;
        const useTemplate = !detail.window_open || templateName.trim() !== '';
        if (!useTemplate && !reply.trim()) return;
        if (useTemplate && !templateName.trim()) return;
        setSending(true);
        setError(null);
        try {
            const payload = useTemplate
                ? {
                      template: templateName.trim(),
                      template_language: templateLang.trim() || 'en',
                      template_parameters: templateParams
                          .split('\n')
                          .map((line) => line.trim())
                          .filter(Boolean),
                      body: reply.trim(),
                      keep_ai: true,
                  }
                : { body: reply.trim(), keep_ai: keepAI };
            await postJSON<{ message: Message }>(`/inbox/threads/${detail.thread.id}/reply`, payload);
            setReply('');
            setTemplateName('');
            setTemplateParams('');
            await loadThread(detail.thread.id);
        } catch (err) {
            setError(err instanceof Error ? err.message : 'Could not send WhatsApp reply.');
        } finally {
            setSending(false);
        }
    };

    if (threads.length === 0 && !activeId) {
        return (
            <div className="rounded-lg border bg-card">
                <Empty title="No conversations match">
                    Try a different queue or clear the filters. New conversations appear here when your WhatsApp sender
                    receives messages.
                </Empty>
            </div>
        );
    }

    const thread = detail?.thread ?? threads.find((item) => item.id === activeId) ?? null;

    return (
        <div className="overflow-hidden rounded-lg border bg-card lg:grid lg:min-h-[calc(100dvh-14rem)] lg:grid-cols-[minmax(0,20rem)_minmax(0,1fr)] xl:grid-cols-[minmax(0,21rem)_minmax(0,1fr)_18rem]">
            <div className="flex max-h-[calc(100dvh-14rem)] flex-col border-b lg:border-r lg:border-b-0">
                <ul className="flex-1 divide-y overflow-y-auto">
                    {threads.map((item) => {
                        const displayName = item.contact
                            ? fullName(item.contact)
                            : item.contact_name || item.contact_phone;
                        const selected = activeId === item.id;
                        const person = members.find((member) => member.id === item.assignee_id);
                        const expiry = item.last_inbound_at && Date.parse(item.last_inbound_at) + 24 * 60 * 60 * 1000;
                        return (
                            <li key={item.id}>
                                <button
                                    type="button"
                                    onClick={() => {
                                        if (item.id !== activeId) {
                                            selectedThread.current = item.id;
                                            setDetail(null);
                                            setActiveId(item.id);
                                        }
                                    }}
                                    className={cx(
                                        'flex w-full items-start gap-3 px-4 py-3 text-left transition-colors hover:bg-accent/60',
                                        selected && 'bg-secondary',
                                    )}
                                >
                                    <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-full bg-primary/10 text-primary">
                                        <MessageCircle className="size-4" />
                                    </span>
                                    <span className="min-w-0 flex-1 space-y-1">
                                        <span className="flex items-center justify-between gap-2">
                                            <span className="truncate text-sm font-medium">{displayName}</span>
                                            {item.unread_count > 0 && (
                                                <span className="figure rounded-full bg-primary px-1.5 text-[10px] leading-4 font-semibold text-primary-foreground">
                                                    {item.unread_count}
                                                </span>
                                            )}
                                        </span>
                                        <span className="figure block truncate text-xs text-muted-foreground">
                                            {item.contact_phone} · {person?.label ?? 'Unassigned'}
                                        </span>
                                        {item.status === 'open' && expiry && (
                                            <span className="block text-xs text-muted-foreground">
                                                {expiry > Date.now()
                                                    ? `Reply window ends ${dateTime(new Date(expiry).toISOString(), timezone)}`
                                                    : 'Reply window closed'}
                                            </span>
                                        )}
                                        {item.handoff_at && item.handoff_urgency && (
                                            <span className="block text-xs text-muted-foreground">
                                                Waiting for a person since {dateTime(item.handoff_at, timezone)}
                                            </span>
                                        )}
                                        <span className="flex flex-wrap items-center gap-1">
                                            <ThreadAIStateBadge thread={item} />
                                            <Badge tone={qualificationTone(item.qualification_status)}>
                                                {item.qualification_status}
                                                {item.qualification_score !== null
                                                    ? ` ${item.qualification_score}`
                                                    : ''}
                                            </Badge>
                                        </span>
                                    </span>
                                </button>
                            </li>
                        );
                    })}
                </ul>
            </div>

            <div className="flex min-h-[28rem] min-w-0 flex-col lg:max-h-[calc(100dvh-14rem)]">
                {loading && !detail ? (
                    <div className="flex flex-1 items-center justify-center p-8 text-sm text-muted-foreground">
                        Loading conversation...
                    </div>
                ) : !thread || !detail ? (
                    <Empty title="Pick a conversation">Select a WhatsApp chat to view messages and lead details.</Empty>
                ) : (
                    <>
                        <header className="flex flex-wrap items-center justify-between gap-3 border-b px-4 py-3">
                            <div className="min-w-0">
                                <p className="truncate text-sm font-semibold">
                                    {thread.contact
                                        ? fullName(thread.contact)
                                        : thread.contact_name || thread.contact_phone}
                                </p>
                                <p className="figure text-xs text-muted-foreground">{thread.contact_phone}</p>
                            </div>
                            <div className="flex flex-wrap items-center gap-2">
                                <ThreadAIStateBadge thread={thread} />
                                {detail.ai_live ? (
                                    <div className="relative">
                                        <Button
                                            size="sm"
                                            icon={<Pause />}
                                            onClick={() => setPauseOpen((open) => !open)}
                                        >
                                            Pause AI
                                        </Button>
                                        {pauseOpen && (
                                            <div className="absolute right-0 z-20 mt-1 w-40 rounded-md border bg-card p-1 shadow-lg">
                                                {pauseChoices.map((choice) => (
                                                    <button
                                                        key={choice.label}
                                                        type="button"
                                                        onClick={() => void pauseAI(choice.minutes)}
                                                        className="block w-full rounded px-2.5 py-1.5 text-left text-xs hover:bg-accent"
                                                    >
                                                        {choice.minutes ? `For ${choice.label}` : choice.label}
                                                    </button>
                                                ))}
                                            </div>
                                        )}
                                    </div>
                                ) : (
                                    <Button size="sm" icon={<Play />} onClick={() => void resumeAI()}>
                                        Resume AI
                                    </Button>
                                )}
                                {!thread.assignee_id && (
                                    <Button size="sm" disabled={assigning} onClick={() => void assign(viewerId)}>
                                        Claim
                                    </Button>
                                )}
                                <Select
                                    aria-label="Assigned to"
                                    value={thread.assignee_id ?? ''}
                                    disabled={assigning}
                                    onChange={(event) => void assign(event.target.value || null)}
                                >
                                    <option value="">Unassigned</option>
                                    {members.map((member) => (
                                        <option key={member.id} value={member.id}>
                                            {member.label}
                                        </option>
                                    ))}
                                </Select>
                                <Button size="sm" tone="ghost" onClick={() => void toggleStatus()}>
                                    {thread.status === 'open' ? 'Close' : 'Reopen'}
                                </Button>
                            </div>
                        </header>

                        {thread.handoff_urgency && thread.ai_note && (
                            <div className="flex items-start gap-2 border-b border-warning/30 bg-warning/10 px-4 py-2 text-xs">
                                <Hand className="mt-0.5 size-4 shrink-0 text-warning" />
                                <span>
                                    <span className="font-medium">
                                        Handed to a person
                                        {thread.handoff_urgency ? ` (${thread.handoff_urgency})` : ''}:
                                    </span>{' '}
                                    {thread.ai_note}
                                    {thread.qualification_summary && (
                                        <span className="mt-1 block">{thread.qualification_summary}</span>
                                    )}
                                    <span className="mt-1 block">
                                        {detail.window_open
                                            ? 'Next: reply to the customer.'
                                            : 'Next: reach out with an approved template.'}
                                    </span>
                                </span>
                            </div>
                        )}

                        {error && (
                            <div className="border-b border-destructive/30 bg-destructive/10 px-4 py-2 text-xs text-destructive">
                                {error}
                            </div>
                        )}

                        <div ref={historyRef} className="flex-1 space-y-3 overflow-y-auto bg-secondary/20 p-4">
                            {detail.older && (
                                <Button size="sm" loading={loadingOlder} onClick={() => void loadOlder()}>
                                    Load earlier messages
                                </Button>
                            )}
                            {detail.messages.length === 0 ? (
                                <p className="text-center text-xs text-muted-foreground">No messages yet.</p>
                            ) : (
                                detail.messages.map((message) => {
                                    const inbound = message.direction === 'inbound';
                                    const byAI = message.metadata?.author === 'ai';
                                    return (
                                        <div
                                            key={message.id}
                                            className={cx('flex', inbound ? 'justify-start' : 'justify-end')}
                                        >
                                            <div
                                                className={cx(
                                                    'max-w-[78%] rounded-xl px-3.5 py-2 text-sm shadow-xs',
                                                    inbound
                                                        ? 'rounded-bl-xs border bg-card'
                                                        : 'rounded-br-xs bg-primary/12 text-foreground',
                                                )}
                                            >
                                                {byAI && (
                                                    <p className="mb-1 flex items-center gap-1 text-[10px] font-medium tracking-wide text-primary uppercase">
                                                        <Bot className="size-3" />
                                                        AI reply
                                                    </p>
                                                )}
                                                <p className="whitespace-pre-wrap break-words">
                                                    {message.body_text || message.snippet || 'No text.'}
                                                </p>
                                                {typeof message.metadata?.whatsapp_media_id === 'string' &&
                                                    message.metadata.whatsapp_media_id && (
                                                        <a
                                                            className="mt-1.5 block text-xs text-primary hover:underline"
                                                            href={`/messages/${message.id}/attachment`}
                                                        >
                                                            Download attachment
                                                        </a>
                                                    )}
                                                <p className="figure mt-1 flex items-center justify-end gap-1.5 text-[10px] text-muted-foreground">
                                                    <span>{dateTime(message.sent_at, timezone)}</span>
                                                    {!inbound && <span>{message.status}</span>}
                                                </p>
                                                {message.error && (
                                                    <p className="mt-1 text-xs text-destructive">{message.error}</p>
                                                )}
                                            </div>
                                        </div>
                                    );
                                })
                            )}
                            <div ref={bottomRef} />
                        </div>

                        <div className="space-y-2 border-t bg-card p-3">
                            {!detail.window_open ? (
                                <div className="space-y-2">
                                    <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
                                        <Clock className="size-3.5" />
                                        The 24-hour reply window closed. Use an approved template to reach out.
                                    </p>
                                    <div className="grid gap-2 sm:grid-cols-2">
                                        <Input
                                            placeholder="Template name (e.g. hello_world)"
                                            value={templateName}
                                            onChange={(event) => setTemplateName(event.target.value)}
                                        />
                                        <Input
                                            placeholder="Language (e.g. en)"
                                            value={templateLang}
                                            onChange={(event) => setTemplateLang(event.target.value)}
                                        />
                                    </div>
                                    <Textarea
                                        rows={2}
                                        placeholder="Template body parameters, one per line (optional)"
                                        value={templateParams}
                                        onChange={(event) => setTemplateParams(event.target.value)}
                                    />
                                </div>
                            ) : (
                                <>
                                    {detail.window_expires_at && (
                                        <p className="text-[11px] text-muted-foreground">
                                            Free replies until {dateTime(detail.window_expires_at, timezone)}
                                        </p>
                                    )}
                                    <Textarea
                                        rows={2}
                                        placeholder="Write a WhatsApp reply"
                                        value={reply}
                                        onChange={(event) => setReply(event.target.value)}
                                        onKeyDown={(event) => {
                                            if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
                                                event.preventDefault();
                                                void sendReply();
                                            }
                                        }}
                                    />
                                </>
                            )}
                            <div className="flex flex-wrap items-center justify-between gap-2">
                                {detail.window_open ? (
                                    <label className="flex items-center gap-2 text-xs text-muted-foreground">
                                        <input
                                            type="checkbox"
                                            checked={keepAI}
                                            onChange={(event) => setKeepAI(event.target.checked)}
                                        />
                                        Let AI keep replying after this
                                    </label>
                                ) : (
                                    <span />
                                )}
                                <Button
                                    size="sm"
                                    tone="primary"
                                    icon={<Send />}
                                    loading={sending}
                                    disabled={sending || (!detail.window_open ? !templateName.trim() : !reply.trim())}
                                    onClick={() => void sendReply()}
                                >
                                    Send
                                </Button>
                            </div>
                        </div>
                    </>
                )}
            </div>

            <aside className="hidden border-l bg-card p-4 xl:block">
                <p className="eyebrow mb-3">Lead inspector</p>
                {thread ? (
                    <div className="space-y-4 text-sm">
                        <div className="flex items-start gap-2.5">
                            <span className="flex size-9 shrink-0 items-center justify-center rounded-full bg-secondary text-muted-foreground">
                                <UserRound className="size-4" />
                            </span>
                            <div className="min-w-0">
                                <p className="truncate font-medium">
                                    {thread.contact
                                        ? fullName(thread.contact)
                                        : thread.contact_name || thread.contact_phone}
                                </p>
                                <p className="figure truncate text-xs text-muted-foreground">{thread.contact_phone}</p>
                                {thread.contact?.email && (
                                    <p className="truncate text-xs text-muted-foreground">{thread.contact.email}</p>
                                )}
                            </div>
                        </div>

                        <div className="space-y-1.5 rounded-md border bg-secondary/20 p-3">
                            <div className="flex items-center justify-between gap-2">
                                <span className="text-xs text-muted-foreground">Qualification</span>
                                <Badge tone={qualificationTone(thread.qualification_status)}>
                                    {thread.qualification_status}
                                </Badge>
                            </div>
                            {thread.qualification_score !== null && (
                                <div className="flex items-center justify-between gap-2">
                                    <span className="text-xs text-muted-foreground">Score</span>
                                    <span className="figure text-xs font-medium">{thread.qualification_score}/100</span>
                                </div>
                            )}
                            {thread.qualification_summary && (
                                <p className="pt-1 text-xs leading-relaxed text-muted-foreground">
                                    {thread.qualification_summary}
                                </p>
                            )}
                        </div>

                        <div className="flex flex-col gap-2">
                            {thread.contact && (
                                <ButtonLink
                                    size="sm"
                                    href={`/contacts/${thread.contact.id}`}
                                    iconAfter={<ExternalLink />}
                                >
                                    Open contact
                                </ButtonLink>
                            )}
                            {dealsEnabled && thread.deal && (
                                <ButtonLink size="sm" href={`/deals/${thread.deal.id}`} iconAfter={<ExternalLink />}>
                                    {thread.deal.title}
                                </ButtonLink>
                            )}
                        </div>
                    </div>
                ) : (
                    <p className="text-xs text-muted-foreground">Select a conversation to inspect lead details.</p>
                )}
            </aside>
        </div>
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
                {typeof message.metadata?.whatsapp_media_id === 'string' && message.metadata.whatsapp_media_id && (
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
