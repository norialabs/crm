import { Head, router } from '@inertiajs/react';
import { Archive, ArchiveRestore, Pencil, Plus } from 'lucide-react';
import { useState } from 'react';
import { ProductForm, billingPeriods } from '@/components/forms';
import { ExportMenu, ImportButton } from '@/components/transfer';
import {
    ActionsTd,
    ActionsTh,
    Button,
    Dialog,
    Empty,
    PageHeader,
    Pagination,
    RowActions,
    SearchInput,
    Segmented,
    SortTh,
    Table,
    Td,
    useListQuery,
} from '@/components/ui';
import { money } from '@/lib/format';
import { useOpenOnNew, useTenant } from '@/layouts';
import type { Paginated, Product } from '@/types';

interface Props {
    products: Paginated<Product>;
    filters: { q: string; archived: boolean };
}

export default function ProductsIndex({ products, filters }: Props) {
    const tenant = useTenant();
    const canManage = tenant.role !== 'member';
    const [editing, setEditing] = useState<Product | 'new' | null>(null);
    useOpenOnNew(() => canManage && setEditing('new'));
    const { visit } = useListQuery();
    const navigate = (changes: Partial<Props['filters']>) => visit(changes, { replace: true });

    return (
        <>
            <Head title="Products" />
            <PageHeader
                collapsible
                eyebrow="Catalog"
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
                    <SearchInput placeholder="Search products" />
                </div>
            </PageHeader>
            <div className="p-4 sm:p-6">
                <div className="rounded-lg border bg-card">
                    {products.data.length === 0 ? (
                        <Empty title={filters.archived ? 'Nothing archived' : 'No products yet'}>
                            What you sell, with list prices. Deals add them as line items
                            {tenant.partners && ', and partners are authorized to resell them'}.
                        </Empty>
                    ) : (
                        <Table scroll>
                            <thead>
                                <tr>
                                    <SortTh column="name">Product</SortTh>
                                    <SortTh column="code">Code</SortTh>
                                    <SortTh column="billed">Billed</SortTh>
                                    <SortTh column="price" align="right" first="desc">
                                        List price
                                    </SortTh>
                                    {canManage && <ActionsTh />}
                                </tr>
                            </thead>
                            <tbody>
                                {products.data.map((product) => (
                                    <tr key={product.id} className="hover:bg-accent/60">
                                        <Td>
                                            <span className="font-medium">{product.name}</span>
                                            {product.description && (
                                                <span className="block max-w-xl truncate text-xs text-muted-foreground">
                                                    {product.description}
                                                </span>
                                            )}
                                        </Td>
                                        <Td label="Code" className="figure text-xs">
                                            {product.code}
                                        </Td>
                                        <Td label="Billed" className="text-muted-foreground">
                                            {
                                                billingPeriods.find((period) => period.value === product.billing_period)
                                                    ?.label
                                            }
                                        </Td>
                                        <Td label="Price" align="right" className="figure">
                                            {money(product.price_minor, product.currency)}
                                        </Td>
                                        {canManage && (
                                            <ActionsTd>
                                                <RowActions
                                                    label={`Actions for ${product.name}`}
                                                    actions={[
                                                        {
                                                            label: 'Edit',
                                                            icon: Pencil,
                                                            onSelect: () => setEditing(product),
                                                        },
                                                        product.archived_at
                                                            ? {
                                                                  label: 'Restore',
                                                                  icon: ArchiveRestore,
                                                                  onSelect: () =>
                                                                      router.delete(`/products/${product.id}`, {
                                                                          preserveScroll: true,
                                                                      }),
                                                              }
                                                            : {
                                                                  label: 'Archive',
                                                                  icon: Archive,
                                                                  onSelect: () =>
                                                                      router.delete(`/products/${product.id}`, {
                                                                          preserveScroll: true,
                                                                      }),
                                                                  confirm: {
                                                                      title: `Archive ${product.name}?`,
                                                                      description:
                                                                          'It stops appearing when adding lines to deals and quotes. Existing lines keep it.',
                                                                  },
                                                              },
                                                    ]}
                                                />
                                            </ActionsTd>
                                        )}
                                    </tr>
                                ))}
                            </tbody>
                        </Table>
                    )}
                    <Pagination page={products} />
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
