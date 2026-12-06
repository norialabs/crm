import { usePage } from '@inertiajs/react';
import { ChevronDown, Download, FileJson, FileSpreadsheet, FileText, Upload } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { ButtonLink, cx, MenuHeader } from '@/components/ui';

export type TransferKind = 'companies' | 'contacts' | 'partners' | 'products' | 'deals' | 'activities' | 'objects';

export const kindLabels: Record<TransferKind | 'commissions', string> = {
    companies: 'companies',
    contacts: 'contacts',
    partners: 'partners',
    products: 'products',
    deals: 'deals',
    activities: 'timeline entries',
    objects: 'records',
    commissions: 'commissions',
};

export const kindPaths: Record<TransferKind, string> = {
    companies: 'companies',
    contacts: 'contacts',
    partners: 'partners',
    products: 'products',
    deals: 'deals',
    activities: 'timeline',
    objects: 'records',
};

export const formats = [
    { value: 'csv', label: 'CSV', icon: FileText },
    { value: 'xlsx', label: 'Excel', icon: FileSpreadsheet },
    { value: 'json', label: 'JSON', icon: FileJson },
] as const;

export function ImportButton({ kind }: { kind: TransferKind }) {
    return (
        <ButtonLink href={`/import/${kindPaths[kind]}`} icon={<Upload />} className="max-sm:hidden">
            Import
        </ButtonLink>
    );
}

export function ExportMenu({ list }: { list: string }) {
    const { url } = usePage();
    const [open, setOpen] = useState(false);
    const menu = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (!open) return;
        const close = (event: MouseEvent) => {
            if (!menu.current?.contains(event.target as Node)) setOpen(false);
        };
        document.addEventListener('mousedown', close);
        return () => document.removeEventListener('mousedown', close);
    }, [open]);

    const query = new URLSearchParams(url.split('?')[1] ?? '');
    query.delete('page');

    const href = (format: string) => {
        const params = new URLSearchParams(query);
        params.set('format', format);
        return `${`/${list}/export`}?${params.toString()}`;
    };

    return (
        <div ref={menu} className="relative max-sm:hidden">
            <button
                type="button"
                aria-haspopup="menu"
                aria-expanded={open}
                onClick={() => setOpen(!open)}
                className="inline-flex h-11 items-center gap-1.5 rounded-md border border-input bg-card px-3.5 text-sm font-medium transition-colors hover:bg-accent sm:h-10 [&_svg]:size-4"
            >
                <Download />
                Export
                <ChevronDown className={cx('transition-transform', open && 'rotate-180')} />
            </button>
            {open && (
                <div
                    role="menu"
                    className="absolute right-0 z-30 mt-1 w-48 overflow-hidden rounded-md border bg-card pb-1 shadow-lg"
                >
                    <MenuHeader title="Export as" onClose={() => setOpen(false)} />
                    {formats.map(({ value, label, icon: Icon }) => (
                        <a
                            key={value}
                            role="menuitem"
                            href={href(value)}
                            onClick={() => setOpen(false)}
                            className="flex items-center gap-2.5 px-3 py-2 text-sm hover:bg-accent [&_svg]:size-4 [&_svg]:text-muted-foreground"
                        >
                            <Icon />
                            {label}
                        </a>
                    ))}
                </div>
            )}
        </div>
    );
}
