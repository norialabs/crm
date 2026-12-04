import { Link, router, usePage } from '@inertiajs/react';
import { Activity, FileText, ListPlus, Send, Sparkles, Wand2 } from 'lucide-react';
import { type ReactNode, useEffect, useRef, useState } from 'react';
import { Badge, Button, Dialog, Field, Panel, Textarea, cx } from '@/components/ui';
import { ago } from '@/lib/format';
import { RequestError, postJSON } from '@/lib/http';
import { useShared, useTenant } from '@/layouts';
import type { AISuggestion, Channel, Entity, Insight } from '@/types';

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
    const [busy, setBusy] = useState(false);
    const [assessing, setAssessing] = useState(false);
    const [notes, setNotes] = useState(false);
    const assessment = health ? (JSON.parse(health.content) as HealthContent) : null;
    const [created, setCreated] = useState<string[]>([]);
    const content = summary ? (JSON.parse(summary.content) as SummaryContent) : null;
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
        createTask('/activities', entity, id, suggestion, tenant.user_id);
        setCreated((current) => [...current, suggestion.subject]);
    };

    return (
        <Panel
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

function NotesForm({ entity, id, onDone }: { entity: Entity; id: string; onDone: () => void }) {
    const { errors } = useShared();
    const [transcript, setTranscript] = useState('');
    const [file, setFile] = useState<File | null>(null);
    const [busy, setBusy] = useState(false);

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                router.post(`/records/${entity}/${id}/ai/notes`, file ? { file } : { transcript }, {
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
                hint="Paste a call or meeting transcript, or attach a .txt, .vtt or .srt file."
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
                accept=".txt,.vtt,.srt,.md"
                onChange={(event) => setFile(event.target.files?.[0] ?? null)}
                className="text-sm"
            />
            {errors.file && <p className="text-xs text-destructive">{errors.file}</p>}
            <div className="flex justify-end">
                <Button type="submit" tone="primary" loading={busy} disabled={!transcript.trim() && !file}>
                    Write notes
                </Button>
            </div>
        </form>
    );
}

export function DraftButton({
    entity,
    id,
    channel,
    onDraft,
}: {
    entity: Entity;
    id: string;
    channel: Channel;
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
}

function Answer({ text }: { text: string }) {
    const parts: ReactNode[] = [];
    const pattern = /\[([^\]]+)\]\((\/w\/[^)\s]+)\)/g;
    let last = 0;
    for (const match of text.matchAll(pattern)) {
        parts.push(text.slice(last, match.index));
        parts.push(
            <Link key={match.index} href={match[2] ?? '#'} className="text-primary hover:underline">
                {match[1]}
            </Link>,
        );
        last = (match.index ?? 0) + match[0].length;
    }
    parts.push(text.slice(last));

    return <p className="whitespace-pre-line">{parts}</p>;
}

export function AskDrawer() {
    const { tenant } = useShared();
    const [open, setOpen] = useState(false);
    const [turns, setTurns] = useState<Turn[]>([]);
    const [question, setQuestion] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const end = useRef<HTMLDivElement>(null);

    useEffect(() => {
        const opener = (event: Event) => {
            const typed = (event as CustomEvent<string | undefined>).detail;
            if (typeof typed === 'string') setQuestion(typed);
            setOpen(true);
        };
        window.addEventListener('open-ask', opener);
        return () => window.removeEventListener('open-ask', opener);
    }, []);

    useEffect(() => {
        end.current?.scrollIntoView({ behavior: 'smooth' });
    }, [turns, busy]);

    if (!tenant) return null;

    const ask = async () => {
        const text = question.trim();
        if (!text) return;
        setQuestion('');
        setError(null);
        setBusy(true);
        const history = turns.slice(-10);
        setTurns([...turns, { role: 'user', content: text }]);
        try {
            const result = await postJSON<{ answer: string }>('/ask', { question: text, history });
            setTurns((current) => [...current, { role: 'assistant', content: result.answer }]);
        } catch (failure) {
            setError(failure instanceof RequestError ? failure.message : 'The assistant could not answer.');
        } finally {
            setBusy(false);
        }
    };

    return (
        <Dialog open={open} onClose={() => setOpen(false)} title="Ask about your pipeline" side>
            <div className="flex h-full flex-col gap-3">
                <div className="flex-1 space-y-3 overflow-y-auto text-sm">
                    {turns.length === 0 && (
                        <div className="space-y-2 text-muted-foreground">
                            <p>Ask in plain words. For example:</p>
                            {[
                                'Which deals over 500k have gone quiet?',
                                'What is overdue for me this week?',
                                'How are we tracking against quota this month?',
                            ].map((example) => (
                                <button
                                    key={example}
                                    type="button"
                                    className="block text-left text-primary hover:underline"
                                    onClick={() => setQuestion(example)}
                                >
                                    {example}
                                </button>
                            ))}
                        </div>
                    )}
                    {turns.map((turn, index) => (
                        <div
                            key={index}
                            className={cx(
                                'rounded-md px-3 py-2',
                                turn.role === 'user' ? 'ml-8 bg-secondary' : 'mr-8 border bg-card',
                            )}
                        >
                            {turn.role === 'assistant' ? <Answer text={turn.content} /> : <p>{turn.content}</p>}
                        </div>
                    ))}
                    {busy && <p className="text-xs text-muted-foreground">Looking through the CRM...</p>}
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
                        placeholder="Ask a question"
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

export function AskButton() {
    return (
        <button
            type="button"
            onClick={() => window.dispatchEvent(new Event('open-ask'))}
            className="flex h-9 w-full items-center gap-2 rounded-md border bg-background px-2.5 text-sm text-muted-foreground hover:text-foreground"
        >
            <Sparkles className="size-4 text-primary" />
            <span className="flex-1 text-left">Ask</span>
        </button>
    );
}
