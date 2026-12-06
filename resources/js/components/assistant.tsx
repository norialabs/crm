import { Link, router, usePage } from '@inertiajs/react';
import { Activity, Check, FileText, ListPlus, RotateCcw, Send, Sparkles, Undo2, Wand2, X } from 'lucide-react';
import { type ReactNode, useEffect, useRef, useState } from 'react';
import { Badge, Button, Dialog, Field, Panel, Textarea, cx } from '@/components/ui';
import { ago } from '@/lib/format';
import { RequestError, confirmFirst, postJSON } from '@/lib/http';
import { useShared, useTenant } from '@/layouts';
import type { AISuggestion, AgentAction, AgentActionStatus, Channel, Entity, Insight } from '@/types';

interface HealthContent {
    score: number;
    verdict: string;
    reasons: string[];
    advice: string;
}

interface SummaryContent {
    summary: string;
    risks: string[];
    next_steps: AISuggestion[];
}

function dueAt(days: number): string {
    const due = new Date(Date.now() + days * 86_400_000);
    const pad = (value: number) => String(value).padStart(2, '0');
    return `${due.getFullYear()}-${pad(due.getMonth() + 1)}-${pad(due.getDate())}T09:00`;
}

export function createTask(path: string, entity: Entity, id: string, suggestion: AISuggestion, assignee: string) {
    router.post(
        path,
        {
            kind: 'task',
            subject: suggestion.subject.slice(0, 256),
            body: suggestion.why || null,
            due_at: dueAt(Math.max(0, suggestion.due_in_days)),
            assignee_id: assignee,
            [`${entity}_id`]: id,
        },
        { preserveScroll: true },
    );
}

export function HealthBadge({ score, reasons }: { score?: number | null; reasons?: string | null }) {
    if (score === null || score === undefined) return null;
    const tone = score >= 75 ? 'success' : score >= 50 ? 'warning' : 'destructive';

    return (
        <span title={reasons ?? 'On track'}>
            <Badge tone={tone}>Health {score}</Badge>
        </span>
    );
}

