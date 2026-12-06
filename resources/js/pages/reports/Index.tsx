import { Head, Link, router } from '@inertiajs/react';
import { Save, Sparkles } from 'lucide-react';
import { useEffect, useState } from 'react';
import { ReportBuilder, type ReportResult, type ReportSpec, ReportChart, blankSpec } from '@/components/charts';
import { Badge, Button, Empty, Field, Input, PageHeader, Panel } from '@/components/ui';
import { ago } from '@/lib/format';
import { RequestError, postJSON } from '@/lib/http';
import type { Choice } from '@/types';

interface SavedReport {
    id: string;
    name: string;
    shared: boolean;
    pinned: boolean;
    updated_at: string;
    creator?: { name: string };
}

export default function Reports({
    reports,
    members,
    pipelines,
    ai_ready,
}: {
    reports: SavedReport[];
    members: Choice[];
    pipelines: Array<{ id: string; name: string }>;
    ai_ready: boolean;
}) {
    const [spec, setSpec] = useState<ReportSpec>(blankSpec);
    const [result, setResult] = useState<ReportResult | null>(null);
    const [name, setName] = useState('');
    const [question, setQuestion] = useState('');
    const [asking, setAsking] = useState(false);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState<string | null>(null);

    useEffect(() => {
        let current = true;
        setLoading(true);
        postJSON<ReportResult>('/reports/preview', { spec })
            .then((fresh) => {
                if (!current) return;
                setResult(fresh);
                setError(null);
            })
            .catch(
                (failure) =>
                    current &&
                    setError(failure instanceof RequestError ? failure.message : 'The report could not run.'),
            )
            .finally(() => current && setLoading(false));
        return () => {
            current = false;
        };
    }, [spec]);

    const ask = async () => {
        setAsking(true);
        setError(null);
        try {
            const planned = await postJSON<{ spec: ReportSpec; result: ReportResult; name: string }>('/reports/plan', {
                question,
            });
            setSpec(planned.spec);
            setResult(planned.result);
            setName(question.trim().replace(/\?$/, ''));
        } catch (failure) {
            setError(failure instanceof RequestError ? failure.message : 'The assistant could not build that report.');
        } finally {
            setAsking(false);
        }
    };

    return (
        <>
            <Head title="Reports" />
            <PageHeader eyebrow="Sales" title="Reports" />
            <div className="grid max-w-6xl gap-4 p-4 sm:p-6">
                {ai_ready && (
                    <Panel title="Ask for a report">
                        <form
                            className="flex flex-col gap-2 sm:flex-row"
                            onSubmit={(event) => {
                                event.preventDefault();
                                void ask();
                            }}
                        >
                            <Input
                                value={question}
                                placeholder="Win rate by owner this quarter"
                                onChange={(event) => setQuestion(event.target.value)}
                            />
                            <Button type="submit" icon={<Sparkles />} loading={asking} disabled={!question.trim()}>
                                Build it
                            </Button>
                        </form>
                    </Panel>
                )}
                <Panel title="Build a report" note={loading ? 'Updating...' : result?.title}>
                    <div className="space-y-4">
                        <ReportBuilder spec={spec} onChange={setSpec} members={members} pipelines={pipelines} />
                        <div
                            className={
                                loading
                                    ? 'rounded-md border p-4 opacity-60 transition-opacity'
                                    : 'rounded-md border p-4'
                            }
                        >
                            {error ? (
                                <p className="text-sm text-destructive">{error}</p>
                            ) : result ? (
                                <ReportChart result={result} />
                            ) : (
                                <p className="py-6 text-center text-sm text-muted-foreground">Running report...</p>
                            )}
                        </div>
                        <form
                            className="flex flex-col gap-2 sm:flex-row sm:items-end"
                            onSubmit={(event) => {
                                event.preventDefault();
                                router.post('/reports', {
                                    name: name.trim() || result?.title || '',
                                    spec: { ...spec },
                                    shared: false,
                                    pinned: true,
                                });
                            }}
                        >
                            <Field label="Save as" className="flex-1">
                                <Input
                                    value={name}
                                    placeholder={result?.title ?? 'Report name'}
                                    onChange={(event) => setName(event.target.value)}
                                />
                            </Field>
                            <Button type="submit" tone="primary" icon={<Save />} disabled={!name.trim() && !result}>
                                Save and pin
                            </Button>
                        </form>
                    </div>
                </Panel>
                <Panel title="Saved reports" note="Yours, and the ones colleagues shared" flush>
                    {reports.length === 0 ? (
                        <Empty title="No saved reports">Save one above and it shows on your dashboard.</Empty>
                    ) : (
                        <ul className="divide-y">
                            {reports.map((report) => (
                                <li key={report.id} className="flex items-center gap-3 px-4 py-2.5 text-sm">
                                    <Link
                                        href={`/reports/${report.id}`}
                                        className="min-w-0 flex-1 truncate font-medium hover:underline"
                                    >
                                        {report.name}
                                    </Link>
                                    {report.pinned && <Badge tone="primary">On dashboard</Badge>}
                                    {report.shared && <Badge>Shared</Badge>}
                                    <span className="figure text-[11px] text-muted-foreground">
                                        {report.creator?.name}, {ago(report.updated_at)}
                                    </span>
                                </li>
                            ))}
                        </ul>
                    )}
                </Panel>
            </div>
        </>
    );
}
