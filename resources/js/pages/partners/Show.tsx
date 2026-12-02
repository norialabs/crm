import { Head, Link, router, useForm } from '@inertiajs/react';
import { Globe, Mail, Pencil, Phone, Plus, X } from 'lucide-react';
import { useState } from 'react';
import { Composer, Timeline } from '@/components/activity';
import { CommissionLedger } from '@/components/commissions';
import { ContactForm, DealForm, PartnerForm, partnerTone } from '@/components/forms';
import {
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
    Select,
    StatusBadge,
    Table,
    Td,
    Th,
} from '@/components/ui';
import { date, fullName, money, percent, plural } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Activity, Commission, Contact, Deal, Lookups, Partner, PartnerFigures, Product } from '@/types';

interface Authorisation {
    id: string;
    product_id: string;
    commission_bps: number | null;
    product: Product;
}

interface Props {
    partner: Partner;
    figures: PartnerFigures;
    authorised: Authorisation[];
    deals: Deal[];
    commissions: Commission[];
    contacts: Contact[];
    activities: Activity[];
    lookups: Lookups;
}

export default function PartnerShow(props: Props) {
    const { partner, figures, deals, contacts, activities, lookups } = props;
    const tenant = useTenant();
    const [sheet, setSheet] = useState<'edit' | 'deal' | 'contact' | null>(null);

    return (
        <>
            <Head title={partner.name} />
            <PageHeader
                eyebrow={<Link href={tenant.path('/partners')}>Partners</Link>}
                title={
                    <span className="flex items-center gap-3">
                        {partner.name} <Badge tone={partnerTone(partner.status)}>{partner.status}</Badge>
                    </span>
                }
                actions={
                    <>
                        <Button tone="primary" icon={<Plus className="size-4" />} onClick={() => setSheet('deal')}>
                            Register a deal
                        </Button>
                        <Button tone="ghost" icon={<Pencil className="size-4" />} onClick={() => setSheet('edit')}>
                            Edit
                        </Button>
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

            <div className="space-y-4 p-4 sm:p-6">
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
                    <Readout label="Commission paid" value={money(figures.paid_commission_minor, tenant.currency)} />
                    <Readout label="Products" value={props.authorised.length} detail="Authorised to resell" />
                </ReadoutGrid>

                <div className="grid gap-4 xl:grid-cols-[1fr_24rem]">
                    <div className="min-w-0 space-y-4">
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
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {deals.map((deal) => (
                                            <tr key={deal.id} className="hover:bg-accent/60">
                                                <Td>
                                                    <Link
                                                        href={tenant.path(`/deals/${deal.id}`)}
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
                                            </tr>
                                        ))}
                                    </tbody>
                                </Table>
                            )}
                        </Panel>
                        <CommissionLedger commissions={props.commissions} />
                        <Panel title="Log activity">
                            <Composer links={{ partner_id: partner.id }} members={lookups.members} />
                        </Panel>
                        <Panel title="Timeline">
                            <Timeline activities={activities} />
                        </Panel>
                    </div>
                    <aside className="space-y-4">
                        <Authorised partner={partner} authorised={props.authorised} lookups={lookups} />
                        <Panel
                            title="People"
                            flush
                            actions={
                                <Button
                                    size="sm"
                                    icon={<Plus className="size-3.5" />}
                                    onClick={() => setSheet('contact')}
                                >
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
                                                href={tenant.path(`/contacts/${contact.id}`)}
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
                        <div className="flex justify-end">
                            <ConfirmButton
                                confirmLabel="Delete partner"
                                onConfirm={() => router.delete(tenant.path(`/partners/${partner.id}`))}
                            >
                                Delete
                            </ConfirmButton>
                        </div>
                    </aside>
                </div>
            </div>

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

function Authorised({
    partner,
    authorised,
    lookups,
}: {
    partner: Partner;
    authorised: Authorisation[];
    lookups: Lookups;
}) {
    const tenant = useTenant();
    const form = useForm({ product_id: '', commission_percent: '' });
    const available = lookups.products.filter(
        (product) => !authorised.some((entry) => entry.product_id === product.id),
    );

    return (
        <Panel title="Products they resell" flush>
            {authorised.length === 0 ? (
                <Empty title="None yet">Authorise the products this partner may sell.</Empty>
            ) : (
                <ul>
                    {authorised.map((entry) => (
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
                                confirmLabel="Remove"
                                onConfirm={() =>
                                    router.delete(tenant.path(`/partners/${partner.id}/products/${entry.id}`), {
                                        preserveScroll: true,
                                    })
                                }
                            >
                                <X className="size-3.5" />
                            </ConfirmButton>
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
                        form.post(tenant.path(`/partners/${partner.id}/products`), {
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
                        <Button type="submit" tone="primary" disabled={!form.data.product_id || form.processing}>
                            Add
                        </Button>
                    </FieldAction>
                </form>
            )}
        </Panel>
    );
}
