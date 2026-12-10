import { Head, Link, router } from '@inertiajs/react';
import { useMemo, useState } from 'react';
import { SmsLengthHint } from '@/components/messages';
import { TagChips } from '@/components/records';
import {
    Badge,
    Button,
    ButtonLink,
    ConfirmButton,
    Field,
    Input,
    PageHeader,
    Panel,
    Segmented,
    Select,
    Textarea,
} from '@/components/ui';
import { dateTime } from '@/lib/format';
import { confirmFirst, postJSON } from '@/lib/http';
import { useTenant } from '@/layouts';
import type { Tag } from '@/types';

interface Company {
    id: string;
    name: string;
    website?: string | null;
    phone?: string | null;
    website_status?: string | null;
    outreach_opted_out_at?: string | null;
}

interface Entry {
    id: string;
    company: Company;
    draft: string;
    channel: 'sms' | 'whatsapp';
    due_at: string;
    sent_at: string | null;
    followed_up_at: string | null;
    needs_site_problem: boolean;
    segment: string | null;
}

interface Place {
    id: string;
    name: string;
    address: string;
    phone: string;
    website: string;
    rating: number;
    review_count: number;
    map_url: string;
    existing: boolean;
}

interface Settings {
    monthly_limit: number | null;
    follow_up_days: number;
    close_days: number;
    lose_deals: boolean;
    needs_consent: boolean;
    opt_out_words: string;
}

interface ImportChoice {
    id: string;
    file_name: string;
    created_at: string;
    tasks: number;
}

interface Discovery {
    id: string;
    search_id: string | null;
    source_url: string;
    name: string;
    category: string | null;
    website: string | null;
    website_status: string | null;
    phone: string | null;
    city: string | null;
    created_at: string;
}

type SiteFilter = 'any' | 'missing' | 'broken' | 'missing_or_broken';

interface SavedSearch {
    id: string;
    owner_id: string;
    town: string;
    keyword: string;
    every_days: number;
    site_filter: SiteFilter;
    auto_add: boolean;
    auto_queue: boolean;
    channel: 'sms' | 'whatsapp';
    next_run_at: string;
    last_run_at: string | null;
    last_found: number;
    last_error: string | null;
}

interface Archive {
    url: string;
    timestamp: string;
    emails: string[];
    phones: string[];
}

interface Stage {
    id: string;
    label: string;
}

const siteFilterLabels: Record<SiteFilter, string> = {
    any: 'Any website',
    missing: 'No website',
    broken: 'Website has a problem',
    missing_or_broken: 'No website or a problem',
};

const skipLabels: Record<string, string> = {
    company_removed: 'company removed',
    opted_out: 'opted out',
    no_phone: 'no phone number',
    invalid_phone: 'not an international number',
    no_message: 'no message in the task',
};

const siteLabels: Record<string, string> = {
    working: 'Working',
    no_dns: 'Domain did not resolve',
    certificate: 'Certificate error',
    unreachable: 'Unreachable',
    redirect: 'Redirects',
    http_error: 'Page error',
    parked: 'Parked domain',
};

function useOperation() {
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    async function run(work: () => Promise<void>) {
        setBusy(true);
        setError('');
        try {
            await work();
        } catch (failure) {
            setError(failure instanceof Error ? failure.message : 'Something went wrong.');
        } finally {
            setBusy(false);
        }
    }
    return { busy, error, run };
}

