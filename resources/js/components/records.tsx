import { Link, router, useForm, usePage } from '@inertiajs/react';
import {
    AlarmClock,
    ArrowLeftRight,
    BadgePercent,
    Bell,
    Bookmark,
    Building2,
    CalendarDays,
    Copy,
    Download,
    ExternalLink,
    FileText,
    Handshake,
    History,
    Inbox,
    KanbanSquare,
    LayoutDashboard,
    ListChecks,
    LoaderCircle,
    Mail,
    Package,
    Paperclip,
    Pencil,
    Plus,
    RotateCcw,
    Search,
    Settings,
    SlidersHorizontal,
    Sparkles,
    SunMoon,
    Tag as TagIcon,
    ThumbsDown,
    Target,
    Trash2,
    Trophy,
    Upload,
    UserRound,
    X,
    Zap,
} from 'lucide-react';
import { type ComponentType, Fragment, type ReactNode, useEffect, useMemo, useRef, useState } from 'react';
import {
    Badge,
    Button,
    CloseButton,
    Combobox,
    ConfirmButton,
    Dialog,
    Empty,
    Field,
    Input,
    Panel,
    RowActions,
    Segmented,
    Select,
    StatusBadge,
    Textarea,
    cx,
    modifierKey,
    type MaybeAction,
} from '@/components/ui';
import { ActivityItem, Composer, NextUp, type Links } from '@/components/activity';
import { ActionCard, AssistantPanel } from '@/components/assistant';
import { MessageComposer, MessageItem, phoneActions } from '@/components/messages';
import { ago, currencySymbol, dateTime, fullName, money } from '@/lib/format';
import { confirmFirst } from '@/lib/http';
import { useShared, useTenant } from '@/layouts';
import type {
    Activity,
    AgentAction,
    Choice,
    CloseReason,
    Contact,
    Deal,
    CustomField,
    Entity,
    Extras,
    FieldEntry,
    ListExtras,
    Lookups,
    Message,
    ObjectRecord,
    ObjectType,
    RecordEvent,
    RecordLink,
    SavedView,
    SearchHit,
    Tag,
} from '@/types';

const tagTones: Record<string, string> = {
    slate: 'bg-slate-500/12 text-slate-700 dark:text-slate-300',
    blue: 'bg-blue-500/12 text-blue-700 dark:text-blue-300',
    cyan: 'bg-cyan-500/12 text-cyan-700 dark:text-cyan-300',
    green: 'bg-green-500/12 text-green-700 dark:text-green-300',
    amber: 'bg-amber-500/14 text-amber-700 dark:text-amber-300',
    orange: 'bg-orange-500/12 text-orange-700 dark:text-orange-300',
    red: 'bg-red-500/12 text-red-700 dark:text-red-300',
    violet: 'bg-violet-500/12 text-violet-700 dark:text-violet-300',
};

export function TagChip({ tag, onRemove }: { tag: Tag; onRemove?: () => void }) {
    return (
        <span
            className={cx(
                'inline-flex h-5 items-center gap-1 rounded-sm px-1.5 text-[11px] font-medium whitespace-nowrap',
                tagTones[tag.color] ?? tagTones.slate,
            )}
        >
            {tag.name}
            {onRemove && (
                <button type="button" aria-label={`Remove ${tag.name}`} onClick={onRemove} className="hover:opacity-70">
                    <X className="size-3" />
                </button>
            )}
        </span>
    );
}

export function TagChips({ tags, limit }: { tags?: Tag[]; limit?: number }) {
    if (!tags || tags.length === 0) return null;
    const shown = limit ? tags.slice(0, limit) : tags;
    const hidden = limit ? Math.max(0, tags.length - limit) : 0;

    return (
        <span className="mt-1 flex flex-wrap gap-1">
            {shown.map((tag) => (
                <TagChip key={tag.id} tag={tag} />
            ))}
            {hidden > 0 && (
                <span className="figure inline-flex h-5 items-center rounded-sm bg-muted px-1.5 text-[11px] font-medium text-muted-foreground">
                    +{hidden}
                </span>
            )}
        </span>
    );
}

function recordPath(entity: Entity, id: string, rest: string) {
    return `/records/${entity}/${id}${rest}`;
}

export interface HistoryExtra {
    id: string;
    at: string;
    node: ReactNode;
}

export function RecordPage({
    entity,
    id,
    extras,
    lookups,
    activities,
    links,
    side,
    main,
    history,
    phone,
    name,
}: {
    entity: Entity;
    id: string;
    extras: Extras;
    lookups: Lookups;
    activities: Activity[];
    links: Links;
    phone?: string | null;
    name?: string;
    side?: ReactNode;
    main?: ReactNode;
    history?: HistoryExtra[];
}) {
    const [tab, setTab] = useState<'overview' | 'timeline'>('overview');

    return (
        <div className="space-y-4 p-4 sm:p-6">
            <div className="lg:hidden">
                <Segmented
                    value={tab}
                    onChange={setTab}
                    options={[
                        { value: 'overview', label: 'Overview' },
                        { value: 'timeline', label: 'Timeline' },
                    ]}
                />
            </div>
            <div className="grid gap-4 lg:grid-cols-[minmax(0,20rem)_minmax(0,1fr)] 2xl:grid-cols-[23rem_minmax(0,1fr)]">
                <aside
                    className={cx(
                        'min-w-0 space-y-4 lg:sticky lg:top-[4.5rem] lg:max-h-[calc(100dvh-5.5rem)] lg:self-start lg:overflow-y-auto lg:overscroll-contain lg:[scrollbar-width:thin]',
                        tab !== 'overview' && 'max-lg:hidden',
                    )}
                >
                    {side}
                    <ScorePanel entity={entity} id={id} score={extras.score} fit={extras.fit} />
                    <KnownBy links={extras.links} />
                    <DetailsPanel entity={entity} id={id} fields={extras.fields} />
                    <TagsPanel entity={entity} id={id} tags={extras.tags} allTags={extras.all_tags} />
                    <FilesPanel entity={entity} id={id} attachments={extras.attachments} />
                </aside>
                <div className={cx('min-w-0 space-y-4', tab !== 'timeline' && 'max-lg:hidden')}>
                    <RecordComposer
                        entity={entity}
                        id={id}
                        links={links}
                        members={lookups.members}
                        phone={phone}
                        name={name}
                    />
                    <RecordSuggestions suggestions={extras.suggestions} />
                    <NextUp activities={activities} />
                    {main}
                    <AssistantPanel entity={entity} id={id} summary={extras.summary} health={extras.health} />
                    <RecordHistory
                        activities={activities}
                        messages={extras.messages}
                        events={extras.history}
                        extra={history}
                        fields={extras.fields}
                        lookups={lookups}
                    />
                </div>
            </div>
        </div>
    );
}

function RecordSuggestions({ suggestions }: { suggestions: AgentAction[] }) {
    const [listed, setListed] = useState(suggestions);
    useEffect(() => setListed(suggestions), [suggestions]);
    if (listed.length === 0) return null;

    return (
        <Panel
            title={
                <span className="flex items-center gap-1.5">
                    <Sparkles className="size-3.5 text-primary" /> Suggested from recent activity
                </span>
            }
            note={`${listed.filter((action) => action.status === 'proposed').length} waiting`}
        >
            <div className="space-y-2">
                {listed.map((action) => (
                    <ActionCard
                        key={action.id}
                        action={action}
                        onChange={(next) =>
                            setListed((current) => current.map((entry) => (entry.id === next.id ? next : entry)))
                        }
                    />
                ))}
            </div>
        </Panel>
    );
}

function ScorePanel({
    entity,
    id,
    score,
    fit,
}: {
    entity: Entity;
    id: string;
    score: Extras['score'];
    fit: Extras['fit'];
}) {
    const [busy, setBusy] = useState(false);
    if (!score) return null;
    let judged: { fit: string; why: string } | null = null;
    if (fit) {
        try {
            judged = JSON.parse(fit.content) as { fit: string; why: string };
        } catch {
            judged = null;
        }
    }

    return (
        <Panel
            title="Score"
            actions={
                <Button
                    size="sm"
                    tone="ghost"
                    icon={<Sparkles />}
                    loading={busy}
                    onClick={() =>
                        router.post(
                            `/records/${entity}/${id}/ai/fit`,
                            {},
                            {
                                preserveScroll: true,
                                onStart: () => setBusy(true),
                                onFinish: () => setBusy(false),
                            },
                        )
                    }
                >
                    Judge fit
                </Button>
            }
        >
            <div className="space-y-2 text-sm">
                <div className="flex items-center gap-2">
                    <ScoreBadge score={score.score} />
                    <span className="text-xs text-muted-foreground">{score.reasons || 'Nothing to go on yet'}</span>
                </div>
                {judged && (
                    <p className="text-xs">
                        <Badge
                            tone={
                                judged.fit === 'strong' ? 'success' : judged.fit === 'poor' ? 'destructive' : 'warning'
                            }
                        >
                            {judged.fit} fit
                        </Badge>{' '}
                        <span className="text-muted-foreground">{judged.why}</span>
                    </p>
                )}
            </div>
        </Panel>
    );
}

