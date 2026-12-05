import { Link, router, useForm, usePage } from '@inertiajs/react';
import { type KeyboardEvent, useEffect, useRef, useState } from 'react';
import {
    CalendarArrowUp,
    CalendarClock,
    CalendarPlus,
    Check,
    ChevronDown,
    ChevronUp,
    ExternalLink,
    Mail,
    MessageSquareText,
    Pencil,
    Phone,
    PhoneCall,
    PhoneIncoming,
    PhoneOutgoing,
    RotateCcw,
    Smartphone,
    SquareCheck,
    Trash2,
    Users,
} from 'lucide-react';
import {
    Avatar,
    Badge,
    Button,
    Combobox,
    Dialog,
    Input,
    Panel,
    RowActions,
    Segmented,
    Textarea,
    cx,
    type MaybeAction,
} from '@/components/ui';
import { ago, dateTime, fullName, localInput } from '@/lib/format';
import { confirmFirst } from '@/lib/http';
import { sendFromPhone, type PhoneSendRequest } from '@/components/messages';
import { useShared, useTenant } from '@/layouts';
import type { Activity, ActivityKind, CallDirection, CallOutcome, Choice } from '@/types';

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

const mentionAtCaret = /@([\p{L}\p{N}._-]*)$/u;

export function mentionHandle(name: string): string {
    return name
        .trim()
        .toLowerCase()
        .split(/\s+/)
        .map((part) => part.replace(/[^\p{L}\p{N}._-]/gu, ''))
        .filter(Boolean)
        .join('.');
}

function MentionTextarea({
    members,
    value,
    onChange,
}: {
    members: Choice[];
    value: string;
    onChange: (value: string) => void;
}) {
    const field = useRef<HTMLTextAreaElement>(null);
    const [query, setQuery] = useState<string | null>(null);
    const [cursor, setCursor] = useState(0);
    const lowered = (query ?? '').toLowerCase();
    const matches =
        query === null
            ? []
            : members
                  .filter(
                      (member) =>
                          member.label.toLowerCase().includes(lowered) ||
                          (member.hint ?? '').toLowerCase().includes(lowered) ||
                          mentionHandle(member.label).includes(lowered),
                  )
                  .slice(0, 6);

    const track = (text: string, caret: number) => {
        const found = text.slice(0, caret).match(mentionAtCaret);
        setQuery(found ? (found[1] ?? '') : null);
        setCursor(0);
    };

    const choose = (member: Choice) => {
        const element = field.current;
        const caret = element?.selectionStart ?? value.length;
        const before = value.slice(0, caret).replace(mentionAtCaret, `@${mentionHandle(member.label)} `);
        const next = before + value.slice(caret);
        onChange(next);
        setQuery(null);
        requestAnimationFrame(() => {
            element?.focus();
            element?.setSelectionRange(before.length, before.length);
        });
    };

    const keys = (event: KeyboardEvent<HTMLTextAreaElement>) => {
        if (matches.length === 0) return;
        if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault();
            setCursor((current) => (current + (event.key === 'ArrowDown' ? 1 : matches.length - 1)) % matches.length);
        } else if (event.key === 'Enter' || event.key === 'Tab') {
            event.preventDefault();
            const chosen = matches[cursor];
            if (chosen) choose(chosen);
        } else if (event.key === 'Escape') {
            setQuery(null);
        }
    };

    return (
        <div className="relative">
            <Textarea
                ref={field}
                rows={2}
                placeholder="Details (optional). Type @ to mention someone"
                value={value}
                onChange={(event) => {
                    onChange(event.target.value);
                    track(event.target.value, event.target.selectionStart);
                }}
                onKeyDown={keys}
                onBlur={() => setTimeout(() => setQuery(null), 150)}
            />
            {matches.length > 0 && (
                <ul
                    role="listbox"
                    className="absolute top-full left-0 z-20 mt-1 w-64 overflow-hidden rounded-md border bg-card py-1 shadow-lg"
                >
                    {matches.map((member, index) => (
                        <li key={member.id} role="option" aria-selected={index === cursor}>
                            <button
                                type="button"
                                className={cx(
                                    'flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm',
                                    index === cursor ? 'bg-accent' : 'hover:bg-accent',
                                )}
                                onMouseDown={(event) => {
                                    event.preventDefault();
                                    choose(member);
                                }}
                            >
                                <Avatar name={member.label} size="sm" />
                                <span className="min-w-0 flex-1 truncate">{member.label}</span>
                                <span className="figure truncate text-[11px] text-muted-foreground">
                                    @{mentionHandle(member.label)}
                                </span>
                            </button>
                        </li>
                    ))}
                </ul>
            )}
        </div>
    );
}