export function AssistantPanel({
    entity,
    id,
    summary,
    health,
}: {
    entity: Entity;
    id: string;
    summary: Insight | null;
    health?: Insight | null;
}) {
    const tenant = useTenant();
    const { errors, flash } = {
        errors: useShared().errors,
        flash: usePage().flash as Record<string, unknown> | undefined,
    };
    function parseJSON<T>(raw: string | undefined): T | null {
        if (!raw) return null;
        try {
            return JSON.parse(raw) as T;
        } catch {
            return null;
        }
    }

    const [busy, setBusy] = useState(false);
    const [assessing, setAssessing] = useState(false);
    const [notes, setNotes] = useState(false);
    const assessment = parseJSON<HealthContent>(health?.content);
    const [created, setCreated] = useState<string[]>([]);
    const content = parseJSON<SummaryContent>(summary?.content);
    const followUps = flash?.ai_notes as
        | { action_items: AISuggestion[]; value: string; close_date: string }
        | undefined;

    const summarize = () =>
        router.post(
            `/records/${entity}/${id}/ai/summary`,
            {},
            {
                preserveScroll: true,
                onStart: () => setBusy(true),
                onFinish: () => setBusy(false),
            },
        );

    const add = (suggestion: AISuggestion) => {
        createTask('/timeline', entity, id, suggestion, tenant.user_id);
        setCreated((current) => [...current, suggestion.subject]);
    };

    return (
        <Panel
            className="border-primary/20"
            title={
                <span className="flex items-center gap-1.5">
                    <Sparkles className="size-3.5 text-primary" /> Assistant
                </span>
            }
            actions={
                <>
                    {entity === 'deal' && (
                        <Button
                            size="sm"
                            tone="ghost"
                            icon={<Activity />}
                            loading={assessing}
                            onClick={() =>
                                router.post(
                                    `/deals/${id}/ai/health`,
                                    {},
                                    {
                                        preserveScroll: true,
                                        onStart: () => setAssessing(true),
                                        onFinish: () => setAssessing(false),
                                    },
                                )
                            }
                        >
                            Assess
                        </Button>
                    )}
                    <Button size="sm" tone="ghost" icon={<FileText />} onClick={() => setNotes(true)}>
                        Notes
                    </Button>
                    <Button size="sm" icon={<Wand2 />} loading={busy} onClick={summarize}>
                        {content ? 'Refresh' : 'Summarize'}
                    </Button>
                </>
            }
        >
            {errors.ai && <p className="mb-2 text-xs text-destructive">{errors.ai}</p>}
            {assessment && (
                <div className="mb-3 space-y-2 border-b pb-3 text-sm">
                    <div className="flex items-center gap-2">
                        <HealthBadge score={assessment.score} reasons={assessment.verdict} />
                        <span className="text-xs text-muted-foreground">AI assessment</span>
                    </div>
                    <p>{assessment.verdict}</p>
                    {assessment.reasons.length > 0 && (
                        <ul className="list-disc space-y-0.5 pl-4 text-muted-foreground">
                            {assessment.reasons.map((reason) => (
                                <li key={reason}>{reason}</li>
                            ))}
                        </ul>
                    )}
                    {assessment.advice && (
                        <p>
                            <span className="eyebrow">This week</span> {assessment.advice}
                        </p>
                    )}
                    <p className="figure text-[11px] text-muted-foreground">Assessed {ago(health!.created_at)}</p>
                </div>
            )}
            {!content && !errors.ai && (
                <p className="text-sm text-muted-foreground">
                    Get a summary of where this stands, the risks, and the next best steps.
                </p>
            )}
            {content && (
                <div className="space-y-3 text-sm">
                    <p>{content.summary}</p>
                    {content.risks.length > 0 && (
                        <div>
                            <p className="eyebrow">Risks</p>
                            <ul className="mt-1 list-disc space-y-0.5 pl-4 text-muted-foreground">
                                {content.risks.map((risk) => (
                                    <li key={risk}>{risk}</li>
                                ))}
                            </ul>
                        </div>
                    )}
                    {content.next_steps.length > 0 && (
                        <Suggestions items={content.next_steps} created={created} onAdd={add} />
                    )}
                    <p className="figure text-[11px] text-muted-foreground">Written {ago(summary!.created_at)}</p>
                </div>
            )}
            {followUps && followUps.action_items.length > 0 && (
                <div className="mt-3 border-t pt-3">
                    <p className="eyebrow">From the meeting</p>
                    {(followUps.value || followUps.close_date) && (
                        <p className="mt-1 text-xs text-muted-foreground">
                            {followUps.value && `Amount mentioned: ${followUps.value}. `}
                            {followUps.close_date && `Date mentioned: ${followUps.close_date}.`}
                        </p>
                    )}
                    <Suggestions items={followUps.action_items} created={created} onAdd={add} />
                </div>
            )}
            <Dialog open={notes} onClose={() => setNotes(false)} title="Meeting notes from a transcript">
                {notes && <NotesForm entity={entity} id={id} onDone={() => setNotes(false)} />}
            </Dialog>
        </Panel>
    );
}

function Suggestions({
    items,
    created,
    onAdd,
}: {
    items: AISuggestion[];
    created: string[];
    onAdd: (item: AISuggestion) => void;
}) {
    return (
        <ul className="mt-1 space-y-1.5">
            {items.map((item) => (
                <li key={item.subject} className="flex items-start gap-2">
                    <div className="min-w-0 flex-1">
                        <p>{item.subject}</p>
                        {item.why && <p className="text-xs text-muted-foreground">{item.why}</p>}
                    </div>
                    <Button
                        size="sm"
                        tone="ghost"
                        icon={<ListPlus />}
                        disabled={created.includes(item.subject)}
                        onClick={() => onAdd(item)}
                    >
                        {created.includes(item.subject) ? 'Added' : 'Task'}
                    </Button>
                </li>
            ))}
        </ul>
    );
}

