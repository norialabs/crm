import { Head, router } from '@inertiajs/react';
import { FileText, Globe, Plus, Trash2, Type } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Badge, Button, Empty, Field, Input, PageHeader, Panel, Segmented, Select, Textarea } from '@/components/ui';
import { ago } from '@/lib/format';
import { postJSON } from '@/lib/http';
import { SettingsTabs, useTenant } from '@/layouts';
import type { KnowledgeSource } from '@/types';

const kindIcons = { text: <Type />, url: <Globe />, file: <FileText /> };

export default function KnowledgeSettings({
    sources,
    ai_ready,
    legacy_formats,
}: {
    sources: KnowledgeSource[];
    ai_ready: boolean;
    legacy_formats: Record<string, string>;
}) {
    const tenant = useTenant();
    const reading = sources.some((source) => source.status === 'pending');

    useEffect(() => {
        if (!reading) return;
        const timer = window.setTimeout(() => router.reload({ only: ['sources'] }), 3000);
        return () => window.clearTimeout(timer);
    }, [reading, sources]);

    return (
        <>
            <Head title="Knowledge" />
            <PageHeader eyebrow={tenant.name} title="Settings">
                <SettingsTabs current="knowledge" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                <Panel
                    title="Teach the assistant"
                    note="Price lists, product sheets, FAQs and terms it should answer from and cite"
                >
                    <AddSource legacyFormats={legacy_formats} />
                    {!ai_ready && (
                        <p className="pt-3 text-xs text-muted-foreground">
                            The assistant is off, so documents are found by their words until it is turned on.
                        </p>
                    )}
                </Panel>
                <Panel
                    title="What it knows"
                    note={`${sources.length} ${sources.length === 1 ? 'source' : 'sources'}`}
                    flush
                >
                    {sources.length === 0 ? (
                        <Empty title="Nothing yet">
                            Add a page or paste text above and Ask, drafts and agents will use it.
                        </Empty>
                    ) : (
                        <ul className="divide-y">
                            {sources.map((source) => (
                                <li key={source.id} className="flex items-start gap-3 px-4 py-3">
                                    <span className="mt-0.5 text-muted-foreground [&_svg]:size-4">
                                        {kindIcons[source.kind]}
                                    </span>
                                    <div className="min-w-0 flex-1 space-y-1">
                                        <div className="flex flex-wrap items-center gap-2">
                                            <span className="text-sm font-medium">{source.title}</span>
                                            {source.status === 'ready' && (
                                                <Badge tone="success">
                                                    {source.chunks} {source.chunks === 1 ? 'passage' : 'passages'}
                                                </Badge>
                                            )}
                                            {source.status === 'pending' && <Badge>Reading</Badge>}
                                            {source.status === 'failed' && <Badge tone="destructive">Failed</Badge>}
                                        </div>
                                        <p className="truncate text-xs text-muted-foreground">
                                            {source.error ??
                                                source.url ??
                                                `Added by ${source.creator?.name ?? 'someone'} ${ago(source.created_at)}`}
                                        </p>
                                        {source.refresh_days > 0 && (
                                            <p className="text-xs text-muted-foreground">
                                                Refreshes{' '}
                                                {source.refresh_days === 1
                                                    ? 'daily'
                                                    : `every ${source.refresh_days} days`}
                                                {source.last_read_at && ` - Last read ${ago(source.last_read_at)}`}
                                            </p>
                                        )}
                                    </div>
                                    {(source.creator_id === tenant.user_id || tenant.role !== 'member') &&
                                        source.kind === 'url' && <SourceRefresh source={source} />}
                                    {(source.creator_id === tenant.user_id || tenant.role !== 'member') && (
                                        <Button
                                            size="sm"
                                            tone="ghost"
                                            icon={<Trash2 />}
                                            aria-label={`Remove ${source.title}`}
                                            onClick={() =>
                                                router.delete(`/knowledge/${source.id}`, { preserveScroll: true })
                                            }
                                        />
                                    )}
                                </li>
                            ))}
                        </ul>
                    )}
                </Panel>
            </div>
        </>
    );
}

function SourceRefresh({ source }: { source: KnowledgeSource }) {
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    async function change(days: number, now: boolean) {
        setBusy(true);
        setError('');
        try {
            await postJSON(`/knowledge/${source.id}/refresh`, { days, now }, 'PUT');
            router.reload({ only: ['sources'] });
        } catch (failure) {
            setError(failure instanceof Error ? failure.message : 'Could not update refresh.');
        } finally {
            setBusy(false);
        }
    }
    return (
        <div className="flex flex-wrap items-center justify-end gap-2">
            <Select
                dense
                disabled={busy}
                aria-label={`Refresh schedule for ${source.title}`}
                value={source.refresh_days}
                onChange={(event) => void change(Number(event.target.value), false)}
            >
                <option value={0}>Read once</option>
                <option value={1}>Daily</option>
                <option value={7}>Weekly</option>
                <option value={30}>Every 30 days</option>
                <option value={90}>Every 90 days</option>
                <option value={365}>Yearly</option>
                {![0, 1, 7, 30, 90, 365].includes(source.refresh_days) && (
                    <option value={source.refresh_days}>Every {source.refresh_days} days</option>
                )}
            </Select>
            <Button size="sm" loading={busy} onClick={() => void change(source.refresh_days, true)}>
                Refresh now
            </Button>
            {error && (
                <p role="alert" className="text-xs text-destructive">
                    {error}
                </p>
            )}
        </div>
    );
}

