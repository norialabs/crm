import { Head, Link, router } from '@inertiajs/react';
import { Building2, Handshake, Mail, Pencil, Phone, Plus } from 'lucide-react';
import { useState } from 'react';
import { Composer, Timeline } from '@/components/activity';
import { ContactForm, DealForm } from '@/components/forms';
import { Button, ConfirmButton, Dialog, Empty, PageHeader, Panel, StatusBadge } from '@/components/ui';
import { fullName, money } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Activity, Contact, Deal, Lookups } from '@/types';

interface Props {
    contact: Contact;
    deals: Deal[];
    activities: Activity[];
    lookups: Lookups;
}

export default function ContactShow({ contact, deals, activities, lookups }: Props) {
    const tenant = useTenant();
    const [sheet, setSheet] = useState<'edit' | 'deal' | null>(null);

    return (
        <>
            <Head title={fullName(contact)} />
            <PageHeader
                eyebrow={<Link href={tenant.path('/contacts')}>Contacts</Link>}
                title={fullName(contact)}
                actions={
                    <>
                        <Button tone="primary" icon={<Plus className="size-4" />} onClick={() => setSheet('deal')}>
                            New deal
                        </Button>
                        <Button tone="ghost" icon={<Pencil className="size-4" />} onClick={() => setSheet('edit')}>
                            Edit
                        </Button>
                    </>
                }
            >
                <div className="flex flex-wrap gap-x-5 gap-y-1 text-sm text-muted-foreground">
                    {contact.job_title && <span>{contact.job_title}</span>}
                    {contact.organization && (
                        <Link
                            href={tenant.path(`/organizations/${contact.organization.id}`)}
                            className="flex items-center gap-1.5 hover:text-primary"
                        >
                            <Building2 className="size-3.5" /> {contact.organization.name}
                        </Link>
                    )}
                    {contact.partner && (
                        <Link
                            href={tenant.path(`/partners/${contact.partner.id}`)}
                            className="flex items-center gap-1.5 hover:text-primary"
                        >
                            <Handshake className="size-3.5" /> {contact.partner.name}
                        </Link>
                    )}
                    {contact.email && (
                        <a href={`mailto:${contact.email}`} className="flex items-center gap-1.5 hover:text-primary">
                            <Mail className="size-3.5" /> {contact.email}
                        </a>
                    )}
                    {contact.phone && (
                        <a
                            href={`tel:${contact.phone}`}
                            className="figure flex items-center gap-1.5 hover:text-primary"
                        >
                            <Phone className="size-3.5" /> {contact.phone}
                        </a>
                    )}
                </div>
            </PageHeader>

            <div className="grid gap-4 p-4 sm:p-6 xl:grid-cols-[1fr_24rem]">
                <div className="min-w-0 space-y-4">
                    <Panel title="Log activity">
                        <Composer
                            links={{
                                contact_id: contact.id,
                                organization_id: contact.organization_id,
                                partner_id: contact.partner_id,
                            }}
                            members={lookups.members}
                        />
                    </Panel>
                    <Panel title="Timeline">
                        <Timeline activities={activities} />
                    </Panel>
                </div>
                <aside className="space-y-4">
                    <Panel title="Deals" flush>
                        {deals.length === 0 ? (
                            <Empty title="Not on any deal" />
                        ) : (
                            <ul>
                                {deals.map((deal) => (
                                    <li
                                        key={deal.id}
                                        className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                                    >
                                        <div className="min-w-0 flex-1">
                                            <Link
                                                href={tenant.path(`/deals/${deal.id}`)}
                                                className="block truncate text-sm hover:text-primary"
                                            >
                                                {deal.title}
                                            </Link>
                                            <span className="text-xs text-muted-foreground">
                                                {deal.pipeline_stage?.name}
                                            </span>
                                        </div>
                                        <div className="text-right">
                                            <span className="figure block text-xs">
                                                {money(deal.value_minor, deal.currency, { compact: true })}
                                            </span>
                                            <StatusBadge status={deal.status} />
                                        </div>
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>
                    {contact.notes && (
                        <Panel title="Notes">
                            <p className="text-sm whitespace-pre-line text-muted-foreground">{contact.notes}</p>
                        </Panel>
                    )}
                    <div className="flex justify-end">
                        <ConfirmButton
                            confirmLabel="Delete contact"
                            onConfirm={() => router.delete(tenant.path(`/contacts/${contact.id}`))}
                        >
                            Delete
                        </ConfirmButton>
                    </div>
                </aside>
            </div>

            <Dialog open={sheet === 'edit'} onClose={() => setSheet(null)} title="Edit contact" side>
                {sheet === 'edit' && <ContactForm lookups={lookups} contact={contact} onDone={() => setSheet(null)} />}
            </Dialog>
            <Dialog open={sheet === 'deal'} onClose={() => setSheet(null)} title="New deal" side>
                {sheet === 'deal' && (
                    <DealForm
                        lookups={lookups}
                        contactId={contact.id}
                        organizationId={contact.organization_id ?? undefined}
                        onDone={() => setSheet(null)}
                    />
                )}
            </Dialog>
        </>
    );
}