const audioTypes = ['mp3', 'wav', 'm4a', 'aac', 'ogg', 'flac', 'webm', 'mp4'];

function NotesForm({ entity, id, onDone }: { entity: Entity; id: string; onDone: () => void }) {
    const { errors } = useShared();
    const [transcript, setTranscript] = useState('');
    const [file, setFile] = useState<File | null>(null);
    const [busy, setBusy] = useState(false);
    const audio = file ? audioTypes.includes(file.name.split('.').pop()?.toLowerCase() ?? '') : false;

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                const target = audio ? `/records/${entity}/${id}/ai/recording` : `/records/${entity}/${id}/ai/notes`;
                router.post(target, file ? { file } : { transcript }, {
                    forceFormData: !!file,
                    preserveScroll: true,
                    onStart: () => setBusy(true),
                    onFinish: () => setBusy(false),
                    onSuccess: onDone,
                });
            }}
        >
            <Field
                label="Transcript"
                error={errors.transcript ?? errors.ai}
                hint="Paste a transcript, or attach a .txt, .vtt or .srt file, or a call recording up to 20 MB to transcribe."
            >
                <Textarea
                    placeholder="Paste the call or meeting transcript"
                    rows={10}
                    value={transcript}
                    onChange={(event) => setTranscript(event.target.value)}
                />
            </Field>
            <input
                type="file"
                accept=".txt,.vtt,.srt,.md,.mp3,.wav,.m4a,.aac,.ogg,.flac,.webm,.mp4"
                onChange={(event) => setFile(event.target.files?.[0] ?? null)}
                className="text-sm"
            />
            {errors.file && <p className="text-xs text-destructive">{errors.file}</p>}
            <div className="flex justify-end">
                <Button type="submit" tone="primary" loading={busy} disabled={!transcript.trim() && !file}>
                    {audio ? 'Transcribe and write notes' : 'Write notes'}
                </Button>
            </div>
        </form>
    );
}

export function DraftButton({
    entity,
    id,
    channel,
    seed,
    onDraft,
}: {
    entity: Entity;
    id: string;
    channel: Channel;
    seed?: string;
    onDraft: (draft: { subject: string; body: string }) => void;
}) {
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const [instruction, setInstruction] = useState('');
    const [open, setOpen] = useState(false);

    const draft = async () => {
        setBusy(true);
        setError(null);
        try {
            onDraft(
                await postJSON<{ subject: string; body: string }>(`/records/${entity}/${id}/ai/draft`, {
                    channel,
                    instruction: instruction || null,
                }),
            );
            setOpen(false);
        } catch (failure) {
            setError(failure instanceof RequestError ? failure.message : 'The draft could not be written.');
        } finally {
            setBusy(false);
        }
    };

    return (
        <>
            <Button size="sm" tone="ghost" icon={<Sparkles />} onClick={() => setOpen(true)}>
                Draft
            </Button>
            <Dialog open={open} onClose={() => setOpen(false)} title="Draft with AI">
                <div className="space-y-3">
                    {seed?.trim() && (
                        <Button
                            size="sm"
                            icon={<Wand2 />}
                            onClick={() =>
                                setInstruction(
                                    `Tailor this message to them from what we know, keeping its meaning and any links:\n\n${seed.slice(0, 1800)}`,
                                )
                            }
                        >
                            Tailor what is in the box
                        </Button>
                    )}
                    <Field
                        label="What should it say?"
                        hint="Leave blank for the most useful follow-up."
                        error={error ?? undefined}
                    >
                        <Textarea
                            placeholder="Propose a meeting next week"
                            autoFocus
                            value={instruction}
                            onChange={(event) => setInstruction(event.target.value)}
                        />
                    </Field>
                    <div className="flex justify-end">
                        <Button tone="primary" icon={<Wand2 />} loading={busy} onClick={draft}>
                            Write draft
                        </Button>
                    </div>
                </div>
            </Dialog>
        </>
    );
}

interface Turn {
    role: 'user' | 'assistant';
    content: string;
    actions?: AgentAction[];
}

