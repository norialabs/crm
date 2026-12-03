import { Head, router } from '@inertiajs/react';
import { Archive, ArchiveRestore, Pencil, Plus, Search } from 'lucide-react';
import { useEffect, useState } from 'react';
import { ProductForm, billingPeriods } from '@/components/forms';
import { ExportMenu, ImportButton } from '@/components/transfer';
import { Button, ConfirmButton, Dialog, Empty, Input, PageHeader, Segmented, Table, Td, Th } from '@/components/ui';
import { money } from '@/lib/format';
import { useTenant } from '@/layouts';
import type { Product } from '@/types';

interface Props {
    products: Product[];
    filters: { q: string; archived: boolean };
}

export default function ProductsIndex({ products, filters }: Props) {
    const tenant = useTenant();
    const canManage = tenant.role !== 'member';
    const [editing, setEditing] = useState<Product | 'new' | null>(null);
    const [q, setQ] = useState(filters.q);

    const navigate = (changes: Partial<Props['filters']>) => {
        const next = { ...filters, ...changes };
        const query = Object.fromEntries(Object.entries(next).filter(([, value]) => value));
        router.get(tenant.path('/products'), query, { preserveState: true, replace: true });
    };

    useEffect(() => {
        if (q === filters.q) return;
        const timer = setTimeout(() => navigate({ q }), 300);
        return () => clearTimeout(timer);
    });

    return (
        <>
            <Head title="Products" />
            <PageHeader
                eyebrow="Catalogue"
                title="Products"
                actions={
                    <>
                        {canManage && <ImportButton kind="products" />}
                        <ExportMenu list="products" />
                        {canManage && (
                            <Button tone="primary" icon={<Plus />} onClick={() => setEditing('new')}>
                                New product
                            </Button>
                        )}
                    </>
                }
            >
                <div className="flex flex-wrap gap-2">
                    <Segmented
                        value={filters.archived ? 'archived' : 'active'}
                        onChange={(value) => navigate({ archived: value === 'archived' })}
                        options={[
                            { value: 'active', label: 'Active' },
                            { value: 'archived', label: 'Archived' },
                        ]}
                    />
                    <div className="relative w-64">
                        <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
                        <Input
                            className="pl-9"
                            placeholder="Name or code"
                            value={q}
                            onChange={(event) => setQ(event.target.value)}
                        />
                    </div>
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    {products.length === 0 ? (
                        <Empty title={filters.archived ? 'Nothing archived' : 'No products yet'}>
                            What you sell, with list prices. Deals add them as line items, and partners are authorised
                            to resell them.
                        </Empty>
                    ) : (
                        <Table>
                            <thead>
                                <tr>
                                    <Th>Product</Th>
                                    <Th>Code</Th>
                                    <Th>Billed</Th>
                                    <Th align="right">List price</Th>
                                    <Th />
                                </tr>
                            </thead>
                            <tbody>
                                {products.map((product) => (
                                    <tr key={product.id} className="hover:bg-accent/60">
                                        <Td>
                                            <span className="font-medium">{product.name}</span>
                                            {product.description && (
                                                <span className="block max-w-xl truncate text-xs text-muted-foreground">
                                                    {product.description}
                                                </span>
                                            )}
                                        </Td>
                                        <Td className="figure text-xs">{product.code}</Td>
                                        <Td className="text-muted-foreground">
                                            {
                                                billingPeriods.find((period) => period.value === product.billing_period)
                                                    ?.label
                                            }
                                        </Td>
                                        <Td align="right" className="figure">
                                            {money(product.price_minor, product.currency)}
                                        </Td>
                                        <Td align="right">
                                            {canManage && (
                                                <div className="flex justify-end gap-1">
                                                    <Button
                                                        size="sm"
                                                        tone="ghost"
                                                        icon={<Pencil />}
                                                        onClick={() => setEditing(product)}
                                                    >
                                                        Edit
                                                    </Button>
                                                    <ConfirmButton
                                                        icon={product.archived_at ? <ArchiveRestore /> : <Archive />}
                                                        onConfirm={() =>
                                                            router.delete(tenant.path(`/products/${product.id}`), {
                                                                preserveScroll: true,
                                                            })
                                                        }
                                                    >
                                                        {product.archived_at ? 'Restore' : 'Archive'}
                                                    </ConfirmButton>
                                                </div>
                                            )}
                                        </Td>
                                    </tr>
                                ))}
                            </tbody>
                        </Table>
                    )}
                </div>
            </div>
            <Dialog
                open={editing !== null}
                onClose={() => setEditing(null)}
                title={editing === 'new' ? 'New product' : 'Edit product'}
            >
                {editing !== null && (
                    <ProductForm product={editing === 'new' ? undefined : editing} onDone={() => setEditing(null)} />
                )}
            </Dialog>
        </>
    );
}
