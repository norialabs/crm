import { Head, Link, router } from '@inertiajs/react';
import { Pencil, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Composer, NextUp } from '@/components/activity';
import { DetailsPanel, FilesPanel, ObjectForm, RecordHistory, TagsPanel } from '@/components/records';
import { Button, Dialog, PageHeader, Panel } from '@/components/ui';
import { dateTime, fullName } from '@/lib/format';
import type { Activity, Extras, Lookups, ObjectRecord } from '@/types';

export default function ObjectShow({
    object,
    extras,
    lookups,
    activities,
}: {
    object: ObjectRecord;
    extras: Extras;
    lookups: Lookups;
    activities: Activity[];
}) {
    const [editing, setEditing] = useState(false);
    const type = object.type!;
    const links = [
        object.company && { label: object.company.name, href: `/companies/${object.company.id}` },
        object.contact && { label: fullName(object.contact), href: `/contacts/${object.contact.id}` },
        object.deal && { label: object.deal.title, href: `/deals/${object.deal.id}` },
    ].filter(Boolean) as Array<{ label: string; href: string }>;

    return (
        <>
            <Head title={object.name} />
            <PageHeader
                eyebrow={<Link href={`/records?type=${type.key}`}>{type.plural}</Link>}
                title={object.name}
                actions={
                    <>
                        <Button icon={<Pencil />} onClick={() => setEditing(true)}>
                            Edit
                        </Button>
                        <Button
                            tone="ghost"
                            icon={<Trash2 />}
                            aria-label={`Delete ${object.name}`}
                            onClick={() => router.delete(`/records/${object.id}`)}
                        />
                    </>
                }
            />
            <div className="grid gap-4 p-4 sm:p-6 lg:grid-cols-[minmax(0,20rem)_minmax(0,1fr)] 2xl:grid-cols-[23rem_minmax(0,1fr)]">
                <aside className="min-w-0 space-y-4">
                    <Panel title="Summary">
                        <dl className="space-y-2 text-sm">
                            <div className="flex justify-between gap-3">
                                <dt className="text-muted-foreground">Owner</dt>
                                <dd>{object.owner?.name ?? '-'}</dd>
                            </div>
                            <div className="flex justify-between gap-3">
                                <dt className="text-muted-foreground">Added</dt>
                                <dd className="figure">{dateTime(object.created_at)}</dd>
                            </div>
                            {links.map((link) => (
                                <div key={link.href} className="flex justify-between gap-3">
                                    <dt className="text-muted-foreground">Linked to</dt>
                                    <dd className="truncate">
                                        <Link href={link.href} className="text-primary hover:underline">
                                            {link.label}
                                        </Link>
                                    </dd>
                                </div>
                            ))}
                        </dl>
                    </Panel>
                    <DetailsPanel entity="object" id={object.id} fields={extras.fields} />
                    <TagsPanel entity="object" id={object.id} tags={extras.tags} allTags={extras.all_tags} />
                    <FilesPanel entity="object" id={object.id} attachments={extras.attachments} />
                </aside>
                <div className="min-w-0 space-y-4">
                    <Panel title="Log to timeline">
                        <Composer links={{ object_id: object.id }} members={lookups.members} />
                    </Panel>
                    <NextUp activities={activities} />
                    <Panel title="Notes">
                        <p className="text-sm whitespace-pre-line">{object.notes || 'No notes yet.'}</p>
                    </Panel>
                    <RecordHistory
                        activities={activities}
                        messages={[]}
                        events={extras.history}
                        fields={extras.fields}
                        lookups={lookups}
                    />
                </div>
            </div>
            <Dialog open={editing} onClose={() => setEditing(false)} title={`Edit ${type.singular.toLowerCase()}`}>
                {editing && (
                    <ObjectForm type={type} object={object} lookups={lookups} onDone={() => setEditing(false)} />
                )}
            </Dialog>
        </>
    );
}
