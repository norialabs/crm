import { Head, router } from '@inertiajs/react';
import { Mail, Phone, ShieldCheck, ShieldOff } from 'lucide-react';
import { ActionsTd, ActionsTh, Badge, Empty, Panel, RowActions, Table, Td, Th } from '@/components/ui';
import { date } from '@/lib/format';
import { useShared } from '@/layouts';
import type { PlatformRole } from '@/types';

interface PersonRow {
    id: string;
    name: string;
    email: string;
    phone: string | null;
    verified: boolean;
    two_factor: boolean;
    platform_role: PlatformRole | null;
    workspaces: string[];
    created_at: string;
}

interface Props {
    people: PersonRow[];
    totals: { people: number };
}

export default function PlatformPeople({ people, totals }: Props) {
    const { auth } = useShared();
    const setRole = (person: PersonRow, role: PlatformRole | null) =>
        router.put(`/platform/people/${person.id}/role`, { role }, { preserveScroll: true });

    return (
        <>
            <Head title="Platform people" />
            <Panel title="People" note={`${totals.people} accounts`} flush>
                {people.length === 0 ? (
                    <Empty title="Nobody has an account yet" />
                ) : (
                    <Table>
                        <thead>
                            <tr>
                                <Th>Person</Th>
                                <Th>Phone</Th>
                                <Th>Security</Th>
                                <Th>Workspaces</Th>
                                <Th>Platform</Th>
                                <Th>Joined</Th>
                                <ActionsTh />
                            </tr>
                        </thead>
                        <tbody>
                            {people.map((person) => (
                                <tr key={person.id}>
                                    <Td>
                                        <span className="font-medium">{person.name}</span>
                                        {person.id === auth.user?.id && (
                                            <span className="ml-2 text-xs text-muted-foreground">you</span>
                                        )}
                                        <span className="figure block text-xs text-muted-foreground">
                                            {person.email}
                                        </span>
                                    </Td>
                                    <Td className="figure text-xs">{person.phone ?? '-'}</Td>
                                    <Td>
                                        <span className="flex flex-wrap gap-1">
                                            <Badge tone={person.verified ? 'success' : 'warning'}>
                                                {person.verified ? 'verified' : 'unverified'}
                                            </Badge>
                                            {person.two_factor && <Badge tone="success">2FA</Badge>}
                                        </span>
                                    </Td>
                                    <Td className="text-xs">
                                        {person.workspaces.length > 0 ? person.workspaces.join(', ') : '-'}
                                    </Td>
                                    <Td>
                                        {person.platform_role ? (
                                            <Badge tone="primary">{person.platform_role}</Badge>
                                        ) : (
                                            <span className="text-xs text-muted-foreground">-</span>
                                        )}
                                    </Td>
                                    <Td className="figure text-xs text-muted-foreground">{date(person.created_at)}</Td>
                                    <ActionsTd>
                                        <RowActions
                                            label={`Actions for ${person.name}`}
                                            actions={[
                                                {
                                                    label: 'Email',
                                                    icon: Mail,
                                                    href: `mailto:${person.email}`,
                                                    external: true,
                                                },
                                                person.phone && {
                                                    label: 'Call',
                                                    icon: Phone,
                                                    href: `tel:${person.phone}`,
                                                    external: true,
                                                },
                                                person.platform_role
                                                    ? {
                                                          label: 'Remove platform owner',
                                                          icon: ShieldOff,
                                                          destructive: true,
                                                          onSelect: () => setRole(person, null),
                                                          confirm: {
                                                              title: `Remove ${person.name} as platform owner?`,
                                                              description: 'They lose access to the platform console.',
                                                              confirmLabel: 'Remove',
                                                          },
                                                      }
                                                    : {
                                                          label: 'Make platform owner',
                                                          icon: ShieldCheck,
                                                          disabledReason: person.verified
                                                              ? null
                                                              : 'Their email is not verified yet',
                                                          onSelect: () => setRole(person, 'owner'),
                                                          confirm: {
                                                              title: `Make ${person.name} a platform owner?`,
                                                              description:
                                                                  'They get full access to every workspace and person on the platform.',
                                                              confirmLabel: 'Make owner',
                                                          },
                                                      },
                                            ]}
                                        />
                                    </ActionsTd>
                                </tr>
                            ))}
                        </tbody>
                    </Table>
                )}
            </Panel>
        </>
    );
}
