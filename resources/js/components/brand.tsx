import type { ButtonHTMLAttributes, CSSProperties } from 'react';
import { cx } from '@/components/ui';

export function BrandMark({ className }: { className?: string }) {
    return (
        <img
            src="/brand/icon.svg"
            alt="Noria CRM"
            width={512}
            height={512}
            className={cx('size-8 shrink-0', className)}
        />
    );
}

export function Logo({
    className,
    onDark = false,
    tagline = false,
}: {
    className?: string;
    onDark?: boolean;
    tagline?: boolean;
}) {
    const file = tagline ? 'logo-tagline' : 'logo';
    const alt = tagline ? 'Noria CRM, Engage. Convert. Retain.' : 'Noria CRM';
    const size = tagline ? { width: 796, height: 220 } : { width: 700, height: 160 };
    const classes = cx('h-8 w-auto shrink-0', className);

    if (onDark) {
        return <img src={`/brand/${file}-light.svg`} alt={alt} {...size} className={classes} />;
    }

    return (
        <span className="inline-flex">
            <img src={`/brand/${file}.svg`} alt={alt} {...size} className={cx(classes, 'dark:hidden')} />
            <img
                src={`/brand/${file}-light.svg`}
                alt=""
                aria-hidden
                {...size}
                className={cx(classes, 'hidden dark:block')}
            />
        </span>
    );
}

export interface WorkspaceBrand {
    name: string;
    color: string | null;
    logo: string | null;
}

function readableOn(hex: string): string {
    const channel = (start: number) => {
        const value = parseInt(hex.slice(start, start + 2), 16) / 255;
        return value <= 0.03928 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
    };
    const luminance = 0.2126 * channel(1) + 0.7152 * channel(3) + 0.0722 * channel(5);
    return luminance > 0.45 ? '#0b1220' : '#ffffff';
}

export function brandStyle(brand: WorkspaceBrand): CSSProperties {
    const color = brand.color && /^#[0-9a-f]{6}$/i.test(brand.color) ? brand.color : null;
    return {
        '--brand': color ?? 'var(--primary)',
        '--brand-ink': color ? readableOn(color) : 'var(--primary-foreground)',
    } as CSSProperties;
}

export function WorkspaceMark({ brand, className }: { brand: WorkspaceBrand; className?: string }) {
    if (brand.logo)
        return (
            <img
                src={brand.logo}
                alt={brand.name}
                className={cx('h-12 w-auto max-w-48 rounded-lg object-contain', className)}
            />
        );
    const letters = brand.name
        .split(/\s+/)
        .filter(Boolean)
        .slice(0, 2)
        .map((word) => word[0]?.toUpperCase())
        .join('');

    return (
        <span
            aria-label={brand.name}
            className={cx(
                'inline-flex size-12 items-center justify-center rounded-xl bg-[var(--brand)] font-display text-lg font-semibold text-[var(--brand-ink)] shadow-lg shadow-[color-mix(in_oklab,var(--brand)_35%,transparent)]',
                className,
            )}
        >
            {letters}
        </span>
    );
}

export function BrandBackdrop() {
    return (
        <div aria-hidden className="pointer-events-none fixed inset-0 -z-10 overflow-hidden">
            <div className="absolute -top-48 -left-40 size-[42rem] rounded-full bg-[color-mix(in_oklab,var(--brand)_22%,transparent)] blur-3xl" />
            <div className="absolute -right-48 -bottom-56 size-[38rem] rounded-full bg-[color-mix(in_oklab,var(--brand)_14%,transparent)] blur-3xl" />
            <div className="absolute inset-0 bg-[linear-gradient(to_right,color-mix(in_oklab,var(--foreground)_5%,transparent)_1px,transparent_1px),linear-gradient(to_bottom,color-mix(in_oklab,var(--foreground)_5%,transparent)_1px,transparent_1px)] [mask-image:radial-gradient(ellipse_at_center,black_20%,transparent_75%)] bg-[size:44px_44px]" />
        </div>
    );
}

export function PoweredBy({ className }: { className?: string }) {
    return (
        <a
            href="https://crm.noria.co.ke"
            target="_blank"
            rel="noreferrer"
            className={cx(
                'inline-flex items-center gap-1.5 text-xs text-muted-foreground transition-colors hover:text-foreground',
                className,
            )}
        >
            Powered by
            <img src="/brand/icon.svg" alt="" aria-hidden width={512} height={512} className="size-4 shrink-0" />
            <span className="font-medium">Noria CRM</span>
        </a>
    );
}

export function BrandButton({
    children,
    busy,
    className,
    ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { busy?: boolean }) {
    return (
        <button
            {...props}
            disabled={busy || props.disabled}
            className={cx(
                'group inline-flex h-12 items-center justify-center gap-2 rounded-xl bg-[var(--brand)] px-6 text-[15px] font-semibold text-[var(--brand-ink)] shadow-lg shadow-[color-mix(in_oklab,var(--brand)_30%,transparent)] transition-[transform,filter] hover:brightness-110 active:scale-[0.99] disabled:opacity-70',
                className,
            )}
        >
            {busy && <span className="size-4 animate-spin rounded-full border-2 border-current border-r-transparent" />}
            {children}
        </button>
    );
}