export default function Outreach({
    ready,
    waiting,
    company_tags = {},
    company,
    stages,
    imports,
    discoveries,
    searches,
    settings,
    places_configured,
    places_used,
}: {
    ready: Entry[];
    waiting: Entry[];
    company_tags?: Record<string, Tag[]>;
    company: Company;
    stages: Stage[];
    imports: ImportChoice[];
    discoveries: Discovery[];
    searches: SavedSearch[];
    settings: Settings;
    places_configured: boolean;
    places_used: number;
}) {
    const tenant = useTenant();
    const manage = tenant.role !== 'member';
    const [tab, setTab] = useState<'queue' | 'discover' | 'settings'>('queue');
    const [selectedCategory, setSelectedCategory] = useState<string>('all');
    const [searchQuery, setSearchQuery] = useState('');

    const categoryOptions = useMemo(() => {
        const counts = new Map<string, { value: string; label: string; count: number }>();
        for (const entry of [...ready, ...waiting]) {
            const seenForEntry = new Set<string>();
            for (const tag of company_tags[entry.company.id] ?? []) {
                const key = `tag:${tag.id}`;
                if (seenForEntry.has(key)) continue;
                seenForEntry.add(key);
                const prev = counts.get(key);
                counts.set(key, { value: key, label: tag.name, count: (prev?.count ?? 0) + 1 });
            }
            if (entry.segment) {
                const key = `segment:${entry.segment}`;
                if (!seenForEntry.has(key)) {
                    seenForEntry.add(key);
                    const prev = counts.get(key);
                    counts.set(key, { value: key, label: entry.segment, count: (prev?.count ?? 0) + 1 });
                }
            }
        }
        return Array.from(counts.values()).sort((a, b) => b.count - a.count || a.label.localeCompare(b.label));
    }, [ready, waiting, company_tags]);

    const matchesFilter = (entry: Entry) => {
        if (selectedCategory !== 'all') {
            if (selectedCategory.startsWith('tag:')) {
                const tagId = selectedCategory.slice(4);
                const tags = company_tags[entry.company.id] ?? [];
                if (!tags.some((t) => t.id === tagId)) return false;
            } else if (selectedCategory.startsWith('segment:')) {
                if (entry.segment !== selectedCategory.slice(8)) return false;
            }
        }
        const q = searchQuery.trim().toLowerCase();
        if (q) {
            const tags = (company_tags[entry.company.id] ?? []).map((t) => t.name).join(' ');
            const haystack = `${entry.company.name} ${entry.segment ?? ''} ${tags} ${entry.draft}`.toLowerCase();
            if (!haystack.includes(q)) return false;
        }
        return true;
    };

    const filteredReady = ready.filter(matchesFilter);
    const filteredWaiting = waiting.filter(matchesFilter);
    const totalCount = ready.length + waiting.length;
    const isFiltered = selectedCategory !== 'all' || searchQuery.trim() !== '';

    const tabs: Array<{ value: 'queue' | 'discover' | 'settings'; label: string }> = [
        { value: 'queue', label: `Queue (${totalCount})` },
        { value: 'discover', label: `Discover (${discoveries.length})` },
        ...(manage ? [{ value: 'settings' as const, label: 'Settings' }] : []),
    ];

    return (
        <>
            <Head title="Outreach" />
            <PageHeader
                eyebrow={tenant.name}
                title="Outreach"
                actions={<ButtonLink href="/companies">Companies</ButtonLink>}
                controls={<Segmented value={tab} onChange={setTab} options={tabs} />}
            />
            {tab === 'queue' && (
                <div className="mx-auto max-w-5xl space-y-4 p-4 sm:p-6">
                    {company.id && <QueueCompany key={company.id} company={company} stages={stages} />}
                    {imports.length > 0 && <ImportedOpeners imports={imports} stages={stages} />}
                    {totalCount > 0 && (
                        <div className="space-y-2 rounded-lg border bg-card p-3">
                            <div className="flex flex-wrap items-center gap-2">
                                <Input
                                    value={searchQuery}
                                    onChange={(event) => setSearchQuery(event.target.value)}
                                    placeholder="Filter queue by company, category, or message..."
                                    className="max-w-xs"
                                />
                                {isFiltered && (
                                    <Button
                                        size="sm"
                                        tone="ghost"
                                        onClick={() => {
                                            setSelectedCategory('all');
                                            setSearchQuery('');
                                        }}
                                    >
                                        Clear filter
                                    </Button>
                                )}
                            </div>
                            {categoryOptions.length > 0 && (
                                <div className="flex flex-wrap items-center gap-1.5">
                                    <Button
                                        size="sm"
                                        tone={selectedCategory === 'all' ? 'primary' : 'secondary'}
                                        onClick={() => setSelectedCategory('all')}
                                    >
                                        All ({totalCount})
                                    </Button>
                                    {categoryOptions.map((option) => (
                                        <Button
                                            key={option.value}
                                            size="sm"
                                            tone={selectedCategory === option.value ? 'primary' : 'secondary'}
                                            onClick={() => setSelectedCategory(option.value)}
                                        >
                                            {option.label} ({option.count})
                                        </Button>
                                    ))}
                                </div>
                            )}
                        </div>
                    )}
                    <Panel
                        title="Due now"
                        note={`${filteredReady.length} ${filteredReady.length === 1 ? 'message' : 'messages'}`}
                    >
                        <div className="divide-y">
                            {filteredReady.map((entry) => (
                                <OutreachEntry
                                    key={entry.id}
                                    entry={entry}
                                    tags={company_tags[entry.company.id] ?? []}
                                    due
                                />
                            ))}
                        </div>
                        {filteredReady.length === 0 && (
                            <p className="text-sm text-muted-foreground">
                                {isFiltered
                                    ? 'No due messages match this category filter.'
                                    : 'No outreach due. Open a company to add it to your queue.'}
                            </p>
                        )}
                    </Panel>
                    {filteredWaiting.length > 0 && (
                        <Panel title="Upcoming and awaiting replies" note={`${filteredWaiting.length}`}>
                            <div className="divide-y">
                                {filteredWaiting.map((entry) => (
                                    <OutreachEntry
                                        key={entry.id}
                                        entry={entry}
                                        tags={company_tags[entry.company.id] ?? []}
                                        due={false}
                                    />
                                ))}
                            </div>
                        </Panel>
                    )}
                </div>
            )}
            {tab === 'discover' && (
                <div className="grid gap-4 p-4 sm:p-6 xl:grid-cols-[minmax(0,1fr)_minmax(0,26rem)]">
                    <div className="min-w-0 space-y-4">
                        <Discovered discoveries={discoveries} searches={searches} />
                    </div>
                    <div className="min-w-0 space-y-4">
                        <DirectorySearch />
                        <SavedSearches searches={searches} />
                        <FindCompanies
                            configured={places_configured}
                            limit={settings.monthly_limit}
                            used={places_used}
                        />
                    </div>
                </div>
            )}
            {tab === 'settings' && manage && (
                <div className="mx-auto max-w-3xl space-y-4 p-4 sm:p-6">
                    <OutreachSettings settings={settings} />
                </div>
            )}
        </>
    );
}

