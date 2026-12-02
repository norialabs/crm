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

const stageBuckets = ['Lead', 'Qualified', 'Proposal', 'Negotiation', 'Commitment'];

function NoriaScene() {
    const buckets = Array.from({ length: 10 }, (_, index) => {
        const angle = (index * 36 * Math.PI) / 180;
        return {
            x: 250 + 170 * Math.cos(angle),
            y: 250 + 170 * Math.sin(angle),
            label: index % 2 === 0 ? stageBuckets[index / 2] : null,
        };
    });

    const wave = (offset: number) =>
        `M-900 ${offset} ${Array.from({ length: 40 }, () => 'q30 -9 60 0').join(' ')} V1600 H-900 Z`;

    return (
        <svg viewBox="0 0 500 500" overflow="visible" className="h-full w-full" aria-hidden>
            <defs>
                <linearGradient id="noria-depth" x1="0" y1="418" x2="0" y2="760" gradientUnits="userSpaceOnUse">
                    <stop offset="0" stopColor="#235E91" />
                    <stop offset="0.45" stopColor="#163A63" />
                    <stop offset="1" stopColor="#10233F" />
                </linearGradient>
            </defs>
            <line
                x1="250"
                y1="250"
                x2="168"
                y2="470"
                stroke="#A9C6F0"
                strokeOpacity="0.28"
                strokeWidth="7"
                strokeLinecap="round"
            />
            <line
                x1="250"
                y1="250"
                x2="332"
                y2="470"
                stroke="#A9C6F0"
                strokeOpacity="0.28"
                strokeWidth="7"
                strokeLinecap="round"
            />
            <path d="M262 76 L478 116" stroke="#2D7FA8" strokeWidth="12" strokeLinecap="round" />
            <path
                className="noria-stream"
                d="M262 74 L478 114"
                stroke="#8FD0E8"
                strokeWidth="3"
                strokeLinecap="round"
                strokeDasharray="18 30"
            />
            <g className="noria-wheel">
                <circle cx="250" cy="250" r="170" fill="none" stroke="#A9C6F0" strokeOpacity="0.75" strokeWidth="3" />
                <circle cx="250" cy="250" r="156" fill="none" stroke="#A9C6F0" strokeOpacity="0.35" strokeWidth="1.5" />
                {buckets.map((bucket, index) => (
                    <line
                        key={`spoke-${index}`}
                        x1="250"
                        y1="250"
                        x2={bucket.x}
                        y2={bucket.y}
                        stroke="#A9C6F0"
                        strokeOpacity="0.4"
                        strokeWidth="2"
                    />
                ))}
                <circle cx="250" cy="250" r="24" fill="#10233F" stroke="#A9C6F0" strokeOpacity="0.8" strokeWidth="3" />
                <circle cx="250" cy="250" r="6" fill="#A9C6F0" />
                {buckets.map((bucket, index) => (
                    <g key={`bucket-${index}`} transform={`translate(${bucket.x} ${bucket.y})`}>
                        <g className="noria-bucket">
                            <path
                                d="M-17 0 H17 L13 26 H-13 Z"
                                fill="#1C3A63"
                                stroke="#A9C6F0"
                                strokeWidth="1.5"
                                strokeLinejoin="round"
                            />
                            <path d="M-15.4 10 H15.4 L12.9 24.6 H-12.9 Z" fill="#4FA3C7" fillOpacity="0.85" />
                            {bucket.label && (
                                <text y="42" textAnchor="middle" fill="#DCE7F7" fontSize="11" fontWeight="500">
                                    {bucket.label}
                                </text>
                            )}
                        </g>
                    </g>
                ))}
            </g>
            <g className="noria-river">
                <path d={wave(416)} fill="#2D7FA8" fillOpacity="0.35" />
                <path d={wave(426)} fill="url(#noria-depth)" />
            </g>
        </svg>
    );
}

export function GuestLayout({ children }: { children: ReactNode }) {
    return (
        <div className="grid min-h-dvh bg-background lg:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)]">
            <aside className="relative hidden flex-col overflow-hidden bg-[#10233F] px-12 py-10 text-white lg:flex">
                <Wordmark light />
                <div className="mx-auto my-6 flex w-full max-w-[30rem] flex-1 items-center">
                    <NoriaScene />
                </div>
                <div className="relative max-w-md space-y-3">
                    <p className="font-display text-[2.5rem] leading-[1.05] font-semibold tracking-tight">
                        Lift every deal, one stage at a time.
                    </p>
                    <p className="text-[15px] leading-relaxed text-white/65">
                        Your pipeline, the resellers who feed it and what you owe them, kept moving in one place.
                    </p>
                </div>
            </aside>
            <main className="flex flex-col px-6 py-8 sm:px-12">
                <div className="lg:hidden">
                    <Wordmark />
                </div>
                <div className="flex flex-1 items-center">
                    <div className="mx-auto w-full max-w-sm py-10">{children}</div>
                </div>
            </main>
        </div>
    );
}

function Wordmark({ light }: { light?: boolean }) {
    return (
        <div className="flex items-center gap-2.5">
            <svg viewBox="0 0 32 32" className="size-8" aria-hidden>
                <rect width="32" height="32" rx="7" fill={light ? '#FFFFFF' : 'var(--primary)'} />
                <circle cx="16" cy="16" r="9" fill="none" stroke={light ? '#10233F' : '#FFFFFF'} strokeWidth="2.2" />
                <circle cx="16" cy="16" r="2.4" fill={light ? '#10233F' : '#FFFFFF'} />
                {[0, 60, 120, 180, 240, 300].map((degrees) => (
                    <line
                        key={degrees}
                        x1="16"
                        y1="16"
                        x2={16 + 9 * Math.cos((degrees * Math.PI) / 180)}
                        y2={16 + 9 * Math.sin((degrees * Math.PI) / 180)}
                        stroke={light ? '#10233F' : '#FFFFFF'}
                        strokeWidth="1.6"
                    />
                ))}
            </svg>
            <span className={cx('font-display text-lg font-semibold', light ? 'text-white' : 'text-foreground')}>
                Noria CRM
            </span>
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
