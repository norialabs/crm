import { Link, router, usePage } from '@inertiajs/react';
import {
    BadgePercent,
    Building2,
    ChevronsUpDown,
    Handshake,
    KanbanSquare,
    LayoutDashboard,
    ListChecks,
    LogOut,
    Menu,
    Moon,
    Package,
    Plus,
    Settings,
    Sun,
    Users,
} from 'lucide-react';
import { type ReactNode, useEffect, useRef, useState } from 'react';
import { Avatar, cx } from '@/components/ui';
import type { SharedProps } from '@/types';

const navigation = [
    { label: 'Dashboard', path: '', icon: LayoutDashboard },
    { label: 'Deals', path: '/deals', icon: KanbanSquare },
    { label: 'Tasks', path: '/activities', icon: ListChecks },
    { label: 'Organizations', path: '/organizations', icon: Building2 },
    { label: 'Contacts', path: '/contacts', icon: Users },
    { label: 'Partners', path: '/partners', icon: Handshake },
    { label: 'Commissions', path: '/commissions', icon: BadgePercent },
    { label: 'Products', path: '/products', icon: Package },
    { label: 'Settings', path: '/settings', icon: Settings },
];

export function useShared(): SharedProps {
    return usePage().props as unknown as SharedProps;
}

export function useTenant() {
    const tenant = useShared().tenant;

    if (!tenant) throw new Error('This page needs a workspace.');

    return { ...tenant, path: (rest = '') => `/w/${tenant.slug}${rest}` };
}

export function AppLayout({ children }: { children: ReactNode }) {
    const { tenant, seats, auth } = useShared();
    const { url } = usePage();
    const [drawer, setDrawer] = useState(false);

    useEffect(() => router.on('navigate', () => setDrawer(false)), []);

    if (!tenant) return <>{children}</>;

    const base = `/w/${tenant.slug}`;
    const current = url.split('?')[0] ?? '';

    const isActive = (path: string) => {
        const target = `${base}${path}`;
        if (path === '') return current === base || current === `${base}/`;
        if (path === '/settings') return current.startsWith(`${base}/settings`);
        return current === target || current.startsWith(`${target}/`);
    };

    const sidebar = (
        <aside className="flex h-full w-60 flex-col border-r bg-card">
            <WorkspaceSwitcher current={tenant.name} slug={tenant.slug} seats={seats} />
            <nav className="flex-1 space-y-0.5 overflow-y-auto px-2 py-3">
                {navigation.map(({ label, path, icon: Icon }) => (
                    <Link
                        key={label}
                        href={`${base}${path}`}
                        prefetch
                        className={cx(
                            'flex h-9 items-center gap-2.5 rounded-md px-2.5 text-sm transition-colors',
                            isActive(path)
                                ? 'bg-secondary font-medium text-foreground'
                                : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                        )}
                    >
                        <Icon className="size-4" strokeWidth={1.75} />
                        {label}
                    </Link>
                ))}
            </nav>
            <div className="flex items-center gap-2 border-t px-3 py-3">
                {auth.user && <Avatar name={auth.user.name} />}
                <div className="min-w-0 flex-1">
                    <p className="truncate text-sm font-medium">{auth.user?.name}</p>
                    <p className="truncate text-xs text-muted-foreground capitalize">{tenant.role}</p>
                </div>
                <ThemeToggle />
                <Link
                    href="/logout"
                    method="post"
                    as="button"
                    title="Sign out"
                    className="rounded-md p-1.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                >
                    <LogOut className="size-4" />
                </Link>
            </div>
        </aside>
    );

    return (
        <div className="flex min-h-dvh">
            <div className="sticky top-0 hidden h-dvh lg:block">{sidebar}</div>
            {drawer && (
                <div className="fixed inset-0 z-50 flex lg:hidden">
                    <div className="animate-slide-in">{sidebar}</div>
                    <button aria-label="Close menu" className="flex-1 bg-black/30" onClick={() => setDrawer(false)} />
                </div>
            )}
            <div className="flex min-w-0 flex-1 flex-col">
                <div className="flex h-12 items-center gap-3 border-b bg-card px-4 lg:hidden">
                    <button aria-label="Open menu" onClick={() => setDrawer(true)}>
                        <Menu className="size-5" />
                    </button>
                    <span className="truncate text-sm font-semibold">{tenant.name}</span>
                </div>
                <main className="flex-1">{children}</main>
            </div>
            <Toasts />
        </div>
    );
}