function Toggle({
    checked,
    onChange,
    children,
}: {
    checked: boolean;
    onChange: (value: boolean) => void;
    children: string;
}) {
    return (
        <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={checked} onChange={(event) => onChange(event.target.checked)} />
            {children}
        </label>
    );
}

function ErrorLine({ error }: { error: string }) {
    return error ? (
        <p role="alert" className="text-sm text-destructive">
            {error}
        </p>
    ) : null;
}

function OutreachSettings({ settings }: { settings: Settings }) {
    const [draft, setDraft] = useState({
        ...settings,
        monthly_limit: settings.monthly_limit?.toString() ?? '',
    });
    const op = useOperation();
    return (
        <Panel title="Outreach settings">
            <form
                className="grid gap-3"
                onSubmit={(event) => {
                    event.preventDefault();
                    void op.run(async () => {
                        await postJSON(
                            '/outreach/settings',
                            {
                                ...draft,
                                monthly_limit: draft.monthly_limit.trim() === '' ? null : Number(draft.monthly_limit),
                            },
                            'PUT',
                        );
                        router.reload({ only: ['settings'] });
                    });
                }}
            >
                <div className="grid grid-cols-2 gap-3">
                    <Field label="Follow up after (days)">
                        <Input
                            type="number"
                            min={1}
                            max={365}
                            value={draft.follow_up_days}
                            placeholder="3"
                            onChange={(event) =>
                                setDraft({
                                    ...draft,
                                    follow_up_days: Number(event.target.value),
                                })
                            }
                        />
                    </Field>
                    <Field label="Close after (days)">
                        <Input
                            type="number"
                            min={1}
                            max={3650}
                            value={draft.close_days}
                            placeholder="7"
                            onChange={(event) => setDraft({ ...draft, close_days: Number(event.target.value) })}
                        />
                    </Field>
                </div>
                <Toggle checked={draft.lose_deals} onChange={(value) => setDraft({ ...draft, lose_deals: value })}>
                    Mark the deal lost when outreach closes without a reply
                </Toggle>
                <Toggle
                    checked={draft.needs_consent}
                    onChange={(value) => setDraft({ ...draft, needs_consent: value })}
                >
                    Require recorded consent before sending
                </Toggle>
                <Field
                    label="Opt-out replies"
                    hint="One per line. A reply matching one of these stops outreach to the company."
                >
                    <Textarea
                        rows={4}
                        value={draft.opt_out_words}
                        placeholder="stop"
                        onChange={(event) => setDraft({ ...draft, opt_out_words: event.target.value })}
                    />
                </Field>
                <Field
                    label="Google Places monthly request cap"
                    hint={`${placesCapHint(settings)} Leave blank for no cap. Requests may incur charges.`}
                >
                    <Input
                        type="number"
                        min={0}
                        value={draft.monthly_limit}
                        placeholder="No cap"
                        onChange={(event) => setDraft({ ...draft, monthly_limit: event.target.value })}
                    />
                </Field>
                <div>
                    <Button type="submit" tone="primary" loading={op.busy}>
                        Save
                    </Button>
                </div>
                <ErrorLine error={op.error} />
            </form>
        </Panel>
    );
}

function placesCapHint(settings: Settings) {
    return settings.monthly_limit === null ? 'No cap set.' : `Capped at ${settings.monthly_limit} a month.`;
}

function DirectorySearch() {
    const [town, setTown] = useState('');
    const [keyword, setKeyword] = useState('');
    const [found, setFound] = useState<number | null>(null);
    const op = useOperation();
    return (
        <Panel title="Search the public directory" note="OpenStreetMap">
            <form
                className="grid gap-3"
                onSubmit={(event) => {
                    event.preventDefault();
                    void op.run(async () => {
                        setFound(
                            (
                                await postJSON<{ found: number }>('/outreach/directory', {
                                    town,
                                    keyword,
                                })
                            ).found,
                        );
                        router.reload({ only: ['discoveries'] });
                    });
                }}
            >
                <div className="grid grid-cols-2 gap-3">
                    <Field label="Town">
                        <Input value={town} placeholder="Nakuru" onChange={(event) => setTown(event.target.value)} />
                    </Field>
                    <Field label="Business or category">
                        <Input
                            value={keyword}
                            placeholder="hardware"
                            onChange={(event) => setKeyword(event.target.value)}
                        />
                    </Field>
                </div>
                <div className="flex items-center gap-3">
                    <Button type="submit" loading={op.busy} disabled={!town.trim() || !keyword.trim()}>
                        Search
                    </Button>
                    {found !== null && (
                        <span className="text-sm text-muted-foreground">
                            {found === 0 ? 'No new businesses.' : `${found} new in Discovered.`}
                        </span>
                    )}
                </div>
                <ErrorLine error={op.error} />
            </form>
        </Panel>
    );
}

