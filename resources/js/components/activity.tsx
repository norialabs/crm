import { Link, router, useForm } from '@inertiajs/react';
import {
    CalendarClock,
    CalendarPlus,
    Check,
    Mail,
    MessageSquareText,
    Phone,
    SquareCheck,
    Trash2,
    Users,
} from 'lucide-react';
import { Avatar, Button, Combobox, ConfirmButton, Empty, Input, Textarea, cx } from '@/components/ui';
import { ago, dateTime, fullName } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Activity, ActivityKind, Choice } from '@/types';

const kinds: Array<{ value: ActivityKind; label: string; icon: typeof Phone }> = [
    { value: 'note', label: 'Note', icon: MessageSquareText },
    { value: 'call', label: 'Call', icon: Phone },
    { value: 'meeting', label: 'Meeting', icon: Users },
    { value: 'email', label: 'Email', icon: Mail },
    { value: 'task', label: 'Task', icon: CalendarClock },
];

export function kindIcon(kind: ActivityKind) {
    return kinds.find((entry) => entry.value === kind)?.icon ?? MessageSquareText;
}

interface Links {
    deal_id?: string | null;
    organization_id?: string | null;
    contact_id?: string | null;
    partner_id?: string | null;
}

export function Composer({
    links,
    members,
    defaultKind = 'note',
}: {
    links: Links;
    members: Choice[];
    defaultKind?: ActivityKind;
}) {
    const tenant = useTenant();
    const form = useForm({
        kind: defaultKind,
        subject: '',
        body: '',
        due_at: '',
        ends_at: '',
        invite_contact: false,
        assignee_id: tenant.user_id as string | null,
        deal_id: links.deal_id ?? null,
        organization_id: links.organization_id ?? null,
        contact_id: links.contact_id ?? null,
        partner_id: links.partner_id ?? null,
    });

    const isTask = form.data.kind === 'task';
    const isMeeting = form.data.kind === 'meeting';

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) => ({
                    ...data,
                    due_at: data.due_at || null,
                    ends_at: data.kind === 'meeting' ? data.ends_at || null : null,
                    invite_contact: data.kind === 'meeting' && data.invite_contact,
                }));
                form.post('/activities', {
                    preserveScroll: true,
                    onSuccess: () => form.reset('subject', 'body', 'due_at', 'ends_at', 'invite_contact'),
                });
            }}
        >
            <div className="@container">
                <div className="grid grid-cols-5 gap-1">
                    {kinds.map(({ value, label, icon: Icon }) => (
                        <button
                            key={value}
                            type="button"
                            onClick={() => form.setData('kind', value)}
                            className={cx(
                                'inline-flex h-8 min-w-0 items-center justify-center gap-1 rounded-md px-0.5 text-xs font-medium transition-colors',
                                form.data.kind === value
                                    ? 'bg-secondary text-foreground'
                                    : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                            )}
                        >
                            <Icon className="hidden size-3.5 shrink-0 @md:block" />
                            <span className="truncate">{label}</span>
                        </button>
                    ))}
                </div>
            </div>
            <Input
                placeholder={isTask ? 'What needs doing' : 'Summary'}
                value={form.data.subject}
                onChange={(event) => form.setData('subject', event.target.value)}
            />
            {form.errors.subject && <p className="text-xs text-destructive">{form.errors.subject}</p>}
            <Textarea
                rows={2}
                placeholder="Details (optional)"
                value={form.data.body}
                onChange={(event) => form.setData('body', event.target.value)}
            />
            {isMeeting && (
                <div className="space-y-2">
                    <div className="grid gap-3 sm:grid-cols-2">
                        <div className="space-y-1">
                            <Input
                                placeholder="Starts"
                                aria-label="Starts"
                                type="datetime-local"
                                value={form.data.due_at}
                                onChange={(event) => form.setData('due_at', event.target.value)}
                            />
                            {form.errors.due_at && <p className="text-xs text-destructive">{form.errors.due_at}</p>}
                        </div>
                        <div className="space-y-1">
                            <Input
                                placeholder="Ends"
                                aria-label="Ends"
                                type="datetime-local"
                                value={form.data.ends_at}
                                min={form.data.due_at || undefined}
                                onChange={(event) => form.setData('ends_at', event.target.value)}
                            />
                            {form.errors.ends_at && <p className="text-xs text-destructive">{form.errors.ends_at}</p>}
                        </div>
                    </div>
                    {form.data.contact_id && (
                        <label className="flex items-center gap-2 text-xs text-muted-foreground">
                            <input
                                type="checkbox"
                                checked={form.data.invite_contact}
                                onChange={(event) => form.setData('invite_contact', event.target.checked)}
                            />
                            Send the contact a calendar invitation
                        </label>
                    )}
                </div>
            )}
            {isTask && (
                <div className="grid gap-3 sm:grid-cols-2">
                    <div className="space-y-1">
                        <Input
                            placeholder="Due date and time"
                            type="datetime-local"
                            value={form.data.due_at}
                            onChange={(event) => form.setData('due_at', event.target.value)}
                        />
                        {form.errors.due_at && <p className="text-xs text-destructive">{form.errors.due_at}</p>}
                    </div>
                    <Combobox
                        choices={members}
                        value={form.data.assignee_id}
                        allowEmpty={false}
                        onChange={(value) => form.setData('assignee_id', value)}
                    />
                </div>
            )}
            <div className="flex justify-end">
                <Button
                    type="submit"
                    size="sm"
                    tone="primary"
                    icon={isTask ? <CalendarPlus /> : <Check />}
                    loading={form.processing}
                    disabled={!form.data.subject}
                >
                    {isTask ? 'Schedule' : 'Log'}
                </Button>
            </div>
        </form>
    );
}

