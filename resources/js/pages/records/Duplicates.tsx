import { Head, Link, router } from '@inertiajs/react';
import { ArrowLeftRight, Merge } from 'lucide-react';
import { useState } from 'react';
import { Badge, Button, Empty, PageHeader, Segmented, Table, Td, Th } from '@/components/ui';
import { useTenant } from '@/layouts';
import type { Uuid } from '@/types';

type Kind = 'contact' | 'organization' | 'partner';

interface Pair {
    survivor_id: Uuid;
    survivor_name: string;
    survivor_hint: string | null;
    duplicate_id: Uuid;
    duplicate_name: string;
    duplicate_hint: string | null;
    reason: string;
    score: number;
}

const paths: Record<Kind, string> = { contact: '/contacts', organization: '/organizations', partner: '/partners' };

export default function Duplicates({ entity, pairs }: { entity: Kind; pairs: Pair[] }) {
    const tenant = useTenant();
    const [flipped, setFlipped] = useState<Record<string, boolean>>({});

    return (
        <>
            <Head title="Duplicates" />
            <PageHeader eyebrow="Data quality" title="Possible duplicates">
                <Segmented
                    value={entity}
                    onChange={(next) => router.get(tenant.path('/duplicates'), { entity: next })}
                    options={[
                        { value: 'contact', label: 'Contacts' },
                        { value: 'organization', label: 'Organizations' },
                        { value: 'partner', label: 'Partners' },
                    ]}
                />
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    {pairs.length === 0 ? (
                        <Empty title="No likely duplicates">
                            Records sharing an email, a phone, a website or a very similar name show up here.
                        </Empty>
                    ) : (
                        <Table>
                            <thead>
                                <tr>
                                    <Th>Keep</Th>
                                    <Th />
                                    <Th>Merge in and remove</Th>
                                    <Th>Why</Th>
                                    <Th />
                                </tr>
                            </thead>
                            <tbody>
                                {pairs.map((pair) => {
                                    const key = `${pair.survivor_id}-${pair.duplicate_id}`;
                                    const swap = flipped[key];
                                    const keep = swap
                                        ? {
                                              id: pair.duplicate_id,
                                              name: pair.duplicate_name,
                                              hint: pair.duplicate_hint,
                                          }
                                        : { id: pair.survivor_id, name: pair.survivor_name, hint: pair.survivor_hint };
                                    const drop = swap
                                        ? { id: pair.survivor_id, name: pair.survivor_name, hint: pair.survivor_hint }
                                        : {
                                              id: pair.duplicate_id,
                                              name: pair.duplicate_name,
                                              hint: pair.duplicate_hint,
                                          };
                                    return (
                                        <tr key={key}>
                                            <Td>
                                                <Link
                                                    href={tenant.path(`${paths[entity]}/${keep.id}`)}
                                                    className="font-medium hover:text-primary"
                                                >
                                                    {keep.name}
                                                </Link>
                                                {keep.hint && (
                                                    <span className="block text-xs text-muted-foreground">
                                                        {keep.hint}
                                                    </span>
                                                )}
                                            </Td>
                                            <Td>
                                                <Button
                                                    size="sm"
                                                    tone="ghost"
                                                    aria-label="Swap which record is kept"
                                                    onClick={() => setFlipped({ ...flipped, [key]: !swap })}
                                                >
                                                    <ArrowLeftRight className="size-3.5" />
                                                </Button>
                                            </Td>
                                            <Td>
                                                <Link
                                                    href={tenant.path(`${paths[entity]}/${drop.id}`)}
                                                    className="hover:text-primary"
                                                >
                                                    {drop.name}
                                                </Link>
                                                {drop.hint && (
                                                    <span className="block text-xs text-muted-foreground">
                                                        {drop.hint}
                                                    </span>
                                                )}
                                            </Td>
                                            <Td>
                                                <Badge tone={pair.score >= 1 ? 'warning' : 'neutral'}>
                                                    {pair.reason}
                                                </Badge>
                                            </Td>
                                            <Td align="right">
                                                <Button
                                                    size="sm"
                                                    icon={<Merge />}
                                                    onClick={() =>
                                                        router.post(
                                                            tenant.path('/merges'),
                                                            { entity, survivor_id: keep.id, duplicate_id: drop.id },
                                                            { preserveScroll: true },
                                                        )
                                                    }
                                                >
                                                    Merge
                                                </Button>
                                            </Td>
                                        </tr>
                                    );
                                })}
                            </tbody>
                        </Table>
                    )}
                </div>
                <p className="mt-3 text-xs text-muted-foreground">
                    Merging moves deals, activities, files, tags and field values to the record you keep, fills in its
                    empty details, and records the merge in its history.
                </p>
            </div>
        </>
    );
}