const emptySearch = {
    town: '',
    keyword: '',
    every_days: 7,
    site_filter: 'any' as SiteFilter,
    auto_add: false,
    auto_queue: false,
    channel: 'whatsapp' as 'sms' | 'whatsapp',
};

function SavedSearches({ searches }: { searches: SavedSearch[] }) {
    const [editing, setEditing] = useState<string | null>(null);
    return (
        <Panel title="Scheduled searches" note={`${searches.length}`}>
            <div className="divide-y">
                {searches.map((search) =>
                    editing === search.id ? (
                        <SearchForm key={search.id} search={search} done={() => setEditing(null)} />
                    ) : (
                        <SearchRow key={search.id} search={search} edit={() => setEditing(search.id)} />
                    ),
                )}
            </div>
            <div className={searches.length > 0 ? 'mt-3 border-t pt-3' : ''}>
                {editing === 'new' ? (
                    <SearchForm done={() => setEditing(null)} />
                ) : (
                    <Button size="sm" onClick={() => setEditing('new')}>
                        Schedule a search
                    </Button>
                )}
            </div>
        </Panel>
    );
}

function SearchRow({ search, edit }: { search: SavedSearch; edit: () => void }) {
    const op = useOperation();
    const root = `/outreach/searches/${search.id}`;
    return (
        <div className="space-y-1 py-3 text-sm first:pt-0">
            <div className="flex flex-wrap items-center gap-2">
                <span className="font-medium">
                    {search.keyword} in {search.town}
                </span>
                <Badge>Every {search.every_days === 1 ? 'day' : `${search.every_days} days`}</Badge>
                {search.site_filter !== 'any' && <Badge>{siteFilterLabels[search.site_filter]}</Badge>}
                {search.auto_add && <Badge>{search.auto_queue ? 'Adds and drafts' : 'Adds companies'}</Badge>}
            </div>
            <p className="text-xs text-muted-foreground">
                {search.last_run_at
                    ? `Last run ${dateTime(search.last_run_at)}, ${search.last_found} new. Next ${dateTime(search.next_run_at)}.`
                    : 'Runs shortly.'}
            </p>
            {search.last_error && <p className="text-xs text-destructive">{search.last_error}</p>}
            <div className="flex flex-wrap gap-1">
                <Button
                    size="sm"
                    tone="ghost"
                    disabled={op.busy}
                    onClick={() =>
                        void op.run(async () => {
                            await postJSON(`${root}/run`);
                        })
                    }
                >
                    Run now
                </Button>
                <Button size="sm" tone="ghost" onClick={edit}>
                    Edit
                </Button>
                <ConfirmButton
                    confirmLabel="Delete"
                    description="Companies it already found stay in Discovered."
                    onConfirm={() =>
                        void op.run(async () => {
                            await postJSON(root, {}, 'DELETE');
                            router.reload({ only: ['searches'] });
                        })
                    }
                >
                    Delete
                </ConfirmButton>
            </div>
            <ErrorLine error={op.error} />
        </div>
    );
}

function SearchForm({ search, done }: { search?: SavedSearch; done: () => void }) {
    const [draft, setDraft] = useState(search ? { ...emptySearch, ...search } : emptySearch);
    const op = useOperation();
    return (
        <form
            className="grid gap-3 py-3"
            onSubmit={(event) => {
                event.preventDefault();
                void op.run(async () => {
                    await postJSON(
                        search ? `/outreach/searches/${search.id}` : '/outreach/searches',
                        draft,
                        search ? 'PUT' : 'POST',
                    );
                    router.reload({ only: ['searches', 'discoveries'] });
                    done();
                });
            }}
        >
            <div className="grid grid-cols-2 gap-3">
                <Field label="Town">
                    <Input
                        value={draft.town}
                        placeholder="Nakuru"
                        onChange={(event) => setDraft({ ...draft, town: event.target.value })}
                    />
                </Field>
                <Field label="Business or category">
                    <Input
                        value={draft.keyword}
                        placeholder="hardware"
                        onChange={(event) => setDraft({ ...draft, keyword: event.target.value })}
                    />
                </Field>
                <Field label="Every (days)">
                    <Input
                        type="number"
                        min={1}
                        max={365}
                        value={draft.every_days}
                        placeholder="7"
                        onChange={(event) => setDraft({ ...draft, every_days: Number(event.target.value) })}
                    />
                </Field>
                <Field label="Keep">
                    <Select
                        value={draft.site_filter}
                        onChange={(event) =>
                            setDraft({
                                ...draft,
                                site_filter: event.target.value as SiteFilter,
                            })
                        }
                    >
                        {(Object.keys(siteFilterLabels) as SiteFilter[]).map((filter) => (
                            <option key={filter} value={filter}>
                                {siteFilterLabels[filter]}
                            </option>
                        ))}
                    </Select>
                </Field>
            </div>
            <Toggle checked={draft.auto_add} onChange={(value) => setDraft({ ...draft, auto_add: value })}>
                Add new companies to the CRM automatically
            </Toggle>
            {draft.auto_add && (
                <div className="grid grid-cols-[1fr_8rem] items-end gap-3">
                    <Toggle checked={draft.auto_queue} onChange={(value) => setDraft({ ...draft, auto_queue: value })}>
                        Draft an opener and queue it for review
                    </Toggle>
                    <Field label="Channel">
                        <Select
                            value={draft.channel}
                            disabled={!draft.auto_queue}
                            onChange={(event) =>
                                setDraft({
                                    ...draft,
                                    channel: event.target.value as 'sms' | 'whatsapp',
                                })
                            }
                        >
                            <option value="whatsapp">WhatsApp</option>
                            <option value="sms">SMS</option>
                        </Select>
                    </Field>
                </div>
            )}
            <div className="flex gap-2">
                <Button
                    type="submit"
                    tone="primary"
                    size="sm"
                    loading={op.busy}
                    disabled={!draft.town.trim() || !draft.keyword.trim()}
                >
                    {search ? 'Save' : 'Schedule'}
                </Button>
                <Button size="sm" tone="ghost" onClick={done}>
                    Cancel
                </Button>
            </div>
            <ErrorLine error={op.error} />
        </form>
    );
}

