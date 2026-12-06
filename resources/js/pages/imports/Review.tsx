import { Head, Link, router, usePage } from '@inertiajs/react';
import { ArrowLeft, ArrowRight, LoaderCircle, RotateCcw, X } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { kindLabels, type TransferKind } from '@/components/transfer';
import { Badge, Button, cx, PageHeader, Panel, Readout, ReadoutGrid, Segmented, Select } from '@/components/ui';
import { count } from '@/lib/format';
import type { ImportField } from './New';

type Outcome = 'new' | 'update' | 'skip' | 'issue';
type Filter = 'all' | Outcome;
type Mode = 'update' | 'skip';

interface RowCheck {
    outcome: Outcome;
    issues: Record<string, string>;
}

interface Review {
    rows: RowCheck[];
    counts: { new: number; update: number; skip: number; issue: number };
}

interface Props {
    kind: TransferKind;
    fields: ImportField[];
    matches_on: string | null;
    file_name: string;
    headers: string[];
    rows: string[][];
    mapping: Record<string, number | null>;
    guessed: string[];
    path: string;
    back: string;
}

const PAGE = 100;

const outcomeBadge: Record<Outcome, { tone: 'success' | 'primary' | 'neutral' | 'destructive'; label: string }> = {
    new: { tone: 'success', label: 'New' },
    update: { tone: 'primary', label: 'Update' },
    skip: { tone: 'neutral', label: 'Skip' },
    issue: { tone: 'destructive', label: 'Fix' },
};

function csrfToken(): string {
    const cookie = document.cookie.split('; ').find((entry) => entry.startsWith('XSRF-TOKEN='));
    return cookie ? decodeURIComponent(cookie.slice('XSRF-TOKEN='.length)) : '';
}

