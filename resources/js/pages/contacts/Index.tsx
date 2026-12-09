import { Head, Link, router } from '@inertiajs/react';
import { Copy, ExternalLink, Mail, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { ContactForm } from '@/components/forms';
import { BulkBar, HotToggle, ListTools, ScoreBadge, SelectBox, TagChips, useSelection } from '@/components/records';
import { ExportMenu, ImportButton } from '@/components/transfer';
import {
    ActionsTd,
    ActionsTh,
    Button,
    ButtonLink,
    ClearFilters,
    ColumnsMenu,
    Combobox,
    Dialog,
    Empty,
    Field,
    InlineSelect,
    PageHeader,
    Pagination,
    RowActions,
    SearchInput,
    SortTh,
    Table,
    Td,
    Th,
    useColumns,
    useListQuery,
} from '@/components/ui';
import { useOpenOnNew, useTenant } from '@/layouts';
import { count, date, fullName } from '@/lib/format';
import type { Contact, ListExtras, Lookups, Paginated } from '@/types';
import { phoneActions, PhoneLinks } from '@/components/messages';

interface Props {
    contacts: Paginated<Contact>;
    lookups: Lookups;
    filters: {
        q: string | null;
        owner: string | null;
        tag: string | null;
        field: string | null;
        value: string | null;
        hot: boolean;
    };
    extras: ListExtras;
}

export default function ContactsIndex({ contacts, lookups, filters, extras }: Props) {
    const tenant = useTenant();
    const selection = useSelection(contacts.data.map((contact) => contact.id));
    const [creating, setCreating] = useState(false);
    const [editing, setEditing] = useState<Contact | null>(null);
    useOpenOnNew(() => setCreating(true));
    const { visit } = useListQuery();
    const picker = useColumns('contacts', [
        { key: 'company', label: 'Works at' },
        { key: 'email', label: 'Email' },
        { key: 'phone', label: 'Phone' },
        { key: 'owner', label: 'Owner' },
        { key: 'score', label: 'Score' },
        { key: 'created', label: 'Added' },
    ]);
    const shows = picker.shows;
    const navigate = (changes: Partial<Props['filters']>) => visit(changes, { replace: true });
    const ownerLabel = lookups.members.find((member) => member.id === filters.owner)?.label;
    const chips = [
        ...(ownerLabel
            ? [{ key: 'owner', label: `Owner: ${ownerLabel}`, onClear: () => navigate({ owner: null }) }]
            : []),
        ...(filters.hot ? [{ key: 'hot', label: 'Score 60+', onClear: () => navigate({ hot: false }) }] : []),
    ];

    return (
        <>
            <Head title="Contacts" />
            <PageHeader
                collapsible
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
                <div className="flex flex-wrap items-center gap-2">
                    <SearchInput placeholder="Search contacts" />
                    <ListTools
                        entity="contact"
                        extras={extras}
                        filters={filters}
                        onChange={navigate}
                        chips={chips}
                        extraCount={chips.length}
                    >
                        <Field label="Owner">
                            <Combobox
                                choices={lookups.members}
                                value={filters.owner}
                                placeholder="Any owner"
                                onChange={(owner) => navigate({ owner })}
                            />
                        </Field>
                        <div>
                            <HotToggle hot={!!filters.hot} onChange={(hot) => navigate({ hot: hot ?? undefined })} />
                        </div>
                    </ListTools>
                    <ClearFilters keys={['q', 'owner', 'tag', 'field', 'value', 'hot']} />
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    <div className="flex items-center justify-between gap-2 border-b px-4 py-1.5">
                        <span className="figure text-xs text-muted-foreground">
                            {count(contacts.total)} {contacts.total === 1 ? 'contact' : 'contacts'}
                        </span>
                        <ColumnsMenu picker={picker} />
                    </div>
                    {contacts.data.length === 0 ? (
                        <Empty
                            title={
                                filters.q || filters.owner || filters.tag || filters.field || filters.hot
                                    ? 'No contacts match'
                                    : 'No contacts yet'
                            }
                        >
                            The people you talk to, and the companies they work at.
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
                                    {shows('company') && <SortTh column="company">Works at</SortTh>}
                                    {shows('email') && <SortTh column="email">Email</SortTh>}
                                    {shows('phone') && <SortTh column="phone">Phone</SortTh>}
                                    {shows('owner') && <SortTh column="owner">Owner</SortTh>}
                                    {shows('score') && (
                                        <SortTh column="score" align="right" first="desc">
                                            Score
                                        </SortTh>
                                    )}
                                    {shows('created') && (
                                        <SortTh column="created" align="right" first="desc">
                                            Added
                                        </SortTh>
                                    )}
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
                                        <Td className="min-w-56">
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
                                        {shows('company') && (
                                            <Td
                                                label="Company"
                                                className="text-muted-foreground"
                                                empty={!contact.company && !(tenant.partners && contact.partner)}
                                            >
                                                {contact.company?.name ??
                                                    (tenant.partners ? contact.partner?.name : null) ??
                                                    '-'}
                                            </Td>
                                        )}
                                        {shows('email') && (
                                            <Td label="Email" className="figure text-xs" empty={!contact.email}>
                                                {contact.email ?? '-'}
                                            </Td>
                                        )}
                                        {shows('phone') && (
                                            <Td label="Phone" className="figure text-xs" empty={!contact.phone}>
                                                {contact.phone ? (
                                                    <span className="inline-flex items-center gap-1.5">
                                                        {contact.phone}
                                                        <PhoneLinks
                                                            phone={contact.phone}
                                                            target={{
                                                                entity: 'contact',
                                                                id: contact.id,
                                                                name: fullName(contact),
                                                            }}
                                                        />
                                                    </span>
                                                ) : (
                                                    '-'
                                                )}
                                            </Td>
                                        )}
                                        {shows('owner') && (
                                            <Td label="Owner">
                                                <InlineSelect
                                                    label={`Owner of ${fullName(contact)}`}
                                                    value={contact.owner_id}
                                                    choices={lookups.members}
                                                    onChange={(owner_id) =>
                                                        router.post(
                                                            '/bulk',
                                                            {
                                                                entity: 'contact',
                                                                action: 'owner',
                                                                ids: [contact.id],
                                                                owner_id,
                                                            },
                                                            { preserveScroll: true },
                                                        )
                                                    }
                                                >
                                                    {contact.owner?.name ?? '-'}
                                                </InlineSelect>
                                            </Td>
                                        )}
                                        {shows('score') && (
                                            <Td
                                                label="Score"
                                                align="right"
                                                empty={contact.score === null || contact.score === undefined}
                                            >
                                                <ScoreBadge score={contact.score} reasons={contact.score_reasons} />
                                            </Td>
                                        )}
                                        {shows('created') && (
                                            <Td
                                                label="Added"
                                                align="right"
                                                className="figure text-xs whitespace-nowrap text-muted-foreground"
                                            >
                                                {date(contact.created_at, tenant.timezone)}
                                            </Td>
                                        )}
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
                                                    ...phoneActions(contact.phone, {
                                                        entity: 'contact',
                                                        id: contact.id,
                                                        name: fullName(contact),
                                                    }),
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
            <Dialog open={editing !== null} onClose={() => setEditing(null)} title="Edit contact">
                {editing && <ContactForm lookups={lookups} contact={editing} onDone={() => setEditing(null)} />}
            </Dialog>
            <Dialog open={creating} onClose={() => setCreating(false)} title="New contact">
                {creating && <ContactForm lookups={lookups} onDone={() => setCreating(false)} />}
            </Dialog>
        </>
    );
}