function Discovered({ discoveries, searches }: { discoveries: Discovery[]; searches: SavedSearch[] }) {
    if (discoveries.length === 0) {
        return null;
    }
    const origin = new Map(searches.map((search) => [search.id, `${search.keyword} in ${search.town}`]));
    return (
        <Panel title="Discovered" note={`${discoveries.length} to review`}>
            <div className="divide-y">
                {discoveries.map((found) => (
                    <DiscoveredRow
                        key={found.id}
                        found={found}
                        origin={found.search_id ? origin.get(found.search_id) : undefined}
                    />
                ))}
            </div>
        </Panel>
    );
}

function DiscoveredRow({ found, origin }: { found: Discovery; origin?: string }) {
    const op = useOperation();
    const root = `/outreach/discoveries/${found.id}`;
    const accept = (thenQueue: boolean) =>
        void op.run(async () => {
            const company = await postJSON<{ id: string }>(`${root}/accept`, {});
            if (thenQueue) {
                router.visit(`/outreach?company=${company.id}`);
            } else {
                router.reload({ only: ['discoveries'] });
            }
        });
    return (
        <div className="flex flex-wrap items-start justify-between gap-3 py-3 text-sm first:pt-0 last:pb-0">
            <div className="min-w-0 space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                    <a
                        className="font-medium text-primary underline"
                        href={found.source_url}
                        target="_blank"
                        rel="noreferrer"
                    >
                        {found.name}
                    </a>
                    {found.category && <Badge>{found.category}</Badge>}
                    {!found.website && <Badge tone="warning">No website</Badge>}
                    {found.website_status && found.website_status !== 'working' && (
                        <Badge tone="warning">{siteLabels[found.website_status] ?? found.website_status}</Badge>
                    )}
                </div>
                <p className="font-mono text-xs text-muted-foreground">
                    {[found.city, found.phone, found.website].filter(Boolean).join(' - ')}
                </p>
                {origin && <p className="text-xs text-muted-foreground">From {origin}</p>}
                <ErrorLine error={op.error} />
            </div>
            <div className="flex shrink-0 flex-wrap gap-1">
                <Button size="sm" disabled={op.busy} onClick={() => accept(false)}>
                    Add
                </Button>
                <Button size="sm" tone="primary" disabled={op.busy || !found.phone} onClick={() => accept(true)}>
                    Add and write
                </Button>
                <Button
                    size="sm"
                    tone="ghost"
                    disabled={op.busy}
                    onClick={() =>
                        void op.run(async () => {
                            await postJSON(root, {}, 'DELETE');
                            router.reload({ only: ['discoveries'] });
                        })
                    }
                >
                    Dismiss
                </Button>
            </div>
        </div>
    );
}

function StageFields({
    stages,
    first,
    reply,
    setFirst,
    setReply,
}: {
    stages: Stage[];
    first: string;
    reply: string;
    setFirst: (value: string) => void;
    setReply: (value: string) => void;
}) {
    return (
        <div className="grid gap-3 sm:grid-cols-2">
            <Field label="First outreach stage">
                <Select value={first} onChange={(event) => setFirst(event.target.value)}>
                    <option value="">Keep existing deals</option>
                    {stages.map((stage) => (
                        <option key={stage.id} value={stage.id}>
                            {stage.label}
                        </option>
                    ))}
                </Select>
            </Field>
            <Field label="Reply stage">
                <Select value={reply} onChange={(event) => setReply(event.target.value)}>
                    <option value="">Leave deal stage as is</option>
                    {stages.map((stage) => (
                        <option key={stage.id} value={stage.id}>
                            {stage.label}
                        </option>
                    ))}
                </Select>
            </Field>
        </div>
    );
}

