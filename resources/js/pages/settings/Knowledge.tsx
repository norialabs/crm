import { Head, router } from '@inertiajs/react';
import { FileText, Globe, Plus, Trash2, Type } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Badge, Button, Empty, Field, Input, PageHeader, Panel, Segmented, Textarea } from '@/components/ui';
import { ago } from '@/lib/format';
import { SettingsTabs, useTenant } from '@/layouts';
import type { KnowledgeSource } from '@/types';

const kindIcons = { text: <Type />, url: <Globe />, file: <FileText /> };

export default function KnowledgeSettings({ sources, ai_ready }: { sources: KnowledgeSource[]; ai_ready: boolean }) {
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
                    <AddSource />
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
                                    </div>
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

function AddSource() {
    const [kind, setKind] = useState<'text' | 'url' | 'file'>('url');
    const [title, setTitle] = useState('');
    const [text, setText] = useState('');
    const [url, setUrl] = useState('');
    const [file, setFile] = useState<File | null>(null);
    const [errors, setErrors] = useState<Record<string, string>>({});
    const [busy, setBusy] = useState(false);
    const ready = title.trim() && (kind === 'text' ? text.trim() : kind === 'url' ? url.trim() : file);

    return (
        <form
            className="grid gap-3"
            onSubmit={(event) => {
                event.preventDefault();
                const data =
                    kind === 'text'
                        ? { title, kind, text }
                        : kind === 'url'
                          ? { title, kind, url }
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
                <Field label="File" error={errors.file} hint="Text, Markdown, CSV, HTML or JSON, up to 2 MB.">
                    <input
                        type="file"
                        accept=".txt,.md,.csv,.html,.htm,.json"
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
