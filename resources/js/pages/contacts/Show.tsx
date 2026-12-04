import { Head, Link, router, useForm } from '@inertiajs/react';
import { Building2, Download, Handshake, Mail, Pencil, Phone, Plus, ShieldCheck, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { ContactForm, DealForm } from '@/components/forms';
import {
    Badge,
    Button,
    Dialog,
    Empty,
    Field,
    Input,
    PageHeader,
    Panel,
    RowActions,
    Select,
    StatusBadge,
} from '@/components/ui';
import { date, dateTime, fullName, money } from '@/lib/format';
import { useTenant } from '@/layouts';
import { RecordPage } from '@/components/records';
import type { Extras, Activity, Contact, Deal, Lookups } from '@/types';

interface Props {
    extras: Extras;
    sequences: Array<{ id: string; name: string }>;
    enrollments: Array<{
        id: string;
        status: string;
        step_position: number;
        next_run_at: string | null;
        stopped_reason: string | null;
        sequence?: { id: string; name: string };
    }>;
    contact: Contact;
    deals: Deal[];
    activities: Activity[];
    lookups: Lookups;
    consents: Array<{ channel: string; latest: Consent | null }>;
    consent_history: Consent[];
}

interface Consent {
    id: string;
    channel: string;
    status: 'granted' | 'withdrawn';
    basis: string;
    source: string;
    note: string | null;
    recorded_at: string;
    recorder?: { name: string };
}

const channelNames: Record<string, string> = { email: 'Email', whatsapp: 'WhatsApp', sms: 'SMS', phone: 'Phone calls' };
const basisNames: Record<string, string> = {
    consent: 'Consent',
    contract: 'Contract',
    legitimate_interest: 'Legitimate interest',
    legal_obligation: 'Legal obligation',
};

export default function ContactShow({
    contact,
    deals,
    activities,
    lookups,
    extras,
    sequences,
    enrollments,
    consents,
    consent_history,
}: Props) {
    const tenant = useTenant();
    const [sheet, setSheet] = useState<'edit' | 'deal' | null>(null);

    return (
        <>
            <Head title={fullName(contact)} />
            <PageHeader
                eyebrow={<Link href={'/contacts'}>Contacts</Link>}
                title={fullName(contact)}
                actions={
                    <>
                        <Button tone="primary" icon={<Plus />} onClick={() => setSheet('deal')}>
                            New deal
                        </Button>
                        <RowActions
                            variant="page"
                            actions={[
                                { label: 'Edit', icon: Pencil, onSelect: () => setSheet('edit') },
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
                                    onSelect: () => router.delete(`/contacts/${contact.id}`),
                                    confirm: {
                                        title: `Delete ${fullName(contact)}?`,
                                        description: 'They moves to Settings, Deleted, where you can restore them.',
                                        confirmLabel: 'Delete',
                                    },
                                },
                            ]}
                        />
                    </>
                }
            >
                <div className="flex flex-wrap gap-x-5 gap-y-1 text-sm text-muted-foreground">
                    {contact.job_title && <span>{contact.job_title}</span>}
                    {contact.organization && (
                        <Link
                            href={`/organizations/${contact.organization.id}`}
                            className="flex items-center gap-1.5 hover:text-primary"
                        >
                            <Building2 className="size-3.5" /> {contact.organization.name}
                        </Link>
                    )}
                    {tenant.partners && contact.partner && (
                        <Link
                            href={`/partners/${contact.partner.id}`}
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

            <RecordPage
                entity="contact"
                id={contact.id}
                extras={extras}
                lookups={lookups}
                activities={activities}
                links={{
                    contact_id: contact.id,
                    organization_id: contact.organization_id,
                    partner_id: contact.partner_id,
                }}
                side={
                    <>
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
                        {contact.notes && (
                            <Panel title="Notes">
                                <p className="text-sm whitespace-pre-line text-muted-foreground">{contact.notes}</p>
                            </Panel>
                        )}
                        <ConsentPanel contactId={contact.id} consents={consents} history={consent_history} />
                    </>
                }
                main={
                    <>
                        <SequencesPanel contactId={contact.id} sequences={sequences} enrollments={enrollments} />
                    </>
                }
            />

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

function SequencesPanel({
    contactId,
    sequences,
    enrollments,
}: {
    contactId: string;
    sequences: Props['sequences'];
    enrollments: Props['enrollments'];
}) {
    const tenant = useTenant();
    const [chosen, setChosen] = useState('');

    if (sequences.length === 0 && enrollments.length === 0) return null;

    return (
        <Panel title="Sequences" flush>
            {sequences.length > 0 && (
                <div className="flex gap-2 border-b px-4 py-3">
                    <Select dense value={chosen} onChange={(event) => setChosen(event.target.value)}>
                        <option value="">Pick a sequence</option>
                        {sequences.map((sequence) => (
                            <option key={sequence.id} value={sequence.id}>
                                {sequence.name}
                            </option>
                        ))}
                    </Select>
                    <Button
                        size="sm"
                        disabled={!chosen}
                        onClick={() =>
                            router.post(
                                `/sequences/${chosen}/enrollments`,
                                { contact_id: contactId },
                                { preserveScroll: true, onSuccess: () => setChosen('') },
                            )
                        }
                    >
                        Enroll
                    </Button>
                </div>
            )}
            <ul>
                {enrollments.map((enrollment) => (
                    <li
                        key={enrollment.id}
                        className="flex items-center gap-2 border-b border-rule px-4 py-2.5 last:border-0"
                    >
                        <div className="min-w-0 flex-1">
                            <p className="truncate text-sm">{enrollment.sequence?.name}</p>
                            <p className="text-xs text-muted-foreground">
                                {enrollment.status === 'active'
                                    ? `Step ${enrollment.step_position + 1}${enrollment.next_run_at ? `, next ${dateTime(enrollment.next_run_at, tenant.timezone)}` : ''}`
                                    : (enrollment.stopped_reason ?? enrollment.status)}
                            </p>
                        </div>
                        <Badge tone={enrollment.status === 'active' ? 'primary' : 'neutral'}>{enrollment.status}</Badge>
                        {enrollment.status === 'active' && (
                            <Button
                                size="sm"
                                tone="ghost"
                                onClick={() =>
                                    router.delete(`/enrollments/${enrollment.id}`, {
                                        preserveScroll: true,
                                    })
                                }
                            >
                                Stop
                            </Button>
                        )}
                    </li>
                ))}
            </ul>
        </Panel>
    );
}

function ConsentPanel({
    contactId,
    consents,
    history,
}: {
    contactId: string;
    consents: Props['consents'];
    history: Consent[];
}) {
    const tenant = useTenant();
    const [recording, setRecording] = useState<string | null>(null);
    const [erasing, setErasing] = useState(false);
    const [showHistory, setShowHistory] = useState(false);
    const canManage = tenant.role !== 'member';

    return (
        <Panel
            title="Privacy"
            flush
            actions={
                <a
                    href={`/contacts/${contactId}/personal-data`}
                    className="inline-flex h-8 items-center gap-1.5 rounded-md px-2.5 text-xs font-medium hover:bg-accent [&_svg]:size-3.5"
                    title="Download everything held about this person"
                >
                    <Download /> Export
                </a>
            }
        >
            <ul>
                {consents.map(({ channel, latest }) => (
                    <li key={channel} className="flex items-center gap-2 border-b border-rule px-4 py-2 last:border-0">
                        <div className="min-w-0 flex-1">
                            <p className="text-sm">{channelNames[channel]}</p>
                            <p className="truncate text-[11px] text-muted-foreground">
                                {latest
                                    ? `${basisNames[latest.basis]} - ${latest.source} - ${date(latest.recorded_at)}`
                                    : 'Nothing recorded'}
                            </p>
                        </div>
                        {latest && (
                            <Badge tone={latest.status === 'granted' ? 'success' : 'destructive'}>
                                {latest.status === 'granted' ? 'Granted' : 'Opted out'}
                            </Badge>
                        )}
                        <Button size="sm" tone="ghost" onClick={() => setRecording(channel)}>
                            Record
                        </Button>
                    </li>
                ))}
            </ul>
            <div className="flex items-center justify-between gap-2 border-t px-4 py-2">
                {history.length > 0 ? (
                    <button
                        type="button"
                        className="text-xs text-muted-foreground hover:text-foreground"
                        onClick={() => setShowHistory((open) => !open)}
                    >
                        {showHistory ? 'Hide history' : `History (${history.length})`}
                    </button>
                ) : (
                    <span />
                )}
                {canManage && (
                    <Button
                        size="sm"
                        tone="ghost"
                        icon={<Trash2 />}
                        className="text-destructive"
                        onClick={() => setErasing(true)}
                    >
                        Erase data
                    </Button>
                )}
            </div>
            {showHistory && (
                <ul className="border-t bg-muted/30">
                    {history.map((entry) => (
                        <li key={entry.id} className="px-4 py-2 text-xs">
                            <span className="font-medium">{channelNames[entry.channel]}</span>{' '}
                            {entry.status === 'granted' ? 'granted' : 'withdrawn'} - {entry.source}
                            <span className="block text-muted-foreground">
                                {dateTime(entry.recorded_at, tenant.timezone)}
                                {entry.recorder && ` by ${entry.recorder.name}`}
                                {entry.note && ` - ${entry.note}`}
                            </span>
                        </li>
                    ))}
                </ul>
            )}
            <Dialog
                open={recording !== null}
                onClose={() => setRecording(null)}
                title={`Record ${recording ? channelNames[recording] : ''} consent`}
            >
                {recording && (
                    <ConsentForm contactId={contactId} channel={recording} onDone={() => setRecording(null)} />
                )}
            </Dialog>
            <Dialog open={erasing} onClose={() => setErasing(false)} title="Erase this person's data">
                {erasing && <ErasureForm contactId={contactId} />}
            </Dialog>
        </Panel>
    );
}

function ConsentForm({ contactId, channel, onDone }: { contactId: string; channel: string; onDone: () => void }) {
    const form = useForm({ channel, status: 'granted', basis: 'consent', source: '', note: '' });

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) => ({ ...data, note: data.note || null }));
                form.post(`/contacts/${contactId}/consents`, { preserveScroll: true, onSuccess: onDone });
            }}
        >
            <div className="grid gap-3 sm:grid-cols-2">
                <Field label="Status" error={form.errors.status}>
                    <Select value={form.data.status} onChange={(event) => form.setData('status', event.target.value)}>
                        <option value="granted">Granted</option>
                        <option value="withdrawn">Withdrawn</option>
                    </Select>
                </Field>
                <Field label="Lawful basis" error={form.errors.basis}>
                    <Select value={form.data.basis} onChange={(event) => form.setData('basis', event.target.value)}>
                        {Object.entries(basisNames).map(([value, label]) => (
                            <option key={value} value={value}>
                                {label}
                            </option>
                        ))}
                    </Select>
                </Field>
            </div>
            <Field label="How you know" error={form.errors.source}>
                <Input
                    autoFocus
                    placeholder="Signed form, asked on a call"
                    value={form.data.source}
                    onChange={(event) => form.setData('source', event.target.value)}
                />
            </Field>
            <Field label="Note" error={form.errors.note}>
                <Input
                    placeholder="Optional detail"
                    value={form.data.note}
                    onChange={(event) => form.setData('note', event.target.value)}
                />
            </Field>
            <div className="flex justify-end">
                <Button type="submit" tone="primary" icon={<ShieldCheck />} loading={form.processing}>
                    Record
                </Button>
            </div>
        </form>
    );
}

function ErasureForm({ contactId }: { contactId: string }) {
    const form = useForm({ confirm: '', note: '' });

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) => ({ ...data, note: data.note || null }));
                form.delete(`/contacts/${contactId}/personal-data`);
            }}
        >
            <p className="text-sm text-muted-foreground">
                Their name, email, phone, notes, message bodies, files, tags and field values are removed for good, and
                the change history is blanked. Deals stay, without them. A record that the request was handled is kept.
            </p>
            <Field label="Why" error={form.errors.note}>
                <Input
                    placeholder="Requested by email"
                    value={form.data.note}
                    onChange={(event) => form.setData('note', event.target.value)}
                />
            </Field>
            <Field label="Type ERASE to confirm" error={form.errors.confirm}>
                <Input
                    placeholder="ERASE"
                    value={form.data.confirm}
                    onChange={(event) => form.setData('confirm', event.target.value)}
                />
            </Field>
            <div className="flex justify-end">
                <Button type="submit" tone="danger" disabled={form.data.confirm !== 'ERASE'} loading={form.processing}>
                    Erase
                </Button>
            </div>
        </form>
    );
}