function ImportedOpeners({ imports, stages }: { imports: ImportChoice[]; stages: Stage[] }) {
    const op = useOperation();
    const [choice, setChoice] = useState(imports[0]?.id ?? '');
    const [channel, setChannel] = useState<'whatsapp' | 'sms'>('whatsapp');
    const [siteProblem, setSiteProblem] = useState(false);
    const [first, setFirst] = useState('');
    const [reply, setReply] = useState('');
    const [result, setResult] = useState('');
    const selected = imports.find((item) => item.id === choice);
    const adopt = () =>
        void op.run(async () => {
            const outcome = await postJSON<{
                added: number;
                skipped: Record<string, number>;
            }>('/outreach/imported', {
                import_id: choice,
                channel,
                needs_site_problem: siteProblem,
                first_stage_id: first || null,
                reply_stage_id: reply || null,
            });
            const skipped = Object.entries(outcome.skipped).map(
                ([reason, count]) => `${count} ${skipLabels[reason] ?? reason}`,
            );
            setResult(`Added ${outcome.added}.${skipped.length ? ` Skipped ${skipped.join(', ')}.` : ''}`);
            router.reload();
        });
    return (
        <Panel title="Imported tasks" note="Queue an import's open tasks as outreach, keeping their due dates">
            <div className="grid gap-3">
                <div className="grid gap-3 sm:grid-cols-2">
                    <Field label="Import">
                        <Select value={choice} onChange={(event) => setChoice(event.target.value)}>
                            {imports.map((item) => (
                                <option key={item.id} value={item.id}>
                                    {`${item.file_name} - ${item.tasks} open ${item.tasks === 1 ? 'task' : 'tasks'}`}
                                </option>
                            ))}
                        </Select>
                    </Field>
                    <Field label="Channel">
                        <Select
                            value={channel}
                            onChange={(event) => setChannel(event.target.value as 'whatsapp' | 'sms')}
                        >
                            <option value="whatsapp">WhatsApp</option>
                            <option value="sms">SMS</option>
                        </Select>
                    </Field>
                </div>
                <StageFields {...{ stages, first, reply, setFirst, setReply }} />
                <Toggle checked={siteProblem} onChange={setSiteProblem}>
                    Only reach out while the company website has a problem
                </Toggle>
                <div className="flex flex-wrap items-center gap-3">
                    <Button
                        tone="primary"
                        loading={op.busy}
                        disabled={!selected}
                        onClick={() =>
                            confirmFirst(
                                {
                                    title: `Queue ${selected?.tasks ?? 0} ${selected?.tasks === 1 ? 'task' : 'tasks'}?`,
                                    description: `Each task's message from ${selected?.file_name ?? 'the import'} joins your outreach queue on its due date.`,
                                    confirmLabel: 'Queue',
                                },
                                adopt,
                            )
                        }
                    >
                        Queue tasks
                    </Button>
                    {result && <span className="text-sm text-muted-foreground">{result}</span>}
                </div>
                <ErrorLine error={op.error} />
            </div>
        </Panel>
    );
}