const strengthTones: Record<RecordLink['strength'], 'success' | 'primary' | 'neutral'> = {
    strong: 'success',
    steady: 'primary',
    faint: 'neutral',
};

function KnownBy({ links }: { links: RecordLink[] }) {
    if (links.length === 0) return null;

    return (
        <Panel title="Who knows them" note="Last 6 months">
            <ul className="space-y-2">
                {links.map((link) => (
                    <li key={link.user_id} className="flex items-center gap-2 text-sm">
                        <span className="min-w-0 flex-1 truncate">{link.name}</span>
                        <span className="figure text-[11px] text-muted-foreground">
                            {link.touches} {link.touches === 1 ? 'touch' : 'touches'}, last {ago(link.last_at)}
                        </span>
                        <Badge tone={strengthTones[link.strength]}>{link.strength}</Badge>
                    </li>
                ))}
            </ul>
        </Panel>
    );
}

export function RecordComposer({
    entity,
    id,
    links,
    members,
    phone,
    name,
}: {
    entity: Entity;
    id: string;
    links: Links;
    members: Choice[];
    phone?: string | null;
    name?: string;
}) {
    const [mode, setMode] = useState<'activity' | 'message' | 'logged-email'>('activity');

    return (
        <Panel
            title={
                <span className="flex gap-1">
                    {(
                        [
                            ['activity', 'Log or schedule'],
                            ['message', 'Send a message'],
                        ] as const
                    ).map(([value, label]) => (
                        <button
                            key={value}
                            type="button"
                            onClick={() => setMode(value)}
                            className={cx(
                                'rounded-md px-2.5 py-1 text-sm transition-colors',
                                (mode === 'logged-email' ? 'activity' : mode) === value
                                    ? 'bg-secondary font-semibold text-foreground'
                                    : 'font-normal text-muted-foreground hover:text-foreground',
                            )}
                        >
                            {label}
                        </button>
                    ))}
                </span>
            }
        >
            {mode === 'message' ? (
                <div className="space-y-2">
                    <MessageComposer entity={entity} id={id} phone={phone} name={name} />
                    <p className="text-right text-xs text-muted-foreground">
                        Sent it from somewhere else?{' '}
                        <button
                            type="button"
                            onClick={() => setMode('logged-email')}
                            className="font-medium text-primary hover:underline"
                        >
                            Log it
                        </button>
                    </p>
                </div>
            ) : (
                <Composer
                    key={mode}
                    links={links}
                    members={members}
                    phone={phone}
                    defaultKind={mode === 'logged-email' ? 'email' : 'note'}
                    onEmail={() => setMode('message')}
                />
            )}
        </Panel>
    );
}

type HistoryFilter = 'all' | 'activity' | 'message' | 'change';

const historyFilters: Array<{ value: HistoryFilter; label: string }> = [
    { value: 'all', label: 'All' },
    { value: 'activity', label: 'Logged' },
    { value: 'message', label: 'Messages' },
    { value: 'change', label: 'Changes' },
];

export function RecordHistory({
    activities,
    messages,
    events,
    extra = [],
    fields,
    lookups,
}: {
    activities: Activity[];
    messages: Message[];
    events: RecordEvent[];
    extra?: HistoryExtra[];
    fields?: FieldEntry[];
    lookups?: Lookups;
}) {
    const [filter, setFilter] = useState<HistoryFilter>('all');
    const [expanded, setExpanded] = useState(false);
    const describe = useChangeText(fields, lookups);

    const entries: Array<{ id: string; at: string; kind: HistoryFilter; node: ReactNode }> = [
        ...activities
            .filter((activity) => activity.due_at === null || activity.completed_at !== null)
            .map((activity) => ({
                id: `activity-${activity.id}`,
                at: activity.completed_at ?? activity.created_at,
                kind: 'activity' as const,
                node: <ActivityItem activity={activity} />,
            })),
        ...messages.map((message) => ({
            id: `message-${message.id}`,
            at: message.sent_at ?? '',
            kind: 'message' as const,
            node: <MessageItem message={message} />,
        })),
        ...events.map((event) => ({
            id: `event-${event.id}`,
            at: event.occurred_at,
            kind: 'change' as const,
            node: <HistoryItem event={event} describe={describe} />,
        })),
        ...extra.map((entry) => ({ ...entry, id: `extra-${entry.id}`, kind: 'change' as const })),
    ].sort((a, b) => b.at.localeCompare(a.at));

    const shown = entries.filter((entry) => filter === 'all' || entry.kind === filter);
    const visible = expanded ? shown : shown.slice(0, 15);

    return (
        <Panel
            title="Timeline"
            note={`${shown.length} ${shown.length === 1 ? 'entry' : 'entries'}`}
            actions={
                <span className="flex gap-0.5">
                    {historyFilters.map((option) => (
                        <button
                            key={option.value}
                            type="button"
                            onClick={() => setFilter(option.value)}
                            className={cx(
                                'rounded-md px-2 py-1 text-xs transition-colors',
                                filter === option.value
                                    ? 'bg-secondary font-medium text-foreground'
                                    : 'text-muted-foreground hover:text-foreground',
                            )}
                        >
                            {option.label}
                        </button>
                    ))}
                </span>
            }
            flush
        >
            {visible.length === 0 ? (
                <Empty title="Nothing here yet">Notes, calls, messages and changes show up here as they happen.</Empty>
            ) : (
                <ol>
                    {visible.map((entry) => (
                        <Fragment key={entry.id}>{entry.node}</Fragment>
                    ))}
                </ol>
            )}
            {shown.length > 15 && (
                <div className="border-t px-4 py-2">
                    <Button size="sm" tone="ghost" onClick={() => setExpanded(!expanded)}>
                        {expanded ? 'Show less' : `Show all ${shown.length}`}
                    </Button>
                </div>
            )}
        </Panel>
    );
}

export function DetailsPanel({ entity, id, fields }: { entity: Entity; id: string; fields: FieldEntry[] }) {
    const tenant = useTenant();
    const [editing, setEditing] = useState(false);

    if (fields.length === 0) {
        if (tenant.role === 'member') return null;
        return (
            <Panel title="Details">
                <p className="text-sm text-muted-foreground">
                    Track what matters to your business with{' '}
                    <Link
                        href={entity === 'object' ? '/settings/records' : '/settings/fields'}
                        className="text-primary hover:underline"
                    >
                        custom fields
                    </Link>
                    .
                </p>
            </Panel>
        );
    }

    return (
        <Panel
            title="Details"
            actions={
                !editing && (
                    <Button size="sm" tone="ghost" icon={<Pencil />} onClick={() => setEditing(true)}>
                        Edit
                    </Button>
                )
            }
        >
            {editing ? (
                <FieldEditor entity={entity} id={id} fields={fields} onDone={() => setEditing(false)} />
            ) : (
                <dl className="grid grid-cols-[minmax(0,10rem)_1fr] gap-x-3 gap-y-2 text-sm">
                    {fields.map((entry) => (
                        <div key={entry.field.id} className="contents">
                            <dt className="truncate text-muted-foreground">{entry.field.label}</dt>
                            <dd className={cx('min-w-0 break-words', !entry.display && 'text-muted-foreground')}>
                                <FieldDisplay entry={entry} />
                            </dd>
                        </div>
                    ))}
                </dl>
            )}
        </Panel>
    );
}

function FieldDisplay({ entry }: { entry: FieldEntry }) {
    if (!entry.display) return <>-</>;
    const value = entry.values[0] ?? '';

    if (entry.field.kind === 'url') {
        return (
            <a href={value} target="_blank" rel="noreferrer" className="text-primary hover:underline">
                {value.replace(/^https?:\/\//, '')}
            </a>
        );
    }
    if (entry.field.kind === 'email') {
        return (
            <a href={`mailto:${value}`} className="text-primary hover:underline">
                {value}
            </a>
        );
    }
    if (entry.field.kind === 'money' || entry.field.kind === 'number') {
        return <span className="figure">{entry.display}</span>;
    }
    if (entry.field.kind === 'long_text') {
        return <span className="whitespace-pre-line">{entry.display}</span>;
    }

    return <>{entry.display}</>;
}

function FieldEditor({
    entity,
    id,
    fields,
    onDone,
}: {
    entity: Entity;
    id: string;
    fields: FieldEntry[];
    onDone: () => void;
}) {
    const { errors } = useShared();
    const [values, setValues] = useState<Record<string, string[]>>(() =>
        Object.fromEntries(fields.map((entry) => [entry.field.id, entry.values])),
    );
    const [processing, setProcessing] = useState(false);

    const set = (fieldId: string, next: string[]) => setValues((current) => ({ ...current, [fieldId]: next }));

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                router.put(
                    recordPath(entity, id, '/fields'),
                    { values },
                    {
                        preserveScroll: true,
                        onStart: () => setProcessing(true),
                        onFinish: () => setProcessing(false),
                        onSuccess: onDone,
                    },
                );
            }}
        >
            {fields.map(({ field }) => (
                <Field key={field.id} label={field.label} error={errors[`values.${field.id}`]}>
                    <FieldInput field={field} value={values[field.id] ?? []} onChange={(next) => set(field.id, next)} />
                </Field>
            ))}
            <div className="flex justify-end gap-2">
                <Button tone="ghost" onClick={onDone}>
                    Cancel
                </Button>
                <Button tone="primary" type="submit" loading={processing}>
                    Save
                </Button>
            </div>
        </form>
    );
}

