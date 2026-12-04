import { Head, router } from '@inertiajs/react';
import { Bell, CheckCheck } from 'lucide-react';
import { Button, Empty, PageHeader, Panel, cx } from '@/components/ui';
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

    return (
        <>
            <Head title="Notifications" />
            <PageHeader eyebrow={workspaces > 1 ? 'Every workspace' : 'For you'} title="Notifications">
                <Button
                    icon={<CheckCheck />}
                    disabled={unread === 0}
                    onClick={() => router.post('/notifications/reading', {}, { preserveScroll: true })}
                >
                    Mark all read
                </Button>
            </PageHeader>
            <div className="max-w-3xl p-4 sm:p-6">
                <Panel title="Latest" note={`${unread} unread`} flush>
                    {notifications.length === 0 ? (
                        <Empty title="Nothing yet">
                            Deals handed to you, wins, quote answers, mentions and overdue tasks show up here.
                        </Empty>
                    ) : (
                        <ul className="divide-y">
                            {notifications.map((notification) => (
                                <li key={notification.id}>
                                    <button
                                        type="button"
                                        className="flex w-full items-start gap-3 px-4 py-3 text-left hover:bg-accent"
                                        onClick={() => router.post(`/notifications/${notification.id}/reading`)}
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
                                </li>
                            ))}
                        </ul>
                    )}
                </Panel>
            </div>
        </>
    );
}
