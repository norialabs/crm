import { Head, Link, router } from '@inertiajs/react';
import { Globe, Mail, MapPin, Pencil, Phone, Plus, Sparkles, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { ContactForm, DealForm, CompanyForm } from '@/components/forms';
import {
    Button,
    ButtonLink,
    Dialog,
    Empty,
    PageHeader,
    Panel,
    Readout,
    ReadoutGrid,
    RowActions,
} from '@/components/ui';
import { dateTime, fullName, money } from '@/lib/format';
import { useTenant } from '@/layouts';
import { RecordDeals, RecordPage, contactActions } from '@/components/records';
import type { Extras, Activity, Contact, Deal, Lookups, Company } from '@/types';
import { PhoneLinks } from '@/components/messages';

interface Props {
    extras: Extras;
    company: Company;
    contacts: Contact[];
    deals: Deal[];
    activities: Activity[];
    lookups: Lookups;
}

export default function Companieshow({ company, contacts, deals, activities, lookups, extras }: Props) {
    const tenant = useTenant();
    const [sheet, setSheet] = useState<'edit' | 'deal' | 'contact' | null>(null);
    const [enriching, setEnriching] = useState(false);
    const sum = (status: Deal['status']) =>
        deals.filter((deal) => deal.status === status).reduce((total, deal) => total + deal.base_value_minor, 0);

    return (
        <>
            <Head title={company.name} />
            <PageHeader
                eyebrow={<Link href={'/companies'}>Companies</Link>}
                title={company.name}
                actions={
                    <>
                        {company.website && (
                            <Button
                                tone="ghost"
                                icon={<Sparkles />}
                                loading={enriching}
                                onClick={() =>
                                    router.post(
                                        `/companies/${company.id}/enrichment`,
                                        {},
                                        {
                                            preserveScroll: true,
                                            onStart: () => setEnriching(true),
                                            onFinish: () => setEnriching(false),
                                        },
                                    )
                                }
                            >
                                Fill from website
                            </Button>
                        )}
                        <ButtonLink href={`/outreach?company=${company.id}`}>Outreach</ButtonLink>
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
                                    onSelect: () => router.delete(`/companies/${company.id}`),
                                    confirm: {
                                        title: `Delete ${company.name}?`,
                                        description: 'It moves to Settings, Deleted, where you can restore it.',
                                        confirmLabel: 'Delete',
                                    },
                                },
                            ]}
                        />
                    </>
                }
            >
                <div className="flex flex-wrap gap-x-5 gap-y-1 text-sm text-muted-foreground">
                    {company.website && (
                        <a
                            href={company.website.startsWith('http') ? company.website : `https://${company.website}`}
                            target="_blank"
                            rel="noreferrer"
                            className="flex items-center gap-1.5 hover:text-primary"
                        >
                            <Globe className="size-3.5" /> {company.website.replace(/^https?:\/\//, '')}
                        </a>
                    )}
                    {company.email && (
                        <a href={`mailto:${company.email}`} className="flex items-center gap-1.5 hover:text-primary">
                            <Mail className="size-3.5" /> {company.email}
                        </a>
                    )}
                    {company.phone && (
                        <span className="flex items-center gap-1.5">
                            <a
                                href={`tel:${company.phone}`}
                                className="figure flex items-center gap-1.5 hover:text-primary"
                            >
                                <Phone className="size-3.5" /> {company.phone}
                            </a>
                            <PhoneLinks
                                phone={company.phone}
                                target={{ entity: 'company', id: company.id, name: company.name }}
                            />
                        </span>
                    )}
                    {(company.city || company.country) && (
                        <span className="flex items-center gap-1.5">
                            <MapPin className="size-3.5" /> {[company.city, company.country].filter(Boolean).join(', ')}
                        </span>
                    )}
                </div>
            </PageHeader>

            <RecordPage
                entity="company"
                name={company.name}
                phone={company.phone}
                id={company.id}
                extras={extras}
                lookups={lookups}
                activities={activities}
                links={{ company_id: company.id }}
                side={
                    <>
                        {(company.discovery_source_url || company.phone_source_url || company.email_source_url) && (
                            <Panel title="Research sources">
                                <ul className="space-y-2 text-sm">
                                    {[
                                        ['Business listing', company.discovery_source_url, company.discovered_at],
                                        ['Phone', company.phone_source_url, company.phone_source_at],
                                        ['Email', company.email_source_url, company.email_source_at],
                                    ].map(
                                        ([label, source, checkedAt]) =>
                                            source && (
                                                <li key={label} className="flex flex-wrap justify-between gap-1">
                                                    <a
                                                        href={source}
                                                        className="text-primary underline"
                                                        target="_blank"
                                                        rel="noreferrer"
                                                    >
                                                        {label}
                                                        {source.startsWith('https://www.openstreetmap.org/') &&
                                                            ' - OpenStreetMap contributors'}
                                                    </a>
                                                    {checkedAt && (
                                                        <span className="text-xs text-muted-foreground">
                                                            {dateTime(checkedAt)}
                                                        </span>
                                                    )}
                                                </li>
                                            ),
                                    )}
                                </ul>
                            </Panel>
                        )}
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
                                        <li
                                            key={contact.id}
                                            className="flex items-center gap-2 border-b border-rule py-2.5 pr-2 pl-4 last:border-0"
                                        >
                                            <div className="min-w-0 flex-1">
                                                <Link
                                                    href={`/contacts/${contact.id}`}
                                                    className="text-sm hover:text-primary"
                                                >
                                                    {fullName(contact)}
                                                </Link>
                                                <p className="truncate text-xs text-muted-foreground">
                                                    {[contact.job_title, contact.email ?? contact.phone]
                                                        .filter(Boolean)
                                                        .join(' - ') || '-'}
                                                </p>
                                            </div>
                                            <RowActions
                                                label={`Actions for ${fullName(contact)}`}
                                                actions={contactActions(contact)}
                                            />
                                        </li>
                                    ))}
                                </ul>
                            )}
                        </Panel>
                        {company.notes && (
                            <Panel title="Notes">
                                <p className="text-sm whitespace-pre-line text-muted-foreground">{company.notes}</p>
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
                        <RecordDeals deals={deals} empty="No deals yet" />
                    </>
                }
            />

            <Dialog open={sheet === 'edit'} onClose={() => setSheet(null)} title="Edit company">
                <CompanyForm members={lookups.members} company={company} onDone={() => setSheet(null)} />
            </Dialog>
            <Dialog open={sheet === 'deal'} onClose={() => setSheet(null)} title="New deal">
                {sheet === 'deal' && (
                    <DealForm lookups={lookups} companyId={company.id} onDone={() => setSheet(null)} />
                )}
            </Dialog>
            <Dialog open={sheet === 'contact'} onClose={() => setSheet(null)} title="New contact">
                {sheet === 'contact' && (
                    <ContactForm lookups={lookups} companyId={company.id} onDone={() => setSheet(null)} />
                )}
            </Dialog>
        </>
    );
}
