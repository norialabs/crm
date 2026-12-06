import { Head, Link, router } from '@inertiajs/react';
import { Save, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { ReportBuilder, type ReportResult, type ReportSpec, ReportChart } from '@/components/charts';
import { Button, Field, Input, PageHeader, Panel } from '@/components/ui';
import { RequestError, confirmFirst, postJSON } from '@/lib/http';
import type { Choice } from '@/types';

interface Report {
    id: string;
    name: string;
    spec: ReportSpec;
    shared: boolean;
    pinned: boolean;
    creator?: { name: string };
}

export default function ReportShow({
    report,
    result,
    members,
    pipelines,
    editable,
}: {
    report: Report;
    result: ReportResult;
    members: Choice[];
    pipelines: Array<{ id: string; name: string }>;
    editable: boolean;
}) {
    const [spec, setSpec] = useState<ReportSpec>(result.spec);
    const [shown, setShown] = useState(result);
    const [name, setName] = useState(report.name);
    const [shared, setShared] = useState(report.shared);
    const [pinned, setPinned] = useState(report.pinned);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState<string | null>(null);

    useEffect(() => {
        if (spec === result.spec) return;
        let current = true;
        setLoading(true);
        postJSON<ReportResult>('/reports/preview', { spec })
            .then((fresh) => {
                if (!current) return;
                setShown(fresh);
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
    }, [spec, result.spec]);

    return (
        <>
            <Head title={report.name} />
            <PageHeader
                eyebrow={<Link href="/reports">Reports</Link>}
                title={report.name}
                actions={
                    editable && (
                        <Button
                            tone="ghost"
                            icon={<Trash2 />}
                            aria-label="Delete report"
                            onClick={() =>
                                confirmFirst(
                                    {
                                        title: `Delete ${report.name}?`,
                                        description: 'This removes the saved report for everyone who can see it.',
                                        confirmLabel: 'Delete',
                                        destructive: true,
                                    },
                                    () => router.delete(`/reports/${report.id}`),
                                )
                            }
                        />
                    )
                }
            />
            <div className="grid max-w-6xl gap-4 p-4 sm:p-6">
                <Panel
                    title={shown.title}
                    note={loading ? 'Updating...' : report.creator ? `By ${report.creator.name}` : undefined}
                >
                    <div className={loading ? 'opacity-60 transition-opacity' : undefined}>
                        {error ? <p className="text-sm text-destructive">{error}</p> : <ReportChart result={shown} />}
                    </div>
                </Panel>
                {editable && (
                    <Panel title="Change it">
                        <div className="space-y-4">
                            <ReportBuilder spec={spec} onChange={setSpec} members={members} pipelines={pipelines} />
                            <form
                                className="flex flex-col gap-3 sm:flex-row sm:items-end"
                                onSubmit={(event) => {
                                    event.preventDefault();
                                    router.put(
                                        `/reports/${report.id}`,
                                        { name, spec: { ...spec }, shared, pinned },
                                        { preserveScroll: true },
                                    );
                                }}
                            >
                                <Field label="Name" className="flex-1">
                                    <Input
                                        value={name}
                                        placeholder="Report name"
                                        onChange={(event) => setName(event.target.value)}
                                    />
                                </Field>
                                <label className="flex h-10 items-center gap-2 text-sm">
                                    <input
                                        type="checkbox"
                                        checked={pinned}
                                        onChange={(event) => setPinned(event.target.checked)}
                                    />
                                    On my dashboard
                                </label>
                                <label className="flex h-10 items-center gap-2 text-sm">
                                    <input
                                        type="checkbox"
                                        checked={shared}
                                        onChange={(event) => setShared(event.target.checked)}
                                    />
                                    Shared with the workspace
                                </label>
                                <Button type="submit" tone="primary" icon={<Save />} disabled={!name.trim()}>
                                    Save
                                </Button>
                            </form>
                        </div>
                    </Panel>
                )}
            </div>
        </>
    );
}
