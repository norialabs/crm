import { Head, Link, router } from '@inertiajs/react';
import { Copy, ExternalLink, Mail, Pencil, Phone, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { ContactForm } from '@/components/forms';
import { BulkBar, ListTools, SelectBox, TagChips, useSelection } from '@/components/records';
import { ExportMenu, ImportButton } from '@/components/transfer';
import {
    ActionsTd,
    ActionsTh,
    Button,
    ButtonLink,
    ClearFilters,
    Combobox,
    Dialog,
    Empty,
    PageHeader,
    Pagination,
    RowActions,
    SearchInput,
    SortTh,
    Table,
    Td,
    Th,
    useListQuery,
} from '@/components/ui';
import { useOpenOnNew, useTenant } from '@/layouts';
import { date, fullName } from '@/lib/format';
import type { Contact, ListExtras, Lookups, Paginated } from '@/types';

interface Props {
    contacts: Paginated<Contact>;
    lookups: Lookups;
    filters: { q: string | null; owner: string | null; tag: string | null; field: string | null; value: string | null };
    extras: ListExtras;
}

export default function ContactsIndex({ contacts, lookups, filters, extras }: Props) {
    const tenant = useTenant();
    const selection = useSelection(contacts.data.map((contact) => contact.id));
    const [creating, setCreating] = useState(false);
    const [editing, setEditing] = useState<Contact | null>(null);
    useOpenOnNew(() => setCreating(true));
    const { visit } = useListQuery();
    const navigate = (changes: Partial<Props['filters']>) => visit(changes, { replace: true });

    return (
        <>
            <Head title="Contacts" />
            <PageHeader
                eyebrow="Accounts"
                title="Contacts"
                actions={
                    <>
                        <ButtonLink tone="ghost" icon={<Copy />} href={'/duplicates?entity=contact'}>
                            Duplicates
                        </ButtonLink>
                        <ImportButton kind="contacts" />
                        <ExportMenu list="contacts" />
                        <Button tone="primary" icon={<Plus />} onClick={() => setCreating(true)}>
                            New contact
                        </Button>
                    </>
                }
            >
                <div className="flex flex-wrap gap-2">
                    <SearchInput placeholder="Search contacts" />
                    <div className="w-52">
                        <Combobox
                            choices={lookups.members}
                            value={filters.owner}
                            placeholder="Any owner"
                            onChange={(owner) => navigate({ owner })}
                        />
                    </div>
                    <ListTools entity="contact" extras={extras} filters={filters} onChange={navigate} />
                    <ClearFilters keys={['q', 'owner', 'tag', 'field', 'value']} />
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    {contacts.data.length === 0 ? (
                        <Empty
                            title={
                                filters.q || filters.owner || filters.tag || filters.field
                                    ? 'No contacts match'
                                    : 'No contacts yet'
                            }
                        >
                            The people you talk to, and the organizations they work at.
                        </Empty>
                    ) : (
                        <Table scroll>
                            <thead>
                                <tr>
                                    <Th>
                                        <SelectBox
                                            label="Select all"
                                            checked={selection.all}
                                            onChange={selection.toggleAll}
                                        />
                                    </Th>
                                    <SortTh column="name">Name</SortTh>
                                    <SortTh column="organization">Works at</SortTh>
                                    <SortTh column="email">Email</SortTh>
                                    <SortTh column="phone">Phone</SortTh>
                                    <SortTh column="owner">Owner</SortTh>
                                    <SortTh column="created" align="right" first="desc">
                                        Added
                                    </SortTh>
                                    <ActionsTh />
                                </tr>
                            </thead>
                            <tbody>
                                {contacts.data.map((contact) => (
                                    <tr key={contact.id} className="hover:bg-accent/60">
                                        <Td className="w-10">
                                            <SelectBox
                                                label={`Select ${fullName(contact)}`}
                                                checked={selection.isSelected(contact.id)}
                                                onChange={() => selection.toggle(contact.id)}
                                            />
                                        </Td>
                                        <Td>
                                            <Link
                                                href={`/contacts/${contact.id}`}
                                                className="font-medium hover:text-primary"
                                            >
                                                {fullName(contact)}
                                            </Link>
                                            {contact.job_title && (
                                                <span className="block text-xs text-muted-foreground">
                                                    {contact.job_title}
                                                </span>
                                            )}
                                            <TagChips tags={extras.row_tags[contact.id]} />
                                        </Td>
                                        <Td className="text-muted-foreground">
                                            {contact.organization?.name ??
                                                (tenant.partners ? contact.partner?.name : null) ??
                                                '-'}
                                        </Td>
                                        <Td className="figure text-xs">{contact.email ?? '-'}</Td>
                                        <Td className="figure text-xs">{contact.phone ?? '-'}</Td>
                                        <Td>{contact.owner?.name ?? '-'}</Td>
                                        <Td
                                            align="right"
                                            className="figure text-xs whitespace-nowrap text-muted-foreground"
                                        >
                                            {date(contact.created_at, tenant.timezone)}
                                        </Td>
                                        <ActionsTd>
                                            <RowActions
                                                label={`Actions for ${fullName(contact)}`}
                                                actions={[
                                                    {
                                                        label: 'Open',
                                                        icon: ExternalLink,
                                                        href: `/contacts/${contact.id}`,
                                                    },
                                                    {
                                                        label: 'Edit',
                                                        icon: Pencil,
                                                        onSelect: () => setEditing(contact),
                                                    },
                                                    contact.email && {
                                                        label: 'Email',
                                                        icon: Mail,
                                                        href: `mailto:${contact.email}`,
                                                        external: true,
                                                    },
                                                    contact.phone && {
                                                        label: 'Call',
                                                        icon: Phone,
                                                        href: `tel:${contact.phone}`,
                                                        external: true,
                                                    },
                                                    {
                                                        label: 'Delete',
                                                        icon: Trash2,
                                                        destructive: true,
                                                        onSelect: () =>
                                                            router.delete(`/contacts/${contact.id}`, {
                                                                preserveScroll: true,
                                                            }),
                                                        confirm: {
                                                            title: `Delete ${fullName(contact)}?`,
                                                            description:
                                                                'They move to Settings, Deleted, where you can restore them.',
                                                            confirmLabel: 'Delete',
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
                    <Pagination page={contacts} />
                </div>
                <BulkBar
                    entity="contact"
                    selected={selection.selected}
                    onDone={selection.clear}
                    members={lookups.members}
                    tags={extras.tags}
                />
            </div>
            <Dialog open={editing !== null} onClose={() => setEditing(null)} title="Edit contact" side>
                {editing && <ContactForm lookups={lookups} contact={editing} onDone={() => setEditing(null)} />}
            </Dialog>
            <Dialog open={creating} onClose={() => setCreating(false)} title="New contact" side>
                {creating && <ContactForm lookups={lookups} onDone={() => setCreating(false)} />}
            </Dialog>
        </>
    );
}
