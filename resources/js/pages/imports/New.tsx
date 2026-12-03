import { Head, Link, useForm } from '@inertiajs/react';
import { ArrowLeft, FileUp, LoaderCircle } from 'lucide-react';
import { type DragEvent, useState } from 'react';
import { formats, kindLabels, type TransferKind } from '@/components/transfer';
import { Badge, cx, PageHeader, Panel } from '@/components/ui';
import { count } from '@/lib/format';
import { useTenant } from '@/layouts';

export interface ImportField {
    key: string;
    label: string;
    required: boolean;
    hint: string;
}

interface Props {
    kind: TransferKind;
    fields: ImportField[];
    matches_on: string | null;
    max_rows: number;
    back: string;
}

export default function NewImport({ kind, fields, matches_on, max_rows, back }: Props) {
    const tenant = useTenant();
    const form = useForm<{ file: File | null }>({ file: null });
    const [dragging, setDragging] = useState(false);
    const label = kindLabels[kind];
    const matchLabel = fields.find((field) => field.key === matches_on)?.label.toLowerCase();

    const send = (file: File | undefined) => {
        if (!file) return;
        form.transform(() => ({ file }));
        form.post(tenant.path(`/import/${kind}`), { forceFormData: true });
    };

    const drop = (event: DragEvent<HTMLLabelElement>) => {
        event.preventDefault();
        setDragging(false);
        send(event.dataTransfer.files[0]);
    };

    return (
        <>
            <Head title={`Import ${label}`} />
            <PageHeader
                eyebrow="Import"
                title={`Import ${label}`}
                actions={
                    <Link
                        href={back}
                        className="inline-flex items-center gap-1.5 text-sm text-muted-foreground hover:text-foreground [&_svg]:size-4"
                    >
                        <ArrowLeft />
                        Back
                    </Link>
                }
            />
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6 lg:grid-cols-[1fr_20rem]">
                <div className="space-y-4">
                    <label
                        onDragOver={(event) => {
                            event.preventDefault();
                            setDragging(true);
                        }}
                        onDragLeave={() => setDragging(false)}
                        onDrop={drop}
                        className={cx(
                            'flex min-h-64 cursor-pointer flex-col items-center justify-center gap-3 rounded-lg border-2 border-dashed bg-card px-6 py-10 text-center transition-colors',
                            dragging ? 'border-primary bg-primary/5' : 'border-input hover:border-ring',
                            form.processing && 'pointer-events-none opacity-70',
                        )}
                    >
                        {form.processing ? (
                            <LoaderCircle className="size-8 animate-spin text-primary" />
                        ) : (
                            <FileUp className="size-8 text-muted-foreground" strokeWidth={1.5} />
                        )}
                        <span className="text-sm font-medium">
                            {form.processing ? 'Reading the file' : 'Drop a file here, or click to choose'}
                        </span>
                        <span className="text-xs text-muted-foreground">
                            CSV, Excel (.xlsx, .xls, .ods) or JSON. Up to {count(max_rows)} rows and 10 MB.
                        </span>
                        <input
                            type="file"
                            className="sr-only"
                            accept=".csv,.tsv,.txt,.xlsx,.xlsm,.xls,.ods,.json"
                            onChange={(event) => send(event.target.files?.[0])}
                        />
                    </label>
                    {form.errors.file && <p className="text-sm text-destructive">{form.errors.file}</p>}
                    <p className="text-xs text-muted-foreground">
                        Nothing is saved yet. Next you match columns, fix any flagged cells and choose what to import.
                        {matchLabel &&
                            ` Rows whose ${matchLabel} matches an existing record can update it or be skipped.`}
                    </p>
                </div>

                <div className="space-y-4">
                    <Panel title="Fields" note="Your columns can be in any order" flush>
                        <ul className="divide-y">
                            {fields.map((field) => (
                                <li key={field.key} className="flex items-start justify-between gap-3 px-4 py-2.5">
                                    <div className="min-w-0">
                                        <p className="text-sm">{field.label}</p>
                                        {field.hint && <p className="text-xs text-muted-foreground">{field.hint}</p>}
                                    </div>
                                    {field.required && <Badge tone="primary">Required</Badge>}
                                </li>
                            ))}
                        </ul>
                    </Panel>
                    <Panel title="Template">
                        <div className="flex gap-2">
                            {formats
                                .filter((format) => format.value !== 'json')
                                .map(({ value, label: name, icon: Icon }) => (
                                    <a
                                        key={value}
                                        href={tenant.path(`/import/${kind}/template?format=${value}`)}
                                        className="inline-flex h-8 items-center gap-1.5 rounded-md border border-input bg-card px-2.5 text-xs font-medium hover:bg-accent [&_svg]:size-3.5"
                                    >
                                        <Icon />
                                        {name}
                                    </a>
                                ))}
                        </div>
                    </Panel>
                </div>
            </div>
        </>
    );
}