export function Timeline({ activities }: { activities: Activity[] }) {
    const tenant = useTenant();

    if (activities.length === 0) {
        return <Empty title="Nothing logged yet">Calls, notes, meetings and tasks show up here.</Empty>;
    }

    return (
        <ol className="space-y-0">
            {activities.map((activity) => {
                const Icon = kindIcon(activity.kind);
                const open = activity.due_at !== null && activity.completed_at === null;

                return (
                    <li
                        key={activity.id}
                        className="group relative flex gap-3 border-b border-rule py-3 first:pt-0 last:border-0 last:pb-0"
                    >
                        <span
                            className={cx(
                                'mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-full',
                                open ? 'bg-warning/14 text-warning' : 'bg-secondary text-muted-foreground',
                            )}
                        >
                            <Icon className="size-3.5" />
                        </span>
                        <div className="min-w-0 flex-1 space-y-1">
                            <div className="flex flex-wrap items-baseline gap-x-2">
                                <span className="text-sm font-medium">{activity.subject}</span>
                                {activity.deal && (
                                    <Link
                                        href={`/deals/${activity.deal.id}`}
                                        className="text-xs text-primary hover:underline"
                                    >
                                        {activity.deal.title}
                                    </Link>
                                )}
                            </div>
                            {activity.body && (
                                <p className="text-sm whitespace-pre-line text-muted-foreground">{activity.body}</p>
                            )}
                            <p className="figure text-[11px] text-muted-foreground">
                                {activity.creator?.name} - {ago(activity.created_at)}
                                {activity.due_at &&
                                    activity.kind === 'meeting' &&
                                    ` - ${dateTime(activity.due_at, tenant.timezone)}${
                                        activity.ends_at ? ` to ${dateTime(activity.ends_at, tenant.timezone)}` : ''
                                    }${activity.invite_contact ? ', contact invited' : ''}`}
                                {activity.due_at &&
                                    activity.kind !== 'meeting' &&
                                    ` - due ${dateTime(activity.due_at, tenant.timezone)}${
                                        activity.assignee ? ` for ${activity.assignee.name}` : ''
                                    }`}
                                {activity.completed_at && activity.due_at && ' - done'}
                            </p>
                        </div>
                        <div className="flex items-start gap-1 opacity-0 transition-opacity group-hover:opacity-100">
                            {activity.due_at && <CompleteToggle activity={activity} />}
                            <ConfirmButton
                                icon={<Trash2 />}
                                onConfirm={() => router.delete(`/activities/${activity.id}`, { preserveScroll: true })}
                            >
                                Delete
                            </ConfirmButton>
                        </div>
                    </li>
                );
            })}
        </ol>
    );
}

export function CompleteToggle({ activity }: { activity: Activity }) {
    const done = activity.completed_at !== null;

    return (
        <button
            type="button"
            title={done ? 'Mark as not done' : 'Mark as done'}
            onClick={() => {
                const url = `/activities/${activity.id}/completion`;
                if (done) router.delete(url, { preserveScroll: true });
                else router.post(url, {}, { preserveScroll: true });
            }}
            className={cx(
                'flex size-7 items-center justify-center rounded-md transition-colors',
                done ? 'text-success' : 'text-muted-foreground hover:bg-accent hover:text-foreground',
            )}
        >
            <SquareCheck className="size-4" />
        </button>
    );
}

export function TaskRow({ task, overdue }: { task: Activity; overdue?: boolean }) {
    const tenant = useTenant();
    const done = task.completed_at !== null;
    const about = task.deal
        ? { label: task.deal.title, href: `/deals/${task.deal.id}` }
        : task.organization
          ? { label: task.organization.name, href: `/organizations/${task.organization.id}` }
          : task.contact
            ? { label: fullName(task.contact), href: `/contacts/${task.contact.id}` }
            : task.partner
              ? { label: task.partner.name, href: `/partners/${task.partner.id}` }
              : null;

    return (
        <li className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0">
            <CompleteToggle activity={task} />
            <div className="min-w-0 flex-1">
                <p className={cx('truncate text-sm', done && 'text-muted-foreground line-through')}>{task.subject}</p>
                {about && (
                    <Link href={about.href} className="truncate text-xs text-muted-foreground hover:text-primary">
                        {about.label}
                    </Link>
                )}
            </div>
            {task.assignee && <Avatar name={task.assignee.name} size="sm" />}
            <span className={cx('figure shrink-0 text-xs', overdue ? 'text-destructive' : 'text-muted-foreground')}>
                {dateTime(task.due_at, tenant.timezone)}
            </span>
        </li>
    );
}