export default function ReviewImport(props: Props) {
    const { kind, fields, matches_on, file_name, headers, rows, path, back } = props;
    const errors = usePage().props.errors as Record<string, string>;
    const [mapping, setMapping] = useState(props.mapping);
    const [edits, setEdits] = useState<Record<number, Record<string, string>>>({});
    const [skipped, setSkipped] = useState<Set<number>>(new Set());
    const [mode, setMode] = useState<Mode>('update');
    const [review, setReview] = useState<Review | null>(null);
    const [checking, setChecking] = useState(false);
    const [failed, setFailed] = useState(false);
    const [filter, setFilter] = useState<Filter>('all');
    const [page, setPage] = useState(0);
    const [importing, setImporting] = useState(false);

    const visibleFields = fields.filter(
        (field) => field.required || mapping[field.key] != null || Object.values(edits).some((row) => field.key in row),
    );

    const payload = useMemo(
        () =>
            rows.map((cells, index) => {
                const row: Record<string, string> = {};
                for (const field of fields) {
                    const column = mapping[field.key];
                    const edited = edits[index]?.[field.key];
                    row[field.key] = edited ?? (column != null ? (cells[column] ?? '') : '');
                }
                if (skipped.has(index)) row._skip = '1';
                return row;
            }),
        [rows, fields, mapping, edits, skipped],
    );

    useEffect(() => {
        const controller = new AbortController();
        const timer = setTimeout(async () => {
            setChecking(true);
            try {
                const response = await fetch(`${path}/check`, {
                    method: 'POST',
                    signal: controller.signal,
                    headers: {
                        'Content-Type': 'application/json',
                        Accept: 'application/json',
                        'X-Requested-With': 'XMLHttpRequest',
                        'X-XSRF-TOKEN': csrfToken(),
                    },
                    body: JSON.stringify({ mode, rows: payload }),
                });
                if (!response.ok) throw new Error(String(response.status));
                setReview((await response.json()) as Review);
                setFailed(false);
            } catch (error) {
                if ((error as Error).name !== 'AbortError') setFailed(true);
            } finally {
                if (!controller.signal.aborted) setChecking(false);
            }
        }, 450);

        return () => {
            controller.abort();
            clearTimeout(timer);
        };
    }, [path, mode, payload]);

    const indexes = rows
        .map((_, index) => index)
        .filter((index) => filter === 'all' || review?.rows[index]?.outcome === filter);
    const pages = Math.max(1, Math.ceil(indexes.length / PAGE));
    const shown = indexes.slice(page * PAGE, page * PAGE + PAGE);
    const counts = review?.counts;
    const ready = counts !== undefined && counts.issue === 0 && counts.new + counts.update > 0 && !checking;
    const label = kindLabels[kind];

    const edit = (index: number, key: string, value: string) =>
        setEdits((current) => ({ ...current, [index]: { ...current[index], [key]: value } }));

    const toggleSkip = (index: number) =>
        setSkipped((current) => {
            const next = new Set(current);
            if (next.has(index)) next.delete(index);
            else next.add(index);
            return next;
        });

    const sample = (column: number) => rows.find((row) => row[column])?.[column] ?? '';

    return (
        <>
            <Head title={`Review ${label}`} />
            <PageHeader
                eyebrow={`Import - ${file_name}`}
                title={`Review ${label}`}
                actions={
                    <>
                        <Link
                            href={back}
                            className="inline-flex items-center gap-1.5 px-2 text-sm text-muted-foreground hover:text-foreground [&_svg]:size-4"
                        >
                            <ArrowLeft />
                            Cancel
                        </Link>
                        <Button
                            tone="primary"
                            iconAfter={<ArrowRight />}
                            loading={importing}
                            disabled={!ready}
                            onClick={() =>
                                router.post(
                                    path,
                                    { mode, rows: payload },
                                    {
                                        preserveScroll: true,
                                        onStart: () => setImporting(true),
                                        onFinish: () => setImporting(false),
                                    },
                                )
                            }
                        >
                            {counts ? `Import ${count(counts.new + counts.update)}` : 'Import'}
                        </Button>
                    </>
                }
            />
            <div className="grid gap-4 p-4 sm:p-6">
                {errors.rows && (
                    <p
                        role="alert"
                        className="rounded-md border border-destructive/30 bg-destructive/5 px-3.5 py-3 text-sm"
                    >
                        {errors.rows}
                    </p>
                )}
                {failed && (
                    <p role="alert" className="rounded-md border border-warning/30 bg-warning/5 px-3.5 py-3 text-sm">
                        The rows could not be checked. Edit a cell to try again, or reload the page.
                    </p>
                )}

                <ReadoutGrid columns={5}>
                    <Readout label="Rows" value={count(rows.length)} detail={file_name} />
                    <Readout
                        label="New"
                        value={counts ? count(counts.new) : '-'}
                        tone="success"
                        detail="Will be created"
                    />
                    <Readout
                        label="Updates"
                        value={counts ? count(counts.update) : '-'}
                        detail={matches_on ? 'Match an existing record' : 'Always created new'}
                    />
                    <Readout label="Skipped" value={counts ? count(counts.skip) : '-'} detail="Left out" />
                    <Readout
                        label="To fix"
                        value={counts ? count(counts.issue) : '-'}
                        tone={counts && counts.issue > 0 ? 'destructive' : undefined}
                        detail={checking ? 'Checking' : counts?.issue ? 'Edit or skip these rows' : 'All clear'}
                    />
                </ReadoutGrid>

                <Panel
                    title="Columns"
                    note={
                        props.guessed.length > 0
                            ? 'Check the columns the assistant matched before you import'
                            : 'Match each field to a column in your file'
                    }
                >
                    <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                        {fields.map((field) => {
                            const column = mapping[field.key];
                            return (
                                <label key={field.key} className="flex flex-col gap-1.5">
                                    <span className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                                        {field.label}
                                        {field.required && <span className="text-destructive">*</span>}
                                        {props.guessed.includes(field.key) && column === props.mapping[field.key] && (
                                            <span
                                                className="text-primary"
                                                title="Matched by the assistant from the values in the file"
                                            >
                                                matched by the assistant
                                            </span>
                                        )}
                                    </span>
                                    <Select
                                        value={column == null ? '' : String(column)}
                                        onChange={(event) =>
                                            setMapping({
                                                ...mapping,
                                                [field.key]:
                                                    event.target.value === '' ? null : Number(event.target.value),
                                            })
                                        }
                                    >
                                        <option value="">Not in file</option>
                                        {headers.map((header, index) => (
                                            <option key={header} value={index}>
                                                {header}
                                            </option>
                                        ))}
                                    </Select>
                                    <span className="truncate text-xs text-muted-foreground">
                                        {column != null
                                            ? sample(column) || 'Empty in the first rows'
                                            : field.hint || ' '}
                                    </span>
                                </label>
                            );
                        })}
                    </div>
                </Panel>

                <Panel
                    title="Rows"
                    note={checking ? 'Checking' : undefined}
                    actions={
                        <>
                            {matches_on && (
                                <Segmented<Mode>
                                    value={mode}
                                    onChange={setMode}
                                    options={[
                                        { value: 'update', label: 'Update matches' },
                                        { value: 'skip', label: 'Skip matches' },
                                    ]}
                                />
                            )}
                            <Segmented<Filter>
                                value={filter}
                                onChange={(value) => {
                                    setFilter(value);
                                    setPage(0);
                                }}
                                options={[
                                    { value: 'all', label: 'All' },
                                    { value: 'issue', label: `To fix${counts?.issue ? ` ${counts.issue}` : ''}` },
                                    { value: 'new', label: 'New' },
                                    { value: 'update', label: 'Updates' },
                                    { value: 'skip', label: 'Skipped' },
                                ]}
                            />
                        </>
                    }
                    flush
                >
                    <div className="overflow-x-auto">
                        <table className="w-full text-sm">
                            <thead>
                                <tr>
                                    <th className="h-9 w-12 border-b px-3 text-right text-[11px] font-medium text-muted-foreground">
                                        #
                                    </th>
                                    <th className="h-9 w-20 border-b px-2 text-left text-[11px] font-medium tracking-wide text-muted-foreground uppercase">
                                        Status
                                    </th>
                                    {visibleFields.map((field) => (
                                        <th
                                            key={field.key}
                                            className="h-9 min-w-40 border-b px-1.5 text-left text-[11px] font-medium tracking-wide whitespace-nowrap text-muted-foreground uppercase"
                                        >
                                            {field.label}
                                        </th>
                                    ))}
                                    <th className="h-9 w-12 border-b" />
                                </tr>
                            </thead>
                            <tbody>
                                {shown.map((index) => {
                                    const check = review?.rows[index];
                                    const isSkipped = skipped.has(index);
                                    const badge = check ? outcomeBadge[check.outcome] : null;
                                    return (
                                        <tr key={index} className={cx('align-top', isSkipped && 'opacity-50')}>
                                            <td className="figure border-b border-rule px-3 pt-3 pb-2 text-right text-xs leading-4 text-muted-foreground">
                                                {index + 1}
                                            </td>
                                            <td className="border-b border-rule px-2 pt-[9px] pb-2">
                                                {badge ? (
                                                    <Badge tone={badge.tone}>{badge.label}</Badge>
                                                ) : (
                                                    <LoaderCircle className="size-3.5 animate-spin text-muted-foreground" />
                                                )}
                                            </td>
                                            {visibleFields.map((field) => {
                                                const issue = check?.issues[field.key];
                                                return (
                                                    <td key={field.key} className="border-b border-rule px-1.5 py-1.5">
                                                        <input
                                                            aria-label={`${field.label}, row ${index + 1}`}
                                                            placeholder={field.label}
                                                            title={issue}
                                                            disabled={isSkipped}
                                                            value={payload[index]?.[field.key] ?? ''}
                                                            onChange={(event) =>
                                                                edit(index, field.key, event.target.value)
                                                            }
                                                            className={cx(
                                                                'h-8 w-full rounded-md border bg-transparent px-2 text-sm focus:border-ring focus:outline-none focus:ring-3 focus:ring-ring/15',
                                                                issue
                                                                    ? 'border-destructive/70 bg-destructive/5'
                                                                    : 'border-transparent hover:border-input',
                                                            )}
                                                        />
                                                        {issue && (
                                                            <p className="mt-0.5 px-2 text-[11px] leading-tight text-destructive">
                                                                {issue}
                                                            </p>
                                                        )}
                                                    </td>
                                                );
                                            })}
                                            <td className="border-b border-rule px-2 py-1.5 text-right">
                                                <Button
                                                    size="sm"
                                                    tone="ghost"
                                                    aria-label={
                                                        isSkipped ? `Include row ${index + 1}` : `Skip row ${index + 1}`
                                                    }
                                                    title={isSkipped ? 'Include' : 'Skip'}
                                                    icon={isSkipped ? <RotateCcw /> : <X />}
                                                    onClick={() => toggleSkip(index)}
                                                />
                                            </td>
                                        </tr>
                                    );
                                })}
                            </tbody>
                        </table>
                        {shown.length === 0 && (
                            <p className="px-4 py-10 text-center text-sm text-muted-foreground">
                                No rows to show here.
                            </p>
                        )}
                    </div>
                    {pages > 1 && (
                        <nav className="flex items-center justify-between border-t px-4 py-2 text-xs text-muted-foreground">
                            <span className="figure">
                                {page * PAGE + 1}-{Math.min(indexes.length, (page + 1) * PAGE)} of {indexes.length}
                            </span>
                            <div className="flex gap-1.5">
                                <Button
                                    size="sm"
                                    icon={<ArrowLeft />}
                                    disabled={page === 0}
                                    onClick={() => setPage(page - 1)}
                                >
                                    Previous
                                </Button>
                                <Button
                                    size="sm"
                                    iconAfter={<ArrowRight />}
                                    disabled={page + 1 >= pages}
                                    onClick={() => setPage(page + 1)}
                                >
                                    Next
                                </Button>
                            </div>
                        </nav>
                    )}
                </Panel>
            </div>
        </>
    );
}