const actionTones: Record<AgentActionStatus, 'warning' | 'success' | 'neutral' | 'destructive'> = {
    proposed: 'warning',
    applying: 'warning',
    applied: 'success',
    dismissed: 'neutral',
    failed: 'destructive',
    undoing: 'warning',
    undone: 'neutral',
};

const actionLabels: Record<AgentActionStatus, string> = {
    proposed: 'Waiting',
    applying: 'Working',
    applied: 'Done',
    dismissed: 'Dismissed',
    failed: 'Failed',
    undoing: 'Undoing',
    undone: 'Undone',
};

export function ActionCard({ action, onChange }: { action: AgentAction; onChange: (next: AgentAction) => void }) {
    const [busy, setBusy] = useState<'apply' | 'dismiss' | 'undo' | null>(null);
    const [error, setError] = useState<string | null>(null);

    const decide = async (kind: 'apply' | 'dismiss' | 'undo') => {
        setBusy(kind);
        setError(null);
        try {
            const url = `/agent-actions/${action.id}${kind === 'undo' ? '/undo' : ''}`;
            onChange(await postJSON<AgentAction>(url, {}, kind === 'dismiss' ? 'DELETE' : 'POST'));
        } catch (failure) {
            setError(failure instanceof RequestError ? failure.message : 'That did not work. Try again.');
        } finally {
            setBusy(null);
        }
    };

    return (
        <div className="space-y-2 rounded-md border bg-background px-3 py-2">
            <div className="flex items-start gap-2">
                <p className="flex-1 text-xs leading-5">
                    {action.path ? (
                        <Link href={action.path} className="hover:underline">
                            {action.summary}
                        </Link>
                    ) : (
                        action.summary
                    )}
                </p>
                <Badge tone={actionTones[action.status]}>{actionLabels[action.status]}</Badge>
            </div>
            {action.error && <p className="text-xs text-destructive">{action.error}</p>}
            {error && <p className="text-xs text-destructive">{error}</p>}
            {action.status === 'proposed' && (
                <div className="flex gap-2">
                    <Button
                        size="sm"
                        tone="primary"
                        icon={<Check />}
                        loading={busy === 'apply'}
                        disabled={busy !== null}
                        onClick={() => void decide('apply')}
                    >
                        Confirm
                    </Button>
                    <Button
                        size="sm"
                        tone="ghost"
                        icon={<X />}
                        loading={busy === 'dismiss'}
                        disabled={busy !== null}
                        onClick={() => void decide('dismiss')}
                    >
                        Dismiss
                    </Button>
                </div>
            )}
            {action.undoable && (
                <Button
                    size="sm"
                    tone="ghost"
                    icon={<Undo2 />}
                    loading={busy === 'undo'}
                    disabled={busy !== null}
                    onClick={() =>
                        confirmFirst(
                            {
                                title: 'Undo this change?',
                                description:
                                    'Anything it created moves to Settings, Deleted, where it can be restored.',
                                confirmLabel: 'Undo',
                                destructive: true,
                            },
                            () => void decide('undo'),
                        )
                    }
                >
                    Undo
                </Button>
            )}
        </div>
    );
}