function QueueCompany({ company, stages }: { company: Company; stages: Stage[] }) {
    const [draft, setDraft] = useState('');
    const [channel, setChannel] = useState('whatsapp');
    const [segment, setSegment] = useState('');
    const [first, setFirst] = useState('');
    const [reply, setReply] = useState('');
    const [probe, setProbe] = useState(company.website_status ?? '');
    const [archive, setArchive] = useState<Archive | null>(null);
    const [siteProblem, setSiteProblem] = useState(false);
    const op = useOperation();
    const root = `/companies/${company.id}`;
    return (
        <Panel title={company.name} note="Add to outreach queue">
            {company.outreach_opted_out_at ? (
                <Badge tone="destructive">Opted out</Badge>
            ) : (
                <div className="grid gap-3">
                    <div className="flex flex-wrap items-center gap-2">
                        <Button
                            size="sm"
                            disabled={!company.website || op.busy}
                            onClick={() =>
                                op.run(async () => {
                                    setProbe((await postJSON<{ status: string }>(`${root}/website-check`)).status);
                                })
                            }
                        >
                            Check website
                        </Button>
                        <Button
                            size="sm"
                            disabled={!company.website || op.busy}
                            onClick={() =>
                                op.run(async () => {
                                    setArchive(await postJSON<Archive>(`${root}/website-archive`));
                                })
                            }
                        >
                            Find archived contacts
                        </Button>
                        {probe && <Badge>{siteLabels[probe] ?? probe}</Badge>}
                    </div>
                    {archive && (
                        <div className="space-y-1 text-sm">
                            <a className="text-primary underline" href={archive.url} target="_blank" rel="noreferrer">
                                Archived source
                            </a>
                            {archive.emails.length === 0 && archive.phones.length === 0 && (
                                <p>No public contact details found.</p>
                            )}
                            {(['email', 'phone'] as const).map((field) =>
                                (field === 'email' ? archive.emails : archive.phones).map((value) => (
                                    <div className="flex items-center justify-between gap-2" key={value}>
                                        <span className="break-all">{value}</span>
                                        <Button
                                            size="sm"
                                            disabled={op.busy}
                                            onClick={() =>
                                                op.run(async () => {
                                                    await postJSON(`${root}/website-archive/contact`, {
                                                        field,
                                                        value,
                                                    });
                                                    router.reload({ only: ['company'] });
                                                })
                                            }
                                        >
                                            Save {field}
                                        </Button>
                                    </div>
                                )),
                            )}
                        </div>
                    )}
                    <StageFields {...{ stages, first, reply, setFirst, setReply }} />
                    <div className="grid gap-3 sm:grid-cols-2">
                        <Field label="Channel">
                            <Select value={channel} onChange={(event) => setChannel(event.target.value)}>
                                <option value="whatsapp">WhatsApp</option>
                                <option value="sms">SMS</option>
                            </Select>
                        </Field>
                        <Field label="Segment">
                            <Input
                                placeholder="Optional"
                                value={segment}
                                maxLength={64}
                                onChange={(event) => setSegment(event.target.value)}
                            />
                        </Field>
                    </div>
                    <label className="flex items-center gap-2 text-sm">
                        <input
                            type="checkbox"
                            checked={siteProblem}
                            onChange={(event) => setSiteProblem(event.target.checked)}
                        />
                        Only reach out while the website has a problem
                    </label>
                    <Field label="Message draft">
                        <Textarea
                            placeholder="Write a message"
                            rows={4}
                            value={draft}
                            maxLength={4000}
                            onChange={(event) => setDraft(event.target.value)}
                        />
                        {channel === 'sms' && <SmsLengthHint text={draft} />}
                    </Field>
                    <div className="flex flex-wrap gap-2">
                        <Button
                            disabled={op.busy}
                            onClick={() =>
                                op.run(async () => {
                                    setDraft((await postJSON<{ body: string }>(`${root}/outreach-draft`)).body);
                                })
                            }
                        >
                            Draft with assistant
                        </Button>
                        <Button
                            tone="primary"
                            disabled={op.busy || !draft.trim() || !company.phone}
                            onClick={() =>
                                op.run(async () => {
                                    await postJSON('/outreach', {
                                        company_id: company.id,
                                        channel,
                                        draft,
                                        segment: segment.trim() || null,
                                        first_stage_id: first || null,
                                        reply_stage_id: reply || null,
                                        needs_site_problem: siteProblem,
                                    });
                                    router.visit('/outreach');
                                })
                            }
                        >
                            Add to queue
                        </Button>
                        {!company.phone && (
                            <Link className="self-center text-sm text-primary underline" href={root}>
                                Add a phone number
                            </Link>
                        )}
                    </div>
                    {op.error && (
                        <p role="alert" className="text-sm text-destructive">
                            {op.error}
                        </p>
                    )}
                </div>
            )}
        </Panel>
    );
}