export interface Links {
    deal_id?: string | null;
    company_id?: string | null;
    contact_id?: string | null;
    partner_id?: string | null;
    object_id?: string | null;
}

export const callOutcomes: Array<{
    value: CallOutcome;
    label: string;
    tone: 'success' | 'warning' | 'neutral' | 'destructive';
}> = [
    { value: 'connected', label: 'Connected', tone: 'success' },
    { value: 'no_answer', label: 'No answer', tone: 'warning' },
    { value: 'left_voicemail', label: 'Left voicemail', tone: 'neutral' },
    { value: 'busy', label: 'Busy', tone: 'warning' },
    { value: 'wrong_number', label: 'Wrong number', tone: 'destructive' },
    { value: 'failed', label: 'Failed', tone: 'destructive' },
    { value: 'canceled', label: 'Canceled', tone: 'neutral' },
];

function nowLocal(timezone: string): string {
    return localInput(new Date().toISOString(), timezone);
}

function CallFields({
    data,
    setData,
    errors,
    phone,
}: {
    data: { due_at: string; call_direction: CallDirection; call_outcome: CallOutcome | null; call_minutes: string };
    setData: (key: 'due_at' | 'call_direction' | 'call_outcome' | 'call_minutes', value: string | null) => void;
    errors: Partial<Record<string, string>>;
    phone?: string | null;
}) {
    const tenant = useTenant();
    const later = data.due_at !== '' && data.due_at > nowLocal(tenant.timezone);

    return (
        <div className="space-y-3">
            <div className="flex flex-wrap items-center gap-2">
                <Segmented<CallDirection>
                    value={data.call_direction}
                    onChange={(value) => setData('call_direction', value)}
                    options={[
                        { value: 'outbound', label: 'Outbound' },
                        { value: 'inbound', label: 'Inbound' },
                    ]}
                />
                {phone && (
                    <a
                        href={`tel:${phone}`}
                        className="inline-flex h-10 items-center gap-2 rounded-md border bg-card px-3 text-sm font-medium hover:bg-accent"
                    >
                        <PhoneCall className="size-4 text-primary" />
                        Call <span className="figure text-muted-foreground">{phone}</span>
                    </a>
                )}
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                    <Input
                        type="datetime-local"
                        aria-label="When"
                        placeholder="When"
                        value={data.due_at}
                        onChange={(event) => setData('due_at', event.target.value)}
                    />
                    <p className="text-[11px] text-muted-foreground">
                        {data.due_at === ''
                            ? 'Leave empty for now. A future time schedules the call.'
                            : later
                              ? 'Scheduled: it shows in Tasks until it happens.'
                              : 'Logged at this time.'}
                    </p>
                    {errors.due_at && <p className="text-xs text-destructive">{errors.due_at}</p>}
                </div>
                {!later && (
                    <div className="space-y-1">
                        <Input
                            type="number"
                            inputMode="numeric"
                            min={0}
                            max={1440}
                            aria-label="Duration in minutes"
                            placeholder="Minutes on the call"
                            value={data.call_minutes}
                            onChange={(event) => setData('call_minutes', event.target.value)}
                        />
                        {errors.call_minutes && <p className="text-xs text-destructive">{errors.call_minutes}</p>}
                    </div>
                )}
            </div>
            {!later && (
                <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label="Outcome">
                    {callOutcomes.map((outcome) => (
                        <button
                            key={outcome.value}
                            type="button"
                            role="radio"
                            aria-checked={data.call_outcome === outcome.value}
                            onClick={() =>
                                setData('call_outcome', data.call_outcome === outcome.value ? null : outcome.value)
                            }
                            className={cx(
                                'h-8 rounded-full border px-3 text-xs font-medium transition-colors',
                                data.call_outcome === outcome.value
                                    ? 'border-primary bg-primary/10 text-primary'
                                    : 'text-muted-foreground hover:border-ring/40 hover:text-foreground',
                            )}
                        >
                            {outcome.label}
                        </button>
                    ))}
                </div>
            )}
        </div>
    );
}