export function FieldInput({
    field,
    value,
    onChange,
}: {
    field: CustomField;
    value: string[];
    onChange: (value: string[]) => void;
}) {
    const tenant = useTenant();
    const single = value[0] ?? '';
    const setSingle = (next: string) => onChange(next === '' ? [] : [next]);

    switch (field.kind) {
        case 'long_text':
            return (
                <Textarea
                    placeholder={field.label}
                    value={single}
                    onChange={(event) => setSingle(event.target.value)}
                />
            );
        case 'number':
            return (
                <Input
                    placeholder="0"
                    inputMode="decimal"
                    value={single}
                    onChange={(event) => setSingle(event.target.value)}
                />
            );
        case 'money':
            return (
                <Input
                    inputMode="decimal"
                    placeholder={currencySymbol(tenant.currency)}
                    value={single}
                    onChange={(event) => setSingle(event.target.value)}
                />
            );
        case 'date':
            return (
                <Input
                    placeholder="Pick a date"
                    type="date"
                    value={single}
                    onChange={(event) => setSingle(event.target.value)}
                />
            );
        case 'boolean':
            return (
                <Select value={single} onChange={(event) => setSingle(event.target.value)}>
                    <option value="">Not set</option>
                    <option value="true">Yes</option>
                    <option value="false">No</option>
                </Select>
            );
        case 'choice':
            return (
                <Select value={single} onChange={(event) => setSingle(event.target.value)}>
                    <option value="">Not set</option>
                    {(field.options ?? []).map((option) => (
                        <option key={option.id} value={option.id}>
                            {option.label}
                        </option>
                    ))}
                </Select>
            );
        case 'multi_choice':
            return (
                <div className="flex flex-wrap gap-x-4 gap-y-1.5 rounded-md border border-input px-3 py-2">
                    {(field.options ?? []).map((option) => (
                        <label key={option.id} className="flex items-center gap-2 text-sm">
                            <input
                                type="checkbox"
                                checked={value.includes(option.id)}
                                onChange={(event) =>
                                    onChange(
                                        event.target.checked
                                            ? [...value, option.id]
                                            : value.filter((chosen) => chosen !== option.id),
                                    )
                                }
                            />
                            {option.label}
                        </label>
                    ))}
                </div>
            );
        case 'url':
            return (
                <Input
                    type="url"
                    placeholder="https://"
                    value={single}
                    onChange={(event) => setSingle(event.target.value)}
                />
            );
        case 'email':
            return (
                <Input
                    placeholder="name@company.co.ke"
                    type="email"
                    value={single}
                    onChange={(event) => setSingle(event.target.value)}
                />
            );
        case 'phone':
            return (
                <Input
                    placeholder="+254 712 345 678"
                    type="tel"
                    value={single}
                    onChange={(event) => setSingle(event.target.value)}
                />
            );
        default:
            return (
                <Input placeholder={field.label} value={single} onChange={(event) => setSingle(event.target.value)} />
            );
    }
}

export function TagsPanel({ entity, id, tags, allTags }: { entity: Entity; id: string; tags: Tag[]; allTags: Tag[] }) {
    const [picking, setPicking] = useState(false);
    const [fresh, setFresh] = useState('');
    const path = recordPath(entity, id, '/tags');

    const save = (tagIds: string[], newTag?: string) =>
        router.put(
            path,
            { tag_ids: tagIds, new_tag: newTag ?? null },
            { preserveScroll: true, onSuccess: () => setFresh('') },
        );

    const current = tags.map((tag) => tag.id);
    const available = allTags.filter((tag) => !current.includes(tag.id));

    return (
        <Panel
            title="Tags"
            actions={
                <Button size="sm" tone="ghost" icon={<Plus />} onClick={() => setPicking(!picking)}>
                    Add
                </Button>
            }
        >
            {tags.length === 0 && !picking && <p className="text-sm text-muted-foreground">No tags.</p>}
            <div className="flex flex-wrap gap-1.5">
                {tags.map((tag) => (
                    <TagChip
                        key={tag.id}
                        tag={tag}
                        onRemove={() => save(current.filter((tagId) => tagId !== tag.id))}
                    />
                ))}
            </div>
            {picking && (
                <div className="mt-3 space-y-2">
                    {available.length > 0 && (
                        <div className="flex flex-wrap gap-1.5">
                            {available.map((tag) => (
                                <button key={tag.id} type="button" onClick={() => save([...current, tag.id])}>
                                    <TagChip tag={tag} />
                                </button>
                            ))}
                        </div>
                    )}
                    <form
                        className="flex gap-2"
                        onSubmit={(event) => {
                            event.preventDefault();
                            if (fresh.trim()) save(current, fresh.trim());
                        }}
                    >
                        <Input
                            dense
                            placeholder="New tag"
                            value={fresh}
                            onChange={(event) => setFresh(event.target.value)}
                        />
                        <Button size="sm" type="submit" disabled={!fresh.trim()}>
                            Add
                        </Button>
                    </form>
                </div>
            )}
        </Panel>
    );
}

export function FilesPanel({
    entity,
    id,
    attachments,
}: {
    entity: Entity;
    id: string;
    attachments: Extras['attachments'];
}) {
    const input = useRef<HTMLInputElement>(null);
    const [label, setLabel] = useState('');
    const [uploading, setUploading] = useState(false);
    const { errors } = useShared();

    return (
        <Panel
            title="Files"
            flush
            actions={
                <div className="flex items-center gap-1.5">
                    <Input
                        value={label}
                        onChange={(event) => setLabel(event.target.value)}
                        placeholder="Label (e.g. Contract)"
                        aria-label="File label"
                        className="h-7 w-36 text-xs"
                    />
                    <input
                        ref={input}
                        type="file"
                        className="hidden"
                        onChange={(event) => {
                            const file = event.target.files?.[0];
                            if (!file) return;
                            router.post(
                                recordPath(entity, id, '/attachments'),
                                { file, label: label.trim() || null },
                                {
                                    forceFormData: true,
                                    preserveScroll: true,
                                    onStart: () => setUploading(true),
                                    onSuccess: () => setLabel(''),
                                    onFinish: () => {
                                        setUploading(false);
                                        if (input.current) input.current.value = '';
                                    },
                                },
                            );
                        }}
                    />
                    <Button
                        size="sm"
                        tone="ghost"
                        icon={<Paperclip />}
                        loading={uploading}
                        onClick={() => input.current?.click()}
                    >
                        Attach
                    </Button>
                </div>
            }
        >
            {(errors.file || errors.label) && (
                <p className="px-4 pt-3 text-xs text-destructive">{errors.file ?? errors.label}</p>
            )}
            {attachments.length === 0 ? (
                <p className="px-4 py-3 text-sm text-muted-foreground">
                    Proposals, contracts, receipts and anything else worth keeping.
                </p>
            ) : (
                <ul>
                    {attachments.map((attachment) => (
                        <li
                            key={attachment.id}
                            className="group flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                        >
                            <FileText className="size-4 shrink-0 text-muted-foreground" />
                            <div className="min-w-0 flex-1">
                                <div className="flex items-center gap-2">
                                    <a
                                        href={`/attachments/${attachment.id}`}
                                        className="min-w-0 truncate text-sm hover:text-primary"
                                    >
                                        {attachment.file_name}
                                    </a>
                                    {attachment.label && <Badge tone="neutral">{attachment.label}</Badge>}
                                </div>
                                <span className="figure text-[11px] text-muted-foreground">
                                    {fileSize(attachment.size_bytes)} - {attachment.uploader?.name} -{' '}
                                    {ago(attachment.created_at)}
                                </span>
                            </div>
                            <a
                                href={`/attachments/${attachment.id}`}
                                title="Download"
                                className="rounded-md p-1.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                            >
                                <Download className="size-4" />
                            </a>
                            <ConfirmButton
                                icon={<Trash2 />}
                                aria-label="Remove file"
                                onConfirm={() =>
                                    router.delete(`/attachments/${attachment.id}`, {
                                        preserveScroll: true,
                                    })
                                }
                            />
                        </li>
                    ))}
                </ul>
            )}
        </Panel>
    );
}