function AddSource({ legacyFormats }: { legacyFormats: Record<string, string> }) {
    const [kind, setKind] = useState<'text' | 'url' | 'file'>('url');
    const [title, setTitle] = useState('');
    const [text, setText] = useState('');
    const [url, setUrl] = useState('');
    const [refreshDays, setRefreshDays] = useState('0');
    const [file, setFile] = useState<File | null>(null);
    const [errors, setErrors] = useState<Record<string, string>>({});
    const [busy, setBusy] = useState(false);
    const rejected = file ? legacyFormats[file.name.split('.').pop()?.toLowerCase() ?? ''] : undefined;
    const tooLarge = file !== null && file.size > 50 * 1024 * 1024;
    const ready =
        title.trim() && (kind === 'text' ? text.trim() : kind === 'url' ? url.trim() : file && !rejected && !tooLarge);

    return (
        <form
            className="grid gap-3"
            onSubmit={(event) => {
                event.preventDefault();
                const data =
                    kind === 'text'
                        ? { title, kind, text }
                        : kind === 'url'
                          ? { title, kind, url, refresh_days: Number(refreshDays) }
                          : { title, kind, file };
                router.post('/knowledge', data, {
                    forceFormData: kind === 'file',
                    preserveScroll: true,
                    onStart: () => setBusy(true),
                    onFinish: () => setBusy(false),
                    onError: setErrors,
                    onSuccess: () => {
                        setErrors({});
                        setTitle('');
                        setText('');
                        setUrl('');
                        setFile(null);
                        setRefreshDays('0');
                    },
                });
            }}
        >
            <Segmented
                value={kind}
                onChange={setKind}
                options={[
                    { value: 'url', label: 'A web page' },
                    { value: 'text', label: 'Pasted text' },
                    { value: 'file', label: 'A file' },
                ]}
            />
            <Field label="Title" error={errors.title}>
                <Input value={title} placeholder="2027 price list" onChange={(event) => setTitle(event.target.value)} />
            </Field>
            {kind === 'url' && (
                <Field label="Address" error={errors.url}>
                    <Input
                        value={url}
                        placeholder="https://example.com/pricing"
                        onChange={(event) => setUrl(event.target.value)}
                    />
                </Field>
            )}
            {kind === 'url' && (
                <Field label="Refresh" error={errors.refresh_days}>
                    <Select value={refreshDays} onChange={(event) => setRefreshDays(event.target.value)}>
                        <option value="0">Read once</option>
                        <option value="1">Daily</option>
                        <option value="7">Weekly</option>
                        <option value="30">Every 30 days</option>
                        <option value="90">Every 90 days</option>
                        <option value="365">Yearly</option>
                    </Select>
                </Field>
            )}
            {kind === 'text' && (
                <Field label="Text" error={errors.text}>
                    <Textarea
                        rows={8}
                        value={text}
                        placeholder="Paste the document"
                        onChange={(event) => setText(event.target.value)}
                    />
                </Field>
            )}
            {kind === 'file' && (
                <Field
                    label="File"
                    error={
                        rejected ??
                        (tooLarge
                            ? 'This file is over 50 MB. Split it into smaller files and upload each one.'
                            : errors.file)
                    }
                    hint="PDF, Word, Excel, PowerPoint, OpenDocument, RTF, images, text, Markdown, CSV, HTML or JSON, up to 50 MB. Scanned pages and images are read by the assistant. Save old .doc, .xls and .ppt files in the newer format first."
                >
                    <input
                        type="file"
                        accept=".pdf,.docx,.xlsx,.pptx,.odt,.ods,.odp,.rtf,.png,.jpg,.jpeg,.webp,.txt,.md,.csv,.tsv,.html,.htm,.xml,.json,.doc,.xls,.ppt"
                        className="text-sm"
                        onChange={(event) => setFile(event.target.files?.[0] ?? null)}
                    />
                </Field>
            )}
            <div className="flex justify-end">
                <Button type="submit" tone="primary" icon={<Plus />} loading={busy} disabled={!ready}>
                    Add
                </Button>
            </div>
        </form>
    );
}
