import { Head, Link, router } from '@inertiajs/react';
import { ArrowLeftRight, ExternalLink, Merge } from 'lucide-react';
import { useState } from 'react';
import {
    ActionsTd,
    ActionsTh,
    Badge,
    Button,
    Empty,
    PageHeader,
    RowActions,
    Segmented,
    Table,
    Td,
    Th,
} from '@/components/ui';
import type { Uuid } from '@/types';
import { useTenant } from '@/layouts';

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
                    onChange={(next) => router.get('/duplicates', { entity: next })}
                    options={[
                        { value: 'contact', label: 'Contacts' },
                        { value: 'organization', label: 'Organizations' },
                        ...(tenant.partners ? [{ value: 'partner' as const, label: 'Partners' }] : []),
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
                                    <ActionsTh />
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
                                                    href={`${paths[entity]}/${keep.id}`}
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
                                                    href={`${paths[entity]}/${drop.id}`}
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
                                            <ActionsTd>
                                                <RowActions
                                                    label={`Actions for ${keep.name} and ${drop.name}`}
                                                    actions={[
                                                        {
                                                            label: `Merge into ${keep.name}`,
                                                            icon: Merge,
                                                            onSelect: () =>
                                                                router.post(
                                                                    '/merges',
                                                                    {
                                                                        entity,
                                                                        survivor_id: keep.id,
                                                                        duplicate_id: drop.id,
                                                                    },
                                                                    { preserveScroll: true },
                                                                ),
                                                            confirm: {
                                                                title: `Merge ${drop.name} into ${keep.name}?`,
                                                                description: `Everything on ${drop.name} moves to ${keep.name}, and ${drop.name} is removed. A merge cannot be undone.`,
                                                                confirmLabel: 'Merge',
                                                            },
                                                        },
                                                        {
                                                            label: 'Keep the other one',
                                                            icon: ArrowLeftRight,
                                                            onSelect: () => setFlipped({ ...flipped, [key]: !swap }),
                                                        },
                                                        {
                                                            label: `Open ${keep.name}`,
                                                            icon: ExternalLink,
                                                            href: `${paths[entity]}/${keep.id}`,
                                                        },
                                                        {
                                                            label: `Open ${drop.name}`,
                                                            icon: ExternalLink,
                                                            href: `${paths[entity]}/${drop.id}`,
                                                        },
                                                    ]}
                                                />
                                            </ActionsTd>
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