export function Composer({
    links,
    members,
    defaultKind = 'note',
    onDone,
    onEmail,
    phone,
}: {
    links: Links;
    members: Choice[];
    defaultKind?: ActivityKind;
    onDone?: () => void;
    onEmail?: () => void;
    phone?: string | null;
}) {
    const tenant = useTenant();
    const form = useForm({
        kind: defaultKind,
        subject: '',
        body: '',
        due_at: '',
        ends_at: '',
        invite_contact: false,
        call_direction: 'outbound' as CallDirection,
        call_outcome: null as CallOutcome | null,
        call_minutes: '',
        assignee_id: tenant.user_id as string | null,
        deal_id: links.deal_id ?? null,
        company_id: links.company_id ?? null,
        contact_id: links.contact_id ?? null,
        partner_id: links.partner_id ?? null,
        object_id: links.object_id ?? null,
    });

    const isTask = form.data.kind === 'task';
    const isMeeting = form.data.kind === 'meeting';
    const isCall = form.data.kind === 'call';
    const scheduled = isTask || ((isMeeting || isCall) && form.data.due_at > nowLocal(tenant.timezone));
    const offered = kinds.filter((kind) => kind.value !== 'email' || onEmail || form.data.kind === 'email');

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
                    call_direction: data.kind === 'call' ? data.call_direction : null,
                    call_outcome: data.kind === 'call' ? data.call_outcome : null,
                    call_minutes: data.kind === 'call' && data.call_minutes !== '' ? Number(data.call_minutes) : null,
                }));
                form.post('/activities', {
                    preserveScroll: true,
                    onSuccess: () => {
                        form.reset(
                            'subject',
                            'body',
                            'due_at',
                            'ends_at',
                            'invite_contact',
                            'call_outcome',
                            'call_minutes',
                        );
                        onDone?.();
                    },
                });
            }}
        >
            <div className="@container">
                <div
                    className="grid gap-1"
                    style={{ gridTemplateColumns: `repeat(${offered.length}, minmax(0, 1fr))` }}
                >
                    {offered.map(({ value, label, icon: Icon }) => (
                        <button
                            key={value}
                            type="button"
                            title={value === 'email' && onEmail ? 'Write and send an email' : undefined}
                            onClick={() => (value === 'email' && onEmail ? onEmail() : form.setData('kind', value))}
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
            {form.data.kind === 'email' && (
                <p className="rounded-md bg-secondary/60 px-3 py-2 text-xs text-muted-foreground">
                    Logging an email sent from somewhere else. Nothing is sent.
                </p>
            )}
            <Input
                placeholder={isTask ? 'What needs doing' : isCall ? 'What was it about' : 'Summary'}
                value={form.data.subject}
                onChange={(event) => form.setData('subject', event.target.value)}
            />
            {form.errors.subject && <p className="text-xs text-destructive">{form.errors.subject}</p>}
            <MentionTextarea
                members={members}
                value={form.data.body}
                onChange={(value) => form.setData('body', value)}
            />
            {isCall && (
                <CallFields
                    data={form.data}
                    setData={(key, value) => form.setData(key, value as never)}
                    errors={form.errors}
                    phone={phone}
                />
            )}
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
                    icon={scheduled ? <CalendarPlus /> : <Check />}
                    loading={form.processing}
                    disabled={!form.data.subject}
                >
                    {scheduled ? 'Schedule' : 'Log'}
                </Button>
            </div>
        </form>
    );
}

function CallSummary({ activity }: { activity: Activity }) {
    const outcome = callOutcomes.find((entry) => entry.value === activity.call_outcome);
    const Direction = activity.call_direction === 'inbound' ? PhoneIncoming : PhoneOutgoing;
    const minutes = activity.duration_seconds ? Math.round(activity.duration_seconds / 60) : null;

    return (
        <span className="inline-flex items-center gap-1.5 text-[11px] text-muted-foreground">
            <Direction className="size-3" aria-label={activity.call_direction === 'inbound' ? 'Inbound' : 'Outbound'} />
            {outcome && <Badge tone={outcome.tone}>{outcome.label}</Badge>}
            {minutes !== null && <span className="figure">{minutes} min</span>}
        </span>
    );
}

function NoteParagraph({ text }: { text: string }) {
    const lines = text.split('\n');
    const blocks: Array<{ list: boolean; lines: string[] }> = [];
    for (const line of lines) {
        const list = /^\s*[-*]\s+/.test(line);
        const last = blocks.at(-1);
        if (last && last.list === list) last.lines.push(line);
        else blocks.push({ list, lines: [line] });
    }

    return (
        <>
            {blocks.map((block, index) =>
                block.list ? (
                    <ul key={index} className="list-disc space-y-0.5 pl-4 marker:text-muted-foreground">
                        {block.lines.map((line, item) => (
                            <li key={item}>{line.replace(/^\s*[-*]\s+/, '')}</li>
                        ))}
                    </ul>
                ) : (
                    <p key={index} className="whitespace-pre-line">
                        <LeadIn text={block.lines.join('\n')} />
                    </p>
                ),
            )}
        </>
    );
}

function LeadIn({ text }: { text: string }) {
    const lead = /^([^:\n/]{2,48}):(?:[ \t]+|$)/.exec(text);
    if (!lead) return text;

    return (
        <>
            <span className="font-medium text-foreground">{lead[1]}</span>
            {': '}
            {text.slice(lead[0].length)}
        </>
    );
}

function NoteBody({ text }: { text: string }) {
    const [expanded, setExpanded] = useState(false);
    const paragraphs = text
        .trim()
        .split(/\n\s*\n/)
        .filter((paragraph) => paragraph.trim());
    const long = paragraphs.length > 1 || text.length > 320;
    const shown = long && !expanded ? paragraphs.slice(0, 1) : paragraphs;

    return (
        <div className="space-y-2 text-[13px] leading-relaxed text-foreground/80">
            <div className={cx('space-y-2', long && !expanded && 'line-clamp-3')}>
                {shown.map((paragraph, index) => (
                    <NoteParagraph key={index} text={paragraph} />
                ))}
            </div>
            {long && (
                <button
                    type="button"
                    onClick={() => setExpanded(!expanded)}
                    className="flex items-center gap-1 text-xs font-medium text-primary hover:underline"
                >
                    {expanded ? <ChevronUp className="size-3.5" /> : <ChevronDown className="size-3.5" />}
                    {expanded ? 'Show less' : 'Show more'}
                </button>
            )}
        </div>
    );
}

export function ActivityItem({ activity }: { activity: Activity }) {
    const tenant = useTenant();
    const Icon = kindIcon(activity.kind);
    const open = activity.due_at !== null && activity.completed_at === null;
    const happened =
        activity.due_at && activity.kind !== 'task' && activity.kind !== 'meeting' && activity.completed_at;
    const when = activity.due_at
        ? activity.kind === 'meeting'
            ? `${dateTime(activity.due_at, tenant.timezone)}${
                  activity.ends_at ? ` to ${dateTime(activity.ends_at, tenant.timezone)}` : ''
              }`
            : happened
              ? dateTime(activity.due_at, tenant.timezone)
              : `Due ${dateTime(activity.due_at, tenant.timezone)}`
        : null;
    const notes = [
        activity.creator?.name,
        happened || !activity.due_at ? `logged ${ago(activity.created_at)}` : null,
        activity.kind === 'task' && activity.assignee ? `for ${activity.assignee.name}` : null,
        activity.kind === 'meeting' && activity.invite_contact ? 'contact invited' : null,
        activity.completed_at && activity.kind === 'task' ? 'done' : null,
    ].filter(Boolean);

    return (
        <li className="group relative flex gap-3 border-b border-rule px-4 py-3 last:border-0">
            <span
                className={cx(
                    'mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-full',
                    open ? 'bg-warning/14 text-warning' : 'bg-secondary text-muted-foreground',
                )}
            >
                <Icon className="size-3.5" />
            </span>
            <div className="min-w-0 flex-1 space-y-1.5">
                <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                    <span className="text-sm font-medium">{activity.subject}</span>
                    {activity.kind === 'call' && <CallSummary activity={activity} />}
                    {activity.deal && (
                        <Link href={`/deals/${activity.deal.id}`} className="text-xs text-primary hover:underline">
                            {activity.deal.title}
                        </Link>
                    )}
                    {when && (
                        <span
                            className={cx(
                                'figure ml-auto text-xs whitespace-nowrap',
                                open ? 'text-warning' : 'text-muted-foreground',
                            )}
                        >
                            {when}
                        </span>
                    )}
                </div>
                {activity.body && <NoteBody text={activity.body} />}
                {notes.length > 0 && <p className="text-xs text-muted-foreground">{notes.join(', ')}</p>}
            </div>
            <div className="flex items-start gap-1">
                {activity.due_at && (activity.kind === 'task' || !activity.completed_at) && (
                    <CompleteToggle activity={activity} />
                )}
                <RowActions
                    label={`Actions for ${activity.subject}`}
                    actions={activityActions(activity, tenant.timezone)}
                />
            </div>
        </li>
    );
}

export function NextUp({ activities }: { activities: Activity[] }) {
    const planned = activities
        .filter((activity) => activity.due_at !== null && activity.completed_at === null)
        .sort((a, b) => (a.due_at ?? '').localeCompare(b.due_at ?? ''));
    const now = new Date().toISOString();

    return (
        <Panel title="Next up" note={planned.length === 0 ? 'Nothing planned' : `${planned.length} planned`} flush>
            {planned.length === 0 ? (
                <p className="flex items-center gap-2 px-4 py-3 text-sm text-warning">
                    <CalendarClock className="size-4" /> No next step yet. Schedule a task or meeting above.
                </p>
            ) : (
                <ul>
                    {planned.map((activity) => (
                        <TaskRow key={activity.id} task={activity} overdue={(activity.due_at ?? '') < now} />
                    ))}
                </ul>
            )}
        </Panel>
    );
}

const scheduleNextEvent = 'noria:schedule-next';

export function scheduleTask(links: Links) {
    window.dispatchEvent(
        new CustomEvent<Links & { fresh: boolean }>(scheduleNextEvent, { detail: { ...links, fresh: true } }),
    );
}

export function ScheduleNext() {
    const page = usePage();
    const tenant = useShared().tenant;
    const [links, setLinks] = useState<(Links & { fresh?: boolean }) | null>(null);

    useEffect(() => {
        const open = (event: Event) => setLinks((event as CustomEvent<Links & { fresh?: boolean }>).detail);
        window.addEventListener(scheduleNextEvent, open);
        return () => window.removeEventListener(scheduleNextEvent, open);
    }, []);

    if (!tenant) return null;
    const lookups = page.props.lookups as { members?: Choice[] } | undefined;
    const members: Choice[] = lookups?.members ?? [{ id: tenant.user_id, label: 'You', hint: null, parent_id: null }];

    return (
        <Dialog
            open={links !== null}
            onClose={() => setLinks(null)}
            title={links?.fresh ? 'Schedule a task' : "Done. What's the next step?"}
        >
            {links && <Composer links={links} members={members} defaultKind="task" onDone={() => setLinks(null)} />}
        </Dialog>
    );
}

export function CompleteToggle({ activity }: { activity: Activity }) {
    const done = activity.completed_at !== null;
    const linked =
        activity.deal_id || activity.contact_id || activity.company_id || activity.partner_id || activity.object_id;
    const complete = () => {
        const url = `/activities/${activity.id}/completion`;
        if (done) {
            router.delete(url, { preserveScroll: true });
            return;
        }
        router.post(
            url,
            {},
            {
                preserveScroll: true,
                onSuccess: () => {
                    if (!linked) return;
                    window.dispatchEvent(
                        new CustomEvent<Links>(scheduleNextEvent, {
                            detail: {
                                deal_id: activity.deal_id,
                                contact_id: activity.contact_id,
                                company_id: activity.company_id,
                                partner_id: activity.partner_id,
                                object_id: activity.object_id,
                            },
                        }),
                    );
                },
            },
        );
    };

    return (
        <button
            type="button"
            title={done ? 'Mark as not done' : 'Mark as done'}
            onClick={() =>
                confirmFirst(
                    done
                        ? { title: `Mark "${activity.subject}" not done?`, confirmLabel: 'Mark not done' }
                        : { title: `Mark "${activity.subject}" done?`, confirmLabel: 'Mark done' },
                    () => complete(),
                )
            }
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
    const partners = useShared().tenant?.partners ?? false;
    const tenant = useTenant();
    const done = task.completed_at !== null;
    const about = task.deal
        ? { label: task.deal.title, href: `/deals/${task.deal.id}` }
        : task.company
          ? { label: task.company.name, href: `/companies/${task.company.id}` }
          : task.contact
            ? { label: fullName(task.contact), href: `/contacts/${task.contact.id}` }
            : task.partner && partners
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
            {task.assignee && <Avatar user={task.assignee} size="sm" />}
            <span className={cx('figure shrink-0 text-xs', overdue ? 'text-destructive' : 'text-muted-foreground')}>
                {dateTime(task.due_at, tenant.timezone)}
            </span>
            <RowActions
                label={`Actions for ${task.subject}`}
                actions={activityActions(task, tenant.timezone, partners)}
            />
        </li>
    );
}

const editActivityEvent = 'noria:edit-activity';

export function editActivity(activity: Activity) {
    window.dispatchEvent(new CustomEvent<Activity>(editActivityEvent, { detail: activity }));
}

function payloadOf(activity: Activity, timezone: string) {
    return {
        kind: activity.kind,
        subject: activity.subject,
        body: activity.body ?? '',
        due_at: localInput(activity.due_at, timezone),
        ends_at: localInput(activity.ends_at ?? null, timezone),
        invite_contact: activity.invite_contact ?? false,
        call_direction: (activity.call_direction ?? 'outbound') as CallDirection,
        call_outcome: (activity.call_outcome ?? null) as CallOutcome | null,
        call_minutes: activity.duration_seconds ? String(Math.round(activity.duration_seconds / 60)) : '',
        assignee_id: activity.assignee_id,
        deal_id: activity.deal_id,
        company_id: activity.company_id,
        contact_id: activity.contact_id,
        partner_id: activity.partner_id,
        object_id: activity.object_id,
    };
}

function dayIn(timezone: string, offsetDays: number): string {
    const today = new Intl.DateTimeFormat('en-CA', { timeZone: timezone }).format(new Date());
    const moved = new Date(`${today}T00:00:00Z`);
    moved.setUTCDate(moved.getUTCDate() + offsetDays);
    return moved.toISOString().slice(0, 10);
}

function daysUntilMonday(timezone: string): number {
    const weekday = new Intl.DateTimeFormat('en-US', { timeZone: timezone, weekday: 'short' }).format(new Date());
    const index = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'].indexOf(weekday);
    return 7 - Math.max(index, 0);
}

function reschedule(activity: Activity, timezone: string, offsetDays: number) {
    const time = localInput(activity.due_at, timezone).slice(11) || '09:00';
    const { call_minutes: _callMinutes, ...payload } = payloadOf(activity, timezone);
    router.put(
        `/activities/${activity.id}`,
        {
            ...payload,
            due_at: `${dayIn(timezone, offsetDays)}T${time}`,
            ends_at: null,
        },
        { preserveScroll: true },
    );
}

function recordOf(activity: Activity, partners: boolean): { label: string; href: string } | null {
    if (activity.deal) return { label: 'Open deal', href: `/deals/${activity.deal.id}` };
    if (activity.company) return { label: 'Open company', href: `/companies/${activity.company.id}` };
    if (activity.contact) return { label: 'Open contact', href: `/contacts/${activity.contact.id}` };
    if (activity.object_id) return { label: 'Open record', href: `/objects/${activity.object_id}` };
    if (activity.partner && partners) return { label: 'Open partner', href: `/partners/${activity.partner.id}` };
    return null;
}

function phoneTarget(activity: Activity): Omit<PhoneSendRequest, 'body' | 'taskId'> | null {
    const phone = activity.contact?.phone ?? activity.company?.phone ?? null;
    if (activity.deal) return { entity: 'deal', id: activity.deal.id, name: activity.deal.title, phone };
    if (activity.company) return { entity: 'company', id: activity.company.id, name: activity.company.name, phone };
    if (activity.contact)
        return { entity: 'contact', id: activity.contact.id, name: fullName(activity.contact), phone };
    return null;
}

export function activityActions(activity: Activity, timezone: string, partners = false): MaybeAction[] {
    const done = activity.completed_at !== null;
    const scheduled = activity.due_at !== null && (activity.kind === 'task' || !done);
    const movable = scheduled && !done && activity.kind !== 'meeting';
    const record = recordOf(activity, partners);
    const target = phoneTarget(activity);
    const completion = `/activities/${activity.id}/completion`;

    return [
        { label: 'Edit', icon: Pencil, onSelect: () => editActivity(activity) },
        scheduled &&
            !done && {
                label: 'Mark done',
                icon: Check,
                onSelect: () => router.post(completion, {}, { preserveScroll: true }),
            },
        scheduled &&
            done && {
                label: 'Mark not done',
                icon: RotateCcw,
                onSelect: () => router.delete(completion, { preserveScroll: true }),
            },
        movable && {
            label: 'Move to tomorrow',
            icon: CalendarArrowUp,
            onSelect: () => reschedule(activity, timezone, 1),
        },
        movable && {
            label: 'Move to next Monday',
            icon: CalendarClock,
            onSelect: () => reschedule(activity, timezone, daysUntilMonday(timezone)),
        },
        activity.kind === 'task' &&
            !done &&
            activity.body?.trim() &&
            target && {
                label: 'Send from phone',
                icon: Smartphone,
                onSelect: () => sendFromPhone({ ...target, body: activity.body ?? '', taskId: activity.id }),
            },
        record && { label: record.label, icon: ExternalLink, href: record.href },
        {
            label: 'Delete',
            icon: Trash2,
            destructive: true,
            onSelect: () => router.delete(`/activities/${activity.id}`, { preserveScroll: true }),
            confirm: {
                title: `Delete "${activity.subject}"?`,
                description: 'It moves to Settings, Deleted, where you can restore it.',
                confirmLabel: 'Delete',
            },
        },
    ];
}

function ActivityEditor({ activity, members, onDone }: { activity: Activity; members: Choice[]; onDone: () => void }) {
    const tenant = useTenant();
    const initial = payloadOf(activity, tenant.timezone);
    const form = useForm(initial);
    const isMeeting = form.data.kind === 'meeting';
    const isCall = form.data.kind === 'call';
    const scheduled = !isCall && (form.data.kind === 'task' || isMeeting || form.data.due_at !== '');

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform(({ call_minutes, ...data }) => ({
                    ...data,
                    due_at: data.due_at || null,
                    ends_at: data.kind === 'meeting' ? data.ends_at || null : null,
                    invite_contact: data.kind === 'meeting' && data.invite_contact,
                    call_direction: data.kind === 'call' ? data.call_direction : null,
                    call_outcome: data.kind === 'call' ? data.call_outcome : null,
                    ...(data.kind === 'call' && call_minutes !== initial.call_minutes
                        ? { call_minutes: call_minutes === '' ? null : Number(call_minutes) }
                        : {}),
                }));
                form.put(`/activities/${activity.id}`, { preserveScroll: true, onSuccess: onDone });
            }}
        >
            <div className="grid grid-cols-5 gap-1">
                {kinds.map(({ value, label, icon: Icon }) => (
                    <button
                        key={value}
                        type="button"
                        onClick={() => form.setData('kind', value)}
                        className={cx(
                            'inline-flex h-8 items-center justify-center gap-1 rounded-md text-xs font-medium transition-colors',
                            form.data.kind === value
                                ? 'bg-secondary text-foreground'
                                : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                        )}
                    >
                        <Icon className="size-3.5" />
                        {label}
                    </button>
                ))}
            </div>
            <Input
                placeholder="Summary"
                aria-label="Summary"
                value={form.data.subject}
                onChange={(event) => form.setData('subject', event.target.value)}
            />
            {form.errors.subject && <p className="text-xs text-destructive">{form.errors.subject}</p>}
            <MentionTextarea
                members={members}
                value={form.data.body}
                onChange={(value) => form.setData('body', value)}
            />
            {isCall && (
                <CallFields
                    data={form.data}
                    setData={(key, value) => form.setData(key, value as never)}
                    errors={form.errors}
                />
            )}
            {scheduled && (
                <div className="grid gap-3 sm:grid-cols-2">
                    <div className="space-y-1">
                        <Input
                            placeholder={isMeeting ? 'Starts' : 'Due date and time'}
                            aria-label={isMeeting ? 'Starts' : 'Due'}
                            type="datetime-local"
                            value={form.data.due_at}
                            onChange={(event) => form.setData('due_at', event.target.value)}
                        />
                        {form.errors.due_at && <p className="text-xs text-destructive">{form.errors.due_at}</p>}
                    </div>
                    {isMeeting ? (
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
                    ) : (
                        <Combobox
                            choices={members}
                            value={form.data.assignee_id}
                            allowEmpty={false}
                            onChange={(value) => form.setData('assignee_id', value)}
                        />
                    )}
                </div>
            )}
            {isMeeting && form.data.contact_id && (
                <label className="flex items-center gap-2 text-xs text-muted-foreground">
                    <input
                        type="checkbox"
                        checked={form.data.invite_contact}
                        onChange={(event) => form.setData('invite_contact', event.target.checked)}
                    />
                    Send the contact a calendar invitation
                </label>
            )}
            <div className="flex justify-end gap-2">
                <Button type="button" tone="ghost" onClick={onDone}>
                    Cancel
                </Button>
                <Button
                    type="submit"
                    tone="primary"
                    icon={<Check />}
                    loading={form.processing}
                    disabled={!form.data.subject}
                >
                    Save
                </Button>
            </div>
        </form>
    );
}

export function EditActivity() {
    const page = usePage();
    const tenant = useShared().tenant;
    const [activity, setActivity] = useState<Activity | null>(null);

    useEffect(() => {
        const open = (event: Event) => setActivity((event as CustomEvent<Activity>).detail);
        window.addEventListener(editActivityEvent, open);
        return () => window.removeEventListener(editActivityEvent, open);
    }, []);

    if (!tenant) return null;
    const props = page.props as { lookups?: { members?: Choice[] }; members?: Choice[] };
    const members: Choice[] = props.lookups?.members ??
        props.members ?? [{ id: tenant.user_id, label: 'You', hint: null, parent_id: null }];

    return (
        <Dialog
            open={activity !== null}
            onClose={() => setActivity(null)}
            title={
                activity ? `Edit ${kinds.find((kind) => kind.value === activity.kind)?.label.toLowerCase()}` : 'Edit'
            }
        >
            {activity && (
                <ActivityEditor
                    key={activity.id}
                    activity={activity}
                    members={members}
                    onDone={() => setActivity(null)}
                />
            )}
        </Dialog>
    );
}
