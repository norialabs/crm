import { Head, Link, router, useForm } from '@inertiajs/react';
import { ExternalLink, Globe, Mail, Pencil, Phone, Plus, Trash2, X } from 'lucide-react';
import { useState } from 'react';
import { CommissionLedger } from '@/components/commissions';
import { ContactForm, DealForm, PartnerForm, partnerTone } from '@/components/forms';
import {
    ActionsTd,
    ActionsTh,
    Badge,
    Button,
    ConfirmButton,
    Dialog,
    Empty,
    Field,
    FieldAction,
    Input,
    PageHeader,
    Panel,
    Readout,
    ReadoutGrid,
    RowActions,
    Select,
    StatusBadge,
    Table,
    Td,
    Th,
} from '@/components/ui';
import { date, fullName, money, percent, plural } from '@/lib/format';
import { useTenant } from '@/layouts';
import { RecordPage } from '@/components/records';
import type { Extras, Activity, Commission, Contact, Deal, Lookups, Partner, PartnerFigures, Product } from '@/types';

interface Authorization {
    id: string;
    product_id: string;
    commission_bps: number | null;
    product: Product;
}

interface Props {
    extras: Extras;
    partner: Partner;
    figures: PartnerFigures;
    authorized: Authorization[];
    deals: Deal[];
    commissions: Commission[];
    contacts: Contact[];
    activities: Activity[];
    lookups: Lookups;
    portal_users: Array<{ id: string; name: string; email: string; last_signed_in_at: string | null }>;
    registrations: Array<{
        id: string;
        company_name: string;
        contact_name: string;
        contact_email: string | null;
        estimated_value_minor: number;
        currency: string;
        expected_close_on: string | null;
        notes: string | null;
        status: 'pending' | 'approved' | 'rejected';
        decision_note: string | null;
        deal_id: string | null;
        created_at: string;
        portal_user?: { name: string };
    }>;
}