function fileSize(bytes: number): string {
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`;
    return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}

const verbs: Record<string, string> = {
    created: 'created this',
    updated: 'edited',
    deleted: 'deleted this',
    restored: 'restored this',
    stage_changed: 'moved the stage',
    won: 'marked it won',
    lost: 'marked it lost',
    reopened: 'reopened it',
    reassigned: 'reassigned it',
    completed: 'completed it',
    archived: 'archived it',
    fields_changed: 'updated details',
    tags_changed: 'changed tags',
    attachment_added: 'attached a file',
    attachment_removed: 'removed a file',
    line_added: 'added a product',
    line_changed: 'changed a product line',
    line_removed: 'removed a product',
    product_added: 'authorized a product',
    product_changed: 'changed a product rate',
    product_removed: 'removed a product',
    stage_added: 'added a stage',
    stage_changed_pipeline: 'changed a stage',
    stage_removed: 'removed a stage',
    merged: 'merged a duplicate into this',
    merged_into: 'merged this into another record',
};

const fieldNames: Record<string, string> = {
    owner_id: 'Owner',
    assignee_id: 'Assignee',
    pipeline_stage_id: 'Stage',
    pipeline_id: 'Pipeline',
    company_id: 'Company',
    contact_id: 'Contact',
    partner_id: 'Partner',
    product_id: 'Product',
    value_minor: 'Value',
    unit_price_minor: 'Unit price',
    discount_bps: 'Discount',
    commission_bps: 'Commission',
    expected_close_on: 'Expected close',
    closed_at: 'Closed',
    lost_reason: 'Lost reason',
    first_name: 'First name',
    last_name: 'Last name',
    job_title: 'Job title',
    due_at: 'Due',
    completed_at: 'Completed',
    joined_on: 'Joined',
};

function humanize(field: string): string {
    return fieldNames[field] ?? field.replace(/_/g, ' ').replace(/^./, (first) => first.toUpperCase());
}

function useResolver(lookups?: Lookups) {
    return useMemo(() => {
        const names = new Map<string, string>();
        if (!lookups) return names;
        const add = (choices: Choice[]) => choices.forEach((choice) => names.set(choice.id, choice.label));
        add(lookups.members);
        add(lookups.companies);
        add(lookups.contacts);
        add(lookups.partners);
        lookups.products.forEach((product) => names.set(product.id, product.label));
        lookups.pipelines.forEach((pipeline) => {
            names.set(pipeline.id, pipeline.name);
            pipeline.stages.forEach((stage) => names.set(stage.id, stage.name));
        });
        return names;
    }, [lookups]);
}

type ChangeText = { label: (field: string) => string; value: (field: string, raw: string | null) => ReactNode };

function useChangeText(fields?: FieldEntry[], lookups?: Lookups): ChangeText {
    const tenant = useTenant();
    const names = useResolver(lookups);

    return {
        label: (field) => {
            if (field.startsWith('field:')) {
                const key = field.slice(6);
                return fields?.find((entry) => entry.field.key === key)?.field.label ?? key;
            }
            return humanize(field);
        },
        value: (field, raw) => {
            if (raw === null || raw === '') return 'none';
            if (names.has(raw)) return names.get(raw);
            if (field.endsWith('_minor')) return money(Number(raw), tenant.currency);
            if (field.endsWith('_bps')) return `${Number(raw) / 100}%`;
            if (field.endsWith('_at')) return dateTime(raw, tenant.timezone);
            if (raw.length > 80) return `${raw.slice(0, 80)}...`;
            return raw;
        },
    };
}

function HistoryItem({ event, describe }: { event: RecordEvent; describe: ChangeText }) {
    const kind = event.type.slice(event.type.indexOf('.') + 1);
    const snapshot = kind === 'line_added' || kind === 'product_added';
    const changes = snapshot ? [] : (event.changes ?? []);

    return (
        <li className="flex gap-3 border-b border-rule px-4 py-2.5 last:border-0">
            <span className="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-full bg-secondary text-muted-foreground">
                <History className="size-3.5" />
            </span>
            <div className="min-w-0 flex-1 space-y-0.5">
                <p className="flex items-baseline gap-2 text-sm">
                    <span className="min-w-0 flex-1">
                        <span className="font-medium">{event.actor?.name ?? 'System'}</span>{' '}
                        {verbs[kind] ?? kind.replace(/_/g, ' ')}
                        {event.source !== 'web' && (event.actor || event.source !== 'system') && (
                            <span className="ml-1.5 align-middle">
                                <Badge>{event.source}</Badge>
                            </span>
                        )}
                    </span>
                    <span
                        className="figure shrink-0 text-[11px] text-muted-foreground"
                        title={dateTime(event.occurred_at)}
                    >
                        {ago(event.occurred_at)}
                    </span>
                </p>
                {changes.length > 0 && kind !== 'merged' && kind !== 'merged_into' && (
                    <ul className="space-y-0.5 text-xs text-muted-foreground">
                        {changes.map((change) => (
                            <li key={change.id} className="break-words">
                                {describe.label(change.field)}: {describe.value(change.field, change.before_value)} to{' '}
                                <span className="text-foreground">
                                    {describe.value(change.field, change.after_value)}
                                </span>
                            </li>
                        ))}
                    </ul>
                )}
            </div>
        </li>
    );
}

export interface ListFilters {
    tag?: string | null;
    field?: string | null;
    value?: string | null;
}

export interface FilterChip {
    key: string;
    label: string;
    onClear: () => void;
}

export function ListTools({
    entity,
    extras,
    filters,
    onChange,
    children,
    chips = [],
    extraCount = 0,
}: {
    entity: Entity | 'activity';
    extras: ListExtras;
    filters: ListFilters;
    onChange: (changes: ListFilters) => void;
    children?: ReactNode;
    chips?: FilterChip[];
    extraCount?: number;
}) {
    const [saving, setSaving] = useState(false);
    const [filtering, setFiltering] = useState(false);
    const [name, setName] = useState('');
    const [shared, setShared] = useState(false);
    const [value, setValue] = useState(filters.value ?? '');
    const filterBox = useRef<HTMLDivElement>(null);

    useEffect(() => setValue(filters.value ?? ''), [filters.value]);

    useEffect(() => {
        if (!filtering) return;
        const close = (event: MouseEvent | KeyboardEvent) => {
            if (event instanceof KeyboardEvent) {
                if (event.key === 'Escape') setFiltering(false);
                return;
            }
            const target = event.target as HTMLElement;
            if (!filterBox.current?.contains(target) && !target.closest('[popover]')) setFiltering(false);
        };
        window.addEventListener('mousedown', close);
        window.addEventListener('keydown', close);
        return () => {
            window.removeEventListener('mousedown', close);
            window.removeEventListener('keydown', close);
        };
    }, [filtering]);

    const current = typeof window === 'undefined' ? '' : window.location.search.replace(/^\?/, '');
    const active = extras.views.find((view) => sameQuery(view.query, current));
    const base = typeof window === 'undefined' ? '' : window.location.pathname;
    const hasFilterControls = extras.tags.length > 0 || extras.fields.length > 0 || Boolean(children);
    const activeCount = extraCount + (filters.tag ? 1 : 0) + (filters.field ? 1 : 0);
    const activeTag = extras.tags.find((tag) => tag.id === filters.tag);
    const activeField = extras.fields.find((field) => field.id === filters.field);

    const allChips: FilterChip[] = [
        ...chips,
        ...(activeTag
            ? [
                  {
                      key: 'tag',
                      label: `Tag: ${activeTag.name}`,
                      onClear: () => onChange({ tag: null }),
                  },
              ]
            : []),
        ...(activeField
            ? [
                  {
                      key: 'field',
                      label: filters.value ? `${activeField.label}: ${filters.value}` : `Field: ${activeField.label}`,
                      onClear: () => onChange({ field: null, value: null }),
                  },
              ]
            : []),
    ];

    return (
        <>
            {hasFilterControls && (
                <div ref={filterBox} className="relative">
                    <Button
                        tone={activeCount > 0 ? 'primary' : 'secondary'}
                        icon={<SlidersHorizontal />}
                        aria-expanded={filtering}
                        onClick={() => setFiltering(!filtering)}
                    >
                        Filters
                        {activeCount > 0 && (
                            <span
                                className={cx(
                                    'figure ml-0.5 rounded-sm px-1 text-[11px] leading-4',
                                    activeCount > 0
                                        ? 'bg-white/20 text-primary-foreground'
                                        : 'bg-secondary text-foreground',
                                )}
                            >
                                {activeCount}
                            </span>
                        )}
                    </Button>
                    {filtering && (
                        <div className="absolute top-full left-0 z-40 mt-1.5 w-[min(22rem,calc(100vw-2rem))] animate-settle rounded-md border bg-card p-3 shadow-xl shadow-black/10">
                            <div className="mb-2.5 flex items-center justify-between border-b pb-2">
                                <span className="eyebrow">Filter</span>
                                <button
                                    type="button"
                                    aria-label="Close filters"
                                    onClick={() => setFiltering(false)}
                                    className="rounded p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                                >
                                    <X className="size-3.5" />
                                </button>
                            </div>
                            <div className="space-y-3">
                                {children}
                                {extras.tags.length > 0 && (
                                    <Field label="Tag">
                                        <Select
                                            value={filters.tag ?? ''}
                                            onChange={(event) => onChange({ tag: event.target.value || null })}
                                        >
                                            <option value="">Any tag</option>
                                            {extras.tags.map((tag) => (
                                                <option key={tag.id} value={tag.id}>
                                                    {tag.name}
                                                </option>
                                            ))}
                                        </Select>
                                    </Field>
                                )}
                                {extras.fields.length > 0 && (
                                    <div className="space-y-2">
                                        <Field label="Custom field">
                                            <Select
                                                value={filters.field ?? ''}
                                                onChange={(event) =>
                                                    onChange({
                                                        field: event.target.value || null,
                                                        value: event.target.value ? filters.value : null,
                                                    })
                                                }
                                            >
                                                <option value="">Any field</option>
                                                {extras.fields.map((field) => (
                                                    <option key={field.id} value={field.id}>
                                                        {field.label}
                                                    </option>
                                                ))}
                                            </Select>
                                        </Field>
                                        {filters.field && (
                                            <form
                                                className="flex gap-1.5"
                                                onSubmit={(event) => {
                                                    event.preventDefault();
                                                    onChange({ value: value || null });
                                                }}
                                            >
                                                <Input
                                                    dense
                                                    placeholder="Is or contains"
                                                    value={value}
                                                    onChange={(event) => setValue(event.target.value)}
                                                />
                                                <Button size="sm" type="submit">
                                                    Apply
                                                </Button>
                                            </form>
                                        )}
                                    </div>
                                )}
                            </div>
                        </div>
                    )}
                </div>
            )}
            {allChips.map((chip) => (
                <span
                    key={chip.key}
                    className="inline-flex h-8 items-center gap-1.5 rounded-md border bg-secondary/70 px-2.5 text-xs font-medium text-foreground"
                >
                    <span className="max-w-44 truncate">{chip.label}</span>
                    <button
                        type="button"
                        aria-label={`Remove ${chip.label}`}
                        onClick={chip.onClear}
                        className="rounded p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                    >
                        <X className="size-3" />
                    </button>
                </span>
            ))}
            <div className="flex flex-wrap items-center gap-1.5">
                {extras.views.map((view) => (
                    <ViewChip key={view.id} view={view} active={view.id === active?.id} base={base} />
                ))}
                <Button size="sm" tone="ghost" icon={<Bookmark />} onClick={() => setSaving(true)}>
                    Save view
                </Button>
            </div>
            <Dialog open={saving} onClose={() => setSaving(false)} title="Save this view">
                <form
                    className="space-y-3"
                    onSubmit={(event) => {
                        event.preventDefault();
                        router.post(
                            '/views',
                            { entity, name, query: current, shared },
                            {
                                preserveScroll: true,
                                onSuccess: () => {
                                    setSaving(false);
                                    setName('');
                                },
                            },
                        );
                    }}
                >
                    <Field label="Name">
                        <Input
                            autoFocus
                            value={name}
                            onChange={(event) => setName(event.target.value)}
                            placeholder="My open deals"
                        />
                    </Field>
                    <label className="flex items-center gap-2 text-sm">
                        <input type="checkbox" checked={shared} onChange={(event) => setShared(event.target.checked)} />
                        Share with the workspace
                    </label>
                    <p className="text-xs text-muted-foreground">Saves the filters you have applied now.</p>
                    <div className="flex justify-end">
                        <Button tone="primary" type="submit" disabled={!name.trim()}>
                            Save
                        </Button>
                    </div>
                </form>
            </Dialog>
        </>
    );
}

function ViewChip({ view, active, base }: { view: SavedView; active: boolean; base: string }) {
    const tenant = useTenant();
    const mine = view.owner_id === tenant.user_id;

    return (
        <span
            className={cx(
                'inline-flex h-8 items-center gap-1 rounded-md border px-2.5 text-xs',
                active
                    ? 'border-primary bg-primary/10 text-primary'
                    : 'bg-card text-muted-foreground hover:text-foreground',
            )}
        >
            <Link href={`${base}?${view.query}`} preserveState={false}>
                {view.name}
            </Link>
            {(mine || tenant.role !== 'member') && (
                <button
                    type="button"
                    aria-label={`Remove view ${view.name}`}
                    className="hover:text-destructive"
                    onClick={() =>
                        confirmFirst(
                            {
                                title: `Remove saved view "${view.name}"?`,
                                confirmLabel: 'Remove',
                                destructive: true,
                            },
                            () => router.delete(`/views/${view.id}`, { preserveScroll: true }),
                        )
                    }
                >
                    <X className="size-3" />
                </button>
            )}
        </span>
    );
}

function sameQuery(a: string, b: string): boolean {
    const normalize = (query: string) => {
        const params = new URLSearchParams(query);
        params.delete('page');
        return [...params.entries()]
            .sort(([x], [y]) => x.localeCompare(y))
            .map(([key, value]) => `${key}=${value}`)
            .join('&');
    };
    return normalize(a) === normalize(b);
}

export function useSelection(ids: string[]) {
    const [selected, setSelected] = useState<string[]>([]);
    const key = ids.join(',');

    useEffect(() => setSelected((current) => current.filter((id) => ids.includes(id))), [key]);

    return {
        selected,
        all: ids.length > 0 && selected.length === ids.length,
        isSelected: (id: string) => selected.includes(id),
        toggle: (id: string) =>
            setSelected((current) =>
                current.includes(id) ? current.filter((chosen) => chosen !== id) : [...current, id],
            ),
        toggleAll: () => setSelected((current) => (current.length === ids.length ? [] : ids)),
        clear: () => setSelected([]),
    };
}

export function SelectBox({ checked, onChange, label }: { checked: boolean; onChange: () => void; label: string }) {
    return (
        <input
            type="checkbox"
            aria-label={label}
            className="size-4 align-middle"
            checked={checked}
            onChange={onChange}
        />
    );
}

export function BulkBar({
    entity,
    selected,
    onDone,
    members,
    tags,
    stages,
}: {
    entity: Entity;
    selected: string[];
    onDone: () => void;
    members: Choice[];
    tags: Tag[];
    stages?: Array<{ id: string; label: string }>;
}) {
    const [tagId, setTagId] = useState('');

    if (selected.length === 0) return null;

    const apply = (action: string, extra: Record<string, string>) =>
        router.post('/bulk', { entity, action, ids: selected, ...extra }, { preserveScroll: true, onSuccess: onDone });

    return (
        <div className="sticky bottom-[calc(var(--bottom-inset,0px)+1rem)] z-30 mx-auto mt-3 flex w-fit max-w-full flex-wrap items-center gap-2 rounded-lg border bg-card px-3 py-2 shadow-xl shadow-black/10">
            <span className="figure text-xs font-medium">{selected.length} selected</span>
            <div className="w-48">
                <Combobox
                    choices={members}
                    value={null}
                    placeholder="Assign owner"
                    allowEmpty={false}
                    onChange={(owner) => owner && apply('owner', { owner_id: owner })}
                />
            </div>
            {stages && stages.length > 0 && (
                <div className="w-44">
                    <Select
                        value=""
                        onChange={(event) => event.target.value && apply('stage', { stage_id: event.target.value })}
                    >
                        <option value="">Move to stage</option>
                        {stages.map((stage) => (
                            <option key={stage.id} value={stage.id}>
                                {stage.label}
                            </option>
                        ))}
                    </Select>
                </div>
            )}
            {tags.length > 0 && (
                <div className="flex items-center gap-1">
                    <div className="w-36">
                        <Select value={tagId} onChange={(event) => setTagId(event.target.value)}>
                            <option value="">Tag</option>
                            {tags.map((tag) => (
                                <option key={tag.id} value={tag.id}>
                                    {tag.name}
                                </option>
                            ))}
                        </Select>
                    </div>
                    <Button
                        size="sm"
                        icon={<TagIcon />}
                        disabled={!tagId}
                        onClick={() => apply('tag', { tag_id: tagId })}
                    >
                        Add
                    </Button>
                    <Button size="sm" tone="ghost" disabled={!tagId} onClick={() => apply('untag', { tag_id: tagId })}>
                        Remove
                    </Button>
                </div>
            )}
            <ConfirmButton icon={<Trash2 />} onConfirm={() => apply('delete', {})}>
                Delete
            </ConfirmButton>
            <Button size="sm" tone="ghost" onClick={onDone} aria-label="Clear selection">
                <X className="size-4" />
            </Button>
        </div>
    );
}

const hitLabels: Record<string, string> = {
    company: 'Company',
    contact: 'Contact',
    deal: 'Deal',
    partner: 'Partner',
    product: 'Product',
    activity: 'Task',
    message: 'Message',
};

const hitIcons: Record<string, ComponentType<{ className?: string }>> = {
    company: Building2,
    contact: UserRound,
    deal: KanbanSquare,
    partner: Handshake,
    product: Package,
    activity: ListChecks,
    message: Mail,
};

interface PaletteItem {
    id: string;
    group: string;
    label: string;
    hint?: string | null;
    detail?: string | null;
    icon: ComponentType<{ className?: string }>;
    keywords?: string;
    run: () => void;
}

interface Recent {
    entity: string;
    id: string;
    title: string;
    subtitle: string | null;
    url: string;
}

const recentLimit = 6;

function recentKey(workspaceId: string) {
    return `noria:recent:${workspaceId}`;
}

function readRecent(workspaceId: string): Recent[] {
    try {
        return JSON.parse(window.localStorage.getItem(recentKey(workspaceId)) ?? '[]') as Recent[];
    } catch {
        return [];
    }
}

function visitedRecord(component: string, props: Record<string, unknown>): Recent | null {
    const deal = props.deal as Deal | undefined;
    const contact = props.contact as Contact | undefined;
    const company = props.company as { id: string; name: string; city: string | null } | undefined;
    const partner = props.partner as { id: string; name: string } | undefined;
    if (component === 'deals/Show' && deal)
        return {
            entity: 'deal',
            id: deal.id,
            title: deal.title,
            subtitle: deal.company?.name ?? null,
            url: `/deals/${deal.id}`,
        };
    if (component === 'contacts/Show' && contact)
        return {
            entity: 'contact',
            id: contact.id,
            title: fullName(contact),
            subtitle: contact.company?.name ?? contact.email,
            url: `/contacts/${contact.id}`,
        };
    if (component === 'companies/Show' && company)
        return {
            entity: 'company',
            id: company.id,
            title: company.name,
            subtitle: company.city,
            url: `/companies/${company.id}`,
        };
    if (component === 'partners/Show' && partner)
        return {
            entity: 'partner',
            id: partner.id,
            title: partner.name,
            subtitle: null,
            url: `/partners/${partner.id}`,
        };
    return null;
}

function matchesEvery(query: string, text: string): boolean {
    const haystack = text.toLowerCase();
    return query
        .toLowerCase()
        .split(/\s+/)
        .filter(Boolean)
        .every((word) => haystack.includes(word));
}

function switchTheme() {
    const dark = !document.documentElement.classList.contains('dark');
    document.documentElement.classList.toggle('dark', dark);
    window.localStorage.theme = dark ? 'dark' : 'light';
    window.dispatchEvent(new Event('noria:theme'));
}

function useCommands(): PaletteItem[] {
    const { tenant, seats } = useShared();
    if (!tenant) return [];
    const go = (href: string) => () => router.visit(href);
    const partners = tenant.partners;
    const managing = tenant.role !== 'member';
    const me = tenant.user_id;
    const items: Array<PaletteItem | false> = [
        {
            id: 'new-deal',
            group: 'Create',
            label: 'New deal',
            hint: 'N D',
            icon: Plus,
            keywords: 'add create opportunity',
            run: go('/deals?new=1'),
        },
        {
            id: 'new-contact',
            group: 'Create',
            label: 'New person',
            hint: 'N P',
            icon: Plus,
            keywords: 'add create contact',
            run: go('/contacts?new=1'),
        },
        {
            id: 'new-company',
            group: 'Create',
            label: 'New company',
            hint: 'N O',
            icon: Plus,
            keywords: 'add create company account',
            run: go('/companies?new=1'),
        },
        {
            id: 'new-task',
            group: 'Create',
            label: 'New task',
            hint: 'N T',
            icon: Plus,
            keywords: 'add create todo follow up',
            run: go('/tasks'),
        },
        managing && {
            id: 'new-product',
            group: 'Create',
            label: 'New product',
            icon: Plus,
            keywords: 'add create catalog',
            run: go('/products?new=1'),
        },
        {
            id: 'my-deals',
            group: 'Shortcuts',
            label: 'My open deals',
            icon: KanbanSquare,
            keywords: 'mine pipeline',
            run: go(`/deals?view=list&status=open&owner=${me}`),
        },
        {
            id: 'overdue',
            group: 'Shortcuts',
            label: 'Overdue tasks',
            icon: AlarmClock,
            keywords: 'late follow ups',
            run: go('/tasks?view=table&status=overdue'),
        },
        {
            id: 'week',
            group: 'Shortcuts',
            label: 'This week',
            detail: 'Tasks and meetings',
            icon: CalendarDays,
            keywords: 'calendar schedule',
            run: go('/tasks?view=week'),
        },
        {
            id: 'unread',
            group: 'Shortcuts',
            label: 'Unread notifications',
            icon: Bell,
            keywords: 'alerts',
            run: go('/notifications?show=unread'),
        },
        {
            id: 'won',
            group: 'Shortcuts',
            label: 'Won deals',
            icon: Trophy,
            keywords: 'closed wins',
            run: go('/deals?view=list&status=won&sort=updated&dir=desc'),
        },
        {
            id: 'go-dashboard',
            group: 'Go to',
            label: 'Dashboard',
            icon: LayoutDashboard,
            keywords: 'dashboard home',
            run: go('/'),
        },
        {
            id: 'go-inbox',
            group: 'Go to',
            label: 'Inbox',
            icon: Inbox,
            keywords: 'email whatsapp sms messages',
            run: go('/inbox'),
        },
        {
            id: 'go-tasks',
            group: 'Go to',
            label: 'Tasks',
            icon: ListChecks,
            keywords: 'tasks agenda',
            run: go('/tasks'),
        },
        {
            id: 'go-deals',
            group: 'Go to',
            label: 'Deals',
            icon: KanbanSquare,
            keywords: 'pipeline kanban',
            run: go('/deals?view=board'),
        },
        {
            id: 'go-forecast',
            group: 'Go to',
            label: 'Forecast',
            icon: Target,
            keywords: 'quota revenue',
            run: go('/forecast'),
        },
        {
            id: 'go-contacts',
            group: 'Go to',
            label: 'Contacts',
            icon: UserRound,
            keywords: 'people persons',
            run: go('/contacts'),
        },
        {
            id: 'go-companies',
            group: 'Go to',
            label: 'Companies',
            icon: Building2,
            keywords: 'companies accounts',
            run: go('/companies'),
        },
        {
            id: 'go-products',
            group: 'Go to',
            label: 'Products',
            icon: Package,
            keywords: 'catalog price',
            run: go('/products'),
        },
        partners && {
            id: 'go-partners',
            group: 'Go to',
            label: 'Partners',
            icon: Handshake,
            keywords: 'resellers agents',
            run: go('/partners'),
        },
        partners && {
            id: 'go-commissions',
            group: 'Go to',
            label: 'Commissions',
            icon: BadgePercent,
            keywords: 'payouts',
            run: go('/commissions'),
        },
        {
            id: 'go-automations',
            group: 'Go to',
            label: 'Automations',
            icon: Zap,
            keywords: 'workflow sequences',
            run: go('/automations'),
        },
        {
            id: 'go-settings',
            group: 'Go to',
            label: 'Settings',
            icon: Settings,
            keywords: 'workspace team members',
            run: go('/settings/workspace'),
        },
        {
            id: 'go-pipelines',
            group: 'Go to',
            label: 'Pipelines',
            icon: Settings,
            keywords: 'settings stages',
            run: go('/settings/pipelines'),
        },
        {
            id: 'go-fields',
            group: 'Go to',
            label: 'Fields',
            icon: Settings,
            keywords: 'settings custom',
            run: go('/settings/fields'),
        },
        {
            id: 'go-agents',
            group: 'Go to',
            label: 'Agents',
            icon: Sparkles,
            keywords: 'ai assistant automation brief hygiene schedule',
            run: go('/settings/agents'),
        },
        {
            id: 'go-suggestions',
            group: 'Go to',
            label: 'Suggestions',
            icon: Sparkles,
            keywords: 'ai assistant proposals confirm',
            run: go('/suggestions'),
        },
        {
            id: 'go-imports',
            group: 'Go to',
            label: 'Import a file',
            icon: Upload,
            keywords: 'csv excel spreadsheet',
            run: go('/settings/imports'),
        },
        {
            id: 'go-trash',
            group: 'Go to',
            label: 'Deleted',
            icon: Trash2,
            keywords: 'trash restore undo',
            run: go('/settings/deleted'),
        },
        {
            id: 'go-account',
            group: 'Go to',
            label: 'Your account',
            icon: UserRound,
            keywords: 'profile password passkey security',
            run: go('/account'),
        },
        {
            id: 'ask',
            group: 'More',
            label: 'Ask the assistant',
            icon: Sparkles,
            keywords: 'ai question',
            run: () => window.dispatchEvent(new Event('open-ask')),
        },
        {
            id: 'theme',
            group: 'More',
            label: 'Switch light or dark theme',
            icon: SunMoon,
            keywords: 'dark mode appearance',
            run: switchTheme,
        },
        ...seats
            .filter((seat) => seat.slug !== tenant.slug)
            .map<PaletteItem>((seat) => ({
                id: `seat-${seat.id}`,
                group: 'More',
                label: `Switch to ${seat.name}`,
                icon: ArrowLeftRight,
                keywords: 'workspace',
                run: () => router.post(`/workspaces/${seat.id}/switch`),
            })),
    ];

    return items.filter((item): item is PaletteItem => !!item);
}

export function CommandPalette() {
    const page = usePage();
    const { tenant } = useShared();
    const commands = useCommands();
    const [open, setOpen] = useState(false);
    const [query, setQuery] = useState('');
    const [hits, setHits] = useState<SearchHit[]>([]);
    const [searching, setSearching] = useState(false);
    const [cursor, setCursor] = useState(0);
    const [recent, setRecent] = useState<Recent[]>(() => (tenant ? readRecent(tenant.workspace_id) : []));
    const list = useRef<HTMLUListElement>(null);
    const workspaceId = tenant?.workspace_id;

    useEffect(() => {
        const listen = (event: KeyboardEvent) => {
            if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
                event.preventDefault();
                setOpen((value) => !value);
            }
        };
        const opener = () => setOpen(true);
        window.addEventListener('keydown', listen);
        window.addEventListener('open-search', opener);
        return () => {
            window.removeEventListener('keydown', listen);
            window.removeEventListener('open-search', opener);
        };
    }, []);

    useEffect(() => router.on('navigate', () => setOpen(false)), []);

    useEffect(() => {
        if (!workspaceId) return;
        const visited = visitedRecord(page.component, page.props as Record<string, unknown>);
        const stored = readRecent(workspaceId);
        if (!visited) {
            setRecent(stored);
            return;
        }
        const next = [visited, ...stored.filter((entry) => entry.url !== visited.url)].slice(0, recentLimit);
        window.localStorage.setItem(recentKey(workspaceId), JSON.stringify(next));
        setRecent(next);
    }, [page.url, page.component, workspaceId]);

    useEffect(() => {
        if (!open) {
            setQuery('');
            setHits([]);
        }
        setCursor(0);
    }, [open]);

    useEffect(() => {
        if (!tenant || query.trim().length < 2) {
            setHits([]);
            setSearching(false);
            return;
        }
        setSearching(true);
        const controller = new AbortController();
        const timer = setTimeout(() => {
            fetch(`/search?q=${encodeURIComponent(query)}`, {
                headers: { Accept: 'application/json' },
                signal: controller.signal,
            })
                .then((response) => (response.ok ? response.json() : { results: [] }))
                .then((body: { results: SearchHit[] }) => {
                    setHits(body.results);
                    setSearching(false);
                })
                .catch(() => undefined);
        }, 150);
        return () => {
            clearTimeout(timer);
            controller.abort();
        };
    }, [query, tenant]);

    const typed = query.trim();
    const items = useMemo<PaletteItem[]>(() => {
        if (!typed) {
            return [
                ...recent.map<PaletteItem>((entry) => ({
                    id: `recent-${entry.url}`,
                    group: 'Recent',
                    label: entry.title,
                    detail: entry.subtitle,
                    hint: hitLabels[entry.entity],
                    icon: hitIcons[entry.entity] ?? History,
                    run: () => router.visit(entry.url),
                })),
                ...commands.filter(
                    (item) =>
                        item.group !== 'Go to' ||
                        ['go-inbox', 'go-tasks', 'go-deals', 'go-contacts', 'go-companies'].includes(item.id),
                ),
            ];
        }
        const matched = commands
            .filter((item) => matchesEvery(typed, `${item.label} ${item.keywords ?? ''} ${item.group}`))
            .slice(0, 6);
        const found = hits.map<PaletteItem>((hit) => ({
            id: `${hit.entity}-${hit.id}`,
            group: hit.match === 'meaning' ? 'By meaning' : 'Records',
            label: hit.title,
            detail: hit.subtitle,
            hint:
                hit.match === 'meaning'
                    ? `${hitLabels[hit.entity] ?? hit.entity}, ${Math.round(Math.max(0, Math.min(1, hit.score)) * 100)}% close`
                    : hitLabels[hit.entity],
            icon: hitIcons[hit.entity] ?? Search,
            run: () => router.visit(hit.url),
        }));
        const ask: PaletteItem = {
            id: 'ask-typed',
            group: 'Ask',
            label: `Ask or tell the assistant: "${typed}"`,
            icon: Sparkles,
            run: () => window.dispatchEvent(new CustomEvent('open-ask', { detail: { text: typed, send: true } })),
        };

        return [...matched, ...found, ask];
    }, [typed, recent, commands, hits]);

    useEffect(() => {
        list.current?.querySelector<HTMLElement>(`[data-index="${cursor}"]`)?.scrollIntoView({ block: 'nearest' });
    }, [cursor]);

    useEffect(() => setCursor(0), [typed, hits]);

    if (!tenant) return null;

    const choose = (item: PaletteItem) => {
        setOpen(false);
        item.run();
    };

    return (
        <Dialog centered hideHeader open={open} onClose={() => setOpen(false)} title="Search and commands">
            <div>
                <div className="flex items-center gap-2.5 border-b px-4">
                    {searching ? (
                        <LoaderCircle className="size-4 animate-spin text-muted-foreground" />
                    ) : (
                        <Search className="size-4 text-muted-foreground" />
                    )}
                    <input
                        autoFocus
                        role="combobox"
                        aria-expanded={open}
                        aria-controls="command-palette-list"
                        aria-activedescendant={items[cursor] ? `command-palette-item-${cursor}` : undefined}
                        value={query}
                        onChange={(event) => setQuery(event.target.value)}
                        onKeyDown={(event) => {
                            if (event.key === 'ArrowDown') {
                                event.preventDefault();
                                setCursor((position) => Math.min(position + 1, items.length - 1));
                            } else if (event.key === 'ArrowUp') {
                                event.preventDefault();
                                setCursor((position) => Math.max(position - 1, 0));
                            } else if (event.key === 'Enter' && items[cursor]) {
                                event.preventDefault();
                                choose(items[cursor]);
                            }
                        }}
                        placeholder="Search records, or type a command"
                        aria-label="Search records, or type a command"
                        className="h-12 w-full bg-transparent text-sm outline-none"
                    />
                    <CloseButton onClose={() => setOpen(false)} />
                </div>
                <ul ref={list} id="command-palette-list" role="listbox" className="max-h-[60vh] overflow-y-auto py-1">
                    {typed.length >= 2 && !searching && hits.length === 0 && (
                        <li className="px-4 pt-2 text-xs text-muted-foreground">No records match "{typed}".</li>
                    )}
                    {typed.length === 1 && (
                        <li className="px-4 pt-2 text-xs text-muted-foreground">Keep typing to search records.</li>
                    )}
                    {items.map((item, index) => {
                        const Icon = item.icon;
                        const heading = item.group !== items[index - 1]?.group;
                        return (
                            <li key={item.id} role="presentation">
                                {heading && (
                                    <p className={cx('eyebrow px-4 pt-2.5 pb-1', index > 0 && 'mt-1 border-t')}>
                                        {item.group}
                                    </p>
                                )}
                                <button
                                    id={`command-palette-item-${index}`}
                                    type="button"
                                    role="option"
                                    aria-selected={index === cursor}
                                    data-index={index}
                                    onMouseMove={() => cursor !== index && setCursor(index)}
                                    onClick={() => choose(item)}
                                    className={cx(
                                        'flex w-full items-center gap-3 px-4 py-2 text-left',
                                        index === cursor && 'bg-accent',
                                    )}
                                >
                                    <Icon className="size-4 shrink-0 text-muted-foreground" />
                                    <span className="min-w-0 flex-1">
                                        <span className="block truncate text-sm">{item.label}</span>
                                        {item.detail && (
                                            <span className="block truncate text-xs text-muted-foreground">
                                                {item.detail}
                                            </span>
                                        )}
                                    </span>
                                    {item.hint && (
                                        <span className="figure shrink-0 text-[11px] text-muted-foreground">
                                            {item.hint}
                                        </span>
                                    )}
                                </button>
                            </li>
                        );
                    })}
                </ul>
                <div className="flex items-center gap-4 border-t px-4 py-2 text-[11px] text-muted-foreground">
                    <span>
                        <kbd className="figure rounded border px-1">↑</kbd>{' '}
                        <kbd className="figure rounded border px-1">↓</kbd> move
                    </span>
                    <span>
                        <kbd className="figure rounded border px-1">Enter</kbd> open
                    </span>
                    <span>
                        <kbd className="figure rounded border px-1">Esc</kbd> close
                    </span>
                    <span className="ml-auto hidden sm:inline">
                        <kbd className="figure rounded border px-1">N</kbd> quick add,{' '}
                        <kbd className="figure rounded border px-1">/</kbd> search a list
                    </span>
                </div>
            </div>
        </Dialog>
    );
}

export function SearchButton({ children, compact }: { children?: ReactNode; compact?: boolean }) {
    return (
        <button
            type="button"
            title={compact ? `Search (${modifierKey} K)` : undefined}
            aria-label={compact ? 'Search' : undefined}
            onClick={() => window.dispatchEvent(new Event('open-search'))}
            className={cx(
                'flex h-9 w-full items-center rounded-md border bg-background text-sm text-muted-foreground transition-colors hover:border-ring/40 hover:text-foreground',
                compact ? 'justify-center px-0' : 'gap-2 px-2.5',
            )}
        >
            <Search className="size-4 shrink-0" />
            {!compact && (
                <>
                    <span className="flex-1 text-left">{children ?? 'Search'}</span>
                    <kbd className="figure rounded border px-1 text-[10px]">{modifierKey} K</kbd>
                </>
            )}
        </button>
    );
}

export function dealActions(
    deal: Deal,
    edit?: () => void,
    onOutcome?: (outcome: 'won' | 'lost') => void,
): MaybeAction[] {
    const outcome = (value: 'won' | 'lost') => () =>
        onOutcome
            ? onOutcome(value)
            : router.post(`/deals/${deal.id}/outcome`, { outcome: value }, { preserveScroll: true });

    return [
        { label: 'Open', icon: ExternalLink, href: `/deals/${deal.id}` },
        edit && { label: 'Edit', icon: Pencil, onSelect: edit },
        deal.status === 'open' && { label: 'Mark won', icon: Trophy, onSelect: outcome('won') },
        deal.status === 'open' && {
            label: 'Mark lost',
            icon: ThumbsDown,
            onSelect: outcome('lost'),
            confirm: onOutcome
                ? undefined
                : {
                      title: `Mark ${deal.title} lost?`,
                      description: 'You can add the reason on the deal, and reopen it later if it comes back.',
                  },
        },
        deal.status !== 'open' && {
            label: 'Reopen',
            icon: RotateCcw,
            onSelect: () => router.delete(`/deals/${deal.id}/outcome`, { preserveScroll: true }),
        },
        {
            label: 'Delete',
            icon: Trash2,
            destructive: true,
            onSelect: () => router.delete(`/deals/${deal.id}`, { preserveScroll: true }),
            confirm: {
                title: `Delete ${deal.title}?`,
                description: 'It moves to Settings, Deleted, where you can restore it.',
                confirmLabel: 'Delete',
            },
        },
    ];
}

export function RecordDeals({ deals, empty }: { deals: Deal[]; empty: string }) {
    return (
        <Panel title="Deals" note={deals.length > 0 ? String(deals.length) : undefined} flush>
            {deals.length === 0 ? (
                <Empty title={empty} />
            ) : (
                <ul>
                    {deals.map((deal) => (
                        <li
                            key={deal.id}
                            className="flex items-center gap-3 border-b border-rule py-2.5 pr-2 pl-4 last:border-0"
                        >
                            <div className="min-w-0 flex-1">
                                <Link href={`/deals/${deal.id}`} className="block truncate text-sm hover:text-primary">
                                    {deal.title}
                                </Link>
                                <span className="text-xs text-muted-foreground">{deal.pipeline_stage?.name}</span>
                            </div>
                            <div className="text-right">
                                <span className="figure block text-xs">
                                    {money(deal.value_minor, deal.currency, { compact: true })}
                                </span>
                                <StatusBadge status={deal.status} />
                            </div>
                            <RowActions label={`Actions for ${deal.title}`} actions={dealActions(deal)} />
                        </li>
                    ))}
                </ul>
            )}
        </Panel>
    );
}

export function contactActions(contact: Contact, edit?: () => void): MaybeAction[] {
    return [
        { label: 'Open', icon: ExternalLink, href: `/contacts/${contact.id}` },
        edit && { label: 'Edit', icon: Pencil, onSelect: edit },
        contact.email && { label: 'Email', icon: Mail, href: `mailto:${contact.email}`, external: true },
        ...phoneActions(contact.phone, { entity: 'contact', id: contact.id, name: fullName(contact) }),
        contact.email && {
            label: 'Copy email',
            icon: Copy,
            onSelect: () => navigator.clipboard?.writeText(contact.email ?? ''),
        },
        {
            label: 'Delete',
            icon: Trash2,
            destructive: true,
            onSelect: () => router.delete(`/contacts/${contact.id}`, { preserveScroll: true }),
            confirm: {
                title: `Delete ${fullName(contact)}?`,
                description: 'They move to Settings, Deleted, where you can restore them.',
                confirmLabel: 'Delete',
            },
        },
    ];
}

export function ObjectForm({
    type,
    object,
    lookups,
    onDone,
}: {
    type: ObjectType;
    object?: ObjectRecord;
    lookups: Lookups;
    onDone: () => void;
}) {
    const form = useForm({
        object_type_id: type.id,
        name: object?.name ?? '',
        owner_id: object?.owner_id ?? null,
        company_id: object?.company_id ?? null,
        contact_id: object?.contact_id ?? null,
        deal_id: object?.deal_id ?? null,
        notes: object?.notes ?? '',
    });

    return (
        <form
            className="grid gap-3"
            onSubmit={(event) => {
                event.preventDefault();
                const options = { preserveScroll: true, onSuccess: onDone };
                if (object) form.put(`/records/${object.id}`, options);
                else form.post('/records', options);
            }}
        >
            <Field label="Name" error={form.errors.name}>
                <Input
                    value={form.data.name}
                    placeholder={`Which ${type.singular.toLowerCase()}`}
                    onChange={(event) => form.setData('name', event.target.value)}
                />
            </Field>
            <Field label="Owner" error={form.errors.owner_id}>
                <Combobox
                    choices={lookups.members}
                    value={form.data.owner_id}
                    placeholder="You"
                    onChange={(value) => form.setData('owner_id', value)}
                />
            </Field>
            <div className="grid gap-3 sm:grid-cols-2">
                <Field label="Company" error={form.errors.company_id}>
                    <Combobox
                        choices={lookups.companies}
                        value={form.data.company_id}
                        onChange={(value) => form.setData('company_id', value)}
                    />
                </Field>
                <Field label="Contact" error={form.errors.contact_id}>
                    <Combobox
                        choices={lookups.contacts}
                        value={form.data.contact_id}
                        onChange={(value) => form.setData('contact_id', value)}
                    />
                </Field>
            </div>
            <Field label="Notes" error={form.errors.notes}>
                <Textarea
                    rows={4}
                    value={form.data.notes}
                    placeholder="Anything worth knowing"
                    onChange={(event) => form.setData('notes', event.target.value)}
                />
            </Field>
            {form.errors.object_type_id && <p className="text-xs text-destructive">{form.errors.object_type_id}</p>}
            <div className="flex justify-end">
                <Button type="submit" tone="primary" loading={form.processing}>
                    Save
                </Button>
            </div>
        </form>
    );
}

export function ScoreBadge({ score, reasons }: { score: number | null | undefined; reasons?: string | null }) {
    if (score === null || score === undefined) return <span className="text-muted-foreground">-</span>;
    return (
        <span title={reasons ?? undefined}>
            <Badge tone={score >= 60 ? 'success' : score >= 30 ? 'primary' : 'neutral'}>{score}</Badge>
        </span>
    );
}

export function HotToggle({ hot, onChange }: { hot: boolean; onChange: (hot: boolean | null) => void }) {
    return (
        <Button tone={hot ? 'primary' : 'secondary'} onClick={() => onChange(hot ? null : true)} aria-pressed={hot}>
            Score 60 and up
        </Button>
    );
}

export function CloseDialog({
    deal,
    outcome,
    reasons,
    onClose,
    onConfirm,
}: {
    deal: Pick<Deal, 'title' | 'value_minor' | 'currency'> | null;
    outcome: 'won' | 'lost';
    reasons: CloseReason[];
    onClose: () => void;
    onConfirm: (reason: string | null) => void;
}) {
    const [reason, setReason] = useState('');
    const offered = reasons.filter((entry) => entry.outcome === outcome);
    const won = outcome === 'won';

    useEffect(() => setReason(''), [deal, outcome]);

    return (
        <Dialog
            open={deal !== null}
            onClose={onClose}
            title={won ? `Mark ${deal?.title ?? 'deal'} won` : `Mark ${deal?.title ?? 'deal'} lost`}
        >
            <form
                className="space-y-4"
                onSubmit={(event) => {
                    event.preventDefault();
                    onConfirm(reason.trim() || null);
                }}
            >
                {won && deal && (
                    <p className="text-sm text-muted-foreground">
                        It closes as won at {money(deal.value_minor, deal.currency)}. You can reopen it later.
                    </p>
                )}
                {offered.length > 0 && (
                    <div className="flex flex-wrap gap-1.5">
                        {offered.map((entry) => (
                            <button
                                key={entry.id}
                                type="button"
                                onClick={() => setReason(reason === entry.label ? '' : entry.label)}
                                className={cx(
                                    'h-8 rounded-md border px-2.5 text-xs',
                                    reason === entry.label
                                        ? 'border-primary bg-primary/10 text-primary'
                                        : 'hover:bg-accent',
                                )}
                            >
                                {entry.label}
                            </button>
                        ))}
                    </div>
                )}
                <Field
                    label={won ? 'Why it was won' : 'Why it was lost'}
                    hint="Optional, and it feeds the win and loss report."
                >
                    <Input
                        placeholder={
                            won ? 'Pick one above or type your own' : 'Went with a competitor, no budget, timing'
                        }
                        value={reason}
                        onChange={(event) => setReason(event.target.value)}
                    />
                </Field>
                <div className="flex justify-end gap-2">
                    <Button tone="ghost" icon={<X />} onClick={onClose}>
                        Cancel
                    </Button>
                    <Button type="submit" tone={won ? 'primary' : 'danger'} icon={won ? <Trophy /> : <ThumbsDown />}>
                        {won ? 'Mark won' : 'Mark lost'}
                    </Button>
                </div>
            </form>
        </Dialog>
    );
}

export function RetroPanel({ retro, outcome }: { retro: Extras['retro']; outcome: string }) {
    if (!retro) return null;
    let review: { summary: string; factors: string[]; lesson: string };
    try {
        review = JSON.parse(retro.content);
    } catch {
        return null;
    }

    return (
        <Panel
            title={outcome === 'won' ? 'Why it was won' : 'Why it was lost'}
            note={`Reviewed by the assistant ${ago(retro.created_at)}`}
        >
            <div className="space-y-3 text-sm">
                <p>{review.summary}</p>
                {review.factors.length > 0 && (
                    <div className="flex flex-wrap gap-1.5">
                        {review.factors.map((factor) => (
                            <Badge key={factor}>{factor}</Badge>
                        ))}
                    </div>
                )}
                {review.lesson && (
                    <p className="text-muted-foreground">
                        <span className="font-medium text-foreground">Next time: </span>
                        {review.lesson}
                    </p>
                )}
            </div>
        </Panel>
    );
}
