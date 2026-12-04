import { Head, Link, router } from '@inertiajs/react';
import { Globe, Mail, MapPin, Pencil, Phone, Plus, Sparkles, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { ContactForm, DealForm, OrganizationForm } from '@/components/forms';
import {
    Button,
    Dialog,
    Empty,
    PageHeader,
    Panel,
    Readout,
    ReadoutGrid,
    RowActions,
    StatusBadge,
} from '@/components/ui';
import { fullName, money } from '@/lib/format';
import { useTenant } from '@/layouts';
import { RecordPage } from '@/components/records';
import type { Extras, Activity, Contact, Deal, Lookups, Organization } from '@/types';

interface Props {
    extras: Extras;
    organization: Organization;
    contacts: Contact[];
    deals: Deal[];
    activities: Activity[];
    lookups: Lookups;
}

export default function OrganizationShow({ organization, contacts, deals, activities, lookups, extras }: Props) {
    const tenant = useTenant();
    const [sheet, setSheet] = useState<'edit' | 'deal' | 'contact' | null>(null);
    const sum = (status: Deal['status']) =>
        deals.filter((deal) => deal.status === status).reduce((total, deal) => total + deal.value_minor, 0);

    return (
        <>
            <Head title={organization.name} />
            <PageHeader
                eyebrow={<Link href={'/organizations'}>Organizations</Link>}
                title={organization.name}
                actions={
                    <>
                        <Button tone="primary" icon={<Plus />} onClick={() => setSheet('deal')}>
                            New deal
                        </Button>
                        <RowActions
                            variant="page"
                            actions={[
                                { label: 'Edit', icon: Pencil, onSelect: () => setSheet('edit') },
                                {
                                    label: 'Delete',
                                    icon: Trash2,
                                    destructive: true,
                                    onSelect: () => router.delete(`/organizations/${organization.id}`),
                                    confirm: {
                                        title: `Delete ${organization.name}?`,
                                        description: 'It moves to Settings, Deleted, where you can restore it.',
                                        confirmLabel: 'Delete',
                                    },
                                },
                            ]}
                        />
                        {organization.website && (
                            <Button
                                tone="ghost"
                                icon={<Sparkles />}
                                onClick={() =>
                                    router.post(
                                        `/organizations/${organization.id}/enrichment`,
                                        {},
                                        { preserveScroll: true },
                                    )
                                }
                            >
                                Fill from website
                            </Button>
                        )}
                    </>
                }
            >
                <div className="flex flex-wrap gap-x-5 gap-y-1 text-sm text-muted-foreground">
                    {organization.website && (
                        <a
                            href={organization.website}
                            target="_blank"
                            rel="noreferrer"
                            className="flex items-center gap-1.5 hover:text-primary"
                        >
                            <Globe className="size-3.5" /> {organization.website.replace(/^https?:\/\//, '')}
                        </a>
                    )}
                    {organization.email && (
                        <a
                            href={`mailto:${organization.email}`}
                            className="flex items-center gap-1.5 hover:text-primary"
                        >
                            <Mail className="size-3.5" /> {organization.email}
                        </a>
                    )}
                    {organization.phone && (
                        <a
                            href={`tel:${organization.phone}`}
                            className="figure flex items-center gap-1.5 hover:text-primary"
                        >
                            <Phone className="size-3.5" /> {organization.phone}
                        </a>
                    )}
                    {(organization.city || organization.country) && (
                        <span className="flex items-center gap-1.5">
                            <MapPin className="size-3.5" />{' '}
                            {[organization.city, organization.country].filter(Boolean).join(', ')}
                        </span>
                    )}
                </div>
            </PageHeader>

            <RecordPage
                entity="organization"
                id={organization.id}
                extras={extras}
                lookups={lookups}
                activities={activities}
                links={{ organization_id: organization.id }}
                side={
                    <>
                        <Panel
                            title="People"
                            flush
                            actions={
                                <Button size="sm" icon={<Plus />} onClick={() => setSheet('contact')}>
                                    Add
                                </Button>
                            }
                        >
                            {contacts.length === 0 ? (
                                <Empty title="No contacts yet" />
                            ) : (
                                <ul>
                                    {contacts.map((contact) => (
                                        <li key={contact.id} className="border-b border-rule px-4 py-2.5 last:border-0">
                                            <Link
                                                href={`/contacts/${contact.id}`}
                                                className="text-sm hover:text-primary"
                                            >
                                                {fullName(contact)}
                                            </Link>
                                            <p className="text-xs text-muted-foreground">
                                                {[contact.job_title, contact.email ?? contact.phone]
                                                    .filter(Boolean)
                                                    .join(' - ') || '-'}
                                            </p>
                                        </li>
                                    ))}
                                </ul>
                            )}
                        </Panel>
                        {organization.notes && (
                            <Panel title="Notes">
                                <p className="text-sm whitespace-pre-line text-muted-foreground">
                                    {organization.notes}
                                </p>
                            </Panel>
                        )}
                    </>
                }
                main={
                    <>
                        <ReadoutGrid columns={3}>
                            <Readout label="Open" value={money(sum('open'), tenant.currency, { compact: true })} />
                            <Readout
                                label="Won"
                                value={money(sum('won'), tenant.currency, { compact: true })}
                                tone="success"
                            />
                            <Readout label="Lost" value={money(sum('lost'), tenant.currency, { compact: true })} />
                        </ReadoutGrid>
                        <Panel title="Deals" flush>
                            {deals.length === 0 ? (
                                <Empty title="No deals yet" />
                            ) : (
                                <ul>
                                    {deals.map((deal) => (
                                        <li
                                            key={deal.id}
                                            className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                                        >
                                            <div className="min-w-0 flex-1">
                                                <Link
                                                    href={`/deals/${deal.id}`}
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
                    </>
                }
            />

            <Dialog open={sheet === 'edit'} onClose={() => setSheet(null)} title="Edit organization" side>
                <OrganizationForm members={lookups.members} organization={organization} onDone={() => setSheet(null)} />
            </Dialog>
            <Dialog open={sheet === 'deal'} onClose={() => setSheet(null)} title="New deal" side>
                {sheet === 'deal' && (
                    <DealForm lookups={lookups} organizationId={organization.id} onDone={() => setSheet(null)} />
                )}
            </Dialog>
            <Dialog open={sheet === 'contact'} onClose={() => setSheet(null)} title="New contact" side>
                {sheet === 'contact' && (
                    <ContactForm lookups={lookups} organizationId={organization.id} onDone={() => setSheet(null)} />
                )}
            </Dialog>
        </>
    );
}