function WorkspaceSwitcher({ current, slug, seats }: { current: string; slug: string; seats: SharedProps['seats'] }) {
    const [open, setOpen] = useState(false);
    const root = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (!open) return;
        const close = (event: MouseEvent) => !root.current?.contains(event.target as Node) && setOpen(false);
        document.addEventListener('mousedown', close);
        return () => document.removeEventListener('mousedown', close);
    }, [open]);

    return (
        <div ref={root} className="relative border-b p-2">
            <button
                onClick={() => setOpen(!open)}
                className="flex h-11 w-full items-center gap-2.5 rounded-md px-2 text-left hover:bg-accent"
            >
                <span className="flex size-7 items-center justify-center rounded-md bg-primary font-display text-sm font-bold text-primary-foreground">
                    {current[0]?.toUpperCase()}
                </span>
                <span className="min-w-0 flex-1 truncate text-sm font-semibold">{current}</span>
                <ChevronsUpDown className="size-4 text-muted-foreground" />
            </button>
            {open && (
                <div className="absolute inset-x-2 top-full z-40 mt-1 animate-settle rounded-md border bg-card py-1 shadow-lg shadow-black/5">
                    {seats.map((seat) => (
                        <Link
                            key={seat.slug}
                            href={`/w/${seat.slug}`}
                            className={cx(
                                'flex items-center justify-between px-3 py-2 text-sm hover:bg-accent',
                                seat.slug === slug && 'font-medium',
                            )}
                        >
                            <span className="truncate">{seat.name}</span>
                            <span className="text-xs text-muted-foreground capitalize">{seat.role}</span>
                        </Link>
                    ))}
                    <Link
                        href="/workspaces?all=1"
                        className="flex items-center gap-2 border-t px-3 py-2 text-sm text-muted-foreground hover:bg-accent hover:text-foreground"
                    >
                        <Plus className="size-4" /> New workspace
                    </Link>
                </div>
            )}
        </div>
    );
}

function ThemeToggle() {
    const [dark, setDark] = useState(() =>
        typeof document === 'undefined' ? false : document.documentElement.classList.contains('dark'),
    );

    return (
        <button
            title={dark ? 'Light theme' : 'Dark theme'}
            className="rounded-md p-1.5 text-muted-foreground hover:bg-accent hover:text-foreground"
            onClick={() => {
                const next = !dark;
                document.documentElement.classList.toggle('dark', next);
                localStorage.theme = next ? 'dark' : 'light';
                setDark(next);
            }}
        >
            {dark ? <Sun className="size-4" /> : <Moon className="size-4" />}
        </button>
    );
}

function Toasts() {
    const { flash } = usePage();
    const [message, setMessage] = useState<string | null>(null);

    useEffect(() => {
        const toast = (flash as Record<string, unknown> | undefined)?.toast;
        if (typeof toast !== 'string') return;

        setMessage(toast);
        const timer = setTimeout(() => setMessage(null), 4000);
        return () => clearTimeout(timer);
    }, [flash]);

    if (!message) return null;

    return (
        <div
            role="status"
            className="fixed right-4 bottom-4 z-50 max-w-sm animate-settle rounded-md border bg-foreground px-4 py-3 text-sm text-background shadow-xl"
        >
            {message}
        </div>
    );
}

export function GuestLayout({ children }: { children: ReactNode }) {
    return (
        <div className="grid min-h-dvh lg:grid-cols-[1fr_minmax(0,34rem)]">
            <aside className="relative hidden overflow-hidden bg-[oklch(0.2_0.04_262)] p-10 text-white lg:flex lg:flex-col lg:justify-between">
                <div
                    aria-hidden
                    className="absolute inset-0 opacity-[0.07]"
                    style={{
                        backgroundImage:
                            'linear-gradient(to right, white 1px, transparent 1px), linear-gradient(to bottom, white 1px, transparent 1px)',
                        backgroundSize: '32px 32px',
                    }}
                />
                <div className="relative flex items-center gap-2.5">
                    <span className="flex size-8 items-center justify-center rounded-md bg-white font-display text-base font-bold text-[oklch(0.2_0.04_262)]">
                        N
                    </span>
                    <span className="font-display text-lg font-semibold">Noria CRM</span>
                </div>
                <div className="relative max-w-md space-y-4">
                    <p className="font-display text-4xl leading-tight font-semibold">
                        Every deal, partner and follow-up in one pipeline.
                    </p>
                    <p className="text-sm text-white/65">
                        Track what's moving, what's stuck, what your resellers brought in and what you owe them.
                    </p>
                </div>
                <p className="relative figure text-xs text-white/40">noria labs</p>
            </aside>
            <main className="flex items-center justify-center px-6 py-12">
                <div className="w-full max-w-sm">{children}</div>
            </main>
        </div>
    );
}

export function SettingsTabs({ current }: { current: 'workspace' | 'pipelines' }) {
    const tenant = useTenant();
    const tabs = [
        { key: 'workspace', label: 'Workspace and team', href: tenant.path('/settings') },
        { key: 'pipelines', label: 'Pipelines', href: tenant.path('/settings/pipelines') },
    ];

    return (
        <nav className="flex gap-1">
            {tabs.map((tab) => (
                <Link
                    key={tab.key}
                    href={tab.href}
                    className={cx(
                        'rounded-md px-3 py-1.5 text-sm',
                        tab.key === current
                            ? 'bg-secondary font-medium'
                            : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                    )}
                >
                    {tab.label}
                </Link>
            ))}
        </nav>
    );
}
