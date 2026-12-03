import { Head, Link, router } from '@inertiajs/react';
import { Plus, Search } from 'lucide-react';
import { useEffect, useState } from 'react';
import { ContactForm } from '@/components/forms';
import { ExportMenu, ImportButton } from '@/components/transfer';
import { Button, Combobox, Dialog, Empty, Input, PageHeader, Pagination, Table, Td, Th } from '@/components/ui';
import { fullName } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Contact, Lookups, Paginated } from '@/types';

interface Props {
    contacts: Paginated<Contact>;
    lookups: Lookups;
    filters: { q: string | null; owner: string | null };
}

export default function ContactsIndex({ contacts, lookups, filters }: Props) {
    const tenant = useTenant();
    const [creating, setCreating] = useState(false);
    const [q, setQ] = useState(filters.q ?? '');

    const navigate = (changes: Partial<Props['filters']>) => {
        const next = { ...filters, ...changes };
        const query = Object.fromEntries(Object.entries(next).filter(([, value]) => value));
        router.get(tenant.path('/contacts'), query, { preserveState: true, replace: true });
    };

    useEffect(() => {
        if (q === (filters.q ?? '')) return;
        const timer = setTimeout(() => navigate({ q: q || null }), 300);
        return () => clearTimeout(timer);
    });

    return (
        <>
            <Head title="Contacts" />
            <PageHeader
                eyebrow="Accounts"
                title="Contacts"
                actions={
                    <>
                        <ImportButton kind="contacts" />
                        <ExportMenu list="contacts" />
                        <Button tone="primary" icon={<Plus />} onClick={() => setCreating(true)}>
                            New contact
                        </Button>
                    </>
                }
            >
                <div className="flex flex-wrap gap-2">
                    <div className="relative w-64">
                        <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
                        <Input
                            className="pl-9"
                            placeholder="Name, email or phone"
                            value={q}
                            onChange={(event) => setQ(event.target.value)}
                        />
                    </div>
                    <div className="w-52">
                        <Combobox
                            choices={lookups.members}
                            value={filters.owner}
                            placeholder="Any owner"
                            onChange={(owner) => navigate({ owner })}
                        />
                    </div>
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    {contacts.data.length === 0 ? (
                        <Empty title={filters.q || filters.owner ? 'No contacts match' : 'No contacts yet'}>
                            The people you talk to, at customers and at partners.
                        </Empty>
                    ) : (
                        <Table>
                            <thead>
                                <tr>
                                    <Th>Name</Th>
                                    <Th>Works at</Th>
                                    <Th>Email</Th>
                                    <Th>Phone</Th>
                                    <Th>Owner</Th>
                                </tr>
                            </thead>
                            <tbody>
                                {contacts.data.map((contact) => (
                                    <tr key={contact.id} className="hover:bg-accent/60">
                                        <Td>
                                            <Link
                                                href={tenant.path(`/contacts/${contact.id}`)}
                                                className="font-medium hover:text-primary"
                                            >
                                                {fullName(contact)}
                                            </Link>
                                            {contact.job_title && (
                                                <span className="block text-xs text-muted-foreground">
                                                    {contact.job_title}
                                                </span>
                                            )}
                                        </Td>
                                        <Td className="text-muted-foreground">
                                            {contact.organization?.name ?? contact.partner?.name ?? '-'}
                                        </Td>
                                        <Td className="figure text-xs">{contact.email ?? '-'}</Td>
                                        <Td className="figure text-xs">{contact.phone ?? '-'}</Td>
                                        <Td>{contact.owner?.name ?? '-'}</Td>
                                    </tr>
                                ))}
                            </tbody>
                        </Table>
                    )}
                    <Pagination page={contacts} />
                </div>
            </div>
            <Dialog open={creating} onClose={() => setCreating(false)} title="New contact" side>
                {creating && <ContactForm lookups={lookups} onDone={() => setCreating(false)} />}
            </Dialog>
        </>
    );
}
