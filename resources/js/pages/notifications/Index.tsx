import { Head, router } from '@inertiajs/react';
import { Bell, BellOff, CheckCheck, ExternalLink, Settings2 } from 'lucide-react';
import { Button, Empty, PageHeader, Panel, RowActions, Segmented, cx, useListQuery } from '@/components/ui';
import { ago } from '@/lib/format';

interface Notification {
    id: string;
    kind: string;
    title: string;
    body: string | null;
    read_at: string | null;
    created_at: string;
    workspace: string;
}

export default function Notifications({
    notifications,
    workspaces,
}: {
    notifications: Notification[];
    workspaces: number;
}) {
    const unread = notifications.filter((notification) => !notification.read_at).length;
    const { params, visit } = useListQuery();
    const show = params.get('show') === 'unread' ? 'unread' : 'all';
    const listed = show === 'unread' ? notifications.filter((notification) => !notification.read_at) : notifications;
    const open = (notification: Notification) => router.post(`/notifications/${notification.id}/reading`);

    return (
        <>
            <Head title="Notifications" />
            <PageHeader eyebrow={workspaces > 1 ? 'Every workspace' : 'For you'} title="Notifications">
                <div className="flex flex-wrap gap-2">
                    <Segmented
                        value={show}
                        onChange={(value) => visit({ show: value === 'all' ? null : value }, { replace: true })}
                        options={[
                            { value: 'all', label: 'All' },
                            { value: 'unread', label: `Unread ${unread}` },
                        ]}
                    />
                    <Button
                        icon={<CheckCheck />}
                        disabled={unread === 0}
                        onClick={() => router.post('/notifications/reading', {}, { preserveScroll: true })}
                    >
                        Mark all read
                    </Button>
                </div>
            </PageHeader>
            <div className="max-w-3xl p-4 sm:p-6">
                <Panel title="Latest" note={`${unread} unread`} flush>
                    {listed.length === 0 ? (
                        <Empty title={show === 'unread' ? 'All caught up' : 'Nothing yet'}>
                            {show === 'unread'
                                ? 'Nothing unread.'
                                : 'Deals handed to you, wins, quote answers, mentions and overdue tasks show up here.'}
                        </Empty>
                    ) : (
                        <ul className="divide-y">
                            {listed.map((notification) => (
                                <li key={notification.id} className="flex items-start hover:bg-accent">
                                    <button
                                        type="button"
                                        className="flex min-w-0 flex-1 items-start gap-3 py-3 pl-4 text-left"
                                        onClick={() => open(notification)}
                                    >
                                        <Bell
                                            className={cx(
                                                'mt-0.5 size-4 shrink-0',
                                                notification.read_at ? 'text-muted-foreground/50' : 'text-primary',
                                            )}
                                        />
                                        <span className="min-w-0 flex-1">
                                            <span
                                                className={cx(
                                                    'block truncate text-sm',
                                                    notification.read_at ? 'text-muted-foreground' : 'font-medium',
                                                )}
                                            >
                                                {notification.title}
                                            </span>
                                            {(notification.body || workspaces > 1) && (
                                                <span className="block truncate text-xs text-muted-foreground">
                                                    {workspaces > 1 && (
                                                        <span className="font-medium text-foreground/70">
                                                            {notification.workspace}
                                                            {notification.body && ' - '}
                                                        </span>
                                                    )}
                                                    {notification.body}
                                                </span>
                                            )}
                                        </span>
                                        <span className="figure shrink-0 text-xs text-muted-foreground">
                                            {ago(notification.created_at)}
                                        </span>
                                    </button>
                                    <div className="px-2 py-2">
                                        <RowActions
                                            label={`Actions for ${notification.title}`}
                                            actions={[
                                                {
                                                    label: 'Open',
                                                    icon: ExternalLink,
                                                    onSelect: () => open(notification),
                                                },
                                                notification.read_at && {
                                                    label: 'Mark unread',
                                                    icon: BellOff,
                                                    onSelect: () =>
                                                        router.delete(`/notifications/${notification.id}/reading`, {
                                                            preserveScroll: true,
                                                        }),
                                                },
                                                { label: 'Choose what alerts me', icon: Settings2, href: '/account' },
                                            ]}
                                        />
                                    </div>
                                </li>
                            ))}
                        </ul>
                    )}
                </Panel>
            </div>
        </>
    );
}