function OutreachEntry({ entry, tags, due }: { entry: Entry; tags: Tag[]; due: boolean }) {
    const [draft, setDraft] = useState(
        entry.sent_at
            ? `Hi, I'm following up on my last message. If you'd rather not hear from us, please reply STOP.`
            : entry.draft,
    );
    const [reply, setReply] = useState('');
    const [optOut, setOptOut] = useState(false);
    const [preparedPhone, setPreparedPhone] = useState('');
    const opened = preparedPhone !== '';
    const op = useOperation();
    const root = `/outreach/${entry.id}`;
    const phone = preparedPhone || entry.company.phone || '';
    const outboundLink =
        entry.channel === 'whatsapp'
            ? `https://wa.me/${phone.replace(/^\+/, '')}?text=${encodeURIComponent(draft)}`
            : `sms:${phone}?body=${encodeURIComponent(draft)}`;
    async function prepare() {
        setPreparedPhone((await postJSON<{ phone: string }>(`${root}/prepare`)).phone);
    }
    return (
        <article className="space-y-3 py-4 first:pt-0 last:pb-0">
            <div className="flex flex-wrap items-center gap-2">
                <Link href={`/companies/${entry.company.id}`} className="font-medium hover:underline">
                    {entry.company.name}
                </Link>
                <Badge>{entry.sent_at ? 'Follow-up' : 'First message'}</Badge>
                {entry.segment && <Badge>{entry.segment}</Badge>}
                {tags.length > 0 && <TagChips tags={tags} />}
                {!due && (
                    <span className="text-xs text-muted-foreground">
                        {entry.followed_up_at ? 'Awaiting reply' : dateTime(entry.due_at)}
                    </span>
                )}
            </div>
            {due && (
                <>
                    <Field label="Message">
                        <Textarea
                            placeholder="Write a message"
                            rows={3}
                            value={draft}
                            onChange={(event) => {
                                setDraft(event.target.value);
                                setPreparedPhone('');
                            }}
                        />
                    </Field>
                    <div className="flex flex-wrap items-center gap-2">
                        {opened ? (
                            <a
                                className="inline-flex h-11 items-center justify-center rounded-md border border-input bg-card px-3.5 text-sm font-medium text-foreground transition-colors hover:bg-accent sm:h-10"
                                href={outboundLink}
                                target="_blank"
                                rel="noreferrer"
                            >
                                Open {entry.channel === 'whatsapp' ? 'WhatsApp' : 'SMS'}
                            </a>
                        ) : (
                            <Button disabled={!draft.trim() || !phone || op.busy} onClick={() => op.run(prepare)}>
                                Prepare to send
                            </Button>
                        )}
                        <Button
                            tone="primary"
                            disabled={!opened || op.busy}
                            onClick={() =>
                                op.run(async () => {
                                    await postJSON(`${root}/sent`, {
                                        body: draft,
                                        follow_up: !!entry.sent_at,
                                    });
                                    router.reload();
                                })
                            }
                        >
                            Mark sent
                        </Button>
                    </div>
                </>
            )}
            {entry.sent_at && (
                <details>
                    <summary className="cursor-pointer text-sm font-medium">Log a reply</summary>
                    <div className="mt-2 grid gap-2">
                        <Textarea
                            value={reply}
                            onChange={(event) => setReply(event.target.value)}
                            placeholder="Paste the reply"
                        />
                        <label className="flex items-center gap-2 text-sm">
                            <input
                                type="checkbox"
                                checked={optOut}
                                onChange={(event) => setOptOut(event.target.checked)}
                            />
                            They asked to stop
                        </label>
                        <Button
                            disabled={!reply.trim() || op.busy}
                            onClick={() =>
                                op.run(async () => {
                                    await postJSON(`${root}/reply`, {
                                        body: reply,
                                        opted_out: optOut,
                                    });
                                    router.reload();
                                })
                            }
                        >
                            Save reply
                        </Button>
                    </div>
                </details>
            )}
            <Button
                size="sm"
                tone="ghost"
                disabled={op.busy}
                onClick={() =>
                    confirmFirst(
                        {
                            title: `Cancel outreach to ${entry.company.name}?`,
                            description: 'This removes the company from your outreach queue.',
                            confirmLabel: 'Cancel outreach',
                            destructive: true,
                        },
                        () =>
                            op.run(async () => {
                                await postJSON(root, {}, 'DELETE');
                                router.reload();
                            }),
                    )
                }
            >
                Cancel outreach
            </Button>
            {op.error && (
                <p role="alert" className="text-sm text-destructive">
                    {op.error}
                </p>
            )}
        </article>
    );
}

function FindCompanies({ configured, limit, used }: { configured: boolean; limit: number | null; used: number }) {
    const [query, setQuery] = useState('');
    const [places, setPlaces] = useState<Place[] | null>(null);
    const [next, setNext] = useState('');
    const op = useOperation();
    const load = (page: string) =>
        void op.run(async () => {
            const result = await postJSON<{
                results: Place[];
                next_page_token: string;
            }>('/outreach/places', { query, page });
            setPlaces((current) => (page && current ? [...current, ...result.results] : result.results));
            setNext(result.next_page_token);
            router.reload({ only: ['places_used'] });
        });
    return (
        <Panel
            title="Find companies"
            note={limit === null ? `${used} requests this month` : `${used} of ${limit} this month`}
        >
            <div className="grid gap-3">
                {!configured && <p className="text-sm text-muted-foreground">Google Places needs a server API key.</p>}
                <form
                    className="flex gap-2"
                    onSubmit={(event) => {
                        event.preventDefault();
                        load('');
                    }}
                >
                    <Input
                        aria-label="Search businesses"
                        placeholder="For example, builders in Nakuru"
                        value={query}
                        onChange={(event) => setQuery(event.target.value)}
                    />
                    <Button type="submit" disabled={!configured || !query.trim() || op.busy}>
                        Search
                    </Button>
                </form>
                {places?.length === 0 && <p className="text-sm text-muted-foreground">No matching businesses.</p>}
                {places?.map((place) => (
                    <div key={place.id} className="space-y-1 border-t pt-3 text-sm">
                        <div className="flex items-center gap-2">
                            <a
                                className="font-medium text-primary underline"
                                href={place.map_url}
                                target="_blank"
                                rel="noreferrer"
                            >
                                {place.name}
                            </a>
                            {place.existing && <Badge>In CRM</Badge>}
                        </div>
                        <p>{place.address}</p>
                        <p>
                            {[place.rating > 0 ? `${place.rating} (${place.review_count} reviews)` : '', place.phone]
                                .filter(Boolean)
                                .join(' - ')}
                        </p>
                        {place.website && /^https?:\/\//i.test(place.website) && (
                            <a className="text-primary underline" href={place.website} target="_blank" rel="noreferrer">
                                Company website
                            </a>
                        )}
                    </div>
                ))}
                {next && (
                    <Button size="sm" disabled={op.busy} onClick={() => load(next)}>
                        More results
                    </Button>
                )}
                <ErrorLine error={op.error} />
            </div>
        </Panel>
    );
}