function inlineAnswer(text: string): ReactNode[] {
    const parts: ReactNode[] = [];
    const pattern = /\[([^\]]+)\]\((\/[^)\s]+)\)|\*\*([^*]+)\*\*|`([^`]+)`/g;
    let last = 0;
    for (const match of text.matchAll(pattern)) {
        if ((match.index ?? 0) > last) parts.push(text.slice(last, match.index));
        if (match[1] && match[2]) {
            parts.push(
                <Link key={match.index} href={match[2]} className="font-medium text-primary hover:underline">
                    {match[1]}
                </Link>,
            );
        } else if (match[3]) {
            parts.push(
                <strong key={match.index} className="font-semibold text-foreground">
                    {match[3]}
                </strong>,
            );
        } else if (match[4]) {
            parts.push(
                <code key={match.index} className="figure rounded-sm bg-secondary px-1 py-0.5 text-[12px]">
                    {match[4]}
                </code>,
            );
        }
        last = (match.index ?? 0) + match[0].length;
    }
    if (last < text.length) parts.push(text.slice(last));
    return parts;
}

function Answer({ text }: { text: string }) {
    const lines = text.split('\n');
    const blocks: ReactNode[] = [];
    let listItems: string[] = [];

    const flushList = (keyPrefix: string) => {
        if (listItems.length === 0) return;
        blocks.push(
            <ul key={keyPrefix} className="list-disc space-y-1 pl-4">
                {listItems.map((item, i) => (
                    <li key={i}>{inlineAnswer(item)}</li>
                ))}
            </ul>,
        );
        listItems = [];
    };

    lines.forEach((line, index) => {
        const bullet = line.match(/^\s*[-*]\s+(.+)$/);
        if (bullet?.[1]) {
            listItems.push(bullet[1]);
            return;
        }
        flushList(`list-${index}`);
        if (!line.trim()) return;
        blocks.push(
            <p key={`p-${index}`} className="leading-relaxed">
                {inlineAnswer(line)}
            </p>,
        );
    });
    flushList('list-end');

    return <div className="space-y-2">{blocks}</div>;
}

function spoken(turn: Turn): string {
    if (!turn.actions?.length) return turn.content;
    const states = turn.actions.map((action) => `${actionLabels[action.status]}: ${action.summary}`);
    return `${turn.content}\n\n${states.join('\n')}`;
}

export function AskDrawer() {
    const { tenant } = useShared();
    const [open, setOpen] = useState(false);
    const [turns, setTurns] = useState<Turn[]>([]);
    const [question, setQuestion] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const [queued, setQueued] = useState<string | null>(null);
    const end = useRef<HTMLDivElement>(null);

    useEffect(() => {
        const opener = (event: Event) => {
            const detail = (event as CustomEvent<string | { text: string; send: boolean } | undefined>).detail;
            if (typeof detail === 'string') setQuestion(detail);
            if (typeof detail === 'object' && detail.send) setQueued(detail.text);
            setOpen(true);
        };
        window.addEventListener('open-ask', opener);
        return () => window.removeEventListener('open-ask', opener);
    }, []);

    useEffect(() => {
        end.current?.scrollIntoView({ behavior: 'smooth' });
    }, [turns, busy]);

    useEffect(() => {
        if (!queued || busy) return;
        setQueued(null);
        void ask(queued);
    });

    if (!tenant) return null;

    async function ask(typed?: string) {
        const text = (typed ?? question).trim();
        if (!text) return;
        if (typed === undefined) setQuestion('');
        setError(null);
        setBusy(true);
        const history = turns.slice(-10).map((turn) => ({ role: turn.role, content: spoken(turn) }));
        setTurns([...turns, { role: 'user', content: text }]);
        try {
            const result = await postJSON<{ answer: string; actions: AgentAction[] }>('/ask', {
                question: text,
                history,
            });
            setTurns((current) => [...current, { role: 'assistant', content: result.answer, actions: result.actions }]);
        } catch (failure) {
            setError(failure instanceof RequestError ? failure.message : 'The assistant could not answer.');
        } finally {
            setBusy(false);
        }
    }

    return (
        <Dialog open={open} onClose={() => setOpen(false)} title="Ask or tell the assistant">
            <div className="flex h-full flex-col gap-3">
                {turns.length > 0 && (
                    <div className="flex justify-end">
                        <Button
                            size="sm"
                            tone="ghost"
                            icon={<RotateCcw />}
                            disabled={busy}
                            onClick={() => {
                                setTurns([]);
                                setError(null);
                            }}
                        >
                            New chat
                        </Button>
                    </div>
                )}
                <div className="flex-1 space-y-3 overflow-y-auto text-sm">
                    {turns.length === 0 && (
                        <div className="space-y-2">
                            <p className="text-xs font-medium text-muted-foreground">Ask in plain words</p>
                            {[
                                'Which deals over 500k have gone quiet?',
                                'What is overdue for me this week?',
                                'Move the biggest open deal to the next stage and remind me to call them Friday',
                            ].map((example) => (
                                <button
                                    key={example}
                                    type="button"
                                    disabled={busy}
                                    className="flex w-full items-center gap-2 rounded-md border bg-background px-3 py-2 text-left text-xs text-foreground transition-colors hover:border-primary/40 hover:bg-accent disabled:opacity-50"
                                    onClick={() => void ask(example)}
                                >
                                    <Sparkles className="size-3.5 shrink-0 text-primary" />
                                    <span>{example}</span>
                                </button>
                            ))}
                        </div>
                    )}
                    {turns.length > 0 && (
                        <div aria-live="polite" className="space-y-3">
                            {turns.map((turn, index) => (
                                <div
                                    key={index}
                                    className={cx(
                                        'rounded-md px-3 py-2',
                                        turn.role === 'user' ? 'ml-8 bg-secondary' : 'mr-8 border bg-card',
                                    )}
                                >
                                    {turn.role === 'assistant' ? <Answer text={turn.content} /> : <p>{turn.content}</p>}
                                    {turn.actions && turn.actions.length > 0 && (
                                        <div className="mt-2 space-y-2">
                                            {turn.actions.map((action) => (
                                                <ActionCard
                                                    key={action.id}
                                                    action={action}
                                                    onChange={(next) =>
                                                        setTurns((current) =>
                                                            current.map((entry, at) =>
                                                                at === index
                                                                    ? {
                                                                          ...entry,
                                                                          actions: entry.actions?.map((old) =>
                                                                              old.id === next.id ? next : old,
                                                                          ),
                                                                      }
                                                                    : entry,
                                                            ),
                                                        )
                                                    }
                                                />
                                            ))}
                                        </div>
                                    )}
                                </div>
                            ))}
                        </div>
                    )}
                    {busy && (
                        <div className="mr-8 flex items-center gap-2 rounded-md border bg-card px-3 py-2 text-xs text-muted-foreground">
                            <span className="inline-flex gap-1">
                                <span className="size-1.5 animate-pulse rounded-full bg-primary" />
                                <span className="size-1.5 animate-pulse rounded-full bg-primary [animation-delay:150ms]" />
                                <span className="size-1.5 animate-pulse rounded-full bg-primary [animation-delay:300ms]" />
                            </span>
                            Looking through the CRM...
                        </div>
                    )}
                    {error && <p className="text-xs text-destructive">{error}</p>}
                    <div ref={end} />
                </div>
                <form
                    className="flex gap-2"
                    onSubmit={(event) => {
                        event.preventDefault();
                        void ask();
                    }}
                >
                    <Textarea
                        rows={2}
                        value={question}
                        placeholder="Ask a question or say what to change"
                        onChange={(event) => setQuestion(event.target.value)}
                        onKeyDown={(event) => {
                            if (event.key === 'Enter' && !event.shiftKey) {
                                event.preventDefault();
                                void ask();
                            }
                        }}
                    />
                    <Button type="submit" tone="primary" aria-label="Ask" loading={busy} disabled={!question.trim()}>
                        <Send className="size-4" />
                    </Button>
                </form>
            </div>
        </Dialog>
    );
}

export function AskButton({ compact }: { compact?: boolean }) {
    return (
        <button
            type="button"
            title={compact ? 'Ask the assistant' : undefined}
            aria-label={compact ? 'Ask the assistant' : undefined}
            onClick={() => window.dispatchEvent(new Event('open-ask'))}
            className={cx(
                'flex h-9 w-full items-center rounded-md border bg-background text-sm text-muted-foreground transition-colors hover:border-ring/40 hover:text-foreground',
                compact ? 'justify-center px-0' : 'gap-2 px-2.5',
            )}
        >
            <Sparkles className="size-4 shrink-0 text-primary" />
            {!compact && <span className="flex-1 text-left">Ask</span>}
        </button>
    );
}