export default function PartnerShow(props: Props) {
    const { partner, figures, deals, contacts, activities, lookups, extras } = props;
    const tenant = useTenant();
    const [sheet, setSheet] = useState<'edit' | 'deal' | 'contact' | null>(null);

    return (
        <>
            <Head title={partner.name} />
            <PageHeader
                eyebrow={<Link href={'/partners'}>Partners</Link>}
                title={
                    <span className="flex items-center gap-3">
                        {partner.name} <Badge tone={partnerTone(partner.status)}>{partner.status}</Badge>
                    </span>
                }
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
                                    onSelect: () => router.delete(`/partners/${partner.id}`),
                                    confirm: {
                                        title: `Delete ${partner.name}?`,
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
                    <span>
                        Default rate <span className="figure text-foreground">{percent(partner.commission_bps)}</span>
                    </span>
                    {partner.owner && <span>Managed by {partner.owner.name}</span>}
                    {partner.joined_on && <span>Partner since {date(partner.joined_on)}</span>}
                    {partner.website && (
                        <a
                            href={partner.website}
                            target="_blank"
                            rel="noreferrer"
                            className="flex items-center gap-1.5 hover:text-primary"
                        >
                            <Globe className="size-3.5" /> {partner.website.replace(/^https?:\/\//, '')}
                        </a>
                    )}
                    {partner.email && (
                        <a href={`mailto:${partner.email}`} className="flex items-center gap-1.5 hover:text-primary">
                            <Mail className="size-3.5" /> {partner.email}
                        </a>
                    )}
                    {partner.phone && (
                        <a
                            href={`tel:${partner.phone}`}
                            className="figure flex items-center gap-1.5 hover:text-primary"
                        >
                            <Phone className="size-3.5" /> {partner.phone}
                        </a>
                    )}
                </div>
            </PageHeader>

            <RecordPage
                entity="partner"
                phone={partner.phone}
                id={partner.id}
                extras={extras}
                lookups={lookups}
                activities={activities}
                links={{ partner_id: partner.id }}
                side={
                    <>
                        <PortalPanel
                            partnerId={partner.id}
                            users={props.portal_users}
                            registrations={props.registrations}
                        />
                        <Authorized partner={partner} authorized={props.authorized} lookups={lookups} />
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
                        {partner.notes && (
                            <Panel title="Notes">
                                <p className="text-sm whitespace-pre-line text-muted-foreground">{partner.notes}</p>
                            </Panel>
                        )}
                    </>
                }
                main={
                    <>
                        <ReadoutGrid columns={5}>
                            <Readout
                                label="Open pipeline"
                                value={money(figures.open_value_minor, tenant.currency, { compact: true })}
                                detail={plural(figures.open_deals, 'deal')}
                            />
                            <Readout
                                label="Won"
                                value={money(figures.won_value_minor, tenant.currency, { compact: true })}
                                detail={plural(figures.won_deals, 'deal')}
                                tone="success"
                            />
                            <Readout
                                label="Commission owed"
                                value={money(figures.unpaid_commission_minor, tenant.currency)}
                                tone={figures.unpaid_commission_minor > 0 ? 'warning' : undefined}
                            />
                            <Readout
                                label="Commission paid"
                                value={money(figures.paid_commission_minor, tenant.currency)}
                            />
                            <Readout label="Products" value={props.authorized.length} detail="Authorized to resell" />
                        </ReadoutGrid>
                        <Panel title="Deals they brought in" flush>
                            {deals.length === 0 ? (
                                <Empty title="No deals yet">Register the deals this partner brings to you.</Empty>
                            ) : (
                                <Table>
                                    <thead>
                                        <tr>
                                            <Th>Deal</Th>
                                            <Th>Stage</Th>
                                            <Th>Status</Th>
                                            <Th align="right">Value</Th>
                                            <ActionsTh />
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {deals.map((deal) => (
                                            <tr key={deal.id} className="hover:bg-accent/60">
                                                <Td>
                                                    <Link
                                                        href={`/deals/${deal.id}`}
                                                        className="font-medium hover:text-primary"
                                                    >
                                                        {deal.title}
                                                    </Link>
                                                    <span className="block text-xs text-muted-foreground">
                                                        {deal.organization?.name ?? '-'}
                                                    </span>
                                                </Td>
                                                <Td className="text-muted-foreground">{deal.pipeline_stage?.name}</Td>
                                                <Td>
                                                    <StatusBadge status={deal.status} />
                                                </Td>
                                                <Td align="right" className="figure">
                                                    {money(deal.value_minor, deal.currency)}
                                                </Td>
                                                <ActionsTd>
                                                    <RowActions
                                                        label={`Actions for ${deal.title}`}
                                                        actions={[
                                                            {
                                                                label: 'Open deal',
                                                                icon: ExternalLink,
                                                                href: `/deals/${deal.id}`,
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
                        <CommissionLedger commissions={props.commissions} />
                    </>
                }
            />

            <Dialog open={sheet === 'edit'} onClose={() => setSheet(null)} title="Edit partner" side>
                {sheet === 'edit' && (
                    <PartnerForm members={lookups.members} partner={partner} onDone={() => setSheet(null)} />
                )}
            </Dialog>
            <Dialog open={sheet === 'deal'} onClose={() => setSheet(null)} title="Register a partner deal" side>
                {sheet === 'deal' && (
                    <DealForm lookups={lookups} partnerId={partner.id} onDone={() => setSheet(null)} />
                )}
            </Dialog>
            <Dialog open={sheet === 'contact'} onClose={() => setSheet(null)} title="New contact" side>
                {sheet === 'contact' && (
                    <ContactForm lookups={lookups} partnerId={partner.id} onDone={() => setSheet(null)} />
                )}
            </Dialog>
        </>
    );
}

function Authorized({
    partner,
    authorized,
    lookups,
}: {
    partner: Partner;
    authorized: Authorization[];
    lookups: Lookups;
}) {
    const form = useForm({ product_id: '', commission_percent: '' });
    const available = lookups.products.filter(
        (product) => !authorized.some((entry) => entry.product_id === product.id),
    );

    return (
        <Panel title="Products they resell" flush>
            {authorized.length === 0 ? (
                <Empty title="None yet">Authorize the products this partner may sell.</Empty>
            ) : (
                <ul>
                    {authorized.map((entry) => (
                        <li
                            key={entry.id}
                            className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                        >
                            <div className="min-w-0 flex-1">
                                <p className="truncate text-sm">{entry.product.name}</p>
                                <p className="figure text-[11px] text-muted-foreground">
                                    {entry.commission_bps === null
                                        ? `default ${percent(partner.commission_bps)}`
                                        : `${percent(entry.commission_bps)} on this product`}
                                </p>
                            </div>
                            <ConfirmButton
                                icon={<X />}
                                aria-label="Remove product"
                                onConfirm={() =>
                                    router.delete(`/partners/${partner.id}/products/${entry.id}`, {
                                        preserveScroll: true,
                                    })
                                }
                            />
                        </li>
                    ))}
                </ul>
            )}
            {available.length > 0 && (
                <form
                    className="grid grid-cols-[1fr_5.5rem_auto] items-start gap-2 border-t p-3"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.transform((data) => ({ ...data, commission_percent: data.commission_percent || null }));
                        form.post(`/partners/${partner.id}/products`, {
                            preserveScroll: true,
                            onSuccess: () => form.reset(),
                        });
                    }}
                >
                    <Field label="Product" error={form.errors.product_id}>
                        <Select
                            value={form.data.product_id}
                            onChange={(event) => form.setData('product_id', event.target.value)}
                        >
                            <option value="">Choose</option>
                            {available.map((product) => (
                                <option key={product.id} value={product.id}>
                                    {product.label}
                                </option>
                            ))}
                        </Select>
                    </Field>
                    <Field label="Rate %" error={form.errors.commission_percent}>
                        <Input
                            inputMode="decimal"
                            className="figure"
                            placeholder={String(partner.commission_bps / 100)}
                            value={form.data.commission_percent}
                            onChange={(event) => form.setData('commission_percent', event.target.value)}
                        />
                    </Field>
                    <FieldAction>
                        <Button
                            type="submit"
                            tone="primary"
                            icon={<Plus />}
                            loading={form.processing}
                            disabled={!form.data.product_id}
                        >
                            Add
                        </Button>
                    </FieldAction>
                </form>
            )}
        </Panel>
    );
}

function PortalPanel({
    partnerId,
    users,
    registrations,
}: {
    partnerId: string;
    users: Props['portal_users'];
    registrations: Props['registrations'];
}) {
    const [inviting, setInviting] = useState(false);
    const invite = useForm({ name: '', email: '' });
    const pending = registrations.filter((registration) => registration.status === 'pending');

    return (
        <Panel
            title="Partner portal"
            flush
            note={pending.length > 0 ? `${pending.length} to review` : undefined}
            actions={
                <Button size="sm" icon={<Plus />} onClick={() => setInviting(true)}>
                    Invite
                </Button>
            }
        >
            {registrations.length > 0 && (
                <ul className="border-b">
                    {registrations.map((registration) => (
                        <li key={registration.id} className="border-b border-rule px-4 py-2.5 last:border-0">
                            <p className="flex items-center justify-between gap-2 text-sm">
                                <span className="truncate font-medium">{registration.company_name}</span>
                                <Badge
                                    tone={
                                        registration.status === 'approved'
                                            ? 'success'
                                            : registration.status === 'rejected'
                                              ? 'destructive'
                                              : 'primary'
                                    }
                                >
                                    {registration.status}
                                </Badge>
                            </p>
                            <p className="text-xs text-muted-foreground">
                                {registration.contact_name}
                                {registration.contact_email && ` - ${registration.contact_email}`}
                                {registration.estimated_value_minor > 0 &&
                                    ` - ${money(registration.estimated_value_minor, registration.currency)}`}
                                {registration.portal_user && ` - from ${registration.portal_user.name}`}
                            </p>
                            {registration.notes && (
                                <p className="mt-1 text-xs whitespace-pre-line">{registration.notes}</p>
                            )}
                            {registration.status === 'pending' && (
                                <div className="mt-2 flex gap-2">
                                    <Button
                                        size="sm"
                                        tone="primary"
                                        onClick={() =>
                                            router.put(
                                                `/registrations/${registration.id}`,
                                                { decision: 'approve' },
                                                { preserveScroll: true },
                                            )
                                        }
                                    >
                                        Approve
                                    </Button>
                                    <ConfirmButton
                                        confirmLabel="Decline"
                                        onConfirm={() =>
                                            router.put(
                                                `/registrations/${registration.id}`,
                                                { decision: 'reject' },
                                                { preserveScroll: true },
                                            )
                                        }
                                    >
                                        Decline
                                    </ConfirmButton>
                                </div>
                            )}
                            {registration.deal_id && (
                                <Link
                                    href={`/deals/${registration.deal_id}`}
                                    className="text-xs text-primary hover:underline"
                                >
                                    Open the deal
                                </Link>
                            )}
                        </li>
                    ))}
                </ul>
            )}
            {users.length === 0 ? (
                <p className="px-4 py-3 text-sm text-muted-foreground">
                    Invite the partner's people to register deals and see their commission.
                </p>
            ) : (
                <ul>
                    {users.map((user) => (
                        <li
                            key={user.id}
                            className="flex items-center gap-2 border-b border-rule px-4 py-2.5 last:border-0"
                        >
                            <div className="min-w-0 flex-1">
                                <p className="truncate text-sm">{user.name}</p>
                                <p className="truncate text-xs text-muted-foreground">{user.email}</p>
                            </div>
                            <ConfirmButton
                                icon={<Trash2 />}
                                aria-label={`Remove ${user.name}`}
                                onConfirm={() => router.delete(`/portal-users/${user.id}`, { preserveScroll: true })}
                            />
                        </li>
                    ))}
                </ul>
            )}
            <Dialog open={inviting} onClose={() => setInviting(false)} title="Invite to the partner portal">
                <form
                    className="space-y-3"
                    onSubmit={(event) => {
                        event.preventDefault();
                        invite.post(`/partners/${partnerId}/portal-users`, {
                            preserveScroll: true,
                            onSuccess: () => {
                                invite.reset();
                                setInviting(false);
                            },
                        });
                    }}
                >
                    <Field label="Name" error={invite.errors.name}>
                        <Input
                            placeholder="Wanjiku Mwangi"
                            autoFocus
                            value={invite.data.name}
                            onChange={(event) => invite.setData('name', event.target.value)}
                        />
                    </Field>
                    <Field label="Email" error={invite.errors.email}>
                        <Input
                            placeholder="name@partner.co.ke"
                            type="email"
                            value={invite.data.email}
                            onChange={(event) => invite.setData('email', event.target.value)}
                        />
                    </Field>
                    <div className="flex justify-end">
                        <Button type="submit" tone="primary" loading={invite.processing}>
                            Send invitation
                        </Button>
                    </div>
                </form>
            </Dialog>
        </Panel>
    );
}
